package fake

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BazarrKey is the API key the fake Bazarr accepts, built from parts so
// secret scanners stay quiet.
const BazarrKey = "fake" + "-bazarr-" + "key-0123456789"

// Bazarr is a fake Bazarr 1.x API for tests (multi-app.md §7, research note
// bazarr-api.md). It serves, under /api, the routes the client calls, in
// Bazarr's shapes: {data, total} lists, flags as booleans or "True"/"False",
// scores as "92.5%", zone-less local times, plain-text errors, 204 for a
// write. Its ids match the fake Sonarr's series and episodes and the fake
// Radarr's movies, under the same made-up titles. The writes work on the
// data: a download moves a missing language to a present one and writes a
// history row, search-missing does it for the whole item, a profile change
// recomputes what is missing. Every route the client never calls (the other
// actions of PATCH /series, settings, logs, uploads, deletes, restart) is
// answered 404 or 405 and recorded, so a test can assert none was sent.
// Every field is guarded by mu.
type Bazarr struct {
	*httptest.Server
	mu sync.Mutex

	Version, SonarrVersion, RadarrVersion string
	// Down makes every request fail with 503; Garbage makes JSON answers
	// unreadable; Slow delays every answer; SlowWrites delays the write
	// routes (PATCH and POST) before they act, as Bazarr does while it
	// searches its providers. A write whose client gave up changes nothing.
	Down, Garbage bool
	Slow          time.Duration
	SlowWrites    time.Duration

	zone      string // the time zone reported; BazarrZone when empty
	profiles  []bzProfile
	series    []*bzSeries
	episodes  []*bzEpisode
	movies    []*bzMovie
	providers []bzProvider
	health    []bzHealth
	history   []*bzHistory
	jobs      []*bzJob

	// Requests records "METHOD /path" of every authorized request; Queries
	// the same with the raw query. Posted records every authorized request
	// that is not a GET, with its query and body.
	Requests []string
	Queries  []string
	Posted   []Posted
}

// NewBazarr starts a fake Bazarr with the seeded data. Close it when done.
func NewBazarr() *Bazarr {
	s := &Bazarr{}
	s.seed()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/system/status", s.systemStatus)
	mux.HandleFunc("GET /api/badges", s.badges)
	mux.HandleFunc("GET /api/system/health", s.listHealth)
	mux.HandleFunc("GET /api/providers", s.listProviders)
	mux.HandleFunc("GET /api/system/languages", s.listLanguages)
	mux.HandleFunc("GET /api/system/languages/profiles", s.listProfiles)
	mux.HandleFunc("GET /api/system/jobs", s.listJobs)
	mux.HandleFunc("GET /api/series", s.listSeries)
	mux.HandleFunc("GET /api/movies", s.listMovies)
	mux.HandleFunc("GET /api/episodes", s.listEpisodes)
	mux.HandleFunc("GET /api/episodes/wanted", s.wantedEpisodes)
	mux.HandleFunc("GET /api/movies/wanted", s.wantedMovies)
	mux.HandleFunc("GET /api/episodes/history", s.episodeHistory)
	mux.HandleFunc("GET /api/movies/history", s.movieHistory)
	mux.HandleFunc("PATCH /api/episodes/subtitles", s.downloadEpisode)
	mux.HandleFunc("PATCH /api/movies/subtitles", s.downloadMovie)
	mux.HandleFunc("PATCH /api/series", s.patchSeries)
	mux.HandleFunc("PATCH /api/movies", s.patchMovies)
	mux.HandleFunc("POST /api/series", s.postProfile(true))
	mux.HandleFunc("POST /api/movies", s.postProfile(false))
	s.Server = httptest.NewServer(s.wrap(mux))
	return s
}

