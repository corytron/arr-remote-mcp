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

	"github.com/corytron/sonarr-remote-mcp/internal/sonarr"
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
	c   *sonarr.Client
	log *slog.Logger
}

// sonarrErr maps a Sonarr client error to a tool error; the detail goes to
// the log only (design §4, §5.4). what names the thing a 404 means is
// missing, e.g. "series 12".
func sonarrErr(log *slog.Logger, tool, what string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &toolError{CodeSonarrUnreachable, "Sonarr did not answer in time."}
	}
	log.Warn("sonarr call failed", "tool", tool, "err", err)
	switch sonarr.KindOf(err) {
	case sonarr.KindUnreachable:
		return &toolError{CodeSonarrUnreachable, "Sonarr is unreachable."}
	case sonarr.KindUnauthorized:
		return &toolError{CodeSonarrUnauthorized, "Sonarr refused the server's API key."}
	case sonarr.KindNotFound:
		if what != "" {
			return &toolError{CodeNotFound, "Sonarr has no " + what + "."}
		}
		return &toolError{CodeNotFound, "Sonarr has no such item."}
	case sonarr.KindRejected:
		var se *sonarr.Error
		if errors.As(err, &se) && len(se.Messages) > 0 {
			return &toolError{CodeSonarrRejected, "Sonarr refused: " + Sanitize(strings.Join(se.Messages, "; "))}
		}
		return &toolError{CodeSonarrRejected, "Sonarr refused the request."}
	case "":
		return &toolError{CodeInternal, "Internal error."}
	}
	return &toolError{CodeSonarrError, "Sonarr returned an error."}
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

// ListSeriesIn is the list_series input.
type ListSeriesIn struct {
	Query string `json:"query,omitempty" jsonschema:"keep series whose title or an alternate title contains this text, case-insensitive; omit for the whole library"`
}

// ListSeriesOut is the list_series output.
type ListSeriesOut struct {
	Count  int             `json:"count"`
	Series []SeriesSummary `json:"series"`
}

