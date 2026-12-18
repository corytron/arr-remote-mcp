package prowlarr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

// Only the allowlisted commands are posted, with the exact body.
func TestPostCommand(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	for _, name := range []string{"ApplicationIndexerSync", "CheckHealth", "IndexerDefinitionUpdate"} {
		cmd, err := c.PostCommand(ctx, map[string]any{"name": name})
		if err != nil || cmd.Name != name || cmd.ID == 0 {
			t.Fatalf("%s: %+v %v", name, cmd, err)
		}
	}
	w := f.Writes()
	if len(w) != 3 {
		t.Fatalf("%d writes", len(w))
	}
	for i, name := range []string{"ApplicationIndexerSync", "CheckHealth", "IndexerDefinitionUpdate"} {
		if w[i].Method != http.MethodPost || w[i].Path != "/api/v1/command" || w[i].Query != "" || string(w[i].Body) != `{"name":"`+name+`"}` {
			t.Fatalf("write %d: %+v %s", i, w[i], w[i].Body)
		}
	}
	// A repeat while the first still runs returns the same command.
	again, err := c.PostCommand(ctx, map[string]any{"name": "CheckHealth"})
	if err != nil || again.ID != 2 {
		t.Fatalf("again %+v %v", again, err)
	}
}

func TestPostCommandRefusals(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	for _, body := range []map[string]any{
		{"name": "RestartApplication"}, {"name": "Backup"}, {"name": "ClearExpiredCache"}, {"name": "checkhealth"}, {"name": ""}, {}, nil,
		{"name": 5},
	} {
		if _, err := c.PostCommand(ctx, body); err != ErrCommandNotAllowed {
			t.Errorf("%v: %v", body, err)
		}
	}
	if _, err := c.PostCommand(ctx, map[string]any{"name": "CheckHealth", "forceSync": true}); err == nil || err == ErrCommandNotAllowed {
		t.Errorf("extra parameter: %v", err)
	}
	if len(f.Seen()) != 0 {
		t.Fatalf("requests were sent: %v", f.Seen())
	}
	want := []string{"ApplicationIndexerSync", "CheckHealth", "IndexerDefinitionUpdate"}
	for name := range AllowedCommands {
		if !slices.Contains(want, name) {
			t.Errorf("%s is allowed", name)
		}
	}
	if len(AllowedCommands) != len(want) {
		t.Errorf("allowlist %v", AllowedCommands)
	}
}

func TestSetIndexersEnabled(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	if err := c.SetIndexersEnabled(ctx, []int{5, 2, 5}, true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetIndexersEnabled(ctx, []int{2}, false); err != nil {
		t.Fatal(err)
	}
	w := f.Writes()
	if len(w) != 2 {
		t.Fatalf("%d writes", len(w))
	}
	// Exactly ids and enable: no other property, and enable false is sent.
	if w[0].Method != http.MethodPut || w[0].Path != "/api/v1/indexer/bulk" || w[0].Query != "" || string(w[0].Body) != `{"ids":[5,2],"enable":true}` {
		t.Fatalf("write 0: %+v %s", w[0], w[0].Body)
	}
	if w[1].Method != http.MethodPut || w[1].Path != "/api/v1/indexer/bulk" || w[1].Query != "" || string(w[1].Body) != `{"ids":[2],"enable":false}` {
		t.Fatalf("write 1: %+v %s", w[1], w[1].Body)
	}
	if on, ok := f.IndexerEnabled(5); !ok || !on {
		t.Fatal("indexer 5 is not enabled")
	}
	if on, ok := f.IndexerEnabled(2); !ok || on {
		t.Fatal("indexer 2 is not disabled")
	}
	if on, _ := f.IndexerEnabled(1); !on {
		t.Fatal("indexer 1 changed")
	}
}

func TestSetIndexersEnabledRefusals(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	big := make([]int, MaxIndexerIDs+1)
	for i := range big {
		big[i] = i + 1
	}
	for _, ids := range [][]int{nil, {}, {0}, {1, -2}, big} {
		if err := c.SetIndexersEnabled(ctx, ids, true); err == nil {
			t.Errorf("%v accepted", ids)
		}
	}
	if len(f.Seen()) != 0 {
		t.Fatalf("requests were sent: %v", f.Seen())
	}
	// An unknown id is the app's 404, and nothing changed.
	if err := c.SetIndexersEnabled(ctx, []int{1, 99}, false); KindOf(err) != KindNotFound {
		t.Fatalf("unknown id: %v", err)
	}
	if on, _ := f.IndexerEnabled(1); !on {
		t.Fatal("indexer 1 changed")
	}
}

// A write is never sent twice.
func TestWritesAreNotRetried(t *testing.T) {
	var puts, posts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			puts++
		case http.MethodPost:
			posts++
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, "k")
	if err := c.SetIndexersEnabled(ctx, []int{1}, true); err == nil || puts != 1 {
		t.Fatalf("put: %v after %d", err, puts)
	}
	if _, err := c.PostCommand(ctx, map[string]any{"name": "CheckHealth"}); err == nil || posts != 1 {
		t.Fatalf("post: %v after %d", err, posts)
	}
}

