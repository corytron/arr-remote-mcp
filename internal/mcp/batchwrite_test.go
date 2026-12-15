package mcp

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/corytron/sonarr-remote-mcp/internal/sonarr"
	"github.com/corytron/sonarr-remote-mcp/test/fake"
)

// ---- waiting for commands (D19) ----

func TestAwaitWaitSchedule(t *testing.T) {
	ms := time.Millisecond
	got := []time.Duration{}
	for i := 0; i < 7; i++ {
		got = append(got, awaitWait(i, 2*time.Second))
	}
	want := []time.Duration{100 * ms, 250 * ms, 500 * ms, time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("poll %d waits %v, want %v", i, got[i], want[i])
		}
	}
	for i := 0; i < 6; i++ { // a small poll caps every wait
		if d := awaitWait(i, 5*ms); d != 5*ms {
			t.Fatalf("poll %d waits %v with poll 5ms", i, d)
		}
	}
}

// A command that ends at once returns in well under a poll interval, and
// the polls follow the schedule.
func TestAwaitReturnsFastAndFollowsSchedule(t *testing.T) {
	r, _ := writeRig(t, func(o *Options) { o.CommandPoll, o.ResponseWait = 2*time.Second, 10*time.Second })
	r.fake.Set(func(s *fake.Server) { s.CommandSteps = 1 })
	t0 := time.Now()
	m := structured(t, call(t, r.session(t), "run_command", map[string]any{"name": "RssSync"}))
	if m["state"] != "completed" || time.Since(t0) > 800*time.Millisecond {
		t.Fatalf("state %v after %v", m["state"], time.Since(t0))
	}

	var mu sync.Mutex
	var at []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		at = append(at, time.Now())
		n := len(at)
		mu.Unlock()
		status := "started"
		if n >= 4 {
			status = "completed"
		}
		fmt.Fprintf(w, `{"id":7,"name":"X","status":%q}`, status)
	}))
	defer srv.Close()
	c, err := sonarr.New(sonarr.Config{URL: srv.URL, APIKey: fake.Key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	w := &writes{c: c, poll: 2 * time.Second, responseWait: 10 * time.Second}
	start := time.Now()
	cmd, ended := w.await(t.Context(), start, sonarr.Command{ID: 7, Status: "queued"})
	if !ended || cmd.Status != "completed" || len(at) != 4 {
		t.Fatalf("ended %v, %v, %d polls", ended, cmd.Status, len(at))
	}
	prev := start
	for i, want := range []time.Duration{100, 250, 500} {
		gap := at[i].Sub(prev)
		prev = at[i]
		want *= time.Millisecond
		if gap < want-10*time.Millisecond || gap > want+250*time.Millisecond {
			t.Fatalf("poll %d came %v after the one before, want about %v", i, gap, want)
		}
	}
}

// ---- series_id for mark_failed and remove_blocklist ----

func TestSeriesIDNarrowsLookups(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	// HistGrabbed and BlockA belong to series 1, HistGrabbed2 and BlockB to series 2.
	if m := structured(t, call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistGrabbed, "series_id": 1})); m["history_id"].(float64) != fake.HistGrabbed {
		t.Fatalf("%v", m)
	}
	if m := structured(t, call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": fake.BlockB, "series_id": 2})); m["blocklist_id"].(float64) != fake.BlockB {
		t.Fatalf("%v", m)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"mark_failed", map[string]any{"history_id": fake.HistGrabbed, "series_id": 2}},
		{"mark_failed", map[string]any{"history_id": fake.HistGrabbed, "series_id": 2, "confirm": true}},
		{"remove_blocklist", map[string]any{"blocklist_id": fake.BlockB, "series_id": 1}},
		{"remove_blocklist", map[string]any{"blocklist_id": fake.BlockB, "series_id": 1, "confirm": true}},
	} {
		res := call(t, cs, c.tool, c.args)
		wantCode(t, res, CodeNotFound)
		if !strings.Contains(text(res), "of series") || !strings.Contains(text(res), "Check the series_id") {
			t.Fatalf("%s: message does not blame the series_id: %s", c.tool, text(res))
		}
	}
	// A non-grabbed event of series 1: the second scan keeps the filter.
	wantCode(t, call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistImported, "series_id": 1}), CodeInvalidInput)
	wantCode(t, call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistImported, "series_id": 2}), CodeNotFound)
	for _, bad := range []int{0, -1} {
		wantCode(t, call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistGrabbed, "series_id": bad}), CodeInvalidInput)
		wantCode(t, call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": fake.BlockA, "series_id": bad}), CodeInvalidInput)
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a lookup wrote")
	}
}

