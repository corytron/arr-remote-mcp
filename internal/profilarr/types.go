package profilarr

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

// Resource shapes of Profilarr's /api/v1 (research profilarr-api.md §2a, §6,
// §8). Only the fields the tools use are declared, so only they are decoded.
// Never declared, on purpose: a linked app's `url` and `external_url`, a
// database's access token, `local_path`, `git_user_name` and
// `git_user_email`, a backup's file name. No type has a map: claude.ai drops
// a tool whose schema has one.

// flexBool reads 0/1 as well as true/false: Profilarr uses integers in
// /databases and booleans in /status.
type flexBool bool

func (b *flexBool) UnmarshalJSON(d []byte) error {
	switch s := string(bytes.TrimSpace(d)); s {
	case "true", "1":
		*b = true
	case "false", "0", "null", `""`:
		*b = false
	default:
		var n float64
		if err := json.Unmarshal(d, &n); err != nil {
			return err
		}
		*b = n != 0
	}
	return nil
}

// strategy reads a sync strategy: an integer of minutes in /databases (0 is
// manual), the string "manual" or "auto" in /status.
type strategy struct {
	Name    string // "manual" or "auto"
	Minutes int    // the pull interval of an auto database, 0 when unknown
}

func (s *strategy) UnmarshalJSON(d []byte) error {
	d = bytes.TrimSpace(d)
	if len(d) > 0 && d[0] == '"' {
		var v string
		if err := json.Unmarshal(d, &v); err != nil {
			return err
		}
		v = strings.ToLower(strings.TrimSpace(v))
		if n, err := strconv.Atoi(v); err == nil {
			return s.fromMinutes(n)
		}
		*s = strategy{Name: v}
		return nil
	}
	var n float64
	if err := json.Unmarshal(d, &n); err != nil {
		return err
	}
	return s.fromMinutes(int(n))
}

func (s *strategy) fromMinutes(n int) error {
	if n <= 0 {
		*s = strategy{Name: "manual"}
	} else {
		*s = strategy{Name: "auto", Minutes: n}
	}
	return nil
}

// Counts is what a linked database holds.
type Counts struct {
	CustomFormats      int `json:"customFormats"`
	QualityProfiles    int `json:"qualityProfiles"`
	RegularExpressions int `json:"regularExpressions"`
	DelayProfiles      int `json:"delayProfiles"`
}

// Database is a linked database (GET /databases, merged with the counts of
// GET /status by Overview). Its access token is a boolean, HasToken.
type Database struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Repository is the repository URL without credentials, query or
	// fragment. Untrusted text.
	Repository string `json:"repository,omitempty"`
	// SyncStrategy is "manual" or "auto".
	SyncStrategy string `json:"syncStrategy"`
	// SyncEveryMinutes is the pull interval of an auto database.
	SyncEveryMinutes int    `json:"syncEveryMinutes,omitempty"`
	AutoPull         bool   `json:"autoPull"`
	LastPull         string `json:"lastPull,omitempty"`
	IsPrivate        bool   `json:"isPrivate"`
	LocalOps         bool   `json:"localOpsEnabled"`
	ConflictStrategy string `json:"conflictStrategy,omitempty"`
	// HasToken says whether an access token is set; the token never is
	// returned.
	HasToken bool `json:"hasToken"`
	// Counts is set by Overview only (GET /status has them, GET /databases
	// has not).
	Counts *Counts `json:"counts,omitempty"`
}

// rawDatabase is GET /databases row.
type rawDatabase struct {
	ID            int      `json:"id"`
	Name          string   `json:"name"`
	RepositoryURL string   `json:"repository_url"`
	SyncStrategy  strategy `json:"sync_strategy"`
	AutoPull      flexBool `json:"auto_pull"`
	Enabled       flexBool `json:"enabled"`
	LastSyncedAt  string   `json:"last_synced_at"`
	IsPrivate     flexBool `json:"is_private"`
	LocalOps      flexBool `json:"local_ops_enabled"`
	Conflict      string   `json:"conflict_strategy"`
	HasPat        flexBool `json:"hasPat"`
}

