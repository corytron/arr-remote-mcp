package mcp

import (
	"bytes"
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// One line per initialize and tools/list, with the client, scopes and the
// number of tools sent; never the token (#80).
func TestClientLog(t *testing.T) {
	var buf syncBuf
	r := newRig(t, func(o *Options) { o.Log = slog.New(slog.NewJSONHandler(&buf, nil)) })
	cs := r.session(t)
	lt, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	var initLine, listLine string
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(l, `"method":"initialize"`), strings.Contains(l, `"method":"server/discover"`):
			initLine = l
		case strings.Contains(l, `"method":"tools/list"`):
			listLine = l
		}
	}
	if !strings.Contains(initLine, `"client":"test"`) || !strings.Contains(initLine, `"scopes":["offline_access","sonarr:read"]`) {
		t.Fatalf("initialize line: %s", initLine)
	}
	if want := `"tools":` + strconv.Itoa(len(lt.Tools)); !strings.Contains(listLine, want) || !strings.Contains(listLine, `"client":"test"`) {
		t.Fatalf("tools/list line (want %s): %s", want, listLine)
	}
	if strings.Contains(out, r.good) {
		t.Fatal("token logged")
	}
}

func TestShort(t *testing.T) {
	if got := short("a\x1b[31mb" + strings.Repeat("x", 100)); strings.ContainsRune(got, 0x1b) || len([]rune(got)) != 80 {
		t.Fatalf("short = %q", got)
	}
}

// Every tools/call logs one "tool call" line with the tool, ms, the series
// or download named, the result and client_id (design §5).
func TestToolTiming(t *testing.T) {
	var buf syncBuf
	r := newRig(t, func(o *Options) { o.Log = slog.New(slog.NewJSONHandler(&buf, nil)) })
	cs := r.session(t)
	// No tool is registered yet in this scaffold: an unknown tool still logs.
	_, _ = cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_series", Arguments: map[string]any{"series_id": 7}})
	var line string
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, `"msg":"tool call"`) {
			line = l
		}
	}
	for _, want := range []string{`"level":"INFO"`, `"tool":"get_series"`, `"ms":`, `"series_id":7`, `"result":`, `"client_id":`} {
		if !strings.Contains(line, want) {
			t.Errorf("line lacks %s: %s", want, line)
		}
	}
	if strings.Contains(line, `"download_id":`) {
		t.Errorf("download_id on a call without one: %s", line)
	}
}
