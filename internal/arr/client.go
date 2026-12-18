// Package arr is the shared core of the Servarr-style API clients (Sonarr,
// Radarr, Prowlarr; multi-app.md §6): the HTTP client with its retry rule,
// error kinds, read cache and link monitor. It knows nothing about series or
// movies: internal/sonarr and internal/radarr hold the types and calls.
package arr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Limits (design §4).
const (
	RequestTimeout      = 30 * time.Second
	ManualImportTimeout = 60 * time.Second // GET /manualimport scans a folder
	MaxResponse         = 16 << 20
	DefaultLinkEvery    = 60 * time.Second
)

// Kind classifies a failed call.
type Kind string

const (
	KindUnreachable  Kind = "unreachable"  // transport failure or timeout
	KindUnauthorized Kind = "unauthorized" // 401 or 403: wrong key
	KindNotFound     Kind = "not_found"    // 404
	KindRejected     Kind = "rejected"     // 400 with validation messages
	KindBadResponse  Kind = "bad_response" // any other status, or a body we could not read
)

// Error is a failed call to an app. App names it ("sonarr", "radarr").
// Messages holds the app's validation
// messages for KindRejected (untrusted text, sanitize before showing).
// Detail is for the log only.
type Error struct {
	App      string
	Kind     Kind
	Status   int
	Messages []string
	Detail   string
	// Timeout is set when the call ran out of time (its own deadline, or
	// the caller's) rather than being refused or unreachable.
	Timeout bool
}

func (e *Error) Error() string {
	app := e.App
	if app == "" {
		app = "arr"
	}
	if e.Status != 0 {
		return fmt.Sprintf("%s: %s (HTTP %d): %s", app, e.Kind, e.Status, e.Detail)
	}
	return fmt.Sprintf("%s: %s: %s", app, e.Kind, e.Detail)
}

// AppOf returns the app a failed call was made to, or "" when err is not an
// Error.
func AppOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.App
	}
	return ""
}

// KindOf returns the Kind of err, or "" when it is not an Error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

// Config configures a Client.
type Config struct {
	// App names the app in errors and logs: "sonarr", "radarr", "prowlarr".
	App string
	// APIPath is the API's prefix under the URL (default "/api/v3").
	APIPath string
	// NoRetry lists the GET paths that are never sent twice (design §4).
	NoRetry []string
	URL     string // http(s)://host:port[/urlbase], no trailing slash
	APIKey  string
	HTTP    *http.Client // nil: a pooled transport (design §4, D19) and no redirects
	Log     *slog.Logger
	Now     func() time.Time
	// NoCache switches the read cache off (design §4, D19). Production
	// leaves it false.
	NoCache bool
	// Status reads the app's version for the link check, for an app whose
	// status route is not the arr one (Bazarr, Profilarr). Nil: GET
	// /system/status.
	Status func(ctx context.Context, c *Client) (SystemStatus, error)
}

// Link is the background link check's view of the app (design §4).
type Link struct {
	Checked   bool      // at least one check has finished
	Reachable bool      // the last check succeeded
	LastOK    time.Time // when a check last succeeded
	Version   string    // the app's version from the last good check
	Branch    string
	Err       Kind // the last check's failure class, when not reachable
}

// Client calls one instance of an app.
type Client struct {
	app     string
	apiPath string
	noRetry map[string]bool
	base    *url.URL
	key     string
	hc      *http.Client
	log     *slog.Logger
	now     func() time.Time
	status  func(ctx context.Context, c *Client) (SystemStatus, error)

	mu   sync.Mutex
	link Link

	cache *cache
}

// Retry and lookup limits (design §4, D19). Variables so tests can shrink them.
var (
	// RetryWait is the pause before the one retry of a GET.
	RetryWait = 200 * time.Millisecond
)

// retryMinLeft is the least deadline a retry needs.
const retryMinLeft = time.Second

