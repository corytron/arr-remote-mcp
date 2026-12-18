package radarr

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
// sits in every link, image and setting the client must not return.
func noLeak(t *testing.T, what string, vs ...any) {
	t.Helper()
	b, err := json.Marshal(vs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), fake.RadarrLeakMarker) {
		t.Fatalf("%s leaks a link, image or setting: %s", what, b)
	}
}

func TestNewSetsAppAndValidates(t *testing.T) {
	for _, u := range []string{"", "ftp://h", "http://", "http://u:p@h", "http://h/?a=1", "http://h/#f"} {
		if _, err := New(Config{URL: u, APIKey: "k"}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if _, err := New(Config{URL: "http://h:7878"}); err == nil {
		t.Error("empty key accepted")
	}
	c, err := New(Config{URL: "http://h:7878", APIKey: "k", App: "other", APIPath: "/api/v1"})
	if err != nil || c.App() != App || App != "radarr" {
		t.Fatalf("app %q err %v", c.App(), err)
	}
}

func TestLinkAndStatus(t *testing.T) {
	f := fake.NewRadarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.RadarrKey)
	l := c.CheckLink(context.Background())
	if !l.Checked || !l.Reachable || l.Version != "7.1.1.11035" || l.Branch != "develop" || l.LastOK.IsZero() {
		t.Fatalf("link %+v", l)
	}
	st, err := c.SystemStatus(context.Background())
	if err != nil || st.AppName != "Radarr" {
		t.Fatalf("status %+v %v", st, err)
	}
	f.SetDown(true)
	if l := c.CheckLink(context.Background()); l.Reachable || l.Err != KindBadResponse || l.Version != "7.1.1.11035" {
		t.Fatalf("down link %+v", l)
	}
	bad := newClient(t, f.URL, "wrong")
	f.SetDown(false)
	if l := bad.CheckLink(context.Background()); l.Reachable || l.Err != KindUnauthorized {
		t.Fatalf("wrong key link %+v", l)
	}
	_, err = bad.Health(context.Background())
	if arr.AppOf(err) != "radarr" || KindOf(err) != KindUnauthorized {
		t.Fatalf("error does not name the app: %v", err)
	}
}

func TestURLBaseAndKeyHeader(t *testing.T) {
	var gotPath, gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("X-Api-Key")
		w.Write([]byte(`{"version":"7.0"}`))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL+"/radarr/", "k-123")
	if _, err := c.SystemStatus(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/radarr/api/v3/system/status" || gotKey != "k-123" {
		t.Fatalf("path %q key %q", gotPath, gotKey)
	}
}

func TestGarbageAndDown(t *testing.T) {
	f := fake.NewRadarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.RadarrKey)
	f.Set(func(s *fake.Radarr) { s.Garbage = true })
	if _, err := c.Health(context.Background()); KindOf(err) != KindBadResponse {
		t.Fatalf("garbage: %v", err)
	}
	f.Set(func(s *fake.Radarr) { s.Garbage = false })
	if _, err := c.MovieByID(context.Background(), 999); KindOf(err) != KindNotFound {
		t.Fatalf("missing movie: %v", err)
	}
}

// The folder scan is never sent twice; a plain read is (design §4).
func TestRetryRules(t *testing.T) {
	old := arr.RetryWait
	arr.RetryWait = time.Millisecond
	defer func() { arr.RetryWait = old }()
	var health, scan atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/health":
			health.Add(1)
		case "/api/v3/manualimport":
			scan.Add(1)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	if _, err := c.Health(context.Background()); err == nil || health.Load() != 2 {
		t.Fatalf("health: %v after %d calls", err, health.Load())
	}
	if _, err := c.ImportCandidates(context.Background(), "x", ""); err == nil || scan.Load() != 1 {
		t.Fatalf("manualimport: %v after %d calls", err, scan.Load())
	}
}

func marshalString(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}
