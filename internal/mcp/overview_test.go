package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	"github.com/corytron/arr-remote-mcp/test/fake"
)

// proxied is a reads over a fake Sonarr behind a proxy, which can fail or
// delay chosen requests (the fake's own handlers stay untouched).
type proxied struct {
	r    *reads
	fake *fake.Server
}

// newProxied serves the fake through hook: hook may answer a request itself
// (and return true) or let it through.
func newProxied(t *testing.T, hook func(w http.ResponseWriter, r *http.Request) bool) *proxied {
	t.Helper()
	f := fake.New()
	t.Cleanup(f.Close)
	u, _ := url.Parse(f.URL)
	rp := httputil.NewSingleHostReverseProxy(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hook != nil && hook(w, r) {
			return
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := sonarr.New(sonarr.Config{URL: srv.URL, APIKey: fake.Key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	fixed := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	return &proxied{r: &reads{c: c, log: slog.New(slog.DiscardHandler), now: func() time.Time { return fixed }}, fake: f}
}

// failPath makes every request whose path ends with suffix answer 500.
func failPath(suffix string) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, suffix) {
			http.Error(w, "boom", http.StatusInternalServerError)
			return true
		}
		return false
	}
}

// asMap round-trips a handler's output through JSON, as a client sees it.
func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestOverviewGolden(t *testing.T) {
	p := newProxied(t, nil)
	out, err := p.r.sonarrOverview(context.Background()), error(nil)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "get_overview", out)
	m := asMap(t, out)
	if _, ok := m["errors"]; ok {
		t.Fatalf("errors present with every part read: %v", m["errors"])
	}
	if len(out.Upcoming.Episodes) != 1 || out.Upcoming.Count != 1 || out.Upcoming.Days != 7 {
		t.Fatalf("upcoming: %+v", out.Upcoming)
	}
	if out.Queue.Total != 6 || out.Queue.Stuck != 3 || out.Stuck.Total != 3 || len(out.Stuck.Groups) != 3 {
		t.Fatalf("queue %+v stuck %+v", out.Queue, out.Stuck)
	}
}

func TestOverviewOverTheWire(t *testing.T) {
	cs := newRig(t, nil).session(t)
	res := call(t, cs, "get_overview", nil)
	m := structured(t, res)
	sec, _ := m["sonarr"].(map[string]any)
	if ng, ok := m["not_granted"].([]any); !ok || len(ng) != 0 || m["radarr"] != nil {
		t.Fatalf("not_granted %v, radarr %v", m["not_granted"], m["radarr"])
	}
	for _, k := range []string{"status", "health", "queue", "stuck", "upcoming", "wanted", "commands"} {
		if _, ok := sec[k]; !ok {
			t.Errorf("missing %s", k)
		}
	}
	var fromText map[string]any
	if err := json.Unmarshal([]byte(text(res)), &fromText); err != nil {
		t.Fatalf("text is not the JSON: %v", err)
	}
}

func TestOverviewOnePartFails(t *testing.T) {
	for part, suffix := range map[string]string{"queue": "/queue", "wanted_cutoff": "/wanted/cutoff", "health": "/health", "commands": "/command"} {
		t.Run(part, func(t *testing.T) {
			p := newProxied(t, failPath(suffix))
			out, err := p.r.sonarrOverview(context.Background()), error(nil)
			if err != nil {
				t.Fatalf("a failed part failed the call: %v", err)
			}
			if !out.Status.Reachable {
				t.Fatalf("sonarr: %+v", out.Status)
			}
			if len(out.Errors) != 1 || out.Errors[0].Part != part || out.Errors[0].Code != CodeSonarrError {
				t.Fatalf("errors: %+v", out.Errors)
			}
			switch part {
			case "queue":
				if out.Queue.Total != 0 || len(out.Stuck.Groups) != 0 || out.Upcoming.Count == 0 {
					t.Fatalf("queue part not empty or others lost: %+v", out)
				}
			case "health":
				if len(out.Health.Issues) != 0 || out.Queue.Total == 0 {
					t.Fatalf("health: %+v", out)
				}
			}
		})
	}
}

