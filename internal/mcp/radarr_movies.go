package mcp

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/corytron/arr-remote-mcp/internal/radarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Radarr's own read tools (multi-app.md §5.2): list_movies, get_movie,
// lookup_movie and list_collections. They are registered only when Radarr
// is configured. No image, trailer, website or rating link is ever
// returned: the client does not decode them.

// Limits of the movie tools.
const (
	DefaultMovieLimit      = 200
	MaxMovieLimit          = 500
	MaxAlternateTitles     = 20
	MaxLookupOverview      = 300
	DefaultCollectionLimit = 50
	MaxCollectionLimit     = 100
	MaxMissingMovies       = 10
)

// radarrProfileNames maps profile ids to names.
func radarrProfileNames(ps []radarr.QualityProfile) map[int]string {
	m := make(map[int]string, len(ps))
	for _, p := range ps {
		m[p.ID] = Sanitize(p.Name)
	}
	return m
}

// MovieRow is one movie of list_movies. The fields below the first group are
// left out of the compact rows; get_movie always has them.
type MovieRow struct {
	MovieID   int    `json:"movie_id"`
	Title     string `json:"title" jsonschema:"untrusted text"`
	Year      int    `json:"year"`
	Status    string `json:"status" jsonschema:"tba, announced, inCinemas, released or deleted"`
	Monitored bool   `json:"monitored"`
	HasFile   bool   `json:"has_file"`
	SizeBytes int64  `json:"size_bytes"`

	// detail: true only.
	TmdbID              int    `json:"tmdb_id,omitempty"`
	ImdbID              string `json:"imdb_id,omitempty"`
	MinimumAvailability string `json:"minimum_availability,omitempty" jsonschema:"tba, announced, inCinemas or released"`
	IsAvailable         *bool  `json:"is_available,omitempty" jsonschema:"whether the minimum availability has been reached"`
	QualityProfile      string `json:"quality_profile,omitempty"`
	Quality             string `json:"quality,omitempty" jsonschema:"the file's quality, when it has a file"`
	Path                string `json:"path,omitempty" jsonschema:"untrusted text"`
	Collection          string `json:"collection,omitempty" jsonschema:"the collection's title; untrusted text"`
	Added               string `json:"added,omitempty"`
}

// movieRow shapes a movie; detail adds the second group.
func movieRow(m radarr.MovieSummary, profiles map[int]string, detail bool) MovieRow {
	row := MovieRow{MovieID: m.ID, Title: Sanitize(m.Title), Year: m.Year, Status: Sanitize(m.Status), Monitored: m.Monitored,
		HasFile: m.HasFile, SizeBytes: m.SizeOnDisk}
	if !detail {
		return row
	}
	avail := m.IsAvailable
	row.TmdbID, row.ImdbID, row.MinimumAvailability, row.IsAvailable = m.TmdbID, Sanitize(m.ImdbID), Sanitize(m.MinimumAvailability), &avail
	row.QualityProfile, row.Path, row.Added = profiles[m.QualityProfileID], Sanitize(m.Path), sonarrTime(m.Added)
	if m.Collection != nil {
		row.Collection = Sanitize(m.Collection.Title)
	}
	if m.File != nil {
		row.Quality = rQuality(m.File.Quality)
	}
	return row
}

// ---- list_movies ----

// ListMoviesIn is the list_movies input.
type ListMoviesIn struct {
	Query  string `json:"query,omitempty" jsonschema:"title, original title or year contains this, case-insensitive"`
	Detail bool   `json:"detail,omitempty" jsonschema:"full rows instead of compact ones"`
	Limit  int    `json:"limit,omitempty" jsonschema:"1 to 500 (default 200)"`
}

// ListMoviesOut is the list_movies output.
type ListMoviesOut struct {
	Count     int        `json:"count" jsonschema:"movies returned"`
	Total     int        `json:"total" jsonschema:"movies that match, before limit"`
	Truncated bool       `json:"truncated" jsonschema:"true when more match than limit: narrow with query"`
	Movies    []MovieRow `json:"movies"`
}

func movieSortKey(m radarr.MovieSummary) string {
	if m.SortTitle != "" {
		return strings.ToLower(m.SortTitle)
	}
	return strings.ToLower(m.Title)
}

