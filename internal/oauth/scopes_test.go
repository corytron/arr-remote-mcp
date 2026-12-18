package oauth

import (
	"html"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// App updates scope (design §3.3, D27).
var sonarrOnly = []string{"sonarr"}

func TestWriteScope(t *testing.T) {
	// Off: not advertised, and asking for it is refused.
	off := newEnv(t, NewMemStore())
	var md map[string]any
	jsonBody(t, off.get("/.well-known/oauth-authorization-server"), &md)
	if strings.Contains(strings.Join(anyStrings(md["scopes_supported"]), " "), ScopeWrite) {
		t.Fatalf("advertised while off: %v", md["scopes_supported"])
	}
	off.login()
	// A scope that is not offered is ignored, not refused (D27): the grant is
	// what is left. A request with nothing offered is refused.
	if code, tok := off.exchange(off.getCode(map[string]string{"scope": ScopeRead + " " + ScopeWrite + " radarr:read"}), nil); code != 200 || tok["scope"] != ScopeRead {
		t.Fatalf("unoffered scopes while off: %d %v", code, tok["scope"])
	}
	r := off.get("/authorize?" + off.authParams(map[string]string{"scope": ScopeWrite}).Encode())
	if loc := r.Header.Get("Location"); !strings.Contains(loc, "error=invalid_scope") {
		t.Fatalf("scope accepted while off: %d %s", r.StatusCode, loc)
	}

	// On: advertised, granted by default, shown on the consent page.
	e := newEnvScopes(t, NewMemStore(), ScopesFor(sonarrOnly, true, false))
	var prm map[string]any
	jsonBody(t, e.get("/.well-known/oauth-protected-resource/mcp"), &prm)
	if !strings.Contains(strings.Join(anyStrings(prm["scopes_supported"]), " "), ScopeWrite) {
		t.Fatalf("not advertised: %v", prm["scopes_supported"])
	}
	e.login()
	f, page := e.consent(e.authParams(map[string]string{"scope": ""}))
	if !strings.Contains(page, `<input type="checkbox" name="allow_write" value="1" checked>`) ||
		!strings.Contains(page, "Add and edit series, change monitoring, run searches, grab releases, manage the queue and blocklist, import and rename files") {
		t.Fatalf("consent page lacks the unticked update checkbox: %s", page)
	}
	// Approve without ticking it: read only.
	code, tok := e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if code != 200 || tok["scope"] != ScopeRead {
		t.Fatalf("unticked grant: %d %v", code, tok)
	}
	// Ticked: write is granted too.
	f, _ = e.consent(e.authParams(map[string]string{"scope": ""}))
	f.Set("allow_write", "1")
	code, tok = e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if code != 200 || tok["scope"] != ScopeRead+" "+ScopeWrite {
		t.Fatalf("ticked grant: %d %v", code, tok)
	}
	// Turning the feature off drops the scope from Verify, so the grant
	// carries no write while it is off.
	off2, err := New(Config{Issuer: e.srv.cfg.Issuer, Resource: e.srv.cfg.Resource, Store: e.store,
		Owner: e.srv.cfg.Owner, Sessions: e.srv.cfg.Sessions})
	if err != nil {
		t.Fatal(err)
	}
	ti, err := off2.Verify(tok["access_token"].(string))
	if err != nil || strings.Join(ti.Scopes, " ") != ScopeRead {
		t.Fatalf("verify while off: %v %v", ti.Scopes, err)
	}
	if ti, _ := e.srv.Verify(tok["access_token"].(string)); strings.Join(ti.Scopes, " ") != ScopeRead+" "+ScopeWrite {
		t.Fatalf("verify while on: %v", ti.Scopes)
	}

	// claude.ai asks only for the 401 challenge's scope (#65): the checkbox is
	// still offered, unticked, and ticking it grants the write scope.
	claude := map[string]string{"scope": ScopeRead + " " + ScopeOffline}
	f, page = e.consent(e.authParams(claude))
	if !strings.Contains(page, `<input type="checkbox" name="allow_write" value="1" checked>`) {
		t.Fatalf("read-only request lacks the unticked update checkbox: %s", page)
	}
	code, tok = e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if code != 200 || strings.Contains(tok["scope"].(string), ScopeWrite) {
		t.Fatalf("unticked read-only grant: %d %v", code, tok)
	}
	f, _ = e.consent(e.authParams(claude))
	f.Set("allow_write", "1")
	code, tok = e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if code != 200 || !slices.Contains(strings.Fields(tok["scope"].(string)), ScopeWrite) ||
		!slices.Contains(strings.Fields(tok["scope"].(string)), ScopeRead) {
		t.Fatalf("ticked read-only grant: %d %v", code, tok)
	}
	// While off: no checkbox, and a forged tick grants nothing.
	f, page = off.consent(off.authParams(claude))
	if strings.Contains(page, "allow_write") {
		t.Fatal("update checkbox shown while off")
	}
	f.Set("allow_write", "1")
	if code, tok := off.exchange(off.approve(f, "approve").Query().Get("code"), nil); code != 200 ||
		strings.Contains(tok["scope"].(string), ScopeWrite) {
		t.Fatalf("forged tick while off: %d %v", code, tok)
	}

	// An older read-only grant cannot widen itself on refresh; an empty scope keeps it.
	_, tok = e.exchange(e.getCode(map[string]string{"scope": ScopeRead}), nil)
	rt := tok["refresh_token"].(string)
	if c, out := e.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {e.clientID},
		"scope": {ScopeWrite}}); c != 400 || out["error"] != "invalid_scope" {
		t.Fatalf("widening refresh: %d %v", c, out)
	}
	c, out := e.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {e.clientID}, "scope": {""}})
	if c != 200 || out["scope"] != ScopeRead {
		t.Fatalf("empty-scope refresh: %d %v", c, out)
	}
}