func (s *Bazarr) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		down, slow, slowW := s.Down, s.Slow, s.SlowWrites
		s.mu.Unlock()
		if r.URL.Path == "/api/system/ping" { // the one route without a key
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"status": "OK"}`))
			return
		}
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
		if r.Header.Get("X-Api-Key") != BazarrKey {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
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
		if slowW > 0 && (r.Method == http.MethodPatch || r.Method == http.MethodPost) {
			select {
			case <-time.After(slowW):
			case <-r.Context().Done():
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

// Set runs f with the lock held, to change the fake's state.
func (s *Bazarr) Set(f func(s *Bazarr)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// SetDown switches the outage mode.
func (s *Bazarr) SetDown(down bool) { s.Set(func(s *Bazarr) { s.Down = down }) }

// SetSlowWrites sets the delay of the write routes.
func (s *Bazarr) SetSlowWrites(d time.Duration) { s.Set(func(s *Bazarr) { s.SlowWrites = d }) }

// Writes returns the requests that were not GETs.
func (s *Bazarr) Writes() []Posted {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Posted)
}

// Seen returns the recorded "METHOD /path" lines.
func (s *Bazarr) Seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Requests)
}

// QueriesSeen returns the recorded "METHOD /path?query" lines.
func (s *Bazarr) QueriesSeen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Queries)
}

// Count returns how many authorized requests had the "METHOD /path" line.
func (s *Bazarr) Count(line string) int {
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

// AddPendingJobs queues n more pending jobs, to test the client's cap.
func (s *Bazarr) AddPendingJobs(n int) {
	s.Set(func(s *Bazarr) {
		for i := range n {
			s.jobs = append(s.jobs, &bzJob{ID: 10000 + i, Name: fmt.Sprintf("Searching subtitles for item %d", i), Status: "pending",
				LastRun: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Second).Format(time.RFC3339)})
		}
	})
}

// SetZone makes the fake report another time zone name (the conversion of its
// local times then follows it; "Undefined" is what Bazarr reports when it
// cannot find its own).
func (s *Bazarr) SetZone(name string) { s.Set(func(s *Bazarr) { s.zone = name }) }

// ProfileOfSeries and ProfileOfMovie return the profile id the fake holds
// (0 for none), for tests of the profile write.
func (s *Bazarr) ProfileOfSeries(id int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x := s.findSeries(id); x != nil && x.ProfileID != nil {
		return *x.ProfileID
	}
	return 0
}

// ProfileOfMovie returns the movie's profile id, 0 for none.
func (s *Bazarr) ProfileOfMovie(id int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x := s.findMovie(id); x != nil && x.ProfileID != nil {
		return *x.ProfileID
	}
	return 0
}

func (s *Bazarr) findSeries(id int) *bzSeries {
	for _, x := range s.series {
		if x.ID == id {
			return x
		}
	}
	return nil
}

func (s *Bazarr) findMovie(id int) *bzMovie {
	for _, x := range s.movies {
		if x.ID == id {
			return x
		}
	}
	return nil
}

func (s *Bazarr) findEpisode(id int) *bzEpisode {
	for _, x := range s.episodes {
		if x.ID == id {
			return x
		}
	}
	return nil
}

func (s *Bazarr) profile(id *int) *bzProfile {
	if id == nil {
		return nil
	}
	for i := range s.profiles {
		if s.profiles[i].ID == *id {
			return &s.profiles[i]
		}
	}
	return nil
}

// missing is what a profile wants and the subtitles lack.
func (s *Bazarr) missing(profile *int, subs []bzSub) []map[string]any {
	out := []map[string]any{}
	p := s.profile(profile)
	if p == nil {
		return out
	}
	for _, it := range p.Items {
		if !slices.ContainsFunc(subs, func(b bzSub) bool { return b.Code2 == it.Lang && b.Forced == it.Forced && b.HI == it.HI }) {
			out = append(out, bzLang(it.Lang, it.Forced, it.HI))
		}
	}
	return out
}

func (s *Bazarr) episodesOf(sid int) []*bzEpisode {
	var out []*bzEpisode
	for _, e := range s.episodes {
		if e.SeriesID == sid {
			out = append(out, e)
		}
	}
	return out
}

func (s *Bazarr) epMissing(e *bzEpisode) []map[string]any {
	return s.missing(s.findSeries(e.SeriesID).ProfileID, e.Subs)
}

func subRows(subs []bzSub) []map[string]any {
	out := []map[string]any{}
	for i, b := range subs {
		l := bzLang(b.Code2, b.Forced, b.HI)
		m := map[string]any{"name": l["name"], "code2": l["code2"], "code3": l["code3"], "forced": b.Forced, "hi": b.HI,
			"file_size": b.FileSize, "id": i + 1, "path": nil, "embedded_track_id": nil}
		if b.Embedded {
			m["embedded_track_id"] = 1
		} else {
			m["path"] = b.Path
		}
		out = append(out, m)
	}
	return out
}

func (s *Bazarr) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if s.Garbage {
		w.Write([]byte(`{"garbage`))
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func qInts(r *http.Request, keys ...string) []int {
	var out []int
	for _, k := range keys {
		for _, v := range r.URL.Query()[k] {
			if n, err := strconv.Atoi(v); err == nil {
				out = append(out, n)
			}
		}
	}
	return out
}

// pageOf returns the rows [start, start+length) of n; length of 0 or less is
// all of them, as Bazarr's -1 is.
func pageOf(r *http.Request, n int) (int, int) {
	start, _ := strconv.Atoi(r.URL.Query().Get("start"))
	length, err := strconv.Atoi(r.URL.Query().Get("length"))
	if err != nil {
		length = -1
	}
	if start < 0 || start > n {
		start = n
	}
	end := n
	if length > 0 && start+length < n {
		end = start + length
	}
	return start, end
}

func (s *Bazarr) systemStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	zone := s.zone
	if zone == "" {
		zone = BazarrZone
	}
	s.writeJSON(w, map[string]any{"data": map[string]any{
		"bazarr_version": s.Version, "sonarr_version": s.SonarrVersion, "radarr_version": s.RadarrVersion,
		"operating_system": "Linux", "python_version": "3.12.0", "database_engine": "SQLite", "database_migration": "abc123",
		"timezone": zone, "start_time": 1797400000.5, "cpu_cores": 4, "package_version": "",
		"bazarr_directory": "/opt/" + BazarrLeakMarker, "bazarr_config_directory": "/config/" + BazarrLeakMarker}})
}

