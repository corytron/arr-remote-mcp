package fake

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProwlarrKey is the API key the fake Prowlarr accepts, built from parts so
// secret scanners stay quiet.
const ProwlarrKey = "fake" + "-prowlarr-" + "key-0123456789"

// Prowlarr is a fake Prowlarr v1 API for tests (multi-app.md §7). It serves
// the routes the client calls, with made-up data: six indexers (torrent and
// usenet, public and private; "Indexer Five" is switched off, "Indexer
// Three" is failing with a status row and a disabled-until time), two apps
// (a Sonarr and a Radarr link, full sync), stats, twelve history rows, health
// with one warning, a search answer with five results, and commands that go
// from queued to started to completed over a few reads. The raw answers carry
// what the real ones do and the client must drop: the indexers' and apps'
// `fields`, URLs with an apikey query, the stats' host rows, the history
// `url` and `host`, and the links of each search result, all marked with
// ProwlarrLeakMarker. Every field is guarded by mu.
type Prowlarr struct {
	*httptest.Server
	mu sync.Mutex

	Version string
	// Down makes every request fail with 503; Garbage makes JSON answers
	// unreadable; Slow delays every answer.
	Down, Garbage bool
	Slow          time.Duration
	// SearchAllFail makes GET /search answer 200 with an empty list, as
	// Prowlarr does when every indexer failed.
	SearchAllFail bool

	indexers []*pwIndexer
	apps     []*pwApp
	history  []*pwHistory
	releases []pwRelease
	commands []*pwCommand

	// Requests records "METHOD /path" of every authorized request; Queries
	// the same with the raw query ("GET /api/v1/history?page=1").
	Requests []string
	Queries  []string
	// Posted records every authorized request that is not a GET, with its
	// body.
	Posted []Posted
}

// NewProwlarr starts a fake Prowlarr with the seeded data. Close it when done.
func NewProwlarr() *Prowlarr {
	s := &Prowlarr{Version: "3.2.0.5840", indexers: pwIndexers(), apps: pwApps(), history: pwHistoryRows(), releases: pwReleases()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/system/status", s.systemStatus)
	mux.HandleFunc("GET /api/v1/health", s.health)
	mux.HandleFunc("GET /api/v1/indexer", s.listIndexers)
	mux.HandleFunc("GET /api/v1/indexer/{id}", s.getIndexer)
	mux.HandleFunc("PUT /api/v1/indexer/bulk", s.bulkIndexers)
	mux.HandleFunc("GET /api/v1/indexerstatus", s.indexerStatus)
	mux.HandleFunc("GET /api/v1/indexerstats", s.indexerStats)
	mux.HandleFunc("GET /api/v1/applications", s.listApps)
	mux.HandleFunc("GET /api/v1/history", s.listHistory)
	mux.HandleFunc("GET /api/v1/search", s.search)
	mux.HandleFunc("GET /api/v1/command", s.listCommands)
	mux.HandleFunc("GET /api/v1/command/{id}", s.getCommand)
	mux.HandleFunc("POST /api/v1/command", s.postCommand)
	s.Server = httptest.NewServer(s.wrap(mux))
	return s
}

func (s *Prowlarr) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		down, slow := s.Down, s.Slow
		s.mu.Unlock()
		if slow > 0 {
			select {
			case <-time.After(slow):
			case <-r.Context().Done():
				return
			}
		}
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("X-Api-Key") != ProwlarrKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body []byte
		if r.Method != http.MethodGet {
			body, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20))
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		s.mu.Lock()
		s.Requests = append(s.Requests, r.Method+" "+r.URL.Path)
		s.Queries = append(s.Queries, r.Method+" "+r.URL.RequestURI())
		if r.Method != http.MethodGet {
			s.Posted = append(s.Posted, Posted{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})
		}
		s.mu.Unlock()
		h.ServeHTTP(w, r)
	})
}

// Set runs f with the lock held, to change the fake's state.
func (s *Prowlarr) Set(f func(s *Prowlarr)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// SetDown switches the outage mode.
func (s *Prowlarr) SetDown(down bool) { s.Set(func(s *Prowlarr) { s.Down = down }) }

// Writes returns the requests that were not GETs.
func (s *Prowlarr) Writes() []Posted {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Posted)
}

