package radarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

// Monitoring, edit and rename calls (multi-app.md §5.2, §5.3). Monitoring and
// edits go only through the editor endpoints and the bulk PUT /collection,
// which change what is sent: never PUT /movie/{id} or PUT /collection/{id},
// which replace the whole resource (research §6).

// SetMoviesMonitored is PUT /movie/editor {movieIds, monitored}.
func (c *Client) SetMoviesMonitored(ctx context.Context, ids []int, monitored bool) error {
	if len(ids) == 0 {
		return errors.New("radarr: no movie ids")
	}
	body := map[string]any{"movieIds": ids, "monitored": monitored}
	return c.Do(ctx, http.MethodPut, "/movie/editor", nil, body, nil, RequestTimeout)
}

// MovieEdit holds the settings edit_movie may change. A nil or empty field is
// left out of the request, and the editor leaves alone what it is not sent
// (checked on a real Radarr, research §9).
type MovieEdit struct {
	QualityProfileID    *int
	MinimumAvailability string // tba, announced, inCinemas or released; Radarr validates
}

// EditMovie is PUT /movie/editor for one movie, with only the set fields.
func (c *Client) EditMovie(ctx context.Context, id int, e MovieEdit) error {
	if id <= 0 {
		return errors.New("radarr: movie id must be positive")
	}
	body := map[string]any{"movieIds": []int{id}}
	if e.QualityProfileID != nil {
		if *e.QualityProfileID <= 0 {
			return errors.New("radarr: quality profile id must be positive")
		}
		body["qualityProfileId"] = *e.QualityProfileID
	}
	if e.MinimumAvailability != "" {
		body["minimumAvailability"] = e.MinimumAvailability
	}
	if len(body) == 1 {
		return errors.New("radarr: nothing to edit")
	}
	return c.Do(ctx, http.MethodPut, "/movie/editor", nil, body, nil, RequestTimeout)
}

// SetCollectionMonitored is the bulk PUT /collection {collectionIds,
// monitored}. It never sends monitorMovies, so no movie of the collection
// changes: only the collection's own flag, which governs future adds.
func (c *Client) SetCollectionMonitored(ctx context.Context, id int, monitored bool) error {
	if id <= 0 {
		return errors.New("radarr: collection id must be positive")
	}
	body := map[string]any{"collectionIds": []int{id}, "monitored": monitored}
	return c.Do(ctx, http.MethodPut, "/collection", nil, body, nil, RequestTimeout)
}

// MissingMovie is a collection's movie that is not in the library.
type MissingMovie struct {
	TmdbID int    `json:"tmdbId"`
	Title  string `json:"title"`
	Year   int    `json:"year"`
}

// CollectionPreview is a collection with the movies of it that are missing
// from the library, for the monitor preview.
type CollectionPreview struct {
	ID         int            `json:"id"`
	Title      string         `json:"title"`
	TmdbID     int            `json:"tmdbId"`
	Monitored  bool           `json:"monitored"`
	MovieCount int            `json:"movieCount"`
	InLibrary  int            `json:"inLibrary"`
	Missing    []MissingMovie `json:"missing"`
}

// CollectionByID finds one collection in the cached collection list (Radarr
// has GET /collection/{id} only as a full resource with every poster).
// Unknown id is a not_found error.
func (c *Client) CollectionByID(ctx context.Context, id int) (CollectionPreview, error) {
	list, err := c.Collections(ctx)
	if err != nil {
		return CollectionPreview{}, err
	}
	for _, col := range list {
		if col.ID != id {
			continue
		}
		out := CollectionPreview{ID: col.ID, Title: col.Title, TmdbID: col.TmdbID, Monitored: col.Monitored,
			MovieCount: col.MovieCount, InLibrary: col.InLibrary, Missing: []MissingMovie{}}
		for _, m := range col.Movies {
			if !m.IsExisting {
				out.Missing = append(out.Missing, MissingMovie{TmdbID: m.TmdbID, Title: m.Title, Year: m.Year})
			}
		}
		return out, nil
	}
	return CollectionPreview{}, &Error{App: App, Kind: KindNotFound, Detail: "no collection with id " + strconv.Itoa(id)}
}

// RenameItem is one RenameMovieResource: a file whose name would change.
type RenameItem struct {
	MovieID      int    `json:"movieId"`
	MovieFileID  int    `json:"movieFileId"`
	ExistingPath string `json:"existingPath"`
	NewPath      string `json:"newPath"`
}

// RenamePreview is GET /rename?movieId=. It changes nothing.
func (c *Client) RenamePreview(ctx context.Context, movieID int) ([]RenameItem, error) {
	if movieID <= 0 {
		return nil, errors.New("radarr: movie id must be positive")
	}
	var out []RenameItem
	err := c.get(ctx, "/rename", url.Values{"movieId": {strconv.Itoa(movieID)}}, &out)
	return out, err
}
