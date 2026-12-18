package mcp

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Release 2 read tools (design §5.2, D16, D17).

// Limits of the release 2 reads.
const (
	MaxCalendarEpisodes = 200
	MaxCalendarDays     = 31
	MaxPage             = 10000 // page*limit must fit Sonarr's int32 offset
	DefaultPageLimit    = 25
	MaxPageLimit        = 50
	MaxParseTitle       = 500
	MaxDownloadID       = 200
)

// MaxEpisodes caps get_episodes (D16): past it the client passes
// season_number. A variable so tests can lower it.
var MaxEpisodes = 500

// checkDownloadID bounds a download_id input, in characters (#42).
func checkDownloadID(id string) error {
	if utf8.RuneCountInString(id) > MaxDownloadID {
		return &toolError{CodeInvalidInput, "download_id is at most 200 characters: take it from list_queue or list_stuck_imports."}
	}
	return nil
}

// checkSeriesFilter turns an empty page for a series filter into
// unknown_series when the series does not exist: Sonarr answers an unknown
// id with an empty page (design §5.4, #42).
func (r *reads) checkSeriesFilter(ctx context.Context, tool string, seriesID, total int) error {
	if seriesID <= 0 || total > 0 {
		return nil
	}
	if _, err := r.c.SeriesByID(ctx, seriesID); err != nil {
		if sonarr.KindOf(err) == sonarr.KindNotFound {
			return &toolError{CodeUnknownSeries, "No series has series_id " + strconv.Itoa(seriesID) + "."}
		}
		return sonarrErr(r.log, tool, "", err)
	}
	return nil
}

// pageArgs checks page and limit and applies the defaults.
func pageArgs(page, limit int) (int, int, error) {
	if page < 0 {
		return 0, 0, &toolError{CodeInvalidInput, "page starts at 1."}
	}
	if page == 0 {
		page = 1
	}
	if page > MaxPage {
		return 0, 0, &toolError{CodeInvalidInput, "page is at most " + strconv.Itoa(MaxPage) + "."}
	}
	if limit < 0 || limit > MaxPageLimit {
		return 0, 0, &toolError{CodeInvalidInput, "limit must be 1 to " + strconv.Itoa(MaxPageLimit) + "."}
	}
	if limit == 0 {
		limit = DefaultPageLimit
	}
	return page, limit, nil
}

func seriesTitleOf(r *sonarr.SeriesRef) string {
	if r == nil {
		return ""
	}
	return Sanitize(r.Title)
}

// ---- get_calendar ----

// CalendarIn is the get_calendar input.
type CalendarIn struct {
	AppArg
	Start              string `json:"start,omitempty" jsonschema:"RFC 3339 time or date (UTC); default today 00:00 UTC"`
	End                string `json:"end,omitempty" jsonschema:"RFC 3339 time or date (a date means the end of that day); default 7 days after start"`
	IncludeUnmonitored bool   `json:"include_unmonitored,omitempty" jsonschema:"default false"`
}

