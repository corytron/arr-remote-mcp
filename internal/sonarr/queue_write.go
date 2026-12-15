package sonarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

// Release 2 queue, history and blocklist calls (design §5.3, research §9):
// DELETE /queue/bulk, POST /history/failed/{id} and DELETE /blocklist/{id},
// with the lookups they need. Sonarr has no GET /history/{id} and no
// GET /blocklist/{id}, so one row is found by binary search over the paged
// list sorted by id (about 15 small requests for 50 000 rows).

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

// maxProbes bounds the binary search (2^40 rows is far beyond any library).
const maxProbes = 40

// findByID looks one row up in a paged list that Sonarr can sort by id.
func findByID[T any](ctx context.Context, c *Client, path string, id int, extra url.Values, idOf func(T) int) (T, bool, error) {
	var zero T
	probe := func(n int) (T, int, error) {
		q := url.Values{"page": {strconv.Itoa(n)}, "pageSize": {"1"}, "sortKey": {"id"}, "sortDirection": {"ascending"}}
		for k, v := range extra {
			q[k] = v
		}
		var pg idPage[T]
		if err := c.get(ctx, path, q, &pg); err != nil {
			return zero, 0, err
		}
		if len(pg.Records) == 0 {
			return zero, pg.TotalRecords, nil
		}
		return pg.Records[0], pg.TotalRecords, nil
	}
	if id <= 0 {
		return zero, false, nil
	}
	first, total, err := probe(1)
	if err != nil || total == 0 {
		return zero, false, err
	}
	switch got := idOf(first); {
	case got == id:
		return first, true, nil
	case got > id:
		return zero, false, nil
	}
	lo, hi := 2, total
	for i := 0; i < maxProbes && lo <= hi; i++ {
		mid := (lo + hi) / 2
		row, _, err := probe(mid)
		if err != nil {
			return zero, false, err
		}
		got := idOf(row)
		switch {
		case got == 0: // the list shrank under us
			hi = mid - 1
		case got == id:
			return row, true, nil
		case got < id:
			lo = mid + 1
		default:
			hi = mid - 1
		}
	}
	return zero, false, nil
}

// HistoryRowByID finds one history record, with its series and episode.
func (c *Client) HistoryRowByID(ctx context.Context, id int) (HistoryRow, bool, error) {
	return findByID(ctx, c, "/history", id, url.Values{"includeSeries": {"true"}, "includeEpisode": {"true"}},
		func(r HistoryRow) int { return r.ID })
}

// BlocklistRowByID finds one blocklist item, with its series.
func (c *Client) BlocklistRowByID(ctx context.Context, id int) (BlocklistRow, bool, error) {
	return findByID(ctx, c, "/blocklist", id, nil, func(r BlocklistRow) int { return r.ID })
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
