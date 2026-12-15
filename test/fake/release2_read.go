package fake

import (
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Release 2 read endpoints (design §5.2, research §9): calendar, wanted,
// history, episode files, blocklist and parse, in the shapes real Sonarr
// answers with (checked against a live instance, keys only).

// Marker is in every URL and guid the history fixtures carry. No tool
// output may contain it (D17).
const Marker = "LEAKMARK"

// HistDL is the download id of the seeded grab and import.
const HistDL = "DL_history0001"

type histEvent struct {
	ID, SeriesID, EpisodeID  int
	Type                     string
	Date, Source, DownloadID string
	QualityID                int
	Data                     map[string]string
}

type blockItem struct {
	ID, SeriesID int
	EpisodeIDs   []int
	Source       string
	QualityID    int
	Date         string
	Protocol     string
	Indexer      string
	Message      string
}

var historyTypeIDs = map[int]string{1: "grabbed", 2: "seriesFolderImported", 3: "downloadFolderImported", 4: "downloadFailed",
	5: "episodeFileDeleted", 6: "episodeFileRenamed", 7: "downloadIgnored"}

func (s *Server) registerRelease2Read(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v3/calendar", s.calendar)
	mux.HandleFunc("GET /api/v3/wanted/missing", func(w http.ResponseWriter, r *http.Request) { s.wanted(w, r, false) })
	mux.HandleFunc("GET /api/v3/wanted/cutoff", func(w http.ResponseWriter, r *http.Request) { s.wanted(w, r, true) })
	mux.HandleFunc("GET /api/v3/history", s.history)
	mux.HandleFunc("GET /api/v3/episodefile", s.episodeFiles)
	mux.HandleFunc("GET /api/v3/blocklist", s.blocklist)
	mux.HandleFunc("GET /api/v3/parse", s.parse)
	s.histEvents = []histEvent{
		{ID: 9001, SeriesID: 1, EpisodeID: s.episodeOf(1, 2, 4), Type: "grabbed", Date: "2026-12-07T03:00:00Z", DownloadID: HistDL,
			Source: "The.Quiet.Harbor.S02E04.2160p.WEB-DL-EXAMPLE", QualityID: 18, Data: map[string]string{
				"indexer": "Indexer One", "nzbInfoUrl": "https://indexer.example.net/details/" + Marker + "-info",
				"releaseGroup": "EXAMPLE", "age": "0", "ageHours": "2.5", "ageMinutes": "150", "publishedDate": "2026-12-07T00:30:00Z",
				"downloadClient": "ClientImpl", "downloadClientName": "Grabber", "size": "4294967296", "downloadUrl": "https://indexer.example.net/getnzb/" + Marker + "-download",
				"guid": "https://indexer.example.net/details/" + Marker + "-guid", "tvdbId": "900001", "tvRageId": "0", "protocol": "1",
				"customFormatScore": "10", "indexerFlags": "0", "releaseType": "singleEpisode", "releaseSource": "Rss", "seriesMatchType": "Id"}},
		{ID: 9002, SeriesID: 1, EpisodeID: s.episodeOf(1, 2, 4), Type: "downloadFolderImported", Date: "2026-12-07T04:00:00Z", DownloadID: HistDL,
			Source: "The.Quiet.Harbor.S02E04.2160p.WEB-DL-EXAMPLE", QualityID: 18, Data: map[string]string{
				"fileId": "5104", "droppedPath": "/downloads/complete/The.Quiet.Harbor.S02E04/qh.mkv",
				"importedPath": "/tv/The Quiet Harbor/Season 02/The Quiet Harbor - S02E04.mkv", "downloadClient": "ClientImpl",
				"downloadClientName": "Grabber", "releaseGroup": "EXAMPLE", "size": "4294967296", "customFormatScore": "10",
				"indexerFlags": "0", "releaseType": "singleEpisode"}},
		{ID: 9003, SeriesID: 1, EpisodeID: s.episodeOf(1, 2, 5), Type: "downloadFailed", Date: "2026-12-10T05:00:00Z", DownloadID: "DL_history0002",
			Source: "The.Quiet.Harbor.S02E05.1080p.WEB-DL-<b>BAD</b>", QualityID: 3, Data: map[string]string{
				"indexer": "Indexer Two", "message": "Download failed: par2 repair failed", "downloadClient": "ClientImpl",
				"downloadClientName": "Grabber", "releaseGroup": "BAD", "size": "1073741824", "protocol": "1",
				"nzbInfoUrl": "https://indexer.example.net/details/" + Marker + "-info2", "guid": "https://indexer.example.net/details/" + Marker + "-guid2",
				"downloadUrl": "https://indexer.example.net/getnzb/" + Marker + "-download2"}},
		{ID: 9004, SeriesID: 1, EpisodeID: s.episodeOf(1, 1, 1), Type: "episodeFileDeleted", Date: "2026-12-11T06:00:00Z",
			Source: "The.Quiet.Harbor.S01E01.720p", QualityID: 3, Data: map[string]string{"reason": "Upgrade", "mediaInfo": "ignored"}},
		{ID: 9005, SeriesID: 2, EpisodeID: s.episodeOf(2, 1, 2), Type: "episodeFileRenamed", Date: "2026-12-12T07:00:00Z",
			Source: "Lanterns.of.Vell.S01E02.720p", QualityID: 3, Data: map[string]string{
				"sourcePath": "/tv/Lanterns of Vell/Season 01/old.mkv", "path": "/tv/Lanterns of Vell/Season 01/new.mkv"}},
		{ID: 9006, SeriesID: 2, EpisodeID: s.episodeOf(2, 1, 3), Type: "downloadIgnored", Date: "2026-12-13T08:00:00Z", DownloadID: "DL_history0003",
			Source: "Lanterns.of.Vell.S01E03.1080p", QualityID: 3, Data: map[string]string{"message": "Ignored by hand", "downloadClient": "ClientImpl"}},
	}
	s.blocked = []blockItem{
		{ID: 7001, SeriesID: 1, EpisodeIDs: []int{s.episodeOf(1, 2, 5)}, Source: "The.Quiet.Harbor.S02E05.1080p.WEB-DL-BAD", QualityID: 3,
			Date: "2026-12-10T05:01:00Z", Protocol: "usenet", Indexer: "Indexer Two", Message: "Download failed: par2 repair failed"},
		{ID: 7002, SeriesID: 2, EpisodeIDs: []int{s.episodeOf(2, 1, 4), s.episodeOf(2, 1, 5)}, Source: "Lanterns.of.Vell.S01.1080p.BluRay-<i>X</i>", QualityID: 7,
			Date: "2026-12-12T09:00:00Z", Protocol: "torrent", Indexer: "Indexer One", Message: "Manually blocklisted"},
		{ID: 7003, SeriesID: 2, EpisodeIDs: []int{s.episodeOf(2, 1, 1)}, Source: "Lanterns.of.Vell.S01E01.720p", QualityID: 3,
			Date: "2026-11-01T09:00:00Z", Protocol: "usenet", Indexer: "Indexer One"},
	}
}

// ---- episodes with air dates, files and monitoring ----

func (s *Server) seriesOf(id int) *series { return s.findSeries(id) }

// airOf is an episode's air time: season 2 of series 1 airs weekly from
// 2026-11-16 (so one episode is "next airing" on 2026-12-21), series 3 daily
// from 2026-12-15, the rest long ago.
func (s *Server) airOf(e *episode) time.Time {
	switch {
	case e.SeriesID == 1 && e.Season == 2:
		return time.Date(2026, 11, 16, 2, 0, 0, 0, time.UTC).AddDate(0, 0, 7*(e.Number-1))
	case e.SeriesID == 3:
		return time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC).AddDate(0, 0, e.Number-1)
	}
	return time.Date(2024, 1, 1, 2, 0, 0, 0, time.UTC).AddDate(0, 0, 100*e.Season+7*(e.Number-1))
}

