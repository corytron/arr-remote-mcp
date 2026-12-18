// Package profilarr is the Profilarr 2.x API client on the shared core in
// internal/arr (multi-app.md §5.2, §6; research profilarr-api.md §2a, §6).
// It speaks only the public /api/v1: an internal web route is never used.
//
// Reads: status, linked databases, one job, the backup list (count and
// newest date). One write: SyncDatabase, a git pull of one linked database,
// never retried. Nothing else is written: no link, change or delete of a
// database, no backup call. No type in the package has a field for an app's
// address, an access token, the git user or a repository credential: what is
// not declared is never decoded.
package profilarr

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/arr"
)

// App is this client's name in errors, logs, scopes and the app argument.
const App = "profilarr"

// SupportedMajor is the one Profilarr major version the client speaks. 1.x
// (Flask) shares nothing with 2.x.
const SupportedMajor = 2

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
	// CacheStatus is for GET /status and GET /databases.
	CacheStatus = 10 * time.Second
	// CacheBackups is for GET /backups.
	CacheBackups = 60 * time.Second
)

// Client calls one Profilarr instance.
type Client struct{ *arr.Client }

// New returns a Client. Its link check reads the version from GET /status
// and refuses a Profilarr whose major version is not 2.
func New(cfg Config) (*Client, error) {
	cfg.App, cfg.APIPath = App, "/api/v1"
	cfg.NoRetry = nil
	cfg.Status = linkStatus
	c, err := arr.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{c}, nil
}

// linkStatus is the link check's version read: GET /status, never cached.
func linkStatus(ctx context.Context, c *arr.Client) (SystemStatus, error) {
	var st struct {
		Version string `json:"version"`
	}
	if err := c.Get(ctx, "/status", nil, &st); err != nil {
		return SystemStatus{}, notProfilarr(err)
	}
	if err := checkVersion(st.Version); err != nil {
		return SystemStatus{}, err
	}
	return SystemStatus{AppName: "Profilarr", InstanceName: "Profilarr", Version: st.Version}, nil
}

// notProfilarr adds a hint to a 404 of GET /status, which is what a 1.x
// server (or something that is not Profilarr) answers.
func notProfilarr(err error) error {
	var e *Error
	if errors.As(err, &e) && e.Kind == KindNotFound {
		e.Detail += ": no /api/v1/status here; this is not Profilarr 2.x"
	}
	return err
}

// unsupportedPrefix starts the Detail of an unsupported-version error.
const unsupportedPrefix = "unsupported version "

// checkVersion refuses a version whose major is not 2.
func checkVersion(v string) error {
	if Major(v) == SupportedMajor {
		return nil
	}
	shown := v
	if shown == "" {
		shown = "(none reported)"
	}
	msg := unsupportedPrefix + shown + ": arr-remote-mcp needs Profilarr 2.x"
	return &Error{App: App, Kind: KindBadResponse, Detail: msg, Messages: []string{msg}}
}

// IsUnsupportedVersion reports whether err is the refusal of a Profilarr
// whose major version is not 2.
func IsUnsupportedVersion(err error) bool {
	var e *Error
	return errors.As(err, &e) && strings.HasPrefix(e.Detail, unsupportedPrefix)
}

// Major returns the major number of a version such as "2.3.1" or "v2.3.1",
// or -1 when there is none.
func Major(v string) int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	end := 0
	for end < len(v) && v[end] >= '0' && v[end] <= '9' {
		end++
	}
	n, err := strconv.Atoi(v[:end])
	if err != nil {
		return -1
	}
	return n
}
