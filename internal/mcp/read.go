package mcp

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/corytron/arr-remote-mcp/internal/arr"
	"github.com/corytron/arr-remote-mcp/internal/radarr"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The read tools of design §5.2. Every handler makes its own Sonarr calls;
// a failure is a tool error (§5.4), never a partial answer, except in
// get_health, which reports an unreachable Sonarr as data.

// MaxOverview caps an overview, in characters (design §5.1).
const MaxOverview = 600

// MaxLookup is the most lookup_series results; MaxQueueItems the most
// list_queue items.
const (
	MaxLookup     = 20
	MaxQueueItems = 200
)

type reads struct {
	c    *sonarr.Client  // nil when Sonarr is not configured
	rc   *radarr.Client  // nil when Radarr is not configured
	bz   *bazarrTools    // nil when Bazarr is not configured
	pf   *profilarrTools // nil when Profilarr is not configured
	pw   *prowlarrTools  // nil when Prowlarr is not configured
	apps appSet          // the configured apps, in display order
	log  *slog.Logger
	now  func() time.Time // nil: time.Now; tests fix it (get_overview)
}

// sonarrErr maps a Sonarr client error to a tool error (see appErr).
func sonarrErr(log *slog.Logger, tool, what string, err error) error {
	return appErr(AppSonarr, log, tool, what, err)
}

// appErr maps an app client's error to a tool error with that app's code
// (sonarr_unreachable, radarr_unauthorized: design §5.4, multi-app.md §5.4);
// the detail goes to the log only (design §4). what names the thing a 404
// means is missing, e.g. "series 12".
func appErr(app string, log *slog.Logger, tool, what string, err error) error {
	name := appTitle(app)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &toolError{appCode(app, "unreachable"), name + " did not answer in time."}
	}
	log.Warn(app+" call failed", "tool", tool, "err", err)
	switch arr.KindOf(err) {
	case arr.KindUnreachable:
		return &toolError{appCode(app, "unreachable"), name + " is unreachable."}
	case arr.KindUnauthorized:
		return &toolError{appCode(app, "unauthorized"), name + " refused the server's API key."}
	case arr.KindNotFound:
		if what != "" {
			return &toolError{CodeNotFound, name + " has no " + what + "."}
		}
		return &toolError{CodeNotFound, name + " has no such item."}
	case arr.KindRejected:
		var se *arr.Error
		if errors.As(err, &se) && len(se.Messages) > 0 {
			return &toolError{appCode(app, "rejected"), name + " refused: " + RedactURLs(Sanitize(strings.Join(se.Messages, "; ")))}
		}
		return &toolError{appCode(app, "rejected"), name + " refused the request."}
	case "":
		return &toolError{CodeInternal, "Internal error."}
	}
	return &toolError{appCode(app, "error"), name + " returned an error."}
}

// ---- shared shaping ----

// overview sanitizes an overview and caps it at MaxOverview characters.
func overview(s string) string {
	s = Sanitize(s)
	if utf8.RuneCountInString(s) <= MaxOverview {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:MaxOverview-1]), " ") + "…"
}

// sonarrTime turns one of Sonarr's timestamps into RFC 3339 UTC, or "".
func sonarrTime(s string) string {
	if s == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Year() < 1900 {
		return ""
	}
	return ts(t)
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

func names[T any](xs []T, name func(T) string) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if n := Sanitize(name(x)); n != "" {
			out = append(out, n)
		}
	}
	return out
}

func languageNames(ls []sonarr.Language) []string {
	return names(ls, func(l sonarr.Language) string { return l.Name })
}

func qualityName(q *sonarr.QualityModel) string {
	if q == nil {
		return ""
	}
	n := Sanitize(q.Quality.Name)
	if q.Revision.Version > 1 {
		n += " v" + strconv.Itoa(q.Revision.Version)
	}
	return n
}

func profileNames(ps []sonarr.QualityProfile) map[int]string {
	m := make(map[int]string, len(ps))
	for _, p := range ps {
		m[p.ID] = Sanitize(p.Name)
	}
	return m
}

// ---- list_series and get_series ----

// SeriesSummary is one series of list_series.
type SeriesSummary struct {
	ID                int     `json:"id"`
	Title             string  `json:"title" jsonschema:"untrusted text"`
	Year              int     `json:"year"`
	TvdbID            int     `json:"tvdb_id"`
	Status            string  `json:"status" jsonschema:"continuing, ended, upcoming or deleted"`
	Monitored         bool    `json:"monitored"`
	SeriesType        string  `json:"series_type" jsonschema:"standard, daily or anime"`
	Network           string  `json:"network,omitempty" jsonschema:"untrusted text"`
	QualityProfile    string  `json:"quality_profile"`
	Path              string  `json:"path" jsonschema:"untrusted text"`
	SeasonCount       int     `json:"season_count"`
	EpisodeFileCount  int     `json:"episode_file_count" jsonschema:"episodes with a file"`
	EpisodeCount      int     `json:"episode_count" jsonschema:"monitored episodes that have aired, plus any with a file"`
	TotalEpisodeCount int     `json:"total_episode_count" jsonschema:"every episode, aired or not, monitored or not"`
	PercentComplete   float64 `json:"percent_complete" jsonschema:"episode_file_count / episode_count, as Sonarr shows it"`
	SizeBytes         int64   `json:"size_bytes"`
	NextAiring        string  `json:"next_airing,omitempty"`
	PreviousAiring    string  `json:"previous_airing,omitempty"`
}

func summary(s sonarr.Series, profiles map[int]string) SeriesSummary {
	out := SeriesSummary{ID: s.ID, Title: Sanitize(s.Title), Year: s.Year, TvdbID: s.TvdbID, Status: Sanitize(s.Status),
		Monitored: s.Monitored, SeriesType: Sanitize(s.SeriesType), Network: Sanitize(s.Network),
		QualityProfile: profiles[s.QualityProfileID], Path: Sanitize(s.Path),
		NextAiring: sonarrTime(s.NextAiring), PreviousAiring: sonarrTime(s.PreviousAiring)}
	if st := s.Statistics; st != nil {
		out.SeasonCount, out.EpisodeFileCount, out.EpisodeCount, out.TotalEpisodeCount = st.SeasonCount, st.EpisodeFileCount, st.EpisodeCount, st.TotalEpisodeCount
		out.PercentComplete, out.SizeBytes = round1(st.PercentOfEpisodes), st.SizeOnDisk
		if out.NextAiring == "" {
			out.NextAiring = sonarrTime(st.NextAiring)
		}
		if out.PreviousAiring == "" {
			out.PreviousAiring = sonarrTime(st.PreviousAiring)
		}
	}
	return out
}

// Limits of list_series (design §5.2, D19).
const (
	DefaultSeriesLimit = 200
	MaxSeriesLimit     = 500
)

// ListSeriesIn is the list_series input.
type ListSeriesIn struct {
	Query  string `json:"query,omitempty" jsonschema:"title or alternate title contains this, case-insensitive"`
	Detail bool   `json:"detail,omitempty" jsonschema:"full rows instead of compact ones"`
	Limit  int    `json:"limit,omitempty" jsonschema:"1 to 500 (default 200)"`
}

// SeriesRow is one series of list_series. The fields below the first group
// are left out of the compact rows (D19), so the compact answer carries none
// of them; the counts are pointers so that a zero still shows with detail.
type SeriesRow struct {
	ID              int     `json:"id"`
	Title           string  `json:"title" jsonschema:"untrusted text"`
	Year            int     `json:"year"`
	Status          string  `json:"status" jsonschema:"continuing, ended, upcoming or deleted"`
	Monitored       bool    `json:"monitored"`
	PercentComplete float64 `json:"percent_complete" jsonschema:"episode_file_count / episode_count, as Sonarr shows it"`
	SizeBytes       int64   `json:"size_bytes"`
	NextAiring      string  `json:"next_airing,omitempty"`

	// detail: true only.
	TvdbID            int    `json:"tvdb_id,omitempty"`
	SeriesType        string `json:"series_type,omitempty" jsonschema:"standard, daily or anime"`
	Network           string `json:"network,omitempty" jsonschema:"untrusted text"`
	QualityProfile    string `json:"quality_profile,omitempty"`
	Path              string `json:"path,omitempty" jsonschema:"untrusted text"`
	SeasonCount       *int   `json:"season_count,omitempty"`
	EpisodeFileCount  *int   `json:"episode_file_count,omitempty" jsonschema:"episodes with a file"`
	EpisodeCount      *int   `json:"episode_count,omitempty" jsonschema:"monitored episodes that have aired, plus any with a file"`
	TotalEpisodeCount *int   `json:"total_episode_count,omitempty" jsonschema:"every episode, aired or not, monitored or not"`
	PreviousAiring    string `json:"previous_airing,omitempty"`
}