func (s *Server) monitoredOf(e *episode) bool {
	x := s.seriesOf(e.SeriesID)
	return x != nil && x.Monitored && !containsInt(x.Unmonitored, e.Season)
}

func containsInt(xs []int, v int) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

func fileIDOf(e *episode) int {
	if !e.HasFile {
		return 0
	}
	return 5000 + e.ID
}

// fileQuality: series 1 season 2's files are 1080p WEBRip below the cutoff
// for episodes 2 and 3; the rest are WEB-DL 1080p.
func fileQuality(e *episode) (id int, cutoffNotMet bool) {
	if e.SeriesID == 1 && e.Season == 2 {
		return 15, e.Number >= 2
	}
	return 3, false
}

// epJSON is /episode's record: the fixture episode plus its air time, file id
// and monitoring.
func (s *Server) epJSON(e *episode) map[string]any {
	m := episodeJSON(e)
	m["airDateUtc"] = s.airOf(e).Format(time.RFC3339)
	m["airDate"] = s.airOf(e).Format("2006-01-02")
	m["monitored"] = s.monitoredOf(e)
	m["episodeFileId"] = fileIDOf(e)
	m["tvdbId"], m["runtime"], m["overview"], m["unverifiedSceneNumbering"] = 0, 45, "An episode.", false
	return m
}

