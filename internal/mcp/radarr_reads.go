package mcp

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/corytron/arr-remote-mcp/internal/radarr"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The Radarr side of the shared read tools and get_overview (multi-app.md
// §5.1, §5.2, §7). Each handler is the twin of its Sonarr one in read.go,
// reads2.go and overview.go: the same limits, sanitising and error handling,
// with typed Radarr ids (movie_id) in the rows.

// ---- shaping ----

// radarrErr maps a Radarr client error to a tool error (see appErr).
func (r *reads) radarrErr(tool, what string, err error) error {
	return appErr(AppRadarr, r.log, tool, what, err)
}

// radarrPartErrors names the failed parts of a combined Radarr answer, in
// the order of parts.
func (r *reads) radarrPartErrors(tool string, parts []string, errs []error) []PartError {
	var out []PartError
	for i, err := range errs {
		if err == nil {
			continue
		}
		code := CodeInternal
		var te *toolError
		if errors.As(r.radarrErr(tool, "", err), &te) {
			code = te.Code
		}
		out = append(out, PartError{Part: parts[i], Code: code})
	}
	return out
}

func rQuality(q *radarr.QualityModel) string {
	if q == nil {
		return ""
	}
	n := Sanitize(q.Quality.Name)
	if q.Revision.Version > 1 {
		n += " v" + strconv.Itoa(q.Revision.Version)
	}
	return n
}

func rLanguages(ls []radarr.Language) []string {
	return names(ls, func(l radarr.Language) string { return l.Name })
}

func rFormats(cs []radarr.CustomFormat) []string {
	return names(cs, func(c radarr.CustomFormat) string { return c.Name })
}

func rMovieTitle(m *radarr.MovieRef) string {
	if m == nil {
		return ""
	}
	return Sanitize(m.Title)
}

// radarrStuck is the same rule as stuck(): Radarr will not import these by
// itself (research §7.1).
func radarrStuck(q radarr.QueueItem) bool {
	switch q.TrackedDownloadState {
	case "failedPending":
		return true
	case "importBlocked", "importPending":
		return q.TrackedDownloadStatus == "warning" || q.TrackedDownloadStatus == "error"
	}
	return false
}

// ---- get_health ----

// radarrProviderSources is the health-check source prefix of each provider
// kind.
var radarrProviderSources = map[string]string{
	radarr.DownloadClients: "DownloadClient",
	radarr.Indexers:        "Indexer",
	radarr.ImportLists:     "ImportList",
	radarr.Notifications:   "Notification",
}

var radarrProviderKinds = []string{radarr.DownloadClients, radarr.Indexers, radarr.ImportLists, radarr.Notifications}

// radarrHealthIssues keeps the checks that are not "ok", error first.
func radarrHealthIssues(hs []radarr.Health) ([]HealthIssue, HealthCounts) {
	conv := make([]sonarr.Health, len(hs))
	for i, h := range hs {
		conv[i] = sonarr.Health{Source: h.Source, Type: h.Type, Message: h.Message, WikiURL: h.WikiURL}
	}
	return healthIssues(conv)
}

// importListEnabled is a Radarr import list's "enabled" flag: it adds
// movies by itself only when the list is on and automatic add is on.
func importListEnabled(p radarr.Provider) *bool {
	switch {
	case p.EnableAuto == nil:
		return p.Enabled
	case p.Enabled != nil && !*p.Enabled:
		return p.Enabled
	}
	return p.EnableAuto
}