// seriesRow shapes a series summary as a list_series row.
func seriesRow(x SeriesSummary, detail bool) SeriesRow {
	row := SeriesRow{ID: x.ID, Title: x.Title, Year: x.Year, Status: x.Status, Monitored: x.Monitored, PercentComplete: x.PercentComplete,
		SizeBytes: x.SizeBytes, NextAiring: x.NextAiring}
	if detail {
		row.TvdbID, row.SeriesType, row.Network, row.QualityProfile, row.Path = x.TvdbID, x.SeriesType, x.Network, x.QualityProfile, x.Path
		row.SeasonCount, row.EpisodeFileCount, row.EpisodeCount, row.TotalEpisodeCount = &x.SeasonCount, &x.EpisodeFileCount, &x.EpisodeCount, &x.TotalEpisodeCount
		row.PreviousAiring = x.PreviousAiring
	}
	return row
}

// ListSeriesOut is the list_series output.
type ListSeriesOut struct {
	Count     int         `json:"count" jsonschema:"series returned"`
	Total     int         `json:"total" jsonschema:"series that match, before limit"`
	Truncated bool        `json:"truncated" jsonschema:"true when more match than limit: narrow with query"`
	Series    []SeriesRow `json:"series"`
}

func (r *reads) listSeries(ctx context.Context, _ *sdk.CallToolRequest, in ListSeriesIn) (*sdk.CallToolResult, ListSeriesOut, error) {
	limit := in.Limit
	if limit == 0 {
		limit = DefaultSeriesLimit
	}
	if limit < 0 || limit > MaxSeriesLimit {
		return nil, ListSeriesOut{}, &toolError{CodeInvalidInput, "limit must be 1 to " + strconv.Itoa(MaxSeriesLimit) + "."}
	}
	var (
		all      []sonarr.Series
		ps       []sonarr.QualityProfile
		errs     [2]error
		profiles map[int]string
	)
	n := 1
	if in.Detail {
		n = 2 // the quality profile names are only in the detailed rows
	}
	forEachLimit(n, 0, func(i int) {
		if i == 0 {
			all, errs[0] = r.c.AllSeries(ctx)
		} else {
			ps, errs[1] = r.c.QualityProfiles(ctx)
		}
	})
	for _, err := range errs {
		if err != nil {
			return nil, ListSeriesOut{}, sonarrErr(r.log, "list_series", "", err)
		}
	}
	if in.Detail {
		profiles = profileNames(ps)
	}
	q := strings.ToLower(strings.TrimSpace(in.Query))
	sort.SliceStable(all, func(i, j int) bool { return sortKey(all[i]) < sortKey(all[j]) })
	out := ListSeriesOut{Series: []SeriesRow{}}
	for _, s := range all {
		if q != "" && !titleMatches(s, q) {
			continue
		}
		out.Total++
		if len(out.Series) < limit {
			out.Series = append(out.Series, seriesRow(summary(s, profiles), in.Detail))
		}
	}
	out.Count = len(out.Series)
	out.Truncated = out.Total > out.Count
	return nil, out, nil
}

func sortKey(s sonarr.Series) string {
	if s.SortTitle != "" {
		return strings.ToLower(s.SortTitle)
	}
	return strings.ToLower(s.Title)
}

func titleMatches(s sonarr.Series, q string) bool {
	if strings.Contains(strings.ToLower(s.Title), q) {
		return true
	}
	for _, a := range s.AlternateTitles {
		if strings.Contains(strings.ToLower(a.Title), q) {
			return true
		}
	}
	return false
}

// SeasonOut is one season of get_series.
type SeasonOut struct {
	SeasonNumber      int     `json:"season_number" jsonschema:"0 is specials"`
	Monitored         bool    `json:"monitored"`
	EpisodeFileCount  int     `json:"episode_file_count"`
	EpisodeCount      int     `json:"episode_count"`
	TotalEpisodeCount int     `json:"total_episode_count"`
	PercentComplete   float64 `json:"percent_complete"`
	SizeBytes         int64   `json:"size_bytes"`
	NextAiring        string  `json:"next_airing,omitempty"`
	PreviousAiring    string  `json:"previous_airing,omitempty"`
}

// SeriesIn names one series.
type SeriesIn struct {
	SeriesID int `json:"series_id" jsonschema:"the series id from list_series or lookup_series"`
}

// GetSeriesOut is the get_series output.
type GetSeriesOut struct {
	SeriesSummary
	Overview        string      `json:"overview" jsonschema:"untrusted text"`
	RootFolder      string      `json:"root_folder" jsonschema:"untrusted text"`
	SeasonFolder    bool        `json:"season_folder"`
	MonitorNewItems string      `json:"monitor_new_items" jsonschema:"all or none: whether seasons added later are monitored"`
	Genres          []string    `json:"genres"`
	ReleaseGroups   []string    `json:"release_groups" jsonschema:"untrusted text"`
	Added           string      `json:"added,omitempty"`
	Seasons         []SeasonOut `json:"seasons"`
}

func (r *reads) getSeries(ctx context.Context, _ *sdk.CallToolRequest, in SeriesIn) (*sdk.CallToolResult, GetSeriesOut, error) {
	if in.SeriesID <= 0 {
		return nil, GetSeriesOut{}, &toolError{CodeInvalidInput, "series_id must be a positive series id from list_series."}
	}
	var (
		s    sonarr.Series
		ps   []sonarr.QualityProfile
		errs [2]error
	)
	forEachLimit(2, 0, func(i int) { // D19: independent reads at the same time
		if i == 0 {
			s, errs[0] = r.c.SeriesByID(ctx, in.SeriesID)
		} else {
			ps, errs[1] = r.c.QualityProfiles(ctx)
		}
	})
	if errs[0] != nil {
		return nil, GetSeriesOut{}, sonarrErr(r.log, "get_series", "series "+strconv.Itoa(in.SeriesID), errs[0])
	}
	if errs[1] != nil {
		return nil, GetSeriesOut{}, sonarrErr(r.log, "get_series", "", errs[1])
	}
	out := GetSeriesOut{SeriesSummary: summary(s, profileNames(ps)), Overview: overview(s.Overview), RootFolder: Sanitize(s.RootFolderPath),
		SeasonFolder: s.SeasonFolder, MonitorNewItems: Sanitize(s.MonitorNewItems), Genres: names(s.Genres, func(g string) string { return g }),
		ReleaseGroups: []string{}, Added: sonarrTime(s.Added), Seasons: []SeasonOut{}}
	if s.Statistics != nil {
		out.ReleaseGroups = names(s.Statistics.ReleaseGroups, func(g string) string { return g })
	}
	for _, se := range s.Seasons {
		so := SeasonOut{SeasonNumber: se.SeasonNumber, Monitored: se.Monitored}
		if st := se.Statistics; st != nil {
			so.EpisodeFileCount, so.EpisodeCount, so.TotalEpisodeCount = st.EpisodeFileCount, st.EpisodeCount, st.TotalEpisodeCount
			so.PercentComplete, so.SizeBytes = round1(st.PercentOfEpisodes), st.SizeOnDisk
			so.NextAiring, so.PreviousAiring = sonarrTime(st.NextAiring), sonarrTime(st.PreviousAiring)
		}
		out.Seasons = append(out.Seasons, so)
	}
	sort.SliceStable(out.Seasons, func(i, j int) bool { return out.Seasons[i].SeasonNumber < out.Seasons[j].SeasonNumber })
	return nil, out, nil
}

// ---- lookup_series ----

// LookupIn is the lookup_series input.
type LookupIn struct {
	Term string `json:"term" jsonschema:"a title to search for, or tvdb:<id>"`
}

