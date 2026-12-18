package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tests of Radarr's search_releases, grab_release, set_monitored and
// rename_files, and of add_movie, edit_movie and delete_movie, through the
// wire against both fakes.

// rwRig is two apps with the command wait shortened.
func rwRig(t *testing.T, mod func(*Options)) (*rig, *fake.Radarr, *syncBuf) {
	t.Helper()
	f, add := withRadarr(t)
	r, logs := writeRig(t, func(o *Options) {
		add(o)
		if mod != nil {
			mod(o)
		}
	})
	return r, f, logs
}

func rargs(m map[string]any) map[string]any {
	m["app"] = "radarr"
	return m
}

// onlyWrite checks that the Radarr fake saw exactly one write and returns it.
func onlyWrite(t *testing.T, f *fake.Radarr, method, path string) fake.Posted {
	t.Helper()
	w := f.Writes()
	if len(w) != 1 || w[0].Method != method || w[0].Path != "/api/v3"+path {
		t.Fatalf("writes: %+v", w)
	}
	return w[0]
}

func jsonBody(t *testing.T, p fake.Posted) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(p.Body, &m); err != nil {
		t.Fatalf("body %s: %v", p.Body, err)
	}
	return m
}

// rkey finds the key of the release with the guid's indexer and protocol.
func rkey(t *testing.T, out map[string]any, protocol string, approved bool) string {
	t.Helper()
	for _, r := range releases(t, out) {
		if r["protocol"] == protocol && r["approved"] == approved {
			return r["release_key"].(string)
		}
	}
	t.Fatalf("no %s release (approved %v) in %v", protocol, approved, out)
	return ""
}

func noWrites(t *testing.T, r *rig, f *fake.Radarr) {
	t.Helper()
	if len(f.Writes()) != 0 || len(r.fake.Writes()) != 0 {
		t.Fatalf("a write happened: radarr %+v sonarr %+v", f.Writes(), r.fake.Writes())
	}
}

// ---- search_releases and grab_release ----

func TestRadarrSearchReleases(t *testing.T) {
	r, f, _ := rwRig(t, nil)
	cs := r.session(t)
	res := call(t, cs, "search_releases", rargs(map[string]any{"movie_id": 3}))
	out := structured(t, res)
	if out["app"] != "radarr" || out["movie_title"] != "Paper Moons" || out["year"] != float64(2024) || out["count"] != float64(3) {
		t.Fatalf("answer: %v", out)
	}
	rs := releases(t, out)
	for _, x := range rs {
		x["release_key"] = "KEY"
	}
	golden(t, "radarr_w_search_releases", out)
	for _, s := range []string{fake.RadarrLeakMarker, "RadarrGUID", "guid-radarr", "magnet:", "downloadUrl"} {
		if strings.Contains(text(res), s) {
			t.Fatalf("answer holds %q: %s", s, text(res))
		}
	}
	if rs[1]["edition"] != "Extended" || rs[0]["episode_numbers"] != nil {
		t.Fatalf("rows: %v", rs[:2])
	}
	if len(f.Writes()) != 0 {
		t.Fatal("a search wrote")
	}
	// A Sonarr id, an unknown movie and no id are refused before a search.
	before := f.Count("GET /api/v3/release")
	wantCode(t, call(t, cs, "search_releases", rargs(map[string]any{"series_id": 1, "season_number": 1})), CodeInvalidInput)
	wantCode(t, call(t, cs, "search_releases", rargs(map[string]any{"movie_id": 3, "episode_id": 103})), CodeInvalidInput)
	wantCode(t, call(t, cs, "search_releases", rargs(map[string]any{})), CodeInvalidInput)
	wantCode(t, call(t, cs, "search_releases", rargs(map[string]any{"movie_id": 999})), CodeNotFound)
	if f.Count("GET /api/v3/release") != before {
		t.Fatal("a refused search reached the indexers")
	}
	// Sonarr refuses a movie id.
	wantCode(t, call(t, cs, "search_releases", map[string]any{"app": "sonarr", "movie_id": 3}), CodeInvalidInput)
}