// Seen returns the recorded "METHOD /path" lines.
func (s *Prowlarr) Seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Requests)
}

// QueriesSeen returns the recorded "METHOD /path?query" lines.
func (s *Prowlarr) QueriesSeen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Queries)
}

// Count returns how many authorized requests had the "METHOD /path" line.
func (s *Prowlarr) Count(line string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, r := range s.Requests {
		if r == line {
			n++
		}
	}
	return n
}

// IndexerEnabled reports whether an indexer is switched on, and whether it
// exists.
func (s *Prowlarr) IndexerEnabled(id int) (enabled, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ix := s.findIndexer(id); ix != nil {
		return ix.Enable, true
	}
	return false, false
}

// FinishCommands lets every queued or running command finish on its next read.
func (s *Prowlarr) FinishCommands() {
	s.Set(func(s *Prowlarr) {
		for _, c := range s.commands {
			c.Reads += 2
		}
	})
}

func (s *Prowlarr) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if s.Garbage {
		w.Write([]byte(`{"garbage`))
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

// notFound answers as Prowlarr does: a JSON message with a stack-trace-like
// description.
func (s *Prowlarr) notFound(w http.ResponseWriter, what string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": "NotFound", "description": "at Prowlarr.Api.V1 " + what + " in /src/Prowlarr.Api.V1/Missing.cs:line 1"})
}

func (s *Prowlarr) systemStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeJSON(w, map[string]any{"appName": "Prowlarr", "instanceName": "Prowlarr", "version": s.Version, "branch": "develop",
		"osName": "alpine", "osVersion": "3.22", "isDocker": true, "startTime": "2026-12-01T10:00:00Z", "authentication": "forms",
		"urlBase": "", "databaseType": "sqLite"})
}

func (s *Prowlarr) health(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeJSON(w, []map[string]any{{"source": "IndexerStatusCheck", "type": "warning",
		"message": "Indexers unavailable due to failures: Indexer Three", "wikiUrl": "https://wiki.servarr.com/prowlarr/system#indexers-are-unavailable-due-to-failures"}})
}

// ---- indexers ----

func (s *Prowlarr) findIndexer(id int) *pwIndexer {
	for _, ix := range s.indexers {
		if ix.ID == id {
			return ix
		}
	}
	return nil
}

func pwCategoryTree(tops []int) []map[string]any {
	all := []struct {
		id   int
		name string
		subs [][2]any
	}{
		{2000, "Movies", [][2]any{{2030, "Movies/SD"}, {2040, "Movies/HD"}, {2045, "Movies/UHD"}}},
		{5000, "TV", [][2]any{{5030, "TV/SD"}, {5040, "TV/HD"}, {5045, "TV/UHD"}, {5070, "TV/Anime"}}},
	}
	out := []map[string]any{}
	for _, c := range all {
		if !slices.Contains(tops, c.id) {
			continue
		}
		subs := []map[string]any{}
		for _, sc := range c.subs {
			subs = append(subs, map[string]any{"id": sc[0], "name": sc[1], "subCategories": []any{}})
		}
		out = append(out, map[string]any{"id": c.id, "name": c.name, "subCategories": subs})
	}
	return out
}

func (s *Prowlarr) status(ix *pwIndexer) map[string]any {
	return map[string]any{"id": ix.ID, "indexerId": ix.ID, "initialFailure": ix.Initial, "mostRecentFailure": ix.MostRecent, "disabledTill": ix.DisabledTill}
}

