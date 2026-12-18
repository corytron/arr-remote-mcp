package prowlarr

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

var ctx = context.Background()

func TestHealth(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	h, err := c.Health(ctx)
	if err != nil || len(h) != 1 || h[0].Type != "warning" || h[0].Source != "IndexerStatusCheck" || !strings.Contains(h[0].Message, "Indexer Three") {
		t.Fatalf("health %+v %v", h, err)
	}
}

func TestIndexersFixedFieldsAndFailure(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	list, err := c.Indexers(ctx)
	if err != nil || len(list) != 6 {
		t.Fatalf("%d indexers, %v", len(list), err)
	}
	noLeak(t, "indexers", list)
	one, three, five := list[0], list[2], list[4]
	if one.ID != 1 || one.Name != "Indexer One" || one.Protocol != "torrent" || one.Privacy != "public" || !one.Enable || one.Priority != 25 ||
		one.Implementation != "Cardigann" || one.Failing || one.MostRecentFailure != "" || one.Tags == nil {
		t.Fatalf("indexer one %+v", one)
	}
	if !three.Failing || three.MostRecentFailure != "2026-12-17T11:40:00Z" || three.DisabledTill != "2026-12-17T14:40:00Z" || three.Protocol != "usenet" || three.Privacy != "private" {
		t.Fatalf("indexer three %+v", three)
	}
	if five.Enable || five.Failing {
		t.Fatalf("indexer five %+v", five)
	}
	if list[1].Privacy != "private" || !slices.Equal(list[1].Tags, []int{1}) || list[3].Privacy != "semiPrivate" {
		t.Fatalf("privacy or tags: %+v %+v", list[1], list[3])
	}
	n, err := c.IndexerCounts(ctx)
	if err != nil || n != (IndexerCounts{Total: 6, Up: 4, Failing: 1, Disabled: 1}) {
		t.Fatalf("counts %+v %v", n, err)
	}
}

