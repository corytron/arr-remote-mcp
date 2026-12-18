package arr

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

// newClient builds a client the way the Sonarr package does: the app name and
// the two GETs that are never sent twice.
func newClient(t *testing.T, url, key string) *Client {
	t.Helper()
	c, err := New(Config{App: "sonarr", NoRetry: []string{"/release", "/manualimport"}, URL: url, APIKey: key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// stub is an app stand-in that counts the requests per method and path.
type stub struct {
	*httptest.Server
	mu   sync.Mutex
	hits map[string]int
}

func newStub(t *testing.T, h http.HandlerFunc) *stub {
	t.Helper()
	s := &stub{hits: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v3")]++
		s.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *stub) count(k string) int { s.mu.Lock(); defer s.mu.Unlock(); return s.hits[k] }

func (s *stub) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, v := range s.hits {
		n += v
	}
	return n
}

func quickRetry(t *testing.T) {
	t.Helper()
	old := RetryWait
	RetryWait = 5 * time.Millisecond
	t.Cleanup(func() { RetryWait = old })
}

func TestNewValidates(t *testing.T) {
	for _, u := range []string{"", "ftp://h", "http://", "http://u:p@h", "http://h/?a=1", "http://h/#f"} {
		if _, err := New(Config{URL: u, APIKey: "k"}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if _, err := New(Config{URL: "http://h:8989"}); err == nil {
		t.Error("empty key accepted")
	}
}

func TestLinkAndStatus(t *testing.T) {
	f := fake.New()
	defer f.Close()
	c := newClient(t, f.URL, fake.Key)
	l := c.CheckLink(context.Background())
	if !l.Checked || !l.Reachable || l.Version != "4.0.17.2952" || l.LastOK.IsZero() {
		t.Fatalf("link %+v", l)
	}
	f.SetDown(true)
	if l := c.CheckLink(context.Background()); l.Reachable || l.Err != KindBadResponse || l.Version != "4.0.17.2952" {
		t.Fatalf("down link %+v", l)
	}
	bad := newClient(t, f.URL, "wrong")
	f.SetDown(false)
	if l := bad.CheckLink(context.Background()); l.Reachable || l.Err != KindUnauthorized {
		t.Fatalf("wrong key link %+v", l)
	}
}

func TestURLBaseAndKeyHeader(t *testing.T) {
	var gotPath, gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("X-Api-Key")
		w.Write([]byte(`{"version":"4.0"}`))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL+"/sonarr/", "k1")
	if _, err := c.SystemStatus(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/sonarr/api/v3/system/status" || gotKey != "k1" {
		t.Fatalf("path %q key %q", gotPath, gotKey)
	}
}

// An error from a client of another app names that app, and its API prefix is
// the one in the config.
func TestAppNameAndAPIPath(t *testing.T) {
	var gotPath string
	status := 401
	body := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	c, err := New(Config{App: "radarr", APIPath: "/api/v1", URL: srv.URL, APIKey: "k", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if c.App() != "radarr" {
		t.Fatalf("App() = %q", c.App())
	}
	var out any
	err = c.Get(context.Background(), "/movie", nil, &out)
	if gotPath != "/api/v1/movie" {
		t.Fatalf("request path %q", gotPath)
	}
	var e *Error
	if !errors.As(err, &e) || e.App != "radarr" || AppOf(err) != "radarr" || !strings.HasPrefix(err.Error(), "radarr:") {
		t.Fatalf("err = %#v (%v)", err, err)
	}
	// A 200 answer that does not decode names the app too.
	status, body = 200, "{not json"
	err = c.Get(context.Background(), "/movie", nil, &out)
	if AppOf(err) != "radarr" || !strings.HasPrefix(err.Error(), "radarr:") {
		t.Fatalf("decode error = %v", err)
	}
	// So does a transport failure.
	c2, err := New(Config{App: "radarr", APIPath: "/api/v1", URL: "http://127.0.0.1:1", APIKey: "k", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if err := c2.Get(context.Background(), "/movie", nil, &out); AppOf(err) != "radarr" || !strings.HasPrefix(err.Error(), "radarr:") {
		t.Fatalf("unreachable error = %v", err)
	}
	// No app given: errors say "arr".
	c3, _ := New(Config{URL: "http://127.0.0.1:1", APIKey: "k", Log: slog.New(slog.DiscardHandler)})
	if err := c3.Get(context.Background(), "/x", nil, &out); AppOf(err) != "arr" {
		t.Fatalf("default app = %q", AppOf(err))
	}
}

func TestErrorsClassifiedAndKeyFree(t *testing.T) {
	const key = "secret-key-value"
	for status, want := range map[int]Kind{401: KindUnauthorized, 403: KindUnauthorized, 404: KindNotFound, 400: KindRejected, 500: KindBadResponse, 302: KindBadResponse} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if status == 302 {
				http.Redirect(w, r, "http://elsewhere.example/"+key, http.StatusFound)
				return
			}
			w.WriteHeader(status)
			if status == 400 {
				w.Write([]byte(`[{"propertyName":"Path","errorMessage":"Path already configured"}]`))
			}
		}))
		c := newClient(t, srv.URL, key)
		_, err := c.SystemStatus(context.Background())
		srv.Close()
		if KindOf(err) != want {
			t.Errorf("%d: kind %v (%v)", status, KindOf(err), err)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("%d: key in error %v", status, err)
		}
		if status == 400 {
			if e := err.(*Error); len(e.Messages) != 1 || e.Messages[0] != "Path already configured" {
				t.Errorf("messages %v", e.Messages)
			}
		}
	}
	// Transport failure.
	c := newClient(t, "http://127.0.0.1:1", key)
	if _, err := c.SystemStatus(context.Background()); KindOf(err) != KindUnreachable || strings.Contains(err.Error(), key) {
		t.Fatalf("unreachable: %v", err)
	}
}

func TestOversizeAndGarbage(t *testing.T) {
	big := strings.Repeat("x", MaxResponse+10)
	for name, body := range map[string]string{"oversize": big, "garbage": "{not json"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
		c := newClient(t, srv.URL, "k")
		_, err := c.SystemStatus(context.Background())
		srv.Close()
		if KindOf(err) != KindBadResponse {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRunStopsWithContext(t *testing.T) {
	f := fake.New()
	defer f.Close()
	c := newClient(t, f.URL, fake.Key)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx, 10*time.Millisecond); close(done) }()
	for end := time.Now().Add(2 * time.Second); !c.Link().Checked && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
	if !c.Link().Reachable {
		t.Fatal("never reachable")
	}
}

func FuzzValidationMessages(f *testing.F) {
	for _, s := range []string{`[{"propertyName":"Path","errorMessage":"x"}]`, `{"message":"m"}`, `plain`, `<html>`, ``, `[{}]`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, m := range validationMessages(b) {
			if m == "" {
				t.Fatal("empty message")
			}
		}
	})
}

func TestRetry(t *testing.T) {
	quickRetry(t)
	cases := []struct {
		name     string
		method   string
		timeout  time.Duration
		statuses []int // per request; the last repeats
		want     int   // upstream requests
		wantErr  bool
	}{
		{"503 then 200", "GET", RequestTimeout, []int{503, 200}, 2, false},
		{"502 then 200", "GET", RequestTimeout, []int{502, 200}, 2, false},
		{"504 then 200", "GET", RequestTimeout, []int{504, 200}, 2, false},
		{"never a second retry", "GET", RequestTimeout, []int{503, 503, 200}, 2, true},
		{"500 is not retried", "GET", RequestTimeout, []int{500, 200}, 1, true},
		{"404 is not retried", "GET", RequestTimeout, []int{404, 200}, 1, true},
		{"under 1 s left", "GET", 900 * time.Millisecond, []int{503, 200}, 1, true},
		{"POST", "POST", RequestTimeout, []int{503, 200}, 1, true},
		{"PUT", "PUT", RequestTimeout, []int{503, 200}, 1, true},
		{"DELETE", "DELETE", RequestTimeout, []int{503, 200}, 1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int32
			s := newStub(t, func(w http.ResponseWriter, _ *http.Request) {
				i := int(n.Add(1)) - 1
				if i >= len(tc.statuses) {
					i = len(tc.statuses) - 1
				}
				w.WriteHeader(tc.statuses[i])
				if tc.statuses[i] == 200 {
					w.Write([]byte(`{}`))
				}
			})
			c := newClient(t, s.URL, "k")
			var out map[string]any
			err := c.Do(context.Background(), tc.method, "/x", nil, nil, &out, tc.timeout)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if got := int(n.Load()); got != tc.want {
				t.Fatalf("%d upstream requests, want %d", got, tc.want)
			}
		})
	}
}

func TestRetryAfterTransportError(t *testing.T) {
	quickRetry(t)
	var n atomic.Int32
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			// Drop the connection before any response.
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		w.Write([]byte(`{}`))
	})
	c := newClient(t, s.URL, "k")
	if err := c.Get(context.Background(), "/x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 2 {
		t.Fatalf("%d requests", n.Load())
	}
}

func TestNoRetryWhenContextEnded(t *testing.T) {
	quickRetry(t)
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	c := newClient(t, s.URL, "k")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := c.Get(ctx, "/x", nil, nil)
	var se *Error
	if !errors.As(err, &se) || !se.Timeout {
		t.Fatalf("err = %#v", err)
	}
	if got := s.count("GET /x"); got != 1 {
		t.Fatalf("%d requests", got)
	}
}

func TestRetryWaitEndsWithContext(t *testing.T) {
	old := RetryWait
	RetryWait = 10 * time.Second
	defer func() { RetryWait = old }()
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	c := newClient(t, s.URL, "k")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.Do(ctx, http.MethodGet, "/x", nil, nil, nil, 5*time.Second); err == nil {
		t.Fatal("no error")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("waited %v", time.Since(start))
	}
}

func TestTransportDefaults(t *testing.T) {
	c := newClient(t, "http://127.0.0.1:1", "k")
	tr, ok := c.hc.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport %T", c.hc.Transport)
	}
	if tr.MaxIdleConnsPerHost != 16 || tr.MaxIdleConns != 32 || tr.IdleConnTimeout != 90*time.Second ||
		tr.TLSHandshakeTimeout != 5*time.Second || tr.ExpectContinueTimeout != time.Second || tr.Proxy == nil {
		t.Fatalf("transport %+v", tr)
	}
}

