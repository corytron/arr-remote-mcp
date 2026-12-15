package fake

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
)

// History, blocklist and queue-removal endpoints for the release 2 queue
// writes (design §5.3). Shapes are those of a real Sonarr 5 (research §9);
// real Sonarr has no GET /history/{id} or GET /blocklist/{id}, so the fake
// has none either: one row is found through the paged list sorted by id.

// Ids of the seeded history and blocklist rows. They are not contiguous, and their dates do not follow id order (and tie), as on a real
// Sonarr, which sorts by date.
const (
	HistGrabbed  = 101 // a grabbed event for the importBlocked download
	HistImported = 105
	HistFailed   = 110
	HistGrabbed2 = 120
	BlockA       = 11
	BlockB       = 15
	BlockC       = 20
)

// DLUnreadablePrefix starts the download ids whose GET /manualimport
// answers 500, as Sonarr does when its folder scan fails.
const DLUnreadablePrefix = "DL_unreadable"

// LeakCanary is planted in every URL, guid and hash field of the seeded
// history and blocklist rows: no tool output may ever hold it.
const LeakCanary = "leak" + "-canary-" + "7f3a"

// queueWriteData is the fake's history and blocklist.
type queueWriteData struct {
	history   []historyRow
	blocklist []blockRow
}

type historyRow struct {
	ID, SeriesID, Season, Number int
	Event                        string
	Source, DownloadID, Date     string
	QualityID                    int
	Data                         map[string]any
}

type blockRow struct {
	ID, SeriesID, Season, Number int
	Source, Date, Indexer, Msg   string
}

func (s *Server) seedQueueWrites() {
	url := "https://indexer.example/get/" + LeakCanary + "?r=" + LeakCanary
	grab := func(group, size string) map[string]any {
		return map[string]any{"indexer": "Indexer Two", "nzbInfoUrl": url, "releaseGroup": group, "age": "1", "ageHours": "20.5",
			"ageMinutes": "1230", "publishedDate": "2026-12-13T08:00:00Z", "downloadClient": "Usenet client", "downloadClientName": "Grabber",
			"size": size, "downloadUrl": url, "guid": url, "tvdbId": "900001", "tvRageId": "0", "imdbId": nil, "protocol": "1",
			"customFormatScore": "10", "seriesMatchType": "Id", "releaseSource": "Rss", "indexerFlags": "0", "releaseType": "SingleEpisode"}
	}
	s.qw.history = []historyRow{
		{ID: HistGrabbed, SeriesID: 1, Season: 2, Number: 4, Event: "grabbed", Source: "The.Quiet.Harbor.S02E04.2160p.WEB-DL",
			DownloadID: DLBlocked, Date: "2026-12-14T08:00:00Z", QualityID: 18, Data: grab("EXAMPLE", "4294967296")},
		{ID: HistImported, SeriesID: 1, Season: 2, Number: 3, Event: "downloadFolderImported", Source: "The.Quiet.Harbor.S02E03.2160p.WEB-DL",
			DownloadID: "DL_old0001", Date: "2026-12-10T08:00:00Z", QualityID: 18, Data: map[string]any{
				"indexer": "Indexer Two", "droppedPath": "/downloads/complete/x/qh.s02e03.mkv", "importedPath": "/tv/The Quiet Harbor/Season 02/qh.s02e03.mkv",
				"downloadClient": "Usenet client", "downloadClientName": "Grabber", "guid": url, "downloadUrl": url}},
		{ID: HistFailed, SeriesID: 2, Season: 1, Number: 2, Event: "downloadFailed", Source: "Lanterns.of.Vell.S01E02.720p",
			DownloadID: DLFailed, Date: "2026-12-10T08:00:00Z", QualityID: 3, Data: map[string]any{
				"indexer": "Indexer One", "message": "Download failed: par2 repair failed <b>badly</b>", "guid": url, "downloadClient": "Usenet client",
				"downloadClientName": "Grabber", "protocol": "1"}},
		{ID: HistGrabbed2, SeriesID: 2, Season: 1, Number: 6, Event: "grabbed", Source: "Lanterns.of.Vell.S01E06.1080p.WEB-DL",
			DownloadID: DLDownloading, Date: "2026-12-14T09:00:00Z", QualityID: 3, Data: grab("OTHER", "2147483648")},
	}
	s.qw.blocklist = []blockRow{
		{ID: BlockA, SeriesID: 1, Season: 1, Number: 1, Source: "The.Quiet.Harbor.S01E01.720p.HDTV", Date: "2026-11-01T08:00:00Z", Indexer: "Indexer One",
			Msg: "Download failed: password protected"},
		{ID: BlockB, SeriesID: 2, Season: 1, Number: 3, Source: "Lanterns.of.Vell.S01E03.1080p.WEB-DL", Date: "2026-12-13T08:00:00Z", Indexer: "Indexer Two"},
		{ID: BlockC, SeriesID: 1, Season: 2, Number: 2, Source: "The.Quiet.Harbor.S02E02.2160p.WEB-DL", Date: "2026-11-01T08:00:00Z", Indexer: "Indexer Two",
			Msg: "Release was <i>marked</i> failed"},
	}
}

func (s *Server) registerQueueWrites(mux *http.ServeMux) {
	s.seedQueueWrites()
	mux.HandleFunc("DELETE /api/v3/queue/bulk", s.deleteQueueBulk)
	mux.HandleFunc("POST /api/v3/history/failed/{id}", s.markFailed)
	mux.HandleFunc("DELETE /api/v3/blocklist/{id}", s.deleteBlocklist)
}

// HasBlocklist reports whether a blocklist id is still there.
func (s *Server) HasBlocklist(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.qw.blocklist, func(b blockRow) bool { return b.ID == id })
}