func (r *reads) radarrHealth(ctx context.Context, _ *sdk.CallToolRequest, _ AppIn) (*sdk.CallToolResult, HealthOut, error) {
	out := emptyHealth()
	info, ok := appInfo(ctx, r.rc.Client, r.log, "get_health")
	out.App, out.Radarr = AppRadarr, &info
	if !ok {
		return nil, out, nil
	}
	var (
		hs    []radarr.Health
		provs [4][]radarr.Provider
		rfs   []radarr.RootFolder
		ds    []radarr.DiskSpace
		errs  = make([]error, len(healthParts))
	)
	forEachLimit(len(healthParts), 0, func(i int) {
		switch i {
		case 0:
			hs, errs[i] = r.rc.Health(ctx)
		case 5:
			rfs, errs[i] = r.rc.RootFolders(ctx)
		case 6:
			ds, errs[i] = r.rc.DiskSpace(ctx)
		default:
			provs[i-1], errs[i] = r.rc.Providers(ctx, radarrProviderKinds[i-1])
		}
	})
	out.Errors = r.radarrPartErrors("get_health", healthParts, errs)
	out.Issues, out.Counts = radarrHealthIssues(hs)
	for k, kind := range radarrProviderKinds {
		list := []ProviderOut{}
		for _, p := range provs[k] {
			po := ProviderOut{ID: p.ID, Name: Sanitize(p.Name), Implementation: Sanitize(p.Implementation), Protocol: Sanitize(p.Protocol), Issues: []string{}}
			switch kind {
			case radarr.Indexers:
				po.RSS, po.AutomaticSearch, po.InteractiveSearch = p.EnableRss, p.EnableAutomaticSearch, p.EnableInteractiveSearch
			case radarr.ImportLists:
				po.Enabled = importListEnabled(p)
			case radarr.DownloadClients:
				po.Enabled = p.Enable
			}
			for _, h := range out.Issues {
				if po.Name != "" && strings.HasPrefix(h.Source, radarrProviderSources[kind]) && strings.Contains(h.Message, po.Name) {
					po.Issues = append(po.Issues, h.Message)
				}
			}
			list = append(list, po)
		}
		switch kind {
		case radarr.DownloadClients:
			out.DownloadClients = list
		case radarr.Indexers:
			out.Indexers = list
		case radarr.ImportLists:
			out.ImportLists = list
		default:
			out.Notifications = list
		}
	}
	for _, f := range rfs {
		out.RootFolders = append(out.RootFolders, RootFolderOut{Path: Sanitize(f.Path), Accessible: f.Accessible, FreeBytes: f.FreeSpace,
			TotalBytes: f.TotalSpace, UnmappedFolderCount: len(f.UnmappedFolders)})
	}
	for _, d := range ds {
		do := DiskOut{Path: Sanitize(d.Path), Label: Sanitize(d.Label), FreeBytes: d.FreeSpace, TotalBytes: d.TotalSpace}
		if d.TotalSpace > 0 {
			do.UsedPercent = round1(float64(d.TotalSpace-d.FreeSpace) / float64(d.TotalSpace) * 100)
		}
		out.Disks = append(out.Disks, do)
	}
	return nil, out, nil
}

// ---- get_quality_profiles ----

func rItemName(it radarr.ProfileItem) string {
	if it.Quality != nil {
		return Sanitize(it.Quality.Name)
	}
	return Sanitize(it.Name)
}

func (r *reads) radarrQualityProfiles(ctx context.Context, _ *sdk.CallToolRequest, _ AppIn) (*sdk.CallToolResult, ProfilesOut, error) {
	ps, err := r.rc.QualityProfiles(ctx)
	if err != nil {
		return nil, ProfilesOut{}, r.radarrErr("get_quality_profiles", "", err)
	}
	ds, err := r.rc.QualityDefinitions(ctx)
	if err != nil {
		return nil, ProfilesOut{}, r.radarrErr("get_quality_profiles", "", err)
	}
	out := ProfilesOut{App: AppRadarr, Profiles: []ProfileOut{}, Definitions: []DefinitionOut{}}
	for _, p := range ps {
		minUp := p.MinUpgradeFormatScore
		po := ProfileOut{ID: p.ID, Name: Sanitize(p.Name), UpgradeAllowed: p.UpgradeAllowed, AllowedQualities: []string{},
			MinFormatScore: p.MinFormatScore, CutoffFormatScore: p.CutoffFormatScore, MinUpgradeFormatScore: &minUp}
		if p.Language != nil {
			po.Language = Sanitize(p.Language.Name)
		}
		for _, it := range p.Items {
			name := rItemName(it)
			if it.ID == p.Cutoff || (it.Quality != nil && it.Quality.ID == p.Cutoff) {
				po.Cutoff = name
			}
			if !it.Allowed {
				continue
			}
			if len(it.Items) > 0 {
				name = Sanitize(it.Name) + ": " + strings.Join(names(it.Items, rItemName), ", ")
			}
			po.AllowedQualities = append(po.AllowedQualities, name)
		}
		out.Profiles = append(out.Profiles, po)
	}
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].Weight < ds[j].Weight })
	for _, d := range ds {
		out.Definitions = append(out.Definitions, DefinitionOut{Quality: Sanitize(d.Quality.Name), Title: Sanitize(d.Title),
			Source: Sanitize(d.Quality.Source), Resolution: d.Quality.Resolution, MinSize: d.MinSize, MaxSize: d.MaxSize, PreferredSize: d.PreferredSize})
	}
	return nil, out, nil
}

// ---- list_queue and list_stuck_imports ----

