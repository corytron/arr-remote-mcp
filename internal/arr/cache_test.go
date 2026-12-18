package arr

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newClock() *clock { return &clock{t: time.Unix(1_700_000_000, 0)} }

func cachedClient(t *testing.T, url string, clk *clock) *Client {
	t.Helper()
	c, err := New(Config{App: "sonarr", NoRetry: []string{"/release", "/manualimport"}, URL: url, APIKey: "k", Log: slog.New(slog.DiscardHandler), Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const profilesBody = `[{"id":1,"name":"Any"},{"id":2,"name":"HD"}]`

const profilesTTL = 5 * time.Minute

type profile struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func okProfiles(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(profilesBody)) }

// profiles is a cached read of /qualityprofile.
func profiles(ctx context.Context, c *Client) ([]profile, error) {
	var out []profile
	err := c.GetCached(ctx, profilesTTL, "/qualityprofile", nil, &out)
	return out, err
}

func TestCacheHitAndExpiry(t *testing.T) {
	s := newStub(t, okProfiles)
	clk := newClock()
	c := cachedClient(t, s.URL, clk)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		got, err := profiles(ctx, c)
		if err != nil || len(got) != 2 {
			t.Fatalf("%v %v", got, err)
		}
	}
	if n := s.count("GET /qualityprofile"); n != 1 {
		t.Fatalf("%d requests inside the ttl", n)
	}
	clk.add(profilesTTL - time.Second)
	profiles(ctx, c)
	if n := s.count("GET /qualityprofile"); n != 1 {
		t.Fatalf("%d requests just inside the ttl", n)
	}
	clk.add(2 * time.Second)
	profiles(ctx, c)
	if n := s.count("GET /qualityprofile"); n != 2 {
		t.Fatalf("%d requests after expiry", n)
	}
}

// A ttl of 0 makes GetCached a plain get.
func TestZeroTTLIsNotCached(t *testing.T) {
	s := newStub(t, okProfiles)
	c := cachedClient(t, s.URL, newClock())
	var out []profile
	for i := 0; i < 2; i++ {
		if err := c.GetCached(context.Background(), 0, "/qualityprofile", nil, &out); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.count("GET /qualityprofile"); n != 2 {
		t.Fatalf("%d requests", n)
	}
}

// The query string is part of the default cache key.
func TestCacheKeyIncludesQuery(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`[]`)) })
	c := cachedClient(t, s.URL, newClock())
	var out []any
	for _, term := range []string{"a", "b", "a", "b"} {
		if err := c.GetCached(context.Background(), time.Minute, "/q", url.Values{"term": {term}}, &out); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.count("GET /q"); n != 2 {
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
	c := cachedClient(t, s.URL, newClock())
	if _, err := profiles(context.Background(), c); err == nil {
		t.Fatal("no error")
	}
	bad.Store(false)
	if got, err := profiles(context.Background(), c); err != nil || len(got) != 2 {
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
	c := cachedClient(t, s.URL, newClock())
	ctx := context.Background()
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		profiles(ctx, c)
		profiles(ctx, c)
		before := s.count("GET /qualityprofile")
		if err := c.Do(ctx, m, "/something", nil, nil, nil, RequestTimeout); err != nil {
			t.Fatal(err)
		}
		profiles(ctx, c)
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
	c := cachedClient(t, s.URL, newClock())
	const n = 10
	results := make([][]profile, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := profiles(context.Background(), c)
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
	again, _ := profiles(context.Background(), c)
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
	c := cachedClient(t, s.URL, newClock())
	errs := make([]error, 5)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = profiles(context.Background(), c)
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
	c := cachedClient(t, s.URL, newClock())
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := profiles(ctx, c); err == nil {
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
	c := cachedClient(t, s.URL, newClock())
	ctx := context.Background()
	first := make(chan []profile, 1)
	go func() { p, _ := profiles(ctx, c); first <- p }()
	<-started
	if err := c.Do(ctx, http.MethodPost, "/something", nil, nil, nil, RequestTimeout); err != nil {
		t.Fatal(err)
	}
	// A caller after the write does not join the old request.
	got, err := profiles(ctx, c)
	if err != nil || len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("after the write: %v %v", got, err)
	}
	close(release)
	<-first
	time.Sleep(30 * time.Millisecond)
	// The old body must not have replaced the fresh one.
	got, _ = profiles(ctx, c)
	if len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("stale body stored: %v", got)
	}
	if n := s.count("GET /qualityprofile"); n != 2 {
		t.Fatalf("%d GETs", n)
	}
}

func TestCacheIsBounded(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`[]`)) })
	c := cachedClient(t, s.URL, newClock())
	key := func(i int) string { return "/item?n=" + strconv.Itoa(i) }
	for i := 0; i < maxCacheEntries+20; i++ {
		var out []any
		if err := c.GetCached(context.Background(), time.Minute, "/item", url.Values{"n": {strconv.Itoa(i)}}, &out); err != nil {
			t.Fatal(err)
		}
	}
	c.cache.mu.Lock()
	n := len(c.cache.entries)
	_, oldest := c.cache.entries[key(0)]
	_, newest := c.cache.entries[key(maxCacheEntries+19)]
	c.cache.mu.Unlock()
	if n != maxCacheEntries || oldest || !newest {
		t.Fatalf("entries %d, oldest kept %v, newest kept %v", n, oldest, newest)
	}
}