// App logs scope (design §3.3, D32) and the table of optional scopes: each
// is its own unticked checkbox, offered whenever its feature is on, granted
// only when ticked and on, ignored by Verify while off.
func TestDeleteScope(t *testing.T) {
	const box = `<input type="checkbox" name="allow_delete" value="1">`
	const upd = `<input type="checkbox" name="allow_write" value="1" checked>`
	claude := map[string]string{"scope": ScopeRead + " " + ScopeOffline} // #65: only the challenge's scope

	// Off: not advertised, refused when asked for, no checkbox, a forged tick grants nothing.
	off := newEnv(t, NewMemStore())
	var md map[string]any
	jsonBody(t, off.get("/.well-known/oauth-authorization-server"), &md)
	if slices.Contains(anyStrings(md["scopes_supported"]), ScopeDelete) {
		t.Fatalf("advertised while off: %v", md["scopes_supported"])
	}
	off.login()
	if r := off.get("/authorize?" + off.authParams(map[string]string{"scope": ScopeDelete}).Encode()); !strings.Contains(r.Header.Get("Location"), "error=invalid_scope") {
		t.Fatalf("scope accepted while off: %d", r.StatusCode)
	}
	// Asked for beside an offered scope, it is left out of the grant (D27).
	if code, tok := off.exchange(off.getCode(map[string]string{"scope": ScopeRead + " " + ScopeDelete}), nil); code != 200 || tok["scope"] != ScopeRead {
		t.Fatalf("delete granted while off: %d %v", code, tok["scope"])
	}
	f, page := off.consent(off.authParams(claude))
	if strings.Contains(page, "allow_delete") {
		t.Fatal("logs checkbox shown while off")
	}
	f.Set("allow_delete", "1")
	if code, tok := off.exchange(off.approve(f, "approve").Query().Get("code"), nil); code != 200 || strings.Contains(tok["scope"].(string), ScopeDelete) {
		t.Fatalf("forged tick while off: %d %v", code, tok)
	}

	// Logs on, updates off: advertised, own checkbox, no update checkbox.
	e := newEnvScopes(t, NewMemStore(), ScopesFor(sonarrOnly, false, true))
	var prm map[string]any
	jsonBody(t, e.get("/.well-known/oauth-protected-resource/mcp"), &prm)
	if !slices.Contains(anyStrings(prm["scopes_supported"]), ScopeDelete) || slices.Contains(anyStrings(prm["scopes_supported"]), ScopeWrite) {
		t.Fatalf("scopes_supported: %v", prm["scopes_supported"])
	}
	e.login()
	f, page = e.consent(e.authParams(claude))
	if !strings.Contains(page, box) || strings.Contains(page, "checked") || strings.Contains(page, upd) ||
		!strings.Contains(page, "Delete series (and, when asked, their files)") {
		t.Fatalf("consent page: %s", page)
	}
	// Unticked: read only.
	if code, tok := e.exchange(e.approve(f, "approve").Query().Get("code"), nil); code != 200 || strings.Contains(tok["scope"].(string), ScopeDelete) {
		t.Fatalf("unticked: %d %v", code, tok)
	}
	// Ticked: granted, and Verify drops it again while the feature is off.
	f, _ = e.consent(e.authParams(claude))
	f.Set("allow_delete", "1")
	code, tok := e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if code != 200 || !slices.Contains(strings.Fields(tok["scope"].(string)), ScopeDelete) {
		t.Fatalf("ticked: %d %v", code, tok)
	}
	if ti, err := e.srv.Verify(tok["access_token"].(string)); err != nil || !slices.Contains(ti.Scopes, ScopeDelete) {
		t.Fatalf("verify on: %v %v", ti.Scopes, err)
	}
	offSrv, err := New(Config{Issuer: e.srv.cfg.Issuer, Resource: e.srv.cfg.Resource, Store: e.store,
		Owner: e.srv.cfg.Owner, Sessions: e.srv.cfg.Sessions})
	if err != nil {
		t.Fatal(err)
	}
	if ti, err := offSrv.Verify(tok["access_token"].(string)); err != nil || slices.Contains(ti.Scopes, ScopeDelete) {
		t.Fatalf("verify while off: %v %v", ti.Scopes, err)
	}
	// A refresh cannot widen a read-only grant to logs.
	_, tok = e.exchange(e.getCode(map[string]string{"scope": ScopeRead}), nil)
	if c, out := e.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)},
		"client_id": {e.clientID}, "scope": {ScopeDelete}}); c != 400 || out["error"] != "invalid_scope" {
		t.Fatalf("widening refresh: %d %v", c, out)
	}

	// Both on: two independent unticked boxes.
	both := newEnvScopes(t, NewMemStore(), ScopesFor(sonarrOnly, true, true))
	both.login()
	_, page = both.consent(both.authParams(claude))
	if !strings.Contains(page, box) || !strings.Contains(page, upd) {
		t.Fatalf("both page: %s", page)
	}
	grant := func(tick ...string) string {
		f, _ := both.consent(both.authParams(claude))
		for _, k := range tick {
			f.Set(k, "1")
		}
		code, tok := both.exchange(both.approve(f, "approve").Query().Get("code"), nil)
		if code != 200 {
			t.Fatalf("exchange: %d %v", code, tok)
		}
		return tok["scope"].(string)
	}
	has := func(scope string, want ...string) {
		t.Helper()
		got := strings.Fields(scope)
		if !slices.Contains(got, ScopeRead) || len(got) != len(want)+2 { // read, offline_access, the optional ones
			t.Fatalf("granted %q, want read plus %v", scope, want)
		}
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Fatalf("granted %q, want %s", scope, w)
			}
		}
	}
	has(grant())
	has(grant("allow_delete"), ScopeDelete)
	has(grant("allow_write"), ScopeWrite)
	has(grant("allow_delete", "allow_write"), ScopeDelete, ScopeWrite)
}