// radarrQueueItems shapes the queue: Radarr has one record per movie, so
// there is no merging; newest first, as the client asks.
func radarrQueueItems(page radarr.QueuePage) []QueueOut {
	out := make([]QueueOut, 0, len(page.Records))
	for _, q := range page.Records {
		o := QueueOut{DownloadID: Sanitize(q.DownloadID), Title: Sanitize(q.Title), Status: Sanitize(q.Status), State: Sanitize(q.TrackedDownloadState),
			TrackedStatus: Sanitize(q.TrackedDownloadStatus), Stuck: radarrStuck(q), Messages: []string{}, Quality: rQuality(q.Quality),
			Languages: rLanguages(q.Languages), SizeBytes: int64(q.Size), LeftBytes: int64(q.Sizeleft), ETA: sonarrTime(q.EstimatedCompletionTime),
			DownloadClient: Sanitize(q.DownloadClient), Indexer: Sanitize(q.Indexer), Protocol: Sanitize(q.Protocol),
			OutputPath: Sanitize(q.OutputPath), Error: RedactURLs(Sanitize(q.ErrorMessage))}
		if q.MovieID != nil && *q.MovieID > 0 {
			o.MovieID = *q.MovieID
		}
		if q.Movie != nil {
			o.MovieTitle, o.Year = Sanitize(q.Movie.Title), q.Movie.Year
		}
		for _, m := range q.StatusMessages {
			for _, line := range m.Messages {
				if o.reason == "" {
					o.reason = RedactURLs(Sanitize(line))
				}
				if t := Sanitize(m.Title); t != "" && t != o.Title {
					o.Messages = append(o.Messages, RedactURLs(Sanitize(t+": "+line)))
				} else {
					o.Messages = append(o.Messages, RedactURLs(Sanitize(line)))
				}
			}
		}
		if o.TrackedStatus == "ok" {
			o.TrackedStatus = ""
		}
		if o.LeftBytes <= 0 {
			o.LeftBytes, o.ETA = 0, ""
		}
		out = append(out, o)
	}
	return out
}

func (r *reads) radarrAllQueue(ctx context.Context, tool string) ([]QueueOut, error) {
	page, err := r.rc.Queue(ctx)
	if err != nil {
		return nil, r.radarrErr(tool, "", err)
	}
	return radarrQueueItems(page), nil
}

func (r *reads) radarrQueue(ctx context.Context, _ *sdk.CallToolRequest, in QueueIn) (*sdk.CallToolResult, QueueListOut, error) {
	all, err := r.radarrAllQueue(ctx, "list_queue")
	if err != nil {
		return nil, QueueListOut{}, err
	}
	out := QueueListOut{App: AppRadarr, Total: len(all), Items: []QueueOut{}}
	for _, q := range all {
		if in.StuckOnly && !q.Stuck {
			continue
		}
		if len(out.Items) == MaxQueueItems {
			break
		}
		out.Items = append(out.Items, q)
	}
	out.Count = len(out.Items)
	return nil, out, nil
}

// radarrStuckGroups groups the stuck items by movie and reason, as
// stuckGroups does by series and reason. A download Radarr cannot match to
// a movie has movie id 0 and joins the others like it.
func radarrStuckGroups(items []QueueOut) (groups []StuckGroup, total int) {
	type key struct {
		movie  int
		reason string
	}
	at := map[key]int{}
	groups = []StuckGroup{}
	for _, it := range items {
		if !it.Stuck {
			continue
		}
		total++
		reason := it.reason
		if reason == "" {
			reason = it.State
		}
		k := key{it.MovieID, reason}
		i, ok := at[k]
		if !ok {
			i = len(groups)
			at[k] = i
			groups = append(groups, StuckGroup{MovieID: it.MovieID, MovieTitle: it.MovieTitle, Reason: reason,
				DownloadIDs: []string{}, ExampleTitle: it.Title})
		}
		g := &groups[i]
		g.Count++
		if it.DownloadID != "" {
			if len(g.DownloadIDs) < MaxGroupDownloadIDs {
				g.DownloadIDs = append(g.DownloadIDs, it.DownloadID)
			} else {
				g.Truncated = true
			}
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.MovieTitle != b.MovieTitle {
			return a.MovieTitle < b.MovieTitle
		}
		if a.Reason != b.Reason {
			return a.Reason < b.Reason
		}
		return a.MovieID < b.MovieID
	})
	return groups, total
}

func (r *reads) radarrStuckImports(ctx context.Context, _ *sdk.CallToolRequest, in StuckIn) (*sdk.CallToolResult, StuckOut, error) {
	all, err := r.radarrAllQueue(ctx, "list_stuck_imports")
	if err != nil {
		return nil, StuckOut{}, err
	}
	out := StuckOut{App: AppRadarr}
	out.Groups, out.Total = radarrStuckGroups(all)
	out.Count = len(out.Groups)
	if in.Detail {
		out.Items = []QueueOut{}
		for _, q := range all {
			if q.Stuck && len(out.Items) < MaxQueueItems {
				out.Items = append(out.Items, q)
			}
		}
	}
	return nil, out, nil
}

// ---- get_import_candidates ----

