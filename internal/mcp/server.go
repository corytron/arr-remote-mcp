package mcp

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/corytron/sonarr-remote-mcp/internal/oauth"
	"github.com/corytron/sonarr-remote-mcp/internal/sonarr"
	"github.com/corytron/sonarr-remote-mcp/internal/web"
	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// RequiredScope is the scope /mcp demands (a token with only offline_access
// is refused with 403 insufficient_scope).
const RequiredScope = oauth.ScopeRead

// DefaultResponseWait is how long a call waits for a Sonarr command before
// answering "running" (design §5.3): under the 90 s write timeout and the
// edge's 100 s.
const DefaultResponseWait = 80 * time.Second

// Options configures Handler.
type Options struct {
	// Sonarr is the API client every tool calls.
	Sonarr *sonarr.Client
	// Verify checks an access token (oauth.Server.Verify).
	Verify func(token string) (oauth.TokenInfo, error)
	// Resource is the exact MCP URL, e.g. https://sonarr-mcp.example.net/mcp.
	// A token whose audience differs is refused here as well as in Verify.
	Resource string
	// MetadataURL is the RFC 9728 document named in the 401 challenge.
	// Empty means derive it from Resource (design §3.1).
	MetadataURL string
	Version     string
	Log         *slog.Logger
	// Writes registers add_series, run_command and manual_import (D7).
	// Delete registers delete_series (D8).
	Writes, Delete bool
	// ResponseWait bounds a call waiting on a Sonarr command (default 80 s);
	// CommandPoll is the polling interval (default 2 s).
	ResponseWait, CommandPoll time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Background bounds commands still awaited after their call returned
	// (to release their lock); cancel it at shutdown. Default: never cancelled.
	Background context.Context
}

// MetadataURLFor derives the protected-resource metadata URL for resource:
// https://host/.well-known/oauth-protected-resource/<path> (RFC 9728 §3.1).
func MetadataURLFor(resource string) (string, error) {
	u, err := url.Parse(resource)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", errors.New("mcp: resource must be an https URL")
	}
	return u.Scheme + "://" + u.Host + "/.well-known/oauth-protected-resource" + u.Path, nil
}

// Handler returns the /mcp handler: streamable HTTP behind RequireBearerToken,
// with cross-origin protection on. Mount it at the path of Options.Resource.
func Handler(o Options) (http.Handler, error) {
	if o.Sonarr == nil || o.Verify == nil {
		return nil, errors.New("mcp: Sonarr and Verify are required")
	}
	if o.MetadataURL == "" {
		m, err := MetadataURLFor(o.Resource)
		if err != nil {
			return nil, err
		}
		o.MetadataURL = m
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	srv := NewServer(o)
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// Inputs are small: the largest is a manual import of 50 files.
		MaxRequestBodyBytes: 64 << 10,
		Logger:              o.Log,
	})
	verifier := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		ti, err := o.Verify(token)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", auth.ErrInvalidToken, err)
		}
		if subtle.ConstantTimeCompare([]byte(ti.Audience), []byte(o.Resource)) != 1 {
			return nil, fmt.Errorf("%w: wrong audience", auth.ErrInvalidToken)
		}
		return &auth.TokenInfo{Scopes: ti.Scopes, Expiration: ti.Expiration, UserID: ti.UserID,
			Extra: map[string]any{"client_id": ti.ClientID}}, nil
	}
	protected := auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{ResourceMetadataURL: o.MetadataURL, Scopes: []string{RequiredScope}})(h)
	return http.NewCrossOriginProtection().Handler(protected), nil
}

// NewServer builds the SDK server with the tools of design §5 registered
// per Options.
func NewServer(o Options) *sdk.Server {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ResponseWait <= 0 {
		o.ResponseWait = DefaultResponseWait
	}
	if o.CommandPoll <= 0 {
		o.CommandPoll = 2 * time.Second
	}
	instr := "View of one Sonarr instance: the TV library and every episode, the calendar, missing and below-cutoff episodes, the download " +
		"queue and downloads stuck on import, history, the blocklist, health and quality profiles; it can show how Sonarr reads a release name. " +
		"For a general \"what is going on\" question start with get_overview: one call covers health, the queue, stuck imports, upcoming " +
		"episodes and wanted counts. Where a tool takes several downloads (download_ids, downloads), pass them in one call instead of one call each. "
	if o.Writes {
		instr += "It can add and edit series, change monitoring, run searches, pick and grab releases, manage the queue and blocklist, and import or " +
			"rename files, only when the user asks (preview first). "
	}
	if o.Delete {
		instr += "It can delete a series, only after the user says yes to the preview's question. "
	}
	s := sdk.NewServer(&sdk.Implementation{Name: "sonarr-remote-mcp", Title: "Sonarr", Version: o.Version,
		WebsiteURL: "https://github.com/corytron/sonarr-remote-mcp", Icons: serverIcons(o.Resource)}, &sdk.ServerOptions{
		Instructions: instr + untrustedNote,
	})
	// The first is outermost: timing, then the deadline, then the recovery.
	s.AddReceivingMiddleware(clientLog(o.Log), toolTiming(o.Log, o.Now), toolDeadline(), toolRecovery(o.Log))
	(&reads{c: o.Sonarr, log: o.Log}).register(s)
	if o.Writes || o.Delete {
		bg := o.Background
		if bg == nil {
			bg = context.Background()
		}
		w := &writes{c: o.Sonarr, log: o.Log, locks: newKeyLocks(), responseWait: o.ResponseWait, poll: o.CommandPoll, bg: bg, rel: newReleaseCache(o.Now)}
		w.register(s, o.Writes, o.Delete)
	}
	return s
}

// serverIcons are the connector icon, same-origin with the MCP URL as the
// spec asks (truenas-remote-mcp#68). Empty when the resource is not an absolute https URL.
func serverIcons(resource string) []sdk.Icon {
	u, err := url.Parse(resource)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil
	}
	origin := "https://" + u.Host
	return []sdk.Icon{
		{Source: origin + web.IconURLs[0], MIMEType: "image/png", Sizes: []string{"256x256"}},
		{Source: origin + web.IconURLs[1], MIMEType: "image/png", Sizes: []string{"512x512"}},
		{Source: origin + "/favicon.svg", MIMEType: "image/svg+xml", Sizes: []string{"any"}},
	}
}