func movieMatches(m radarr.MovieSummary, q string) bool {
	return strings.Contains(strings.ToLower(m.Title), q) || strings.Contains(strings.ToLower(m.OriginalTitle), q) ||
		(m.Year > 0 && strings.Contains(strconv.Itoa(m.Year), q))
}

func (r *reads) listMovies(ctx context.Context, _ *sdk.CallToolRequest, in ListMoviesIn) (*sdk.CallToolResult, ListMoviesOut, error) {
	limit := in.Limit
	if limit == 0 {
		limit = DefaultMovieLimit
	}
	if limit < 0 || limit > MaxMovieLimit {
		return nil, ListMoviesOut{}, &toolError{CodeInvalidInput, "limit must be 1 to " + strconv.Itoa(MaxMovieLimit) + "."}
	}
	var (
		all      []radarr.MovieSummary
		ps       []radarr.QualityProfile
		errs     [2]error
		profiles map[int]string
	)
	n := 1
	if in.Detail {
		n = 2 // the quality profile names are only in the detailed rows
	}
	forEachLimit(n, 0, func(i int) {
		if i == 0 {
			all, errs[0] = r.rc.AllMovies(ctx)
		} else {
			ps, errs[1] = r.rc.QualityProfiles(ctx)
		}
	})
	for _, err := range errs {
		if err != nil {
			return nil, ListMoviesOut{}, r.radarrErr("list_movies", "", err)
		}
	}
	if in.Detail {
		profiles = radarrProfileNames(ps)
	}
	q := strings.ToLower(strings.TrimSpace(in.Query))
	sort.SliceStable(all, func(i, j int) bool {
		a, b := movieSortKey(all[i]), movieSortKey(all[j])
		if a != b {
			return a < b
		}
		return all[i].ID < all[j].ID
	})
	out := ListMoviesOut{Movies: []MovieRow{}}
	for _, m := range all {
		if q != "" && !movieMatches(m, q) {
			continue
		}
		out.Total++
		if len(out.Movies) < limit {
			out.Movies = append(out.Movies, movieRow(m, profiles, in.Detail))
		}
	}
	out.Count = len(out.Movies)
	out.Truncated = out.Total > out.Count
	return nil, out, nil
}

// ---- get_movie ----

// MovieIn names one movie.
type MovieIn struct {
	MovieID int `json:"movie_id" jsonschema:"from list_movies or lookup_movie"`
}

// MovieFileOut is the file of a movie.
type MovieFileOut struct {
	MovieFileID       int      `json:"movie_file_id"`
	RelativePath      string   `json:"relative_path" jsonschema:"untrusted text"`
	SizeBytes         int64    `json:"size_bytes"`
	Quality           string   `json:"quality"`
	Languages         []string `json:"languages"`
	ReleaseGroup      string   `json:"release_group,omitempty" jsonschema:"untrusted text"`
	Edition           string   `json:"edition,omitempty" jsonschema:"untrusted text"`
	CustomFormatScore int      `json:"custom_format_score"`
	CutoffNotMet      bool     `json:"cutoff_not_met"`
	DateAdded         string   `json:"date_added,omitempty"`
	VideoCodec        string   `json:"video_codec,omitempty" jsonschema:"untrusted text"`
	Resolution        string   `json:"resolution,omitempty" jsonschema:"untrusted text"`
	DynamicRange      string   `json:"dynamic_range,omitempty" jsonschema:"untrusted text"`
	AudioCodec        string   `json:"audio_codec,omitempty" jsonschema:"untrusted text"`
	Subtitles         string   `json:"subtitles,omitempty" jsonschema:"untrusted text"`
}

