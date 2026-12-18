package fake

import (
	"strconv"
	"time"
)

// ProwlarrLeakMarker sits in every field the client must never return: the
// indexers' and apps' `fields`, every URL that carries a key, the host rows
// of the stats, the history `url` and `host`, and every link of a search
// result. A test that marshals the client's output and finds it has found a
// leak. Built from parts so secret scanners stay quiet.
const ProwlarrLeakMarker = "LEAK" + "-MARKER-" + "do-not-return"

// pwIndexer is one made-up indexer.
type pwIndexer struct {
	ID       int
	Name     string
	Impl     string
	Protocol string // torrent, usenet
	Privacy  string // public, semiPrivate, private
	Enable   bool
	Priority int
	Tags     []int
	Cats     []int // top-level category ids it serves (5000 TV, 2000 Movies)
	// Failure, when set, makes the indexer have a status row.
	MostRecent, Initial, DisabledTill string
}

// pwApp is one made-up application link.
type pwApp struct {
	ID        int
	Name      string
	Impl      string
	SyncLevel string
	Enable    bool
}

// pwHistory is one history row.
type pwHistory struct {
	ID         int
	IndexerID  int
	Date       time.Time
	Event      string // releaseGrabbed, indexerQuery, indexerRss, indexerAuth
	Successful bool
	Data       map[string]any
}

// pwRelease is one search result.
type pwRelease struct {
	Title     string
	Size      int64
	AgeHours  float64
	Published string
	Seeders   *int
	Leechers  *int
	Cats      []string // top-level names
	IndexerID int
}

// pwCommand is a command that advances one step per read.
type pwCommand struct {
	ID     int
	Name   string
	Reads  int
	Status string
	Queued time.Time
}

var pwBase = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func pwInt(n int) *int { return &n }

func pwIndexers() []*pwIndexer {
	return []*pwIndexer{
		{ID: 1, Name: "Indexer One", Impl: "Cardigann", Protocol: "torrent", Privacy: "public", Enable: true, Priority: 25, Cats: []int{5000, 2000}},
		{ID: 2, Name: "Indexer Two", Impl: "Torznab", Protocol: "torrent", Privacy: "private", Enable: true, Priority: 25, Tags: []int{1}, Cats: []int{5000}},
		{ID: 3, Name: "Indexer Three", Impl: "Newznab", Protocol: "usenet", Privacy: "private", Enable: true, Priority: 10, Cats: []int{5000, 2000},
			MostRecent: "2026-12-17T11:40:00Z", Initial: "2026-12-17T09:10:00Z", DisabledTill: "2026-12-17T14:40:00Z"},
		{ID: 4, Name: "Indexer Four", Impl: "Newznab", Protocol: "usenet", Privacy: "semiPrivate", Enable: true, Priority: 30, Cats: []int{2000}},
		{ID: 5, Name: "Indexer Five", Impl: "Cardigann", Protocol: "torrent", Privacy: "public", Enable: false, Priority: 40, Cats: []int{5000}},
		{ID: 6, Name: "Indexer Six", Impl: "Newznab", Protocol: "usenet", Privacy: "private", Enable: true, Priority: 25, Cats: []int{5000, 2000}},
	}
}

func pwApps() []*pwApp {
	return []*pwApp{
		{ID: 1, Name: "Sonarr", Impl: "Sonarr", SyncLevel: "fullSync", Enable: true},
		{ID: 2, Name: "Radarr", Impl: "Radarr", SyncLevel: "fullSync", Enable: true},
	}
}

