package profilarr

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
)

// SyncTimeout is the whole budget of the sync request: Profilarr only
// enqueues the pull and answers 202 at once.
const SyncTimeout = RequestTimeout

// Status is GET /status. A Profilarr whose major version is not 2 is
// refused (IsUnsupportedVersion).
func (c *Client) Status(ctx context.Context) (Status, error) {
	var raw rawStatus
	if err := c.GetCached(ctx, CacheStatus, "/status", nil, &raw); err != nil {
		return Status{}, notProfilarr(err)
	}
	if err := checkVersion(raw.Version); err != nil {
		return Status{}, err
	}
	return raw.status(), nil
}

// Databases is GET /databases: the linked databases, without counts.
func (c *Client) Databases(ctx context.Context) ([]Database, error) {
	var raw []rawDatabase
	if err := c.GetCached(ctx, CacheStatus, "/databases", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Database, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.database())
	}
	return out, nil
}

// Overview is Status with every database filled in from GET /databases (the
// counts come from /status, the rest from /databases). Two reads, one for
// each route.
func (c *Client) Overview(ctx context.Context) (Status, error) {
	st, err := c.Status(ctx)
	if err != nil {
		return Status{}, err
	}
	dbs, err := c.Databases(ctx)
	if err != nil {
		return Status{}, err
	}
	merged := make([]Database, 0, len(dbs))
	for _, d := range dbs {
		for _, s := range st.Databases {
			if s.ID == d.ID {
				d.Counts = s.Counts
			}
		}
		merged = append(merged, d)
	}
	// A database only /status knows (it appeared between the two reads) stays.
	for _, s := range st.Databases {
		found := false
		for _, d := range dbs {
			found = found || d.ID == s.ID
		}
		if !found {
			merged = append(merged, s)
		}
	}
	st.Databases = merged
	return st, nil
}

// Backups is GET /backups reduced to a count and the newest date. File names
// are not decoded.
func (c *Client) Backups(ctx context.Context) (BackupSummary, error) {
	var raw []struct {
		Created string `json:"created"`
	}
	if err := c.GetCached(ctx, CacheBackups, "/backups", nil, &raw); err != nil {
		return BackupSummary{}, err
	}
	s := BackupSummary{Count: len(raw)}
	for _, b := range raw {
		s.Newest = max(s.Newest, b.Created)
	}
	return s, nil
}

// Job is GET /jobs/{id}. Never cached: a job changes state.
func (c *Client) Job(ctx context.Context, id int) (Job, error) {
	if id <= 0 {
		return Job{}, errors.New("profilarr: job id must be positive")
	}
	var raw rawJob
	if err := c.Get(ctx, "/jobs/"+strconv.Itoa(id), nil, &raw); err != nil {
		return Job{}, err
	}
	return raw.job(), nil
}

// JobScan is what Jobs found.
type JobScan struct {
	Jobs []Job // by id, ascending
	// Scanned is the highest id read.
	Scanned int
	// Complete is false when the walk stopped at JobScanMax ids with jobs
	// still turning up: there may be more.
	Complete bool
}

// The bounds of Jobs: how many ids are read at once, how many unknown ids in
// a row end the walk, and the most ids one walk reads.
const (
	jobScanBatch = 8
	JobScanGap   = 64
	JobScanMax   = 2000
)

// Jobs lists Profilarr's jobs. /api/v1 has no job list (research §6), but
// every job can be read by its id and the ids run upward from 1, so Jobs
// reads them a batch at a time until JobScanGap ids in a row are unknown
// (ids can be missing where Profilarr has dropped a job) or JobScanMax ids
// have been read. Never cached. Any failure other than an unknown id ends
// the walk with that error.
func (c *Client) Jobs(ctx context.Context) (JobScan, error) {
	var scan JobScan
	miss := 0
	for next := 1; next <= JobScanMax && miss < JobScanGap; next += jobScanBatch {
		n := min(jobScanBatch, JobScanMax-next+1)
		jobs, errs := make([]Job, n), make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() { jobs[i], errs[i] = c.Job(ctx, next+i) })
		}
		wg.Wait()
		for i := range n {
			switch {
			case errs[i] == nil:
				scan.Jobs = append(scan.Jobs, jobs[i])
				miss = 0
			case KindOf(errs[i]) == KindNotFound:
				miss++
			default:
				return JobScan{}, errs[i]
			}
		}
		scan.Scanned = next + n - 1
	}
	scan.Complete = miss >= JobScanGap
	return scan, nil
}

// SyncDatabase is POST /databases/{id}/sync: it makes Profilarr pull the
// database's git repository (research §2a, §9). It answers 202 with a job id
// to poll with Job. It is sent once and never retried. A disabled database
// is refused with KindRejected. A pull that brings changes may in turn make
// Profilarr update the linked apps when the database syncs to them.
func (c *Client) SyncDatabase(ctx context.Context, databaseID int) (SyncStarted, error) {
	if databaseID <= 0 {
		return SyncStarted{}, errors.New("profilarr: database id must be positive")
	}
	var out SyncStarted
	if err := c.Do(ctx, http.MethodPost, "/databases/"+strconv.Itoa(databaseID)+"/sync", nil, nil, &out, SyncTimeout); err != nil {
		return SyncStarted{}, err
	}
	if out.JobID <= 0 {
		return SyncStarted{}, &Error{App: App, Kind: KindBadResponse, Detail: "POST /databases/" + strconv.Itoa(databaseID) + "/sync: no job id in the answer"}
	}
	return out, nil
}
