package mcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corytron/sonarr-remote-mcp/test/fake"
)

func lastWrite(t *testing.T, f *fake.Server) (method, path string, body map[string]any) {
	t.Helper()
	ws := f.Writes()
	if len(ws) == 0 {
		t.Fatal("no write")
	}
	w := ws[len(ws)-1]
	if err := json.Unmarshal(w.Body, &body); err != nil {
		t.Fatal(err)
	}
	return w.Method, w.Path, body
}

// ---- set_monitored ----

func TestSetMonitoredSeries(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"series_id": 3, "monitored": true, "monitor_new_items": "none"}
	prev := structured(t, call(t, cs, "set_monitored", args))
	golden(t, "set_monitored_series_preview", prev)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("preview wrote")
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "set_monitored", args))
	golden(t, "set_monitored_series_confirm", done)
	m, p, body := lastWrite(t, r.fake)
	if m != "PUT" || p != "/api/v3/series/editor" || body["monitored"] != true || body["monitorNewItems"] != "none" ||
		len(body["seriesIds"].([]any)) != 1 || body["seriesIds"].([]any)[0].(float64) != 3 || len(body) != 3 {
		t.Fatalf("request: %s %s %v", m, p, body)
	}
	// Stored: a second confirm has nothing to change.
	wantCode(t, call(t, cs, "set_monitored", args), CodeNothingToChange)
	if n := len(r.fake.Writes()); n != 1 {
		t.Fatalf("nothing_to_change posted: %d writes", n)
	}
	for _, w := range []string{"set_monitored start", "set_monitored finish"} {
		if !strings.Contains(logs.String(), w) {
			t.Fatalf("log lacks %q: %s", w, logs)
		}
	}
}

func TestSetMonitoredSeasons(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	// Season 2 is already monitored: only season 0 differs.
	args := map[string]any{"series_id": 1, "monitored": true, "season_numbers": []int{2, 0, 2}}
	before101, before103 := r.fake.EpisodeMonitored(101), r.fake.EpisodeMonitored(103)
	prev := structured(t, call(t, cs, "set_monitored", args))
	golden(t, "set_monitored_seasons_preview", prev)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("preview wrote")
	}
	args["confirm"] = true
	golden(t, "set_monitored_seasons_confirm", structured(t, call(t, cs, "set_monitored", args)))
	m, p, body := lastWrite(t, r.fake)
	if m != "POST" || p != "/api/v3/seasonpass" {
		t.Fatalf("request: %s %s", m, p)
	}
	b, _ := json.Marshal(body)
	if string(b) != `{"series":[{"id":1,"seasons":[{"monitored":true,"seasonNumber":0}]}]}` {
		t.Fatalf("body: %s", b)
	}
	// No episode changed.
	if r.fake.EpisodeMonitored(101) != before101 || r.fake.EpisodeMonitored(103) != before103 {
		t.Fatal("a season change touched episodes")
	}
}

func TestSetMonitoredEpisodes(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"series_id": 1, "monitored": false, "episode_ids": []int{114, 103, 114}}
	prev := structured(t, call(t, cs, "set_monitored", args))
	golden(t, "set_monitored_episodes_preview", prev)
	args["confirm"] = true
	done := structured(t, call(t, cs, "set_monitored", args))
	golden(t, "set_monitored_episodes_confirm", done)
	m, p, body := lastWrite(t, r.fake)
	if m != "PUT" || p != "/api/v3/episode/monitor" || body["monitored"] != false {
		t.Fatalf("request: %s %s %v", m, p, body)
	}
	if ids := body["episodeIds"].([]any); len(ids) != 2 || ids[0].(float64) != 103 || ids[1].(float64) != 114 {
		t.Fatalf("ids: %v", ids)
	}
	if r.fake.EpisodeMonitored(103) || r.fake.EpisodeMonitored(114) || !r.fake.EpisodeMonitored(104) {
		t.Fatal("stored flags")
	}
	if na := done["not_applied"].([]any); len(na) != 0 {
		t.Fatalf("not applied: %v", na)
	}
}

