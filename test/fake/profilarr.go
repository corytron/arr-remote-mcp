package fake

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"time"
)

// ProfilarrKey is the API key the fake Profilarr accepts, built from parts so
// secret scanners stay quiet.
const ProfilarrKey = "fake" + "-profilarr-" + "key-0123456789"

// ProfilarrLeakMarker sits in every value the client must never return: a
// credential in a repository URL, the git user fields, an app's address.
const ProfilarrLeakMarker = "LEAK-PROFILARR-MARKER"

// ProfilarrScheduledJob is the id of a seeded scheduled job: queued, with
// the result of its previous run.
const ProfilarrScheduledJob = 1

// ProfilarrAppJob is the id of a seeded job of another type, an app sync
// whose error quotes a linked app's address.
const ProfilarrAppJob = 2

// profilarrSeededJobs are finished jobs of other types, by id: type and
// source. The ids between them and the first pull (41) are unknown, as where
// a real Profilarr has dropped jobs.
var profilarrSeededJobs = map[int][2]string{3: {"arr.drift", "manual"}, 4: {"arr.sync.qualityProfiles", "system"}}

// Profilarr is a fake Profilarr 2.x public API (/api/v1) for tests
// (multi-app.md §5.2, research profilarr-api.md §2a, §6, §8, §9). It has two
// linked databases (one pulls by itself, one by hand and has an access token),
// two linked apps (a Sonarr and a Radarr, made-up names) and a job store:
// POST /databases/{id}/sync answers 202 with a new job id, and GET /jobs/{id}
// shows the job queued, then running, then finished on later reads (see
// QueuedReads, RunningReads and FailJobs). Any other write route is absent,
// so a call to it is answered 404 and recorded in Posted. Every field is
// guarded by mu.
type Profilarr struct {
	*httptest.Server
	mu sync.Mutex

	Version string
	// Down makes every request fail with 503; Garbage makes JSON answers
	// unreadable; Slow delays every answer.
	Down, Garbage bool
	Slow          time.Duration
	// QueuedReads and RunningReads are how many reads of a job (GET /jobs/{id})
	// show it queued and then running before it is finished. FailJobs makes
	// the jobs started from now on end failed.
	QueuedReads, RunningReads int
	FailJobs                  bool

	databases []*pfDatabase
	apps      []pfApp
	jobs      map[int]*pfJob
	nextJob   int
	backups   []pfBackup

	// Requests records "METHOD /path" of every authorized request; Queries
	// the same with the raw query. Posted records every authorized request
	// that is not a GET.
	Requests []string
	Queries  []string
	Posted   []Posted
}