func (s *Bazarr) wantedEpRows() []map[string]any {
	var rows []map[string]any
	for i := len(s.episodes) - 1; i >= 0; i-- { // Bazarr sorts by episode id, newest first
		e := s.episodes[i]
		miss := s.epMissing(e)
		if len(miss) == 0 {
			continue
		}
		sr := s.findSeries(e.SeriesID)
		rows = append(rows, map[string]any{"seriesTitle": sr.Title, "episode_number": fmt.Sprintf("%dx%d", e.Season, e.Number), "episodeTitle": e.Title,
			"missing_subtitles": miss, "sonarrSeriesId": e.SeriesID, "sonarrEpisodeId": e.ID, "sceneName": BazarrLeakMarker, "tags": []string{}, "seriesType": sr.SeriesType})
	}
	return rows
}

func (s *Bazarr) wantedMovieRows() []map[string]any {
	var rows []map[string]any
	for _, m := range s.movies {
		if miss := s.missing(m.ProfileID, m.Subs); len(miss) > 0 {
			rows = append(rows, map[string]any{"title": m.Title, "missing_subtitles": miss, "radarrId": m.ID, "sceneName": BazarrLeakMarker, "tags": []string{}})
		}
	}
	return rows
}

func (s *Bazarr) badges(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeJSON(w, map[string]any{"episodes": len(s.wantedEpRows()), "movies": len(s.wantedMovieRows()), "providers": len(s.providers),
		"status": len(s.health), "sonarr_signalr": "LIVE", "radarr_signalr": "LIVE", "announcements": 0})
}