// ---- manual_import with downloads ----

const (
	qhPath   = "/downloads/complete/The.Quiet.Harbor.S02E04.2160p.WEB-DL/qh.s02e04.mkv"
	dirMyst  = "/downloads/complete/QH.s2e5.mystery.release/"
	mystPath = dirMyst + "mystery.mkv"
)

// twoDownloads: one entry without files (the whole candidate list of a
// clean download), one with a correction.
func twoDownloads() []any {
	return []any{
		map[string]any{"download_id": fake.DLBlocked},
		map[string]any{"download_id": fake.DLPending, "files": []any{map[string]any{"path": mystPath, "series_id": 1, "season_number": 2,
			"episode_numbers": []int{5}, "quality": "webdl-2160p", "languages": []string{"english"}, "release_group": "FIXED"}}},
	}
}

func commandFiles(t *testing.T, p fake.Posted) []struct {
	Path       string `json:"path"`
	DownloadID string `json:"downloadId"`
} {
	t.Helper()
	var body struct {
		Name  string `json:"name"`
		Files []struct {
			Path       string `json:"path"`
			DownloadID string `json:"downloadId"`
		} `json:"files"`
	}
	if err := json.Unmarshal(p.Body, &body); err != nil || body.Name != "ManualImport" {
		t.Fatalf("not a ManualImport command: %s", p.Body)
	}
	return body.Files
}

func commandsPosted(r *rig) (n int) {
	for _, w := range r.fake.Writes() {
		if w.Path == "/api/v3/command" {
			n++
		}
	}
	return n
}

func TestManualImportDownloadsPreviewAndConfirm(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"downloads": twoDownloads()}
	prev := structured(t, call(t, cs, "manual_import", args))
	golden(t, "manual_import_downloads_preview", prev)
	if prev["importable_count"].(float64) != 2 || prev["blocked_count"].(float64) != 0 || len(prev["downloads"].([]any)) != 2 {
		t.Fatalf("preview: %v", prev)
	}
	if _, ok := prev["files"]; ok {
		t.Fatalf("batch preview has a files key: %v", prev)
	}
	if commandsPosted(r) != 0 {
		t.Fatal("preview posted a command")
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "manual_import", args))
	golden(t, "manual_import_downloads_confirm", done)
	if commandsPosted(r) != 1 {
		t.Fatalf("%d commands posted, want one", commandsPosted(r))
	}
	files := commandFiles(t, lastPosted(t, r))
	if len(files) != 2 || files[0].DownloadID != fake.DLBlocked || files[1].DownloadID != fake.DLPending {
		t.Fatalf("command files: %+v", files)
	}
	if r.fake.InQueue(fake.DLBlocked) || r.fake.InQueue(fake.DLPending) {
		t.Fatal("imported downloads still queued")
	}
	if !strings.Contains(logs.String(), "manual_import start") || !strings.Contains(logs.String(), "manual_import finish") {
		t.Fatalf("logs: %s", logs)
	}
	// Every lock is free again.
	structured(t, call(t, cs, "remove_from_queue", map[string]any{"download_ids": []string{fake.DLFailed, fake.DLPack}, "confirm": true}))
}

