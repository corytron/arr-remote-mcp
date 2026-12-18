package mcp

// Interactive release search and grab (design §5.3 "Release 2 writes", D17).
// Sonarr's guid and URLs can carry indexer API keys, so the client only ever
// sees a server-made release_key; the guid stays in an in-memory cache.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Error codes of the release tools (design §5.4).
const (
	CodeReleaseExpired = "release_expired"
	CodeRejected       = "rejected"
)

// Release limits (design §5.3, D17).
const (
	MaxReleases       = 50
	ReleaseKeyTTL     = 30 * time.Minute // Sonarr's own cache lifetime
	ReleaseCacheLimit = 2000
)

// ---- the release_key cache ----

type releaseEntry struct {
	guid      string
	indexerID int
	client    string // Sonarr's download client for it, when it names one
	// movieID and movieTitle name the movie a Radarr release was searched for.
	movieID    int
	movieTitle string
	sum        ReleaseOut
	expires    time.Time
}

// releaseCache maps release_key to the guid it stands for. It is bounded
// (oldest dropped when full), expires entries after ttl and is safe for
// concurrent use.
type releaseCache struct {
	app    string // the app whose releases these are: part of every key (D17)
	mu     sync.Mutex
	secret []byte
	now    func() time.Time
	ttl    time.Duration
	max    int
	m      map[string]releaseEntry
	order  []string // oldest first
}

func newReleaseCache(app string, now func() time.Time) *releaseCache {
	if now == nil {
		now = time.Now
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic("mcp: no randomness: " + err.Error())
	}
	return &releaseCache{app: app, secret: secret, now: now, ttl: ReleaseKeyTTL, max: ReleaseCacheLimit, m: map[string]releaseEntry{}}
}

