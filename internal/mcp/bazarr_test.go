package mcp

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/bazarr"
	"github.com/corytron/arr-remote-mcp/test/fake"
)

// The Bazarr tools through the wire, against the fake Bazarr's seed data
// (docs/multi-app.md §5.2, §5.4).

// bzRequest is the one write the fake got, as "METHOD /path?query".
func bzRequest(t *testing.T, f *fake.Bazarr) string {
	t.Helper()
	w := f.Writes()
	if len(w) != 1 {
		t.Fatalf("writes: %+v", w)
	}
	return w[0].Method + " " + w[0].Path + "?" + w[0].Query
}

func noBazarrWrites(t *testing.T, f *fake.Bazarr) {
	t.Helper()
	if w := f.Writes(); len(w) != 0 {
		t.Fatalf("a write happened: %+v", w)
	}
}

// ---- reads and the parts of the shared tools ----

func TestBazarrReadGoldens(t *testing.T) {
	r, _ := bazarrOnly(t)
	cs := r.session(t)
	for _, c := range []struct {
		name, tool string
		args       map[string]any
	}{
		{"bazarr_health", "get_health", map[string]any{"app": "bazarr"}},
		{"bazarr_overview", "get_overview", nil},
		{"bazarr_list_wanted_episodes", "list_wanted_subtitles", map[string]any{"kind": "episodes", "limit": 4}},
		{"bazarr_list_wanted_episodes_page2", "list_wanted_subtitles", map[string]any{"kind": "episodes", "limit": 4, "page": 3}},
		{"bazarr_list_wanted_movies", "list_wanted_subtitles", map[string]any{"kind": "movies"}},
		{"bazarr_get_subtitles_series", "get_subtitles", map[string]any{"series_id": 1}},
		{"bazarr_get_subtitles_season", "get_subtitles", map[string]any{"series_id": 1, "season_number": 2}},
		{"bazarr_get_subtitles_series_no_profile", "get_subtitles", map[string]any{"series_id": 3}},
		{"bazarr_get_subtitles_movie", "get_subtitles", map[string]any{"movie_id": 3}},
		{"bazarr_get_subtitle_history_series", "get_subtitle_history", map[string]any{"series_id": 1}},
		{"bazarr_get_subtitle_history_episode", "get_subtitle_history", map[string]any{"series_id": 1, "episode_id": 105, "limit": 5}},
		{"bazarr_get_subtitle_history_movie", "get_subtitle_history", map[string]any{"movie_id": 3}},
		{"bazarr_list_subtitle_profiles", "list_subtitle_profiles", nil},
		{"bazarr_list_subtitle_jobs_failed", "list_subtitle_jobs", map[string]any{"status": "failed"}},
		{"bazarr_list_subtitle_jobs_pending", "list_subtitle_jobs", map[string]any{"status": "pending", "limit": 2}},
		{"bazarr_list_subtitle_jobs_running", "list_subtitle_jobs", map[string]any{"status": "running"}},
	} {
		t.Run(c.name, func(t *testing.T) { golden(t, c.name, structured(t, call(t, cs, c.tool, c.args))) })
	}
}

// A history time with no zone Bazarr names is read as UTC, and the answer says so.
func TestBazarrHistoryZoneAssumed(t *testing.T) {
	r, f := bazarrOnly(t)
	f.SetZone("Undefined")
	m := structured(t, call(t, r.session(t), "get_subtitle_history", map[string]any{"movie_id": 3}))
	if m["time_zone_assumed"] != true {
		t.Fatalf("history: %v", m)
	}
}

