package sonarr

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
)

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
	old := RetryWait
	RetryWait = 5 * time.Millisecond
	t.Cleanup(func() { RetryWait = old })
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

const profilesBody = `[{"id":1,"name":"Any"},{"id":2,"name":"HD"}]`

func okProfiles(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(profilesBody)) }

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
			err := c.do(context.Background(), tc.method, "/x", nil, nil, &out, tc.timeout)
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
	if err := c.get(context.Background(), "/x", nil, nil); err != nil {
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
	err := c.get(ctx, "/x", nil, nil)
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
	if err := c.do(ctx, http.MethodGet, "/x", nil, nil, nil, 5*time.Second); err == nil {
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

func TestCacheHitAndExpiry(t *testing.T) {
	s := newStub(t, okProfiles)
	clk := &clock{t: time.Unix(1_700_000_000, 0)}
	c := cachedClient(t, s.URL, clk)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		got, err := c.QualityProfiles(ctx)
		if err != nil || len(got) != 2 {
			t.Fatalf("%v %v", got, err)
		}
	}
	if n := s.count("GET /qualityprofile"); n != 1 {
		t.Fatalf("%d requests inside the ttl", n)
	}
	clk.add(CacheStatic - time.Second)
	c.QualityProfiles(ctx)
	if n := s.count("GET /qualityprofile"); n != 1 {
		t.Fatalf("%d requests just inside the ttl", n)
	}
	clk.add(2 * time.Second)
	c.QualityProfiles(ctx)
	if n := s.count("GET /qualityprofile"); n != 2 {
		t.Fatalf("%d requests after expiry", n)
	}
}

func TestCacheTTLs(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`[]`)) })
	clk := &clock{t: time.Unix(1_700_000_000, 0)}
	c := cachedClient(t, s.URL, clk)
	ctx := context.Background()
	calls := map[string]struct {
		ttl time.Duration
		fn  func()
	}{
		"/qualitydefinition": {CacheStatic, func() { c.QualityDefinitions(ctx) }},
		"/language":          {CacheStatic, func() { c.Languages(ctx) }},
		"/indexer":           {CacheProviders, func() { c.Providers(ctx, Indexers) }},
		"/downloadclient":    {CacheProviders, func() { c.Providers(ctx, DownloadClients) }},
		"/importlist":        {CacheProviders, func() { c.Providers(ctx, ImportLists) }},
		"/notification":      {CacheProviders, func() { c.Providers(ctx, Notifications) }},
		"/series":            {CacheSeriesList, func() { c.AllSeries(ctx) }},
		"/series/lookup":     {CacheLookup, func() { c.LookupSeries(ctx, "Moon") }},
	}
	for path, tc := range calls {
		tc.fn()
		tc.fn()
		if n := s.count("GET " + path); n != 1 {
			t.Errorf("%s: %d requests for two calls", path, n)
		}
		clk.add(tc.ttl + time.Second)
		tc.fn()
		if n := s.count("GET " + path); n != 2 {
			t.Errorf("%s: %d requests after its ttl", path, n)
		}
	}
	// Not cached: the queue, health, one series.
	for _, fn := range []func(){func() { c.Queue(ctx) }, func() { c.Health(ctx) }, func() { c.SeriesByID(ctx, 1) }, func() { c.RootFolders(ctx) }} {
		fn()
		fn()
	}
	if s.count("GET /queue") != 2 || s.count("GET /health") != 2 || s.count("GET /series/1") != 2 || s.count("GET /rootfolder") != 2 {
		t.Errorf("uncached reads were cached: %v", s.hits)
	}
}

func TestLookupKeyIsLowerCasedAndTrimmed(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`[{"title":"Moon Garden","tvdbId":7}]`)) })
	c := cachedClient(t, s.URL, &clock{t: time.Unix(1_700_000_000, 0)})
	for _, term := range []string{"Moon Garden", "  moon garden ", "MOON GARDEN"} {
		got, err := c.LookupSeries(context.Background(), term)
		if err != nil || len(got) != 1 {
			t.Fatalf("%q: %v %v", term, got, err)
		}
	}
	if n := s.count("GET /series/lookup"); n != 1 {
		t.Fatalf("%d requests", n)
	}
	c.LookupSeries(context.Background(), "Other")
	if n := s.count("GET /series/lookup"); n != 2 {
		t.Fatalf("%d requests", n)
	}
}

func TestFailuresAreNotCached(t *testing.T) {
	quickRetry(t)
	var bad atomic.Bool
	bad.Store(true)
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		if bad.Load() {
			w.WriteHeader(500)
			return
		}
		okProfiles(w, r)
	})
	c := cachedClient(t, s.URL, &clock{t: time.Unix(1_700_000_000, 0)})
	if _, err := c.QualityProfiles(context.Background()); err == nil {
		t.Fatal("no error")
	}
	bad.Store(false)
	if got, err := c.QualityProfiles(context.Background()); err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestWriteEmptiesCache(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			okProfiles(w, r)
			return
		}
		w.Write([]byte(`{}`))
	})
	c := cachedClient(t, s.URL, &clock{t: time.Unix(1_700_000_000, 0)})
	ctx := context.Background()
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		c.QualityProfiles(ctx)
		c.QualityProfiles(ctx)
		before := s.count("GET /qualityprofile")
		if err := c.do(ctx, m, "/something", nil, nil, nil, RequestTimeout); err != nil {
			t.Fatal(err)
		}
		c.QualityProfiles(ctx)
		if s.count("GET /qualityprofile") != before+1 {
			t.Fatalf("%s did not empty the cache", m)
		}
	}
}