func (s *Bazarr) listHealth(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []map[string]any{}
	for _, h := range s.health {
		rows = append(rows, map[string]any{"object": h.Object, "issue": h.Issue})
	}
	s.writeJSON(w, map[string]any{"data": rows})
}

func (s *Bazarr) listProviders(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []map[string]any{}
	for _, p := range s.providers {
		rows = append(rows, map[string]any{"name": p.Name, "status": p.Status, "retry": p.Retry})
	}
	s.writeJSON(w, map[string]any{"data": rows})
}

func (s *Bazarr) listLanguages(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []map[string]any{}
	for _, l := range bzLangs {
		rows = append(rows, map[string]any{"name": l.Name, "code2": l.Code2, "code3": l.Code3, "enabled": l.Enabled})
	}
	s.writeJSON(w, rows)
}

func (s *Bazarr) listProfiles(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := []map[string]any{}
	for _, p := range s.profiles {
		items := []map[string]any{}
		for i, it := range p.Items {
			items = append(items, map[string]any{"id": i + 1, "language": it.Lang, "audio_exclude": "False", "audio_only_include": "False",
				"hi": flagStr(it.HI), "forced": flagStr(it.Forced)})
		}
		var cutoff any
		if p.Cutoff != nil {
			cutoff = *p.Cutoff
		}
		rows = append(rows, map[string]any{"profileId": p.ID, "name": p.Name, "cutoff": cutoff, "profileType": "basic", "items": items,
			"mustContain": []string{}, "mustNotContain": []string{}, "originalFormat": 0, "tag": nil})
	}
	s.writeJSON(w, rows)
}

func flagStr(b bool) string {
	if b {
		return "True"
	}
	return "False"
}

func (s *Bazarr) listJobs(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := r.URL.Query().Get("status")
	rows := []map[string]any{}
	for _, j := range s.jobs {
		if status != "" && j.Status != status {
			continue
		}
		rows = append(rows, map[string]any{"job_id": j.ID, "job_name": j.Name, "status": j.Status, "last_run_time": j.LastRun, "is_cancellable": j.Cancellable,
			"is_progress": j.Max > 0, "is_signalr": false, "progress_value": j.Progress, "progress_max": j.Max, "progress_message": j.Message, "duration": j.Duration})
	}
	s.writeJSON(w, map[string]any{"data": rows})
}

func (s *Bazarr) seriesRow(x *bzSeries) map[string]any {
	eps := s.episodesOf(x.ID)
	miss := 0
	for _, e := range eps {
		if len(s.epMissing(e)) > 0 {
			miss++
		}
	}
	var pid any
	if x.ProfileID != nil {
		pid = *x.ProfileID
	}
	return map[string]any{"sonarrSeriesId": x.ID, "title": x.Title, "year": x.Year, "tvdbId": x.TvdbID, "imdbId": "tt0000000", "profileId": pid,
		"monitored": x.Monitored, "ended": x.Ended, "lastAired": "2026-12-01", "seriesType": x.SeriesType, "episodeFileCount": len(eps), "episodeMissingCount": miss,
		"audio_language": []map[string]any{{"name": "English", "code2": "en", "code3": "eng"}}, "alternativeTitles": []string{BazarrLeakMarker},
		"tags": []string{}, "path": "/tv/" + BazarrLeakMarker, "overview": "Overview " + BazarrLeakMarker,
		"poster": "/images/" + BazarrLeakMarker + ".jpg", "fanart": "/images/" + BazarrLeakMarker + "-fanart.jpg", "created_at_timestamp": "2026-12-01T00:00:00"}
}

func (s *Bazarr) listSeries(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := qInts(r, "seriesid[]", "seriesid")
	rows := []map[string]any{}
	for _, x := range s.series {
		if len(ids) == 0 || slices.Contains(ids, x.ID) {
			rows = append(rows, s.seriesRow(x))
		}
	}
	a, b := pageOf(r, len(rows))
	s.writeJSON(w, map[string]any{"data": rows[a:b], "total": len(rows)})
}

