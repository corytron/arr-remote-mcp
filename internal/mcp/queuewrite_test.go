package mcp

import (
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/corytron/sonarr-remote-mcp/internal/sonarr"
	"github.com/corytron/sonarr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// noLeak fails when tool output holds anything the planted canary or a URL
// field name could have carried (D17).
func noLeak(t *testing.T, res *sdk.CallToolResult) {
	t.Helper()
	s := strings.ToLower(text(res))
	for _, bad := range []string{"canary", "indexer.example", "http://", "https://", "downloadurl", "nzbinfourl", "guid", "infohash"} {
		if strings.Contains(s, bad) {
			t.Fatalf("output leaks %q: %s", bad, s)
		}
	}
}

func lastPosted(t *testing.T, r *rig) fake.Posted {
	t.Helper()
	w := r.fake.Writes()
	if len(w) == 0 {
		t.Fatal("no write reached Sonarr")
	}
	return w[len(w)-1]
}

func TestQueueWriteScopesEnforced(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.sessionWith(t, r.auth.tokenScope(t, "readonly", resource, time.Hour, "sonarr:read"))
	for tool, args := range map[string]map[string]any{
		"remove_from_queue": {"download_id": fake.DLPack, "confirm": true},
		"mark_failed":       {"history_id": fake.HistGrabbed, "confirm": true},
		"remove_blocklist":  {"blocklist_id": fake.BlockA, "confirm": true},
	} {
		wantCode(t, call(t, cs, tool, args), CodeInsufficientScope)
	}
	if len(r.fake.Writes()) != 0 || !r.fake.InQueue(fake.DLPack) {
		t.Fatal("a refused call wrote")
	}
}

func TestRemoveFromQueueSeasonPack(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"download_id": fake.DLPack}
	prev := structured(t, call(t, cs, "remove_from_queue", args))
	golden(t, "remove_from_queue_preview_pack", prev)
	if len(r.fake.Writes()) != 0 || !r.fake.InQueue(fake.DLPack) {
		t.Fatal("preview changed something")
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "remove_from_queue", args))
	golden(t, "remove_from_queue_confirm_pack", done)
	w := lastPosted(t, r)
	if len(r.fake.Writes()) != 1 || w.Method != "DELETE" || w.Path != "/api/v3/queue/bulk" ||
		w.Query != "blocklist=false&removeFromClient=true&skipRedownload=false" || string(w.Body) != `{"ids":[506,507]}` {
		t.Fatalf("request: %+v body %s", w, w.Body)
	}
	if r.fake.InQueue(fake.DLPack) || !r.fake.InQueue(fake.DLBlocked) {
		t.Fatal("wrong records removed")
	}
	wantCode(t, call(t, cs, "remove_from_queue", args), CodeNotFound)
	if !strings.Contains(logs.String(), "remove_from_queue start") || !strings.Contains(logs.String(), "remove_from_queue finish") {
		t.Fatalf("logs: %s", logs)
	}
}

func TestRemoveFromQueueFlags(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"download_id": fake.DLFailed, "remove_from_client": false, "blocklist": true, "skip_redownload": true}
	prev := structured(t, call(t, cs, "remove_from_queue", args))
	fx := strings.Join(toStrings(prev["effects"]), " | ")
	for _, want := range []string{"stays in the download client", "is blocklisted", "does not search for another release"} {
		if !strings.Contains(fx, want) {
			t.Fatalf("effects miss %q: %s", want, fx)
		}
	}
	args["confirm"] = true
	call(t, cs, "remove_from_queue", args)
	if w := lastPosted(t, r); w.Query != "blocklist=true&removeFromClient=false&skipRedownload=true" || string(w.Body) != `{"ids":[504]}` {
		t.Fatalf("request: %+v body %s", w, w.Body)
	}
	// Defaults with blocklist: Sonarr searches again.
	prev = structured(t, call(t, cs, "remove_from_queue", map[string]any{"download_id": fake.DLBlocked, "blocklist": true}))
	if fx := strings.Join(toStrings(prev["effects"]), " | "); !strings.Contains(fx, "Sonarr searches for another release") {
		t.Fatalf("effects: %s", fx)
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestRemoveFromQueueErrors(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	wantCode(t, call(t, cs, "remove_from_queue", map[string]any{"download_id": "DL_nope"}), CodeNotFound)
	wantCode(t, call(t, cs, "remove_from_queue", map[string]any{"download_id": "DL_nope", "confirm": true}), CodeNotFound)
	wantCode(t, call(t, cs, "remove_from_queue", map[string]any{"download_id": "  "}), CodeInvalidInput)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("an error wrote")
	}
}