// App control scope (design §3.3, D32): same rules as the other optional scopes.

// With two apps (multi-app.md §4): each app's read scope is advertised, the
// consent page has one block per app, a grant covers only what was asked
// for, and a connection made for Sonarr gains nothing when Radarr appears.
func TestTwoAppScopes(t *testing.T) {
	store := NewMemStore()
	both := []string{"sonarr", "radarr"}
	e := newEnvScopes(t, store, ScopesFor(both, true, false))
	var prm map[string]any
	jsonBody(t, e.get("/.well-known/oauth-protected-resource/mcp"), &prm)
	want := []string{"sonarr:read", "sonarr:write", "radarr:read", "radarr:write", ScopeOffline}
	if got := anyStrings(prm["scopes_supported"]); !slices.Equal(got, want) {
		t.Fatalf("scopes_supported: %v, want %v", got, want)
	}
	// Each app's write and delete scopes follow the whole-server switches (D27).
	if got := ScopesFor([]string{"radarr"}, true, true); !slices.Equal(got, []string{"radarr:read", "radarr:write", "radarr:delete", ScopeOffline}) {
		t.Fatalf("radarr alone: %v", got)
	}
	if got := ScopesFor(both, false, false); !slices.Equal(got, []string{"sonarr:read", "radarr:read", ScopeOffline}) {
		t.Fatalf("read only: %v", got)
	}

	e.login()
	f, page := e.consent(e.authParams(map[string]string{"scope": "sonarr:read radarr:read"}))
	si, ri := strings.Index(page, ">Sonarr<"), strings.Index(page, ">Radarr<")
	if si < 0 || ri < si {
		t.Fatalf("consent page lacks a block per app, Sonarr first: %s", page)
	}
	for _, w := range []string{"Read your Sonarr library, queue and health", "Read your Radarr library, queue and health", `name="allow_write"`, `name="allow_radarr_write"`} {
		if !strings.Contains(page, w) {
			t.Fatalf("consent page lacks %q", w)
		}
	}
	if wi := strings.Index(page, `name="allow_write"`); wi > ri {
		t.Fatal("the write checkbox is not in the Sonarr block")
	}
	if wi := strings.Index(page, `name="allow_radarr_write"`); wi < ri {
		t.Fatal("Radarr's write checkbox is not in the Radarr block")
	}
	// Sonarr's box unticked, Radarr's ticked: each app's write is its own.
	// (The helper's form holds the hidden fields only: a box is ticked by setting it.)
	f.Set("allow_radarr_write", "1")
	code, tok := e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if code != 200 || tok["scope"] != "sonarr:read radarr:read radarr:write" {
		t.Fatalf("grant: %d %v", code, tok["scope"])
	}
	f, _ = e.consent(e.authParams(map[string]string{"scope": "sonarr:read radarr:read"}))
	code, tok = e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if code != 200 || tok["scope"] != "sonarr:read radarr:read" {
		t.Fatalf("grant: %d %v", code, tok["scope"])
	}
	ti, err := e.srv.Verify(tok["access_token"].(string))
	if err != nil || !slices.Equal(ti.Scopes, []string{"sonarr:read", "radarr:read"}) {
		t.Fatalf("verify: %v %v", ti, err)
	}

	// Asked for Sonarr only: Radarr's write box is not offered, a forged
	// tick is ignored, nothing of Radarr is granted, and a refresh cannot add it.
	f, page = e.consent(e.authParams(map[string]string{"scope": "sonarr:read"}))
	if strings.Contains(page, "allow_radarr_write") {
		t.Fatal("Radarr's write box offered to a request that does not read Radarr")
	}
	f.Set("allow_radarr_write", "1")
	_, tok = e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if strings.Contains(tok["scope"].(string), "radarr") {
		t.Fatalf("radarr granted unasked: %v", tok["scope"])
	}
	if c, out := e.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)},
		"client_id": {e.clientID}, "scope": {"sonarr:read radarr:read"}}); c != 400 || out["error"] != "invalid_scope" {
		t.Fatalf("widening refresh: %d %v", c, out)
	}
}