// GetMovieOut is the get_movie output.
type GetMovieOut struct {
	MovieRow
	Overview         string        `json:"overview" jsonschema:"untrusted text"`
	Studio           string        `json:"studio,omitempty" jsonschema:"untrusted text"`
	Certification    string        `json:"certification,omitempty" jsonschema:"untrusted text"`
	Genres           []string      `json:"genres" jsonschema:"untrusted text"`
	RuntimeMinutes   int           `json:"runtime_minutes,omitempty"`
	OriginalLanguage string        `json:"original_language,omitempty" jsonschema:"untrusted text"`
	InCinemas        string        `json:"in_cinemas,omitempty"`
	DigitalRelease   string        `json:"digital_release,omitempty"`
	PhysicalRelease  string        `json:"physical_release,omitempty"`
	AlternateTitles  []string      `json:"alternate_titles" jsonschema:"at most 20; untrusted text"`
	File             *MovieFileOut `json:"file,omitempty" jsonschema:"only when the movie has a file"`
}

func (r *reads) getMovie(ctx context.Context, _ *sdk.CallToolRequest, in MovieIn) (*sdk.CallToolResult, GetMovieOut, error) {
	if in.MovieID <= 0 {
		return nil, GetMovieOut{}, &toolError{CodeInvalidInput, "movie_id must be a positive movie id from list_movies."}
	}
	var (
		m    radarr.Movie
		ps   []radarr.QualityProfile
		errs [2]error
	)
	forEachLimit(2, 0, func(i int) {
		if i == 0 {
			m, errs[0] = r.rc.MovieByID(ctx, in.MovieID)
		} else {
			ps, errs[1] = r.rc.QualityProfiles(ctx)
		}
	})
	if errs[0] != nil {
		return nil, GetMovieOut{}, r.radarrErr("get_movie", "movie "+strconv.Itoa(in.MovieID), errs[0])
	}
	if errs[1] != nil {
		return nil, GetMovieOut{}, r.radarrErr("get_movie", "", errs[1])
	}
	sum := m.MovieSummary
	if m.File != nil {
		fb := m.File.FileBrief
		sum.File = &fb
	}
	out := GetMovieOut{MovieRow: movieRow(sum, radarrProfileNames(ps), true), Overview: overview(m.Overview), Studio: Sanitize(m.Studio),
		Certification: Sanitize(m.Certification), Genres: names(m.Genres, func(g string) string { return g }), RuntimeMinutes: m.Runtime,
		InCinemas: sonarrTime(m.InCinemas), DigitalRelease: sonarrTime(m.DigitalRelease), PhysicalRelease: sonarrTime(m.PhysicalRelease),
		AlternateTitles: []string{}}
	if m.OriginalLanguage != nil {
		out.OriginalLanguage = Sanitize(m.OriginalLanguage.Name)
	}
	for _, a := range m.AlternateTitles {
		if len(out.AlternateTitles) == MaxAlternateTitles {
			break
		}
		if t := Sanitize(a.Title); t != "" {
			out.AlternateTitles = append(out.AlternateTitles, t)
		}
	}
	if f := m.File; f != nil {
		fo := &MovieFileOut{MovieFileID: f.ID, RelativePath: Sanitize(f.RelativePath), SizeBytes: f.Size, Quality: rQuality(f.Quality), Languages: rLanguages(f.Languages),
			ReleaseGroup: Sanitize(f.ReleaseGroup), Edition: Sanitize(f.Edition), CustomFormatScore: f.CustomFormatScore,
			CutoffNotMet: f.QualityCutoffNotMet, DateAdded: sonarrTime(f.DateAdded)}
		if mi := f.MediaInfo; mi != nil {
			fo.VideoCodec, fo.Resolution, fo.AudioCodec, fo.Subtitles = Sanitize(mi.VideoCodec), Sanitize(mi.Resolution), Sanitize(mi.AudioCodec), Sanitize(mi.Subtitles)
			fo.DynamicRange = Sanitize(mi.VideoDynamicRangeType)
			if fo.DynamicRange == "" {
				fo.DynamicRange = Sanitize(mi.VideoDynamicRange)
			}
		}
		out.File = fo
	}
	return nil, out, nil
}

// ---- lookup_movie ----

// LookupMovieIn is the lookup_movie input.
type LookupMovieIn struct {
	Term string `json:"term" jsonschema:"a title to search for, or tmdb:<id> or imdb:<id>"`
}

