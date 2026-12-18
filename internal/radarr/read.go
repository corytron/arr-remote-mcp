package radarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// Read endpoints (research note §1, §2, §6, §8; design §4). Each is one GET.
// Nothing here sends a POST, PUT or DELETE.

// Limits of paged reads.
const (
	// MaxQueue is the most queue records one call reads.
	MaxQueue = 500
	// MaxPageSize is the most records one page of history, blocklist or
	// wanted asks for.
	MaxPageSize = 500
)

// Provider kinds for Providers.
const (
	DownloadClients = "downloadclient"
	Indexers        = "indexer"
	ImportLists     = "importlist"
	Notifications   = "notification"
)

// Health is GET /health.
func (c *Client) Health(ctx context.Context) ([]Health, error) {
	var out []Health
	err := c.get(ctx, "/health", nil, &out)
	return out, err
}

// Providers is GET /downloadclient, /indexer, /importlist or /notification.
// Settings (`fields`) are not decoded.
func (c *Client) Providers(ctx context.Context, kind string) ([]Provider, error) {
	switch kind {
	case DownloadClients, Indexers, ImportLists, Notifications:
	default:
		return nil, errors.New("radarr: unknown provider kind")
	}
	var out []Provider
	err := c.getCached(ctx, CacheProviders, "/"+kind, nil, &out)
	return out, err
}

// RootFolders is GET /rootfolder.
func (c *Client) RootFolders(ctx context.Context) ([]RootFolder, error) {
	var out []RootFolder
	err := c.get(ctx, "/rootfolder", nil, &out)
	return out, err
}

// DiskSpace is GET /diskspace.
func (c *Client) DiskSpace(ctx context.Context) ([]DiskSpace, error) {
	var out []DiskSpace
	err := c.get(ctx, "/diskspace", nil, &out)
	return out, err
}

// QualityProfiles is GET /qualityprofile. The custom-format names and scores
// come from each profile's own formatItems: GET /customformat is never called.
func (c *Client) QualityProfiles(ctx context.Context) ([]QualityProfile, error) {
	var out []QualityProfile
	err := c.getCached(ctx, CacheStatic, "/qualityprofile", nil, &out)
	return out, err
}

// QualityDefinitions is GET /qualitydefinition.
func (c *Client) QualityDefinitions(ctx context.Context) ([]QualityDefinition, error) {
	var out []QualityDefinition
	err := c.getCached(ctx, CacheStatic, "/qualitydefinition", nil, &out)
	return out, err
}

// Queue is GET /queue, newest first, including downloads of unknown movies,
// with each record's movie. The Radarr queue has one record per movie.
func (c *Client) Queue(ctx context.Context) (QueuePage, error) {
	q := url.Values{
		"page": {"1"}, "pageSize": {strconv.Itoa(MaxQueue)}, "sortKey": {"added"}, "sortDirection": {"descending"},
		"includeUnknownMovieItems": {"true"}, "includeMovie": {"true"},
	}
	var out QueuePage
	err := c.get(ctx, "/queue", q, &out)
	return out, err
}

// QueueStatus is GET /queue/status: counts and whether any item has an error
// or a warning, without the records.
func (c *Client) QueueStatus(ctx context.Context) (QueueStatus, error) {
	var out QueueStatus
	err := c.get(ctx, "/queue/status", nil, &out)
	return out, err
}

// ImportCandidates is GET /manualimport for a download id or a folder
// (exactly one), filtering files already imported. It scans the folder, so
// it has the longer timeout, and it is never sent twice.
func (c *Client) ImportCandidates(ctx context.Context, downloadID, folder string) ([]ImportCandidate, error) {
	if (downloadID == "") == (folder == "") {
		return nil, errors.New("radarr: exactly one of download id or folder")
	}
	q := url.Values{"filterExistingFiles": {"true"}}
	if downloadID != "" {
		q.Set("downloadId", downloadID)
	} else {
		q.Set("folder", folder)
	}
	var out []ImportCandidate
	err := c.Do(ctx, http.MethodGet, "/manualimport", q, nil, &out, ManualImportTimeout)
	return out, err
}

// CommandByID is GET /command/{id}.
func (c *Client) CommandByID(ctx context.Context, id int) (Command, error) {
	var out Command
	err := c.get(ctx, "/command/"+strconv.Itoa(id), nil, &out)
	return out, err
}

