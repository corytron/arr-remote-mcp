package radarr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/corytron/arr-remote-mcp/internal/arr"
)

// The only writes the client can make (multi-app.md §5.2, §5.3): POST /movie,
// DELETE /movie/{id}, PUT /movie/editor and PUT /collection with only the
// keys given, POST /command with an allowlisted name, DELETE /queue/bulk,
// POST /history/failed/{id}, DELETE /blocklist/{id}, POST /release (a grab),
// and the side-effect-free reprocess POST /manualimport.

// AllowedCommands are the command names POST /command accepts (research §1.1).
// ManualImport and RenameFiles are posted only by their own tools
// (manual_import, rename_files), never by run_command. MissingMoviesSearch and
// CutoffUnmetMoviesSearch are not here on purpose: they search the whole
// library and take no movie id.
var AllowedCommands = map[string]bool{
	"MoviesSearch": true, "RefreshMovie": true, "RescanMovie": true, "RssSync": true, "DownloadedMoviesScan": true,
	"RefreshMonitoredDownloads": true, "CheckHealth": true, "ManualImport": true, "RenameFiles": true,
}

// ErrCommandNotAllowed is returned for a command outside AllowedCommands.
var ErrCommandNotAllowed = errors.New("radarr: command not allowed")

// MinimumAvailability lists the values Radarr takes for a movie's minimum
// availability (`deleted` is internal and is not one of them).
var MinimumAvailability = []string{"tba", "announced", "inCinemas", "released"}

// Add monitor modes. movieAndCollection is never sent: it would also add a
// collection's other movies.
const (
	MonitorMovieOnly = "movieOnly"
	MonitorNone      = "none"
)

// AddMovieRequest holds the choices of an add. Everything else of the posted
// body is Radarr's own lookup object.
type AddMovieRequest struct {
	TmdbID              int
	QualityProfileID    int
	RootFolderPath      string
	Monitored           bool
	MinimumAvailability string // tba, announced, inCinemas or released; Radarr validates
	Monitor             string // MonitorMovieOnly or MonitorNone
	SearchForMovie      bool
}

// MoviePreview is what a lookup by TMDB id shows before an add.
type MoviePreview struct {
	TmdbID     int    `json:"tmdbId"`
	Title      string `json:"title"`
	Year       int    `json:"year"`
	Status     string `json:"status"`
	InLibrary  bool   `json:"inLibrary"`
	MovieID    int    `json:"movieId,omitempty"`    // the library id when InLibrary
	Collection string `json:"collection,omitempty"` // the collection's title, if any
	Folder     string `json:"folder,omitempty"`     // the folder name Radarr would give it
}

// lookupTMDB is GET /movie/lookup/tmdb?tmdbId= read raw: the object must be
// posted back, so a trimmed type cannot stand in. It tolerates an answer that
// is a one-element array. An empty or mismatched answer is not_found.
func (c *Client) lookupTMDB(ctx context.Context, tmdbID int) (map[string]json.RawMessage, error) {
	if tmdbID <= 0 {
		return nil, errors.New("radarr: tmdb id must be positive")
	}
	notFound := &arr.Error{App: App, Kind: KindNotFound, Detail: "no movie with that TMDB id"}
	var raw json.RawMessage
	q := url.Values{"tmdbId": {strconv.Itoa(tmdbID)}}
	if err := c.Do(ctx, http.MethodGet, "/movie/lookup/tmdb", q, nil, &raw, LookupTimeout); err != nil {
		return nil, err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, notFound
	}
	var obj map[string]json.RawMessage
	if raw[0] == '[' {
		var list []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, &arr.Error{App: App, Kind: KindBadResponse, Detail: "lookup: decode: " + err.Error()}
		}
		if len(list) == 0 {
			return nil, notFound
		}
		obj = list[0]
	} else if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, &arr.Error{App: App, Kind: KindBadResponse, Detail: "lookup: decode: " + err.Error()}
	}
	var got int
	_ = json.Unmarshal(obj["tmdbId"], &got)
	if got != tmdbID {
		return nil, notFound
	}
	return obj, nil
}

// LookupByTMDB is GET /movie/lookup/tmdb?tmdbId=, trimmed to what the add
// preview shows. It is not cached: an add must see the library as it is.
func (c *Client) LookupByTMDB(ctx context.Context, tmdbID int) (MoviePreview, error) {
	obj, err := c.lookupTMDB(ctx, tmdbID)
	if err != nil {
		return MoviePreview{}, err
	}
	var p struct {
		ID         int            `json:"id"`
		Title      string         `json:"title"`
		Year       int            `json:"year"`
		Status     string         `json:"status"`
		Collection *CollectionRef `json:"collection"`
		Folder     string         `json:"folder"`
	}
	b, _ := json.Marshal(obj)
	if err := json.Unmarshal(b, &p); err != nil {
		return MoviePreview{}, &arr.Error{App: App, Kind: KindBadResponse, Detail: "lookup: decode: " + err.Error()}
	}
	out := MoviePreview{TmdbID: tmdbID, Title: p.Title, Year: p.Year, Status: p.Status, InLibrary: p.ID > 0, MovieID: p.ID, Folder: p.Folder}
	if p.Collection != nil {
		out.Collection = p.Collection.Title
	}
	return out, nil
}