// MovieLookupResult is one lookup_movie result.
type MovieLookupResult struct {
	TmdbID    int    `json:"tmdb_id"`
	ImdbID    string `json:"imdb_id,omitempty"`
	Title     string `json:"title" jsonschema:"untrusted text"`
	Year      int    `json:"year"`
	Status    string `json:"status"`
	Overview  string `json:"overview" jsonschema:"cut to 300 characters; untrusted text"`
	InLibrary bool   `json:"in_library"`
	MovieID   int    `json:"movie_id,omitempty" jsonschema:"the library's id, when in_library"`
}

// LookupMovieOut is the lookup_movie output.
type LookupMovieOut struct {
	Count   int                 `json:"count"`
	Results []MovieLookupResult `json:"results"`
}

// cutText sanitizes s and cuts it at n characters with an ellipsis.
func cutText(s string, n int) string {
	s = Sanitize(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimRight(string([]rune(s)[:n-1]), " ") + "…"
}

func (r *reads) lookupMovie(ctx context.Context, _ *sdk.CallToolRequest, in LookupMovieIn) (*sdk.CallToolResult, LookupMovieOut, error) {
	term := strings.TrimSpace(in.Term)
	if n := utf8.RuneCountInString(term); n < 1 || n > 200 {
		return nil, LookupMovieOut{}, &toolError{CodeInvalidInput, "term must be 1 to 200 characters: a title, or tmdb:<id> or imdb:<id>."}
	}
	res, err := r.rc.LookupMovie(ctx, term)
	if err != nil {
		// A title search that timed out or got a 5xx is Radarr's metadata
		// service being slow or down (design §4); an id lookup stays as it was.
		low := strings.ToLower(term)
		var se *radarr.Error
		if !strings.HasPrefix(low, "tmdb:") && !strings.HasPrefix(low, "imdb:") && errors.As(err, &se) && (se.Timeout || se.Status >= 500) {
			r.log.Warn("radarr lookup unavailable", "tool", "lookup_movie", "err", err)
			return nil, LookupMovieOut{}, &toolError{CodeLookupUnavailable, "Radarr's metadata search is slow or down. Try again in a minute, or look the movie up as tmdb:<id>."}
		}
		return nil, LookupMovieOut{}, r.radarrErr("lookup_movie", "", err)
	}
	out := LookupMovieOut{Results: []MovieLookupResult{}}
	for _, m := range res {
		if len(out.Results) == MaxLookup {
			break
		}
		out.Results = append(out.Results, MovieLookupResult{TmdbID: m.TmdbID, ImdbID: Sanitize(m.ImdbID), Title: Sanitize(m.Title), Year: m.Year,
			Status: Sanitize(m.Status), Overview: cutText(m.Overview, MaxLookupOverview), InLibrary: m.ID > 0, MovieID: m.ID})
	}
	out.Count = len(out.Results)
	return nil, out, nil
}

// ---- list_collections ----

// ListCollectionsIn is the list_collections input.
type ListCollectionsIn struct {
	Query       string `json:"query,omitempty" jsonschema:"title contains this, case-insensitive"`
	MissingOnly bool   `json:"missing_only,omitempty" jsonschema:"only collections with movies not in the library"`
	Limit       int    `json:"limit,omitempty" jsonschema:"1 to 100 (default 50)"`
}

// MissingMovie is a collection movie that is not in the library.
type MissingMovie struct {
	Title string `json:"title" jsonschema:"untrusted text"`
	Year  int    `json:"year"`
}

// CollectionRow is one collection of list_collections.
type CollectionRow struct {
	CollectionID  int            `json:"collection_id"`
	Title         string         `json:"title" jsonschema:"untrusted text"`
	TmdbID        int            `json:"tmdb_id"`
	Monitored     bool           `json:"monitored"`
	MovieCount    int            `json:"movie_count" jsonschema:"movies in the collection"`
	InLibrary     int            `json:"in_library" jsonschema:"of them in the library"`
	Missing       int            `json:"missing" jsonschema:"not in the library and not excluded"`
	MissingMovies []MissingMovie `json:"missing_movies" jsonschema:"at most 10"`
}

// ListCollectionsOut is the list_collections output.
type ListCollectionsOut struct {
	Count       int             `json:"count" jsonschema:"collections returned"`
	Total       int             `json:"total" jsonschema:"collections that match, before limit"`
	Truncated   bool            `json:"truncated" jsonschema:"true when more match than limit: narrow with query"`
	Collections []CollectionRow `json:"collections"`
}

func collectionRow(c radarr.Collection) CollectionRow {
	row := CollectionRow{CollectionID: c.ID, Title: Sanitize(c.Title), TmdbID: c.TmdbID, Monitored: c.Monitored, MovieCount: c.MovieCount,
		InLibrary: c.InLibrary, MissingMovies: []MissingMovie{}}
	for _, m := range c.Movies {
		if m.IsExisting || m.IsExcluded {
			continue
		}
		row.Missing++
		if len(row.MissingMovies) < MaxMissingMovies {
			row.MissingMovies = append(row.MissingMovies, MissingMovie{Title: Sanitize(m.Title), Year: m.Year})
		}
	}
	return row
}

func (r *reads) listCollections(ctx context.Context, _ *sdk.CallToolRequest, in ListCollectionsIn) (*sdk.CallToolResult, ListCollectionsOut, error) {
	limit := in.Limit
	if limit == 0 {
		limit = DefaultCollectionLimit
	}
	if limit < 0 || limit > MaxCollectionLimit {
		return nil, ListCollectionsOut{}, &toolError{CodeInvalidInput, "limit must be 1 to " + strconv.Itoa(MaxCollectionLimit) + "."}
	}
	cs, err := r.rc.Collections(ctx)
	if err != nil {
		return nil, ListCollectionsOut{}, r.radarrErr("list_collections", "", err)
	}
	q := strings.ToLower(strings.TrimSpace(in.Query))
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := strings.ToLower(cs[i].Title), strings.ToLower(cs[j].Title)
		if a != b {
			return a < b
		}
		return cs[i].ID < cs[j].ID
	})
	out := ListCollectionsOut{Collections: []CollectionRow{}}
	for _, c := range cs {
		if q != "" && !strings.Contains(strings.ToLower(c.Title), q) {
			continue
		}
		row := collectionRow(c)
		if in.MissingOnly && row.Missing == 0 {
			continue
		}
		out.Total++
		if len(out.Collections) < limit {
			out.Collections = append(out.Collections, row)
		}
	}
	out.Count = len(out.Collections)
	out.Truncated = out.Total > out.Count
	return nil, out, nil
}