func TestConcurrentCallersShareOneRequestAndDecodeApart(t *testing.T) {
	release := make(chan struct{})
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		okProfiles(w, r)
	})
	c := cachedClient(t, s.URL, &clock{t: time.Unix(1_700_000_000, 0)})
	const n = 10
	results := make([][]QualityProfile, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := c.QualityProfiles(context.Background())
			if err != nil {
				t.Error(err)
			}
			results[i] = got
		}()
	}
	// Let every caller reach the cache before the answer goes out.
	deadline := time.Now().Add(2 * time.Second)
	for s.count("GET /qualityprofile") == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if got := s.count("GET /qualityprofile"); got != 1 {
		t.Fatalf("%d upstream requests for %d callers", got, n)
	}
	for i := range results {
		if len(results[i]) != 2 {
			t.Fatalf("caller %d: %v", i, results[i])
		}
	}
	results[0][0].Name = "changed"
	if results[1][0].Name == "changed" {
		t.Fatal("callers share a decoded value")
	}
	again, _ := c.QualityProfiles(context.Background())
	if again[0].Name == "changed" {
		t.Fatal("the cache hands out a shared value")
	}
}

func TestSharedFailureGoesToEveryWaiter(t *testing.T) {
	quickRetry(t)
	release := make(chan struct{})
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.WriteHeader(500)
	})
	c := cachedClient(t, s.URL, &clock{t: time.Unix(1_700_000_000, 0)})
	errs := make([]error, 5)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = c.QualityProfiles(context.Background())
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	for i, err := range errs {
		var se *Error
		if !errors.As(err, &se) || se.Status != 500 {
			t.Errorf("waiter %d: %v", i, err)
		}
	}
	if got := s.count("GET /qualityprofile"); got != 1 {
		t.Fatalf("%d upstream requests", got)
	}
}

func TestWaiterLeavesWhenItsContextEnds(t *testing.T) {
	release := make(chan struct{})
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		okProfiles(w, r)
	})
	c := cachedClient(t, s.URL, &clock{t: time.Unix(1_700_000_000, 0)})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.QualityProfiles(ctx); err == nil {
		t.Fatal("no error")
	}
	close(release)
	// The shared request still finishes and fills the cache.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.cache.mu.Lock()
		n := len(c.cache.entries)
		c.cache.mu.Unlock()
		if n == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the shared request did not store its body")
}

// A GET that started before a write must not store its (older) body after it.
func TestStaleStoreAfterWriteRefused(t *testing.T) {
	var version atomic.Int32
	version.Store(1)
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			v := version.Load() // read before the answer is held back
			if v == 1 {
				started <- struct{}{}
				<-release
			}
			w.Write([]byte(`[{"id":` + string(rune('0'+v)) + `,"name":"v"}]`))
		default:
			version.Store(2)
			w.Write([]byte(`{}`))
		}
	})
	c := cachedClient(t, s.URL, &clock{t: time.Unix(1_700_000_000, 0)})
	ctx := context.Background()
	first := make(chan []QualityProfile, 1)
	go func() { p, _ := c.QualityProfiles(ctx); first <- p }()
	<-started
	if err := c.do(ctx, http.MethodPost, "/something", nil, nil, nil, RequestTimeout); err != nil {
		t.Fatal(err)
	}
	// A caller after the write does not join the old request.
	got, err := c.QualityProfiles(ctx)
	if err != nil || len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("after the write: %v %v", got, err)
	}
	close(release)
	<-first
	time.Sleep(30 * time.Millisecond)
	// The old body must not have replaced the fresh one.
	got, _ = c.QualityProfiles(ctx)
	if len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("stale body stored: %v", got)
	}
	if n := s.count("GET /qualityprofile"); n != 2 {
		t.Fatalf("%d GETs", n)
	}
}

func TestCacheIsBounded(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`[]`)) })
	c := cachedClient(t, s.URL, &clock{t: time.Unix(1_700_000_000, 0)})
	for i := 0; i < maxCacheEntries+20; i++ {
		c.LookupSeries(context.Background(), "term "+strings.Repeat("x", i))
	}
	c.cache.mu.Lock()
	n := len(c.cache.entries)
	_, oldest := c.cache.entries[lookupKey("term ")]
	_, newest := c.cache.entries[lookupKey("term "+strings.Repeat("x", maxCacheEntries+19))]
	c.cache.mu.Unlock()
	if n != maxCacheEntries || oldest || !newest {
		t.Fatalf("entries %d, oldest kept %v, newest kept %v", n, oldest, newest)
	}
}

func TestNoCache(t *testing.T) {
	s := newStub(t, okProfiles)
	c, err := New(Config{URL: s.URL, APIKey: "k", Log: slog.New(slog.DiscardHandler), NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	c.QualityProfiles(context.Background())
	c.QualityProfiles(context.Background())
	if n := s.count("GET /qualityprofile"); n != 2 {
		t.Fatalf("%d requests", n)
	}
}

func TestLookupTimeoutIsMarkedAndKeyScrubbed(t *testing.T) {
	quickRetry(t)
	old := LookupTimeout
	LookupTimeout = 100 * time.Millisecond
	defer func() { LookupTimeout = old }()
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	key := "k" + "ey-" + "abc123"
	c, err := New(Config{URL: s.URL, APIKey: key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.LookupSeries(context.Background(), "Moon")
	var se *Error
	if !errors.As(err, &se) || !se.Timeout || strings.Contains(err.Error(), key) {
		t.Fatalf("err = %v", err)
	}
	// The failure is not cached.
	if _, err := c.LookupSeries(context.Background(), "Moon"); err == nil {
		t.Fatal("no error")
	}
	if n := s.total(); n != 2 {
		t.Fatalf("%d requests", n)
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