// remove_from_queue and manual_import share the download:<id> lock.
func TestRemoveFromQueueSharesManualImportLock(t *testing.T) {
	r, _ := writeRig(t, func(o *Options) { o.ResponseWait = 30 * time.Millisecond })
	r.fake.Set(func(s *fake.Server) { s.CommandSteps = 1 << 30 })
	cs := r.session(t)
	path := "/downloads/complete/The.Quiet.Harbor.S02E04.2160p.WEB-DL/qh.s02e04.mkv"
	m := structured(t, call(t, cs, "manual_import", map[string]any{"download_id": fake.DLBlocked, "confirm": true,
		"files": []any{map[string]any{"path": path}}}))
	if st, _ := m["command"].(map[string]any); st["state"] != "running" {
		t.Fatalf("import not running: %v", m)
	}
	before := len(r.fake.Writes())
	wantCode(t, call(t, cs, "remove_from_queue", map[string]any{"download_id": fake.DLBlocked, "confirm": true}), CodeBusy)
	if len(r.fake.Writes()) != before {
		t.Fatal("a busy call wrote")
	}
	// A preview takes no lock, and another download is free.
	structured(t, call(t, cs, "remove_from_queue", map[string]any{"download_id": fake.DLBlocked}))
	structured(t, call(t, cs, "remove_from_queue", map[string]any{"download_id": fake.DLFailed, "confirm": true}))
}

// concurrently runs a confirmed call on a slowed Sonarr and, while it holds
// its lock, a second identical call, which must be refused as busy.
func concurrently(t *testing.T, r *rig, cs *sdk.ClientSession, tool string, args map[string]any, hold time.Duration) *sdk.CallToolResult {
	t.Helper()
	r.fake.Set(func(s *fake.Server) { s.Slow = hold })
	defer r.fake.Set(func(s *fake.Server) { s.Slow = 0 })
	var wg sync.WaitGroup
	var first *sdk.CallToolResult
	wg.Add(1)
	go func() { defer wg.Done(); first = call(t, cs, tool, args) }()
	time.Sleep(hold / 3)
	wantCode(t, call(t, cs, tool, args), CodeBusy)
	wg.Wait()
	return first
}

func TestMarkFailedAndBlocklistLocks(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	if first := concurrently(t, r, cs, "mark_failed", map[string]any{"history_id": fake.HistGrabbed, "confirm": true}, 150*time.Millisecond); first.IsError {
		t.Fatalf("first: %s", text(first))
	}
	if first := concurrently(t, r, cs, "remove_blocklist", map[string]any{"blocklist_id": fake.BlockB, "confirm": true}, 150*time.Millisecond); first.IsError {
		t.Fatalf("first: %s", text(first))
	}
	if first := concurrently(t, r, cs, "remove_from_queue", map[string]any{"download_id": fake.DLPack, "confirm": true}, 150*time.Millisecond); first.IsError {
		t.Fatalf("first: %s", text(first))
	}
	if n := len(r.fake.Writes()); n != 3 {
		t.Fatalf("%d writes, want one per tool", n)
	}
}

func TestMarkFailedPreviewThenConfirm(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	res := call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistGrabbed})
	prev := structured(t, res)
	golden(t, "mark_failed_preview", prev)
	noLeak(t, res)
	ev := prev["event"].(map[string]any)
	want := map[string]any{"indexer": "Indexer Two", "release_group": "EXAMPLE", "protocol": "usenet", "download_client": "Grabber",
		"size_bytes": float64(4294967296), "custom_format_score": float64(10)}
	if ev["event_type"] != "grabbed" || !reflect.DeepEqual(ev["details"], want) {
		t.Fatalf("event: %v", ev)
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("preview wrote")
	}
	res = call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistGrabbed, "confirm": true})
	golden(t, "mark_failed_confirm", structured(t, res))
	w := lastPosted(t, r)
	if len(r.fake.Writes()) != 1 || w.Method != "POST" || w.Path != "/api/v3/history/failed/101" || w.Query != "" || len(w.Body) != 0 {
		t.Fatalf("request: %+v", w)
	}
	if !strings.Contains(logs.String(), "mark_failed start") || !strings.Contains(logs.String(), "mark_failed finish") {
		t.Fatalf("logs: %s", logs)
	}
}

func TestMarkFailedErrors(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	for _, id := range []int{fake.HistImported, fake.HistFailed} {
		for _, confirm := range []bool{false, true} {
			wantCode(t, call(t, cs, "mark_failed", map[string]any{"history_id": id, "confirm": confirm}), CodeInvalidInput)
		}
	}
	for _, id := range []int{1, 102, 119, 121, 99999} { // below, between and above the seeded ids
		wantCode(t, call(t, cs, "mark_failed", map[string]any{"history_id": id}), CodeNotFound)
	}
	wantCode(t, call(t, cs, "mark_failed", map[string]any{"history_id": 0}), CodeInvalidInput)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("an error wrote")
	}
	// Every seeded id is found (first, middle, last of the id-sorted list).
	for _, id := range []int{fake.HistGrabbed, fake.HistGrabbed2} {
		structured(t, call(t, cs, "mark_failed", map[string]any{"history_id": id}))
	}
	// Sonarr answering 404 to the POST itself is not_found too.
	r.fake.Set(func(s *fake.Server) { s.DropHistory(fake.HistGrabbed2) })
	wantCode(t, call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistGrabbed2, "confirm": true}), CodeNotFound)
}

