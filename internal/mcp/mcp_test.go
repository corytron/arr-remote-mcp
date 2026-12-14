//lint:file-ignore U1000 the tools that use these arrive with the read and write tool PRs (design §5)

package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/corytron/sonarr-remote-mcp/internal/oauth"
	"github.com/corytron/sonarr-remote-mcp/internal/session"
	"github.com/corytron/sonarr-remote-mcp/internal/sonarr"
	"github.com/corytron/sonarr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

var update = flag.Bool("update", false, "rewrite golden files")

const (
	issuer   = "https://sonarr-mcp.example.net"
	resource = "https://sonarr-mcp.example.net/mcp"
	prmURL   = "https://sonarr-mcp.example.net/.well-known/oauth-protected-resource/mcp"
)

// authEnv is a real oauth.Server over a MemStore, so tokens go through the
// production Verify (audience, expiry).
type authEnv struct {
	as    *oauth.Server
	store *oauth.MemStore
}

type noOwner struct{}

func (noOwner) Begin(http.ResponseWriter, *http.Request, string) {}
func (noOwner) Finish(http.ResponseWriter, *http.Request) (string, error) {
	return "", errors.New("no")
}
func (noOwner) SignedIn(*http.Request) (session.Session, bool) { return session.Session{}, false }

// newAuthScopes builds the test authorization server with the given advertised scopes (nil = default).
func newAuthScopes(t *testing.T, scopes []string) authEnv {
	t.Helper()
	sm, err := session.NewManager([]byte(strings.Repeat("k", 32)), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sm.SetStore(session.NewMemStore())
	ms := oauth.NewMemStore()
	as, err := oauth.New(oauth.Config{Issuer: issuer, Resource: resource, Scopes: scopes, Store: ms, Owner: noOwner{}, Sessions: sm,
		CIMD: oauth.CIMDConfig{Clients: oauth.DefaultClients()}})
	if err != nil {
		t.Fatal(err)
	}
	return authEnv{as, ms}
}

// token stores an access token with the given audience and lifetime.
func (a authEnv) token(t *testing.T, name, aud string, ttl time.Duration) string {
	return a.tokenScope(t, name, aud, ttl, "sonarr:read offline_access")
}

func (a authEnv) tokenScope(t *testing.T, name, aud string, ttl time.Duration, scope string) string {
	t.Helper()
	tok := "tok-" + name
	h := sha256.Sum256([]byte(tok))
	rec := oauth.AccessRecord{Hash: hex.EncodeToString(h[:]), FamilyID: "fam", ClientID: "c", Audience: aud,
		Scope: scope, Expires: time.Now().Add(ttl)}
	if err := a.store.PutGrant("code", oauth.Family{ID: "fam"}, oauth.RefreshRecord{Hash: "r" + name, FamilyID: "fam"}, rec); err != nil {
		t.Fatal(err)
	}
	return tok
}

// rig is the full HTTP surface: /mcp plus the AS's discovery documents,
// over a fake Sonarr.
type rig struct {
	srv  *httptest.Server
	auth authEnv
	good string
	fake *fake.Server
}

func newRig(t *testing.T, mod func(*Options)) *rig {
	t.Helper()
	f := fake.New()
	t.Cleanup(f.Close)
	sc, err := sonarr.New(sonarr.Config{URL: f.URL, APIKey: fake.Key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Sonarr: sc, Resource: resource, Version: "test", Log: slog.New(slog.DiscardHandler)}
	if mod != nil {
		mod(&o)
	}
	a := newAuthScopes(t, oauth.ScopesFor(o.Writes, o.Delete))
	if o.Verify == nil {
		o.Verify = a.as.Verify
	}
	h, err := Handler(o)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", h)
	mux.Handle("/.well-known/", a.as.Handler())
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &rig{srv, a, a.tokenScope(t, "good", resource, time.Hour, strings.Join(oauth.ScopesFor(o.Writes, o.Delete), " ")), f}
}

type bearer struct{ tok string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

func (r *rig) session(t *testing.T) *sdk.ClientSession {
	t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: r.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{r.good}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func structured(t *testing.T, res *sdk.CallToolResult) map[string]any {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool error: %v", text(res))
	}
	b, _ := json.Marshal(res.StructuredContent)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func text(res *sdk.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// golden compares the pretty JSON of v with testdata/golden/<name>.json.
func golden(t *testing.T, name string, v any) {
	t.Helper()
	b, _ := json.MarshalIndent(v, "", "  ")
	got := string(b) + "\n"
	p := filepath.Join("testdata", "golden", name+".json")
	if *update {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if string(want) != got {
		t.Fatalf("golden %s differs:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// ---- discovery and auth (design §3.1) ----

func TestDiscoveryFlow(t *testing.T) {
	r := newRig(t, nil)
	resp, err := http.Post(r.srv.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status %d, want 401", resp.StatusCode)
	}
	if got, want := resp.Header.Get("WWW-Authenticate"), `Bearer resource_metadata="`+prmURL+`", scope="sonarr:read"`; got != want {
		t.Fatalf("WWW-Authenticate = %q, want %q", got, want)
	}
	// Follow the challenge: the document's path on the test server.
	d, err := http.Get(r.srv.URL + strings.TrimPrefix(prmURL, issuer))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Body.Close()
	var prm struct {
		Resource string   `json:"resource"`
		AS       []string `json:"authorization_servers"`
	}
	if err := json.NewDecoder(d.Body).Decode(&prm); err != nil {
		t.Fatal(err)
	}
	if prm.Resource != resource || len(prm.AS) == 0 || prm.AS[0] != issuer {
		t.Fatalf("PRM = %+v", prm)
	}
}

func TestTokenRefusals(t *testing.T) {
	r := newRig(t, nil)
	cases := map[string]string{
		"wrong audience": r.auth.token(t, "aud", "https://other.example.net/mcp", time.Hour),
		"expired":        r.auth.token(t, "old", resource, -time.Minute),
		"unknown":        "not-a-token",
	}
	for name, tok := range cases {
		req, _ := http.NewRequest("POST", r.srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		wa := resp.Header.Get("WWW-Authenticate")
		if resp.StatusCode != 401 || !strings.Contains(wa, `error="invalid_token"`) || !strings.Contains(wa, `resource_metadata="`+prmURL+`"`) {
			t.Errorf("%s: status %d, WWW-Authenticate %q", name, resp.StatusCode, wa)
		}
	}
}

func TestScopeRequired(t *testing.T) {
	r := newRig(t, nil)
	tok := r.auth.tokenScope(t, "offline", resource, time.Hour, "offline_access")
	req, _ := http.NewRequest("POST", r.srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if wa := resp.Header.Get("WWW-Authenticate"); resp.StatusCode != 403 || !strings.Contains(wa, `error="insufficient_scope"`) {
		t.Fatalf("status %d, WWW-Authenticate %q", resp.StatusCode, wa)
	}
}

func TestAudienceCheckedByHandlerToo(t *testing.T) {
	// A Verify that wrongly accepts any audience must still be refused.
	r := newRig(t, func(o *Options) {
		o.Verify = func(string) (oauth.TokenInfo, error) {
			return oauth.TokenInfo{Expiration: time.Now().Add(time.Hour), Audience: "https://other.example.net/mcp"}, nil
		}
	})
	req, _ := http.NewRequest("POST", r.srv.URL+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer anything")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestCrossOriginRefused(t *testing.T) {
	r := newRig(t, nil)
	req, _ := http.NewRequest("POST", r.srv.URL+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+r.good)
	req.Header.Set("Origin", "https://evil.example.org")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-origin status %d, want 403", resp.StatusCode)
	}
}

func TestInstructionsFollowOptions(t *testing.T) {
	for _, tc := range []struct {
		writes, del bool
		want, not   []string
	}{
		{false, false, nil, []string{"add series", "delete a series"}},
		{true, false, []string{"add series, run searches"}, []string{"delete a series"}},
		{true, true, []string{"add series", "delete a series"}, nil},
	} {
		r := newRig(t, func(o *Options) { o.Writes, o.Delete = tc.writes, tc.del })
		cs := r.session(t)
		in := cs.InitializeResult().Instructions
		for _, w := range tc.want {
			if !strings.Contains(in, w) {
				t.Errorf("%v/%v: lacks %q: %s", tc.writes, tc.del, w, in)
			}
		}
		for _, n := range tc.not {
			if strings.Contains(in, n) {
				t.Errorf("%v/%v: has %q: %s", tc.writes, tc.del, n, in)
			}
		}
		if !strings.Contains(in, "untrusted data") {
			t.Error("no untrusted-data note")
		}
	}
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The server info carries our icon, same-origin with the MCP URL (#68).
func TestServerIcons(t *testing.T) {
	icons := serverIcons("https://sonarr-mcp.example.net/mcp")
	if len(icons) != 3 || icons[0].Source != "https://sonarr-mcp.example.net/assets/icon-256.png" ||
		icons[1].Sizes[0] != "512x512" || icons[2].Source != "https://sonarr-mcp.example.net/favicon.svg" {
		t.Fatalf("icons: %+v", icons)
	}
	if serverIcons("http://sonarr-mcp.example.net/mcp") != nil || serverIcons("") != nil {
		t.Fatal("icons for a non-https resource")
	}
}