func (s *Server) fileJSON(e *episode) map[string]any {
	q, notMet := fileQuality(e)
	return map[string]any{"id": fileIDOf(e), "seriesId": e.SeriesID, "seasonNumber": e.Season,
		"relativePath": "Season " + pad2(e.Season) + "/Episode S" + pad2(e.Season) + "E" + pad2(e.Number) + ".mkv",
		"path":         "/tv/" + s.seriesOf(e.SeriesID).Title + "/Season " + pad2(e.Season) + "/secret-path.mkv",
		"size":         int64(1073741824 + e.Number), "dateAdded": "2026-11-01T10:00:00Z", "sceneName": "Scene.Name." + strconv.Itoa(e.Number),
		"releaseGroup": "EXAMPLE", "languages": []map[string]any{{"id": 1, "name": "English"}},
		"quality":       map[string]any{"quality": qualityByID[q], "revision": map[string]any{"version": 1, "real": 0, "isRepack": false}},
		"customFormats": []any{}, "customFormatScore": 10, "indexerFlags": 0, "releaseType": "singleEpisode",
		"mediaInfo":           map[string]any{"videoCodec": "x265", "audioCodec": "EAC3"},
		"qualityCutoffNotMet": notMet}
}

func pad2(n int) string { return strconv.Itoa(n/10) + strconv.Itoa(n%10) }

func (s *Server) seriesStub(id int) map[string]any {
	x := s.seriesOf(id)
	return map[string]any{"id": x.ID, "title": x.Title, "sortTitle": x.SortTitle, "status": x.Status, "year": x.Year, "tvdbId": x.TvdbID,
		"path": x.Path, "monitored": x.Monitored, "qualityProfileId": x.ProfileID, "genres": x.Genres, "tags": []int{}}
}

func (s *Server) fullEpisode(e *episode, series, file bool) map[string]any {
	m := s.epJSON(e)
	if series {
		m["series"] = s.seriesStub(e.SeriesID)
	}
	if file && e.HasFile {
		m["episodeFile"] = s.fileJSON(e)
	}
	return m
}

func qBool(r *http.Request, k string) bool { return r.URL.Query().Get(k) == "true" }

func (s *Server) calendar(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	start, e1 := time.Parse(time.RFC3339, q.Get("start"))
	end, e2 := time.Parse(time.RFC3339, q.Get("end"))
	if e1 != nil || e2 != nil {
		start, end = time.Now(), time.Now().AddDate(0, 0, 7)
	}
	unmon := qBool(r, "unmonitored")
	out := []map[string]any{}
	for _, e := range s.episodes {
		t := s.airOf(e)
		if t.Before(start) || t.After(end) || (!unmon && !s.monitoredOf(e)) {
			continue
		}
		out = append(out, s.fullEpisode(e, qBool(r, "includeSeries"), qBool(r, "includeEpisodeFile")))
	}
	s.writeJSON(w, out)
}