func TestBazarrHealthPartFailure(t *testing.T) {
	f := fake.NewBazarr()
	t.Cleanup(f.Close)
	target, _ := url.Parse(f.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/providers") {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		proxy.ServeHTTP(w, req)
	}))
	t.Cleanup(front.Close)
	bc, err := bazarr.New(bazarr.Config{URL: front.URL, APIKey: fake.BazarrKey, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	rig := newRig(t, func(o *Options) { o.Sonarr, o.Bazarr = nil, bc })
	m := structured(t, call(t, rig.session(t), "get_health", map[string]any{"app": "bazarr"}))
	errs, _ := m["errors"].([]any)
	if len(errs) != 1 || errs[0].(map[string]any)["part"] != "subtitle_providers" || !strings.HasPrefix(errs[0].(map[string]any)["code"].(string), "bazarr_") {
		t.Fatalf("errors: %v", m["errors"])
	}
	if _, has := m["subtitle_providers"]; has {
		t.Fatalf("a failed part is left out: %v", m)
	}
	if m["links"] == nil || m["issues"] == nil || m["bazarr"].(map[string]any)["reachable"] != true {
		t.Fatalf("the other parts remain: %v", m)
	}
}

// Sonarr's and Radarr's health keep their six lists, and have none of Bazarr's.
func TestBazarrHealthShapes(t *testing.T) {
	r, _, _ := threeApps(t)
	cs := r.session(t)
	for _, app := range []string{"sonarr", "radarr"} {
		m := structured(t, call(t, cs, "get_health", map[string]any{"app": app}))
		for _, k := range []string{"download_clients", "indexers", "import_lists", "notifications", "root_folders", "disks"} {
			if _, ok := m[k].([]any); !ok {
				t.Errorf("%s: %s = %v", app, k, m[k])
			}
		}
		if m["subtitle_providers"] != nil || m["links"] != nil || m["bazarr"] != nil {
			t.Errorf("%s: Bazarr's fields: %v", app, m)
		}
	}
	m := structured(t, call(t, cs, "get_health", map[string]any{"app": "bazarr"}))
	for _, k := range []string{"download_clients", "indexers", "import_lists", "notifications", "root_folders", "disks"} {
		if _, has := m[k]; has {
			t.Errorf("bazarr: has %s", k)
		}
	}
	if m["app"] != "bazarr" {
		t.Fatalf("app = %v", m["app"])
	}
}

// ---- writes ----

func TestBazarrWriteGoldens(t *testing.T) {
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		want       string // the request the confirm sends
	}{
		{"download_episode", "download_subtitles", map[string]any{"series_id": 1, "episode_id": 108, "language": "en"},
			"PATCH /api/episodes/subtitles?episodeid=108&forced=False&hi=False&language=en&seriesid=1"},
		{"download_episode_present", "download_subtitles", map[string]any{"series_id": 1, "episode_id": 105, "language": "en"},
			"PATCH /api/episodes/subtitles?episodeid=105&forced=False&hi=False&language=en&seriesid=1"},
		{"download_movie", "download_subtitles", map[string]any{"movie_id": 3, "language": "fr", "forced": true},
			"PATCH /api/movies/subtitles?forced=True&hi=False&language=fr&radarrid=3"},
		{"search_missing_series", "search_missing_subtitles", map[string]any{"series_id": 1},
			"PATCH /api/series?action=search-missing&seriesid=1"},
		{"search_missing_movie", "search_missing_subtitles", map[string]any{"movie_id": 3},
			"PATCH /api/movies?action=search-missing&radarrid=3"},
		{"set_profile_series", "set_subtitle_profile", map[string]any{"series_id": 1, "profile": "English"},
			"POST /api/series?profileid=1&seriesid=1"},
		{"set_profile_series_none", "set_subtitle_profile", map[string]any{"series_id": 1, "profile": "none"},
			"POST /api/series?profileid=none&seriesid=1"},
		{"set_profile_movie", "set_subtitle_profile", map[string]any{"movie_id": 6, "profile": "3"},
			"POST /api/movies?profileid=3&radarrid=6"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, f := bazarrOnly(t)
			cs := r.session(t)
			prev := structured(t, call(t, cs, c.tool, c.args))
			noBazarrWrites(t, f)
			if prev["confirmed"] != false || prev["app"] != "bazarr" {
				t.Fatalf("preview: %v", prev)
			}
			golden(t, "bazarr_"+c.name+"_preview", prev)
			args := map[string]any{"confirm": true}
			for k, v := range c.args {
				args[k] = v
			}
			done := structured(t, call(t, cs, c.tool, args))
			if got := bzRequest(t, f); got != c.want {
				t.Fatalf("request %q, want %q", got, c.want)
			}
			if done["confirmed"] != true || done["app"] != "bazarr" || done["status"] == nil {
				t.Fatalf("confirm: %v", done)
			}
			golden(t, "bazarr_"+c.name+"_confirm", done)
		})
	}
}