// LookupResult is one lookup_series result.
type LookupResult struct {
	TvdbID      int    `json:"tvdb_id" jsonschema:"pass this to add_series"`
	Title       string `json:"title" jsonschema:"untrusted text"`
	Year        int    `json:"year"`
	Status      string `json:"status"`
	Network     string `json:"network,omitempty" jsonschema:"untrusted text"`
	SeasonCount int    `json:"season_count" jsonschema:"seasons, not counting specials"`
	Overview    string `json:"overview" jsonschema:"untrusted text"`
	InLibrary   bool   `json:"in_library"`
	SeriesID    int    `json:"series_id,omitempty" jsonschema:"the library's id, when in_library"`
}

// LookupOut is the lookup_series output.
type LookupOut struct {
	Count   int            `json:"count"`
	Results []LookupResult `json:"results"`
}

func (r *reads) lookupSeries(ctx context.Context, _ *sdk.CallToolRequest, in LookupIn) (*sdk.CallToolResult, LookupOut, error) {
	term := strings.TrimSpace(in.Term)
	if term == "" || len(term) > 200 {
		return nil, LookupOut{}, &toolError{CodeInvalidInput, "term must be 1 to 200 characters: a title, or tvdb:<id>."}
	}
	res, err := r.c.LookupSeries(ctx, term)
	if err != nil {
		// A title search that timed out or got a 5xx is Sonarr's metadata
		// service being slow or down (design §4); tvdb: stays as it was.
		var se *sonarr.Error
		if !strings.HasPrefix(strings.ToLower(term), "tvdb:") && errors.As(err, &se) && (se.Timeout || se.Status >= 500) {
			r.log.Warn("sonarr lookup unavailable", "tool", "lookup_series", "err", err)
			return nil, LookupOut{}, &toolError{CodeLookupUnavailable, "Sonarr's metadata search is slow or down. Try again in a minute, or look the series up as tvdb:<id>."}
		}
		return nil, LookupOut{}, sonarrErr(r.log, "lookup_series", "", err)
	}
	out := LookupOut{Results: []LookupResult{}}
	for _, s := range res {
		if len(out.Results) == MaxLookup {
			break
		}
		seasons := 0
		for _, se := range s.Seasons {
			if se.SeasonNumber > 0 {
				seasons++
			}
		}
		out.Results = append(out.Results, LookupResult{TvdbID: s.TvdbID, Title: Sanitize(s.Title), Year: s.Year, Status: Sanitize(s.Status),
			Network: Sanitize(s.Network), SeasonCount: seasons, Overview: overview(s.Overview), InLibrary: s.ID > 0, SeriesID: s.ID})
	}
	out.Count = len(out.Results)
	return nil, out, nil
}

// ---- get_health ----

// AppInfo is get_health's view of Sonarr itself.
type AppInfo struct {
	Reachable bool   `json:"reachable"`
	Version   string `json:"version,omitempty"`
	Branch    string `json:"branch,omitempty"`
	OS        string `json:"os,omitempty"`
	Docker    bool   `json:"docker,omitempty"`
	StartTime string `json:"start_time,omitempty"`
	Error     string `json:"error,omitempty" jsonschema:"unreachable, unauthorized or bad_response, when not reachable"`
}

// HealthIssue is one of Sonarr's health check messages.
type HealthIssue struct {
	Source  string `json:"source" jsonschema:"the check's name, e.g. IndexerStatusCheck"`
	Type    string `json:"type" jsonschema:"error, warning or notice"`
	Message string `json:"message" jsonschema:"untrusted text"`
	WikiURL string `json:"wiki_url,omitempty"`
}

// ProviderOut is a download client, indexer, import list or notification.
type ProviderOut struct {
	ID                int      `json:"id"`
	Name              string   `json:"name" jsonschema:"untrusted text"`
	Implementation    string   `json:"implementation"`
	Enabled           *bool    `json:"enabled,omitempty" jsonschema:"download clients and import lists (automatic add); notifications have no switch"`
	RSS               *bool    `json:"rss,omitempty" jsonschema:"indexers only"`
	AutomaticSearch   *bool    `json:"automatic_search,omitempty" jsonschema:"indexers only"`
	InteractiveSearch *bool    `json:"interactive_search,omitempty" jsonschema:"indexers only"`
	Protocol          string   `json:"protocol,omitempty"`
	Issues            []string `json:"issues" jsonschema:"health messages that name this provider; untrusted text"`
}

// RootFolderOut is one root folder.
type RootFolderOut struct {
	Path                string `json:"path" jsonschema:"untrusted text"`
	Accessible          bool   `json:"accessible"`
	FreeBytes           int64  `json:"free_bytes"`
	TotalBytes          int64  `json:"total_bytes,omitempty"`
	UnmappedFolderCount int    `json:"unmapped_folder_count" jsonschema:"folders in the root that are not a series in the library"`
}

// DiskOut is one mount Sonarr sees.
type DiskOut struct {
	Path        string  `json:"path" jsonschema:"untrusted text"`
	Label       string  `json:"label,omitempty" jsonschema:"untrusted text"`
	FreeBytes   int64   `json:"free_bytes"`
	TotalBytes  int64   `json:"total_bytes"`
	UsedPercent float64 `json:"used_percent"`
}

// HealthCounts counts issues by type.
type HealthCounts struct {
	Error   int `json:"error"`
	Warning int `json:"warning"`
	Notice  int `json:"notice"`
}

// HealthOut is the get_health output.
type HealthOut struct {
	App               string              `json:"app" jsonschema:"the app this answer is for"`
	Sonarr            *AppInfo            `json:"sonarr,omitempty" jsonschema:"with app sonarr"`
	Radarr            *AppInfo            `json:"radarr,omitempty" jsonschema:"with app radarr"`
	Bazarr            *AppInfo            `json:"bazarr,omitempty" jsonschema:"with app bazarr"`
	Issues            []HealthIssue       `json:"issues"`
	DownloadClients   []ProviderOut       `json:"download_clients,omitzero"`
	Indexers          []ProviderOut       `json:"indexers,omitzero"`
	ImportLists       []ProviderOut       `json:"import_lists,omitzero"`
	Notifications     []ProviderOut       `json:"notifications,omitzero"`
	RootFolders       []RootFolderOut     `json:"root_folders,omitzero"`
	Disks             []DiskOut           `json:"disks,omitzero"`
	SubtitleProviders []ThrottledProvider `json:"subtitle_providers,omitzero" jsonschema:"with app bazarr: the throttled subtitle providers, none when empty"`
	Links             []BazarrLink        `json:"links,omitzero" jsonschema:"with app bazarr: its connection to Sonarr and Radarr"`
	Counts            HealthCounts        `json:"counts"`
	Errors            []PartError         `json:"errors,omitempty" jsonschema:"parts that could not be read, left empty above"`
	Profilarr         *AppInfo            `json:"profilarr,omitempty" jsonschema:"with app profilarr"`
	LinkedApps        []LinkedAppOut      `json:"linked_apps,omitzero" jsonschema:"with app profilarr: the apps Profilarr syncs to"`
	Prowlarr          *AppInfo            `json:"prowlarr,omitempty" jsonschema:"with app prowlarr"`
	Applications      []SyncedAppOut      `json:"applications,omitzero" jsonschema:"with app prowlarr: the apps it syncs indexers to"`
}

// PartError names a part of a combined answer that could not be read (D19):
// the part, and the code the tool error would have had.
type PartError struct {
	Part string `json:"part"`
	Code string `json:"code"`
}

// partCode is the tool error code for a failed part of a combined answer.
func (r *reads) partCode(tool string, err error) string {
	var te *toolError
	if errors.As(sonarrErr(r.log, tool, "", err), &te) {
		return te.Code
	}
	return CodeInternal
}

// partErrors names the failed parts, in the order of parts.
func (r *reads) partErrors(tool string, parts []string, errs []error) []PartError {
	var out []PartError
	for i, err := range errs {
		if err != nil {
			out = append(out, PartError{Part: parts[i], Code: r.partCode(tool, err)})
		}
	}
	return out
}

// systemInfo is GET /system/status as the sonarr part of get_health and
// get_overview; ok is false (and Error set) when Sonarr could not be read.
func (r *reads) systemInfo(ctx context.Context, tool string) (AppInfo, bool) {
	return appInfo(ctx, r.c.Client, r.log, tool)
}

