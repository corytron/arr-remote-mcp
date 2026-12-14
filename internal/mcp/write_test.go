package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/corytron/sonarr-remote-mcp/internal/sonarr"
	"github.com/corytron/sonarr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func writeRig(t *testing.T, mod func(*Options)) (*rig, *syncBuf) {
	t.Helper()
	logs := &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := newRig(t, func(o *Options) {
		o.Writes, o.Delete = true, true
		o.CommandPoll, o.ResponseWait = 5*time.Millisecond, 2*time.Second
		o.Log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
		o.Background = ctx
		if mod != nil {
			mod(o)
		}
	})
	return r, logs
}

func (r *rig) sessionWith(t *testing.T, tok string) *sdk.ClientSession {
	t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: r.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func wantCode(t *testing.T, res *sdk.CallToolResult, code string) {
	t.Helper()
	if !res.IsError || !strings.Contains(text(res), `"code":"`+code+`"`) {
		t.Fatalf("want %s, got %s", code, text(res))
	}
}

func TestWriteToolsListGolden(t *testing.T) {
	r, _ := writeRig(t, nil)
	res, err := r.session(t).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "tools_list_writes", res.Tools)
	destructive := map[string]bool{}
	for _, tool := range res.Tools {
		if tool.Annotations.DestructiveHint != nil {
			destructive[tool.Name] = *tool.Annotations.DestructiveHint
		}
	}
	if !destructive["delete_series"] || !destructive["manual_import"] || destructive["add_series"] || destructive["run_command"] {
		t.Fatalf("destructive hints: %v", destructive)
	}
}

func TestDeleteRegisteredOnlyWhenOn(t *testing.T) {
	r, _ := writeRig(t, func(o *Options) { o.Delete = false })
	res, err := r.session(t).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name == "delete_series" {
			t.Fatal("delete_series registered with Delete off")
		}
	}
}

func TestWriteScopesEnforced(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.sessionWith(t, r.auth.tokenScope(t, "readonly", resource, time.Hour, "sonarr:read"))
	for tool, args := range map[string]map[string]any{
		"add_series":    {"tvdb_id": 900010},
		"run_command":   {"name": "RssSync"},
		"manual_import": {"download_id": fake.DLBlocked, "files": []any{map[string]any{"path": "/x"}}},
		"delete_series": {"series_id": 1},
	} {
		wantCode(t, call(t, cs, tool, args), CodeInsufficientScope)
	}
	cs = r.sessionWith(t, r.auth.tokenScope(t, "nodelete", resource, time.Hour, "sonarr:read sonarr:write"))
	wantCode(t, call(t, cs, "delete_series", map[string]any{"series_id": 1, "confirm": true}), CodeInsufficientScope)
	if r.fake.HasSeries(1) != true || len(r.fake.Writes()) != 0 {
		t.Fatal("a refused call wrote")
	}
}

// ---- add_series ----

func TestAddSeriesPreviewThenConfirm(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"tvdb_id": 900010, "quality_profile": "hd-1080p", "monitor": "future", "search": false}
	prev := structured(t, call(t, cs, "add_series", args))
	golden(t, "add_series_preview", prev)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("preview wrote")
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "add_series", args))
	golden(t, "add_series_confirm", done)
	id := int(done["series_id"].(float64))
	if !r.fake.HasSeries(id) {
		t.Fatal("not added")
	}
	var body struct {
		QualityProfileID int    `json:"qualityProfileId"`
		RootFolderPath   string `json:"rootFolderPath"`
		Monitored        bool   `json:"monitored"`
		SeasonFolder     bool   `json:"seasonFolder"`
		AddOptions       struct {
			Monitor  string `json:"monitor"`
			Search   bool   `json:"searchForMissingEpisodes"`
			ScanUnmt bool   `json:"searchForCutoffUnmetEpisodes"`
		} `json:"addOptions"`
	}
	w := r.fake.Writes()
	if len(w) != 1 || json.Unmarshal(w[0].Body, &body) != nil {
		t.Fatalf("writes: %v", w)
	}
	if body.QualityProfileID != 1 || body.RootFolderPath != "/tv/" || !body.Monitored || !body.SeasonFolder || body.AddOptions.Monitor != "future" || body.AddOptions.Search {
		t.Fatalf("body: %+v", body)
	}
	if l := logs.String(); !strings.Contains(l, "add_series start") || !strings.Contains(l, "add_series finish") || !strings.Contains(l, "client_id=c") {
		t.Fatalf("logs: %s", l)
	}
	wantCode(t, call(t, cs, "add_series", args), CodeAlreadyAdded)
}