func TestSetMonitoredErrors(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	for _, c := range []struct {
		args map[string]any
		code string
	}{
		{map[string]any{"series_id": 99, "monitored": true}, CodeUnknownSeries},
		{map[string]any{"series_id": 0, "monitored": true}, CodeInvalidInput},
		{map[string]any{"series_id": 1, "monitored": true, "season_numbers": []int{1}, "episode_ids": []int{103}}, CodeInvalidInput},
		{map[string]any{"series_id": 1, "monitored": true, "season_numbers": []int{}}, CodeInvalidInput},
		{map[string]any{"series_id": 1, "monitored": true, "season_numbers": []int{1}, "monitor_new_items": "all"}, CodeInvalidInput},
		{map[string]any{"series_id": 1, "monitored": true, "episode_ids": []int{103}, "monitor_new_items": "all"}, CodeInvalidInput},
		{map[string]any{"series_id": 1, "monitored": true, "monitor_new_items": "some"}, CodeInvalidInput},
		{map[string]any{"series_id": 1, "monitored": true, "season_numbers": []int{1, 7}}, CodeUnknownSeason},
		{map[string]any{"series_id": 1, "monitored": true, "episode_ids": []int{103, 119}}, CodeUnknownEpisode}, // 119 is series 2's
		{map[string]any{"series_id": 1, "monitored": true, "episode_ids": []int{103, 999999}}, CodeUnknownEpisode},
	} {
		for _, confirm := range []bool{false, true} {
			c.args["confirm"] = confirm
			wantCode(t, call(t, cs, "set_monitored", c.args), c.code)
		}
	}
	// Nothing to change: the preview is empty, the confirm refuses.
	args := map[string]any{"series_id": 1, "monitored": true, "season_numbers": []int{1, 2}}
	prev := structured(t, call(t, cs, "set_monitored", args))
	if len(prev["changes"].([]any)) != 0 {
		t.Fatalf("changes: %v", prev["changes"])
	}
	args["confirm"] = true
	wantCode(t, call(t, cs, "set_monitored", args), CodeNothingToChange)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a refused call wrote")
	}
}

func TestSetMonitoredNeverPutsSeries(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	for _, args := range []map[string]any{
		{"series_id": 3, "monitored": true, "confirm": true},
		{"series_id": 1, "monitored": false, "season_numbers": []int{1}, "confirm": true},
		{"series_id": 1, "monitored": false, "episode_ids": []int{104}, "confirm": true},
		{"series_id": 3, "monitored": false, "monitor_new_items": "none", "confirm": true},
	} {
		structured(t, call(t, cs, "set_monitored", args))
	}
	var puts []string
	for _, line := range r.fake.RequestLog() {
		if strings.HasPrefix(line, "PUT ") || strings.HasPrefix(line, "DELETE ") {
			puts = append(puts, line)
		}
		if strings.HasPrefix(line, "PUT /api/v3/series/") && line != "PUT /api/v3/series/editor" {
			t.Fatalf("PUT /series/{id} was called: %s", line)
		}
	}
	if len(puts) != 3 {
		t.Fatalf("puts: %v", puts)
	}
}

func TestSetMonitoredScopeAndLock(t *testing.T) {
	r, _ := writeRig(t, func(o *Options) { o.ResponseWait = 30 * time.Millisecond })
	ro := r.sessionWith(t, r.auth.tokenScope(t, "readonly", resource, time.Hour, "sonarr:read"))
	wantCode(t, call(t, ro, "set_monitored", map[string]any{"series_id": 1, "monitored": false}), CodeInsufficientScope)
	wantCode(t, call(t, ro, "rename_files", map[string]any{"series_id": 1}), CodeInsufficientScope)
	// A running rename holds series:1; set_monitored on it is busy, on series 3 it is not.
	r.fake.Set(func(s *fake.Server) { s.CommandSteps = 1 << 30 })
	cs := r.session(t)
	pl := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1}))["plan_id"]
	if m := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "confirm": true, "plan_id": pl})); m["command"].(map[string]any)["state"] != "running" {
		t.Fatalf("not running: %v", m)
	}
	wantCode(t, call(t, cs, "set_monitored", map[string]any{"series_id": 1, "monitored": false, "confirm": true}), CodeBusy)
	structured(t, call(t, cs, "set_monitored", map[string]any{"series_id": 3, "monitored": true, "confirm": true}))
	// Previews do not lock.
	structured(t, call(t, cs, "set_monitored", map[string]any{"series_id": 1, "monitored": false}))
}

// ---- rename_files ----

func TestRenameFilesPreviewThenConfirm(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	prev := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "season_number": 2}))
	golden(t, "rename_files_preview", prev)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("preview wrote")
	}
	for _, f := range prev["files"].([]any) {
		for _, k := range []string{"existing_path", "new_path"} {
			if p := f.(map[string]any)[k].(string); strings.HasPrefix(p, "/") || strings.Contains(p, "/tv/") {
				t.Fatalf("path not relative: %s", p)
			}
		}
	}
	// The season folder format changed: one file moves between folders, and the preview shows it.
	f1 := prev["files"].([]any)[1].(map[string]any)
	if f1["existing_path"] != "Season 2/quiet.harbor.s02e02.mkv" || !strings.HasPrefix(f1["new_path"].(string), "Season 02/") {
		t.Fatalf("folder change lost: %v", f1)
	}
	plan := prev["plan_id"].(string)
	if len(plan) != 16 {
		t.Fatalf("plan_id %q", plan)
	}
	wantCode(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "season_number": 2, "confirm": true}), CodeInvalidInput)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("confirm without plan_id wrote")
	}
	done := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "season_number": 2, "confirm": true, "plan_id": plan}))
	golden(t, "rename_files_confirm", done)
	m, p, body := lastWrite(t, r.fake)
	b, _ := json.Marshal(body)
	if m != "POST" || p != "/api/v3/command" || string(b) != `{"files":[7201,7202],"name":"RenameFiles","seriesId":1}` {
		t.Fatalf("request: %s %s %s", m, p, b)
	}
	if r.fake.RenamePending() != 3 {
		t.Fatalf("pending: %d", r.fake.RenamePending())
	}
	// Season 2 is done: a second confirm has nothing to rename and posts nothing.
	wantCode(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "season_number": 2, "confirm": true, "plan_id": plan}), CodePreviewChanged)
	empty2 := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "season_number": 2}))
	wantCode(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "season_number": 2, "confirm": true, "plan_id": empty2["plan_id"]}), CodeNothingToRename)
	if len(r.fake.Writes()) != 1 {
		t.Fatal("nothing_to_rename posted")
	}
	// Whole series: season 1's three files remain.
	whole := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1}))
	if whole["count"].(float64) != 3 {
		t.Fatalf("count: %v", whole["count"])
	}
	// A series with nothing to rename previews empty.
	empty := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 2}))
	if empty["count"].(float64) != 0 || len(empty["files"].([]any)) != 0 {
		t.Fatalf("empty: %v", empty)
	}
	for _, w := range []string{"rename_files start", "rename_files finish"} {
		if !strings.Contains(logs.String(), w) {
			t.Fatalf("log lacks %q: %s", w, logs)
		}
	}
}

