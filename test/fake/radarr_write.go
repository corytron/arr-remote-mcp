package fake

// The write routes of the fake Radarr (multi-app.md §5.2): add and delete a
// movie, the command and manual-import POSTs, the release search and grab,
// the queue, history and blocklist writes, the movie editor, the bulk
// collection PUT and the rename preview. Every write is recorded by the
// wrapper in radarr.go (method, path, raw query, body). Shapes follow the
// 7.1.1 spec and docs/research/radarr-api.md; what was never seen on a real
// Radarr (an unknown id on the editor or on GET /release) is marked.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
)

// GUIDs of the fixture releases. A client keeps them for the grab only.
const (
	RadarrGUIDApproved = "guid-" + "radarr-approved-5c1e"
	RadarrGUIDTorrent  = "guid-" + "radarr-torrent-a7d2"
	RadarrGUIDRejected = "guid-" + "radarr-rejected-31b9"
)

// rdNewDate stamps the rows the write routes add; it is later than every seeded date.
const (
	rdNewDate = "2026-12-18T10:00:00Z"
)

type rdRename struct {
	MovieID, FileID int
	Existing, New   string
}

// seedWrites sets up the state only the write routes use.
func (s *Radarr) seedWrites() {
	s.handed = map[string]bool{}
	s.renames = map[int][]rdRename{
		3: {{MovieID: 3, FileID: 13, Existing: "/movies/Paper Moons (2024)/paper.moons.2024.mkv", New: "/movies/Paper Moons (2024)/Paper Moons (2024) WEBDL-720p.mkv"}},
		9: {{MovieID: 9, FileID: 19, Existing: "/movies/Harvest Signals (2020)/harvest.signals.mkv", New: "/movies/Harvest Signals (2020)/Harvest Signals (2020) HDTV-720p.mkv"}},
	}
}

func (s *Radarr) registerWrites(mux *http.ServeMux) {
	s.seedWrites()
	mux.HandleFunc("GET /api/v3/movie/lookup/tmdb", s.lookupTMDB)
	mux.HandleFunc("POST /api/v3/movie", s.addMovie)
	mux.HandleFunc("DELETE /api/v3/movie/{id}", s.deleteMovie)
	mux.HandleFunc("GET /api/v3/moviefile/{id}", s.movieFile)
	mux.HandleFunc("DELETE /api/v3/moviefile/{id}", s.deleteMovieFile)
	mux.HandleFunc("PUT /api/v3/movie/editor", s.movieEditor)
	mux.HandleFunc("PUT /api/v3/collection", s.collectionEditor)
	mux.HandleFunc("POST /api/v3/command", s.postCommand)
	mux.HandleFunc("POST /api/v3/manualimport", s.reprocess)
	mux.HandleFunc("GET /api/v3/release", s.getReleases)
	mux.HandleFunc("POST /api/v3/release", s.postRelease)
	mux.HandleFunc("DELETE /api/v3/queue/bulk", s.deleteQueueBulk)
	mux.HandleFunc("POST /api/v3/history/failed/{id}", s.markFailed)
	mux.HandleFunc("DELETE /api/v3/blocklist/{id}", s.deleteBlocklist)
	mux.HandleFunc("GET /api/v3/rename", s.getRename)
	mux.HandleFunc("GET /api/v3/config/mediamanagement", s.mediaManagement)
	mux.HandleFunc("GET /api/v3/language", s.static(rdLanguageAll))
}

// ---- controls ----

// ExpireReleases forgets every handed-out release, as Radarr's cache does
// after a while: a grab then answers 404.
func (s *Radarr) ExpireReleases() { s.Set(func(s *Radarr) { s.handed = map[string]bool{} }) }

// RejectPath makes POST /manualimport give the file at path a permanent
// rejection, as Radarr does for a file it will not import (a sample, a file
// that is not an upgrade).
func (s *Radarr) RejectPath(path, reason string) {
	s.Set(func(s *Radarr) {
		if s.rejected == nil {
			s.rejected = map[string]string{}
		}
		s.rejected[path] = reason
	})
}

// DropHistory removes a history row, so a later POST /history/failed/{id}
// answers 404.
func (s *Radarr) DropHistory(id int) {
	s.Set(func(s *Radarr) {
		s.history = slices.DeleteFunc(s.history, func(h rdHistory) bool { return h.ID == id })
	})
}

// HasBlocklist reports whether a blocklist id is still there.
func (s *Radarr) HasBlocklist(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.blocked, func(b rdBlock) bool { return b.ID == id })
}

