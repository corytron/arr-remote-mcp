// Command arr-remote-mcp is the remote MCP server for Sonarr (design §1); more apps follow (multi-app.md).
// The contract is docs/design.md. One http.Server carries /mcp, the OAuth endpoints and
// the loopback health check.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/corytron/arr-remote-mcp/internal/arr"
	"github.com/corytron/arr-remote-mcp/internal/bazarr"
	"github.com/corytron/arr-remote-mcp/internal/cli"
	"github.com/corytron/arr-remote-mcp/internal/config"
	"github.com/corytron/arr-remote-mcp/internal/datafmt"
	"github.com/corytron/arr-remote-mcp/internal/mcp"
	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/passkey"
	"github.com/corytron/arr-remote-mcp/internal/profilarr"
	"github.com/corytron/arr-remote-mcp/internal/prowlarr"
	"github.com/corytron/arr-remote-mcp/internal/radarr"
	"github.com/corytron/arr-remote-mcp/internal/session"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	"github.com/corytron/arr-remote-mcp/internal/web"
)

// version, commit and date are set at build time
// (-ldflags "-X main.version=... -X main.commit=... -X main.date=...").
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	if handled, code := adminCommand(os.Args[1:], os.Getenv, os.Stdout, os.Stderr); handled {
		os.Exit(code)
	}
	cfg, err := config.Load(os.Args[1:], os.Getenv, nil, nil)
	if err != nil {
		// The warnings map a setting's old name to its new one (D22), and
		// the error names only the new one.
		for _, w := range cfg.Warnings {
			fmt.Fprintln(os.Stderr, "warning:", w)
		}
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		os.Exit(2)
	}
	if cfg.Healthcheck {
		os.Exit(healthcheck(cfg.Listen))
	}
	log := newLogger(cfg.LogLevel)
	for _, w := range cfg.Warnings {
		log.Warn(w)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, log, nil); err != nil {
		log.Error("exiting", "err", err)
		os.Exit(1)
	}
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: l}))
}

// adminCommand runs the offline operator commands `revoke --all` and
// `passkey reset` against the oauth database. The server must be stopped (the
// database file is locked while it runs). It reports whether args named one.
func adminCommand(args []string, getenv func(string) string, out, errOut io.Writer) (handled bool, code int) {
	dir := config.DataDirFrom(getenv)
	db := filepath.Join(dir, "oauth.db")
	var cmd func(string, io.Writer) error
	var what string
	switch {
	case len(args) == 2 && args[0] == "revoke" && args[1] == "--all":
		cmd, what = cli.RevokeAll, "revoke"
	case len(args) == 2 && args[0] == "passkey" && args[1] == "reset":
		cmd, what = cli.ResetPasskeys, "reset"
	default:
		return false, 0
	}
	// Design §7.1: never write to data from a newer format, never create the file.
	exists, err := datafmt.Check(db, dir, datafmt.Current)
	if err == nil && !exists {
		err = fmt.Errorf("no data: %s does not exist or is empty, so there is nothing to %s (is %s set to the data directory?)", db, what, config.EnvDataDir)
	}
	if err == nil {
		err = cmd(db, out)
	}
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return true, 1
	}
	return true, 0
}

// healthcheck is the container's HEALTHCHECK: GET /healthz on loopback.
func healthcheck(listen string) int {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		host, port = "", "8080"
	}
	if ip, err := netip.ParseAddr(host); err != nil || !ip.IsLoopback() {
		host = "127.0.0.1"
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// ownerParts builds the owner authenticator: the passkey one (design 3.5),
// or, with --dev-insecure-owner (loopback only, enforced by config.Load), a
// stand-in that signs the caller in. sm must already have its server-side
// store set. clientIP is the oauth rate limiter's client-IP rule (late bound).
func ownerParts(cfg config.Config, sm *session.Manager, db *bolt.DB, clientIP func(*http.Request) string, site *web.Site, log *slog.Logger) (oauth.OwnerAuthenticator, error) {
	if cfg.DevInsecureOwner {
		log.Warn("DEV INSECURE OWNER: anyone who reaches this listener is the owner; loopback only")
		return devOwner{sm: sm}, nil
	}
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("public URL: %q", cfg.PublicURL)
	}
	return passkey.New(passkey.Config{RPID: u.Hostname(), Origin: cfg.PublicURL, Sessions: sm, Log: log, ClientIP: clientIP, Site: site}, db)
}

