package prowlarr

import (
	"encoding/json"
	"strconv"
)

// Health is one health check message.
type Health struct {
	Source  string `json:"source"`
	Type    string `json:"type"`
	Message string `json:"message"`
	WikiURL string `json:"wikiUrl"`
}

// Indexer is one configured indexer without its settings: no `fields`, no
// URLs, no definition name (multi-app.md §6, D13). The failure times come from
// GET /indexerstatus (and the row's own status), which lists only the
// indexers that have failed lately.
type Indexer struct {
	ID             int    `json:"id"`
	Name           string `json:"name"`
	Implementation string `json:"implementation"`
	Protocol       string `json:"protocol"` // torrent, usenet
	Privacy        string `json:"privacy"`  // public, semiPrivate, private
	Enable         bool   `json:"enable"`
	Priority       int    `json:"priority"`
	AppProfileID   int    `json:"appProfileId"`
	Tags           []int  `json:"tags"` // ids only
	// Failing is true when the indexer has a status row: it failed lately.
	Failing           bool   `json:"failing"`
	MostRecentFailure string `json:"mostRecentFailure,omitempty"`
	DisabledTill      string `json:"disabledTill,omitempty"`
}

// IndexerCounts is how many indexers are up, failing or disabled by hand. An
// indexer that is switched off counts as disabled even when it also failed.
type IndexerCounts struct {
	Total    int `json:"total"`
	Up       int `json:"up"`
	Failing  int `json:"failing"`
	Disabled int `json:"disabled"`
}

// SubCategory is a category under a top-level one.
type SubCategory struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Category is a top-level Newznab category with its children (two levels, as
// Prowlarr sends them).
type Category struct {
	ID            int           `json:"id"`
	Name          string        `json:"name"`
	SubCategories []SubCategory `json:"subCategories"`
}

// Capabilities is what an indexer can serve: search types, limits and
// categories. The parameter lists name the query parameters each search type
// accepts (q, season, ep, imdbId, ...).
type Capabilities struct {
	LimitsMax         int        `json:"limitsMax"`
	LimitsDefault     int        `json:"limitsDefault"`
	SupportsRawSearch bool       `json:"supportsRawSearch"`
	SearchParams      []string   `json:"searchParams"`
	TvSearchParams    []string   `json:"tvSearchParams"`
	MovieSearchParams []string   `json:"movieSearchParams"`
	MusicSearchParams []string   `json:"musicSearchParams"`
	BookSearchParams  []string   `json:"bookSearchParams"`
	Categories        []Category `json:"categories"`
}

// IndexerDetail is one indexer with its capabilities (GET /indexer/{id}).
// Nothing from its settings.
type IndexerDetail struct {
	Indexer
	SupportsRss        bool         `json:"supportsRss"`
	SupportsSearch     bool         `json:"supportsSearch"`
	SupportsPagination bool         `json:"supportsPagination"`
	Capabilities       Capabilities `json:"capabilities"`
}

// IndexerStat is one indexer's row of GET /indexerstats. Response times are
// milliseconds.
type IndexerStat struct {
	IndexerID               int    `json:"indexerId"`
	IndexerName             string `json:"indexerName"`
	AverageResponseTime     int    `json:"averageResponseTime"`
	AverageGrabResponseTime int    `json:"averageGrabResponseTime"`
	NumberOfQueries         int    `json:"numberOfQueries"`
	NumberOfGrabs           int    `json:"numberOfGrabs"`
	NumberOfRssQueries      int    `json:"numberOfRssQueries"`
	NumberOfAuthQueries     int    `json:"numberOfAuthQueries"`
	NumberOfFailedQueries   int    `json:"numberOfFailedQueries"`
	NumberOfFailedGrabs     int    `json:"numberOfFailedGrabs"`
	NumberOfFailedRss       int    `json:"numberOfFailedRssQueries"`
	NumberOfFailedAuth      int    `json:"numberOfFailedAuthQueries"`
}

// AppUsage is the split of use by calling app (the user agent: Sonarr,
// Radarr, Prowlarr, a browser). Untrusted text.
type AppUsage struct {
	UserAgent       string `json:"userAgent"`
	NumberOfQueries int    `json:"numberOfQueries"`
	NumberOfGrabs   int    `json:"numberOfGrabs"`
}

// IndexerStats is GET /indexerstats. The per-host rows (callers' addresses)
// are not declared, so they are never decoded.
type IndexerStats struct {
	Indexers   []IndexerStat `json:"indexers"`
	UserAgents []AppUsage    `json:"userAgents"`
}

// IndexerApp is an application Prowlarr syncs indexers to, without its
// settings: the kind (Sonarr, Radarr, ...) is its implementation.
type IndexerApp struct {
	ID             int    `json:"id"`
	Name           string `json:"name"`
	Implementation string `json:"implementation"`
	SyncLevel      string `json:"syncLevel"` // disabled, addOnly, fullSync
	Enable         bool   `json:"enable"`
	Tags           []int  `json:"tags"`
}

// Synced reports whether the app receives indexers: enabled, with a sync
// level other than disabled.
func (a IndexerApp) Synced() bool { return a.Enable && a.SyncLevel != "disabled" && a.SyncLevel != "" }

// Overview is what get_overview and get_health need from Prowlarr.
type Overview struct {
	Health     []Health      `json:"health"`
	Indexers   IndexerCounts `json:"indexers"`
	SyncedApps int           `json:"syncedApps"`
	TotalApps  int           `json:"totalApps"`
}

// HistoryData is the allowlisted part of a history row's free-form `data`
// object. Prowlarr sends every value as a string. Not here, on purpose: url
// and host (the URL carries a key, the host a caller's address) and every
// other key. Values of other JSON types are turned into text.
type HistoryData struct {
	Query        string `json:"query,omitempty"`
	QueryType    string `json:"queryType,omitempty"`
	Categories   string `json:"categories,omitempty"`
	Source       string `json:"source,omitempty"` // the calling app
	ElapsedTime  string `json:"elapsedTime,omitempty"`
	QueryResults string `json:"queryResults,omitempty"`
	GrabTitle    string `json:"grabTitle,omitempty"`
}

// UnmarshalJSON reads the allowlisted keys and drops the rest.
func (d *HistoryData) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		*d = HistoryData{} // null or not an object: no data
		return nil
	}
	text := func(k string) string {
		v, ok := raw[k]
		if !ok {
			return ""
		}
		var s string
		if json.Unmarshal(v, &s) == nil {
			return s
		}
		var n json.Number
		if json.Unmarshal(v, &n) == nil {
			return n.String()
		}
		if bv, err := strconv.ParseBool(string(v)); err == nil {
			return strconv.FormatBool(bv)
		}
		return ""
	}
	*d = HistoryData{Query: text("query"), QueryType: text("queryType"), Categories: text("categories"), Source: text("source"),
		ElapsedTime: text("elapsedTime"), QueryResults: text("queryResults"), GrabTitle: text("grabTitle")}
	return nil
}