// HasQueue reports whether a queue record id is still there.
func (s *Radarr) HasQueue(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.queue, func(q rdQueueItem) bool { return q.ID == id })
}

// MovieState returns a library movie's monitored flag, quality profile and
// minimum availability; ok is false for an unknown id.
func (s *Radarr) MovieState(id int) (monitored bool, profile int, minAvail string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.findMovie(id)
	if m == nil {
		return false, 0, "", false
	}
	return m.Monitored, m.ProfileID, m.MinAvail, true
}

// CollectionMonitored returns a collection's monitored flag.
func (s *Radarr) CollectionMonitored(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.collections {
		if c.ID == id {
			return c.Monitored
		}
	}
	return false
}

// PendingRenames returns how many files of a movie the rename preview lists.
func (s *Radarr) PendingRenames(movieID int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.renames[movieID])
}

// ---- helpers ----

func rdValidations(w http.ResponseWriter, errs [][2]string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	out := []map[string]any{}
	for _, e := range errs {
		out = append(out, map[string]any{"propertyName": e[0], "errorMessage": e[1], "severity": "error"})
	}
	_ = json.NewEncoder(w).Encode(out)
}

// rdNotFound answers as Radarr does for an unknown id: 404 with a .NET stack
// trace in the description, which no tool may pass on.
func rdNotFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": "NotFound",
		"description": "at NzbDrone.Core.Datastore.BasicRepository.Get (System.Int32 id) in /src/Core/Datastore/BasicRepository.cs:line 95"})
}

// rdBody reads and decodes a request body; it answers 400 and returns false
// when the body is not JSON of that shape.
func rdBody(w http.ResponseWriter, r *http.Request, v any) bool {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err := json.Unmarshal(b, v); err != nil {
		rdValidations(w, [][2]string{{"", "The request body is not valid JSON"}})
		return false
	}
	return true
}

func (s *Radarr) nextMovieID() int {
	n := 0
	for _, m := range s.movies {
		n = max(n, m.ID)
	}
	return n + 1
}

var (
	rdMinAvail   = []string{"tba", "announced", "inCinemas", "released"}
	rdMonitors   = []string{"movieOnly", "movieAndCollection", "none"}
	rdAddMethods = []string{"manual", "list", "collection"}
)

func rdProfileKnown(id int) bool { return id == 1 || id == 2 }

// ---- lookup, add and delete ----

// lookupTMDB serves GET /movie/lookup/tmdb: the library movie (with its id),
// a seeded outside movie, or a movie of a collection that is not in the
// library yet (with the collection). Anything else is 404.
func (s *Radarr) lookupTMDB(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := rdAtoi(r.URL.Query().Get("tmdbId"), 0)
	if m := s.findMovieByTmdb(id); m != nil {
		s.writeJSON(w, s.movieJSON(m))
		return
	}
	for _, l := range s.lookup {
		if l.TmdbID == id {
			s.writeJSON(w, lookupRowJSON(l))
			return
		}
	}
	for _, c := range s.collections {
		for _, cm := range c.Movies {
			if cm.TmdbID == id {
				row := lookupRowJSON(rdLookup{Title: cm.Title, Year: cm.Year, TmdbID: id, Status: "released", Folder: fmt.Sprintf("%s (%d)", cm.Title, cm.Year)})
				row["collection"] = map[string]any{"title": c.Title, "tmdbId": c.TmdbID}
				s.writeJSON(w, row)
				return
			}
		}
	}
	rdNotFound(w)
}

