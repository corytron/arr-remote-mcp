package mcp

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Radarr's side of run_command, manual_import, remove_from_queue,
// mark_failed and remove_blocklist (issue #74, multi-app.md §5.1, §5.4).

const (
	rdBlockedPath = "/downloads/complete/Tidewater.Run.2026.2160p.WEB-DL-EXAMPLE/tidewater.run.mkv"
	rdMysteryPath = "/downloads/complete/Mystery.Film.2025.1080p.mystery.release/mystery.mkv"
	rdSamplePath  = "/downloads/complete/Mystery.Film.2025.1080p.mystery.release/sample.mkv"
)

func withApp(args map[string]any) map[string]any {
	args["app"] = "radarr"
	return args
}

// jsonOf decodes a posted body.
func jsonOf(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("body %s: %v", b, err)
	}
	return m
}

// slowRadarr is a rig whose commands are still running when the call
// returns, and stay so: the poll that frees the lock never comes.
func slowRadarr(t *testing.T) (*rig, *fake.Radarr) {
	t.Helper()
	f, add := withRadarr(t)
	return newRig(t, func(o *Options) {
		add(o)
		o.Writes, o.Delete = true, true
		o.ResponseWait, o.CommandPoll = 30*time.Millisecond, time.Hour
	}), f
}

// changes are the writes that are not the reprocess (POST /manualimport),
// which changes nothing.
func changes(fr *fake.Radarr) []fake.Posted {
	var out []fake.Posted
	for _, w := range fr.Writes() {
		if w.Path != "/api/v3/manualimport" {
			out = append(out, w)
		}
	}
	return out
}

func wantApp(t *testing.T, m map[string]any) {
	t.Helper()
	if m["app"] != "radarr" {
		t.Fatalf("app = %v, want radarr: %v", m["app"], m)
	}
}

// ---- run_command ----

func TestRadarrRunCommandBodies(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	for i, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"name": "MoviesSearch", "movie_ids": []int{1, 3}}, `{"movieIds":[1,3],"name":"MoviesSearch"}`},
		{map[string]any{"name": "RefreshMovie", "movie_ids": []int{2}}, `{"movieIds":[2],"name":"RefreshMovie"}`},
		{map[string]any{"name": "RefreshMovie"}, `{"name":"RefreshMovie"}`},
		{map[string]any{"name": "RescanMovie", "movie_ids": []int{4}}, `{"movieId":4,"name":"RescanMovie"}`},
		{map[string]any{"name": "RescanMovie"}, `{"name":"RescanMovie"}`},
		{map[string]any{"name": "RssSync"}, `{"name":"RssSync"}`},
		{map[string]any{"name": "DownloadedMoviesScan"}, `{"name":"DownloadedMoviesScan"}`},
		{map[string]any{"name": "DownloadedMoviesScan", "path": "/downloads/manual"}, `{"name":"DownloadedMoviesScan","path":"/downloads/manual"}`},
		{map[string]any{"name": "RefreshMonitoredDownloads"}, `{"name":"RefreshMonitoredDownloads"}`},
		{map[string]any{"name": "CheckHealth"}, `{"name":"CheckHealth"}`},
	} {
		m := structured(t, call(t, cs, "run_command", withApp(c.args)))
		wantApp(t, m)
		if m["state"] != "completed" || m["result"] != "successful" || m["name"] != c.args["name"] {
			t.Fatalf("%v: %v", c.args, m)
		}
		if i == 0 {
			golden(t, "radarr_w_run_command_completed", m)
		}
		w := fr.Writes()
		if len(w) != i+1 || w[i].Method != "POST" || w[i].Path != "/api/v3/command" {
			t.Fatalf("%v: writes %+v", c.args, w)
		}
		var got, want map[string]any
		got, want = jsonOf(t, w[i].Body), jsonOf(t, []byte(c.want))
		gb, _ := json.Marshal(got)
		wb, _ := json.Marshal(want)
		if string(gb) != string(wb) {
			t.Fatalf("body %s, want %s", w[i].Body, c.want)
		}
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("Sonarr was written to")
	}
}