// devOwner signs every caller in. It exists only behind --dev-insecure-owner.
type devOwner struct{ sm *session.Manager }

func (d devOwner) Begin(w http.ResponseWriter, r *http.Request, returnTo string) {
	d.sm.Issue(w)
	http.Redirect(w, r, returnTo, http.StatusSeeOther)
}
func (d devOwner) Finish(w http.ResponseWriter, r *http.Request) (string, error) {
	d.sm.Issue(w)
	return "/", nil
}
func (d devOwner) SignedIn(r *http.Request) (session.Session, bool) { return d.sm.Get(r) }

// run builds everything and serves until ctx ends. ready, if non-nil,
// receives the bound address once the listener is up (tests).
func run(ctx context.Context, cfg config.Config, log *slog.Logger, ready chan<- string) error {
	sm, err := session.NewManager(cfg.SessionKey, 30*time.Minute)
	if err != nil {
		return err
	}
	// One client per configured app (multi-app.md §3); nil means off.
	var sc *sonarr.Client
	var rc *radarr.Client
	var bc *bazarr.Client
	var pc *profilarr.Client
	var wc *prowlarr.Client
	var links []*arr.Client
	if a, ok := cfg.App("sonarr"); ok {
		if sc, err = sonarr.New(sonarr.Config{URL: a.URL, APIKey: a.APIKey, Log: log}); err != nil {
			return fmt.Errorf("sonarr client: %w", err)
		}
		links = append(links, sc.Client)
	}
	if a, ok := cfg.App("radarr"); ok {
		if rc, err = radarr.New(radarr.Config{URL: a.URL, APIKey: a.APIKey, Log: log}); err != nil {
			return fmt.Errorf("radarr client: %w", err)
		}
		links = append(links, rc.Client)
	}
	if a, ok := cfg.App("prowlarr"); ok {
		if wc, err = prowlarr.New(prowlarr.Config{URL: a.URL, APIKey: a.APIKey, Log: log}); err != nil {
			return fmt.Errorf("prowlarr client: %w", err)
		}
		links = append(links, wc.Client)
	}
	if a, ok := cfg.App("bazarr"); ok {
		if bc, err = bazarr.New(bazarr.Config{URL: a.URL, APIKey: a.APIKey, Log: log}); err != nil {
			return fmt.Errorf("bazarr client: %w", err)
		}
		links = append(links, bc.Client)
	}
	if a, ok := cfg.App("profilarr"); ok {
		if pc, err = profilarr.New(profilarr.Config{URL: a.URL, APIKey: a.APIKey, Log: log}); err != nil {
			return fmt.Errorf("profilarr client: %w", err)
		}
		links = append(links, pc.Client)
	}
	if err := datafmt.PrepareDir(cfg.DataDir, version, log); err != nil {
		return err
	}
	ostore, err := oauth.OpenBoltStore(filepath.Join(cfg.DataDir, "oauth.db"))
	if err != nil {
		return fmt.Errorf("oauth store: %w", err)
	}
	defer ostore.Close()
	ss, err := session.NewBoltStore(ostore.DB())
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	sm.SetStore(ss)
	// The owner pages' layout and status strip (design §3.4): only what the
	// server already knows.
	site := &web.Site{Version: version, Writes: cfg.Writes, Delete: cfg.Delete}
	for _, c := range links {
		site.Apps = append(site.Apps, web.AppTile{Name: c.App(), Title: config.AppTitle(c.App()), Link: func() web.AppLink {
			l := c.Link()
			return web.AppLink{OK: l.Reachable, Version: l.Version}
		}})
	}
	if u, err := url.Parse(cfg.PublicURL); err == nil {
		site.Host = u.Hostname()
	}
	var as *oauth.Server
	owner, err := ownerParts(cfg, sm, ostore.DB(), func(r *http.Request) string { return as.RateLimiter().ClientIP(r) }, site, log)
	if err != nil {
		return err
	}

	clients := oauth.DefaultClients()
	for _, id := range cfg.ExtraClients {
		clients = append(clients, oauth.AllowedClient{ID: id})
	}
	scopes := oauth.ScopesFor(cfg.AppList(), cfg.Writes, cfg.Delete)
	// The scopes of each kind that this deployment offers, for the log.
	ofKind := func(verb string) (out []string) {
		for _, sc := range scopes {
			if _, v, ok := oauth.ScopeApp(sc); ok && v == verb {
				out = append(out, sc)
			}
		}
		return out
	}
	sonarrOnly := len(cfg.AppList()) == 1 && cfg.AppList()[0] == "sonarr"
	switch {
	case cfg.Writes && sonarrOnly: // D7: on by default
		log.Info("writes enabled: add_series, run_command and manual_import (preview first)", "scope", oauth.ScopeWrite)
	case cfg.Writes:
		log.Info("writes enabled (preview first): each app's write tools need its write scope", "scopes", strings.Join(ofKind("write"), " "))
	default:
		log.Info("writes disabled (" + config.EnvWrites + "=false): read-only tools only")
	}
	switch {
	case cfg.Delete && sonarrOnly: // D8: off by default
		log.Warn("delete enabled: delete_series may delete series and, when asked, their files", "scope", oauth.ScopeDelete)
	case cfg.Delete:
		log.Warn("delete enabled: delete_series and delete_movie may delete from the library and, when asked, the files", "scopes", strings.Join(ofKind("delete"), " "))
	case sonarrOnly:
		log.Info("delete disabled (set " + config.EnvDelete + "=true to enable delete_series)")
	default:
		log.Info("delete disabled (set " + config.EnvDelete + "=true to enable the delete tools)")
	}
	as, err = oauth.New(oauth.Config{
		Issuer: cfg.Issuer(), Resource: cfg.Resource(), Scopes: scopes, Store: ostore, Owner: owner, Sessions: sm,
		CIMD: oauth.CIMDConfig{Clients: clients}, TrustedProxyHeader: cfg.ProxyHeader, TrustedProxyCIDRs: cfg.ProxyCIDRs, Log: log, Site: site,
	})
	if err != nil {
		return fmt.Errorf("oauth: %w", err)
	}
	mcpH, err := mcp.Handler(mcp.Options{Sonarr: sc, Radarr: rc, Bazarr: bc, Profilarr: pc, Prowlarr: wc, Verify: as.Verify, Resource: cfg.Resource(), Version: version, Log: log,
		Writes: cfg.Writes, Delete: cfg.Delete, Background: ctx})
	if err != nil {
		return fmt.Errorf("mcp: %w", err)
	}

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpH)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		// Liveness only: a Sonarr outage must not restart the container, and no
		// state is shown on an unauthenticated route.
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ok"}`)
	})
	for _, p := range web.AssetPaths() {
		mux.Handle(p, web.AssetHandler())
	}
	ah := as.Handler()
	for _, p := range []string{"/.well-known/", "/authorize", "/consent", "/login/", "/sessions", "/sessions/", "/token", "/revoke"} {
		mux.Handle(p, ah)
	}

	srv := &http.Server{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: mcp.DefaultResponseWait + 10*time.Second, IdleTimeout: 120 * time.Second}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	// The guard in config.Load looks at the string; check what was bound.
	if cfg.DevInsecureOwner && !config.IsLoopbackAddr(ln.Addr().String()) {
		ln.Close()
		return fmt.Errorf("--dev-insecure-owner: bound to %s, which is not loopback", ln.Addr())
	}

	bg, cancel := context.WithCancel(ctx)
	defer cancel()
	tasks := len(links) + 1 // one link monitor per app, and the OAuth purge
	done := make(chan struct{}, tasks)
	task := func(name string, f func()) {
		go func() {
			f()
			if bg.Err() == nil {
				log.Error("background task exited early", "task", name)
			}
			done <- struct{}{}
		}()
	}
	for _, c := range links {
		task(c.App()+" link", func() { c.Run(bg, arr.DefaultLinkEvery) })
	}
	task("oauth purge", func() { as.Run(bg) })

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Info("listening", "addr", ln.Addr().String(), "version", version, "commit", commit, "built", date, "resource", cfg.Resource())
	if ready != nil {
		ready <- ln.Addr().String()
	}

	select {
	case err = <-errc:
	case <-ctx.Done():
		err = nil
	}
	// One budget for draining requests and stopping the background tasks.
	log.Info("shutting down")
	sctx, c := context.WithTimeout(context.Background(), shutdownBudget)
	defer c()
	if serr := srv.Shutdown(sctx); err == nil {
		err = serr
	}
	cancel()
	for i := 0; i < tasks; i++ {
		select {
		case <-done:
		case <-sctx.Done():
			log.Warn("background tasks did not stop in time")
			return err
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

// shutdownBudget covers draining and background tasks together; compose sets
// stop_grace_period above it (design §7).
const shutdownBudget = 10 * time.Second
