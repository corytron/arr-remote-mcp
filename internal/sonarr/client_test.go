package sonarr

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/corytron/sonarr-remote-mcp/test/fake"
)

func newClient(t *testing.T, url, key string) *Client {
	t.Helper()
	c, err := New(Config{URL: url, APIKey: key, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewValidates(t *testing.T) {
	for _, u := range []string{"", "ftp://h", "http://", "http://u:p@h", "http://h/?a=1", "http://h/#f"} {
		if _, err := New(Config{URL: u, APIKey: "k"}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	if _, err := New(Config{URL: "http://h:8989"}); err == nil {
		t.Error("empty key accepted")
	}
}

func TestLinkAndStatus(t *testing.T) {
	f := fake.New()
	defer f.Close()
	c := newClient(t, f.URL, fake.Key)
	l := c.CheckLink(context.Background())
	if !l.Checked || !l.Reachable || l.Version != "4.0.17.2952" || l.LastOK.IsZero() {
		t.Fatalf("link %+v", l)
	}
	f.SetDown(true)
	if l := c.CheckLink(context.Background()); l.Reachable || l.Err != KindBadResponse || l.Version != "4.0.17.2952" {
		t.Fatalf("down link %+v", l)
	}
	bad := newClient(t, f.URL, "wrong")
	f.SetDown(false)
	if l := bad.CheckLink(context.Background()); l.Reachable || l.Err != KindUnauthorized {
		t.Fatalf("wrong key link %+v", l)
	}
}

func TestURLBaseAndKeyHeader(t *testing.T) {
	var gotPath, gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("X-Api-Key")
		w.Write([]byte(`{"version":"4.0"}`))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL+"/sonarr/", "k1")
	if _, err := c.SystemStatus(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/sonarr/api/v3/system/status" || gotKey != "k1" {
		t.Fatalf("path %q key %q", gotPath, gotKey)
	}
}

func TestErrorsClassifiedAndKeyFree(t *testing.T) {
	const key = "secret-key-value"
	for status, want := range map[int]Kind{401: KindUnauthorized, 403: KindUnauthorized, 404: KindNotFound, 400: KindRejected, 500: KindBadResponse, 302: KindBadResponse} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if status == 302 {
				http.Redirect(w, r, "http://elsewhere.example/"+key, http.StatusFound)
				return
			}
			w.WriteHeader(status)
			if status == 400 {
				w.Write([]byte(`[{"propertyName":"Path","errorMessage":"Path already configured"}]`))
			}
		}))
		c := newClient(t, srv.URL, key)
		_, err := c.SystemStatus(context.Background())
		srv.Close()
		if KindOf(err) != want {
			t.Errorf("%d: kind %v (%v)", status, KindOf(err), err)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("%d: key in error %v", status, err)
		}
		if status == 400 {
			if e := err.(*Error); len(e.Messages) != 1 || e.Messages[0] != "Path already configured" {
				t.Errorf("messages %v", e.Messages)
			}
		}
	}
	// Transport failure.
	c := newClient(t, "http://127.0.0.1:1", key)
	if _, err := c.SystemStatus(context.Background()); KindOf(err) != KindUnreachable || strings.Contains(err.Error(), key) {
		t.Fatalf("unreachable: %v", err)
	}
}

func TestOversizeAndGarbage(t *testing.T) {
	big := strings.Repeat("x", MaxResponse+10)
	for name, body := range map[string]string{"oversize": big, "garbage": "{not json"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
		c := newClient(t, srv.URL, "k")
		_, err := c.SystemStatus(context.Background())
		srv.Close()
		if KindOf(err) != KindBadResponse {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRunStopsWithContext(t *testing.T) {
	f := fake.New()
	defer f.Close()
	c := newClient(t, f.URL, fake.Key)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx, 10*time.Millisecond); close(done) }()
	for end := time.Now().Add(2 * time.Second); !c.Link().Checked && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
	if !c.Link().Reachable {
		t.Fatal("never reachable")
	}
}

func FuzzValidationMessages(f *testing.F) {
	for _, s := range []string{`[{"propertyName":"Path","errorMessage":"x"}]`, `{"message":"m"}`, `plain`, `<html>`, ``, `[{}]`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, m := range validationMessages(b) {
			if m == "" {
				t.Fatal("empty message")
			}
		}
	})
}