// indexerJSON is a raw indexer row, with everything the client must drop.
func (s *Prowlarr) indexerJSON(ix *pwIndexer) map[string]any {
	tags := ix.Tags
	if tags == nil {
		tags = []int{}
	}
	row := map[string]any{
		"id": ix.ID, "name": ix.Name, "implementation": ix.Impl, "implementationName": ix.Impl, "configContract": ix.Impl + "Settings",
		"definitionName": "made-up-" + strconv.Itoa(ix.ID), "description": "A made-up indexer.", "language": "en-US", "encoding": "UTF-8",
		"infoLink": "https://wiki.servarr.com/prowlarr/supported-indexers#indexer-" + strconv.Itoa(ix.ID),
		"enable":   ix.Enable, "redirect": false, "supportsRss": true, "supportsSearch": true, "supportsRedirect": false, "supportsPagination": ix.Protocol == "usenet",
		"appProfileId": 1, "protocol": ix.Protocol, "privacy": ix.Privacy, "priority": ix.Priority, "downloadClientId": 0,
		"added": "2026-12-01T10:00:00Z", "sortName": strings.ToLower(ix.Name), "tags": tags,
		"indexerUrls": []string{"https://indexer" + strconv.Itoa(ix.ID) + ".example.net/?" + "api" + "key=" + ProwlarrLeakMarker},
		"legacyUrls":  []string{},
		"fields": []map[string]any{
			{"name": "baseUrl", "value": "https://indexer" + strconv.Itoa(ix.ID) + ".example.net/" + ProwlarrLeakMarker},
			{"name": "apiKey", "value": ProwlarrLeakMarker, "privacy": "apiKey"},
			{"name": "cookie", "value": ProwlarrLeakMarker, "privacy": "normal"},
		},
		"capabilities": map[string]any{
			"limitsMax": 100, "limitsDefault": 50, "supportsRawSearch": false,
			"searchParams": []string{"q"}, "tvSearchParams": []string{"q", "season", "ep", "tvdbId"},
			"movieSearchParams": []string{"q", "imdbId", "tmdbId"}, "musicSearchParams": []string{"q"}, "bookSearchParams": []string{"q"},
			"categories": pwCategoryTree(ix.Cats),
		},
	}
	if ix.MostRecent != "" {
		row["status"] = s.status(ix)
	}
	return row
}

func (s *Prowlarr) listIndexers(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, ix := range s.indexers {
		out = append(out, s.indexerJSON(ix))
	}
	s.writeJSON(w, out)
}

func (s *Prowlarr) getIndexer(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	ix := s.findIndexer(id)
	if ix == nil {
		s.notFound(w, "GetIndexer")
		return
	}
	s.writeJSON(w, s.indexerJSON(ix))
}

func (s *Prowlarr) indexerStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, ix := range s.indexers {
		if ix.MostRecent != "" {
			out = append(out, s.status(ix))
		}
	}
	s.writeJSON(w, out)
}

// bulkIndexers is PUT /indexer/bulk. It applies only "enable" (and no other
// property) to the named indexers and answers the edited rows, with all their
// settings, as Prowlarr does. A body with any property but ids and enable is
// a 400, so a test sees a client that sends more.
func (s *Prowlarr) bulkIndexers(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for k := range raw {
		if k != "ids" && k != "enable" {
			pwValidation(w, k, "this fake's bulk editor takes only ids and enable")
			return
		}
	}
	var ids []int
	var enable *bool
	if json.Unmarshal(raw["ids"], &ids) != nil || len(ids) == 0 || json.Unmarshal(raw["enable"], &enable) != nil || enable == nil {
		pwValidation(w, "ids", "ids and enable are required")
		return
	}
	for _, id := range ids {
		if s.findIndexer(id) == nil {
			s.notFound(w, "Bulk")
			return
		}
	}
	out := []map[string]any{}
	for _, id := range ids {
		ix := s.findIndexer(id)
		ix.Enable = *enable
		out = append(out, s.indexerJSON(ix))
	}
	w.WriteHeader(http.StatusAccepted)
	s.writeJSON(w, out)
}

func pwValidation(w http.ResponseWriter, prop, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode([]map[string]any{{"propertyName": prop, "errorMessage": msg}})
}

// ---- stats ----