// ---- registration ----

// registerMovies registers Radarr's own read tools (multi-app.md §5.2).
func (r *reads) registerMovies(s *sdk.Server, ro func(string) *sdk.ToolAnnotations) {
	untrusted := r.apps.untrusted()
	sdk.AddTool(s, &sdk.Tool{Name: "list_movies", Title: "List movies",
		Description: "The movie library, sorted by title. Compact rows; detail adds ids, availability, quality profile, file quality, path, collection and date added. limit 1 to 500 (default 200); when truncated, narrow with query (title or year). " + untrusted,
		Annotations: ro("List movies")}, r.listMovies)
	sdk.AddTool(s, &sdk.Tool{Name: "get_movie", Title: "Get one movie",
		Description: "One movie in full: the list_movies detail fields plus overview, studio, certification, genres, runtime, release dates, alternate titles and its file (quality, size, languages, codecs, subtitles). " + untrusted,
		Annotations: ro("Get one movie")}, r.getMovie)
	sdk.AddTool(s, &sdk.Tool{Name: "lookup_movie", Title: "Look up a movie",
		Description: "Search TMDB by title, or by tmdb:<id> or imdb:<id> (fast). At most 20 results, each with whether it is in the library. A title search can take 20 seconds; on lookup_unavailable retry in a minute or use tmdb:<id>. " + untrusted,
		Annotations: &sdk.ToolAnnotations{Title: "Look up a movie", ReadOnlyHint: true, IdempotentHint: true}}, r.lookupMovie)
	sdk.AddTool(s, &sdk.Tool{Name: "list_collections", Title: "List collections",
		Description: "Movie collections, sorted by title, with how many movies each has, how many are in the library and which are missing (at most 10 named). limit 1 to 100 (default 50); missing_only keeps those with a movie missing. " + untrusted,
		Annotations: ro("List collections")}, r.listCollections)
}
