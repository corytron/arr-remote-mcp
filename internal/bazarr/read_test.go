package bazarr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

var bg = context.Background()

func TestBadgesHealthProviders(t *testing.T) {
	_, c := newFake(t)
	b, err := c.Badges(bg)
	if err != nil || b.WantedEpisodes != 9 || b.WantedMovies != 1 || b.ThrottledProviders != 2 || b.HealthIssues != 1 || b.SonarrLink != "LIVE" {
		t.Fatalf("badges %+v %v", b, err)
	}
	h, err := c.Health(bg)
	if err != nil || len(h) != 1 || h[0].Object != "Series folder" || !strings.Contains(h[0].Issue, "path mapping") {
		t.Fatalf("health %+v %v", h, err)
	}
	p, err := c.Providers(bg)
	if err != nil || len(p) != 2 || p[0].Name != "Provider One" || !p[0].Throttled || p[1].Retry != "in 10 minutes" {
		t.Fatalf("providers %+v %v", p, err)
	}
	noLeak(t, "overview", b, h, p)
}

func TestProfilesAndLanguages(t *testing.T) {
	_, c := newFake(t)
	ps, err := c.Profiles(bg)
	if err != nil || len(ps) != 3 {
		t.Fatalf("profiles %+v %v", ps, err)
	}
	// Flags came as "True"/"False" strings.
	if ps[0].ID != 1 || ps[0].Name != "English" || ps[0].Cutoff != nil || len(ps[0].Items) != 1 || ps[0].Items[0].Language != "en" || ps[0].Items[0].HI || ps[0].Items[0].Forced {
		t.Fatalf("profile 1 %+v", ps[0])
	}
	if ps[1].Cutoff == nil || *ps[1].Cutoff != 1 || len(ps[1].Items) != 2 || ps[1].Items[1].Language != "fr" {
		t.Fatalf("profile 2 %+v", ps[1])
	}
	if ps[2].Items[1].HI || ps[2].Items[1].Language != "es" || ps[2].OriginalFormat {
		t.Fatalf("profile 3 %+v", ps[2])
	}
	ls, err := c.Languages(bg)
	if err != nil || len(ls) != 3 || ls[0].Code2 != "en" || ls[2].Name != "Spanish" || ls[1].Code3 != "fra" {
		t.Fatalf("languages %+v %v", ls, err)
	}
}

func TestWantedPaging(t *testing.T) {
	f, c := newFake(t)
	p, err := c.WantedEpisodes(bg, 0, 4)
	if err != nil || p.Total != 9 || len(p.Episodes) != 4 || !p.HasMore || p.Start != 0 || p.Length != 4 {
		t.Fatalf("page 1 %+v %v", p, err)
	}
	// Newest episode id first.
	if p.Episodes[0].EpisodeID != 124 || p.Episodes[0].SeriesID != 2 || p.Episodes[0].SeriesTitle != "Lanterns of Vell" || p.Episodes[0].EpisodeNumber != "1x6" || len(p.Episodes[0].Missing) != 2 {
		t.Fatalf("row %+v", p.Episodes[0])
	}
	p2, err := c.WantedEpisodes(bg, 6, 4)
	if err != nil || len(p2.Episodes) != 3 || p2.HasMore || p2.Start != 6 {
		t.Fatalf("last page %+v %v", p2, err)
	}
	m, err := c.WantedMovies(bg, 0, 0)
	if err != nil || m.Total != 1 || len(m.Movies) != 1 || m.Movies[0].MovieID != 3 || m.Movies[0].Title != "Paper Moons" || m.Movies[0].Missing[0].Code2 != "fr" || m.HasMore {
		t.Fatalf("movies %+v %v", m, err)
	}
	noLeak(t, "wanted", p, p2, m)
	// The length is capped and defaulted, and -1 is never sent.
	for _, l := range []int{0, -1, 1000} {
		if _, err := c.WantedEpisodes(bg, -5, l); err != nil {
			t.Fatal(err)
		}
	}
	q := f.QueriesSeen()
	for i, want := range []string{"length=25", "length=25", "length=100"} {
		if line := q[len(q)-3+i]; !strings.Contains(line, want) || !strings.Contains(line, "start=0") {
			t.Errorf("query %q lacks %q", line, want)
		}
	}
	for _, line := range q {
		if strings.Contains(line, "length=-1") {
			t.Errorf("sent %q", line)
		}
	}
}

