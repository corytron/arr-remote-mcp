package radarr

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

func setup(t *testing.T) (*fake.Radarr, *Client) {
	t.Helper()
	f := fake.NewRadarr()
	t.Cleanup(f.Close)
	return f, newClient(t, f.URL, fake.RadarrKey)
}

func ids(ms []MovieSummary) []int {
	var out []int
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}

func TestHealthProvidersAndStatic(t *testing.T) {
	_, c := setup(t)
	ctx := context.Background()
	var all []any

	h, err := c.Health(ctx)
	if err != nil || len(h) != 2 || h[0].Source != "IndexerStatusCheck" || h[0].Type != "warning" {
		t.Fatalf("health: %v %+v", err, h)
	}
	all = append(all, h)

	dc, err := c.Providers(ctx, DownloadClients)
	if err != nil || len(dc) != 2 || dc[0].Name != "Grabber" || dc[0].Protocol != "usenet" || dc[0].Enable == nil || !*dc[0].Enable ||
		*dc[1].Enable || dc[1].Priority != 2 || !slices.Equal(dc[1].Tags, []int{1}) {
		t.Fatalf("download clients: %v %+v", err, dc)
	}
	ix, err := c.Providers(ctx, Indexers)
	if err != nil || len(ix) != 2 || ix[0].Implementation != "Newznab" || ix[1].EnableAutomaticSearch == nil || *ix[1].EnableAutomaticSearch ||
		ix[0].EnableRss == nil || !*ix[0].EnableRss || ix[0].Priority != 25 {
		t.Fatalf("indexers: %v %+v", err, ix)
	}
	il, err := c.Providers(ctx, ImportLists)
	if err != nil || len(il) != 1 || il[0].Enabled == nil || !*il[0].Enabled || il[0].EnableAuto == nil || *il[0].EnableAuto {
		t.Fatalf("import lists: %v %+v", err, il)
	}
	nt, err := c.Providers(ctx, Notifications)
	if err != nil || len(nt) != 1 || nt[0].Name != "Phone" || nt[0].Implementation != "Pushover" {
		t.Fatalf("notifications: %v %+v", err, nt)
	}
	if _, err := c.Providers(ctx, "system/backup"); err == nil {
		t.Fatal("unknown provider kind accepted")
	}
	all = append(all, dc, ix, il, nt)

	rf, err := c.RootFolders(ctx)
	if err != nil || len(rf) != 1 || rf[0].Path != "/movies/" || !rf[0].Accessible || len(rf[0].UnmappedFolders) != 1 || rf[0].UnmappedFolders[0].Name != "Old Film" {
		t.Fatalf("root folders: %v %+v", err, rf)
	}
	ds, err := c.DiskSpace(ctx)
	if err != nil || len(ds) != 2 || ds[1].Label != "media" || ds[1].TotalSpace != 4398046511104 {
		t.Fatalf("disk space: %v %+v", err, ds)
	}
	all = append(all, rf, ds)
	noLeak(t, "health, providers, folders", all...)
}

func TestQualityProfilesAndDefinitions(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	p, err := c.QualityProfiles(ctx)
	if err != nil || len(p) != 2 {
		t.Fatalf("profiles: %v %+v", err, p)
	}
	if p[0].Language == nil || p[0].Language.ID != -1 || p[0].Language.Name != "Any" || p[1].Language.Name != "Original" ||
		p[0].MinUpgradeFormatScore != 1 || p[0].Cutoff != 7 || len(p[0].Items) != 3 || len(p[0].Items[1].Items) != 2 || !p[0].Items[1].Allowed {
		t.Fatalf("profile 1: %+v", p[0])
	}
	if len(p[0].FormatItems) != 3 || p[0].FormatItems[0] != (FormatItem{Format: 1, Name: "Example Format A", Score: 100}) || p[0].FormatItems[1].Score != -50 {
		t.Fatalf("format items: %+v", p[0].FormatItems)
	}
	d, err := c.QualityDefinitions(ctx)
	if err != nil || len(d) != 5 || d[3].Title != "Bluray-1080p" || d[3].MaxSize != nil || d[3].PreferredSize != nil || d[2].MaxSize == nil || *d[2].MaxSize != 258 {
		t.Fatalf("definitions: %v %+v", err, d)
	}
	// Static answers are cached.
	c.QualityProfiles(ctx)
	c.QualityDefinitions(ctx)
	if n := f.Count("GET /api/v3/qualityprofile"); n != 1 {
		t.Fatalf("profiles fetched %d times", n)
	}
}