func TestNoCache(t *testing.T) {
	s := newStub(t, okProfiles)
	c, err := New(Config{App: "sonarr", URL: s.URL, APIKey: "k", Log: slog.New(slog.DiscardHandler), NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	profiles(context.Background(), c)
	profiles(context.Background(), c)
	if n := s.count("GET /qualityprofile"); n != 2 {
		t.Fatalf("%d requests", n)
	}
}

// The key and the timeout are the caller's with GetCachedAs; a timeout is
// marked, the key is scrubbed from the text and the failure is not cached.
func TestCachedTimeoutIsMarkedAndKeyScrubbed(t *testing.T) {
	quickRetry(t)
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	key := "k" + "ey-" + "abc123"
	c, err := New(Config{App: "sonarr", URL: s.URL, APIKey: key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	var out []any
	get := func() error {
		return c.GetCachedAs(context.Background(), time.Minute, 100*time.Millisecond, "/slow?k", "/slow", nil, &out)
	}
	err = get()
	var se *Error
	if !errors.As(err, &se) || !se.Timeout || strings.Contains(err.Error(), key) {
		t.Fatalf("err = %v", err)
	}
	if err := get(); err == nil {
		t.Fatal("no error")
	}
	if n := s.total(); n != 2 {
		t.Fatalf("%d requests", n)
	}
}

// A transport failure's detail is logged: it names the route and never the
// query string, which can hold what the user searched for.
func TestTransportErrorHasNoQuery(t *testing.T) {
	quickRetry(t)
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	c, err := New(Config{App: "prowlarr", NoRetry: []string{"/search"}, URL: s.URL, APIKey: "k", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	q := map[string][]string{"query": {"what-the-user-typed"}}
	err = c.Do(context.Background(), http.MethodGet, "/search", q, nil, new([]any), 50*time.Millisecond)
	var se *Error
	if !errors.As(err, &se) || !se.Timeout {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "what-the-user-typed") || strings.Contains(se.Detail, "query=") || !strings.Contains(se.Detail, "GET /search") {
		t.Fatalf("detail = %q", se.Detail)
	}
}

// A write whose caller leaves while it is in flight still runs to its
// answer: the app may already have taken it. A read is still given up.
func TestWriteOutlivesItsCaller(t *testing.T) {
	quickRetry(t)
	release := make(chan struct{})
	s := newStub(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"id":1}`))
		case <-r.Context().Done():
		}
	})
	c, err := New(Config{App: "sonarr", URL: s.URL, APIKey: "k", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		before := s.total()
		go func() { done <- c.Do(ctx, method, "/command", nil, nil, nil, 5*time.Second) }()
		for start := time.Now(); s.total() == before; time.Sleep(time.Millisecond) {
			if time.Since(start) > 5*time.Second {
				t.Fatalf("%s: never reached the app", method)
			}
		}
		cancel()
		if method == http.MethodGet {
			if err := <-done; err == nil {
				t.Fatal("a read went on after its caller left")
			}
			continue
		}
		select {
		case err := <-done:
			t.Fatalf("the write was given up when its caller left: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("the write: %v", err)
		}
	}
	// A caller that had already left sends nothing.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	before := s.total()
	err = c.Do(gone, http.MethodPost, "/command", nil, nil, nil, 5*time.Second)
	if KindOf(err) != KindUnreachable || s.total() != before {
		t.Fatalf("a write after its caller left: %v, %d requests", err, s.total()-before)
	}
}