func TestRadarrRunCommandRefused(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	for _, c := range []struct {
		args map[string]any
		code string
	}{
		{map[string]any{"name": "MoviesSearch"}, CodeInvalidInput},
		{map[string]any{"name": "MoviesSearch", "movie_ids": []int{}}, CodeInvalidInput},
		{map[string]any{"name": "MoviesSearch", "movie_ids": []int{0}}, CodeInvalidInput},
		{map[string]any{"name": "MoviesSearch", "movie_ids": []int{1, 1}}, CodeInvalidInput},
		{map[string]any{"name": "RescanMovie", "movie_ids": []int{1, 2}}, CodeInvalidInput},
		{map[string]any{"name": "RssSync", "movie_ids": []int{1}}, CodeInvalidInput},
		{map[string]any{"name": "CheckHealth", "path": "/x"}, CodeInvalidInput},
		{map[string]any{"name": "DownloadedMoviesScan", "path": "relative"}, CodeInvalidInput},
		{map[string]any{"name": "RefreshSeries"}, CodeInvalidCommand},
		{map[string]any{"name": "EpisodeSearch", "episode_ids": []int{1}}, CodeInvalidInput},
		{map[string]any{"name": "ManualImport"}, CodeInvalidCommand},
		{map[string]any{"name": "RenameFiles", "movie_ids": []int{1}}, CodeInvalidCommand},
		{map[string]any{"name": "MissingMoviesSearch"}, CodeInvalidCommand},
		{map[string]any{"name": "RefreshMovie", "series_id": 1}, CodeInvalidInput},
		{map[string]any{"name": "RssSync", "season_number": 1}, CodeInvalidInput},
	} {
		before := len(fr.Seen())
		res := call(t, cs, "run_command", withApp(c.args))
		wantCode(t, res, c.code)
		if n := len(fr.Seen()); n != before {
			t.Fatalf("%v: Radarr was asked %d times", c.args, n-before)
		}
	}
	if m := text(call(t, cs, "run_command", withApp(map[string]any{"name": "RefreshSeries"}))); !strings.Contains(m, "MoviesSearch") || strings.Contains(m, "RefreshSeries,") {
		t.Fatalf("the refusal does not list Radarr's names: %s", m)
	}
	// An unknown movie is a read of that movie, and no write.
	wantCode(t, call(t, cs, "run_command", withApp(map[string]any{"name": "MoviesSearch", "movie_ids": []int{1, 999}})), CodeNotFound)
	if len(fr.Writes()) != 0 || len(r.fake.Writes()) != 0 {
		t.Fatalf("a refused command was posted: %+v %+v", fr.Writes(), r.fake.Writes())
	}
}

func TestRadarrRunCommandRunningHoldsLock(t *testing.T) {
	r, fr := slowRadarr(t)
	cs := r.session(t)
	m := structured(t, call(t, cs, "run_command", withApp(map[string]any{"name": "MoviesSearch", "movie_ids": []int{1}})))
	if m["state"] != "running" || m["command_id"].(float64) == 0 {
		t.Fatalf("not running: %v", m)
	}
	wantCode(t, call(t, cs, "run_command", withApp(map[string]any{"name": "MoviesSearch", "movie_ids": []int{3}})), CodeBusy)
	if n := len(fr.Writes()); n != 1 {
		t.Fatalf("%d writes", n)
	}
	// Another command is free, and Sonarr's lock of the same name is its own.
	if m := structured(t, call(t, cs, "run_command", withApp(map[string]any{"name": "RssSync"}))); m["state"] != "running" {
		t.Fatalf("rss: %v", m)
	}
	if m := structured(t, call(t, cs, "run_command", map[string]any{"app": "sonarr", "name": "RssSync"})); m["app"] != "sonarr" {
		t.Fatalf("sonarr: %v", m)
	}
}

// ---- manual_import ----

