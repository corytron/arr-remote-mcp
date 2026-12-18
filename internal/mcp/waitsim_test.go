package mcp

// Go parity for gpu-toolkit waitsim, the GPU Monte Carlo of the waiting rule
// and the write locks (design §5.7, §5.8, multi-app.md §5.4, issue #94). Each
// trace is one lock key with up to three calls on it, and an app that plays
// the trace: a latency per request, work that ends at a set time (or never),
// a write that fails, an app that forgets the command (404), and a window in
// which every write and poll fails. The replay drives the REAL handlers
// (Prowlarr run_command, Bazarr search_missing_subtitles, Profilarr
// sync_profile_database) inside a testing/synctest bubble, with an in-process
// http.RoundTripper as the app, so every timing is exact and costs no real
// time. It compares, per call: its outcome class, the instant it returned
// (exact, microseconds from the bubble's start), when the app received the
// write, how many writes and polls the app saw, and the terminal state it
// reported; and, per probe, whether the lock was held (probes sit 1 ms
// either side of the instants the port says the lock is freed).
//
// WAITSIM_TRACES=<dir> replays another directory (the 2,000 of a full run).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/bazarr"
	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/profilarr"
	"github.com/corytron/arr-remote-mcp/internal/prowlarr"
	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type wsWin struct {
	From, To int64
	Kind     string // "fail" (a transport error) or "503"
}

type wsCall struct {
	At     int64
	Leave  *int64
	Work   *int64
	Forget *int64
	Post   string // ok, fail (transport error) or 500
	Term   string
}

type wsOut struct {
	Class  string
	Ret    int64
	Write  *int64
	Polls  int
	Writes int
	State  string
}

type wsTrace struct {
	Name   string
	Flow   string
	Poll   int64
	Wait   int64
	Lat    int64
	Win    *wsWin
	Calls  []wsCall
	Probes []int64
	Want   struct {
		Calls []wsOut
		Held  []int
	}
}

// wsKey carries the index of the call a request belongs to (in the caller's
// context and in the background context of that call's tool value).
type wsKey struct{}

// wsApp plays the trace's app.
type wsApp struct {
	tr *wsTrace
	t0 time.Time
	mu sync.Mutex
	// per call: instants of the writes the app received, polls seen, and the
	// instant the app took the write (-1: not at all).
	writes [][]int64
	polls  []int
	reg    []int64
}

func (a *wsApp) now() int64 { return int64(time.Since(a.t0) / time.Microsecond) }

func (a *wsApp) inWin(t int64) bool { return a.tr.Win != nil && t >= a.tr.Win.From && t < a.tr.Win.To }

func (a *wsApp) wait(ctx context.Context, us int64) error {
	t := time.NewTimer(time.Duration(us) * time.Microsecond)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func wsResp(r *http.Request, code int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Status: strconv.Itoa(code), Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r, ContentLength: int64(len(body))}, nil
}

// failure is a failed answer of the kind the trace says.
func (a *wsApp) failure(r *http.Request, kind string) (*http.Response, error) {
	switch kind {
	case "fail":
		return nil, errors.New("sim: connection refused")
	case "500":
		return wsResp(r, 500, "")
	}
	return wsResp(r, 503, "")
}

// state of the work of call i at instant t: "" while it runs, else its terminal name; forgotten says 404.
func (a *wsApp) state(i int, t int64) (term string, forgotten bool) {
	c := a.tr.Calls[i]
	start := a.reg[i]
	if c.Forget != nil && t >= start+*c.Forget {
		return "", true
	}
	if c.Work != nil && t >= start+*c.Work {
		return c.Term, false
	}
	return "", false
}

