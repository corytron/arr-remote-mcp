package profilarr

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

func newClient(t *testing.T, url, key string) *Client {
	t.Helper()
	c, err := New(Config{URL: url, APIKey: key, Log: slog.New(slog.DiscardHandler), NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// noLeak fails when the marshalled values hold the fake's leak marker, which
// sits in every address, credential and git user field the client must not
// return.
func noLeak(t *testing.T, what string, vs ...any) {
	t.Helper()
	b, err := json.Marshal(vs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToUpper(string(b)), fake.ProfilarrLeakMarker) {
		t.Fatalf("%s leaks: %s", what, b)
	}
}

func TestNewSetsAppAndValidates(t *testing.T) {
	for _, u := range []string{"", "ftp://h", "http://", "http://u:p@h", "http://h/?a=1"} {
		if _, err := New(Config{URL: u, APIKey: "k"}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if _, err := New(Config{URL: "http://h:6868"}); err == nil {
		t.Error("empty key accepted")
	}
	c, err := New(Config{URL: "http://h:6868", APIKey: "k", App: "other", APIPath: "/api/v3"})
	if err != nil || c.App() != App || App != "profilarr" {
		t.Fatalf("app %q err %v", c.App(), err)
	}
}

func TestLinkUsesStatusAndAPIPath(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	l := c.CheckLink(context.Background())
	if !l.Checked || !l.Reachable || l.Version != "2.3.1" || l.LastOK.IsZero() {
		t.Fatalf("link %+v", l)
	}
	if got := f.Seen(); !reflect.DeepEqual(got, []string{"GET /api/v1/status"}) {
		t.Fatalf("seen %v", got)
	}

	bad := newClient(t, f.URL, "wrong")
	if l := bad.CheckLink(context.Background()); l.Reachable || l.Err != KindUnauthorized {
		t.Fatalf("wrong key: %+v", l)
	}
	f.SetDown(true)
	if l := c.CheckLink(context.Background()); l.Reachable || l.Err != KindBadResponse {
		t.Fatalf("down: %+v", l)
	}
}

func TestRefusesOtherMajor(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	for _, v := range []string{"1.4.0", "3.0.0", "", "dev"} {
		f.Set(func(s *fake.Profilarr) { s.Version = v })
		if l := c.CheckLink(context.Background()); l.Reachable || l.Err != KindBadResponse {
			t.Errorf("%q: link %+v", v, l)
		}
		_, err := c.Status(context.Background())
		if !IsUnsupportedVersion(err) || !strings.Contains(err.Error(), "2.x") {
			t.Errorf("%q: status error %v", v, err)
		}
		if _, err := c.Overview(context.Background()); !IsUnsupportedVersion(err) {
			t.Errorf("%q: overview error %v", v, err)
		}
	}
	f.Set(func(s *fake.Profilarr) { s.Version = "v2.0.0-beta" })
	if _, err := c.Status(context.Background()); err != nil {
		t.Fatalf("v2 prefix: %v", err)
	}
	for in, want := range map[string]int{"2.3.1": 2, "v10.1": 10, " 1.x": 1, "x": -1, "": -1} {
		if got := Major(in); got != want {
			t.Errorf("Major(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestOldServerWithoutStatusRoute(t *testing.T) {
	// A 1.x server has no /api/v1/status: the answer is a 404.
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	_, err := c.Status(context.Background())
	if KindOf(err) != KindNotFound || !strings.Contains(err.Error(), "not Profilarr 2.x") {
		t.Fatalf("error %v", err)
	}
	if l := c.CheckLink(context.Background()); l.Reachable || l.Err != KindNotFound {
		t.Fatalf("link %+v", l)
	}
}

func TestKeyHeaderAndURLBase(t *testing.T) {
	var path, key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, key = r.URL.Path, r.Header.Get("X-Api-Key")
		w.Write([]byte(`{"version":"2.3.1"}`))
	}))
	defer srv.Close()
	c, err := New(Config{URL: srv.URL + "/profilarr/", APIKey: "k-1", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if l := c.CheckLink(context.Background()); !l.Reachable {
		t.Fatalf("link %+v", l)
	}
	if path != "/profilarr/api/v1/status" || key != "k-1" {
		t.Fatalf("path %q key %q", path, key)
	}
}

func TestGarbageDownAndUnauthorized(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	ctx := context.Background()
	f.Set(func(s *fake.Profilarr) { s.Garbage = true })
	if _, err := c.Status(ctx); KindOf(err) != KindBadResponse {
		t.Fatalf("garbage: %v", err)
	}
	f.Set(func(s *fake.Profilarr) { s.Garbage = false })
	f.SetDown(true)
	if _, err := c.Databases(ctx); KindOf(err) != KindBadResponse {
		t.Fatalf("down: %v", err)
	}
	f.SetDown(false)
	bad := newClient(t, f.URL, "wrong")
	if _, err := bad.Databases(ctx); KindOf(err) != KindUnauthorized {
		t.Fatalf("wrong key: %v", err)
	}
	if _, err := bad.SyncDatabase(ctx, 1); KindOf(err) != KindUnauthorized {
		t.Fatalf("wrong key sync: %v", err)
	}
	if len(f.Writes()) != 0 {
		t.Fatalf("writes %v", f.Writes())
	}
}

// setRetryWait is in read_test.go.
func TestStatusCacheAndGetRetry(t *testing.T) {
	// A status read is cached; a failed GET is retried once; a sync is not.
	var gets, posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if gets.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"version":"2.3.1"}`))
	}))
	defer srv.Close()
	setRetryWait(t)
	c, err := New(Config{URL: srv.URL, APIKey: "k", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for range 3 {
		if _, err := c.Status(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if gets.Load() != 2 {
		t.Fatalf("GETs %d, want 2 (one retried failure, one cached read)", gets.Load())
	}
	if _, err := c.SyncDatabase(ctx, 1); err == nil {
		t.Fatal("503 on sync accepted")
	}
	if posts.Load() != 1 {
		t.Fatalf("sync sent %d times, want 1", posts.Load())
	}
}
