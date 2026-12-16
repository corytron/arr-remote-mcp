package sonarr

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Release 2 monitoring and rename calls (design §5.3, D18). Monitoring goes
// only through the editor, season-pass and episode-monitor endpoints: never
// PUT /series/{id}, which replaces the whole resource (research §9).

// SetSeriesMonitored is PUT /series/editor for one series. monitorNewItems
// is "all", "none" or "" to leave it alone.
func (c *Client) SetSeriesMonitored(ctx context.Context, id int, monitored bool, monitorNewItems string) error {
	body := map[string]any{"seriesIds": []int{id}, "monitored": monitored}
	if monitorNewItems != "" {
		body["monitorNewItems"] = monitorNewItems
	}
	return c.do(ctx, http.MethodPut, "/series/editor", nil, body, nil, RequestTimeout)
}

// SeriesEdit holds the settings edit_series may change (design §5.3, D21).
// A zero field is left out of the request, and the editor leaves alone what
// it is not sent.
type SeriesEdit struct {
	SeriesType       string // standard, daily or anime
	QualityProfileID int
	SeasonFolder     *bool
}

// EditSeries is PUT /series/editor for one series, with only the set fields.
func (c *Client) EditSeries(ctx context.Context, id int, e SeriesEdit) error {
	body := map[string]any{"seriesIds": []int{id}}
	if e.SeriesType != "" {
		body["seriesType"] = e.SeriesType
	}
	if e.QualityProfileID > 0 {
		body["qualityProfileId"] = e.QualityProfileID
	}
	if e.SeasonFolder != nil {
		body["seasonFolder"] = *e.SeasonFolder
	}
	return c.do(ctx, http.MethodPut, "/series/editor", nil, body, nil, RequestTimeout)
}

// SeasonFlag is one season's monitored flag in a season-pass update.
type SeasonFlag struct {
	SeasonNumber int  `json:"seasonNumber"`
	Monitored    bool `json:"monitored"`
}

// SetSeasonsMonitored is POST /seasonpass for one series. Seasons not
// listed keep their flags, and no episode changes (research §9).
func (c *Client) SetSeasonsMonitored(ctx context.Context, id int, seasons []SeasonFlag) error {
	body := map[string]any{"series": []map[string]any{{"id": id, "seasons": seasons}}}
	return c.do(ctx, http.MethodPost, "/seasonpass", nil, body, nil, RequestTimeout)
}

// SetEpisodesMonitored is PUT /episode/monitor.
func (c *Client) SetEpisodesMonitored(ctx context.Context, ids []int, monitored bool) error {
	body := map[string]any{"episodeIds": ids, "monitored": monitored}
	return c.do(ctx, http.MethodPut, "/episode/monitor", nil, body, nil, RequestTimeout)
}

// RenameItem is one RenameEpisodeResource: a file whose name would change.
type RenameItem struct {
	SeriesID       int    `json:"seriesId"`
	SeasonNumber   int    `json:"seasonNumber"`
	EpisodeNumbers []int  `json:"episodeNumbers"`
	EpisodeFileID  int    `json:"episodeFileId"`
	ExistingPath   string `json:"existingPath"`
	NewPath        string `json:"newPath"`
}

// RenamePreview is GET /rename?seriesId[&seasonNumber]; season < 0 means
// the whole series. It changes nothing.
func (c *Client) RenamePreview(ctx context.Context, seriesID, season int) ([]RenameItem, error) {
	q := url.Values{"seriesId": {strconv.Itoa(seriesID)}}
	if season >= 0 {
		q.Set("seasonNumber", strconv.Itoa(season))
	}
	var out []RenameItem
	err := c.get(ctx, "/rename", q, &out)
	return out, err
}
