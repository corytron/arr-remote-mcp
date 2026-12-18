package prowlarr

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Read endpoints (research §1, §7, §8, §10, §11; multi-app.md §5.2, §6).
// Each is one GET. No method here sends a POST, PUT or DELETE.

// Limits of paged reads and searches.
const (
	// DefaultPageSize is the page size of a History query that names none.
	DefaultPageSize = 50
	// MaxPageSize is the most records one page of history asks for.
	MaxPageSize = 500
	// MaxIndexerIDs is the most indexers one search or bulk change names.
	MaxIndexerIDs = 100
	// MaxStatsDays is the longest window of IndexerStats.
	MaxStatsDays = 3650
)

// Health is GET /health.
func (c *Client) Health(ctx context.Context) ([]Health, error) {
	var out []Health
	err := c.get(ctx, "/health", nil, &out)
	return out, err
}

// Commands is GET /command (recent and running commands).
func (c *Client) Commands(ctx context.Context) ([]Command, error) {
	var out []Command
	err := c.get(ctx, "/command", nil, &out)
	return out, err
}

// CommandByID is GET /command/{id}.
func (c *Client) CommandByID(ctx context.Context, id int) (Command, error) {
	var out Command
	err := c.get(ctx, "/command/"+strconv.Itoa(id), nil, &out)
	return out, err
}

// statusWire is the failure record of GET /indexerstatus, and the status
// embedded in an indexer row.
type statusWire struct {
	IndexerID         int    `json:"indexerId"`
	DisabledTill      string `json:"disabledTill"`
	MostRecentFailure string `json:"mostRecentFailure"`
}

// indexerWire is what is read of an indexer row. Everything else in it
// (fields, indexerUrls, legacyUrls, definitionName, infoLink, description,
// tags' values) is never declared, so it is never decoded.
type indexerWire struct {
	Indexer
	Status             *statusWire  `json:"status"`
	SupportsRss        bool         `json:"supportsRss"`
	SupportsSearch     bool         `json:"supportsSearch"`
	SupportsPagination bool         `json:"supportsPagination"`
	Capabilities       Capabilities `json:"capabilities"`
}

// apply puts a failure record on the indexer.
func (ix *Indexer) apply(s *statusWire) {
	if s == nil {
		return
	}
	ix.Failing = true
	ix.MostRecentFailure, ix.DisabledTill = s.MostRecentFailure, s.DisabledTill
}

// Indexers is GET /indexer joined with GET /indexerstatus: the fixed list of
// fields of each configured indexer, with the failure times of the ones that
// have failed. Settings (`fields`) and URLs are not decoded.
func (c *Client) Indexers(ctx context.Context) ([]Indexer, error) {
	var rows []indexerWire
	if err := c.getCached(ctx, CacheProviders, "/indexer", nil, &rows); err != nil {
		return nil, err
	}
	var st []statusWire
	if err := c.getCached(ctx, CacheProviders, "/indexerstatus", nil, &st); err != nil {
		return nil, err
	}
	out := make([]Indexer, 0, len(rows))
	for _, r := range rows {
		ix := r.Indexer
		ix.apply(r.Status)
		if i := slices.IndexFunc(st, func(s statusWire) bool { return s.IndexerID == ix.ID }); i >= 0 {
			ix.apply(&st[i])
		}
		if ix.Tags == nil {
			ix.Tags = []int{}
		}
		out = append(out, ix)
	}
	return out, nil
}

// IndexerByID is GET /indexer/{id} with the indexer's capabilities and
// categories, and its failure times from GET /indexerstatus. Nothing from its
// settings. An unknown id is KindNotFound.
func (c *Client) IndexerByID(ctx context.Context, id int) (IndexerDetail, error) {
	if id <= 0 {
		return IndexerDetail{}, errors.New("prowlarr: indexer id must be positive")
	}
	var w indexerWire
	if err := c.get(ctx, "/indexer/"+strconv.Itoa(id), nil, &w); err != nil {
		return IndexerDetail{}, err
	}
	var st []statusWire
	if err := c.getCached(ctx, CacheProviders, "/indexerstatus", nil, &st); err != nil {
		return IndexerDetail{}, err
	}
	d := IndexerDetail{Indexer: w.Indexer, SupportsRss: w.SupportsRss, SupportsSearch: w.SupportsSearch,
		SupportsPagination: w.SupportsPagination, Capabilities: w.Capabilities}
	d.apply(w.Status)
	if i := slices.IndexFunc(st, func(s statusWire) bool { return s.IndexerID == id }); i >= 0 {
		d.apply(&st[i])
	}
	if d.Tags == nil {
		d.Tags = []int{}
	}
	return d, nil
}

// IndexerCounts counts the indexers that are up, failing and disabled.
func (c *Client) IndexerCounts(ctx context.Context) (IndexerCounts, error) {
	list, err := c.Indexers(ctx)
	if err != nil {
		return IndexerCounts{}, err
	}
	return CountIndexers(list), nil
}

// CountIndexers counts a list: a switched-off indexer is disabled, an enabled
// one with a failure record is failing, the rest are up.
func CountIndexers(list []Indexer) IndexerCounts {
	n := IndexerCounts{Total: len(list)}
	for _, ix := range list {
		switch {
		case !ix.Enable:
			n.Disabled++
		case ix.Failing:
			n.Failing++
		default:
			n.Up++
		}
	}
	return n
}

