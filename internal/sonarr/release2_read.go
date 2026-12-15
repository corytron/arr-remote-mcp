package sonarr

import (
	"context"
	"net/url"
	"strconv"
)

// Release 2 read endpoints (design §5.2, research §9). Paged endpoints ask
// for exactly one page.

// SeriesRef is the part of an embedded series record we read.
type SeriesRef struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
}

// EpisodeFile is an EpisodeFileResource (the fields we read; no path, no
// media info).
type EpisodeFile struct {
	ID                  int            `json:"id"`
	SeriesID            int            `json:"seriesId"`
	SeasonNumber        int            `json:"seasonNumber"`
	RelativePath        string         `json:"relativePath"`
	Size                int64          `json:"size"`
	ReleaseGroup        string         `json:"releaseGroup"`
	Languages           []Language     `json:"languages"`
	Quality             *QualityModel  `json:"quality"`
	CustomFormats       []CustomFormat `json:"customFormats"`
	CustomFormatScore   int            `json:"customFormatScore"`
	QualityCutoffNotMet bool           `json:"qualityCutoffNotMet"`
}

// FullEpisode is an episode as /calendar and /wanted/* return it, with the
// embedded series and file when asked for.
type FullEpisode struct {
	Episode
	LastSearchTime string       `json:"lastSearchTime"`
	Series         *SeriesRef   `json:"series"`
	EpisodeFile    *EpisodeFile `json:"episodeFile"`
}

// WantedPage is GET /wanted/missing or /wanted/cutoff.
type WantedPage struct {
	Page         int           `json:"page"`
	PageSize     int           `json:"pageSize"`
	TotalRecords int           `json:"totalRecords"`
	Records      []FullEpisode `json:"records"`
}

// HistoryRecord is a HistoryResource. Data is Sonarr's free-form map: it
// can hold download URLs and guids, so callers read named keys only.
type HistoryRecord struct {
	ID                int            `json:"id"`
	EpisodeID         int            `json:"episodeId"`
	SeriesID          int            `json:"seriesId"`
	SourceTitle       string         `json:"sourceTitle"`
	Languages         []Language     `json:"languages"`
	Quality           *QualityModel  `json:"quality"`
	CustomFormatScore int            `json:"customFormatScore"`
	Date              string         `json:"date"`
	DownloadID        string         `json:"downloadId"`
	EventType         string         `json:"eventType"`
	Data              map[string]any `json:"data"`
	Episode           *Episode       `json:"episode"`
	Series            *SeriesRef     `json:"series"`
}

// HistoryPage is GET /history.
type HistoryPage struct {
	Page         int             `json:"page"`
	PageSize     int             `json:"pageSize"`
	TotalRecords int             `json:"totalRecords"`
	Records      []HistoryRecord `json:"records"`
}

// BlocklistRecord is a BlocklistResource (no release URLs are decoded).
type BlocklistRecord struct {
	ID          int           `json:"id"`
	SeriesID    int           `json:"seriesId"`
	EpisodeIDs  []int         `json:"episodeIds"`
	SourceTitle string        `json:"sourceTitle"`
	Languages   []Language    `json:"languages"`
	Quality     *QualityModel `json:"quality"`
	Date        string        `json:"date"`
	Protocol    string        `json:"protocol"`
	Indexer     string        `json:"indexer"`
	Message     string        `json:"message"`
	Series      *SeriesRef    `json:"series"`
}

// BlocklistPage is GET /blocklist.
type BlocklistPage struct {
	Page         int               `json:"page"`
	PageSize     int               `json:"pageSize"`
	TotalRecords int               `json:"totalRecords"`
	Records      []BlocklistRecord `json:"records"`
}

// ParsedEpisodeInfo is the part of Sonarr's parse of a release name we read.
type ParsedEpisodeInfo struct {
	SeasonNumber           int           `json:"seasonNumber"`
	EpisodeNumbers         []int         `json:"episodeNumbers"`
	AbsoluteEpisodeNumbers []int         `json:"absoluteEpisodeNumbers"`
	AirDate                string        `json:"airDate"`
	FullSeason             bool          `json:"fullSeason"`
	Special                bool          `json:"special"`
	Quality                *QualityModel `json:"quality"`
	ReleaseGroup           string        `json:"releaseGroup"`
}