func TestSeriesAndEpisodes(t *testing.T) {
	f, c := newFake(t)
	s, err := c.Series(bg, 1)
	if err != nil || s.SeriesID != 1 || s.Title != "The Quiet Harbor" || s.Year != 2019 || s.ProfileID == nil || *s.ProfileID != 2 ||
		s.EpisodeFileCount != 11 || s.EpisodeMissingCount != 5 || !s.Monitored || s.Ended || s.SeriesType != "standard" {
		t.Fatalf("series %+v %v", s, err)
	}
	s3, err := c.Series(bg, 3)
	if err != nil || s3.ProfileID != nil || s3.EpisodeFileCount != 0 {
		t.Fatalf("series 3 %+v %v", s3, err)
	}
	if _, err := c.Series(bg, 99); KindOf(err) != KindNotFound {
		t.Fatalf("unknown series: %v", err)
	}
	if _, err := c.Series(bg, 0); err == nil {
		t.Fatal("id 0 accepted")
	}
	eps, err := c.Episodes(bg, 1, nil)
	if err != nil || len(eps) != 11 {
		t.Fatalf("episodes %d %v", len(eps), err)
	}
	if e := eps[0]; e.EpisodeID != 103 || e.Season != 1 || e.Episode != 1 || len(e.Subtitles) != 2 || len(e.Missing) != 0 ||
		e.Subtitles[0].Code2 != "en" || !strings.HasSuffix(e.Subtitles[0].Path, "S01E01.en.srt") || e.Subtitles[0].Embedded {
		t.Fatalf("first %+v", e)
	}
	if e := eps[4]; e.EpisodeID != 107 || len(e.Missing) != 1 || e.Missing[0].Code2 != "fr" || e.Missing[0].Name != "French" || e.Missing[0].Forced || e.Missing[0].HI {
		t.Fatalf("missing fr %+v", e)
	}
	if e := eps[6]; e.EpisodeID != 109 || len(e.Subtitles) != 0 || len(e.Missing) != 2 {
		t.Fatalf("missing both %+v", e)
	}
	// The embedded track has no path.
	if e := eps[7]; e.EpisodeID != 110 || len(e.Subtitles) != 3 || !e.Subtitles[2].Embedded || e.Subtitles[2].Path != "" || e.Subtitles[2].Code2 != "de" {
		t.Fatalf("embedded %+v", e)
	}
	two := 2
	s2, err := c.Episodes(bg, 1, &two)
	if err != nil || len(s2) != 3 || s2[0].Season != 2 || s2[2].Episode != 3 {
		t.Fatalf("season 2 %+v %v", s2, err)
	}
	none, err := c.Episodes(bg, 3, nil)
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("no files: %v %v", none, err)
	}
	// Series 2 wants English and Spanish with hearing-impaired.
	e2, _ := c.Episodes(bg, 2, nil)
	if len(e2) != 6 || e2[1].Missing[0].HI || e2[1].Missing[0].Code2 != "es" {
		t.Fatalf("series 2 %+v", e2)
	}
	noLeak(t, "series", s, s3, eps, e2)
	if !slices.Contains(f.QueriesSeen(), "GET /api/episodes?seriesid%5B%5D=1") {
		t.Errorf("queries %v", f.QueriesSeen())
	}
}