func TestAddSeriesErrors(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	wantCode(t, call(t, cs, "add_series", map[string]any{"tvdb_id": 900010}), CodeChooseProfile)
	wantCode(t, call(t, cs, "add_series", map[string]any{"tvdb_id": 900010, "quality_profile": "Nope"}), CodeChooseProfile)
	wantCode(t, call(t, cs, "add_series", map[string]any{"tvdb_id": 900010, "quality_profile": "2", "root_folder": "/elsewhere"}), CodeChooseRootFolder)
	wantCode(t, call(t, cs, "add_series", map[string]any{"tvdb_id": 123456, "quality_profile": "2"}), CodeUnknownSeries)
	wantCode(t, call(t, cs, "add_series", map[string]any{"tvdb_id": 900010, "quality_profile": "2", "monitor": "latestSeason"}), CodeInvalidInput)
	wantCode(t, call(t, cs, "add_series", map[string]any{"tvdb_id": 900010, "quality_profile": "2", "series_type": "cartoon"}), CodeInvalidInput)
	m := structured(t, call(t, cs, "add_series", map[string]any{"tvdb_id": 900001, "quality_profile": "2"}))
	if m["already_in_library"] != true || m["series_id"].(float64) != 1 {
		t.Fatalf("in library: %v", m)
	}
	wantCode(t, call(t, cs, "add_series", map[string]any{"tvdb_id": 900001, "quality_profile": "2", "confirm": true}), CodeAlreadyAdded)
	m = structured(t, call(t, cs, "add_series", map[string]any{"tvdb_id": 900011, "quality_profile": "Ultra-HD"}))
	if m["series_type"] != "anime" || m["folder"] != "/tv/Orbit Gardeners" {
		t.Fatalf("lookup defaults: %v", m)
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("errors wrote")
	}
}

// ---- run_command ----

func TestRunCommandCompletes(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	m := structured(t, call(t, cs, "run_command", map[string]any{"name": "SeasonSearch", "series_id": 1, "season_number": 2}))
	golden(t, "run_command_completed", m)
	var body map[string]any
	json.Unmarshal(r.fake.Writes()[0].Body, &body)
	if body["name"] != "SeasonSearch" || body["seriesId"].(float64) != 1 || body["seasonNumber"].(float64) != 2 {
		t.Fatalf("body: %v", body)
	}
	m = structured(t, call(t, cs, "run_command", map[string]any{"name": "DownloadedEpisodesScan", "path": "/fail"}))
	if m["state"] != "failed" || m["result"] != "unsuccessful" {
		t.Fatalf("failing scan: %v", m)
	}
	m = structured(t, call(t, cs, "run_command", map[string]any{"name": "RefreshSeries", "series_id": 2}))
	json.Unmarshal(r.fake.Writes()[2].Body, &body)
	if ids, _ := body["seriesIds"].([]any); len(ids) != 1 || m["state"] != "completed" {
		t.Fatalf("refresh body: %v, %v", body, m)
	}
}

func TestRunCommandInputs(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	for _, c := range []struct {
		args map[string]any
		code string
	}{
		{map[string]any{"name": "RenameFiles"}, CodeInvalidCommand},
		{map[string]any{"name": "ManualImport"}, CodeInvalidCommand},
		{map[string]any{"name": "ResetApiKey"}, CodeInvalidCommand},
		{map[string]any{"name": "SeriesSearch"}, CodeInvalidInput},
		{map[string]any{"name": "SeasonSearch", "series_id": 1}, CodeInvalidInput},
		{map[string]any{"name": "RssSync", "series_id": 1}, CodeInvalidInput},
		{map[string]any{"name": "EpisodeSearch"}, CodeInvalidInput},
		{map[string]any{"name": "EpisodeSearch", "episode_ids": []int{1}, "series_id": 1}, CodeInvalidInput},
		{map[string]any{"name": "CheckHealth", "path": "/x"}, CodeInvalidInput},
		{map[string]any{"name": "DownloadedEpisodesScan", "path": "relative"}, CodeInvalidInput},
		{map[string]any{"name": "SeriesSearch", "series_id": 99}, CodeUnknownSeries},
	} {
		wantCode(t, call(t, cs, "run_command", c.args), c.code)
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("refused commands were posted")
	}
}

