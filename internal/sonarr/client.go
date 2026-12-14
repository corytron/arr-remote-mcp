// Package sonarr is the Sonarr API client (design §4): /api/v3 only, the
// key in X-Api-Key, typed methods per allowlisted endpoint and no generic
// pass-through. The key never appears in an error, a log line or a result.
package sonarr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

// Error is a failed Sonarr call. Messages holds Sonarr's validation
// messages for KindRejected (untrusted text, sanitize before showing).
// Detail is for the log only.
type Error struct {
	Kind     Kind
	Status   int
	Messages []string
	Detail   string
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("sonarr: %s (HTTP %d): %s", e.Kind, e.Status, e.Detail)
	}
	return fmt.Sprintf("sonarr: %s: %s", e.Kind, e.Detail)
}

// KindOf returns the Kind of err, or "" when it is not a Sonarr error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

// Config configures a Client.
type Config struct {
	URL    string // http(s)://host:port[/urlbase], no trailing slash
	APIKey string
	HTTP   *http.Client // nil: a client with no redirects
	Log    *slog.Logger
	Now    func() time.Time
}

// Link is the background link check's view of Sonarr (design §4).
type Link struct {
	Checked   bool      // at least one check has finished
	Reachable bool      // the last check succeeded
	LastOK    time.Time // when a check last succeeded
	Version   string    // Sonarr's version from the last good check
	Branch    string
	Err       Kind // the last check's failure class, when not reachable
}

// Client calls one Sonarr instance.
type Client struct {
	base *url.URL
	key  string
	hc   *http.Client
	log  *slog.Logger
	now  func() time.Time

	mu   sync.Mutex
	link Link
}

// New validates cfg and returns a Client.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(cfg.URL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("sonarr: URL must be http(s)://host[:port][/base]")
	}
	if cfg.APIKey == "" {
		return nil, errors.New("sonarr: API key is required")
	}
	// Never follow a redirect, also with a caller's client: the key would go
	// with it (design §4).
	hc := &http.Client{}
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
	return &Client{base: u, key: cfg.APIKey, hc: hc, log: cfg.Log, now: cfg.Now}, nil
}

// Link returns the latest link check.
func (c *Client) Link() Link {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.link
}

// CheckLink runs one link check now and records it.
func (c *Client) CheckLink(ctx context.Context) Link {
	st, err := c.SystemStatus(ctx)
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
			c.log.Warn("sonarr not reachable", "kind", c.link.Err, "err", err)
		}
		return c.link
	}
	c.link.Reachable, c.link.Err, c.link.LastOK = true, "", c.now()
	c.link.Version, c.link.Branch = st.Version, st.Branch
	if !prev.Reachable {
		c.log.Info("sonarr reachable", "version", st.Version, "branch", st.Branch)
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

// get calls GET path (relative to /api/v3) and decodes JSON into out.
func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	return c.do(ctx, http.MethodGet, path, q, nil, out, RequestTimeout)
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body, out any, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	u := *c.base
	u.Path = strings.TrimRight(c.base.Path, "/") + "/api/v3" + path
	u.RawQuery = q.Encode()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return &Error{Kind: KindBadResponse, Detail: "encode request: " + err.Error()}
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return &Error{Kind: KindUnreachable, Detail: "build request"}
	}
	req.Header.Set("X-Api-Key", c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return &Error{Kind: KindUnreachable, Detail: c.scrub(err.Error())}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil {
		return &Error{Kind: KindUnreachable, Status: resp.StatusCode, Detail: "read body: " + c.scrub(err.Error())}
	}
	if len(b) > MaxResponse {
		return &Error{Kind: KindBadResponse, Status: resp.StatusCode, Detail: "response over 16 MiB"}
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return &Error{Kind: KindUnauthorized, Status: resp.StatusCode, Detail: method + " " + path}
	case resp.StatusCode == http.StatusNotFound:
		return &Error{Kind: KindNotFound, Status: resp.StatusCode, Detail: method + " " + path}
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusConflict:
		return &Error{Kind: KindRejected, Status: resp.StatusCode, Messages: validationMessages(b), Detail: method + " " + path}
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return &Error{Kind: KindBadResponse, Status: resp.StatusCode, Detail: method + " " + path}
	}
	if out == nil || len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return &Error{Kind: KindBadResponse, Status: resp.StatusCode, Detail: method + " " + path + ": decode: " + err.Error()}
	}
	return nil
}

// scrub removes the key from a transport error string, should a URL or
// header ever be echoed into it.
func (c *Client) scrub(s string) string {
	return strings.ReplaceAll(s, c.key, "[key]")
}

// validationMessages reads Sonarr's 400 body: an array of
// {propertyName, errorMessage}, or {message}, or plain text.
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
	}
	if json.Unmarshal(b, &one) == nil && one.Message != "" {
		return []string{one.Message}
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

// SystemStatus reads Sonarr's system status.
func (c *Client) SystemStatus(ctx context.Context) (SystemStatus, error) {
	var st SystemStatus
	err := c.get(ctx, "/system/status", nil, &st)
	return st, err
}
