package sonarr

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
// never decoded (design D17). GUID is the key to grab by and never leaves
// the server.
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
	FullSeason        bool         `json:"fullSeason"`
	SeasonNumber      int          `json:"seasonNumber"`
	EpisodeNumbers    []int        `json:"episodeNumbers"`
	Approved          bool         `json:"approved"`
	Rejections        []string     `json:"rejections"`
	DownloadClient    string       `json:"downloadClient"`
}

// SearchReleasesForEpisode is GET /release?episodeId= (a live indexer search).
func (c *Client) SearchReleasesForEpisode(ctx context.Context, episodeID int) ([]Release, error) {
	if episodeID <= 0 {
		return nil, errors.New("sonarr: episode id must be positive")
	}
	return c.searchReleases(ctx, url.Values{"episodeId": {strconv.Itoa(episodeID)}})
}

// SearchReleasesForSeason is GET /release?seriesId=&seasonNumber=.
func (c *Client) SearchReleasesForSeason(ctx context.Context, seriesID, season int) ([]Release, error) {
	if seriesID <= 0 || season < 0 {
		return nil, errors.New("sonarr: series id must be positive and season not negative")
	}
	return c.searchReleases(ctx, url.Values{"seriesId": {strconv.Itoa(seriesID)}, "seasonNumber": {strconv.Itoa(season)}})
}

func (c *Client) searchReleases(ctx context.Context, q url.Values) ([]Release, error) {
	var out []Release
	err := c.do(ctx, http.MethodGet, "/release", q, nil, &out, ReleaseSearchTimeout)
	return out, err
}

// EpisodeForRelease is GET /episode/{id}, used to tell an unknown episode id
// from a failed search: Sonarr answers an unknown id on GET /release with 500.
func (c *Client) EpisodeForRelease(ctx context.Context, id int) (Episode, error) {
	var e Episode
	err := c.get(ctx, "/episode/"+strconv.Itoa(id), nil, &e)
	return e, err
}

// GrabRelease is POST /release {guid, indexerId}: Sonarr grabs from its own
// 30-minute cache of search results and answers 404 once it has expired. The
// reply only echoes the posted body (research §9), so nothing is read from it.
func (c *Client) GrabRelease(ctx context.Context, guid string, indexerID int) error {
	if guid == "" || indexerID <= 0 {
		return errors.New("sonarr: guid and indexer id are required")
	}
	return c.do(ctx, http.MethodPost, "/release", nil, map[string]any{"guid": guid, "indexerId": indexerID}, nil, RequestTimeout)
}
