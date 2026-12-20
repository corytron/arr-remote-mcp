package fake

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RadarrKey is the API key the fake Radarr accepts, built from parts so
// secret scanners stay quiet.
const RadarrKey = "fake" + "-radarr-" + "key-0123456789"

// Radarr is a fake Radarr v3 API for tests (multi-app.md §7). It serves
// the read routes of docs/research/radarr-api.md with made-up data: nine
// movies and two collections, a queue with each kind of stuck download,
// import candidates, history and blocklist rows that carry download links
// (marked with RadarrLeakMarker), and commands that go from queued to started
// to completed over a few reads. Every request that is not a GET is recorded
// in Posted (method, path, raw query, body); the write routes are in
// radarr_write.go, and any other write is answered 405. Every field is
// guarded by mu.
type Radarr struct {
	*httptest.Server
	mu sync.Mutex

	Version string
	// Down makes every request fail with 503; Garbage makes JSON answers
	// unreadable; Slow delays every answer.
	Down, Garbage bool
	Slow          time.Duration
	// ProwlarrSynced lists Prowlarr indexer ids: GET /indexer then also
	// answers one indexer synced from each (nil: none).
	ProwlarrSynced []int
	// RecycleBin is the path GET /config/mediamanagement reports ("" = none).
	RecycleBin string
	// AutoUnmonitor is "Unmonitor Deleted Movies".
	AutoUnmonitor bool

	movies      []*rdMovie
	collections []*rdCollection
	lookup      []rdLookup
	queue       []rdQueueItem
	candidates  map[string][]rdCandidate // by download id or folder
	history     []rdHistory
	blocked     []rdBlock
	commands    []*rdCommand
	handed      map[string]bool    // "indexerId|guid" handed out by GET /release
	renames     map[int][]rdRename // pending renames by movie id
	rejected    map[string]string  // path → a permanent rejection POST /manualimport gives it

	// Requests records "METHOD /path" of every authorized request; Queries
	// the same with the raw query ("GET /api/v3/queue?page=1").
	Requests []string
	Queries  []string
	// Posted records every authorized request that is not a GET.
	Posted []Posted
}

// NewRadarr starts a fake Radarr with the seeded data. Close it when done.
func NewRadarr() *Radarr {
	s := &Radarr{Version: "7.1.1.11035"}
	s.seed()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v3/system/status", s.systemStatus)
	mux.HandleFunc("GET /api/v3/movie", s.listMovies)
	mux.HandleFunc("GET /api/v3/movie/lookup", s.lookupMovies)
	mux.HandleFunc("GET /api/v3/movie/{id}", s.getMovie)
	mux.HandleFunc("GET /api/v3/collection", s.listCollections)
	mux.HandleFunc("GET /api/v3/qualityprofile", s.static(rdQualityProfiles))
	mux.HandleFunc("GET /api/v3/qualitydefinition", s.static(rdQualityDefinitions))
	mux.HandleFunc("GET /api/v3/rootfolder", s.static(rdRootFolders))
	mux.HandleFunc("GET /api/v3/diskspace", s.static(rdDiskSpace))
	mux.HandleFunc("GET /api/v3/health", s.static(rdHealth))
	mux.HandleFunc("GET /api/v3/downloadclient", s.static(rdDownloadClients))
	mux.HandleFunc("GET /api/v3/indexer", s.listIndexers)
	mux.HandleFunc("GET /api/v3/importlist", s.static(rdImportLists))
	mux.HandleFunc("GET /api/v3/notification", s.static(rdNotifications))
	mux.HandleFunc("GET /api/v3/queue", s.listQueue)
	mux.HandleFunc("GET /api/v3/queue/status", s.queueStatus)
	mux.HandleFunc("GET /api/v3/manualimport", s.getCandidates)
	mux.HandleFunc("GET /api/v3/command", s.listCommands)
	mux.HandleFunc("GET /api/v3/command/{id}", s.getCommand)
	mux.HandleFunc("GET /api/v3/calendar", s.calendar)
	mux.HandleFunc("GET /api/v3/wanted/missing", s.wanted(false))
	mux.HandleFunc("GET /api/v3/wanted/cutoff", s.wanted(true))
	mux.HandleFunc("GET /api/v3/history", s.listHistory)
	mux.HandleFunc("GET /api/v3/blocklist", s.listBlocklist)
	mux.HandleFunc("GET /api/v3/parse", s.parse)
	s.registerWrites(mux)
	s.Server = httptest.NewServer(s.wrap(mux))
	return s
}