func TestManualImportDownloadsValidation(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	entry := func(id string) any { return map[string]any{"download_id": id} }
	many := func(n int) []any {
		var out []any
		for i := 0; i < n; i++ {
			out = append(out, entry(fmt.Sprintf("DL_x%02d", i)))
		}
		return out
	}
	paths := func(n int, tag string) []any {
		var out []any
		for i := 0; i < n; i++ {
			out = append(out, map[string]any{"path": fmt.Sprintf("/downloads/%s/%d.mkv", tag, i)})
		}
		return out
	}
	for name, args := range map[string]map[string]any{
		"none":             {"downloads": []any{}},
		"21 entries":       {"downloads": many(21)},
		"duplicate ids":    {"downloads": []any{entry(fake.DLBlocked), entry(fake.DLBlocked)}},
		"blank id":         {"downloads": []any{entry("  ")}},
		"long id":          {"downloads": []any{entry(strings.Repeat("a", 201))}},
		"with download_id": {"downloads": []any{entry(fake.DLBlocked)}, "download_id": fake.DLPending},
		"with folder":      {"downloads": []any{entry(fake.DLBlocked)}, "folder": "/downloads/manual"},
		"with files":       {"downloads": []any{entry(fake.DLBlocked)}, "files": []any{map[string]any{"path": qhPath}}},
		"51 files":         {"downloads": []any{map[string]any{"download_id": "DL_a", "files": paths(51, "a")}}},
		"over 100 files": {"downloads": []any{map[string]any{"download_id": "DL_a", "files": paths(40, "a")},
			map[string]any{"download_id": "DL_b", "files": paths(40, "b")}, map[string]any{"download_id": "DL_c", "files": paths(40, "c")}}},
		"bad mode": {"downloads": []any{entry(fake.DLBlocked)}, "import_mode": "hardlink"},
	} {
		for _, confirm := range []bool{false, true} {
			args["confirm"] = confirm
			res := call(t, cs, "manual_import", args)
			if !res.IsError || !strings.Contains(text(res), `"code":"invalid_input"`) {
				t.Fatalf("%s (confirm %v): %s", name, confirm, text(res))
			}
		}
	}
	res := call(t, cs, "manual_import", map[string]any{"downloads": []any{map[string]any{"download_id": "DL_a", "files": paths(51, "a")}}})
	if !strings.Contains(text(res), "50") {
		t.Fatalf("message: %s", text(res))
	}
	res = call(t, cs, "manual_import", map[string]any{"downloads": []any{map[string]any{"download_id": "DL_a", "files": paths(40, "a")},
		map[string]any{"download_id": "DL_b", "files": paths(40, "b")}, map[string]any{"download_id": "DL_c", "files": paths(40, "c")}}})
	if !strings.Contains(text(res), "fewer downloads") {
		t.Fatalf("message does not ask for fewer downloads: %s", text(res))
	}
	// The single form still wants exactly one way.
	wantCode(t, call(t, cs, "manual_import", map[string]any{"files": []any{map[string]any{"path": qhPath}}}), CodeInvalidInput)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a refused call wrote")
	}
}

// A download that cannot be read, or whose files name an unknown path,
// carries its own error; the others go on.
func TestManualImportDownloadsOneBadDownloadDoesNotStopTheRest(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"downloads": []any{
		map[string]any{"download_id": fake.DLUnreadablePrefix + "01"},
		map[string]any{"download_id": fake.DLBlocked},
		map[string]any{"download_id": fake.DLPending, "files": []any{map[string]any{"path": "/etc/passwd"}}},
		map[string]any{"download_id": "DL_empty"},
	}}
	codes := func(m map[string]any) []string {
		var out []string
		for _, d := range m["downloads"].([]any) {
			e, _ := d.(map[string]any)["error"].(map[string]any)
			c, _ := e["code"].(string)
			out = append(out, c)
		}
		return out
	}
	prev := structured(t, call(t, cs, "manual_import", args))
	want := []string{"sonarr_error", "", "unknown_file", "nothing_to_import"}
	if got := codes(prev); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("error codes %v, want %v: %v", got, want, prev)
	}
	if len(prev["downloads"].([]any)[1].(map[string]any)["files"].([]any)) != 1 || prev["importable_count"].(float64) != 1 {
		t.Fatalf("the good download is missing: %v", prev)
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "manual_import", args))
	if done["imported_count"].(float64) != 1 || fmt.Sprint(codes(done)) != fmt.Sprint(want) {
		t.Fatalf("confirm: %v", done)
	}
	if files := commandFiles(t, lastPosted(t, r)); len(files) != 1 || files[0].DownloadID != fake.DLBlocked {
		t.Fatalf("command files: %+v", files)
	}
	// Nothing left to import: tool error, nothing posted, locks free.
	before := commandsPosted(r)
	wantCode(t, call(t, cs, "manual_import", map[string]any{"confirm": true, "downloads": []any{
		map[string]any{"download_id": fake.DLPending}, map[string]any{"download_id": fake.DLUnreadablePrefix + "01"}}}), CodeNothingToImport)
	if commandsPosted(r) != before {
		t.Fatal("nothing_to_import posted a command")
	}
	structured(t, call(t, cs, "remove_from_queue", map[string]any{"download_id": fake.DLPending, "confirm": true}))
}

