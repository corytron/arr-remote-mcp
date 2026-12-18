package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/profilarr"
	"github.com/corytron/arr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Profilarr's tools through the wire (multi-app.md §5.2, §5.4).

const syncLine = "POST /api/v1/databases/1/sync"

// withProfilarr returns a fake Profilarr and the option that adds its client.
func withProfilarr(t *testing.T) (*fake.Profilarr, func(*Options)) {
	t.Helper()
	f := fake.NewProfilarr()
	t.Cleanup(f.Close)
	pc, err := profilarr.New(profilarr.Config{URL: f.URL, APIKey: fake.ProfilarrKey, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return f, func(o *Options) { o.Profilarr = pc }
}

// pfRig is a rig with Sonarr and Profilarr, writes on, a short poll and a
// 300 ms waiting rule.
func pfRig(t *testing.T, writes bool) (*rig, *fake.Profilarr, *syncBuf) {
	t.Helper()
	f, add := withProfilarr(t)
	logs := &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := newRig(t, func(o *Options) {
		add(o)
		o.Writes = writes
		o.CommandPoll, o.AppWait = 5*time.Millisecond, 300*time.Millisecond
		o.Log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
		o.Background = ctx
	})
	return r, f, logs
}

// pfAll collects the raw text of every answer, for the leak check.
type pfAll struct{ b strings.Builder }

func (a *pfAll) call(t *testing.T, cs *sdk.ClientSession, tool string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res := call(t, cs, tool, args)
	b, _ := json.Marshal(res.StructuredContent)
	a.b.Write(b)
	a.b.WriteString(text(res))
	return res
}

func TestProfilarrReadsGolden(t *testing.T) {
	r, _, _ := pfRig(t, true)
	cs := r.session(t)
	for _, c := range []struct {
		name, tool string
		args       map[string]any
	}{
		{"profilarr_get_health", "get_health", map[string]any{"app": "profilarr"}},
		{"profilarr_list_profile_databases", "list_profile_databases", nil},
		{"profilarr_list_profilarr_jobs", "list_profilarr_jobs", nil},
		{"profilarr_list_profilarr_jobs_all", "list_profilarr_jobs", map[string]any{"show": "all"}},
	} {
		golden(t, c.name, structured(t, call(t, cs, c.tool, c.args)))
	}
	m := structured(t, call(t, cs, "get_overview", nil))
	if m["sonarr"] == nil || m["profilarr"] == nil {
		t.Fatalf("overview: %s", mustJSON(m))
	}
	golden(t, "profilarr_get_overview", m["profilarr"])
	// A failed sync to a linked app is a health issue.
	r2, f2, _ := pfRig(t, true)
	f2.SetAppStatus(2, "failed")
	golden(t, "profilarr_get_health_failed_app", structured(t, call(t, r2.session(t), "get_health", map[string]any{"app": "profilarr"})))
}

func TestProfilarrJobGolden(t *testing.T) {
	r, f, _ := pfRig(t, true)
	cs := r.session(t)
	f.SetJobReads(0, 0)
	call(t, cs, "sync_profile_database", map[string]any{"database_id": 1, "confirm": true})
	golden(t, "profilarr_get_profilarr_job", structured(t, call(t, cs, "get_profilarr_job", map[string]any{"job_id": 41})))
}

func TestProfilarrSyncGoldens(t *testing.T) {
	t.Run("preview", func(t *testing.T) {
		r, f, _ := pfRig(t, true)
		m := structured(t, call(t, r.session(t), "sync_profile_database", map[string]any{"database_id": 1}))
		golden(t, "profilarr_sync_preview", m)
		if m["confirmed"] != false || m["app"] != "profilarr" || f.Count(syncLine) != 0 || len(f.Writes()) != 0 {
			t.Fatalf("preview: %s, writes %v", mustJSON(m), f.Writes())
		}
	})
	t.Run("done", func(t *testing.T) {
		r, f, logs := pfRig(t, true)
		f.SetJobReads(1, 1)
		m := structured(t, call(t, r.session(t), "sync_profile_database", map[string]any{"database_id": 1, "confirm": true}))
		golden(t, "profilarr_sync_done", m)
		job := m["job"].(map[string]any)
		if m["status"] != "done" || m["confirmed"] != true || job["ok"] != true || f.Count(syncLine) != 1 || len(f.Writes()) != 1 {
			t.Fatalf("done: %s", mustJSON(m))
		}
		if !strings.Contains(logs.String(), "sync_profile_database start") || !strings.Contains(logs.String(), "sync_profile_database finish") {
			t.Fatalf("log: %s", logs.String())
		}
	})
	t.Run("failed job", func(t *testing.T) {
		r, f, _ := pfRig(t, true)
		f.SetFailJobs(true)
		m := structured(t, call(t, r.session(t), "sync_profile_database", map[string]any{"database_id": 1, "confirm": true}))
		golden(t, "profilarr_sync_failed", m)
		job := m["job"].(map[string]any)
		if m["status"] != "done" || job["ok"] != false || job["error"] == "" {
			t.Fatalf("failed: %s", mustJSON(m))
		}
	})
	t.Run("running", func(t *testing.T) {
		r, f, _ := pfRig(t, true)
		f.SetJobReads(100000, 0)
		m := structured(t, call(t, r.session(t), "sync_profile_database", map[string]any{"database_id": 1, "confirm": true}))
		golden(t, "profilarr_sync_running", m)
		if m["status"] != "running" || m["note"] != "get_profilarr_job reads the result." || f.Count(syncLine) != 1 {
			t.Fatalf("running: %s", mustJSON(m))
		}
		f.SetJobReads(0, 0) // let the watcher end
	})
}

func TestProfilarrRunningHoldsTheLock(t *testing.T) {
	r, f, _ := pfRig(t, true)
	cs := r.session(t)
	f.SetJobReads(100000, 0)
	args := map[string]any{"database_id": 1, "confirm": true}
	if m := structured(t, call(t, cs, "sync_profile_database", args)); m["status"] != "running" {
		t.Fatalf("first: %s", mustJSON(m))
	}
	wantCode(t, call(t, cs, "sync_profile_database", args), "busy")
	if f.Count(syncLine) != 1 {
		t.Fatalf("a busy confirm sent a request: %d", f.Count(syncLine))
	}
	// Another database is not held by it.
	if m := structured(t, call(t, cs, "sync_profile_database", map[string]any{"database_id": 2, "confirm": true})); m["status"] != "running" {
		t.Fatalf("database 2: %s", mustJSON(m))
	}
	// The job ends: the watcher frees the lock.
	f.SetJobReads(0, 0)
	deadline := time.Now().Add(3 * time.Second)
	for {
		res := call(t, cs, "sync_profile_database", args)
		if !res.IsError {
			if m := structured(t, res); m["status"] != "done" {
				t.Fatalf("after: %s", mustJSON(m))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("lock not freed: %s", text(res))
		}
		wantCode(t, res, "busy")
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProfilarrInputAndState(t *testing.T) {
	r, f, _ := pfRig(t, true)
	cs := r.session(t)
	wantCode(t, call(t, cs, "sync_profile_database", map[string]any{"database_id": 99}), "not_found")
	wantCode(t, call(t, cs, "sync_profile_database", map[string]any{"database_id": 99, "confirm": true}), "not_found")
	wantCode(t, call(t, cs, "sync_profile_database", map[string]any{"database_id": 0}), "invalid_input")
	wantCode(t, call(t, cs, "get_profilarr_job", map[string]any{"job_id": 0}), "invalid_input")
	wantCode(t, call(t, cs, "get_profilarr_job", map[string]any{"job_id": 999}), "not_found")
	if len(f.Writes()) != 0 {
		t.Fatalf("writes: %v", f.Writes())
	}

	r2, f2, _ := pfRig(t, true)
	f2.SetDatabaseEnabled(1, false)
	cs2 := r2.session(t)
	m := structured(t, call(t, cs2, "sync_profile_database", map[string]any{"database_id": 1}))
	if m["enabled"] != false || !strings.Contains(mustJSON(m["effects"]), "disabled") {
		t.Fatalf("preview: %s", mustJSON(m))
	}
	wantCode(t, call(t, cs2, "sync_profile_database", map[string]any{"database_id": 1, "confirm": true}), "invalid_input")
	if len(f2.Writes()) != 0 {
		t.Fatalf("a disabled database was synced: %v", f2.Writes())
	}
}

func TestProfilarrScope(t *testing.T) {
	r, f, _ := pfRig(t, true)
	// Sonarr write, Profilarr read only: the write is refused.
	tok := r.auth.tokenScope(t, "pfread", resource, time.Hour, "sonarr:read sonarr:write profilarr:read")
	cs := r.sessionWith(t, tok)
	wantCode(t, call(t, cs, "sync_profile_database", map[string]any{"database_id": 1}), "insufficient_scope")
	wantCode(t, call(t, cs, "sync_profile_database", map[string]any{"database_id": 1, "confirm": true}), "insufficient_scope")
	if len(f.Writes()) != 0 {
		t.Fatalf("writes: %v", f.Writes())
	}
	if res := call(t, cs, "list_profile_databases", nil); res.IsError {
		t.Fatalf("read refused: %s", text(res))
	}

	// No profilarr:read: nothing of Profilarr is read.
	before := len(f.Seen())
	tok = r.auth.tokenScope(t, "nopf", resource, time.Hour, "sonarr:read sonarr:write")
	cs = r.sessionWith(t, tok)
	wantCode(t, call(t, cs, "list_profile_databases", nil), "insufficient_scope")
	wantCode(t, call(t, cs, "get_profilarr_job", map[string]any{"job_id": 41}), "insufficient_scope")
	wantCode(t, call(t, cs, "list_profilarr_jobs", nil), "insufficient_scope")
	wantCode(t, call(t, cs, "sync_profile_database", map[string]any{"database_id": 1, "confirm": true}), "insufficient_scope")
	wantCode(t, call(t, cs, "get_health", map[string]any{"app": "profilarr"}), "insufficient_scope")
	m := structured(t, call(t, cs, "get_overview", nil))
	if ng := mustJSON(m["not_granted"]); ng != `["profilarr"]` || m["profilarr"] != nil || m["sonarr"] == nil {
		t.Fatalf("overview: not_granted %s, profilarr %v", ng, m["profilarr"])
	}
	if got := len(f.Seen()); got != before {
		t.Fatalf("Profilarr saw %d requests for a token without profilarr:read: %v", got-before, f.Seen()[before:])
	}
}

func TestProfilarrErrors(t *testing.T) {
	t.Run("down", func(t *testing.T) {
		r, f, _ := pfRig(t, true)
		f.SetDown(true)
		cs := r.session(t)
		res := call(t, cs, "list_profile_databases", nil)
		if !res.IsError || !strings.Contains(text(res), `"code":"profilarr_`) {
			t.Fatalf("list: %s", text(res))
		}
		if res := call(t, cs, "get_profilarr_job", map[string]any{"job_id": 41}); !res.IsError || !strings.Contains(text(res), `"code":"profilarr_`) {
			t.Fatalf("job: %s", text(res))
		}
		if res := call(t, cs, "sync_profile_database", map[string]any{"database_id": 1}); !res.IsError || !strings.Contains(text(res), `"code":"profilarr_`) {
			t.Fatalf("sync: %s", text(res))
		}
		if res := call(t, cs, "list_profilarr_jobs", nil); !res.IsError || !strings.Contains(text(res), `"code":"profilarr_`) {
			t.Fatalf("jobs: %s", text(res))
		}
		h := structured(t, call(t, cs, "get_health", map[string]any{"app": "profilarr"}))
		info := h["profilarr"].(map[string]any)
		if info["reachable"] != false || info["error"] == "" || len(h["issues"].([]any)) != 0 || h["linked_apps"] != nil {
			t.Fatalf("health: %s", mustJSON(h))
		}
		// Sonarr's section still comes back.
		o := structured(t, call(t, cs, "get_overview", nil))
		pf := o["profilarr"].(map[string]any)
		if o["sonarr"] == nil || pf["status"].(map[string]any)["reachable"] != false || len(pf["databases"].([]any)) != 0 || len(pf["apps"].([]any)) != 0 {
			t.Fatalf("overview: %s", mustJSON(o))
		}
		if o["sonarr"].(map[string]any)["status"].(map[string]any)["reachable"] != true {
			t.Fatalf("sonarr: %s", mustJSON(o["sonarr"]))
		}
	})
	t.Run("unsupported version", func(t *testing.T) {
		r, f, _ := pfRig(t, true)
		f.Set(func(s *fake.Profilarr) { s.Version = "1.9.0" })
		cs := r.session(t)
		res := call(t, cs, "list_profile_databases", nil)
		if !res.IsError || !strings.Contains(text(res), "needs Profilarr 2.x") || !strings.Contains(text(res), "1.9.0") {
			t.Fatalf("list: %s", text(res))
		}
		h := structured(t, call(t, cs, "get_health", map[string]any{"app": "profilarr"}))
		info := h["profilarr"].(map[string]any)
		if info["reachable"] != false || !strings.Contains(info["error"].(string), "needs Profilarr 2.x") {
			t.Fatalf("health: %s", mustJSON(h))
		}
		if len(f.Writes()) != 0 {
			t.Fatalf("writes: %v", f.Writes())
		}
	})
}

func TestProfilarrNoLeak(t *testing.T) {
	r, f, _ := pfRig(t, true)
	cs := r.session(t)
	var all pfAll
	f.SetFailJobs(false)
	all.call(t, cs, "get_health", map[string]any{"app": "profilarr"})
	// Only Profilarr's section of the overview: Sonarr's has its own wiki links.
	ov := structured(t, call(t, cs, "get_overview", nil))
	b, _ := json.Marshal(ov["profilarr"])
	all.b.Write(b)
	all.call(t, cs, "list_profile_databases", nil)
	for _, id := range []int{1, 2} {
		all.call(t, cs, "sync_profile_database", map[string]any{"database_id": id})
		all.call(t, cs, "sync_profile_database", map[string]any{"database_id": id, "confirm": true})
	}
	all.call(t, cs, "get_profilarr_job", map[string]any{"job_id": 41})
	all.call(t, cs, "get_profilarr_job", map[string]any{"job_id": 999})
	for _, show := range []string{"waiting", "finished", "failed", "all"} {
		all.call(t, cs, "list_profilarr_jobs", map[string]any{"show": show})
	}
	got := all.b.String()
	if got == "" {
		t.Fatal("no answers collected")
	}
	for _, bad := range []string{fake.ProfilarrLeakMarker, "http://", "https://", "token", "Token", fake.ProfilarrKey} {
		if strings.Contains(got, bad) {
			t.Errorf("an answer contains %q: %s", bad, got[max(0, strings.Index(got, bad)-80):min(len(got), strings.Index(got, bad)+80)])
		}
	}
	// The public database shows host and path, the private one no repository.
	m := structured(t, call(t, cs, "list_profile_databases", nil))
	dbs := m["databases"].([]any)
	if dbs[0].(map[string]any)["repository"] != "example.net/fake/database-one.git" || dbs[1].(map[string]any)["repository"] != nil {
		t.Fatalf("repositories: %s", mustJSON(dbs))
	}
}

func TestProfilarrToolsListGolden(t *testing.T) {
	r, _, _ := pfRig(t, true)
	res, err := r.session(t).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "tools_list_profilarr", res.Tools)
	have := toolNames(t, r.session(t))
	for _, n := range []string{"list_profile_databases", "get_profilarr_job", "list_profilarr_jobs", "sync_profile_database"} {
		if !slices.Contains(have, n) {
			t.Errorf("%s not listed", n)
		}
	}
	for _, tl := range res.Tools {
		if tl.OutputSchema == nil {
			t.Errorf("%s has no output schema", tl.Name)
		}
		switch tl.Name {
		case "list_profile_databases", "get_profilarr_job", "list_profilarr_jobs", "sync_profile_database":
			if len(tl.Description) >= 330 || !strings.HasSuffix(tl.Description, untrustedProfilarr) {
				t.Errorf("%s: description %d bytes, ends %q", tl.Name, len(tl.Description), tl.Description[max(0, len(tl.Description)-30):])
			}
		}
	}
	noMapSchemas(t, r.session(t))

	// Writes off: no write tool.
	ro, _, _ := pfRig(t, false)
	names := toolNames(t, ro.session(t))
	if slices.Contains(names, "sync_profile_database") || !slices.Contains(names, "list_profile_databases") || !slices.Contains(names, "get_profilarr_job") {
		t.Fatalf("writes off: %v", names)
	}
	noMapSchemas(t, ro.session(t))
}

// The four tools' share of the tool list: descriptions plus input schemas.
func TestProfilarrToolListSize(t *testing.T) {
	r, _, _ := pfRig(t, true)
	res, err := r.session(t).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, tl := range res.Tools {
		switch tl.Name {
		case "list_profile_databases", "get_profilarr_job", "list_profilarr_jobs", "sync_profile_database":
			in, _ := json.Marshal(tl.InputSchema)
			t.Logf("%-24s description %4d  input schema %4d", tl.Name, len(tl.Description), len(in))
			total += len(tl.Description) + len(in)
		}
	}
	t.Logf("Profilarr's four tools add %d bytes of descriptions plus input schemas", total)
}

// A repository is shown as host and path only: a git URL's user or token,
// its scheme and its query never reach an answer.
func TestRepoShown(t *testing.T) {
	tok := "tok" + "en-123"
	for in, want := range map[string]string{
		"https://example.net/fake/database-one.git":            "example.net/fake/database-one.git",
		"https://user:" + tok + "@example.net/fake/db.git/":    "example.net/fake/db.git",
		"https://" + tok + "@example.net/fake/db.git?x=" + tok: "example.net/fake/db.git",
		"git@example.net:fake/db.git":                          "example.net:fake/db.git",
		"user:" + tok + "@example.net/fake/db.git":             "example.net/fake/db.git",
		"": "",
	} {
		got := repoShown(in)
		if got != want || strings.Contains(got, tok) {
			t.Errorf("repoShown(%q) = %q, want %q", in, got, want)
		}
	}
	if got := pfText("fatal: unable to access 'https://" + tok + "@example.net/fake/db.git/': 403"); strings.Contains(got, tok) || !strings.Contains(got, "https://example.net") {
		t.Errorf("job text keeps a token or loses the host: %q", got)
	}
}

// A scheduled job between runs (seen on a real Profilarr 2.3) is queued and
// still holds its last run's result: the answer says whose result it is.
func TestProfilarrScheduledJob(t *testing.T) {
	r, _, _ := pfRig(t, false)
	m := structured(t, call(t, r.session(t), "get_profilarr_job", map[string]any{"job_id": fake.ProfilarrScheduledJob}))
	if m["finished"] != false || m["status"] != "queued" || m["source"] != "schedule" || m["result"] != "Nothing to pull" || m["ok"] != nil ||
		!strings.Contains(mustJSON(m["note"]), "previous run") {
		t.Fatalf("scheduled job: %s", mustJSON(m))
	}
}

// A job that is not a pull is not shown: its result can quote a linked
// app's address.
func TestProfilarrOtherJobHidden(t *testing.T) {
	r, _, _ := pfRig(t, false)
	res := call(t, r.session(t), "get_profilarr_job", map[string]any{"job_id": fake.ProfilarrAppJob})
	b := mustJSON(res)
	if !res.IsError || !strings.Contains(b, "not_found") || strings.Contains(b, fake.ProfilarrLeakMarker) {
		t.Fatalf("an app sync job: %s", b)
	}
}

// A link is cut before the text is: a URL that the length cut would split
// inside its token must not come back as a host.
func TestPfTextCutsLinksFirst(t *testing.T) {
	tok := "ghp_" + strings.Repeat("t", 60)
	for pad := MaxFieldBytes - 80; pad < MaxFieldBytes+10; pad++ {
		got := pfText(strings.Repeat("a", pad) + " https://" + tok + "@example.net/owner/repo.git failed")
		if strings.Contains(got, "ghp_") || strings.Contains(got, "tttt") {
			t.Fatalf("pad %d: a token part is shown: %q", pad, got[len(got)-90:])
		}
	}
}

// With auto-pull off the preview says that Profilarr only checks.
func TestProfilarrAutoPullOffPreview(t *testing.T) {
	r, _, _ := pfRig(t, true)
	m := structured(t, call(t, r.session(t), "sync_profile_database", map[string]any{"database_id": 2}))
	if e := mustJSON(m["effects"]); !strings.Contains(e, "Auto-pull is off") || strings.Contains(e, "pulls the linked") {
		t.Fatalf("effects: %s", e)
	}
}

// list_profilarr_jobs: what show selects, the order, the limit, and that it
// only reads.
func TestProfilarrListJobs(t *testing.T) {
	r, f, _ := pfRig(t, true)
	cs := r.session(t)
	f.SetJobReads(0, 0)
	call(t, cs, "sync_profile_database", map[string]any{"database_id": 1, "confirm": true}) // job 41, done
	writes := len(f.Writes())
	ids := func(args map[string]any) (got []int, m map[string]any) {
		m = structured(t, call(t, cs, "list_profilarr_jobs", args))
		for _, j := range m["jobs"].([]any) {
			got = append(got, int(j.(map[string]any)["job_id"].(float64)))
		}
		return got, m
	}
	for _, c := range []struct {
		show  string
		want  []int
		total float64
	}{{"", []int{1}, 1}, {"waiting", []int{1}, 1}, {"finished", []int{41, 4, 3, 2}, 4}, {"failed", []int{2}, 1}, {"all", []int{41, 4, 3, 2, 1}, 5}, {" ALL ", []int{41, 4, 3, 2, 1}, 5}} {
		got, m := ids(map[string]any{"show": c.show})
		if !slices.Equal(got, c.want) || m["total"] != c.total || m["count"] != float64(len(c.want)) || m["note"] != nil {
			t.Errorf("show %q: jobs %v, total %v, count %v, note %v", c.show, got, m["total"], m["count"], m["note"])
		}
		if cs := mustJSON(m["counts"]); cs != `[{"count":1,"status":"failed"},{"count":1,"status":"queued"},{"count":3,"status":"success"}]` {
			t.Errorf("show %q: counts %s", c.show, cs)
		}
	}
	got, m := ids(map[string]any{"show": "all", "limit": 2})
	if !slices.Equal(got, []int{41, 4}) || m["total"] != float64(5) || !strings.Contains(m["note"].(string), "3 more match") {
		t.Fatalf("limit: jobs %v, %s", got, mustJSON(m))
	}
	// The scheduled job shows its previous run's outcome and no result text.
	_, m = ids(nil)
	row := m["jobs"].([]any)[0].(map[string]any)
	if row["type"] != "pcd.sync" || row["status"] != "queued" || row["source"] != "schedule" || row["last_result"] != "skipped" || row["duration_ms"] != float64(383) || row["result"] != nil || row["error"] != nil {
		t.Fatalf("the scheduled job: %s", mustJSON(row))
	}
	wantCode(t, call(t, cs, "list_profilarr_jobs", map[string]any{"show": "broken"}), "invalid_input")
	wantCode(t, call(t, cs, "list_profilarr_jobs", map[string]any{"limit": 101}), "invalid_input")
	if len(f.Writes()) != writes {
		t.Fatalf("list_profilarr_jobs wrote: %v", f.Writes()[writes:])
	}
}