func TestRadarrManualImportSingle(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	args := withApp(map[string]any{"download_id": fake.RadarrDLBlocked, "files": []any{map[string]any{"path": rdBlockedPath}}})
	prev := structured(t, call(t, cs, "manual_import", args))
	golden(t, "radarr_w_manual_import_preview", prev)
	wantApp(t, prev)
	if len(changes(fr)) != 0 {
		t.Fatal("preview wrote")
	}
	files := prev["files"].([]any)
	f := files[0].(map[string]any)
	if f["movie_title"] != "Tidewater Run" || f["importable"] != true || f["movie_id"].(float64) != 8 {
		t.Fatalf("file: %v", f)
	}
	if _, has := f["episodes"]; has {
		t.Fatalf("episodes in a movie file: %v", f)
	}
	// The reprocess is a POST that changes nothing: it is the only write seen.
	for _, w := range fr.Writes() {
		if w.Path == "/api/v3/command" {
			t.Fatal("preview posted a command")
		}
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "manual_import", args))
	golden(t, "radarr_w_manual_import_confirm", done)
	wantApp(t, done)
	if done["confirmed"] != true || done["imported_count"].(float64) != 1 || done["command"].(map[string]any)["state"] != "completed" {
		t.Fatalf("confirm: %v", done)
	}
	var cmd *fake.Posted
	w := fr.Writes()
	for i := range w {
		if w[i].Path == "/api/v3/command" {
			cmd = &w[i]
		}
	}
	if cmd == nil {
		t.Fatal("no command posted")
	}
	body := jsonOf(t, cmd.Body)
	files2 := body["files"].([]any)
	if body["name"] != "ManualImport" || body["importMode"] != "auto" || len(files2) != 1 {
		t.Fatalf("body: %s", cmd.Body)
	}
	f0 := files2[0].(map[string]any)
	if f0["path"] != rdBlockedPath || f0["movieId"].(float64) != 8 || f0["downloadId"] != fake.RadarrDLBlocked {
		t.Fatalf("file body: %v", f0)
	}
	for _, k := range []string{"seriesId", "episodeIds", "releaseType"} {
		if _, has := f0[k]; has {
			t.Fatalf("a Sonarr key %s in the body: %v", k, f0)
		}
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("Sonarr was written to")
	}
}

func TestRadarrManualImportCorrections(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	file := func(extra map[string]any) []any {
		f := map[string]any{"path": rdMysteryPath}
		for k, v := range extra {
			f[k] = v
		}
		return []any{f}
	}
	// The unknown movie is not importable until a movie is named.
	prev := structured(t, call(t, cs, "manual_import", withApp(map[string]any{"download_id": fake.RadarrDLPending, "files": file(nil)})))
	f := prev["files"].([]any)[0].(map[string]any)
	if f["importable"] != false || f["movie_id"] != nil {
		t.Fatalf("unmatched file: %v", f)
	}
	wantCode(t, call(t, cs, "manual_import", withApp(map[string]any{"download_id": fake.RadarrDLPending, "files": file(nil), "confirm": true})), CodeNothingToImport)
	for _, w := range fr.Writes() {
		if w.Path == "/api/v3/command" {
			t.Fatal("a refused import posted a command")
		}
	}
	// A corrected movie, quality, languages and release group.
	args := withApp(map[string]any{"download_id": fake.RadarrDLPending,
		"files": file(map[string]any{"movie_id": 5, "quality": "Bluray-1080p", "languages": []string{"French"}, "release_group": "FIXED"})})
	prev = structured(t, call(t, cs, "manual_import", args))
	golden(t, "radarr_w_manual_import_corrected", prev)
	f = prev["files"].([]any)[0].(map[string]any)
	ch := strings.Join(toStrings(f["changes"]), " | ")
	for _, want := range []string{"movie (none) → Midnight Ferry", "quality WEBDL-1080p → Bluray-1080p", "languages English → French", "release group (none) → FIXED"} {
		if !strings.Contains(ch, want) {
			t.Fatalf("changes miss %q: %s", want, ch)
		}
	}
	if f["importable"] != true || f["movie_id"].(float64) != 5 || f["movie_title"] != "Midnight Ferry" {
		t.Fatalf("file: %v", f)
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "manual_import", args))
	if done["imported_count"].(float64) != 1 {
		t.Fatalf("confirm: %v", done)
	}
	w := fr.Writes()
	body := jsonOf(t, w[len(w)-1].Body)
	f0 := body["files"].([]any)[0].(map[string]any)
	if f0["movieId"].(float64) != 5 || f0["releaseGroup"] != "FIXED" || f0["quality"].(map[string]any)["quality"].(map[string]any)["name"] != "Bluray-1080p" {
		t.Fatalf("file body: %v", f0)
	}
	// An unknown movie, quality or language, and a file that is not a candidate.
	for _, c := range []struct {
		extra map[string]any
		code  string
	}{
		{map[string]any{"movie_id": 999}, CodeNotFound},
		{map[string]any{"movie_id": -1}, CodeInvalidInput},
		{map[string]any{"quality": "Nope-9000p"}, CodeUnknownQuality},
		{map[string]any{"languages": []string{"Klingon"}}, CodeUnknownLanguage},
	} {
		wantCode(t, call(t, cs, "manual_import", withApp(map[string]any{"download_id": fake.RadarrDLPending, "files": file(c.extra)})), c.code)
	}
	wantCode(t, call(t, cs, "manual_import", withApp(map[string]any{"download_id": fake.RadarrDLPending, "files": []any{map[string]any{"path": "/nope.mkv"}}})), CodeUnknownFile)
}

