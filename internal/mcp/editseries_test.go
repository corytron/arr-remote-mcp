package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/corytron/sonarr-remote-mcp/test/fake"
)

// Series 3 is daily, on profile 1, with season folders: all three settings
// change, the preview writes nothing, and the confirm sends one editor
// request with exactly those fields.
func TestEditSeries(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"series_id": 3, "series_type": "standard", "quality_profile": "ultra-hd", "season_folder": false}
	prev := structured(t, call(t, cs, "edit_series", args))
	golden(t, "edit_series_preview", prev)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("preview wrote")
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "edit_series", args))
	golden(t, "edit_series_confirm", done)
	m, p, body := lastWrite(t, r.fake)
	if m != "PUT" || p != "/api/v3/series/editor" || body["seriesType"] != "standard" || body["qualityProfileId"].(float64) != 2 ||
		body["seasonFolder"] != false || len(body["seriesIds"].([]any)) != 1 || body["seriesIds"].([]any)[0].(float64) != 3 || len(body) != 4 {
		t.Fatalf("request: %s %s %v", m, p, body)
	}
	// Stored, and readable through the other tools.
	got := structured(t, call(t, cs, "get_series", map[string]any{"series_id": 3}))
	if got["series_type"] != "standard" || got["quality_profile"] != "Ultra-HD" || got["season_folder"] != false {
		t.Fatalf("get_series after the edit: %v", got)
	}
	// A second confirm has nothing to change and sends nothing.
	wantCode(t, call(t, cs, "edit_series", args), CodeNothingToChange)
	if n := len(r.fake.Writes()); n != 1 {
		t.Fatalf("nothing_to_change wrote: %d writes", n)
	}
	for _, w := range []string{"edit_series start", "edit_series finish"} {
		if !strings.Contains(logs.String(), w) {
			t.Fatalf("log lacks %q: %s", w, logs)
		}
	}
}

// Only what differs is sent: series 1 is already standard, so a call that
// names its type and turns season folders off sends the folder flag alone,
// and never touches monitoring or PUT /series/{id}.
func TestEditSeriesSendsOnlyWhatDiffers(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"series_id": 1, "series_type": "standard", "quality_profile": "1", "season_folder": false}
	prev := structured(t, call(t, cs, "edit_series", args))
	if ch := prev["changes"].([]any); len(ch) != 1 || ch[0] != "season_folder: on → off" {
		t.Fatalf("changes: %v", prev["changes"])
	}
	if _, ok := prev["note"]; ok {
		t.Fatalf("a note without a type change: %v", prev)
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "edit_series", args))
	if done["confirmed"] != true || len(done["changes"].([]any)) != 1 || len(done["not_applied"].([]any)) != 0 {
		t.Fatalf("confirm: %v", done)
	}
	_, _, body := lastWrite(t, r.fake)
	if len(body) != 2 || body["seasonFolder"] != false {
		t.Fatalf("request body: %v", body)
	}
	for _, line := range r.fake.RequestLog() {
		if strings.HasPrefix(line, "PUT /api/v3/series/") && line != "PUT /api/v3/series/editor" {
			t.Fatalf("PUT /series/{id} was called: %s", line)
		}
	}
	got := structured(t, call(t, cs, "get_series", map[string]any{"series_id": 1}))
	if got["monitored"] != true || got["series_type"] != "standard" {
		t.Fatalf("an unrelated field changed: %v", got)
	}
	// And back on.
	back := structured(t, call(t, cs, "edit_series", map[string]any{"series_id": 1, "season_folder": true, "confirm": true}))
	if ch := back["changes"].([]any); len(ch) != 1 || ch[0] != "season_folder: off → on" {
		t.Fatalf("back on: %v", back)
	}
}

func TestEditSeriesRefusals(t *testing.T) {
	r, _ := writeRig(t, func(o *Options) { o.ResponseWait = 30 * time.Millisecond })
	cs := r.session(t)
	for _, tc := range map[string]struct {
		args map[string]any
		code string
	}{
		"no setting":      {map[string]any{"series_id": 1}, CodeInvalidInput},
		"blank profile":   {map[string]any{"series_id": 1, "quality_profile": "  "}, CodeInvalidInput},
		"series id 0":     {map[string]any{"series_id": 0, "series_type": "anime"}, CodeInvalidInput},
		"bad type":        {map[string]any{"series_id": 1, "series_type": "movie"}, CodeInvalidInput},
		"unknown series":  {map[string]any{"series_id": 999, "series_type": "anime"}, CodeUnknownSeries},
		"unknown profile": {map[string]any{"series_id": 1, "quality_profile": "Nope"}, CodeChooseProfile},
	} {
		wantCode(t, call(t, cs, "edit_series", tc.args), tc.code)
		tc.args["confirm"] = true
		wantCode(t, call(t, cs, "edit_series", tc.args), tc.code)
	}
	ro := r.sessionWith(t, r.auth.tokenScope(t, "readonly", resource, time.Hour, "sonarr:read"))
	wantCode(t, call(t, ro, "edit_series", map[string]any{"series_id": 1, "series_type": "anime", "confirm": true}), CodeInsufficientScope)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a refused call wrote")
	}
	// A running rename holds series:1: an edit of it is busy, of series 3 it is not.
	r.fake.Set(func(s *fake.Server) { s.CommandSteps = 1 << 30 })
	prev := structured(t, call(t, cs, "rename_files", map[string]any{"series_id": 1}))
	call(t, cs, "rename_files", map[string]any{"series_id": 1, "confirm": true, "plan_id": prev["plan_id"]})
	wantCode(t, call(t, cs, "edit_series", map[string]any{"series_id": 1, "series_type": "anime", "confirm": true}), CodeBusy)
	if res := call(t, cs, "edit_series", map[string]any{"series_id": 3, "series_type": "anime", "confirm": true}); res.IsError {
		t.Fatalf("another series was blocked: %s", text(res))
	}
}