// appInfo is GET /system/status of one app as its part of get_health and
// get_overview; ok is false (and Error set) when the app could not be read.
func appInfo(ctx context.Context, c *arr.Client, log *slog.Logger, tool string) (AppInfo, bool) {
	st, err := c.SystemStatus(ctx)
	if err != nil {
		k := arr.KindOf(err)
		if k == "" || k == arr.KindNotFound || k == arr.KindRejected {
			k = arr.KindBadResponse
		}
		log.Warn(c.App()+" call failed", "tool", tool, "err", err)
		return AppInfo{Error: string(k)}, false
	}
	return AppInfo{Reachable: true, Version: Sanitize(st.Version), Branch: Sanitize(st.Branch), OS: Sanitize(st.OSName),
		Docker: st.IsDocker, StartTime: sonarrTime(st.StartTime)}, true
}

// healthIssues keeps the checks that are not "ok", error first, with their counts.
func healthIssues(hs []sonarr.Health) ([]HealthIssue, HealthCounts) {
	issues, counts := []HealthIssue{}, HealthCounts{}
	for _, h := range hs {
		t := strings.ToLower(h.Type)
		if _, ok := issueRank[t]; !ok {
			continue // "ok"
		}
		issues = append(issues, HealthIssue{Source: Sanitize(h.Source), Type: t, Message: Sanitize(h.Message), WikiURL: Sanitize(h.WikiURL)})
		switch t {
		case "error":
			counts.Error++
		case "warning":
			counts.Warning++
		default:
			counts.Notice++
		}
	}
	sort.SliceStable(issues, func(i, j int) bool { return issueRank[issues[i].Type] < issueRank[issues[j].Type] })
	return issues, counts
}

// providerSources is the health-check source prefix of each provider kind
// (research §5).
var providerSources = map[string]string{
	sonarr.DownloadClients: "DownloadClient",
	sonarr.Indexers:        "Indexer",
	sonarr.ImportLists:     "ImportList",
	sonarr.Notifications:   "Notification",
}

var issueRank = map[string]int{"error": 0, "warning": 1, "notice": 2}

func emptyHealth() HealthOut {
	return HealthOut{Issues: []HealthIssue{}, DownloadClients: []ProviderOut{}, Indexers: []ProviderOut{}, ImportLists: []ProviderOut{},
		Notifications: []ProviderOut{}, RootFolders: []RootFolderOut{}, Disks: []DiskOut{}}
}

// healthParts are the reads of get_health after the system status, in the
// order of their errors (D19).
var healthParts = []string{"issues", "download_clients", "indexers", "import_lists", "notifications", "root_folders", "disks"}

var providerKinds = []string{sonarr.DownloadClients, sonarr.Indexers, sonarr.ImportLists, sonarr.Notifications}

func (r *reads) getHealth(ctx context.Context, _ *sdk.CallToolRequest, _ AppIn) (*sdk.CallToolResult, HealthOut, error) {
	out := emptyHealth()
	info, ok := r.systemInfo(ctx, "get_health")
	out.App, out.Sonarr = AppSonarr, &info
	if !ok {
		return nil, out, nil
	}
	var (
		hs    []sonarr.Health
		provs [4][]sonarr.Provider
		rfs   []sonarr.RootFolder
		ds    []sonarr.DiskSpace
		errs  = make([]error, len(healthParts))
	)
	forEachLimit(len(healthParts), 0, func(i int) {
		switch i {
		case 0:
			hs, errs[i] = r.c.Health(ctx)
		case 5:
			rfs, errs[i] = r.c.RootFolders(ctx)
		case 6:
			ds, errs[i] = r.c.DiskSpace(ctx)
		default:
			provs[i-1], errs[i] = r.c.Providers(ctx, providerKinds[i-1])
		}
	})
	out.Errors = r.partErrors("get_health", healthParts, errs)
	out.Issues, out.Counts = healthIssues(hs)
	for k, kind := range providerKinds {
		list := []ProviderOut{}
		for _, p := range provs[k] {
			po := ProviderOut{ID: p.ID, Name: Sanitize(p.Name), Implementation: Sanitize(p.Implementation), Protocol: Sanitize(p.Protocol), Issues: []string{}}
			switch kind {
			case sonarr.Indexers:
				po.RSS, po.AutomaticSearch, po.InteractiveSearch = p.EnableRss, p.EnableAutomaticSearch, p.EnableInteractiveSearch
			case sonarr.ImportLists:
				po.Enabled = p.EnableAutomaticAdd
			case sonarr.DownloadClients:
				po.Enabled = p.Enable
			}
			for _, h := range out.Issues {
				if po.Name != "" && strings.HasPrefix(h.Source, providerSources[kind]) && strings.Contains(h.Message, po.Name) {
					po.Issues = append(po.Issues, h.Message)
				}
			}
			list = append(list, po)
		}
		switch kind {
		case sonarr.DownloadClients:
			out.DownloadClients = list
		case sonarr.Indexers:
			out.Indexers = list
		case sonarr.ImportLists:
			out.ImportLists = list
		default:
			out.Notifications = list
		}
	}
	for _, f := range rfs {
		out.RootFolders = append(out.RootFolders, RootFolderOut{Path: Sanitize(f.Path), Accessible: f.Accessible, FreeBytes: f.FreeSpace,
			TotalBytes: f.TotalSpace, UnmappedFolderCount: len(f.UnmappedFolders)})
	}
	for _, d := range ds {
		do := DiskOut{Path: Sanitize(d.Path), Label: Sanitize(d.Label), FreeBytes: d.FreeSpace, TotalBytes: d.TotalSpace}
		if d.TotalSpace > 0 {
			do.UsedPercent = round1(float64(d.TotalSpace-d.FreeSpace) / float64(d.TotalSpace) * 100)
		}
		out.Disks = append(out.Disks, do)
	}
	return nil, out, nil
}

// ---- get_quality_profiles ----

// ProfileOut is one quality profile.
type ProfileOut struct {
	ID                int      `json:"id"`
	Name              string   `json:"name"`
	UpgradeAllowed    bool     `json:"upgrade_allowed"`
	Cutoff            string   `json:"cutoff" jsonschema:"the quality (or group) at which upgrades stop"`
	AllowedQualities  []string `json:"allowed_qualities" jsonschema:"lowest first; a group is shown as \"Group: A, B\""`
	MinFormatScore    int      `json:"min_format_score"`
	CutoffFormatScore int      `json:"cutoff_format_score"`

	// Radarr only.
	Language              string `json:"language,omitempty" jsonschema:"the language the profile wants, e.g. Any or Original (radarr)"`
	MinUpgradeFormatScore *int   `json:"min_upgrade_format_score,omitempty" jsonschema:"the custom format score gain an upgrade needs (radarr)"`
}

// DefinitionOut is one quality definition.
type DefinitionOut struct {
	Quality       string   `json:"quality"`
	Title         string   `json:"title"`
	Source        string   `json:"source"`
	Resolution    int      `json:"resolution"`
	MinSize       float64  `json:"min_size" jsonschema:"MB per minute of runtime"`
	MaxSize       *float64 `json:"max_size,omitempty" jsonschema:"MB per minute; absent means unlimited"`
	PreferredSize *float64 `json:"preferred_size,omitempty" jsonschema:"MB per minute; absent means unlimited"`
}

// ProfilesOut is the get_quality_profiles output.
type ProfilesOut struct {
	App         string          `json:"app" jsonschema:"the app these profiles belong to; ids differ per app"`
	Profiles    []ProfileOut    `json:"profiles"`
	Definitions []DefinitionOut `json:"definitions"`
}