type pfDatabase struct {
	ID            int    `json:"id"`
	UUID          string `json:"uuid"`
	Name          string `json:"name"`
	RepositoryURL string `json:"repository_url"`
	SyncStrategy  int    `json:"sync_strategy"`
	AutoPull      int    `json:"auto_pull"`
	Enabled       int    `json:"enabled"`
	LastSyncedAt  string `json:"last_synced_at"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
	IsPrivate     int    `json:"is_private"`
	LocalOps      int    `json:"local_ops_enabled"`
	GitUserName   string `json:"git_user_name"`
	GitUserEmail  string `json:"git_user_email"`
	Conflict      string `json:"conflict_strategy"`
	HasPat        bool   `json:"hasPat"`
	Counts        [4]int `json:"-"` // custom formats, quality profiles, regexes, delay profiles
}

type pfApp struct {
	ID      int
	Name    string
	Type    string
	Enabled bool
	QPCount int
	Last    string
	Status  string
}

type pfBackup struct {
	Filename, Created string
	Size              int
}

type pfJob struct {
	ID       int
	Database int
	Fail     bool
	Reads    int
	Created  string
}

// NewProfilarr starts a fake Profilarr with the seeded data. Close it when
// done.
func NewProfilarr() *Profilarr {
	s := &Profilarr{Version: "2.3.1", QueuedReads: 1, RunningReads: 1, jobs: map[int]*pfJob{}, nextJob: 41}
	s.databases = []*pfDatabase{
		{ID: 1, UUID: "00000000-0000-4000-8000-000000000001", Name: "Fake Database One",
			RepositoryURL: "https://example.net/fake/database-one.git", SyncStrategy: 60, AutoPull: 1, Enabled: 1,
			LastSyncedAt: "2026-12-17T09:30:00.000Z", CreatedAt: "2026-11-01T10:00:00.000Z", UpdatedAt: "2026-12-17T09:30:00.000Z",
			Conflict: "override", Counts: [4]int{12, 3, 8, 1}},
		{ID: 2, UUID: "00000000-0000-4000-8000-000000000002", Name: "Fake Database Two",
			RepositoryURL: "https://" + ProfilarrLeakMarker + "@example.net/fake/database-two.git?x=" + ProfilarrLeakMarker, SyncStrategy: 0, AutoPull: 0, Enabled: 1,
			LastSyncedAt: "2026-12-12T18:45:00.000Z", CreatedAt: "2026-11-02T10:00:00.000Z", UpdatedAt: "2026-12-12T18:45:00.000Z",
			IsPrivate: 1, GitUserName: ProfilarrLeakMarker, GitUserEmail: ProfilarrLeakMarker + "@example.net",
			Conflict: "ask", HasPat: true, Counts: [4]int{5, 2, 4, 0}},
	}
	s.apps = []pfApp{
		{ID: 1, Name: "Fake Sonarr App", Type: "sonarr", Enabled: true, QPCount: 4, Last: "2026-12-17T10:00:00.000Z", Status: "idle"},
		{ID: 2, Name: "Fake Radarr App", Type: "radarr", Enabled: true, QPCount: 5, Last: "2026-12-17T10:05:00.000Z", Status: "idle"},
	}
	s.backups = []pfBackup{
		{"backup-2026-12-15.tar.gz", "2026-12-15T03:00:00.000Z", 2048},
		{"backup-2026-12-17.tar.gz", "2026-12-17T03:00:00.000Z", 2100},
		{"backup-2026-12-16.tar.gz", "2026-12-16T03:00:00.000Z", 2090},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/status", s.status)
	mux.HandleFunc("GET /api/v1/databases", s.listDatabases)
	mux.HandleFunc("GET /api/v1/databases/{id}", s.getDatabase)
	mux.HandleFunc("POST /api/v1/databases/{id}/sync", s.syncDatabase)
	mux.HandleFunc("GET /api/v1/jobs/{id}", s.getJob)
	mux.HandleFunc("GET /api/v1/backups", s.listBackups)
	s.Server = httptest.NewServer(s.wrap(mux))
	return s
}

func (s *Profilarr) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		down, slow := s.Down, s.Slow
		s.mu.Unlock()
		if slow > 0 {
			select {
			case <-time.After(slow):
			case <-r.Context().Done():
				return
			}
		}
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("X-Api-Key") != ProfilarrKey {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
			return
		}
		var body []byte
		if r.Method != http.MethodGet {
			body, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20))
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		s.mu.Lock()
		s.Requests = append(s.Requests, r.Method+" "+r.URL.Path)
		s.Queries = append(s.Queries, r.Method+" "+r.URL.RequestURI())
		if r.Method != http.MethodGet {
			s.Posted = append(s.Posted, Posted{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})
		}
		s.mu.Unlock()
		h.ServeHTTP(w, r)
	})
}

// Set runs f with the lock held, to change the fake's state.
func (s *Profilarr) Set(f func(s *Profilarr)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// SetDown switches the outage mode.
func (s *Profilarr) SetDown(down bool) { s.Set(func(s *Profilarr) { s.Down = down }) }

// SetJobReads sets how many reads of a job show it queued and then running.
func (s *Profilarr) SetJobReads(queued, running int) {
	s.Set(func(s *Profilarr) { s.QueuedReads, s.RunningReads = queued, running })
}

// SetFailJobs makes the jobs started from now on end failed.
func (s *Profilarr) SetFailJobs(fail bool) { s.Set(func(s *Profilarr) { s.FailJobs = fail }) }

// SetDatabaseEnabled enables or disables a database; a disabled one answers a
// sync with 400.
func (s *Profilarr) SetDatabaseEnabled(id int, enabled bool) {
	s.Set(func(s *Profilarr) {
		if d := s.findDatabase(id); d != nil {
			d.Enabled = b2i(enabled)
		}
	})
}

// SetAppStatus sets the sync status the fake shows for every section of a
// linked app (for example "failed").
func (s *Profilarr) SetAppStatus(id int, status string) {
	s.Set(func(s *Profilarr) {
		for i := range s.apps {
			if s.apps[i].ID == id {
				s.apps[i].Status = status
			}
		}
	})
}

// Writes returns the requests that were not GETs.
func (s *Profilarr) Writes() []Posted {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Posted)
}

// Seen returns the recorded "METHOD /path" lines.
func (s *Profilarr) Seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Requests)
}

// QueriesSeen returns the recorded "METHOD /path?query" lines.
func (s *Profilarr) QueriesSeen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Queries)
}

// Count returns how many authorized requests had the "METHOD /path" line.
func (s *Profilarr) Count(line string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.Requests {
		if r == line {
			n++
		}
	}
	return n
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Profilarr) writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	if s.Garbage {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"garbage`))
		return
	}
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Profilarr) errorJSON(w http.ResponseWriter, code int, msg string) {
	s.writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Profilarr) findDatabase(id int) *pfDatabase {
	for _, d := range s.databases {
		if d.ID == id {
			return d
		}
	}
	return nil
}