func TestRenameFilesErrors(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	for _, c := range []struct {
		args map[string]any
		code string
	}{
		{map[string]any{"series_id": 99}, CodeUnknownSeries},
		{map[string]any{"series_id": 0}, CodeInvalidInput},
		{map[string]any{"series_id": 1, "season_number": 9}, CodeUnknownSeason},
	} {
		wantCode(t, call(t, cs, "rename_files", c.args), c.code)
		c.args["confirm"], c.args["plan_id"] = true, "0123456789abcdef"
		wantCode(t, call(t, cs, "rename_files", c.args), c.code)
	}
	e := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 2}))
	wantCode(t, call(t, cs, "rename_files", map[string]any{"series_id": 2, "confirm": true, "plan_id": e["plan_id"]}), CodeNothingToRename)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a refused call wrote")
	}
}

func TestRenameFilesCap(t *testing.T) {
	r, _ := writeRig(t, nil)
	r.fake.AddRenames(600)
	cs := r.session(t)
	prev := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1}))
	if prev["count"].(float64) != 605 || prev["truncated"] != true || len(prev["files"].([]any)) != 500 {
		t.Fatalf("cap: count %v truncated %v files %d", prev["count"], prev["truncated"], len(prev["files"].([]any)))
	}
	structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "confirm": true, "plan_id": prev["plan_id"]}))
	_, _, body := lastWrite(t, r.fake)
	if n := len(body["files"].([]any)); n != 500 {
		t.Fatalf("confirm sent %d ids", n)
	}
}

func TestRunCommandRefusesRenameFiles(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	wantCode(t, call(t, cs, "run_command", map[string]any{"name": "RenameFiles", "series_id": 1}), CodeInvalidCommand)
	wantCode(t, call(t, cs, "run_command", map[string]any{"name": "RenameFiles"}), CodeInvalidCommand)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("run_command posted RenameFiles")
	}
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Name == "run_command" && strings.Contains(tool.Description, "RenameFiles") {
			t.Fatal("run_command describes RenameFiles")
		}
	}
	for _, n := range []string{"set_monitored", "rename_files"} {
		if !slices.Contains(names, n) {
			t.Fatalf("%s not registered", n)
		}
	}
}

func TestRenameFilesPreviewChanged(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	prev := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1}))
	// A file is added after the preview: the confirm posts nothing.
	r.fake.AddRenames(1)
	wantCode(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "confirm": true, "plan_id": prev["plan_id"]}), CodePreviewChanged)
	wantCode(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "confirm": true, "plan_id": "0000000000000000"}), CodePreviewChanged)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a mismatched confirm posted")
	}
	// A fresh preview matches, and exactly its ids are posted.
	prev = structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1}))
	structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1, "confirm": true, "plan_id": prev["plan_id"]}))
	_, _, body := lastWrite(t, r.fake)
	var want []float64
	for _, f := range prev["files"].([]any) {
		want = append(want, f.(map[string]any)["episode_file_id"].(float64))
	}
	var got []float64
	for _, id := range body["files"].([]any) {
		got = append(got, id.(float64))
	}
	if !slices.Equal(got, want) || len(got) != 6 {
		t.Fatalf("ids %v want %v", got, want)
	}
}

func TestRelPath(t *testing.T) {
	for in, want := range map[string]string{
		"Season 01/x.mkv":          "Season 01/x.mkv",
		"Season 01\\x.mkv":         "Season 01/x.mkv",
		"/tv/Show/Season 01/x.mkv": "Season 01/x.mkv",
		"/other/place/x.mkv":       "x.mkv",
		"C:\\other\\x.mkv":         "x.mkv",
		"../../etc/x.mkv":          "x.mkv",
		"Season 01/../../x.mkv":    "x.mkv",
	} {
		if got := relPath("/tv/Show", in); got != want {
			t.Errorf("relPath(%q) = %q, want %q", in, got, want)
		}
	}
}