// Commands is GET /command (recent and running commands).
func (c *Client) Commands(ctx context.Context) ([]Command, error) {
	var out []Command
	err := c.get(ctx, "/command", nil, &out)
	return out, err
}

// Calendar is GET /calendar for a window (RFC 3339 times). A movie is in the
// window when any of its cinema, digital or physical dates is; the caller
// says which one matched. Rows carry the movie file when there is one.
func (c *Client) Calendar(ctx context.Context, start, end string, unmonitored bool) ([]MovieSummary, error) {
	q := url.Values{"start": {start}, "end": {end}, "unmonitored": {strconv.FormatBool(unmonitored)}}
	var out []MovieSummary
	err := c.get(ctx, "/calendar", q, &out)
	return out, err
}

type sortKeyDef struct{ Name, Key string }

// wantedSortKeys are the sort keys Wanted accepts, with the key Radarr takes
// for each. Radarr does not validate a key (an unknown one answers 200 with
// the default order), so the client does. Each key here was seen to order
// the rows of a real Radarr 7.1 (2026-12-18); no key for the added date was
// found (movies.added and its spellings fall back to the default), so there
// is none.
var wantedSortKeys = []sortKeyDef{
	{"title", "movieMetadata.sortTitle"},
	{"year", "movieMetadata.year"},
	{"cinemas", "movieMetadata.inCinemas"},
	{"digital", "movieMetadata.digitalRelease"},
	{"physical", "movieMetadata.physicalRelease"},
	{"last_searched", "movies.lastSearchTime"},
}

// WantedSortKeys lists the names Wanted accepts as sortKey.
func WantedSortKeys() []string {
	out := make([]string, len(wantedSortKeys))
	for i, k := range wantedSortKeys {
		out[i] = k.Name
	}
	return out
}

// clampPage returns a valid page number and page size.
func clampPage(page, size int) (int, int) {
	return max(page, 1), min(max(size, 1), MaxPageSize)
}

// Wanted is one page of GET /wanted/missing (cutoff false) or /wanted/cutoff,
// monitored movies. sortKey is one of WantedSortKeys ("" is "title"); sortDir
// is "ascending" or "descending" ("" is ascending). Page and size are clamped
// to 1.. and 1..MaxPageSize.
func (c *Client) Wanted(ctx context.Context, cutoff bool, page, size int, sortKey, sortDir string) (WantedPage, error) {
	if sortKey == "" {
		sortKey = "title"
	}
	idx := slices.IndexFunc(wantedSortKeys, func(k sortKeyDef) bool { return k.Name == sortKey })
	if idx < 0 {
		return WantedPage{}, errors.New("radarr: unknown sort key " + strconv.Quote(sortKey))
	}
	switch sortDir {
	case "":
		sortDir = "ascending"
	case "ascending", "descending":
	default:
		return WantedPage{}, errors.New("radarr: sort direction must be ascending or descending")
	}
	page, size = clampPage(page, size)
	q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(size)}, "sortKey": {wantedSortKeys[idx].Key},
		"sortDirection": {sortDir}, "monitored": {"true"}}
	path := "/wanted/missing"
	if cutoff {
		path = "/wanted/cutoff"
	}
	var out WantedPage
	err := c.get(ctx, path, q, &out)
	return out, err
}

// WantedTotals is the number of monitored movies that are missing and the
// number below their cutoff: two one-record reads that use totalRecords.
func (c *Client) WantedTotals(ctx context.Context) (missing, cutoff int, err error) {
	for i, dst := range []*int{&missing, &cutoff} {
		q := url.Values{"page": {"1"}, "pageSize": {"1"}, "monitored": {"true"}}
		path := "/wanted/missing"
		if i == 1 {
			path = "/wanted/cutoff"
		}
		var p struct {
			TotalRecords int `json:"totalRecords"`
		}
		if err = c.get(ctx, path, q, &p); err != nil {
			return 0, 0, err
		}
		*dst = p.TotalRecords
	}
	return missing, cutoff, nil
}

// historyEventIDs are the numbers Radarr's history filter takes for each
// event name (research §6, §8: the answer has the name, the filter only the
// number).
type eventID struct {
	Name string
	ID   int
}

var historyEventIDs = []eventID{
	// Radarr's MovieHistoryEventType. 2 and 5 are unused. Seen on a real
	// Radarr 7.1 (2026-12-18): 1, 3, 4, 6 and 8 return these names; 7 and 9
	// had no rows there.
	{"grabbed", 1}, {"downloadFolderImported", 3}, {"downloadFailed", 4}, {"movieFileDeleted", 6},
	{"movieFolderImported", 7}, {"movieFileRenamed", 8}, {"downloadIgnored", 9},
}

