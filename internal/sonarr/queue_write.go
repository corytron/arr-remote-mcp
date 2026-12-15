package sonarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Release 2 queue, history and blocklist calls (design §5.3, research §9):
// DELETE /queue/bulk, POST /history/failed/{id} and DELETE /blocklist/{id},
// with the lookups they need. Sonarr has no GET /history/{id} and no
// GET /blocklist/{id}, and ignores sortKey=id, so one row is found by a
// bounded scan of the newest rows (research §9).

// QueueByDownload returns every queue record that carries downloadID: one
// per episode for a season pack (research §7.1).
func (c *Client) QueueByDownload(ctx context.Context, downloadID string) ([]QueueItem, error) {
	page, err := c.Queue(ctx)
	if err != nil {
		return nil, err
	}
	var out []QueueItem
	for _, q := range page.Records {
		if q.DownloadID == downloadID {
			out = append(out, q)
		}
	}
	return out, nil
}

// RemoveQueueRecords is DELETE /queue/bulk with {ids} in the body and the
// three flags in the query.
func (c *Client) RemoveQueueRecords(ctx context.Context, ids []int, removeFromClient, blocklist, skipRedownload bool) error {
	if len(ids) == 0 {
		return errors.New("sonarr: no queue ids")
	}
	q := url.Values{
		"removeFromClient": {strconv.FormatBool(removeFromClient)},
		"blocklist":        {strconv.FormatBool(blocklist)},
		"skipRedownload":   {strconv.FormatBool(skipRedownload)},
	}
	return c.do(ctx, http.MethodDelete, "/queue/bulk", q, map[string][]int{"ids": ids}, nil, RequestTimeout)
}

// HistoryRow is one history record. Data is Sonarr's per-event map: it can
// hold download and info URLs and the guid (research §9), so callers read
// named keys only.
type HistoryRow struct {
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
	Series            *QueueSeries   `json:"series"`
}

// BlocklistRow is one blocklisted release.
type BlocklistRow struct {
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
	Series      *QueueSeries  `json:"series"`
}

type idPage[T any] struct {
	TotalRecords int `json:"totalRecords"`
	Records      []T `json:"records"`
}

// The bounded scan that stands in for a lookup by id: Sonarr has no GET
// by id for history or the blocklist and ignores sortKey=id (it sorts by
// date), so rows are read newest first, a page at a time, up to
// ScanMaxPages pages of ScanPageSize rows (5000 rows) or ScanDeadline.
// They are variables so tests can shrink them.
var (
	ScanPageSize  = 250
	ScanMaxPages  = 20
	ScanDeadline  = 20 * time.Second
	ScanRowsLimit = func() int { return ScanPageSize * ScanMaxPages }
)

// scanByID reads pages of path (newest first, Sonarr's default order) until
// it finds the row with id. capped is true when the scan stopped before the
// last page, so the row may exist further back.
func scanByID[T any](ctx context.Context, c *Client, path string, id int, extra url.Values, idOf func(T) int) (row T, found, capped bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, ScanDeadline)
	defer cancel()
	for n := 1; ; n++ {
		if n > ScanMaxPages {
			return row, false, true, nil
		}
		q := url.Values{"page": {strconv.Itoa(n)}, "pageSize": {strconv.Itoa(ScanPageSize)}}
		for k, v := range extra {
			q[k] = v
		}
		var pg idPage[T]
		if err := c.get(ctx, path, q, &pg); err != nil {
			return row, false, false, err
		}
		for _, r := range pg.Records {
			if idOf(r) == id {
				return r, true, false, nil
			}
		}
		if len(pg.Records) == 0 || n*ScanPageSize >= pg.TotalRecords {
			return row, false, false, nil
		}
	}
}

// GrabbedHistoryByID scans the most recent grabbed events for id.
func (c *Client) GrabbedHistoryByID(ctx context.Context, id int) (HistoryRow, bool, bool, error) {
	return scanByID(ctx, c, "/history", id, url.Values{"eventType": {"1"}, "includeSeries": {"true"}, "includeEpisode": {"true"}},
		func(r HistoryRow) int { return r.ID })
}

// AnyHistoryByID scans the most recent events of every type for id.
func (c *Client) AnyHistoryByID(ctx context.Context, id int) (HistoryRow, bool, bool, error) {
	return scanByID(ctx, c, "/history", id, url.Values{"includeSeries": {"true"}, "includeEpisode": {"true"}},
		func(r HistoryRow) int { return r.ID })
}

// BlocklistRowByID scans the most recent blocklist items for id.
func (c *Client) BlocklistRowByID(ctx context.Context, id int) (BlocklistRow, bool, bool, error) {
	return scanByID(ctx, c, "/blocklist", id, nil, func(r BlocklistRow) int { return r.ID })
}

// MarkHistoryFailed is POST /history/failed/{id}: Sonarr marks the grab
// failed, blocklists the release and may search again.
func (c *Client) MarkHistoryFailed(ctx context.Context, id int) error {
	if id <= 0 {
		return errors.New("sonarr: history id must be positive")
	}
	return c.do(ctx, http.MethodPost, "/history/failed/"+strconv.Itoa(id), nil, nil, nil, RequestTimeout)
}

// DeleteBlocklistRow is DELETE /blocklist/{id}.
func (c *Client) DeleteBlocklistRow(ctx context.Context, id int) error {
	if id <= 0 {
		return errors.New("sonarr: blocklist id must be positive")
	}
	return c.do(ctx, http.MethodDelete, "/blocklist/"+strconv.Itoa(id), nil, nil, nil, RequestTimeout)
}