// notFound answers as Sonarr does for an unknown id: 404 with a .NET stack
// trace in the description, which no tool may pass on.
func notFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": "NotFound", "description": "at NzbDrone.Core.Datastore.BasicRepository.Get (System.Int32 id) in /src/Core/Datastore/BasicRepository.cs:line 95"})
}

func (s *Server) deleteQueueBulk(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := readAll(r)
	s.record(r, b)
	var body struct {
		IDs []int `json:"ids"`
	}
	if json.Unmarshal(b, &body) != nil || len(body.IDs) == 0 {
		validation(w, "Ids", "At least one id is required")
		return
	}
	s.queue = slices.DeleteFunc(s.queue, func(q queueItem) bool { return slices.Contains(body.IDs, q.ID) })
	s.writeJSON(w, map[string]any{})
}

// historyEventTypes is Sonarr's EpisodeHistoryEventType, by number (the
// eventType query value; responses carry the name).
var historyEventTypes = []string{"unknown", "grabbed", "seriesFolderImported", "downloadFolderImported", "downloadFailed",
	"episodeFileDeleted", "episodeFileRenamed", "downloadIgnored"}

func quality(id int) map[string]any {
	return map[string]any{"quality": qualityByID[id], "revision": map[string]any{"version": 1, "real": 0, "isRepack": false}}
}

func (s *Server) seriesRef(id int) map[string]any {
	if sr := s.findSeries(id); sr != nil {
		return map[string]any{"id": sr.ID, "title": sr.Title, "tvdbId": sr.TvdbID, "path": sr.Path}
	}
	return nil
}

// historyRowRecords is the queue-write fixtures' history, filtered,
// unsorted and unpaged.
func (s *Server) historyRowRecords(r *http.Request) []map[string]any {
	q := r.URL.Query()
	rows := slices.Clone(s.qw.history)
	if v := q["eventType"]; len(v) > 0 {
		rows = slices.DeleteFunc(rows, func(h historyRow) bool {
			return !slices.ContainsFunc(v, func(t string) bool {
				n := atoiOr(t, -1)
				return n >= 0 && n < len(historyEventTypes) && h.Event == historyEventTypes[n]
			})
		})
	}
	if v := q.Get("downloadId"); v != "" {
		rows = slices.DeleteFunc(rows, func(h historyRow) bool { return h.DownloadID != v })
	}
	if v := q.Get("seriesIds"); v != "" {
		rows = slices.DeleteFunc(rows, func(h historyRow) bool { return strconv.Itoa(h.SeriesID) != v })
	}
	recs := []map[string]any{}
	for _, h := range rows {
		ep := s.episodeOf(h.SeriesID, h.Season, h.Number)
		m := map[string]any{"id": h.ID, "episodeId": ep, "seriesId": h.SeriesID, "sourceTitle": h.Source,
			"languages": []map[string]any{{"id": 1, "name": "English"}}, "quality": quality(h.QualityID), "customFormats": []any{},
			"customFormatScore": 0, "qualityCutoffNotMet": false, "date": h.Date, "downloadId": h.DownloadID, "eventType": h.Event, "data": h.Data}
		if q.Get("includeSeries") == "true" {
			m["series"] = s.seriesRef(h.SeriesID)
		}
		if e := s.findEpisode(ep); e != nil && q.Get("includeEpisode") == "true" {
			m["episode"] = episodeJSON(e)
		}
		if v := q.Get("episodeId"); v != "" && v != strconv.Itoa(ep) {
			continue
		}
		recs = append(recs, m)
	}
	return recs
}

func (s *Server) markFailed(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record(r, nil)
	id, _ := strconv.Atoi(r.PathValue("id"))
	if !slices.ContainsFunc(s.qw.history, func(h historyRow) bool { return h.ID == id }) {
		notFound(w)
		return
	}
	s.writeJSON(w, map[string]any{})
}

// blockRowRecords is the queue-write fixtures' blocklist, filtered,
// unsorted and unpaged.
func (s *Server) blockRowRecords(r *http.Request) []map[string]any {
	v := r.URL.Query().Get("seriesIds")
	recs := []map[string]any{}
	for _, b := range s.qw.blocklist {
		if v != "" && v != strconv.Itoa(b.SeriesID) {
			continue
		}
		m := map[string]any{"id": b.ID, "seriesId": b.SeriesID, "episodeIds": []int{s.episodeOf(b.SeriesID, b.Season, b.Number)},
			"sourceTitle": b.Source, "languages": []map[string]any{{"id": 1, "name": "English"}}, "quality": quality(3), "customFormats": []any{},
			"date": b.Date, "protocol": "usenet", "indexer": b.Indexer, "series": s.seriesRef(b.SeriesID),
			// Fields real Sonarr can also carry; no tool may pass them on.
			"torrentInfoHash": LeakCanary, "indexerFlags": 0}
		if b.Msg != "" {
			m["message"] = b.Msg
		}
		recs = append(recs, m)
	}
	return recs
}

func (s *Server) deleteBlocklist(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record(r, nil)
	id, _ := strconv.Atoi(r.PathValue("id"))
	i := slices.IndexFunc(s.qw.blocklist, func(b blockRow) bool { return b.ID == id })
	if i < 0 {
		notFound(w)
		return
	}
	s.qw.blocklist = slices.Delete(s.qw.blocklist, i, i+1)
	s.writeJSON(w, map[string]any{})
}

// DropHistory removes a history row, so a later POST /history/failed/{id}
// answers 404.
func (s *Server) DropHistory(id int) {
	s.qw.history = slices.DeleteFunc(s.qw.history, func(h historyRow) bool { return h.ID == id })
}