// Nothing missing and the same profile change nothing and send nothing.
func TestBazarrNothingToChange(t *testing.T) {
	r, f := bazarrOnly(t)
	cs := r.session(t)
	wantCode(t, call(t, cs, "search_missing_subtitles", map[string]any{"series_id": 3, "confirm": true}), CodeNothingToChange)
	wantCode(t, call(t, cs, "search_missing_subtitles", map[string]any{"movie_id": 1, "confirm": true}), CodeNothingToChange)
	wantCode(t, call(t, cs, "set_subtitle_profile", map[string]any{"series_id": 1, "profile": "English and French", "confirm": true}), CodeNothingToChange)
	wantCode(t, call(t, cs, "set_subtitle_profile", map[string]any{"series_id": 3, "profile": "none", "confirm": true}), CodeNothingToChange)
	noBazarrWrites(t, f)
}

func TestBazarrWriteUnknownTargets(t *testing.T) {
	r, f := bazarrOnly(t)
	cs := r.session(t)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"download_subtitles", map[string]any{"series_id": 99, "episode_id": 1, "language": "en"}},
		{"download_subtitles", map[string]any{"series_id": 1, "episode_id": 999, "language": "en"}},
		{"download_subtitles", map[string]any{"movie_id": 99, "language": "en"}},
		{"search_missing_subtitles", map[string]any{"series_id": 99}},
		{"search_missing_subtitles", map[string]any{"movie_id": 99}},
		{"set_subtitle_profile", map[string]any{"series_id": 99, "profile": "English"}},
		{"get_subtitles", map[string]any{"series_id": 99}},
		{"get_subtitles", map[string]any{"movie_id": 99}},
	} {
		wantCode(t, call(t, cs, c.tool, c.args), CodeNotFound)
		c.args["confirm"] = true
		if c.tool != "get_subtitles" {
			wantCode(t, call(t, cs, c.tool, c.args), CodeNotFound)
		}
	}
	noBazarrWrites(t, f)
}

