package bazarr

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Read endpoints (research note §1, §5, §9). Each is one GET (a few are
// several, said where). Nothing here sends a POST, PUT, PATCH or DELETE. The
// only GETs ever sent are the ones named in this file: never /system/logs,
// /system/settings, /system/backups, /files*, /plex*, /jellyfin*, the manual
// provider searches (/providers/episodes, /providers/movies) or the
// subtitle file reads (/subtitles*).

// Job statuses Bazarr's queue knows (research §9, Q14).
const (
	JobPending   = "pending"
	JobRunning   = "running"
	JobFailed    = "failed"
	JobCompleted = "completed"
)

// JobStatuses lists the statuses, in the order the counts come.
var JobStatuses = []string{JobPending, JobRunning, JobFailed, JobCompleted}

// page clamps a paging request: a start below 0 is 0, a length of 0 or less is
// the default, and one over MaxPageSize is the maximum. Bazarr's own
// length=-1 (everything) is never sent.
func page(start, length int) (int, int) {
	if start < 0 {
		start = 0
	}
	if length <= 0 {
		length = DefaultPageSize
	}
	if length > MaxPageSize {
		length = MaxPageSize
	}
	return start, length
}

func pageQuery(start, length int) url.Values {
	q := url.Values{}
	q.Set("start", strconv.Itoa(start))
	q.Set("length", strconv.Itoa(length))
	return q
}

// Status is GET /system/status: the version, the zone and the start time.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var w statusWire
	if err := c.getCached(ctx, CacheStatus, "/system/status", nil, &w); err != nil {
		return Status{}, err
	}
	return w.status(), nil
}

// Badges is GET /badges: the wanted counts, the throttled providers and the
// health issues, in one small call.
func (c *Client) Badges(ctx context.Context) (Badges, error) {
	var out Badges
	err := c.getCached(ctx, CacheCounts, "/badges", nil, &out)
	return out, err
}

// Health is GET /system/health.
func (c *Client) Health(ctx context.Context) ([]HealthIssue, error) {
	var raw json.RawMessage
	if err := c.get(ctx, "/system/health", nil, &raw); err != nil {
		return nil, err
	}
	out := []HealthIssue{}
	if err := decodeRows(raw, &out); err != nil {
		return nil, badBody("/system/health", err)
	}
	return out, nil
}

// Providers is GET /providers: the throttled providers (an empty list means
// none is). The history variant (`?history=true`) is not read.
func (c *Client) Providers(ctx context.Context) ([]Provider, error) {
	var raw json.RawMessage
	if err := c.get(ctx, "/providers", nil, &raw); err != nil {
		return nil, err
	}
	out := []Provider{}
	if err := decodeRows(raw, &out); err != nil {
		return nil, badBody("/providers", err)
	}
	return out, nil
}

// Profiles is GET /system/languages/profiles.
func (c *Client) Profiles(ctx context.Context) ([]Profile, error) {
	var raw json.RawMessage
	if err := c.getCached(ctx, CacheStatic, "/system/languages/profiles", nil, &raw); err != nil {
		return nil, err
	}
	out := []Profile{}
	if err := decodeRows(raw, &out); err != nil {
		return nil, badBody("/system/languages/profiles", err)
	}
	return out, nil
}

// Languages is GET /system/languages: the languages Bazarr has enabled, not
// the 180 it knows.
func (c *Client) Languages(ctx context.Context) ([]Language, error) {
	var raw json.RawMessage
	if err := c.getCached(ctx, CacheStatic, "/system/languages", nil, &raw); err != nil {
		return nil, err
	}
	var rows []struct {
		Name    string   `json:"name"`
		Code2   string   `json:"code2"`
		Code3   string   `json:"code3"`
		Enabled flexBool `json:"enabled"`
	}
	if err := decodeRows(raw, &rows); err != nil {
		return nil, badBody("/system/languages", err)
	}
	out := []Language{}
	for _, r := range rows {
		if r.Enabled {
			out = append(out, Language{Name: r.Name, Code2: r.Code2, Code3: r.Code3})
		}
	}
	return out, nil
}

