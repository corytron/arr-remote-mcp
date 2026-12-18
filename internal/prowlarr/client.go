// Package prowlarr is the Prowlarr API client on the shared core in
// internal/arr (multi-app.md §5.2, §6). Prowlarr's API is /api/v1; its status,
// health, command and paging shapes are the Servarr ones. Every write here is
// one narrow call: a command from a short allowlist, and the bulk enable
// editor. Nothing adds, edits or deletes an indexer, application, proxy,
// notification or download client, and nothing is grabbed through Prowlarr.
//
// No type in the package has a field for a link that can carry a key
// (download, magnet, guid, info, comment, indexer or app URL), a provider
// setting (`fields`) or a secret: what is not declared is never decoded.
package prowlarr

import (
	"context"
	"net/url"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/arr"
)

// App is this client's name in errors, logs, scopes and the app argument.
const App = "prowlarr"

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

	RequestTimeout   = arr.RequestTimeout
	MaxResponse      = arr.MaxResponse
	DefaultLinkEvery = arr.DefaultLinkEvery
)

// KindOf returns the Kind of err, or "" when it is not an app error.
func KindOf(err error) Kind { return arr.KindOf(err) }

// Cache lifetimes. Variables so tests can read them.
var (
	// CacheProviders is for the indexer, indexer status and application
	// lists (a write empties the cache).
	CacheProviders = 60 * time.Second
	// SearchTimeout is the whole budget of GET /search: Prowlarr asks every
	// chosen indexer, and the slowest sets the time (about 6 s on four
	// indexers in the owner's probe). The MCP layer's own budget is 85 s.
	SearchTimeout = 80 * time.Second
)

// Client calls one Prowlarr instance.
type Client struct {
	*arr.Client
	now func() time.Time
}

// New returns a Client. GET /search makes Prowlarr query outside indexers, so
// it is never sent twice (design §4).
func New(cfg Config) (*Client, error) {
	cfg.App, cfg.APIPath = App, "/api/v1"
	cfg.NoRetry = []string{"/search"}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	c, err := arr.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{Client: c, now: now}, nil
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	return c.Get(ctx, path, q, out)
}

func (c *Client) getCached(ctx context.Context, ttl time.Duration, path string, q url.Values, out any) error {
	return c.GetCached(ctx, ttl, path, q, out)
}