// A search of every indexer and a folder scan are never sent twice
// (design §4): the app may still be doing the first one.
func TestNoRetryForSlowGets(t *testing.T) {
	quickRetry(t)
	for _, path := range []string{"/release", "/manualimport"} {
		t.Run(path, func(t *testing.T) {
			var n atomic.Int32
			s := newStub(t, func(w http.ResponseWriter, _ *http.Request) {
				if n.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Write([]byte("[]"))
			})
			c := newClient(t, s.URL, "k")
			var out []any
			err := c.Do(context.Background(), http.MethodGet, path, nil, nil, &out, RequestTimeout)
			if err == nil || n.Load() != 1 {
				t.Fatalf("err %v after %d requests, want an error after 1", err, n.Load())
			}
		})
	}
}

type dialTimeout struct{}

func (dialTimeout) Error() string   { return "i/o timeout" }
func (dialTimeout) Timeout() bool   { return true }
func (dialTimeout) Temporary() bool { return true }

// A dial that timed out reached nothing: it is unreachable, not a slow
// answer, so lookup_series does not blame the metadata service for it.
func TestDialTimeoutIsNotATimeout(t *testing.T) {
	if isTimeout(&net.OpError{Op: "dial", Net: "tcp", Err: dialTimeout{}}) {
		t.Fatal("a dial timeout counted as a slow answer")
	}
	if !isTimeout(&net.OpError{Op: "read", Net: "tcp", Err: dialTimeout{}}) || !isTimeout(context.DeadlineExceeded) {
		t.Fatal("a read timeout or a deadline did not count")
	}
}