// key is the first 16 hex characters of HMAC-SHA256(secret, app NUL indexerId NUL guid).
func (c *releaseCache) key(indexerID int, guid string) string {
	h := hmac.New(sha256.New, c.secret)
	h.Write([]byte(c.app + "\x00" + strconv.Itoa(indexerID) + "\x00" + guid))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// put stores e (setting its summary's key) and returns the key.
func (c *releaseCache) put(e releaseEntry) string {
	k := c.key(e.indexerID, e.guid)
	e.sum.ReleaseKey = k
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	e.expires = now.Add(c.ttl)
	if _, ok := c.m[k]; ok {
		c.removeLocked(k)
	}
	// Expired entries sit at the front: every entry has the same ttl.
	for len(c.order) > 0 && !now.Before(c.m[c.order[0]].expires) {
		c.removeLocked(c.order[0])
	}
	for len(c.order) >= c.max {
		c.removeLocked(c.order[0])
	}
	c.m[k] = e
	c.order = append(c.order, k)
	return k
}

func (c *releaseCache) removeLocked(k string) {
	delete(c.m, k)
	for i, o := range c.order {
		if o == k {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

// get returns the entry for k, or false when unknown or expired.
func (c *releaseCache) get(k string) (releaseEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if ok && !c.now().Before(e.expires) {
		c.removeLocked(k)
		return releaseEntry{}, false
	}
	return e, ok
}

func (c *releaseCache) drop(k string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.removeLocked(k)
}

// ---- search_releases ----

// SearchReleasesIn is the search_releases input.
type SearchReleasesIn struct {
	AppArg
	MovieID      int  `json:"movie_id,omitempty" jsonschema:"Radarr: search one movie"`
	EpisodeID    int  `json:"episode_id,omitempty" jsonschema:"search one episode (an id from get_series episodes or list_queue)"`
	SeriesID     int  `json:"series_id,omitempty" jsonschema:"with season_number: search one season"`
	SeasonNumber *int `json:"season_number,omitempty" jsonschema:"with series_id: the season to search"`
}

// ReleaseOut is one release as the client sees it: no guid, URL or hash.
type ReleaseOut struct {
	ReleaseKey     string   `json:"release_key" jsonschema:"opaque key for grab_release, valid for 30 minutes"`
	Title          string   `json:"title" jsonschema:"untrusted text"`
	Indexer        string   `json:"indexer" jsonschema:"untrusted text"`
	Protocol       string   `json:"protocol"`
	SizeBytes      int64    `json:"size_bytes"`
	AgeHours       float64  `json:"age_hours"`
	Seeders        *int     `json:"seeders,omitempty"`
	Leechers       *int     `json:"leechers,omitempty"`
	Quality        string   `json:"quality"`
	Languages      []string `json:"languages"`
	CustomFmtScore int      `json:"custom_format_score"`
	Edition        string   `json:"edition,omitempty" jsonschema:"Radarr: the edition the release names; untrusted text"`
	FullSeason     bool     `json:"full_season"`
	SeasonNumber   *int     `json:"season_number,omitempty"`
	EpisodeNumbers []int    `json:"episode_numbers,omitzero"`
	Approved       bool     `json:"approved"`
	Rejections     []string `json:"rejections" jsonschema:"untrusted text: why Sonarr would not grab it by itself"`
}

// SearchReleasesOut is the search_releases result.
type SearchReleasesOut struct {
	AppOut
	MovieID    int          `json:"movie_id,omitempty" jsonschema:"Radarr: the movie searched"`
	MovieTitle string       `json:"movie_title,omitempty" jsonschema:"Radarr: untrusted text"`
	Year       int          `json:"year,omitempty" jsonschema:"Radarr: the movie's year"`
	Count      int          `json:"count"`
	Releases   []ReleaseOut `json:"releases"`
}

func releaseOut(r sonarr.Release) ReleaseOut {
	o := ReleaseOut{Title: Sanitize(r.Title), Indexer: Sanitize(r.Indexer), Protocol: Sanitize(r.Protocol), SizeBytes: r.Size,
		AgeHours: math.Round(r.AgeHours*10) / 10, Seeders: r.Seeders, Leechers: r.Leechers, Quality: Sanitize(r.Quality.Quality.Name),
		Languages: []string{}, CustomFmtScore: r.CustomFormatScore, FullSeason: r.FullSeason, EpisodeNumbers: []int{},
		Approved: r.Approved, Rejections: []string{}}
	for _, l := range r.Languages {
		o.Languages = append(o.Languages, Sanitize(l.Name))
	}
	if r.SeasonNumber > 0 || r.FullSeason {
		n := r.SeasonNumber
		o.SeasonNumber = &n
	}
	o.EpisodeNumbers = append(o.EpisodeNumbers, r.EpisodeNumbers...)
	for _, s := range r.Rejections {
		o.Rejections = append(o.Rejections, Sanitize(s))
	}
	return o
}

func (w *writes) cache() *releaseCache {
	if w.rel == nil {
		w.rel = newReleaseCache(AppSonarr, time.Now)
	}
	return w.rel
}

func (w *writes) searchReleases(ctx context.Context, req *sdk.CallToolRequest, in SearchReleasesIn) (*sdk.CallToolResult, SearchReleasesOut, error) {
	fail := func(err error) (*sdk.CallToolResult, SearchReleasesOut, error) { return nil, SearchReleasesOut{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if err := wrongAppID(AppSonarr, in.MovieID != 0, "movie_id"); err != nil {
		return fail(err)
	}
	var rs []sonarr.Release
	var err error
	// Sonarr answers an unknown id on GET /release with 500, so check first
	// (a cheap read that touches no indexer).
	switch {
	case in.EpisodeID > 0 && in.SeriesID == 0 && in.SeasonNumber == nil:
		if _, e := w.c.EpisodeForRelease(ctx, in.EpisodeID); e != nil {
			if sonarr.KindOf(e) == sonarr.KindNotFound {
				return fail(&toolError{CodeUnknownEpisode, "No episode has episode_id " + strconv.Itoa(in.EpisodeID) + "."})
			}
			return fail(sonarrErr(w.log, "search_releases", "", e))
		}
		rs, err = w.c.SearchReleasesForEpisode(ctx, in.EpisodeID)
	case in.EpisodeID == 0 && in.SeriesID > 0 && in.SeasonNumber != nil && *in.SeasonNumber >= 0:
		if _, e := w.c.SeriesByID(ctx, in.SeriesID); e != nil {
			if sonarr.KindOf(e) == sonarr.KindNotFound {
				return fail(&toolError{CodeUnknownSeries, "No series has series_id " + strconv.Itoa(in.SeriesID) + "."})
			}
			return fail(sonarrErr(w.log, "search_releases", "", e))
		}
		rs, err = w.c.SearchReleasesForSeason(ctx, in.SeriesID, *in.SeasonNumber)
	case in.EpisodeID == 0 && in.SeriesID > 0 && in.SeasonNumber == nil:
		return fail(&toolError{CodeInvalidInput, "A whole-series search is too slow for one call. Give season_number too, or an episode_id."})
	default:
		return fail(&toolError{CodeInvalidInput, "Give exactly one target: episode_id, or series_id with season_number."})
	}
	if err != nil {
		return fail(sonarrErr(w.log, "search_releases", "such episode or series", err))
	}
	out := SearchReleasesOut{Releases: []ReleaseOut{}}
	for _, r := range rs {
		if len(out.Releases) >= MaxReleases {
			break
		}
		if r.GUID == "" || r.IndexerID <= 0 { // nothing to grab it by
			continue
		}
		o := releaseOut(r)
		o.ReleaseKey = w.cache().put(releaseEntry{guid: r.GUID, indexerID: r.IndexerID, client: Sanitize(r.DownloadClient), sum: o})
		out.Releases = append(out.Releases, o)
	}
	out.Count = len(out.Releases)
	return nil, out, nil
}

// ---- grab_release ----

// GrabReleaseIn is the grab_release input.
type GrabReleaseIn struct {
	AppArg
	ReleaseKey    string `json:"release_key" jsonschema:"a release_key from search_releases (valid for 30 minutes)"`
	AllowRejected bool   `json:"allow_rejected,omitempty" jsonschema:"grab a release Sonarr rejected; only after explaining each rejection and the user agreeing"`
	Confirm       bool   `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// GrabReleaseOut is the grab_release preview or result.
type GrabReleaseOut struct {
	AppOut
	Release        ReleaseOut `json:"release"`
	Effects        []string   `json:"effects"`
	Confirmed      bool       `json:"confirmed"`
	Title          string     `json:"title,omitempty" jsonschema:"untrusted text"`
	DownloadClient string     `json:"download_client,omitempty" jsonschema:"untrusted text"`
	MovieID        int        `json:"movie_id,omitempty" jsonschema:"Radarr: the movie the release is for"`
	MovieTitle     string     `json:"movie_title,omitempty" jsonschema:"Radarr: untrusted text"`
}

func expired() error {
	return &toolError{CodeReleaseExpired, "That release is no longer available (keys last 30 minutes). Run search_releases again."}
}

func (w *writes) grabRelease(ctx context.Context, req *sdk.CallToolRequest, in GrabReleaseIn) (*sdk.CallToolResult, GrabReleaseOut, error) {
	fail := func(err error) (*sdk.CallToolResult, GrabReleaseOut, error) { return nil, GrabReleaseOut{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	e, ok := w.cache().get(in.ReleaseKey)
	if !ok {
		return fail(expired())
	}
	to := "the download client"
	if e.client != "" {
		to = e.client
	}
	out := GrabReleaseOut{Release: e.sum, Effects: []string{"Sonarr sends this release to " + to}}
	if !e.sum.Approved {
		out.Effects = append(out.Effects, "Sonarr rejected this release (see rejections): grabbing it needs allow_rejected, only after the user agrees")
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if !e.sum.Approved && !in.AllowRejected {
		return fail(&toolError{CodeRejected, "Sonarr rejected this release. Explain each rejection to the user and, if they agree, call again with allow_rejected: true."})
	}
	lock := "release:" + in.ReleaseKey
	if !w.locks.tryLock(lock) {
		return fail(busy("this release"))
	}
	defer w.locks.unlock(lock)
	// Another confirm may have grabbed it between the read above and the lock.
	if _, ok := w.cache().get(in.ReleaseKey); !ok {
		return fail(expired())
	}
	client := clientOf(req)
	w.log.Warn("grab_release start", "title", short(e.sum.Title), "indexer_id", e.indexerID, "allow_rejected", in.AllowRejected, "client_id", client)
	err := w.c.GrabRelease(ctx, e.guid, e.indexerID)
	if err != nil {
		w.log.Warn("grab_release finish", "title", short(e.sum.Title), "indexer_id", e.indexerID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		if sonarr.KindOf(err) == sonarr.KindNotFound { // Sonarr's own cache expired
			w.cache().drop(in.ReleaseKey)
			return fail(expired())
		}
		return fail(sonarrErr(w.log, "grab_release", "", err))
	}
	w.log.Warn("grab_release finish", "title", short(e.sum.Title), "indexer_id", e.indexerID, "outcome", "grabbed", "client_id", client)
	w.cache().drop(in.ReleaseKey) // a key grabs once; a retry is release_expired
	out.Confirmed, out.Title, out.DownloadClient = true, e.sum.Title, e.client
	return nil, out, nil
}

func (t *writeTools) registerReleases(srv *sdk.Server) {
	f, tr := false, true
	a := t.apps
	title, d := a.toolText("search_releases", "Search releases by hand",
		"Ask every indexer for releases of one episode (episode_id) or one season (series_id with season_number) and list up to 50, approved first, with why Sonarr rejected any. Each has a release_key for grab_release, valid 30 minutes. It can take over a minute: run it only when the user asks to pick a release by hand, never in a loop or for a whole series. Nothing is downloaded. "+untrustedShort)
	addShared(a, srv, &sdk.Tool{Name: "search_releases", Title: title, Description: d,
		Annotations: &sdk.ToolAnnotations{Title: title, ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: &f, OpenWorldHint: &tr}},
		map[string]handler[SearchReleasesIn, SearchReleasesOut]{AppSonarr: t.s.searchReleases, AppRadarr: t.r.searchReleases})
	title, d = a.toolText("grab_release", "Grab a release",
		"Send a release from search_releases to the download client, only one the user chose. Without confirm it only previews the release, its rejections and what will happen; show it, then call again with confirm: true. A release Sonarr rejected needs allow_rejected: true, only after explaining each rejection and the user agreeing. release_expired: search again. "+untrustedShort)
	addShared(a, srv, &sdk.Tool{Name: "grab_release", Title: title, Description: d,
		Annotations: &sdk.ToolAnnotations{Title: title, ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: &f, OpenWorldHint: &f}},
		map[string]handler[GrabReleaseIn, GrabReleaseOut]{AppSonarr: t.s.grabRelease, AppRadarr: t.r.grabRelease})
}
