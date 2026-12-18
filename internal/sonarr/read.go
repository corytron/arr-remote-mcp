package sonarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

// Read endpoints (research note §2–§7, design §4). Each is one GET.

// AllSeries is GET /series.
func (c *Client) AllSeries(ctx context.Context) ([]Series, error) {
	var out []Series
	err := c.getCached(ctx, CacheSeriesList, "/series", nil, &out)
	return out, err
}

// SeriesByID is GET /series/{id}.
func (c *Client) SeriesByID(ctx context.Context, id int) (Series, error) {
	var out Series
	err := c.get(ctx, "/series/"+strconv.Itoa(id), nil, &out)
	return out, err
}

// LookupSeries is GET /series/lookup?term=.
func (c *Client) LookupSeries(ctx context.Context, term string) ([]Series, error) {
	var out []Series
	q := url.Values{"term": {term}}
	err := c.getCachedAs(ctx, CacheLookup, LookupTimeout, lookupKey(term), "/series/lookup", q, &out)
	return out, err
}

// Episodes is GET /episode?seriesId=[&seasonNumber=]; season < 0 means all.
func (c *Client) Episodes(ctx context.Context, seriesID, season int) ([]Episode, error) {
	q := url.Values{"seriesId": {strconv.Itoa(seriesID)}}
	if season >= 0 {
		q.Set("seasonNumber", strconv.Itoa(season))
	}
	var out []Episode
	err := c.get(ctx, "/episode", q, &out)
	return out, err
}

// QualityProfiles is GET /qualityprofile.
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

// Languages is GET /language.
func (c *Client) Languages(ctx context.Context) ([]Language, error) {
	var out []Language
	err := c.getCached(ctx, CacheStatic, "/language", nil, &out)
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

// Health is GET /health.
func (c *Client) Health(ctx context.Context) ([]Health, error) {
	var out []Health
	err := c.get(ctx, "/health", nil, &out)
	return out, err
}

// Provider kinds for Providers.
const (
	DownloadClients = "downloadclient"
	Indexers        = "indexer"
	ImportLists     = "importlist"
	Notifications   = "notification"
)

// Providers is GET /downloadclient, /indexer, /importlist or /notification.
// Settings (`fields`) are not decoded.
func (c *Client) Providers(ctx context.Context, kind string) ([]Provider, error) {
	switch kind {
	case DownloadClients, Indexers, ImportLists, Notifications:
	default:
		return nil, errors.New("sonarr: unknown provider kind")
	}
	var out []Provider
	err := c.getCached(ctx, CacheProviders, "/"+kind, nil, &out)
	return out, err
}

// MaxQueue is the most queue records one call reads.
const MaxQueue = 500

// Queue is GET /queue, newest first, including items of unknown series,
// with each record's series title and episode. The v3 queue has one record
// per episode, so a season pack is several records with one download id.
func (c *Client) Queue(ctx context.Context) (QueuePage, error) {
	q := url.Values{
		"page": {"1"}, "pageSize": {strconv.Itoa(MaxQueue)}, "sortKey": {"added"}, "sortDirection": {"descending"},
		"includeUnknownSeriesItems": {"true"}, "includeSeries": {"true"}, "includeEpisode": {"true"},
	}
	var out QueuePage
	err := c.get(ctx, "/queue", q, &out)
	return out, err
}

// ImportCandidates is GET /manualimport for a download id or a folder
// (exactly one), filtering files already imported. It scans the folder, so
// it has the longer timeout.
func (c *Client) ImportCandidates(ctx context.Context, downloadID, folder string) ([]ImportCandidate, error) {
	if (downloadID == "") == (folder == "") {
		return nil, errors.New("sonarr: exactly one of download id or folder")
	}
	q := url.Values{"filterExistingFiles": {"true"}}
	if downloadID != "" {
		q.Set("downloadId", downloadID)
	} else {
		q.Set("folder", folder)
	}
	var out []ImportCandidate
	err := c.do(ctx, http.MethodGet, "/manualimport", q, nil, &out, ManualImportTimeout)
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

// MediaManagementConfig is GET /config/mediamanagement.
func (c *Client) MediaManagementConfig(ctx context.Context) (MediaManagement, error) {
	var out MediaManagement
	err := c.get(ctx, "/config/mediamanagement", nil, &out)
	return out, err
}