func TestOverviewSonarrDown(t *testing.T) {
	p := newProxied(t, nil)
	p.fake.SetDown(true)
	out, err := p.r.sonarrOverview(context.Background()), error(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := asMap(t, out)
	if out.Status.Reachable || out.Status.Error != "bad_response" {
		t.Fatalf("sonarr: %+v", out.Status)
	}
	if _, ok := m["errors"]; ok {
		t.Fatal("errors present when Sonarr is down")
	}
	if out.Queue.ByStatus == nil || out.Health.Issues == nil || out.Stuck.Groups == nil || out.Upcoming.Episodes == nil || out.Commands == nil {
		t.Fatalf("lists must be empty arrays: %s", mustJSON(m))
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestOverviewReadsAtTheSameTime(t *testing.T) {
	var inFlight, peak atomic.Int32
	p := newProxied(t, func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/system/status") {
			return false
		}
		n := inFlight.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
		inFlight.Add(-1)
		return false
	})
	start := time.Now()
	if out := p.r.sonarrOverview(context.Background()); out == nil {
		t.Fatal("no section")
	}
	if peak.Load() != 6 || time.Since(start) > 400*time.Millisecond {
		t.Fatalf("peak %d in flight, %v: parts were not read at the same time", peak.Load(), time.Since(start))
	}
}

func TestHealthPartialFailure(t *testing.T) {
	p := newProxied(t, failPath("/indexer"))
	_, out, err := p.r.getHealth(context.Background(), nil, AppIn{})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Sonarr.Reachable || len(out.Indexers) != 0 || len(out.DownloadClients) == 0 || len(out.Disks) == 0 || len(out.Issues) == 0 {
		t.Fatalf("partial: %s", mustJSON(out))
	}
	if len(out.Errors) != 1 || out.Errors[0] != (PartError{"indexers", CodeSonarrError}) {
		t.Fatalf("errors: %+v", out.Errors)
	}
	// Two parts, named in the order of the row.
	p = newProxied(t, func(w http.ResponseWriter, r *http.Request) bool {
		return (failPath("/diskspace")(w, r) || failPath("/health")(w, r))
	})
	_, out, _ = p.r.getHealth(context.Background(), nil, AppIn{})
	if len(out.Errors) != 2 || out.Errors[0].Part != "issues" || out.Errors[1].Part != "disks" {
		t.Fatalf("errors: %+v", out.Errors)
	}
	// No failure: errors is left out.
	p = newProxied(t, nil)
	_, out, _ = p.r.getHealth(context.Background(), nil, AppIn{})
	if _, ok := asMap(t, out)["errors"]; ok {
		t.Fatal("errors present with every part read")
	}
}

func TestSeriesAndEpisodesFailWhole(t *testing.T) {
	p := newProxied(t, failPath("/qualityprofile"))
	if _, _, err := p.r.getSeries(context.Background(), nil, SeriesIn{SeriesID: 1}); err == nil {
		t.Fatal("get_series answered without the profiles")
	}
	p = newProxied(t, failPath("/episodefile"))
	if _, _, err := p.r.getEpisodes(context.Background(), nil, EpisodesIn{SeriesID: 1}); err == nil {
		t.Fatal("get_episodes answered without the files")
	}
	p = newProxied(t, nil)
	_, _, err := p.r.getEpisodes(context.Background(), nil, EpisodesIn{SeriesID: 99})
	if te, ok := err.(*toolError); !ok || te.Code != CodeUnknownSeries {
		t.Fatalf("unknown series: %v", err)
	}
}

// ---- stuck groups ----

func stuckRec(id int, series int, title, dl, state string, season int, msgTitle string, msgs ...string) sonarr.QueueItem {
	sid, se := series, season
	q := sonarr.QueueItem{ID: id, DownloadID: dl, Title: title, SeriesID: &sid, SeasonNumber: &se, Status: "completed",
		TrackedDownloadState: state, TrackedDownloadStatus: "warning", Series: &sonarr.QueueSeries{ID: sid, Title: fmt.Sprintf("Series %d", series)}}
	if len(msgs) > 0 {
		q.StatusMessages = []sonarr.StatusMessage{{Title: msgTitle, Messages: msgs}}
	}
	return q
}

func TestStuckGroupOrderAndCap(t *testing.T) {
	var recs []sonarr.QueueItem
	n := 0
	add := func(series int, season int, state string, count int, msg ...string) {
		for i := 0; i < count; i++ {
			n++
			recs = append(recs, stuckRec(n, series, fmt.Sprintf("Rel.%d", n), fmt.Sprintf("dl-%03d", n), state, season+i%2, "file.mkv", msg...))
		}
	}
	add(2, 1, "importBlocked", 1, "Sample")          // 1: series 2
	add(1, 1, "importBlocked", 1, "Sample")          // 1: series 1 sorts first on the tie
	add(3, 1, "importPending", 2)                    // 2: reason is the state
	add(4, 5, "importBlocked", 55, "Unknown Series") // 55: capped at 20 ids
	recs = append(recs, sonarr.QueueItem{ID: 999, DownloadID: "fine", Title: "ok", Status: "downloading", TrackedDownloadState: "downloading", TrackedDownloadStatus: "ok"})
	items := queueItems(sonarr.QueuePage{Records: recs})
	groups, total := stuckGroups(items)
	if total != 59 || len(groups) != 4 {
		t.Fatalf("total %d, %d groups", total, len(groups))
	}
	want := []string{"Series 4/Unknown Series", "Series 3/importPending", "Series 1/Sample", "Series 2/Sample"}
	for i, g := range groups {
		if got := g.SeriesTitle + "/" + g.Reason; got != want[i] {
			t.Errorf("group %d = %s, want %s", i, got, want[i])
		}
	}
	big := groups[0]
	if big.Count != 55 || len(big.DownloadIDs) != MaxGroupDownloadIDs || !big.Truncated || len(big.SeasonNumbers) != 2 || big.SeasonNumbers[0] != 5 || big.SeasonNumbers[1] != 6 {
		t.Fatalf("big group: %+v", big)
	}
	if groups[1].Truncated || groups[1].Count != 2 {
		t.Fatalf("small group: %+v", groups[1])
	}
	if big.ExampleTitle != "Rel.5" {
		t.Fatalf("example: %q", big.ExampleTitle)
	}
}

func TestQueueTrimming(t *testing.T) {
	sid, se := 1, 1
	recs := []sonarr.QueueItem{
		{ID: 1, DownloadID: "a", Title: "Rel.A", SeriesID: &sid, SeasonNumber: &se, Status: "completed", TrackedDownloadState: "importBlocked",
			TrackedDownloadStatus: "warning", Size: 100, Sizeleft: 0, EstimatedCompletionTime: "2026-12-14T11:00:00Z",
			StatusMessages: []sonarr.StatusMessage{{Title: "Rel.A", Messages: []string{"No files"}}, {Title: "other.mkv", Messages: []string{"Sample"}}}},
		{ID: 2, DownloadID: "b", Title: "Rel.B", Status: "downloading", TrackedDownloadState: "downloading", TrackedDownloadStatus: "ok",
			Size: 100, Sizeleft: 40, EstimatedCompletionTime: "2026-12-14T11:00:00Z"},
	}
	items := queueItems(sonarr.QueuePage{Records: recs})
	a := asMap(t, items[0])
	if _, ok := a["left_bytes"]; ok {
		t.Error("left_bytes kept with nothing left")
	}
	if _, ok := a["eta"]; ok {
		t.Error("eta kept with nothing left")
	}
	if a["stuck"] != true || a["tracked_status"] != "warning" {
		t.Errorf("stuck item: %v", a)
	}
	msgs := a["messages"].([]any)
	if msgs[0] != "No files" || msgs[1] != "other.mkv: Sample" {
		t.Errorf("messages: %v", msgs)
	}
	b := asMap(t, items[1])
	for _, k := range []string{"stuck", "tracked_status"} {
		if _, ok := b[k]; ok {
			t.Errorf("%s kept: %v", k, b)
		}
	}
	if b["left_bytes"].(float64) != 40 || b["eta"] == nil {
		t.Errorf("downloading item: %v", b)
	}
	if items[0].reason != "No files" {
		t.Errorf("reason: %q", items[0].reason)
	}
}

func TestStuckImportsTool(t *testing.T) {
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "list_stuck_imports", nil))
	if _, ok := m["items"]; ok {
		t.Fatal("items without detail")
	}
	if m["total"].(float64) != 3 || m["count"].(float64) != 3 {
		t.Fatalf("%v", m)
	}
	d := structured(t, call(t, cs, "list_stuck_imports", map[string]any{"detail": true}))
	if len(d["items"].([]any)) != 3 {
		t.Fatalf("detail items: %v", d["items"])
	}
	golden(t, "list_stuck_imports_detail", d)
}

