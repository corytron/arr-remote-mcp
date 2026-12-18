package sonarr

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The cache machinery is tested in internal/arr. These tests pin which
// lifetime each Sonarr read uses, the lookup key and the lookup timeout.

func TestCacheTTLs(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`[]`)) })
	clk := &clock{t: time.Unix(1_700_000_000, 0)}
	c := cachedClient(t, s.URL, clk)
	ctx := context.Background()
	calls := map[string]struct {
		ttl time.Duration
		fn  func()
	}{
		"/qualityprofile":    {CacheStatic, func() { c.QualityProfiles(ctx) }},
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
		// Just inside the ttl it is still served from the cache.
		clk.add(tc.ttl - time.Second)
		tc.fn()
		if n := s.count("GET " + path); n != 1 {
			t.Errorf("%s: %d requests just inside its ttl", path, n)
		}
		clk.add(2 * time.Second)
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