func TestMovie(t *testing.T) {
	_, c := newFake(t)
	m, err := c.Movie(bg, 3)
	if err != nil || m.MovieID != 3 || m.Title != "Paper Moons" || m.Year != 2024 || m.ProfileID == nil || *m.ProfileID != 2 ||
		len(m.Subtitles) != 1 || len(m.Missing) != 1 || m.Missing[0].Code2 != "fr" {
		t.Fatalf("movie 3 %+v %v", m, err)
	}
	m1, err := c.Movie(bg, 1)
	if err != nil || len(m1.Missing) != 0 || len(m1.Subtitles) != 1 || !strings.HasSuffix(m1.Subtitles[0].Path, ".en.srt") {
		t.Fatalf("complete movie %+v %v", m1, err)
	}
	m6, err := c.Movie(bg, 6)
	if err != nil || m6.ProfileID != nil || len(m6.Missing) != 0 {
		t.Fatalf("no profile %+v %v", m6, err)
	}
	if _, err := c.Movie(bg, 99); KindOf(err) != KindNotFound {
		t.Fatalf("unknown movie: %v", err)
	}
	noLeak(t, "movie", m, m1, m6)
}

func TestHistory(t *testing.T) {
	f, c := newFake(t)
	p, err := c.EpisodeHistory(bg, 0, 0, 0, 100)
	if err != nil || p.Total != 6 || len(p.Entries) != 6 || p.HasMore || p.TimeZone != fake.BazarrZone || p.ZoneAssumed {
		t.Fatalf("history %+v %v", p, err)
	}
	e := p.Entries[0]
	// 12:12:52 in UTC-5 is 17:12:52 UTC.
	if e.Action != "downloaded" || e.ActionCode != 1 || e.Provider != "Provider One" || e.Score == nil || *e.Score != 92.5 || e.EpisodeID != 107 || e.SeriesID != 1 ||
		e.Title != "The Quiet Harbor" || e.EpisodeNumber != "1x5" || e.Language.Code2 != "en" || !e.When.Equal(time.Date(2026, 12, 17, 17, 12, 52, 0, time.UTC)) ||
		len(e.Matches) != 4 || len(e.DontMatches) != 1 || !strings.HasSuffix(e.SubtitlesPath, "S01E05.en.srt") || e.MovieID != 0 {
		t.Fatalf("first %+v", e)
	}
	byAction := map[string]HistoryEntry{}
	for _, x := range p.Entries {
		byAction[x.Action] = x
	}
	if up := byAction["upgraded"]; !up.Upgradable || *up.Score != 88 || up.Provider != "Provider Two" {
		t.Fatalf("upgraded %+v", up)
	}
	if d := byAction["deleted"]; d.Score != nil || d.Provider != "" || !d.Language.HI {
		t.Fatalf("deleted %+v", d)
	}
	if b := p.Entries[5]; !b.Blacklisted || *b.Score != 61.39 {
		t.Fatalf("blacklisted %+v", b)
	}
	for _, a := range []string{"downloaded", "upgraded", "manual", "deleted", "synced"} {
		if _, ok := byAction[a]; !ok {
			t.Errorf("no %s row", a)
		}
	}
	// One episode.
	one, err := c.EpisodeHistory(bg, 0, 103, 0, 10)
	if err != nil || len(one.Entries) != 1 || one.Entries[0].EpisodeID != 103 || one.Total != 1 {
		t.Fatalf("episode filter %+v %v", one, err)
	}
	// One series: Bazarr has no filter, the client scans.
	s2, err := c.EpisodeHistory(bg, 2, 0, 0, 10)
	if err != nil || len(s2.Entries) != 2 || s2.Total != 2 || s2.Scanned != 6 || s2.HasMore || s2.Entries[0].Action != "manual" {
		t.Fatalf("series filter %+v %v", s2, err)
	}
	s1, err := c.EpisodeHistory(bg, 1, 0, 1, 2)
	if err != nil || len(s1.Entries) != 2 || s1.Total != 4 || !s1.HasMore || s1.Entries[0].Action != "upgraded" {
		t.Fatalf("series paged %+v %v", s1, err)
	}
	// Movies.
	mp, err := c.MovieHistory(bg, 0, 0, 100)
	if err != nil || mp.Total != 4 || len(mp.Entries) != 4 || mp.Entries[0].MovieID != 3 || mp.Entries[0].Title != "Paper Moons" || *mp.Entries[0].Score != 95 {
		t.Fatalf("movie history %+v %v", mp, err)
	}
	acts := []string{}
	for _, x := range mp.Entries {
		acts = append(acts, x.Action)
	}
	if !slices.Equal(acts, []string{"downloaded", "uploaded", "translated", "deleted"}) {
		t.Fatalf("movie actions %v", acts)
	}
	m1, err := c.MovieHistory(bg, 1, 0, 100)
	if err != nil || len(m1.Entries) != 2 || m1.Total != 2 {
		t.Fatalf("one movie %+v %v", m1, err)
	}
	noLeak(t, "history", p, one, s2, s1, mp, m1)
	// A zone this system does not know: UTC is used and said so.
	f.SetZone("Undefined")
	u, err := c.MovieHistory(bg, 3, 0, 1)
	if err != nil || !u.ZoneAssumed || u.TimeZone != "UTC" || !u.Entries[0].When.Equal(time.Date(2026, 12, 17, 7, 45, 0, 0, time.UTC)) {
		t.Fatalf("assumed zone %+v %v", u, err)
	}
}