// ---- list_series ----

func TestListSeriesLimitAndDetail(t *testing.T) {
	cs := newRig(t, nil).session(t)
	m := structured(t, call(t, cs, "list_series", map[string]any{"limit": 2}))
	if m["count"].(float64) != 2 || m["total"].(float64) != 3 || m["truncated"] != true {
		t.Fatalf("limited: count %v total %v truncated %v", m["count"], m["total"], m["truncated"])
	}
	row := m["series"].([]any)[0].(map[string]any)
	for _, k := range []string{"tvdb_id", "path", "quality_profile", "series_type", "season_count", "episode_count", "previous_airing"} {
		if _, ok := row[k]; ok {
			t.Errorf("compact row has %s", k)
		}
	}
	m = structured(t, call(t, cs, "list_series", map[string]any{"limit": 3}))
	if m["truncated"] != false || m["count"].(float64) != 3 {
		t.Fatalf("exact fit: %v", m)
	}
	m = structured(t, call(t, cs, "list_series", map[string]any{"query": "harbour", "detail": true}))
	row = m["series"].([]any)[0].(map[string]any)
	for _, k := range []string{"tvdb_id", "path", "quality_profile", "series_type", "season_count", "episode_file_count", "episode_count", "total_episode_count"} {
		if _, ok := row[k]; !ok {
			t.Errorf("detail row lacks %s", k)
		}
	}
	if row["quality_profile"] == "" {
		t.Error("quality profile name empty")
	}
	if m["total"].(float64) != 1 || m["truncated"] != false {
		t.Fatalf("query total: %v", m)
	}
}