// HistoryEventNames lists the event names History accepts.
func HistoryEventNames() []string {
	out := make([]string, len(historyEventIDs))
	for i, e := range historyEventIDs {
		out[i] = e.Name
	}
	return out
}

// HistoryQuery filters GET /history; zero fields are left out. EventTypes
// are Radarr's names (grabbed, downloadFolderImported, ...); the client sends
// their numbers. Page is 1-based (0 is 1); Size is clamped to 1..MaxPageSize.
type HistoryQuery struct {
	MovieID    int
	DownloadID string
	EventTypes []string
	Page, Size int
}

// History is one page of GET /history, newest first. An unknown event name is
// an error, not an ignored filter.
func (c *Client) History(ctx context.Context, f HistoryQuery) (HistoryPage, error) {
	page, size := clampPage(f.Page, f.Size)
	q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(size)}, "sortKey": {"date"}, "sortDirection": {"descending"},
		"includeMovie": {"true"}}
	if f.MovieID > 0 {
		q.Set("movieIds", strconv.Itoa(f.MovieID))
	}
	if f.DownloadID != "" {
		q.Set("downloadId", f.DownloadID)
	}
	for _, t := range f.EventTypes { // repeated keys: Radarr answers the union
		i := slices.IndexFunc(historyEventIDs, func(e eventID) bool { return e.Name == t })
		if i < 0 {
			return HistoryPage{}, errors.New("radarr: unknown history event type " + strconv.Quote(t))
		}
		q.Add("eventType", strconv.Itoa(historyEventIDs[i].ID))
	}
	var out HistoryPage
	err := c.get(ctx, "/history", q, &out)
	return out, err
}

// Blocklist is one page of GET /blocklist, newest first; movieID 0 = all.
// Page and size are clamped like Wanted's.
func (c *Client) Blocklist(ctx context.Context, movieID, page, size int) (BlocklistPage, error) {
	page, size = clampPage(page, size)
	q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(size)}, "sortKey": {"date"}, "sortDirection": {"descending"}}
	if movieID > 0 {
		q.Set("movieIds", strconv.Itoa(movieID))
	}
	var out BlocklistPage
	err := c.get(ctx, "/blocklist", q, &out)
	return out, err
}

// Parse is GET /parse?title=.
func (c *Client) Parse(ctx context.Context, title string) (ParseResult, error) {
	var out ParseResult
	err := c.get(ctx, "/parse", url.Values{"title": {title}}, &out)
	return out, err
}

// AllMovies is GET /movie, read once into the cache (the real answer is
// megabytes) and decoded into the small MovieSummary: no images, alternate
// titles, media info, ratings or keywords.
func (c *Client) AllMovies(ctx context.Context) ([]MovieSummary, error) {
	var out []MovieSummary
	err := c.getCached(ctx, CacheMovieList, "/movie", nil, &out)
	return out, err
}

// MovieByID is GET /movie/{id}: one movie with its file (and a short media
// info), release dates and alternate titles. No image or trailer link.
func (c *Client) MovieByID(ctx context.Context, id int) (Movie, error) {
	var out Movie
	err := c.get(ctx, "/movie/"+strconv.Itoa(id), nil, &out)
	return out, err
}

// LookupMovie is GET /movie/lookup?term= ("tmdb:123", "imdb:tt123" or
// text). Results not in the library have id 0.
func (c *Client) LookupMovie(ctx context.Context, term string) ([]Movie, error) {
	var out []Movie
	q := url.Values{"term": {term}}
	err := c.GetCachedAs(ctx, CacheLookup, LookupTimeout, lookupKey(term), "/movie/lookup", q, &out)
	return out, err
}

// Collections is GET /collection, cached and trimmed (the real answer is
// hundreds of KB with every poster), with counts of how many of each
// collection's movies are in the library.
func (c *Client) Collections(ctx context.Context) ([]Collection, error) {
	var out []Collection
	if err := c.getCached(ctx, CacheCollections, "/collection", nil, &out); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].MovieCount = len(out[i].Movies)
		for _, m := range out[i].Movies {
			if m.IsExisting {
				out[i].InLibrary++
			}
		}
	}
	return out, nil
}