// WantedEpisodes is one page of GET /episodes/wanted. The length is capped at
// MaxPageSize and defaults to DefaultPageSize.
func (c *Client) WantedEpisodes(ctx context.Context, start, length int) (WantedEpisodePage, error) {
	start, length = page(start, length)
	var w struct {
		Data  []WantedEpisode `json:"data"`
		Total int             `json:"total"`
	}
	if err := c.get(ctx, "/episodes/wanted", pageQuery(start, length), &w); err != nil {
		return WantedEpisodePage{}, err
	}
	p := WantedEpisodePage{Start: start, Length: length, Total: w.Total, Episodes: w.Data}
	if p.Episodes == nil {
		p.Episodes = []WantedEpisode{}
	}
	p.HasMore = start+len(p.Episodes) < p.Total
	return p, nil
}

// WantedMovies is one page of GET /movies/wanted.
func (c *Client) WantedMovies(ctx context.Context, start, length int) (WantedMoviePage, error) {
	start, length = page(start, length)
	var w struct {
		Data  []WantedMovie `json:"data"`
		Total int           `json:"total"`
	}
	if err := c.get(ctx, "/movies/wanted", pageQuery(start, length), &w); err != nil {
		return WantedMoviePage{}, err
	}
	p := WantedMoviePage{Start: start, Length: length, Total: w.Total, Movies: w.Data}
	if p.Movies == nil {
		p.Movies = []WantedMovie{}
	}
	p.HasMore = start+len(p.Movies) < p.Total
	return p, nil
}

// Series is GET /series?seriesid[]=N: the series' language profile and
// counts. KindNotFound when Bazarr does not hold the id (it may not have
// synced a new series yet).
func (c *Client) Series(ctx context.Context, seriesID int) (SeriesInfo, error) {
	if seriesID <= 0 {
		return SeriesInfo{}, errors.New("bazarr: series id must be positive")
	}
	q := url.Values{}
	q.Set("seriesid[]", strconv.Itoa(seriesID))
	var w struct {
		Data []SeriesInfo `json:"data"`
	}
	if err := c.get(ctx, "/series", q, &w); err != nil {
		return SeriesInfo{}, err
	}
	for _, s := range w.Data {
		if s.SeriesID == seriesID {
			return s, nil
		}
	}
	return SeriesInfo{}, notFound("series")
}

// Episodes is GET /episodes?seriesid[]=N: each episode's present and missing
// subtitles, by season and episode. A season of nil is all of them. Bazarr
// answers 404 for a series with no episode files; that is an empty list here
// (Series tells an unknown series apart). The answer is a few hundred KB for a
// long series, so only one series is read per call.
func (c *Client) Episodes(ctx context.Context, seriesID int, season *int) ([]EpisodeSubtitles, error) {
	if seriesID <= 0 {
		return nil, errors.New("bazarr: series id must be positive")
	}
	q := url.Values{}
	q.Set("seriesid[]", strconv.Itoa(seriesID))
	var w struct {
		Data []EpisodeSubtitles `json:"data"`
	}
	if err := c.get(ctx, "/episodes", q, &w); err != nil {
		if KindOf(err) == KindNotFound {
			return []EpisodeSubtitles{}, nil
		}
		return nil, err
	}
	out := make([]EpisodeSubtitles, 0, len(w.Data))
	for _, e := range w.Data {
		if season == nil || e.Season == *season {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b EpisodeSubtitles) int {
		if a.Season != b.Season {
			return a.Season - b.Season
		}
		return a.Episode - b.Episode
	})
	return out, nil
}