// HistoryRecord is one history row. EventType is our name for it (grabbed,
// query, rss, auth, info), or Prowlarr's own when it is not one of those.
type HistoryRecord struct {
	ID         int         `json:"id"`
	IndexerID  int         `json:"indexerId"`
	Date       string      `json:"date"`
	EventType  string      `json:"eventType"`
	Successful bool        `json:"successful"`
	Data       HistoryData `json:"data"`
}

// HistoryPage is GET /history.
type HistoryPage struct {
	Page          int             `json:"page"`
	PageSize      int             `json:"pageSize"`
	SortKey       string          `json:"sortKey"`
	SortDirection string          `json:"sortDirection"`
	TotalRecords  int             `json:"totalRecords"`
	Records       []HistoryRecord `json:"records"`
}

// Command is a CommandResource (the body is not decoded).
type Command struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	CommandName string `json:"commandName"`
	Status      string `json:"status"`
	Result      string `json:"result"`
	Message     string `json:"message"`
	Queued      string `json:"queued"`
	Started     string `json:"started"`
	Ended       string `json:"ended"`
	Duration    string `json:"duration"`
	Trigger     string `json:"trigger"`
}

// Release is one search result without any link, guid, hash or id of the
// release: Prowlarr's downloadUrl and magnetUrl carry Prowlarr's own API key.
// Categories are the top-level names only.
type Release struct {
	Title       string   `json:"title"`
	Size        int64    `json:"size"`
	Age         int      `json:"age"` // days
	AgeHours    float64  `json:"ageHours"`
	PublishDate string   `json:"publishDate"`
	Seeders     *int     `json:"seeders,omitempty"` // torrents
	Leechers    *int     `json:"leechers,omitempty"`
	Categories  []string `json:"categories"`
	IndexerID   int      `json:"indexerId"`
	Indexer     string   `json:"indexer"`
	Protocol    string   `json:"protocol"`
}