func (r *reads) getQualityProfiles(ctx context.Context, _ *sdk.CallToolRequest, _ AppIn) (*sdk.CallToolResult, ProfilesOut, error) {
	ps, err := r.c.QualityProfiles(ctx)
	if err != nil {
		return nil, ProfilesOut{}, sonarrErr(r.log, "get_quality_profiles", "", err)
	}
	ds, err := r.c.QualityDefinitions(ctx)
	if err != nil {
		return nil, ProfilesOut{}, sonarrErr(r.log, "get_quality_profiles", "", err)
	}
	out := ProfilesOut{App: AppSonarr, Profiles: []ProfileOut{}, Definitions: []DefinitionOut{}}
	for _, p := range ps {
		po := ProfileOut{ID: p.ID, Name: Sanitize(p.Name), UpgradeAllowed: p.UpgradeAllowed, AllowedQualities: []string{},
			MinFormatScore: p.MinFormatScore, CutoffFormatScore: p.CutoffFormatScore}
		for _, it := range p.Items {
			name := itemName(it)
			if it.ID == p.Cutoff || (it.Quality != nil && it.Quality.ID == p.Cutoff) {
				po.Cutoff = name
			}
			if !it.Allowed {
				continue
			}
			if len(it.Items) > 0 {
				name = Sanitize(it.Name) + ": " + strings.Join(names(it.Items, itemName), ", ")
			}
			po.AllowedQualities = append(po.AllowedQualities, name)
		}
		out.Profiles = append(out.Profiles, po)
	}
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].Weight < ds[j].Weight })
	for _, d := range ds {
		out.Definitions = append(out.Definitions, DefinitionOut{Quality: Sanitize(d.Quality.Name), Title: Sanitize(d.Title),
			Source: Sanitize(d.Quality.Source), Resolution: d.Quality.Resolution, MinSize: d.MinSize, MaxSize: d.MaxSize, PreferredSize: d.PreferredSize})
	}
	return nil, out, nil
}

func itemName(it sonarr.ProfileItem) string {
	if it.Quality != nil {
		return Sanitize(it.Quality.Name)
	}
	return Sanitize(it.Name)
}

// ---- list_queue and list_stuck_imports ----

// QueueOut is one download in the queue.
type QueueOut struct {
	DownloadID     string   `json:"download_id,omitempty" jsonschema:"the stable key for get_import_candidates and manual_import; absent while a delay profile holds the release"`
	Title          string   `json:"title" jsonschema:"the release name; untrusted text"`
	SeriesID       int      `json:"series_id,omitempty"`
	SeriesTitle    string   `json:"series_title,omitempty" jsonschema:"untrusted text"`
	SeasonNumber   *int     `json:"season_number,omitempty"`
	EpisodeNumbers []int    `json:"episode_numbers,omitzero"`
	MovieID        int      `json:"movie_id,omitempty" jsonschema:"radarr: the library movie; left out for a download Radarr cannot match"`
	MovieTitle     string   `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	Year           int      `json:"year,omitempty" jsonschema:"radarr"`
	Status         string   `json:"status" jsonschema:"the download client's status, e.g. downloading, completed, delay, failed"`
	State          string   `json:"state,omitempty" jsonschema:"Sonarr's import state: downloading, importBlocked, importPending, importing, imported, failedPending, failed or ignored"`
	TrackedStatus  string   `json:"tracked_status,omitempty" jsonschema:"warning or error; left out when ok"`
	Stuck          bool     `json:"stuck,omitempty" jsonschema:"Sonarr will not import it without help; left out when false"`
	Messages       []string `json:"messages" jsonschema:"\"<title>: <message>\" lines, the prefix dropped when it is this item's title; untrusted text"`
	Quality        string   `json:"quality"`
	Languages      []string `json:"languages"`
	SizeBytes      int64    `json:"size_bytes"`
	LeftBytes      int64    `json:"left_bytes,omitempty" jsonschema:"left out when nothing is left to download"`
	ETA            string   `json:"eta,omitempty" jsonschema:"left out when nothing is left to download"`
	DownloadClient string   `json:"download_client,omitempty" jsonschema:"untrusted text"`
	Indexer        string   `json:"indexer,omitempty" jsonschema:"untrusted text"`
	Protocol       string   `json:"protocol"`
	OutputPath     string   `json:"output_path,omitempty" jsonschema:"untrusted text"`
	Error          string   `json:"error,omitempty" jsonschema:"untrusted text"`

	reason string // the first status message without its title prefix: what list_stuck_imports groups by
}

// QueueIn is the list_queue input.
type QueueIn struct {
	AppArg
	StuckOnly bool `json:"stuck_only,omitempty" jsonschema:"keep only downloads Sonarr will not import by itself"`
}

// QueueListOut is the list_queue and list_stuck_imports output.
type QueueListOut struct {
	App   string     `json:"app" jsonschema:"the app whose queue this is"`
	Count int        `json:"count" jsonschema:"items returned"`
	Total int        `json:"total" jsonschema:"downloads in the queue, before stuck_only and the cap"`
	Items []QueueOut `json:"items"`
}

// stuck is research §7.1: Sonarr will not import these by itself.
func stuck(q sonarr.QueueItem) bool {
	switch q.TrackedDownloadState {
	case "failedPending":
		return true
	case "importBlocked", "importPending":
		return q.TrackedDownloadStatus == "warning" || q.TrackedDownloadStatus == "error"
	}
	return false
}

// queueItems groups the queue's per-episode records into one item per
// download, newest first (research §7.1).
func queueItems(page sonarr.QueuePage) []QueueOut {
	var out []QueueOut
	at := map[string]int{}
	for _, q := range page.Records {
		key := "d:" + q.DownloadID
		if q.DownloadID == "" {
			key = "t:" + q.Title // held releases: one record per episode, no id yet
		}
		ep := 0
		if q.Episode != nil {
			ep = q.Episode.EpisodeNumber
		}
		if i, ok := at[key]; ok {
			if ep > 0 && !containsInt(out[i].EpisodeNumbers, ep) {
				out[i].EpisodeNumbers = append(out[i].EpisodeNumbers, ep)
				sort.Ints(out[i].EpisodeNumbers)
			}
			continue
		}
		at[key] = len(out)
		o := QueueOut{DownloadID: Sanitize(q.DownloadID), Title: Sanitize(q.Title), SeasonNumber: q.SeasonNumber, EpisodeNumbers: []int{},
			Status: Sanitize(q.Status), State: Sanitize(q.TrackedDownloadState), TrackedStatus: Sanitize(q.TrackedDownloadStatus), Stuck: stuck(q),
			Messages: []string{}, Quality: qualityName(q.Quality), Languages: languageNames(q.Languages),
			SizeBytes: int64(q.Size), LeftBytes: int64(q.Sizeleft), ETA: sonarrTime(q.EstimatedCompletionTime),
			DownloadClient: Sanitize(q.DownloadClient), Indexer: Sanitize(q.Indexer), Protocol: Sanitize(q.Protocol),
			OutputPath: Sanitize(q.OutputPath), Error: RedactURLs(Sanitize(q.ErrorMessage))}
		if q.SeriesID != nil {
			o.SeriesID = *q.SeriesID
		}
		if q.Series != nil {
			o.SeriesTitle = Sanitize(q.Series.Title)
		}
		if ep > 0 {
			o.EpisodeNumbers = append(o.EpisodeNumbers, ep)
		}
		for _, m := range q.StatusMessages {
			for _, line := range m.Messages {
				if o.reason == "" {
					o.reason = RedactURLs(Sanitize(line))
				}
				// D19: the prefix is the release's own name when it is this item's title.
				if t := Sanitize(m.Title); t != "" && t != o.Title {
					o.Messages = append(o.Messages, RedactURLs(Sanitize(t+": "+line)))
				} else {
					o.Messages = append(o.Messages, RedactURLs(Sanitize(line)))
				}
			}
		}
		if o.TrackedStatus == "ok" {
			o.TrackedStatus = ""
		}
		if o.LeftBytes <= 0 {
			o.LeftBytes, o.ETA = 0, ""
		}
		out = append(out, o)
	}
	return out
}

func containsInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// allQueue is the queue merged to one item per download, newest first.
func (r *reads) allQueue(ctx context.Context, tool string) ([]QueueOut, error) {
	page, err := r.c.Queue(ctx)
	if err != nil {
		return nil, sonarrErr(r.log, tool, "", err)
	}
	return queueItems(page), nil
}

func (r *reads) listQueue(ctx context.Context, _ *sdk.CallToolRequest, in QueueIn) (*sdk.CallToolResult, QueueListOut, error) {
	all, err := r.allQueue(ctx, "list_queue")
	if err != nil {
		return nil, QueueListOut{}, err
	}
	out := QueueListOut{App: AppSonarr, Total: len(all), Items: []QueueOut{}}
	for _, q := range all {
		if in.StuckOnly && !q.Stuck {
			continue
		}
		if len(out.Items) == MaxQueueItems {
			break
		}
		out.Items = append(out.Items, q)
	}
	out.Count = len(out.Items)
	return nil, out, nil
}

// Limits of the stuck-import groups (design §5.2, D19).
const (
	MaxGroupDownloadIDs = MaxBatchDownloads
	MaxOverviewGroups   = 10
)

// StuckGroup is the stuck downloads that share a series and a reason.
type StuckGroup struct {
	SeriesID      int      `json:"series_id,omitempty"`
	SeriesTitle   string   `json:"series_title,omitempty" jsonschema:"untrusted text"`
	MovieID       int      `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle    string   `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	Reason        string   `json:"reason" jsonschema:"the first status message without its title prefix, or the import state; untrusted text"`
	Count         int      `json:"count" jsonschema:"downloads in the group"`
	SeasonNumbers []int    `json:"season_numbers,omitzero"`
	DownloadIDs   []string `json:"download_ids" jsonschema:"at most 20: pass them to get_import_candidates"`
	ExampleTitle  string   `json:"example_title" jsonschema:"a release name from the group; untrusted text"`
	Truncated     bool     `json:"truncated,omitempty" jsonschema:"the group has more downloads than download_ids lists"`
}

// stuckGroups groups the stuck items by series and reason, the largest
// group first (ties by series title, then reason). items is the queue in
// its own order; items that are not stuck are skipped. total is how many
// stuck downloads there are.
func stuckGroups(items []QueueOut) (groups []StuckGroup, total int) {
	type key struct {
		series int
		reason string
	}
	at := map[key]int{}
	groups = []StuckGroup{}
	for _, it := range items {
		if !it.Stuck {
			continue
		}
		total++
		reason := it.reason
		if reason == "" {
			reason = it.State
		}
		k := key{it.SeriesID, reason}
		i, ok := at[k]
		if !ok {
			i = len(groups)
			at[k] = i
			groups = append(groups, StuckGroup{SeriesID: it.SeriesID, SeriesTitle: it.SeriesTitle, Reason: reason,
				SeasonNumbers: []int{}, DownloadIDs: []string{}, ExampleTitle: it.Title})
		}
		g := &groups[i]
		g.Count++
		if it.SeasonNumber != nil && !containsInt(g.SeasonNumbers, *it.SeasonNumber) {
			g.SeasonNumbers = append(g.SeasonNumbers, *it.SeasonNumber)
		}
		if it.DownloadID != "" {
			if len(g.DownloadIDs) < MaxGroupDownloadIDs {
				g.DownloadIDs = append(g.DownloadIDs, it.DownloadID)
			} else {
				g.Truncated = true
			}
		}
	}
	for i := range groups {
		sort.Ints(groups[i].SeasonNumbers)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.SeriesTitle != b.SeriesTitle {
			return a.SeriesTitle < b.SeriesTitle
		}
		if a.Reason != b.Reason {
			return a.Reason < b.Reason
		}
		return a.SeriesID < b.SeriesID
	})
	return groups, total
}

// StuckIn is the list_stuck_imports input.
type StuckIn struct {
	AppArg
	Detail bool `json:"detail,omitempty" jsonschema:"also every stuck download, as in list_queue"`
}

// StuckOut is the list_stuck_imports output.
type StuckOut struct {
	App    string       `json:"app" jsonschema:"the app whose queue this is"`
	Total  int          `json:"total" jsonschema:"stuck downloads"`
	Count  int          `json:"count" jsonschema:"groups"`
	Groups []StuckGroup `json:"groups"`
	Items  []QueueOut   `json:"items,omitempty" jsonschema:"every stuck download, at most 200, only with detail"`
}

func (r *reads) listStuckImports(ctx context.Context, _ *sdk.CallToolRequest, in StuckIn) (*sdk.CallToolResult, StuckOut, error) {
	all, err := r.allQueue(ctx, "list_stuck_imports")
	if err != nil {
		return nil, StuckOut{}, err
	}
	out := StuckOut{App: AppSonarr}
	out.Groups, out.Total = stuckGroups(all)
	out.Count = len(out.Groups)
	if in.Detail {
		out.Items = []QueueOut{}
		for _, q := range all {
			if q.Stuck && len(out.Items) < MaxQueueItems {
				out.Items = append(out.Items, q)
			}
		}
	}
	return nil, out, nil
}

// ---- get_import_candidates ----

// CandidatesIn names one download or one folder.
type CandidatesIn struct {
	AppArg
	DownloadID string `json:"download_id,omitempty" jsonschema:"from list_queue or list_stuck_imports"`
	Folder     string `json:"folder,omitempty" jsonschema:"an absolute folder as Sonarr sees it, instead"`

	DownloadIDs []string `json:"download_ids,omitempty" jsonschema:"1 to 20 distinct ids of a list_stuck_imports group, instead"`
}

// MaxBatchDownloads is the most downloads one batch call takes (D19).
const MaxBatchDownloads = 20

// CandidateEpisode is one episode a file was matched to.
type CandidateEpisode struct {
	EpisodeID     int    `json:"episode_id"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	Title         string `json:"title" jsonschema:"untrusted text"`
	HasFile       bool   `json:"has_file" jsonschema:"the episode already has a file, so importing replaces it"`
}