// addMovie is POST /movie. It checks what Radarr checks: a known quality
// profile and root folder, the three enums, a movie that is not yet in the
// library. The new movie gets the next id. addOptions.monitor "none" leaves
// the movie unmonitored.
func (s *Radarr) addMovie(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b struct {
		Title               string   `json:"title"`
		Year                int      `json:"year"`
		TmdbID              int      `json:"tmdbId"`
		ImdbID              string   `json:"imdbId"`
		Status              string   `json:"status"`
		Overview            string   `json:"overview"`
		Runtime             int      `json:"runtime"`
		Genres              []string `json:"genres"`
		QualityProfileID    int      `json:"qualityProfileId"`
		RootFolderPath      string   `json:"rootFolderPath"`
		Monitored           bool     `json:"monitored"`
		MinimumAvailability string   `json:"minimumAvailability"`
		Collection          *struct {
			TmdbID int `json:"tmdbId"`
		} `json:"collection"`
		AddOptions struct {
			Monitor        string `json:"monitor"`
			AddMethod      string `json:"addMethod"`
			SearchForMovie bool   `json:"searchForMovie"`
		} `json:"addOptions"`
	}
	if !rdBody(w, r, &b) {
		return
	}
	var errs [][2]string
	if b.TmdbID <= 0 {
		errs = append(errs, [2]string{"TmdbId", "'Tmdb Id' must not be empty."})
	} else if s.findMovieByTmdb(b.TmdbID) != nil {
		errs = append(errs, [2]string{"TmdbId", "This movie has already been added"})
	}
	if strings.TrimSpace(b.Title) == "" {
		errs = append(errs, [2]string{"Title", "'Title' must not be empty."})
	}
	if !rdProfileKnown(b.QualityProfileID) {
		errs = append(errs, [2]string{"QualityProfileId", "Quality Profile does not exist"})
	}
	if strings.TrimSuffix(b.RootFolderPath, "/") != "/movies" {
		errs = append(errs, [2]string{"RootFolderPath", "Path is not a configured root folder"})
	}
	if !slices.Contains(rdMinAvail, b.MinimumAvailability) {
		errs = append(errs, [2]string{"MinimumAvailability", fmt.Sprintf("The value '%s' is not valid.", b.MinimumAvailability)})
	}
	if !slices.Contains(rdMonitors, b.AddOptions.Monitor) {
		errs = append(errs, [2]string{"AddOptions.Monitor", fmt.Sprintf("The value '%s' is not valid.", b.AddOptions.Monitor)})
	}
	if !slices.Contains(rdAddMethods, b.AddOptions.AddMethod) {
		errs = append(errs, [2]string{"AddOptions.AddMethod", fmt.Sprintf("The value '%s' is not valid.", b.AddOptions.AddMethod)})
	}
	if len(errs) > 0 {
		rdValidations(w, errs)
		return
	}
	m := &rdMovie{ID: s.nextMovieID(), Title: b.Title, SortTitle: strings.ToLower(b.Title), Year: b.Year, TmdbID: b.TmdbID, ImdbID: b.ImdbID, Status: b.Status,
		MinAvail: b.MinimumAvailability, Monitored: b.Monitored && b.AddOptions.Monitor != "none", ProfileID: b.QualityProfileID, Overview: b.Overview,
		Genres: b.Genres, Added: rdNewDate, Runtime: b.Runtime}
	if b.Collection != nil {
		m.Collection = b.Collection.TmdbID
	}
	s.movies = append(s.movies, m)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(s.movieJSON(m))
}

// deleteMovie is DELETE /movie/{id}: 200 with an empty body, 404 for an
// unknown id. A queue record of the movie stays, as in Radarr until its next
// refresh.
func (s *Radarr) deleteMovie(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	i := slices.IndexFunc(s.movies, func(m *rdMovie) bool { return m.ID == id })
	if i < 0 {
		rdNotFound(w)
		return
	}
	s.movies = slices.Delete(s.movies, i, i+1)
	w.WriteHeader(http.StatusOK)
}

// movieFile is GET /moviefile/{id}.
func (s *Radarr) movieFile(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	i := slices.IndexFunc(s.movies, func(m *rdMovie) bool { return m.File != nil && m.File.ID == id })
	if i < 0 {
		rdNotFound(w)
		return
	}
	s.writeJSON(w, s.movies[i].fileJSON())
}

// ReplaceFile gives a movie a new file with another id, as an upgrade
// imported by Radarr does.
func (s *Radarr) ReplaceFile(movieID, newFileID int) {
	s.Set(func(s *Radarr) {
		if m := s.findMovie(movieID); m != nil && m.File != nil {
			f := *m.File
			f.ID = newFileID
			m.File = &f
		}
	})
}

// deleteMovieFile is DELETE /moviefile/{id}: the movie stays, loses its file
// and, with "Unmonitor Deleted Movies" on, is no longer monitored.
func (s *Radarr) deleteMovieFile(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	i := slices.IndexFunc(s.movies, func(m *rdMovie) bool { return m.File != nil && m.File.ID == id })
	if i < 0 {
		rdNotFound(w)
		return
	}
	s.movies[i].File = nil
	if s.AutoUnmonitor {
		s.movies[i].Monitored = false
	}
	w.WriteHeader(http.StatusOK)
}

// ---- editor and collection ----

