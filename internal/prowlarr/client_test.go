package prowlarr

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/arr"
	"github.com/corytron/arr-remote-mcp/test/fake"
)

func newClient(t *testing.T, url, key string) *Client {
	t.Helper()
	c, err := New(Config{URL: url, APIKey: key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// noLeak fails when the marshalled values hold the fake's leak marker, which
// sits in every link, setting and host row the client must not return.
func noLeak(t *testing.T, what string, vs ...any) {
	t.Helper()
	b, err := json.Marshal(vs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), fake.ProwlarrLeakMarker) {
		t.Fatalf("%s leaks a link, host or setting: %s", what, b)
	}
}

func TestNewSetsAppAndValidates(t *testing.T) {
	for _, u := range []string{"", "ftp://h", "http://", "http://u:p@h", "http://h/?a=1", "http://h/#f"} {
		if _, err := New(Config{URL: u, APIKey: "k"}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if _, err := New(Config{URL: "http://h:9696"}); err == nil {
		t.Error("empty key accepted")
	}
	c, err := New(Config{URL: "http://h:9696", APIKey: "k", App: "other", APIPath: "/api/v3"})
	if err != nil || c.App() != App || App != "prowlarr" {
		t.Fatalf("app %q err %v", c.App(), err)
	}
}

func TestLinkAndStatus(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	l := c.CheckLink(context.Background())
	if !l.Checked || !l.Reachable || l.Version != "3.2.0.5840" || l.Branch != "develop" || l.LastOK.IsZero() {
		t.Fatalf("link %+v", l)
	}
	st, err := c.SystemStatus(context.Background())
	if err != nil || st.AppName != "Prowlarr" {
		t.Fatalf("status %+v %v", st, err)
	}
	f.SetDown(true)
	if l := c.CheckLink(context.Background()); l.Reachable || l.Err != KindBadResponse || l.Version != "3.2.0.5840" {
		t.Fatalf("down link %+v", l)
	}
	bad := newClient(t, f.URL, "wrong")
	f.SetDown(false)
	if l := bad.CheckLink(context.Background()); l.Reachable || l.Err != KindUnauthorized {
		t.Fatalf("wrong key link %+v", l)
	}
	_, err = bad.Health(context.Background())
	if arr.AppOf(err) != "prowlarr" || KindOf(err) != KindUnauthorized {
		t.Fatalf("error does not name the app: %v", err)
	}
}

func TestURLBaseAPIPathAndKeyHeader(t *testing.T) {
	var gotPath, gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("X-Api-Key")
		w.Write([]byte(`{"version":"3.2"}`))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL+"/prowlarr/", "k-123")
	if _, err := c.SystemStatus(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/prowlarr/api/v1/system/status" || gotKey != "k-123" {
		t.Fatalf("path %q key %q", gotPath, gotKey)
	}
}

func TestGarbageAndMissing(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	f.Set(func(s *fake.Prowlarr) { s.Garbage = true })
	if _, err := c.Health(context.Background()); KindOf(err) != KindBadResponse {
		t.Fatalf("garbage: %v", err)
	}
	f.Set(func(s *fake.Prowlarr) { s.Garbage = false })
	if _, err := c.IndexerByID(context.Background(), 999); KindOf(err) != KindNotFound {
		t.Fatalf("missing indexer: %v", err)
	}
	if _, err := c.CommandByID(context.Background(), 999); KindOf(err) != KindNotFound {
		t.Fatalf("missing command: %v", err)
	}
}

// The search is never sent twice (it queries outside indexers); a plain read
// is (design §4).
func TestRetryRules(t *testing.T) {
	old := arr.RetryWait
	arr.RetryWait = time.Millisecond
	defer func() { arr.RetryWait = old }()
	var health, search atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/health":
			health.Add(1)
		case "/api/v1/search":
			search.Add(1)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	if _, err := c.Health(context.Background()); err == nil || health.Load() != 2 {
		t.Fatalf("health: %v after %d calls", err, health.Load())
	}
	if _, err := c.Search(context.Background(), SearchQuery{Query: "show"}); err == nil || search.Load() != 1 {
		t.Fatalf("search: %v after %d calls", err, search.Load())
	}
}

// The search has its own budget, longer than a plain read's.
func TestSearchTimeout(t *testing.T) {
	old := SearchTimeout
	SearchTimeout = 150 * time.Millisecond
	defer func() { SearchTimeout = old }()
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	f.Set(func(s *fake.Prowlarr) { s.Slow = 2 * time.Second })
	_, err := c.Search(context.Background(), SearchQuery{Query: "show"})
	var e *Error
	if err == nil || KindOf(err) != KindUnreachable || !asError(err, &e) || !e.Timeout {
		t.Fatalf("slow search: %v", err)
	}
	if SearchTimeout >= RequestTimeout || old <= RequestTimeout {
		t.Fatalf("search budget %v is not longer than a read's %v", old, RequestTimeout)
	}
}

func asError(err error, out **Error) bool {
	e, ok := err.(*Error)
	*out = e
	return ok
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }
