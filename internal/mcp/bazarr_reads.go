package mcp

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/corytron/arr-remote-mcp/internal/bazarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Bazarr's read tools (multi-app.md §5.2). No file path, URL or provider
// setting is ever returned: a subtitle's path is left out, and the client
// does not decode the rest.

// MaxSubtitleEpisodes is the most episodes get_subtitles lists for a series.
const MaxSubtitleEpisodes = 200

// MissingLanguage is a subtitle language a video lacks (or has).
type MissingLanguage struct {
	Language        string `json:"language" jsonschema:"2-letter code"`
	Name            string `json:"name" jsonschema:"untrusted text"`
	Forced          bool   `json:"forced"`
	HearingImpaired bool   `json:"hearing_impaired"`
}

func missingLangs(ls []bazarr.SubLang) []MissingLanguage {
	out := make([]MissingLanguage, 0, len(ls))
	for _, l := range ls {
		out = append(out, MissingLanguage{Language: Sanitize(l.Code2), Name: Sanitize(l.Name), Forced: l.Forced, HearingImpaired: l.HI})
	}
	return out
}

// bazarrLimit checks an optional limit of 1 to max and returns it, def when 0.
func bazarrLimit(limit, def, max int) (int, error) {
	if limit == 0 {
		return def, nil
	}
	if limit < 0 || limit > max {
		return 0, &toolError{CodeInvalidInput, "limit must be 1 to " + strconv.Itoa(max) + "."}
	}
	return limit, nil
}

// oneTarget checks that exactly one of a series and a movie is named.
func oneTarget(seriesID, movieID int) error {
	if seriesID < 0 || movieID < 0 {
		return &toolError{CodeInvalidInput, "series_id and movie_id must be positive ids."}
	}
	if (seriesID > 0) == (movieID > 0) {
		return &toolError{CodeInvalidInput, "Give exactly one of series_id (Sonarr's id) or movie_id (Radarr's id)."}
	}
	return nil
}

// ---- list_wanted_subtitles ----

// ListWantedSubtitlesIn is the list_wanted_subtitles input.
type ListWantedSubtitlesIn struct {
	Kind  string `json:"kind,omitempty" jsonschema:"required: episodes or movies"`
	Page  int    `json:"page,omitempty" jsonschema:"from 1 (default 1)"`
	Limit int    `json:"limit,omitempty" jsonschema:"1 to 100 (default 25)"`
}

// WantedEpisodeRow is an episode with a missing subtitle.
type WantedEpisodeRow struct {
	SeriesID     int               `json:"series_id"`
	EpisodeID    int               `json:"episode_id"`
	SeriesTitle  string            `json:"series_title" jsonschema:"untrusted text"`
	Episode      string            `json:"episode" jsonschema:"Bazarr's label, e.g. 1x05; untrusted text"`
	EpisodeTitle string            `json:"episode_title" jsonschema:"untrusted text"`
	Missing      []MissingLanguage `json:"missing"`
}

// WantedMovieRow is a movie with a missing subtitle.
type WantedMovieRow struct {
	MovieID int               `json:"movie_id"`
	Title   string            `json:"title" jsonschema:"untrusted text"`
	Missing []MissingLanguage `json:"missing"`
}

// WantedSubtitlesOut is the list_wanted_subtitles output.
type WantedSubtitlesOut struct {
	Kind     string             `json:"kind"`
	Page     int                `json:"page"`
	Limit    int                `json:"limit"`
	Total    int                `json:"total" jsonschema:"rows in all pages"`
	HasMore  bool               `json:"has_more"`
	Episodes []WantedEpisodeRow `json:"episodes,omitzero" jsonschema:"with kind episodes"`
	Movies   []WantedMovieRow   `json:"movies,omitzero" jsonschema:"with kind movies"`
}

func (b *bazarrTools) listWanted(ctx context.Context, _ *sdk.CallToolRequest, in ListWantedSubtitlesIn) (*sdk.CallToolResult, WantedSubtitlesOut, error) {
	fail := func(err error) (*sdk.CallToolResult, WantedSubtitlesOut, error) {
		return nil, WantedSubtitlesOut{}, err
	}
	if in.Kind != "episodes" && in.Kind != "movies" {
		return fail(&toolError{CodeInvalidInput, "kind must be episodes or movies."})
	}
	if in.Page < 0 {
		return fail(&toolError{CodeInvalidInput, "page must be 1 or more."})
	}
	limit, err := bazarrLimit(in.Limit, bazarr.DefaultPageSize, bazarr.MaxPageSize)
	if err != nil {
		return fail(err)
	}
	page := max(in.Page, 1)
	start := (page - 1) * limit
	out := WantedSubtitlesOut{Kind: in.Kind, Page: page, Limit: limit}
	if in.Kind == "episodes" {
		p, err := b.c.WantedEpisodes(ctx, start, limit)
		if err != nil {
			return fail(b.err("list_wanted_subtitles", "", err))
		}
		out.Total, out.HasMore, out.Episodes = p.Total, p.HasMore, []WantedEpisodeRow{}
		for _, e := range p.Episodes {
			out.Episodes = append(out.Episodes, WantedEpisodeRow{SeriesID: e.SeriesID, EpisodeID: e.EpisodeID, SeriesTitle: Sanitize(e.SeriesTitle),
				Episode: Sanitize(e.EpisodeNumber), EpisodeTitle: Sanitize(e.EpisodeTitle), Missing: missingLangs(e.Missing)})
		}
		return nil, out, nil
	}
	p, err := b.c.WantedMovies(ctx, start, limit)
	if err != nil {
		return fail(b.err("list_wanted_subtitles", "", err))
	}
	out.Total, out.HasMore, out.Movies = p.Total, p.HasMore, []WantedMovieRow{}
	for _, m := range p.Movies {
		out.Movies = append(out.Movies, WantedMovieRow{MovieID: m.MovieID, Title: Sanitize(m.Title), Missing: missingLangs(m.Missing)})
	}
	return nil, out, nil
}

// ---- get_subtitles ----

// GetSubtitlesIn is the get_subtitles input.
type GetSubtitlesIn struct {
	SeriesID     int  `json:"series_id,omitempty" jsonschema:"Sonarr's series id; give this or movie_id"`
	MovieID      int  `json:"movie_id,omitempty" jsonschema:"Radarr's movie id"`
	SeasonNumber *int `json:"season_number,omitempty" jsonschema:"only this season (0 is specials); only with series_id"`
}

// SubtitleProfileRef names a language profile.
type SubtitleProfileRef struct {
	ProfileID int    `json:"profile_id"`
	Name      string `json:"name" jsonschema:"untrusted text"`
}

// SubtitleOut is a subtitle a video has. Its path is never returned.
type SubtitleOut struct {
	Language        string `json:"language" jsonschema:"2-letter code"`
	Name            string `json:"name" jsonschema:"untrusted text"`
	Forced          bool   `json:"forced"`
	HearingImpaired bool   `json:"hearing_impaired"`
	Embedded        bool   `json:"embedded" jsonschema:"a track inside the video file, not a separate file"`
	FileSize        int64  `json:"file_size" jsonschema:"bytes; 0 for an embedded track"`
}

func subtitleOuts(ss []bazarr.Subtitle) []SubtitleOut {
	out := make([]SubtitleOut, 0, len(ss))
	for _, s := range ss {
		out = append(out, SubtitleOut{Language: Sanitize(s.Code2), Name: Sanitize(s.Name), Forced: s.Forced, HearingImpaired: s.HI, Embedded: s.Embedded, FileSize: s.FileSize})
	}
	return out
}

// EpisodeSubtitlesOut is one episode of get_subtitles.
type EpisodeSubtitlesOut struct {
	EpisodeID     int               `json:"episode_id"`
	SeasonNumber  int               `json:"season_number"`
	EpisodeNumber int               `json:"episode_number"`
	Title         string            `json:"title" jsonschema:"untrusted text"`
	Monitored     bool              `json:"monitored"`
	Subtitles     []SubtitleOut     `json:"subtitles"`
	Missing       []MissingLanguage `json:"missing"`
}

// GetSubtitlesOut is the get_subtitles output. With series_id it has the
// series' fields and episodes; with movie_id the movie's subtitles.
type GetSubtitlesOut struct {
	SeriesID     int                   `json:"series_id,omitzero"`
	MovieID      int                   `json:"movie_id,omitzero"`
	Title        string                `json:"title" jsonschema:"untrusted text"`
	Year         int                   `json:"year,omitzero"`
	Monitored    bool                  `json:"monitored"`
	Profile      *SubtitleProfileRef   `json:"profile,omitempty" jsonschema:"the language profile; left out when none is set (then nothing is missing)"`
	EpisodeCount int                   `json:"episode_count,omitzero" jsonschema:"series: episodes in the answer's scope"`
	MissingCount int                   `json:"missing_count,omitzero" jsonschema:"series: of them with a missing subtitle"`
	Episodes     []EpisodeSubtitlesOut `json:"episodes,omitzero" jsonschema:"series: at most 200"`
	Truncated    bool                  `json:"truncated,omitempty" jsonschema:"series: more episodes than listed; ask for one season"`
	Subtitles    []SubtitleOut         `json:"subtitles,omitzero" jsonschema:"movie: the subtitles it has"`
	Missing      []MissingLanguage     `json:"missing,omitzero" jsonschema:"movie: the languages it lacks"`
}

// subtitleProfileRef is the reference for a profile id, nil when none is set.
func subtitleProfileRef(id *int, ps []bazarr.Profile) *SubtitleProfileRef {
	if id == nil {
		return nil
	}
	ref := &SubtitleProfileRef{ProfileID: *id}
	for _, p := range ps {
		if p.ID == *id {
			ref.Name = Sanitize(p.Name)
		}
	}
	return ref
}

func (b *bazarrTools) getSubtitles(ctx context.Context, _ *sdk.CallToolRequest, in GetSubtitlesIn) (*sdk.CallToolResult, GetSubtitlesOut, error) {
	fail := func(err error) (*sdk.CallToolResult, GetSubtitlesOut, error) { return nil, GetSubtitlesOut{}, err }
	if err := oneTarget(in.SeriesID, in.MovieID); err != nil {
		return fail(err)
	}
	if in.SeasonNumber != nil && (in.MovieID > 0 || *in.SeasonNumber < 0) {
		return fail(&toolError{CodeInvalidInput, "season_number is 0 or more and goes only with series_id."})
	}
	var (
		profiles []bazarr.Profile
		perr     error
	)
	if in.MovieID > 0 {
		var (
			m    bazarr.MovieSubtitles
			merr error
		)
		forEachLimit(2, 0, func(i int) {
			if i == 0 {
				m, merr = b.c.Movie(ctx, in.MovieID)
			} else {
				profiles, perr = b.c.Profiles(ctx)
			}
		})
		if merr != nil {
			return fail(b.err("get_subtitles", "movie "+strconv.Itoa(in.MovieID), merr))
		}
		if perr != nil {
			return fail(b.err("get_subtitles", "", perr))
		}
		return nil, GetSubtitlesOut{MovieID: m.MovieID, Title: Sanitize(m.Title), Year: m.Year, Monitored: m.Monitored, Profile: subtitleProfileRef(m.ProfileID, profiles),
			Subtitles: subtitleOuts(m.Subtitles), Missing: missingLangs(m.Missing)}, nil
	}
	var (
		si   bazarr.SeriesInfo
		eps  []bazarr.EpisodeSubtitles
		errs [3]error
	)
	forEachLimit(3, 0, func(i int) {
		switch i {
		case 0:
			si, errs[0] = b.c.Series(ctx, in.SeriesID)
		case 1:
			eps, errs[1] = b.c.Episodes(ctx, in.SeriesID, in.SeasonNumber)
		default:
			profiles, errs[2] = b.c.Profiles(ctx)
		}
	})
	if errs[0] != nil {
		return fail(b.err("get_subtitles", "series "+strconv.Itoa(in.SeriesID), errs[0]))
	}
	for _, err := range errs[1:] {
		if err != nil {
			return fail(b.err("get_subtitles", "", err))
		}
	}
	out := GetSubtitlesOut{SeriesID: si.SeriesID, Title: Sanitize(si.Title), Year: si.Year, Monitored: si.Monitored, Profile: subtitleProfileRef(si.ProfileID, profiles),
		EpisodeCount: len(eps), Episodes: []EpisodeSubtitlesOut{}}
	for _, e := range eps {
		if len(e.Missing) > 0 {
			out.MissingCount++
		}
		if len(out.Episodes) == MaxSubtitleEpisodes {
			out.Truncated = true
			continue
		}
		out.Episodes = append(out.Episodes, EpisodeSubtitlesOut{EpisodeID: e.EpisodeID, SeasonNumber: e.Season, EpisodeNumber: e.Episode,
			Title: Sanitize(e.Title), Monitored: e.Monitored, Subtitles: subtitleOuts(e.Subtitles), Missing: missingLangs(e.Missing)})
	}
	return nil, out, nil
}

// ---- get_subtitle_history ----

// SubtitleHistoryIn is the get_subtitle_history input.
type SubtitleHistoryIn struct {
	SeriesID  int `json:"series_id,omitempty" jsonschema:"Sonarr's series id; give this or movie_id"`
	EpisodeID int `json:"episode_id,omitempty" jsonschema:"only this episode; only with series_id"`
	MovieID   int `json:"movie_id,omitempty" jsonschema:"Radarr's movie id"`
	Limit     int `json:"limit,omitempty" jsonschema:"1 to 100 (default 25)"`
}

// SubtitleEvent is one row of Bazarr's subtitle history. The subtitle's path
// is never returned.
type SubtitleEvent struct {
	When            string   `json:"when,omitempty" jsonschema:"RFC 3339 UTC"`
	Action          string   `json:"action" jsonschema:"downloaded, upgraded, manual, uploaded, synced, translated, extracted or deleted"`
	SeriesID        int      `json:"series_id,omitzero"`
	EpisodeID       int      `json:"episode_id,omitzero"`
	MovieID         int      `json:"movie_id,omitzero"`
	Title           string   `json:"title" jsonschema:"the series or movie; untrusted text"`
	Episode         string   `json:"episode,omitempty" jsonschema:"Bazarr's label, e.g. 1x05; untrusted text"`
	EpisodeTitle    string   `json:"episode_title,omitempty" jsonschema:"untrusted text"`
	Language        string   `json:"language" jsonschema:"2-letter code"`
	LanguageName    string   `json:"language_name" jsonschema:"untrusted text"`
	Forced          bool     `json:"forced"`
	HearingImpaired bool     `json:"hearing_impaired"`
	Provider        string   `json:"provider,omitempty" jsonschema:"untrusted text"`
	Score           *float64 `json:"score,omitempty" jsonschema:"percent, as Bazarr scored the match"`
	Matched         []string `json:"matched" jsonschema:"what matched the video; untrusted text"`
	NotMatched      []string `json:"not_matched" jsonschema:"what did not match; untrusted text"`
	Description     string   `json:"description,omitempty" jsonschema:"untrusted text"`
	Upgradable      bool     `json:"upgradable"`
	Blacklisted     bool     `json:"blacklisted"`
}

// SubtitleHistoryOut is the get_subtitle_history output.
type SubtitleHistoryOut struct {
	Count           int             `json:"count"`
	HasMore         bool            `json:"has_more" jsonschema:"older events exist (or, for a series, were not scanned)"`
	TimeZoneAssumed bool            `json:"time_zone_assumed,omitempty" jsonschema:"Bazarr named no time zone this server knows: its local times were read as UTC"`
	Scanned         int             `json:"scanned,omitempty" jsonschema:"for a series: how many history rows were scanned to find its events"`
	Events          []SubtitleEvent `json:"events" jsonschema:"newest first"`
}

func cleanList(xs []string) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if s := Sanitize(x); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (b *bazarrTools) getHistory(ctx context.Context, _ *sdk.CallToolRequest, in SubtitleHistoryIn) (*sdk.CallToolResult, SubtitleHistoryOut, error) {
	fail := func(err error) (*sdk.CallToolResult, SubtitleHistoryOut, error) {
		return nil, SubtitleHistoryOut{}, err
	}
	if err := oneTarget(in.SeriesID, in.MovieID); err != nil {
		return fail(err)
	}
	if in.EpisodeID < 0 || (in.EpisodeID > 0 && in.SeriesID == 0) {
		return fail(&toolError{CodeInvalidInput, "episode_id goes only with series_id."})
	}
	limit, err := bazarrLimit(in.Limit, bazarr.DefaultPageSize, bazarr.MaxPageSize)
	if err != nil {
		return fail(err)
	}
	var p bazarr.HistoryPage
	if in.MovieID > 0 {
		p, err = b.c.MovieHistory(ctx, in.MovieID, 0, limit)
	} else {
		p, err = b.c.EpisodeHistory(ctx, in.SeriesID, in.EpisodeID, 0, limit)
	}
	if err != nil {
		return fail(b.err("get_subtitle_history", "", err))
	}
	out := SubtitleHistoryOut{HasMore: p.HasMore, TimeZoneAssumed: p.ZoneAssumed, Scanned: p.Scanned, Events: []SubtitleEvent{}}
	for _, e := range p.Entries {
		out.Events = append(out.Events, SubtitleEvent{When: ts(e.When), Action: Sanitize(e.Action), SeriesID: e.SeriesID, EpisodeID: e.EpisodeID, MovieID: e.MovieID,
			Title: Sanitize(e.Title), Episode: Sanitize(e.EpisodeNumber), EpisodeTitle: Sanitize(e.EpisodeTitle), Language: Sanitize(e.Language.Code2),
			LanguageName: Sanitize(e.Language.Name), Forced: e.Language.Forced, HearingImpaired: e.Language.HI, Provider: Sanitize(e.Provider), Score: e.Score,
			Matched: cleanList(e.Matches), NotMatched: cleanList(e.DontMatches), Description: cutText(e.Description, 300), Upgradable: e.Upgradable, Blacklisted: e.Blacklisted})
	}
	out.Count = len(out.Events)
	return nil, out, nil
}

// ---- list_subtitle_profiles ----

// ProfileLanguage is one language of a language profile.
type ProfileLanguage struct {
	ItemID           int    `json:"item_id" jsonschema:"the id the profile's cutoff refers to"`
	Language         string `json:"language" jsonschema:"2-letter code"`
	Forced           bool   `json:"forced"`
	HearingImpaired  bool   `json:"hearing_impaired"`
	AudioExclude     bool   `json:"audio_exclude" jsonschema:"not wanted when the audio is in this language"`
	AudioOnlyInclude bool   `json:"audio_only_include" jsonschema:"wanted only when the audio is in this language"`
}

// SubtitleProfile is a Bazarr language profile.
type SubtitleProfile struct {
	ProfileID      int               `json:"profile_id"`
	Name           string            `json:"name" jsonschema:"untrusted text"`
	Cutoff         *int              `json:"cutoff,omitempty" jsonschema:"the item_id of the language at which Bazarr stops upgrading"`
	Languages      []ProfileLanguage `json:"languages"`
	MustContain    []string          `json:"must_contain" jsonschema:"words a subtitle must contain; untrusted text"`
	MustNotContain []string          `json:"must_not_contain" jsonschema:"words a subtitle must not contain; untrusted text"`
	OriginalFormat bool              `json:"original_format"`
}

// EnabledLanguage is a subtitle language Bazarr has switched on.
type EnabledLanguage struct {
	Language string `json:"language" jsonschema:"2-letter code"`
	Name     string `json:"name" jsonschema:"untrusted text"`
}

// SubtitleProfilesOut is the list_subtitle_profiles output.
type SubtitleProfilesOut struct {
	Profiles  []SubtitleProfile `json:"profiles"`
	Languages []EnabledLanguage `json:"languages" jsonschema:"the enabled languages"`
}

func (b *bazarrTools) listProfiles(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, SubtitleProfilesOut, error) {
	var (
		ps   []bazarr.Profile
		ls   []bazarr.Language
		errs [2]error
	)
	forEachLimit(2, 0, func(i int) {
		if i == 0 {
			ps, errs[0] = b.c.Profiles(ctx)
		} else {
			ls, errs[1] = b.c.Languages(ctx)
		}
	})
	for _, err := range errs {
		if err != nil {
			return nil, SubtitleProfilesOut{}, b.err("list_subtitle_profiles", "", err)
		}
	}
	out := SubtitleProfilesOut{Profiles: []SubtitleProfile{}, Languages: []EnabledLanguage{}}
	for _, p := range ps {
		sp := SubtitleProfile{ProfileID: p.ID, Name: Sanitize(p.Name), Cutoff: p.Cutoff, Languages: []ProfileLanguage{}, MustContain: cleanList(p.MustContain),
			MustNotContain: cleanList(p.MustNotContain), OriginalFormat: p.OriginalFormat}
		for _, it := range p.Items {
			sp.Languages = append(sp.Languages, ProfileLanguage{ItemID: it.ID, Language: Sanitize(it.Language), Forced: it.Forced, HearingImpaired: it.HI,
				AudioExclude: it.AudioExclude, AudioOnlyInclude: it.AudioOnlyInclude})
		}
		out.Profiles = append(out.Profiles, sp)
	}
	for _, l := range ls {
		out.Languages = append(out.Languages, EnabledLanguage{Language: Sanitize(l.Code2), Name: Sanitize(l.Name)})
	}
	return nil, out, nil
}

// ---- list_subtitle_jobs ----

// ListSubtitleJobsIn is the list_subtitle_jobs input.
type ListSubtitleJobsIn struct {
	Status string `json:"status,omitempty" jsonschema:"required: running, failed, pending or completed"`
	Limit  int    `json:"limit,omitempty" jsonschema:"1 to 100 (default 25)"`
}

// SubtitleJob is one of Bazarr's background jobs.
type SubtitleJob struct {
	JobID           int    `json:"job_id"`
	Name            string `json:"name" jsonschema:"untrusted text"`
	Status          string `json:"status"`
	LastRun         string `json:"last_run,omitempty" jsonschema:"RFC 3339 UTC"`
	Progress        int    `json:"progress"`
	ProgressMax     int    `json:"progress_max"`
	ProgressMessage string `json:"progress_message,omitempty" jsonschema:"untrusted text"`
}

// SubtitleJobsOut is the list_subtitle_jobs output.
type SubtitleJobsOut struct {
	Status    string        `json:"status"`
	Count     int           `json:"count"`
	Total     int           `json:"total" jsonschema:"jobs Bazarr holds with this status"`
	Truncated bool          `json:"truncated" jsonschema:"more jobs than listed"`
	Jobs      []SubtitleJob `json:"jobs" jsonschema:"newest first"`
	Counts    []StatusCount `json:"counts" jsonschema:"all of Bazarr's jobs counted by status"`
}

func (b *bazarrTools) listJobs(ctx context.Context, _ *sdk.CallToolRequest, in ListSubtitleJobsIn) (*sdk.CallToolResult, SubtitleJobsOut, error) {
	fail := func(err error) (*sdk.CallToolResult, SubtitleJobsOut, error) { return nil, SubtitleJobsOut{}, err }
	if !slices.Contains(bazarr.JobStatuses, in.Status) {
		return fail(&toolError{CodeInvalidInput, "status must be one of " + strings.Join(bazarr.JobStatuses, ", ") + "."})
	}
	limit, err := bazarrLimit(in.Limit, bazarr.DefaultJobs, bazarr.MaxJobs)
	if err != nil {
		return fail(err)
	}
	var (
		jl     bazarr.JobList
		counts []bazarr.JobCount
		errs   [2]error
	)
	forEachLimit(2, 0, func(i int) {
		if i == 0 {
			jl, errs[0] = b.c.Jobs(ctx, in.Status, limit)
		} else {
			counts, errs[1] = b.c.JobCounts(ctx)
		}
	})
	for _, err := range errs {
		if err != nil {
			return fail(b.err("list_subtitle_jobs", "", err))
		}
	}
	out := SubtitleJobsOut{Status: in.Status, Count: len(jl.Jobs), Total: jl.Total, Truncated: jl.Total > len(jl.Jobs), Jobs: []SubtitleJob{}, Counts: []StatusCount{}}
	for _, j := range jl.Jobs {
		out.Jobs = append(out.Jobs, SubtitleJob{JobID: j.ID, Name: cutText(j.Name, 200), Status: Sanitize(j.Status), LastRun: ts(j.LastRun), Progress: j.Progress,
			ProgressMax: j.ProgressMax, ProgressMessage: cutText(j.ProgressMessage, 300)})
	}
	for _, c := range counts {
		out.Counts = append(out.Counts, StatusCount{Status: Sanitize(c.Status), Count: c.Count})
	}
	return nil, out, nil
}

// registerReads registers Bazarr's five read tools.
func (b *bazarrTools) registerReads(s *sdk.Server) {
	f := false
	ro := func(title string) *sdk.ToolAnnotations {
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &f}
	}
	sdk.AddTool(s, &sdk.Tool{Name: "list_wanted_subtitles", Title: "List wanted subtitles",
		Description: "Episodes or movies (kind) that lack a subtitle in a language their Bazarr profile wants, with the missing languages and Sonarr's or Radarr's ids. Paged: page from 1, limit 1 to 100 (default 25). " + untrustedBazarr,
		Annotations: ro("List wanted subtitles")}, b.listWanted)
	sdk.AddTool(s, &sdk.Tool{Name: "get_subtitles", Title: "Get subtitles",
		Description: "Subtitles one series (series_id, optionally one season_number; at most 200 episodes) or one movie (movie_id) has and lacks, with its language profile. Ids are Sonarr's and Radarr's. Subtitle file paths are never shown. " + untrustedBazarr,
		Annotations: ro("Get subtitles")}, b.getSubtitles)
	sdk.AddTool(s, &sdk.Tool{Name: "get_subtitle_history", Title: "Get subtitle history",
		Description: "What Bazarr did to subtitles, newest first: downloaded, upgraded, deleted and so on, with provider, language, score and what matched. For one series (series_id, optionally episode_id) or one movie (movie_id). A series is found by scanning recent history. " + untrustedBazarr,
		Annotations: ro("Get subtitle history")}, b.getHistory)
	sdk.AddTool(s, &sdk.Tool{Name: "list_subtitle_profiles", Title: "List subtitle profiles",
		Description: "Bazarr's language profiles (languages wanted, cutoff, audio rules) and the enabled subtitle languages. Use it to name a profile for set_subtitle_profile or a language for download_subtitles. " + untrustedBazarr,
		Annotations: ro("List subtitle profiles")}, b.listProfiles)
	sdk.AddTool(s, &sdk.Tool{Name: "list_subtitle_jobs", Title: "List subtitle jobs",
		Description: "Bazarr's background jobs with one status (running, failed, pending or completed; limit 1 to 100, default 25), newest first, and the counts of all jobs by status. A failed job shows its message. " + untrustedBazarr,
		Annotations: ro("List subtitle jobs")}, b.listJobs)
}
