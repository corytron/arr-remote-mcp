package sonarr

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// The paged reads ask for exactly one page, with the contract's limits.
func TestRelease2ReadsRequestOnePage(t *testing.T) {
	var got []url.Values
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, paths = append(got, r.URL.Query()), append(paths, r.URL.Path)
		io.WriteString(w, `{"page":1,"pageSize":1,"totalRecords":12345,"records":[]}`)
	}))
	defer srv.Close()
	c, err := New(Config{URL: srv.URL, APIKey: "k", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	w, err := c.Wanted(ctx, true, 3, 25)
	if err != nil || w.TotalRecords != 12345 {
		t.Fatalf("wanted: %v %+v", err, w)
	}
	if _, err := c.History(ctx, HistoryQuery{SeriesID: 4, EventTypes: []string{"downloadFailed"}, Size: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Blocklist(ctx, 0, 2, 50); err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		path string
		q    map[string]string
	}{
		{"/api/v3/wanted/cutoff", map[string]string{"page": "3", "pageSize": "25", "includeSeries": "true", "includeEpisodeFile": "true", "monitored": "true"}},
		{"/api/v3/history", map[string]string{"page": "1", "pageSize": "10", "seriesIds": "4", "eventType": "4", "includeSeries": "true", "includeEpisode": "true"}},
		{"/api/v3/blocklist", map[string]string{"page": "2", "pageSize": "50"}},
	} {
		if paths[i] != want.path {
			t.Errorf("path %d: %s", i, paths[i])
		}
		for k, v := range want.q {
			if got[i].Get(k) != v {
				t.Errorf("%s: %s = %q, want %q", want.path, k, got[i].Get(k), v)
			}
		}
	}
}
