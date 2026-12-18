package arr

// Replay of the traces of gpu-toolkit's cachesim (a Monte Carlo of the read cache, design §4) through the real
// client, on a virtual clock (testing/synctest): each trace is a timeline of reads and writes with the outcomes the
// torch port gave; the real GetCachedAs and Do run it against an in-process app and must give the same answers at
// the same instants, and make the same upstream requests.
//
// Each op is [type (1 read, 2 write), key, at, leave (0: stays), duration, kind (reads: 0 answers, 1 answers 500,
// 2 never answers), bump] with times in microseconds from the start. A write's version bump falls at `bump`, inside
// its window. A read's body is {"v": the app's version when it answered, "g": the op whose request it is}.
// reads: [op, outcome (0 ok, 1 error, 2 caller left), at, g, v]; gets: [op, state (2 ok, 3 failed, 4 cancelled), end, v].
// CACHESIM_TRACES names another directory (the full run of 2,000).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type csTrace struct {
	Name  string    `json:"name"`
	Fam   string    `json:"fam"`
	TTL   []int64   `json:"ttl"`
	Ops   [][]int64 `json:"ops"`
	Reads [][]int64 `json:"reads"`
	Gets  [][]int64 `json:"gets"`
}

// csApp is the app: an http.RoundTripper that answers on the virtual clock.
type csApp struct {
	t0   time.Time
	ops  [][]int64
	mu   sync.Mutex
	ver  int64
	gets map[int][]int64 // op -> [state, end, v, start]
}

func (a *csApp) now() int64 { return int64(time.Since(a.t0) / time.Microsecond) }

