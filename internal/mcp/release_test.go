package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/corytron/arr-remote-mcp/test/fake"
)

const releaseEpisode = 103 // series 1, season 1, episode 1 in the fake

// unknownKey is a well-formed release_key nobody was given (built from parts for the secret scanner).
const unknownKey = "0123" + "4567" + "89ab" + "cdef"

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func releases(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	var rs []map[string]any
	for _, v := range out["releases"].([]any) {
		rs = append(rs, v.(map[string]any))
	}
	return rs
}

func keyOf(t *testing.T, rs []map[string]any, titleHas string) string {
	t.Helper()
	for _, r := range rs {
		if strings.Contains(r["title"].(string), titleHas) {
			return r["release_key"].(string)
		}
	}
	t.Fatalf("no release with %q", titleHas)
	return ""
}

func TestSearchReleasesGolden(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	res := call(t, cs, "search_releases", map[string]any{"episode_id": releaseEpisode})
	out := structured(t, res)
	golden(t, "search_releases_episode", scrubKeys(out))
	if int(out["count"].(float64)) != 3 {
		t.Fatalf("count %v", out["count"])
	}
	// The order is Sonarr's, and the key is 16 hex characters.
	rs := releases(t, out)
	if !strings.Contains(rs[0]["title"].(string), "WEBDL-1080p") || rs[2]["approved"] != false {
		t.Fatalf("order: %v", rs)
	}
	if k := rs[0]["release_key"].(string); len(k) != 16 || strings.Trim(k, unknownKey) != "" {
		t.Fatalf("key %q", k)
	}
	season := structured(t, call(t, cs, "search_releases", map[string]any{"series_id": 1, "season_number": 1}))
	golden(t, "search_releases_season", scrubKeys(season))
	if sr := releases(t, season)[0]; sr["full_season"] != true || sr["season_number"] != float64(1) {
		t.Fatalf("season release: %v", sr)
	}
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a search wrote")
	}
}

// scrubKeys replaces the random release keys so a golden is stable.
func scrubKeys(out map[string]any) map[string]any {
	b, _ := json.Marshal(out)
	var c map[string]any
	_ = json.Unmarshal(b, &c)
	for i, v := range c["releases"].([]any) {
		v.(map[string]any)["release_key"] = fmt.Sprintf("KEY%d", i)
	}
	return c
}

func TestSearchReleasesNeverLeaksSecrets(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	for _, args := range []map[string]any{{"episode_id": releaseEpisode}, {"series_id": 1, "season_number": 1}} {
		res := call(t, cs, "search_releases", args)
		b, _ := json.Marshal(res)
		for _, s := range fake.ReleaseSecrets() {
			if strings.Contains(string(b), s) {
				t.Fatalf("output holds %q: %s", s, b)
			}
		}
		for _, k := range []string{"guid", "downloadUrl", "download_url", "magnetUrl", "infoUrl", "commentUrl", "infoHash", "info_hash"} {
			if strings.Contains(string(b), `"`+k+`"`) {
				t.Fatalf("output has field %s", k)
			}
		}
	}
}

func TestSearchReleasesInputs(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	for name, args := range map[string]map[string]any{
		"whole series":   {"series_id": 1},
		"nothing":        {},
		"both":           {"episode_id": releaseEpisode, "series_id": 1, "season_number": 1},
		"season only":    {"season_number": 1},
		"episode+season": {"episode_id": releaseEpisode, "season_number": 1},
	} {
		t.Run(name, func(t *testing.T) { wantCode(t, call(t, cs, "search_releases", args), CodeInvalidInput) })
	}
	wantCode(t, call(t, cs, "search_releases", map[string]any{"episode_id": 99999}), CodeUnknownEpisode)
	wantCode(t, call(t, cs, "search_releases", map[string]any{"series_id": 99999, "season_number": 1}), CodeUnknownSeries)
	// Season 0 (specials) is a valid season.
	structured(t, call(t, cs, "search_releases", map[string]any{"series_id": 1, "season_number": 0}))
}

