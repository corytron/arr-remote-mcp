package mcp

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/bazarr"
	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/profilarr"
	"github.com/corytron/arr-remote-mcp/internal/prowlarr"
	"github.com/corytron/arr-remote-mcp/internal/radarr"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	"github.com/corytron/arr-remote-mcp/internal/web"
	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// RequiredScope is the scope /mcp demands on a Sonarr-only server. In
// general /mcp demands at least one configured app's read scope
// (multi-app.md §4): a token with only offline_access is refused with 403
// insufficient_scope.
const RequiredScope = oauth.ScopeRead

// DefaultResponseWait is how long a call waits for a Sonarr command before
// answering "running" (design §5.3): under the 90 s write timeout and the
// edge's 100 s.
const DefaultResponseWait = 80 * time.Second

// DefaultAppWait is the waiting rule of multi-app.md §5.4: how long a call
// waits for an app that does the work inside its request (Bazarr's subtitle
// downloads and searches) before it answers "queued" and leaves the work
// running in the app.
const DefaultAppWait = 20 * time.Second

// Options configures Handler.
type Options struct {
	// Sonarr, Radarr and Bazarr are the API clients of the configured apps;
	// nil means the app is off. At least one is required (multi-app.md §3).
	Sonarr *sonarr.Client
	Radarr *radarr.Client
	Bazarr *bazarr.Client
	// Profilarr is the client of the configured Profilarr; nil means off.
	Profilarr *profilarr.Client
	// Prowlarr is the client of the configured Prowlarr; nil means off.
	Prowlarr *prowlarr.Client
	// AppWait is how long a call waits for an app that does its work inside
	// the request (multi-app.md §5.4, the waiting rule). Zero: DefaultAppWait.
	AppWait time.Duration
	// Verify checks an access token (oauth.Server.Verify).
	Verify func(token string) (oauth.TokenInfo, error)
	// Resource is the exact MCP URL, e.g. https://arr-mcp.example.net/mcp.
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
	if len(o.apps()) == 0 || o.Verify == nil {
		return nil, errors.New("mcp: an app and Verify are required")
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
	// The SDK's check wants every listed scope; this endpoint wants one of
	// them (multi-app.md §4). So the SDK verifies the token, needRead checks
	// the scope, and challengeScope names the read scopes in the 401.
	reads := o.apps().readScopes()
	protected := auth.RequireBearerToken(verifier, &auth.RequireBearerTokenOptions{ResourceMetadataURL: o.MetadataURL})(needRead(reads, o.MetadataURL, h))
	return http.NewCrossOriginProtection().Handler(challengeScope(reads, protected)), nil
}

// apps lists the configured apps in display order.
func (o Options) apps() appSet {
	var a appSet
	if o.Sonarr != nil {
		a = append(a, AppSonarr)
	}
	if o.Radarr != nil {
		a = append(a, AppRadarr)
	}
	if o.Prowlarr != nil {
		a = append(a, AppProwlarr)
	}
	if o.Bazarr != nil {
		a = append(a, AppBazarr)
	}
	if o.Profilarr != nil {
		a = append(a, AppProfilarr)
	}
	return a
}

// readScopes are the read scopes of the configured apps.
func (a appSet) readScopes() []string {
	out := make([]string, 0, len(a))
	for _, app := range a {
		out = append(out, oauth.Scope(app, "read"))
	}
	return out
}

// needRead refuses a verified token that holds none of the read scopes,
// with the 403 and challenge the SDK writes for a missing scope (RFC 6750 §3.1).
func needRead(reads []string, metadataURL string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ti := auth.TokenInfoFromContext(r.Context())
		if ti != nil && slices.ContainsFunc(reads, func(sc string) bool { return slices.Contains(ti.Scopes, sc) }) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Add("WWW-Authenticate", fmt.Sprintf("Bearer error=%q, resource_metadata=%q, scope=%q", "insufficient_scope", metadataURL, strings.Join(reads, " ")))
		http.Error(w, "insufficient scope", http.StatusForbidden)
	})
}