// RejectionOut is why Sonarr will not import a file.
type RejectionOut struct {
	Reason string `json:"reason" jsonschema:"untrusted text"`
	Type   string `json:"type" jsonschema:"permanent (needs a correction or allow_rejected) or temporary (may clear by itself)"`
}

// CandidateOut is one file Sonarr could import.
type CandidateOut struct {
	Path              string             `json:"path" jsonschema:"untrusted text; the key manual_import takes"`
	RelativePath      string             `json:"relative_path" jsonschema:"untrusted text"`
	SizeBytes         int64              `json:"size_bytes"`
	SeriesID          int                `json:"series_id,omitempty"`
	SeriesTitle       string             `json:"series_title,omitempty" jsonschema:"untrusted text"`
	MovieID           int                `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle        string             `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	Year              int                `json:"year,omitempty" jsonschema:"radarr"`
	SeasonNumber      *int               `json:"season_number,omitempty"`
	Episodes          []CandidateEpisode `json:"episodes,omitzero"`
	Quality           string             `json:"quality"`
	Languages         []string           `json:"languages"`
	ReleaseGroup      string             `json:"release_group,omitempty" jsonschema:"untrusted text"`
	ReleaseType       string             `json:"release_type,omitempty" jsonschema:"unknown, singleEpisode, multiEpisode or seasonPack (sonarr)"`
	CustomFormatScore int                `json:"custom_format_score"`
	Rejections        []RejectionOut     `json:"rejections"`
	Importable        bool               `json:"importable" jsonschema:"no permanent rejection, and the series and episodes (sonarr) or the movie (radarr) are known"`
}

// CandidateError is why one download of a batch could not be read.
type CandidateError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// DownloadCandidates is one download of a batch answer: its files, or why
// they could not be read.
type DownloadCandidates struct {
	DownloadID string          `json:"download_id"`
	Count      *int            `json:"count,omitempty"`
	Files      *[]CandidateOut `json:"files,omitempty"`
	Error      *CandidateError `json:"error,omitempty"`
}

// CandidatesOut is the get_import_candidates output: one download or folder,
// or with download_ids, Downloads in the order asked.
type CandidatesOut struct {
	App        string               `json:"app" jsonschema:"the app that was asked"`
	DownloadID string               `json:"download_id,omitempty"`
	Folder     string               `json:"folder,omitempty"`
	Count      int                  `json:"count" jsonschema:"files, or with download_ids the number of downloads"`
	Files      *[]CandidateOut      `json:"files,omitempty"`
	Downloads  []DownloadCandidates `json:"downloads,omitempty" jsonschema:"only with download_ids"`
}

