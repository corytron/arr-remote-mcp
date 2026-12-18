package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/bazarr"
	"github.com/corytron/arr-remote-mcp/internal/radarr"
	"github.com/corytron/arr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// withRadarr adds a Radarr client over a fake Radarr to a rig's options.
func withRadarr(t *testing.T) (*fake.Radarr, func(*Options)) {
	t.Helper()
	f := fake.NewRadarr()
	t.Cleanup(f.Close)
	rc, err := radarr.New(radarr.Config{URL: f.URL, APIKey: fake.RadarrKey, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return f, func(o *Options) { o.Radarr = rc }
}

// twoApps is a rig with Sonarr and Radarr, writes and delete on.
func twoApps(t *testing.T) (*rig, *fake.Radarr) {
	t.Helper()
	f, add := withRadarr(t)
	return newRig(t, func(o *Options) { add(o); o.Writes, o.Delete = true, true }), f
}

// withBazarr adds a Bazarr client over a fake Bazarr to a rig's options.
func withBazarr(t *testing.T) (*fake.Bazarr, func(*Options)) {
	t.Helper()
	f := fake.NewBazarr()
	t.Cleanup(f.Close)
	bc, err := bazarr.New(bazarr.Config{URL: f.URL, APIKey: fake.BazarrKey, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return f, func(o *Options) { o.Bazarr = bc }
}

// threeApps is a rig with Sonarr, Radarr and Bazarr, writes and delete on.
func threeApps(t *testing.T) (*rig, *fake.Radarr, *fake.Bazarr) {
	t.Helper()
	fr, addR := withRadarr(t)
	fb, addB := withBazarr(t)
	return newRig(t, func(o *Options) { addR(o); addB(o); o.Writes, o.Delete = true, true }), fr, fb
}

// bazarrOnly is a rig with Bazarr alone, writes on.
func bazarrOnly(t *testing.T, mod ...func(*Options)) (*rig, *fake.Bazarr) {
	t.Helper()
	f, add := withBazarr(t)
	return newRig(t, func(o *Options) {
		add(o)
		o.Sonarr, o.Writes = nil, true
		for _, m := range mod {
			m(o)
		}
	}), f
}

// radarrOnly is a rig with Radarr alone.
func radarrOnly(t *testing.T) (*rig, *fake.Radarr) {
	t.Helper()
	f, add := withRadarr(t)
	return newRig(t, func(o *Options) { add(o); o.Sonarr = nil }), f
}

func toolNames(t *testing.T, cs *sdk.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tl := range res.Tools {
		out = append(out, tl.Name)
	}
	return out
}

// The scope guard refuses a tool it does not know, so every registered tool
// must say which apps it serves.
func TestEveryToolHasApps(t *testing.T) {
	two, _ := twoApps(t)
	three, _, _ := threeApps(t)
	for _, r := range []*rig{two, three} {
		for _, name := range toolNames(t, r.session(t)) {
			if name != "get_overview" && len(toolApps[name]) == 0 {
				t.Errorf("%s is registered but not in toolApps", name)
			}
		}
	}
}

// A tool name the scope guard does not know is refused, never passed on.
func TestUnknownToolIsRefused(t *testing.T) {
	r, _ := twoApps(t)
	res, err := r.session(t).CallTool(t.Context(), &sdk.CallToolParams{Name: "not_a_tool"})
	if err == nil && !res.IsError {
		t.Fatalf("an unknown tool ran: %s", text(res))
	}
}

// /mcp wants a token with one configured app's read scope, and its 401
// names them all (multi-app.md §4).
func TestTwoAppChallengeAndScope(t *testing.T) {
	r, _ := twoApps(t)
	post := func(tok string) *http.Response {
		req, _ := http.NewRequest("POST", r.srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	resp := post("")
	if got, want := resp.Header.Get("WWW-Authenticate"), `Bearer resource_metadata="`+prmURL+`", scope="sonarr:read radarr:read"`; resp.StatusCode != 401 || got != want {
		t.Fatalf("%d WWW-Authenticate = %q, want %q", resp.StatusCode, got, want)
	}
	resp = post("not-a-token")
	if wa := resp.Header.Get("WWW-Authenticate"); resp.StatusCode != 401 || !strings.Contains(wa, `error="invalid_token"`) || !strings.Contains(wa, `scope="sonarr:read radarr:read"`) {
		t.Fatalf("bad token: %d %q", resp.StatusCode, wa)
	}
	resp = post(r.auth.tokenScope(t, "offline", resource, time.Hour, "offline_access"))
	if wa := resp.Header.Get("WWW-Authenticate"); resp.StatusCode != 403 || !strings.Contains(wa, `error="insufficient_scope"`) || !strings.Contains(wa, `scope="sonarr:read radarr:read"`) {
		t.Fatalf("no read scope: %d %q", resp.StatusCode, wa)
	}
	for _, sc := range []string{"sonarr:read", "radarr:read"} {
		if resp = post(r.auth.tokenScope(t, sc, resource, time.Hour, sc)); resp.StatusCode != 200 {
			t.Fatalf("%s alone: %d", sc, resp.StatusCode)
		}
	}
}

// A tool answers only for an app the token may read (multi-app.md §4): a
// connection made for Sonarr gains nothing when Radarr is added.
func TestToolScopePerApp(t *testing.T) {
	r, fr := twoApps(t)
	old := r.sessionAs(t, r.auth.tokenScope(t, "old", resource, time.Hour, "sonarr:read sonarr:write offline_access"))
	before := len(fr.Seen())
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_queue", map[string]any{"app": "radarr"}},
		{"get_health", map[string]any{"app": "radarr"}},
		{"list_movies", nil},
	} {
		res := call(t, old, c.tool, c.args)
		if code := errCode(t, res); code != CodeInsufficientScope {
			t.Errorf("%s: %s, want %s", c.tool, code, CodeInsufficientScope)
		}
		if !strings.Contains(text(res), "radarr:read") || !strings.Contains(text(res), "Reconnect") {
			t.Errorf("%s: the message does not say how to fix it: %s", c.tool, text(res))
		}
	}
	if n := len(fr.Seen()); n != before {
		t.Fatalf("Radarr was asked %d times for a connection without radarr:read", n-before)
	}
	// Sonarr still answers, and the overview says what is not granted.
	if m := structured(t, call(t, old, "list_queue", map[string]any{"app": "sonarr"})); m["app"] != "sonarr" {
		t.Fatalf("list_queue sonarr: %v", m["app"])
	}
	m := structured(t, call(t, old, "get_overview", nil))
	if ng, _ := json.Marshal(m["not_granted"]); string(ng) != `["radarr"]` || m["radarr"] != nil || m["sonarr"] == nil {
		t.Fatalf("overview: not_granted %s, radarr %v", ng, m["radarr"])
	}
	if n := len(fr.Seen()); n != before {
		t.Fatalf("get_overview asked Radarr %d times without radarr:read", n-before)
	}

	// The other way round: Radarr only.
	movies := r.sessionAs(t, r.auth.tokenScope(t, "movies", resource, time.Hour, "radarr:read"))
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"list_series", nil},
		{"list_queue", map[string]any{"app": "sonarr"}},
		{"run_command", map[string]any{"app": "sonarr", "name": "RssSync"}},
		{"add_series", map[string]any{"tvdb_id": 1}},
	} {
		if code := errCode(t, call(t, movies, c.tool, c.args)); code != CodeInsufficientScope {
			t.Errorf("%s: %s, want %s", c.tool, code, CodeInsufficientScope)
		}
	}
	m = structured(t, call(t, movies, "get_overview", nil))
	if ng, _ := json.Marshal(m["not_granted"]); string(ng) != `["sonarr"]` || m["sonarr"] != nil || m["radarr"] == nil {
		t.Fatalf("overview: not_granted %s, sonarr %v", ng, m["sonarr"])
	}
}

// app is required when a tool serves two configured apps, optional with
// one, and never defaulted (multi-app.md §5.1).
func TestAppArgument(t *testing.T) {
	r, _ := twoApps(t)
	cs := r.session(t)
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		b, _ := json.Marshal(tl.InputSchema)
		var sch struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(b, &sch); err != nil {
			t.Fatal(err)
		}
		app, has := sch.Properties["app"]
		switch apps := toolApps[tl.Name]; {
		case len(apps) < 2:
			if has && len(app.Enum) != 1 {
				t.Errorf("%s: app enum %v for a one-app tool", tl.Name, app.Enum)
			}
		default:
			// The enum is the tool's apps that are configured here.
			var want []string
			for _, a := range apps {
				if a == AppSonarr || a == AppRadarr {
					want = append(want, a)
				}
			}
			if !has || !slices.Equal(app.Enum, want) || !slices.Contains(sch.Required, "app") {
				t.Errorf("%s: app enum %v required %v, want %v required", tl.Name, app.Enum, sch.Required, want)
			}
		}
	}
	// Without app the call is refused before anything is asked: by the scope
	// guard, which runs before the SDK checks the schema. Either way it is an
	// error and names app.
	_, err = cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "list_queue"})
	if err == nil {
		res := call(t, cs, "list_queue", nil)
		if !res.IsError || !strings.Contains(text(res), "app") {
			t.Fatalf("list_queue without app: %s", text(res))
		}
	} else if !strings.Contains(err.Error(), "app") {
		t.Fatalf("list_queue without app: %v", err)
	}

	// One app: optional, and the answer names it.
	one := newRig(t, nil).session(t)
	if m := structured(t, call(t, one, "list_queue", nil)); m["app"] != "sonarr" {
		t.Fatalf("sonarr only, no app: %v", m["app"])
	}
	if m := structured(t, call(t, one, "list_queue", map[string]any{"app": "sonarr"})); m["app"] != "sonarr" {
		t.Fatalf("sonarr only, app given: %v", m["app"])
	}
}

