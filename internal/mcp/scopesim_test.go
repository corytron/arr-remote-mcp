package mcp

// Go parity for gpu-toolkit scopesim, the GPU Monte Carlo of permissions
// across configuration changes (design §3.1, multi-app.md §4, D23, D27, D29).
// This is the tool half: each trace says which configuration the server runs
// (the apps, writes, delete), which scopes the token carries under it, and,
// for three tool calls, what the port answered. The replay builds one real
// server per distinct configuration (fake apps, as allApps does), mints a
// token carrying exactly those scopes, makes the call and classifies the
// answer. The grant half is internal/oauth/scopesim_test.go, reading the
// same traces (testdata/scopesim under internal/oauth).
//
// SCOPESIM_TRACES=<dir> replays another directory (the 2,000 of a full run).

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	"github.com/corytron/arr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type scopesimConf struct {
	Apps   []string `json:"apps"`
	Writes bool     `json:"writes"`
	Del    bool     `json:"del"`
}

func (c scopesimConf) key() string {
	return fmt.Sprintf("%s|%t|%t", strings.Join(c.Apps, ","), c.Writes, c.Del)
}

type scopesimCall struct {
	Tool string  `json:"tool"`
	App  *string `json:"app"`
	Out  string  `json:"out"`
}

type scopesimTrace struct {
	Name  string         `json:"name"`
	B     scopesimConf   `json:"b"`
	Carry []string       `json:"carry"`
	Calls []scopesimCall `json:"calls"`
}

// scopesimFakes are the five fake apps, shared by every configuration: each
// configuration only chooses which clients its server gets.
type scopesimFakes struct {
	add map[string]func(*Options)
}

func newScopesimFakes(t *testing.T) *scopesimFakes {
	t.Helper()
	f := fake.New()
	t.Cleanup(f.Close)
	sc, err := sonarr.New(sonarr.Config{URL: f.URL, APIKey: fake.Key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	_, addR := withRadarr(t)
	_, addW := withProwlarr(t)
	_, addB := withBazarr(t)
	_, addP := withProfilarr(t)
	return &scopesimFakes{add: map[string]func(*Options){
		"sonarr": func(o *Options) { o.Sonarr = sc }, "radarr": addR, "prowlarr": addW, "bazarr": addB, "profilarr": addP}}
}

// scopesimServer is one configuration's /mcp with its token store.
type scopesimServer struct {
	auth authEnv
	srv  *httptest.Server
	cs   map[string]*sdk.ClientSession
	n    int
}

func newScopesimServer(t *testing.T, fk *scopesimFakes, c scopesimConf) *scopesimServer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	o := Options{Resource: resource, Version: "test", Log: slog.New(slog.DiscardHandler), Writes: c.Writes, Delete: c.Del,
		CommandPoll: 5 * time.Millisecond, ResponseWait: 300 * time.Millisecond, AppWait: 300 * time.Millisecond, Background: ctx}
	for _, a := range c.Apps {
		fk.add[a](&o)
	}
	a := newAuthScopes(t, oauth.ScopesFor(c.Apps, c.Writes, c.Del))
	o.Verify = a.as.Verify
	h, err := Handler(o)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &scopesimServer{auth: a, srv: srv, cs: map[string]*sdk.ClientSession{}}
}

// session connects with a token that carries exactly scopes. ok is false when
// /mcp itself refuses the token (no configured app's read scope, multi-app.md §4).
func (s *scopesimServer) session(t *testing.T, scopes []string) (*sdk.ClientSession, bool) {
	t.Helper()
	k := strings.Join(scopes, " ")
	if cs, ok := s.cs[k]; ok {
		return cs, cs != nil
	}
	s.n++
	tok := s.auth.tokenScope(t, fmt.Sprintf("sim-%d", s.n), resource, time.Hour, k)
	c := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &sdk.StreamableClientTransport{
		Endpoint: s.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		s.cs[k] = nil
		return nil, false
	}
	t.Cleanup(func() { cs.Close() })
	s.cs[k] = cs
	return cs, true
}

// scopesimClass names the answer of a tool call by the cause the contract
// cares about (S7): a scope refusal, an app that is off, a tool that does not
// exist, an app value that names nothing here, or anything else (the tool ran,
// or failed on its input after the scope checks).
func scopesimClass(res *sdk.CallToolResult, err error) (string, string) {
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unknown tool") {
			return "unknown_tool", err.Error()
		}
		return "runs", err.Error()
	}
	if !res.IsError {
		return "runs", "ok"
	}
	var e struct {
		Error struct{ Code, Message string }
	}
	raw := text(res)
	if json.Unmarshal([]byte(raw), &e) != nil {
		return "runs", raw
	}
	switch e.Error.Code {
	case CodeInsufficientScope:
		return "insufficient_scope", raw
	case CodeAppNotConfigured:
		return "app_not_configured", raw
	case CodeInvalidInput:
		if e.Error.Message == "Unknown tool." {
			return "unknown_tool", raw
		}
		if strings.HasPrefix(e.Error.Message, "app is required") || strings.HasPrefix(e.Error.Message, "app must be one of") {
			return "invalid_app", raw
		}
	}
	return "runs", raw
}