// CalendarEpisode is one episode of get_calendar.
type CalendarEpisode struct {
	EpisodeID     int    `json:"episode_id"`
	SeriesID      int    `json:"series_id"`
	SeriesTitle   string `json:"series_title" jsonschema:"untrusted text"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	Title         string `json:"title" jsonschema:"untrusted text"`
	AirDateUTC    string `json:"air_date_utc"`
	Monitored     bool   `json:"monitored"`
	HasFile       bool   `json:"has_file"`
	Quality       string `json:"quality,omitempty" jsonschema:"the file's quality, when it has a file"`
}

// CalendarMovie is one release date of a movie in get_calendar (radarr).
type CalendarMovie struct {
	MovieID             int    `json:"movie_id"`
	Title               string `json:"title" jsonschema:"untrusted text"`
	Year                int    `json:"year"`
	Date                string `json:"date" jsonschema:"the release date that falls in the window"`
	DateKind            string `json:"date_kind" jsonschema:"cinema, digital or physical"`
	Monitored           bool   `json:"monitored"`
	HasFile             bool   `json:"has_file"`
	Status              string `json:"status" jsonschema:"tba, announced, inCinemas, released or deleted"`
	MinimumAvailability string `json:"minimum_availability" jsonschema:"when Radarr starts to want it: tba, announced, inCinemas or released"`
	IsAvailable         bool   `json:"is_available" jsonschema:"whether the minimum availability has been reached"`
}

// CalendarOut is the get_calendar output.
type CalendarOut struct {
	App       string            `json:"app" jsonschema:"the app whose calendar this is"`
	Start     string            `json:"start"`
	End       string            `json:"end"`
	Count     int               `json:"count"`
	Truncated bool              `json:"truncated" jsonschema:"true when more than 200 rows fall in the window: narrow it"`
	Episodes  []CalendarEpisode `json:"episodes,omitzero" jsonschema:"app sonarr"`
	Movies    []CalendarMovie   `json:"movies,omitzero" jsonschema:"app radarr: one row per movie and release date in the window"`
}

// parseWhen reads an RFC 3339 time or a UTC date; endOfDay makes a date mean
// the end of that day.
func parseWhen(s string, endOfDay bool) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, err
	}
	if endOfDay {
		t = t.AddDate(0, 0, 1)
	}
	return t.UTC(), nil
}

// calendarEpisodes shapes /calendar's episodes (the unmonitored ones only
// when asked for), soonest first.
func calendarEpisodes(eps []sonarr.FullEpisode, includeUnmonitored bool) []CalendarEpisode {
	out := []CalendarEpisode{}
	for _, e := range eps {
		if !e.Monitored && !includeUnmonitored {
			continue
		}
		ce := CalendarEpisode{EpisodeID: e.ID, SeriesID: e.SeriesID, SeriesTitle: seriesTitleOf(e.Series), SeasonNumber: e.SeasonNumber,
			EpisodeNumber: e.EpisodeNumber, Title: Sanitize(e.Title), AirDateUTC: sonarrTime(e.AirDateUtc), Monitored: e.Monitored, HasFile: e.HasFile}
		if e.HasFile && e.EpisodeFile != nil {
			ce.Quality = qualityName(e.EpisodeFile.Quality)
		}
		out = append(out, ce)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.AirDateUTC != b.AirDateUTC {
			return a.AirDateUTC < b.AirDateUTC
		}
		if a.SeriesTitle != b.SeriesTitle {
			return a.SeriesTitle < b.SeriesTitle
		}
		return a.EpisodeID < b.EpisodeID
	})
	return out
}

func (r *reads) getCalendar(ctx context.Context, _ *sdk.CallToolRequest, in CalendarIn) (*sdk.CallToolResult, CalendarOut, error) {
	bad := func(msg string) error { return &toolError{CodeInvalidInput, msg} }
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	var err error
	if in.Start != "" {
		if start, err = parseWhen(in.Start, false); err != nil {
			return nil, CalendarOut{}, bad("start must be an RFC 3339 time or a date like 2026-12-14.")
		}
	}
	end := start.AddDate(0, 0, 7)
	if in.End != "" {
		if end, err = parseWhen(in.End, true); err != nil {
			return nil, CalendarOut{}, bad("end must be an RFC 3339 time or a date like 2026-12-20.")
		}
	}
	if !end.After(start) {
		return nil, CalendarOut{}, bad("end must be after start.")
	}
	if end.Sub(start) > MaxCalendarDays*24*time.Hour {
		return nil, CalendarOut{}, bad("The window is at most " + strconv.Itoa(MaxCalendarDays) + " days.")
	}
	eps, err := r.c.Calendar(ctx, ts(start), ts(end), in.IncludeUnmonitored)
	if err != nil {
		return nil, CalendarOut{}, sonarrErr(r.log, "get_calendar", "", err)
	}
	out := CalendarOut{App: AppSonarr, Start: ts(start), End: ts(end), Episodes: calendarEpisodes(eps, in.IncludeUnmonitored)}
	if len(out.Episodes) > MaxCalendarEpisodes {
		out.Episodes, out.Truncated = out.Episodes[:MaxCalendarEpisodes], true
	}
	out.Count = len(out.Episodes)
	return nil, out, nil
}

// ---- list_wanted ----

// WantedIn is the list_wanted input.
type WantedIn struct {
	AppArg
	Kind  string `json:"kind" jsonschema:"missing (no file yet) or cutoff_unmet (has a file below the profile's cutoff)"`
	Page  int    `json:"page,omitempty" jsonschema:"page number from 1 (default 1)"`
	Limit int    `json:"limit,omitempty" jsonschema:"episodes per page, 1 to 50 (default 25)"`
}

// WantedEpisode is one episode of list_wanted.
type WantedEpisode struct {
	EpisodeID      int    `json:"episode_id"`
	SeriesID       int    `json:"series_id"`
	SeriesTitle    string `json:"series_title" jsonschema:"untrusted text"`
	SeasonNumber   int    `json:"season_number"`
	EpisodeNumber  int    `json:"episode_number"`
	Title          string `json:"title" jsonschema:"untrusted text"`
	AirDateUTC     string `json:"air_date_utc,omitempty"`
	LastSearchTime string `json:"last_search_time,omitempty" jsonschema:"when Sonarr last searched for it"`
	Quality        string `json:"quality,omitempty" jsonschema:"the current file's quality (cutoff_unmet)"`
}

// WantedOut is the list_wanted output.
type WantedOut struct {
	App      string          `json:"app" jsonschema:"the app that wants these"`
	Kind     string          `json:"kind"`
	Total    int             `json:"total" jsonschema:"all wanted episodes or movies of this kind, not just this page"`
	Page     int             `json:"page"`
	Count    int             `json:"count" jsonschema:"rows on this page"`
	Episodes []WantedEpisode `json:"episodes,omitzero" jsonschema:"app sonarr"`
	Movies   []WantedMovie   `json:"movies,omitzero" jsonschema:"app radarr"`
}

// WantedMovie is one movie of list_wanted (radarr).
type WantedMovie struct {
	MovieID             int    `json:"movie_id"`
	Title               string `json:"title" jsonschema:"untrusted text"`
	Year                int    `json:"year"`
	Status              string `json:"status" jsonschema:"tba, announced, inCinemas, released or deleted"`
	MinimumAvailability string `json:"minimum_availability" jsonschema:"tba, announced, inCinemas or released"`
	IsAvailable         bool   `json:"is_available" jsonschema:"whether the minimum availability has been reached"`
	InCinemas           string `json:"in_cinemas,omitempty"`
	DigitalRelease      string `json:"digital_release,omitempty"`
	PhysicalRelease     string `json:"physical_release,omitempty"`
	Quality             string `json:"quality,omitempty" jsonschema:"the current file's quality (cutoff_unmet)"`
}

func (r *reads) listWanted(ctx context.Context, _ *sdk.CallToolRequest, in WantedIn) (*sdk.CallToolResult, WantedOut, error) {
	if in.Kind != "missing" && in.Kind != "cutoff_unmet" {
		return nil, WantedOut{}, &toolError{CodeInvalidInput, "kind must be missing or cutoff_unmet."}
	}
	page, limit, err := pageArgs(in.Page, in.Limit)
	if err != nil {
		return nil, WantedOut{}, err
	}
	w, err := r.c.Wanted(ctx, in.Kind == "cutoff_unmet", page, limit)
	if err != nil {
		return nil, WantedOut{}, sonarrErr(r.log, "list_wanted", "", err)
	}
	out := WantedOut{App: AppSonarr, Kind: in.Kind, Total: w.TotalRecords, Page: page, Episodes: []WantedEpisode{}}
	for _, e := range w.Records {
		if len(out.Episodes) == limit {
			break
		}
		we := WantedEpisode{EpisodeID: e.ID, SeriesID: e.SeriesID, SeriesTitle: seriesTitleOf(e.Series), SeasonNumber: e.SeasonNumber,
			EpisodeNumber: e.EpisodeNumber, Title: Sanitize(e.Title), AirDateUTC: sonarrTime(e.AirDateUtc), LastSearchTime: sonarrTime(e.LastSearchTime)}
		if in.Kind == "cutoff_unmet" && e.EpisodeFile != nil {
			we.Quality = qualityName(e.EpisodeFile.Quality)
		}
		out.Episodes = append(out.Episodes, we)
	}
	out.Count = len(out.Episodes)
	return nil, out, nil
}

// ---- get_history ----

// HistoryIn is the get_history input.
type HistoryIn struct {
	AppArg
	SeriesID   int    `json:"series_id,omitempty" jsonschema:"only this series' events (app sonarr)"`
	EpisodeID  int    `json:"episode_id,omitempty" jsonschema:"only this episode's events (app sonarr)"`
	MovieID    int    `json:"movie_id,omitempty" jsonschema:"only this movie's events (app radarr)"`
	DownloadID string `json:"download_id,omitempty" jsonschema:"only the events of this download"`
	EventType  string `json:"event_type,omitempty" jsonschema:"grabbed, imported, failed, file_deleted, file_renamed or ignored"`
	Limit      int    `json:"limit,omitempty" jsonschema:"events to return, 1 to 50 (default 25)"`
	IndexerID  int    `json:"indexer_id,omitempty" jsonschema:"only this indexer's events (app prowlarr)"`
	FailedOnly bool   `json:"failed_only,omitempty" jsonschema:"only failed events (app prowlarr)"`
}

// HistoryDetails is the allowlisted part of a history event's data.
type HistoryDetails struct {
	Indexer           string `json:"indexer,omitempty" jsonschema:"untrusted text"`
	ReleaseGroup      string `json:"release_group,omitempty" jsonschema:"untrusted text"`
	SizeBytes         *int64 `json:"size_bytes,omitempty"`
	Protocol          string `json:"protocol,omitempty"`
	DownloadClient    string `json:"download_client,omitempty" jsonschema:"untrusted text"`
	Message           string `json:"message,omitempty" jsonschema:"why a download failed; untrusted text"`
	Reason            string `json:"reason,omitempty" jsonschema:"why a file was deleted; untrusted text"`
	CustomFormatScore *int   `json:"custom_format_score,omitempty"`
	ImportedPath      string `json:"imported_path,omitempty" jsonschema:"untrusted text"`
}

// HistoryEvent is one event of get_history.
type HistoryEvent struct {
	HistoryID     int            `json:"history_id"`
	EventType     string         `json:"event_type"`
	Date          string         `json:"date"`
	SeriesID      int            `json:"series_id,omitempty" jsonschema:"sonarr"`
	SeriesTitle   string         `json:"series_title,omitempty" jsonschema:"untrusted text"`
	EpisodeID     int            `json:"episode_id,omitempty" jsonschema:"sonarr"`
	MovieID       int            `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle    string         `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	SeasonNumber  *int           `json:"season_number,omitempty"`
	EpisodeNumber *int           `json:"episode_number,omitempty"`
	SourceTitle   string         `json:"source_title" jsonschema:"the release name; untrusted text"`
	Quality       string         `json:"quality"`
	Languages     []string       `json:"languages"`
	DownloadID    string         `json:"download_id,omitempty"`
	Details       HistoryDetails `json:"details"`
	// Prowlarr's events: a search, an RSS sync, a login or a grab by an app.
	IndexerID  int    `json:"indexer_id,omitempty" jsonschema:"prowlarr"`
	Successful *bool  `json:"successful,omitempty" jsonschema:"prowlarr"`
	Query      string `json:"query,omitempty" jsonschema:"prowlarr; untrusted text"`
	QueryType  string `json:"query_type,omitempty" jsonschema:"prowlarr; untrusted text"`
	Categories string `json:"categories,omitempty" jsonschema:"prowlarr; untrusted text"`
	Source     string `json:"source,omitempty" jsonschema:"prowlarr: the calling app; untrusted text"`
	ElapsedMS  *int   `json:"elapsed_ms,omitempty" jsonschema:"prowlarr"`
	Results    *int   `json:"results,omitempty" jsonschema:"prowlarr: results returned"`
	GrabTitle  string `json:"grab_title,omitempty" jsonschema:"prowlarr; untrusted text"`
}

// HistoryOut is the get_history output.
type HistoryOut struct {
	App    string         `json:"app" jsonschema:"the app whose history this is"`
	Total  int            `json:"total" jsonschema:"all events matching the filters"`
	Count  int            `json:"count"`
	Events []HistoryEvent `json:"events"`
}

// historyTypes maps our event names to Sonarr's (design §5.2): imported
// covers both an import from a download and one from the series folder.
var historyTypes = map[string][]string{"grabbed": {"grabbed"}, "imported": {"downloadFolderImported", "seriesFolderImported"},
	"failed": {"downloadFailed"}, "file_deleted": {"episodeFileDeleted"}, "file_renamed": {"episodeFileRenamed"}, "ignored": {"downloadIgnored"}}

func ourEventType(sonarrType string) string {
	for k, v := range historyTypes {
		if slices.Contains(v, sonarrType) {
			return k
		}
	}
	return Sanitize(sonarrType)
}

// protocolName turns history's numeric protocol ("1", "2") into its name;
// anything else passes through sanitized.
func protocolName(p string) string {
	switch p {
	case "1":
		return "usenet"
	case "2":
		return "torrent"
	}
	return Sanitize(p)
}

// dataString reads one named key of a history data map as text.
func dataString(d map[string]any, key string) string {
	switch v := d[key].(type) {
	case string:
		return Sanitize(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// historyDetails reads the allowlisted keys of a history record's data and
// nothing else (D17): downloadUrl, nzbInfoUrl and guid can carry indexer
// API keys.
func historyDetails(eventType string, d map[string]any) HistoryDetails {
	out := HistoryDetails{Indexer: dataString(d, "indexer"), ReleaseGroup: dataString(d, "releaseGroup"), Protocol: protocolName(dataString(d, "protocol")),
		DownloadClient: dataString(d, "downloadClientName")}
	if out.DownloadClient == "" {
		out.DownloadClient = dataString(d, "downloadClient")
	}
	if n, err := strconv.ParseInt(dataString(d, "size"), 10, 64); err == nil {
		out.SizeBytes = &n
	}
	if n, err := strconv.Atoi(dataString(d, "customFormatScore")); err == nil {
		out.CustomFormatScore = &n
	}
	switch eventType {
	case "downloadFailed":
		out.Message = RedactURLs(dataString(d, "message"))
	case "episodeFileDeleted":
		out.Reason = RedactURLs(dataString(d, "reason"))
	case "downloadFolderImported", "seriesFolderImported":
		out.ImportedPath = dataString(d, "importedPath")
	}
	return out
}

// historyEvent is one history record in the get_history shape (design
// §5.2); mark_failed's preview shows the same.
func historyEvent(x sonarr.HistoryRecord) HistoryEvent {
	ev := HistoryEvent{HistoryID: x.ID, EventType: ourEventType(x.EventType), Date: sonarrTime(x.Date), SeriesID: x.SeriesID,
		SeriesTitle: seriesTitleOf(x.Series), EpisodeID: x.EpisodeID, SourceTitle: Sanitize(x.SourceTitle), Quality: qualityName(x.Quality),
		Languages: languageNames(x.Languages), DownloadID: Sanitize(x.DownloadID), Details: historyDetails(x.EventType, x.Data)}
	if x.Episode != nil {
		sn, en := x.Episode.SeasonNumber, x.Episode.EpisodeNumber
		ev.SeasonNumber, ev.EpisodeNumber = &sn, &en
	}
	return ev
}

func (r *reads) getHistory(ctx context.Context, _ *sdk.CallToolRequest, in HistoryIn) (*sdk.CallToolResult, HistoryOut, error) {
	bad := func(msg string) error { return &toolError{CodeInvalidInput, msg} }
	if err := wrongAppID(AppSonarr, in.MovieID != 0, "movie_id"); err != nil {
		return nil, HistoryOut{}, err
	}
	if in.SeriesID < 0 || in.EpisodeID < 0 {
		return nil, HistoryOut{}, bad("series_id and episode_id are positive ids.")
	}
	in.DownloadID = strings.TrimSpace(in.DownloadID)
	n := 0
	for _, set := range []bool{in.SeriesID > 0, in.EpisodeID > 0, in.DownloadID != ""} {
		if set {
			n++
		}
	}
	if n > 1 {
		return nil, HistoryOut{}, bad("Give at most one of series_id, episode_id and download_id.")
	}
	if err := checkDownloadID(in.DownloadID); err != nil {
		return nil, HistoryOut{}, err
	}
	q := sonarr.HistoryQuery{SeriesID: in.SeriesID, EpisodeID: in.EpisodeID, DownloadID: in.DownloadID}
	if in.EventType != "" {
		st, ok := historyTypes[in.EventType]
		if !ok {
			return nil, HistoryOut{}, bad("event_type must be grabbed, imported, failed, file_deleted, file_renamed or ignored.")
		}
		q.EventTypes = st
	}
	_, limit, err := pageArgs(0, in.Limit)
	if err != nil {
		return nil, HistoryOut{}, err
	}
	q.Size = limit
	h, err := r.c.History(ctx, q)
	if err != nil {
		return nil, HistoryOut{}, sonarrErr(r.log, "get_history", "", err)
	}
	if err := r.checkSeriesFilter(ctx, "get_history", in.SeriesID, h.TotalRecords); err != nil {
		return nil, HistoryOut{}, err
	}
	out := HistoryOut{App: AppSonarr, Total: h.TotalRecords, Events: []HistoryEvent{}}
	for _, x := range h.Records {
		if len(out.Events) == limit {
			break
		}
		out.Events = append(out.Events, historyEvent(x))
	}
	out.Count = len(out.Events)
	return nil, out, nil
}

// ---- get_episodes ----

// EpisodesIn is the get_episodes input.
type EpisodesIn struct {
	SeriesID     int  `json:"series_id" jsonschema:"the series id from list_series"`
	SeasonNumber *int `json:"season_number,omitempty" jsonschema:"only this season (0 is specials)"`
}

// EpisodeFileOut is the file of an episode.
type EpisodeFileOut struct {
	EpisodeFileID     int      `json:"episode_file_id"`
	RelativePath      string   `json:"relative_path" jsonschema:"untrusted text"`
	SizeBytes         int64    `json:"size_bytes"`
	Quality           string   `json:"quality"`
	Languages         []string `json:"languages"`
	ReleaseGroup      string   `json:"release_group,omitempty" jsonschema:"untrusted text"`
	CustomFormatScore int      `json:"custom_format_score"`
	CutoffNotMet      bool     `json:"cutoff_not_met"`
}

// EpisodeOut is one episode of get_episodes.
type EpisodeOut struct {
	EpisodeID     int             `json:"episode_id"`
	SeasonNumber  int             `json:"season_number"`
	EpisodeNumber int             `json:"episode_number"`
	Title         string          `json:"title" jsonschema:"untrusted text"`
	AirDateUTC    string          `json:"air_date_utc,omitempty"`
	Monitored     bool            `json:"monitored"`
	HasFile       bool            `json:"has_file"`
	File          *EpisodeFileOut `json:"file,omitempty"`
}

// EpisodesOut is the get_episodes output.
type EpisodesOut struct {
	SeriesID    int          `json:"series_id"`
	SeriesTitle string       `json:"series_title" jsonschema:"untrusted text"`
	Total       int          `json:"total" jsonschema:"all episodes of the series or season"`
	Count       int          `json:"count"`
	Truncated   bool         `json:"truncated" jsonschema:"true when there are more than 500: ask for one season at a time"`
	Episodes    []EpisodeOut `json:"episodes"`
}

func (r *reads) getEpisodes(ctx context.Context, _ *sdk.CallToolRequest, in EpisodesIn) (*sdk.CallToolResult, EpisodesOut, error) {
	if in.SeriesID <= 0 {
		return nil, EpisodesOut{}, &toolError{CodeInvalidInput, "series_id must be a positive series id from list_series."}
	}
	season := -1
	if in.SeasonNumber != nil {
		if *in.SeasonNumber < 0 {
			return nil, EpisodesOut{}, &toolError{CodeInvalidInput, "season_number is 0 (specials) or higher."}
		}
		season = *in.SeasonNumber
	}
	// /episode answers an unknown series with an empty list, so the series is read too; the
	// three reads are independent, so they go at the same time (D19).
	var (
		s     sonarr.Series
		eps   []sonarr.Episode
		files []sonarr.EpisodeFile
		errs  [3]error
	)
	forEachLimit(3, 0, func(i int) {
		switch i {
		case 0:
			s, errs[0] = r.c.SeriesByID(ctx, in.SeriesID)
		case 1:
			eps, errs[1] = r.c.Episodes(ctx, in.SeriesID, season)
		default:
			files, errs[2] = r.c.EpisodeFiles(ctx, in.SeriesID)
		}
	})
	if err := errs[0]; err != nil {
		if sonarr.KindOf(err) == sonarr.KindNotFound {
			return nil, EpisodesOut{}, &toolError{CodeUnknownSeries, "No series has series_id " + strconv.Itoa(in.SeriesID) + "."}
		}
		return nil, EpisodesOut{}, sonarrErr(r.log, "get_episodes", "", err)
	}
	for _, err := range errs[1:] {
		if err != nil {
			return nil, EpisodesOut{}, sonarrErr(r.log, "get_episodes", "", err)
		}
	}
	byID := make(map[int]sonarr.EpisodeFile, len(files))
	for _, f := range files {
		byID[f.ID] = f
	}
	out := EpisodesOut{SeriesID: s.ID, SeriesTitle: Sanitize(s.Title), Episodes: []EpisodeOut{}}
	for _, e := range eps {
		eo := EpisodeOut{EpisodeID: e.ID, SeasonNumber: e.SeasonNumber, EpisodeNumber: e.EpisodeNumber, Title: Sanitize(e.Title),
			AirDateUTC: sonarrTime(e.AirDateUtc), Monitored: e.Monitored, HasFile: e.HasFile}
		if f, ok := byID[e.EpisodeFileID]; ok && e.EpisodeFileID > 0 {
			eo.File = &EpisodeFileOut{EpisodeFileID: f.ID, RelativePath: Sanitize(f.RelativePath), SizeBytes: f.Size, Quality: qualityName(f.Quality),
				Languages: languageNames(f.Languages), ReleaseGroup: Sanitize(f.ReleaseGroup), CustomFormatScore: f.CustomFormatScore,
				CutoffNotMet: f.QualityCutoffNotMet}
		}
		out.Episodes = append(out.Episodes, eo)
	}
	sort.SliceStable(out.Episodes, func(i, j int) bool {
		a, b := out.Episodes[i], out.Episodes[j]
		if a.SeasonNumber != b.SeasonNumber {
			return a.SeasonNumber < b.SeasonNumber
		}
		return a.EpisodeNumber < b.EpisodeNumber
	})
	out.Total = len(out.Episodes)
	if len(out.Episodes) > MaxEpisodes {
		out.Episodes, out.Truncated = out.Episodes[:MaxEpisodes], true
	}
	out.Count = len(out.Episodes)
	return nil, out, nil
}

// ---- list_blocklist ----

// BlocklistIn is the list_blocklist input.
type BlocklistIn struct {
	AppArg
	SeriesID int `json:"series_id,omitempty" jsonschema:"only this series' blocklisted releases (app sonarr)"`
	MovieID  int `json:"movie_id,omitempty" jsonschema:"only this movie's blocklisted releases (app radarr)"`
	Page     int `json:"page,omitempty" jsonschema:"page number from 1 (default 1)"`
	Limit    int `json:"limit,omitempty" jsonschema:"items per page, 1 to 50 (default 25)"`
}

// BlocklistItem is one blocklisted release.
type BlocklistItem struct {
	BlocklistID int      `json:"blocklist_id"`
	SeriesID    int      `json:"series_id,omitempty" jsonschema:"sonarr"`
	SeriesTitle string   `json:"series_title,omitempty" jsonschema:"untrusted text"`
	EpisodeIDs  []int    `json:"episode_ids,omitzero" jsonschema:"sonarr"`
	MovieID     int      `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle  string   `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	SourceTitle string   `json:"source_title" jsonschema:"the release name; untrusted text"`
	Quality     string   `json:"quality"`
	Languages   []string `json:"languages"`
	Date        string   `json:"date"`
	Protocol    string   `json:"protocol"`
	Indexer     string   `json:"indexer,omitempty" jsonschema:"untrusted text"`
	Message     string   `json:"message,omitempty" jsonschema:"why it was blocklisted; untrusted text"`
}

// BlocklistOut is the list_blocklist output.
type BlocklistOut struct {
	App   string          `json:"app" jsonschema:"the app whose blocklist this is"`
	Total int             `json:"total" jsonschema:"all blocklisted releases matching the filter"`
	Page  int             `json:"page"`
	Count int             `json:"count"`
	Items []BlocklistItem `json:"items"`
}

func (r *reads) listBlocklist(ctx context.Context, _ *sdk.CallToolRequest, in BlocklistIn) (*sdk.CallToolResult, BlocklistOut, error) {
	if err := wrongAppID(AppSonarr, in.MovieID != 0, "movie_id"); err != nil {
		return nil, BlocklistOut{}, err
	}
	if in.SeriesID < 0 {
		return nil, BlocklistOut{}, &toolError{CodeInvalidInput, "series_id must be a positive series id from list_series."}
	}
	page, limit, err := pageArgs(in.Page, in.Limit)
	if err != nil {
		return nil, BlocklistOut{}, err
	}
	b, err := r.c.Blocklist(ctx, in.SeriesID, page, limit)
	if err != nil {
		return nil, BlocklistOut{}, sonarrErr(r.log, "list_blocklist", "", err)
	}
	if err := r.checkSeriesFilter(ctx, "list_blocklist", in.SeriesID, b.TotalRecords); err != nil {
		return nil, BlocklistOut{}, err
	}
	out := BlocklistOut{App: AppSonarr, Total: b.TotalRecords, Page: page, Items: []BlocklistItem{}}
	for _, x := range b.Records {
		if len(out.Items) == limit {
			break
		}
		out.Items = append(out.Items, blocklistItem(x))
	}
	out.Count = len(out.Items)
	return nil, out, nil
}

// blocklistItem is one blocklist record in the list_blocklist shape (design
// §5.2); remove_blocklist's preview shows the same.
func blocklistItem(x sonarr.BlocklistRecord) BlocklistItem {
	ids := x.EpisodeIDs
	if ids == nil {
		ids = []int{}
	}
	return BlocklistItem{BlocklistID: x.ID, SeriesID: x.SeriesID, SeriesTitle: seriesTitleOf(x.Series), EpisodeIDs: ids,
		SourceTitle: Sanitize(x.SourceTitle), Quality: qualityName(x.Quality), Languages: languageNames(x.Languages), Date: sonarrTime(x.Date),
		Protocol: protocolName(x.Protocol), Indexer: Sanitize(x.Indexer), Message: RedactURLs(Sanitize(x.Message))}
}

// ---- parse_release ----

// ParseIn is the parse_release input.
type ParseIn struct {
	AppArg
	Title string `json:"title" jsonschema:"a release name to parse, 1 to 500 characters"`
}

// ParsedEpisode is an episode Sonarr matched.
type ParsedEpisode struct {
	EpisodeID     int    `json:"episode_id"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	Title         string `json:"title" jsonschema:"untrusted text"`
	HasFile       bool   `json:"has_file"`
}