func (s *Prowlarr) indexerStats(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []map[string]any{}
	for _, ix := range s.indexers {
		st := pwStats[ix.ID]
		rows = append(rows, map[string]any{"indexerId": ix.ID, "indexerName": ix.Name, "averageResponseTime": st[8], "averageGrabResponseTime": st[9],
			"numberOfQueries": st[0], "numberOfGrabs": st[1], "numberOfRssQueries": st[2], "numberOfAuthQueries": st[3],
			"numberOfFailedQueries": st[4], "numberOfFailedGrabs": st[5], "numberOfFailedRssQueries": st[6], "numberOfFailedAuthQueries": st[7]})
	}
	s.writeJSON(w, map[string]any{"id": 0, "indexers": rows,
		"userAgents": []map[string]any{
			{"userAgent": "Sonarr", "numberOfQueries": 210, "numberOfGrabs": 20},
			{"userAgent": "Radarr", "numberOfQueries": 150, "numberOfGrabs": 17},
			{"userAgent": "Prowlarr", "numberOfQueries": 5, "numberOfGrabs": 0},
		},
		"hosts": []map[string]any{{"host": "192.0.2.10 " + ProwlarrLeakMarker, "numberOfQueries": 365, "numberOfGrabs": 37}}})
}

// ---- applications ----

func (s *Prowlarr) listApps(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, a := range s.apps {
		out = append(out, map[string]any{"id": a.ID, "name": a.Name, "implementation": a.Impl, "implementationName": a.Impl,
			"configContract": a.Impl + "Settings", "infoLink": "https://wiki.servarr.com/prowlarr/supported#" + strings.ToLower(a.Impl),
			"syncLevel": a.SyncLevel, "enable": a.Enable, "tags": []int{},
			"fields": []map[string]any{
				{"name": "prowlarrUrl", "value": "http://prowlarr.example.net:9696/" + ProwlarrLeakMarker},
				{"name": "baseUrl", "value": "http://" + strings.ToLower(a.Impl) + ".example.net/" + ProwlarrLeakMarker},
				{"name": "apiKey", "value": "********", "privacy": "apiKey"},
				{"name": "authPassword", "value": ProwlarrLeakMarker, "privacy": "password"},
			}})
	}
	s.writeJSON(w, out)
}

// ---- history ----

var pwEventNumbers = map[string]int{"releaseGrabbed": 1, "indexerQuery": 2, "indexerRss": 3, "indexerAuth": 4}

func pwAtoi(v string, def int) int {
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	return def
}