func radarrCandidate(c radarr.ImportCandidate) CandidateOut {
	o := CandidateOut{Path: Sanitize(c.Path), RelativePath: Sanitize(c.RelativePath), SizeBytes: c.Size, Quality: rQuality(c.Quality),
		Languages: rLanguages(c.Languages), ReleaseGroup: Sanitize(c.ReleaseGroup), CustomFormatScore: c.CustomFormatScore, Rejections: []RejectionOut{}}
	if c.Movie != nil && c.Movie.ID > 0 {
		o.MovieID, o.MovieTitle, o.Year = c.Movie.ID, Sanitize(c.Movie.Title), c.Movie.Year
	}
	permanent := false
	for _, rj := range c.Rejections {
		t := strings.ToLower(rj.Type)
		permanent = permanent || t != "temporary"
		o.Rejections = append(o.Rejections, RejectionOut{Reason: Sanitize(rj.Reason), Type: Sanitize(t)})
	}
	o.Importable = !permanent && o.MovieID > 0
	return o
}

// radarrReadCandidates is one download's or folder's files.
func (r *reads) radarrReadCandidates(ctx context.Context, downloadID, folder string) ([]CandidateOut, error) {
	cs, err := r.rc.ImportCandidates(ctx, downloadID, folder)
	if err != nil {
		what := "download " + Sanitize(downloadID)
		if folder != "" {
			what = "folder " + Sanitize(folder)
		}
		return nil, r.radarrErr("get_import_candidates", what, err)
	}
	files := []CandidateOut{}
	for _, c := range cs {
		files = append(files, radarrCandidate(c))
	}
	return files, nil
}

func (r *reads) radarrImportCandidates(ctx context.Context, _ *sdk.CallToolRequest, in CandidatesIn) (*sdk.CallToolResult, CandidatesOut, error) {
	in.DownloadID, in.Folder = strings.TrimSpace(in.DownloadID), strings.TrimSpace(in.Folder)
	if err := checkDownloadID(in.DownloadID); err != nil {
		return nil, CandidatesOut{}, err
	}
	given := 0
	for _, set := range []bool{in.DownloadID != "", in.Folder != "", in.DownloadIDs != nil} {
		if set {
			given++
		}
	}
	if given != 1 {
		return nil, CandidatesOut{}, &toolError{CodeInvalidInput, "Give exactly one of download_id, folder or download_ids."}
	}
	if in.DownloadIDs != nil {
		return r.radarrBatchCandidates(ctx, in.DownloadIDs)
	}
	if in.Folder != "" && !strings.HasPrefix(in.Folder, "/") && !isWindowsPath(in.Folder) {
		return nil, CandidatesOut{}, &toolError{CodeInvalidInput, "folder must be an absolute path as Radarr sees it."}
	}
	files, err := r.radarrReadCandidates(ctx, in.DownloadID, in.Folder)
	if err != nil {
		return nil, CandidatesOut{}, err
	}
	return nil, CandidatesOut{App: AppRadarr, DownloadID: Sanitize(in.DownloadID), Folder: Sanitize(in.Folder), Files: &files, Count: len(files)}, nil
}

// radarrBatchCandidates reads several downloads, FanOutLimit at a time, as
// batchCandidates does.
func (r *reads) radarrBatchCandidates(ctx context.Context, ids []string) (*sdk.CallToolResult, CandidatesOut, error) {
	ids, err := checkDownloadIDs(ids, "download_ids")
	if err != nil {
		return nil, CandidatesOut{}, err
	}
	downloads := make([]DownloadCandidates, len(ids))
	forEachLimit(len(ids), FanOutLimit, func(i int) {
		d := DownloadCandidates{DownloadID: Sanitize(ids[i])}
		files, err := r.radarrReadCandidates(ctx, ids[i], "")
		if err != nil {
			var te *toolError
			if !errors.As(err, &te) {
				te = &toolError{CodeInternal, "Internal error."}
			}
			d.Error = &CandidateError{Code: te.Code, Message: te.Message}
		} else {
			n := len(files)
			d.Count, d.Files = &n, &files
		}
		downloads[i] = d
	})
	same := true
	for _, d := range downloads {
		if d.Error == nil || d.Error.Code != downloads[0].Error.Code {
			same = false
			break
		}
	}
	if same {
		return nil, CandidatesOut{}, &toolError{downloads[0].Error.Code, downloads[0].Error.Message}
	}
	return nil, CandidatesOut{App: AppRadarr, Count: len(downloads), Downloads: downloads}, nil
}

// ---- get_command ----

func radarrCommandOut(c radarr.Command) CommandOut {
	name := c.Name
	if name == "" {
		name = c.CommandName
	}
	return CommandOut{CommandID: c.ID, Name: Sanitize(name), Status: Sanitize(c.Status), Result: Sanitize(c.Result),
		Queued: sonarrTime(c.Queued), Started: sonarrTime(c.Started), Ended: sonarrTime(c.Ended),
		DurationSeconds: durationSeconds(c.Duration), Message: Sanitize(c.Message)}
}

