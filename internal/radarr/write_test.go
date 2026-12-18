package radarr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

func newFake(t *testing.T) (*fake.Radarr, *Client) {
	t.Helper()
	f := fake.NewRadarr()
	t.Cleanup(f.Close)
	return f, newClient(t, f.URL, fake.RadarrKey)
}

// sameJSON fails unless the recorded body equals want, as JSON values.
func sameJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("recorded body %q: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
}

// wantWrite asserts the n-th write the fake saw. query is the raw query as
// url.Values.Encode sorts it.
func wantWrite(t *testing.T, f *fake.Radarr, n int, method, path, query, body string) fake.Posted {
	t.Helper()
	w := f.Writes()
	if len(w) <= n {
		t.Fatalf("write %d: only %d writes: %+v", n, len(w), w)
	}
	p := w[n]
	if p.Method != method || p.Path != "/api/v3"+path || p.Query != query {
		t.Fatalf("write %d = %s %s ?%s, want %s /api/v3%s ?%s", n, p.Method, p.Path, p.Query, method, path, query)
	}
	if body == "*" { // the caller checks the body
	} else if body == "" {
		if len(p.Body) != 0 {
			t.Fatalf("write %d has a body: %s", n, p.Body)
		}
	} else {
		sameJSON(t, p.Body, body)
	}
	return p
}

func TestAddMovieSendsTheLookupObjectWithTheChoices(t *testing.T) {
	f, c := newFake(t)
	m, err := c.AddMovie(context.Background(), AddMovieRequest{TmdbID: 800010, QualityProfileID: 2, RootFolderPath: "/movies/",
		Monitored: true, MinimumAvailability: "inCinemas", Monitor: MonitorMovieOnly, SearchForMovie: true})
	if err != nil || m.ID != 10 || m.Title != "Night Market" || !m.Monitored || m.MinimumAvailability != "inCinemas" || m.QualityProfileID != 2 {
		t.Fatalf("added %+v %v", m, err)
	}
	if !f.HasMovie(10) {
		t.Fatal("the movie is not in the library")
	}
	seen := f.Seen()
	if len(seen) != 2 || seen[0] != "GET /api/v3/movie/lookup/tmdb" || seen[1] != "POST /api/v3/movie" {
		t.Fatalf("requests %v", seen)
	}
	p := wantWrite(t, f, 0, http.MethodPost, "/movie", "", "*")
	var body map[string]json.RawMessage
	if err := json.Unmarshal(p.Body, &body); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"tmdbId": "800010", "title": `"Night Market"`, "id": "0", "qualityProfileId": "2", "rootFolderPath": `"/movies/"`,
		"monitored": "true", "minimumAvailability": `"inCinemas"`, "tags": "[]",
		"addOptions": `{"monitor":"movieOnly","searchForMovie":true,"addMethod":"manual"}`} {
		if k == "addOptions" {
			sameJSON(t, body[k], want)
		} else if string(body[k]) != want {
			t.Errorf("%s = %s, want %s", k, body[k], want)
		}
	}
	if _, ok := body["path"]; ok {
		t.Error("a path was sent")
	}
	if !strings.Contains(string(p.Body), "poster") {
		t.Error("the lookup object's own fields were dropped")
	}
}

func TestAddMovieMonitorNoneLeavesItUnmonitored(t *testing.T) {
	f, c := newFake(t)
	m, err := c.AddMovie(context.Background(), AddMovieRequest{TmdbID: 800090, QualityProfileID: 1, RootFolderPath: "/movies/",
		Monitored: true, MinimumAvailability: "released", Monitor: MonitorNone})
	if err != nil || m.Monitored {
		t.Fatalf("added %+v %v", m, err)
	}
	var body struct {
		AddOptions struct{ Monitor string }
	}
	_ = json.Unmarshal(f.Writes()[0].Body, &body)
	if body.AddOptions.Monitor != "none" {
		t.Fatalf("body %s", f.Writes()[0].Body)
	}
	// The collection's movie keeps its collection, so the preview agrees.
	if p, err := c.LookupByTMDB(context.Background(), 800090); err != nil || !p.InLibrary || p.Collection != "Lighthouse Collection" {
		t.Fatalf("after the add %+v %v", p, err)
	}
}

