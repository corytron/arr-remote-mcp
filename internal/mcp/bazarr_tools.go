package mcp

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/bazarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Bazarr's tools (multi-app.md §5.2): its part of get_health and
// get_overview, five read tools and three writes. Bazarr knows a series, an
// episode and a movie by Sonarr's and Radarr's ids, so its tools take
// series_id, episode_id and movie_id as those apps give them.
type bazarrTools struct {
	c     *bazarr.Client
	apps  appSet
	log   *slog.Logger
	locks *keyLocks
	// wait is the waiting rule of multi-app.md §5.4: how long a write waits
	// for Bazarr before it answers "queued".
	wait time.Duration
	// bg is the context of a write that outlives its call.
	bg  context.Context
	now func() time.Time // nil: time.Now
}

// err is a tool error for a failed Bazarr call.
func (b *bazarrTools) err(tool, what string, err error) error {
	return appErr(AppBazarr, b.log, tool, what, err)
}

// bzText cleans free text that Bazarr passes on from a provider or a job:
// sanitised, and every link cut to its scheme and host, because a failed
// request's text quotes the request URL and a provider's key can be in its
// query (#42, design §5.1).
func bzText(s string) string { return RedactURLs(Sanitize(s)) }

// bzCut is bzText capped at n runes; the link is cut before the cap.
func bzCut(s string, n int) string { return cutText(bzText(s), n) }

// partErrors names the failed parts of a combined answer, in the order of parts.
func (b *bazarrTools) partErrors(tool string, parts []string, errs []error) []PartError {
	var out []PartError
	for i, err := range errs {
		if err == nil {
			continue
		}
		code := CodeInternal
		var te *toolError
		if errors.As(b.err(tool, "", err), &te) {
			code = te.Code
		}
		out = append(out, PartError{Part: parts[i], Code: code})
	}
	return out
}

// info is Bazarr's status as its part of get_health and get_overview; ok is
// false (and Error set) when Bazarr could not be read.
func (b *bazarrTools) info(ctx context.Context, tool string) (AppInfo, bool) {
	st, err := b.c.Status(ctx)
	if err != nil {
		k := bazarr.KindOf(err)
		if k == "" || k == bazarr.KindNotFound || k == bazarr.KindRejected {
			k = bazarr.KindBadResponse
		}
		b.log.Warn(AppBazarr+" call failed", "tool", tool, "err", err)
		return AppInfo{Error: string(k)}, false
	}
	return AppInfo{Reachable: true, Version: Sanitize(st.Version), StartTime: ts(st.StartTime)}, true
}

// ---- get_health ----

// ThrottledProvider is a subtitle provider Bazarr has stopped asking.
type ThrottledProvider struct {
	Name   string `json:"name" jsonschema:"untrusted text"`
	Status string `json:"status" jsonschema:"why, in Bazarr's words; untrusted text"`
	Retry  string `json:"retry,omitempty" jsonschema:"when Bazarr tries it again, in its words; untrusted text"`
}

// BazarrLink is Bazarr's own connection to Sonarr or Radarr.
type BazarrLink struct {
	App   string `json:"app" jsonschema:"sonarr or radarr"`
	State string `json:"state" jsonschema:"Bazarr's word for it, e.g. LIVE; empty when it gave none; untrusted text"`
}

var bazarrHealthParts = []string{"issues", "subtitle_providers", "links"}

// health is get_health for app bazarr.
func (b *bazarrTools) health(ctx context.Context, _ *sdk.CallToolRequest, _ AppIn) (*sdk.CallToolResult, HealthOut, error) {
	out := HealthOut{App: AppBazarr, Issues: []HealthIssue{}}
	info, ok := b.info(ctx, "get_health")
	out.Bazarr = &info
	if !ok {
		return nil, out, nil
	}
	var (
		hs     []bazarr.HealthIssue
		provs  []bazarr.Provider
		badges bazarr.Badges
		errs   = make([]error, len(bazarrHealthParts))
	)
	forEachLimit(len(bazarrHealthParts), 0, func(i int) {
		switch i {
		case 0:
			hs, errs[i] = b.c.Health(ctx)
		case 1:
			provs, errs[i] = b.c.Providers(ctx)
		default:
			badges, errs[i] = b.c.Badges(ctx)
		}
	})
	out.Errors = b.partErrors("get_health", bazarrHealthParts, errs)
	for _, h := range hs {
		out.Issues = append(out.Issues, HealthIssue{Source: Sanitize(h.Object), Type: "warning", Message: bzText(h.Issue)})
		out.Counts.Warning++
	}
	if errs[1] == nil {
		out.SubtitleProviders = []ThrottledProvider{}
		for _, p := range provs {
			if p.Throttled {
				out.SubtitleProviders = append(out.SubtitleProviders, ThrottledProvider{Name: Sanitize(p.Name), Status: bzText(p.Status), Retry: bzText(p.Retry)})
			}
		}
	}
	if errs[2] == nil {
		out.Links = []BazarrLink{{App: AppSonarr, State: Sanitize(badges.SonarrLink)}, {App: AppRadarr, State: Sanitize(badges.RadarrLink)}}
	}
	return nil, out, nil
}

// ---- get_overview ----

// BazarrWanted is how many episodes and movies lack a subtitle.
type BazarrWanted struct {
	Episodes int `json:"episodes"`
	Movies   int `json:"movies"`
}

// BazarrOverview is the Bazarr section of get_overview.
type BazarrOverview struct {
	Status             AppInfo       `json:"status"`
	Wanted             BazarrWanted  `json:"wanted" jsonschema:"episodes and movies with a missing subtitle"`
	HealthIssues       int           `json:"health_issues"`
	ProvidersThrottled int           `json:"providers_throttled"`
	Jobs               []StatusCount `json:"jobs" jsonschema:"Bazarr's jobs counted by status"`
	Errors             []PartError   `json:"errors,omitempty" jsonschema:"parts that could not be read, left empty above"`
}

var bazarrOverviewParts = []string{"badges", "jobs"}

// overview is the Bazarr section of get_overview.
func (b *bazarrTools) overview(ctx context.Context) *BazarrOverview {
	out := &BazarrOverview{Jobs: []StatusCount{}}
	info, ok := b.info(ctx, "get_overview")
	out.Status = info
	if !ok {
		return out
	}
	var (
		badges bazarr.Badges
		counts []bazarr.JobCount
		errs   = make([]error, len(bazarrOverviewParts))
	)
	forEachLimit(len(bazarrOverviewParts), 0, func(i int) {
		if i == 0 {
			badges, errs[i] = b.c.Badges(ctx)
		} else {
			counts, errs[i] = b.c.JobCounts(ctx)
		}
	})
	out.Errors = b.partErrors("get_overview", bazarrOverviewParts, errs)
	out.Wanted = BazarrWanted{Episodes: badges.WantedEpisodes, Movies: badges.WantedMovies}
	out.HealthIssues, out.ProvidersThrottled = badges.HealthIssues, badges.ThrottledProviders
	for _, c := range counts {
		out.Jobs = append(out.Jobs, StatusCount{Status: Sanitize(c.Status), Count: c.Count})
	}
	return out
}

// register registers Bazarr's own tools: the five reads always, the three
// writes when writes are on.
func (b *bazarrTools) register(s *sdk.Server, writes bool) {
	b.registerReads(s)
	if writes {
		b.registerWrites(s)
	}
}
