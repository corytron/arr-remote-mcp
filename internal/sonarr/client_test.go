package sonarr

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/arr"
)

// The HTTP client, retry rule, error kinds, link monitor and read cache are
// tested in internal/arr. These tests cover what Sonarr chooses on top.

func newClient(t *testing.T, url, key string) *Client {
	t.Helper()
	c, err := New(Config{URL: url, APIKey: key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// stub is a Sonarr stand-in that counts the requests per method and path.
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
	old := arr.RetryWait
	arr.RetryWait = 5 * time.Millisecond
	t.Cleanup(func() { arr.RetryWait = old })
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func cachedClient(t *testing.T, url string, clk *clock) *Client {
	t.Helper()
	c, err := New(Config{URL: url, APIKey: "k", Log: slog.New(slog.DiscardHandler), Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	return c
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

// New names the app Sonarr and uses its API prefix, whatever the config says.
func TestNewSetsAppAndAPIPath(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	c, err := New(Config{App: "radarr", APIPath: "/api/v1", URL: srv.URL, APIKey: "k", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if c.App() != "sonarr" || App != "sonarr" {
		t.Fatalf("App() = %q", c.App())
	}
	_, err = c.SystemStatus(context.Background())
	if gotPath != "/api/v3/system/status" {
		t.Fatalf("request path %q", gotPath)
	}
	var e *Error
	if e, _ = err.(*Error); e == nil || e.App != "sonarr" || arr.AppOf(err) != "sonarr" || !strings.HasPrefix(err.Error(), "sonarr:") || KindOf(err) != KindNotFound {
		t.Fatalf("err = %#v (%v)", err, err)
	}
}

// A search of every indexer and a folder scan are never sent twice
// (design §4): Sonarr may still be doing the first one.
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
			err := c.do(context.Background(), http.MethodGet, path, nil, nil, &out, RequestTimeout)
			if err == nil || n.Load() != 1 {
				t.Fatalf("err %v after %d requests, want an error after 1", err, n.Load())
			}
		})
	}
	// Any other GET is retried once.
	var n atomic.Int32
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("[]"))
	})
	c := newClient(t, s.URL, "k")
	if err := c.get(context.Background(), "/series", nil, nil); err != nil || n.Load() != 2 {
		t.Fatalf("err %v after %d requests, want success after 2", err, n.Load())
	}
}
