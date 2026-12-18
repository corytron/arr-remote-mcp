package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Release 2 writes: set_monitored and rename_files (design §5.3, D16, D18).

// Error codes of set_monitored and rename_files (design §5.4).
const (
	CodeUnknownSeason    = "unknown_season"
	CodeNothingToChange  = "nothing_to_change"
	CodeNothingToRename  = "nothing_to_rename"
	CodePreviewChanged   = "preview_changed"
	maxMonitorSeasons    = 100
	maxMonitorEpisodes   = 500
	maxRenamePreviewRows = 500
)

func monitoredWord(m bool) string {
	if m {
		return "monitored"
	}
	return "unmonitored"
}

func unknownSeries(id int) error {
	return &toolError{CodeUnknownSeries, "No series has series_id " + strconv.Itoa(id) + "."}
}

// ---- set_monitored ----

// SetMonitoredIn is the set_monitored input.
type SetMonitoredIn struct {
	AppArg
	SeriesID        int    `json:"series_id,omitempty" jsonschema:"the series id from list_series"`
	MovieID         int    `json:"movie_id,omitempty" jsonschema:"Radarr: the movie id from list_movies"`
	CollectionID    int    `json:"collection_id,omitempty" jsonschema:"Radarr: a collection id from list_collections, instead of movie_id"`
	Monitored       bool   `json:"monitored" jsonschema:"true to monitor the target, false to stop monitoring it"`
	SeasonNumbers   []int  `json:"season_numbers,omitempty" jsonschema:"these seasons (1 to 100 numbers; 0 is specials) instead of the whole series"`
	EpisodeIDs      []int  `json:"episode_ids,omitempty" jsonschema:"these episodes (1 to 500 ids from get_episodes) instead of the whole series"`
	MonitorNewItems string `json:"monitor_new_items,omitempty" jsonschema:"all or none: whether seasons added later are monitored; series target only"`
	Confirm         bool   `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// SetMonitoredOut is the set_monitored output.
type SetMonitoredOut struct {
	AppOut
	Confirmed  bool     `json:"confirmed"`
	SeriesID   int      `json:"series_id,omitzero"`
	Title      string   `json:"title" jsonschema:"untrusted text"`
	Target     string   `json:"target" jsonschema:"series, seasons or episodes"`
	Changes    []string `json:"changes" jsonschema:"only what differs, e.g. \"season 2: unmonitored → monitored\" or \"S02E04 Title: monitored → unmonitored\" (the title is untrusted text). After a confirm: the changes as Sonarr now stores them"`
	NotApplied []string `json:"not_applied" jsonschema:"after a confirm: planned changes that Sonarr does not show as stored; empty when all applied"`
	// Radarr's fields: a movie, or a collection.
	MovieID         int            `json:"movie_id,omitempty" jsonschema:"Radarr: the movie"`
	MovieTitle      string         `json:"movie_title,omitempty" jsonschema:"Radarr: untrusted text"`
	Year            int            `json:"year,omitempty" jsonschema:"Radarr: the movie's year"`
	CollectionID    int            `json:"collection_id,omitempty" jsonschema:"Radarr: the collection"`
	CollectionTitle string         `json:"collection_title,omitempty" jsonschema:"Radarr: untrusted text"`
	MovieCount      int            `json:"movie_count,omitempty" jsonschema:"Radarr collection: movies in it"`
	InLibrary       int            `json:"in_library,omitempty" jsonschema:"Radarr collection: of them in the library"`
	MissingCount    int            `json:"missing_count,omitempty" jsonschema:"Radarr collection: movies not in the library, as they stood before the call"`
	MissingMovies   []MissingMovie `json:"missing_movies,omitzero" jsonschema:"Radarr collection: at most 50 of them"`
	Effects         []string       `json:"effects,omitzero" jsonschema:"Radarr: what the change does beyond the flag"`
}

type monitorPlan struct {
	target    string
	changes   []string
	seriesChg bool
	seasons   []sonarr.SeasonFlag
	episodes  []int
	// check reports whether a change is stored, after a re-read.
	check []func(s sonarr.Series, eps map[int]sonarr.Episode) bool
}

func (w *writes) planMonitor(s sonarr.Series, eps []sonarr.Episode, in SetMonitoredIn) (monitorPlan, error) {
	var p monitorPlan
	switch {
	case in.SeasonNumbers != nil && in.EpisodeIDs != nil:
		return p, &toolError{CodeInvalidInput, "Give at most one target: season_numbers or episode_ids, or neither for the whole series."}
	case in.SeasonNumbers != nil:
		p.target = "seasons"
		if n := len(in.SeasonNumbers); n < 1 || n > maxMonitorSeasons {
			return p, &toolError{CodeInvalidInput, "season_numbers takes 1 to 100 season numbers."}
		}
	case in.EpisodeIDs != nil:
		p.target = "episodes"
		if n := len(in.EpisodeIDs); n < 1 || n > maxMonitorEpisodes {
			return p, &toolError{CodeInvalidInput, "episode_ids takes 1 to 500 episode ids."}
		}
	default:
		p.target = "series"
	}
	if in.MonitorNewItems != "" {
		if p.target != "series" {
			return p, &toolError{CodeInvalidInput, "monitor_new_items applies to the whole series: leave out season_numbers and episode_ids."}
		}
		if in.MonitorNewItems != "all" && in.MonitorNewItems != "none" {
			return p, &toolError{CodeInvalidInput, "monitor_new_items must be all or none."}
		}
	}
	switch p.target {
	case "series":
		if s.Monitored != in.Monitored {
			p.seriesChg = true
			p.changes = append(p.changes, "series: "+monitoredWord(s.Monitored)+" → "+monitoredWord(in.Monitored))
			p.check = append(p.check, func(s sonarr.Series, _ map[int]sonarr.Episode) bool { return s.Monitored == in.Monitored })
		}
		if in.MonitorNewItems != "" && s.MonitorNewItems != in.MonitorNewItems {
			p.seriesChg = true
			p.changes = append(p.changes, "new seasons: "+orNone(s.MonitorNewItems)+" → "+in.MonitorNewItems)
			p.check = append(p.check, func(s sonarr.Series, _ map[int]sonarr.Episode) bool { return s.MonitorNewItems == in.MonitorNewItems })
		}
	case "seasons":
		have := map[int]bool{}
		for _, se := range s.Seasons {
			have[se.SeasonNumber] = se.Monitored
		}
		nums := slices.Clone(in.SeasonNumbers)
		sort.Ints(nums)
		nums = slices.Compact(nums)
		for _, n := range nums {
			cur, ok := have[n]
			if !ok {
				return p, &toolError{CodeUnknownSeason, fmt.Sprintf("Series %d has no season %d.", s.ID, n)}
			}
			if cur == in.Monitored {
				continue
			}
			n := n
			p.seasons = append(p.seasons, sonarr.SeasonFlag{SeasonNumber: n, Monitored: in.Monitored})
			p.changes = append(p.changes, fmt.Sprintf("season %d: %s → %s", n, monitoredWord(cur), monitoredWord(in.Monitored)))
			p.check = append(p.check, func(s sonarr.Series, _ map[int]sonarr.Episode) bool {
				for _, se := range s.Seasons {
					if se.SeasonNumber == n {
						return se.Monitored == in.Monitored
					}
				}
				return false
			})
		}
	case "episodes":
		byID := map[int]sonarr.Episode{}
		for _, e := range eps {
			byID[e.ID] = e
		}
		var picked []sonarr.Episode
		seen := map[int]bool{}
		for _, id := range in.EpisodeIDs {
			e, ok := byID[id]
			if !ok {
				return p, &toolError{CodeUnknownEpisode, fmt.Sprintf("Episode %d does not belong to series %d.", id, s.ID)}
			}
			if !seen[id] {
				seen[id] = true
				picked = append(picked, e)
			}
		}
		sort.Slice(picked, func(i, j int) bool {
			a, b := picked[i], picked[j]
			if a.SeasonNumber != b.SeasonNumber {
				return a.SeasonNumber < b.SeasonNumber
			}
			return a.EpisodeNumber < b.EpisodeNumber
		})
		for _, e := range picked {
			if e.Monitored == in.Monitored {
				continue
			}
			id := e.ID
			p.episodes = append(p.episodes, id)
			p.changes = append(p.changes, fmt.Sprintf("S%02dE%02d %s: %s → %s", e.SeasonNumber, e.EpisodeNumber, Sanitize(e.Title),
				monitoredWord(e.Monitored), monitoredWord(in.Monitored)))
			p.check = append(p.check, func(_ sonarr.Series, eps map[int]sonarr.Episode) bool { return eps[id].Monitored == in.Monitored })
		}
	}
	if p.changes == nil {
		p.changes = []string{}
	}
	return p, nil
}

func (w *writes) setMonitored(ctx context.Context, req *sdk.CallToolRequest, in SetMonitoredIn) (*sdk.CallToolResult, SetMonitoredOut, error) {
	fail := func(err error) (*sdk.CallToolResult, SetMonitoredOut, error) { return nil, SetMonitoredOut{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if err := wrongAppID(AppSonarr, in.MovieID != 0 || in.CollectionID != 0, "movie_id or collection_id"); err != nil {
		return fail(err)
	}
	if in.SeriesID <= 0 {
		return fail(&toolError{CodeInvalidInput, "series_id must be a positive series id from list_series."})
	}
	var key string
	if in.Confirm {
		key = "series:" + strconv.Itoa(in.SeriesID)
		if !w.locks.tryLock(key) {
			return fail(busy("this series"))
		}
		defer w.locks.unlock(key)
	}
	// load reads the series and, for an episode target, its episodes.
	load := func() (sonarr.Series, []sonarr.Episode, error) {
		s, err := w.c.SeriesByID(ctx, in.SeriesID)
		if err != nil {
			if sonarr.KindOf(err) == sonarr.KindNotFound {
				return s, nil, unknownSeries(in.SeriesID)
			}
			return s, nil, sonarrErr(w.log, "set_monitored", "", err)
		}
		var eps []sonarr.Episode
		if in.EpisodeIDs != nil {
			if eps, err = w.c.Episodes(ctx, in.SeriesID, -1); err != nil {
				return s, nil, sonarrErr(w.log, "set_monitored", "", err)
			}
		}
		return s, eps, nil
	}
	s, eps, err := load()
	if err != nil {
		return fail(err)
	}
	plan, err := w.planMonitor(s, eps, in)
	if err != nil {
		return fail(err)
	}
	out := SetMonitoredOut{SeriesID: s.ID, Title: Sanitize(s.Title), Target: plan.target, Changes: plan.changes, NotApplied: []string{}}
	if !in.Confirm {
		return nil, out, nil
	}
	if len(plan.changes) == 0 {
		return fail(&toolError{CodeNothingToChange, "Nothing differs: the target is already " + monitoredWord(in.Monitored) + ". Nothing was sent to Sonarr."})
	}
	client := clientOf(req)
	w.log.Warn("set_monitored start", "series_id", s.ID, "target", plan.target, "monitored", in.Monitored, "changes", len(plan.changes), "client_id", client)
	switch plan.target {
	case "series":
		err = w.c.SetSeriesMonitored(ctx, s.ID, in.Monitored, in.MonitorNewItems)
	case "seasons":
		err = w.c.SetSeasonsMonitored(ctx, s.ID, plan.seasons)
	default:
		err = w.c.SetEpisodesMonitored(ctx, plan.episodes, in.Monitored)
	}
	if err != nil {
		w.log.Warn("set_monitored finish", "series_id", s.ID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		if sonarr.KindOf(err) == sonarr.KindNotFound {
			return fail(unknownSeries(s.ID))
		}
		return fail(sonarrErr(w.log, "set_monitored", "", err))
	}
	// Re-read and report what is now stored.
	s2, eps2, err := load()
	if err != nil {
		w.log.Warn("set_monitored finish", "series_id", s.ID, "outcome", "applied, re-read failed", "client_id", client)
		return fail(err)
	}
	byID := map[int]sonarr.Episode{}
	for _, e := range eps2 {
		byID[e.ID] = e
	}
	out.Confirmed, out.Changes = true, []string{}
	for i, ch := range plan.changes {
		if plan.check[i](s2, byID) {
			out.Changes = append(out.Changes, ch)
		} else {
			out.NotApplied = append(out.NotApplied, ch)
		}
	}
	w.log.Warn("set_monitored finish", "series_id", s.ID, "outcome", "applied", "applied", len(out.Changes), "not_applied", len(out.NotApplied), "client_id", client)
	return nil, out, nil
}

// ---- rename_files ----

// RenameFilesIn is the rename_files input.
type RenameFilesIn struct {
	AppArg
	SeriesID     int    `json:"series_id,omitempty" jsonschema:"the series id from list_series"`
	MovieID      int    `json:"movie_id,omitempty" jsonschema:"Radarr: the movie id from list_movies"`
	SeasonNumber *int   `json:"season_number,omitempty" jsonschema:"only this season's files; omit for the whole series"`
	PlanID       string `json:"plan_id,omitempty" jsonschema:"required with confirm: the plan_id of the preview the user agreed to"`
	Confirm      bool   `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// RenameFileOut is one file the rename would change.
type RenameFileOut struct {
	EpisodeFileID  int    `json:"episode_file_id,omitzero"`
	MovieFileID    int    `json:"movie_file_id,omitzero" jsonschema:"Radarr: the movie file"`
	SeasonNumber   *int   `json:"season_number,omitempty"`
	EpisodeNumbers []int  `json:"episode_numbers,omitzero"`
	ExistingPath   string `json:"existing_path" jsonschema:"relative to the series or movie folder; untrusted text"`
	NewPath        string `json:"new_path" jsonschema:"relative to the series or movie folder; untrusted text"`
}

// RenameFilesOut is the rename_files output.
type RenameFilesOut struct {
	AppOut
	Confirmed  bool            `json:"confirmed"`
	SeriesID   int             `json:"series_id,omitzero"`
	MovieID    int             `json:"movie_id,omitzero" jsonschema:"Radarr: the movie"`
	MovieTitle string          `json:"movie_title,omitempty" jsonschema:"Radarr: untrusted text"`
	Title      string          `json:"title" jsonschema:"untrusted text"`
	Count      int             `json:"count" jsonschema:"how many files the app would rename"`
	PlanID     string          `json:"plan_id" jsonschema:"pass this with confirm: true; the confirm is refused if the files to rename changed since this preview"`
	Truncated  bool            `json:"truncated" jsonschema:"true when count is over 500: files lists, and a confirm renames, the first 500 only"`
	Files      []RenameFileOut `json:"files"`
	Command    *CommandState   `json:"command,omitempty" jsonschema:"after a confirm: how the RenameFiles command stood when the call returned"`
}

// relPath keeps a path as Sonarr gives it (relative to the series folder),
// sanitized. An absolute path under the folder is made relative; any other
// absolute path, or one with a ".." segment, is reduced to its file name, so
// no location outside the series folder is passed on.
func relPath(folder, p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	folder = strings.TrimRight(strings.ReplaceAll(folder, "\\", "/"), "/")
	if folder != "" && strings.HasPrefix(p, folder+"/") {
		p = strings.TrimPrefix(p, folder+"/")
	}
	abs := strings.HasPrefix(p, "/") || (len(p) > 1 && p[1] == ':')
	if abs || slices.Contains(strings.Split(p, "/"), "..") {
		p = p[strings.LastIndex(p, "/")+1:]
	}
	return Sanitize(p)
}

// planID binds a rename confirm to its preview: the first 16 hex characters
// of SHA-256 over the series, the season and the sorted files and paths.
func planID(seriesID, season int, items []sonarr.RenameItem) string {
	xs := slices.Clone(items)
	sort.Slice(xs, func(i, j int) bool { return xs[i].EpisodeFileID < xs[j].EpisodeFileID })
	h := sha256.New()
	fmt.Fprintf(h, "series=%d\nseason=%d\n", seriesID, season)
	for _, it := range xs {
		fmt.Fprintf(h, "%d\x00%s\x00%s\n", it.EpisodeFileID, it.ExistingPath, it.NewPath)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (w *writes) renameFiles(ctx context.Context, req *sdk.CallToolRequest, in RenameFilesIn) (*sdk.CallToolResult, RenameFilesOut, error) {
	started := time.Now()
	fail := func(err error) (*sdk.CallToolResult, RenameFilesOut, error) { return nil, RenameFilesOut{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if err := wrongAppID(AppSonarr, in.MovieID != 0, "movie_id"); err != nil {
		return fail(err)
	}
	if in.SeriesID <= 0 {
		return fail(&toolError{CodeInvalidInput, "series_id must be a positive series id from list_series."})
	}
	if in.Confirm && in.PlanID == "" {
		return fail(&toolError{CodeInvalidInput, "plan_id is required with confirm: pass the plan_id from the preview the user agreed to."})
	}
	season := -1
	if in.SeasonNumber != nil {
		season = *in.SeasonNumber
	}
	var key string
	if in.Confirm {
		key = "series:" + strconv.Itoa(in.SeriesID)
		if !w.locks.tryLock(key) {
			return fail(busy("this series"))
		}
	}
	locked := in.Confirm
	defer func() {
		if locked {
			w.locks.unlock(key)
		}
	}()
	s, err := w.c.SeriesByID(ctx, in.SeriesID)
	if err != nil {
		if sonarr.KindOf(err) == sonarr.KindNotFound {
			return fail(unknownSeries(in.SeriesID))
		}
		return fail(sonarrErr(w.log, "rename_files", "", err))
	}
	if in.SeasonNumber != nil && !slices.ContainsFunc(s.Seasons, func(se sonarr.Season) bool { return se.SeasonNumber == season }) {
		return fail(&toolError{CodeUnknownSeason, fmt.Sprintf("Series %d has no season %d.", s.ID, season)})
	}
	items, err := w.c.RenamePreview(ctx, s.ID, season)
	if err != nil {
		return fail(sonarrErr(w.log, "rename_files", "", err))
	}
	out := RenameFilesOut{SeriesID: s.ID, Title: Sanitize(s.Title), Count: len(items), PlanID: planID(s.ID, season, items), Truncated: len(items) > maxRenamePreviewRows, Files: []RenameFileOut{}}
	var ids []int
	for i, it := range items {
		if i >= maxRenamePreviewRows {
			break
		}
		nums := it.EpisodeNumbers
		if nums == nil {
			nums = []int{}
		}
		ids = append(ids, it.EpisodeFileID)
		sn := it.SeasonNumber
		out.Files = append(out.Files, RenameFileOut{EpisodeFileID: it.EpisodeFileID, SeasonNumber: &sn, EpisodeNumbers: nums,
			ExistingPath: relPath(s.Path, it.ExistingPath), NewPath: relPath(s.Path, it.NewPath)})
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if out.PlanID != in.PlanID {
		return fail(&toolError{CodePreviewChanged, "The files to rename changed since the preview, so nothing was renamed. Preview again and show the user the new list."})
	}
	if len(ids) == 0 {
		return fail(&toolError{CodeNothingToRename, "No file needs renaming. Nothing was sent to Sonarr."})
	}
	client := clientOf(req)
	w.log.Warn("rename_files start", "series_id", s.ID, "files", len(ids), "client_id", client)
	cmd, err := w.c.PostCommand(ctx, map[string]any{"name": "RenameFiles", "seriesId": s.ID, "files": ids})
	if err != nil {
		w.log.Warn("rename_files finish", "series_id", s.ID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		return fail(sonarrErr(w.log, "rename_files", "", err))
	}
	cmd, ended := w.await(ctx, started, cmd)
	logEnd := func(c sonarr.Command, done bool) {
		w.log.Warn("rename_files finish", "series_id", s.ID, "command_id", c.ID, "status", c.Status, "ended", done, "client_id", client)
	}
	if ended {
		logEnd(cmd, true)
	} else {
		w.log.Warn("rename_files running", "series_id", s.ID, "command_id", cmd.ID, "client_id", client)
	}
	locked = false // release now owns the lock
	w.release(key, cmd, ended, logEnd)
	st := commandState(cmd, ended)
	out.Confirmed, out.Command = true, &st
	return nil, out, nil
}

// ---- registration ----

func (t *writeTools) registerMonitor(srv *sdk.Server) {
	f := false
	ann := func(title string) *sdk.ToolAnnotations {
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: &f, OpenWorldHint: &f}
	}
	a := t.apps
	title, d := a.toolText("set_monitored", "Monitor or unmonitor",
		"Change what Sonarr monitors, only as the user asked. Exactly one target: the series (neither list), seasons (season_numbers) or episodes (episode_ids). monitor_new_items (all or none) goes only with the series target. A season's flag does not change its episodes' flags: for those give episode_ids. Without confirm it only previews what differs; show it and confirm only when the user agrees. "+untrustedShort)
	addShared(a, srv, &sdk.Tool{Name: "set_monitored", Title: title, Description: d, Annotations: ann(title)},
		map[string]handler[SetMonitoredIn, SetMonitoredOut]{AppSonarr: t.s.setMonitored, AppRadarr: t.r.setMonitored})
	if t.s != nil {
		sdk.AddTool(srv, &sdk.Tool{Name: "edit_series", Title: "Edit a series",
			Description: "Change a series' series_type, quality_profile or season_folder, only as the user asked. A series typed anime is searched differently: check the type when a show finds no releases. Without confirm it only previews what differs; show it and confirm only when the user agrees. " + untrustedShort,
			Annotations: ann("Edit a series")}, ownTool(AppSonarr, t.s.editSeries))
	}
	title, d = a.toolText("rename_files", "Rename episode files",
		"Rename a series' episode files (or one season's) to Sonarr's naming, only for a series the user named. This moves files on disk. Without confirm it only previews each file's current and new path (at most 500) and a plan_id. Confirm with the same arguments, confirm: true and that plan_id, only when the user agrees. preview_changed means the list changed and nothing was renamed: preview again. Waits up to 80 seconds, as run_command does. "+untrustedShort)
	addShared(a, srv, &sdk.Tool{Name: "rename_files", Title: title, Description: d, Annotations: ann(title)},
		map[string]handler[RenameFilesIn, RenameFilesOut]{AppSonarr: t.s.renameFiles, AppRadarr: t.r.renameFiles})
}