// checkDownloadIDs validates a batch of download ids: 1 to MaxBatchDownloads
// distinct ids, each within the download_id limit. what names the input in
// the message.
func checkDownloadIDs(ids []string, what string) ([]string, error) {
	if len(ids) == 0 || len(ids) > MaxBatchDownloads {
		return nil, &toolError{CodeInvalidInput, what + " is 1 to " + strconv.Itoa(MaxBatchDownloads) + " download ids."}
	}
	out := make([]string, len(ids))
	seen := map[string]bool{}
	for i, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, &toolError{CodeInvalidInput, what + " must not hold an empty download id."}
		}
		if err := checkDownloadID(id); err != nil {
			return nil, err
		}
		if seen[id] {
			return nil, &toolError{CodeInvalidInput, what + " must be distinct download ids."}
		}
		seen[id] = true
		out[i] = id
	}
	return out, nil
}

// readCandidates is one download's or folder's files.
func (r *reads) readCandidates(ctx context.Context, downloadID, folder string) ([]CandidateOut, error) {
	cs, err := r.c.ImportCandidates(ctx, downloadID, folder)
	if err != nil {
		what := "download " + Sanitize(downloadID)
		if folder != "" {
			what = "folder " + Sanitize(folder)
		}
		return nil, sonarrErr(r.log, "get_import_candidates", what, err)
	}
	files := []CandidateOut{}
	for _, c := range cs {
		files = append(files, candidate(c))
	}
	return files, nil
}

func (r *reads) getImportCandidates(ctx context.Context, _ *sdk.CallToolRequest, in CandidatesIn) (*sdk.CallToolResult, CandidatesOut, error) {
	in.DownloadID, in.Folder = strings.TrimSpace(in.DownloadID), strings.TrimSpace(in.Folder)
	if err := checkDownloadID(in.DownloadID); err != nil {
		return nil, CandidatesOut{}, err
	}
	given := 0
	for _, set := range []bool{in.DownloadID != "", in.Folder != "", in.DownloadIDs != nil} {
		if set {
			given++
		}
	}
	if given != 1 {
		return nil, CandidatesOut{}, &toolError{CodeInvalidInput, "Give exactly one of download_id, folder or download_ids."}
	}
	if in.DownloadIDs != nil {
		return r.batchCandidates(ctx, in.DownloadIDs)
	}
	if in.Folder != "" && !strings.HasPrefix(in.Folder, "/") && !isWindowsPath(in.Folder) {
		return nil, CandidatesOut{}, &toolError{CodeInvalidInput, "folder must be an absolute path as Sonarr sees it."}
	}
	files, err := r.readCandidates(ctx, in.DownloadID, in.Folder)
	if err != nil {
		return nil, CandidatesOut{}, err
	}
	return nil, CandidatesOut{App: AppSonarr, DownloadID: Sanitize(in.DownloadID), Folder: Sanitize(in.Folder), Files: &files, Count: len(files)}, nil
}

// batchCandidates reads several downloads, FanOutLimit at a time (D19). A
// download that cannot be read is an entry with its error; the call
// succeeds.
func (r *reads) batchCandidates(ctx context.Context, ids []string) (*sdk.CallToolResult, CandidatesOut, error) {
	ids, err := checkDownloadIDs(ids, "download_ids")
	if err != nil {
		return nil, CandidatesOut{}, err
	}
	downloads := make([]DownloadCandidates, len(ids))
	forEachLimit(len(ids), FanOutLimit, func(i int) {
		d := DownloadCandidates{DownloadID: Sanitize(ids[i])}
		files, err := r.readCandidates(ctx, ids[i], "")
		if err != nil {
			var te *toolError
			if !errors.As(err, &te) {
				te = &toolError{CodeInternal, "Internal error."}
			}
			d.Error = &CandidateError{Code: te.Code, Message: te.Message}
		} else {
			n := len(files)
			d.Count, d.Files = &n, &files
		}
		downloads[i] = d
	})
	// Every download failing the same way is the call's failure (Sonarr
	// being down above all), not a list of identical entries.
	same := true
	for _, d := range downloads {
		if d.Error == nil || d.Error.Code != downloads[0].Error.Code {
			same = false
			break
		}
	}
	if same {
		return nil, CandidatesOut{}, &toolError{downloads[0].Error.Code, downloads[0].Error.Message}
	}
	return nil, CandidatesOut{App: AppSonarr, Count: len(downloads), Downloads: downloads}, nil
}

func isWindowsPath(p string) bool {
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') || strings.HasPrefix(p, `\\`)
}

func candidate(c sonarr.ImportCandidate) CandidateOut {
	o := CandidateOut{Path: Sanitize(c.Path), RelativePath: Sanitize(c.RelativePath), SizeBytes: c.Size, SeasonNumber: c.SeasonNumber,
		Episodes: []CandidateEpisode{}, Quality: qualityName(c.Quality), Languages: languageNames(c.Languages),
		ReleaseGroup: Sanitize(c.ReleaseGroup), ReleaseType: Sanitize(c.ReleaseType), CustomFormatScore: c.CustomFormatScore,
		Rejections: []RejectionOut{}}
	if c.Series != nil {
		o.SeriesID, o.SeriesTitle = c.Series.ID, Sanitize(c.Series.Title)
	} else if c.SeriesID > 0 {
		o.SeriesID = c.SeriesID
	}
	for _, e := range c.Episodes {
		o.Episodes = append(o.Episodes, CandidateEpisode{EpisodeID: e.ID, SeasonNumber: e.SeasonNumber, EpisodeNumber: e.EpisodeNumber,
			Title: Sanitize(e.Title), HasFile: e.HasFile})
	}
	permanent := false
	for _, rj := range c.Rejections {
		t := strings.ToLower(rj.Type)
		permanent = permanent || t != "temporary"
		o.Rejections = append(o.Rejections, RejectionOut{Reason: Sanitize(rj.Reason), Type: Sanitize(t)})
	}
	o.Importable = !permanent && o.SeriesID > 0 && len(o.Episodes) > 0
	return o
}

// ---- get_command ----

// CommandIn is the get_command input.
type CommandIn struct {
	AppArg
	CommandID int `json:"command_id,omitempty" jsonschema:"from run_command or manual_import; omit to list queued and running commands"`
}

// CommandOut is one Sonarr command.
type CommandOut struct {
	CommandID       int      `json:"command_id"`
	Name            string   `json:"name"`
	Status          string   `json:"status" jsonschema:"queued, started, completed, failed, aborted, cancelled or orphaned"`
	Result          string   `json:"result" jsonschema:"unknown, successful or unsuccessful"`
	Queued          string   `json:"queued,omitempty"`
	Started         string   `json:"started,omitempty"`
	Ended           string   `json:"ended,omitempty"`
	DurationSeconds *float64 `json:"duration_seconds,omitempty"`
	Message         string   `json:"message,omitempty" jsonschema:"untrusted text"`
}

// CommandsOut is the get_command output: one command, or the queued and
// running ones.
type CommandsOut struct {
	App      string       `json:"app" jsonschema:"the app these commands run in; command ids are per app"`
	Count    int          `json:"count"`
	Commands []CommandOut `json:"commands"`
}

func commandOut(c sonarr.Command) CommandOut {
	name := c.Name
	if name == "" {
		name = c.CommandName
	}
	return CommandOut{CommandID: c.ID, Name: Sanitize(name), Status: Sanitize(c.Status), Result: Sanitize(c.Result),
		Queued: sonarrTime(c.Queued), Started: sonarrTime(c.Started), Ended: sonarrTime(c.Ended),
		DurationSeconds: durationSeconds(c.Duration), Message: RedactURLs(Sanitize(c.Message))}
}

// durationSeconds reads a .NET TimeSpan ("[d.]hh:mm:ss[.fffffff]").
func durationSeconds(s string) *float64 {
	if s == "" {
		return nil
	}
	days := 0.0
	if i := strings.IndexByte(s, '.'); i >= 0 && i < strings.IndexByte(s, ':') {
		d, err := strconv.ParseFloat(s[:i], 64)
		if err != nil {
			return nil
		}
		days, s = d, s[i+1:]
	}
	p := strings.Split(s, ":")
	if len(p) != 3 {
		return nil
	}
	h, e1 := strconv.ParseFloat(p[0], 64)
	m, e2 := strconv.ParseFloat(p[1], 64)
	sec, e3 := strconv.ParseFloat(p[2], 64)
	if e1 != nil || e2 != nil || e3 != nil {
		return nil
	}
	v := round1(days*86400 + h*3600 + m*60 + sec)
	return &v
}