func TestListSeriesBadLimits(t *testing.T) {
	cs := newRig(t, nil).session(t)
	for _, l := range []int{-1, 501, 100000} {
		res := call(t, cs, "list_series", map[string]any{"limit": l})
		if !res.IsError || !strings.Contains(text(res), `"code":"invalid_input"`) {
			t.Errorf("limit %d: %v", l, text(res))
		}
	}
	if res := call(t, cs, "list_series", map[string]any{"limit": 500}); res.IsError {
		t.Errorf("limit 500: %v", text(res))
	}
}

// ---- get_import_candidates, several downloads ----

func TestCandidatesDownloadIDsValidation(t *testing.T) {
	cs := newRig(t, nil).session(t)
	ids := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = fmt.Sprintf("dl-%d", i)
		}
		return out
	}
	for name, args := range map[string]map[string]any{
		"none":             {"download_ids": []any{}},
		"21":               {"download_ids": ids(21)},
		"duplicates":       {"download_ids": []any{"a", "b", "a"}},
		"blank":            {"download_ids": []any{"a", " "}},
		"too long":         {"download_ids": []any{strings.Repeat("x", 201)}},
		"with download_id": {"download_ids": []any{"a"}, "download_id": "b"},
		"with folder":      {"download_ids": []any{"a"}, "folder": "/x"},
	} {
		res := call(t, cs, "get_import_candidates", args)
		if !res.IsError || !strings.Contains(text(res), `"code":"invalid_input"`) {
			t.Errorf("%s: %v", name, text(res))
		}
	}
	if res := call(t, cs, "get_import_candidates", map[string]any{"download_ids": ids(20)}); res.IsError {
		t.Errorf("20 ids: %v", text(res))
	}
}

func TestCandidatesBatch(t *testing.T) {
	cs := newRig(t, nil).session(t)
	res := call(t, cs, "get_import_candidates", map[string]any{"download_ids": []any{fake.DLBlocked, "DL_unknown0099"}})
	m := structured(t, res)
	golden(t, "get_import_candidates_batch", m)
	if m["count"].(float64) != 2 {
		t.Fatalf("count: %v", m["count"])
	}
	ds := m["downloads"].([]any)
	if ds[0].(map[string]any)["download_id"] != fake.DLBlocked || ds[1].(map[string]any)["download_id"] != "DL_unknown0099" {
		t.Fatalf("order: %v", ds)
	}
	// The single forms answer as before: files always present, no downloads.
	one := structured(t, call(t, cs, "get_import_candidates", map[string]any{"download_id": "DL_unknown0099"}))
	if f, ok := one["files"].([]any); !ok || len(f) != 0 || one["count"].(float64) != 0 || one["downloads"] != nil {
		t.Fatalf("single unknown: %v", one)
	}
}

func TestCandidatesBatchOneFails(t *testing.T) {
	p := newProxied(t, func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/manualimport") && r.URL.Query().Get("downloadId") == "DL_gone" {
			http.Error(w, "nope", http.StatusNotFound)
			return true
		}
		return false
	})
	_, out, err := p.r.getImportCandidates(context.Background(), nil, CandidatesIn{DownloadIDs: []string{fake.DLPending, "DL_gone", fake.DLBlocked}})
	if err != nil {
		t.Fatal(err)
	}
	m := asMap(t, out)
	golden(t, "get_import_candidates_batch_error", m)
	ds := m["downloads"].([]any)
	bad := ds[1].(map[string]any)
	e := bad["error"].(map[string]any)
	if e["code"] != CodeNotFound || bad["files"] != nil || bad["count"] != nil || ds[0].(map[string]any)["files"] == nil || ds[2].(map[string]any)["count"].(float64) != 1 {
		t.Fatalf("downloads: %v", ds)
	}
}

func TestCandidatesAtMostFourAtOnce(t *testing.T) {
	var inFlight, peak atomic.Int32
	p := newProxied(t, func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/manualimport") {
			return false
		}
		n := inFlight.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		inFlight.Add(-1)
		return false
	})
	ids := make([]string, 20)
	for i := range ids {
		ids[i] = fmt.Sprintf("dl-%02d", i)
	}
	_, out, err := p.r.getImportCandidates(context.Background(), nil, CandidatesIn{DownloadIDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	if out.Count != 20 || len(out.Downloads) != 20 {
		t.Fatalf("count %d", out.Count)
	}
	if got := peak.Load(); got != FanOutLimit {
		t.Fatalf("peak in flight %d, want %d", got, FanOutLimit)
	}
}