func TestRadarrManualImportRejectedNeedsAllow(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	fr.RejectPath(rdBlockedPath, "Not an upgrade for existing movie file")
	args := withApp(map[string]any{"download_id": fake.RadarrDLBlocked, "files": []any{map[string]any{"path": rdBlockedPath}}})
	prev := structured(t, call(t, cs, "manual_import", args))
	f := prev["files"].([]any)[0].(map[string]any)
	if f["importable"] != false || len(f["rejections"].([]any)) != 1 {
		t.Fatalf("preview: %v", f)
	}
	args["confirm"] = true
	res := call(t, cs, "manual_import", args)
	wantCode(t, res, CodeNothingToImport)
	if !strings.Contains(text(res), "1 rejected") || !strings.Contains(text(res), "allow_rejected") {
		t.Fatalf("message: %s", text(res))
	}
	for _, w := range fr.Writes() {
		if w.Path == "/api/v3/command" {
			t.Fatal("a rejected file was imported")
		}
	}
	args["allow_rejected"] = true
	done := structured(t, call(t, cs, "manual_import", args))
	if done["imported_count"].(float64) != 1 || len(done["skipped"].([]any)) != 0 {
		t.Fatalf("allow_rejected: %v", done)
	}
	// An unmatched file stays out even then: allow_rejected does not name a movie.
	args = withApp(map[string]any{"download_id": fake.RadarrDLPending, "allow_rejected": true, "confirm": true,
		"files": []any{map[string]any{"path": rdMysteryPath}, map[string]any{"path": rdSamplePath, "movie_id": 5}}})
	done = structured(t, call(t, cs, "manual_import", args))
	sk := done["skipped"].([]any)
	if done["imported_count"].(float64) != 1 || len(sk) != 1 || sk[0].(map[string]any)["error"] != "incomplete" || sk[0].(map[string]any)["path"] != rdMysteryPath {
		t.Fatalf("unmatched: %v", done)
	}
}

func TestRadarrManualImportInputs(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	base := func(f map[string]any) map[string]any {
		f["path"] = rdBlockedPath
		return withApp(map[string]any{"download_id": fake.RadarrDLBlocked, "files": []any{f}})
	}
	before := len(fr.Seen())
	for name, args := range map[string]map[string]any{
		"series_id":       base(map[string]any{"series_id": 1}),
		"season_number":   base(map[string]any{"season_number": 1}),
		"episode_numbers": base(map[string]any{"episode_numbers": []int{1}}),
		"episode_ids":     base(map[string]any{"episode_ids": []int{1}}),
		"release_type":    base(map[string]any{"release_type": "unknown"}),
		"in a download": withApp(map[string]any{"downloads": []any{map[string]any{"download_id": fake.RadarrDLBlocked,
			"files": []any{map[string]any{"path": rdBlockedPath, "series_id": 1}}}}}),
	} {
		res := call(t, cs, "manual_import", args)
		wantCode(t, res, CodeInvalidInput)
		if name != "in a download" && !strings.Contains(text(res), name) {
			t.Errorf("%s: the message does not name the field: %s", name, text(res))
		}
	}
	for _, args := range []map[string]any{
		withApp(map[string]any{"files": []any{map[string]any{"path": rdBlockedPath}}}),
		withApp(map[string]any{"download_id": "a", "folder": "/x", "files": []any{map[string]any{"path": "p"}}}),
		withApp(map[string]any{"folder": "relative", "files": []any{map[string]any{"path": "p"}}}),
		withApp(map[string]any{"download_id": fake.RadarrDLBlocked}),
		withApp(map[string]any{"download_id": fake.RadarrDLBlocked, "files": []any{map[string]any{"path": rdBlockedPath}}, "import_mode": "link"}),
		withApp(map[string]any{"download_id": "a", "downloads": []any{map[string]any{"download_id": "b"}}}),
	} {
		wantCode(t, call(t, cs, "manual_import", args), CodeInvalidInput)
	}
	if n := len(fr.Seen()); n != before {
		t.Fatalf("Radarr was asked %d times", n-before)
	}
}