func (r *reads) listSeries(ctx context.Context, _ *sdk.CallToolRequest, in ListSeriesIn) (*sdk.CallToolResult, ListSeriesOut, error) {
	all, err := r.c.AllSeries(ctx)
	if err != nil {
		return nil, ListSeriesOut{}, sonarrErr(r.log, "list_series", "", err)
	}
	ps, err := r.c.QualityProfiles(ctx)
	if err != nil {
		return nil, ListSeriesOut{}, sonarrErr(r.log, "list_series", "", err)
	}
	profiles := profileNames(ps)
	q := strings.ToLower(strings.TrimSpace(in.Query))
	sort.SliceStable(all, func(i, j int) bool { return sortKey(all[i]) < sortKey(all[j]) })
	out := ListSeriesOut{Series: []SeriesSummary{}}
	for _, s := range all {
		if q != "" && !titleMatches(s, q) {
			continue
		}
		out.Series = append(out.Series, summary(s, profiles))
	}
	out.Count = len(out.Series)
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
	s, err := r.c.SeriesByID(ctx, in.SeriesID)
	if err != nil {
		return nil, GetSeriesOut{}, sonarrErr(r.log, "get_series", "series "+strconv.Itoa(in.SeriesID), err)
	}
	ps, err := r.c.QualityProfiles(ctx)
	if err != nil {
		return nil, GetSeriesOut{}, sonarrErr(r.log, "get_series", "", err)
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

// SonarrInfo is get_health's view of Sonarr itself.
type SonarrInfo struct {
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
	Sonarr          SonarrInfo      `json:"sonarr"`
	Issues          []HealthIssue   `json:"issues"`
	DownloadClients []ProviderOut   `json:"download_clients"`
	Indexers        []ProviderOut   `json:"indexers"`
	ImportLists     []ProviderOut   `json:"import_lists"`
	Notifications   []ProviderOut   `json:"notifications"`
	RootFolders     []RootFolderOut `json:"root_folders"`
	Disks           []DiskOut       `json:"disks"`
	Counts          HealthCounts    `json:"counts"`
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

func (r *reads) getHealth(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, HealthOut, error) {
	out := emptyHealth()
	st, err := r.c.SystemStatus(ctx)
	if err != nil {
		k := sonarr.KindOf(err)
		if k == "" || k == sonarr.KindNotFound || k == sonarr.KindRejected {
			k = sonarr.KindBadResponse
		}
		r.log.Warn("sonarr call failed", "tool", "get_health", "err", err)
		out.Sonarr.Error = string(k)
		return nil, out, nil
	}
	out.Sonarr = SonarrInfo{Reachable: true, Version: Sanitize(st.Version), Branch: Sanitize(st.Branch), OS: Sanitize(st.OSName),
		Docker: st.IsDocker, StartTime: sonarrTime(st.StartTime)}
	fail := func(err error) (*sdk.CallToolResult, HealthOut, error) {
		return nil, HealthOut{}, sonarrErr(r.log, "get_health", "", err)
	}
	hs, err := r.c.Health(ctx)
	if err != nil {
		return fail(err)
	}
	for _, h := range hs {
		t := strings.ToLower(h.Type)
		if _, ok := issueRank[t]; !ok {
			continue // "ok"
		}
		out.Issues = append(out.Issues, HealthIssue{Source: Sanitize(h.Source), Type: t, Message: Sanitize(h.Message), WikiURL: Sanitize(h.WikiURL)})
		switch t {
		case "error":
			out.Counts.Error++
		case "warning":
			out.Counts.Warning++
		default:
			out.Counts.Notice++
		}
	}
	sort.SliceStable(out.Issues, func(i, j int) bool { return issueRank[out.Issues[i].Type] < issueRank[out.Issues[j].Type] })
	for _, kind := range []string{sonarr.DownloadClients, sonarr.Indexers, sonarr.ImportLists, sonarr.Notifications} {
		ps, err := r.c.Providers(ctx, kind)
		if err != nil {
			return fail(err)
		}
		list := []ProviderOut{}
		for _, p := range ps {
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
	rfs, err := r.c.RootFolders(ctx)
	if err != nil {
		return fail(err)
	}
	for _, f := range rfs {
		out.RootFolders = append(out.RootFolders, RootFolderOut{Path: Sanitize(f.Path), Accessible: f.Accessible, FreeBytes: f.FreeSpace,
			TotalBytes: f.TotalSpace, UnmappedFolderCount: len(f.UnmappedFolders)})
	}
	ds, err := r.c.DiskSpace(ctx)
	if err != nil {
		return fail(err)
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
	Profiles    []ProfileOut    `json:"profiles"`
	Definitions []DefinitionOut `json:"definitions"`
}

func (r *reads) getQualityProfiles(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, ProfilesOut, error) {
	ps, err := r.c.QualityProfiles(ctx)
	if err != nil {
		return nil, ProfilesOut{}, sonarrErr(r.log, "get_quality_profiles", "", err)
	}
	ds, err := r.c.QualityDefinitions(ctx)
	if err != nil {
		return nil, ProfilesOut{}, sonarrErr(r.log, "get_quality_profiles", "", err)
	}
	out := ProfilesOut{Profiles: []ProfileOut{}, Definitions: []DefinitionOut{}}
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
	EpisodeNumbers []int    `json:"episode_numbers"`
	Status         string   `json:"status" jsonschema:"the download client's status, e.g. downloading, completed, delay, failed"`
	State          string   `json:"state,omitempty" jsonschema:"Sonarr's import state: downloading, importBlocked, importPending, importing, imported, failedPending, failed or ignored"`
	TrackedStatus  string   `json:"tracked_status,omitempty" jsonschema:"ok, warning or error"`
	Stuck          bool     `json:"stuck" jsonschema:"Sonarr will not import it without help"`
	Messages       []string `json:"messages" jsonschema:"\"<title>: <message>\" lines; untrusted text"`
	Quality        string   `json:"quality"`
	Languages      []string `json:"languages"`
	SizeBytes      int64    `json:"size_bytes"`
	LeftBytes      int64    `json:"left_bytes"`
	ETA            string   `json:"eta,omitempty"`
	DownloadClient string   `json:"download_client,omitempty" jsonschema:"untrusted text"`
	Indexer        string   `json:"indexer,omitempty" jsonschema:"untrusted text"`
	Protocol       string   `json:"protocol"`
	OutputPath     string   `json:"output_path,omitempty" jsonschema:"untrusted text"`
	Error          string   `json:"error,omitempty" jsonschema:"untrusted text"`
}

// QueueIn is the list_queue input.
type QueueIn struct {
	StuckOnly bool `json:"stuck_only,omitempty" jsonschema:"keep only downloads Sonarr will not import by itself"`
}

// QueueListOut is the list_queue and list_stuck_imports output.
type QueueListOut struct {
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
				if t := Sanitize(m.Title); t != "" {
					o.Messages = append(o.Messages, RedactURLs(Sanitize(t+": "+line)))
				} else {
					o.Messages = append(o.Messages, RedactURLs(Sanitize(line)))
				}
			}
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

func (r *reads) queue(ctx context.Context, tool string, stuckOnly bool) (QueueListOut, error) {
	page, err := r.c.Queue(ctx)
	if err != nil {
		return QueueListOut{}, sonarrErr(r.log, tool, "", err)
	}
	all := queueItems(page)
	out := QueueListOut{Total: len(all), Items: []QueueOut{}}
	for _, q := range all {
		if stuckOnly && !q.Stuck {
			continue
		}
		if len(out.Items) == MaxQueueItems {
			break
		}
		out.Items = append(out.Items, q)
	}
	out.Count = len(out.Items)
	return out, nil
}

func (r *reads) listQueue(ctx context.Context, _ *sdk.CallToolRequest, in QueueIn) (*sdk.CallToolResult, QueueListOut, error) {
	out, err := r.queue(ctx, "list_queue", in.StuckOnly)
	return nil, out, err
}

func (r *reads) listStuckImports(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, QueueListOut, error) {
	out, err := r.queue(ctx, "list_stuck_imports", true)
	return nil, out, err
}

// ---- get_import_candidates ----

// CandidatesIn names one download or one folder.
type CandidatesIn struct {
	DownloadID string `json:"download_id,omitempty" jsonschema:"a download_id from list_queue or list_stuck_imports"`
	Folder     string `json:"folder,omitempty" jsonschema:"an absolute folder path as Sonarr sees it, instead of a download_id"`
}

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
	SeasonNumber      *int               `json:"season_number,omitempty"`
	Episodes          []CandidateEpisode `json:"episodes"`
	Quality           string             `json:"quality"`
	Languages         []string           `json:"languages"`
	ReleaseGroup      string             `json:"release_group,omitempty" jsonschema:"untrusted text"`
	ReleaseType       string             `json:"release_type" jsonschema:"unknown, singleEpisode, multiEpisode or seasonPack"`
	CustomFormatScore int                `json:"custom_format_score"`
	Rejections        []RejectionOut     `json:"rejections"`
	Importable        bool               `json:"importable" jsonschema:"no permanent rejection, and series and episodes are known"`
}

// CandidatesOut is the get_import_candidates output.
type CandidatesOut struct {
	DownloadID string         `json:"download_id,omitempty"`
	Folder     string         `json:"folder,omitempty"`
	Count      int            `json:"count"`
	Files      []CandidateOut `json:"files"`
}

func (r *reads) getImportCandidates(ctx context.Context, _ *sdk.CallToolRequest, in CandidatesIn) (*sdk.CallToolResult, CandidatesOut, error) {
	in.DownloadID, in.Folder = strings.TrimSpace(in.DownloadID), strings.TrimSpace(in.Folder)
	if err := checkDownloadID(in.DownloadID); err != nil {
		return nil, CandidatesOut{}, err
	}
	if (in.DownloadID == "") == (in.Folder == "") {
		return nil, CandidatesOut{}, &toolError{CodeInvalidInput, "Give exactly one of download_id or folder."}
	}
	if in.Folder != "" && !strings.HasPrefix(in.Folder, "/") && !isWindowsPath(in.Folder) {
		return nil, CandidatesOut{}, &toolError{CodeInvalidInput, "folder must be an absolute path as Sonarr sees it."}
	}
	cs, err := r.c.ImportCandidates(ctx, in.DownloadID, in.Folder)
	if err != nil {
		what := "download " + Sanitize(in.DownloadID)
		if in.Folder != "" {
			what = "folder " + Sanitize(in.Folder)
		}
		return nil, CandidatesOut{}, sonarrErr(r.log, "get_import_candidates", what, err)
	}
	out := CandidatesOut{DownloadID: Sanitize(in.DownloadID), Folder: Sanitize(in.Folder), Files: []CandidateOut{}}
	for _, c := range cs {
		out.Files = append(out.Files, candidate(c))
	}
	out.Count = len(out.Files)
	return nil, out, nil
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
	CommandID int `json:"command_id,omitempty" jsonschema:"a command_id from run_command or manual_import; omit to list queued and running commands"`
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
		DurationSeconds: durationSeconds(c.Duration), Message: Sanitize(c.Message)}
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

func (r *reads) getCommand(ctx context.Context, _ *sdk.CallToolRequest, in CommandIn) (*sdk.CallToolResult, CommandsOut, error) {
	out := CommandsOut{Commands: []CommandOut{}}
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
		for _, c := range cs {
			if c.Status == "queued" || c.Status == "started" {
				out.Commands = append(out.Commands, commandOut(c))
			}
		}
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
	sdk.AddTool(s, &sdk.Tool{Name: "list_series", Title: "List series",
		Description: "The Sonarr TV library, sorted by title: each series with its id, status, quality profile, path, episode and file counts, " +
			"percent complete, size on disk and next and previous airing. No seasons: use get_series for one series' seasons. " +
			"query keeps titles (or alternate titles) containing the text. Every tool that acts on a series takes its numeric series_id from here. " + untrustedNote,
		Annotations: ro("List series")}, r.listSeries)
	sdk.AddTool(s, &sdk.Tool{Name: "get_series", Title: "Get one series",
		Description: "One series in full: the list_series fields plus overview, root folder, genres, release groups and every season " +
			"(season 0 is specials) with its monitored flag, episode and file counts, percent complete and size. " + untrustedNote,
		Annotations: ro("Get one series")}, r.getSeries)
	sdk.AddTool(s, &sdk.Tool{Name: "lookup_series", Title: "Look up a series to add",
		Description: "Search Sonarr's metadata source (TVDB) for a series by title, or by tvdb:<id>. At most 20 results, each with its tvdb_id " +
			"(what add_series takes), year, status, network, season count and overview, and whether it is already in the library " +
			"(then with its series_id). Searches the internet through Sonarr, so it can take a few seconds. " + untrustedNote,
		Annotations: &sdk.ToolAnnotations{Title: "Look up a series to add", ReadOnlyHint: true, IdempotentHint: true}}, r.lookupSeries)
	sdk.AddTool(s, &sdk.Tool{Name: "get_health", Title: "Get Sonarr health",
		Description: "Whether Sonarr is reachable and its version; every health issue Sonarr reports (error first); the download clients, " +
			"indexers, import lists and notifications with whether each is enabled and the health issues that name it; root folders with " +
			"free space and unmapped folders; and disk space per mount. Sonarr has no per-provider status, so a failing indexer or client " +
			"shows up as an issue. If sonarr.reachable is false the rest is empty. " + untrustedNote,
		Annotations: ro("Get Sonarr health")}, r.getHealth)
	sdk.AddTool(s, &sdk.Tool{Name: "get_quality_profiles", Title: "Get quality profiles",
		Description: "Quality profiles (allowed qualities lowest first, cutoff, whether upgrades are allowed, custom format scores) and " +
			"quality definitions (size limits in MB per minute of runtime). add_series takes a profile by name or id.",
		Annotations: ro("Get quality profiles")}, r.getQualityProfiles)
	sdk.AddTool(s, &sdk.Tool{Name: "list_queue", Title: "List the download queue",
		Description: "Sonarr's download queue, newest first, at most 200: one item per download (a season pack lists its episode numbers), " +
			"with its download_id, series, status, Sonarr's import state, size and bytes left, ETA, client, indexer and the status messages. " +
			"stuck is true when Sonarr will not import it by itself (import blocked or pending with a warning, or a failed download waiting " +
			"for action); stuck_only keeps those. " + untrustedNote,
		Annotations: ro("List the download queue")}, r.listQueue)
	sdk.AddTool(s, &sdk.Tool{Name: "list_stuck_imports", Title: "List stuck imports",
		Description: "Downloads Sonarr will not import by itself, with the reason in messages (for example \"matched to series by ID\", " +
			"\"Unknown Series\", \"Sample\", \"Not an upgrade\"). The same items as list_queue with stuck_only. To fix one: " +
			"get_import_candidates with its download_id shows each file, what Sonarr matched and why it rejects it; then manual_import " +
			"with corrections imports it (preview first). " + untrustedNote,
		Annotations: ro("List stuck imports")}, r.listStuckImports)
	sdk.AddTool(s, &sdk.Tool{Name: "get_import_candidates", Title: "Get import candidates",
		Description: "What Sonarr would import from one download (download_id from list_stuck_imports) or one folder: each video file with " +
			"the series, season and episodes Sonarr matched (has_file means importing replaces an existing file), quality, languages, " +
			"release group, and the rejections that stop the import. importable is true when nothing permanent blocks it. Files already " +
			"imported are left out. Sonarr scans the folder, so this can take several seconds. " + untrustedNote,
		Annotations: ro("Get import candidates")}, r.getImportCandidates)
	sdk.AddTool(s, &sdk.Tool{Name: "get_command", Title: "Get a Sonarr command",
		Description: "One Sonarr command by command_id (as run_command or manual_import return it while it is still running): its status, " +
			"result, times and message. Without command_id: every queued or running command. " + untrustedNote,
		Annotations: &sdk.ToolAnnotations{Title: "Get a Sonarr command", ReadOnlyHint: true, OpenWorldHint: &f}}, r.getCommand)
	r.registerRelease2(s)
}
