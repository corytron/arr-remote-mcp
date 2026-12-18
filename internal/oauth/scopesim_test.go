package oauth

// Go parity for gpu-toolkit scopesim, the GPU Monte Carlo of permissions
// across configuration changes (design §3.1, multi-app.md §4, D23, D27, D29).
// This is the grant half: each trace is a configuration A, an authorization
// request, the ticked boxes, up to two refreshes and a restart with
// configuration B, with what the torch port gave at every step. The replay
// drives the real Server: GET /authorize and POST /consent (the consent form,
// as a browser would send it), POST /token (the exchange and each refresh),
// then a second Server over the same store under B and Verify. It compares
// the scopes offered, granted, refreshed and carried, as sets.
// The tool half is internal/mcp/scopesim_test.go, reading the same traces.
//
// testdata/scopesim keeps 50 traces. SCOPESIM_TRACES=<dir> replays another
// directory (the 2,000 of a full run) instead.

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/session"
)

type scopesimConf struct {
	Apps   []string `json:"apps"`
	Writes bool     `json:"writes"`
	Del    bool     `json:"del"`
}

type scopesimRefresh struct {
	Ask   []string  `json:"ask"`
	Ok    bool      `json:"ok"`
	Scope *[]string `json:"scope"`
}

type scopesimTrace struct {
	Name    string            `json:"name"`
	A       scopesimConf      `json:"a"`
	Req     []string          `json:"req"`
	Ticks   []string          `json:"ticks"`
	OffA    []string          `json:"offA"`
	Grant   *[]string         `json:"grant"`
	Refresh []scopesimRefresh `json:"refresh"`
	B       scopesimConf      `json:"b"`
	OffB    []string          `json:"offB"`
	Carry   *[]string         `json:"carry"`
}

const (
	scopesimClient   = "https://claude.ai/oauth/scopesim"
	scopesimVerifier = "vvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvv"
)

// scopesimSet is a scope list as a sorted, comma-joined string: scope strings
// are compared as sets.
func scopesimSet(l []string) string {
	c := slices.Clone(l)
	slices.Sort(c)
	return strings.Join(slices.Compact(c), ",")
}

func scopesimServer(store Store, mgr *session.Manager, scopes []string) (*Server, error) {
	srv, err := New(Config{Issuer: "https://as.example", Resource: "https://as.example/mcp", Store: store, Scopes: scopes,
		Owner: fakeOwner{mgr}, Sessions: mgr, RateLimit: 1000, Burst: 1000, TokenRateLimit: 100000, TokenBurst: 100000,
		CIMD: CIMDConfig{Clients: DefaultClients()}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		return nil, err
	}
	// The client's metadata document is the one network fetch of /authorize:
	// put it in the resolver's cache instead.
	srv.cimd.cache[scopesimClient] = cimdEntry{c: Client{ID: scopesimClient, Name: "Sim", Origin: "claude.ai",
		RedirectURIs: []string{testRedirect}}, expires: time.Now().Add(240 * time.Hour)}
	return srv, nil
}

type scopesimWire struct {
	h       http.Handler
	cookies []*http.Cookie
}

func (w *scopesimWire) do(method, path string, form url.Values) *httptest.ResponseRecorder {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, path, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range w.cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, r)
	return rec
}