// movieEditor is PUT /movie/editor: it changes only what is sent. An unknown
// movie id is skipped (not seen on a real Radarr), and the reply lists the
// edited movies.
func (s *Radarr) movieEditor(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b struct {
		MovieIDs            []int   `json:"movieIds"`
		Monitored           *bool   `json:"monitored"`
		QualityProfileID    *int    `json:"qualityProfileId"`
		MinimumAvailability *string `json:"minimumAvailability"`
	}
	if !rdBody(w, r, &b) {
		return
	}
	var errs [][2]string
	if len(b.MovieIDs) == 0 {
		errs = append(errs, [2]string{"MovieIds", "'Movie Ids' must not be empty."})
	}
	if b.MinimumAvailability != nil && !slices.Contains(rdMinAvail, *b.MinimumAvailability) {
		errs = append(errs, [2]string{"MinimumAvailability", fmt.Sprintf("The value '%s' is not valid.", *b.MinimumAvailability)})
	}
	if b.QualityProfileID != nil && !rdProfileKnown(*b.QualityProfileID) {
		errs = append(errs, [2]string{"QualityProfileId", "Quality Profile does not exist"})
	}
	if len(errs) > 0 {
		rdValidations(w, errs)
		return
	}
	out := []map[string]any{}
	for _, id := range b.MovieIDs {
		m := s.findMovie(id)
		if m == nil {
			continue
		}
		if b.Monitored != nil {
			m.Monitored = *b.Monitored
		}
		if b.QualityProfileID != nil {
			m.ProfileID = *b.QualityProfileID
		}
		if b.MinimumAvailability != nil {
			m.MinAvail = *b.MinimumAvailability
		}
		out = append(out, s.movieJSON(m))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(out)
}

// collectionEditor is the bulk PUT /collection: it sets the collection's own
// monitored flag. monitorMovies, which would also change its movies, is
// recorded but not acted on: the client never sends it. An unknown id is
// skipped (not seen on a real Radarr).
func (s *Radarr) collectionEditor(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b struct {
		CollectionIDs []int `json:"collectionIds"`
		Monitored     *bool `json:"monitored"`
	}
	if !rdBody(w, r, &b) {
		return
	}
	if len(b.CollectionIDs) == 0 {
		rdValidations(w, [][2]string{{"CollectionIds", "'Collection Ids' must not be empty."}})
		return
	}
	out := []map[string]any{}
	for _, c := range s.collections {
		if slices.Contains(b.CollectionIDs, c.ID) {
			if b.Monitored != nil {
				c.Monitored = *b.Monitored
			}
			out = append(out, map[string]any{"id": c.ID, "title": c.Title, "tmdbId": c.TmdbID, "monitored": c.Monitored})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(out)
}

// ---- commands and manual import ----

// postCommand is POST /command: any named command is queued and goes
// queued, started, completed over the next reads. RenameFiles also clears the
// listed files from the rename preview.
func (s *Radarr) postCommand(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var body map[string]any
	if !rdBody(w, r, &body) {
		return
	}
	name, _ := body["name"].(string)
	if name == "" {
		rdValidations(w, [][2]string{{"Name", "'Name' must not be empty."}})
		return
	}
	if name == "RenameFiles" {
		mid, _ := body["movieId"].(float64)
		files, _ := body["files"].([]any)
		s.renames[int(mid)] = slices.DeleteFunc(s.renames[int(mid)], func(it rdRename) bool {
			return slices.ContainsFunc(files, func(f any) bool { n, _ := f.(float64); return int(n) == it.FileID })
		})
	}
	id := 0
	for _, c := range s.commands {
		id = max(id, c.ID)
	}
	c := &rdCommand{ID: id + 1, Name: name, Body: body, Status: "queued", Result: "unknown", Queued: radarrEpoch, Steps: 2}
	s.commands = append(s.commands, c)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(s.commandJSON(c))
}

// reprocess is POST /manualimport: it echoes each item with its movie and a
// rejection when the movie is not in the library. It changes nothing.
func (s *Radarr) reprocess(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var items []struct {
		Path         string          `json:"path"`
		MovieID      int             `json:"movieId"`
		Quality      json.RawMessage `json:"quality"`
		Languages    json.RawMessage `json:"languages"`
		ReleaseGroup string          `json:"releaseGroup"`
		DownloadID   string          `json:"downloadId"`
		IndexerFlags int             `json:"indexerFlags"`
	}
	if !rdBody(w, r, &items) {
		return
	}
	out := []map[string]any{}
	for i, it := range items {
		row := map[string]any{"id": 2000 + i, "path": it.Path, "relativePath": path.Base(it.Path), "folderName": "", "name": strings.TrimSuffix(path.Base(it.Path), path.Ext(it.Path)),
			"size": 1073741824, "releaseGroup": it.ReleaseGroup, "quality": rdQualityModel(3), "languages": rdLanguageList(1), "customFormats": []any{}, "customFormatScore": 0,
			"indexerFlags": it.IndexerFlags, "downloadId": it.DownloadID, "rejections": []map[string]any{}}
		if len(it.Quality) > 0 && string(it.Quality) != "null" {
			row["quality"] = it.Quality
		}
		if len(it.Languages) > 0 && string(it.Languages) != "null" {
			row["languages"] = it.Languages
		}
		if m := s.findMovie(it.MovieID); m != nil {
			row["movie"] = s.movieJSON(m)
		} else {
			row["rejections"] = []map[string]any{{"reason": "Unknown Movie", "type": "permanent"}}
		}
		if reason, ok := s.rejected[it.Path]; ok {
			row["rejections"] = append(row["rejections"].([]map[string]any), map[string]any{"reason": reason, "type": "permanent"})
		}
		out = append(out, row)
	}
	s.writeJSON(w, out)
}

// ---- releases ----

// getReleases is GET /release?movieId=: a live search that hands out three
// releases (an approved usenet one, a torrent, a rejected one) and remembers
// them for the grab. Each carries download, info, comment and magnet links
// and an info hash that hold RadarrLeakMarker. An unknown movie answers 500
// (not seen on a real Radarr; Sonarr does the same).
func (s *Radarr) getReleases(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := strconv.Atoi(r.URL.Query().Get("movieId"))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	m := s.findMovie(id)
	if m == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"Movie not found"}`))
		return
	}
	if s.handed == nil {
		s.handed = map[string]bool{}
	}
	name := fmt.Sprintf("%s.%d", strings.ReplaceAll(m.Title, " ", "."), m.Year)
	mk := func(guid string, idx int, indexer, proto string, qid int2q, size int64, ageH float64, approved bool, rej []string, extra map[string]any) map[string]any {
		s.handed[fmt.Sprintf("%d|%s", idx, guid)] = true
		qm := rdQualityModel(qid.id)
		row := map[string]any{
			"id": 0, "guid": guid, "quality": qm, "qualityWeight": 8, "age": int(ageH / 24), "ageHours": ageH, "ageMinutes": ageH * 60, "size": size,
			"indexerId": idx, "indexer": indexer, "releaseGroup": "GRP", "releaseHash": "", "title": name + "." + qid.name + "-GRP", "sceneSource": false,
			"movieTitles": []string{m.Title}, "languages": rdLanguageList(1), "mappedMovieId": id, "approved": approved, "temporarilyRejected": false,
			"rejected": !approved, "tmdbId": m.TmdbID, "imdbId": 0, "rejections": rej, "publishDate": "2026-12-10T08:00:00Z",
			"commentUrl": "https://indexer.example.net/comments/" + RadarrLeakMarker, "downloadUrl": "https://indexer.example.net/getnzb/abc?" + "api" + "key=" + RadarrLeakMarker,
			"infoUrl": "https://indexer.example.net/details/" + RadarrLeakMarker, "downloadAllowed": true, "releaseWeight": 0, "customFormats": []any{},
			"customFormatScore": 10, "magnetUrl": nil, "infoHash": nil, "seeders": nil, "leechers": nil, "protocol": proto, "indexerFlags": []string{},
			"movieId": nil, "edition": "", "shouldOverride": nil, "downloadClientId": nil, "downloadClient": nil, "movieRequested": true,
		}
		for k, v := range extra {
			row[k] = v
		}
		return row
	}
	s.writeJSON(w, []map[string]any{
		mk(RadarrGUIDApproved, 1, "Indexer One", "usenet", int2q{3, "WEBDL-1080p"}, 2147483648, 5.5, true, []string{}, nil),
		mk(RadarrGUIDTorrent, 2, "Indexer Two", "torrent", int2q{3, "WEBDL-1080p"}, 1610612736, 30.25, true, []string{},
			map[string]any{"seeders": 42, "leechers": 3, "magnetUrl": "magnet:?xt=urn:btih:" + RadarrLeakMarker, "infoHash": RadarrLeakMarker, "downloadUrl": nil, "edition": "Extended"}),
		mk(RadarrGUIDRejected, 1, "Indexer One", "usenet", int2q{4, "HDTV-720p"}, 734003200, 2400, false,
			[]string{"Quality HDTV-720p is not wanted in profile", "Release is <b>older</b> than 2000 minutes"}, nil),
	})
}

// int2q is a quality id with the name used in a release title.
type int2q struct {
	id   int
	name string
}

// postRelease is POST /release {guid, indexerId}: it grabs only what a search
// handed out, and answers 404 otherwise (the cache has expired). The reply
// echoes the posted body.
func (s *Radarr) postRelease(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var body struct {
		GUID      string `json:"guid"`
		IndexerID int    `json:"indexerId"`
	}
	if err := json.Unmarshal(b, &body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if !s.handed[fmt.Sprintf("%d|%s", body.IndexerID, body.GUID)] {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Unable to find matching release"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// ---- queue, history and blocklist writes ----

func (s *Radarr) nextBlockID() int {
	n := 0
	for _, b := range s.blocked {
		n = max(n, b.ID)
	}
	return n + 1
}

// deleteQueueBulk is DELETE /queue/bulk {ids}. With blocklist=true each
// removed record that has a movie is also blocklisted.
func (s *Radarr) deleteQueueBulk(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b struct {
		IDs []int `json:"ids"`
	}
	if !rdBody(w, r, &b) {
		return
	}
	if len(b.IDs) == 0 {
		rdValidations(w, [][2]string{{"Ids", "At least one id is required"}})
		return
	}
	if r.URL.Query().Get("blocklist") == "true" {
		for _, q := range s.queue {
			if q.MovieID != nil && slices.Contains(b.IDs, q.ID) {
				s.blocked = append(s.blocked, rdBlock{ID: s.nextBlockID(), MovieID: *q.MovieID, Source: q.Title, Date: rdNewDate, Protocol: q.Protocol,
					Indexer: q.Indexer, Message: "Removed from the queue and blocklisted", QualityID: q.QualityID})
			}
		}
	}
	s.queue = slices.DeleteFunc(s.queue, func(q rdQueueItem) bool { return slices.Contains(b.IDs, q.ID) })
	s.writeJSON(w, map[string]any{})
}

// markFailed is POST /history/failed/{id}: the row gets a downloadFailed
// sibling and the release is blocklisted. An unknown id is 404.
func (s *Radarr) markFailed(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	i := slices.IndexFunc(s.history, func(h rdHistory) bool { return h.ID == id })
	if i < 0 {
		rdNotFound(w)
		return
	}
	h := s.history[i]
	next := 0
	for _, x := range s.history {
		next = max(next, x.ID)
	}
	s.history = append(s.history, rdHistory{ID: next + 1, MovieID: h.MovieID, Event: "downloadFailed", Date: rdNewDate, DownloadID: h.DownloadID,
		Source: h.Source, QualityID: h.QualityID, Data: map[string]any{"message": "Manually marked as failed"}})
	s.blocked = append(s.blocked, rdBlock{ID: s.nextBlockID(), MovieID: h.MovieID, Source: h.Source, Date: rdNewDate, Protocol: "usenet",
		Indexer: "Indexer One", Message: "Manually marked as failed", QualityID: h.QualityID})
	s.writeJSON(w, map[string]any{})
}

// deleteBlocklist is DELETE /blocklist/{id}; an unknown id is 404.
func (s *Radarr) deleteBlocklist(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	i := slices.IndexFunc(s.blocked, func(b rdBlock) bool { return b.ID == id })
	if i < 0 {
		rdNotFound(w)
		return
	}
	s.blocked = slices.Delete(s.blocked, i, i+1)
	s.writeJSON(w, map[string]any{})
}

// ---- rename preview ----

// getRename is GET /rename?movieId=: the movie's files whose name differs
// from the naming scheme (an empty list for any other movie).
func (s *Radarr) getRename(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := strconv.Atoi(r.URL.Query().Get("movieId"))
	if err != nil {
		rdValidations(w, [][2]string{{"MovieId", "movieId is required"}})
		return
	}
	out := []map[string]any{}
	for _, it := range s.renames[id] {
		out = append(out, map[string]any{"id": 0, "movieId": it.MovieID, "movieFileId": it.FileID, "existingPath": it.Existing, "newPath": it.New})
	}
	s.writeJSON(w, out)
}