func (s *Radarr) wrap(h http.Handler) http.Handler {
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
		if r.Header.Get("X-Api-Key") != RadarrKey {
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
func (s *Radarr) Set(f func(s *Radarr)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// SetDown switches the outage mode.
func (s *Radarr) SetDown(down bool) { s.Set(func(s *Radarr) { s.Down = down }) }

// Writes returns the requests that were not GETs, in order.
func (s *Radarr) Writes() []Posted {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Posted)
}

// Seen returns the recorded "METHOD /path" lines.
func (s *Radarr) Seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Requests)
}

// QueriesSeen returns the recorded "METHOD /path?query" lines.
func (s *Radarr) QueriesSeen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Queries)
}

// Count returns how many authorized requests had the "METHOD /path" line.
func (s *Radarr) Count(line string) int {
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

// HasMovie reports whether a movie id is in the library.
func (s *Radarr) HasMovie(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.findMovie(id) != nil
}

// FinishCommands lets every queued or running command finish on its next read.
func (s *Radarr) FinishCommands() {
	s.Set(func(s *Radarr) {
		for _, c := range s.commands {
			c.Steps = c.Reads + 1
		}
	})
}

func (s *Radarr) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if s.Garbage {
		w.Write([]byte(`{"garbage`))
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Radarr) static(v any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.writeJSON(w, v)
	}
}

func (s *Radarr) systemStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeJSON(w, map[string]any{"appName": "Radarr", "instanceName": "Radarr", "version": s.Version, "branch": "develop",
		"osName": "debian", "osVersion": "12", "isDocker": true, "startTime": "2026-12-01T10:00:00Z", "authentication": "forms",
		"urlBase": "", "databaseType": "sqLite"})
}

// ---- movies ----

func (s *Radarr) findMovie(id int) *rdMovie {
	for _, m := range s.movies {
		if m.ID == id {
			return m
		}
	}
	return nil
}

func (s *Radarr) findMovieByTmdb(id int) *rdMovie {
	for _, m := range s.movies {
		if m.TmdbID == id {
			return m
		}
	}
	return nil
}

func (s *Radarr) collectionOf(m *rdMovie) *rdCollection {
	for _, c := range s.collections {
		if c.TmdbID == m.Collection && m.Collection != 0 {
			return c
		}
	}
	return nil
}