func (a *wsApp) RoundTrip(r *http.Request) (*http.Response, error) {
	ctx := r.Context()
	i, ok := ctx.Value(wsKey{}).(int)
	if !ok {
		return nil, errors.New("sim: request without a call")
	}
	tr := a.tr
	c := tr.Calls[i]
	start := a.now()
	p := r.URL.Path
	a.mu.Lock()
	isPoll := r.Method == http.MethodGet && (strings.Contains(p, "/command/") || strings.Contains(p, "/jobs/"))
	isWrite := r.Method == http.MethodPost || r.Method == http.MethodPatch
	if isPoll {
		a.polls[i]++
	}
	if isWrite {
		a.writes[i] = append(a.writes[i], start)
	}
	a.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && !isPoll:
		// the read before a write: never fails, takes the latency
		if err := a.wait(ctx, tr.Lat); err != nil {
			return nil, err
		}
		if strings.HasSuffix(p, "/series") {
			return wsResp(r, 200, `{"data":[{"sonarrSeriesId":7,"title":"Sim Show","episodeFileCount":10,"episodeMissingCount":3}]}`)
		}
		return wsResp(r, 200, `[{"id":1,"name":"Sim Database","repository_url":"https://example.net/sim.git","sync_strategy":60,"auto_pull":1,"enabled":1}]`)
	case isWrite:
		kind := ""
		switch {
		case c.Post == "fail" || c.Post == "500":
			kind = c.Post
		case a.inWin(start):
			kind = tr.Win.Kind
		}
		if kind != "" {
			if err := a.wait(ctx, tr.Lat); err != nil {
				return nil, err
			}
			return a.failure(r, kind)
		}
		a.mu.Lock()
		a.reg[i] = start
		a.mu.Unlock()
		switch tr.Flow {
		case "long":
			d := tr.Lat
			if c.Work == nil {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if err := a.wait(ctx, *c.Work+d); err != nil {
				return nil, err
			}
			return wsResp(r, 204, "")
		case "job":
			if err := a.wait(ctx, tr.Lat); err != nil {
				return nil, err
			}
			return wsResp(r, 202, fmt.Sprintf(`{"jobId":%d}`, i+1))
		}
		if err := a.wait(ctx, tr.Lat); err != nil {
			return nil, err
		}
		// the answer to the POST shows the command as it stands at that instant,
		// finished or not, whenever the app forgets it later
		st := "queued"
		if c.Work != nil && a.now() >= start+*c.Work {
			st = c.Term
		}
		return wsResp(r, 200, fmt.Sprintf(`{"id":%d,"name":"CheckHealth","status":%q}`, i+1, st))
	case isPoll:
		id, err := strconv.Atoi(p[strings.LastIndex(p, "/")+1:])
		if err != nil || id < 1 || id > len(tr.Calls) {
			return wsResp(r, 404, "")
		}
		j := id - 1
		if a.inWin(start) {
			if err := a.wait(ctx, tr.Lat); err != nil {
				return nil, err
			}
			return a.failure(r, tr.Win.Kind)
		}
		if err := a.wait(ctx, tr.Lat); err != nil {
			return nil, err
		}
		a.mu.Lock()
		known := a.reg[j] >= 0
		a.mu.Unlock()
		if !known {
			return wsResp(r, 404, "")
		}
		term, gone := a.state(j, a.now())
		if gone {
			return wsResp(r, 404, "")
		}
		if tr.Flow == "job" {
			st := "running"
			if term != "" {
				st = term
			}
			return wsResp(r, 200, fmt.Sprintf(`{"id":%d,"jobType":"pcd.sync","status":%q}`, id, st))
		}
		st := "started"
		if term != "" {
			st = term
		}
		return wsResp(r, 200, fmt.Sprintf(`{"id":%d,"name":"CheckHealth","status":%q}`, id, st))
	}
	return wsResp(r, 404, "")
}

// wsClassify turns what a handler returned into the trace's classes.
func wsClassify(err error, done bool, running bool, state string) (string, string) {
	if err != nil {
		var te *toolError
		if !errors.As(err, &te) {
			return "other:" + err.Error(), ""
		}
		switch {
		case te.Code == CodeBusy:
			return "busy", ""
		case strings.HasSuffix(te.Code, "_unreachable"):
			return "unreachable", ""
		case strings.HasSuffix(te.Code, "_error"):
			return "error", ""
		}
		return "other:" + te.Code, ""
	}
	if done {
		return "done", state
	}
	if running {
		return "running", ""
	}
	return "other:no state", ""
}

type wsGot struct {
	Calls []wsOut
	Held  []int
}