func TestParseLocal(t *testing.T) {
	loc := time.FixedZone("x", -5*3600)
	for in, want := range map[string]time.Time{
		"12/17/26 12:12:52":         time.Date(2026, 12, 17, 17, 12, 52, 0, time.UTC),
		"2026-12-17 12:12:52":       time.Date(2026, 12, 17, 17, 12, 52, 0, time.UTC),
		"2026-12-17T12:12:52Z":      time.Date(2026, 12, 17, 12, 12, 52, 0, time.UTC),
		"2026-12-17T12:12:52+01:00": time.Date(2026, 12, 17, 11, 12, 52, 0, time.UTC),
		"3 minutes ago":             {},
		"":                          {},
	} {
		if got := parseLocal(in, loc); !got.Equal(want) {
			t.Errorf("%q: %v want %v", in, got, want)
		}
	}
}

// Flags and scores come as strings or as numbers; both read the same.
func TestFlexibleWire(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/episodes/history":
			w.Write([]byte(`{"data":[{"action":1,"score":92,"parsed_timestamp":"12/17/26 12:12:52","language":{"name":"English","code2":"en","forced":"True","hi":"False"},"upgradable":"True","blacklisted":null,"provider":null,"subtitles_path":null},
				{"action":42,"score":"","language":{"code2":"fr","forced":false,"hi":true}}],"total":2}`))
		case "/api/system/status":
			w.Write([]byte(`{"data":{"bazarr_version":"1.7","timezone":"UTC","start_time":"2026-12-17T10:00:00Z"}}`))
		}
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	p, err := c.EpisodeHistory(bg, 0, 0, 0, 10)
	if err != nil || len(p.Entries) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	a, b := p.Entries[0], p.Entries[1]
	if !a.Language.Forced || a.Language.HI || !a.Upgradable || a.Blacklisted || *a.Score != 92 || a.Provider != "" || a.SubtitlesPath != "" {
		t.Fatalf("a %+v", a)
	}
	if b.Action != "unknown (42)" || b.Score != nil || !b.Language.HI || !b.When.IsZero() {
		t.Fatalf("b %+v", b)
	}
	st, _ := c.Status(bg)
	if !st.StartTime.Equal(time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("status %+v", st)
	}
}