func scopesimArgs(app *string) map[string]any {
	if app == nil {
		return map[string]any{}
	}
	return map[string]any{"app": *app}
}

func scopesimCallTool(t *testing.T, cs *sdk.ClientSession, tool string, app *string) (string, string) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: scopesimArgs(app)})
	if tool == "get_overview" && err == nil && !res.IsError {
		// S8: a section for each app the token may read, the others in not_granted.
		b, _ := json.Marshal(res.StructuredContent)
		var m map[string]json.RawMessage
		_ = json.Unmarshal(b, &m)
		var sections []string
		for _, a := range knownApps {
			if v, ok := m[a]; ok && string(v) != "null" {
				sections = append(sections, a)
			}
		}
		var ng []string
		_ = json.Unmarshal(m["not_granted"], &ng)
		s := "overview:" + strings.Join(sections, ",") + "|" + strings.Join(ng, ",")
		return s, s
	}
	return scopesimClass(res, err)
}

func scopesimLoad(t *testing.T) []scopesimTrace {
	t.Helper()
	dir := filepath.Join("..", "oauth", "testdata", "scopesim")
	if d := os.Getenv("SCOPESIM_TRACES"); d != "" {
		dir = d
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) == 0 {
		t.Fatalf("no traces under %s", dir)
	}
	var out []scopesimTrace
	for _, fn := range files {
		b, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		var tr scopesimTrace
		if err := json.Unmarshal(b, &tr); err != nil {
			t.Fatalf("%s: %v", fn, err)
		}
		out = append(out, tr)
	}
	return out
}

func TestScopesimTraces(t *testing.T) {
	trs := scopesimLoad(t)
	fk := newScopesimFakes(t)
	servers := map[string]*scopesimServer{}
	bad, calls := 0, 0
	for _, tr := range trs {
		var errs []string
		var s *scopesimServer
		for i, c := range tr.Calls {
			if tr.Carry == nil {
				// No token was ever granted: nothing to call. The port says so.
				if c.Out != "refused" {
					errs = append(errs, fmt.Sprintf("call %d: port %q with no token", i, c.Out))
				}
				continue
			}
			if s == nil {
				k := tr.B.key()
				if servers[k] == nil {
					servers[k] = newScopesimServer(t, fk, tr.B)
				}
				s = servers[k]
			}
			cs, ok := s.session(t, tr.Carry)
			got, raw := "refused", ""
			if ok {
				got, raw = scopesimCallTool(t, cs, c.Tool, c.App)
			}
			calls++
			if got != c.Out {
				app := "<none>"
				if c.App != nil {
					app = *c.App
				}
				errs = append(errs, fmt.Sprintf("call %d %s app=%s: server %q (%.90s), port %q", i, c.Tool, app, got, raw, c.Out))
			}
		}
		if len(errs) > 0 {
			bad++
			if bad <= 8 {
				t.Errorf("%s (config %s, carry %v): %s", tr.Name, tr.B.key(), tr.Carry, strings.Join(errs, "; "))
			}
		}
	}
	t.Logf("%d traces (%d calls, %d configurations), %d mismatching", len(trs), calls, len(servers), bad)
	if calls == 0 {
		t.Fatal("no tool call was compared")
	}
}

// TestScopesimProbe prints, for every tool, what the real server answers a
// call with no arguments and with each app value, for a token that reads
// everything and one that also writes and deletes: the table the port's
// "scope check before input check" rule is taken from. SCOPESIM_PROBE=1.
func TestScopesimProbe(t *testing.T) {
	if os.Getenv("SCOPESIM_PROBE") == "" {
		t.Skip("set SCOPESIM_PROBE=1")
	}
	fk := newScopesimFakes(t)
	for _, c := range []scopesimConf{{knownApps, true, true}, {[]string{"sonarr"}, true, true}, {[]string{"prowlarr"}, true, true}} {
		s := newScopesimServer(t, fk, c)
		var reads, all []string
		for _, a := range knownApps {
			reads = append(reads, oauth.Scope(a, "read"))
		}
		all = append(append(all, reads...), oauth.ScopesFor(knownApps, true, true)...)
		var names []string
		for n := range toolApps {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, tok := range [][]string{reads, all} {
			cs, _ := s.session(t, tok)
			for _, n := range names {
				var row []string
				for _, app := range append([]string{""}, append(append([]string{}, knownApps...), "zzz")...) {
					var ap *string
					if app != "" {
						ap = &app
					}
					cl, raw := scopesimCallTool(t, cs, n, ap)
					if os.Getenv("SCOPESIM_PROBE") == "2" {
						cl += "[" + raw[:min(len(raw), 70)] + "]"
					}
					row = append(row, cl)
				}
				t.Logf("%s writes=%t scopes=%d %-24s %s", c.key(), c.Writes, len(tok), n, strings.Join(row, " "))
			}
		}
	}
}
