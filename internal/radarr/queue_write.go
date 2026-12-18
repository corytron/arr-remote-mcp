package radarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Queue, history and blocklist writes (multi-app.md §5.2): DELETE
// /queue/bulk, POST /history/failed/{id} and DELETE /blocklist/{id}, with the
// lookups they need. Radarr has no GET /history/{id} and no GET
// /blocklist/{id} and ignores sortKey=id, so one row is found by a bounded
// scan of the newest rows.

// QueueByDownload returns every queue record that carries downloadID.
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

// QueueByDownloads groups the queue records of every download id in ids with
// one queue read. Ids with no record are absent from the map.
func (c *Client) QueueByDownloads(ctx context.Context, ids []string) (map[string][]QueueItem, error) {
	page, err := c.Queue(ctx)
	if err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := map[string][]QueueItem{}
	for _, q := range page.Records {
		if want[q.DownloadID] {
			out[q.DownloadID] = append(out[q.DownloadID], q)
		}
	}
	return out, nil
}

// RemoveQueueRecords is DELETE /queue/bulk with {ids} in the body and the
// three flags in the query. changeCategory is never sent.
func (c *Client) RemoveQueueRecords(ctx context.Context, ids []int, removeFromClient, blocklist, skipRedownload bool) error {
	if len(ids) == 0 {
		return errors.New("radarr: no queue ids")
	}
	q := url.Values{
		"removeFromClient": {strconv.FormatBool(removeFromClient)},
		"blocklist":        {strconv.FormatBool(blocklist)},
		"skipRedownload":   {strconv.FormatBool(skipRedownload)},
	}
	return c.Do(ctx, http.MethodDelete, "/queue/bulk", q, map[string][]int{"ids": ids}, nil, RequestTimeout)
}

// HistoryRow is one history record. Data is Radarr's per-event map: it can
// hold download and info URLs and the guid, and HistoryData reads named keys
// only.
type HistoryRow = HistoryRecord

// BlocklistRow is one blocklisted release.
type BlocklistRow = BlocklistRecord

type idPage[T any] struct {
	TotalRecords int `json:"totalRecords"`
	Records      []T `json:"records"`
}

// The bounded scan that stands in for a lookup by id: Radarr has no GET by id
// for history or the blocklist and ignores sortKey=id (it sorts by date), so
// rows are read newest first. A first page of ScanFirstPage rows answers a
// recent id in one small request; the loop then restarts from page 1 at
// ScanPageSize, up to ScanMaxPages pages of ScanPageSize rows (5000 rows) or
// ScanDeadline (design §4). An optional movie narrows the scan with
// movieIds=. They are variables so tests can shrink them.
var (
	ScanFirstPage = 50
	ScanPageSize  = 250
	ScanMaxPages  = 20
	ScanDeadline  = 20 * time.Second
	ScanRowsLimit = func() int { return ScanPageSize * ScanMaxPages }
)

// scanByID reads pages of path (newest first) until it finds the row with
// id. capped is true when the scan stopped before the last page, so the row
// may exist further back. movieID > 0 sends movieIds=<id>.
func scanByID[T any](ctx context.Context, c *Client, path string, id, movieID int, extra url.Values, idOf func(T) int) (row T, found, capped bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, ScanDeadline)
	defer cancel()
	read := func(page, size int) (idPage[T], error) {
		q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(size)}, "sortKey": {"date"}, "sortDirection": {"descending"}}
		for k, v := range extra {
			q[k] = v
		}
		if movieID > 0 {
			q.Set("movieIds", strconv.Itoa(movieID))
		}
		var pg idPage[T]
		return pg, c.get(ctx, path, q, &pg)
	}
	find := func(pg idPage[T]) (T, bool) {
		for _, r := range pg.Records {
			if idOf(r) == id {
				return r, true
			}
		}
		var zero T
		return zero, false
	}
	if ScanFirstPage > 0 && ScanFirstPage < ScanPageSize {
		pg, err := read(1, ScanFirstPage)
		if err != nil {
			return row, false, false, err
		}
		if r, ok := find(pg); ok {
			return r, true, false, nil
		}
		if len(pg.Records) == 0 || ScanFirstPage >= pg.TotalRecords {
			return row, false, false, nil
		}
	}
	for n := 1; ; n++ {
		if n > ScanMaxPages {
			return row, false, true, nil
		}
		pg, err := read(n, ScanPageSize)
		if err != nil {
			return row, false, false, err
		}
		if r, ok := find(pg); ok {
			return r, true, false, nil
		}
		if len(pg.Records) == 0 || n*ScanPageSize >= pg.TotalRecords {
			return row, false, false, nil
		}
	}
}

// GrabbedHistoryByID scans the most recent grabbed events (event type 1) for
// id, of one movie when movieID > 0.
func (c *Client) GrabbedHistoryByID(ctx context.Context, id, movieID int) (HistoryRow, bool, bool, error) {
	return scanByID(ctx, c, "/history", id, movieID, url.Values{"eventType": {"1"}, "includeMovie": {"true"}},
		func(r HistoryRow) int { return r.ID })
}

// AnyHistoryByID scans the most recent events of every type for id, of one
// movie when movieID > 0.
func (c *Client) AnyHistoryByID(ctx context.Context, id, movieID int) (HistoryRow, bool, bool, error) {
	return scanByID(ctx, c, "/history", id, movieID, url.Values{"includeMovie": {"true"}},
		func(r HistoryRow) int { return r.ID })
}

// BlocklistRowByID scans the most recent blocklist items for id, of one movie
// when movieID > 0.
func (c *Client) BlocklistRowByID(ctx context.Context, id, movieID int) (BlocklistRow, bool, bool, error) {
	return scanByID(ctx, c, "/blocklist", id, movieID, nil, func(r BlocklistRow) int { return r.ID })
}

// MarkHistoryFailed is POST /history/failed/{id}: Radarr marks the grab
// failed, blocklists the release and may search again.
func (c *Client) MarkHistoryFailed(ctx context.Context, id int) error {
	if id <= 0 {
		return errors.New("radarr: history id must be positive")
	}
	return c.Do(ctx, http.MethodPost, "/history/failed/"+strconv.Itoa(id), nil, nil, nil, RequestTimeout)
}

// DeleteBlocklistRow is DELETE /blocklist/{id}.
func (c *Client) DeleteBlocklistRow(ctx context.Context, id int) error {
	if id <= 0 {
		return errors.New("radarr: blocklist id must be positive")
	}
	return c.Do(ctx, http.MethodDelete, "/blocklist/"+strconv.Itoa(id), nil, nil, nil, RequestTimeout)
}