// The locks of every entry are taken together: one held key refuses the
// call, and none of the others stays locked.
func TestManualImportDownloadsLocksAllOrNone(t *testing.T) {
	r, _ := writeRig(t, func(o *Options) { o.ResponseWait = 30 * time.Millisecond })
	r.fake.Set(func(s *fake.Server) { s.CommandSteps = 1 << 30 })
	cs := r.session(t)
	// A running single import holds download:<blocked>.
	m := structured(t, call(t, cs, "manual_import", map[string]any{"download_id": fake.DLBlocked, "confirm": true,
		"files": []any{map[string]any{"path": qhPath}}}))
	if st, _ := m["command"].(map[string]any); st["state"] != "running" {
		t.Fatalf("import not running: %v", m)
	}
	before := len(r.fake.Writes())
	res := call(t, cs, "manual_import", map[string]any{"confirm": true, "downloads": twoDownloads()})
	wantCode(t, res, CodeBusy)
	if !strings.Contains(text(res), fake.DLBlocked) {
		t.Fatalf("busy does not name the download: %s", text(res))
	}
	// The same through remove_from_queue's lock, in the other order.
	wantCode(t, call(t, cs, "remove_from_queue", map[string]any{"download_ids": []string{fake.DLFailed, fake.DLBlocked}, "confirm": true}), CodeBusy)
	if len(r.fake.Writes()) != before {
		t.Fatal("a busy call wrote")
	}
	// DLPending and DLFailed were not left locked by the refused calls.
	structured(t, call(t, cs, "remove_from_queue", map[string]any{"download_ids": []string{fake.DLPending, fake.DLFailed}, "confirm": true}))
	// Previews take no lock.
	structured(t, call(t, cs, "manual_import", map[string]any{"downloads": twoDownloads()}))
}