// ParseOut is the parse_release output.
type ParseOut struct {
	App                    string          `json:"app" jsonschema:"the app that parsed the name"`
	Title                  string          `json:"title" jsonschema:"the release name as given; untrusted text"`
	Parsed                 bool            `json:"parsed" jsonschema:"false when the app could not read season or episode numbers (Sonarr) or a movie title (Radarr) from the name; the other fields are then empty"`
	SeriesID               int             `json:"series_id,omitempty" jsonschema:"the library series it matched, if any"`
	SeriesTitle            string          `json:"series_title,omitempty" jsonschema:"untrusted text"`
	MovieID                int             `json:"movie_id,omitempty" jsonschema:"the library movie it matched, if any (radarr)"`
	MovieTitle             string          `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	Year                   int             `json:"year,omitempty" jsonschema:"radarr"`
	Edition                string          `json:"edition,omitempty" jsonschema:"radarr; untrusted text"`
	SeasonNumber           *int            `json:"season_number,omitempty"`
	EpisodeNumbers         []int           `json:"episode_numbers,omitzero"`
	AbsoluteEpisodeNumbers []int           `json:"absolute_episode_numbers,omitzero"`
	AirDate                string          `json:"air_date,omitempty"`
	FullSeason             *bool           `json:"full_season,omitempty" jsonschema:"sonarr"`
	Special                *bool           `json:"special,omitempty" jsonschema:"sonarr"`
	Quality                string          `json:"quality"`
	Languages              []string        `json:"languages"`
	ReleaseGroup           string          `json:"release_group,omitempty" jsonschema:"untrusted text"`
	Episodes               []ParsedEpisode `json:"episodes,omitzero"`
	CustomFormats          []string        `json:"custom_formats" jsonschema:"untrusted text"`
	CustomFormatScore      int             `json:"custom_format_score"`
}

func (r *reads) parseRelease(ctx context.Context, _ *sdk.CallToolRequest, in ParseIn) (*sdk.CallToolResult, ParseOut, error) {
	title := strings.TrimSpace(in.Title)
	if n := utf8.RuneCountInString(title); n < 1 || n > MaxParseTitle {
		return nil, ParseOut{}, &toolError{CodeInvalidInput, "title must be 1 to " + strconv.Itoa(MaxParseTitle) + " characters."}
	}
	p, err := r.c.Parse(ctx, title)
	if err != nil {
		return nil, ParseOut{}, sonarrErr(r.log, "parse_release", "", err)
	}
	out := ParseOut{App: AppSonarr, Title: Sanitize(title), EpisodeNumbers: []int{}, AbsoluteEpisodeNumbers: []int{}, FullSeason: new(bool), Special: new(bool), Languages: languageNames(p.Languages),
		Episodes: []ParsedEpisode{}, CustomFormats: names(p.CustomFormats, func(c sonarr.CustomFormat) string { return c.Name }),
		CustomFormatScore: p.CustomFormatScore}
	if p.Series != nil {
		out.SeriesID, out.SeriesTitle = p.Series.ID, Sanitize(p.Series.Title)
	}
	// Sonarr answers an unparseable name with seasonNumber -1, fullSeason true
	// and "Unknown" quality and language: report that as nothing parsed.
	if i := p.ParsedEpisodeInfo; i != nil && i.SeasonNumber < 0 && len(i.EpisodeNumbers) == 0 && len(i.AbsoluteEpisodeNumbers) == 0 && i.AirDate == "" {
		out.Languages = []string{}
		out.Parsed = false
	} else if i != nil {
		out.Parsed = true
		if i.SeasonNumber > 0 || i.Special || len(i.EpisodeNumbers) > 0 {
			sn := i.SeasonNumber
			out.SeasonNumber = &sn
		}
		out.EpisodeNumbers = append(out.EpisodeNumbers, i.EpisodeNumbers...)
		out.AbsoluteEpisodeNumbers = append(out.AbsoluteEpisodeNumbers, i.AbsoluteEpisodeNumbers...)
		out.AirDate, *out.FullSeason, *out.Special = Sanitize(i.AirDate), i.FullSeason, i.Special
		out.Quality, out.ReleaseGroup = qualityName(i.Quality), Sanitize(i.ReleaseGroup)
	}
	for _, e := range p.Episodes {
		out.Episodes = append(out.Episodes, ParsedEpisode{EpisodeID: e.ID, SeasonNumber: e.SeasonNumber, EpisodeNumber: e.EpisodeNumber,
			Title: Sanitize(e.Title), HasFile: e.HasFile})
	}
	return nil, out, nil
}

// ---- registration ----

func (r *reads) registerRelease2(s *sdk.Server) {
	f := false
	ro := func(title string) *sdk.ToolAnnotations {
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &f}
	}
	a, untrusted := r.apps, r.apps.untrusted()
	addShared(r.apps, s, &sdk.Tool{Name: "get_calendar", Title: "Get the calendar",
		Description: a.text("Episodes airing in a window, by air time, at most 200 (truncated: narrow the window). Default: 7 days from today 00:00 UTC; at most 31 days. Unmonitored episodes are left out unless include_unmonitored. ",
			"What is due in a window, by time, at most 200 (truncated: narrow the window): Sonarr's airing episodes, or Radarr's movies with the release date (cinema, digital or physical) that falls in it. Default: 7 days from today 00:00 UTC; at most 31 days. Unmonitored ones are left out unless include_unmonitored. ") + untrusted,
		Annotations: ro("Get the calendar")}, map[string]handler[CalendarIn, CalendarOut]{AppSonarr: r.getCalendar, AppRadarr: r.radarrCalendar})
	title := a.text("List wanted episodes", "List what is wanted")
	addShared(r.apps, s, &sdk.Tool{Name: "list_wanted", Title: title,
		Description: a.text("One page of the monitored episodes Sonarr still wants: kind missing (no file) or cutoff_unmet (a file below the profile's cutoff), newest air date first. limit 1 to 50 (default 25). To act on it: run_command with MissingEpisodeSearch or CutoffUnmetEpisodeSearch. ",
			"One page of what the app still wants, monitored only: kind missing (no file) or cutoff_unmet (a file below the profile's cutoff). limit 1 to 50 (default 25). Sonarr: episodes, newest air date first; to act on it, run_command with MissingEpisodeSearch or CutoffUnmetEpisodeSearch. Radarr: movies by title, with minimum availability, release dates and whether each is available yet. ") + untrusted,
		Annotations: ro(title)}, map[string]handler[WantedIn, WantedOut]{AppSonarr: r.listWanted, AppRadarr: r.radarrWanted})
	addShared(r.apps, s, &sdk.Tool{Name: "get_history", Title: "Get history",
		Description: a.text("Sonarr's history, newest first, at most 50 events: grabs, imports, failures, deletions, renames. Filter by series_id, episode_id or download_id (at most one) and by event_type. Download URLs are never returned and a link in a message keeps only its host. Use it to see why an episode is missing or what a grab did. ",
			"One app's history, newest first, at most 50 events: grabs, imports, failures, deletions, renames. Filter by series_id or episode_id (Sonarr), movie_id (Radarr) or download_id, at most one, and by event_type. Download URLs are never returned and a link in a message keeps only its host. Use it to see why something is missing or what a grab did. ") + untrusted,
		Annotations: ro("Get history")}, map[string]handler[HistoryIn, HistoryOut]{AppSonarr: notProwlarrHistory(AppSonarr, r.getHistory), AppRadarr: notProwlarrHistory(AppRadarr, r.radarrHistory), AppProwlarr: r.pw.history})
	if a.has(AppSonarr) {
		sdk.AddTool(s, &sdk.Tool{Name: "get_episodes", Title: "Get a series' episodes",
			Description: "Every episode of one series (or one season, with season_number), ascending, with its monitored flag, air time and file (quality, size, whether below the cutoff). At most 500: when truncated, ask for one season. set_monitored and rename_files take the episode and file ids from here. " + untrusted,
			Annotations: ro("Get a series' episodes")}, r.getEpisodes)
	}
	addShared(r.apps, s, &sdk.Tool{Name: "list_blocklist", Title: "List the blocklist",
		Description: a.text("One page of the releases Sonarr will not grab again, newest first (limit 1 to 50, default 25), with the reason. Filter by series_id. A link in the reason keeps only its host. ",
			"One page of the releases the app will not grab again, newest first (limit 1 to 50, default 25), with the reason. Filter by series_id (Sonarr) or movie_id (Radarr). A link in the reason keeps only its host. ") + untrusted,
		Annotations: ro("List the blocklist")}, map[string]handler[BlocklistIn, BlocklistOut]{AppSonarr: r.listBlocklist, AppRadarr: r.radarrBlocklist})
	addShared(r.apps, s, &sdk.Tool{Name: "parse_release", Title: "Parse a release name",
		Description: a.text("How Sonarr reads a release name (1 to 500 characters): the series it matches, season and episodes, quality, languages, release group, custom formats and score. Changes nothing; the name is only parsed, never acted on. ",
			"How the app reads a release name (1 to 500 characters): the series, season and episodes (Sonarr) or the movie, year and edition (Radarr) it matches, quality, languages, release group, custom formats and score. Changes nothing; the name is only parsed, never acted on. ") + untrusted,
		Annotations: ro("Parse a release name")}, map[string]handler[ParseIn, ParseOut]{AppSonarr: r.parseRelease, AppRadarr: r.radarrParse})
	if a.has(AppRadarr) {
		r.registerMovies(s, ro)
	}
}
