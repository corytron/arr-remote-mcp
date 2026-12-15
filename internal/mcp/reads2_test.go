package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/corytron/sonarr-remote-mcp/test/fake"
)

// Release 2 read tools (design §5.2).

func TestRelease2ReadsGolden(t *testing.T) {
	// A token with sonarr:read alone is enough for every one of them.
	r := newRig(t, nil)
	cs := r.sessionWith(t, r.auth.tokenScope(t, "ro", resource, time.Hour, "sonarr:read"))
	for _, c := range []struct {
		name, tool string
		args       map[string]any
	}{
		{"get_calendar", "get_calendar", map[string]any{"start": "2026-11-29", "end": "2026-12-21"}},
		{"get_calendar_unmonitored", "get_calendar", map[string]any{"start": "2026-12-14T00:00:00Z", "end": "2026-12-19T00:00:00Z", "include_unmonitored": true}},
		{"list_wanted_missing", "list_wanted", map[string]any{"kind": "missing"}},
		{"list_wanted_cutoff", "list_wanted", map[string]any{"kind": "cutoff_unmet"}},
		{"get_history", "get_history", nil},
		{"get_history_grabbed", "get_history", map[string]any{"event_type": "grabbed"}},
		{"get_history_failed", "get_history", map[string]any{"series_id": 1, "event_type": "failed"}},
		{"get_episodes", "get_episodes", map[string]any{"series_id": 1, "season_number": 2}},
		{"list_blocklist", "list_blocklist", nil},
		{"parse_release", "parse_release", map[string]any{"title": "The.Quiet.Harbor.S02E04.2160p.WEB-DL-EXAMPLE"}},
		{"parse_release_unknown", "parse_release", map[string]any{"title": "Example.Show.S01E02.1080p.WEB-DL-GRP"}},
		{"parse_release_garbage", "parse_release", map[string]any{"title": "not a release"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := call(t, cs, c.tool, c.args)
			golden(t, c.name, structured(t, res))
		})
	}
}

func TestHistoryDetailsAreAnAllowlist(t *testing.T) {
	cs := newRig(t, nil).session(t)
	var all strings.Builder
	for _, args := range []map[string]any{nil, {"event_type": "grabbed"}, {"download_id": fake.HistDL}, {"series_id": 1}, {"event_type": "failed"}} {
		res := call(t, cs, "get_history", args)
		structured(t, res)
		all.WriteString(text(res))
	}
	out := all.String()
	if !strings.Contains(out, `"imported_path"`) || !strings.Contains(out, `"indexer":"Indexer One"`) {
		t.Fatalf("allowed details are missing: %s", out)
	}
	// A URL in a message keeps only its scheme and host.
	if !strings.Contains(out, "par2 repair failed - https://help.example.org/…") {
		t.Errorf("message URL not cut to its host: %s", out)
	}
	for _, bad := range []string{"downloadUrl", "nzbInfoUrl", "guid", fake.Marker, "indexer.example.net", "droppedPath", "downloadurl", "not-complete"} {
		if strings.Contains(out, bad) {
			t.Errorf("history output contains %q", bad)
		}
	}
}

func TestHistoryFiltersAndSanitizing(t *testing.T) {
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "get_history", map[string]any{"limit": 2}))
	if m["total"].(float64) != 11 || m["count"].(float64) != 2 {
		t.Fatalf("paging: %v", m)
	}
	m = structured(t, call(t, cs, "get_history", map[string]any{"event_type": "failed"}))
	ev := m["events"].([]any)[0].(map[string]any)
	if strings.Contains(ev["source_title"].(string), "<b>") || ev["event_type"] != "failed" {
		t.Fatalf("not sanitized or mapped: %v", ev)
	}
	m = structured(t, call(t, cs, "get_history", map[string]any{"download_id": fake.HistDL}))
	if m["total"].(float64) != 2 {
		t.Fatalf("download filter: %v", m)
	}
	// imported covers both import kinds (Sonarr's eventType 2 and 3).
	m = structured(t, call(t, cs, "get_history", map[string]any{"event_type": "imported", "limit": 50}))
	kinds := map[float64]bool{}
	for _, e := range m["events"].([]any) {
		em := e.(map[string]any)
		if em["event_type"] != "imported" {
			t.Fatalf("not mapped: %v", em)
		}
		kinds[em["history_id"].(float64)] = true
	}
	if !kinds[9007] || !kinds[9002] || len(kinds) != 3 {
		t.Fatalf("imported events: %v", kinds)
	}
}

// Sonarr answers a series filter for an unknown id with an empty page; the
// tools say unknown_series instead (design §5.4).
func TestSeriesFiltersUnknownSeries(t *testing.T) {
	cs := newRig(t, nil).session(t)
	wantCode(t, call(t, cs, "get_history", map[string]any{"series_id": 99}), CodeUnknownSeries)
	wantCode(t, call(t, cs, "list_blocklist", map[string]any{"series_id": 99}), CodeUnknownSeries)
	// A real series with nothing to show is still an empty page.
	m := structured(t, call(t, cs, "get_history", map[string]any{"series_id": 3}))
	if m["total"].(float64) != 0 {
		t.Fatalf("%v", m)
	}
}

func TestEpisodesCap(t *testing.T) {
	old := MaxEpisodes
	t.Cleanup(func() { MaxEpisodes = old })
	MaxEpisodes = 10
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "get_episodes", map[string]any{"series_id": 1}))
	if m["count"].(float64) != 10 || m["total"].(float64) != 18 || m["truncated"] != true {
		t.Fatalf("%v", m)
	}
	m = structured(t, call(t, cs, "get_episodes", map[string]any{"series_id": 1, "season_number": 2}))
	if m["truncated"] != false || m["count"] != m["total"] {
		t.Fatalf("one season: %v", m)
	}
}