func radarrActiveCommands(cs []radarr.Command) []CommandOut {
	out := []CommandOut{}
	for _, c := range cs {
		if c.Status == "queued" || c.Status == "started" {
			out = append(out, radarrCommandOut(c))
		}
	}
	return out
}

func (r *reads) radarrCommand(ctx context.Context, _ *sdk.CallToolRequest, in CommandIn) (*sdk.CallToolResult, CommandsOut, error) {
	out := CommandsOut{App: AppRadarr, Commands: []CommandOut{}}
	if in.CommandID < 0 {
		return nil, out, &toolError{CodeInvalidInput, "command_id must be a positive command id."}
	}
	if in.CommandID > 0 {
		c, err := r.rc.CommandByID(ctx, in.CommandID)
		if err != nil {
			return nil, CommandsOut{}, r.radarrErr("get_command", "command "+strconv.Itoa(in.CommandID), err)
		}
		out.Commands = append(out.Commands, radarrCommandOut(c))
	} else {
		cs, err := r.rc.Commands(ctx)
		if err != nil {
			return nil, CommandsOut{}, r.radarrErr("get_command", "", err)
		}
		out.Commands = radarrActiveCommands(cs)
	}
	out.Count = len(out.Commands)
	return nil, out, nil
}

// ---- get_calendar ----

// calendarWindow reads and checks the window of get_calendar, as Sonarr's
// handler does.
func (r *reads) calendarWindow(in CalendarIn) (start, end time.Time, err error) {
	bad := func(msg string) error { return &toolError{CodeInvalidInput, msg} }
	now := r.clock().UTC()
	start = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if in.Start != "" {
		if start, err = parseWhen(in.Start, false); err != nil {
			return start, end, bad("start must be an RFC 3339 time or a date like 2026-12-14.")
		}
	}
	end = start.AddDate(0, 0, 7)
	if in.End != "" {
		if end, err = parseWhen(in.End, true); err != nil {
			return start, end, bad("end must be an RFC 3339 time or a date like 2026-12-20.")
		}
	}
	if !end.After(start) {
		return start, end, bad("end must be after start.")
	}
	if end.Sub(start) > MaxCalendarDays*24*time.Hour {
		return start, end, bad("The window is at most " + strconv.Itoa(MaxCalendarDays) + " days.")
	}
	return start, end, nil
}

// calendarMovies is one row per movie and release date that falls in
// [start, end), soonest first. Unmonitored movies only when asked for.
func calendarMovies(ms []radarr.MovieSummary, start, end time.Time, includeUnmonitored bool) []CalendarMovie {
	out := []CalendarMovie{}
	for _, m := range ms {
		if !m.Monitored && !includeUnmonitored {
			continue
		}
		for _, d := range []struct{ kind, at string }{{"cinema", m.InCinemas}, {"digital", m.DigitalRelease}, {"physical", m.PhysicalRelease}} {
			t, err := time.Parse(time.RFC3339Nano, d.at)
			if err != nil || t.Before(start) || !t.Before(end) {
				continue
			}
			out = append(out, CalendarMovie{MovieID: m.ID, Title: Sanitize(m.Title), Year: m.Year, Date: sonarrTime(d.at), DateKind: d.kind,
				Monitored: m.Monitored, HasFile: m.HasFile, Status: Sanitize(m.Status), MinimumAvailability: Sanitize(m.MinimumAvailability),
				IsAvailable: m.IsAvailable})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return a.MovieID < b.MovieID
	})
	return out
}

func (r *reads) radarrCalendar(ctx context.Context, _ *sdk.CallToolRequest, in CalendarIn) (*sdk.CallToolResult, CalendarOut, error) {
	start, end, err := r.calendarWindow(in)
	if err != nil {
		return nil, CalendarOut{}, err
	}
	ms, err := r.rc.Calendar(ctx, ts(start), ts(end), in.IncludeUnmonitored)
	if err != nil {
		return nil, CalendarOut{}, r.radarrErr("get_calendar", "", err)
	}
	out := CalendarOut{App: AppRadarr, Start: ts(start), End: ts(end), Movies: calendarMovies(ms, start, end, in.IncludeUnmonitored)}
	if len(out.Movies) > MaxCalendarEpisodes {
		out.Movies, out.Truncated = out.Movies[:MaxCalendarEpisodes], true
	}
	out.Count = len(out.Movies)
	return nil, out, nil
}

// ---- list_wanted ----

