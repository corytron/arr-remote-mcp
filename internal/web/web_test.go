package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAssetHandler(t *testing.T) {
	h := AssetHandler()
	for p, ct := range map[string]string{
		"/assets/app.css":       "text/css; charset=utf-8",
		"/assets/icons.svg":     "image/svg+xml",
		"/assets/logo-mark.svg": "image/svg+xml",
		"/favicon.svg":          "image/svg+xml",
		"/favicon.ico":          "image/x-icon",
		"/apple-touch-icon.png": "image/png",
		"/assets/icon-256.png":  "image/png",
		"/assets/icon-512.png":  "image/png",
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p+"?v="+assets[p].hash, nil))
		if w.Code != 200 || w.Header().Get("Content-Type") != ct || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
			!strings.Contains(w.Header().Get("Cache-Control"), "max-age=31536000") || w.Body.Len() == 0 {
			t.Errorf("%s: %d %v", p, w.Code, w.Header())
		}
		r := httptest.NewRequest("GET", p, nil)
		r.Header.Set("If-None-Match", w.Header().Get("ETag"))
		w2 := httptest.NewRecorder()
		h.ServeHTTP(w2, r)
		if w2.Code != http.StatusNotModified {
			t.Errorf("%s: conditional GET %d", p, w2.Code)
		}
	}
	for _, p := range []string{"/assets/", "/assets/../go.mod", "/assets/nope.css"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if u := AssetURL("app.css"); !strings.HasPrefix(u, "/assets/app.css?v=") || len(u) != len("/assets/app.css?v=")+8 {
		t.Errorf("asset URL %q", u)
	}
}

type sess struct {
	ID, ClientOrigin, Scope, LastIP string
	Created, LastUsed               time.Time
}

type pk struct {
	ID, ShortID       string
	Created, LastUsed time.Time
	Backup            bool
}

type cscope struct{ Name, Text string }

type capp struct {
	Title    string
	Scopes   []cscope
	Optional []struct {
		Name, Text, Field, Icon, Help string
		Checked                       bool
	}
}

// Every page renders in the shared layout, escapes data, and has no inline
// style or script.
func TestPagesRender(t *testing.T) {
	site := &Site{Version: "1.2.3", Host: "mcp.example.net", Apps: []AppTile{{Name: "sonarr", Title: "Sonarr", Link: func() AppLink { return AppLink{} }}}}
	evil := `<b onmouseover="x">`
	cases := []struct {
		page   string
		data   any
		script bool
		want   []string
	}{
		{"login", map[string]string{"Mode": "setup", "ReturnTo": "/sessions"}, true, []string{"Set up your passkey", "Create passkey", `id="code"`, `id="aside-next" aria-labelledby="nh" hidden`}},
		{"login", map[string]string{"Mode": "login", "ReturnTo": evil}, true, []string{"Sign in with a passkey", "&lt;b onmouseover"}},
		{"login", map[string]string{"Mode": "add", "CSRF": "tok"}, true, []string{"Add a passkey", "This device", "Phone / security key", `data-csrf="tok"`}},
		{"error", evil, false, []string{"Authorization error", "&lt;b onmouseover"}},
		{"consent", map[string]any{"Origin": "claude.ai", "Issuer": "https://mcp.example.net", "CSRF": "c",
			"Apps":   []capp{{Title: "Sonarr", Scopes: []cscope{{"sonarr:read", "Read your Sonarr library, queue and health"}}}},
			"Other":  []cscope{{"offline_access", "Stay connected"}},
			"Fields": map[string]string{"state": evil}}, false,
			[]string{"Authorize access", "Read your Sonarr library, queue and health", "Stay connected", `<button class="btn btn-primary" name="decision" value="approve">`, `<input type="hidden" name="state" value="&lt;b onmouseover=&#34;x&#34;&gt;">`}},
		{"sessions", map[string]any{"CSRF": "c", "Msg": "Revoked.", "Items": []sess{{ID: "f1", ClientOrigin: "https://claude.ai", Scope: "sonarr:read sonarr:write"}},
			"Passkeys": []pk{{ID: "p1", ShortID: "p1", Backup: true}}}, false,
			[]string{"Connected apps", "Revoke all", "Synced", "Sign out everywhere", "Add another passkey", "Not connected", "Disabled", `title="sonarr:write">Add, search, grab, import`}},
	}
	for _, c := range cases {
		var b bytes.Buffer
		if err := site.Render(&b, c.page, c.data, c.script); err != nil {
			t.Fatalf("%s: %v", c.page, err)
		}
		p := b.String()
		for _, w := range append(c.want, "Arr Remote MCP 1.2.3", "Unofficial · not affiliated with Sonarr", `<svg class="vh" aria-hidden="true"`) {
			if !strings.Contains(p, w) {
				t.Errorf("%s lacks %q", c.page, w)
			}
		}
		for _, bad := range []string{" style=", "<style", "<script>", `onmouseover="`} {
			if strings.Contains(p, bad) {
				t.Errorf("%s has %q", c.page, bad)
			}
		}
		if strings.Contains(p, "/login/passkey.js") != c.script {
			t.Errorf("%s: script present %v", c.page, !c.script)
		}
	}
	// A nil Site still renders.
	var s *Site
	if err := s.Render(&bytes.Buffer{}, "error", "x", false); err != nil {
		t.Fatal(err)
	}
}