func TestAddMovieRefusals(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	ok := AddMovieRequest{TmdbID: 800010, QualityProfileID: 1, RootFolderPath: "/movies/", Monitored: true, MinimumAvailability: "released", Monitor: MonitorMovieOnly}

	dup := ok
	dup.TmdbID = 800001 // already in the library
	_, err := c.AddMovie(ctx, dup)
	var ae *Error
	if KindOf(err) != KindRejected || !asError(err, &ae) || len(ae.Messages) == 0 || !strings.Contains(ae.Messages[0], "already been added") {
		t.Fatalf("duplicate: %v", err)
	}
	bad := ok
	bad.MinimumAvailability = "soon"
	if _, err := c.AddMovie(ctx, bad); KindOf(err) != KindRejected {
		t.Fatalf("bad enum: %v", err)
	}
	bad = ok
	bad.QualityProfileID = 99
	if _, err := c.AddMovie(ctx, bad); KindOf(err) != KindRejected {
		t.Fatalf("bad profile: %v", err)
	}
	if f.HasMovie(10) {
		t.Fatal("a refused add changed the library")
	}
	nWrites := len(f.Writes())

	// These never reach Radarr as a POST.
	coll := ok
	coll.Monitor = "movieAndCollection"
	if _, err := c.AddMovie(ctx, coll); err == nil {
		t.Fatal("movieAndCollection accepted")
	}
	none := ok
	none.TmdbID = 999999
	if _, err := c.AddMovie(ctx, none); KindOf(err) != KindNotFound {
		t.Fatalf("unknown tmdb id: %v", err)
	}
	for _, r := range []AddMovieRequest{{TmdbID: 0, QualityProfileID: 1, RootFolderPath: "/m", Monitor: MonitorNone}, {TmdbID: 800010, Monitor: MonitorNone}} {
		if _, err := c.AddMovie(ctx, r); err == nil {
			t.Errorf("%+v accepted", r)
		}
	}
	if len(f.Writes()) != nWrites {
		t.Fatalf("writes after local refusals: %+v", f.Writes()[nWrites:])
	}
}

func asError(err error, out **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*out = e
	}
	return ok
}

func TestLookupByTMDB(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	for _, tc := range []struct {
		id   int
		want MoviePreview
	}{
		{800010, MoviePreview{TmdbID: 800010, Title: "Night Market", Year: 2024, Status: "released", Folder: "Night Market (2024)"}},
		{800090, MoviePreview{TmdbID: 800090, Title: "Lighthouse Letters III", Year: 2027, Status: "released", Collection: "Lighthouse Collection", Folder: "Lighthouse Letters III (2027)"}},
		{800001, MoviePreview{TmdbID: 800001, Title: "The Lighthouse Letters", Year: 2019, Status: "released", InLibrary: true, MovieID: 1, Collection: "Lighthouse Collection"}},
	} {
		got, err := c.LookupByTMDB(ctx, tc.id)
		if err != nil || got != tc.want {
			t.Errorf("%d: %+v %v, want %+v", tc.id, got, err, tc.want)
		}
		noLeak(t, "preview", got)
	}
	if _, err := c.LookupByTMDB(ctx, 999999); KindOf(err) != KindNotFound {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := c.LookupByTMDB(ctx, 0); err == nil {
		t.Fatal("zero id accepted")
	}
	if len(f.Writes()) != 0 {
		t.Fatalf("a lookup wrote: %+v", f.Writes())
	}
}

func TestDeleteMovie(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	if err := c.DeleteMovie(ctx, 7, true, false); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 0, http.MethodDelete, "/movie/7", "addImportExclusion=false&deleteFiles=true", "")
	if f.HasMovie(7) {
		t.Fatal("not deleted")
	}
	if err := c.DeleteMovie(ctx, 6, false, true); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 1, http.MethodDelete, "/movie/6", "addImportExclusion=true&deleteFiles=false", "")
	if err := c.DeleteMovie(ctx, 7, false, false); KindOf(err) != KindNotFound {
		t.Fatalf("second delete: %v", err)
	}
	if err := c.DeleteMovie(ctx, 0, false, false); err == nil {
		t.Fatal("id 0 accepted")
	}
	if len(f.Writes()) != 3 {
		t.Fatalf("writes %+v", f.Writes())
	}
}