func rdNull(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// fileJSON is a MovieFileResource. mediaInfo is full (streams included):
// only the client's trimming keeps it out of a list.
func (m *rdMovie) fileJSON() map[string]any {
	f := m.File
	if f == nil {
		return nil
	}
	return map[string]any{"id": f.ID, "movieId": m.ID, "relativePath": m.Title + " (" + strconv.Itoa(m.Year) + ").mkv",
		"path": "/movies/" + m.Title + " (" + strconv.Itoa(m.Year) + ")/" + m.Title + ".mkv", "size": f.Size, "dateAdded": "2026-11-01T11:00:00Z",
		"sceneName": f.Scene, "releaseGroup": f.Group, "edition": f.Edition, "languages": rdLanguageList(f.LangID), "quality": rdQualityModel(f.QualityID),
		"customFormats": []map[string]any{{"id": 1, "name": "Example Format A"}}, "customFormatScore": f.Score, "indexerFlags": 0,
		"mediaInfo": map[string]any{"videoCodec": "x265", "videoBitDepth": 10, "videoDynamicRange": "HDR", "videoDynamicRangeType": "HDR10", "resolution": "1920x1080",
			"audioCodec": "EAC3", "audioChannels": 5.1, "audioStreamCount": 2, "audioLanguages": "eng/fre", "subtitles": "eng", "runTime": "01:52:00",
			"audioStreams":    []map[string]any{{"codec": "EAC3", "language": "eng", "channels": 5.1}, {"codec": "AC3", "language": "fre", "channels": 2}},
			"subtitleStreams": []map[string]any{{"format": "SubRip", "language": "eng", "forced": false}}},
		"originalFilePath": "/downloads/complete/" + f.Scene, "qualityCutoffNotMet": f.Below}
}

// movieJSON is a MovieResource with the weight of the real one: images and
// a trailer, ratings, keywords and a file with media info. Every link in it
// holds RadarrLeakMarker.
func (s *Radarr) movieJSON(m *rdMovie) map[string]any {
	alts := []map[string]any{}
	for i, t := range m.AltTitles {
		alts = append(alts, map[string]any{"sourceType": "tmdb", "movieMetadataId": m.ID, "title": t, "id": i + 1})
	}
	out := map[string]any{"id": m.ID, "title": m.Title, "originalTitle": m.Title, "sortTitle": m.SortTitle, "originalLanguage": rdLanguages[1],
		"alternateTitles": alts, "secondaryYearSourceId": 0, "sizeOnDisk": 0, "status": m.Status, "overview": m.Overview,
		"inCinemas": rdNull(m.InCinemas), "digitalRelease": rdNull(m.Digital), "physicalRelease": rdNull(m.Physical), "releaseDate": rdNull(m.Release),
		"images": []map[string]any{{"coverType": "poster", "url": "/MediaCover/" + strconv.Itoa(m.ID) + "/poster.jpg?" + RadarrLeakMarker,
			"remoteUrl": "https://images.example.net/" + RadarrLeakMarker + "/poster.jpg"}},
		"website": "https://film.example.net/" + RadarrLeakMarker, "year": m.Year, "youTubeTrailerId": RadarrLeakMarker, "studio": "Example Pictures",
		"path": "/movies/" + m.Title + " (" + strconv.Itoa(m.Year) + ")", "qualityProfileId": m.ProfileID, "hasFile": m.hasFile(), "monitored": m.Monitored,
		"minimumAvailability": m.MinAvail, "isAvailable": m.Status == "released" || m.Status == "inCinemas", "folderName": "/movies/" + m.Title, "runtime": m.Runtime,
		"cleanTitle": strings.ToLower(m.Title), "imdbId": m.ImdbID, "tmdbId": m.TmdbID, "titleSlug": strconv.Itoa(m.TmdbID), "rootFolderPath": "/movies/",
		"certification": "PG-13", "genres": m.Genres, "keywords": []string{"example", "keyword"}, "tags": append([]int{}, m.Tags...), "added": m.Added,
		"ratings":    map[string]any{"imdb": map[string]any{"votes": 1000, "value": 7.1, "type": "user"}, "tmdb": map[string]any{"votes": 500, "value": 7.0, "type": "user"}},
		"popularity": 12.5, "statistics": map[string]any{"movieFileCount": rdB2i(m.hasFile()), "sizeOnDisk": 0, "releaseGroups": []string{}, "movieFileQualities": []any{}}}
	if m.LastSearch != "" {
		out["lastSearchTime"] = m.LastSearch
	}
	if m.File != nil {
		out["movieFileId"] = m.File.ID
		out["sizeOnDisk"] = m.File.Size
		out["movieFile"] = m.fileJSON()
	}
	if c := s.collectionOf(m); c != nil {
		out["collection"] = map[string]any{"title": c.Title, "tmdbId": c.TmdbID}
	}
	return out
}

func rdB2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Radarr) listMovies(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, m := range s.movies {
		out = append(out, s.movieJSON(m))
	}
	s.writeJSON(w, out)
}

func (s *Radarr) getMovie(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	m := s.findMovie(id)
	if m == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.writeJSON(w, s.movieJSON(m))
}

// lookupMovies answers "tmdb:N", "imdb:ttN" or a title fragment, over the
// library (with ids) and the seeded outside movies (id 0).
func (s *Radarr) lookupMovies(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	term := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("term")))
	match := func(title string, tmdb int, imdb string) bool {
		switch {
		case strings.HasPrefix(term, "tmdb:"):
			return term == "tmdb:"+strconv.Itoa(tmdb)
		case strings.HasPrefix(term, "imdb:"):
			return term == "imdb:"+strings.ToLower(imdb)
		}
		return term != "" && strings.Contains(strings.ToLower(title), term)
	}
	out := []map[string]any{}
	for _, m := range s.movies {
		if match(m.Title, m.TmdbID, m.ImdbID) {
			out = append(out, s.movieJSON(m))
		}
	}
	for _, l := range s.lookup {
		if match(l.Title, l.TmdbID, l.ImdbID) {
			out = append(out, lookupRowJSON(l))
		}
	}
	s.writeJSON(w, out)
}