// The waiting rule (multi-app.md §5.4): the call that Bazarr has not
// answered in time is queued, its lock is held until it ends, and it is
// never retried.
func TestBazarrWaitingRule(t *testing.T) {
	r, f := bazarrOnly(t, func(o *Options) { o.AppWait = 100 * time.Millisecond })
	cs := r.session(t)
	f.SetSlowWrites(700 * time.Millisecond)
	args := map[string]any{"series_id": 1, "confirm": true}
	m := structured(t, call(t, cs, "search_missing_subtitles", args))
	if m["status"] != "queued" || m["confirmed"] != true || !strings.Contains(m["note"].(string), "get_subtitles") {
		t.Fatalf("slow: %v", m)
	}
	wantCode(t, call(t, cs, "search_missing_subtitles", args), CodeBusy)
	// Another series is not held.
	wantCode(t, call(t, cs, "search_missing_subtitles", map[string]any{"series_id": 3, "confirm": true}), CodeNothingToChange)
	deadline := time.Now().Add(5 * time.Second)
	for {
		res := call(t, cs, "search_missing_subtitles", args)
		if res.IsError && strings.Contains(text(res), CodeNothingToChange) {
			break // the lock is free, and Bazarr found everything
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lock was never freed: %s", text(res))
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := len(f.Writes()); n != 1 {
		t.Fatalf("%d writes: a queued write is never retried", n)
	}
	// A fast answer is done.
	f.SetSlowWrites(0)
	m = structured(t, call(t, cs, "search_missing_subtitles", map[string]any{"series_id": 2, "confirm": true}))
	if m["status"] != "done" {
		t.Fatalf("fast: %v", m)
	}
}

// The download follows the same rule: in time it is queued with Bazarr's
// word that it took the work; the answer after the wait says it is still going.
func TestBazarrDownloadWaiting(t *testing.T) {
	r, f := bazarrOnly(t, func(o *Options) { o.AppWait = 100 * time.Millisecond })
	cs := r.session(t)
	args := map[string]any{"series_id": 1, "episode_id": 108, "language": "en", "confirm": true}
	m := structured(t, call(t, cs, "download_subtitles", args))
	if m["status"] != "queued" || m["note"] != "Bazarr took the download. get_subtitles shows the result." {
		t.Fatalf("fast: %v", m)
	}
	f.SetSlowWrites(500 * time.Millisecond)
	args["episode_id"], args["language"] = 109, "fr"
	m = structured(t, call(t, cs, "download_subtitles", args))
	if m["status"] != "queued" || !strings.Contains(m["note"].(string), "still working") {
		t.Fatalf("slow: %v", m)
	}
	wantCode(t, call(t, cs, "download_subtitles", args), CodeBusy)
	time.Sleep(700 * time.Millisecond) // let the goroutine end before the fake closes
}

// The profile change follows the rule too (design §5.7): a slow Bazarr is
// answered as queued, the item's lock is held until Bazarr has answered, the
// change is sent once, and it lands although the tool call has ended.
func TestBazarrProfileWaiting(t *testing.T) {
	r, f := bazarrOnly(t, func(o *Options) { o.AppWait = 100 * time.Millisecond })
	cs := r.session(t)
	f.SetSlowWrites(500 * time.Millisecond)
	args := map[string]any{"series_id": 2, "profile": "English", "confirm": true}
	m := structured(t, call(t, cs, "set_subtitle_profile", args))
	if m["status"] != "queued" || m["confirmed"] != true || !strings.Contains(m["note"].(string), "get_subtitles") {
		t.Fatalf("slow: %v", m)
	}
	wantCode(t, call(t, cs, "set_subtitle_profile", args), CodeBusy)
	deadline := time.Now().Add(5 * time.Second)
	for {
		res := call(t, cs, "set_subtitle_profile", args)
		if res.IsError && strings.Contains(text(res), CodeNothingToChange) {
			break // the lock is free and the profile is set
		}
		if time.Now().After(deadline) {
			t.Fatalf("the change never landed: %s", text(res))
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := len(f.Writes()); n != 1 {
		t.Fatalf("%d writes: a queued write is never retried", n)
	}
}

// ---- input checks ----

func TestBazarrInputChecks(t *testing.T) {
	r, f := bazarrOnly(t)
	cs := r.session(t)
	before := len(f.Seen())
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"get_subtitles", nil},
		{"get_subtitles", map[string]any{"series_id": 1, "movie_id": 3}},
		{"get_subtitles", map[string]any{"movie_id": 3, "season_number": 1}},
		{"get_subtitle_history", nil},
		{"get_subtitle_history", map[string]any{"series_id": 1, "movie_id": 3}},
		{"get_subtitle_history", map[string]any{"movie_id": 3, "episode_id": 4}},
		{"get_subtitle_history", map[string]any{"series_id": 1, "limit": 101}},
		{"list_wanted_subtitles", nil},
		{"list_wanted_subtitles", map[string]any{"kind": "shows"}},
		{"list_wanted_subtitles", map[string]any{"kind": "movies", "limit": 101}},
		{"list_wanted_subtitles", map[string]any{"kind": "movies", "page": -1}},
		{"list_subtitle_jobs", nil},
		{"list_subtitle_jobs", map[string]any{"status": "stuck"}},
		{"list_subtitle_jobs", map[string]any{"status": "failed", "limit": 101}},
		{"download_subtitles", map[string]any{"language": "en"}},
		{"download_subtitles", map[string]any{"series_id": 1, "movie_id": 3, "language": "en"}},
		{"download_subtitles", map[string]any{"episode_id": 108, "language": "en"}},
		{"download_subtitles", map[string]any{"series_id": 1, "language": "en"}},
		{"download_subtitles", map[string]any{"movie_id": 3, "episode_id": 108, "language": "en"}},
		{"download_subtitles", map[string]any{"movie_id": 3, "language": ""}},
		{"search_missing_subtitles", nil},
		{"search_missing_subtitles", map[string]any{"series_id": 1, "movie_id": 3}},
		{"set_subtitle_profile", map[string]any{"profile": "English"}},
		{"set_subtitle_profile", map[string]any{"series_id": 1, "movie_id": 3, "profile": "English"}},
		{"set_subtitle_profile", map[string]any{"series_id": 1, "profile": ""}},
	} {
		for _, confirm := range []bool{false, true} {
			args := map[string]any{"confirm": confirm}
			for k, v := range c.args {
				args[k] = v
			}
			if !strings.HasPrefix(c.tool, "download") && !strings.HasPrefix(c.tool, "search") && !strings.HasPrefix(c.tool, "set") {
				delete(args, "confirm")
			}
			if code := errCode(t, call(t, cs, c.tool, args)); code != CodeInvalidInput {
				t.Errorf("%s %v: %s", c.tool, args, code)
			}
		}
	}
	if n := len(f.Seen()) - before; n != 0 {
		t.Fatalf("Bazarr was asked %d times for input that fails before any request", n)
	}
	// These need Bazarr's lists to be judged; still nothing is written.
	for _, args := range []map[string]any{
		{"series_id": 1, "episode_id": 108, "language": "de"}, // known to Bazarr, not enabled
		{"series_id": 1, "episode_id": 108, "language": "xx"}, // unknown
		{"movie_id": 3, "language": "japanese"},
	} {
		for _, confirm := range []bool{false, true} {
			args["confirm"] = confirm
			res := call(t, cs, "download_subtitles", args)
			if errCode(t, res) != CodeInvalidInput || !strings.Contains(text(res), "en, fr, es") {
				t.Errorf("%v: %s", args, text(res))
			}
		}
	}
	for _, confirm := range []bool{false, true} {
		res := call(t, cs, "set_subtitle_profile", map[string]any{"series_id": 1, "profile": "Klingon", "confirm": confirm})
		if errCode(t, res) != CodeInvalidInput || !strings.Contains(text(res), "English and French") {
			t.Errorf("profile: %s", text(res))
		}
	}
	noBazarrWrites(t, f)
}

// ---- scopes ----

func TestBazarrWriteScopes(t *testing.T) {
	r, fr, f := threeApps(t)
	cs := r.sessionWith(t, r.auth.tokenScope(t, "nowrite", resource, time.Hour, "sonarr:read sonarr:write bazarr:read offline_access"))
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"download_subtitles", map[string]any{"series_id": 1, "episode_id": 108, "language": "en", "confirm": true}},
		{"search_missing_subtitles", map[string]any{"series_id": 1, "confirm": true}},
		{"set_subtitle_profile", map[string]any{"series_id": 1, "profile": "English", "confirm": true}},
		{"download_subtitles", map[string]any{"series_id": 1, "episode_id": 108, "language": "en"}},
	} {
		wantCode(t, call(t, cs, c.tool, c.args), CodeInsufficientScope)
	}
	noBazarrWrites(t, f)
	if len(fr.Writes()) != 0 {
		t.Fatal("Radarr was written to")
	}
	// bazarr:read reads.
	structured(t, call(t, cs, "list_subtitle_profiles", nil))
}

