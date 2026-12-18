package mcp

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// get_overview (design §5.2, D19): one call for "what is going on", built
// from the same shaping code as get_health, list_queue, list_stuck_imports,
// get_calendar and get_command.

// Limits of get_overview.
const (
	OverviewDays     = 7
	MaxOverviewItems = 10 // health issues, upcoming episodes and commands
)

const overviewDescription = "Start here for \"what is going on\": one call gives Sonarr's status, health issues, the queue by status, stuck imports " +
	"grouped by series and reason, the next 7 days, wanted counts and running commands. A part that fails is empty and named in errors. "

// overviewDescriptionMulti is the description when the server is more than
// Sonarr alone (multi-app.md §5.2).
const overviewDescriptionMulti = "Start here for \"what is going on\": one call gives, for each app this connection may read (sonarr, radarr), its status, health issues, " +
	"the queue by status, stuck imports grouped by series or movie and reason, the next 7 days, wanted counts and running commands. " +
	"A part that fails is empty and named in that app's errors. An app in not_granted is configured but not approved for this connection: reconnect to add it. "

// OverviewHealth is the health part of get_overview.
type OverviewHealth struct {
	Counts HealthCounts  `json:"counts" jsonschema:"every issue, not only those listed"`
	Issues []HealthIssue `json:"issues" jsonschema:"error first, at most 10"`
}

// OverviewQueue is the queue part of get_overview.
type OverviewQueue struct {
	Total    int           `json:"total" jsonschema:"downloads, merged as in list_queue"`
	Stuck    int           `json:"stuck"`
	ByStatus []StatusCount `json:"by_status" jsonschema:"downloads per status"`
}

// StatusCount is the number of downloads in one queue status. A list and
// not a map: claude.ai leaves out a tool whose schema has a map (§5.1).
type StatusCount struct {
	Status string `json:"status"`
	Count  int    `json:"count"`
}

// OverviewStuck is the stuck part of get_overview.
type OverviewStuck struct {
	Total  int          `json:"total" jsonschema:"stuck downloads"`
	Groups []StuckGroup `json:"groups" jsonschema:"as in list_stuck_imports, at most 10"`
}