func TestRadarrManualImportFolder(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	args := withApp(map[string]any{"folder": "/downloads/manual", "import_mode": "copy", "confirm": true,
		"files": []any{map[string]any{"path": "/downloads/manual/Copper.Hill.2018.mkv"}}})
	done := structured(t, call(t, cs, "manual_import", args))
	if done["folder"] != "/downloads/manual" || done["imported_count"].(float64) != 1 {
		t.Fatalf("confirm: %v", done)
	}
	w := fr.Writes()
	body := jsonOf(t, w[len(w)-1].Body)
	if body["importMode"] != "copy" || body["files"].([]any)[0].(map[string]any)["movieId"].(float64) != 6 {
		t.Fatalf("body: %v", body)
	}
}

func TestRadarrManualImportBatch(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	args := withApp(map[string]any{"downloads": []any{
		map[string]any{"download_id": fake.RadarrDLBlocked},
		map[string]any{"download_id": fake.RadarrDLPending, "files": []any{map[string]any{"path": rdMysteryPath, "movie_id": 5}}},
	}})
	prev := structured(t, call(t, cs, "manual_import", args))
	golden(t, "radarr_w_manual_import_batch_preview", prev)
	wantApp(t, prev)
	if prev["importable_count"].(float64) != 2 || prev["blocked_count"].(float64) != 0 {
		t.Fatalf("preview: %v", prev)
	}
	for _, w := range fr.Writes() {
		if w.Path == "/api/v3/command" {
			t.Fatal("preview posted a command")
		}
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "manual_import", args))
	golden(t, "radarr_w_manual_import_batch_confirm", done)
	wantApp(t, done)
	if done["imported_count"].(float64) != 2 || done["command"].(map[string]any)["state"] != "completed" {
		t.Fatalf("confirm: %v", done)
	}
	n := 0
	for _, w := range fr.Writes() {
		if w.Path == "/api/v3/command" {
			n++
			if len(jsonOf(t, w.Body)["files"].([]any)) != 2 {
				t.Fatalf("body: %s", w.Body)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d commands, want one for the batch", n)
	}
	// An unknown download is that download's error, and every one failing
	// the same way is the call's.
	args = withApp(map[string]any{"downloads": []any{map[string]any{"download_id": fake.RadarrDLBlocked}, map[string]any{"download_id": "RDL_nothing"}}})
	prev = structured(t, call(t, cs, "manual_import", args))
	dls := prev["downloads"].([]any)
	if e, _ := dls[1].(map[string]any)["error"].(map[string]any); e == nil || e["code"] != CodeNothingToImport {
		t.Fatalf("download error: %v", dls[1])
	}
}

func TestRadarrManualImportSharesLockWithRemoveFromQueue(t *testing.T) {
	r, fr := slowRadarr(t)
	cs := r.session(t)
	m := structured(t, call(t, cs, "manual_import", withApp(map[string]any{"download_id": fake.RadarrDLBlocked, "confirm": true,
		"files": []any{map[string]any{"path": rdBlockedPath}}})))
	if st, _ := m["command"].(map[string]any); st["state"] != "running" {
		t.Fatalf("import not running: %v", m)
	}
	before := len(changes(fr))
	wantCode(t, call(t, cs, "remove_from_queue", withApp(map[string]any{"download_id": fake.RadarrDLBlocked, "confirm": true})), CodeBusy)
	wantCode(t, call(t, cs, "manual_import", withApp(map[string]any{"download_id": fake.RadarrDLBlocked, "confirm": true,
		"files": []any{map[string]any{"path": rdBlockedPath}}})), CodeBusy)
	wantCode(t, call(t, cs, "manual_import", withApp(map[string]any{"confirm": true, "downloads": []any{
		map[string]any{"download_id": fake.RadarrDLFailed}, map[string]any{"download_id": fake.RadarrDLBlocked}}})), CodeBusy)
	if len(changes(fr)) != before || !fr.HasQueue(602) {
		t.Fatal("a busy call wrote")
	}
	// A preview takes no lock, and another download is free.
	structured(t, call(t, cs, "remove_from_queue", withApp(map[string]any{"download_id": fake.RadarrDLBlocked})))
	structured(t, call(t, cs, "remove_from_queue", withApp(map[string]any{"download_id": fake.RadarrDLFailed, "confirm": true})))
}

// ---- remove_from_queue ----

func TestRadarrRemoveFromQueue(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	args := withApp(map[string]any{"download_id": fake.RadarrDLFailed})
	prev := structured(t, call(t, cs, "remove_from_queue", args))
	golden(t, "radarr_w_remove_from_queue_preview", prev)
	wantApp(t, prev)
	if prev["movie_title"] != "Lighthouse Letters II" || prev["movie_id"].(float64) != 2 || len(fr.Writes()) != 0 || !fr.HasQueue(604) {
		t.Fatalf("preview: %v", prev)
	}
	fx := strings.Join(toStrings(prev["effects"]), " | ")
	if strings.Contains(fx, "Sonarr") || strings.Contains(fx, "episode") || !strings.Contains(fx, "Radarr may grab it again") {
		t.Fatalf("effects: %s", fx)
	}
	if _, has := prev["series_id"]; has {
		t.Fatalf("series fields: %v", prev)
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "remove_from_queue", args))
	golden(t, "radarr_w_remove_from_queue_confirm", done)
	wantApp(t, done)
	w := fr.Writes()
	if len(w) != 1 || w[0].Method != "DELETE" || w[0].Path != "/api/v3/queue/bulk" ||
		w[0].Query != "blocklist=false&removeFromClient=true&skipRedownload=false" || string(w[0].Body) != `{"ids":[604]}` {
		t.Fatalf("request: %+v body %s", w, w[0].Body)
	}
	if done["movie_title"] != "Lighthouse Letters II" || done["removed_records"].(float64) != 1 || fr.HasQueue(604) {
		t.Fatalf("confirm: %v", done)
	}
	wantCode(t, call(t, cs, "remove_from_queue", args), CodeNotFound)
	wantCode(t, call(t, cs, "remove_from_queue", withApp(map[string]any{"download_id": "  "})), CodeInvalidInput)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("Sonarr was written to")
	}
}