// activeCommands are the queued and started commands.
func activeCommands(cs []sonarr.Command) []CommandOut {
	out := []CommandOut{}
	for _, c := range cs {
		if c.Status == "queued" || c.Status == "started" {
			out = append(out, commandOut(c))
		}
	}
	return out
}

func (r *reads) getCommand(ctx context.Context, _ *sdk.CallToolRequest, in CommandIn) (*sdk.CallToolResult, CommandsOut, error) {
	out := CommandsOut{App: AppSonarr, Commands: []CommandOut{}}
	if in.CommandID < 0 {
		return nil, out, &toolError{CodeInvalidInput, "command_id must be a positive command id."}
	}
	if in.CommandID > 0 {
		c, err := r.c.CommandByID(ctx, in.CommandID)
		if err != nil {
			return nil, CommandsOut{}, sonarrErr(r.log, "get_command", "command "+strconv.Itoa(in.CommandID), err)
		}
		out.Commands = append(out.Commands, commandOut(c))
	} else {
		cs, err := r.c.Commands(ctx)
		if err != nil {
			return nil, CommandsOut{}, sonarrErr(r.log, "get_command", "", err)
		}
		out.Commands = activeCommands(cs)
	}
	out.Count = len(out.Commands)
	return nil, out, nil
}

// ---- registration ----

func (r *reads) register(s *sdk.Server) {
	f := false
	ro := func(title string) *sdk.ToolAnnotations {
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &f}
	}
	a, untrusted := r.apps, r.apps.untrusted()
	title := a.text("Sonarr overview", "Overview")
	sdk.AddTool(s, &sdk.Tool{Name: "get_overview", Title: title, OutputSchema: a.overviewSchema(),
		Description: a.text(overviewDescription, overviewDescriptionMulti) + untrusted, Annotations: ro(title)}, r.getOverview)
	if a.has(AppSonarr) {
		r.registerSeries(s, ro)
	}
	title = a.text("Get Sonarr health", "Get an app's health")
	addShared(r.apps, s, &sdk.Tool{Name: "get_health", Title: title,
		Description: a.text("Sonarr's version and every health issue (error first); download clients, indexers, import lists and notifications with the issues that name each; root folders and disk space. A failing indexer or client shows up as an issue. A part that could not be read is named in errors. If sonarr.reachable is false the rest is empty. ",
			"One app's version and every health issue (error first); download clients, indexers, import lists and notifications with the issues that name each; root folders and disk space. A failing indexer or client shows up as an issue. A part that could not be read is named in errors. If the app's reachable is false the rest is empty. ") + untrusted,
		Annotations: ro(title)}, map[string]handler[AppIn, HealthOut]{AppSonarr: r.getHealth, AppRadarr: r.radarrHealth, AppBazarr: r.bz.health, AppProfilarr: r.pf.health, AppProwlarr: r.pw.health})
	addShared(r.apps, s, &sdk.Tool{Name: "get_quality_profiles", Title: "Get quality profiles",
		Description: a.text("Quality profiles (allowed qualities lowest first, cutoff, whether upgrades are allowed, custom format scores) and "+
			"quality definitions (size limits in MB per minute of runtime). add_series takes a profile by name or id.",
			"One app's quality profiles (allowed qualities lowest first, cutoff, whether upgrades are allowed, custom format scores; Radarr adds the wanted language) and "+
				"quality definitions (size limits in MB per minute of runtime). Profile ids differ per app. add_series takes a Sonarr profile by name or id."),
		Annotations: ro("Get quality profiles")}, map[string]handler[AppIn, ProfilesOut]{AppSonarr: r.getQualityProfiles, AppRadarr: r.radarrQualityProfiles})
	addShared(r.apps, s, &sdk.Tool{Name: "list_queue", Title: "List the download queue",
		Description: a.text("The download queue, newest first, at most 200, one item per download (a season pack lists its episode numbers). stuck: true means Sonarr will not import it by itself; stuck_only keeps those. ",
			"One app's download queue, newest first, at most 200, one item per download (a Sonarr season pack lists its episode numbers). stuck: true means the app will not import it by itself; stuck_only keeps those. ") + untrusted,
		Annotations: ro("List the download queue")}, map[string]handler[QueueIn, QueueListOut]{AppSonarr: r.listQueue, AppRadarr: r.radarrQueue})
	addShared(r.apps, s, &sdk.Tool{Name: "list_stuck_imports", Title: "List stuck imports",
		Description: a.text("Downloads Sonarr will not import by itself, grouped by series and reason, each group with its download_ids (at most 20). To fix a group: get_import_candidates with its download_ids, then manual_import with downloads (preview first). detail adds every download as in list_queue. ",
			"Downloads the app will not import by itself, grouped by series or movie and reason, each group with its download_ids (at most 20). Next: get_import_candidates with a group's download_ids; for Sonarr, then manual_import with downloads (preview first). detail adds every download as in list_queue. ") + untrusted,
		Annotations: ro("List stuck imports")}, map[string]handler[StuckIn, StuckOut]{AppSonarr: r.listStuckImports, AppRadarr: r.radarrStuckImports})
	addShared(r.apps, s, &sdk.Tool{Name: "get_import_candidates", Title: "Get import candidates",
		Description: a.text("What Sonarr would import from a download (download_id), several downloads (download_ids, 1 to 20, from a list_stuck_imports group) or a folder: each video file with what Sonarr matched and the rejections that stop it. importable means nothing permanent blocks it; has_file means importing replaces a file. ",
			"What the app would import from a download (download_id), several downloads (download_ids, 1 to 20, from a list_stuck_imports group) or a folder: each video file with what the app matched (a series and episodes, or a movie) and the rejections that stop it. importable means nothing permanent blocks it; has_file means importing replaces a file. ") + untrusted,
		Annotations: ro("Get import candidates")}, map[string]handler[CandidatesIn, CandidatesOut]{AppSonarr: r.getImportCandidates, AppRadarr: r.radarrImportCandidates})
	title = a.text("Get a Sonarr command", "Get a command")
	addShared(r.apps, s, &sdk.Tool{Name: "get_command", Title: title,
		Description: a.text("One Sonarr command by command_id (from run_command or manual_import while it still runs): status, result, times and message. Without command_id: every queued or running command. ",
			"One of the app's commands by command_id (from run_command or manual_import while it still runs): status, result, times and message. Without command_id: every queued or running command. Command ids are per app. ") + untrusted,
		Annotations: &sdk.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: &f}}, map[string]handler[CommandIn, CommandsOut]{AppSonarr: r.getCommand, AppRadarr: r.radarrCommand, AppProwlarr: r.pw.command})
	r.registerRelease2(s)
}

// registerSeries registers Sonarr's own read tools (design §5.2).
func (r *reads) registerSeries(s *sdk.Server, ro func(string) *sdk.ToolAnnotations) {
	sdk.AddTool(s, &sdk.Tool{Name: "list_series", Title: "List series",
		Description: "The TV library, sorted by title. Compact rows by default; detail adds tvdb id, type, network, quality profile, path and episode counts. limit 1 to 500 (default 200); when truncated, narrow with query (title or alternate title). Tools that act on a series take its id from here. " + untrustedShort,
		Annotations: ro("List series")}, r.listSeries)
	sdk.AddTool(s, &sdk.Tool{Name: "get_series", Title: "Get one series",
		Description: "One series in full: the list_series detail fields plus overview, root folder, genres and every season (0 is specials) with its monitored flag, counts and size. " + untrustedShort,
		Annotations: ro("Get one series")}, r.getSeries)
	sdk.AddTool(s, &sdk.Tool{Name: "lookup_series", Title: "Look up a series to add",
		Description: "Search Sonarr's metadata source (TVDB) by title, or by tvdb:<id> (fast). At most 20 results, with the tvdb_id add_series takes and whether each is already in the library. A title search can take 20 seconds; on lookup_unavailable try again in a minute or use tvdb:<id>. " + untrustedShort,
		Annotations: &sdk.ToolAnnotations{Title: "Look up a series to add", ReadOnlyHint: true, IdempotentHint: true}}, r.lookupSeries)
}