func TestRelease2ReadInputErrors(t *testing.T) {
	cs := newRig(t, nil).session(t)
	for _, c := range []struct {
		tool string
		args map[string]any
		code string
	}{
		{"get_calendar", map[string]any{"start": "yesterday"}, CodeInvalidInput},
		{"get_calendar", map[string]any{"end": "soon"}, CodeInvalidInput},
		{"get_calendar", map[string]any{"start": "2026-12-14", "end": "2026-12-01"}, CodeInvalidInput},
		{"get_calendar", map[string]any{"start": "2026-12-01", "end": "2027-01-15"}, CodeInvalidInput},
		{"get_calendar", map[string]any{"start": "2026-12-01T00:00:00Z", "end": "2027-01-01T00:00:01Z"}, CodeInvalidInput},
		{"list_wanted", map[string]any{"kind": "other"}, CodeInvalidInput},
		{"list_wanted", map[string]any{"kind": "missing", "limit": 51}, CodeInvalidInput},
		{"list_wanted", map[string]any{"kind": "missing", "page": -1}, CodeInvalidInput},
		{"list_wanted", map[string]any{"kind": "missing", "page": 10001}, CodeInvalidInput},
		{"list_blocklist", map[string]any{"page": 10001}, CodeInvalidInput},
		{"get_history", map[string]any{"series_id": 1, "episode_id": 2}, CodeInvalidInput},
		{"get_history", map[string]any{"series_id": 1, "download_id": "x"}, CodeInvalidInput},
		{"get_history", map[string]any{"event_type": "bogus"}, CodeInvalidInput},
		{"get_history", map[string]any{"limit": 51}, CodeInvalidInput},
		{"get_history", map[string]any{"download_id": strings.Repeat("d", 201)}, CodeInvalidInput},
		{"get_import_candidates", map[string]any{"download_id": strings.Repeat("d", 201)}, CodeInvalidInput},
		{"get_episodes", map[string]any{"series_id": 0}, CodeInvalidInput},
		{"get_episodes", map[string]any{"series_id": 1, "season_number": -1}, CodeInvalidInput},
		{"get_episodes", map[string]any{"series_id": 99}, CodeUnknownSeries},
		{"list_blocklist", map[string]any{"limit": 100}, CodeInvalidInput},
		{"list_blocklist", map[string]any{"series_id": -3}, CodeInvalidInput},
		{"parse_release", map[string]any{"title": "  "}, CodeInvalidInput},
		{"parse_release", map[string]any{"title": strings.Repeat("a", 501)}, CodeInvalidInput},
	} {
		wantCode(t, call(t, cs, c.tool, c.args), c.code)
	}
	// 500 characters is the limit and fine.
	structured(t, call(t, cs, "parse_release", map[string]any{"title": strings.Repeat("a", 500)}))
}

func TestCalendarDefaultWindowAndCap(t *testing.T) {
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "get_calendar", nil))
	start, _ := time.Parse(time.RFC3339, m["start"].(string))
	end, _ := time.Parse(time.RFC3339, m["end"].(string))
	if start.Hour() != 0 || start.Minute() != 0 || end.Sub(start) != 7*24*time.Hour || time.Since(start) > 25*time.Hour || start.After(time.Now()) {
		t.Fatalf("default window: %v to %v", start, end)
	}
	if m["episodes"] == nil {
		t.Fatal("episodes must be an array, not null")
	}
	// Exactly 31 days is allowed.
	structured(t, call(t, cs, "get_calendar", map[string]any{"start": "2026-12-01", "end": "2026-12-31"}))
}

func TestWantedPagesAndTotal(t *testing.T) {
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "list_wanted", map[string]any{"kind": "missing", "limit": 1, "page": 2}))
	if m["total"].(float64) != 2 || m["count"].(float64) != 1 || m["page"].(float64) != 2 {
		t.Fatalf("%v", m)
	}
	m = structured(t, call(t, cs, "list_wanted", map[string]any{"kind": "missing", "page": 9}))
	if m["total"].(float64) != 2 || m["count"].(float64) != 0 || m["episodes"] == nil {
		t.Fatalf("past the end: %v", m)
	}
}

func TestEpisodesJoinFiles(t *testing.T) {
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "get_episodes", map[string]any{"series_id": 1}))
	if m["count"].(float64) != 18 {
		t.Fatalf("count %v", m["count"])
	}
	withFile := 0
	for _, e := range m["episodes"].([]any) {
		em := e.(map[string]any)
		if (em["file"] != nil) != em["has_file"].(bool) {
			t.Fatalf("file and has_file disagree: %v", em)
		}
		if em["file"] != nil {
			withFile++
		}
	}
	if strings.Contains(text(call(t, cs, "get_episodes", map[string]any{"series_id": 1})), "secret-path") {
		t.Fatal("an absolute path leaked")
	}
	if withFile != 11 {
		t.Fatalf("files %d", withFile)
	}
}

func TestBlocklistNoURLs(t *testing.T) {
	cs := newRig(t, nil).session(t)
	res := call(t, cs, "list_blocklist", map[string]any{"series_id": 2})
	m := structured(t, res)
	if m["total"].(float64) != 3 {
		t.Fatalf("%v", m)
	}
	if strings.Contains(text(res), "<i>") {
		t.Fatal("not sanitized")
	}
	// The message's link keeps only its host: no user info, path or key.
	if !strings.Contains(text(res), `cannot be completed - https://indexer.example.net/…`) {
		t.Fatalf("message URL not cut to its host: %s", text(res))
	}
	for _, bad := range []string{fake.Marker, "apikey", "user:pw", "getnzb"} {
		if strings.Contains(text(res), bad) {
			t.Errorf("blocklist output contains %q", bad)
		}
	}
}