func TestRadarrRemoveFromQueueFlagsAndBatch(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	prev := structured(t, call(t, cs, "remove_from_queue", withApp(map[string]any{"download_id": fake.RadarrDLBlocked, "remove_from_client": false, "blocklist": true, "skip_redownload": true})))
	fx := strings.Join(toStrings(prev["effects"]), " | ")
	for _, want := range []string{"stays in the download client", "Radarr will not grab it again", "Radarr does not search for another release"} {
		if !strings.Contains(fx, want) {
			t.Fatalf("effects miss %q: %s", want, fx)
		}
	}
	args := withApp(map[string]any{"download_ids": []string{fake.RadarrDLBlocked, "RDL_nothing", fake.RadarrDLFailed}, "blocklist": true})
	prev = structured(t, call(t, cs, "remove_from_queue", args))
	golden(t, "radarr_w_remove_from_queue_batch_preview", prev)
	dls := prev["downloads"].([]any)
	if dls[0].(map[string]any)["movie_title"] != "Tidewater Run" || dls[1].(map[string]any)["error"] != CodeNotFound || len(fr.Writes()) != 0 {
		t.Fatalf("preview: %v", prev)
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "remove_from_queue", args))
	golden(t, "radarr_w_remove_from_queue_batch_confirm", done)
	wantApp(t, done)
	w := fr.Writes()
	if len(w) != 1 || w[0].Query != "blocklist=true&removeFromClient=true&skipRedownload=false" || string(w[0].Body) != `{"ids":[602,604]}` {
		t.Fatalf("request: %+v body %s", w, w[0].Body)
	}
	if !fr.HasBlocklist(0) && len(done["removed"].([]any)) != 2 {
		t.Fatalf("confirm: %v", done)
	}
	if nf := toStrings(done["not_found"]); len(nf) != 1 || nf[0] != "RDL_nothing" {
		t.Fatalf("not_found: %v", nf)
	}
	for _, rm := range done["removed"].([]any) {
		if rm.(map[string]any)["movie_title"] == "" {
			t.Fatalf("removed without a title: %v", rm)
		}
	}
}

// ---- mark_failed ----