// newTransport is the shared, pooled transport (design §4, D19).
func newTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// New validates cfg and returns a Client.
func New(cfg Config) (*Client, error) {
	if cfg.App == "" {
		cfg.App = "arr"
	}
	if cfg.APIPath == "" {
		cfg.APIPath = "/api/v3"
	}
	u, err := url.Parse(strings.TrimRight(cfg.URL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New(cfg.App + ": URL must be http(s)://host[:port][/base]")
	}
	if cfg.APIKey == "" {
		return nil, errors.New(cfg.App + ": API key is required")
	}
	// Never follow a redirect, also with a caller's client: the key would go
	// with it (design §4).
	hc := &http.Client{Transport: newTransport()}
	if cfg.HTTP != nil {
		cp := *cfg.HTTP
		hc = &cp
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	c := &Client{app: cfg.App, apiPath: cfg.APIPath, noRetry: map[string]bool{}, base: u, key: cfg.APIKey, hc: hc, log: cfg.Log, now: cfg.Now, status: cfg.Status}
	for _, p := range cfg.NoRetry {
		c.noRetry[p] = true
	}
	if !cfg.NoCache {
		c.cache = newCache()
	}
	return c, nil
}

// App is the app's name as given in Config.
func (c *Client) App() string { return c.app }

// Link returns the latest link check.
func (c *Client) Link() Link {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.link
}

// CheckLink runs one link check now and records it.
func (c *Client) CheckLink(ctx context.Context) Link {
	var st SystemStatus
	var err error
	if c.status != nil {
		st, err = c.status(ctx, c)
	} else {
		st, err = c.SystemStatus(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	prev := c.link
	c.link.Checked = true
	if err != nil {
		c.link.Reachable = false
		c.link.Err = KindOf(err)
		if c.link.Err == "" {
			c.link.Err = KindUnreachable
		}
		if prev.Reachable || !prev.Checked {
			c.log.Warn(c.app+" not reachable", "kind", c.link.Err, "err", err)
		}
		return c.link
	}
	c.link.Reachable, c.link.Err, c.link.LastOK = true, "", c.now()
	c.link.Version, c.link.Branch = st.Version, st.Branch
	if !prev.Reachable {
		c.log.Info(c.app+" reachable", "version", st.Version, "branch", st.Branch)
	}
	return c.link
}

// Run checks the link at once and then every interval until ctx ends.
func (c *Client) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = DefaultLinkEvery
	}
	c.CheckLink(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.CheckLink(ctx)
		}
	}
}

// Get calls GET path (relative to the API prefix) and decodes JSON into out.
func (c *Client) Get(ctx context.Context, path string, q url.Values, out any) error {
	return c.Do(ctx, http.MethodGet, path, q, nil, out, RequestTimeout)
}

// Do sends one request and decodes a JSON answer into out (nil: ignore the
// body). Any method but GET empties the read cache, and once sent
// runs to its answer, its timeout or the deadline of ctx: a ctx that is
// cancelled while it is on its way does not end it. A ctx that is already
// done sends nothing.
func (c *Client) Do(ctx context.Context, method, path string, q url.Values, body, out any, timeout time.Duration) error {
	if method != http.MethodGet {
		// A caller that has already left sends nothing: only a write
		// that is on its way outlives its caller (below).
		if err := ctx.Err(); err != nil {
			return &Error{App: c.app, Kind: KindUnreachable, Detail: method + " " + path + ": " + err.Error(), Timeout: errors.Is(err, context.DeadlineExceeded)}
		}
		// A write empties the cache before it is sent and again when it
		// is done, so no read that overlaps it can store a stale body.
		c.Invalidate()
		defer c.Invalidate()
		// A write that is on its way is not abandoned when its caller
		// leaves: the app may already have taken it, and a caller that
		// saw it fail would free the item's lock and let a second write
		// through (design §5.3, D33; found by the waiting-rule
		// simulation, #94). It keeps its own timeout and the caller's
		// deadline, which Bazarr's long writes take their time from.
		dl, bounded := ctx.Deadline()
		ctx = context.WithoutCancel(ctx)
		if bounded {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, dl)
			defer cancel()
		}
	}
	b, err := c.fetch(ctx, method, path, q, body, timeout)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return &Error{App: c.app, Kind: KindBadResponse, Detail: method + " " + path + ": decode: " + err.Error()}
	}
	return nil
}