// UpcomingEpisode is one episode airing soon.
type UpcomingEpisode struct {
	EpisodeID     int    `json:"episode_id"`
	SeriesID      int    `json:"series_id"`
	SeriesTitle   string `json:"series_title" jsonschema:"untrusted text"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	Title         string `json:"title" jsonschema:"untrusted text"`
	AirDateUTC    string `json:"air_date_utc"`
	HasFile       bool   `json:"has_file"`
}

// OverviewUpcoming is the upcoming part of get_overview.
type OverviewUpcoming struct {
	Days     int               `json:"days"`
	Count    int               `json:"count" jsonschema:"all monitored episodes airing in the window"`
	Episodes []UpcomingEpisode `json:"episodes" jsonschema:"the first 10, soonest first"`
}

// OverviewWanted is the two totals of list_wanted.
type OverviewWanted struct {
	Missing     int `json:"missing"`
	CutoffUnmet int `json:"cutoff_unmet"`
}

// OverviewOut is the get_overview output: one section per configured app
// that the token may read (multi-app.md §5.1, §5.2).
type OverviewOut struct {
	Sonarr     *SonarrOverview    `json:"sonarr,omitempty"`
	Radarr     *RadarrOverview    `json:"radarr,omitempty"`
	Prowlarr   *ProwlarrOverview  `json:"prowlarr,omitempty"`
	Bazarr     *BazarrOverview    `json:"bazarr,omitempty"`
	Profilarr  *ProfilarrOverview `json:"profilarr,omitempty"`
	NotGranted []string           `json:"not_granted" jsonschema:"configured apps this connection was not granted: nothing about them is returned; reconnect and approve them on the consent page"`
}

// SonarrOverview is the Sonarr section of get_overview.
type SonarrOverview struct {
	Status   AppInfo          `json:"status"`
	Health   OverviewHealth   `json:"health"`
	Queue    OverviewQueue    `json:"queue"`
	Stuck    OverviewStuck    `json:"stuck"`
	Upcoming OverviewUpcoming `json:"upcoming"`
	Wanted   OverviewWanted   `json:"wanted"`
	Commands []CommandOut     `json:"commands" jsonschema:"queued and started, at most 10"`
	Errors   []PartError      `json:"errors,omitempty" jsonschema:"parts that could not be read, left empty above"`
}

func emptyOverview() SonarrOverview {
	return SonarrOverview{Health: OverviewHealth{Issues: []HealthIssue{}}, Queue: OverviewQueue{ByStatus: []StatusCount{}},
		Stuck: OverviewStuck{Groups: []StuckGroup{}}, Upcoming: OverviewUpcoming{Days: OverviewDays, Episodes: []UpcomingEpisode{}},
		Commands: []CommandOut{}}
}

// overviewParts are the reads of get_overview after the system status, in
// the order of their errors.
var overviewParts = []string{"health", "queue", "upcoming", "wanted_missing", "wanted_cutoff", "commands"}

// clock is the current time; tests fix it.
func (r *reads) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r *reads) getOverview(ctx context.Context, req *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, OverviewOut, error) {
	granted, notGranted := r.apps.readableApps(req)
	out := OverviewOut{NotGranted: notGranted}
	if out.NotGranted == nil {
		out.NotGranted = []string{}
	}
	// One section per granted app, read side by side: an app that is down
	// costs its own timeout, not the other's answer.
	forEachLimit(len(granted), 0, func(i int) {
		switch granted[i] {
		case AppSonarr:
			out.Sonarr = r.sonarrOverview(ctx)
		case AppRadarr:
			out.Radarr = r.radarrOverview(ctx)
		case AppProwlarr:
			out.Prowlarr = r.pw.overview(ctx)
		case AppBazarr:
			out.Bazarr = r.bz.overview(ctx)
		case AppProfilarr:
			out.Profilarr = r.pf.overview(ctx)
		}
	})
	return nil, out, nil
}

// sonarrOverview is the Sonarr section of get_overview.
func (r *reads) sonarrOverview(ctx context.Context) *SonarrOverview {
	o := emptyOverview()
	out := &o
	info, ok := r.systemInfo(ctx, "get_overview")
	out.Status = info
	if !ok {
		return out
	}
	start := r.clock().UTC().Truncate(time.Minute)
	var (
		hs      []sonarr.Health
		page    sonarr.QueuePage
		cal     []sonarr.FullEpisode
		missing sonarr.WantedPage
		cutoff  sonarr.WantedPage
		cmds    []sonarr.Command
		errs    = make([]error, len(overviewParts))
	)
	forEachLimit(len(overviewParts), 0, func(i int) {
		switch i {
		case 0:
			hs, errs[i] = r.c.Health(ctx)
		case 1:
			page, errs[i] = r.c.Queue(ctx)
		case 2:
			cal, errs[i] = r.c.Calendar(ctx, ts(start), ts(start.AddDate(0, 0, OverviewDays)), false)
		case 3:
			missing, errs[i] = r.c.Wanted(ctx, false, 1, 1)
		case 4:
			cutoff, errs[i] = r.c.Wanted(ctx, true, 1, 1)
		default:
			cmds, errs[i] = r.c.Commands(ctx)
		}
	})
	out.Errors = r.partErrors("get_overview", overviewParts, errs)

	issues, counts := healthIssues(hs)
	out.Health = OverviewHealth{Counts: counts, Issues: issues[:min(len(issues), MaxOverviewItems)]}

	items := queueItems(page)
	out.Queue.Total = len(items)
	byStatus := map[string]int{}
	for _, it := range items {
		byStatus[it.Status]++
	}
	for _, st := range slices.Sorted(maps.Keys(byStatus)) {
		out.Queue.ByStatus = append(out.Queue.ByStatus, StatusCount{Status: st, Count: byStatus[st]})
	}
	groups, stuckTotal := stuckGroups(items)
	out.Queue.Stuck, out.Stuck.Total = stuckTotal, stuckTotal
	out.Stuck.Groups = groups[:min(len(groups), MaxOverviewGroups)]

	eps := calendarEpisodes(cal, false)
	out.Upcoming.Count = len(eps)
	for _, e := range eps[:min(len(eps), MaxOverviewItems)] {
		out.Upcoming.Episodes = append(out.Upcoming.Episodes, UpcomingEpisode{EpisodeID: e.EpisodeID, SeriesID: e.SeriesID,
			SeriesTitle: e.SeriesTitle, SeasonNumber: e.SeasonNumber, EpisodeNumber: e.EpisodeNumber, Title: e.Title,
			AirDateUTC: e.AirDateUTC, HasFile: e.HasFile})
	}

	out.Wanted = OverviewWanted{Missing: missing.TotalRecords, CutoffUnmet: cutoff.TotalRecords}
	active := activeCommands(cmds)
	out.Commands = active[:min(len(active), MaxOverviewItems)]
	return out
}