func TestRadarrMarkFailed(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	wantCode(t, call(t, cs, "mark_failed", withApp(map[string]any{"history_id": 5})), CodeInvalidInput) // no movie_id
	args := withApp(map[string]any{"history_id": 5, "movie_id": 2})
	res := call(t, cs, "mark_failed", args)
	prev := structured(t, res)
	golden(t, "radarr_w_mark_failed_preview", prev)
	wantApp(t, prev)
	if prev["movie_title"] != "Lighthouse Letters II" || prev["event"].(map[string]any)["event_type"] != "grabbed" || len(fr.Writes()) != 0 {
		t.Fatalf("preview: %v", prev)
	}
	noLeak(t, res)
	if fx := strings.Join(toStrings(prev["effects"]), " "); strings.Contains(fx, "Sonarr") {
		t.Fatalf("effects: %s", fx)
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "mark_failed", args))
	golden(t, "radarr_w_mark_failed_confirm", done)
	wantApp(t, done)
	w := fr.Writes()
	if len(w) != 1 || w[0].Method != "POST" || w[0].Path != "/api/v3/history/failed/5" || len(w[0].Body) != 0 {
		t.Fatalf("request: %+v", w)
	}
	if done["movie_title"] != "Lighthouse Letters II" || done["movie_id"].(float64) != 2 {
		t.Fatalf("confirm: %v", done)
	}
}

func TestRadarrMarkFailedErrors(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	for _, c := range []struct {
		args map[string]any
		code string
	}{
		{map[string]any{"history_id": 5, "movie_id": 3}, CodeNotFound}, // another movie's grab
		{map[string]any{"history_id": 5, "movie_id": 3, "confirm": true}, CodeNotFound},
		{map[string]any{"history_id": 999, "movie_id": 2}, CodeNotFound},
		{map[string]any{"history_id": 6, "movie_id": 2}, CodeInvalidInput}, // a failed event, not a grab
		{map[string]any{"history_id": 5, "movie_id": 0}, CodeInvalidInput},
		{map[string]any{"history_id": 0, "movie_id": 2}, CodeInvalidInput},
		{map[string]any{"history_id": 5, "movie_id": 2, "series_id": 1}, CodeInvalidInput},
	} {
		wantCode(t, call(t, cs, "mark_failed", withApp(c.args)), c.code)
	}
	if len(fr.Writes()) != 0 || len(r.fake.Writes()) != 0 {
		t.Fatal("an error wrote")
	}
}

// ---- remove_blocklist ----

func TestRadarrRemoveBlocklist(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	wantCode(t, call(t, cs, "remove_blocklist", withApp(map[string]any{"blocklist_id": 2})), CodeInvalidInput) // no movie_id
	args := withApp(map[string]any{"blocklist_id": 2, "movie_id": 9})
	prev := structured(t, call(t, cs, "remove_blocklist", args))
	golden(t, "radarr_w_remove_blocklist_preview", prev)
	wantApp(t, prev)
	if prev["movie_title"] != "Harvest Signals" || prev["item"].(map[string]any)["source_title"] != "Harvest.Signals.2020.CAM-BAD" || len(fr.Writes()) != 0 {
		t.Fatalf("preview: %v", prev)
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "remove_blocklist", args))
	golden(t, "radarr_w_remove_blocklist_confirm", done)
	wantApp(t, done)
	w := fr.Writes()
	if len(w) != 1 || w[0].Method != "DELETE" || w[0].Path != "/api/v3/blocklist/2" || fr.HasBlocklist(2) || !fr.HasBlocklist(1) {
		t.Fatalf("request: %+v", w)
	}
	if done["movie_title"] != "Harvest Signals" || done["movie_id"].(float64) != 9 {
		t.Fatalf("confirm: %v", done)
	}
}

func TestRadarrRemoveBlocklistErrors(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	for _, c := range []struct {
		args map[string]any
		code string
	}{
		{map[string]any{"blocklist_id": 2, "movie_id": 1}, CodeNotFound}, // another movie's item
		{map[string]any{"blocklist_id": 2, "movie_id": 1, "confirm": true}, CodeNotFound},
		{map[string]any{"blocklist_id": 99, "movie_id": 9}, CodeNotFound},
		{map[string]any{"blocklist_id": 2, "movie_id": -3}, CodeInvalidInput},
		{map[string]any{"blocklist_id": 0, "movie_id": 9}, CodeInvalidInput},
		{map[string]any{"blocklist_id": 2, "movie_id": 9, "series_id": 1}, CodeInvalidInput},
	} {
		wantCode(t, call(t, cs, "remove_blocklist", withApp(c.args)), c.code)
	}
	if len(fr.Writes()) != 0 || len(r.fake.Writes()) != 0 || !fr.HasBlocklist(2) {
		t.Fatal("an error wrote")
	}
}