func TestRunCommandRunningHoldsLock(t *testing.T) {
	r, logs := writeRig(t, func(o *Options) { o.ResponseWait = 30 * time.Millisecond })
	r.fake.Set(func(s *fake.Server) { s.CommandSteps = 1 << 30 })
	cs := r.session(t)
	m := structured(t, call(t, cs, "run_command", map[string]any{"name": "SeriesSearch", "series_id": 1}))
	if m["state"] != "running" || m["command_id"].(float64) == 0 {
		t.Fatalf("not running: %v", m)
	}
	wantCode(t, call(t, cs, "run_command", map[string]any{"name": "RefreshSeries", "series_id": 1}), CodeBusy)
	// Another series is not blocked.
	if m := structured(t, call(t, cs, "run_command", map[string]any{"name": "RssSync"})); m["state"] != "running" {
		t.Fatalf("rss: %v", m)
	}
	// Once Sonarr finishes, the lock goes and the finish is logged.
	r.fake.FinishCommands()
	deadline := time.Now().Add(2 * time.Second)
	for {
		res := call(t, cs, "run_command", map[string]any{"name": "RefreshSeries", "series_id": 1})
		if !res.IsError {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("lock never released: %s", text(res))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(logs.String(), "run_command finish") {
		t.Fatalf("logs: %s", logs)
	}
}

// ---- manual_import ----

func TestManualImportBlockedDownload(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	path := "/downloads/complete/The.Quiet.Harbor.S02E04.2160p.WEB-DL/qh.s02e04.mkv"
	args := map[string]any{"download_id": fake.DLBlocked, "files": []any{map[string]any{"path": path}}}
	prev := structured(t, call(t, cs, "manual_import", args))
	golden(t, "manual_import_preview_blocked", prev)
	for _, w := range r.fake.Writes() {
		if w.Path == "/api/v3/command" {
			t.Fatal("preview posted a command")
		}
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "manual_import", args))
	golden(t, "manual_import_confirm_blocked", done)
	if r.fake.InQueue(fake.DLBlocked) {
		t.Fatal("download still queued after import")
	}
	var body struct {
		Name       string `json:"name"`
		ImportMode string `json:"importMode"`
		Files      []struct {
			Path       string `json:"path"`
			SeriesID   int    `json:"seriesId"`
			EpisodeIDs []int  `json:"episodeIds"`
			DownloadID string `json:"downloadId"`
		} `json:"files"`
	}
	w := r.fake.Writes()
	json.Unmarshal(w[len(w)-1].Body, &body)
	if body.Name != "ManualImport" || body.ImportMode != "auto" || len(body.Files) != 1 || body.Files[0].SeriesID != 1 ||
		len(body.Files[0].EpisodeIDs) != 1 || body.Files[0].DownloadID != fake.DLBlocked {
		t.Fatalf("command body: %+v", body)
	}
	if !strings.Contains(logs.String(), "manual_import start") || !strings.Contains(logs.String(), "manual_import finish") {
		t.Fatalf("logs: %s", logs)
	}
}

func TestManualImportCorrectsUnknownSeries(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	dir := "/downloads/complete/QH.s2e5.mystery.release/"
	files := []any{
		map[string]any{"path": dir + "mystery.mkv", "series_id": 1, "season_number": 2, "episode_numbers": []int{5},
			"quality": "webdl-2160p", "languages": []string{"english", "French"}, "release_group": "FIXED"},
		map[string]any{"path": dir + "sample.mkv"},
	}
	args := map[string]any{"download_id": fake.DLPending, "files": files}
	prev := structured(t, call(t, cs, "manual_import", args))
	golden(t, "manual_import_preview_corrected", prev)
	f0 := prev["files"].([]any)[0].(map[string]any)
	if f0["importable"] != true || len(f0["changes"].([]any)) != 6 {
		t.Fatalf("corrected file: %v", f0)
	}
	args["confirm"], args["allow_rejected"] = true, true
	done := structured(t, call(t, cs, "manual_import", args))
	if done["imported_count"].(float64) != 1 || len(done["skipped"].([]any)) != 1 ||
		done["skipped"].([]any)[0].(map[string]any)["error"] != "incomplete" || done["command"].(map[string]any)["state"] != "completed" {
		t.Fatalf("confirm: %v", done)
	}
}

func TestManualImportRejectedNeedsAllow(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	// Episode 2 of season 2 already has a file: "Not an upgrade" (permanent).
	path := "/downloads/complete/The.Quiet.Harbor.S02E04.2160p.WEB-DL/qh.s02e04.mkv"
	args := map[string]any{"download_id": fake.DLBlocked, "confirm": true,
		"files": []any{map[string]any{"path": path, "episode_numbers": []int{2}}}}
	wantCode(t, call(t, cs, "manual_import", args), CodeNothingToImport)
	args["allow_rejected"] = true
	m := structured(t, call(t, cs, "manual_import", args))
	if m["imported_count"].(float64) != 1 {
		t.Fatalf("allow_rejected: %v", m)
	}
}

func TestManualImportInputErrors(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	blocked := "/downloads/complete/The.Quiet.Harbor.S02E04.2160p.WEB-DL/qh.s02e04.mkv"
	file := func(extra map[string]any) map[string]any {
		m := map[string]any{"download_id": fake.DLBlocked, "files": []any{extra}}
		if _, ok := extra["path"]; !ok {
			extra["path"] = blocked
		}
		return m
	}
	for _, c := range []struct {
		args map[string]any
		code string
	}{
		{map[string]any{"files": []any{map[string]any{"path": blocked}}}, CodeInvalidInput},
		{map[string]any{"download_id": fake.DLBlocked, "files": []any{}}, CodeInvalidInput},
		{map[string]any{"folder": "rel", "files": []any{map[string]any{"path": blocked}}}, CodeInvalidInput},
		{map[string]any{"download_id": fake.DLBlocked, "import_mode": "hardlink", "files": []any{map[string]any{"path": blocked}}}, CodeInvalidInput},
		{file(map[string]any{"path": "/etc/passwd"}), CodeUnknownFile},
		{file(map[string]any{"episode_numbers": []int{99}}), CodeUnknownEpisode},
		{file(map[string]any{"episode_ids": []int{1}}), CodeUnknownEpisode},
		{file(map[string]any{"episode_ids": []int{104}, "episode_numbers": []int{4}}), CodeInvalidInput},
		{file(map[string]any{"quality": "VHS"}), CodeUnknownQuality},
		{file(map[string]any{"languages": []string{"Klingon"}}), CodeUnknownLanguage},
		{file(map[string]any{"series_id": 99}), CodeUnknownSeries},
		{file(map[string]any{"release_type": "boxset"}), CodeInvalidInput},
		{map[string]any{"download_id": "no-such-download", "files": []any{map[string]any{"path": blocked}}}, CodeUnknownFile},
	} {
		wantCode(t, call(t, cs, "manual_import", c.args), c.code)
	}
	twice := map[string]any{"download_id": fake.DLBlocked, "files": []any{map[string]any{"path": blocked}, map[string]any{"path": blocked}}}
	wantCode(t, call(t, cs, "manual_import", twice), CodeInvalidInput)
}

// ---- delete_series ----

func TestDeleteSeriesAsksThenDeletes(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	args := map[string]any{"series_id": 2, "delete_files": true}
	prev := structured(t, call(t, cs, "delete_series", args))
	golden(t, "delete_series_preview", prev)
	if prev["warning"] != "files will be permanently deleted" || !strings.HasPrefix(prev["question"].(string), "Are you sure") {
		t.Fatalf("preview: %v", prev)
	}
	if len(r.fake.Writes()) != 0 || !r.fake.HasSeries(2) {
		t.Fatal("preview deleted")
	}
	args["confirm"] = true
	done := structured(t, call(t, cs, "delete_series", args))
	golden(t, "delete_series_confirm", done)
	if r.fake.HasSeries(2) {
		t.Fatal("not deleted")
	}
	w := r.fake.Writes()
	if len(w) != 1 || w[0].Method != "DELETE" || !strings.Contains(w[0].Query, "deleteFiles=true") || !strings.Contains(w[0].Query, "addImportListExclusion=false") {
		t.Fatalf("writes: %+v", w)
	}
	l := logs.String()
	if !strings.Contains(l, "delete_series start") || !strings.Contains(l, "level=WARN") || !strings.Contains(l, "delete_files=true") {
		t.Fatalf("logs: %s", l)
	}
	wantCode(t, call(t, cs, "delete_series", args), CodeUnknownSeries)
}

func TestDeleteSeriesKeepsFilesQuestion(t *testing.T) {
	r, _ := writeRig(t, nil)
	m := structured(t, call(t, r.session(t), "delete_series", map[string]any{"series_id": 1}))
	if !strings.Contains(m["question"].(string), "Its files stay on disk.") || m["warning"] != nil {
		t.Fatalf("question: %v", m)
	}
}

func TestPlanMatchesSanitizedPath(t *testing.T) {
	// get_import_candidates shows a sanitized path; manual_import accepts it,
	// unless two files sanitize to the same text.
	w := &writes{log: slog.New(slog.DiscardHandler)}
	raw := "/dl/a  b<i>.mkv"
	shown := Sanitize(raw)
	if shown == raw {
		t.Fatal("sanitizer leaves the test path alone")
	}
	p, err := w.plan(context.Background(), []sonarr.ImportCandidate{{Path: raw}}, []ImportFileIn{{Path: shown}})
	if err != nil || len(p.items) != 1 || p.items[0].Path != raw {
		t.Fatalf("sanitized path: %v %+v", err, p)
	}
	_, err = w.plan(context.Background(), []sonarr.ImportCandidate{{Path: raw}, {Path: "/dl/a b<u>.mkv"}}, []ImportFileIn{{Path: shown}})
	if te, ok := err.(*toolError); !ok || te.Code != CodeUnknownFile {
		t.Fatalf("ambiguous path: %v", err)
	}
}