// ---- reads ----

func (s *Profilarr) status(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dbs := []map[string]any{}
	for _, d := range s.databases {
		strategy := "manual"
		if d.SyncStrategy != 0 {
			strategy = "auto"
		}
		dbs = append(dbs, map[string]any{"id": d.ID, "name": d.Name, "enabled": d.Enabled == 1, "lastSyncedAt": d.LastSyncedAt,
			"syncStrategy": strategy, "counts": map[string]int{"customFormats": d.Counts[0], "qualityProfiles": d.Counts[1],
				"regularExpressions": d.Counts[2], "delayProfiles": d.Counts[3]}})
	}
	apps := []map[string]any{}
	for _, a := range s.apps {
		apps = append(apps, map[string]any{"id": a.ID, "name": a.Name, "type": a.Type, "enabled": a.Enabled,
			// The real route does not carry an address; the marker proves the client would not pass one on.
			"url": "http://" + ProfilarrLeakMarker + ".example.net:7878",
			"sync": map[string]any{
				"qualityProfiles": map[string]any{"count": a.QPCount, "status": a.Status, "lastSyncedAt": a.Last},
				"delayProfiles":   map[string]any{"configured": true, "status": a.Status, "lastSyncedAt": a.Last},
				"mediaManagement": map[string]any{"configured": false, "status": "idle", "lastSyncedAt": nil},
			}, "drift": nil})
	}
	last := ""
	for _, b := range s.backups {
		last = max(last, b.Created)
	}
	s.writeJSON(w, 200, map[string]any{"version": s.Version, "uptime": 86400, "timezone": "UTC",
		"databases": dbs, "arrs": apps,
		"jobs":          map[string]any{"active": 0, "queued": 1, "nextRunAt": "2026-12-18T04:00:00.000Z"},
		"backups":       map[string]any{"enabled": true, "lastBackupAt": last},
		"announcements": map[string]any{"unread": 2}})
}

func (s *Profilarr) listDatabases(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeJSON(w, 200, s.databases)
}

func (s *Profilarr) getDatabase(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	d := s.findDatabase(id)
	if d == nil {
		s.errorJSON(w, 404, "Database not found")
		return
	}
	s.writeJSON(w, 200, d)
}

