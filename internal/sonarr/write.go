package sonarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

// The only writes the client can make (design §4): POST /series,
// DELETE /series/{id}, POST /command with an allowlisted name, and the
// side-effect-free reprocess POST /manualimport.

// AllowedCommands are the command names POST /command accepts (design §5.3,
// research §6). ManualImport and RenameFiles are posted only by their own
// tools (manual_import, rename_files), never by run_command.
var AllowedCommands = map[string]bool{
	"RefreshSeries": true, "RescanSeries": true, "RssSync": true, "DownloadedEpisodesScan": true,
	"MissingEpisodeSearch": true, "CutoffUnmetEpisodeSearch": true, "SeriesSearch": true, "SeasonSearch": true,
	"EpisodeSearch": true, "RefreshMonitoredDownloads": true, "CheckHealth": true, "ManualImport": true,
	"RenameFiles": true,
}

// ErrCommandNotAllowed is returned for a command outside AllowedCommands.
var ErrCommandNotAllowed = errors.New("sonarr: command not allowed")

// AddOptions is a new series' AddSeriesOptions.
type AddOptions struct {
	Monitor                      string `json:"monitor"`
	SearchForMissingEpisodes     bool   `json:"searchForMissingEpisodes"`
	SearchForCutoffUnmetEpisodes bool   `json:"searchForCutoffUnmetEpisodes"`
}

// NewSeries is the POST /series body: a lookup result plus the choices.
type NewSeries struct {
	Series
	AddOptions AddOptions `json:"addOptions"`
}

// AddSeries is POST /series. Sonarr refuses a duplicate or an invalid
// choice with a validation error (KindRejected).
func (c *Client) AddSeries(ctx context.Context, s NewSeries) (Series, error) {
	if s.Tags == nil {
		s.Tags = []int{}
	}
	var out Series
	err := c.do(ctx, http.MethodPost, "/series", nil, s, &out, RequestTimeout)
	return out, err
}

// DeleteSeries is DELETE /series/{id}. With deleteFiles Sonarr removes the
// series folder (to the recycle bin when one is set).
func (c *Client) DeleteSeries(ctx context.Context, id int, deleteFiles, addExclusion bool) error {
	if id <= 0 {
		return errors.New("sonarr: series id must be positive")
	}
	q := url.Values{"deleteFiles": {strconv.FormatBool(deleteFiles)}, "addImportListExclusion": {strconv.FormatBool(addExclusion)}}
	return c.do(ctx, http.MethodDelete, "/series/"+strconv.Itoa(id), q, nil, nil, RequestTimeout)
}

// EpisodeFileByID is GET /episodefile/{id}.
func (c *Client) EpisodeFileByID(ctx context.Context, id int) (EpisodeFile, error) {
	var out EpisodeFile
	err := c.get(ctx, "/episodefile/"+strconv.Itoa(id), nil, &out)
	return out, err
}

// EpisodesOfFile is GET /episode?episodeFileId=: the episodes one file holds.
func (c *Client) EpisodesOfFile(ctx context.Context, fileID int) ([]Episode, error) {
	var out []Episode
	err := c.get(ctx, "/episode", url.Values{"episodeFileId": {strconv.Itoa(fileID)}}, &out)
	return out, err
}

// DeleteEpisodeFile is DELETE /episodefile/{id}: Sonarr moves the file to
// the recycle bin when one is set and deletes it otherwise, then detaches
// its episodes (and unmonitors them when "Unmonitor Deleted Episodes" is on).
func (c *Client) DeleteEpisodeFile(ctx context.Context, id int) error {
	if id <= 0 {
		return errors.New("sonarr: episode file id must be positive")
	}
	return c.do(ctx, http.MethodDelete, "/episodefile/"+strconv.Itoa(id), nil, nil, nil, RequestTimeout)
}

// PostCommand is POST /command with body (which must hold "name"). Sonarr
// returns the queued command, or an identical one already queued or running.
func (c *Client) PostCommand(ctx context.Context, body map[string]any) (Command, error) {
	name, _ := body["name"].(string)
	if !AllowedCommands[name] {
		return Command{}, ErrCommandNotAllowed
	}
	var out Command
	err := c.do(ctx, http.MethodPost, "/command", nil, body, &out, RequestTimeout)
	return out, err
}

// ReprocessItem is one ManualImportReprocessResource (research §7.3).
type ReprocessItem struct {
	Path         string        `json:"path"`
	SeriesID     int           `json:"seriesId"`
	SeasonNumber *int          `json:"seasonNumber,omitempty"`
	EpisodeIDs   []int         `json:"episodeIds"`
	Quality      *QualityModel `json:"quality,omitempty"`
	Languages    []Language    `json:"languages"`
	ReleaseGroup string        `json:"releaseGroup"`
	DownloadID   string        `json:"downloadId,omitempty"`
	IndexerFlags int           `json:"indexerFlags"`
	ReleaseType  string        `json:"releaseType"`
}

// Reprocess is POST /manualimport: Sonarr re-runs its import decision on
// the corrected items and returns them with fresh rejections. It changes
// nothing on disk or in the database.
func (c *Client) Reprocess(ctx context.Context, items []ReprocessItem) ([]ImportCandidate, error) {
	var out []ImportCandidate
	err := c.do(ctx, http.MethodPost, "/manualimport", nil, items, &out, ManualImportTimeout)
	return out, err
}