// AddMovie is POST /movie: Radarr's own lookup object for the TMDB id with
// the choices set. Radarr refuses a duplicate or an invalid choice with a
// validation error (KindRejected). The reply is the added movie.
func (c *Client) AddMovie(ctx context.Context, r AddMovieRequest) (Movie, error) {
	switch r.Monitor {
	case MonitorMovieOnly, MonitorNone:
	default:
		return Movie{}, errors.New("radarr: monitor must be movieOnly or none")
	}
	if r.QualityProfileID <= 0 || r.RootFolderPath == "" {
		return Movie{}, errors.New("radarr: quality profile and root folder are required")
	}
	body, err := c.lookupTMDB(ctx, r.TmdbID)
	if err != nil {
		return Movie{}, err
	}
	set := func(k string, v any) {
		b, _ := json.Marshal(v)
		body[k] = b
	}
	delete(body, "path") // Radarr works the path out from the root folder
	set("id", 0)         // an add never updates a movie
	set("qualityProfileId", r.QualityProfileID)
	set("rootFolderPath", r.RootFolderPath)
	set("monitored", r.Monitored)
	set("minimumAvailability", r.MinimumAvailability)
	set("tags", []int{})
	set("addOptions", map[string]any{"monitor": r.Monitor, "searchForMovie": r.SearchForMovie, "addMethod": "manual"})
	var out Movie
	err = c.Do(ctx, http.MethodPost, "/movie", nil, body, &out, RequestTimeout)
	return out, err
}

// MovieFileByID is GET /moviefile/{id}.
func (c *Client) MovieFileByID(ctx context.Context, id int) (FileBrief, error) {
	var out FileBrief
	err := c.get(ctx, "/moviefile/"+strconv.Itoa(id), nil, &out)
	return out, err
}

// DeleteMovieFile is DELETE /moviefile/{id}: Radarr moves the file to the
// recycle bin when one is set and deletes it otherwise, then detaches it
// from its movie (and unmonitors the movie when "Unmonitor Deleted Movies"
// is on).
func (c *Client) DeleteMovieFile(ctx context.Context, id int) error {
	if id <= 0 {
		return errors.New("radarr: movie file id must be positive")
	}
	return c.Do(ctx, http.MethodDelete, "/moviefile/"+strconv.Itoa(id), nil, nil, nil, RequestTimeout)
}

// DeleteMovie is DELETE /movie/{id}. With deleteFiles Radarr removes the
// movie folder (to the recycle bin when one is set); with addImportExclusion
// it also keeps the movie from coming back through an import list.
func (c *Client) DeleteMovie(ctx context.Context, id int, deleteFiles, addImportExclusion bool) error {
	if id <= 0 {
		return errors.New("radarr: movie id must be positive")
	}
	q := url.Values{"deleteFiles": {strconv.FormatBool(deleteFiles)}, "addImportExclusion": {strconv.FormatBool(addImportExclusion)}}
	return c.Do(ctx, http.MethodDelete, "/movie/"+strconv.Itoa(id), q, nil, nil, RequestTimeout)
}

// PostCommand is POST /command with body (which must hold "name"). Radarr
// returns the queued command, or an identical one already queued or running.
func (c *Client) PostCommand(ctx context.Context, body map[string]any) (Command, error) {
	name, _ := body["name"].(string)
	if !AllowedCommands[name] {
		return Command{}, ErrCommandNotAllowed
	}
	var out Command
	err := c.Do(ctx, http.MethodPost, "/command", nil, body, &out, RequestTimeout)
	return out, err
}

// ReprocessItem is one ManualImportReprocessResource.
type ReprocessItem struct {
	Path         string        `json:"path"`
	MovieID      int           `json:"movieId"`
	Quality      *QualityModel `json:"quality,omitempty"`
	Languages    []Language    `json:"languages"`
	ReleaseGroup string        `json:"releaseGroup"`
	DownloadID   string        `json:"downloadId,omitempty"`
	IndexerFlags int           `json:"indexerFlags"`
}

// Reprocess is POST /manualimport: Radarr re-runs its import decision on the
// corrected items and returns them with fresh rejections. It changes nothing
// on disk or in the database.
func (c *Client) Reprocess(ctx context.Context, items []ReprocessItem) ([]ImportCandidate, error) {
	var out []ImportCandidate
	err := c.Do(ctx, http.MethodPost, "/manualimport", nil, items, &out, ManualImportTimeout)
	return out, err
}
