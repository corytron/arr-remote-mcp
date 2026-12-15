package fake

// Interactive search (research §9): GET /release runs a "live search" and
// returns ReleaseResource objects, URLs and guids included, as real Sonarr
// does. POST /release grabs only from what was handed out (Sonarr's own
// 30-minute cache) and answers 404 otherwise.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Secrets of the fixture releases. Release output must never contain them.
const (
	ReleaseGUIDApproved  = "guid-" + "approved-7f3a9c"
	ReleaseGUIDRejected  = "guid-" + "rejected-2b81de"
	ReleaseGUIDTorrent   = "guid-" + "torrent-90c4aa"
	ReleaseURLToken      = "apikey=" + "SECRETINDEXERKEY"
	ReleaseInfoHash      = "0123456789abcdef0123456789abcdef01234567"
	ReleaseDownloadURL   = "https://indexer-a.example.invalid/getnzb/abc?" + ReleaseURLToken
	ReleaseTorrentMagnet = "magnet:?xt=urn:btih:" + ReleaseInfoHash
)

// ReleaseSecrets lists every value a client must never see.
func ReleaseSecrets() []string {
	return []string{ReleaseGUIDApproved, ReleaseGUIDRejected, ReleaseGUIDTorrent, ReleaseURLToken, ReleaseInfoHash,
		ReleaseDownloadURL, ReleaseTorrentMagnet, "indexer-a.example.invalid", "details/abc", "comments/abc"}
}

type releaseState struct {
	handed map[string]bool // "indexerId|guid" handed out by GET /release
}

func (s *Server) registerReleases(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v3/release", s.getReleases)
	mux.HandleFunc("POST /api/v3/release", s.postRelease)
	mux.HandleFunc("GET /api/v3/episode/{id}", s.getEpisode)
}

// ExpireReleases forgets every handed-out release, as Sonarr's cache does
// after 30 minutes: a grab then answers 404.
func (s *Server) ExpireReleases() { s.Set(func(s *Server) { s.rel.handed = nil }) }

func (s *Server) getReleases(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	var season, first int
	var title string
	full := false
	if id, err := strconv.Atoi(q.Get("episodeId")); err == nil {
		e := s.findEpisode(id)
		if e == nil {
			releaseError(w) // real Sonarr: 500, not 404
			return
		}
		sr := s.findSeries(e.SeriesID)
		season, first, title = e.Season, e.Number, strings.ReplaceAll(sr.Title, " ", ".")
	} else if sid, err := strconv.Atoi(q.Get("seriesId")); err == nil && q.Get("seasonNumber") != "" {
		sr := s.findSeries(sid)
		n, _ := strconv.Atoi(q.Get("seasonNumber"))
		if sr == nil {
			releaseError(w)
			return
		}
		season, title, full = n, strings.ReplaceAll(sr.Title, " ", "."), true
	} else {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	name := fmt.Sprintf("%s.S%02d", title, season)
	eps := []int{first}
	if full {
		eps = []int{}
	} else {
		name += fmt.Sprintf("E%02d", first)
	}
	if s.rel.handed == nil {
		s.rel.handed = map[string]bool{}
	}
	mk := func(guid string, idx int, indexer, proto, qname string, size int64, ageH float64, approved bool, rej []string, extra map[string]any) map[string]any {
		s.rel.handed[fmt.Sprintf("%d|%s", idx, guid)] = true
		m := map[string]any{
			"id": 0, "guid": guid, "quality": map[string]any{"quality": map[string]any{"id": 3, "name": qname, "source": "web", "resolution": 1080},
				"revision": map[string]any{"version": 1, "real": 0, "isRepack": false}},
			"qualityWeight": 8, "age": int(ageH / 24), "ageHours": ageH, "ageMinutes": ageH * 60, "size": size, "indexerId": idx, "indexer": indexer,
			"releaseGroup": "GRP", "subGroup": nil, "releaseHash": "", "title": name + "." + qname + "-GRP", "fullSeason": full, "sceneSource": false,
			"seasonNumber": season, "seasonNumbers": []int{season}, "languages": []map[string]any{{"id": 1, "name": "English"}}, "languageWeight": 1,
			"airDate": nil, "seriesTitle": strings.ReplaceAll(title, ".", " "), "episodeNumbers": eps, "absoluteEpisodeNumbers": []int{},
			"mappedSeasonNumber": season, "mappedEpisodeNumbers": eps, "mappedAbsoluteEpisodeNumbers": []int{}, "mappedSeriesId": nil, "mappedEpisodeInfo": []any{},
			"approved": approved, "temporarilyRejected": false, "rejected": !approved, "tvdbId": 0, "tvRageId": 0, "imdbId": nil, "tmdbId": 0,
			"rejections": rej, "publishDate": "2026-12-10T08:00:00Z", "commentUrl": "https://indexer-a.example.invalid/comments/abc",
			"downloadUrl": ReleaseDownloadURL, "infoUrl": "https://indexer-a.example.invalid/details/abc", "episodeRequested": true,
			"downloadAllowed": true, "releaseWeight": 0, "customFormats": []any{}, "customFormatScore": 10, "sceneMapping": nil, "magnetUrl": nil,
			"infoHash": nil, "seeders": nil, "leechers": nil, "protocol": proto, "indexerFlags": 0, "isDaily": false, "isAbsoluteNumbering": false,
			"isPossibleSpecialEpisode": false, "special": false, "seriesId": nil, "episodeId": nil, "episodeIds": []int{}, "downloadClientId": nil,
			"downloadClient": nil, "shouldOverride": nil,
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	out := []map[string]any{
		mk(ReleaseGUIDApproved, 1, "Indexer One", "usenet", "WEBDL-1080p", 2147483648, 5.5, true, []string{}, nil),
		mk(ReleaseGUIDTorrent, 2, "Indexer Two", "torrent", "WEBDL-1080p", 1610612736, 30.25, true, []string{},
			map[string]any{"seeders": 42, "leechers": 3, "magnetUrl": ReleaseTorrentMagnet, "infoHash": ReleaseInfoHash, "downloadUrl": nil}),
		mk(ReleaseGUIDRejected, 1, "Indexer One", "usenet", "HDTV-720p", 734003200, 2400, false,
			[]string{"Quality HDTV-720p is not wanted in profile", "Release is <b>older</b> than 2000 minutes"}, nil),
	}
	s.writeJSON(w, out)
}

func (s *Server) postRelease(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := readAll(r)
	var body struct {
		GUID      string `json:"guid"`
		IndexerID int    `json:"indexerId"`
	}
	if err := json.Unmarshal(b, &body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	s.record(r, b)
	if !s.rel.handed[fmt.Sprintf("%d|%s", body.IndexerID, body.GUID)] {
		http.Error(w, `{"message":"Unable to find matching release"}`, http.StatusNotFound)
		return
	}
	// Real Sonarr returns the posted ReleaseResource unchanged.
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// releaseError is how GET /release answers an unknown id: the controller
// catches the ModelNotFoundException and returns 500 with its message.
func releaseError(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write([]byte(`{"message":"Episode or series not found"}`))
}

func (s *Server) getEpisode(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := strconv.Atoi(r.PathValue("id"))
	e := s.findEpisode(id)
	if e == nil {
		http.Error(w, `{"message":"NotFound"}`, http.StatusNotFound)
		return
	}
	s.writeJSON(w, map[string]any{"id": e.ID, "seriesId": e.SeriesID, "seasonNumber": e.Season, "episodeNumber": e.Number,
		"title": e.Title, "hasFile": e.HasFile, "monitored": true, "episodeFileId": 0})
}
