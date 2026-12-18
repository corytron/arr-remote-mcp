package bazarr

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/arr"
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

func newFake(t *testing.T) (*fake.Bazarr, *Client) {
	t.Helper()
	f := fake.NewBazarr()
	t.Cleanup(f.Close)
	return f, newClient(t, f.URL, fake.BazarrKey)
}

// noLeak fails when the marshalled values hold the fake's leak marker, which
// sits in every poster, video path, folder and setting the client must not
// return.
func noLeak(t *testing.T, what string, vs ...any) {
	t.Helper()
	b, err := json.Marshal(vs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), fake.BazarrLeakMarker) {
		t.Fatalf("%s leaks a path, image or setting: %s", what, b)
	}
}

func TestNewSetsAppAndValidates(t *testing.T) {
	for _, u := range []string{"", "ftp://h", "http://", "http://u:p@h", "http://h/?a=1", "http://h/#f"} {
		if _, err := New(Config{URL: u, APIKey: "k"}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if _, err := New(Config{URL: "http://h:6767"}); err == nil {
		t.Error("empty key accepted")
	}
	c, err := New(Config{URL: "http://h:6767", APIKey: "k", App: "other", APIPath: "/api/v3"})
	if err != nil || c.App() != App || App != "bazarr" {
		t.Fatalf("app %q err %v", c.App(), err)
	}
}

func TestLinkAndStatus(t *testing.T) {
	f := fake.NewBazarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.BazarrKey)
	l := c.CheckLink(context.Background())
	if !l.Checked || !l.Reachable || l.Version != "1.6.3" || l.LastOK.IsZero() {
		t.Fatalf("link %+v", l)
	}
	st, err := c.Status(context.Background())
	if err != nil || st.Version != "1.6.3" || st.TimeZone != fake.BazarrZone || st.SonarrVersion == "" || st.RadarrVersion == "" {
		t.Fatalf("status %+v %v", st, err)
	}
	if want := time.Unix(1797400000, 0).UTC(); !st.StartTime.Equal(want) {
		t.Fatalf("start time %v", st.StartTime)
	}
	noLeak(t, "status", st)
	f.SetDown(true)
	if l := c.CheckLink(context.Background()); l.Reachable || l.Err != KindBadResponse || l.Version != "1.6.3" {
		t.Fatalf("down link %+v", l)
	}
	f.SetDown(false)
	bad := newClient(t, f.URL, "wrong")
	if l := bad.CheckLink(context.Background()); l.Reachable || l.Err != KindUnauthorized {
		t.Fatalf("wrong key link %+v", l)
	}
	_, err = bad.Health(context.Background())
	if arr.AppOf(err) != "bazarr" || KindOf(err) != KindUnauthorized {
		t.Fatalf("error does not name the app: %v", err)
	}
	// The link check read the status route and nothing else.
	for _, r := range f.Seen() {
		if r != "GET /api/system/status" && r != "GET /api/system/health" {
			t.Errorf("unexpected request %q", r)
		}
	}
}

func TestURLBaseAndKeyHeader(t *testing.T) {
	var gotPath, gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("X-API-KEY")
		w.Write([]byte(`{"data":{"bazarr_version":"1.0"}}`))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL+"/bazarr/", "k-123")
	if l := c.CheckLink(context.Background()); !l.Reachable || l.Version != "1.0" {
		t.Fatalf("link %+v", l)
	}
	if gotPath != "/bazarr/api/system/status" || gotKey != "k-123" {
		t.Fatalf("path %q key %q", gotPath, gotKey)
	}
}

// Bazarr's errors are plain text with a status.
func TestPlainTextErrors(t *testing.T) {
	var status atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Series directory not found. Path mapping issue?", int(status.Load()))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	for _, tc := range []struct {
		status int
		kind   Kind
	}{{400, KindRejected}, {404, KindNotFound}, {409, KindRejected}, {500, KindBadResponse}, {401, KindUnauthorized}} {
		status.Store(int32(tc.status))
		err := c.SearchMissingSeries(context.Background(), 1)
		var e *Error
		if KindOf(err) != tc.kind || !asError(err, &e) || e.Status != tc.status || e.App != App {
			t.Errorf("status %d: %v", tc.status, err)
		}
		if tc.status == 400 && (len(e.Messages) != 1 || !strings.Contains(e.Messages[0], "Path mapping")) {
			t.Errorf("400 messages %v", e.Messages)
		}
	}
}

func asError(err error, e **Error) bool {
	if x, ok := err.(*Error); ok {
		*e = x
		return true
	}
	return false
}

func TestGarbageAndDown(t *testing.T) {
	f, c := newFake(t)
	f.Set(func(s *fake.Bazarr) { s.Garbage = true })
	if _, err := c.Badges(context.Background()); KindOf(err) != KindBadResponse {
		t.Fatalf("garbage: %v", err)
	}
	if _, err := c.Health(context.Background()); KindOf(err) != KindBadResponse {
		t.Fatalf("garbage health: %v", err)
	}
	f.Set(func(s *fake.Bazarr) { s.Garbage = false })
	f.SetDown(true)
	if _, err := c.WantedMovies(context.Background(), 0, 10); KindOf(err) != KindBadResponse {
		t.Fatalf("down: %v", err)
	}
}

// A plain read is sent twice on a 503; a write never is (design §4).
func TestRetryRules(t *testing.T) {
	old := arr.RetryWait
	arr.RetryWait = time.Millisecond
	defer func() { arr.RetryWait = old }()
	var reads, writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			reads.Add(1)
		} else {
			writes.Add(1)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	if _, err := c.Health(context.Background()); err == nil || reads.Load() != 2 {
		t.Fatalf("health: %v after %d calls", err, reads.Load())
	}
	if err := c.SearchMissingMovie(context.Background(), 3); err == nil || writes.Load() != 1 {
		t.Fatalf("write: %v after %d calls", err, writes.Load())
	}
	if err := c.DownloadMovieSubtitle(context.Background(), 3, "en", false, false); err == nil || writes.Load() != 2 {
		t.Fatalf("write: %v after %d calls", err, writes.Load())
	}
}

// The client has no method for the routes this app never gets: its source
// holds no string for them, nor the actions that cannot be sent.
func TestSourceNamesNoForbiddenRoute(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	forbidden := []string{"/system/settings", `"/system"`, "/system/account", "/system/logs", "/system/backups", "/files", "/plex", "/jellyfin", "/webhooks",
		`"/subtitles"`, `"/subtitles/`, "/blacklist", "/providers/episodes", "/providers/movies", "/system/tasks", "/history/stats", "/system/announcements", "/system/releases",
		"search-wanted", "scan-disk", `"sync"`, "reset", `"translate"`, "http.MethodDelete", "http.MethodPut", "length=-1", `"-1"`}
	comment := regexp.MustCompile(`(?m)^\s*//.*$`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		src := comment.ReplaceAllString(string(b), "")
		for _, bad := range forbidden {
			if strings.Contains(src, bad) {
				t.Errorf("%s names %q", f, bad)
			}
		}
	}
}
