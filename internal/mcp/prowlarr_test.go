package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/prowlarr"
	"github.com/corytron/arr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Prowlarr's tools through the wire (multi-app.md §5.2, issue #77).

// withProwlarr adds a Prowlarr client over a fake Prowlarr to a rig's options.
func withProwlarr(t *testing.T) (*fake.Prowlarr, func(*Options)) {
	t.Helper()
	f := fake.NewProwlarr()
	t.Cleanup(f.Close)
	pc, err := prowlarr.New(prowlarr.Config{URL: f.URL, APIKey: fake.ProwlarrKey, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return f, func(o *Options) { o.Prowlarr = pc }
}

// pwRig is Sonarr, Radarr and Prowlarr over their fakes, writes on.
type pwRig struct {
	*rig
	radarr   *fake.Radarr
	prowlarr *fake.Prowlarr
}

func prowlarrRig(t *testing.T, mod func(*Options)) *pwRig {
	t.Helper()
	fr, addR := withRadarr(t)
	fp, addP := withProwlarr(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := newRig(t, func(o *Options) {
		addR(o)
		addP(o)
		o.Writes, o.Delete = true, true
		o.CommandPoll, o.ResponseWait = 5*time.Millisecond, 2*time.Second
		o.Background = ctx
		if mod != nil {
			mod(o)
		}
	})
	return &pwRig{r, fr, fp}
}

// seen is how many requests each fake has had so far.
func (r *pwRig) seen() (sonarr, radarr, prowlarr int) {
	r.fake.Set(func(s *fake.Server) { sonarr = len(s.Requests) })
	return sonarr, len(r.radarr.Seen()), len(r.prowlarr.Seen())
}

func (r *pwRig) tok(t *testing.T, name, scopes string) *sdk.ClientSession {
	t.Helper()
	return r.sessionAs(t, r.auth.tokenScope(t, name, resource, time.Hour, scopes))
}

// pw is get_health and the like for app prowlarr.
func pw(extra map[string]any) map[string]any {
	m := map[string]any{"app": "prowlarr"}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

// leakFree checks that an answer holds nothing of what Prowlarr's raw answers
// carry: the fake's marker, an address, a key, the settings or a guid.
func leakFree(t *testing.T, what string, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	s := strings.ToLower(string(b))
	for _, bad := range []string{strings.ToLower(fake.ProwlarrLeakMarker), "http://", "https://", "apikey", `"fields"`, "guid",
		"synced-key-marker", "example.net", strings.ToLower(fake.ProwlarrKey)} {
		if strings.Contains(s, bad) {
			t.Errorf("%s: the answer contains %q: %s", what, bad, b)
		}
	}
}

// answer calls a tool, checks the answer for leaks and returns it.
func (r *pwRig) answer(t *testing.T, cs *sdk.ClientSession, tool string, args map[string]any) map[string]any {
	t.Helper()
	m := structured(t, call(t, cs, tool, args))
	leakFree(t, tool, m)
	return m
}

func TestProwlarrSharedGoldens(t *testing.T) {
	r := prowlarrRig(t, nil)
	cs := r.session(t)
	golden(t, "prowlarr_get_health", r.answer(t, cs, "get_health", pw(nil)))
	golden(t, "prowlarr_get_command_none", r.answer(t, cs, "get_command", pw(nil)))
	golden(t, "prowlarr_get_history", r.answer(t, cs, "get_history", pw(map[string]any{"limit": 5})))
	golden(t, "prowlarr_get_history_failed", r.answer(t, cs, "get_history", pw(map[string]any{"failed_only": true})))
	golden(t, "prowlarr_get_history_indexer_grabbed", r.answer(t, cs, "get_history", pw(map[string]any{"indexer_id": 1, "event_type": "grabbed"})))
	golden(t, "prowlarr_get_history_query", r.answer(t, cs, "get_history", pw(map[string]any{"event_type": "query", "limit": 3})))
	ov := structured(t, call(t, cs, "get_overview", nil))
	leakFree(t, "get_overview (prowlarr)", ov["prowlarr"])
	if ov["prowlarr"] == nil || ov["sonarr"] == nil || ov["radarr"] == nil {
		t.Fatalf("overview sections: %v", ov)
	}
	golden(t, "prowlarr_get_overview", ov["prowlarr"])

	// run_command: the command waits to its end, and get_command reads it.
	res := r.answer(t, cs, "run_command", pw(map[string]any{"name": "CheckHealth"}))
	golden(t, "prowlarr_w_run_command_completed", res)
	posted := r.prowlarr.Writes()
	if len(posted) != 1 || posted[0].Method != "POST" || posted[0].Path != "/api/v1/command" || string(posted[0].Body) != `{"name":"CheckHealth"}` {
		t.Fatalf("writes: %+v", posted)
	}
	id := int(res["command_id"].(float64))
	one := r.answer(t, cs, "get_command", pw(map[string]any{"command_id": id}))
	golden(t, "prowlarr_get_command_one", one)
	wantCode(t, call(t, cs, "get_command", pw(map[string]any{"command_id": 9999})), CodeNotFound)
	wantCode(t, call(t, cs, "get_history", pw(map[string]any{"indexer_id": 99})), CodeNotFound)
	wantCode(t, call(t, cs, "get_history", pw(map[string]any{"event_type": "imported"})), CodeInvalidInput)
}

func TestProwlarrOwnReadGoldens(t *testing.T) {
	r := prowlarrRig(t, nil)
	r.fake.Set(func(s *fake.Server) { s.ProwlarrSynced = []int{1, 2, 3} })
	r.radarr.Set(func(s *fake.Radarr) { s.ProwlarrSynced = []int{1, 4} })
	cs := r.session(t)
	golden(t, "prowlarr_list_indexers", r.answer(t, cs, "list_indexers", nil))
	golden(t, "prowlarr_get_indexer", r.answer(t, cs, "get_indexer", map[string]any{"indexer_id": 1}))
	golden(t, "prowlarr_get_indexer_failing", r.answer(t, cs, "get_indexer", map[string]any{"indexer_id": 3}))
	golden(t, "prowlarr_get_indexer_stats", r.answer(t, cs, "get_indexer_stats", nil))
	golden(t, "prowlarr_get_indexer_stats_days", r.answer(t, cs, "get_indexer_stats", map[string]any{"days": 30}))
	golden(t, "prowlarr_list_indexer_apps", r.answer(t, cs, "list_indexer_apps", nil))
	wantCode(t, call(t, cs, "get_indexer", map[string]any{"indexer_id": 99}), CodeNotFound)
	wantCode(t, call(t, cs, "get_indexer", map[string]any{"indexer_id": 0}), CodeInvalidInput)
	for _, d := range []int{-1, 3651} {
		wantCode(t, call(t, cs, "get_indexer_stats", map[string]any{"days": d}), CodeInvalidInput)
	}
	// The stats read asked for the days window, and nothing else.
	if n := r.prowlarr.Count("GET /api/v1/indexerstats"); n != 2 {
		t.Fatalf("indexerstats asked %d times", n)
	}
}

func TestProwlarrSearchGolden(t *testing.T) {
	r := prowlarrRig(t, nil)
	cs := r.session(t)
	before := len(r.prowlarr.Writes())
	golden(t, "prowlarr_w_search_indexers", r.answer(t, cs, "search_indexers", map[string]any{"query": "Example Show S01E01", "kind": "tv", "limit": 3}))
	if n := r.prowlarr.Count("GET /api/v1/search"); n != 1 || len(r.prowlarr.Writes()) != before {
		t.Fatalf("search: %d requests, %d writes", n, len(r.prowlarr.Writes()))
	}
	q := r.prowlarr.QueriesSeen()
	if last := q[len(q)-1]; !strings.Contains(last, "type=tvsearch") || !strings.Contains(last, "query=Example+Show+S01E01") {
		t.Fatalf("search request: %s", last)
	}
	// Narrowed to some indexers; the default kind; all results kept.
	m := r.answer(t, cs, "search_indexers", map[string]any{"query": "x", "indexer_ids": []int{1, 2}})
	if m["total"].(float64) != m["count"].(float64) || m["truncated"] != false {
		t.Fatalf("search: %v", m)
	}
	// Bad inputs go nowhere.
	n := r.prowlarr.Count("GET /api/v1/search")
	for _, args := range []map[string]any{
		{"query": ""}, {"query": "   "}, {"query": strings.Repeat("a", 201)}, {"query": "x", "kind": "music"}, {"query": "x", "limit": 101},
		{"query": "x", "indexer_ids": []int{1, 1}}, {"query": "x", "indexer_ids": []int{0}},
	} {
		wantCode(t, call(t, cs, "search_indexers", args), CodeInvalidInput)
	}
	wantCode(t, call(t, cs, "search_indexers", map[string]any{"query": "x", "indexer_ids": []int{1, 77}}), CodeNotFound)
	if r.prowlarr.Count("GET /api/v1/search") != n {
		t.Fatal("a refused search reached the indexers")
	}
	// Every indexer failing is an empty list, as Prowlarr answers it.
	r.prowlarr.Set(func(s *fake.Prowlarr) { s.SearchAllFail = true })
	m = r.answer(t, cs, "search_indexers", map[string]any{"query": "x"})
	if m["count"].(float64) != 0 || m["results"] == nil {
		t.Fatalf("search with every indexer failing: %v", m)
	}
	// A slow search that runs out of time is the app not answering in time.
	old := prowlarr.SearchTimeout
	prowlarr.SearchTimeout = 50 * time.Millisecond
	t.Cleanup(func() { prowlarr.SearchTimeout = old })
	r.prowlarr.Set(func(s *fake.Prowlarr) { s.SearchAllFail, s.Slow = false, 400*time.Millisecond })
	if code := errCode(t, call(t, cs, "search_indexers", map[string]any{"query": "x"})); code != "prowlarr_unreachable" {
		t.Fatalf("slow search: %s", code)
	}
}

func TestProwlarrSetIndexerEnabled(t *testing.T) {
	r := prowlarrRig(t, nil)
	cs := r.session(t)
	// Indexer 1 is on, 5 is off: switching both off changes only 1.
	args := map[string]any{"indexer_ids": []int{1, 5}, "enabled": false}
	prev := r.answer(t, cs, "set_indexer_enabled", args)
	golden(t, "prowlarr_w_set_indexer_enabled_preview", prev)
	if len(r.prowlarr.Writes()) != 0 {
		t.Fatalf("the preview wrote: %+v", r.prowlarr.Writes())
	}
	args["confirm"] = true
	done := r.answer(t, cs, "set_indexer_enabled", args)
	golden(t, "prowlarr_w_set_indexer_enabled_confirm", done)
	w := r.prowlarr.Writes()
	if len(w) != 1 || w[0].Method != "PUT" || w[0].Path != "/api/v1/indexer/bulk" || string(w[0].Body) != `{"ids":[1],"enable":false}` {
		t.Fatalf("writes: %+v", w)
	}
	if on, _ := r.prowlarr.IndexerEnabled(1); on {
		t.Fatal("indexer 1 is still on")
	}
	// Nothing differs now.
	wantCode(t, call(t, cs, "set_indexer_enabled", args), CodeNothingToChange)
	if len(r.prowlarr.Writes()) != 1 {
		t.Fatal("a no-op change was sent")
	}
	// Back on, with the preview of a single one.
	back := map[string]any{"indexer_ids": []int{1}, "enabled": true, "confirm": true}
	if m := r.answer(t, cs, "set_indexer_enabled", back); m["status"] != "done" || m["app"] != "prowlarr" {
		t.Fatalf("enable: %v", m)
	}
	// Unknown ids are named, and checks come before any write.
	n := len(r.prowlarr.Writes())
	res := call(t, cs, "set_indexer_enabled", map[string]any{"indexer_ids": []int{1, 40, 41}, "enabled": true, "confirm": true})
	wantCode(t, res, CodeNotFound)
	if !strings.Contains(text(res), "40, 41") {
		t.Fatalf("not_found does not name the ids: %s", text(res))
	}
	for _, ids := range [][]int{{}, {0}, {1, 1}, make([]int, 101)} {
		wantCode(t, call(t, cs, "set_indexer_enabled", map[string]any{"indexer_ids": ids, "enabled": true, "confirm": true}), CodeInvalidInput)
	}
	if len(r.prowlarr.Writes()) != n {
		t.Fatal("a refused change was sent")
	}
}

func TestProwlarrWrongInputs(t *testing.T) {
	r := prowlarrRig(t, nil)
	cs := r.session(t)
	s0, r0, p0 := r.seen()
	for _, in := range []map[string]any{
		{"series_id": 1}, {"episode_id": 1}, {"movie_id": 1}, {"download_id": "abc"},
	} {
		wantCode(t, call(t, cs, "get_history", pw(in)), CodeInvalidInput)
	}
	for _, in := range []map[string]any{
		{"series_id": 1}, {"season_number": 1}, {"episode_ids": []int{1}}, {"movie_ids": []int{1}}, {"path": "/x"},
	} {
		in["name"] = "CheckHealth"
		wantCode(t, call(t, cs, "run_command", pw(in)), CodeInvalidInput)
	}
	for _, name := range []string{"RssSync", "MoviesSearch", "RefreshSeries", "NoSuchThing", ""} {
		res := call(t, cs, "run_command", pw(map[string]any{"name": name}))
		wantCode(t, res, CodeInvalidCommand)
		if !strings.Contains(text(res), "ApplicationIndexerSync, CheckHealth, IndexerDefinitionUpdate") {
			t.Fatalf("the error does not list the commands: %s", text(res))
		}
	}
	for _, app := range []string{"sonarr", "radarr"} {
		wantCode(t, call(t, cs, "get_history", map[string]any{"app": app, "indexer_id": 1}), CodeInvalidInput)
		wantCode(t, call(t, cs, "get_history", map[string]any{"app": app, "failed_only": true}), CodeInvalidInput)
	}
	s1, r1, p1 := r.seen()
	if s1 != s0 || r1 != r0 || p1 != p0 {
		t.Fatalf("a refused call reached a fake: sonarr %d, radarr %d, prowlarr %d", s1-s0, r1-r0, p1-p0)
	}
	if len(r.prowlarr.Writes()) != 0 {
		t.Fatalf("writes: %+v", r.prowlarr.Writes())
	}
}

func TestProwlarrScopes(t *testing.T) {
	r := prowlarrRig(t, nil)
	_, _, p0 := r.seen()
	readOnly := r.tok(t, "pw-read", "sonarr:read prowlarr:read")
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"run_command", pw(map[string]any{"name": "CheckHealth"})},
		{"search_indexers", map[string]any{"query": "x"}},
		{"set_indexer_enabled", map[string]any{"indexer_ids": []int{1}, "enabled": false, "confirm": true}},
	} {
		res := call(t, readOnly, c.tool, c.args)
		if code := errCode(t, res); code != CodeInsufficientScope || !strings.Contains(text(res), "prowlarr:write") {
			t.Errorf("%s: %s, %s", c.tool, code, text(res))
		}
	}
	if _, _, p := r.seen(); p != p0 {
		t.Fatalf("Prowlarr was asked %d times for a connection without prowlarr:write", p-p0)
	}
	// Without prowlarr:read nothing of Prowlarr answers.
	noPW := r.tok(t, "no-pw", "sonarr:read radarr:read prowlarr:write")
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"get_health", pw(nil)}, {"get_command", pw(nil)}, {"get_history", pw(nil)}, {"run_command", pw(map[string]any{"name": "CheckHealth"})},
		{"list_indexers", nil}, {"get_indexer", map[string]any{"indexer_id": 1}}, {"get_indexer_stats", nil}, {"list_indexer_apps", nil},
		{"search_indexers", map[string]any{"query": "x"}}, {"set_indexer_enabled", map[string]any{"indexer_ids": []int{1}, "enabled": false}},
	} {
		res := call(t, noPW, c.tool, c.args)
		if code := errCode(t, res); code != CodeInsufficientScope || !strings.Contains(text(res), "prowlarr:read") {
			t.Errorf("%s: %s, %s", c.tool, code, text(res))
		}
	}
	m := structured(t, call(t, noPW, "get_overview", nil))
	if ng, _ := json.Marshal(m["not_granted"]); string(ng) != `["prowlarr"]` || m["prowlarr"] != nil || m["sonarr"] == nil {
		t.Fatalf("overview: not_granted %s, prowlarr %v", ng, m["prowlarr"])
	}
	if _, _, p := r.seen(); p != p0 {
		t.Fatalf("Prowlarr was asked %d times for a connection without prowlarr:read", p-p0)
	}
	// list_indexer_apps checks only the apps the token may read.
	r.fake.Set(func(s *fake.Server) { s.ProwlarrSynced = []int{1, 2} })
	noRadarr := r.tok(t, "no-radarr", "sonarr:read prowlarr:read")
	_, r0, _ := r.seen()
	m = structured(t, call(t, noRadarr, "list_indexer_apps", nil))
	leakFree(t, "list_indexer_apps", m)
	nc, _ := json.Marshal(m["not_checked"])
	if string(nc) != `[{"app":"radarr","reason":"not_granted"}]` {
		t.Fatalf("not_checked: %s", nc)
	}
	for _, ix := range m["indexers"].([]any) {
		row := ix.(map[string]any)
		if _, has := row["in_radarr"]; has || row["in_sonarr"] == nil {
			t.Fatalf("columns: %v", row)
		}
	}
	if _, r1, _ := r.seen(); r1 != r0 {
		t.Fatalf("Radarr was asked %d times without radarr:read", r1-r0)
	}
}