// isTimeout says whether err is a deadline, ours or the network's, while
// waiting for an answer. A dial that timed out is not one: nothing was
// reached, so it is plain unreachable.
func isTimeout(err error) bool {
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Op == "dial" {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// fetch is send with the app's name put on a failure.
func (c *Client) fetch(ctx context.Context, method, path string, q url.Values, body any, timeout time.Duration) ([]byte, error) {
	b, err := c.send(ctx, method, path, q, body, timeout)
	var e *Error
	if errors.As(err, &e) && e.App == "" {
		e.App = c.app
	}
	return b, err
}

// send sends the request, retrying a GET once (design §4, D19), and returns
// the body of a 2xx answer. Config.NoRetry lists the GETs that are never sent
// twice: each makes the app do slow outside work, a search of every indexer
// or a folder scan, and the app may still be at it when the first answer is
// lost.
func (c *Client) send(ctx context.Context, method, path string, q url.Values, body any, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	u := *c.base
	u.Path = strings.TrimRight(c.base.Path, "/") + c.apiPath + path
	u.RawQuery = q.Encode()
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, &Error{Kind: KindBadResponse, Detail: "encode request: " + err.Error()}
		}
	}
	sendOnce := func() (*http.Response, error) {
		var rd io.Reader
		if payload != nil {
			rd = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-Api-Key", c.key)
		req.Header.Set("Accept", "application/json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return c.hc.Do(req)
	}
	// canRetry: a GET, not yet retried, with enough of its deadline left.
	retried := false
	canRetry := func() bool {
		if method != http.MethodGet || retried || ctx.Err() != nil || c.noRetry[path] {
			return false
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < retryMinLeft {
			return false
		}
		return true
	}
	wait := RetryWait
	var resp *http.Response
	for {
		var err error
		resp, err = sendOnce()
		if err != nil {
			if canRetry() && ctx.Err() == nil {
				retried = true
				if sleepCtx(ctx, wait) {
					continue
				}
			}
			// The detail is logged: it names the route, never the query
			// string, which can hold what the user searched for.
			detail := err.Error()
			var ue *url.Error
			if errors.As(err, &ue) && ue.Err != nil {
				detail = method + " " + path + ": " + ue.Err.Error()
			}
			return nil, &Error{Kind: KindUnreachable, Detail: c.scrub(detail), Timeout: isTimeout(err)}
		}
		if (resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout) && canRetry() {
			retried = true
			io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			if sleepCtx(ctx, wait) {
				continue
			}
			// The context ended during the wait: report the failure.
			return nil, &Error{Kind: KindUnreachable, Detail: method + " " + path, Timeout: ctx.Err() == context.DeadlineExceeded}
		}
		break
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil {
		return nil, &Error{Kind: KindUnreachable, Status: resp.StatusCode, Detail: "read body: " + c.scrub(err.Error()), Timeout: isTimeout(err)}
	}
	if len(b) > MaxResponse {
		return nil, &Error{Kind: KindBadResponse, Status: resp.StatusCode, Detail: "response over 16 MiB"}
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &Error{Kind: KindUnauthorized, Status: resp.StatusCode, Detail: method + " " + path}
	case resp.StatusCode == http.StatusNotFound:
		return nil, &Error{Kind: KindNotFound, Status: resp.StatusCode, Detail: method + " " + path}
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusConflict:
		return nil, &Error{Kind: KindRejected, Status: resp.StatusCode, Messages: validationMessages(b), Detail: method + " " + path}
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, &Error{Kind: KindBadResponse, Status: resp.StatusCode, Detail: method + " " + path}
	}
	return b, nil
}

// sleepCtx waits d and reports true, or reports false at once when ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// scrub removes the key from a transport error string, should a URL or
// header ever be echoed into it.
func (c *Client) scrub(s string) string {
	return strings.ReplaceAll(s, c.key, "[key]")
}

// validationMessages reads a 400 body: an array of
// {propertyName, errorMessage}, or {message}, or {error} (Profilarr), or
// plain text.
func validationMessages(b []byte) []string {
	var arr []struct {
		PropertyName string `json:"propertyName"`
		ErrorMessage string `json:"errorMessage"`
	}
	if json.Unmarshal(b, &arr) == nil && len(arr) > 0 {
		out := make([]string, 0, len(arr))
		for _, v := range arr {
			if v.ErrorMessage != "" {
				out = append(out, v.ErrorMessage)
			}
		}
		return out
	}
	var one struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(b, &one) == nil && one.Message != "" {
		return []string{one.Message}
	}
	if one.Error != "" {
		return []string{one.Error}
	}
	if s := strings.TrimSpace(string(b)); s != "" && len(s) < 1024 && !strings.HasPrefix(s, "<") {
		return []string{s}
	}
	return nil
}

// SystemStatus is GET /system/status (research §5).
type SystemStatus struct {
	AppName        string `json:"appName"`
	InstanceName   string `json:"instanceName"`
	Version        string `json:"version"`
	Branch         string `json:"branch"`
	OSName         string `json:"osName"`
	OSVersion      string `json:"osVersion"`
	IsDocker       bool   `json:"isDocker"`
	StartTime      string `json:"startTime"`
	Authentication string `json:"authentication"`
	URLBase        string `json:"urlBase"`
	DatabaseType   string `json:"databaseType"`
}

// SystemStatus reads the app's system status.
func (c *Client) SystemStatus(ctx context.Context) (SystemStatus, error) {
	var st SystemStatus
	err := c.Get(ctx, "/system/status", nil, &st)
	return st, err
}