func TestAssetCacheNeedsCurrentHash(t *testing.T) {
	for _, q := range []string{"", "?v=deadbeef", "?v="} {
		w := httptest.NewRecorder()
		AssetHandler().ServeHTTP(w, httptest.NewRequest("GET", "/assets/app.css"+q, nil))
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%q: %d %q", q, w.Code, w.Header().Get("Cache-Control"))
		}
	}
}

func TestInitialIsFirstRuneUpper(t *testing.T) {
	var b bytes.Buffer
	data := map[string]any{"CSRF": "c", "Items": []sess{{ID: "f", ClientOrigin: "https://éclair.example", Scope: "sonarr:read"}}}
	if err := (&Site{}).Render(&b, "sessions", data, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `<span class="avatar" aria-hidden="true">É</span>`) {
		t.Fatal("initial is not the upper-cased first rune")
	}
}

// With two apps: a status tile per app, the footer and ledes name both, the
// header dot is live only when every app is, and a connection's scopes read
// grouped by app (multi-app.md §8).
func TestTwoAppPages(t *testing.T) {
	up := true
	site := &Site{Version: "2.0", Host: "mcp.example.net", Apps: []AppTile{
		{Name: "sonarr", Title: "Sonarr", Link: func() AppLink { return AppLink{OK: true, Version: "4.0.1"} }},
		{Name: "radarr", Title: "Radarr", Link: func() AppLink { return AppLink{OK: up, Version: "6.0.2"} }},
	}}
	render := func() string {
		var b bytes.Buffer
		data := map[string]any{"CSRF": "c", "Items": []sess{{ID: "f1", ClientOrigin: "https://claude.ai", Scope: "sonarr:read sonarr:write radarr:read offline_access"}}}
		if err := site.Render(&b, "sessions", data, false); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	p := render()
	for _, w := range []string{
		`<span>Sonarr</span><b><span class="dot live" aria-hidden="true"></span>Reachable · 4.0.1`,
		`<span>Radarr</span><b><span class="dot live" aria-hidden="true"></span>Reachable · 6.0.2`,
		"not affiliated with Sonarr and Radarr", "tools for Sonarr and Radarr",
		`title="sonarr:read">Sonarr: read<`, `title="radarr:read">Radarr: read<`, `title="sonarr:write">Sonarr: write<`,
	} {
		if !strings.Contains(p, w) {
			t.Errorf("two-app page lacks %q", w)
		}
	}
	if site.LinkState() != "live" {
		t.Errorf("link state with both up: %q", site.LinkState())
	}
	up = false
	if p = render(); !strings.Contains(p, `<span>Radarr</span><b><span class="dot off"`) || site.LinkState() != "off" {
		t.Errorf("Radarr down: state %q", site.LinkState())
	}
	if got := JoinAnd([]string{"A", "B", "C"}, "x"); got != "A, B and C" {
		t.Errorf("JoinAnd: %q", got)
	}
	if got := JoinAnd(nil, "the apps"); got != "the apps" {
		t.Errorf("JoinAnd empty: %q", got)
	}
}

// Every app beyond Sonarr and Radarr has chip labels for its scopes, alone
// and beside another app, and the delete tile names only what can be deleted.
func TestOtherAppChips(t *testing.T) {
	for _, app := range []string{"prowlarr", "bazarr", "profilarr"} {
		title := strings.ToUpper(app[:1]) + app[1:]
		for _, verb := range []string{"read", "write"} {
			sc := app + ":" + verb
			if chipLabels[sc] == "" {
				t.Errorf("no chip label for %s", sc)
			}
			c := scopeChips("sonarr:read " + sc)
			if len(c) != 2 || c[1].Label != title+": "+verb || c[1].Warn != (verb == "write") {
				t.Errorf("%s beside Sonarr: %+v", sc, c)
			}
			if c = scopeChips(sc); len(c) != 1 || c[0].Label != chipLabels[sc] {
				t.Errorf("%s alone: %+v", sc, c)
			}
		}
		site := Site{Apps: []AppTile{{Name: "sonarr", Title: "Sonarr"}, {Name: app, Title: title}}}
		if got := site.DeleteLabel(); got != "Delete series" {
			t.Errorf("delete tile with Sonarr and %s: %q", title, got)
		}
		if got := site.AppTitles(); got != "Sonarr and "+title {
			t.Errorf("titles: %q", got)
		}
	}
}
