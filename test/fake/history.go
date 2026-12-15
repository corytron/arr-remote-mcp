package fake

import (
	"net/http"
	"slices"
	"sort"
)

// GET /history and GET /blocklist serve both fixture sets (the release 2
// reads' and the queue writes') as one paged list, as real Sonarr does: it
// ignores sortKey (any key outside its allowlist, id included) and sorts by
// date, newest first unless sortDirection is ascending; ties keep id order.

func (s *Server) registerHistory(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v3/history", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.writePaged(w, r, append(s.histEventRecords(r), s.historyRowRecords(r)...))
	})
	mux.HandleFunc("GET /api/v3/blocklist", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.writePaged(w, r, append(s.blockItemRecords(r), s.blockRowRecords(r)...))
	})
}

func (s *Server) writePaged(w http.ResponseWriter, r *http.Request, recs []map[string]any) {
	q := r.URL.Query()
	asc := q.Get("sortDirection") == "ascending"
	recs = slices.Clone(recs)
	sort.SliceStable(recs, func(i, j int) bool {
		di, dj := recs[i]["date"].(string), recs[j]["date"].(string)
		if di != dj {
			return (di < dj) == asc
		}
		return recs[i]["id"].(int) < recs[j]["id"].(int)
	})
	size, n := max(atoiOr(q.Get("pageSize"), 10), 1), max(atoiOr(q.Get("page"), 1), 1)
	lo := min((n-1)*size, len(recs))
	dir := "descending"
	if asc {
		dir = "ascending"
	}
	s.writeJSON(w, map[string]any{"page": n, "pageSize": size, "sortKey": "date", "sortDirection": dir,
		"totalRecords": len(recs), "records": recs[lo:min(lo+size, len(recs))]})
}