func TestJobs(t *testing.T) {
	f, c := newFake(t)
	if _, err := c.Jobs(bg, "", 10); err == nil {
		t.Fatal("empty status accepted")
	}
	if _, err := c.Jobs(bg, "all", 10); err == nil {
		t.Fatal("bad status accepted")
	}
	counts, err := c.JobCounts(bg)
	want := []JobCount{{"pending", 3}, {"running", 2}, {"failed", 2}, {"completed", 3}}
	if err != nil || !slices.Equal(counts, want) {
		t.Fatalf("counts %+v %v", counts, err)
	}
	fl, err := c.Jobs(bg, JobFailed, 0)
	if err != nil || fl.Total != 2 || len(fl.Jobs) != 2 || fl.Status != "failed" || fl.Jobs[0].ID != 9006 || fl.Jobs[1].ID != 9007 {
		t.Fatalf("failed %+v %v", fl, err)
	}
	if j := fl.Jobs[0]; j.Status != "failed" || !j.LastRun.Equal(time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)) || !strings.Contains(j.ProgressMessage, "daily limit") {
		t.Fatalf("job %+v", j)
	}
	run, _ := c.Jobs(bg, JobRunning, 10)
	if len(run.Jobs) != 2 || run.Jobs[0].ID != 9005 || run.Jobs[1].Progress != 3 || run.Jobs[1].ProgressMax != 10 || !run.Jobs[0].Cancellable {
		t.Fatalf("running %+v", run)
	}
	// The cap: 150 more pending jobs, a limit of 1000 gives 100.
	f.AddPendingJobs(150)
	pend, err := c.Jobs(bg, JobPending, 1000)
	if err != nil || pend.Total != 153 || len(pend.Jobs) != 100 {
		t.Fatalf("pending %d/%d %v", len(pend.Jobs), pend.Total, err)
	}
	if !pend.Jobs[0].LastRun.After(pend.Jobs[99].LastRun) && !pend.Jobs[0].LastRun.Equal(pend.Jobs[99].LastRun) {
		t.Error("not newest first")
	}
	small, _ := c.Jobs(bg, JobPending, 5)
	if len(small.Jobs) != 5 || small.Total != 153 {
		t.Fatalf("limit 5: %d/%d", len(small.Jobs), small.Total)
	}
	counts, _ = c.JobCounts(bg)
	if counts[0].Count != 153 {
		t.Fatalf("counts %+v", counts)
	}
	for _, line := range f.QueriesSeen() {
		if line == "GET /api/system/jobs" {
			continue // the counts read the whole queue
		}
		if !strings.Contains(line, "status=") {
			t.Errorf("jobs read without a status: %q", line)
		}
	}
}

// A cache keeps the status (and so the zone) from being read on every history call.
func TestStatusCached(t *testing.T) {
	f := fake.NewBazarr()
	defer f.Close()
	c, err := New(Config{URL: f.URL, APIKey: fake.BazarrKey, Log: nil})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := c.MovieHistory(bg, 0, 0, 5); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.Count("GET /api/system/status"); n != 1 {
		t.Fatalf("status read %d times", n)
	}
}

// Bazarr's total counts the whole history even with a filter (seen on a
// real Bazarr 1.6, #75): a filtered page must not claim older rows from it.
func TestFilteredHistoryHasMore(t *testing.T) {
	_, c := newFake(t)
	all, err := c.EpisodeHistory(bg, 0, 0, 0, 100)
	if err != nil || len(all.Entries) < 3 {
		t.Fatalf("history %+v %v", all, err)
	}
	id, n := all.Entries[0].EpisodeID, 0
	for _, e := range all.Entries {
		if e.EpisodeID == id {
			n++
		}
	}
	if n == len(all.Entries) {
		t.Fatal("the fake's history is all one episode: the test proves nothing")
	}
	p, err := c.EpisodeHistory(bg, 0, id, 0, 100)
	if err != nil || len(p.Entries) != n || p.HasMore || p.Total != n {
		t.Fatalf("one episode: %d rows, total %d, has more %v, %v; want %d rows and no more", len(p.Entries), p.Total, p.HasMore, err, n)
	}
	// A full page may have more behind it.
	if p, err = c.EpisodeHistory(bg, 0, id, 0, n); err != nil || !p.HasMore {
		t.Fatalf("a full page: has more %v, %v", p.HasMore, err)
	}
	// An id with no history, in either kind: nothing, and no more.
	if p, err = c.EpisodeHistory(bg, 0, 987654, 0, 25); err != nil || len(p.Entries) != 0 || p.HasMore || p.Total != 0 {
		t.Fatalf("unknown episode: %+v %v", p, err)
	}
	if p, err = c.MovieHistory(bg, 987654, 0, 25); err != nil || len(p.Entries) != 0 || p.HasMore || p.Total != 0 {
		t.Fatalf("unknown movie: %+v %v", p, err)
	}
	if m, err := c.MovieHistory(bg, 0, 0, 100); err != nil || m.Total != len(m.Entries) || m.HasMore {
		t.Fatalf("all movie history: %+v %v", m, err)
	}
}