func TestRadarrHistoryAndBlocklistLocks(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.session(t)
	for tool, args := range map[string]map[string]any{
		"mark_failed":       {"history_id": 5, "movie_id": 2, "confirm": true},
		"remove_blocklist":  {"blocklist_id": 1, "movie_id": 2, "confirm": true},
		"remove_from_queue": {"download_id": fake.RadarrDLFailed, "confirm": true},
	} {
		first := radarrConcurrently(t, fr, cs, tool, withApp(args), 150*time.Millisecond)
		if first.IsError {
			t.Fatalf("%s first: %s", tool, text(first))
		}
	}
	if n := len(fr.Writes()); n != 3 {
		t.Fatalf("%d writes, want one per tool", n)
	}
}

// radarrConcurrently runs a confirmed call on a slowed Radarr and, while it
// holds its lock, a second identical call, which must be busy.
func radarrConcurrently(t *testing.T, fr *fake.Radarr, cs *sdk.ClientSession, tool string, args map[string]any, hold time.Duration) *sdk.CallToolResult {
	t.Helper()
	fr.Set(func(s *fake.Radarr) { s.Slow = hold })
	defer fr.Set(func(s *fake.Radarr) { s.Slow = 0 })
	var wg sync.WaitGroup
	var first *sdk.CallToolResult
	wg.Add(1)
	go func() { defer wg.Done(); first = call(t, cs, tool, args) }()
	time.Sleep(hold + hold/2) // the call's reads come first, then its write holds the lock
	wantCode(t, call(t, cs, tool, args), CodeBusy)
	wg.Wait()
	return first
}

// ---- scope ----

// A token with Radarr's read scope but not its write scope reaches no write,
// whatever Sonarr's scopes it holds.
func TestRadarrWritesNeedRadarrWrite(t *testing.T) {
	r, fr := twoApps(t)
	cs := r.sessionAs(t, r.auth.tokenScope(t, "sonarr-writer", resource, time.Hour, "sonarr:read sonarr:write radarr:read"))
	for tool, args := range map[string]map[string]any{
		"run_command":       {"name": "RssSync"},
		"manual_import":     {"download_id": fake.RadarrDLBlocked, "files": []any{map[string]any{"path": rdBlockedPath}}, "confirm": true},
		"remove_from_queue": {"download_id": fake.RadarrDLBlocked, "confirm": true},
		"mark_failed":       {"history_id": 5, "movie_id": 2, "confirm": true},
		"remove_blocklist":  {"blocklist_id": 1, "movie_id": 2, "confirm": true},
	} {
		wantCode(t, call(t, cs, tool, withApp(args)), CodeInsufficientScope)
	}
	if len(fr.Writes()) != 0 || len(r.fake.Writes()) != 0 {
		t.Fatal("a refused call wrote")
	}
	// The same token still writes to Sonarr.
	if m := structured(t, call(t, cs, "run_command", map[string]any{"app": "sonarr", "name": "RssSync"})); m["app"] != "sonarr" {
		t.Fatalf("sonarr: %v", m)
	}
}

// The Radarr tools run alone on a Radarr-only server: the owner is not needed
// with one app, and Sonarr's ids are not offered.
func TestRadarrWritesRadarrOnly(t *testing.T) {
	f, add := withRadarr(t)
	r := newRig(t, func(o *Options) { add(o); o.Sonarr = nil; o.Writes = true })
	fr := f
	cs := r.session(t)
	if m := structured(t, call(t, cs, "mark_failed", map[string]any{"history_id": 5})); m["movie_title"] != "Lighthouse Letters II" {
		t.Fatalf("preview: %v", m)
	}
	if m := structured(t, call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": 1})); m["movie_title"] != "Lighthouse Letters II" {
		t.Fatalf("preview: %v", m)
	}
	if len(fr.Writes()) != 0 {
		t.Fatal("a preview wrote")
	}
}