// wait sleeps d µs, or until ctx ends (it reports whether the full time passed).
func csWait(ctx context.Context, d int64) bool {
	t := time.NewTimer(time.Duration(d) * time.Microsecond)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func csResp(r *http.Request, code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Status: strconv.Itoa(code), Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

func (a *csApp) RoundTrip(r *http.Request) (*http.Response, error) {
	id, err := strconv.Atoi(r.URL.Query().Get("op"))
	if err != nil || id < 0 || id >= len(a.ops) {
		return csResp(r, 404, "{}"), nil
	}
	op := a.ops[id]
	ctx := r.Context()
	if r.Method == http.MethodPost {
		start := a.now()
		if !csWait(ctx, op[6]-start) {
			return nil, ctx.Err()
		}
		a.mu.Lock()
		a.ver++
		a.mu.Unlock()
		if !csWait(ctx, op[2]+op[4]-a.now()) {
			return nil, ctx.Err()
		}
		return csResp(r, 200, "{}"), nil
	}
	start := a.now()
	rec := func(state, v int64) {
		a.mu.Lock()
		a.gets[id] = []int64{state, a.now(), v, start}
		a.mu.Unlock()
	}
	switch op[5] {
	case 2: // never answers: the client's timeout (or its caller) ends it
		<-ctx.Done()
		rec(4, 0)
		return nil, ctx.Err()
	default:
		if !csWait(ctx, op[4]) {
			rec(4, 0)
			return nil, ctx.Err()
		}
	}
	if op[5] == 1 {
		rec(3, 0)
		return csResp(r, 500, "{}"), nil
	}
	a.mu.Lock()
	v := a.ver
	a.mu.Unlock()
	rec(2, v)
	return csResp(r, 200, fmt.Sprintf(`{"v":%d,"g":%d,"xs":[1,2,3]}`, v, id)), nil
}

type csBody struct {
	V  int64 `json:"v"`
	G  int64 `json:"g"`
	Xs []int `json:"xs"`
}

// replayCacheTrace runs one trace and returns what differs from the port's record ("" when nothing).
func replayCacheTrace(t *testing.T, tr csTrace) string {
	var diff string
	synctest.Test(t, func(t *testing.T) {
		app := &csApp{t0: time.Now(), ops: tr.Ops, gets: map[int][]int64{}}
		c, err := New(Config{App: "sonarr", URL: "http://sim.invalid", APIKey: "k" + "ey", HTTP: &http.Client{Transport: app},
			Log: slog.New(slog.DiscardHandler)})
		if err != nil {
			diff = err.Error()
			return
		}
		var mu sync.Mutex
		reads := map[int][]int64{}
		var shared []string
		var wg sync.WaitGroup
		var last int64
		for j, op := range tr.Ops {
			j, op := j, op
			if end := op[2] + op[4]; end > last {
				last = end
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				time.Sleep(time.Duration(op[2]-app.now()) * time.Microsecond)
				q := url.Values{"op": {strconv.Itoa(j)}}
				if op[0] == 2 {
					c.Do(context.Background(), http.MethodPost, "/w", q, nil, nil, RequestTimeout)
					return
				}
				ctx := context.Background()
				if op[3] > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, time.Duration(op[3]-op[2])*time.Microsecond)
					defer cancel()
				}
				k := strconv.FormatInt(op[1], 10)
				var out csBody
				err := c.GetCachedAs(ctx, time.Duration(tr.TTL[op[1]])*time.Microsecond, RequestTimeout, "k"+k, "/k"+k, q, &out)
				rd := []int64{int64(j), 0, app.now(), out.G, out.V}
				switch {
				case err == nil:
					// C7: a value of one's own: what a caller does to it must not show in another's.
					if !slices.Equal(out.Xs, []int{1, 2, 3}) {
						mu.Lock()
						shared = append(shared, fmt.Sprintf("read %d got a shared value %v", j, out.Xs))
						mu.Unlock()
					}
					for i := range out.Xs {
						out.Xs[i] = 9
					}
				case ctx.Err() != nil:
					rd = []int64{int64(j), 2, rd[2], -1, 0}
				default:
					rd = []int64{int64(j), 1, rd[2], -1, 0}
				}
				mu.Lock()
				reads[j] = rd
				mu.Unlock()
			}()
		}
		wg.Wait()
		// the shared requests of callers that left run on to their own end (30 s at most)
		time.Sleep(time.Duration(last)*time.Microsecond + time.Minute)
		synctest.Wait()
		diff = strings.Join(shared, "; ")
		// compare the reads
		var got [][]int64
		for j := range tr.Ops {
			if r, ok := reads[j]; ok {
				got = append(got, r)
			}
		}
		if len(got) != len(tr.Reads) {
			diff += fmt.Sprintf("; %d reads answered, port %d", len(got), len(tr.Reads))
		} else {
			for i := range got {
				if !slices.Equal(got[i], tr.Reads[i]) && !strings.Contains(diff, "read ") {
					diff += fmt.Sprintf("; read op %d: Go %v, port %v", got[i][0], got[i], tr.Reads[i])
				}
			}
		}
		// compare the upstream requests
		ids := make([]int, 0, len(app.gets))
		for id := range app.gets {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		if len(ids) != len(tr.Gets) {
			diff += fmt.Sprintf("; %d upstream GETs, port %d", len(ids), len(tr.Gets))
		} else {
			for i, id := range ids {
				g := app.gets[id]
				want := tr.Gets[i]
				if int64(id) != want[0] || g[0] != want[1] || g[1] != want[2] || g[2] != want[3] || g[3] != tr.Ops[id][2] {
					diff += fmt.Sprintf("; GET of op %d: Go state %d end %d v %d start %d, port %v", id, g[0], g[1], g[2], g[3], want)
					break
				}
			}
		}
		diff = strings.TrimPrefix(diff, "; ")
	})
	return diff
}

func TestCachesimTraces(t *testing.T) {
	dir := "testdata/cachesim"
	if d := os.Getenv("CACHESIM_TRACES"); d != "" {
		dir = d
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) == 0 {
		t.Fatalf("no traces under %s", dir)
	}
	bad, reads := 0, 0
	for _, fn := range files {
		b, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		var tr csTrace
		if err := json.Unmarshal(b, &tr); err != nil {
			t.Fatalf("%s: %v", fn, err)
		}
		reads += len(tr.Reads)
		if d := replayCacheTrace(t, tr); d != "" {
			bad++
			if bad <= 5 {
				t.Errorf("%s: %s", tr.Name, d)
			}
		}
	}
	t.Logf("%d traces (%d reads), %d mismatching", len(files), reads, bad)
}