func TestReleaseToolsNeedWriteScope(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.sessionWith(t, r.auth.tokenScope(t, "readonly", resource, time.Hour, "sonarr:read"))
	wantCode(t, call(t, cs, "search_releases", map[string]any{"episode_id": releaseEpisode}), CodeInsufficientScope)
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": "abc", "confirm": true}), CodeInsufficientScope)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a refused call wrote")
	}
}

func TestReleaseToolAnnotations(t *testing.T) {
	r, _ := writeRig(t, nil)
	res, err := r.session(t).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, tool := range res.Tools {
		switch tool.Name {
		case "search_releases":
			a := tool.Annotations
			if a.ReadOnlyHint || a.IdempotentHint || a.OpenWorldHint == nil || !*a.OpenWorldHint {
				t.Fatalf("search_releases annotations: %+v", a)
			}
			seen++
		case "grab_release":
			if tool.Annotations.ReadOnlyHint || tool.Annotations.IdempotentHint {
				t.Fatalf("grab_release annotations: %+v", tool.Annotations)
			}
			seen++
		}
	}
	if seen != 2 {
		t.Fatal("release tools not listed")
	}
}

func TestGrabReleasePreviewThenConfirm(t *testing.T) {
	r, logs := writeRig(t, nil)
	cs := r.session(t)
	rs := releases(t, structured(t, call(t, cs, "search_releases", map[string]any{"episode_id": releaseEpisode})))
	key := keyOf(t, rs, "WEBDL-1080p")
	prev := structured(t, call(t, cs, "grab_release", map[string]any{"release_key": key}))
	golden(t, "grab_release_preview", scrubRelease(prev))
	if len(r.fake.Writes()) != 0 || prev["confirmed"] != false {
		t.Fatalf("preview wrote or confirmed: %v", prev)
	}
	done := structured(t, call(t, cs, "grab_release", map[string]any{"release_key": key, "confirm": true}))
	golden(t, "grab_release_confirm", scrubRelease(done))
	w := r.fake.Writes()
	if len(w) != 1 || w[0].Method != "POST" || w[0].Path != "/api/v3/release" || w[0].Query != "" {
		t.Fatalf("writes: %+v", w)
	}
	var body map[string]any
	_ = json.Unmarshal(w[0].Body, &body)
	if len(body) != 2 || body["guid"] != fake.ReleaseGUIDApproved || body["indexerId"] != float64(1) {
		t.Fatalf("body: %s", w[0].Body)
	}
	// A key grabs once: a retry is release_expired and posts nothing.
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": key, "confirm": true}), CodeReleaseExpired)
	if len(r.fake.Writes()) != 1 {
		t.Fatalf("a retry wrote: %+v", r.fake.Writes())
	}
	l := logs.String()
	if !strings.Contains(l, "grab_release start") || !strings.Contains(l, "grab_release finish") || !strings.Contains(l, "indexer_id=1") || strings.Contains(l, fake.ReleaseGUIDApproved) {
		t.Fatalf("logs: %s", l)
	}
	b, _ := json.Marshal(done)
	for _, s := range fake.ReleaseSecrets() {
		if strings.Contains(string(b), s) {
			t.Fatalf("grab output holds %q", s)
		}
	}
}

func scrubRelease(out map[string]any) map[string]any {
	b, _ := json.Marshal(out)
	var c map[string]any
	_ = json.Unmarshal(b, &c)
	c["release"].(map[string]any)["release_key"] = "KEY"
	return c
}

func TestGrabRejectedNeedsAllowRejected(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	rs := releases(t, structured(t, call(t, cs, "search_releases", map[string]any{"episode_id": releaseEpisode})))
	key := keyOf(t, rs, "HDTV-720p")
	prev := structured(t, call(t, cs, "grab_release", map[string]any{"release_key": key}))
	golden(t, "grab_release_preview_rejected", scrubRelease(prev))
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": key, "confirm": true}), CodeRejected)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("a refused grab wrote")
	}
	structured(t, call(t, cs, "grab_release", map[string]any{"release_key": key, "confirm": true, "allow_rejected": true}))
	if len(r.fake.Writes()) != 1 {
		t.Fatalf("writes: %+v", r.fake.Writes())
	}
}