// The failure times come from /indexerstatus when the row has no status of
// its own, and a disabled indexer that also failed counts as disabled.
func TestIndexersStatusFromStatusRoute(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/indexer":
			w.Write([]byte(`[{"id":7,"name":"A","enable":true,"protocol":"torrent","privacy":"public","priority":1,"fields":[{"name":"x","value":"S3CRET"}]},
				{"id":8,"name":"B","enable":false,"protocol":"usenet","privacy":"private","priority":2,"status":{"indexerId":8,"mostRecentFailure":"2026-01-02T00:00:00Z"}}]`))
		case "/api/v1/indexerstatus":
			w.Write([]byte(`[{"id":1,"indexerId":7,"mostRecentFailure":"2026-01-01T00:00:00Z","disabledTill":"2026-01-01T01:00:00Z","initialFailure":"2025-12-31T00:00:00Z"}]`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	list, err := c.Indexers(ctx)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	if !list[0].Failing || list[0].DisabledTill != "2026-01-01T01:00:00Z" || list[0].MostRecentFailure != "2026-01-01T00:00:00Z" {
		t.Fatalf("A %+v", list[0])
	}
	if !list[1].Failing || list[1].MostRecentFailure != "2026-01-02T00:00:00Z" || list[1].Enable {
		t.Fatalf("B %+v", list[1])
	}
	if n := CountIndexers(list); n != (IndexerCounts{Total: 2, Failing: 1, Disabled: 1}) {
		t.Fatalf("counts %+v", n)
	}
	if b, _ := marshalString(list); strings.Contains(b, "S3CRET") {
		t.Fatal("a setting leaked")
	}
}

func TestIndexersAreCachedUntilAWrite(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	for range 3 {
		if _, err := c.Indexers(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.Count("GET /api/v1/indexer"); n != 1 {
		t.Fatalf("%d reads of /indexer", n)
	}
	if err := c.SetIndexersEnabled(ctx, []int{5}, true); err != nil {
		t.Fatal(err)
	}
	list, err := c.Indexers(ctx)
	if err != nil || !list[4].Enable || f.Count("GET /api/v1/indexer") != 2 {
		t.Fatalf("after the write: %+v %v", list[4], err)
	}
}

func TestIndexerByID(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	d, err := c.IndexerByID(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "indexer detail", d)
	if d.ID != 2 || d.Name != "Indexer Two" || d.Failing || !d.SupportsSearch || !d.SupportsRss {
		t.Fatalf("detail %+v", d)
	}
	cp := d.Capabilities
	if cp.LimitsMax != 100 || cp.LimitsDefault != 50 || !slices.Contains(cp.TvSearchParams, "tvdbId") || !slices.Contains(cp.MovieSearchParams, "imdbId") {
		t.Fatalf("capabilities %+v", cp)
	}
	if len(cp.Categories) != 1 || cp.Categories[0].ID != 5000 || cp.Categories[0].Name != "TV" || len(cp.Categories[0].SubCategories) != 4 ||
		cp.Categories[0].SubCategories[3] != (SubCategory{ID: 5070, Name: "TV/Anime"}) {
		t.Fatalf("categories %+v", cp.Categories)
	}
	d3, err := c.IndexerByID(ctx, 3)
	if err != nil || !d3.Failing || d3.DisabledTill == "" || len(d3.Capabilities.Categories) != 2 {
		t.Fatalf("detail three %+v %v", d3, err)
	}
	if _, err := c.IndexerByID(ctx, 0); err == nil {
		t.Fatal("id 0 accepted")
	}
}

func TestIndexerStats(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	now := time.Date(2026, 12, 18, 8, 30, 0, 0, time.UTC)
	c, err := New(Config{URL: f.URL, APIKey: fake.ProwlarrKey, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.IndexerStats(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "stats", st)
	if len(st.Indexers) != 6 || len(st.UserAgents) != 3 {
		t.Fatalf("stats %+v", st)
	}
	three := st.Indexers[2]
	if three.IndexerName != "Indexer Three" || three.NumberOfQueries != 40 || three.NumberOfFailedQueries != 31 || three.NumberOfFailedRss != 12 ||
		three.NumberOfFailedGrabs != 1 || three.AverageResponseTime != 1900 || three.AverageGrabResponseTime != 3100 || three.NumberOfAuthQueries != 2 {
		t.Fatalf("indexer three stats %+v", three)
	}
	if st.UserAgents[0] != (AppUsage{UserAgent: "Sonarr", NumberOfQueries: 210, NumberOfGrabs: 20}) {
		t.Fatalf("user agents %+v", st.UserAgents)
	}
	q := f.QueriesSeen()
	want := "GET /api/v1/indexerstats?endDate=2026-12-18T08%3A30%3A00Z&startDate=2026-12-11T08%3A30%3A00Z"
	if q[len(q)-1] != want {
		t.Fatalf("query %q, want %q", q[len(q)-1], want)
	}
	if _, err := c.IndexerStats(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if q = f.QueriesSeen(); q[len(q)-1] != "GET /api/v1/indexerstats" {
		t.Fatalf("all-time query %q", q[len(q)-1])
	}
	if _, err := c.IndexerStats(ctx, -1); err == nil {
		t.Fatal("negative days accepted")
	}
	if _, err := c.IndexerStats(ctx, 1_000_000); err != nil {
		t.Fatal(err)
	}
	if q = f.QueriesSeen(); !strings.Contains(q[len(q)-1], "startDate=2016-") {
		t.Fatalf("window not capped: %q", q[len(q)-1])
	}
}

func TestIndexerApps(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	apps, err := c.IndexerApps(ctx)
	if err != nil || len(apps) != 2 {
		t.Fatalf("apps %+v %v", apps, err)
	}
	noLeak(t, "apps", apps)
	if apps[0].Name != "Sonarr" || apps[0].Implementation != "Sonarr" || apps[0].SyncLevel != "fullSync" || !apps[0].Enable || !apps[0].Synced() ||
		apps[1].Implementation != "Radarr" || apps[0].Tags == nil {
		t.Fatalf("apps %+v", apps)
	}
	for _, a := range []IndexerApp{{Enable: false, SyncLevel: "fullSync"}, {Enable: true, SyncLevel: "disabled"}, {Enable: true}} {
		if a.Synced() {
			t.Errorf("%+v is synced", a)
		}
	}
	if !(IndexerApp{Enable: true, SyncLevel: "addOnly"}).Synced() {
		t.Error("addOnly is not synced")
	}
}

func TestOverview(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	o, err := c.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "overview", o)
	if len(o.Health) != 1 || o.Indexers != (IndexerCounts{Total: 6, Up: 4, Failing: 1, Disabled: 1}) || o.SyncedApps != 2 || o.TotalApps != 2 {
		t.Fatalf("overview %+v", o)
	}
	f.SetDown(true)
	if _, err := c.Overview(ctx); err == nil {
		t.Fatal("overview of a down app")
	}
}

func TestIndexerIDFromSyncedURL(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"http://prowlarr.example.net:9696/3/", 3, true},
		{"http://prowlarr.example.net:9696/3", 3, true},
		{"https://example.net/prowlarr/12/", 12, true},
		{"http://192.0.2.7:9696/4/api", 4, true},
		{"http://192.0.2.7:9696/4/API/", 4, true},
		{"http://192.0.2.7:9696/5/?x=1#f", 5, true},
		{" http://192.0.2.7:9696/6/ ", 6, true},
		{"192.0.2.7:9696/7/", 7, true},
		{"http://prowlarr.example.net:9696/", 0, false},
		{"http://prowlarr.example.net:9696", 0, false},
		{"http://prowlarr.example.net:9696/0/", 0, false},
		{"http://prowlarr.example.net:9696/-2/", 0, false},
		{"http://prowlarr.example.net:9696/abc/", 0, false},
		{"http://prowlarr.example.net:9696/3x/", 0, false},
		{"http://prowlarr.example.net:9696/99999999999/", 0, false},
		{"3", 0, false},
		{"", 0, false},
		{"/?3", 0, false},
	} {
		n, ok := IndexerIDFromSyncedURL(tc.in)
		if n != tc.want || ok != tc.ok {
			t.Errorf("%q: got %d %v, want %d %v", tc.in, n, ok, tc.want, tc.ok)
		}
	}
}

func TestHistory(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	p, err := c.History(ctx, HistoryQuery{})
	if err != nil {
		t.Fatal(err)
	}
	noLeak(t, "history", p)
	if p.TotalRecords != 12 || len(p.Records) != 12 || p.Page != 1 || p.PageSize != DefaultPageSize || p.Records[0].ID != 12 {
		t.Fatalf("page %+v", p)
	}
	first := p.Records[0]
	if first.IndexerID != 1 || first.EventType != "query" || !first.Successful || first.Data.Query != "Show Alpha S01E01" || first.Data.Source != "Sonarr" ||
		first.Data.QueryType != "tvsearch" || first.Data.QueryResults != "12" || first.Data.ElapsedTime != "412" || first.Data.Categories != "5030,5040" ||
		first.Date != "2026-12-17T12:00:00Z" {
		t.Fatalf("first row %+v", first)
	}
	q := f.QueriesSeen()
	if q[len(q)-1] != "GET /api/v1/history?page=1&pageSize=50&sortDirection=descending&sortKey=date" {
		t.Fatalf("query %q", q[len(q)-1])
	}
	// Each event name goes out as its number.
	for name, num := range map[string]string{"grabbed": "1", "query": "2", "rss": "3", "auth": "4"} {
		pg, err := c.History(ctx, HistoryQuery{EventType: name, Size: 50})
		if err != nil || len(pg.Records) == 0 {
			t.Fatalf("%s: %+v %v", name, pg, err)
		}
		for _, r := range pg.Records {
			if r.EventType != name {
				t.Fatalf("%s filter returned %q", name, r.EventType)
			}
		}
		if q = f.QueriesSeen(); !strings.Contains(q[len(q)-1], "eventType="+num+"&") {
			t.Fatalf("%s sent as %q", name, q[len(q)-1])
		}
	}
	// Indexer, failures and paging.
	pg, err := c.History(ctx, HistoryQuery{IndexerID: 3, FailedOnly: true, Size: 2, Page: 2})
	if err != nil || pg.TotalRecords != 3 || len(pg.Records) != 1 || pg.Page != 2 {
		t.Fatalf("failed rows of indexer 3: %+v %v", pg, err)
	}
	for _, r := range pg.Records {
		if r.IndexerID != 3 || r.Successful {
			t.Fatalf("row %+v", r)
		}
	}
	if q = f.QueriesSeen(); !strings.Contains(q[len(q)-1], "indexerIds=3") || !strings.Contains(q[len(q)-1], "successful=false") {
		t.Fatalf("query %q", q[len(q)-1])
	}
	// A grab row has its title; an auth row is typed.
	g, _ := c.History(ctx, HistoryQuery{EventType: "grabbed"})
	if g.Records[0].Data.GrabTitle == "" {
		t.Fatalf("grab row %+v", g.Records[0])
	}
	// Bad input fails before any request.
	before := len(f.Seen())
	if _, err := c.History(ctx, HistoryQuery{EventType: "releaseGrabbed"}); err == nil {
		t.Fatal("a Prowlarr enum name was accepted")
	}
	if _, err := c.History(ctx, HistoryQuery{EventType: "bogus"}); err == nil || len(f.Seen()) != before {
		t.Fatal("unknown event type was sent")
	}
	// Size is clamped.
	if _, err := c.History(ctx, HistoryQuery{Size: 100000, Page: -3}); err != nil {
		t.Fatal(err)
	}
	if q = f.QueriesSeen(); !strings.Contains(q[len(q)-1], "pageSize=500") || !strings.Contains(q[len(q)-1], "page=1&") {
		t.Fatalf("clamp: %q", q[len(q)-1])
	}
	if got := HistoryEventNames(); !slices.Equal(got, []string{"grabbed", "query", "rss", "auth"}) {
		t.Fatalf("names %v", got)
	}
}

func TestCommands(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	if cs, err := c.Commands(ctx); err != nil || len(cs) != 0 {
		t.Fatalf("commands %+v %v", cs, err)
	}
	posted, err := c.PostCommand(ctx, map[string]any{"name": "CheckHealth"})
	if err != nil || posted.Name != "CheckHealth" || posted.Status != "queued" || posted.ID == 0 {
		t.Fatalf("posted %+v %v", posted, err)
	}
	got, err := c.CommandByID(ctx, posted.ID)
	if err != nil || got.Status != "started" {
		t.Fatalf("started %+v %v", got, err)
	}
	got, err = c.CommandByID(ctx, posted.ID)
	if err != nil || got.Status != "completed" || got.Duration == "" || got.Ended == "" || got.Trigger != "manual" {
		t.Fatalf("completed %+v %v", got, err)
	}
	if cs, err := c.Commands(ctx); err != nil || len(cs) != 1 || cs[0].ID != posted.ID {
		t.Fatalf("commands %+v %v", cs, err)
	}
}

func marshalString(v any) (string, error) {
	b, err := jsonMarshal(v)
	return string(b), err
}