// wsRun plays one trace against the real handlers inside a synctest bubble.
func wsRun(t *testing.T, tr *wsTrace) wsGot {
	var got wsGot
	synctest.Test(t, func(t *testing.T) {
		t0 := time.Now()
		n := len(tr.Calls)
		app := &wsApp{tr: tr, t0: t0, writes: make([][]int64, n), polls: make([]int, n), reg: make([]int64, n)}
		for i := range app.reg {
			app.reg[i] = -1
		}
		hc := &http.Client{Transport: app}
		lg := slog.New(slog.DiscardHandler)
		root, stopBG := context.WithCancel(context.Background())
		bgFor := func(i int) context.Context { return context.WithValue(root, wsKey{}, i) }
		wait := time.Duration(tr.Wait) * time.Microsecond
		poll := time.Duration(tr.Poll) * time.Microsecond
		const url, apiKey = "http://sim.invalid", "k" + "ey-" + "sim"
		var locks *keyLocks
		var key string
		var call func(ctx context.Context, i int) (string, string)
		scopes := func(app string) *sdk.CallToolRequest {
			return &sdk.CallToolRequest{Extra: &sdk.RequestExtra{TokenInfo: &auth.TokenInfo{Scopes: []string{oauth.Scope(app, "write")}}}}
		}
		switch tr.Flow {
		case "command":
			c, err := prowlarr.New(prowlarr.Config{URL: url, APIKey: apiKey, HTTP: hc, Log: lg, NoCache: true})
			if err != nil {
				t.Fatal(err)
			}
			locks, key = newKeyLocks(AppProwlarr), "command:CheckHealth"
			req := scopes(AppProwlarr)
			call = func(ctx context.Context, i int) (string, string) {
				p := &prowlarrTools{c: c, log: lg, locks: locks, responseWait: wait, poll: poll, bg: bgFor(i)}
				_, out, err := p.runCommand(ctx, req, RunCommandIn{AppArg: AppArg{App: AppProwlarr}, Name: "CheckHealth"})
				return wsClassify(err, out.State != "running", out.State == "running", out.State)
			}
		case "long":
			c, err := bazarr.New(bazarr.Config{URL: url, APIKey: apiKey, HTTP: hc, Log: lg, NoCache: true})
			if err != nil {
				t.Fatal(err)
			}
			locks, key = newKeyLocks(AppBazarr), "series:7"
			req := scopes(AppBazarr)
			call = func(ctx context.Context, i int) (string, string) {
				b := &bazarrTools{c: c, log: lg, locks: locks, wait: wait, bg: bgFor(i)}
				_, out, err := b.searchMissing(ctx, req, SearchMissingSubtitlesIn{SeriesID: 7, Confirm: true})
				return wsClassify(err, out.Status == statusDone, out.Status == statusQueued, "done")
			}
		case "job":
			c, err := profilarr.New(profilarr.Config{URL: url, APIKey: apiKey, HTTP: hc, Log: lg, NoCache: true})
			if err != nil {
				t.Fatal(err)
			}
			locks, key = newKeyLocks(AppProfilarr), "database:1"
			req := scopes(AppProfilarr)
			call = func(ctx context.Context, i int) (string, string) {
				p := &profilarrTools{c: c, log: lg, locks: locks, wait: wait, poll: poll, bg: bgFor(i)}
				_, out, err := p.syncDatabase(ctx, req, SyncProfileDatabaseIn{DatabaseID: 1, Confirm: true})
				st := ""
				if out.Job != nil {
					st = out.Job.Status
				}
				return wsClassify(err, out.Status == "done", out.Status == "running", st)
			}
		default:
			t.Fatalf("flow %q", tr.Flow)
		}
		at := func(us int64) time.Duration { return time.Until(t0.Add(time.Duration(us) * time.Microsecond)) }
		res := make([]wsOut, n)
		held := make([]int, len(tr.Probes))
		var wg sync.WaitGroup
		for i, c := range tr.Calls {
			wg.Add(1)
			go func() {
				defer wg.Done()
				time.Sleep(at(c.At))
				ctx, cancel := context.WithCancel(context.WithValue(context.Background(), wsKey{}, i))
				defer cancel()
				if c.Leave != nil {
					defer time.AfterFunc(at(*c.Leave), cancel).Stop()
				}
				cls, st := call(ctx, i)
				res[i] = wsOut{Class: cls, State: st, Ret: int64(time.Since(t0) / time.Microsecond)}
			}()
		}
		for q, p := range tr.Probes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				time.Sleep(at(p))
				if locks.tryLock(key) {
					locks.unlock(key)
				} else {
					held[q] = 1
				}
			}()
		}
		wg.Wait()
		// let every lock go (the bound is 30 min), then end the background
		for range 7200 {
			locks.mu.Lock()
			free := len(locks.held) == 0
			locks.mu.Unlock()
			if free {
				break
			}
			time.Sleep(time.Second)
		}
		stopBG()
		synctest.Wait()
		for i := range res {
			app.mu.Lock()
			res[i].Writes, res[i].Polls = len(app.writes[i]), app.polls[i]
			if len(app.writes[i]) > 0 {
				w := app.writes[i][0]
				res[i].Write = &w
			}
			app.mu.Unlock()
		}
		got = wsGot{Calls: res, Held: held}
	})
	return got
}