// ParseResult is GET /parse.
type ParseResult struct {
	Title             string             `json:"title"`
	ParsedEpisodeInfo *ParsedEpisodeInfo `json:"parsedEpisodeInfo"`
	Series            *SeriesRef         `json:"series"`
	Episodes          []Episode          `json:"episodes"`
	Languages         []Language         `json:"languages"`
	CustomFormats     []CustomFormat     `json:"customFormats"`
	CustomFormatScore int                `json:"customFormatScore"`
}

// Calendar is GET /calendar for a window (RFC 3339 times), with each
// episode's series and file.
func (c *Client) Calendar(ctx context.Context, start, end string, unmonitored bool) ([]FullEpisode, error) {
	q := url.Values{"start": {start}, "end": {end}, "unmonitored": {strconv.FormatBool(unmonitored)},
		"includeSeries": {"true"}, "includeEpisodeFile": {"true"}}
	var out []FullEpisode
	err := c.get(ctx, "/calendar", q, &out)
	return out, err
}

// Wanted is one page of GET /wanted/missing (cutoff false) or /wanted/cutoff,
// monitored episodes, newest air date first.
func (c *Client) Wanted(ctx context.Context, cutoff bool, page, size int) (WantedPage, error) {
	q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(size)}, "sortKey": {"episodes.airDateUtc"},
		"sortDirection": {"descending"}, "includeSeries": {"true"}, "monitored": {"true"}}
	path := "/wanted/missing"
	if cutoff {
		path = "/wanted/cutoff"
		q.Set("includeEpisodeFile", "true")
	}
	var out WantedPage
	err := c.get(ctx, path, q, &out)
	return out, err
}

// HistoryQuery filters GET /history; zero fields are left out. EventType is
// Sonarr's name (grabbed, downloadFolderImported, ...).
type HistoryQuery struct {
	SeriesID, EpisodeID int
	DownloadID          string
	EventTypes          []string
	Size                int
}

// eventTypeIDs are Sonarr's EpisodeHistoryEventType values (the history
// filter takes the number).
var eventTypeIDs = map[string]int{"grabbed": 1, "seriesFolderImported": 2, "downloadFolderImported": 3, "downloadFailed": 4,
	"episodeFileDeleted": 5, "episodeFileRenamed": 6, "downloadIgnored": 7}

// History is one page (the first) of GET /history, newest first.
func (c *Client) History(ctx context.Context, f HistoryQuery) (HistoryPage, error) {
	q := url.Values{"page": {"1"}, "pageSize": {strconv.Itoa(f.Size)}, "sortKey": {"date"}, "sortDirection": {"descending"},
		"includeSeries": {"true"}, "includeEpisode": {"true"}}
	if f.SeriesID > 0 {
		q.Set("seriesIds", strconv.Itoa(f.SeriesID))
	}
	if f.EpisodeID > 0 {
		q.Set("episodeId", strconv.Itoa(f.EpisodeID))
	}
	if f.DownloadID != "" {
		q.Set("downloadId", f.DownloadID)
	}
	for _, t := range f.EventTypes { // repeated keys: Sonarr answers the union
		if id, ok := eventTypeIDs[t]; ok {
			q.Add("eventType", strconv.Itoa(id))
		}
	}
	var out HistoryPage
	err := c.get(ctx, "/history", q, &out)
	return out, err
}

// EpisodeFiles is GET /episodefile?seriesId=.
func (c *Client) EpisodeFiles(ctx context.Context, seriesID int) ([]EpisodeFile, error) {
	var out []EpisodeFile
	err := c.get(ctx, "/episodefile", url.Values{"seriesId": {strconv.Itoa(seriesID)}}, &out)
	return out, err
}

// Blocklist is one page of GET /blocklist, newest first; seriesID 0 = all.
func (c *Client) Blocklist(ctx context.Context, seriesID, page, size int) (BlocklistPage, error) {
	q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(size)}, "sortKey": {"date"}, "sortDirection": {"descending"}}
	if seriesID > 0 {
		q.Set("seriesIds", strconv.Itoa(seriesID))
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