func (r *reads) radarrWanted(ctx context.Context, _ *sdk.CallToolRequest, in WantedIn) (*sdk.CallToolResult, WantedOut, error) {
	if in.Kind != "missing" && in.Kind != "cutoff_unmet" {
		return nil, WantedOut{}, &toolError{CodeInvalidInput, "kind must be missing or cutoff_unmet."}
	}
	page, limit, err := pageArgs(in.Page, in.Limit)
	if err != nil {
		return nil, WantedOut{}, err
	}
	w, err := r.rc.Wanted(ctx, in.Kind == "cutoff_unmet", page, limit, "", "")
	if err != nil {
		return nil, WantedOut{}, r.radarrErr("list_wanted", "", err)
	}
	out := WantedOut{App: AppRadarr, Kind: in.Kind, Total: w.TotalRecords, Page: page, Movies: []WantedMovie{}}
	for _, m := range w.Records {
		if len(out.Movies) == limit {
			break
		}
		wm := WantedMovie{MovieID: m.ID, Title: Sanitize(m.Title), Year: m.Year, Status: Sanitize(m.Status),
			MinimumAvailability: Sanitize(m.MinimumAvailability), IsAvailable: m.IsAvailable, InCinemas: sonarrTime(m.InCinemas),
			DigitalRelease: sonarrTime(m.DigitalRelease), PhysicalRelease: sonarrTime(m.PhysicalRelease)}
		if in.Kind == "cutoff_unmet" && m.File != nil {
			wm.Quality = rQuality(m.File.Quality)
		}
		out.Movies = append(out.Movies, wm)
	}
	out.Count = len(out.Movies)
	return nil, out, nil
}

// ---- get_history ----

// radarrHistoryTypes maps our event names to Radarr's: imported covers an
// import from a download and one from the movie folder.
var radarrHistoryTypes = map[string][]string{"grabbed": {"grabbed"}, "imported": {"downloadFolderImported", "movieFolderImported"},
	"failed": {"downloadFailed"}, "file_deleted": {"movieFileDeleted"}, "file_renamed": {"movieFileRenamed"}, "ignored": {"downloadIgnored"}}

func radarrEventName(radarrType string) string {
	for k, v := range radarrHistoryTypes {
		if slices.Contains(v, radarrType) {
			return k
		}
	}
	return Sanitize(radarrType)
}

// radarrHistoryDetails reads the allowlisted data of a history record and
// nothing else (D17).
func radarrHistoryDetails(eventType string, d radarr.HistoryData) HistoryDetails {
	out := HistoryDetails{Indexer: Sanitize(d.Indexer), ReleaseGroup: Sanitize(d.ReleaseGroup), Protocol: protocolName(d.Protocol),
		DownloadClient: Sanitize(d.DownloadClientName)}
	if out.DownloadClient == "" {
		out.DownloadClient = Sanitize(d.DownloadClient)
	}
	if n, err := strconv.ParseInt(d.Size, 10, 64); err == nil {
		out.SizeBytes = &n
	}
	if n, err := strconv.Atoi(d.CustomFormatScore); err == nil {
		out.CustomFormatScore = &n
	}
	switch eventType {
	case "downloadFailed":
		out.Message = RedactURLs(Sanitize(d.Message))
	case "movieFileDeleted":
		out.Reason = RedactURLs(Sanitize(d.Reason))
	case "downloadFolderImported", "movieFolderImported":
		out.ImportedPath = Sanitize(d.ImportedPath)
	}
	return out
}

func radarrHistoryEvent(x radarr.HistoryRecord) HistoryEvent {
	ev := HistoryEvent{HistoryID: x.ID, EventType: radarrEventName(x.EventType), Date: sonarrTime(x.Date), MovieID: x.MovieID,
		MovieTitle: rMovieTitle(x.Movie), SourceTitle: Sanitize(x.SourceTitle), Quality: rQuality(x.Quality), Languages: rLanguages(x.Languages),
		DownloadID: Sanitize(x.DownloadID), Details: radarrHistoryDetails(x.EventType, x.Data)}
	if ev.MovieID == 0 && x.Movie != nil {
		ev.MovieID = x.Movie.ID
	}
	return ev
}

// checkMovieFilter turns an empty page for a movie filter into not_found
// when the movie does not exist: Radarr answers an unknown id with an empty
// page. It reads the one movie, never the library.
func (r *reads) checkMovieFilter(ctx context.Context, tool string, movieID, total int) error {
	if movieID <= 0 || total > 0 {
		return nil
	}
	if _, err := r.rc.MovieByID(ctx, movieID); err != nil {
		if radarr.KindOf(err) == radarr.KindNotFound {
			return &toolError{CodeNotFound, "No movie has movie_id " + strconv.Itoa(movieID) + "."}
		}
		return r.radarrErr(tool, "", err)
	}
	return nil
}