func TestProwlarrErrors(t *testing.T) {
	r := prowlarrRig(t, nil)
	cs := r.session(t)
	r.prowlarr.SetDown(true)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_indexers", nil}, {"get_indexer", map[string]any{"indexer_id": 1}}, {"get_indexer_stats", nil}, {"list_indexer_apps", nil},
		{"get_command", pw(nil)}, {"get_history", pw(nil)}, {"run_command", pw(map[string]any{"name": "CheckHealth"})},
		{"search_indexers", map[string]any{"query": "x"}}, {"set_indexer_enabled", map[string]any{"indexer_ids": []int{1}, "enabled": false}},
	} {
		if code := errCode(t, call(t, cs, c.tool, c.args)); code != "prowlarr_error" {
			t.Errorf("%s with Prowlarr down: %s", c.tool, code)
		}
	}
	// get_health says so in the answer; the others' sections stay.
	h := structured(t, call(t, cs, "get_health", pw(nil)))
	p, _ := h["prowlarr"].(map[string]any)
	if p == nil || p["reachable"] != false || p["error"] != "bad_response" || len(h["issues"].([]any)) != 0 || len(h["indexers"].([]any)) != 0 {
		t.Fatalf("health with Prowlarr down: %v", h)
	}
	for _, k := range []string{"download_clients", "import_lists", "notifications", "root_folders", "disks"} {
		if _, has := h[k]; has {
			t.Errorf("Prowlarr's health has %s", k)
		}
	}
	ov := structured(t, call(t, cs, "get_overview", nil))
	pov, _ := ov["prowlarr"].(map[string]any)
	if ov["sonarr"] == nil || ov["radarr"] == nil || pov == nil || pov["status"].(map[string]any)["reachable"] != false {
		t.Fatalf("overview with Prowlarr down: %v", ov)
	}
	if ixs := pov["indexers"].(map[string]any); ixs["total"].(float64) != 0 || len(ixs["failing_names"].([]any)) != 0 {
		t.Fatalf("overview indexers with Prowlarr down: %v", ixs)
	}
	// A Sonarr that is down costs only its column.
	r.prowlarr.SetDown(false)
	r.fake.SetDown(true)
	m := structured(t, call(t, cs, "list_indexer_apps", nil))
	nc, _ := json.Marshal(m["not_checked"])
	if string(nc) != `[{"app":"sonarr","reason":"sonarr_error"}]` {
		t.Fatalf("not_checked: %s", nc)
	}
}

