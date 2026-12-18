package bazarr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

// wantWrite asserts the one write the fake saw: method, path, query, no body.
func wantWrite(t *testing.T, f *fake.Bazarr, method, path, query string) {
	t.Helper()
	w := f.Writes()
	if len(w) != 1 {
		t.Fatalf("writes %+v", w)
	}
	if w[0].Method != method || w[0].Path != path || w[0].Query != query || len(w[0].Body) != 0 {
		t.Fatalf("saw %s %s ?%s body %q, want %s %s ?%s", w[0].Method, w[0].Path, w[0].Query, w[0].Body, method, path, query)
	}
}

func TestDownloadEpisodeSubtitle(t *testing.T) {
	f, c := newFake(t)
	if err := c.DownloadEpisodeSubtitle(bg, 1, 107, "fr", false, false); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, "PATCH", "/api/episodes/subtitles", "episodeid=107&forced=False&hi=False&language=fr&seriesid=1")
	// The fake did the work: French is present and a history row says so.
	eps, _ := c.Episodes(bg, 1, nil)
	if e := eps[4]; len(e.Missing) != 0 || len(e.Subtitles) != 2 || e.Subtitles[1].Code2 != "fr" {
		t.Fatalf("after %+v", e)
	}
	h, _ := c.EpisodeHistory(bg, 0, 107, 0, 5)
	if len(h.Entries) != 2 || h.Entries[0].Action != "downloaded" || h.Entries[0].Provider != "Provider One" {
		t.Fatalf("history %+v", h)
	}
	// The flags are the strings Bazarr takes.
	f2, c2 := newFake(t)
	if err := c2.DownloadEpisodeSubtitle(bg, 2, 120, "es", true, true); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f2, "PATCH", "/api/episodes/subtitles", "episodeid=120&forced=True&hi=True&language=es&seriesid=2")
}

func TestDownloadMovieSubtitle(t *testing.T) {
	f, c := newFake(t)
	if err := c.DownloadMovieSubtitle(bg, 3, "fr", false, false); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, "PATCH", "/api/movies/subtitles", "forced=False&hi=False&language=fr&radarrid=3")
	if m, _ := c.Movie(bg, 3); len(m.Missing) != 0 || len(m.Subtitles) != 2 {
		t.Fatalf("after %+v", m)
	}
}

func TestSearchMissing(t *testing.T) {
	f, c := newFake(t)
	if err := c.SearchMissingSeries(bg, 1); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, "PATCH", "/api/series", "action=search-missing&seriesid=1")
	if s, _ := c.Series(bg, 1); s.EpisodeMissingCount != 0 {
		t.Fatalf("series after %+v", s)
	}
	f2, c2 := newFake(t)
	if err := c2.SearchMissingMovie(bg, 3); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f2, "PATCH", "/api/movies", "action=search-missing&radarrid=3")
	if m, _ := c2.Movie(bg, 3); len(m.Missing) != 0 {
		t.Fatalf("movie after %+v", m)
	}
}

func TestSetProfile(t *testing.T) {
	f, c := newFake(t)
	three := 3
	if err := c.SetSeriesProfile(bg, 1, &three); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, "POST", "/api/series", "profileid=3&seriesid=1")
	if f.ProfileOfSeries(1) != 3 {
		t.Fatal("profile not set")
	}
	// none clears it: nothing is missing then.
	f2, c2 := newFake(t)
	if err := c2.SetSeriesProfile(bg, 2, nil); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f2, "POST", "/api/series", "profileid=none&seriesid=2")
	if s, _ := c2.Series(bg, 2); s.ProfileID != nil || s.EpisodeMissingCount != 0 {
		t.Fatalf("after clear %+v", s)
	}
	f3, c3 := newFake(t)
	one := 1
	if err := c3.SetMovieProfile(bg, 6, &one); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f3, "POST", "/api/movies", "profileid=1&radarrid=6")
	if m, _ := c3.Movie(bg, 6); m.ProfileID == nil || *m.ProfileID != 1 || len(m.Missing) != 1 || m.Missing[0].Code2 != "en" {
		t.Fatalf("movie after %+v", m)
	}
	if err := c3.SetMovieProfile(bg, 6, nil); err != nil || f3.ProfileOfMovie(6) != 0 {
		t.Fatalf("clear: %v", err)
	}
	// An unknown profile is refused by Bazarr: a 404.
	nine := 9
	if err := c3.SetMovieProfile(bg, 6, &nine); KindOf(err) != KindNotFound {
		t.Fatalf("unknown profile: %v", err)
	}
}

