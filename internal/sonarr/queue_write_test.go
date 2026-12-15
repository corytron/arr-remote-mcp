package sonarr

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
)

// scanServer serves total rows with ids total..1 (newest first) from
// /history and /blocklist, paged as Sonarr pages them, and records every
// request's query.
func scanServer(t *testing.T, total int) (*Client, func() []url.Values) {
	t.Helper()
	var mu sync.Mutex
	var got []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.URL.Query())
		mu.Unlock()
		q := r.URL.Query()
		page, _ := strconv.Atoi(q.Get("page"))
		size, _ := strconv.Atoi(q.Get("pageSize"))
		recs := []map[string]any{}
		for i := (page - 1) * size; i < page*size && i < total; i++ {
			recs = append(recs, map[string]any{"id": total - i, "seriesId": 3})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"page": page, "pageSize": size, "totalRecords": total, "records": recs})
	}))
	t.Cleanup(srv.Close)
	c, err := New(Config{URL: srv.URL, APIKey: "k", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return c, func() []url.Values { mu.Lock(); defer mu.Unlock(); return append([]url.Values(nil), got...) }
}

func TestScanFirstPageHitIsOneSmallRequest(t *testing.T) {
	c, reqs := scanServer(t, 1000)
	row, ok, capped, err := c.BlocklistRowByID(context.Background(), 990, 0)
	if err != nil || !ok || capped || row.ID != 990 {
		t.Fatalf("%v %v %v %+v", err, ok, capped, row)
	}
	got := reqs()
	if len(got) != 1 || got[0].Get("pageSize") != "50" || got[0].Get("page") != "1" || got[0].Has("seriesIds") {
		t.Fatalf("requests: %v", got)
	}
}

func TestScanMissInFirstPageContinuesAtFullPages(t *testing.T) {
	c, reqs := scanServer(t, 1000)
	// Id 700 is the 301st row: page 2 of 250.
	row, ok, _, err := c.GrabbedHistoryByID(context.Background(), 700, 3)
	if err != nil || !ok || row.ID != 700 {
		t.Fatalf("%v %v %+v", err, ok, row)
	}
	got := reqs()
	var sizes []string
	for _, q := range got {
		sizes = append(sizes, q.Get("page")+"x"+q.Get("pageSize"))
		if q.Get("seriesIds") != "3" || q.Get("eventType") != "1" {
			t.Fatalf("series or type filter missing: %v", q)
		}
	}
	if want := []string{"1x50", "1x250", "2x250"}; !equal(sizes, want) {
		t.Fatalf("requests %v, want %v", sizes, want)
	}
}

func TestScanSmallListEndsAfterFirstPage(t *testing.T) {
	c, reqs := scanServer(t, 30)
	if _, ok, capped, err := c.AnyHistoryByID(context.Background(), 99, 0); err != nil || ok || capped {
		t.Fatalf("%v %v %v", err, ok, capped)
	}
	if got := reqs(); len(got) != 1 {
		t.Fatalf("requests: %v", got)
	}
}

func TestScanCapAndSkippedFirstPage(t *testing.T) {
	oldFirst, oldSize, oldPages := ScanFirstPage, ScanPageSize, ScanMaxPages
	t.Cleanup(func() { ScanFirstPage, ScanPageSize, ScanMaxPages = oldFirst, oldSize, oldPages })
	c, reqs := scanServer(t, 1000)
	// A first page that is not smaller than the page size is skipped.
	ScanPageSize, ScanMaxPages = 10, 3
	if _, ok, capped, err := c.BlocklistRowByID(context.Background(), 1, 0); err != nil || ok || !capped {
		t.Fatalf("%v %v %v", err, ok, capped)
	}
	got := reqs()
	if len(got) != 3 || got[0].Get("pageSize") != "10" {
		t.Fatalf("requests: %v", got)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