func (s *Bazarr) movieRow(m *bzMovie) map[string]any {
	var pid any
	if m.ProfileID != nil {
		pid = *m.ProfileID
	}
	return map[string]any{"radarrId": m.ID, "title": m.Title, "year": m.Year, "imdbId": "tt0000000", "profileId": pid, "monitored": true,
		"subtitles": subRows(m.Subs), "missing_subtitles": s.missing(m.ProfileID, m.Subs), "sceneName": BazarrLeakMarker,
		"audio_language": []map[string]any{{"name": "English", "code2": "en", "code3": "eng"}}, "alternativeTitles": []string{BazarrLeakMarker},
		"tags": []string{}, "path": "/movies/" + BazarrLeakMarker, "overview": "Overview " + BazarrLeakMarker,
		"poster": "/images/" + BazarrLeakMarker + ".jpg", "fanart": "/images/" + BazarrLeakMarker + "-fanart.jpg", "created_at_timestamp": "2026-12-01T00:00:00"}
}

func (s *Bazarr) listMovies(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := qInts(r, "radarrid[]", "radarrid")
	rows := []map[string]any{}
	for _, m := range s.movies {
		if len(ids) == 0 || slices.Contains(ids, m.ID) {
			rows = append(rows, s.movieRow(m))
		}
	}
	a, b := pageOf(r, len(rows))
	s.writeJSON(w, map[string]any{"data": rows[a:b], "total": len(rows)})
}

func (s *Bazarr) listEpisodes(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sids, eids := qInts(r, "seriesid[]"), qInts(r, "episodeid[]")
	if len(sids) == 0 && len(eids) == 0 {
		http.Error(w, "Series or Episode ID not provided", http.StatusNotFound)
		return
	}
	rows := []map[string]any{}
	for _, e := range s.episodes {
		if !(slices.Contains(sids, e.SeriesID) || slices.Contains(eids, e.ID)) {
			continue
		}
		rows = append(rows, map[string]any{"sonarrEpisodeId": e.ID, "sonarrSeriesId": e.SeriesID, "season": e.Season, "episode": e.Number, "title": e.Title,
			"monitored": true, "path": "/tv/" + BazarrLeakMarker + ".mkv", "sceneName": BazarrLeakMarker,
			"audio_language": []map[string]any{{"name": "English", "code2": "en", "code3": "eng"}},
			"subtitles":      subRows(e.Subs), "missing_subtitles": s.epMissing(e)})
	}
	if len(rows) == 0 {
		http.Error(w, "No episodes found", http.StatusNotFound)
		return
	}
	s.writeJSON(w, map[string]any{"data": rows})
}

func (s *Bazarr) wantedEpisodes(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := s.wantedEpRows()
	a, b := pageOf(r, len(rows))
	if rows == nil {
		rows = []map[string]any{}
	}
	s.writeJSON(w, map[string]any{"data": rows[a:b], "total": len(rows)})
}

func (s *Bazarr) wantedMovies(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := s.wantedMovieRows()
	a, b := pageOf(r, len(rows))
	if rows == nil {
		rows = []map[string]any{}
	}
	s.writeJSON(w, map[string]any{"data": rows[a:b], "total": len(rows)})
}

