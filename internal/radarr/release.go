package radarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ReleaseSearchTimeout bounds GET /release, a live search on every indexer
// that can take tens of seconds. It stays under the 80 s response budget of
// design §5.3.
const ReleaseSearchTimeout = 75 * time.Second

// Release is the part of a ReleaseResource the server reads (research §9).
// The URL fields (downloadUrl, magnetUrl, infoUrl, commentUrl) and infoHash
// are deliberately not declared: they can carry indexer API keys and are
// never decoded (design D17). GUID and IndexerID are the key to grab by and
// never leave the server.
type Release struct {
	GUID              string       `json:"guid"`
	IndexerID         int          `json:"indexerId"`
	Indexer           string       `json:"indexer"`
	Title             string       `json:"title"`
	Protocol          string       `json:"protocol"`
	Size              int64        `json:"size"`
	AgeHours          float64      `json:"ageHours"`
	Seeders           *int         `json:"seeders"`
	Leechers          *int         `json:"leechers"`
	Quality           QualityModel `json:"quality"`
	Languages         []Language   `json:"languages"`
	CustomFormatScore int          `json:"customFormatScore"`
	Edition           string       `json:"edition"`
	ReleaseGroup      string       `json:"releaseGroup"`
	Approved          bool         `json:"approved"`
	Rejections        []string     `json:"rejections"` // plain strings in Radarr
	DownloadClient    string       `json:"downloadClient"`
}

// SearchReleasesForMovie is GET /release?movieId= (a live indexer search). It
// is never sent twice.
func (c *Client) SearchReleasesForMovie(ctx context.Context, movieID int) ([]Release, error) {
	if movieID <= 0 {
		return nil, errors.New("radarr: movie id must be positive")
	}
	var out []Release
	err := c.Do(ctx, http.MethodGet, "/release", url.Values{"movieId": {strconv.Itoa(movieID)}}, nil, &out, ReleaseSearchTimeout)
	return out, err
}

// GrabRelease is POST /release {guid, indexerId}: Radarr grabs from its own
// cache of search results and answers 404 once it has expired. The reply only
// echoes the posted body, so nothing is read from it.
func (c *Client) GrabRelease(ctx context.Context, guid string, indexerID int) error {
	if guid == "" || indexerID <= 0 {
		return errors.New("radarr: guid and indexer id are required")
	}
	return c.Do(ctx, http.MethodPost, "/release", nil, map[string]any{"guid": guid, "indexerId": indexerID}, nil, RequestTimeout)
}
