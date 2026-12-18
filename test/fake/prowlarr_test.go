package fake

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func pwDo(t *testing.T, s *Prowlarr, method, path, body, key string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, s.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("X-Api-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func TestProwlarrAuthDownAndRecord(t *testing.T) {
	s := NewProwlarr()
	defer s.Close()
	if code, _ := pwDo(t, s, "GET", "/api/v1/health", "", ""); code != 401 {
		t.Fatalf("no key: %d", code)
	}
	if code, _ := pwDo(t, s, "GET", "/api/v1/health", "", "wrong"); code != 401 {
		t.Fatalf("wrong key: %d", code)
	}
	if len(s.Seen()) != 0 {
		t.Fatalf("an unauthorized request was recorded: %v", s.Seen())
	}
	if code, _ := pwDo(t, s, "GET", "/api/v1/health", "", ProwlarrKey); code != 200 {
		t.Fatalf("with key: %d", code)
	}
	s.SetDown(true)
	if code, _ := pwDo(t, s, "GET", "/api/v1/health", "", ProwlarrKey); code != 503 {
		t.Fatalf("down: %d", code)
	}
	s.SetDown(false)
	if code, _ := pwDo(t, s, "PUT", "/api/v1/indexer/bulk", `{"ids":[1],"enable":false}`, ProwlarrKey); code != 202 {
		t.Fatalf("bulk: %d", code)
	}
	w := s.Writes()
	if len(w) != 1 || w[0].Method != "PUT" || string(w[0].Body) != `{"ids":[1],"enable":false}` {
		t.Fatalf("writes %+v", w)
	}
	// Routes the fake does not serve: a full-replace PUT, a grab, a delete.
	for _, r := range [][2]string{{"PUT", "/api/v1/indexer/1"}, {"POST", "/api/v1/search"}, {"DELETE", "/api/v1/indexer/1"}, {"GET", "/api/v1/config/host"}, {"POST", "/api/v1/indexer"}} {
		if code, _ := pwDo(t, s, r[0], r[1], "{}", ProwlarrKey); code != 404 && code != 405 {
			t.Errorf("%s %s answered %d", r[0], r[1], code)
		}
	}
}

func TestProwlarrRawAnswersCarryTheMarker(t *testing.T) {
	s := NewProwlarr()
	defer s.Close()
	for _, p := range []string{"/api/v1/indexer", "/api/v1/applications", "/api/v1/history", "/api/v1/search?query=x", "/api/v1/indexerstats"} {
		code, b := pwDo(t, s, "GET", p, "", ProwlarrKey)
		if code != 200 || !strings.Contains(string(b), ProwlarrLeakMarker) {
			t.Errorf("%s: %d, no marker", p, code)
		}
		if !json.Valid(b) {
			t.Errorf("%s: not JSON", p)
		}
	}
	if _, b := pwDo(t, s, "GET", "/api/v1/search?query=x", "", ProwlarrKey); !strings.Contains(string(b), "apikey="+ProwlarrLeakMarker) {
		t.Error("search links have no apikey query")
	}
}

func TestProwlarrBulkAndHistoryRules(t *testing.T) {
	s := NewProwlarr()
	defer s.Close()
	// The bulk editor takes only ids and enable; anything more is a 400.
	if code, _ := pwDo(t, s, "PUT", "/api/v1/indexer/bulk", `{"ids":[1],"enable":false,"priority":5}`, ProwlarrKey); code != 400 {
		t.Fatalf("extra property: %d", code)
	}
	if on, _ := s.IndexerEnabled(1); !on {
		t.Fatal("a refused bulk change was applied")
	}
	// History takes the number; a name is a 400.
	if code, _ := pwDo(t, s, "GET", "/api/v1/history?eventType=indexerQuery", "", ProwlarrKey); code != 400 {
		t.Fatalf("event name: %d", code)
	}
	code, b := pwDo(t, s, "GET", "/api/v1/history?eventType=1&pageSize=50", "", ProwlarrKey)
	var page struct {
		TotalRecords int
		Records      []struct{ EventType string }
	}
	if code != 200 || json.Unmarshal(b, &page) != nil || page.TotalRecords != 2 || page.Records[0].EventType != "releaseGrabbed" {
		t.Fatalf("grabbed rows: %d %s", code, b)
	}
}
