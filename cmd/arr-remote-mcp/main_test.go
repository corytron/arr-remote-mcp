package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/config"
	"github.com/corytron/arr-remote-mcp/internal/datafmt"
	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/test/fake"
)

func testConfig(t *testing.T, s *fake.Server) config.Config {
	return config.Config{
		Listen: "127.0.0.1:0", PublicURL: "https://arr-mcp.example.net",
		Apps:    []config.AppConfig{{Name: "sonarr", URL: s.URL, APIKey: fake.Key}},
		DataDir: t.TempDir(), SessionKey: []byte(strings.Repeat("s", 32)), LogLevel: "info", Writes: true,
	}
}

func TestProductionOwnerIsPasskey(t *testing.T) {
	s := fake.New()
	defer s.Close()
	cfg := testConfig(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), ready) }()
	base := "http://" + <-ready
	resp, err := http.Get(base + "/sessions")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "Set up your passkey") {
		t.Fatalf("/sessions = %d %q", resp.StatusCode, body)
	}
	cancel()
	<-done
}

func TestAdminCommands(t *testing.T) {
	dir := t.TempDir()
	getenv := func(string) string { return dir }
	var out, errOut strings.Builder
	db := filepath.Join(dir, "oauth.db")
	// A missing file: nothing to do, exit 1, and the file is not created.
	for _, args := range [][]string{{"revoke", "--all"}, {"passkey", "reset"}} {
		errOut.Reset()
		if handled, code := adminCommand(args, getenv, &out, &errOut); !handled || code != 1 || !strings.Contains(errOut.String(), "nothing to") {
			t.Fatalf("%v on a missing file: handled=%v code=%d %q", args, handled, code, errOut.String())
		}
		if _, err := os.Stat(db); !os.IsNotExist(err) {
			t.Fatalf("%v created oauth.db", args)
		}
	}
	st, err := oauth.OpenBoltStore(db)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	for _, args := range [][]string{{"revoke", "--all"}, {"passkey", "reset"}} {
		if handled, code := adminCommand(args, getenv, &out, &errOut); !handled || code != 0 {
			t.Fatalf("%v: handled=%v code=%d %s", args, handled, code, errOut.String())
		}
	}
	// Data from a newer format: refused, file unchanged.
	if err := datafmt.Stamp(db, datafmt.Meta{Format: datafmt.Current + 1, App: "v99"}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(db)
	for _, args := range [][]string{{"revoke", "--all"}, {"passkey", "reset"}} {
		errOut.Reset()
		if _, code := adminCommand(args, getenv, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "this build reads up to") {
			t.Fatalf("%v on newer data: code=%d %q", args, code, errOut.String())
		}
	}
	if after, _ := os.ReadFile(db); string(after) != string(before) {
		t.Fatal("an admin command wrote to newer data")
	}
	if handled, _ := adminCommand([]string{"healthcheck"}, getenv, &out, &errOut); handled {
		t.Fatal("healthcheck must not be an admin command")
	}
}

func TestServeAndShutdown(t *testing.T) {
	s := fake.New()
	defer s.Close()
	cfg := testConfig(t, s)
	cfg.DevInsecureOwner = true
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), ready) }()
	base := "http://" + <-ready

	resp, err := http.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	var hz map[string]any
	json.NewDecoder(resp.Body).Decode(&hz)
	resp.Body.Close()
	if resp.StatusCode != 200 || hz["status"] != "ok" || len(hz) != 1 {
		t.Fatalf("healthz: %d %v", resp.StatusCode, hz)
	}
	if healthcheck(strings.TrimPrefix(base, "http://")) != 0 {
		t.Error("healthcheck subcommand failed")
	}

	resp, err = http.Post(base+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if want := `Bearer resource_metadata="https://arr-mcp.example.net/.well-known/oauth-protected-resource/mcp", scope="sonarr:read"`; resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") != want {
		t.Fatalf("/mcp: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	for _, p := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-authorization-server"} {
		r, err := http.Get(base + p)
		if err != nil || r.StatusCode != 200 {
			t.Errorf("%s: %v %v", p, err, r)
		}
		r.Body.Close()
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no shutdown")
	}
	for _, f := range []string{"oauth.db"} {
		if _, err := os.Stat(filepath.Join(cfg.DataDir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// With Sonarr and Radarr configured the server starts a client and a link
// monitor for each, names both read scopes, shows a tile per app, and still
// stops cleanly (multi-app.md §3, §4, §8).
func TestServeTwoApps(t *testing.T) {
	s, r := fake.New(), fake.NewRadarr()
	defer s.Close()
	defer r.Close()
	cfg := testConfig(t, s)
	cfg.Apps = append(cfg.Apps, config.AppConfig{Name: "radarr", URL: r.URL, APIKey: fake.RadarrKey})
	cfg.DevInsecureOwner = true
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), ready) }()
	var base string
	select {
	case a := <-ready:
		base = "http://" + a
	case err := <-done:
		t.Fatalf("did not start: %v", err)
	}

	resp, err := http.Post(base+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if want := `Bearer resource_metadata="https://arr-mcp.example.net/.well-known/oauth-protected-resource/mcp", scope="sonarr:read radarr:read"`; resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") != want {
		t.Fatalf("/mcp: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	resp, err = http.Get(base + "/.well-known/oauth-protected-resource/mcp")
	if err != nil {
		t.Fatal(err)
	}
	var prm struct {
		Scopes []string `json:"scopes_supported"`
	}
	json.NewDecoder(resp.Body).Decode(&prm)
	resp.Body.Close()
	if got := strings.Join(prm.Scopes, " "); got != "sonarr:read sonarr:write radarr:read radarr:write offline_access" {
		t.Fatalf("scopes_supported: %q", got)
	}
	// Each link monitor reads its app's status once at start.
	deadline := time.Now().Add(5 * time.Second)
	for r.Count("GET /api/v3/system/status") == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if r.Count("GET /api/v3/system/status") == 0 {
		t.Error("Radarr's link was never checked")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no shutdown")
	}
}

// A server with Bazarr beside Sonarr advertises Bazarr's scopes (no delete
// scope: Bazarr has no delete tool) and checks Bazarr's link at start.
func TestServeBazarr(t *testing.T) {
	s, b := fake.New(), fake.NewBazarr()
	defer s.Close()
	defer b.Close()
	cfg := testConfig(t, s)
	cfg.Apps = append(cfg.Apps, config.AppConfig{Name: "bazarr", URL: b.URL, APIKey: fake.BazarrKey})
	cfg.Delete = true
	cfg.DevInsecureOwner = true
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), ready) }()
	var base string
	select {
	case a := <-ready:
		base = "http://" + a
	case err := <-done:
		t.Fatalf("did not start: %v", err)
	}
	resp, err := http.Get(base + "/.well-known/oauth-protected-resource/mcp")
	if err != nil {
		t.Fatal(err)
	}
	var prm struct {
		Scopes []string `json:"scopes_supported"`
	}
	json.NewDecoder(resp.Body).Decode(&prm)
	resp.Body.Close()
	if got := strings.Join(prm.Scopes, " "); got != "sonarr:read sonarr:write sonarr:delete bazarr:read bazarr:write offline_access" {
		t.Fatalf("scopes_supported: %q", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for b.Count("GET /api/system/status") == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if b.Count("GET /api/system/status") == 0 {
		t.Error("Bazarr's link was never checked")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no shutdown")
	}
}

// A server with Profilarr beside Sonarr starts, and advertises Profilarr's
// read and write scopes.
func TestServeProfilarr(t *testing.T) {
	s, p := fake.New(), fake.NewProfilarr()
	defer s.Close()
	defer p.Close()
	cfg := testConfig(t, s)
	cfg.Apps = append(cfg.Apps, config.AppConfig{Name: "profilarr", URL: p.URL, APIKey: fake.ProfilarrKey})
	cfg.DevInsecureOwner = true
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), ready) }()
	var base string
	select {
	case a := <-ready:
		base = "http://" + a
	case err := <-done:
		t.Fatalf("did not start: %v", err)
	}
	resp, err := http.Get(base + "/.well-known/oauth-protected-resource/mcp")
	if err != nil {
		t.Fatal(err)
	}
	var prm struct {
		Scopes []string `json:"scopes_supported"`
	}
	json.NewDecoder(resp.Body).Decode(&prm)
	resp.Body.Close()
	if got := strings.Join(prm.Scopes, " "); got != "sonarr:read sonarr:write profilarr:read profilarr:write offline_access" {
		t.Fatalf("scopes_supported: %q", got)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no shutdown")
	}
}

// Prowlarr joins like any app: its scopes are advertised once it is configured.
func TestServeProwlarr(t *testing.T) {
	s, p := fake.New(), fake.NewProwlarr()
	defer s.Close()
	defer p.Close()
	cfg := testConfig(t, s)
	cfg.Apps = append(cfg.Apps, config.AppConfig{Name: "prowlarr", URL: p.URL, APIKey: fake.ProwlarrKey})
	cfg.DevInsecureOwner = true
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), ready) }()
	var base string
	select {
	case a := <-ready:
		base = "http://" + a
	case err := <-done:
		t.Fatalf("did not start: %v", err)
	}
	resp, err := http.Get(base + "/.well-known/oauth-protected-resource/mcp")
	if err != nil {
		t.Fatal(err)
	}
	var prm struct {
		Scopes []string `json:"scopes_supported"`
	}
	json.NewDecoder(resp.Body).Decode(&prm)
	resp.Body.Close()
	if got := strings.Join(prm.Scopes, " "); got != "sonarr:read sonarr:write prowlarr:read prowlarr:write offline_access" {
		t.Fatalf("scopes_supported: %q", got)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no shutdown")
	}
}
