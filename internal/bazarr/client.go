// Package bazarr is the Bazarr API client on the shared core in internal/arr
// (multi-app.md §5.2, §6). Bazarr is not an arr app: its API lives under
// /api, parameters go in the query string also for PATCH and POST, answers
// wrap rows in {data: ...}, and errors are plain text. It holds three
// writes, each one narrow call that is never retried (write.go); nothing
// else that changes Bazarr, its settings, its files or its subtitle files
// has a method here. No type has a field for a poster, a video path, a
// provider setting or a download link: what is not declared is never decoded.
package bazarr

import (
	"context"
	"errors"
	"net/url"
	"time"

	_ "time/tzdata" // Bazarr names its zone as an IANA name; the image may have no zoneinfo

	"github.com/corytron/arr-remote-mcp/internal/arr"
)

// App is this client's name in errors, logs, scopes and the app argument.
const App = "bazarr"

// The shared core's types and limits.
type (
	Kind   = arr.Kind
	Error  = arr.Error
	Config = arr.Config
	Link   = arr.Link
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

// TimedOut says whether err is a call that ran out of time (the caller's
// deadline or the client's own) rather than one that was refused or could not
// connect. A timed-out write is reported as KindUnreachable with this set: the
// request may still have reached Bazarr, so the caller reads the item's
// subtitles or history before trying again.
func TimedOut(err error) bool {
	var e *arr.Error
	return errors.As(err, &e) && e.Timeout
}

// Limits and cache lifetimes. Variables so tests can read them.
var (
	// MaxPageSize is the most rows one paged call asks for: Bazarr's own
	// default (length=-1) is everything, megabytes on a big library.
	MaxPageSize = 100
	// DefaultPageSize is the page when the caller gives no length.
	DefaultPageSize = 25
	// MaxJobs is the most jobs one Jobs call returns.
	MaxJobs = 100
	// DefaultJobs is the job count when the caller gives no limit.
	DefaultJobs = 25
	// MaxHistoryScan is the most history rows read to filter one series'
	// history client-side (Bazarr filters by episode, not by series).
	MaxHistoryScan = 500

	// CacheStatus is for the status (the time zone is read from it).
	CacheStatus = 60 * time.Second
	// CacheStatic is for language profiles and the language list.
	CacheStatic = 5 * time.Minute
	// CacheCounts is for the badges and the job counts.
	CacheCounts = 10 * time.Second
	// WriteTimeout caps a write that the caller's context does not cap.
	// A download or a search-missing call may hold the connection for
	// minutes; the MCP layer applies its own, shorter deadline.
	WriteTimeout = 10 * time.Minute
)

// Client calls one Bazarr instance.
type Client struct{ *arr.Client }

// New returns a Client. The link check reads GET /system/status, which has
// Bazarr's own shape.
func New(cfg Config) (*Client, error) {
	cfg.App, cfg.APIPath = App, "/api"
	cfg.NoRetry = nil
	cfg.Status = func(ctx context.Context, c *arr.Client) (arr.SystemStatus, error) {
		var w statusWire
		if err := c.Get(ctx, "/system/status", nil, &w); err != nil {
			return arr.SystemStatus{}, err
		}
		st := w.status()
		return arr.SystemStatus{AppName: "Bazarr", Version: st.Version}, nil
	}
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

// notFound is the error for an id Bazarr does not hold (it answered an empty
// list rather than a 404).
func notFound(what string) error {
	return &arr.Error{App: App, Kind: arr.KindNotFound, Status: 404, Detail: what + " not in Bazarr"}
}

// badBody is the error for an answer that does not decode.
func badBody(path string, err error) error {
	return &arr.Error{App: App, Kind: arr.KindBadResponse, Detail: "GET " + path + ": decode: " + err.Error()}
}