func (s *Server) wanted(w http.ResponseWriter, r *http.Request, cutoff bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	var list []*episode
	for _, e := range s.episodes {
		if !s.monitoredOf(e) || !e.Aired {
			continue
		}
		if cutoff {
			if _, notMet := fileQuality(e); e.HasFile && notMet {
				list = append(list, e)
			}
		} else if !e.HasFile {
			list = append(list, e)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return s.airOf(list[i]).After(s.airOf(list[j])) })
	page, size := atoiOr(q.Get("page"), 1), atoiOr(q.Get("pageSize"), 10)
	recs := []map[string]any{}
	for i := (page - 1) * size; i < len(list) && i < page*size; i++ {
		m := s.fullEpisode(list[i], qBool(r, "includeSeries"), qBool(r, "includeEpisodeFile"))
		if cutoff {
			m["lastSearchTime"] = "2026-12-13T12:00:00Z"
		}
		recs = append(recs, m)
	}
	s.writeJSON(w, map[string]any{"page": page, "pageSize": size, "sortKey": "episodes.airDateUtc", "sortDirection": "descending",
		"totalRecords": len(list), "records": recs})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	var list []histEvent
	for _, h := range s.histEvents {
		if v := q.Get("seriesIds"); v != "" && v != strconv.Itoa(h.SeriesID) {
			continue
		}
		if v := q.Get("episodeId"); v != "" && v != strconv.Itoa(h.EpisodeID) {
			continue
		}
		if v := q.Get("downloadId"); v != "" && v != h.DownloadID {
			continue
		}
		if v := q.Get("eventType"); v != "" && historyTypeIDs[atoiOr(v, -1)] != h.Type {
			continue
		}
		list = append(list, h)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Date > list[j].Date })
	page, size := atoiOr(q.Get("page"), 1), atoiOr(q.Get("pageSize"), 10)
	recs := []map[string]any{}
	for i := (page - 1) * size; i < len(list) && i < page*size; i++ {
		h := list[i]
		data := map[string]any{}
		for k, v := range h.Data {
			data[k] = v
		}
		m := map[string]any{"id": h.ID, "episodeId": h.EpisodeID, "seriesId": h.SeriesID, "sourceTitle": h.Source,
			"languages":     []map[string]any{{"id": 1, "name": "English"}},
			"quality":       map[string]any{"quality": qualityByID[h.QualityID], "revision": map[string]any{"version": 1, "real": 0, "isRepack": false}},
			"customFormats": []any{}, "customFormatScore": 0, "qualityCutoffNotMet": false, "date": h.Date, "downloadId": h.DownloadID,
			"eventType": h.Type, "data": data}
		if qBool(r, "includeEpisode") {
			m["episode"] = s.epJSON(s.findEpisode(h.EpisodeID))
		}
		if qBool(r, "includeSeries") {
			m["series"] = s.seriesStub(h.SeriesID)
		}
		recs = append(recs, m)
	}
	s.writeJSON(w, map[string]any{"page": page, "pageSize": size, "sortKey": "date", "sortDirection": "descending",
		"totalRecords": len(list), "records": recs})
}

func (s *Server) episodeFiles(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sid, err := strconv.Atoi(r.URL.Query().Get("seriesId"))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, e := range s.episodes {
		if e.SeriesID == sid && e.HasFile {
			out = append(out, s.fileJSON(e))
		}
	}
	s.writeJSON(w, out)
}