// Bad arguments never reach Bazarr.
func TestWritesValidateBeforeSending(t *testing.T) {
	f, c := newFake(t)
	neg := -1
	for name, err := range map[string]error{
		"ep series 0": c.DownloadEpisodeSubtitle(bg, 0, 1, "en", false, false),
		"ep id 0":     c.DownloadEpisodeSubtitle(bg, 1, 0, "en", false, false),
		"lang empty":  c.DownloadEpisodeSubtitle(bg, 1, 1, "", false, false),
		"lang junk":   c.DownloadEpisodeSubtitle(bg, 1, 1, "en&seriesid=2", false, false),
		"movie 0":     c.DownloadMovieSubtitle(bg, 0, "en", false, false),
		"movie lang":  c.DownloadMovieSubtitle(bg, 1, "../x", false, false),
		"search 0":    c.SearchMissingSeries(bg, 0),
		"search m 0":  c.SearchMissingMovie(bg, -2),
		"profile 0":   c.SetSeriesProfile(bg, 0, nil),
		"profile neg": c.SetSeriesProfile(bg, 1, &neg),
		"movie prof":  c.SetMovieProfile(bg, 0, nil),
	} {
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if w := f.Writes(); len(w) != 0 {
		t.Fatalf("writes sent %+v", w)
	}
	// A regional language code is sent (the fake has it disabled: a 404).
	if err := c.DownloadMovieSubtitle(bg, 3, "pt-BR", false, false); KindOf(err) != KindNotFound || len(f.Writes()) != 1 {
		t.Fatalf("regional code: %v after %d writes", err, len(f.Writes()))
	}
}

// Across every write, the only PATCH action ever sent is search-missing.
func TestOnlySearchMissingAction(t *testing.T) {
	f, c := newFake(t)
	c.SearchMissingSeries(bg, 1)
	c.SearchMissingMovie(bg, 3)
	c.DownloadEpisodeSubtitle(bg, 1, 107, "fr", false, false)
	for _, w := range f.Writes() {
		if strings.HasPrefix(w.Path, "/api/series") || w.Path == "/api/movies" {
			if w.Method == "PATCH" && !strings.Contains(w.Query, "action=search-missing") {
				t.Errorf("action %s %s", w.Path, w.Query)
			}
		}
	}
	for _, line := range f.Seen() {
		for _, bad := range []string{"settings", "logs", "backups", "/files", "plex", "jellyfin", "webhooks", "DELETE", "PUT"} {
			if strings.Contains(line, bad) {
				t.Errorf("sent %q", line)
			}
		}
	}
}

// A write holds the connection while Bazarr works: it takes the caller's
// deadline, and a deadline is told apart from a refused connection.
func TestWriteTimeoutFromContext(t *testing.T) {
	f, c := newFake(t)
	f.SetSlowWrites(2 * time.Second)
	ctx, cancel := context.WithTimeout(bg, 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := c.SearchMissingSeries(ctx, 1)
	if time.Since(start) > time.Second {
		t.Fatalf("waited %v", time.Since(start))
	}
	if KindOf(err) != KindUnreachable || !TimedOut(err) {
		t.Fatalf("timeout: %v (kind %q, timed out %v)", err, KindOf(err), TimedOut(err))
	}
	// It was sent once, and the fake, whose client left, changed nothing.
	if n := len(f.Writes()); n != 1 {
		t.Fatalf("sent %d times", n)
	}
	if s, _ := c.Series(bg, 1); s.EpisodeMissingCount != 5 {
		t.Fatalf("changed: %+v", s)
	}
	// A longer deadline gets its answer.
	f.SetSlowWrites(50 * time.Millisecond)
	ctx2, cancel2 := context.WithTimeout(bg, 5*time.Second)
	defer cancel2()
	if err := c.SearchMissingSeries(ctx2, 1); err != nil {
		t.Fatal(err)
	}
	// A server that is gone is unreachable, not a timeout.
	f.Close()
	err = c.SearchMissingSeries(bg, 1)
	if KindOf(err) != KindUnreachable || TimedOut(err) {
		t.Fatalf("closed: %v timed out %v", err, TimedOut(err))
	}
	if TimedOut(nil) || TimedOut(context.Canceled) {
		t.Fatal("TimedOut true for a non-timeout")
	}
}

// A write that is slower than the caller's deadline is also a timeout when
// the caller's context has none and the cap applies.
func TestWriteCapWithoutDeadline(t *testing.T) {
	old := WriteTimeout
	WriteTimeout = 100 * time.Millisecond
	defer func() { WriteTimeout = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	err := c.DownloadMovieSubtitle(bg, 1, "en", false, false)
	if KindOf(err) != KindUnreachable || !TimedOut(err) {
		t.Fatalf("cap: %v", err)
	}
}

func TestProfileFlagsAsStrings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"profileId":7,"name":"Both","cutoff":null,"profileType":"basic","originalFormat":1,
			"items":[{"id":1,"language":"en","audio_exclude":"False","audio_only_include":"True","hi":"True","forced":"False"}],"mustContain":["a"],"mustNotContain":[],"tag":null}]`))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	ps, err := c.Profiles(bg)
	if err != nil || len(ps) != 1 {
		t.Fatalf("%+v %v", ps, err)
	}
	it := ps[0].Items[0]
	if !it.HI || it.Forced || it.AudioExclude || !it.AudioOnlyInclude || !ps[0].OriginalFormat || ps[0].Cutoff != nil || ps[0].MustContain[0] != "a" {
		t.Fatalf("%+v", ps[0])
	}
}