func TestProwlarrToolLists(t *testing.T) {
	r := prowlarrRig(t, nil)
	res, err := r.session(t).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "tools_list_prowlarr", res.Tools)
	own := []string{"list_indexers", "get_indexer", "get_indexer_stats", "list_indexer_apps", "search_indexers", "set_indexer_enabled"}
	bytes := 0
	for _, tl := range res.Tools {
		if !slices.Contains(own, tl.Name) {
			continue
		}
		in, _ := json.Marshal(tl.InputSchema)
		bytes += len(tl.Description) + len(in)
		if len(tl.Description) >= 330 || !strings.HasSuffix(tl.Description, untrustedProwlarr) {
			t.Errorf("%s: description of %d characters, ending %q", tl.Name, len(tl.Description), tl.Description[max(0, len(tl.Description)-40):])
		}
		props, _ := tl.InputSchema.(map[string]any)["properties"].(map[string]any)
		if _, has := props["app"]; has {
			t.Errorf("%s has an app argument", tl.Name)
		}
		switch tl.Name {
		case "search_indexers":
			a := tl.Annotations
			if a == nil || a.ReadOnlyHint || a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || !*a.OpenWorldHint {
				t.Errorf("search_indexers annotations: %+v", a)
			}
		case "set_indexer_enabled":
			if a := tl.Annotations; a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
				t.Errorf("set_indexer_enabled annotations: %+v", a)
			}
		}
	}
	// The size of the whole list against the same rig without Prowlarr.
	with := measureToolList(t, r.session(t))
	two, _ := twoApps(t)
	without := measureToolList(t, two.session(t))
	t.Logf("Prowlarr's six tools: %d bytes of descriptions and input schemas; with the shared tools' app choice, history and run_command inputs the list grows %d bytes (%d to %d)",
		bytes, with-without, without, with)

	noMapSchemas(t, r.session(t))

	// Writes off: the two write tools are not listed, and run_command is not
	// registered at all (it is a write tool of every app).
	off := prowlarrRig(t, func(o *Options) { o.Writes, o.Delete = false, false })
	names := toolNames(t, off.session(t))
	for _, n := range []string{"list_indexers", "get_indexer", "get_indexer_stats", "list_indexer_apps", "get_health", "get_history", "get_command"} {
		if !slices.Contains(names, n) {
			t.Errorf("writes off: %s is not listed", n)
		}
	}
	for _, n := range []string{"search_indexers", "set_indexer_enabled", "run_command"} {
		if slices.Contains(names, n) {
			t.Errorf("writes off: %s is listed", n)
		}
	}
	noMapSchemas(t, off.session(t))
}

// Prowlarr alone: the app argument is not needed, and its tools answer.
func TestProwlarrAlone(t *testing.T) {
	fp, addP := withProwlarr(t)
	r := newRig(t, func(o *Options) { addP(o); o.Sonarr = nil; o.Writes = true })
	cs := r.session(t)
	h := structured(t, call(t, cs, "get_health", nil))
	if h["app"] != "prowlarr" || h["prowlarr"] == nil {
		t.Fatalf("health: %v", h)
	}
	m := structured(t, call(t, cs, "list_indexer_apps", nil))
	if nc, _ := json.Marshal(m["not_checked"]); string(nc) != "[]" {
		t.Fatalf("not_checked: %s", nc)
	}
	if fp.Count("GET /api/v1/indexer") == 0 {
		t.Fatal("no indexer read")
	}
}