// Movie is GET /movies?radarrid[]=N: the movie's language profile and its
// present and missing subtitles. KindNotFound when Bazarr does not hold it.
func (c *Client) Movie(ctx context.Context, movieID int) (MovieSubtitles, error) {
	if movieID <= 0 {
		return MovieSubtitles{}, errors.New("bazarr: movie id must be positive")
	}
	q := url.Values{}
	q.Set("radarrid[]", strconv.Itoa(movieID))
	var w struct {
		Data []MovieSubtitles `json:"data"`
	}
	if err := c.get(ctx, "/movies", q, &w); err != nil {
		return MovieSubtitles{}, err
	}
	for _, m := range w.Data {
		if m.MovieID == movieID {
			return m, nil
		}
	}
	return MovieSubtitles{}, notFound("movie")
}

// location returns the zone Bazarr reports and whether it had to be assumed
// (UTC) because Bazarr named none this system knows.
func (c *Client) location(ctx context.Context) (*time.Location, string, bool, error) {
	st, err := c.Status(ctx)
	if err != nil {
		return nil, "", false, err
	}
	if loc, err := time.LoadLocation(st.TimeZone); err == nil && st.TimeZone != "" {
		return loc, st.TimeZone, false, nil
	}
	return time.UTC, "UTC", true, nil
}

// EpisodeHistory is GET /episodes/history, newest first. With episodeID the
// answer is that episode's (its Total is then the rows known so far). With seriesID Bazarr has no filter, so up to
// MaxHistoryScan rows are read, page by page, and the series' are kept; the
// page then says how many rows it scanned, and HasMore is true when it
// stopped before the end. With neither, it is the plain list.
func (c *Client) EpisodeHistory(ctx context.Context, seriesID, episodeID, start, length int) (HistoryPage, error) {
	start, length = page(start, length)
	loc, zone, assumed, err := c.location(ctx)
	if err != nil {
		return HistoryPage{}, err
	}
	p := HistoryPage{Start: start, Length: length, TimeZone: zone, ZoneAssumed: assumed, Entries: []HistoryEntry{}}
	if seriesID <= 0 || episodeID > 0 {
		q := pageQuery(start, length)
		if episodeID > 0 {
			q.Set("episodeid", strconv.Itoa(episodeID))
		}
		rows, total, err := c.historyPage(ctx, "/episodes/history", q)
		if err != nil {
			return HistoryPage{}, err
		}
		for _, r := range rows {
			if seriesID > 0 && r.SeriesID != seriesID {
				continue
			}
			p.Entries = append(p.Entries, r.entry(loc))
		}
		p.Total, p.HasMore = filteredTotal(episodeID > 0, start, length, len(rows), total)
		return p, nil
	}
	// A series filter: scan, newest first.
	skipped, scanned := 0, 0
	for scanned < MaxHistoryScan {
		rows, total, err := c.historyPage(ctx, "/episodes/history", pageQuery(scanned, MaxPageSize))
		if err != nil {
			return HistoryPage{}, err
		}
		scanned += len(rows)
		for _, r := range rows {
			if r.SeriesID != seriesID {
				continue
			}
			p.Total++
			if skipped < start {
				skipped++
				continue
			}
			if len(p.Entries) < length {
				p.Entries = append(p.Entries, r.entry(loc))
			} else {
				p.HasMore = true
			}
		}
		if len(rows) == 0 || scanned >= total {
			p.Scanned = scanned
			return p, nil
		}
	}
	p.Scanned, p.HasMore = scanned, true
	return p, nil
}

// filteredTotal gives a history page's total and whether older rows exist.
// Bazarr's total counts the whole history even when the call names one
// episode or movie (seen on a real Bazarr 1.6), so with a filter the total
// is only what is known, the rows up to this page, and a full page means
// there may be more.
func filteredTotal(filtered bool, start, length, rows, total int) (int, bool) {
	if !filtered {
		return total, start+rows < total
	}
	return start + rows, rows >= length
}

