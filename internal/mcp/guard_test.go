package mcp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/arr"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	"github.com/corytron/arr-remote-mcp/test/fake"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type emptyIn struct{}
type emptyOut struct{}

// guardSession serves two tools behind the same middleware order as
// NewServer: "boom" panics, "slow" waits for its context and fails, "late"
// waits for the deadline and still succeeds, "fine" answers.
func guardSession(t *testing.T, log *slog.Logger) *sdk.ClientSession {
	t.Helper()
	s := sdk.NewServer(&sdk.Implementation{Name: "g", Version: "0"}, nil)
	s.AddReceivingMiddleware(toolTiming(log, time.Now), toolDeadline(), toolRecovery(log))
	sdk.AddTool(s, &sdk.Tool{Name: "boom"}, func(context.Context, *sdk.CallToolRequest, emptyIn) (*sdk.CallToolResult, emptyOut, error) {
		panic("kaput")
	})
	sdk.AddTool(s, &sdk.Tool{Name: "slow"}, func(ctx context.Context, _ *sdk.CallToolRequest, _ emptyIn) (*sdk.CallToolResult, emptyOut, error) {
		<-ctx.Done()
		return nil, emptyOut{}, &toolError{CodeSonarrUnreachable, "Sonarr did not answer in time."}
	})
	sdk.AddTool(s, &sdk.Tool{Name: "late"}, func(ctx context.Context, _ *sdk.CallToolRequest, _ emptyIn) (*sdk.CallToolResult, emptyOut, error) {
		<-ctx.Done()
		return nil, emptyOut{}, nil
	})
	sdk.AddTool(s, &sdk.Tool{Name: "fine"}, func(context.Context, *sdk.CallToolRequest, emptyIn) (*sdk.CallToolResult, emptyOut, error) {
		return nil, emptyOut{}, nil
	})
	ct, st := sdk.NewInMemoryTransports()
	ss, err := s.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "c", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func errCode(t *testing.T, res *sdk.CallToolResult) string {
	t.Helper()
	if !res.IsError {
		t.Fatalf("not an error: %s", text(res))
	}
	var e struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal([]byte(text(res)), &e); err != nil {
		t.Fatalf("error text %q: %v", text(res), err)
	}
	return e.Error.Code
}

func TestPanicIsInternalAndServerKeepsServing(t *testing.T) {
	var buf syncBuf
	cs := guardSession(t, slog.New(slog.NewJSONHandler(&buf, nil)))
	res := call(t, cs, "boom", nil)
	if got := errCode(t, res); got != CodeInternal {
		t.Fatalf("code %q", got)
	}
	if strings.Contains(text(res), "kaput") {
		t.Fatalf("panic text leaked to the client: %s", text(res))
	}
	if r := call(t, cs, "fine", nil); r.IsError {
		t.Fatalf("server stopped serving: %s", text(r))
	}
	out := buf.String()
	if !strings.Contains(out, `"level":"ERROR"`) || !strings.Contains(out, "kaput") || !strings.Contains(out, "goroutine") {
		t.Fatalf("panic not logged with its stack: %s", out)
	}
	// The timing line still names the error code.
	if !strings.Contains(out, `"result":"internal"`) {
		t.Fatalf("tool call line: %s", out)
	}
}

func TestToolDeadline(t *testing.T) {
	old := ToolDeadline
	ToolDeadline = 80 * time.Millisecond
	t.Cleanup(func() { ToolDeadline = old })
	cs := guardSession(t, slog.New(slog.DiscardHandler))
	res := call(t, cs, "slow", nil)
	if got := errCode(t, res); got != CodeTimeout {
		t.Fatalf("code %q", got)
	}
	if !strings.Contains(text(res), "get_command or list_queue") {
		t.Fatalf("message: %s", text(res))
	}
	// A success that arrives just past the deadline is passed through.
	if r := call(t, cs, "late", nil); r.IsError {
		t.Fatalf("late success turned into an error: %s", text(r))
	}
	if r := call(t, cs, "fine", nil); r.IsError {
		t.Fatalf("fine: %s", text(r))
	}
}

func TestToolCallLogHasBytes(t *testing.T) {
	var buf syncBuf
	r := newRig(t, func(o *Options) { o.Log = slog.New(slog.NewJSONHandler(&buf, nil)) })
	cs := r.session(t)
	res := call(t, cs, "list_series", nil)
	var line string
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, `"msg":"tool call"`) {
			line = l
		}
	}
	if want := `"bytes":` + strconv.Itoa(len(text(res))); !strings.Contains(line, want) {
		t.Fatalf("want %s in %s", want, line)
	}
	if strings.Index(line, `"ms"`) > strings.Index(line, `"bytes"`) {
		t.Fatalf("bytes must follow ms: %s", line)
	}
	if n := resultBytes(&sdk.CallToolResult{Content: []sdk.Content{&sdk.ImageContent{}}}); n != 0 {
		t.Fatalf("no text, bytes %d", n)
	}
}

