package profilarr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/arr"
	"github.com/corytron/arr-remote-mcp/test/fake"
)

func setRetryWait(t *testing.T) {
	t.Helper()
	old := arr.RetryWait
	arr.RetryWait = time.Millisecond
	t.Cleanup(func() { arr.RetryWait = old })
}

func TestStatus(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	st, err := c.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Version != "2.3.1" || st.UptimeSeconds != 86400 || st.UnreadAnnouncements != 2 || st.Jobs.Queued != 1 || st.Jobs.NextRunAt == "" {
		t.Fatalf("status %+v", st)
	}
	if !st.Backups.Enabled || st.Backups.LastBackupAt != "2026-12-17T03:00:00.000Z" {
		t.Fatalf("backups %+v", st.Backups)
	}
	if len(st.Databases) != 2 || st.Databases[0].SyncStrategy != "auto" || st.Databases[1].SyncStrategy != "manual" {
		t.Fatalf("databases %+v", st.Databases)
	}
	if c := st.Databases[0].Counts; c == nil || c.CustomFormats != 12 || c.QualityProfiles != 3 || c.RegularExpressions != 8 || c.DelayProfiles != 1 {
		t.Fatalf("counts %+v", st.Databases[0].Counts)
	}
	if len(st.Apps) != 2 {
		t.Fatalf("apps %+v", st.Apps)
	}
	a := st.Apps[0]
	if a.Name != "Fake Sonarr App" || a.Type != "sonarr" || !a.Enabled || a.State != "idle" || a.LastSync != "2026-12-17T10:00:00.000Z" || len(a.Sync) != 3 {
		t.Fatalf("app %+v", a)
	}
	if a.Sync[0].Section != "quality_profiles" || a.Sync[0].Count != 4 || !a.Sync[0].Configured || a.Sync[2].Configured || a.Sync[2].LastSyncedAt != "" {
		t.Fatalf("sections %+v", a.Sync)
	}
	if st.Apps[1].Type != "radarr" {
		t.Fatalf("second app %+v", st.Apps[1])
	}
	noLeak(t, "status", st)
}

func TestAppStateFailed(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	f.SetAppStatus(2, "failed")
	st, err := c.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Apps[0].State != "idle" || st.Apps[1].State != "failed" {
		t.Fatalf("states %q %q", st.Apps[0].State, st.Apps[1].State)
	}
	f.SetAppStatus(1, "syncing")
	st, _ = c.Status(context.Background())
	if st.Apps[0].State != "syncing" {
		t.Fatalf("state %q", st.Apps[0].State)
	}
}

func TestDatabases(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	dbs, err := c.Databases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(dbs) != 2 {
		t.Fatalf("databases %+v", dbs)
	}
	d1, d2 := dbs[0], dbs[1]
	if d1.ID != 1 || d1.Name != "Fake Database One" || !d1.Enabled || d1.SyncStrategy != "auto" || d1.SyncEveryMinutes != 60 || !d1.AutoPull {
		t.Fatalf("database one %+v", d1)
	}
	if d1.IsPrivate || d1.LocalOps || d1.ConflictStrategy != "override" || d1.LastPull == "" || d1.Counts != nil {
		t.Fatalf("database one %+v", d1)
	}
	if d1.HasToken {
		t.Fatal("database one has no access token")
	}
	if d1.Repository != "https://example.net/fake/database-one.git" {
		t.Fatalf("repository %q", d1.Repository)
	}
	if d2.SyncStrategy != "manual" || d2.SyncEveryMinutes != 0 || d2.AutoPull || !d2.HasToken || !d2.IsPrivate || d2.ConflictStrategy != "ask" {
		t.Fatalf("database two %+v", d2)
	}
	// The credential and query of the repository URL, and the git user, are gone.
	if d2.Repository != "https://example.net/fake/database-two.git" {
		t.Fatalf("repository %q", d2.Repository)
	}
	noLeak(t, "databases", dbs)
}

func TestOverviewMergesCountsAndFields(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	st, err := c.Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	d := st.Databases[1]
	if d.Name != "Fake Database Two" || !d.HasToken || d.SyncStrategy != "manual" || d.Counts == nil || d.Counts.CustomFormats != 5 || d.Counts.DelayProfiles != 0 {
		t.Fatalf("merged %+v", d)
	}
	if d := st.Databases[0]; !d.AutoPull || d.Counts == nil || d.Counts.QualityProfiles != 3 {
		t.Fatalf("merged %+v", d)
	}
	noLeak(t, "overview", st)
	if got := f.Seen(); !reflect.DeepEqual(got, []string{"GET /api/v1/status", "GET /api/v1/databases"}) {
		t.Fatalf("seen %v", got)
	}
}