func (r *reads) radarrHistory(ctx context.Context, _ *sdk.CallToolRequest, in HistoryIn) (*sdk.CallToolResult, HistoryOut, error) {
	bad := func(msg string) error { return &toolError{CodeInvalidInput, msg} }
	for _, c := range []struct {
		given bool
		field string
	}{{in.SeriesID != 0, "series_id"}, {in.EpisodeID != 0, "episode_id"}} {
		if err := wrongAppID(AppRadarr, c.given, c.field); err != nil {
			return nil, HistoryOut{}, err
		}
	}
	if in.MovieID < 0 {
		return nil, HistoryOut{}, bad("movie_id must be a positive movie id from list_movies.")
	}
	in.DownloadID = strings.TrimSpace(in.DownloadID)
	if in.MovieID > 0 && in.DownloadID != "" {
		return nil, HistoryOut{}, bad("Give at most one of movie_id and download_id.")
	}
	if err := checkDownloadID(in.DownloadID); err != nil {
		return nil, HistoryOut{}, err
	}
	q := radarr.HistoryQuery{MovieID: in.MovieID, DownloadID: in.DownloadID}
	if in.EventType != "" {
		st, ok := radarrHistoryTypes[in.EventType]
		if !ok {
			return nil, HistoryOut{}, bad("event_type must be grabbed, imported, failed, file_deleted, file_renamed or ignored.")
		}
		q.EventTypes = st
	}
	_, limit, err := pageArgs(0, in.Limit)
	if err != nil {
		return nil, HistoryOut{}, err
	}
	q.Size = limit
	h, err := r.rc.History(ctx, q)
	if err != nil {
		return nil, HistoryOut{}, r.radarrErr("get_history", "", err)
	}
	if err := r.checkMovieFilter(ctx, "get_history", in.MovieID, h.TotalRecords); err != nil {
		return nil, HistoryOut{}, err
	}
	out := HistoryOut{App: AppRadarr, Total: h.TotalRecords, Events: []HistoryEvent{}}
	for _, x := range h.Records {
		if len(out.Events) == limit {
			break
		}
		out.Events = append(out.Events, radarrHistoryEvent(x))
	}
	out.Count = len(out.Events)
	return nil, out, nil
}

// ---- list_blocklist ----

func radarrBlocklistItem(x radarr.BlocklistRecord) BlocklistItem {
	it := BlocklistItem{BlocklistID: x.ID, MovieID: x.MovieID, MovieTitle: rMovieTitle(x.Movie), SourceTitle: Sanitize(x.SourceTitle),
		Quality: rQuality(x.Quality), Languages: rLanguages(x.Languages), Date: sonarrTime(x.Date), Protocol: protocolName(x.Protocol),
		Indexer: Sanitize(x.Indexer), Message: RedactURLs(Sanitize(x.Message))}
	if it.MovieID == 0 && x.Movie != nil {
		it.MovieID = x.Movie.ID
	}
	return it
}

func (r *reads) radarrBlocklist(ctx context.Context, _ *sdk.CallToolRequest, in BlocklistIn) (*sdk.CallToolResult, BlocklistOut, error) {
	if err := wrongAppID(AppRadarr, in.SeriesID != 0, "series_id"); err != nil {
		return nil, BlocklistOut{}, err
	}
	if in.MovieID < 0 {
		return nil, BlocklistOut{}, &toolError{CodeInvalidInput, "movie_id must be a positive movie id from list_movies."}
	}
	page, limit, err := pageArgs(in.Page, in.Limit)
	if err != nil {
		return nil, BlocklistOut{}, err
	}
	b, err := r.rc.Blocklist(ctx, in.MovieID, page, limit)
	if err != nil {
		return nil, BlocklistOut{}, r.radarrErr("list_blocklist", "", err)
	}
	if err := r.checkMovieFilter(ctx, "list_blocklist", in.MovieID, b.TotalRecords); err != nil {
		return nil, BlocklistOut{}, err
	}
	out := BlocklistOut{App: AppRadarr, Total: b.TotalRecords, Page: page, Items: []BlocklistItem{}}
	for _, x := range b.Records {
		if len(out.Items) == limit {
			break
		}
		out.Items = append(out.Items, radarrBlocklistItem(x))
	}
	out.Count = len(out.Items)
	return nil, out, nil
}

// ---- parse_release ----

func (r *reads) radarrParse(ctx context.Context, _ *sdk.CallToolRequest, in ParseIn) (*sdk.CallToolResult, ParseOut, error) {
	title := strings.TrimSpace(in.Title)
	if n := utf8.RuneCountInString(title); n < 1 || n > MaxParseTitle {
		return nil, ParseOut{}, &toolError{CodeInvalidInput, "title must be 1 to " + strconv.Itoa(MaxParseTitle) + " characters."}
	}
	p, err := r.rc.Parse(ctx, title)
	if err != nil {
		return nil, ParseOut{}, r.radarrErr("parse_release", "", err)
	}
	out := ParseOut{App: AppRadarr, Title: Sanitize(title), Languages: rLanguages(p.Languages), CustomFormats: rFormats(p.CustomFormats),
		CustomFormatScore: p.CustomFormatScore}
	if p.Movie != nil && p.Movie.ID > 0 {
		out.MovieID, out.MovieTitle, out.Year = p.Movie.ID, Sanitize(p.Movie.Title), p.Movie.Year
	}
	if i := p.ParsedMovieInfo; i != nil && len(i.MovieTitles) > 0 {
		out.Parsed = true
		if i.Year > 0 {
			out.Year = i.Year
		}
		out.Edition, out.Quality, out.ReleaseGroup = Sanitize(i.Edition), rQuality(i.Quality), Sanitize(i.ReleaseGroup)
		if len(out.Languages) == 0 {
			out.Languages = rLanguages(i.Languages)
		}
	} else {
		// Radarr answers an unreadable name with no movie title and
		// "Unknown" quality and language: report that as nothing parsed.
		out.Languages = []string{}
	}
	return nil, out, nil
}