// lookupRig serves lookup_series over a plain Sonarr stand-in.
func lookupRig(t *testing.T, lookup http.HandlerFunc) (*sdk.ClientSession, *atomic.Int32) {
	t.Helper()
	oldWait := arr.RetryWait
	arr.RetryWait = 5 * time.Millisecond
	t.Cleanup(func() { arr.RetryWait = oldWait })
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if strings.HasSuffix(r.URL.Path, "/series/lookup") {
			lookup(w, r)
			return
		}
		w.Write([]byte(`[]`))
	}))
	t.Cleanup(up.Close)
	sc, err := sonarr.New(sonarr.Config{URL: up.URL, APIKey: fake.Key, Log: slog.New(slog.DiscardHandler), NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, func(o *Options) { o.Sonarr = sc })
	return r.session(t), &hits
}

func TestLookupUnavailable(t *testing.T) {
	cases := []struct {
		name    string
		term    string
		handler http.HandlerFunc
		want    string
	}{
		{"title 503", "Moon Garden", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusServiceUnavailable) }, CodeLookupUnavailable},
		{"title 500", "Moon Garden", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusInternalServerError) }, CodeLookupUnavailable},
		{"title timeout", "Moon Garden", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, CodeLookupUnavailable},
		{"tvdb 503 unchanged", "tvdb:123", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusServiceUnavailable) }, CodeSonarrError},
		{"tvdb ok", "tvdb:123", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`[]`)) }, ""},
		{"title wrong key unchanged", "Moon Garden", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusUnauthorized) }, CodeSonarrUnauthorized},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			old := sonarr.LookupTimeout
			sonarr.LookupTimeout = 1500 * time.Millisecond
			t.Cleanup(func() { sonarr.LookupTimeout = old })
			cs, _ := lookupRig(t, c.handler)
			res := call(t, cs, "lookup_series", map[string]any{"term": c.term})
			if c.want == "" {
				if res.IsError {
					t.Fatalf("error: %s", text(res))
				}
				return
			}
			if got := errCode(t, res); got != c.want {
				t.Fatalf("code %q, want %q: %s", got, c.want, text(res))
			}
			if c.want == CodeLookupUnavailable && (!strings.Contains(text(res), "metadata search is slow or down") || !strings.Contains(text(res), "as tvdb:")) {
				t.Fatalf("message: %s", text(res))
			}
		})
	}
}

// Sonarr itself being unreachable is not a lookup problem.
func TestLookupConnectionRefusedUnchanged(t *testing.T) {
	up := httptest.NewServer(http.NotFoundHandler())
	url := up.URL
	up.Close()
	sc, err := sonarr.New(sonarr.Config{URL: url, APIKey: fake.Key, Log: slog.New(slog.DiscardHandler), NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t, func(o *Options) { o.Sonarr = sc })
	res := call(t, r.session(t), "lookup_series", map[string]any{"term": "Moon Garden"})
	if got := errCode(t, res); got != CodeSonarrUnreachable {
		t.Fatalf("code %q", got)
	}
}