// An app's delete box (D8, D29): offered only while deleting is on and only
// to a request that reads that app; unticked it grants nothing; a forged
// tick without the app's read scope, or while deleting is off, is ignored.
func TestTwoAppDeleteBox(t *testing.T) {
	both := []string{"sonarr", "radarr"}
	e := newEnvScopes(t, NewMemStore(), ScopesFor(both, true, true))
	e.login()
	f, page := e.consent(e.authParams(map[string]string{"scope": "sonarr:read radarr:read"}))
	for _, w := range []string{`name="allow_delete"`, `name="allow_radarr_delete"`, "Delete movies (and, when asked, their files)"} {
		if !strings.Contains(page, w) {
			t.Fatalf("consent page lacks %q", w)
		}
	}
	// Nothing ticked: no write, no delete.
	code, tok := e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if code != 200 || tok["scope"] != "sonarr:read radarr:read" {
		t.Fatalf("nothing ticked: %d %v", code, tok["scope"])
	}
	// Radarr's delete ticked: only that.
	f, _ = e.consent(e.authParams(map[string]string{"scope": "sonarr:read radarr:read"}))
	f.Set("allow_radarr_delete", "1")
	code, tok = e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if code != 200 || tok["scope"] != "sonarr:read radarr:read radarr:delete" {
		t.Fatalf("radarr delete ticked: %d %v", code, tok["scope"])
	}
	// A request that does not read Radarr: no box, and a forged tick is ignored.
	f, page = e.consent(e.authParams(map[string]string{"scope": "sonarr:read"}))
	if strings.Contains(page, "allow_radarr_delete") {
		t.Fatal("Radarr's delete box offered to a request that does not read Radarr")
	}
	f.Set("allow_radarr_delete", "1")
	f.Set("allow_radarr_write", "1")
	_, tok = e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
	if strings.Contains(tok["scope"].(string), "radarr") {
		t.Fatalf("radarr granted unasked: %v", tok["scope"])
	}

	// Deleting off: no delete box for either app, and a forged tick is ignored.
	off := newEnvScopes(t, NewMemStore(), ScopesFor(both, true, false))
	off.login()
	f, page = off.consent(off.authParams(map[string]string{"scope": "sonarr:read radarr:read"}))
	if strings.Contains(page, "allow_delete") || strings.Contains(page, "allow_radarr_delete") {
		t.Fatal("a delete box is offered while deleting is off")
	}
	f.Set("allow_radarr_delete", "1")
	f.Set("allow_delete", "1")
	_, tok = off.exchange(off.approve(f, "approve").Query().Get("code"), nil)
	if strings.Contains(tok["scope"].(string), "delete") {
		t.Fatalf("delete granted while off: %v", tok["scope"])
	}
}