// MovieHistory is GET /movies/history, newest first, for one movie when
// movieID is positive.
func (c *Client) MovieHistory(ctx context.Context, movieID, start, length int) (HistoryPage, error) {
	start, length = page(start, length)
	loc, zone, assumed, err := c.location(ctx)
	if err != nil {
		return HistoryPage{}, err
	}
	q := pageQuery(start, length)
	if movieID > 0 {
		q.Set("radarrid", strconv.Itoa(movieID))
	}
	rows, total, err := c.historyPage(ctx, "/movies/history", q)
	if err != nil {
		return HistoryPage{}, err
	}
	p := HistoryPage{Start: start, Length: length, TimeZone: zone, ZoneAssumed: assumed, Entries: []HistoryEntry{}}
	for _, r := range rows {
		p.Entries = append(p.Entries, r.entry(loc))
	}
	p.Total, p.HasMore = filteredTotal(movieID > 0, start, length, len(rows), total)
	return p, nil
}

func (c *Client) historyPage(ctx context.Context, path string, q url.Values) ([]historyWire, int, error) {
	var w struct {
		Data  []historyWire `json:"data"`
		Total int           `json:"total"`
	}
	if err := c.get(ctx, path, q, &w); err != nil {
		return nil, 0, err
	}
	return w.Data, w.Total, nil
}

// Jobs is GET /system/jobs?status=S: the jobs of one status, newest first,
// at most limit (default DefaultJobs, at most MaxJobs). The status is
// required: the whole queue can be thousands of jobs.
func (c *Client) Jobs(ctx context.Context, status string, limit int) (JobList, error) {
	if !slices.Contains(JobStatuses, status) {
		return JobList{}, errors.New("bazarr: job status must be one of " + strings.Join(JobStatuses, ", "))
	}
	if limit <= 0 {
		limit = DefaultJobs
	}
	if limit > MaxJobs {
		limit = MaxJobs
	}
	q := url.Values{}
	q.Set("status", status)
	var raw json.RawMessage
	if err := c.get(ctx, "/system/jobs", q, &raw); err != nil {
		return JobList{}, err
	}
	var jobs []Job
	if err := decodeRows(raw, &jobs); err != nil {
		return JobList{}, badBody("/system/jobs", err)
	}
	// Bazarr answers by its own rule for the status; keep only the asked one.
	jobs = slices.DeleteFunc(jobs, func(j Job) bool { return j.Status != status })
	slices.SortStableFunc(jobs, func(a, b Job) int { return b.LastRun.Compare(a.LastRun) })
	out := JobList{Status: status, Total: len(jobs), Jobs: jobs}
	if len(out.Jobs) > limit {
		out.Jobs = out.Jobs[:limit]
	}
	if out.Jobs == nil {
		out.Jobs = []Job{}
	}
	return out, nil
}

// JobCounts counts the queue's jobs by status. It reads the whole queue once
// (about a megabyte for a few thousand jobs), cached for CacheCounts, and
// keeps only the counts. The four known statuses come first, in order, with
// zeros; any other status follows.
func (c *Client) JobCounts(ctx context.Context) ([]JobCount, error) {
	var raw json.RawMessage
	if err := c.getCached(ctx, CacheCounts, "/system/jobs", nil, &raw); err != nil {
		return nil, err
	}
	var rows []struct {
		Status string `json:"status"`
	}
	if err := decodeRows(raw, &rows); err != nil {
		return nil, badBody("/system/jobs", err)
	}
	counts := map[string]int{}
	for _, r := range rows {
		counts[r.Status]++
	}
	out := make([]JobCount, 0, len(JobStatuses))
	for _, s := range JobStatuses {
		out = append(out, JobCount{Status: s, Count: counts[s]})
		delete(counts, s)
	}
	var other []string
	for s := range counts {
		other = append(other, s)
	}
	slices.Sort(other)
	for _, s := range other {
		out = append(out, JobCount{Status: s, Count: counts[s]})
	}
	return out, nil
}

// decodeRows reads a list that Bazarr sends bare or as {"data": [...]};
// an empty body or null is an empty list.
func decodeRows(raw json.RawMessage, out any) error {
	t := unwrap(raw)
	if len(t) == 0 || string(t) == "null" {
		return nil
	}
	return json.Unmarshal(t, out)
}