func TestPickApp(t *testing.T) {
	both, son := appSet{AppSonarr, AppRadarr}, appSet{AppSonarr}
	for _, c := range []struct {
		apps        appSet
		tool, given string
		want, code  string
	}{
		{both, "list_queue", "radarr", "radarr", ""},
		{both, "list_queue", "", "", CodeInvalidInput},
		{both, "list_queue", "bazarr", "", CodeInvalidInput},
		{son, "list_queue", "", "sonarr", ""},
		{son, "list_queue", "radarr", "", CodeAppNotConfigured},
		{both, "list_series", "", "sonarr", ""},
		{both, "run_command", "radarr", "radarr", ""},
		{both, "add_movie", "", "radarr", ""},
		{both, "add_series", "radarr", "", CodeInvalidInput},
	} {
		got, terr := c.apps.pick(c.tool, c.given)
		code := ""
		if terr != nil {
			code = terr.Code
		}
		if got != c.want || code != c.code {
			t.Errorf("%v pick(%s, %q) = %q %q, want %q %q", c.apps, c.tool, c.given, got, code, c.want, c.code)
		}
	}
}

// Radarr alone: no Sonarr tool is registered, and the shared tools serve Radarr.
func TestRadarrOnlyTools(t *testing.T) {
	r, _ := radarrOnly(t)
	names := toolNames(t, r.session(t))
	for _, n := range names {
		if !slices.Contains(toolApps[n], AppRadarr) && n != "get_overview" {
			t.Errorf("%s is registered without Sonarr", n)
		}
	}
	for _, n := range []string{"get_overview", "get_health", "list_queue", "get_history"} {
		if !slices.Contains(names, n) {
			t.Errorf("%s is missing", n)
		}
	}
	resp, err := http.Post(r.srv.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got, want := resp.Header.Get("WWW-Authenticate"), `Bearer resource_metadata="`+prmURL+`", scope="radarr:read"`; got != want {
		t.Fatalf("WWW-Authenticate = %q, want %q", got, want)
	}
}

// Lock keys and release keys carry their app (multi-app.md §5.1, D17).
func TestKeysCarryApp(t *testing.T) {
	a, b := newKeyLocks(AppSonarr), newKeyLocks(AppRadarr)
	b.mu, b.held = a.mu, a.held // one registry, two apps
	if !a.tryLock("download:x") || !b.tryLock("download:x") {
		t.Fatal("the same key of two apps collided")
	}
	if a.tryLock("download:x") {
		t.Fatal("a held key was taken twice")
	}
	if !a.held["sonarr:download:x"] || !a.held["radarr:download:x"] {
		t.Fatalf("keys: %v", a.held)
	}
	s, r := newReleaseCache(AppSonarr, nil), newReleaseCache(AppRadarr, nil)
	r.secret = s.secret
	if s.key(1, "g") == r.key(1, "g") {
		t.Fatal("a release key is the same in two apps")
	}
}

// With more than one app, a write on a plain row id needs the row's owner:
// one app's history or blocklist id is never acted on in another
// (multi-app.md §5.1).
func TestRowIDWritesNeedOwner(t *testing.T) {
	r, _ := twoApps(t)
	cs := r.session(t)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"mark_failed", map[string]any{"app": "sonarr", "history_id": fake.HistGrabbed}},
		{"mark_failed", map[string]any{"app": "sonarr", "history_id": fake.HistGrabbed, "confirm": true}},
		{"remove_blocklist", map[string]any{"app": "sonarr", "blocklist_id": 1}},
		{"remove_blocklist", map[string]any{"app": "sonarr", "blocklist_id": 1, "confirm": true}},
	} {
		res := call(t, cs, c.tool, c.args)
		wantCode(t, res, CodeInvalidInput)
		if !strings.Contains(text(res), "series_id is required") {
			t.Errorf("%s %v: not refused for its missing series_id: %s", c.tool, c.args, text(res))
		}
	}
	// The other app's id kind is refused, and no app at all is refused.
	wantCode(t, call(t, cs, "mark_failed", map[string]any{"app": "sonarr", "history_id": fake.HistGrabbed, "movie_id": 1}), CodeInvalidInput)
	if res := call(t, cs, "mark_failed", map[string]any{"history_id": fake.HistGrabbed, "series_id": 1}); !res.IsError || !strings.Contains(text(res), "app") {
		t.Fatalf("mark_failed without app: %s", text(res))
	}
	// A row of another series is not found; the right one previews and names its app.
	wantCode(t, call(t, cs, "mark_failed", map[string]any{"app": "sonarr", "history_id": fake.HistGrabbed, "series_id": 2}), CodeNotFound)
	if m := structured(t, call(t, cs, "mark_failed", map[string]any{"app": "sonarr", "history_id": fake.HistGrabbed, "series_id": 1})); m["app"] != "sonarr" || m["confirmed"] != false {
		t.Fatalf("mark_failed preview: %v", m)
	}
	two, one := appSet{AppSonarr, AppRadarr}, appSet{AppSonarr}
	if two.needOwner(AppSonarr, false, "series_id", "get_history") == nil || two.needOwner(AppSonarr, true, "series_id", "get_history") != nil || one.needOwner(AppSonarr, false, "series_id", "get_history") != nil {
		t.Fatal("needOwner")
	}
}

// The scope guard reads app from the raw arguments, the handler from the
// decoded ones. A call that shows each a different app (keys that differ only
// in case) never reaches an app the token was not granted.
func TestAppKeyCaseCannotSkipScope(t *testing.T) {
	r, fr := twoApps(t)
	old := r.sessionAs(t, r.auth.tokenScope(t, "old", resource, time.Hour, "sonarr:read"))
	before := len(fr.Seen())
	for _, raw := range []string{
		`{"app":"radarr","App":"sonarr"}`,
		`{"App":"sonarr","app":"radarr"}`,
		`{"app":"radarr","app":"sonarr"}`,
		`{"APP":"sonarr","app":"radarr"}`,
	} {
		res, err := old.CallTool(context.Background(), &sdk.CallToolParams{Name: "list_queue", Arguments: json.RawMessage(raw)})
		if err != nil {
			continue // refused as a protocol error: also fine
		}
		if !res.IsError {
			if m := structured(t, res); m["app"] != "sonarr" {
				t.Fatalf("%s: answered for %v", raw, m["app"])
			}
		}
	}
	if n := len(fr.Seen()); n != before {
		t.Fatalf("Radarr was asked %d times for a connection without radarr:read", n-before)
	}
}
