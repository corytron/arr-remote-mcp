package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/corytron/sonarr-remote-mcp/internal/sonarr"
	"github.com/corytron/sonarr-remote-mcp/test/fake"
)

// ---- tools/list and every read tool's output, pinned (design §8) ----

func TestToolsListGolden(t *testing.T) {
	cs := newRig(t, nil).session(t)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "tools_list", res.Tools)
	for _, tool := range res.Tools {
		if tool.OutputSchema == nil {
			t.Errorf("%s has no output schema", tool.Name)
		}
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not annotated read-only", tool.Name)
		}
	}
}

func TestReadToolsGolden(t *testing.T) {
	cs := newRig(t, nil).session(t)
	for _, c := range []struct {
		name, tool string
		args       map[string]any
	}{
		{"list_series", "list_series", nil},
		{"list_series_detail", "list_series", map[string]any{"detail": true}},
		{"list_series_query", "list_series", map[string]any{"query": "HARBOUR"}},
		{"get_series", "get_series", map[string]any{"series_id": 1}},
		{"lookup_series", "lookup_series", map[string]any{"term": "moon"}},
		{"get_health", "get_health", nil},
		{"get_quality_profiles", "get_quality_profiles", nil},
		{"list_queue", "list_queue", nil},
		{"list_stuck_imports", "list_stuck_imports", nil},
		{"get_import_candidates_pending", "get_import_candidates", map[string]any{"download_id": fake.DLPending}},
		{"get_import_candidates_blocked", "get_import_candidates", map[string]any{"download_id": fake.DLBlocked}},
		{"get_import_candidates_folder", "get_import_candidates", map[string]any{"folder": "/downloads/manual"}},
		{"get_command_none", "get_command", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := call(t, cs, c.tool, c.args)
			m := structured(t, res)
			var fromText map[string]any
			if err := json.Unmarshal([]byte(text(res)), &fromText); err != nil {
				t.Fatalf("text is not the JSON: %v", err)
			}
			golden(t, c.name, m)
		})
	}
}

// ---- behaviour ----

func TestListSeriesShape(t *testing.T) {
	m := structured(t, call(t, newRig(t, nil).session(t), "list_series", nil))
	ss := m["series"].([]any)
	if m["count"].(float64) != 3 || len(ss) != 3 {
		t.Fatalf("count: %v", m["count"])
	}
	// Sorted by sort title: kitchen, lanterns, quiet.
	first := ss[0].(map[string]any)
	if first["title"] != "Kitchen Patrol" || ss[2].(map[string]any)["quality_profile"] == "" {
		t.Fatalf("order or profile: %v", ss)
	}
	if _, ok := first["seasons"]; ok {
		t.Fatal("list_series carries seasons")
	}
}

func TestGetSeriesSeasonsAndSanitizing(t *testing.T) {
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "get_series", map[string]any{"series_id": 1}))
	if strings.Contains(m["overview"].(string), "<b>") {
		t.Fatalf("HTML kept: %q", m["overview"])
	}
	seasons := m["seasons"].([]any)
	if len(seasons) != 3 || seasons[0].(map[string]any)["season_number"].(float64) != 0 || seasons[0].(map[string]any)["monitored"] != false {
		t.Fatalf("seasons: %v", seasons)
	}
	if s2 := seasons[2].(map[string]any); s2["episode_file_count"].(float64) != 3 {
		t.Fatalf("season 2: %v", s2)
	}
}

func TestReadInputErrors(t *testing.T) {
	cs := newRig(t, nil).session(t)
	for _, c := range []struct {
		tool string
		args map[string]any
		code string
	}{
		{"get_series", map[string]any{"series_id": 99}, CodeNotFound},
		{"get_series", map[string]any{"series_id": 0}, CodeInvalidInput},
		{"lookup_series", map[string]any{"term": "  "}, CodeInvalidInput},
		{"get_import_candidates", nil, CodeInvalidInput},
		{"get_import_candidates", map[string]any{"download_id": "x", "folder": "/y"}, CodeInvalidInput},
		{"get_import_candidates", map[string]any{"folder": "relative/path"}, CodeInvalidInput},
		{"get_command", map[string]any{"command_id": 4242}, CodeNotFound},
		{"get_command", map[string]any{"command_id": -1}, CodeInvalidInput},
	} {
		res := call(t, cs, c.tool, c.args)
		if !res.IsError || !strings.Contains(text(res), `"code":"`+c.code+`"`) {
			t.Errorf("%s %v: want %s, got %v", c.tool, c.args, c.code, text(res))
		}
	}
}

func TestQueueGroupsAndStuck(t *testing.T) {
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "list_queue", nil))
	items := m["items"].([]any)
	if m["total"].(float64) != 6 || len(items) != 6 {
		t.Fatalf("one item per download: total %v, %d items", m["total"], len(items))
	}
	var pack map[string]any
	stuckIDs := []string{}
	for _, it := range items {
		it := it.(map[string]any)
		if it["download_id"] == fake.DLPack {
			pack = it
		}
		if it["stuck"] == true {
			stuckIDs = append(stuckIDs, it["download_id"].(string))
		}
	}
	if pack == nil || len(pack["episode_numbers"].([]any)) != 2 || pack["series_title"] != "Lanterns of Vell" {
		t.Fatalf("season pack: %v", pack)
	}
	if strings.Join(stuckIDs, ",") != strings.Join([]string{fake.DLBlocked, fake.DLPending, fake.DLFailed}, ",") {
		t.Fatalf("stuck: %v", stuckIDs)
	}
	if _, ok := items[0].(map[string]any)["download_id"]; ok {
		t.Fatalf("held release (newest) has a download id: %v", items[0])
	}
	s := structured(t, call(t, cs, "list_stuck_imports", map[string]any{"detail": true}))
	q := structured(t, call(t, cs, "list_queue", map[string]any{"stuck_only": true}))
	a, _ := json.Marshal(s["items"])
	b, _ := json.Marshal(q["items"])
	if string(a) != string(b) || s["total"].(float64) != 3 || q["count"].(float64) != 3 {
		t.Fatalf("list_stuck_imports items differ from list_queue(stuck_only):\n%s\n%s", a, b)
	}
}