func (s *Profilarr) listBackups(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, b := range s.backups {
		out = append(out, map[string]any{"filename": b.Filename, "created": b.Created, "size": b.Size, "sizeFormatted": "2 KB"})
	}
	s.writeJSON(w, 200, out)
}

// ---- sync and jobs ----

func (s *Profilarr) syncDatabase(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	d := s.findDatabase(id)
	if d == nil {
		s.errorJSON(w, 404, "Database not found")
		return
	}
	if d.Enabled == 0 {
		s.errorJSON(w, 400, "Database is disabled")
		return
	}
	j := &pfJob{ID: s.nextJob, Database: id, Fail: s.FailJobs, Created: "2026-12-18T12:00:00.000Z"}
	s.nextJob++
	s.jobs[j.ID] = j
	s.writeJSON(w, 202, map[string]int{"jobId": j.ID})
}

func (s *Profilarr) getJob(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	if id == ProfilarrScheduledJob {
		// As seen on a real Profilarr 2.3: a scheduled job stays queued
		// between runs and keeps the result of its last run.
		s.writeJSON(w, 200, map[string]any{"id": id, "jobType": "pcd.sync", "source": "schedule", "status": "queued",
			"createdAt": "2026-11-02T10:00:00.000Z", "startedAt": nil, "finishedAt": nil,
			"result": map[string]any{"status": "skipped", "output": "Nothing to pull", "error": nil, "durationMs": 383}})
		return
	}
	if id == ProfilarrAppJob {
		s.writeJSON(w, 200, map[string]any{"id": id, "jobType": "arr.sync", "source": "schedule", "status": "failed",
			"createdAt": "2026-11-02T10:00:00.000Z", "startedAt": "2026-11-02T10:00:01.000Z", "finishedAt": "2026-11-02T10:00:02.000Z",
			"result": map[string]any{"status": "failure", "output": nil, "error": "connect ECONNREFUSED http://" + ProfilarrLeakMarker + ".invalid:8989", "durationMs": 12}})
		return
	}
	if seeded, ok := profilarrSeededJobs[id]; ok {
		s.writeJSON(w, 200, map[string]any{"id": id, "jobType": seeded[0], "source": seeded[1], "status": "success",
			"createdAt": "2026-11-03T10:00:00.000Z", "startedAt": "2026-11-03T10:00:01.000Z", "finishedAt": "2026-11-03T10:00:02.000Z",
			"result": map[string]any{"status": "success", "output": "Checked " + ProfilarrLeakMarker, "error": nil, "durationMs": 171}})
		return
	}
	j := s.jobs[id]
	if j == nil {
		s.errorJSON(w, 404, "Job not found")
		return
	}
	j.Reads++
	out := map[string]any{"id": j.ID, "jobType": "pcd.sync", "source": "manual", "createdAt": j.Created,
		"startedAt": nil, "finishedAt": nil, "result": nil}
	switch {
	case j.Reads <= s.QueuedReads:
		out["status"] = "queued"
	case j.Reads <= s.QueuedReads+s.RunningReads:
		out["status"] = "running"
		out["startedAt"] = "2026-12-18T12:00:01.000Z"
	case j.Fail:
		out["status"] = "failed"
		out["startedAt"] = "2026-12-18T12:00:01.000Z"
		out["finishedAt"] = "2026-12-18T12:00:02.000Z"
		out["result"] = map[string]any{"status": "failure", "output": nil, "error": "fetch failed: unable to access 'https://" + ProfilarrLeakMarker + "@example.net/fake/database-one.git/': repository unreachable", "durationMs": 12}
	default:
		out["status"] = "success"
		out["startedAt"] = "2026-12-18T12:00:01.000Z"
		out["finishedAt"] = "2026-12-18T12:00:02.000Z"
		out["result"] = map[string]any{"status": "success", "output": "Pulled 3 changes", "error": nil, "durationMs": 257}
	}
	s.writeJSON(w, 200, out)
}