func TestGrabReleaseExpired(t *testing.T) {
	clock := &testClock{t: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	r, _ := writeRig(t, func(o *Options) { o.Now = clock.Now })
	cs := r.session(t)
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": unknownKey}), CodeReleaseExpired)
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": unknownKey, "confirm": true}), CodeReleaseExpired)

	key := keyOf(t, releases(t, structured(t, call(t, cs, "search_releases", map[string]any{"episode_id": releaseEpisode}))), "WEBDL-1080p")
	clock.Add(ReleaseKeyTTL - time.Second)
	structured(t, call(t, cs, "grab_release", map[string]any{"release_key": key}))
	clock.Add(2 * time.Second)
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": key}), CodeReleaseExpired)
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": key, "confirm": true}), CodeReleaseExpired)
	if len(r.fake.Writes()) != 0 {
		t.Fatal("an expired key wrote")
	}
}

func TestGrabReleaseSonarrCacheExpired(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	key := keyOf(t, releases(t, structured(t, call(t, cs, "search_releases", map[string]any{"episode_id": releaseEpisode}))), "WEBDL-1080p")
	r.fake.ExpireReleases()
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": key, "confirm": true}), CodeReleaseExpired)
	// The key is forgotten, and the lock was released.
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": key}), CodeReleaseExpired)
}

func TestGrabReleaseBusy(t *testing.T) {
	r, _ := writeRig(t, nil)
	cs := r.session(t)
	key := keyOf(t, releases(t, structured(t, call(t, cs, "search_releases", map[string]any{"episode_id": releaseEpisode}))), "WEBDL-1080p")
	r.fake.Set(func(s *fake.Server) { s.Slow = 400 * time.Millisecond })
	first := make(chan struct{})
	go func() {
		defer close(first)
		call(t, r.session(t), "grab_release", map[string]any{"release_key": key, "confirm": true})
	}()
	time.Sleep(150 * time.Millisecond)
	wantCode(t, call(t, cs, "grab_release", map[string]any{"release_key": key, "confirm": true}), CodeBusy)
	<-first
}

func TestReleaseCache(t *testing.T) {
	clock := &testClock{t: time.Unix(1_800_000_000, 0)}
	c := newReleaseCache(AppSonarr, clock.Now)
	c.max = 3
	k1 := c.put(releaseEntry{guid: "g1", indexerID: 1})
	if k1 != c.key(1, "g1") || len(k1) != 16 {
		t.Fatalf("key %q", k1)
	}
	if k := c.put(releaseEntry{guid: "g1", indexerID: 2}); k == k1 {
		t.Fatal("indexer id not part of the key")
	}
	if c2 := newReleaseCache(AppSonarr, clock.Now); c2.key(1, "g1") == k1 {
		t.Fatal("secret is not random per cache")
	}
	e, ok := c.get(k1)
	if !ok || e.guid != "g1" || e.sum.ReleaseKey != k1 {
		t.Fatalf("get: %+v %v", e, ok)
	}
	// Size bound: the oldest goes first.
	c.put(releaseEntry{guid: "g2", indexerID: 1})
	c.put(releaseEntry{guid: "g3", indexerID: 1})
	if _, ok := c.get(k1); ok {
		t.Fatal("oldest survived a full cache")
	}
	if len(c.m) != 3 || len(c.order) != 3 {
		t.Fatalf("size %d/%d", len(c.m), len(c.order))
	}
	// Expiry, and a re-put refreshes it.
	clock.Add(ReleaseKeyTTL - time.Minute)
	k3 := c.put(releaseEntry{guid: "g3", indexerID: 1})
	clock.Add(2 * time.Minute)
	if _, ok := c.get(c.key(1, "g2")); ok {
		t.Fatal("g2 should have expired")
	}
	if _, ok := c.get(k3); !ok {
		t.Fatal("refreshed entry expired")
	}
	if len(c.m) != len(c.order) {
		t.Fatalf("index drift %d/%d", len(c.m), len(c.order))
	}
}
