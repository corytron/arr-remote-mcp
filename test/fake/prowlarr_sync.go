package fake

import (
	"net/http"
	"strconv"
)

// syncedIndexers are the rows Prowlarr's application sync would have made:
// the address is Prowlarr's, with the indexer's number in the path, and the
// row carries Prowlarr's key in its settings. The default indexers are not
// from Prowlarr.
func syncedIndexers(ids []int, marker string) []map[string]any {
	out := []map[string]any{}
	for _, id := range ids {
		out = append(out, map[string]any{"id": 100 + id, "name": "Synced " + strconv.Itoa(id), "implementation": "Newznab",
			"implementationName": "Newznab", "protocol": "usenet", "enableRss": true, "enableAutomaticSearch": true,
			"enableInteractiveSearch": true, "priority": 25, "tags": []int{},
			"fields": []map[string]any{{"name": "baseUrl", "value": "http://prowlarr.example.net:9696/" + strconv.Itoa(id) + "/"},
				{"name": "apiKey", "value": marker}}})
	}
	return out
}

func (s *Server) listIndexers(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeJSON(w, append(append([]map[string]any{}, indexers...), syncedIndexers(s.ProwlarrSynced, "SYNCED-KEY-MARKER")...))
}

func (s *Radarr) listIndexers(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeJSON(w, append(append([]map[string]any{}, rdIndexers...), syncedIndexers(s.ProwlarrSynced, "SYNCED-KEY-MARKER")...))
}