// wsDiff lists how got differs from what the port gave.
func wsDiff(tr *wsTrace, got wsGot) []string {
	var d []string
	ptr := func(p *int64) string {
		if p == nil {
			return "-"
		}
		return strconv.FormatInt(*p, 10)
	}
	if len(tr.Want.Calls) != len(tr.Calls) || len(tr.Want.Held) != len(tr.Probes) || len(got.Calls) != len(tr.Calls) || len(got.Held) != len(tr.Probes) {
		return []string{fmt.Sprintf("%d calls and %d probes, port %d and %d, go %d and %d", len(tr.Calls), len(tr.Probes), len(tr.Want.Calls), len(tr.Want.Held), len(got.Calls), len(got.Held))}
	}
	for i, w := range tr.Want.Calls {
		g := got.Calls[i]
		state := w.State
		if g.Class == "done" && g.State != state {
			d = append(d, fmt.Sprintf("call %d state: go %q, port %q", i, g.State, state))
		}
		if g.Class != w.Class || g.Ret != w.Ret || ptr(g.Write) != ptr(w.Write) || g.Writes != w.Writes || g.Polls != w.Polls {
			d = append(d, fmt.Sprintf("call %d: go {%s ret %d write %s writes %d polls %d}, port {%s ret %d write %s writes %d polls %d}",
				i, g.Class, g.Ret, ptr(g.Write), g.Writes, g.Polls, w.Class, w.Ret, ptr(w.Write), w.Writes, w.Polls))
		}
	}
	for q, w := range tr.Want.Held {
		if got.Held[q] != w {
			d = append(d, fmt.Sprintf("probe %d at %d: go held %d, port held %d", q, tr.Probes[q], got.Held[q], w))
		}
	}
	return d
}

func wsLoad(t *testing.T) []*wsTrace {
	dir := os.Getenv("WAITSIM_TRACES")
	if dir == "" {
		dir = filepath.Join("testdata", "waitsim")
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no traces under %s", dir)
	}
	sort.Strings(files)
	var out []*wsTrace
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var tr wsTrace
		if err := json.Unmarshal(b, &tr); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out = append(out, &tr)
	}
	return out
}

// TestWaitsim replays the traces through the real handlers: 0 mismatching traces.
func TestWaitsim(t *testing.T) {
	trs := wsLoad(t)
	bad, shown := 0, 0
	for _, tr := range trs {
		d := wsDiff(tr, wsRun(t, tr))
		if len(d) == 0 {
			continue
		}
		bad++
		if shown < 8 {
			shown++
			t.Logf("%s (%s): %s", tr.Name, tr.Flow, strings.Join(d, "; "))
		}
	}
	t.Logf("%d traces replayed, %d mismatching", len(trs), bad)
	if bad > 0 {
		t.Errorf("%d of %d traces mismatch the port", bad, len(trs))
	}
}