func (r rawDatabase) database() Database {
	return Database{ID: r.ID, Name: r.Name, Enabled: bool(r.Enabled), Repository: cleanRepoURL(r.RepositoryURL),
		SyncStrategy: r.SyncStrategy.Name, SyncEveryMinutes: r.SyncStrategy.Minutes, AutoPull: bool(r.AutoPull),
		LastPull: r.LastSyncedAt, IsPrivate: bool(r.IsPrivate), LocalOps: bool(r.LocalOps), ConflictStrategy: r.Conflict,
		HasToken: bool(r.HasPat)}
}

// cleanRepoURL keeps scheme, host and path of a repository URL: a user, a
// password, a query or a fragment may be a credential. A value that is not a
// URL (an scp-style git address) loses everything before the last "@" and
// from the first "?" or "#". It returns "" for text it cannot make safe.
func cleanRepoURL(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && u.Scheme != "" && u.Host != "" {
		u.User, u.RawQuery, u.Fragment, u.ForceQuery = nil, "", "", false
		return u.String()
	}
	if strings.Contains(s, "://") {
		return ""
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// SyncSection is one kind of data Profilarr pushes to a linked app.
type SyncSection struct {
	// Section is "quality_profiles", "delay_profiles" or "media_management".
	Section    string `json:"section"`
	Configured bool   `json:"configured"`
	// Count is the number of quality profiles; 0 for the other sections.
	Count int `json:"count,omitempty"`
	// State is the app's status word: "idle", "running", "failed" and so on.
	State        string `json:"state"`
	LastSyncedAt string `json:"lastSyncedAt,omitempty"`
}

// LinkedApp is an app Profilarr syncs to. Its address is never returned.
type LinkedApp struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"` // "sonarr" or "radarr"
	Enabled bool   `json:"enabled"`
	// State is "failed" when any section failed, else the first section
	// state that is not "idle", else "idle".
	State string `json:"state"`
	// LastSync is the newest last-sync time of the sections.
	LastSync string        `json:"lastSync,omitempty"`
	Sync     []SyncSection `json:"sync"`
}

// Jobs is the job queue's size.
type Jobs struct {
	Active    int    `json:"active"`
	Queued    int    `json:"queued"`
	NextRunAt string `json:"nextRunAt,omitempty"`
}

// BackupStatus is the backups part of GET /status.
type BackupStatus struct {
	Enabled      bool   `json:"enabled"`
	LastBackupAt string `json:"lastBackupAt,omitempty"`
}

// Status is GET /status: what get_health and get_overview show. The
// databases carry the counts and the strategy; Overview adds the rest of the
// database fields.
type Status struct {
	Version             string       `json:"version"`
	UptimeSeconds       int          `json:"uptimeSeconds"`
	Timezone            string       `json:"timezone,omitempty"`
	Databases           []Database   `json:"databases"`
	Apps                []LinkedApp  `json:"apps"`
	Jobs                Jobs         `json:"jobs"`
	Backups             BackupStatus `json:"backups"`
	UnreadAnnouncements int          `json:"unreadAnnouncements"`
}

type rawStatus struct {
	Version   string `json:"version"`
	Uptime    int    `json:"uptime"`
	Timezone  string `json:"timezone"`
	Databases []struct {
		ID           int      `json:"id"`
		Name         string   `json:"name"`
		Enabled      flexBool `json:"enabled"`
		LastSyncedAt string   `json:"lastSyncedAt"`
		SyncStrategy strategy `json:"syncStrategy"`
		Counts       Counts   `json:"counts"`
	} `json:"databases"`
	Arrs []struct {
		ID      int      `json:"id"`
		Name    string   `json:"name"`
		Type    string   `json:"type"`
		Enabled flexBool `json:"enabled"`
		Sync    struct {
			QualityProfiles rawSection `json:"qualityProfiles"`
			DelayProfiles   rawSection `json:"delayProfiles"`
			MediaManagement rawSection `json:"mediaManagement"`
		} `json:"sync"`
	} `json:"arrs"`
	Jobs    Jobs `json:"jobs"`
	Backups struct {
		Enabled      flexBool `json:"enabled"`
		LastBackupAt string   `json:"lastBackupAt"`
	} `json:"backups"`
	Announcements struct {
		Unread int `json:"unread"`
	} `json:"announcements"`
}

type rawSection struct {
	Count        int       `json:"count"`
	Configured   *flexBool `json:"configured"`
	Status       string    `json:"status"`
	LastSyncedAt string    `json:"lastSyncedAt"`
}

func (r rawSection) section(name string, countOnly bool) SyncSection {
	s := SyncSection{Section: name, Count: r.Count, State: r.Status, LastSyncedAt: r.LastSyncedAt}
	if s.State == "" {
		s.State = "idle"
	}
	switch {
	case r.Configured != nil:
		s.Configured = bool(*r.Configured)
	case countOnly:
		s.Configured = r.Count > 0
	}
	return s
}

func (r rawStatus) status() Status {
	st := Status{Version: r.Version, UptimeSeconds: r.Uptime, Timezone: r.Timezone, Jobs: r.Jobs,
		Backups:             BackupStatus{Enabled: bool(r.Backups.Enabled), LastBackupAt: r.Backups.LastBackupAt},
		UnreadAnnouncements: r.Announcements.Unread, Databases: []Database{}, Apps: []LinkedApp{}}
	for _, d := range r.Databases {
		c := d.Counts
		st.Databases = append(st.Databases, Database{ID: d.ID, Name: d.Name, Enabled: bool(d.Enabled), SyncStrategy: d.SyncStrategy.Name,
			SyncEveryMinutes: d.SyncStrategy.Minutes, LastPull: d.LastSyncedAt, Counts: &c})
	}
	for _, a := range r.Arrs {
		la := LinkedApp{ID: a.ID, Name: a.Name, Type: a.Type, Enabled: bool(a.Enabled), State: "idle", Sync: []SyncSection{
			a.Sync.QualityProfiles.section("quality_profiles", true),
			a.Sync.DelayProfiles.section("delay_profiles", false),
			a.Sync.MediaManagement.section("media_management", false)}}
		for _, s := range la.Sync {
			la.LastSync = max(la.LastSync, s.LastSyncedAt)
			switch {
			case s.State == "failed":
				la.State = "failed"
			case la.State == "idle" && s.State != "idle":
				la.State = s.State
			}
		}
		st.Apps = append(st.Apps, la)
	}
	return st
}

// BackupSummary is the backup list reduced to a count and the newest date.
type BackupSummary struct {
	Count  int    `json:"count"`
	Newest string `json:"newest,omitempty"`
}

// Job is GET /jobs/{id}: a job this connector started (the API has no job
// list).
type Job struct {
	ID   int    `json:"id"`
	Type string `json:"type"` // for example "pcd.sync"
	// State is "queued", "running", "success", "failed" or "cancelled".
	State string `json:"state"`
	// Source is "manual", "schedule" or "system".
	Source     string `json:"source,omitempty"`
	CreatedAt  string `json:"createdAt,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
	// Result is the job's own outcome word ("success", "skipped", "failure");
	// ResultOutput and Error are untrusted text (they may quote a repository
	// or an app's error).
	Result       string `json:"result,omitempty"`
	ResultOutput string `json:"resultOutput,omitempty"`
	Error        string `json:"error,omitempty"`
	DurationMs   int    `json:"durationMs,omitempty"`
	// Done is true once the job has ended, in any way.
	Done bool `json:"done"`
}

type rawJob struct {
	ID         int     `json:"id"`
	JobType    string  `json:"jobType"`
	Status     string  `json:"status"`
	Source     string  `json:"source"`
	CreatedAt  *string `json:"createdAt"`
	StartedAt  *string `json:"startedAt"`
	FinishedAt *string `json:"finishedAt"`
	Result     *struct {
		Status     string  `json:"status"`
		Output     *string `json:"output"`
		Error      *string `json:"error"`
		DurationMs int     `json:"durationMs"`
	} `json:"result"`
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (r rawJob) job() Job {
	j := Job{ID: r.ID, Type: r.JobType, State: r.Status, Source: r.Source,
		CreatedAt: deref(r.CreatedAt), StartedAt: deref(r.StartedAt), FinishedAt: deref(r.FinishedAt)}
	if r.Result != nil {
		j.Result, j.ResultOutput, j.Error, j.DurationMs = r.Result.Status, deref(r.Result.Output), deref(r.Result.Error), r.Result.DurationMs
	}
	switch j.State {
	case "success", "failed", "cancelled":
		j.Done = true
	}
	return j
}

// SyncStarted is the answer of a database sync: the job to poll.
type SyncStarted struct {
	JobID int `json:"jobId"`
}
