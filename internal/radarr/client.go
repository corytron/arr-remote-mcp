// Package radarr is the Radarr API client on the shared core in internal/arr
// (multi-app.md §5.2, §6): reads in read.go, and the narrow writes of
// write.go, queue_write.go, release.go and monitor.go. No type in the
// package has a field for a download URL, magnet, guid URL, indexer URL,
// image URL or provider setting (`fields`): what is not declared is never
// decoded.
package radarr

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/arr"
)

// App is this client's name in errors, logs, scopes and the app argument.
const App = "radarr"

// The shared core's types and limits.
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
	// CacheStatic is for quality profiles and definitions.
	CacheStatic = 5 * time.Minute
	// CacheProviders is for download clients, indexers, import lists and
	// notifications.
	CacheProviders = 60 * time.Second
	// CacheMovieList is for the whole movie list: Radarr answers megabytes.
	CacheMovieList = 30 * time.Second
	// CacheCollections is for the collection list (hundreds of KB).
	CacheCollections = 5 * time.Minute
	// CacheLookup is for a successful movie lookup.
	CacheLookup = 10 * time.Minute
	// LookupTimeout is the whole budget of GET /movie/lookup, the retry
	// included.
	LookupTimeout = 20 * time.Second
)

// Client calls one Radarr instance.
type Client struct{ *arr.Client }

// New returns a Client. The GETs that make Radarr search every indexer or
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

func (c *Client) getCached(ctx context.Context, ttl time.Duration, path string, q url.Values, out any) error {
	return c.GetCached(ctx, ttl, path, q, out)
}

// lookupKey is the cache key of a movie lookup: the lower-cased, trimmed term.
func lookupKey(term string) string {
	return "/movie/lookup?term=" + url.QueryEscape(strings.ToLower(strings.TrimSpace(term)))
}