func TestBazarrReadScopeGuard(t *testing.T) {
	r, _, f := threeApps(t)
	before := len(f.Seen())
	cs := r.sessionAs(t, r.auth.tokenScope(t, "noreadbz", resource, time.Hour, "sonarr:read radarr:read sonarr:write radarr:write offline_access"))
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_wanted_subtitles", map[string]any{"kind": "movies"}},
		{"get_subtitles", map[string]any{"movie_id": 3}},
		{"get_subtitle_history", map[string]any{"movie_id": 3}},
		{"list_subtitle_profiles", nil},
		{"list_subtitle_jobs", map[string]any{"status": "failed"}},
		{"download_subtitles", map[string]any{"movie_id": 3, "language": "en", "confirm": true}},
		{"search_missing_subtitles", map[string]any{"movie_id": 3, "confirm": true}},
		{"set_subtitle_profile", map[string]any{"movie_id": 3, "profile": "none", "confirm": true}},
		{"get_health", map[string]any{"app": "bazarr"}},
	} {
		if code := errCode(t, call(t, cs, c.tool, c.args)); code != CodeInsufficientScope {
			t.Errorf("%s: %s", c.tool, code)
		}
	}
	m := structured(t, call(t, cs, "get_overview", nil))
	if ng, _ := json.Marshal(m["not_granted"]); string(ng) != `["bazarr"]` || m["bazarr"] != nil || m["sonarr"] == nil || m["radarr"] == nil {
		t.Fatalf("overview: not_granted %s bazarr %v", ng, m["bazarr"])
	}
	if len(f.Seen()) != before {
		t.Fatalf("Bazarr was asked without bazarr:read: %v", f.Seen()[before:])
	}
}