func (s *Server) blocklist(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := r.URL.Query()
	var list []blockItem
	for _, b := range s.blocked {
		if v := q.Get("seriesIds"); v != "" && v != strconv.Itoa(b.SeriesID) {
			continue
		}
		list = append(list, b)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Date > list[j].Date })
	page, size := atoiOr(q.Get("page"), 1), atoiOr(q.Get("pageSize"), 10)
	recs := []map[string]any{}
	for i := (page - 1) * size; i < len(list) && i < page*size; i++ {
		b := list[i]
		recs = append(recs, map[string]any{"id": b.ID, "seriesId": b.SeriesID, "episodeIds": b.EpisodeIDs, "sourceTitle": b.Source,
			"languages":     []map[string]any{{"id": 1, "name": "English"}},
			"quality":       map[string]any{"quality": qualityByID[b.QualityID], "revision": map[string]any{"version": 1, "real": 0, "isRepack": false}},
			"customFormats": []any{}, "date": b.Date, "protocol": b.Protocol, "indexer": b.Indexer, "message": b.Message,
			"series": s.seriesStub(b.SeriesID)})
	}
	s.writeJSON(w, map[string]any{"page": page, "pageSize": size, "sortKey": "date", "sortDirection": "descending",
		"totalRecords": len(list), "records": recs})
}

var parseRE = regexp.MustCompile(`(?i)\bS(\d+)E(\d+)\b`)

func (s *Server) parse(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	title := r.URL.Query().Get("title")
	m := parseRE.FindStringSubmatch(title)
	if m == nil {
		unk := []map[string]any{{"id": 0, "name": "Unknown"}}
		info := map[string]any{"releaseTitle": title, "seriesTitle": title,
			"quality":       map[string]any{"quality": map[string]any{"id": 0, "name": "Unknown", "source": "unknown", "resolution": 0}, "revision": map[string]any{"version": 1, "real": 0, "isRepack": false}},
			"seasonNumbers": []int{}, "seasonNumber": -1, "episodeNumbers": []int{}, "absoluteEpisodeNumbers": []int{},
			"specialAbsoluteEpisodeNumbers": []int{}, "languages": unk, "fullSeason": true, "special": false, "releaseGroup": "",
			"releaseType": "seasonPack"}
		s.writeJSON(w, map[string]any{"title": title, "parsedEpisodeInfo": info, "episodes": []any{}, "languages": unk, "customFormats": []any{}, "customFormatScore": 0})
		return
	}
	season, num := atoiOr(m[1], 0), atoiOr(m[2], 0)
	q := 3
	switch {
	case strings.Contains(title, "2160p"):
		q = 18
	case strings.Contains(title, "720p"):
		q = 1
	}
	group := ""
	if i := strings.LastIndex(title, "-"); i >= 0 {
		group = title[i+1:]
	}
	lang := []map[string]any{{"id": 1, "name": "English"}}
	info := map[string]any{"releaseTitle": title, "seriesTitle": strings.ReplaceAll(title[:strings.Index(strings.ToUpper(title), strings.ToUpper(m[0]))], ".", " "),
		"quality":       map[string]any{"quality": qualityByID[q], "revision": map[string]any{"version": 1, "real": 0, "isRepack": false}},
		"seasonNumbers": []int{season}, "seasonNumber": season, "episodeNumbers": []int{num}, "absoluteEpisodeNumbers": []int{},
		"specialAbsoluteEpisodeNumbers": []int{}, "languages": lang, "fullSeason": false, "isPartialSeason": false, "isMultiSeason": false,
		"isSeasonExtra": false, "isSplitEpisode": false, "isMiniSeries": false, "special": season == 0, "releaseGroup": group,
		"releaseHash": "", "seasonPart": 0, "releaseTokens": "", "isDaily": false, "isAbsoluteNumbering": false, "releaseType": "singleEpisode"}
	out := map[string]any{"title": title, "parsedEpisodeInfo": info, "episodes": []any{}, "languages": lang, "customFormats": []any{}, "customFormatScore": 0}
	dotted := strings.ToLower(title)
	for _, x := range s.series {
		if strings.HasPrefix(dotted, strings.ToLower(strings.ReplaceAll(x.Title, " ", "."))+".") {
			out["series"] = s.seriesJSON(x)
			eps := []map[string]any{}
			for _, e := range s.episodes {
				if e.SeriesID == x.ID && e.Season == season && e.Number == num {
					eps = append(eps, s.epJSON(e))
				}
			}
			out["episodes"] = eps
		}
	}
	s.writeJSON(w, out)
}