func TestSearch(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	res, err := c.Search(ctx, SearchQuery{Query: "Show Alpha S01E01", Kind: "tvsearch", IndexerIDs: []int{1, 2, 3, 4, 6}, Categories: []int{5000, 5040}, Limit: 5})
	if err != nil || len(res) != 5 {
		t.Fatalf("%d results, %v", len(res), err)
	}
	noLeak(t, "search results", res)
	r := res[0]
	if r.Title != "Show Alpha S01E01 1080p WEB-DL" || r.Size != 1_500_000_000 || r.Age != 0 || r.AgeHours != 6 || r.PublishDate != "2026-12-17T06:00:00Z" ||
		r.Seeders == nil || *r.Seeders != 52 || r.Leechers == nil || *r.Leechers != 4 || r.IndexerID != 1 || r.Indexer != "Indexer One" ||
		r.Protocol != "torrent" || !slices.Equal(r.Categories, []string{"TV"}) {
		t.Fatalf("first result %+v", r)
	}
	if res[2].Seeders != nil || res[2].Leechers != nil || res[2].Protocol != "usenet" || res[2].Age != 5 {
		t.Fatalf("usenet result %+v", res[2])
	}
	if !slices.Equal(res[4].Categories, []string{"TV", "Other"}) {
		t.Fatalf("categories %v", res[4].Categories)
	}
	// Marshalled output has no link, guid or hash key.
	b, _ := json.Marshal(res)
	for _, k := range []string{"guid", "downloadUrl", "magnetUrl", "infoUrl", "commentUrl", "infoHash", "fileName", "http"} {
		if strings.Contains(string(b), k) {
			t.Fatalf("output has %q: %s", k, b)
		}
	}
	q := f.QueriesSeen()
	want := "GET /api/v1/search?categories=5000&categories=5040&indexerIds=1&indexerIds=2&indexerIds=3&indexerIds=4&indexerIds=6&limit=5&query=Show+Alpha+S01E01&type=tvsearch"
	if q[len(q)-1] != want {
		t.Fatalf("query %q\nwant  %q", q[len(q)-1], want)
	}
	if len(f.Writes()) != 0 {
		t.Fatalf("a search wrote: %v", f.Writes())
	}
}

func TestSearchDefaultsAndFilters(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	if _, err := c.Search(ctx, SearchQuery{Query: "movie beta"}); err != nil {
		t.Fatal(err)
	}
	if q := f.QueriesSeen(); q[len(q)-1] != "GET /api/v1/search?query=movie+beta&type=search" {
		t.Fatalf("defaults: %q", q[len(q)-1])
	}
	res, err := c.Search(ctx, SearchQuery{Query: "movie beta", Kind: "movie", IndexerIDs: []int{4}})
	if err != nil || len(res) != 1 || res[0].Indexer != "Indexer Four" || !slices.Equal(res[0].Categories, []string{"Movies"}) {
		t.Fatalf("one indexer: %+v %v", res, err)
	}
	f.Set(func(s *fake.Prowlarr) { s.SearchAllFail = true })
	res, err = c.Search(ctx, SearchQuery{Query: "x"})
	if err != nil || res == nil || len(res) != 0 {
		t.Fatalf("all failed: %#v %v", res, err)
	}
}

func TestSearchRefusals(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	for _, sq := range []SearchQuery{
		{}, {Query: "  "}, {Query: "x", Kind: "music"}, {Query: "x", Kind: "Search"}, {Query: "x", IndexerIDs: []int{0}},
		{Query: "x", Categories: []int{-1}}, {Query: "x", IndexerIDs: make([]int, MaxIndexerIDs+1)},
	} {
		if _, err := c.Search(ctx, sq); err == nil {
			t.Errorf("%+v accepted", sq)
		}
	}
	if len(f.Seen()) != 0 {
		t.Fatalf("requests were sent: %v", f.Seen())
	}
}

// Every client method, run once against the fake, touches only the routes
// the design allows: no write but the command post and the bulk editor, no
// grab, no settings, backup or restart route.
func TestOnlyAllowedRoutes(t *testing.T) {
	f := fake.NewProwlarr()
	defer f.Close()
	c := newClient(t, f.URL, fake.ProwlarrKey)
	c.CheckLink(ctx)
	c.Health(ctx)
	c.Indexers(ctx)
	c.IndexerByID(ctx, 1)
	c.IndexerCounts(ctx)
	c.IndexerStats(ctx, 30)
	c.IndexerApps(ctx)
	c.Overview(ctx)
	c.History(ctx, HistoryQuery{EventType: "rss", FailedOnly: true, IndexerID: 1})
	c.Commands(ctx)
	cmd, _ := c.PostCommand(ctx, map[string]any{"name": "ApplicationIndexerSync"})
	c.CommandByID(ctx, cmd.ID)
	c.Search(ctx, SearchQuery{Query: "x"})
	c.SetIndexersEnabled(ctx, []int{5}, true)
	allowed := []string{
		"GET /api/v1/system/status", "GET /api/v1/health", "GET /api/v1/indexer", "GET /api/v1/indexer/1", "GET /api/v1/indexerstatus",
		"GET /api/v1/indexerstats", "GET /api/v1/applications", "GET /api/v1/history", "GET /api/v1/command", "POST /api/v1/command",
		"GET /api/v1/command/1", "GET /api/v1/search", "PUT /api/v1/indexer/bulk",
	}
	for _, line := range f.Seen() {
		if !slices.Contains(allowed, line) {
			t.Errorf("unexpected request %s", line)
		}
	}
	if len(f.Writes()) != 2 {
		t.Errorf("%d writes", len(f.Writes()))
	}
}