// lookupRowJSON is a lookup result for a movie that is not in the library.
func lookupRowJSON(l rdLookup) map[string]any {
	return map[string]any{"id": 0, "title": l.Title, "originalTitle": l.Title, "year": l.Year, "tmdbId": l.TmdbID, "imdbId": l.ImdbID,
		"status": l.Status, "overview": l.Overview, "studio": l.Studio, "folder": l.Folder, "monitored": false, "hasFile": false, "qualityProfileId": 0,
		"minimumAvailability": "tba", "isAvailable": false, "tags": []int{}, "genres": []string{"Drama"}, "alternateTitles": []any{},
		"images":           []map[string]any{{"coverType": "poster", "remoteUrl": "https://images.example.net/" + RadarrLeakMarker + "/poster.jpg"}},
		"youTubeTrailerId": RadarrLeakMarker, "runtime": 100, "digitalRelease": "2024-06-01T00:00:00Z"}
}

func (s *Radarr) listCollections(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, c := range s.collections {
		movies, missing := []map[string]any{}, 0
		for _, cm := range c.Movies {
			existing := s.findMovieByTmdb(cm.TmdbID) != nil
			if !existing {
				missing++
			}
			movies = append(movies, map[string]any{"tmdbId": cm.TmdbID, "imdbId": "", "title": cm.Title, "cleanTitle": strings.ToLower(cm.Title), "sortTitle": strings.ToLower(cm.Title),
				"status": "released", "overview": "Overview of " + cm.Title, "runtime": 100, "year": cm.Year, "genres": []string{"Drama"}, "folder": cm.Title,
				"isExisting": existing, "isExcluded": false,
				"images":  []map[string]any{{"coverType": "poster", "remoteUrl": "https://images.example.net/" + RadarrLeakMarker + "/p.jpg"}},
				"ratings": map[string]any{"tmdb": map[string]any{"votes": 10, "value": 6.5, "type": "user"}}})
		}
		out = append(out, map[string]any{"id": c.ID, "title": c.Title, "sortTitle": strings.ToLower(c.Title), "tmdbId": c.TmdbID, "overview": "A collection.",
			"monitored": c.Monitored, "rootFolderPath": "/movies/", "qualityProfileId": c.ProfileID, "searchOnAdd": false, "minimumAvailability": "released",
			"movies": movies, "missingMovies": missing, "tags": []int{},
			"images": []map[string]any{{"coverType": "poster", "remoteUrl": "https://images.example.net/" + RadarrLeakMarker + "/c.jpg"}}})
	}
	s.writeJSON(w, out)
}

// ---- paging ----

// paging reads page and pageSize (defaults 1 and 10).
func rdPaging(r *http.Request) (page, size int) {
	q := r.URL.Query()
	page, size = rdAtoi(q.Get("page"), 1), rdAtoi(q.Get("pageSize"), 10)
	return max(page, 1), max(size, 1)
}

func rdAtoi(v string, def int) int {
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	return def
}

func rdPageOf[T any](all []T, page, size int) []T {
	lo := min((page-1)*size, len(all))
	hi := min(lo+size, len(all))
	return all[lo:hi]
}

// envelope is the paged answer of the queue, wanted, history and blocklist.
func rdEnvelope(r *http.Request, total int, records any) map[string]any {
	page, size := rdPaging(r)
	q := r.URL.Query()
	return map[string]any{"page": page, "pageSize": size, "sortKey": q.Get("sortKey"), "sortDirection": q.Get("sortDirection"),
		"totalRecords": total, "records": records}
}

// ---- queue ----

func (s *Radarr) queueJSON(q rdQueueItem, withMovie bool) map[string]any {
	out := map[string]any{"id": q.ID, "downloadId": q.DownloadID, "title": q.Title, "status": q.Status, "trackedDownloadStatus": q.TStatus,
		"trackedDownloadState": q.TState, "statusMessages": q.Messages, "errorMessage": q.Error, "downloadClient": q.Client, "indexer": q.Indexer,
		"protocol": q.Protocol, "outputPath": q.Output, "added": q.Added, "size": q.Size, "sizeleft": q.Left, "quality": rdQualityModel(q.QualityID),
		"languages": rdLanguageList(1), "customFormats": []any{}, "customFormatScore": 0, "movieId": nil}
	if q.Left > 0 && q.Status == "downloading" {
		out["timeleft"] = "00:10:00"
		out["estimatedCompletionTime"] = "2026-12-14T12:10:00Z"
	}
	if q.DownloadID == "" {
		delete(out, "downloadId")
	}
	if q.MovieID != nil {
		out["movieId"] = *q.MovieID
		if m := s.findMovie(*q.MovieID); m != nil && withMovie {
			out["movie"] = s.movieJSON(m)
		}
	}
	return out
}