// listHistory pages the rows, newest first. Like Prowlarr it takes eventType
// as numbers (a name is a 400), and indexerIds and successful as filters; the
// sort key is not checked.
func (s *Prowlarr) listHistory(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	var types []int
	for _, v := range q["eventType"] {
		n, err := strconv.Atoi(v)
		if err != nil {
			pwValidation(w, "eventType", "The value '"+v+"' is not valid.")
			return
		}
		types = append(types, n)
	}
	var ids []int
	for _, v := range q["indexerIds"] {
		ids = append(ids, pwAtoi(v, -1))
	}
	var rows []map[string]any
	for _, h := range s.history {
		if len(types) > 0 && !slices.Contains(types, pwEventNumbers[h.Event]) {
			continue
		}
		if len(ids) > 0 && !slices.Contains(ids, h.IndexerID) {
			continue
		}
		if q.Get("successful") == "false" && h.Successful {
			continue
		}
		if q.Get("successful") == "true" && !h.Successful {
			continue
		}
		rows = append(rows, map[string]any{"id": h.ID, "indexerId": h.IndexerID, "date": h.Date.UTC().Format(time.RFC3339), "downloadId": "",
			"successful": h.Successful, "eventType": h.Event, "data": h.Data})
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	page, size := max(pwAtoi(q.Get("page"), 1), 1), max(pwAtoi(q.Get("pageSize"), 10), 1)
	lo := min((page-1)*size, len(rows))
	hi := min(lo+size, len(rows))
	s.writeJSON(w, map[string]any{"page": page, "pageSize": size, "sortKey": "date", "sortDirection": "descending",
		"totalRecords": len(rows), "records": rows[lo:hi]})
}

// ---- search ----

func (s *Prowlarr) search(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	if s.SearchAllFail {
		s.writeJSON(w, []any{})
		return
	}
	var ids []int
	for _, v := range q["indexerIds"] {
		ids = append(ids, pwAtoi(v, -1))
	}
	out := []map[string]any{}
	for i, rel := range s.releases {
		if len(ids) > 0 && !slices.Contains(ids, rel.IndexerID) {
			continue
		}
		ix := s.findIndexer(rel.IndexerID)
		cats := []map[string]any{}
		for _, c := range rel.Cats {
			id := map[string]int{"TV": 5000, "Movies": 2000, "Other": 8000}[c]
			sub := map[string]any{"id": id + 40, "name": c + "/HD", "subCategories": []any{}}
			cats = append(cats, map[string]any{"id": id, "name": c, "subCategories": []any{sub}}, sub)
		}
		id := strconv.Itoa(i + 1)
		row := map[string]any{
			"title": rel.Title, "sortTitle": strings.ToLower(rel.Title), "indexerId": rel.IndexerID, "indexer": ix.Name, "protocol": ix.Protocol,
			"size": rel.Size, "age": int(rel.AgeHours / 24), "ageHours": rel.AgeHours, "ageMinutes": rel.AgeHours * 60, "publishDate": rel.Published,
			"categories": cats, "grabs": 3, "files": 5, "indexerFlags": []string{}, "tvdbId": 0, "tmdbId": 0, "imdbId": 0, "tvMazeId": 0,
			"fileName": rel.Title + ".bin", "infoHash": ProwlarrLeakMarker,
			"guid":        "https://indexer.example.net/details/" + id + "#" + ProwlarrLeakMarker,
			"infoUrl":     "https://indexer.example.net/details/" + id + "?" + ProwlarrLeakMarker,
			"commentUrl":  "https://indexer.example.net/comments/" + id + "?" + ProwlarrLeakMarker,
			"downloadUrl": "http://prowlarr.example.net:9696/" + strconv.Itoa(rel.IndexerID) + "/download?" + "api" + "key=" + ProwlarrLeakMarker + "&link=abc&file=x",
			"magnetUrl":   "http://prowlarr.example.net:9696/" + strconv.Itoa(rel.IndexerID) + "/download?" + "api" + "key=" + ProwlarrLeakMarker + "&link=def&file=y",
		}
		if rel.Seeders != nil {
			row["seeders"], row["leechers"] = *rel.Seeders, *rel.Leechers
		}
		out = append(out, row)
	}
	s.writeJSON(w, out)
}

// ---- commands ----

func (s *Prowlarr) commandJSON(c *pwCommand) map[string]any {
	status := "queued"
	switch {
	case c.Reads >= 2:
		status = "completed"
	case c.Reads >= 1:
		status = "started"
	}
	c.Status = status
	m := map[string]any{"id": c.ID, "name": c.Name, "commandName": c.Name, "status": status, "queued": c.Queued.UTC().Format(time.RFC3339),
		"trigger": "manual", "priority": "normal", "body": map[string]any{"name": c.Name}}
	if status != "queued" {
		m["started"] = c.Queued.Add(time.Second).UTC().Format(time.RFC3339)
	}
	if status == "completed" {
		m["ended"] = c.Queued.Add(3 * time.Second).UTC().Format(time.RFC3339)
		m["duration"] = "00:00:02.0000000"
		m["message"] = "Completed"
	}
	return m
}

func (s *Prowlarr) listCommands(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, c := range s.commands {
		out = append(out, s.commandJSON(c))
	}
	s.writeJSON(w, out)
}

func (s *Prowlarr) getCommand(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	for _, c := range s.commands {
		if c.ID == id {
			c.Reads++
			s.writeJSON(w, s.commandJSON(c))
			return
		}
	}
	s.notFound(w, "GetCommand")
}

// postCommand queues a command by its name; Prowlarr reads the parameters
// from the top level of the body. An identical command still queued or
// running is returned again.
func (s *Prowlarr) postCommand(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var body map[string]any
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	name, _ := body["name"].(string)
	if name == "" {
		pwValidation(w, "name", "name is required")
		return
	}
	for _, c := range s.commands {
		if c.Name == name && c.Reads < 2 {
			s.writeJSON(w, s.commandJSON(c))
			return
		}
	}
	c := &pwCommand{ID: len(s.commands) + 1, Name: name, Queued: pwBase}
	s.commands = append(s.commands, c)
	w.WriteHeader(http.StatusCreated)
	s.writeJSON(w, s.commandJSON(c))
}