func scopesimReplay(i int, tr scopesimTrace) error {
	store := NewMemStore()
	mgr := mustMgr()
	srvA, err := scopesimServer(store, mgr, ScopesFor(tr.A.Apps, tr.A.Writes, tr.A.Del))
	if err != nil {
		return err
	}
	if got, want := scopesimSet(srvA.cfg.Scopes), scopesimSet(tr.OffA); got != want {
		return fmt.Errorf("offered under A: server %s, port %s", got, want)
	}
	w := &scopesimWire{h: srvA.Handler()}
	if rec := w.do("POST", "/login/finish", url.Values{"ok": {"1"}, "return": {"/x"}}); rec.Code != http.StatusSeeOther {
		return fmt.Errorf("login: %d", rec.Code)
	} else {
		w.cookies = rec.Result().Cookies()
	}
	sum := sha256.Sum256([]byte(scopesimVerifier))
	q := url.Values{"response_type": {"code"}, "client_id": {scopesimClient}, "redirect_uri": {testRedirect},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"resource": {"https://as.example/mcp"}, "state": {"st4te"}}
	if len(tr.Req) > 0 {
		// A different order every time, and a repeated scope now and then.
		req := slices.Clone(tr.Req)
		r := i % len(req)
		req = append(req[r:], req[:r]...)
		if i%3 == 0 {
			req = append(req, req[0])
		}
		q.Set("scope", strings.Join(req, " "))
	}
	rec := w.do("GET", "/authorize?"+q.Encode(), nil)
	if rec.Code == http.StatusFound && strings.Contains(rec.Header().Get("Location"), "error=invalid_scope") {
		if tr.Grant != nil {
			return fmt.Errorf("authorize refused (invalid_scope), port granted %v", *tr.Grant)
		}
		return nil
	}
	if rec.Code != http.StatusOK {
		return fmt.Errorf("authorize: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if tr.Grant == nil {
		return fmt.Errorf("authorize shows a consent page, port refused the request %v", tr.Req)
	}
	f := url.Values{}
	for _, m := range inputRE.FindAllStringSubmatch(rec.Body.String(), -1) {
		f.Set(m[1], html.UnescapeString(m[2]))
	}
	// The owner's ticks, offered boxes or not (a forged field is ignored).
	for _, field := range tr.Ticks {
		f.Set(field, "1")
	}
	f.Set("decision", "approve")
	rec = w.do("POST", "/consent", f)
	if rec.Code != http.StatusFound {
		return fmt.Errorf("consent: %d %.80s", rec.Code, rec.Body.String())
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	code := loc.Query().Get("code")
	if code == "" {
		return fmt.Errorf("consent: no code in %s", loc)
	}
	token := func(form url.Values) (int, map[string]any) {
		rec := w.do("POST", "/token", form)
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec.Code, m
	}
	status, tok := token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {testRedirect},
		"client_id": {scopesimClient}, "code_verifier": {scopesimVerifier}})
	if status != http.StatusOK {
		return fmt.Errorf("exchange: %d %v", status, tok)
	}
	scopeOf := func(m map[string]any) string { s, _ := m["scope"].(string); return scopesimSet(strings.Fields(s)) }
	if got, want := scopeOf(tok), scopesimSet(*tr.Grant); got != want {
		return fmt.Errorf("granted: server [%s], port [%s] (request %v, ticks %v)", got, want, tr.Req, tr.Ticks)
	}
	access, refresh := tok["access_token"].(string), tok["refresh_token"].(string)
	for j, r := range tr.Refresh {
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {scopesimClient}}
		if len(r.Ask) > 0 {
			form.Set("scope", strings.Join(r.Ask, " "))
		}
		status, tok = token(form)
		if ok := status == http.StatusOK; ok != r.Ok {
			return fmt.Errorf("refresh %d asking %v: server ok=%t (%d %v), port ok=%t", j, r.Ask, ok, status, tok["error"], r.Ok)
		}
		if !r.Ok {
			continue
		}
		if got, want := scopeOf(tok), scopesimSet(*r.Scope); got != want {
			return fmt.Errorf("refresh %d asking %v: server [%s], port [%s]", j, r.Ask, got, want)
		}
		access, refresh = tok["access_token"].(string), tok["refresh_token"].(string)
	}
	// A restart with configuration B: a new Server over the same store.
	srvB, err := scopesimServer(store, mgr, ScopesFor(tr.B.Apps, tr.B.Writes, tr.B.Del))
	if err != nil {
		return err
	}
	if got, want := scopesimSet(srvB.cfg.Scopes), scopesimSet(tr.OffB); got != want {
		return fmt.Errorf("offered under B: server %s, port %s", got, want)
	}
	ti, err := srvB.Verify(access)
	if err != nil {
		return fmt.Errorf("verify under B: %v", err)
	}
	if got, want := scopesimSet(ti.Scopes), scopesimSet(*tr.Carry); got != want {
		return fmt.Errorf("carried under B: server [%s], port [%s]", got, want)
	}
	return nil
}

func TestScopesimGrants(t *testing.T) {
	dir := "testdata/scopesim"
	if d := os.Getenv("SCOPESIM_TRACES"); d != "" {
		dir = d
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) == 0 {
		t.Fatalf("no traces under %s", dir)
	}
	bad, refused, refreshes := 0, 0, 0
	for i, fn := range files {
		b, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		var tr scopesimTrace
		if err := json.Unmarshal(b, &tr); err != nil {
			t.Fatalf("%s: %v", fn, err)
		}
		if tr.Grant == nil {
			refused++
		}
		refreshes += len(tr.Refresh)
		if err := scopesimReplay(i, tr); err != nil {
			bad++
			if bad <= 8 {
				t.Errorf("%s: %v", tr.Name, err)
			}
		}
	}
	t.Logf("%d traces (%d refused requests, %d refreshes), %d mismatching", len(files), refused, refreshes, bad)
	if bad > 0 {
		t.Errorf("%d of %d traces mismatch", bad, len(files))
	}
}