// A batch import that outlives its call holds every lock until the command
// ends.
func TestManualImportDownloadsRunningHoldsEveryLock(t *testing.T) {
	r, _ := writeRig(t, func(o *Options) { o.ResponseWait = 30 * time.Millisecond })
	r.fake.Set(func(s *fake.Server) { s.CommandSteps = 1 << 30 })
	cs := r.session(t)
	m := structured(t, call(t, cs, "manual_import", map[string]any{"confirm": true, "downloads": twoDownloads()}))
	if st, _ := m["command"].(map[string]any); st["state"] != "running" {
		t.Fatalf("not running: %v", m)
	}
	for _, id := range []string{fake.DLBlocked, fake.DLPending} {
		wantCode(t, call(t, cs, "remove_from_queue", map[string]any{"download_id": id, "confirm": true}), CodeBusy)
	}
	r.fake.FinishCommands()
	deadline := time.Now().Add(2 * time.Second)
	for _, id := range []string{fake.DLBlocked, fake.DLPending} {
		for {
			res := call(t, cs, "remove_from_queue", map[string]any{"download_id": id})
			if !res.IsError || strings.Contains(text(res), CodeNotFound) { // imported: gone from the queue, so not busy
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("lock of %s never released: %s", id, text(res))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// ---- remove_from_queue with download_ids ----

func TestRemoveFromQueueDownloadIDs(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"download_ids": []string{fake.DLBlocked, "DL_nope", fake.DLPack}, "blocklist": true}
	prev := structured(t, call(t, cs, "remove_from_queue", args))
	golden(t, "remove_from_queue_downloads_preview", prev)
	ds := prev["downloads"].([]any)
	if len(ds) != 3 || ds[1].(map[string]any)["error"] != "not_found" || len(prev["effects"].([]any)) == 0 {
		t.Fatalf("preview: %v", prev)
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("preview wrote")
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "remove_from_queue", args))
	golden(t, "remove_from_queue_downloads_confirm", done)
	w := r.fake.Writes()
	if len(w) != 1 || w[0].Method != "DELETE" || w[0].Path != "/api/v3/queue/bulk" || !strings.Contains(w[0].Query, "blocklist=true") {
		t.Fatalf("writes: %+v", w)
	}
	var body struct{ IDs []int }
	json.Unmarshal(w[0].Body, &body)
	if n := done["removed"].([]any)[1].(map[string]any)["removed_records"].(float64); int(n)+1 != len(body.IDs) || n < 2 {
		t.Fatalf("ids %v, removed %v", body.IDs, done["removed"])
	}
	if r.fake.InQueue(fake.DLBlocked) || r.fake.InQueue(fake.DLPack) {
		t.Fatal("downloads still queued")
	}
	if nf := done["not_found"].([]any); len(nf) != 1 || nf[0] != "DL_nope" {
		t.Fatalf("not_found: %v", nf)
	}
	if !strings.Contains(logs.String(), "remove_from_queue start") {
		t.Fatalf("logs: %s", logs)
	}
	// None found: a tool error, nothing sent. All found: not_found is an empty list.
	wantCode(t, call(t, cs, "remove_from_queue", map[string]any{"download_ids": []string{"DL_nope", "DL_nada"}, "confirm": true}), CodeNotFound)
	if len(r.fake.Writes()) != 1 {
		t.Fatal("not_found sent a delete")
	}
	all := structured(t, call(t, cs, "remove_from_queue", map[string]any{"download_ids": []string{fake.DLFailed}, "confirm": true}))
	if nf, ok := all["not_found"].([]any); !ok || len(nf) != 0 {
		t.Fatalf("not_found: %v", all)
	}
}

func TestRemoveFromQueueDownloadIDsInputs(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	var many []string
	for i := 0; i < 21; i++ {
		many = append(many, fmt.Sprintf("DL_%d", i))
	}
	for name, args := range map[string]map[string]any{
		"both":      {"download_id": fake.DLBlocked, "download_ids": []string{fake.DLPack}},
		"none":      {"download_ids": []string{}},
		"21":        {"download_ids": many},
		"duplicate": {"download_ids": []string{fake.DLBlocked, fake.DLBlocked}},
		"blank":     {"download_ids": []string{"  "}},
		"long":      {"download_ids": []string{strings.Repeat("a", 201)}},
	} {
		for _, confirm := range []bool{false, true} {
			args["confirm"] = confirm
			res := call(t, cs, "remove_from_queue", args)
			if !res.IsError || !strings.Contains(text(res), `"code":"invalid_input"`) {
				t.Fatalf("%s (confirm %v): %s", name, confirm, text(res))
			}
		}
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a refused call wrote")
	}
}

// Every download failing the same way is the call's own failure, in the
// preview and on confirm, and never a hint to set allow_rejected.
func TestBatchAllDownloadsFailingFailsTheCall(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	ids := []any{fake.DLUnreadablePrefix + "01", fake.DLUnreadablePrefix + "02"}
	dls := []any{map[string]any{"download_id": ids[0]}, map[string]any{"download_id": ids[1]}}
	before := commandsPosted(r)
	for _, confirm := range []bool{false, true} {
		res := call(t, cs, "manual_import", map[string]any{"downloads": dls, "confirm": confirm})
		wantCode(t, res, CodeSonarrError)
		if strings.Contains(text(res), "allow_rejected") {
			t.Fatalf("confirm %v: the error points at allow_rejected: %s", confirm, text(res))
		}
	}
	if commandsPosted(r) != before {
		t.Fatal("a failed batch posted a command")
	}
	wantCode(t, call(t, cs, "get_import_candidates", map[string]any{"download_ids": ids}), CodeSonarrError)
	// The locks are free again.
	args := map[string]any{"downloads": []any{map[string]any{"download_id": fake.DLBlocked}}}
	if res := call(t, cs, "manual_import", args); res.IsError {
		t.Fatalf("a later call failed: %s", text(res))
	}
}
