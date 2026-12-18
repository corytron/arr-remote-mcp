package radarr

import (
	"context"
	"net/http"
	"testing"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

func TestQueueByDownload(t *testing.T) {
	_, c := newFake(t)
	ctx := context.Background()
	one, err := c.QueueByDownload(ctx, fake.RadarrDLBlocked)
	if err != nil || len(one) != 1 || one[0].ID != 602 {
		t.Fatalf("%+v %v", one, err)
	}
	none, err := c.QueueByDownload(ctx, "nope")
	if err != nil || len(none) != 0 {
		t.Fatalf("%+v %v", none, err)
	}
	by, err := c.QueueByDownloads(ctx, []string{fake.RadarrDLBlocked, fake.RadarrDLFailed, "nope"})
	if err != nil || len(by) != 2 || by[fake.RadarrDLFailed][0].ID != 604 {
		t.Fatalf("%+v %v", by, err)
	}
}

func TestRemoveQueueRecords(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	if err := c.RemoveQueueRecords(ctx, []int{602, 604}, true, true, false); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 0, http.MethodDelete, "/queue/bulk", "blocklist=true&removeFromClient=true&skipRedownload=false", `{"ids":[602,604]}`)
	if f.HasQueue(602) || f.HasQueue(604) || !f.HasQueue(601) {
		t.Fatal("wrong records removed")
	}
	// Both records had a movie, so both releases are on the blocklist now.
	b, err := c.Blocklist(ctx, 0, 1, 50)
	if err != nil || b.TotalRecords != 5 {
		t.Fatalf("blocklist %d %v", b.TotalRecords, err)
	}
	if err := c.RemoveQueueRecords(ctx, nil, false, false, false); err == nil {
		t.Fatal("no ids accepted")
	}
	if len(f.Writes()) != 1 {
		t.Fatalf("writes %+v", f.Writes())
	}
}

func TestHistoryAndBlocklistScans(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	row, found, capped, err := c.GrabbedHistoryByID(ctx, 9, 4)
	if err != nil || !found || capped || row.ID != 9 || row.DownloadID != fake.RadarrDLDownloading || row.EventType != "grabbed" || row.Movie == nil || row.Movie.ID != 4 {
		t.Fatalf("%+v %v %v %v", row, found, capped, err)
	}
	noLeak(t, "history row", row)
	q := f.QueriesSeen()
	last := q[len(q)-1]
	for _, want := range []string{"eventType=1", "movieIds=4", "includeMovie=true", "pageSize=50"} {
		if !contains(last, want) {
			t.Errorf("query %q lacks %s", last, want)
		}
	}
	// The movie filter and the event type narrow the scan.
	if _, found, _, err := c.GrabbedHistoryByID(ctx, 9, 3); err != nil || found {
		t.Fatalf("wrong movie: %v %v", found, err)
	}
	if _, found, _, err := c.GrabbedHistoryByID(ctx, 2, 0); err != nil || found {
		t.Fatalf("an import is not a grab: %v %v", found, err)
	}
	if r, found, _, err := c.AnyHistoryByID(ctx, 2, 1); err != nil || !found || r.EventType != "downloadFolderImported" {
		t.Fatalf("any: %+v %v %v", r, found, err)
	}
	if _, found, _, err := c.AnyHistoryByID(ctx, 12345, 0); err != nil || found {
		t.Fatalf("unknown id: %v %v", found, err)
	}
	b, found, capped, err := c.BlocklistRowByID(ctx, 2, 9)
	if err != nil || !found || capped || b.Indexer != "Indexer Two" {
		t.Fatalf("%+v %v %v %v", b, found, capped, err)
	}
	if _, found, _, _ := c.BlocklistRowByID(ctx, 2, 1); found {
		t.Fatal("found under the wrong movie")
	}
	if len(f.Writes()) != 0 {
		t.Fatalf("a scan wrote: %+v", f.Writes())
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestScanIsBounded(t *testing.T) {
	_, c := newFake(t)
	first, size, pages := ScanFirstPage, ScanPageSize, ScanMaxPages
	defer func() { ScanFirstPage, ScanPageSize, ScanMaxPages = first, size, pages }()
	ScanFirstPage, ScanPageSize, ScanMaxPages = 2, 3, 2
	if got := ScanRowsLimit(); got != 6 {
		t.Fatalf("limit %d", got)
	}
	// History id 1 is the oldest of 11 rows: past the six newest.
	if _, found, capped, err := c.AnyHistoryByID(context.Background(), 1, 0); err != nil || found || !capped {
		t.Fatalf("found %v capped %v err %v", found, capped, err)
	}
	// The newest row is found on the first, small page.
	if r, found, capped, err := c.AnyHistoryByID(context.Background(), 8, 0); err != nil || !found || capped || r.ID != 8 {
		t.Fatalf("%+v %v %v %v", r, found, capped, err)
	}
}

func TestMarkHistoryFailedAndBlocklistDelete(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	if err := c.MarkHistoryFailed(ctx, 5); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 0, http.MethodPost, "/history/failed/5", "", "")
	if h, err := c.History(ctx, HistoryQuery{MovieID: 2, EventTypes: []string{"downloadFailed"}, Size: 50}); err != nil || h.TotalRecords != 2 {
		t.Fatalf("history %d %v", h.TotalRecords, err)
	}
	if err := c.MarkHistoryFailed(ctx, 4040); KindOf(err) != KindNotFound {
		t.Fatalf("unknown row: %v", err)
	}
	f.DropHistory(3)
	if err := c.MarkHistoryFailed(ctx, 3); KindOf(err) != KindNotFound {
		t.Fatalf("dropped row: %v", err)
	}
	if err := c.DeleteBlocklistRow(ctx, 2); err != nil {
		t.Fatal(err)
	}
	wantWrite(t, f, 3, http.MethodDelete, "/blocklist/2", "", "")
	if f.HasBlocklist(2) || !f.HasBlocklist(1) {
		t.Fatal("wrong row removed")
	}
	if err := c.DeleteBlocklistRow(ctx, 2); KindOf(err) != KindNotFound {
		t.Fatalf("second delete: %v", err)
	}
	if c.MarkHistoryFailed(ctx, 0) == nil || c.DeleteBlocklistRow(ctx, -1) == nil {
		t.Fatal("non-positive id accepted")
	}
}
