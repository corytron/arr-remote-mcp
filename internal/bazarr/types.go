package bazarr

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Resource shapes of Bazarr's /api (research note §1, §5, §9). Only the fields
// the tools use are declared, so only they are decoded. Never declared, on
// purpose: posters and fanart, video paths and series folders, overviews,
// alternative titles, scene names, provider settings, the status's
// directories and the other apps' versions beyond the version string. Text
// that came from Bazarr, a provider or the file system (titles, job names,
// descriptions, provider states, subtitle paths, release matches) is kept as
// a plain string: the MCP layer sanitises it. No type has a map.

// SubLang is a subtitle language with its flags: a wanted (missing) one, or
// the language of a history row.
type SubLang struct {
	Name   string `json:"name"`
	Code2  string `json:"code2"`
	Code3  string `json:"code3,omitempty"`
	Forced bool   `json:"forced"`
	HI     bool   `json:"hi"`
}

type subLangWire struct {
	Name   string   `json:"name"`
	Code2  string   `json:"code2"`
	Code3  string   `json:"code3"`
	Forced flexBool `json:"forced"`
	HI     flexBool `json:"hi"`
}

// UnmarshalJSON reads the flags as booleans or as "True"/"False".
func (l *SubLang) UnmarshalJSON(b []byte) error {
	var w subLangWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*l = SubLang{Name: w.Name, Code2: w.Code2, Code3: w.Code3, Forced: bool(w.Forced), HI: bool(w.HI)}
	return nil
}

// Subtitle is one subtitle a video has: an external file, or an embedded
// track (no Path).
type Subtitle struct {
	Name     string `json:"name"`
	Code2    string `json:"code2"`
	Code3    string `json:"code3,omitempty"`
	Forced   bool   `json:"forced"`
	HI       bool   `json:"hi"`
	Path     string `json:"path,omitempty"`
	Embedded bool   `json:"embedded,omitempty"`
	FileSize int64  `json:"fileSize,omitempty"`
}

// UnmarshalJSON reads a row of `subtitles[]`: the file size and the embedded
// track id may be null, the path is null for an embedded track.
func (s *Subtitle) UnmarshalJSON(b []byte) error {
	var w struct {
		subLangWire
		Path     *string         `json:"path"`
		FileSize *int64          `json:"file_size"`
		Embedded json.RawMessage `json:"embedded_track_id"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*s = Subtitle{Name: w.Name, Code2: w.Code2, Code3: w.Code3, Forced: bool(w.Forced), HI: bool(w.HI)}
	if w.Path != nil {
		s.Path = *w.Path
	}
	if w.FileSize != nil {
		s.FileSize = *w.FileSize
	}
	if e := strings.TrimSpace(string(w.Embedded)); e != "" && e != "null" {
		s.Embedded = true
	}
	return nil
}

// Status is GET /system/status without the directories, the OS and the
// Python version.
type Status struct {
	Version       string    `json:"version"`
	SonarrVersion string    `json:"sonarrVersion,omitempty"`
	RadarrVersion string    `json:"radarrVersion,omitempty"`
	TimeZone      string    `json:"timeZone"`
	StartTime     time.Time `json:"startTime,omitzero"`
}

type statusWire struct {
	Data *statusFields `json:"data"`
	statusFields
}

type statusFields struct {
	Version       string          `json:"bazarr_version"`
	SonarrVersion string          `json:"sonarr_version"`
	RadarrVersion string          `json:"radarr_version"`
	TimeZone      string          `json:"timezone"`
	StartTime     json.RawMessage `json:"start_time"`
}

func (w statusWire) status() Status {
	f := w.statusFields
	if w.Data != nil {
		f = *w.Data
	}
	st := Status{Version: f.Version, SonarrVersion: f.SonarrVersion, RadarrVersion: f.RadarrVersion, TimeZone: f.TimeZone}
	// start_time is the epoch in seconds (a float); a string of the same,
	// or an RFC 3339 time, is read too.
	s := strings.Trim(strings.TrimSpace(string(f.StartTime)), `"`)
	if v, err := strconv.ParseFloat(s, 64); err == nil && v > 0 {
		st.StartTime = time.Unix(int64(v), 0).UTC()
	} else if t, err := time.Parse(time.RFC3339, s); err == nil {
		st.StartTime = t.UTC()
	}
	return st
}

// Badges is GET /badges: the counts the Bazarr UI shows.
type Badges struct {
	WantedEpisodes     int    `json:"wantedEpisodes"`
	WantedMovies       int    `json:"wantedMovies"`
	ThrottledProviders int    `json:"throttledProviders"`
	HealthIssues       int    `json:"healthIssues"`
	SonarrLink         string `json:"sonarrLink,omitempty"`
	RadarrLink         string `json:"radarrLink,omitempty"`
}

// UnmarshalJSON reads GET /badges.
func (b *Badges) UnmarshalJSON(raw []byte) error {
	var w struct {
		Episodes  int    `json:"episodes"`
		Movies    int    `json:"movies"`
		Providers int    `json:"providers"`
		Status    int    `json:"status"`
		Sonarr    string `json:"sonarr_signalr"`
		Radarr    string `json:"radarr_signalr"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return err
	}
	*b = Badges{WantedEpisodes: w.Episodes, WantedMovies: w.Movies, ThrottledProviders: w.Providers, HealthIssues: w.Status, SonarrLink: w.Sonarr, RadarrLink: w.Radarr}
	return nil
}

// HealthIssue is one row of GET /system/health.
type HealthIssue struct {
	Object string `json:"object"`
	Issue  string `json:"issue"`
}

// Provider is one row of GET /providers: by default a throttled provider.
// An empty list means none is throttled.
type Provider struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	Retry     string `json:"retry"`
	Throttled bool   `json:"throttled"`
}

// UnmarshalJSON sets Throttled when the status is not "Good".
func (p *Provider) UnmarshalJSON(b []byte) error {
	var w struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		Retry  string `json:"retry"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*p = Provider{Name: w.Name, Status: w.Status, Retry: w.Retry, Throttled: w.Status != "" && !strings.EqualFold(w.Status, "good")}
	return nil
}

// Language is an enabled subtitle language (GET /system/languages).
type Language struct {
	Name  string `json:"name"`
	Code2 string `json:"code2"`
	Code3 string `json:"code3,omitempty"`
}

// ProfileItem is one language of a language profile.
type ProfileItem struct {
	ID               int    `json:"id"`
	Language         string `json:"language"`
	HI               bool   `json:"hi"`
	Forced           bool   `json:"forced"`
	AudioExclude     bool   `json:"audioExclude"`
	AudioOnlyInclude bool   `json:"audioOnlyInclude"`
}

// UnmarshalJSON reads the flags, which Bazarr sends as "True"/"False".
func (p *ProfileItem) UnmarshalJSON(b []byte) error {
	var w struct {
		ID      int      `json:"id"`
		Lang    string   `json:"language"`
		HI      flexBool `json:"hi"`
		Forced  flexBool `json:"forced"`
		Exclude flexBool `json:"audio_exclude"`
		Only    flexBool `json:"audio_only_include"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*p = ProfileItem{ID: w.ID, Language: w.Lang, HI: bool(w.HI), Forced: bool(w.Forced), AudioExclude: bool(w.Exclude), AudioOnlyInclude: bool(w.Only)}
	return nil
}

// Profile is a language profile (GET /system/languages/profiles).
type Profile struct {
	ID             int           `json:"id"`
	Name           string        `json:"name"`
	Cutoff         *int          `json:"cutoff,omitempty"`
	Items          []ProfileItem `json:"items"`
	MustContain    []string      `json:"mustContain,omitempty"`
	MustNotContain []string      `json:"mustNotContain,omitempty"`
	OriginalFormat bool          `json:"originalFormat"`
}

// UnmarshalJSON reads a profile.
func (p *Profile) UnmarshalJSON(b []byte) error {
	var w struct {
		ID             int           `json:"profileId"`
		Name           string        `json:"name"`
		Cutoff         flexNum       `json:"cutoff"`
		Items          []ProfileItem `json:"items"`
		MustContain    []string      `json:"mustContain"`
		MustNotContain []string      `json:"mustNotContain"`
		OriginalFormat flexBool      `json:"originalFormat"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*p = Profile{ID: w.ID, Name: w.Name, Cutoff: w.Cutoff.ptr(), Items: w.Items, MustContain: w.MustContain, MustNotContain: w.MustNotContain, OriginalFormat: bool(w.OriginalFormat)}
	if p.Items == nil {
		p.Items = []ProfileItem{}
	}
	return nil
}

// SeriesInfo is a series row of GET /series: ids, counts and the language
// profile, without its path, overview or images. ProfileID is nil when no
// profile is set: nothing is then ever "missing".
type SeriesInfo struct {
	SeriesID            int      `json:"seriesId"`
	Title               string   `json:"title"`
	Year                int      `json:"year,omitempty"`
	Monitored           bool     `json:"monitored"`
	Ended               bool     `json:"ended"`
	SeriesType          string   `json:"seriesType,omitempty"`
	ProfileID           *int     `json:"profileId,omitempty"`
	EpisodeFileCount    int      `json:"episodeFileCount"`
	EpisodeMissingCount int      `json:"episodeMissingCount"`
	Tags                []string `json:"tags,omitempty"`
}

// UnmarshalJSON reads a series row.
func (s *SeriesInfo) UnmarshalJSON(b []byte) error {
	var w struct {
		ID         int      `json:"sonarrSeriesId"`
		Title      string   `json:"title"`
		Year       flexNum  `json:"year"`
		Monitored  flexBool `json:"monitored"`
		Ended      flexBool `json:"ended"`
		SeriesType string   `json:"seriesType"`
		ProfileID  flexNum  `json:"profileId"`
		Files      int      `json:"episodeFileCount"`
		Missing    int      `json:"episodeMissingCount"`
		Tags       []string `json:"tags"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*s = SeriesInfo{SeriesID: w.ID, Title: w.Title, Year: w.Year.V, Monitored: bool(w.Monitored), Ended: bool(w.Ended), SeriesType: w.SeriesType,
		ProfileID: w.ProfileID.ptr(), EpisodeFileCount: w.Files, EpisodeMissingCount: w.Missing, Tags: w.Tags}
	return nil
}

// EpisodeSubtitles is an episode with the subtitles it has and lacks.
type EpisodeSubtitles struct {
	EpisodeID int        `json:"episodeId"`
	SeriesID  int        `json:"seriesId"`
	Season    int        `json:"season"`
	Episode   int        `json:"episode"`
	Title     string     `json:"title"`
	Monitored bool       `json:"monitored"`
	Subtitles []Subtitle `json:"subtitles"`
	Missing   []SubLang  `json:"missing"`
}

// UnmarshalJSON reads a row of GET /episodes.
func (e *EpisodeSubtitles) UnmarshalJSON(b []byte) error {
	var w struct {
		ID        int        `json:"sonarrEpisodeId"`
		SeriesID  int        `json:"sonarrSeriesId"`
		Season    int        `json:"season"`
		Episode   int        `json:"episode"`
		Title     string     `json:"title"`
		Monitored flexBool   `json:"monitored"`
		Subtitles []Subtitle `json:"subtitles"`
		Missing   []SubLang  `json:"missing_subtitles"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*e = EpisodeSubtitles{EpisodeID: w.ID, SeriesID: w.SeriesID, Season: w.Season, Episode: w.Episode, Title: w.Title, Monitored: bool(w.Monitored), Subtitles: w.Subtitles, Missing: w.Missing}
	if e.Subtitles == nil {
		e.Subtitles = []Subtitle{}
	}
	if e.Missing == nil {
		e.Missing = []SubLang{}
	}
	return nil
}

// MovieSubtitles is a movie row of GET /movies: the language profile and the
// subtitles it has and lacks. ProfileID is nil when no profile is set.
type MovieSubtitles struct {
	MovieID   int        `json:"movieId"`
	Title     string     `json:"title"`
	Year      int        `json:"year,omitempty"`
	Monitored bool       `json:"monitored"`
	ProfileID *int       `json:"profileId,omitempty"`
	Subtitles []Subtitle `json:"subtitles"`
	Missing   []SubLang  `json:"missing"`
	Tags      []string   `json:"tags,omitempty"`
}

// UnmarshalJSON reads a row of GET /movies.
func (m *MovieSubtitles) UnmarshalJSON(b []byte) error {
	var w struct {
		ID        int        `json:"radarrId"`
		Title     string     `json:"title"`
		Year      flexNum    `json:"year"`
		Monitored flexBool   `json:"monitored"`
		ProfileID flexNum    `json:"profileId"`
		Subtitles []Subtitle `json:"subtitles"`
		Missing   []SubLang  `json:"missing_subtitles"`
		Tags      []string   `json:"tags"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*m = MovieSubtitles{MovieID: w.ID, Title: w.Title, Year: w.Year.V, Monitored: bool(w.Monitored), ProfileID: w.ProfileID.ptr(), Subtitles: w.Subtitles, Missing: w.Missing, Tags: w.Tags}
	if m.Subtitles == nil {
		m.Subtitles = []Subtitle{}
	}
	if m.Missing == nil {
		m.Missing = []SubLang{}
	}
	return nil
}

// WantedEpisode is a row of GET /episodes/wanted.
type WantedEpisode struct {
	SeriesID      int       `json:"seriesId"`
	EpisodeID     int       `json:"episodeId"`
	SeriesTitle   string    `json:"seriesTitle"`
	EpisodeNumber string    `json:"episodeNumber"` // "2x5"
	EpisodeTitle  string    `json:"episodeTitle"`
	SeriesType    string    `json:"seriesType,omitempty"`
	Missing       []SubLang `json:"missing"`
	Tags          []string  `json:"tags,omitempty"`
}

// UnmarshalJSON reads a wanted episode row.
func (w *WantedEpisode) UnmarshalJSON(b []byte) error {
	var x struct {
		SeriesID  int       `json:"sonarrSeriesId"`
		EpisodeID int       `json:"sonarrEpisodeId"`
		Series    string    `json:"seriesTitle"`
		Number    string    `json:"episode_number"`
		Episode   string    `json:"episodeTitle"`
		Type      string    `json:"seriesType"`
		Missing   []SubLang `json:"missing_subtitles"`
		Tags      []string  `json:"tags"`
	}
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	*w = WantedEpisode{SeriesID: x.SeriesID, EpisodeID: x.EpisodeID, SeriesTitle: x.Series, EpisodeNumber: x.Number, EpisodeTitle: x.Episode, SeriesType: x.Type, Missing: x.Missing, Tags: x.Tags}
	if w.Missing == nil {
		w.Missing = []SubLang{}
	}
	return nil
}

// WantedMovie is a row of GET /movies/wanted.
type WantedMovie struct {
	MovieID int       `json:"movieId"`
	Title   string    `json:"title"`
	Missing []SubLang `json:"missing"`
	Tags    []string  `json:"tags,omitempty"`
}

// UnmarshalJSON reads a wanted movie row.
func (w *WantedMovie) UnmarshalJSON(b []byte) error {
	var x struct {
		ID      int       `json:"radarrId"`
		Title   string    `json:"title"`
		Missing []SubLang `json:"missing_subtitles"`
		Tags    []string  `json:"tags"`
	}
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	*w = WantedMovie{MovieID: x.ID, Title: x.Title, Missing: x.Missing, Tags: x.Tags}
	if w.Missing == nil {
		w.Missing = []SubLang{}
	}
	return nil
}

// WantedEpisodePage is one page of wanted episodes.
type WantedEpisodePage struct {
	Start    int             `json:"start"`
	Length   int             `json:"length"`
	Total    int             `json:"total"`
	HasMore  bool            `json:"hasMore"`
	Episodes []WantedEpisode `json:"episodes"`
}

// WantedMoviePage is one page of wanted movies.
type WantedMoviePage struct {
	Start   int           `json:"start"`
	Length  int           `json:"length"`
	Total   int           `json:"total"`
	HasMore bool          `json:"hasMore"`
	Movies  []WantedMovie `json:"movies"`
}

// History actions (research §1.6): the numbers Bazarr sends, by name.
var actionNames = map[int]string{
	0: "deleted", 1: "downloaded", 2: "manual", 3: "upgraded", 4: "uploaded", 5: "synced", 6: "translated", 7: "extracted",
}

// ActionName returns the name of a history action number, "unknown (N)" for
// one this client has no name for.
func ActionName(n int) string {
	if s, ok := actionNames[n]; ok {
		return s
	}
	return fmt.Sprintf("unknown (%d)", n)
}

// HistoryEntry is one row of the episode or movie subtitle history. Exactly
// one of EpisodeID and MovieID is set. When is in UTC (zero when Bazarr's
// time could not be read).
type HistoryEntry struct {
	SeriesID      int       `json:"seriesId,omitempty"`
	EpisodeID     int       `json:"episodeId,omitempty"`
	MovieID       int       `json:"movieId,omitempty"`
	Title         string    `json:"title"` // the series or the movie
	EpisodeNumber string    `json:"episodeNumber,omitempty"`
	EpisodeTitle  string    `json:"episodeTitle,omitempty"`
	When          time.Time `json:"when,omitzero"`
	Action        string    `json:"action"`
	ActionCode    int       `json:"actionCode"`
	Provider      string    `json:"provider,omitempty"`
	Language      SubLang   `json:"language"`
	Score         *float64  `json:"score,omitempty"` // percent
	Description   string    `json:"description,omitempty"`
	SubtitlesPath string    `json:"subtitlesPath,omitempty"`
	Upgradable    bool      `json:"upgradable"`
	Blacklisted   bool      `json:"blacklisted"`
	Matches       []string  `json:"matches,omitempty"`
	DontMatches   []string  `json:"dontMatches,omitempty"`
}

// historyWire is a row of either history list; When is filled in by the
// reader, which knows the time zone.
type historyWire struct {
	SeriesID      int       `json:"sonarrSeriesId"`
	EpisodeID     int       `json:"sonarrEpisodeId"`
	MovieID       int       `json:"radarrId"`
	SeriesTitle   string    `json:"seriesTitle"`
	MovieTitle    string    `json:"title"`
	EpisodeNumber string    `json:"episode_number"`
	EpisodeTitle  string    `json:"episodeTitle"`
	Parsed        string    `json:"parsed_timestamp"`
	Action        int       `json:"action"`
	Provider      *string   `json:"provider"`
	Language      SubLang   `json:"language"`
	Score         flexScore `json:"score"`
	Description   string    `json:"description"`
	SubtitlesPath *string   `json:"subtitles_path"`
	Upgradable    flexBool  `json:"upgradable"`
	Blacklisted   flexBool  `json:"blacklisted"`
	Matches       []string  `json:"matches"`
	DontMatches   []string  `json:"dont_matches"`
}

func (w historyWire) entry(loc *time.Location) HistoryEntry {
	e := HistoryEntry{SeriesID: w.SeriesID, EpisodeID: w.EpisodeID, MovieID: w.MovieID, EpisodeNumber: w.EpisodeNumber, EpisodeTitle: w.EpisodeTitle,
		When: parseLocal(w.Parsed, loc), Action: ActionName(w.Action), ActionCode: w.Action, Language: w.Language, Score: w.Score.ptr(),
		Description: w.Description, Upgradable: bool(w.Upgradable), Blacklisted: bool(w.Blacklisted), Matches: w.Matches, DontMatches: w.DontMatches}
	e.Title = w.SeriesTitle
	if w.MovieID != 0 {
		e.Title = w.MovieTitle
	}
	if w.Provider != nil {
		e.Provider = *w.Provider
	}
	if w.SubtitlesPath != nil {
		e.SubtitlesPath = *w.SubtitlesPath
	}
	return e
}

// HistoryPage is a page of subtitle history, newest first. TimeZone is the
// zone Bazarr's times were read in; ZoneAssumed is set when Bazarr reported
// none this client knows, and UTC was used.
type HistoryPage struct {
	Start       int            `json:"start"`
	Length      int            `json:"length"`
	Total       int            `json:"total"`
	HasMore     bool           `json:"hasMore"`
	TimeZone    string         `json:"timeZone"`
	ZoneAssumed bool           `json:"zoneAssumed,omitempty"`
	Scanned     int            `json:"scanned,omitempty"` // rows read to filter by series
	Entries     []HistoryEntry `json:"entries"`
}

// Job is a row of GET /system/jobs. Name is free text with titles and file
// paths; ProgressMessage may hold a failure text.
type Job struct {
	ID              int       `json:"id"`
	Name            string    `json:"name"`
	Status          string    `json:"status"`
	LastRun         time.Time `json:"lastRun,omitzero"`
	Cancellable     bool      `json:"cancellable,omitempty"`
	Progress        int       `json:"progress,omitempty"`
	ProgressMax     int       `json:"progressMax,omitempty"`
	ProgressMessage string    `json:"progressMessage,omitempty"`
	Duration        int       `json:"duration,omitempty"`
}

// UnmarshalJSON reads a job row.
func (j *Job) UnmarshalJSON(b []byte) error {
	var w struct {
		ID          int      `json:"job_id"`
		Name        string   `json:"job_name"`
		Status      string   `json:"status"`
		LastRun     string   `json:"last_run_time"`
		Cancellable flexBool `json:"is_cancellable"`
		Value       int      `json:"progress_value"`
		Max         int      `json:"progress_max"`
		Message     string   `json:"progress_message"`
		Duration    int      `json:"duration"`
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*j = Job{ID: w.ID, Name: w.Name, Status: w.Status, LastRun: parseLocal(w.LastRun, time.UTC), Cancellable: bool(w.Cancellable),
		Progress: w.Value, ProgressMax: w.Max, ProgressMessage: w.Message, Duration: w.Duration}
	return nil
}

// JobList is the jobs of one status, newest first and capped. Total is how
// many Bazarr holds with that status.
type JobList struct {
	Status string `json:"status"`
	Total  int    `json:"total"`
	Jobs   []Job  `json:"jobs"`
}

// JobCount is the number of jobs with one status.
type JobCount struct {
	Status string `json:"status"`
	Count  int    `json:"count"`
}