func TestRadarrGrabPreviewThenConfirm(t *testing.T) {
	r, f, logs := rwRig(t, nil)
	cs := r.session(t)
	key := rkey(t, structured(t, call(t, cs, "search_releases", rargs(map[string]any{"movie_id": 3}))), "usenet", true)
	prev := structured(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": key})))
	golden(t, "radarr_w_grab_release_preview", scrubRelease(prev))
	if prev["movie_title"] != "Paper Moons" || prev["movie_id"] != float64(3) || prev["confirmed"] != false {
		t.Fatalf("preview: %v", prev)
	}
	noWrites(t, r, f)
	done := structured(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": key, "confirm": true})))
	golden(t, "radarr_w_grab_release_confirm", scrubRelease(done))
	p := onlyWrite(t, f, "POST", "/release")
	if b := jsonBody(t, p); len(b) != 2 || b["guid"] != fake.RadarrGUIDApproved || b["indexerId"] != float64(1) {
		t.Fatalf("body: %s", p.Body)
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("Sonarr was written")
	}
	wantCode(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": key, "confirm": true})), CodeReleaseExpired)
	if len(f.Writes()) != 1 {
		t.Fatal("a retry wrote")
	}
	l := logs.String()
	if !strings.Contains(l, "grab_release start") || !strings.Contains(l, "app=radarr") || strings.Contains(l, fake.RadarrGUIDApproved) {
		t.Fatalf("logs: %s", l)
	}
}

func TestRadarrGrabRejectedNeedsAllow(t *testing.T) {
	r, f, _ := rwRig(t, nil)
	cs := r.session(t)
	key := rkey(t, structured(t, call(t, cs, "search_releases", rargs(map[string]any{"movie_id": 3}))), "usenet", false)
	prev := structured(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": key})))
	golden(t, "radarr_w_grab_release_preview_rejected", scrubRelease(prev))
	wantCode(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": key, "confirm": true})), CodeRejected)
	noWrites(t, r, f)
	structured(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": key, "confirm": true, "allow_rejected": true})))
	onlyWrite(t, f, "POST", "/release")
}

// A key is bound to the app that issued it, and keys expire.
func TestRadarrGrabKeysBoundToApp(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)}
	r, f, _ := rwRig(t, func(o *Options) { o.Now = clock.Now })
	cs := r.session(t)
	rk := rkey(t, structured(t, call(t, cs, "search_releases", rargs(map[string]any{"movie_id": 3}))), "usenet", true)
	sk := keyOf(t, releases(t, structured(t, call(t, cs, "search_releases", map[string]any{"app": "sonarr", "episode_id": releaseEpisode}))), "WEBDL-1080p")
	for _, c := range []struct{ app, key string }{{"sonarr", rk}, {"radarr", sk}} {
		for _, confirm := range []bool{false, true} {
			wantCode(t, call(t, cs, "grab_release", map[string]any{"app": c.app, "release_key": c.key, "confirm": confirm}), CodeReleaseExpired)
		}
	}
	noWrites(t, r, f)
	clock.Add(ReleaseKeyTTL + time.Second)
	wantCode(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": rk})), CodeReleaseExpired)
	wantCode(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": rk, "confirm": true})), CodeReleaseExpired)
	noWrites(t, r, f)
	// Radarr's own cache expired: the grab answers 404 and the key is dropped.
	clock.Add(-ReleaseKeyTTL)
	rk = rkey(t, structured(t, call(t, cs, "search_releases", rargs(map[string]any{"movie_id": 3}))), "usenet", true)
	f.ExpireReleases()
	wantCode(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": rk, "confirm": true})), CodeReleaseExpired)
	wantCode(t, call(t, cs, "grab_release", rargs(map[string]any{"release_key": rk})), CodeReleaseExpired)
}

// ---- set_monitored ----

func TestRadarrSetMonitoredMovie(t *testing.T) {
	r, f, logs := rwRig(t, nil)
	cs := r.session(t)
	// Movie 5 is unmonitored: turn it on.
	args := rargs(map[string]any{"movie_id": 5, "monitored": true})
	prev := structured(t, call(t, cs, "set_monitored", args))
	golden(t, "radarr_w_set_monitored_movie_preview", prev)
	noWrites(t, r, f)
	args["confirm"] = true
	golden(t, "radarr_w_set_monitored_movie_confirm", structured(t, call(t, cs, "set_monitored", args)))
	p := onlyWrite(t, f, "PUT", "/movie/editor")
	if b := jsonBody(t, p); len(b) != 2 || b["monitored"] != true || b["movieIds"].([]any)[0] != float64(5) {
		t.Fatalf("body: %s", p.Body)
	}
	if mon, _, _, _ := f.MovieState(5); !mon {
		t.Fatal("not monitored")
	}
	if !strings.Contains(logs.String(), "set_monitored start") || !strings.Contains(logs.String(), "app=radarr") {
		t.Fatalf("logs: %s", logs.String())
	}
	// Already in that state: said plainly, confirm sends nothing.
	args["confirm"] = false
	same := structured(t, call(t, cs, "set_monitored", args))
	if len(same["changes"].([]any)) != 0 || len(same["effects"].([]any)) != 1 {
		t.Fatalf("same: %v", same)
	}
	args["confirm"] = true
	wantCode(t, call(t, cs, "set_monitored", args), CodeNothingToChange)
	if len(f.Writes()) != 1 {
		t.Fatal("a no-op confirm wrote")
	}
	// And off again.
	off := rargs(map[string]any{"movie_id": 5, "monitored": false, "confirm": true})
	structured(t, call(t, cs, "set_monitored", off))
	if mon, _, _, _ := f.MovieState(5); mon || len(f.Writes()) != 2 {
		t.Fatal("not unmonitored")
	}
}

func TestRadarrSetMonitoredCollection(t *testing.T) {
	r, f, _ := rwRig(t, nil)
	cs := r.session(t)
	args := rargs(map[string]any{"collection_id": 2, "monitored": true})
	prev := structured(t, call(t, cs, "set_monitored", args))
	golden(t, "radarr_w_set_monitored_collection_preview", prev)
	if prev["missing_count"] != float64(2) || len(prev["missing_movies"].([]any)) != 2 ||
		!strings.Contains(prev["effects"].([]any)[0].(string), "Radarr adds the 2 movies of this collection that are not in the library") {
		t.Fatalf("preview: %v", prev)
	}
	noWrites(t, r, f)
	args["confirm"] = true
	done := structured(t, call(t, cs, "set_monitored", args))
	golden(t, "radarr_w_set_monitored_collection_confirm", done)
	p := onlyWrite(t, f, "PUT", "/collection")
	b := jsonBody(t, p)
	if len(b) != 2 || b["monitored"] != true || b["collectionIds"].([]any)[0] != float64(2) {
		t.Fatalf("body: %s", p.Body)
	}
	if !f.CollectionMonitored(2) || done["missing_count"] != float64(2) {
		t.Fatalf("done: %v", done)
	}
	// Off: the movies keep their monitoring, and nothing is listed as added.
	offArgs := rargs(map[string]any{"collection_id": 2, "monitored": false})
	off := structured(t, call(t, cs, "set_monitored", offArgs))
	if e := off["effects"].([]any); len(e) != 1 || e[0] != "The movies already in the library keep their own monitoring." {
		t.Fatalf("off: %v", off)
	}
	wantCode(t, call(t, cs, "set_monitored", rargs(map[string]any{"collection_id": 99, "monitored": true})), CodeNotFound)
}

func TestRadarrSetMonitoredInputs(t *testing.T) {
	r, f, _ := rwRig(t, nil)
	cs := r.session(t)
	for name, a := range map[string]map[string]any{
		"both":         rargs(map[string]any{"movie_id": 1, "collection_id": 1, "monitored": true, "confirm": true}),
		"neither":      rargs(map[string]any{"monitored": true, "confirm": true}),
		"series_id":    rargs(map[string]any{"series_id": 1, "monitored": true, "confirm": true}),
		"seasons":      rargs(map[string]any{"movie_id": 1, "season_numbers": []int{1}, "monitored": true}),
		"episodes":     rargs(map[string]any{"movie_id": 1, "episode_ids": []int{103}, "monitored": true}),
		"new items":    rargs(map[string]any{"movie_id": 1, "monitor_new_items": "all", "monitored": true}),
		"sonarr movie": {"app": "sonarr", "movie_id": 1, "monitored": true},
		"sonarr coll":  {"app": "sonarr", "collection_id": 1, "monitored": true},
	} {
		if code := errCode(t, call(t, cs, "set_monitored", a)); code != CodeInvalidInput {
			t.Errorf("%s: %s", name, code)
		}
	}
	wantCode(t, call(t, cs, "set_monitored", rargs(map[string]any{"movie_id": 999, "monitored": true})), CodeNotFound)
	noWrites(t, r, f)
	for _, s := range f.Seen() {
		if strings.HasPrefix(s, "PUT") {
			t.Fatalf("a refused call sent %s", s)
		}
	}
}

// ---- rename_files ----

func TestRadarrRenameFiles(t *testing.T) {
	r, f, logs := rwRig(t, nil)
	cs := r.session(t)
	args := rargs(map[string]any{"movie_id": 3})
	prev := structured(t, call(t, cs, "rename_files", args))
	golden(t, "radarr_w_rename_files_preview", prev)
	if prev["count"] != float64(1) || prev["movie_title"] != "Paper Moons" {
		t.Fatalf("preview: %v", prev)
	}
	noWrites(t, r, f)
	// Confirm needs the plan id of the preview, and a wrong one is refused.
	args["confirm"] = true
	wantCode(t, call(t, cs, "rename_files", args), CodeInvalidInput)
	args["plan_id"] = "0000000000000000"
	wantCode(t, call(t, cs, "rename_files", args), CodePreviewChanged)
	noWrites(t, r, f)
	args["plan_id"] = prev["plan_id"]
	done := structured(t, call(t, cs, "rename_files", args))
	scrub := done["command"].(map[string]any)
	scrub["started"], scrub["ended"], scrub["duration_seconds"] = "T", "T", nil
	golden(t, "radarr_w_rename_files_confirm", done)
	p := onlyWrite(t, f, "POST", "/command")
	if b := jsonBody(t, p); b["name"] != "RenameFiles" || b["movieId"] != float64(3) || len(b["files"].([]any)) != 1 || b["files"].([]any)[0] != float64(13) {
		t.Fatalf("body: %s", p.Body)
	}
	if n := f.PendingRenames(3); n != 0 {
		t.Fatalf("%d renames left", n)
	}
	if !strings.Contains(logs.String(), "rename_files start") || !strings.Contains(logs.String(), "app=radarr") {
		t.Fatalf("logs: %s", logs.String())
	}
	// Nothing left to rename: said plainly; the confirm sends nothing.
	again := structured(t, call(t, cs, "rename_files", rargs(map[string]any{"movie_id": 3})))
	if again["count"] != float64(0) || len(again["files"].([]any)) != 0 {
		t.Fatalf("again: %v", again)
	}
	wantCode(t, call(t, cs, "rename_files", rargs(map[string]any{"movie_id": 3, "confirm": true, "plan_id": again["plan_id"]})), CodeNothingToRename)
	if len(f.Writes()) != 1 {
		t.Fatal("a nothing-to-rename confirm wrote")
	}
	// Sonarr ids are refused for Radarr, a movie id for Sonarr.
	wantCode(t, call(t, cs, "rename_files", rargs(map[string]any{"series_id": 1})), CodeInvalidInput)
	wantCode(t, call(t, cs, "rename_files", rargs(map[string]any{"movie_id": 3, "season_number": 1})), CodeInvalidInput)
	wantCode(t, call(t, cs, "rename_files", map[string]any{"app": "sonarr", "movie_id": 3}), CodeInvalidInput)
	wantCode(t, call(t, cs, "rename_files", rargs(map[string]any{"movie_id": 999})), CodeNotFound)
}

// ---- add_movie ----

func TestRadarrAddMovie(t *testing.T) {
	r, f, logs := rwRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"tmdb_id": 800010, "quality_profile": "Ultra-HD", "minimum_availability": "in_cinemas", "search": true}
	prev := structured(t, call(t, cs, "add_movie", args))
	golden(t, "radarr_w_add_movie_preview", prev)
	if prev["app"] != "radarr" || prev["title"] != "Night Market" || prev["already_in_library"] != false {
		t.Fatalf("preview: %v", prev)
	}
	noWrites(t, r, f)
	args["confirm"] = true
	done := structured(t, call(t, cs, "add_movie", args))
	golden(t, "radarr_w_add_movie_confirm", done)
	id := int(done["movie_id"].(float64))
	if !f.HasMovie(id) || id < 10 {
		t.Fatalf("not added: %v", done)
	}
	p := onlyWrite(t, f, "POST", "/movie")
	b := jsonBody(t, p)
	opts := b["addOptions"].(map[string]any)
	if b["qualityProfileId"] != float64(2) || b["rootFolderPath"] != "/movies/" || b["monitored"] != true || b["minimumAvailability"] != "inCinemas" ||
		opts["monitor"] != "movieOnly" || opts["searchForMovie"] != true || strings.Contains(string(p.Body), "movieAndCollection") {
		t.Fatalf("body: %s", p.Body)
	}
	if l := logs.String(); !strings.Contains(l, "add_movie start") || !strings.Contains(l, "app=radarr") {
		t.Fatalf("logs: %s", l)
	}
	wantCode(t, call(t, cs, "add_movie", args), CodeAlreadyAdded)
	// monitor none sends monitored false.
	structured(t, call(t, cs, "add_movie", map[string]any{"tmdb_id": 800011, "quality_profile": "1", "monitor": "none", "confirm": true}))
	w := f.Writes()
	if len(w) != 2 || jsonBody(t, w[1])["monitored"] != false || jsonBody(t, w[1])["addOptions"].(map[string]any)["monitor"] != "none" {
		t.Fatalf("writes: %+v", w)
	}
}

func TestRadarrAddMovieRefusals(t *testing.T) {
	r, f, _ := rwRig(t, nil)
	cs := r.session(t)
	wantCode(t, call(t, cs, "add_movie", map[string]any{"tmdb_id": 800010}), CodeChooseProfile)
	res := call(t, cs, "add_movie", map[string]any{"tmdb_id": 800010, "quality_profile": "Nope"})
	wantCode(t, res, CodeChooseProfile)
	if !strings.Contains(text(res), "HD Bluray and WEB") || !strings.Contains(text(res), "Ultra-HD") {
		t.Fatalf("the choices are not listed: %s", text(res))
	}
	wantCode(t, call(t, cs, "add_movie", map[string]any{"tmdb_id": 800010, "quality_profile": "2", "root_folder": "/elsewhere"}), CodeChooseRootFolder)
	wantCode(t, call(t, cs, "add_movie", map[string]any{"tmdb_id": 999999, "quality_profile": "2"}), CodeNotFound)
	wantCode(t, call(t, cs, "add_movie", map[string]any{"tmdb_id": 800010, "quality_profile": "2", "monitor": "movie_and_collection", "confirm": true}), CodeInvalidInput)
	wantCode(t, call(t, cs, "add_movie", map[string]any{"tmdb_id": 800010, "quality_profile": "2", "monitor": "movieAndCollection"}), CodeInvalidInput)
	wantCode(t, call(t, cs, "add_movie", map[string]any{"tmdb_id": 800010, "quality_profile": "2", "minimum_availability": "soon"}), CodeInvalidInput)
	wantCode(t, call(t, cs, "add_movie", map[string]any{"tmdb_id": 0, "quality_profile": "2"}), CodeInvalidInput)
	// In the library already: the preview says so, the confirm is refused with its id.
	prev := structured(t, call(t, cs, "add_movie", map[string]any{"tmdb_id": 800001, "quality_profile": "2"}))
	if prev["already_in_library"] != true || prev["movie_id"] != float64(1) {
		t.Fatalf("preview: %v", prev)
	}
	res = call(t, cs, "add_movie", map[string]any{"tmdb_id": 800001, "quality_profile": "2", "confirm": true})
	wantCode(t, res, CodeAlreadyAdded)
	if !strings.Contains(text(res), "movie_id 1") {
		t.Fatal(text(res))
	}
	noWrites(t, r, f)
}

// ---- edit_movie ----

func TestRadarrEditMovie(t *testing.T) {
	r, f, _ := rwRig(t, nil)
	cs := r.session(t)
	// Movie 3: profile 2, minimum availability inCinemas.
	args := map[string]any{"movie_id": 3, "quality_profile": "2", "minimum_availability": "released"}
	prev := structured(t, call(t, cs, "edit_movie", args))
	golden(t, "radarr_w_edit_movie_preview", prev)
	if ch := prev["changes"].([]any); len(ch) != 1 || ch[0] != "minimum_availability: in_cinemas → released" {
		t.Fatalf("only what differs: %v", prev)
	}
	noWrites(t, r, f)
	args["confirm"] = true
	golden(t, "radarr_w_edit_movie_confirm", structured(t, call(t, cs, "edit_movie", args)))
	p := onlyWrite(t, f, "PUT", "/movie/editor")
	b := jsonBody(t, p)
	if len(b) != 2 || b["minimumAvailability"] != "released" || b["movieIds"].([]any)[0] != float64(3) {
		t.Fatalf("body sent more than the difference: %s", p.Body)
	}
	if _, prof, avail, _ := f.MovieState(3); prof != 2 || avail != "released" {
		t.Fatalf("state: %d %s", prof, avail)
	}
	// Both differ: both are sent. Nothing differs: said, and nothing sent.
	structured(t, call(t, cs, "edit_movie", map[string]any{"movie_id": 3, "quality_profile": "HD Bluray and WEB", "minimum_availability": "tba", "confirm": true}))
	if b := jsonBody(t, f.Writes()[1]); b["qualityProfileId"] != float64(1) || b["minimumAvailability"] != "tba" {
		t.Fatalf("body: %v", b)
	}
	same := map[string]any{"movie_id": 3, "quality_profile": "1", "minimum_availability": "tba"}
	if ch := structured(t, call(t, cs, "edit_movie", same))["changes"].([]any); len(ch) != 0 {
		t.Fatalf("changes: %v", ch)
	}
	same["confirm"] = true
	wantCode(t, call(t, cs, "edit_movie", same), CodeNothingToChange)
	wantCode(t, call(t, cs, "edit_movie", map[string]any{"movie_id": 3}), CodeInvalidInput)
	wantCode(t, call(t, cs, "edit_movie", map[string]any{"movie_id": 3, "minimum_availability": "soon"}), CodeInvalidInput)
	wantCode(t, call(t, cs, "edit_movie", map[string]any{"movie_id": 3, "quality_profile": "Nope"}), CodeChooseProfile)
	wantCode(t, call(t, cs, "edit_movie", map[string]any{"movie_id": 999, "quality_profile": "1"}), CodeNotFound)
	if len(f.Writes()) != 2 {
		t.Fatalf("writes: %+v", f.Writes())
	}
}

// ---- delete_movie ----

func TestRadarrDeleteMovie(t *testing.T) {
	r, f, logs := rwRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"movie_id": 6, "delete_files": true, "add_import_exclusion": true}
	prev := structured(t, call(t, cs, "delete_movie", args))
	golden(t, "radarr_w_delete_movie_preview", prev)
	if prev["warning"] != "files will be permanently deleted" || !strings.HasPrefix(prev["question"].(string), "Are you sure you want to delete \"Copper Hill\" (2018) from Radarr?") {
		t.Fatalf("preview: %v", prev)
	}
	noWrites(t, r, f)
	if !f.HasMovie(6) {
		t.Fatal("preview deleted")
	}
	args["confirm"] = true
	golden(t, "radarr_w_delete_movie_confirm", structured(t, call(t, cs, "delete_movie", args)))
	p := onlyWrite(t, f, "DELETE", "/movie/6")
	if !strings.Contains(p.Query, "deleteFiles=true") || !strings.Contains(p.Query, "addImportExclusion=true") || f.HasMovie(6) {
		t.Fatalf("query %q", p.Query)
	}
	if l := logs.String(); !strings.Contains(l, "delete_movie start") || !strings.Contains(l, "app=radarr") {
		t.Fatalf("logs: %s", l)
	}
	wantCode(t, call(t, cs, "delete_movie", args), CodeNotFound)
	// Files stay, and a recycle bin changes the question.
	f.Set(func(x *fake.Radarr) { x.RecycleBin = "/recycle" })
	m := structured(t, call(t, cs, "delete_movie", map[string]any{"movie_id": 9, "delete_files": true}))
	if m["recycle_bin"] != "set" || m["warning"] != nil || !strings.Contains(m["question"].(string), "to the recycle bin") {
		t.Fatalf("recycle: %v", m)
	}
	m = structured(t, call(t, cs, "delete_movie", map[string]any{"movie_id": 9}))
	if !strings.Contains(m["question"].(string), "Its files stay on disk.") {
		t.Fatalf("keep: %v", m)
	}
}

// ---- scopes and registration ----

func TestRadarrWriteScopes(t *testing.T) {
	r, f, _ := rwRig(t, nil)
	cs := r.sessionWith(t, r.auth.tokenScope(t, "nowrite", resource, time.Hour, "sonarr:read sonarr:write radarr:read offline_access"))
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"search_releases", rargs(map[string]any{"movie_id": 3})},
		{"grab_release", rargs(map[string]any{"release_key": unknownKey, "confirm": true})},
		{"set_monitored", rargs(map[string]any{"movie_id": 5, "monitored": true, "confirm": true})},
		{"rename_files", rargs(map[string]any{"movie_id": 3, "confirm": true, "plan_id": "x"})},
		{"add_movie", map[string]any{"tmdb_id": 800010, "quality_profile": "2", "confirm": true}},
		{"edit_movie", map[string]any{"movie_id": 3, "quality_profile": "1", "confirm": true}},
		{"delete_movie", map[string]any{"movie_id": 6, "confirm": true}},
	} {
		wantCode(t, call(t, cs, c.tool, c.args), CodeInsufficientScope)
	}
	noWrites(t, r, f)
	// radarr:write without radarr:delete may do everything but delete.
	cs = r.sessionWith(t, r.auth.tokenScope(t, "nodelete", resource, time.Hour, "radarr:read radarr:write offline_access"))
	wantCode(t, call(t, cs, "delete_movie", map[string]any{"movie_id": 6, "confirm": true}), CodeInsufficientScope)
	wantCode(t, call(t, cs, "delete_movie", map[string]any{"movie_id": 6}), CodeInsufficientScope)
	structured(t, call(t, cs, "edit_movie", map[string]any{"movie_id": 3, "minimum_availability": "released"}))
	noWrites(t, r, f)
}

func TestRadarrMovieToolsRegistration(t *testing.T) {
	// Without Radarr, none of the three is listed.
	r, _ := writeRig(t, nil)
	for _, n := range toolNames(t, r.session(t)) {
		if n == "add_movie" || n == "edit_movie" || n == "delete_movie" {
			t.Errorf("%s is listed without Radarr", n)
		}
	}
	// With Radarr: writes give add and edit, delete gives delete_movie.
	for _, c := range []struct {
		writes, del bool
		want        []string
	}{{true, true, []string{"add_movie", "delete_movie", "edit_movie"}}, {true, false, []string{"add_movie", "edit_movie"}}, {false, false, nil}} {
		_, add := withRadarr(t)
		rr := newRig(t, func(o *Options) { add(o); o.Writes, o.Delete = c.writes, c.del })
		var got []string
		res, err := rr.session(t).ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range res.Tools {
			if tl.Name == "add_movie" || tl.Name == "edit_movie" || tl.Name == "delete_movie" {
				got = append(got, tl.Name)
				checkOwnTool(t, tl)
			}
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") && !sameSet(got, c.want) {
			t.Errorf("writes %v delete %v: %v, want %v", c.writes, c.del, got, c.want)
		}
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		found := false
		for _, y := range b {
			found = found || x == y
		}
		if !found {
			return false
		}
	}
	return true
}

func checkOwnTool(t *testing.T, tl *sdk.Tool) {
	t.Helper()
	if n := len(tl.Description); n >= 420 || !strings.HasSuffix(tl.Description, untrustedRadarr) {
		t.Errorf("%s: description %d characters, ends %q", tl.Name, n, tl.Description[max(0, len(tl.Description)-30):])
	}
	if tl.Annotations == nil || tl.Annotations.ReadOnlyHint {
		t.Errorf("%s: annotations %+v", tl.Name, tl.Annotations)
	}
	if d := tl.Annotations.DestructiveHint; d == nil || *d != (tl.Name == "delete_movie") {
		t.Errorf("%s: destructive hint", tl.Name)
	}
}