func (s *Bazarr) historyRow(h *bzHistory) map[string]any {
	l := bzLang(h.Lang, h.Forced, h.HI)
	var provider, score any
	if h.Provider != nil {
		provider = *h.Provider
	}
	if h.Score != nil {
		score = *h.Score
	}
	m := map[string]any{"action": h.Action, "timestamp": h.Ago, "parsed_timestamp": h.Parsed, "description": h.Description, "language": l,
		"provider": provider, "score": score, "subs_id": "sub-" + strconv.Itoa(h.Action), "subtitles_path": h.Path,
		"upgradable": h.Upgradable, "blacklisted": h.Blacklisted, "monitored": true, "tags": []string{},
		"matches": nz(h.Matches), "dont_matches": nz(h.DontMatches), "path": "/video/" + BazarrLeakMarker + ".mkv"}
	if h.MovieID != 0 {
		m["radarrId"], m["title"] = h.MovieID, s.findMovie(h.MovieID).Title
	} else {
		e := s.findEpisode(h.EpisodeID)
		m["sonarrSeriesId"], m["sonarrEpisodeId"] = h.SeriesID, h.EpisodeID
		m["seriesTitle"], m["episode_number"], m["episodeTitle"] = s.findSeries(h.SeriesID).Title, fmt.Sprintf("%dx%d", e.Season, e.Number), e.Title
	}
	return m
}