// IndexerStats is GET /indexerstats for the last days days (0: everything
// Prowlarr has). The per-host rows are not decoded.
func (c *Client) IndexerStats(ctx context.Context, days int) (IndexerStats, error) {
	if days < 0 {
		return IndexerStats{}, errors.New("prowlarr: days must not be negative")
	}
	var q url.Values
	if days > 0 {
		days = min(days, MaxStatsDays)
		end := c.now().UTC()
		q = url.Values{"startDate": {end.AddDate(0, 0, -days).Format(time.RFC3339)}, "endDate": {end.Format(time.RFC3339)}}
	}
	var out IndexerStats
	if err := c.get(ctx, "/indexerstats", q, &out); err != nil {
		return IndexerStats{}, err
	}
	if out.Indexers == nil {
		out.Indexers = []IndexerStat{}
	}
	if out.UserAgents == nil {
		out.UserAgents = []AppUsage{}
	}
	return out, nil
}

// IndexerApps is GET /applications: name, kind, sync level and enabled flag
// of each app Prowlarr syncs to. Settings (`fields`, with the app's address
// and key) are not decoded.
func (c *Client) IndexerApps(ctx context.Context) ([]IndexerApp, error) {
	var out []IndexerApp
	if err := c.getCached(ctx, CacheProviders, "/applications", nil, &out); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Tags == nil {
			out[i].Tags = []int{}
		}
	}
	return out, nil
}

// Overview reads health, the indexer counts and the number of synced apps
// for get_health and get_overview.
func (c *Client) Overview(ctx context.Context) (Overview, error) {
	var o Overview
	var err error
	if o.Health, err = c.Health(ctx); err != nil {
		return Overview{}, err
	}
	if o.Indexers, err = c.IndexerCounts(ctx); err != nil {
		return Overview{}, err
	}
	apps, err := c.IndexerApps(ctx)
	if err != nil {
		return Overview{}, err
	}
	o.TotalApps = len(apps)
	for _, a := range apps {
		if a.Synced() {
			o.SyncedApps++
		}
	}
	return o, nil
}

// IndexerIDFromSyncedURL returns the Prowlarr indexer id in the address of an
// indexer that Prowlarr synced to Sonarr or Radarr (research §10): the last
// path segment, as in "http://host:9696/3/" or ".../3/api". It returns only
// that number; a query string or fragment, and everything before the path, is
// dropped without being kept.
func IndexerIDFromSyncedURL(addr string) (int, bool) {
	s := strings.TrimSpace(addr)
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimRight(s, "/")
	if strings.HasSuffix(strings.ToLower(s), "/api") {
		s = strings.TrimRight(s[:len(s)-len("/api")], "/")
	}
	i := strings.LastIndex(s, "/")
	if i < 0 {
		return 0, false
	}
	seg := s[i+1:]
	if seg == "" || len(seg) > 9 {
		return 0, false
	}
	for _, r := range seg {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(seg)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// historyEvents are the numbers Prowlarr's history filter takes for each of
// our event names. The answer has the enum name (releaseGrabbed,
// indexerQuery, indexerRss, indexerAuth, indexerInfo); the filter takes only
// the number (research §10: a name is a 400).
type historyEvent struct {
	Name, Wire string
	ID         int
}

var historyEvents = []historyEvent{
	{"grabbed", "releaseGrabbed", 1}, {"query", "indexerQuery", 2}, {"rss", "indexerRss", 3}, {"auth", "indexerAuth", 4},
}

// HistoryEventNames lists the event names History accepts.
func HistoryEventNames() []string {
	out := make([]string, len(historyEvents))
	for i, e := range historyEvents {
		out[i] = e.Name
	}
	return out
}

// HistoryQuery filters GET /history; zero fields are left out. EventType is
// one of HistoryEventNames; the client sends its number. Page is 1-based
// (0 is 1); Size is clamped to MaxPageSize (0 is DefaultPageSize).
type HistoryQuery struct {
	IndexerID  int
	EventType  string
	FailedOnly bool
	Page, Size int
}

// History is one page of GET /history, newest first. An unknown event name is
// an error, not an ignored filter.
func (c *Client) History(ctx context.Context, f HistoryQuery) (HistoryPage, error) {
	page, size := max(f.Page, 1), min(f.Size, MaxPageSize)
	if size < 1 {
		size = DefaultPageSize
	}
	q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(size)}, "sortKey": {"date"}, "sortDirection": {"descending"}}
	if f.IndexerID > 0 {
		q.Set("indexerIds", strconv.Itoa(f.IndexerID))
	}
	if f.EventType != "" {
		i := slices.IndexFunc(historyEvents, func(e historyEvent) bool { return e.Name == f.EventType })
		if i < 0 {
			return HistoryPage{}, errors.New("prowlarr: unknown history event type " + strconv.Quote(f.EventType))
		}
		q.Set("eventType", strconv.Itoa(historyEvents[i].ID))
	}
	if f.FailedOnly {
		q.Set("successful", "false")
	}
	var out HistoryPage
	if err := c.get(ctx, "/history", q, &out); err != nil {
		return HistoryPage{}, err
	}
	for i := range out.Records {
		r := &out.Records[i]
		if j := slices.IndexFunc(historyEvents, func(e historyEvent) bool { return e.Wire == r.EventType }); j >= 0 {
			r.EventType = historyEvents[j].Name
		} else if r.EventType == "indexerInfo" {
			r.EventType = "info"
		}
	}
	if out.Records == nil {
		out.Records = []HistoryRecord{}
	}
	return out, nil
}