func TestPostCommandAllowlist(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	cmd, err := c.PostCommand(ctx, map[string]any{"name": "MoviesSearch", "movieIds": []int{4, 5}})
	if err != nil || cmd.ID != 704 || cmd.Name != "MoviesSearch" || cmd.Status != "queued" {
		t.Fatalf("command %+v %v", cmd, err)
	}
	wantWrite(t, f, 0, http.MethodPost, "/command", "", `{"name":"MoviesSearch","movieIds":[4,5]}`)
	for _, name := range []string{"RefreshMovie", "RescanMovie", "RssSync", "DownloadedMoviesScan", "RefreshMonitoredDownloads", "CheckHealth", "ManualImport", "RenameFiles"} {
		if _, err := c.PostCommand(ctx, map[string]any{"name": name}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	n := len(f.Writes())
	for _, name := range []string{"MissingMoviesSearch", "CutoffUnmetMoviesSearch", "Restart", "Shutdown", "Backup", "ResetApiKey", "ClearBlocklist",
		"ApplicationUpdate", "RenameMovie", "MoveMovie", "ImportListSync", ""} {
		if _, err := c.PostCommand(ctx, map[string]any{"name": name}); err != ErrCommandNotAllowed {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := c.PostCommand(ctx, map[string]any{"movieIds": []int{1}}); err != ErrCommandNotAllowed {
		t.Errorf("no name: %v", err)
	}
	if len(f.Writes()) != n {
		t.Fatalf("a refused command was sent: %+v", f.Writes()[n:])
	}
	if len(AllowedCommands) != 9 {
		t.Fatalf("allowlist has %d names", len(AllowedCommands))
	}
}

func TestReprocessChangesNothing(t *testing.T) {
	f, c := newFake(t)
	items := []ReprocessItem{
		{Path: "/downloads/manual/Copper.Hill.2018.mkv", MovieID: 6, Quality: &QualityModel{Quality: Quality{ID: 3, Name: "WEBDL-1080p"}}, Languages: []Language{{ID: 1, Name: "English"}}, ReleaseGroup: "EXAMPLE", DownloadID: "d1", IndexerFlags: 0},
		{Path: "/downloads/manual/Nothing.mkv", MovieID: 0, Languages: []Language{}},
	}
	out, err := c.Reprocess(context.Background(), items)
	if err != nil || len(out) != 2 {
		t.Fatalf("%+v %v", out, err)
	}
	if out[0].Movie == nil || out[0].Movie.ID != 6 || len(out[0].Rejections) != 0 || out[0].Quality.Quality.Name != "WEBDL-1080p" || out[0].ReleaseGroup != "EXAMPLE" {
		t.Fatalf("first %+v", out[0])
	}
	if out[1].Movie != nil || len(out[1].Rejections) != 1 || out[1].Rejections[0].Reason != "Unknown Movie" {
		t.Fatalf("second %+v", out[1])
	}
	noLeak(t, "reprocess", out)
	wantWrite(t, f, 0, http.MethodPost, "/manualimport", "", `[
	 {"path":"/downloads/manual/Copper.Hill.2018.mkv","movieId":6,"quality":{"quality":{"id":3,"name":"WEBDL-1080p"},"revision":{"version":0,"real":0,"isRepack":false}},
	  "languages":[{"id":1,"name":"English"}],"releaseGroup":"EXAMPLE","downloadId":"d1","indexerFlags":0},
	 {"path":"/downloads/manual/Nothing.mkv","movieId":0,"languages":[],"releaseGroup":"","indexerFlags":0}]`)
	if len(f.Writes()) != 1 || !f.HasMovie(6) {
		t.Fatal("reprocess changed something")
	}
}

// Quality marshals its optional fields with omitempty; the body above has
// none of them, which is what Radarr's resource needs.

func TestWritesAndLiveSearchesAreNeverRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, fake.RadarrKey)
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"command":   func() error { _, err := c.PostCommand(ctx, map[string]any{"name": "RssSync"}); return err },
		"delete":    func() error { return c.DeleteMovie(ctx, 1, false, false) },
		"grab":      func() error { return c.GrabRelease(ctx, "g", 1) },
		"release":   func() error { _, err := c.SearchReleasesForMovie(ctx, 1); return err },
		"remove":    func() error { return c.RemoveQueueRecords(ctx, []int{1}, false, false, false) },
		"failed":    func() error { return c.MarkHistoryFailed(ctx, 1) },
		"blocklist": func() error { return c.DeleteBlocklistRow(ctx, 1) },
		"editor":    func() error { return c.SetMoviesMonitored(ctx, []int{1}, true) },
		"reprocess": func() error { _, err := c.Reprocess(ctx, []ReprocessItem{{Path: "/x", MovieID: 1}}); return err },
	} {
		calls.Store(0)
		if err := call(); err == nil || calls.Load() != 1 {
			t.Errorf("%s: err %v after %d calls", name, err, calls.Load())
		}
	}
}