// otherApps are the apps beyond Sonarr and Radarr, each with a read scope,
// a write scope and no delete scope (multi-app.md §4).
var otherApps = []string{"prowlarr", "bazarr", "profilarr"}

// An app without a delete tool: its read line and write box sit in its own
// block, it has no delete scope and no delete box even with deleting on, and
// its write box follows the rule of D29 (offered only with its read scope).
func TestOtherAppScopes(t *testing.T) {
	for _, app := range otherApps {
		t.Run(app, func(t *testing.T) {
			apps := []string{"sonarr", app}
			read, write, field := Scope(app, "read"), Scope(app, "write"), "allow_"+app+"_write"
			want := []string{"sonarr:read", "sonarr:write", "sonarr:delete", read, write, ScopeOffline}
			if got := ScopesFor(apps, true, true); !slices.Equal(got, want) {
				t.Fatalf("scopes: %v, want %v", got, want)
			}
			if got := ScopesFor([]string{app}, false, true); !slices.Equal(got, []string{read, ScopeOffline}) {
				t.Fatalf("read only: %v", got)
			}
			e := newEnvScopes(t, NewMemStore(), ScopesFor(apps, true, true))
			e.login()
			f, page := e.consent(e.authParams(map[string]string{"scope": "sonarr:read " + read}))
			title := strings.ToUpper(app[:1]) + app[1:]
			si, ai := strings.Index(page, ">Sonarr<"), strings.Index(page, ">"+title+"<")
			if si < 0 || ai < si {
				t.Fatalf("no block for %s after Sonarr's", title)
			}
			if wi := strings.Index(page, `name="`+field+`"`); wi < ai {
				t.Fatalf("%s's write box is missing or outside its block", title)
			}
			if !strings.Contains(page, html.EscapeString(appScopes[app].Read)) || strings.Contains(page, "allow_"+app+"_delete") {
				t.Fatalf("%s: read line missing, or a delete box offered", title)
			}
			// A forged delete tick grants nothing; the write tick grants write.
			f.Set(field, "1")
			f.Set("allow_"+app+"_delete", "1")
			code, tok := e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
			if code != 200 || tok["scope"] != "sonarr:read "+read+" "+write {
				t.Fatalf("grant: %d %v", code, tok["scope"])
			}
			// Asked for Sonarr only: the box is not offered and a forged tick is ignored.
			f, page = e.consent(e.authParams(map[string]string{"scope": "sonarr:read"}))
			if strings.Contains(page, field) {
				t.Fatalf("%s's write box offered to a request that does not read it", title)
			}
			f.Set(field, "1")
			_, tok = e.exchange(e.approve(f, "approve").Query().Get("code"), nil)
			if strings.Contains(tok["scope"].(string), app) {
				t.Fatalf("%s granted unasked: %v", app, tok["scope"])
			}
		})
	}
}
