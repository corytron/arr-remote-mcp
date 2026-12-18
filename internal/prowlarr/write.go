package prowlarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// The only calls here that are not plain reads (multi-app.md §5.3, §6):
// POST /command with an allowlisted name, GET /search (it queries outside
// indexers, so it has its own timeout and is never retried), and the bulk
// editor PUT /indexer/bulk with ids and the enable flag only. Never called:
// PUT or DELETE /indexer/{id}, a POST or DELETE of an indexer, application,
// proxy, notification or download client, POST /search or /search/bulk (they
// grab), host config, backups, restart, shutdown, updates, log files.

// AllowedCommands are the command names POST /command accepts.
var AllowedCommands = map[string]bool{
	"ApplicationIndexerSync": true, "CheckHealth": true, "IndexerDefinitionUpdate": true,
}

// ErrCommandNotAllowed is returned for a command outside AllowedCommands.
var ErrCommandNotAllowed = errors.New("prowlarr: command not allowed")

// PostCommand is POST /command with body, which must hold "name" and nothing
// else (these commands take no parameters). Prowlarr returns the queued
// command, or an identical one already queued or running. It is never sent
// twice.
func (c *Client) PostCommand(ctx context.Context, body map[string]any) (Command, error) {
	name, _ := body["name"].(string)
	if !AllowedCommands[name] {
		return Command{}, ErrCommandNotAllowed
	}
	if len(body) != 1 {
		return Command{}, errors.New("prowlarr: " + name + " takes no parameters")
	}
	var out Command
	err := c.Do(ctx, http.MethodPost, "/command", nil, map[string]any{"name": name}, &out, RequestTimeout)
	return out, err
}

// bulkBody is the whole request body of the bulk editor: the ids and the one
// flag. Every other property of the bulk resource is left out, so Prowlarr
// leaves it alone (tags, app profile, priority, seed limits).
type bulkBody struct {
	IDs    []int `json:"ids"`
	Enable bool  `json:"enable"`
}

// SetIndexersEnabled is PUT /indexer/bulk with {ids, enable}. Ids must be
// positive, are sent once each, and number at most MaxIndexerIDs. The answer
// (the edited indexers with their settings) is not decoded.
func (c *Client) SetIndexersEnabled(ctx context.Context, ids []int, enabled bool) error {
	if len(ids) == 0 {
		return errors.New("prowlarr: no indexer ids")
	}
	clean := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return errors.New("prowlarr: indexer ids must be positive")
		}
		if !slices.Contains(clean, id) {
			clean = append(clean, id)
		}
	}
	if len(clean) > MaxIndexerIDs {
		return errors.New("prowlarr: at most " + strconv.Itoa(MaxIndexerIDs) + " indexers at once")
	}
	return c.Do(ctx, http.MethodPut, "/indexer/bulk", nil, bulkBody{IDs: clean, Enable: enabled}, nil, RequestTimeout)
}

// Search kinds.
const (
	KindSearch   = "search"
	KindTVSearch = "tvsearch"
	KindMovie    = "movie"
)

// SearchQuery is a GET /search. Kind is "search", "tvsearch" or "movie" ("" is
// "search"). IndexerIDs and Categories (Newznab ids: 5000 TV, 2000 Movies)
// are left out when empty, which means every indexer and every category.
// Limit is Prowlarr's per-indexer limit (0: not sent); the caller caps the
// total itself, since not every indexer obeys it.
type SearchQuery struct {
	Query      string
	Kind       string
	IndexerIDs []int
	Categories []int
	Limit      int
}

// releaseWire is what is read of a search row: no guid, downloadUrl,
// magnetUrl, infoUrl, commentUrl, infoHash, fileName, poster or other
// identifier of the release.
type releaseWire struct {
	Title       string  `json:"title"`
	Size        int64   `json:"size"`
	Age         int     `json:"age"`
	AgeHours    float64 `json:"ageHours"`
	PublishDate string  `json:"publishDate"`
	Seeders     *int    `json:"seeders"`
	Leechers    *int    `json:"leechers"`
	Categories  []struct {
		Name string `json:"name"`
	} `json:"categories"`
	IndexerID int    `json:"indexerId"`
	Indexer   string `json:"indexer"`
	Protocol  string `json:"protocol"`
}

// Search is GET /search: Prowlarr asks the chosen indexers at once, which
// takes seconds and counts against their limits. It is never retried and has
// SearchTimeout. Nothing is grabbed. Prowlarr answers an empty list when
// every indexer failed, so "no results" can also mean "all failed".
func (c *Client) Search(ctx context.Context, sq SearchQuery) ([]Release, error) {
	if strings.TrimSpace(sq.Query) == "" {
		return nil, errors.New("prowlarr: a search needs a query")
	}
	kind := sq.Kind
	switch kind {
	case "":
		kind = KindSearch
	case KindSearch, KindTVSearch, KindMovie:
	default:
		return nil, errors.New("prowlarr: kind must be search, tvsearch or movie")
	}
	if len(sq.IndexerIDs) > MaxIndexerIDs || len(sq.Categories) > MaxIndexerIDs {
		return nil, errors.New("prowlarr: too many indexer or category ids")
	}
	q := url.Values{"query": {sq.Query}, "type": {kind}}
	for _, id := range sq.IndexerIDs {
		if id <= 0 {
			return nil, errors.New("prowlarr: indexer ids must be positive")
		}
		q.Add("indexerIds", strconv.Itoa(id))
	}
	for _, id := range sq.Categories {
		if id <= 0 {
			return nil, errors.New("prowlarr: category ids must be positive")
		}
		q.Add("categories", strconv.Itoa(id))
	}
	if sq.Limit > 0 {
		q.Set("limit", strconv.Itoa(sq.Limit))
	}
	var rows []releaseWire
	if err := c.Do(ctx, http.MethodGet, "/search", q, nil, &rows, SearchTimeout); err != nil {
		return nil, err
	}
	out := make([]Release, 0, len(rows))
	for _, r := range rows {
		rel := Release{Title: r.Title, Size: r.Size, Age: r.Age, AgeHours: r.AgeHours, PublishDate: r.PublishDate,
			Seeders: r.Seeders, Leechers: r.Leechers, IndexerID: r.IndexerID, Indexer: r.Indexer, Protocol: r.Protocol,
			Categories: []string{}}
		for _, cat := range r.Categories {
			// Prowlarr lists a sub-category as "TV/HD", also as an entry of
			// its own: keep the top-level name, once.
			name, _, _ := strings.Cut(cat.Name, "/")
			if name != "" && !slices.Contains(rel.Categories, name) {
				rel.Categories = append(rel.Categories, name)
			}
		}
		out = append(out, rel)
	}
	return out, nil
}