func TestCandidatesImportable(t *testing.T) {
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "get_import_candidates", map[string]any{"download_id": fake.DLBlocked}))
	f := m["files"].([]any)[0].(map[string]any)
	if f["importable"] != true || f["series_id"].(float64) != 1 || len(f["episodes"].([]any)) != 1 {
		t.Fatalf("blocked candidate: %v", f)
	}
	m = structured(t, call(t, cs, "get_import_candidates", map[string]any{"download_id": fake.DLPending}))
	for _, f := range m["files"].([]any) {
		f := f.(map[string]any)
		if f["importable"] != false || len(f["rejections"].([]any)) == 0 {
			t.Fatalf("pending candidate importable: %v", f)
		}
	}
}

func TestHealthNeverLeaksProviderSettings(t *testing.T) {
	r := newRig(t, nil)
	res := call(t, r.session(t), "get_health", nil)
	body := text(res)
	for _, bad := range []string{"********", "downloader.internal.example", "fields", "apiKey"} {
		if strings.Contains(body, bad) {
			t.Fatalf("get_health output contains %q", bad)
		}
	}
	m := structured(t, res)
	idx := m["indexers"].([]any)
	two := idx[1].(map[string]any)
	if two["name"] != "Indexer Two" || len(two["issues"].([]any)) != 1 || two["automatic_search"] != false {
		t.Fatalf("indexer two: %v", two)
	}
	if one := idx[0].(map[string]any); len(one["issues"].([]any)) != 0 {
		t.Fatalf("indexer one has issues: %v", one)
	}
	issues := m["issues"].([]any)
	if issues[0].(map[string]any)["type"] != "error" {
		t.Fatalf("issues not error first: %v", issues)
	}
	if _, ok := m["download_clients"].([]any)[0].(map[string]any)["enabled"]; !ok {
		t.Fatal("download client lacks enabled")
	}
}

func TestHealthReportsUnreachable(t *testing.T) {
	r := newRig(t, nil)
	r.fake.SetDown(true)
	m := structured(t, call(t, r.session(t), "get_health", nil))
	sn := m["sonarr"].(map[string]any)
	if sn["reachable"] != false || sn["error"] != "bad_response" || len(m["issues"].([]any)) != 0 {
		t.Fatalf("down: %v", m)
	}
}

func TestSonarrErrorsMapToCodes(t *testing.T) {
	f := fake.New()
	defer f.Close()
	log := slog.New(slog.DiscardHandler)
	client := func(url, key string) *reads {
		c, err := sonarr.New(sonarr.Config{URL: url, APIKey: key, Log: log})
		if err != nil {
			t.Fatal(err)
		}
		return &reads{c: c, log: log}
	}
	code := func(err error) string {
		if te, ok := err.(*toolError); ok {
			return te.Code
		}
		return "none"
	}
	ctx := context.Background()
	_, _, err := client(f.URL, "wrong-key-0123456789abcdef").listSeries(ctx, nil, ListSeriesIn{})
	if code(err) != CodeSonarrUnauthorized {
		t.Fatalf("wrong key: %v", err)
	}
	_, _, err = client("http://127.0.0.1:1", fake.Key).listSeries(ctx, nil, ListSeriesIn{})
	if code(err) != CodeSonarrUnreachable {
		t.Fatalf("closed port: %v", err)
	}
	f.Set(func(s *fake.Server) { s.Garbage = true })
	_, _, err = client(f.URL, fake.Key).listSeries(ctx, nil, ListSeriesIn{})
	if code(err) != CodeSonarrError || strings.Contains(err.Error(), "decode") {
		t.Fatalf("garbage: %v", err)
	}
	_, out, err := client("http://127.0.0.1:1", fake.Key).getHealth(ctx, nil, struct{}{})
	if err != nil || out.Sonarr.Reachable || out.Sonarr.Error != "unreachable" || out.Issues == nil {
		t.Fatalf("health unreachable: %v %+v", err, out)
	}
}

func TestDurationSeconds(t *testing.T) {
	for in, want := range map[string]float64{"00:00:01.2345678": 1.2, "01:02:03": 3723, "1.00:00:10": 86410} {
		if got := durationSeconds(in); got == nil || *got != want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
	for _, in := range []string{"", "x", "1:2"} {
		if durationSeconds(in) != nil {
			t.Errorf("%q parsed", in)
		}
	}
}

func TestOverviewCap(t *testing.T) {
	long := strings.Repeat("a", 700)
	got := overview(long)
	if n := len([]rune(got)); n != MaxOverview {
		t.Fatalf("overview length %d", n)
	}
}