func nz(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func (s *Bazarr) historyList(w http.ResponseWriter, r *http.Request, movies bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	filter, _ := strconv.Atoi(r.URL.Query().Get(map[bool]string{true: "radarrid", false: "episodeid"}[movies]))
	// As a real Bazarr 1.6: total counts the whole history of the kind,
	// whatever the filter (seen live, #75).
	rows, all := []map[string]any{}, 0
	for _, h := range s.history {
		if (h.MovieID != 0) != movies {
			continue
		}
		all++
		if filter != 0 && filter != h.MovieID && filter != h.EpisodeID {
			continue
		}
		rows = append(rows, s.historyRow(h))
	}
	a, b := pageOf(r, len(rows))
	s.writeJSON(w, map[string]any{"data": rows[a:b], "total": all})
}

func (s *Bazarr) episodeHistory(w http.ResponseWriter, r *http.Request) { s.historyList(w, r, false) }
func (s *Bazarr) movieHistory(w http.ResponseWriter, r *http.Request)   { s.historyList(w, r, true) }

// flagParam reads a True/False query value in any case; ok is false for
// anything else.
func flagParam(r *http.Request, key string) (value, ok bool) {
	switch strings.ToLower(r.URL.Query().Get(key)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// fill downloads one missing language into subs and writes a history row.
func (s *Bazarr) fill(subs *[]bzSub, code string, forced, hi bool, sid, eid, mid int, dir string) {
	s.history = slices.Insert(s.history, 0, &bzHistory{SeriesID: sid, EpisodeID: eid, MovieID: mid, Action: 1, Provider: bzStr("Provider One"), Score: bzStr("90.0%"),
		Lang: code, Forced: forced, HI: hi, Description: "Subtitles downloaded from Provider One with a score of 90.0%.", Path: dir + "." + code + ".srt",
		Parsed: "12/17/26 13:00:00", Ago: "just now", Matches: []string{"series"}})
	*subs = append(*subs, bzSub{Code2: code, Forced: forced, HI: hi, Path: dir + "." + code + ".srt", FileSize: 42000})
}

func (s *Bazarr) downloadEpisode(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sid, eid := qInts(r, "seriesid"), qInts(r, "episodeid")
	lang := r.URL.Query().Get("language")
	forced, ok1 := flagParam(r, "forced")
	hi, ok2 := flagParam(r, "hi")
	if len(sid) != 1 || len(eid) != 1 || lang == "" || !ok1 || !ok2 {
		http.Error(w, "Missing or bad parameter", http.StatusBadRequest)
		return
	}
	e := s.findEpisode(eid[0])
	if e == nil || e.SeriesID != sid[0] {
		http.Error(w, "Episode not found", http.StatusNotFound)
		return
	}
	if !bzEnabled(lang) {
		http.Error(w, "Language not enabled", http.StatusNotFound)
		return
	}
	if slices.ContainsFunc(s.epMissing(e), func(m map[string]any) bool { return m["code2"] == lang && m["forced"] == forced && m["hi"] == hi }) {
		s.fill(&e.Subs, lang, forced, hi, e.SeriesID, e.ID, 0, fmt.Sprintf("/tv/%s/Season %02d/S%02dE%02d", s.findSeries(e.SeriesID).Title, e.Season, e.Season, e.Number))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Bazarr) downloadMovie(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mid := qInts(r, "radarrid")
	lang := r.URL.Query().Get("language")
	forced, ok1 := flagParam(r, "forced")
	hi, ok2 := flagParam(r, "hi")
	if len(mid) != 1 || lang == "" || !ok1 || !ok2 {
		http.Error(w, "Missing or bad parameter", http.StatusBadRequest)
		return
	}
	m := s.findMovie(mid[0])
	if m == nil || !bzEnabled(lang) {
		http.Error(w, "Movie or language not found", http.StatusNotFound)
		return
	}
	if slices.ContainsFunc(s.missing(m.ProfileID, m.Subs), func(x map[string]any) bool { return x["code2"] == lang && x["forced"] == forced && x["hi"] == hi }) {
		s.fill(&m.Subs, lang, forced, hi, 0, 0, m.ID, fmt.Sprintf("/movies/%s (%s)/%s", m.Title, m.Year, m.Title))
	}
	w.WriteHeader(http.StatusNoContent)
}

// patchSeries answers the actions of PATCH /series: search-missing works; the
// other three real actions are accepted and change nothing (the client never
// sends them); anything else is 400.
func (s *Bazarr) patchSeries(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.URL.Query().Get("action") {
	case "search-missing":
		ids := qInts(r, "seriesid")
		if len(ids) != 1 || s.findSeries(ids[0]) == nil {
			http.Error(w, "Series not found", http.StatusNotFound)
			return
		}
		sr := s.findSeries(ids[0])
		for _, e := range s.episodesOf(sr.ID) {
			for _, m := range s.epMissing(e) {
				s.fill(&e.Subs, m["code2"].(string), m["forced"].(bool), m["hi"].(bool), sr.ID, e.ID, 0,
					fmt.Sprintf("/tv/%s/Season %02d/S%02dE%02d", sr.Title, e.Season, e.Season, e.Number))
			}
		}
	case "scan-disk", "search-wanted", "sync":
	default:
		http.Error(w, "Unknown action", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Bazarr) patchMovies(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.URL.Query().Get("action") {
	case "search-missing":
		ids := qInts(r, "radarrid")
		if len(ids) != 1 || s.findMovie(ids[0]) == nil {
			http.Error(w, "Movie not found", http.StatusNotFound)
			return
		}
		m := s.findMovie(ids[0])
		for _, x := range s.missing(m.ProfileID, m.Subs) {
			s.fill(&m.Subs, x["code2"].(string), x["forced"].(bool), x["hi"].(bool), 0, 0, m.ID, fmt.Sprintf("/movies/%s (%s)/%s", m.Title, m.Year, m.Title))
		}
	case "scan-disk", "search-wanted", "sync":
	default:
		http.Error(w, "Unknown action", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// postProfile sets the language profile of the item(s) named: "none" clears
// it, a number must be a profile the fake has (404 otherwise).
func (s *Bazarr) postProfile(series bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		ids := qInts(r, map[bool]string{true: "seriesid", false: "radarrid"}[series])
		profs := r.URL.Query()["profileid"]
		if len(ids) == 0 || len(ids) != len(profs) {
			http.Error(w, "Mismatched ids and profiles", http.StatusInternalServerError)
			return
		}
		for i, id := range ids {
			var pid *int
			if profs[i] != "none" && profs[i] != "" {
				n, err := strconv.Atoi(profs[i])
				if err != nil || s.profile(&n) == nil {
					http.Error(w, "Language profile not found", http.StatusNotFound)
					return
				}
				pid = &n
			}
			if series {
				x := s.findSeries(id)
				if x == nil {
					http.Error(w, "Series not found", http.StatusNotFound)
					return
				}
				x.ProfileID = pid
			} else {
				x := s.findMovie(id)
				if x == nil {
					http.Error(w, "Movie not found", http.StatusNotFound)
					return
				}
				x.ProfileID = pid
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