func (s *Radarr) listQueue(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	withMovie, unknown := q.Get("includeMovie") == "true", q.Get("includeUnknownMovieItems") == "true"
	items := []rdQueueItem{}
	for _, it := range s.queue {
		if it.MovieID == nil && !unknown {
			continue
		}
		items = append(items, it)
	}
	page, size := rdPaging(r)
	recs := []map[string]any{}
	for _, it := range rdPageOf(items, page, size) {
		recs = append(recs, s.queueJSON(it, withMovie))
	}
	s.writeJSON(w, rdEnvelope(r, len(items), recs))
}

func (s *Radarr) queueStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := map[string]any{"totalCount": len(s.queue)}
	var count, unknown, errs, warns, uerrs, uwarns int
	for _, it := range s.queue {
		count++
		if it.MovieID == nil {
			unknown++
		}
		if it.TStatus == "error" {
			errs++
			if it.MovieID == nil {
				uerrs++
			}
		}
		if it.TStatus == "warning" {
			warns++
			if it.MovieID == nil {
				uwarns++
			}
		}
	}
	st["count"], st["unknownCount"] = count, unknown
	st["errors"], st["warnings"], st["unknownErrors"], st["unknownWarnings"] = errs > 0, warns > 0, uerrs > 0, uwarns > 0
	s.writeJSON(w, st)
}

// ---- manual import ----

func (s *Radarr) getCandidates(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	key := q.Get("downloadId")
	if key == "" {
		key = q.Get("folder")
	}
	out := []map[string]any{}
	for i, c := range s.candidates[key] {
		row := map[string]any{"id": 1000 + i, "path": c.Path, "relativePath": c.Relative, "folderName": "", "name": strings.TrimSuffix(c.Relative, ".mkv"), "size": c.Size,
			"releaseGroup": c.Group, "quality": rdQualityModel(c.QualityID), "languages": rdLanguageList(1), "customFormats": []any{}, "customFormatScore": 0,
			"indexerFlags": 0, "downloadId": c.DownloadID, "rejections": []map[string]any{}}
		if len(c.Rejections) > 0 {
			row["rejections"] = c.Rejections
		}
		if m := s.findMovie(c.MovieID); m != nil {
			row["movie"] = s.movieJSON(m)
		}
		out = append(out, row)
	}
	s.writeJSON(w, out)
}

// ---- commands ----

func (s *Radarr) commandJSON(c *rdCommand) map[string]any {
	m := map[string]any{"id": c.ID, "name": c.Name, "commandName": c.Name, "status": c.Status, "result": c.Result,
		"queued": c.Queued.UTC().Format(time.RFC3339), "trigger": "manual", "body": c.Body, "priority": "normal"}
	if c.Status != "queued" {
		m["started"] = c.Queued.Add(time.Second).UTC().Format(time.RFC3339)
	}
	if c.Status == "completed" || c.Status == "failed" {
		m["ended"] = c.Queued.Add(3 * time.Second).UTC().Format(time.RFC3339)
		m["duration"] = "00:00:02.0000000"
	}
	if c.Message != "" {
		m["message"] = c.Message
	}
	return m
}

// advance moves a command one step per read: queued, started, then done.
func (s *Radarr) advance(c *rdCommand) {
	if c.Status == "completed" || c.Status == "failed" {
		return
	}
	c.Reads++
	switch {
	case c.Reads >= c.Steps:
		c.Status, c.Result, c.Message = "completed", "successful", "Completed"
	case c.Reads >= 1:
		c.Status = "started"
	}
}

func (s *Radarr) listCommands(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, c := range s.commands {
		out = append(out, s.commandJSON(c))
	}
	s.writeJSON(w, out)
}