// pwStats are the seeded stats per indexer id: queries, grabs, rss, auth,
// failed queries, failed grabs, failed rss, failed auth, average ms, grab ms.
var pwStats = map[int][10]int{
	1: {120, 9, 300, 4, 3, 0, 1, 0, 410, 880},
	2: {95, 14, 280, 6, 0, 0, 0, 0, 290, 520},
	3: {40, 2, 90, 2, 31, 1, 12, 0, 1900, 3100},
	4: {60, 5, 150, 0, 2, 0, 0, 0, 640, 700},
	5: {0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	6: {77, 7, 210, 3, 1, 0, 0, 0, 530, 910},
}

func pwHistoryRows() []*pwHistory {
	type spec struct {
		idx   int
		event string
		ok    bool
		app   string
		extra map[string]any
	}
	specs := []spec{
		{1, "indexerQuery", true, "Sonarr", map[string]any{"query": "Show Alpha S01E01", "queryType": "tvsearch", "categories": "5030,5040", "queryResults": "12", "elapsedTime": "412", "cached": "False"}},
		{2, "indexerQuery", true, "Radarr", map[string]any{"query": "Movie Beta 2024", "queryType": "movie", "categories": "2040", "queryResults": "3", "elapsedTime": "287"}},
		{3, "indexerQuery", false, "Sonarr", map[string]any{"query": "Show Gamma", "queryType": "tvsearch", "categories": "5030", "queryResults": "0", "elapsedTime": "30001"}},
		{4, "indexerRss", true, "Radarr", map[string]any{"queryResults": "50", "elapsedTime": "602", "limit": "100"}},
		{6, "releaseGrabbed", true, "Sonarr", map[string]any{"grabTitle": "Show Alpha S01E01 1080p WEB-DL", "grabMethod": "Proxy"}},
		{1, "indexerRss", true, "Sonarr", map[string]any{"queryResults": "100", "elapsedTime": "388"}},
		{3, "indexerRss", false, "Sonarr", map[string]any{"queryResults": "0", "elapsedTime": "30002"}},
		{2, "releaseGrabbed", true, "Radarr", map[string]any{"grabTitle": "Movie Beta 2024 2160p BluRay", "grabMethod": "Proxy"}},
		{2, "indexerAuth", true, "Prowlarr", map[string]any{"elapsedTime": "215"}},
		{3, "indexerAuth", false, "Prowlarr", map[string]any{"elapsedTime": "5004"}},
		{6, "indexerQuery", true, "Radarr", map[string]any{"query": "Movie Delta", "queryType": "movie", "categories": "2000", "queryResults": "7", "elapsedTime": "512"}},
		{1, "indexerQuery", true, "Sonarr", map[string]any{"query": "Show Epsilon S02", "queryType": "tvsearch", "categories": "5030,5040", "queryResults": "21", "elapsedTime": "455"}},
	}
	out := make([]*pwHistory, 0, len(specs))
	for i, sp := range specs {
		id := len(specs) - i // newest first: highest id, latest date
		data := map[string]any{"source": sp.app, "host": "192.0.2.10 " + ProwlarrLeakMarker,
			"url": "https://prowlarr.example.net/" + strconv.Itoa(sp.idx) + "/api?" + "api" + "key=" + ProwlarrLeakMarker, "secretNote": ProwlarrLeakMarker}
		for k, v := range sp.extra {
			data[k] = v
		}
		out = append(out, &pwHistory{ID: id, IndexerID: sp.idx, Date: pwBase.Add(-time.Duration(i) * 7 * time.Minute),
			Event: sp.event, Successful: sp.ok, Data: data})
	}
	return out
}

func pwReleases() []pwRelease {
	return []pwRelease{
		{"Show Alpha S01E01 1080p WEB-DL", 1_500_000_000, 6, "2026-12-17T06:00:00Z", pwInt(52), pwInt(4), []string{"TV"}, 1},
		{"Show Alpha S01E01 2160p WEB-DL", 6_200_000_000, 9, "2026-12-17T03:00:00Z", pwInt(18), pwInt(2), []string{"TV"}, 2},
		{"Show Alpha S01 Complete 720p", 9_800_000_000, 120, "2026-12-12T12:00:00Z", nil, nil, []string{"TV"}, 3},
		{"Movie Beta 2024 1080p BluRay", 12_000_000_000, 48, "2026-12-15T12:00:00Z", pwInt(310), pwInt(9), []string{"Movies"}, 4},
		{"Show Alpha S01E01 720p HDTV", 700_000_000, 30, "2026-12-16T06:00:00Z", pwInt(7), pwInt(1), []string{"TV", "Other"}, 6},
	}
}
