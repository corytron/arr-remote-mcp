// Package sonarr is the Sonarr API client: the types and calls of design §4
// on top of the shared core in internal/arr (multi-app.md §6).
package sonarr

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/arr"
)

// App is this client's name in errors, logs, scopes and the app argument.
const App = "sonarr"

// The shared core's types and limits under their names of before the move.
type (
	Kind         = arr.Kind
	Error        = arr.Error
	Config       = arr.Config
	Link         = arr.Link
	SystemStatus = arr.SystemStatus
)

const (
	KindUnreachable  = arr.KindUnreachable
	KindUnauthorized = arr.KindUnauthorized
	KindNotFound     = arr.KindNotFound
	KindRejected     = arr.KindRejected
	KindBadResponse  = arr.KindBadResponse

	RequestTimeout      = arr.RequestTimeout
	ManualImportTimeout = arr.ManualImportTimeout
	MaxResponse         = arr.MaxResponse
	DefaultLinkEvery    = arr.DefaultLinkEvery
)

// KindOf returns the Kind of err, or "" when it is not an app error.
func KindOf(err error) Kind { return arr.KindOf(err) }

// Cache lifetimes (design §4, D19, D20). Variables so tests can read them.
var (
	// CacheStatic is for quality profiles and definitions and languages.
	CacheStatic = 5 * time.Minute
	// CacheProviders is for download clients, indexers, import lists and
	// notifications.
	CacheProviders = 60 * time.Second
	// CacheSeriesList is for the whole series list.
	CacheSeriesList = 30 * time.Second
	// CacheLookup is for a successful series lookup.
	CacheLookup = 10 * time.Minute
	// LookupTimeout is the whole budget of GET /series/lookup, the retry
	// included.
	LookupTimeout = 20 * time.Second
)

// Client calls one Sonarr instance.
type Client struct{ *arr.Client }

// New returns a Client. The GETs that make Sonarr search every indexer or
// scan a folder are never sent twice (design §4).
func New(cfg Config) (*Client, error) {
	cfg.App, cfg.APIPath = App, "/api/v3"
	cfg.NoRetry = []string{"/release", "/manualimport"}
	c, err := arr.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{c}, nil
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	return c.Get(ctx, path, q, out)
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body, out any, timeout time.Duration) error {
	return c.Do(ctx, method, path, q, body, out, timeout)
}

func (c *Client) getCached(ctx context.Context, ttl time.Duration, path string, q url.Values, out any) error {
	return c.GetCached(ctx, ttl, path, q, out)
}

func (c *Client) getCachedAs(ctx context.Context, ttl, timeout time.Duration, key, path string, q url.Values, out any) error {
	return c.GetCachedAs(ctx, ttl, timeout, key, path, q, out)
}

// lookupKey is the cache key of a series lookup: the lower-cased, trimmed term.
func lookupKey(term string) string {
	return "/series/lookup?term=" + url.QueryEscape(strings.ToLower(strings.TrimSpace(term)))
}