func (s *Radarr) getCommand(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	for _, c := range s.commands {
		if c.ID == id {
			s.advance(c)
			s.writeJSON(w, s.commandJSON(c))
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
}

// ---- calendar and wanted ----

func rdWhen(v string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// calendar returns the movies with a cinema, digital or physical date in the
// window; unmonitored ones only when asked.
func (s *Radarr) calendar(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	start, ok1 := rdWhen(q.Get("start"))
	end, ok2 := rdWhen(q.Get("end"))
	if !ok1 || !ok2 {
		rdValidation(w, "start", "start and end must be dates")
		return
	}
	out := []map[string]any{}
	for _, m := range s.movies {
		if !m.Monitored && q.Get("unmonitored") != "true" {
			continue
		}
		for _, d := range []string{m.InCinemas, m.Digital, m.Physical} {
			if t, ok := rdWhen(d); ok && !t.Before(start) && !t.After(end) {
				out = append(out, s.movieJSON(m))
				break
			}
		}
	}
	s.writeJSON(w, out)
}

func rdValidation(w http.ResponseWriter, prop, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode([]map[string]any{{"propertyName": prop, "errorMessage": msg, "severity": "error"}})
}

// wantedSortValue gives the value a wanted sort key orders by. An unknown key
// gives no order, as Radarr (it accepts any key and answers 200).
func rdWantedSort(m *rdMovie, key string) (string, bool) {
	switch key {
	case "movieMetadata.sortTitle":
		return m.SortTitle, true
	case "movieMetadata.year":
		return strconv.Itoa(m.Year), true
	case "movieMetadata.inCinemas":
		return m.InCinemas, true
	case "movieMetadata.digitalRelease":
		return m.Digital, true
	case "movieMetadata.physicalRelease":
		return m.Physical, true
	case "movies.lastSearchTime":
		return m.LastSearch, true
	}
	return "", false
}

// wanted serves /wanted/missing (monitored, no file) and /wanted/cutoff
// (monitored, a file below the cutoff). Rows are full movies without a file.
func (s *Radarr) wanted(cutoff bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		q := r.URL.Query()
		rows := []*rdMovie{}
		for _, m := range s.movies {
			if q.Get("monitored") == "true" && !m.Monitored {
				continue
			}
			if (!cutoff && !m.hasFile()) || (cutoff && m.hasFile() && m.File.Below) {
				rows = append(rows, m)
			}
		}
		key := q.Get("sortKey")
		if _, known := rdWantedSort(&rdMovie{}, key); known {
			sort.SliceStable(rows, func(i, j int) bool {
				a, _ := rdWantedSort(rows[i], key)
				b, _ := rdWantedSort(rows[j], key)
				if q.Get("sortDirection") == "descending" {
					return a > b
				}
				return a < b
			})
		}
		page, size := rdPaging(r)
		recs := []map[string]any{}
		for _, m := range rdPageOf(rows, page, size) {
			j := s.movieJSON(m)
			if !cutoff { // a movie below its cutoff has a file, and its quality is what the row is for
				delete(j, "movieFile")
			}
			recs = append(recs, j)
		}
		s.writeJSON(w, rdEnvelope(r, len(rows), recs))
	}
}

// ---- history and blocklist ----

// radarrEventIDs are Radarr's history event numbers: the filter takes the
// number, the answer has the name.
var radarrEventIDs = map[string]int{"grabbed": 1, "downloadFolderImported": 3, "downloadFailed": 4, "movieFileDeleted": 6,
	"movieFolderImported": 7, "movieFileRenamed": 8, "downloadIgnored": 9}

func (s *Radarr) movieRefJSON(id int) any {
	if m := s.findMovie(id); m != nil {
		return s.movieJSON(m)
	}
	return nil
}

func (s *Radarr) listHistory(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	var events []string
	for _, v := range q["eventType"] {
		n, err := strconv.Atoi(v)
		if err != nil {
			rdValidation(w, "eventType", "The value '"+v+"' is not valid.")
			return
		}
		for name, id := range radarrEventIDs {
			if id == n {
				events = append(events, name)
			}
		}
	}
	var movies []int
	for _, v := range q["movieIds"] {
		movies = append(movies, rdAtoi(v, -1))
	}
	rows := []rdHistory{}
	for _, h := range s.history {
		if len(q["eventType"]) > 0 && !slices.Contains(events, h.Event) {
			continue
		}
		if len(movies) > 0 && !slices.Contains(movies, h.MovieID) {
			continue
		}
		if d := q.Get("downloadId"); d != "" && h.DownloadID != d {
			continue
		}
		rows = append(rows, h)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Date > rows[j].Date })
	page, size := rdPaging(r)
	recs := []map[string]any{}
	for _, h := range rdPageOf(rows, page, size) {
		rec := map[string]any{"id": h.ID, "movieId": h.MovieID, "sourceTitle": h.Source, "languages": rdLanguageList(1), "quality": rdQualityModel(h.QualityID),
			"customFormats": []any{}, "customFormatScore": 0, "qualityCutoffNotMet": false, "date": h.Date, "downloadId": h.DownloadID, "eventType": h.Event, "data": h.Data}
		if q.Get("includeMovie") == "true" {
			rec["movie"] = s.movieRefJSON(h.MovieID)
		}
		recs = append(recs, rec)
	}
	s.writeJSON(w, rdEnvelope(r, len(rows), recs))
}

func (s *Radarr) listBlocklist(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	var movies []int
	for _, v := range q["movieIds"] {
		movies = append(movies, rdAtoi(v, -1))
	}
	rows := []rdBlock{}
	for _, b := range s.blocked {
		if len(movies) == 0 || slices.Contains(movies, b.MovieID) {
			rows = append(rows, b)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Date > rows[j].Date })
	page, size := rdPaging(r)
	recs := []map[string]any{}
	for _, b := range rdPageOf(rows, page, size) {
		recs = append(recs, map[string]any{"id": b.ID, "movieId": b.MovieID, "sourceTitle": b.Source, "languages": rdLanguageList(1), "quality": rdQualityModel(b.QualityID),
			"customFormats": []any{}, "date": b.Date, "protocol": b.Protocol, "indexer": b.Indexer, "message": b.Message, "movie": s.movieRefJSON(b.MovieID)})
	}
	s.writeJSON(w, rdEnvelope(r, len(rows), recs))
}

// ---- parse ----

var (
	rdYearRe  = regexp.MustCompile(`\b(19|20)\d{2}\b`)
	rdGroupRe = regexp.MustCompile(`-([A-Za-z0-9]+)(?:\.[a-z0-9]{2,4})?$`)
	rdAlnum   = regexp.MustCompile(`[^a-z0-9]+`)
)

func rdNorm(v string) string { return rdAlnum.ReplaceAllString(strings.ToLower(v), "") }

// parse reads a release name: the first library movie whose title starts the
// name, the first year, a quality from the first matching token, the group
// after the last dash and a few editions. Nothing in the library matching
// leaves out `movie`, as Radarr does.
func (s *Radarr) parse(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	title := r.URL.Query().Get("title")
	if strings.TrimSpace(title) == "" {
		rdValidation(w, "title", "title is required")
		return
	}
	norm := rdNorm(title)
	year := 0
	if y := rdYearRe.FindString(title); y != "" {
		year, _ = strconv.Atoi(y)
	}
	qid, low := 0, strings.ToLower(title)
	for _, c := range []struct {
		token string
		id    int
	}{{"2160p", 18}, {"bluray", 7}, {"web-dl", 3}, {"webdl", 3}, {"hdtv", 4}, {"720p", 5}, {"1080p", 3}} {
		if strings.Contains(low, c.token) {
			qid = c.id
			break
		}
	}
	info := map[string]any{"movieTitles": []string{}, "year": year, "quality": rdQualityModel(qid), "languages": rdLanguageList(1), "releaseGroup": "",
		"edition": "", "imdbId": nil, "tmdbId": 0, "releaseTitle": title}
	if g := rdGroupRe.FindStringSubmatch(title); g != nil {
		info["releaseGroup"] = g[1]
	}
	for _, e := range []string{"Extended", "Directors Cut", "Unrated"} {
		if strings.Contains(strings.ReplaceAll(low, ".", " "), strings.ToLower(e)) {
			info["edition"] = e
		}
	}
	out := map[string]any{"title": title, "parsedMovieInfo": info, "languages": rdLanguageList(1), "customFormats": []any{}, "customFormatScore": 0}
	for _, m := range s.movies {
		if t := rdNorm(m.Title); strings.HasPrefix(norm, t) && (year == 0 || year == m.Year || year == m.Year+1) {
			info["movieTitles"] = []string{m.Title}
			info["tmdbId"] = m.TmdbID
			out["movie"] = s.movieJSON(m)
			break
		}
	}
	s.writeJSON(w, out)
}