// challengeScope adds scope="..." to the Bearer challenge of a 401, so a
// client knows which scopes to ask for: the read scope of every configured
// app (multi-app.md §4).
func challengeScope(reads []string, next http.Handler) http.Handler {
	scope := fmt.Sprintf(", scope=%q", strings.Join(reads, " "))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&challengeWriter{ResponseWriter: w, scope: scope}, r)
	})
}

type challengeWriter struct {
	http.ResponseWriter
	scope string
	done  bool
}

func (c *challengeWriter) WriteHeader(code int) {
	if !c.done && code == http.StatusUnauthorized {
		h := c.Header()
		if v := h.Get("WWW-Authenticate"); strings.HasPrefix(v, "Bearer") && !strings.Contains(v, "scope=") {
			if v == "Bearer" {
				h.Set("WWW-Authenticate", "Bearer "+strings.TrimPrefix(c.scope, ", "))
			} else {
				h.Set("WWW-Authenticate", v+c.scope)
			}
		}
	}
	c.done = true
	c.ResponseWriter.WriteHeader(code)
}

func (c *challengeWriter) Write(b []byte) (int, error) {
	c.done = true
	return c.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer (flush, deadlines).
func (c *challengeWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c *challengeWriter) Flush() {
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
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
	if o.AppWait <= 0 {
		o.AppWait = DefaultAppWait
	}
	instr := "View of one Sonarr instance: the TV library and every episode, the calendar, missing and below-cutoff episodes, the download " +
		"queue and downloads stuck on import, history, the blocklist, health and quality profiles; it can show how Sonarr reads a release name. " +
		"For a general \"what is going on\" question start with get_overview: one call covers health, the queue, stuck imports, upcoming " +
		"episodes and wanted counts. Where a tool takes several downloads (download_ids, downloads), pass them in one call instead of one call each. "
	if apps := o.apps(); apps.multi() {
		// More than Sonarr alone (multi-app.md §5.1): say which apps, and how
		// a call picks one.
		var parts []string
		if apps.has(AppSonarr) {
			parts = append(parts, "one Sonarr instance (the TV library and every episode)")
		}
		if apps.has(AppRadarr) {
			parts = append(parts, "one Radarr instance (the movie library and its collections)")
		}
		instr = ""
		if len(parts) > 0 {
			instr = "View of " + strings.Join(parts, " and ") + ": for each, the calendar, what is missing or below its cutoff, the download " +
				"queue and downloads stuck on import, history, the blocklist, health and quality profiles; it can show how an app reads a release name. "
		}
		// The apps that are not a library of their own.
		lead := "Also "
		if len(parts) == 0 {
			lead = "View of "
		}
		if apps.has(AppProwlarr) {
			instr += lead + "one Prowlarr instance: its indexers, which are failing and why, their statistics, and whether they are synced to the apps. "
			lead = "Also "
		}
		if apps.has(AppBazarr) {
			instr += lead + "one Bazarr instance: which episodes and movies lack subtitles, what Bazarr downloaded, its providers and jobs. " +
				"Bazarr's tools take Sonarr's series_id and episode_id and Radarr's movie_id. "
			lead = "Also "
		}
		if apps.has(AppProfilarr) {
			instr += lead + "one Profilarr instance: the profile databases it has linked, when each was last pulled, its scheduled and finished jobs, and whether its profiles are in sync with the apps. "
			lead = "Also "
		}
		if apps.bothArrs() {
			instr += "A tool that serves both takes app (sonarr or radarr): TV is sonarr, movies are radarr. Ids belong to one app: " +
				"series_id and episode_id are Sonarr's, movie_id is Radarr's, and a queue, history, blocklist or command id means nothing in the other app. "
		}
		instr += "For a general \"what is going on\" question start with get_overview: one call covers every app's health, queue, stuck imports, " +
			"what is coming up and wanted counts. Where a tool takes several downloads (download_ids, downloads), pass them in one call instead of one call each. "
	}
	// What it can change, named after the configured libraries.
	var things, thing []string
	if o.Sonarr != nil {
		things, thing = append(things, "series"), append(thing, "a series")
	}
	if o.Radarr != nil {
		things, thing = append(things, "movies"), append(thing, "a movie")
	}
	if o.Writes && len(things) > 0 {
		instr += "It can add and edit " + strings.Join(things, " and ") + ", change monitoring, run searches, pick and grab releases, manage the queue and blocklist, and import or " +
			"rename files, only when the user asks (preview first). "
	}
	if o.Writes && o.Bazarr != nil {
		instr += "It can download a subtitle, search for the missing subtitles of one series or movie, and change a subtitle profile, only when the user asks (preview first). "
	}
	if o.Writes && o.Prowlarr != nil {
		instr += "It can search across Prowlarr's indexers, run its sync and health commands, and enable or disable an indexer, only when the user asks. "
	}
	if o.Writes && o.Profilarr != nil {
		instr += "It can have Profilarr pull a linked database, only when the user asks (preview first). "
	}
	if o.Delete && len(thing) > 0 {
		instr += "It can delete " + strings.Join(thing, " or ") + ", or one file of it, only after the user says yes to the preview's question. "
	}
	s := sdk.NewServer(&sdk.Implementation{Name: "arr-remote-mcp", Title: "Arr", Version: o.Version,
		WebsiteURL: "https://github.com/corytron/arr-remote-mcp", Icons: serverIcons(o.Resource)}, &sdk.ServerOptions{
		Instructions: instr + o.apps().untrustedNote(),
	})
	// The first is outermost: timing, then the deadline, then the recovery.
	apps := o.apps()
	s.AddReceivingMiddleware(clientLog(o.Log), toolTiming(o.Log, o.Now), toolDeadline(), toolRecovery(o.Log), toolScope(apps))
	bg := o.Background
	if bg == nil {
		bg = context.Background()
	}
	var bz *bazarrTools
	if apps.has(AppBazarr) {
		bz = &bazarrTools{c: o.Bazarr, apps: apps, log: o.Log, locks: newKeyLocks(AppBazarr), wait: o.AppWait, bg: bg, now: o.Now}
		bz.register(s, o.Writes)
	}
	var pw *prowlarrTools
	if apps.has(AppProwlarr) {
		pw = &prowlarrTools{c: o.Prowlarr, sonarr: o.Sonarr, radarr: o.Radarr, apps: apps, log: o.Log, locks: newKeyLocks(AppProwlarr),
			responseWait: o.ResponseWait, poll: o.CommandPoll, bg: bg, now: o.Now}
		pw.register(s, o.Writes)
	}
	var pf *profilarrTools
	if apps.has(AppProfilarr) {
		pf = &profilarrTools{c: o.Profilarr, apps: apps, log: o.Log, locks: newKeyLocks(AppProfilarr), wait: o.AppWait, poll: o.CommandPoll, bg: bg}
		pf.register(s, o.Writes)
	}
	(&reads{c: o.Sonarr, rc: o.Radarr, bz: bz, pf: pf, pw: pw, apps: apps, log: o.Log}).register(s)
	if o.Writes || o.Delete {
		t := &writeTools{apps: apps, pw: pw}
		if apps.has(AppSonarr) {
			t.s = &writes{c: o.Sonarr, apps: apps, log: o.Log, locks: newKeyLocks(AppSonarr), responseWait: o.ResponseWait, poll: o.CommandPoll, bg: bg, rel: newReleaseCache(AppSonarr, o.Now)}
		}
		if apps.has(AppRadarr) {
			t.r = &radarrWrites{c: o.Radarr, apps: apps, log: o.Log, locks: newKeyLocks(AppRadarr), responseWait: o.ResponseWait, poll: o.CommandPoll, bg: bg, rel: newReleaseCache(AppRadarr, o.Now)}
		}
		t.register(s, o.Writes, o.Delete)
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