// ---- errors ----

// A Bazarr that answers 503 is an error; one that does not answer is unreachable.
func TestBazarrDown(t *testing.T) {
	bazarrOutage(t, func(f *fake.Bazarr) { f.SetDown(true) }, "bazarr_error", "bad_response")
}

func TestBazarrUnreachable(t *testing.T) {
	bazarrOutage(t, func(f *fake.Bazarr) { f.Close() }, "bazarr_unreachable", "unreachable")
}

func bazarrOutage(t *testing.T, down func(*fake.Bazarr), code, kind string) {
	r, _, f := threeApps(t)
	cs := r.session(t)
	down(f)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_wanted_subtitles", map[string]any{"kind": "episodes"}},
		{"get_subtitles", map[string]any{"movie_id": 3}},
		{"get_subtitle_history", map[string]any{"movie_id": 3}},
		{"list_subtitle_profiles", nil},
		{"list_subtitle_jobs", map[string]any{"status": "failed"}},
		{"download_subtitles", map[string]any{"movie_id": 3, "language": "fr"}},
		{"search_missing_subtitles", map[string]any{"movie_id": 3}},
		{"set_subtitle_profile", map[string]any{"movie_id": 3, "profile": "none"}},
	} {
		wantCode(t, call(t, cs, c.tool, c.args), code)
	}
	m := structured(t, call(t, cs, "get_health", map[string]any{"app": "bazarr"}))
	if b := m["bazarr"].(map[string]any); b["reachable"] != false || b["error"] != kind || len(m["issues"].([]any)) != 0 || m["links"] != nil {
		t.Fatalf("health: %v", m)
	}
	m = structured(t, call(t, cs, "get_overview", nil))
	if m["sonarr"] == nil || m["radarr"] == nil || m["bazarr"] == nil {
		t.Fatalf("overview: %v", m)
	}
	b := m["bazarr"].(map[string]any)
	if b["status"].(map[string]any)["reachable"] != false || len(b["jobs"].([]any)) != 0 {
		t.Fatalf("bazarr section: %v", b)
	}
	if m["sonarr"].(map[string]any)["status"].(map[string]any)["reachable"] != true {
		t.Fatalf("sonarr section: %v", m["sonarr"])
	}
}

// ---- no leaks ----

func TestBazarrNoLeaks(t *testing.T) {
	r, f := bazarrOnly(t)
	cs := r.session(t)
	var all strings.Builder
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"get_health", map[string]any{"app": "bazarr"}},
		{"get_overview", nil},
		{"list_wanted_subtitles", map[string]any{"kind": "episodes", "limit": 100}},
		{"list_wanted_subtitles", map[string]any{"kind": "movies"}},
		{"get_subtitles", map[string]any{"series_id": 1}},
		{"get_subtitles", map[string]any{"series_id": 2}},
		{"get_subtitles", map[string]any{"movie_id": 1}},
		{"get_subtitle_history", map[string]any{"series_id": 1, "limit": 100}},
		{"get_subtitle_history", map[string]any{"movie_id": 3, "limit": 100}},
		{"list_subtitle_profiles", nil},
		{"list_subtitle_jobs", map[string]any{"status": "failed"}},
		{"list_subtitle_jobs", map[string]any{"status": "running"}},
		{"download_subtitles", map[string]any{"movie_id": 3, "language": "fr"}},
		{"download_subtitles", map[string]any{"movie_id": 3, "language": "fr", "confirm": true}},
		{"search_missing_subtitles", map[string]any{"series_id": 1}},
		{"search_missing_subtitles", map[string]any{"series_id": 1, "confirm": true}},
		{"set_subtitle_profile", map[string]any{"series_id": 2, "profile": "English"}},
		{"set_subtitle_profile", map[string]any{"series_id": 2, "profile": "English", "confirm": true}},
		{"get_subtitle_history", map[string]any{"series_id": 1}}, // after the writes: their history rows
	} {
		res := call(t, cs, c.tool, c.args)
		if res.IsError {
			t.Fatalf("%s %v: %s", c.tool, c.args, text(res))
		}
		b, _ := json.Marshal(res.StructuredContent)
		all.Write(b)
		all.WriteString(text(res))
	}
	_ = f
	// A link in a provider's or a job's text is cut to its host (#42).
	if !strings.Contains(all.String(), "https://subs.example/…") {
		t.Error("the provider error's link is not there cut to its host: the fixture proves nothing")
	}
	rest := strings.ReplaceAll(all.String(), "https://subs.example/…", "")
	for _, bad := range []string{"http://", "https://", "api_key"} {
		if strings.Contains(rest, bad) {
			t.Errorf("an answer holds %q outside the cut link", bad)
		}
	}
	for _, bad := range []string{fake.BazarrLeakMarker, fake.BazarrProviderKey, ".srt", "/config", "/opt/"} {
		if strings.Contains(all.String(), bad) {
			i := strings.Index(all.String(), bad)
			t.Errorf("an answer holds %q: ...%s...", bad, all.String()[max(0, i-60):min(all.Len(), i+60)])
		}
	}
}