func TestBackupsSummary(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	b, err := c.Backups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b.Count != 3 || b.Newest != "2026-12-17T03:00:00.000Z" {
		t.Fatalf("backups %+v", b)
	}
	if j, _ := json.Marshal(b); strings.Contains(string(j), "tar.gz") {
		t.Fatalf("file name returned: %s", j)
	}
}

func TestStrategyAndBoolDecoding(t *testing.T) {
	var r struct {
		A strategy `json:"a"`
		B strategy `json:"b"`
		C strategy `json:"c"`
		D strategy `json:"d"`
		E strategy `json:"e"`
		X flexBool `json:"x"`
		Y flexBool `json:"y"`
		Z flexBool `json:"z"`
		W flexBool `json:"w"`
	}
	if err := json.Unmarshal([]byte(`{"a":0,"b":15,"c":"manual","d":"Auto","e":"30","x":1,"y":0,"z":true,"w":null}`), &r); err != nil {
		t.Fatal(err)
	}
	want := []strategy{{"manual", 0}, {"auto", 15}, {"manual", 0}, {"auto", 0}, {"auto", 30}}
	if got := []strategy{r.A, r.B, r.C, r.D, r.E}; !reflect.DeepEqual(got, want) {
		t.Fatalf("strategies %+v", got)
	}
	if !r.X || r.Y || !r.Z || r.W {
		t.Fatalf("bools %v %v %v %v", r.X, r.Y, r.Z, r.W)
	}
}

func TestCleanRepoURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.net/a/b.git":               "https://example.net/a/b.git",
		"https://user:pw@example.net/a/b.git?t=1#f": "https://example.net/a/b.git",
		"git@example.net:a/b.git":                   "example.net:a/b.git",
		"":                                          "",
		"https://":                                  "",
	} {
		if got := cleanRepoURL(in); got != want {
			t.Errorf("cleanRepoURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJobLifecycle(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	ctx := context.Background()
	f.SetJobReads(2, 1)
	started, err := c.SyncDatabase(ctx, 1)
	if err != nil || started.JobID != 41 {
		t.Fatalf("sync %+v %v", started, err)
	}
	var states []string
	var last Job
	for range 5 {
		j, err := c.Job(ctx, started.JobID)
		if err != nil {
			t.Fatal(err)
		}
		states, last = append(states, j.State), j
	}
	if want := []string{"queued", "queued", "running", "success", "success"}; !reflect.DeepEqual(states, want) {
		t.Fatalf("states %v", states)
	}
	if !last.Done || last.Type != "pcd.sync" || last.Source != "manual" || last.Result != "success" || last.ResultOutput != "Pulled 3 changes" ||
		last.Error != "" || last.StartedAt == "" || last.FinishedAt == "" || last.DurationMs != 257 {
		t.Fatalf("job %+v", last)
	}
}

func TestJobQueuedHasNoTimesAndRunningIsNotDone(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	ctx := context.Background()
	s, _ := c.SyncDatabase(ctx, 2)
	j, err := c.Job(ctx, s.JobID)
	if err != nil || j.State != "queued" || j.Done || j.StartedAt != "" || j.FinishedAt != "" || j.Result != "" {
		t.Fatalf("queued %+v %v", j, err)
	}
	if j, _ = c.Job(ctx, s.JobID); j.State != "running" || j.Done || j.StartedAt == "" || j.FinishedAt != "" {
		t.Fatalf("running %+v", j)
	}
}

func TestFailedJob(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	ctx := context.Background()
	f.SetJobReads(0, 0)
	f.SetFailJobs(true)
	s, err := c.SyncDatabase(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	j, err := c.Job(ctx, s.JobID)
	if err != nil || j.State != "failed" || !j.Done || j.Result != "failure" || !strings.HasSuffix(j.Error, "repository unreachable") || j.ResultOutput != "" {
		t.Fatalf("failed job %+v %v", j, err)
	}
}

func TestJobNotFoundAndBadIDs(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	ctx := context.Background()
	if _, err := c.Job(ctx, 999); KindOf(err) != KindNotFound {
		t.Fatalf("unknown job: %v", err)
	}
	if _, err := c.Job(ctx, 0); err == nil {
		t.Fatal("job 0 accepted")
	}
	if _, err := c.SyncDatabase(ctx, -1); err == nil {
		t.Fatal("database -1 accepted")
	}
	if _, err := c.SyncDatabase(ctx, 99); KindOf(err) != KindNotFound {
		t.Fatalf("unknown database: %v", err)
	}
	f.SetDatabaseEnabled(2, false)
	_, err := c.SyncDatabase(ctx, 2)
	if KindOf(err) != KindRejected {
		t.Fatalf("disabled database: %v", err)
	}
}

func TestSyncDatabaseSendsOneBodylessPOST(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	if _, err := c.SyncDatabase(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	w := f.Writes()
	if len(w) != 1 || w[0].Method != "POST" || w[0].Path != "/api/v1/databases/2/sync" || w[0].Query != "" || len(w[0].Body) != 0 {
		t.Fatalf("writes %+v", w)
	}
}

func TestSyncInvalidatesCache(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c, err := New(Config{URL: f.URL, APIKey: fake.ProfilarrKey})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c.Databases(ctx)
	c.Databases(ctx)
	if n := f.Count("GET /api/v1/databases"); n != 1 {
		t.Fatalf("cached reads sent %d", n)
	}
	if _, err := c.SyncDatabase(ctx, 1); err != nil {
		t.Fatal(err)
	}
	c.Databases(ctx)
	if n := f.Count("GET /api/v1/databases"); n != 2 {
		t.Fatalf("after the sync: %d reads", n)
	}
}

func TestOnlyOneRouteIsEverWritten(t *testing.T) {
	// Every method of the client, run against the fake: the only request
	// that is not a GET is the sync.
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	ctx := context.Background()
	c.CheckLink(ctx)
	c.Status(ctx)
	c.Databases(ctx)
	c.Overview(ctx)
	c.Backups(ctx)
	s, _ := c.SyncDatabase(ctx, 1)
	c.Job(ctx, s.JobID)
	for _, q := range f.QueriesSeen() {
		if !strings.HasPrefix(q, "GET /api/v1/") && q != "POST /api/v1/databases/1/sync" {
			t.Errorf("unexpected request %q", q)
		}
	}
	if w := f.Writes(); len(w) != 1 || w[0].Path != "/api/v1/databases/1/sync" {
		t.Fatalf("writes %+v", w)
	}
}

// Profilarr has no job list: Jobs walks the ids, over a run of unknown ones,
// and stops once JobScanGap in a row are unknown.
func TestJobsWalksTheIDs(t *testing.T) {
	f := fake.NewProfilarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProfilarrKey)
	ctx := context.Background()
	if _, err := c.SyncDatabase(ctx, 1); err != nil { // job 41, past 36 unknown ids
		t.Fatal(err)
	}
	scan, err := c.Jobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int
	for _, j := range scan.Jobs {
		ids = append(ids, j.ID)
	}
	if !reflect.DeepEqual(ids, []int{1, 2, 3, 4, 41}) || !scan.Complete || scan.Scanned < 41+JobScanGap || scan.Scanned > 41+JobScanGap+jobScanBatch {
		t.Fatalf("ids %v, complete %v, scanned %d", ids, scan.Complete, scan.Scanned)
	}
	if j := scan.Jobs[0]; j.Type != "pcd.sync" || j.State != "queued" || j.Done || j.Result != "skipped" {
		t.Fatalf("the scheduled job: %+v", j)
	}
	if j := scan.Jobs[1]; j.State != "failed" || !j.Done {
		t.Fatalf("the failed job: %+v", j)
	}
	// Anything but an unknown id ends the walk with that error.
	f.SetDown(true)
	if _, err := c.Jobs(ctx); err == nil || KindOf(err) == KindNotFound {
		t.Fatalf("down: %v", err)
	}
	bad := newClient(t, f.URL, "wrong")
	f.SetDown(false)
	if _, err := bad.Jobs(ctx); KindOf(err) != KindUnauthorized {
		t.Fatalf("wrong key: %v", err)
	}
}

// A Profilarr with more jobs than one walk reads: the walk stops at
// JobScanMax and says it is not complete.
func TestJobsStopsAtTheBound(t *testing.T) {
	var asked atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":` + id + `,"jobType":"arr.drift","status":"success","source":"manual","createdAt":"2026-11-03T10:00:00Z","startedAt":null,"finishedAt":null,"result":null}`))
	}))
	defer s.Close()
	scan, err := newClient(t, s.URL, "k").Jobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.Jobs) != JobScanMax || scan.Complete || scan.Scanned != JobScanMax || asked.Load() != JobScanMax {
		t.Fatalf("%d jobs, complete %v, scanned %d, %d requests", len(scan.Jobs), scan.Complete, scan.Scanned, asked.Load())
	}
	if scan.Jobs[0].ID != 1 || scan.Jobs[JobScanMax-1].ID != JobScanMax {
		t.Fatalf("order: first %d, last %d", scan.Jobs[0].ID, scan.Jobs[JobScanMax-1].ID)
	}
}