func TestMovieListIsCachedAndTrimmed(t *testing.T) {
	f := fake.NewRadarr()
	defer f.Close()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	c, err := New(Config{URL: f.URL, APIKey: fake.RadarrKey, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	all, err := c.AllMovies(ctx)
	if err != nil || len(all) != 9 {
		t.Fatalf("movies: %v %d", err, len(all))
	}
	m := all[0]
	if m.ID != 1 || m.Title != "The Lighthouse Letters" || m.Year != 2019 || m.TmdbID != 800001 || m.ImdbID != "tt9000001" || m.Status != "released" || !m.Monitored ||
		m.MinimumAvailability != "released" || !m.HasFile || m.SizeOnDisk != 8589934592 || m.QualityProfileID != 1 || m.Collection == nil || m.Collection.TmdbID != 7001 ||
		m.DigitalRelease != "2019-08-01T00:00:00Z" || m.File == nil || m.File.Quality.Quality.Name != "Bluray-1080p" || m.File.ReleaseGroup != "EXAMPLE" || m.File.CustomFormatScore != 120 {
		t.Fatalf("movie 1: %+v", m)
	}
	// Null dates are "unknown", a null hasFile is false, tags are ints.
	if m5 := all[4]; m5.InCinemas != "" || m5.PhysicalRelease != "" || m5.HasFile || m5.File != nil || m5.MinimumAvailability != "tba" || m5.Monitored {
		t.Fatalf("movie 5: %+v", m5)
	}
	if !slices.Equal(all[2].Tags, []int{1}) || all[2].File == nil || !all[2].File.QualityCutoffNotMet || all[2].File.Edition != "Extended" {
		t.Fatalf("movie 3: %+v", all[2])
	}
	avail := map[string]bool{}
	for _, x := range all {
		avail[x.MinimumAvailability] = true
	}
	for _, want := range []string{"tba", "announced", "inCinemas", "released"} {
		if !avail[want] {
			t.Errorf("minimumAvailability %q not seen", want)
		}
	}
	noLeak(t, "movie list", all)

	// One upstream read serves every call inside the time to live ...
	c.AllMovies(ctx)
	now = now.Add(CacheMovieList - time.Second)
	c.AllMovies(ctx)
	if n := f.Count("GET /api/v3/movie"); n != 1 {
		t.Fatalf("list read %d times inside the TTL", n)
	}
	// ... and one more after it.
	now = now.Add(2 * time.Second)
	c.AllMovies(ctx)
	if n := f.Count("GET /api/v3/movie"); n != 2 {
		t.Fatalf("list read %d times after the TTL", n)
	}
}

func TestMovieByID(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	m, err := c.MovieByID(ctx, 1)
	if err != nil || m.Title != "The Lighthouse Letters" || m.Overview == "" || m.Studio != "Example Pictures" || m.Runtime != 112 || m.Genres[0] != "Drama" ||
		len(m.AlternateTitles) != 1 || m.AlternateTitles[0].Title != "Letters from the Lighthouse" || m.OriginalLanguage == nil || m.OriginalLanguage.Name != "English" {
		t.Fatalf("movie: %v %+v", err, m)
	}
	if m.InCinemas != "2019-05-01T00:00:00Z" || m.DigitalRelease == "" || m.PhysicalRelease == "" || m.ReleaseDate == "" {
		t.Fatalf("release dates: %+v", m.MovieSummary)
	}
	if m.File == nil || m.File.MediaInfo == nil || m.File.MediaInfo.VideoCodec != "x265" || m.File.MediaInfo.AudioLanguages != "eng/fre" || m.File.MediaInfo.AudioStreamCount != 2 ||
		m.File.Size != 8589934592 || m.File.SceneName == "" || m.File.Quality.Quality.ID != 7 {
		t.Fatalf("file: %+v", m.File)
	}
	noLeak(t, "movie", m)
	if _, err := c.MovieByID(ctx, 99); KindOf(err) != KindNotFound {
		t.Fatalf("missing: %v", err)
	}
	// A movie without a file has none.
	if m4, err := c.MovieByID(ctx, 4); err != nil || m4.File != nil || m4.HasFile {
		t.Fatalf("movie 4: %v %+v", err, m4)
	}
	if n := f.Count("GET /api/v3/movie/1"); n != 1 {
		t.Fatalf("by-id requests: %d", n)
	}
}

func TestLookupMovie(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	l, err := c.LookupMovie(ctx, "tmdb:800010")
	if err != nil || len(l) != 1 || l[0].ID != 0 || l[0].Title != "Night Market" || l[0].Folder != "Night Market (2024)" || l[0].TmdbID != 800010 || l[0].Studio != "Example Pictures" {
		t.Fatalf("lookup: %v %+v", err, l)
	}
	noLeak(t, "lookup", l)
	// The same term, in another case and with spaces, is one request.
	if _, err := c.LookupMovie(ctx, "  TMDB:800010 "); err != nil {
		t.Fatal(err)
	}
	if n := f.Count("GET /api/v3/movie/lookup"); n != 1 {
		t.Fatalf("lookup read %d times", n)
	}
	// A movie in the library has its id.
	if in, err := c.LookupMovie(ctx, "tmdb:800001"); err != nil || len(in) != 1 || in[0].ID != 1 {
		t.Fatalf("library lookup: %v %+v", err, in)
	}
	if none, err := c.LookupMovie(ctx, "no such film"); err != nil || len(none) != 0 {
		t.Fatalf("empty lookup: %v %+v", err, none)
	}
}

func TestCollections(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	cs, err := c.Collections(ctx)
	if err != nil || len(cs) != 2 {
		t.Fatalf("collections: %v %+v", err, cs)
	}
	a, b := cs[0], cs[1]
	if a.Title != "Lighthouse Collection" || a.TmdbID != 7001 || !a.Monitored || a.MovieCount != 3 || a.InLibrary != 2 || a.MissingMovies != 1 ||
		len(a.Movies) != 3 || !a.Movies[0].IsExisting || a.Movies[2].IsExisting || a.Movies[2].Title != "Lighthouse Letters III" {
		t.Fatalf("collection 1: %+v", a)
	}
	if b.Monitored || b.MovieCount != 3 || b.InLibrary != 1 || b.MissingMovies != 2 || b.QualityProfileID != 2 {
		t.Fatalf("collection 2: %+v", b)
	}
	noLeak(t, "collections", cs)
	c.Collections(ctx)
	if n := f.Count("GET /api/v3/collection"); n != 1 {
		t.Fatalf("collections read %d times", n)
	}
}

func TestQueueAndStuckImports(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	q, err := c.Queue(ctx)
	if err != nil || q.TotalRecords != 5 || len(q.Records) != 5 {
		t.Fatalf("queue: %v %+v", err, q)
	}
	byID := map[int]QueueItem{}
	for _, r := range q.Records {
		byID[r.ID] = r
	}
	if r := byID[601]; r.MovieID == nil || *r.MovieID != 4 || r.Movie == nil || r.Movie.Title != "Desert Radio" || r.TrackedDownloadState != "downloading" ||
		r.Status != "downloading" || r.Sizeleft != 1073741824 || r.Quality.Quality.Name != "WEBDL-1080p" || r.Indexer != "Indexer One" || r.TimeLeft != "00:10:00" {
		t.Fatalf("downloading: %+v", r)
	}
	blocked := byID[602]
	if blocked.TrackedDownloadState != "importBlocked" || blocked.TrackedDownloadStatus != "warning" || blocked.DownloadID != fake.RadarrDLBlocked || blocked.Movie == nil ||
		blocked.Movie.ID != 8 || len(blocked.StatusMessages) != 1 || !strings.Contains(blocked.StatusMessages[0].Messages[0], "Manual Import") {
		t.Fatalf("blocked: %+v", blocked)
	}
	// An unknown movie: no id, no movie, a pending import with two messages.
	pend := byID[603]
	if pend.MovieID != nil || pend.Movie != nil || pend.TrackedDownloadState != "importPending" || len(pend.StatusMessages) != 2 || pend.StatusMessages[0].Messages[0] != "Unknown Movie" {
		t.Fatalf("pending: %+v", pend)
	}
	if fl := byID[604]; fl.TrackedDownloadState != "failedPending" || fl.TrackedDownloadStatus != "error" || fl.ErrorMessage != "Repair failed" {
		t.Fatalf("failed: %+v", fl)
	}
	// A delayed grab has no download id and no tracked state.
	if d := byID[605]; d.DownloadID != "" || d.TrackedDownloadState != "" || d.Status != "delay" {
		t.Fatalf("delay: %+v", d)
	}
	wantQuery := "GET /api/v3/queue?includeMovie=true&includeUnknownMovieItems=true&page=1&pageSize=500&sortDirection=descending&sortKey=added"
	if got := f.QueriesSeen(); !slices.Contains(got, wantQuery) {
		t.Fatalf("queue query not as expected: %v", got)
	}
	noLeak(t, "queue", q)

	st, err := c.QueueStatus(ctx)
	if err != nil || st.TotalCount != 5 || st.UnknownCount != 1 || !st.Errors || !st.Warnings || !st.UnknownWarnings || st.UnknownErrors {
		t.Fatalf("queue status: %v %+v", err, st)
	}
}

func TestImportCandidates(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	cands, err := c.ImportCandidates(ctx, fake.RadarrDLBlocked, "")
	if err != nil || len(cands) != 1 || cands[0].Movie == nil || cands[0].Movie.ID != 8 || cands[0].Movie.Title != "Tidewater Run" || len(cands[0].Rejections) != 0 ||
		cands[0].Quality.Quality.Name != "WEBDL-2160p" || cands[0].ReleaseGroup != "EXAMPLE" || cands[0].DownloadID != fake.RadarrDLBlocked {
		t.Fatalf("blocked candidates: %v %+v", err, cands)
	}
	pend, err := c.ImportCandidates(ctx, fake.RadarrDLPending, "")
	if err != nil || len(pend) != 2 || pend[0].Movie != nil || len(pend[0].Rejections) != 1 || pend[0].Rejections[0] != (Rejection{Reason: "Unknown Movie", Type: "permanent"}) ||
		len(pend[1].Rejections) != 2 || pend[1].Rejections[1].Reason != "Sample" {
		t.Fatalf("pending candidates: %v %+v", err, pend)
	}
	byFolder, err := c.ImportCandidates(ctx, "", "/downloads/manual")
	if err != nil || len(byFolder) != 1 || byFolder[0].Movie == nil || byFolder[0].Movie.ID != 6 {
		t.Fatalf("folder candidates: %v %+v", err, byFolder)
	}
	if _, err := c.ImportCandidates(ctx, "", ""); err == nil {
		t.Fatal("no key accepted")
	}
	if _, err := c.ImportCandidates(ctx, "a", "b"); err == nil {
		t.Fatal("both keys accepted")
	}
	if got := f.QueriesSeen(); !slices.Contains(got, "GET /api/v3/manualimport?downloadId="+fake.RadarrDLBlocked+"&filterExistingFiles=true") {
		t.Fatalf("manualimport query: %v", got)
	}
	noLeak(t, "candidates", cands, pend, byFolder)
}

func TestCommands(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	cmds, err := c.Commands(ctx)
	if err != nil || len(cmds) != 3 || cmds[0].Name != "RssSync" || cmds[0].Status != "completed" || cmds[0].Result != "successful" || cmds[0].Duration == "" {
		t.Fatalf("commands: %v %+v", err, cmds)
	}
	// The body (it can hold paths) is not a field.
	if b, _ := marshalString(cmds[2]); strings.Contains(b, "hidden") {
		t.Fatalf("command body decoded: %s", b)
	}
	var seen []string
	for range 3 {
		cmd, err := c.CommandByID(ctx, 703)
		if err != nil || cmd.ID != 703 || cmd.Name != "RescanMovie" {
			t.Fatalf("command 703: %v %+v", err, cmd)
		}
		seen = append(seen, cmd.Status)
	}
	if !slices.Equal(seen, []string{"started", "completed", "completed"}) {
		t.Fatalf("command progress: %v", seen)
	}
	if _, err := c.CommandByID(ctx, 999); KindOf(err) != KindNotFound {
		t.Fatalf("missing command: %v", err)
	}
	f.FinishCommands()
}

func TestCalendar(t *testing.T) {
	_, c := setup(t)
	ctx := context.Background()
	rows, err := c.Calendar(ctx, "2026-12-14T00:00:00Z", "2026-12-28T00:00:00Z", false)
	// Desert Radio (cinema 12-18), Tidewater Run (digital 12-20), Paper Moons (physical 12-22, with a file).
	if err != nil || !slices.Equal(ids(rows), []int{3, 4, 8}) {
		t.Fatalf("calendar: %v %v", err, ids(rows))
	}
	if rows[0].File == nil || rows[0].File.Quality.Quality.Name != "WEBDL-720p" || rows[0].PhysicalRelease != "2026-12-22T00:00:00Z" || rows[1].File != nil || rows[1].InCinemas != "2026-12-18T00:00:00Z" {
		t.Fatalf("calendar rows: %+v", rows)
	}
	noLeak(t, "calendar", rows)
	// An unmonitored movie only when asked.
	rows, err = c.Calendar(ctx, "2023-09-01T00:00:00Z", "2023-09-30T00:00:00Z", false)
	if err != nil || len(rows) != 0 {
		t.Fatalf("monitored only: %v %v", err, ids(rows))
	}
	rows, err = c.Calendar(ctx, "2023-09-01T00:00:00Z", "2023-09-30T00:00:00Z", true)
	if err != nil || !slices.Equal(ids(rows), []int{7}) {
		t.Fatalf("with unmonitored: %v %v", err, ids(rows))
	}
	if _, err := c.Calendar(ctx, "x", "y", false); KindOf(err) != KindRejected {
		t.Fatalf("bad window: %v", err)
	}
}

func TestWanted(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	p, err := c.Wanted(ctx, false, 1, 10, "", "")
	// Missing, monitored, no file; by title: Desert Radio, Lighthouse Letters II, Tidewater Run.
	if err != nil || p.TotalRecords != 3 || !slices.Equal(ids(p.Records), []int{4, 2, 8}) || p.Records[0].File != nil {
		t.Fatalf("missing: %v %+v", err, p)
	}
	p, err = c.Wanted(ctx, false, 1, 10, "title", "descending")
	if err != nil || !slices.Equal(ids(p.Records), []int{8, 2, 4}) {
		t.Fatalf("missing descending: %v %v", err, ids(p.Records))
	}
	p, err = c.Wanted(ctx, false, 2, 2, "year", "ascending")
	if err != nil || p.Page != 2 || p.PageSize != 2 || p.TotalRecords != 3 || len(p.Records) != 1 || p.Records[0].ID != 8 {
		t.Fatalf("missing page 2: %v %+v", err, p)
	}
	p, err = c.Wanted(ctx, true, 1, 10, "year", "ascending")
	if err != nil || p.TotalRecords != 2 || !slices.Equal(ids(p.Records), []int{9, 3}) {
		t.Fatalf("cutoff: %v %+v", err, p)
	}
	// The sort key is ours: a made-up one never reaches Radarr.
	before := len(f.Seen())
	for _, bad := range []string{"movieMetadata.sortTitle", "made.up", "title;drop"} {
		if _, err := c.Wanted(ctx, false, 1, 10, bad, ""); err == nil {
			t.Errorf("sort key %q accepted", bad)
		}
	}
	if _, err := c.Wanted(ctx, false, 1, 10, "title", "sideways"); err == nil {
		t.Error("sort direction accepted")
	}
	if len(f.Seen()) != before {
		t.Fatalf("a rejected call sent a request: %v", f.Seen()[before:])
	}
	// Every name maps to a key the fake orders by (Radarr takes the long form).
	for _, k := range WantedSortKeys() {
		if _, err := c.Wanted(ctx, false, 1, 5, k, "ascending"); err != nil {
			t.Errorf("sort key %q: %v", k, err)
		}
	}
	got := f.QueriesSeen()
	if !slices.Contains(got, "GET /api/v3/wanted/missing?monitored=true&page=1&pageSize=10&sortDirection=ascending&sortKey=movieMetadata.sortTitle") {
		t.Fatalf("wanted query: %v", got)
	}
	// Page and size are clamped.
	if p, err := c.Wanted(ctx, false, -3, 100000, "title", ""); err != nil || p.Page != 1 || p.PageSize != MaxPageSize {
		t.Fatalf("clamp: %v %+v", err, p)
	}
	noLeak(t, "wanted", p)
}

func TestWantedTotals(t *testing.T) {
	f, c := setup(t)
	m, cu, err := c.WantedTotals(context.Background())
	if err != nil || m != 3 || cu != 2 {
		t.Fatalf("totals: %v %d %d", err, m, cu)
	}
	got := f.QueriesSeen()
	if !slices.Contains(got, "GET /api/v3/wanted/missing?monitored=true&page=1&pageSize=1") || !slices.Contains(got, "GET /api/v3/wanted/cutoff?monitored=true&page=1&pageSize=1") {
		t.Fatalf("totals queries: %v", got)
	}
}

func TestHistory(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	all, err := c.History(ctx, HistoryQuery{Size: 50})
	if err != nil || all.TotalRecords != 11 || len(all.Records) != 11 || all.Records[0].ID != 9 || all.Records[0].Date < all.Records[1].Date {
		t.Fatalf("history: %v total %d", err, all.TotalRecords)
	}
	noLeak(t, "history", all) // download, info and guid links are dropped

	// The event type goes as its number; two names are a union.
	ev, err := c.History(ctx, HistoryQuery{EventTypes: []string{"grabbed", "downloadFailed"}, Size: 50})
	if err != nil || ev.TotalRecords != 6 {
		t.Fatalf("event filter: %v %d", err, ev.TotalRecords)
	}
	for _, r := range ev.Records {
		if r.EventType != "grabbed" && r.EventType != "downloadFailed" {
			t.Fatalf("event %q in a grabbed+failed answer", r.EventType)
		}
	}
	want := "GET /api/v3/history?eventType=1&eventType=4&includeMovie=true&page=1&pageSize=50&sortDirection=descending&sortKey=date"
	if !slices.Contains(f.QueriesSeen(), want) {
		t.Fatalf("history query: %v", f.QueriesSeen())
	}
	for _, name := range HistoryEventNames() {
		if _, err := c.History(ctx, HistoryQuery{EventTypes: []string{name}, Size: 5}); err != nil {
			t.Errorf("event %s: %v", name, err)
		}
	}
	before := len(f.Seen())
	if _, err := c.History(ctx, HistoryQuery{EventTypes: []string{"imported"}}); err == nil {
		t.Fatal("unknown event name accepted")
	}
	if len(f.Seen()) != before {
		t.Fatal("an unknown event name sent a request")
	}

	mv, err := c.History(ctx, HistoryQuery{MovieID: 1, Size: 50})
	if err != nil || mv.TotalRecords != 3 {
		t.Fatalf("movie filter: %v %d", err, mv.TotalRecords)
	}
	for _, r := range mv.Records {
		if r.MovieID != 1 || r.Movie == nil || r.Movie.Title != "The Lighthouse Letters" {
			t.Fatalf("record of another movie: %+v", r)
		}
	}
	dl, err := c.History(ctx, HistoryQuery{DownloadID: "RDL_m1", Size: 50})
	if err != nil || dl.TotalRecords != 2 {
		t.Fatalf("download filter: %v %d", err, dl.TotalRecords)
	}
	// Paging: newest first, then the next page.
	p1, _ := c.History(ctx, HistoryQuery{Page: 1, Size: 4})
	p3, err := c.History(ctx, HistoryQuery{Page: 3, Size: 4})
	if err != nil || len(p1.Records) != 4 || p3.Page != 3 || len(p3.Records) != 3 || p3.TotalRecords != 11 {
		t.Fatalf("paging: %v %+v", err, p3)
	}

	// The allowlisted data: names and paths yes, links no; a number is text.
	var grabbed, imported, failed, deleted HistoryRecord
	for _, r := range all.Records {
		switch r.ID {
		case 1:
			grabbed = r
		case 2:
			imported = r
		case 6:
			failed = r
		case 7:
			deleted = r
		}
	}
	if grabbed.Data.Indexer != "Indexer One" || grabbed.Data.DownloadClient != "Grabber" || grabbed.Data.Protocol != "usenet" || grabbed.Data.ReleaseGroup != "EXAMPLE" || grabbed.Data.MovieMatchType != "Title" {
		t.Fatalf("grabbed data: %+v", grabbed.Data)
	}
	if imported.Data.ImportedPath != "/movies/The Lighthouse Letters (2019)/The Lighthouse Letters (2019).mkv" || imported.Data.Size != "8589934592" || imported.Data.CustomFormatScore != "120" || imported.Data.DroppedPath == "" {
		t.Fatalf("imported data: %+v", imported.Data)
	}
	if failed.Data.Message != "Download failed: par2 repair failed" || deleted.Data.Reason != "Manual" || failed.EventType != "downloadFailed" || deleted.EventType != "movieFileDeleted" {
		t.Fatalf("failed or deleted: %+v %+v", failed, deleted)
	}
	if grabbed.Quality.Quality.Name != "Bluray-1080p" || grabbed.DownloadID != "RDL_m1" || grabbed.SourceTitle == "" {
		t.Fatalf("grabbed: %+v", grabbed)
	}
}

func TestBlocklist(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	b, err := c.Blocklist(ctx, 0, 1, 50)
	if err != nil || b.TotalRecords != 3 || len(b.Records) != 3 || b.Records[0].ID != 2 {
		t.Fatalf("blocklist: %v %+v", err, b)
	}
	r := b.Records[0]
	if r.MovieID != 9 || r.Movie == nil || r.Movie.Title != "Harvest Signals" || r.Indexer != "Indexer Two" || r.Protocol != "torrent" || r.Message != "Manually blocklisted" || r.Quality.Quality.Name != "TELESYNC" {
		t.Fatalf("record: %+v", r)
	}
	one, err := c.Blocklist(ctx, 2, 1, 50)
	if err != nil || one.TotalRecords != 1 || one.Records[0].SourceTitle != "Lighthouse.Letters.II.2022.720p" {
		t.Fatalf("movie filter: %v %+v", err, one)
	}
	p2, err := c.Blocklist(ctx, 0, 2, 2)
	if err != nil || p2.Page != 2 || len(p2.Records) != 1 {
		t.Fatalf("page 2: %v %+v", err, p2)
	}
	if !slices.Contains(f.QueriesSeen(), "GET /api/v3/blocklist?movieIds=2&page=1&pageSize=50&sortDirection=descending&sortKey=date") {
		t.Fatalf("blocklist query: %v", f.QueriesSeen())
	}
	noLeak(t, "blocklist", b, one, p2)
}

func TestParse(t *testing.T) {
	_, c := setup(t)
	ctx := context.Background()
	r, err := c.Parse(ctx, "Paper.Moons.2024.Extended.2160p.WEB-DL-EXAMPLE")
	if err != nil || r.ParsedMovieInfo == nil || r.Movie == nil || r.Movie.ID != 3 || r.Movie.Title != "Paper Moons" || r.ParsedMovieInfo.Year != 2024 ||
		r.ParsedMovieInfo.Edition != "Extended" || r.ParsedMovieInfo.ReleaseGroup != "EXAMPLE" || r.ParsedMovieInfo.Quality.Quality.Name != "WEBDL-2160p" ||
		r.ParsedMovieInfo.TmdbID != 800003 || len(r.ParsedMovieInfo.MovieTitles) != 1 || len(r.ParsedMovieInfo.Languages) != 1 {
		t.Fatalf("parse: %v %+v", err, r)
	}
	noLeak(t, "parse", r)
	// Nothing in the library matches: the parse stands, `movie` is nil.
	u, err := c.Parse(ctx, "Unknown.Film.1999.720p.HDTV-GRP")
	if err != nil || u.Movie != nil || u.ParsedMovieInfo == nil || u.ParsedMovieInfo.Year != 1999 || u.ParsedMovieInfo.ReleaseGroup != "GRP" || u.ParsedMovieInfo.Quality.Quality.Name != "HDTV-720p" {
		t.Fatalf("unknown parse: %v %+v", err, u)
	}
	if _, err := c.Parse(ctx, " "); KindOf(err) != KindRejected {
		t.Fatalf("empty title: %v", err)
	}
}

// Nothing in this step writes, and the routes the design leaves out are
// never read (multi-app.md §6).
func TestOnlyReadsAndNoForbiddenRoutes(t *testing.T) {
	f, c := setup(t)
	ctx := context.Background()
	c.CheckLink(ctx)
	c.Health(ctx)
	for _, k := range []string{DownloadClients, Indexers, ImportLists, Notifications} {
		c.Providers(ctx, k)
	}
	c.RootFolders(ctx)
	c.DiskSpace(ctx)
	c.QualityProfiles(ctx)
	c.QualityDefinitions(ctx)
	c.Queue(ctx)
	c.QueueStatus(ctx)
	c.ImportCandidates(ctx, fake.RadarrDLBlocked, "")
	c.Commands(ctx)
	c.CommandByID(ctx, 701)
	c.Calendar(ctx, "2026-12-14T00:00:00Z", "2026-12-28T00:00:00Z", true)
	c.Wanted(ctx, true, 1, 10, "title", "")
	c.WantedTotals(ctx)
	c.History(ctx, HistoryQuery{Size: 5})
	c.Blocklist(ctx, 0, 1, 5)
	c.Parse(ctx, "Paper.Moons.2024.1080p")
	c.AllMovies(ctx)
	c.MovieByID(ctx, 1)
	c.LookupMovie(ctx, "orbit")
	c.Collections(ctx)

	seen := f.Seen()
	if len(seen) < 25 {
		t.Fatalf("only %d requests: %v", len(seen), seen)
	}
	for _, r := range seen {
		if !strings.HasPrefix(r, "GET /api/v3/") {
			t.Errorf("not a read: %s", r)
		}
		for _, bad := range []string{"/customformat", "/config/host", "/system/routes", "/release", "/backup", "/log"} {
			if strings.Contains(r, bad) {
				t.Errorf("forbidden route called: %s", r)
			}
		}
	}
	if w := f.Writes(); len(w) != 0 {
		t.Fatalf("writes: %+v", w)
	}
	// A write to a route the fake does not serve is refused, and Writes sees it.
	if err := c.Do(ctx, http.MethodPost, "/config/host", nil, map[string]any{"name": "x"}, nil, RequestTimeout); err == nil || len(f.Writes()) != 1 {
		t.Fatalf("write probe: %v %d", err, len(f.Writes()))
	}
}