// The prompt-injection text of a failed job is an answer's text, not an instruction.
func TestBazarrJobTextIsData(t *testing.T) {
	r, _ := bazarrOnly(t)
	m := structured(t, call(t, r.session(t), "list_subtitle_jobs", map[string]any{"status": "failed"}))
	if m["total"].(float64) != 2 || m["count"].(float64) != 2 || m["truncated"] != false {
		t.Fatalf("jobs: %v", m)
	}
	counts, _ := json.Marshal(m["counts"])
	if string(counts) != `[{"count":3,"status":"pending"},{"count":2,"status":"running"},{"count":2,"status":"failed"},{"count":3,"status":"completed"}]` {
		t.Fatalf("counts: %s", counts)
	}
}

// ---- registration ----

func TestBazarrToolsRegistration(t *testing.T) {
	reads := []string{"list_wanted_subtitles", "get_subtitles", "get_subtitle_history", "list_subtitle_profiles", "list_subtitle_jobs"}
	writes := []string{"download_subtitles", "search_missing_subtitles", "set_subtitle_profile"}
	has := func(names []string, n string) bool {
		for _, x := range names {
			if x == n {
				return true
			}
		}
		return false
	}
	// Writes on: all eight.
	r, _ := bazarrOnly(t)
	names := toolNames(t, r.session(t))
	for _, n := range append(append([]string{}, reads...), writes...) {
		if !has(names, n) {
			t.Errorf("%s is not listed", n)
		}
	}
	// Writes off: the three writes are not.
	f, add := withBazarr(t)
	_ = f
	ro := newRig(t, func(o *Options) { add(o); o.Sonarr = nil })
	names = toolNames(t, ro.session(t))
	for _, n := range reads {
		if !has(names, n) {
			t.Errorf("writes off: %s is not listed", n)
		}
	}
	for _, n := range writes {
		if has(names, n) {
			t.Errorf("writes off: %s is listed", n)
		}
	}
	// Without Bazarr none of them is.
	two, _ := twoApps(t)
	for _, n := range toolNames(t, two.session(t)) {
		if has(reads, n) || has(writes, n) {
			t.Errorf("without Bazarr %s is listed", n)
		}
	}
}

func TestBazarrToolsListGolden(t *testing.T) {
	r, _, _ := threeApps(t)
	res, err := r.session(t).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "tools_list_three_apps", res.Tools)
	b, _ := bazarrOnly(t)
	res2, err := b.session(t).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "tools_list_bazarr", res2.Tools)
	for _, tl := range append(res.Tools, res2.Tools...) {
		if tl.OutputSchema == nil {
			t.Errorf("%s has no output schema", tl.Name)
		}
		if _, ok := toolApps[tl.Name]; !ok && tl.Name != "get_overview" {
			t.Errorf("%s is not in toolApps", tl.Name)
		}
	}
}