// ---- get_overview ----

// RadarrUpcoming is the upcoming part of the Radarr overview.
type RadarrUpcoming struct {
	Days   int             `json:"days"`
	Count  int             `json:"count" jsonschema:"all monitored release dates in the window"`
	Movies []CalendarMovie `json:"movies" jsonschema:"the first 10, soonest first"`
}

// RadarrOverview is the Radarr section of get_overview.
type RadarrOverview struct {
	Status   AppInfo        `json:"status"`
	Health   OverviewHealth `json:"health"`
	Queue    OverviewQueue  `json:"queue"`
	Stuck    OverviewStuck  `json:"stuck"`
	Upcoming RadarrUpcoming `json:"upcoming"`
	Wanted   OverviewWanted `json:"wanted"`
	Commands []CommandOut   `json:"commands" jsonschema:"queued and started, at most 10"`
	Errors   []PartError    `json:"errors,omitempty" jsonschema:"parts that could not be read, left empty above"`
}

func emptyRadarrOverview() RadarrOverview {
	return RadarrOverview{Health: OverviewHealth{Issues: []HealthIssue{}}, Queue: OverviewQueue{ByStatus: []StatusCount{}},
		Stuck: OverviewStuck{Groups: []StuckGroup{}}, Upcoming: RadarrUpcoming{Days: OverviewDays, Movies: []CalendarMovie{}},
		Commands: []CommandOut{}}
}

// radarrOverviewParts are the reads of the Radarr overview after the system
// status, in the order of their errors. The wanted counts are one part: two
// one-record reads of the totals.
var radarrOverviewParts = []string{"health", "queue", "upcoming", "wanted", "commands"}

// radarrOverview is the Radarr section of get_overview. It never reads the
// movie list or the collections.
func (r *reads) radarrOverview(ctx context.Context) *RadarrOverview {
	o := emptyRadarrOverview()
	out := &o
	info, ok := appInfo(ctx, r.rc.Client, r.log, "get_overview")
	out.Status = info
	if !ok {
		return out
	}
	start := r.clock().UTC().Truncate(time.Minute)
	end := start.AddDate(0, 0, OverviewDays)
	var (
		hs              []radarr.Health
		page            radarr.QueuePage
		cal             []radarr.MovieSummary
		missing, cutoff int
		cmds            []radarr.Command
		errs            = make([]error, len(radarrOverviewParts))
	)
	forEachLimit(len(radarrOverviewParts), 0, func(i int) {
		switch i {
		case 0:
			hs, errs[i] = r.rc.Health(ctx)
		case 1:
			page, errs[i] = r.rc.Queue(ctx)
		case 2:
			cal, errs[i] = r.rc.Calendar(ctx, ts(start), ts(end), false)
		case 3:
			missing, cutoff, errs[i] = r.rc.WantedTotals(ctx)
		default:
			cmds, errs[i] = r.rc.Commands(ctx)
		}
	})
	out.Errors = r.radarrPartErrors("get_overview", radarrOverviewParts, errs)

	issues, counts := radarrHealthIssues(hs)
	out.Health = OverviewHealth{Counts: counts, Issues: issues[:min(len(issues), MaxOverviewItems)]}

	items := radarrQueueItems(page)
	out.Queue.Total = len(items)
	byStatus := map[string]int{}
	for _, it := range items {
		byStatus[it.Status]++
	}
	for _, st := range slices.Sorted(maps.Keys(byStatus)) {
		out.Queue.ByStatus = append(out.Queue.ByStatus, StatusCount{Status: st, Count: byStatus[st]})
	}
	groups, stuckTotal := radarrStuckGroups(items)
	out.Queue.Stuck, out.Stuck.Total = stuckTotal, stuckTotal
	out.Stuck.Groups = groups[:min(len(groups), MaxOverviewGroups)]

	rows := calendarMovies(cal, start, end, false)
	out.Upcoming.Count = len(rows)
	out.Upcoming.Movies = rows[:min(len(rows), MaxOverviewItems)]

	out.Wanted = OverviewWanted{Missing: missing, CutoffUnmet: cutoff}
	active := radarrActiveCommands(cmds)
	out.Commands = active[:min(len(active), MaxOverviewItems)]
	return out
}