func TestRemoveBlocklist(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	for _, id := range []int{fake.BlockA, fake.BlockB, fake.BlockC} { // first, middle, last
		res := call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": id})
		m := structured(t, res)
		noLeak(t, res)
		if int(m["item"].(map[string]any)["blocklist_id"].(float64)) != id {
			t.Fatalf("wrong item: %v", m)
		}
		if id == fake.BlockC {
			golden(t, "remove_blocklist_preview", m)
		}
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("preview wrote")
	}
	res := call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": fake.BlockB, "confirm": true})
	golden(t, "remove_blocklist_confirm", structured(t, res))
	w := lastPosted(t, r)
	if len(r.fake.Writes()) != 1 || w.Method != "DELETE" || w.Path != "/api/v3/blocklist/15" || w.Query != "" {
		t.Fatalf("request: %+v", w)
	}
	if r.fake.HasBlocklist(fake.BlockB) || !r.fake.HasBlocklist(fake.BlockA) {
		t.Fatal("wrong item removed")
	}
	for _, id := range []int{1, 12, 99999, fake.BlockB} {
		wantCode(t, call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": id}), CodeNotFound)
	}
	// Unknown at confirm time: Sonarr's 404 is not_found, its stack trace is not passed on.
	res = call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": fake.BlockB, "confirm": true})
	wantCode(t, res, CodeNotFound)
	if strings.Contains(text(res), "NzbDrone") {
		t.Fatalf("stack trace leaked: %s", text(res))
	}
	wantCode(t, call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": -1}), CodeInvalidInput)
	if !strings.Contains(logs.String(), "remove_blocklist start") || !strings.Contains(logs.String(), "remove_blocklist finish") {
		t.Fatalf("logs: %s", logs)
	}
}

func TestQueueWriteToolDescriptions(t *testing.T) {
	r, _ := writeRig(t, nil)
	res, err := r.session(t).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*bool{}
	for _, tool := range res.Tools {
		if tool.Name == "remove_from_queue" || tool.Name == "mark_failed" || tool.Name == "remove_blocklist" {
			got[tool.Name] = tool.Annotations.DestructiveHint
			if !strings.Contains(tool.Description, "untrusted") {
				t.Fatalf("%s: description lacks the untrusted-text note", tool.Name)
			}
		}
	}
	if len(got) != 3 || !*got["remove_from_queue"] || *got["mark_failed"] || *got["remove_blocklist"] {
		t.Fatalf("destructive hints: %v", got)
	}
}

// Sonarr lists history and the blocklist newest first, not in id order, and
// the lookup scans pages: the target may be on a later page, and past the
// cap it is reported as not searched.
func TestLookupScansPagesAndCaps(t *testing.T) {
	oldSize, oldPages := sonarr.ScanPageSize, sonarr.ScanMaxPages
	t.Cleanup(func() { sonarr.ScanPageSize, sonarr.ScanMaxPages = oldSize, oldPages })
	sonarr.ScanPageSize, sonarr.ScanMaxPages = 1, 6
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	// Grabbed, newest first: 120, 101, 9001. Id 101 is on page 2 (and in id order it is first).
	m := structured(t, call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistGrabbed}))
	if m["history_id"].(float64) != fake.HistGrabbed {
		t.Fatalf("%v", m)
	}
	// Blocklist newest first: 15, 7002, 7001, 7003, then the tie in id
	// order: 11, 20. Id 20 is on page 6.
	m = structured(t, call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": fake.BlockC}))
	if m["blocklist_id"].(float64) != fake.BlockC {
		t.Fatalf("%v", m)
	}
	// A non-grabbed event is found by the unfiltered scan: invalid_input, not not_found.
	wantCode(t, call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistImported}), CodeInvalidInput)
	// Five pages: the sixth blocklist item is beyond the scan.
	sonarr.ScanMaxPages = 5
	res := call(t, cs, "remove_blocklist", map[string]any{"blocklist_id": fake.BlockC})
	wantCode(t, res, CodeNotFound)
	if !strings.Contains(text(res), "most recent") {
		t.Fatalf("no scan limit in message: %s", text(res))
	}
	wantCode(t, call(t, cs, "mark_failed", map[string]any{"history_id": 99999}), CodeNotFound)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a lookup wrote")
	}
}
