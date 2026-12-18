package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The write tools of design §5.3. Previews change nothing and take no lock;
// a confirmed write takes its key's lock, logs at WARN at start and finish
// with the OAuth client_id, and awaits a Sonarr command up to ResponseWait.

// Error codes of the write tools (design §5.4).
const (
	CodeUnknownSeries    = "unknown_series"
	CodeAlreadyAdded     = "already_added"
	CodeChooseProfile    = "choose_profile"
	CodeChooseRootFolder = "choose_root_folder"
	CodeInvalidCommand   = "invalid_command"
	CodeUnknownFile      = "unknown_file"
	CodeUnknownEpisode   = "unknown_episode"
	CodeUnknownQuality   = "unknown_quality"
	CodeUnknownLanguage  = "unknown_language"
	CodeNothingToImport  = "nothing_to_import"
)

// MaxImportFiles is the most files one manual_import takes; MaxEpisodeIDs
// the most episodes one EpisodeSearch takes.
const (
	MaxImportFiles = 50
	MaxEpisodeIDs  = 100
)

// LockHold bounds how long a write's lock outlives a command still running
// when the call returns (design §5.3).
const LockHold = 30 * time.Minute

type writes struct {
	c *sonarr.Client
	// apps are the configured apps: with more than one, a write on a plain
	// row id needs its owner (multi-app.md §5.1).
	apps         appSet
	log          *slog.Logger
	locks        *keyLocks
	responseWait time.Duration
	poll         time.Duration
	// bg is the context of commands awaited after their call returned.
	bg context.Context
	// rel is the release_key cache of search_releases and grab_release.
	rel *releaseCache
}

func hasScope(req *sdk.CallToolRequest, scope string) bool {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return false
	}
	return slices.Contains(req.Extra.TokenInfo.Scopes, scope)
}

func clientOf(req *sdk.CallToolRequest) string {
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil {
		if c, ok := req.Extra.TokenInfo.Extra["client_id"].(string); ok {
			return c
		}
	}
	return ""
}

func needScope(req *sdk.CallToolRequest, scope string) error {
	if hasScope(req, scope) {
		return nil
	}
	return &toolError{CodeInsufficientScope, "This connection was not granted " + scope + ". Reconnect and tick it on the consent page."}
}

func busy(what string) error {
	return &toolError{CodeBusy, "Another write on " + what + " is still running. Try again when it has finished (get_command shows it)."}
}

// ---- awaiting commands ----

// terminal reports whether a command status is final.
func terminal(status string) bool {
	switch status {
	case "completed", "failed", "aborted", "cancelled", "orphaned":
		return true
	}
	return false
}

// awaitSteps are the first waits of await (design §5.3, D19): a command
// that ends at once costs 100 ms, not a whole poll interval.
var awaitSteps = []time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second}

// awaitWait is the wait before poll number i (0-based): the schedule, then
// every poll, and never longer than poll.
func awaitWait(i int, poll time.Duration) time.Duration {
	if i < len(awaitSteps) {
		return min(awaitSteps[i], poll)
	}
	return poll
}

// waiter is what waiting on an app's commands needs: the app's locks, the
// timing, and how to read one command. Sonarr's and Radarr's commands have
// the same fields, so both use it with Sonarr's type.
type waiter struct {
	locks        *keyLocks
	responseWait time.Duration
	poll         time.Duration
	bg           context.Context
	byID         func(ctx context.Context, id int) (sonarr.Command, error)
	// changed empties the app's read cache when a command is seen to have
	// ended: what a command changes shows from then on, not when the cached
	// lists run out (design §4; found while writing the cache simulation,
	// #94). nil: nothing to empty.
	changed func()
}

// ended is called when a command has been seen in a terminal state.
func (w waiter) ended() {
	if w.changed != nil {
		w.changed()
	}
}

func (w *writes) wt() waiter {
	return waiter{w.locks, w.responseWait, w.poll, w.bg, w.c.CommandByID, w.c.Invalidate}
}

func (w *writes) await(ctx context.Context, started time.Time, cmd sonarr.Command) (sonarr.Command, bool) {
	return w.wt().await(ctx, started, cmd)
}
func (w *writes) tryLockAll(keys []string) (busyKey string, ok bool) { return w.wt().tryLockAll(keys) }
func (w *writes) unlockAll(keys []string)                            { w.wt().unlockAll(keys) }
func (w *writes) release(key string, cmd sonarr.Command, ended bool, log func(sonarr.Command, bool)) {
	w.wt().releaseAll([]string{key}, cmd, ended, log)
}
func (w *writes) releaseAll(keys []string, cmd sonarr.Command, ended bool, log func(sonarr.Command, bool)) {
	w.wt().releaseAll(keys, cmd, ended, log)
}

// await polls cmd until it ends or the call's budget (started +
// responseWait) runs out. It returns the last state seen and whether it
// ended.
func (w waiter) await(ctx context.Context, started time.Time, cmd sonarr.Command) (sonarr.Command, bool) {
	deadline := started.Add(w.responseWait)
	for i := 0; !terminal(cmd.Status); i++ {
		left := time.Until(deadline)
		if left <= 0 {
			return cmd, false
		}
		t := time.NewTimer(min(awaitWait(i, w.poll), left))
		select {
		case <-ctx.Done():
			t.Stop()
			return cmd, false
		case <-t.C:
		}
		next, err := w.byID(ctx, cmd.ID)
		if err != nil {
			if sonarr.KindOf(err) == sonarr.KindNotFound {
				return cmd, false
			}
			continue // a blip: keep polling until the budget runs out
		}
		cmd = next
	}
	w.ended()
	return cmd, true
}

// tryLockAll takes every key, in sorted order, all or none: when one is
// held it frees the ones it took and returns that key.
func (w waiter) tryLockAll(keys []string) (busyKey string, ok bool) {
	keys = slices.Clone(keys)
	slices.Sort(keys)
	for i, k := range keys {
		if !w.locks.tryLock(k) {
			for _, t := range keys[:i] {
				w.locks.unlock(t)
			}
			return k, false
		}
	}
	return "", true
}

func (w waiter) unlockAll(keys []string) {
	for _, k := range keys {
		w.locks.unlock(k)
	}
}

// releaseAll unlocks keys once cmd ends (or LockHold passes), polling in
// the background, and logs the finish of a command that outlived its call.
func (w waiter) releaseAll(keys []string, cmd sonarr.Command, ended bool, log func(sonarr.Command, bool)) {
	if ended {
		w.unlockAll(keys)
		return
	}
	go func() {
		defer w.unlockAll(keys)
		ctx, cancel := context.WithTimeout(w.bg, LockHold)
		defer cancel()
		for !terminal(cmd.Status) {
			select {
			case <-ctx.Done():
				log(cmd, false)
				return
			case <-time.After(w.poll):
			}
			next, err := w.byID(ctx, cmd.ID)
			if err != nil {
				if sonarr.KindOf(err) == sonarr.KindNotFound {
					log(cmd, false)
					return
				}
				continue
			}
			cmd = next
		}
		w.ended()
		log(cmd, true)
	}()
}

// CommandState is how a command stood when the call returned.
type CommandState struct {
	App             string   `json:"app,omitempty" jsonschema:"the app this ran in, in a write's answer"`
	CommandID       int      `json:"command_id"`
	Name            string   `json:"name"`
	State           string   `json:"state" jsonschema:"completed, failed, aborted, cancelled or orphaned from Sonarr; running when it had not finished when the call returned (get_command reads it later)"`
	Result          string   `json:"result,omitempty" jsonschema:"successful or unsuccessful, once finished"`
	Message         string   `json:"message,omitempty" jsonschema:"untrusted text"`
	Started         string   `json:"started,omitempty"`
	Ended           string   `json:"ended,omitempty"`
	DurationSeconds *float64 `json:"duration_seconds,omitempty"`
}

func commandState(c sonarr.Command, ended bool) CommandState {
	o := commandOut(c)
	st := CommandState{CommandID: o.CommandID, Name: o.Name, State: "running", Message: o.Message, Started: o.Started}
	if ended {
		st.State, st.Ended, st.DurationSeconds = o.Status, o.Ended, o.DurationSeconds
		if o.Result != "unknown" {
			st.Result = o.Result
		}
	}
	return st
}

// ---- add_series ----

// monitorTypes maps the tool's monitor values to Sonarr's MonitorTypes
// (research §3).
var monitorTypes = map[string]string{
	"all": "all", "future": "future", "missing": "missing", "existing": "existing", "first_season": "firstSeason",
	"last_season": "lastSeason", "pilot": "pilot", "recent": "recent", "monitor_specials": "monitorSpecials",
	"unmonitor_specials": "unmonitorSpecials", "none": "none",
}

// AddSeriesIn is the add_series input.
type AddSeriesIn struct {
	TvdbID          int    `json:"tvdb_id" jsonschema:"the tvdb_id from lookup_series"`
	QualityProfile  string `json:"quality_profile,omitempty" jsonschema:"a profile name or id from get_quality_profiles; optional when there is only one"`
	RootFolder      string `json:"root_folder,omitempty" jsonschema:"a root folder path from get_health; optional when there is only one"`
	Monitor         string `json:"monitor,omitempty" jsonschema:"which episodes to monitor: all (default), future, missing, existing, first_season, last_season, pilot, recent, monitor_specials, unmonitor_specials or none"`
	SeriesType      string `json:"series_type,omitempty" jsonschema:"standard, daily or anime; default from the lookup"`
	SeasonFolder    *bool  `json:"season_folder,omitempty" jsonschema:"one folder per season; default true"`
	Search          *bool  `json:"search,omitempty" jsonschema:"search for missing monitored episodes once added; default true"`
	MonitorNewItems string `json:"monitor_new_items,omitempty" jsonschema:"all (default) or none: whether seasons added later are monitored"`
	Confirm         bool   `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// ProfileRef names a quality profile.
type ProfileRef struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// RootRef is a root folder and its free space.
type RootRef struct {
	Path      string `json:"path" jsonschema:"untrusted text"`
	FreeBytes int64  `json:"free_bytes"`
}

// AddSeriesOut is the add_series output: the preview, or the added series.
type AddSeriesOut struct {
	AppOut
	Confirmed        bool           `json:"confirmed"`
	Series           LookupResult   `json:"series"`
	QualityProfile   ProfileRef     `json:"quality_profile"`
	RootFolder       RootRef        `json:"root_folder"`
	Folder           string         `json:"folder" jsonschema:"the folder Sonarr creates for the series; untrusted text"`
	Monitor          string         `json:"monitor"`
	MonitorNewItems  string         `json:"monitor_new_items"`
	SeriesType       string         `json:"series_type"`
	SeasonFolder     bool           `json:"season_folder"`
	Search           bool           `json:"search"`
	AlreadyInLibrary bool           `json:"already_in_library"`
	SeriesID         int            `json:"series_id,omitempty" jsonschema:"the library id, when already_in_library or once added"`
	Added            *SeriesSummary `json:"added,omitempty" jsonschema:"the new series, after confirm"`
	SearchStarted    bool           `json:"search_started,omitempty"`
}

func (w *writes) addSeries(ctx context.Context, req *sdk.CallToolRequest, in AddSeriesIn) (*sdk.CallToolResult, AddSeriesOut, error) {
	fail := func(err error) (*sdk.CallToolResult, AddSeriesOut, error) { return nil, AddSeriesOut{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if in.TvdbID <= 0 {
		return fail(&toolError{CodeInvalidInput, "tvdb_id must be a positive TVDB id from lookup_series."})
	}
	if in.Monitor == "" {
		in.Monitor = "all"
	}
	monitor, ok := monitorTypes[in.Monitor]
	if !ok {
		return fail(&toolError{CodeInvalidInput, "monitor must be one of all, future, missing, existing, first_season, last_season, pilot, recent, monitor_specials, unmonitor_specials or none."})
	}
	if in.MonitorNewItems == "" {
		in.MonitorNewItems = "all"
	}
	if in.MonitorNewItems != "all" && in.MonitorNewItems != "none" {
		return fail(&toolError{CodeInvalidInput, "monitor_new_items must be all or none."})
	}
	if in.SeriesType != "" && in.SeriesType != "standard" && in.SeriesType != "daily" && in.SeriesType != "anime" {
		return fail(&toolError{CodeInvalidInput, "series_type must be standard, daily or anime."})
	}
	res, err := w.c.LookupSeries(ctx, "tvdb:"+strconv.Itoa(in.TvdbID))
	if err != nil {
		return fail(sonarrErr(w.log, "add_series", "", err))
	}
	i := slices.IndexFunc(res, func(s sonarr.Series) bool { return s.TvdbID == in.TvdbID })
	if i < 0 {
		return fail(&toolError{CodeUnknownSeries, "No series with tvdb_id " + strconv.Itoa(in.TvdbID) + " was found. Use lookup_series to find it."})
	}
	s := res[i]
	profiles, err := w.c.QualityProfiles(ctx)
	if err != nil {
		return fail(sonarrErr(w.log, "add_series", "", err))
	}
	profile, err := pickProfile(profiles, in.QualityProfile)
	if err != nil {
		return fail(err)
	}
	roots, err := w.c.RootFolders(ctx)
	if err != nil {
		return fail(sonarrErr(w.log, "add_series", "", err))
	}
	root, err := pickRoot(roots, in.RootFolder)
	if err != nil {
		return fail(err)
	}
	seriesType := in.SeriesType
	if seriesType == "" {
		seriesType = s.SeriesType
	}
	if seriesType == "" {
		seriesType = "standard"
	}
	out := AddSeriesOut{Series: lookupResult(s), QualityProfile: ProfileRef{profile.ID, Sanitize(profile.Name)},
		RootFolder: RootRef{Sanitize(root.Path), root.FreeSpace}, Folder: Sanitize(joinPath(root.Path, s.Folder)),
		Monitor: in.Monitor, MonitorNewItems: in.MonitorNewItems, SeriesType: seriesType,
		SeasonFolder: in.SeasonFolder == nil || *in.SeasonFolder, Search: in.Search == nil || *in.Search,
		AlreadyInLibrary: s.ID > 0, SeriesID: s.ID}
	if !in.Confirm {
		return nil, out, nil
	}
	if out.AlreadyInLibrary {
		return fail(&toolError{CodeAlreadyAdded, "This series is already in the library as series_id " + strconv.Itoa(s.ID) + "."})
	}
	key := "tvdb:" + strconv.Itoa(in.TvdbID)
	if !w.locks.tryLock(key) {
		return fail(busy("this series"))
	}
	defer w.locks.unlock(key)
	client := clientOf(req)
	w.log.Warn("add_series start", "tvdb_id", in.TvdbID, "title", out.Series.Title, "profile", out.QualityProfile.Name,
		"root_folder", out.RootFolder.Path, "monitor", in.Monitor, "search", out.Search, "client_id", client)
	ns := sonarr.NewSeries{Series: s, AddOptions: sonarr.AddOptions{Monitor: monitor, SearchForMissingEpisodes: out.Search}}
	ns.ID, ns.QualityProfileID, ns.RootFolderPath, ns.SeriesType = 0, profile.ID, root.Path, seriesType
	ns.SeasonFolder, ns.Monitored, ns.MonitorNewItems, ns.Path = out.SeasonFolder, monitor != "none", in.MonitorNewItems, ""
	added, err := w.c.AddSeries(ctx, ns)
	if err != nil {
		w.log.Warn("add_series finish", "tvdb_id", in.TvdbID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		return fail(sonarrErr(w.log, "add_series", "", err))
	}
	w.log.Warn("add_series finish", "tvdb_id", in.TvdbID, "series_id", added.ID, "outcome", "added", "client_id", client)
	sum := summary(added, profileNames(profiles))
	out.Confirmed, out.Added, out.SeriesID, out.SearchStarted = true, &sum, added.ID, out.Search
	return nil, out, nil
}

func lookupResult(s sonarr.Series) LookupResult {
	seasons := 0
	for _, se := range s.Seasons {
		if se.SeasonNumber > 0 {
			seasons++
		}
	}
	return LookupResult{TvdbID: s.TvdbID, Title: Sanitize(s.Title), Year: s.Year, Status: Sanitize(s.Status), Network: Sanitize(s.Network),
		SeasonCount: seasons, Overview: overview(s.Overview), InLibrary: s.ID > 0, SeriesID: s.ID}
}

func joinPath(root, folder string) string {
	if folder == "" {
		return ""
	}
	sep := "/"
	if strings.Contains(root, `\`) && !strings.Contains(root, "/") {
		sep = `\`
	}
	return strings.TrimRight(root, `/\`) + sep + folder
}

func pickProfile(ps []sonarr.QualityProfile, want string) (sonarr.QualityProfile, error) {
	want = strings.TrimSpace(want)
	if want == "" {
		if len(ps) == 1 {
			return ps[0], nil
		}
		return sonarr.QualityProfile{}, &toolError{CodeChooseProfile, "Choose a quality_profile: " + strings.Join(names(ps, func(p sonarr.QualityProfile) string { return p.Name }), ", ") + "."}
	}
	for _, p := range ps {
		if strings.EqualFold(p.Name, want) || strconv.Itoa(p.ID) == want {
			return p, nil
		}
	}
	return sonarr.QualityProfile{}, &toolError{CodeChooseProfile, "No quality profile is called that. Choose one of: " + strings.Join(names(ps, func(p sonarr.QualityProfile) string { return p.Name }), ", ") + "."}
}

func pickRoot(rs []sonarr.RootFolder, want string) (sonarr.RootFolder, error) {
	want = strings.TrimSpace(want)
	list := strings.Join(names(rs, func(r sonarr.RootFolder) string { return r.Path }), ", ")
	if want == "" {
		if len(rs) == 1 {
			return rs[0], nil
		}
		return sonarr.RootFolder{}, &toolError{CodeChooseRootFolder, "Choose a root_folder: " + list + "."}
	}
	for _, r := range rs {
		if strings.TrimRight(r.Path, `/\`) == strings.TrimRight(want, `/\`) {
			return r, nil
		}
	}
	return sonarr.RootFolder{}, &toolError{CodeChooseRootFolder, "That is not a root folder. Choose one of: " + list + "."}
}

// ---- run_command ----

// RunCommandIn is the run_command input.
type RunCommandIn struct {
	AppArg
	MovieIDs     []int  `json:"movie_ids,omitempty" jsonschema:"Radarr: 1 to 100 movie ids; required for MoviesSearch, optional for RefreshMovie; RescanMovie takes one or none"`
	Name         string `json:"name" jsonschema:"RefreshSeries, RescanSeries, RssSync, DownloadedEpisodesScan, MissingEpisodeSearch, CutoffUnmetEpisodeSearch, SeriesSearch, SeasonSearch, EpisodeSearch, RefreshMonitoredDownloads or CheckHealth"`
	SeriesID     int    `json:"series_id,omitempty" jsonschema:"optional for the refresh, rescan and wanted searches; required for SeriesSearch and SeasonSearch"`
	SeasonNumber *int   `json:"season_number,omitempty" jsonschema:"for SeasonSearch"`
	EpisodeIDs   []int  `json:"episode_ids,omitempty" jsonschema:"for EpisodeSearch: 1 to 100 episode ids"`
	Path         string `json:"path,omitempty" jsonschema:"for DownloadedEpisodesScan: an absolute folder as Sonarr sees it; omit to scan the download clients' completed folders"`
}

// commandArgs is which arguments each allowlisted command takes:
// "s" series_id optional, "S" required, "n" season_number required,
// "e" episode_ids required, "p" path optional.
var commandArgs = map[string]string{
	"RefreshSeries": "s", "RescanSeries": "s", "RssSync": "", "DownloadedEpisodesScan": "p",
	"MissingEpisodeSearch": "s", "CutoffUnmetEpisodeSearch": "s", "SeriesSearch": "S", "SeasonSearch": "Sn",
	"EpisodeSearch": "e", "RefreshMonitoredDownloads": "", "CheckHealth": "",
}

func commandBody(in RunCommandIn) (map[string]any, error) {
	spec, ok := commandArgs[in.Name]
	if !ok {
		names := make([]string, 0, len(commandArgs))
		for n := range commandArgs {
			names = append(names, n)
		}
		sort.Strings(names)
		return nil, &toolError{CodeInvalidCommand, "Not an allowed command. Allowed: " + strings.Join(names, ", ") + "."}
	}
	has := func(c string) bool { return strings.Contains(strings.ToLower(spec), c) }
	need := func(c string) bool {
		return strings.Contains(spec, strings.ToUpper(c)) || (c == "n" && strings.Contains(spec, "n")) || (c == "e" && strings.Contains(spec, "e"))
	}
	bad := func(msg string) error { return &toolError{CodeInvalidInput, in.Name + ": " + msg} }
	switch {
	case in.SeriesID != 0 && !has("s"):
		return nil, bad("takes no series_id.")
	case in.SeriesID < 0:
		return nil, bad("series_id must be positive.")
	case in.SeriesID == 0 && need("s"):
		return nil, bad("needs a series_id.")
	case in.SeasonNumber != nil && !has("n"):
		return nil, bad("takes no season_number.")
	case in.SeasonNumber == nil && need("n"):
		return nil, bad("needs a season_number.")
	case in.SeasonNumber != nil && *in.SeasonNumber < 0:
		return nil, bad("season_number must be 0 or more.")
	case len(in.EpisodeIDs) > 0 && !has("e"):
		return nil, bad("takes no episode_ids.")
	case has("e") && (len(in.EpisodeIDs) == 0 || len(in.EpisodeIDs) > MaxEpisodeIDs):
		return nil, bad("needs 1 to 100 episode_ids.")
	case in.Path != "" && !has("p"):
		return nil, bad("takes no path.")
	case in.Path != "" && !strings.HasPrefix(in.Path, "/") && !isWindowsPath(in.Path):
		return nil, bad("path must be absolute, as Sonarr sees it.")
	}
	body := map[string]any{"name": in.Name}
	switch in.Name {
	case "RefreshSeries":
		if in.SeriesID > 0 {
			body["seriesIds"] = []int{in.SeriesID}
		}
	case "RescanSeries", "SeriesSearch":
		if in.SeriesID > 0 {
			body["seriesId"] = in.SeriesID
		}
	case "MissingEpisodeSearch", "CutoffUnmetEpisodeSearch":
		body["monitored"] = true
		if in.SeriesID > 0 {
			body["seriesId"] = in.SeriesID
		}
	case "SeasonSearch":
		body["seriesId"], body["seasonNumber"] = in.SeriesID, *in.SeasonNumber
	case "EpisodeSearch":
		for _, id := range in.EpisodeIDs {
			if id <= 0 {
				return nil, bad("episode_ids must be positive.")
			}
		}
		body["episodeIds"] = in.EpisodeIDs
	case "DownloadedEpisodesScan":
		if in.Path != "" {
			body["path"] = in.Path
		}
	}
	return body, nil
}

func (w *writes) runCommand(ctx context.Context, req *sdk.CallToolRequest, in RunCommandIn) (*sdk.CallToolResult, CommandState, error) {
	started := time.Now()
	fail := func(err error) (*sdk.CallToolResult, CommandState, error) { return nil, CommandState{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if err := wrongAppID(AppSonarr, len(in.MovieIDs) > 0, "movie_ids"); err != nil {
		return fail(err)
	}
	body, err := commandBody(in)
	if err != nil {
		return fail(err)
	}
	if in.SeriesID > 0 {
		if _, err := w.c.SeriesByID(ctx, in.SeriesID); err != nil {
			if sonarr.KindOf(err) == sonarr.KindNotFound {
				return fail(&toolError{CodeUnknownSeries, "No series has series_id " + strconv.Itoa(in.SeriesID) + "."})
			}
			return fail(sonarrErr(w.log, "run_command", "", err))
		}
	}
	key := "command:" + in.Name
	if in.SeriesID > 0 {
		key = "series:" + strconv.Itoa(in.SeriesID)
	}
	if !w.locks.tryLock(key) {
		return fail(busy(strings.SplitN(key, ":", 2)[0] + " " + strings.SplitN(key, ":", 2)[1]))
	}
	client := clientOf(req)
	w.log.Warn("run_command start", "name", in.Name, "series_id", in.SeriesID, "client_id", client)
	cmd, err := w.c.PostCommand(ctx, body)
	if err != nil {
		w.locks.unlock(key)
		w.log.Warn("run_command finish", "name", in.Name, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		return fail(sonarrErr(w.log, "run_command", "", err))
	}
	cmd, ended := w.await(ctx, started, cmd)
	logEnd := func(c sonarr.Command, done bool) {
		w.log.Warn("run_command finish", "name", in.Name, "command_id", c.ID, "status", c.Status, "ended", done, "client_id", client)
	}
	if ended {
		logEnd(cmd, true)
	} else {
		w.log.Warn("run_command running", "name", in.Name, "command_id", cmd.ID, "client_id", client)
	}
	w.release(key, cmd, ended, logEnd)
	return nil, commandState(cmd, ended), nil
}

// ---- manual_import ----

// ImportFileIn is one file to import, with optional corrections.
type ImportFileIn struct {
	Path           string   `json:"path"`
	MovieID        int      `json:"movie_id,omitempty" jsonschema:"Radarr: the movie this file is"`
	SeriesID       int      `json:"series_id,omitempty"`
	SeasonNumber   *int     `json:"season_number,omitempty"`
	EpisodeNumbers []int    `json:"episode_numbers,omitempty" jsonschema:"within season_number"`
	EpisodeIDs     []int    `json:"episode_ids,omitempty" jsonschema:"instead of episode_numbers"`
	Quality        string   `json:"quality,omitempty" jsonschema:"a name, e.g. WEBDL-1080p"`
	Languages      []string `json:"languages,omitempty" jsonschema:"names, e.g. English"`
	ReleaseGroup   string   `json:"release_group,omitempty"`
	ReleaseType    string   `json:"release_type,omitempty" jsonschema:"unknown, singleEpisode, multiEpisode or seasonPack"`
}

// MaxImportDownloads is the most downloads one manual_import takes in
// downloads, MaxBatchImportFiles the most files in all (D19).
const (
	MaxImportDownloads  = 20
	MaxBatchImportFiles = 100
)

// DownloadImportIn is one entry of manual_import's downloads.
type DownloadImportIn struct {
	DownloadID string         `json:"download_id" jsonschema:"from list_stuck_imports"`
	Files      []ImportFileIn `json:"files,omitempty" jsonschema:"1 to 50 corrected files; left out: every candidate as Sonarr matched it"`
}

// ManualImportIn is the manual_import input.
type ManualImportIn struct {
	AppArg
	DownloadID    string             `json:"download_id,omitempty" jsonschema:"from list_stuck_imports (preferred)"`
	Folder        string             `json:"folder,omitempty" jsonschema:"an absolute folder as Sonarr sees it, instead"`
	Files         []ImportFileIn     `json:"files,omitempty" jsonschema:"1 to 50 files; with download_id or folder"`
	Downloads     []DownloadImportIn `json:"downloads,omitempty" jsonschema:"1 to 20 distinct downloads instead of the three above; at most 100 files in all"`
	ImportMode    string             `json:"import_mode,omitempty" jsonschema:"auto (default: Sonarr chooses), move or copy"`
	AllowRejected bool               `json:"allow_rejected,omitempty" jsonschema:"import files Sonarr still rejects; only after explaining each rejection and the user agreeing"`
	Confirm       bool               `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// ImportFileOut is one file of the manual_import preview or result.
type ImportFileOut struct {
	Path         string             `json:"path" jsonschema:"untrusted text"`
	SeriesID     int                `json:"series_id,omitempty"`
	SeriesTitle  string             `json:"series_title,omitempty" jsonschema:"untrusted text"`
	MovieID      int                `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle   string             `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	Year         int                `json:"year,omitempty" jsonschema:"radarr"`
	SeasonNumber *int               `json:"season_number,omitempty"`
	Episodes     []CandidateEpisode `json:"episodes,omitzero" jsonschema:"sonarr"`
	Quality      string             `json:"quality"`
	Languages    []string           `json:"languages"`
	ReleaseGroup string             `json:"release_group,omitempty" jsonschema:"untrusted text"`
	Rejections   []RejectionOut     `json:"rejections"`
	Importable   bool               `json:"importable" jsonschema:"no permanent rejection, and the series and episodes (sonarr) or the movie (radarr) are known"`
	Changes      []string           `json:"changes" jsonschema:"what the corrections changed"`
}

// SkippedFile is a file a confirmed import left out.
type SkippedFile struct {
	DownloadID string   `json:"download_id,omitempty" jsonschema:"with downloads: the download the file belongs to"`
	Path       string   `json:"path" jsonschema:"untrusted text"`
	Error      string   `json:"error" jsonschema:"rejected (permanent rejections; allow_rejected imports it anyway) or incomplete (no series or no episodes)"`
	Reasons    []string `json:"reasons" jsonschema:"untrusted text"`
}

// ErrorOut is an error carried by one item of a batch call, with the code
// and message the tool error would have had.
type ErrorOut struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func errorOut(err error) *ErrorOut {
	var te *toolError
	if errors.As(err, &te) {
		return &ErrorOut{Code: te.Code, Message: te.Message}
	}
	return &ErrorOut{Code: CodeInternal, Message: "Internal error."}
}

// DownloadImportOut is one download of a batch manual_import.
type DownloadImportOut struct {
	DownloadID string          `json:"download_id" jsonschema:"untrusted text"`
	Files      []ImportFileOut `json:"files"`
	Error      *ErrorOut       `json:"error,omitempty" jsonschema:"set when this download's candidates could not be read or its files could not be resolved; the other downloads went on"`
}

// ManualImportOut is the manual_import output. The one-download form
// (download_id or folder) and the several-downloads form (downloads) have
// their own JSON shapes, written by MarshalJSON; this type holds both.
type ManualImportOut struct {
	AppOut
	Confirmed       bool                `json:"confirmed"`
	DownloadID      string              `json:"download_id,omitempty"`
	Folder          string              `json:"folder,omitempty"`
	Files           []ImportFileOut     `json:"files,omitempty" jsonschema:"download_id or folder form"`
	Downloads       []DownloadImportOut `json:"downloads,omitempty" jsonschema:"downloads form: each download's files, or its error"`
	Command         *CommandState       `json:"command,omitempty" jsonschema:"the ManualImport command, after confirm"`
	ImportedCount   int                 `json:"imported_count,omitempty" jsonschema:"files handed to Sonarr's import, after confirm"`
	ImportableCount int                 `json:"importable_count,omitempty" jsonschema:"downloads form, preview: files Sonarr would import"`
	BlockedCount    int                 `json:"blocked_count,omitempty" jsonschema:"downloads form, preview: files that are not importable"`
	Skipped         []SkippedFile       `json:"skipped,omitempty"`
}

// MarshalJSON writes the shape of the form that was asked for.
func (o ManualImportOut) MarshalJSON() ([]byte, error) {
	switch {
	case o.Downloads == nil:
		return json.Marshal(struct {
			App           string          `json:"app"`
			Confirmed     bool            `json:"confirmed"`
			DownloadID    string          `json:"download_id,omitempty"`
			Folder        string          `json:"folder,omitempty"`
			Files         []ImportFileOut `json:"files"`
			Command       *CommandState   `json:"command,omitempty"`
			ImportedCount int             `json:"imported_count"`
			Skipped       []SkippedFile   `json:"skipped"`
		}{o.App, o.Confirmed, o.DownloadID, o.Folder, o.Files, o.Command, o.ImportedCount, o.Skipped})
	case !o.Confirmed:
		return json.Marshal(struct {
			App             string              `json:"app"`
			Confirmed       bool                `json:"confirmed"`
			Downloads       []DownloadImportOut `json:"downloads"`
			ImportableCount int                 `json:"importable_count"`
			BlockedCount    int                 `json:"blocked_count"`
		}{o.App, false, o.Downloads, o.ImportableCount, o.BlockedCount})
	}
	if o.Skipped == nil {
		o.Skipped = []SkippedFile{}
	}
	return json.Marshal(struct {
		App           string              `json:"app"`
		Confirmed     bool                `json:"confirmed"`
		Command       *CommandState       `json:"command,omitempty"`
		ImportedCount int                 `json:"imported_count"`
		Skipped       []SkippedFile       `json:"skipped"`
		Downloads     []DownloadImportOut `json:"downloads"`
	}{o.App, true, o.Command, o.ImportedCount, o.Skipped, o.Downloads})
}

var releaseTypes = map[string]bool{"unknown": true, "singleEpisode": true, "multiEpisode": true, "seasonPack": true}

// importPlan is the corrected reprocess items with their change notes.
type importPlan struct {
	items   []sonarr.ReprocessItem
	changes [][]string
	titles  map[int]string // series id → sanitized title, for the reprocess reply
}

// evalFile is one file after Sonarr re-evaluated it: what to show, and on
// confirm either the item to import or the reason it is left out.
type evalFile struct {
	out   ImportFileOut
	ready *sonarr.ReprocessItem
	skip  *SkippedFile
}

// evaluateImport resolves files against cands, applies their corrections,
// has Sonarr re-evaluate them (POST /manualimport, which changes nothing)
// and, when confirm is set, decides for each file whether it is imported.
func (w *writes) evaluateImport(ctx context.Context, cands []sonarr.ImportCandidate, files []ImportFileIn, confirm, allowRejected bool) ([]evalFile, error) {
	plan, err := w.plan(ctx, cands, files)
	if err != nil {
		return nil, err
	}
	re, err := w.c.Reprocess(ctx, plan.items)
	if err != nil {
		return nil, sonarrErr(w.log, "manual_import", "", err)
	}
	byPath := map[string]sonarr.ImportCandidate{}
	for _, c := range re {
		byPath[c.Path] = c
	}
	out := make([]evalFile, 0, len(plan.items))
	for i, it := range plan.items {
		c, ok := byPath[it.Path]
		if ok && c.Series == nil && c.SeriesID > 0 { // the reprocess reply has seriesId, never series (research §7.3)
			c.Series = &sonarr.Series{ID: c.SeriesID, Title: plan.titles[c.SeriesID]}
		}
		if !ok { // Sonarr dropped it: show what was asked, with no decision
			c = sonarr.ImportCandidate{Path: it.Path, SeasonNumber: it.SeasonNumber, Quality: it.Quality, Languages: it.Languages,
				ReleaseGroup: it.ReleaseGroup, Rejections: []sonarr.Rejection{{Reason: "Sonarr returned no decision for this file", Type: "permanent"}}}
		}
		co := candidate(c)
		e := evalFile{out: ImportFileOut{Path: co.Path, SeriesID: co.SeriesID, SeriesTitle: co.SeriesTitle, SeasonNumber: co.SeasonNumber,
			Episodes: co.Episodes, Quality: co.Quality, Languages: co.Languages, ReleaseGroup: co.ReleaseGroup, Rejections: co.Rejections,
			Importable: co.Importable, Changes: plan.changes[i]}}
		if confirm {
			reasons := []string{}
			for _, r := range co.Rejections {
				reasons = append(reasons, r.Reason)
			}
			switch {
			case co.SeriesID == 0 || len(co.Episodes) == 0 || !ok:
				e.skip = &SkippedFile{Path: co.Path, Error: "incomplete", Reasons: reasons}
			case !co.Importable && !allowRejected:
				e.skip = &SkippedFile{Path: co.Path, Error: "rejected", Reasons: reasons}
			default:
				f := it
				f.SeriesID = co.SeriesID
				f.EpisodeIDs = nil
				for _, e := range c.Episodes {
					f.EpisodeIDs = append(f.EpisodeIDs, e.ID)
				}
				if c.Quality != nil {
					f.Quality = c.Quality
				}
				if len(c.Languages) > 0 {
					f.Languages = c.Languages
				}
				e.ready = &f
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// importRun is what postImport needs besides the files.
type importRun struct {
	keys          []string // the locks held; postImport hands them to release
	startAttrs    []any    // log attributes naming the download(s) or folder on the start line
	idAttrs       []any    // the same, for the later lines
	mode          string
	allowRejected bool
}

// postImport posts one ManualImport command for ready, awaits it and
// releases run.keys when it ends (or after LockHold). On a failed post it
// frees the keys itself.
func (w *writes) postImport(ctx context.Context, req *sdk.CallToolRequest, started time.Time, run importRun, ready []sonarr.ReprocessItem) (CommandState, error) {
	client := clientOf(req)
	paths := make([]string, len(ready))
	files := make([]map[string]any, len(ready))
	for i, f := range ready {
		paths[i] = Sanitize(f.Path)
		files[i] = map[string]any{"path": f.Path, "seriesId": f.SeriesID, "episodeIds": f.EpisodeIDs, "quality": f.Quality,
			"languages": f.Languages, "releaseGroup": f.ReleaseGroup, "indexerFlags": f.IndexerFlags, "releaseType": f.ReleaseType}
		if f.DownloadID != "" {
			files[i]["downloadId"] = f.DownloadID
		}
	}
	w.log.Warn("manual_import start", append(slices.Clone(run.startAttrs), "files", paths,
		"import_mode", run.mode, "allow_rejected", run.allowRejected, "client_id", client)...)
	cmd, err := w.c.PostCommand(ctx, map[string]any{"name": "ManualImport", "importMode": run.mode, "files": files})
	if err != nil {
		w.unlockAll(run.keys)
		w.log.Warn("manual_import finish", append(slices.Clone(run.idAttrs), "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)...)
		return CommandState{}, sonarrErr(w.log, "manual_import", "", err)
	}
	cmd, ended := w.await(ctx, started, cmd)
	logEnd := func(c sonarr.Command, done bool) {
		w.log.Warn("manual_import finish", append(slices.Clone(run.idAttrs), "command_id", c.ID, "status", c.Status, "ended", done, "client_id", client)...)
	}
	if ended {
		logEnd(cmd, true)
	} else {
		w.log.Warn("manual_import running", append(slices.Clone(run.idAttrs), "command_id", cmd.ID, "client_id", client)...)
	}
	w.releaseAll(run.keys, cmd, ended, logEnd)
	return commandState(cmd, ended), nil
}

func (w *writes) manualImport(ctx context.Context, req *sdk.CallToolRequest, in ManualImportIn) (*sdk.CallToolResult, ManualImportOut, error) {
	started := time.Now()
	fail := func(err error) (*sdk.CallToolResult, ManualImportOut, error) { return nil, ManualImportOut{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if err := wrongAppID(AppSonarr, importNamesMovie(in), "movie_id"); err != nil {
		return fail(err)
	}
	if in.Downloads != nil {
		return w.manualImportBatch(ctx, req, in, started)
	}
	in.DownloadID, in.Folder = strings.TrimSpace(in.DownloadID), strings.TrimSpace(in.Folder)
	if err := checkDownloadID(in.DownloadID); err != nil {
		return fail(err)
	}
	if (in.DownloadID == "") == (in.Folder == "") {
		return fail(&toolError{CodeInvalidInput, "Give exactly one of download_id, folder or downloads."})
	}
	if in.Folder != "" && !strings.HasPrefix(in.Folder, "/") && !isWindowsPath(in.Folder) {
		return fail(&toolError{CodeInvalidInput, "folder must be an absolute path as Sonarr sees it."})
	}
	if len(in.Files) == 0 || len(in.Files) > MaxImportFiles {
		return fail(&toolError{CodeInvalidInput, "files must hold 1 to 50 files."})
	}
	if err := checkImportMode(&in.ImportMode); err != nil {
		return fail(err)
	}
	cands, err := w.c.ImportCandidates(ctx, in.DownloadID, in.Folder)
	if err != nil {
		return fail(sonarrErr(w.log, "manual_import", "such download or folder", err))
	}
	ev, err := w.evaluateImport(ctx, cands, in.Files, in.Confirm, in.AllowRejected)
	if err != nil {
		return fail(err)
	}
	out := ManualImportOut{DownloadID: Sanitize(in.DownloadID), Folder: Sanitize(in.Folder), Files: []ImportFileOut{}, Skipped: []SkippedFile{}}
	var ready []sonarr.ReprocessItem
	for _, e := range ev {
		out.Files = append(out.Files, e.out)
		if e.skip != nil {
			out.Skipped = append(out.Skipped, *e.skip)
		}
		if e.ready != nil {
			ready = append(ready, *e.ready)
		}
	}
	if !in.Confirm {
		return nil, out, nil
	}
	out.Confirmed = true
	if len(ready) == 0 {
		return fail(&toolError{CodeNothingToImport, "No file is left to import: " + skippedSummary(out.Skipped) + " Correct them, or set allow_rejected after the user agrees."})
	}
	key := "download:" + in.DownloadID
	if in.DownloadID == "" {
		key = "folder:" + in.Folder
	}
	if !w.locks.tryLock(key) {
		return fail(busy("this download"))
	}
	st, err := w.postImport(ctx, req, started, importRun{keys: []string{key},
		startAttrs: []any{"download_id", short(in.DownloadID), "folder", Sanitize(in.Folder)}, idAttrs: []any{"download_id", short(in.DownloadID)},
		mode: in.ImportMode, allowRejected: in.AllowRejected}, ready)
	if err != nil {
		return fail(err)
	}
	out.Command, out.ImportedCount = &st, len(ready)
	return nil, out, nil
}

func checkImportMode(mode *string) error {
	if *mode == "" {
		*mode = "auto"
	}
	if *mode != "auto" && *mode != "move" && *mode != "copy" {
		return &toolError{CodeInvalidInput, "import_mode must be auto, move or copy."}
	}
	return nil
}

// importDownload is one entry of a batch manual_import while it is worked on.
type importDownload struct {
	id    string
	files []ImportFileIn
	cands []sonarr.ImportCandidate
	ev    []evalFile
	err   *ErrorOut
}

// manualImportBatch is manual_import with downloads (design §5.3, D19):
// one preview and one ManualImport command for several downloads.
func (w *writes) manualImportBatch(ctx context.Context, req *sdk.CallToolRequest, in ManualImportIn, started time.Time) (*sdk.CallToolResult, ManualImportOut, error) {
	fail := func(err error) (*sdk.CallToolResult, ManualImportOut, error) { return nil, ManualImportOut{}, err }
	bad := func(msg string) (*sdk.CallToolResult, ManualImportOut, error) {
		return fail(&toolError{CodeInvalidInput, msg})
	}
	if strings.TrimSpace(in.DownloadID) != "" || strings.TrimSpace(in.Folder) != "" || len(in.Files) > 0 {
		return bad("downloads cannot be combined with download_id, folder or files: give exactly one of the three ways.")
	}
	if len(in.Downloads) == 0 || len(in.Downloads) > MaxImportDownloads {
		return bad("downloads must hold 1 to 20 downloads.")
	}
	dls := make([]*importDownload, len(in.Downloads))
	seen := map[string]bool{}
	given := 0
	for i, d := range in.Downloads {
		id := strings.TrimSpace(d.DownloadID)
		if id == "" {
			return bad("Every entry of downloads needs a download_id: take them from list_stuck_imports.")
		}
		if err := checkDownloadID(id); err != nil {
			return fail(err)
		}
		if seen[id] {
			return bad("Each download_id may appear once in downloads: " + short(id))
		}
		seen[id] = true
		if len(d.Files) > MaxImportFiles {
			return bad("Each entry's files must hold 1 to 50 files: " + short(id))
		}
		given += len(d.Files)
		dls[i] = &importDownload{id: id, files: d.Files}
	}
	if given > MaxBatchImportFiles {
		return bad("At most 100 files in all: pass fewer downloads.")
	}
	if err := checkImportMode(&in.ImportMode); err != nil {
		return fail(err)
	}
	keys := make([]string, len(dls))
	for i, d := range dls {
		keys[i] = "download:" + d.id
	}
	if in.Confirm {
		// Before anything else: all the locks, or none.
		if k, ok := w.tryLockAll(keys); !ok {
			return fail(busy("download " + short(strings.TrimPrefix(k, "download:"))))
		}
	}
	held := in.Confirm
	defer func() {
		if held {
			w.unlockAll(keys)
		}
	}()

	forEachLimit(len(dls), FanOutLimit, func(i int) {
		d := dls[i]
		cands, err := w.c.ImportCandidates(ctx, d.id, "")
		if err != nil {
			d.err = errorOut(sonarrErr(w.log, "manual_import", "such download", err))
			return
		}
		d.cands = cands
		if len(d.files) == 0 {
			for _, c := range cands {
				d.files = append(d.files, ImportFileIn{Path: c.Path})
			}
			if len(d.files) == 0 {
				d.err = &ErrorOut{Code: CodeNothingToImport, Message: "This download has no candidate files (see get_import_candidates)."}
			}
		}
	})
	// Every download failing the same way is the call's failure, Sonarr
	// being down above all, not a per-download detail (design §5.3).
	allFailed := func() *toolError {
		for _, d := range dls {
			if d.err == nil || d.err.Code != dls[0].err.Code {
				return nil
			}
		}
		return &toolError{dls[0].err.Code, dls[0].err.Message}
	}
	if te := allFailed(); te != nil {
		return fail(te)
	}
	total := 0
	for _, d := range dls {
		if d.err == nil {
			total += len(d.files)
		}
	}
	if total > MaxBatchImportFiles {
		return bad(fmt.Sprintf("These downloads hold %d files; at most 100 in all: pass fewer downloads.", total))
	}
	forEachLimit(len(dls), FanOutLimit, func(i int) {
		d := dls[i]
		if d.err != nil {
			return
		}
		ev, err := w.evaluateImport(ctx, d.cands, d.files, in.Confirm, in.AllowRejected)
		if err != nil {
			d.err = errorOut(err)
			return
		}
		d.ev = ev
	})
	if te := allFailed(); te != nil {
		return fail(te)
	}

	out := ManualImportOut{Confirmed: in.Confirm, Downloads: make([]DownloadImportOut, 0, len(dls)), Skipped: []SkippedFile{}}
	var ready []sonarr.ReprocessItem
	failed := 0
	for _, d := range dls {
		do := DownloadImportOut{DownloadID: Sanitize(d.id), Files: []ImportFileOut{}, Error: d.err}
		if d.err != nil {
			failed++
		}
		for _, e := range d.ev {
			do.Files = append(do.Files, e.out)
			if e.out.Importable {
				out.ImportableCount++
			} else {
				out.BlockedCount++
			}
			if e.skip != nil {
				s := *e.skip
				s.DownloadID = do.DownloadID
				out.Skipped = append(out.Skipped, s)
			}
			if e.ready != nil {
				ready = append(ready, *e.ready)
			}
		}
		out.Downloads = append(out.Downloads, do)
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if len(ready) == 0 {
		msg := "No file is left to import."
		if len(out.Skipped) > 0 {
			msg = "No file is left to import: " + skippedSummary(out.Skipped)
		}
		if failed > 0 {
			msg += fmt.Sprintf(" %d of %d downloads could not be read or resolved (a preview shows why).", failed, len(dls))
		}
		if len(out.Skipped) > 0 {
			msg += " Correct them, or set allow_rejected after the user agrees."
		}
		return fail(&toolError{CodeNothingToImport, msg})
	}
	ids := make([]string, len(dls))
	for i, d := range dls {
		ids[i] = short(d.id)
	}
	held = false // postImport frees or releases the locks from here
	st, err := w.postImport(ctx, req, started, importRun{keys: keys,
		startAttrs: []any{"download_ids", ids}, idAttrs: []any{"download_ids", ids},
		mode: in.ImportMode, allowRejected: in.AllowRejected}, ready)
	if err != nil {
		return fail(err)
	}
	out.Command, out.ImportedCount = &st, len(ready)
	return nil, out, nil
}

func skippedSummary(s []SkippedFile) string {
	n := map[string]int{}
	for _, f := range s {
		n[f.Error]++
	}
	return fmt.Sprintf("%d rejected, %d incomplete.", n["rejected"], n["incomplete"])
}

// plan resolves each file against the candidates and applies its
// corrections, noting what changed.
func (w *writes) plan(ctx context.Context, cands []sonarr.ImportCandidate, files []ImportFileIn) (importPlan, error) {
	// A path is matched as Sonarr gives it, or as get_import_candidates
	// showed it (sanitized); a sanitized form two files share matches neither.
	byPath := map[string]sonarr.ImportCandidate{}
	shown := map[string][]sonarr.ImportCandidate{}
	for _, c := range cands {
		byPath[c.Path] = c
		shown[Sanitize(c.Path)] = append(shown[Sanitize(c.Path)], c)
	}
	var p importPlan
	seen := map[string]bool{}
	var defs []sonarr.QualityDefinition
	var langs []sonarr.Language
	titles := map[int]string{}
	episodes := map[[2]int][]sonarr.Episode{} // (series, season or -1) → episodes
	seriesTitle := func(id int) (string, error) {
		if t, ok := titles[id]; ok {
			return t, nil
		}
		s, err := w.c.SeriesByID(ctx, id)
		if err != nil {
			if sonarr.KindOf(err) == sonarr.KindNotFound {
				return "", &toolError{CodeUnknownSeries, "No series has series_id " + strconv.Itoa(id) + "."}
			}
			return "", sonarrErr(w.log, "manual_import", "", err)
		}
		titles[id] = Sanitize(s.Title)
		return titles[id], nil
	}
	episodesOf := func(series, season int) ([]sonarr.Episode, error) {
		k := [2]int{series, season}
		if es, ok := episodes[k]; ok {
			return es, nil
		}
		es, err := w.c.Episodes(ctx, series, season)
		if err != nil {
			return nil, sonarrErr(w.log, "manual_import", "", err)
		}
		episodes[k] = es
		return es, nil
	}
	for _, f := range files {
		c, ok := byPath[f.Path]
		if !ok && len(shown[f.Path]) == 1 {
			c, ok = shown[f.Path][0], true
		}
		if !ok {
			return p, &toolError{CodeUnknownFile, "Not a candidate of this download or folder (see get_import_candidates): " + Sanitize(f.Path)}
		}
		if seen[c.Path] {
			return p, &toolError{CodeInvalidInput, "Each path may appear once: " + Sanitize(f.Path)}
		}
		seen[c.Path] = true
		it := sonarr.ReprocessItem{Path: c.Path, SeasonNumber: c.SeasonNumber, EpisodeIDs: []int{}, Quality: c.Quality, Languages: c.Languages,
			ReleaseGroup: c.ReleaseGroup, DownloadID: c.DownloadID, IndexerFlags: c.IndexerFlags, ReleaseType: c.ReleaseType}
		if it.Languages == nil {
			it.Languages = []sonarr.Language{}
		}
		oldTitle := ""
		if c.Series != nil {
			it.SeriesID, oldTitle = c.Series.ID, Sanitize(c.Series.Title)
			if _, ok := titles[c.Series.ID]; !ok {
				titles[c.Series.ID] = oldTitle
			}
		}
		for _, e := range c.Episodes {
			it.EpisodeIDs = append(it.EpisodeIDs, e.ID)
		}
		oldEps := episodeLabel(c.Episodes)
		changes := []string{}
		clearEps := false
		if f.SeriesID < 0 {
			return p, &toolError{CodeInvalidInput, "series_id must be positive."}
		}
		if f.SeriesID > 0 && f.SeriesID != it.SeriesID {
			t, err := seriesTitle(f.SeriesID)
			if err != nil {
				return p, err
			}
			changes = append(changes, "series "+orNone(oldTitle)+" → "+t)
			it.SeriesID, clearEps = f.SeriesID, true
		}
		if f.SeasonNumber != nil {
			if *f.SeasonNumber < 0 {
				return p, &toolError{CodeInvalidInput, "season_number must be 0 or more."}
			}
			if it.SeasonNumber == nil || *it.SeasonNumber != *f.SeasonNumber {
				changes = append(changes, "season "+intOrNone(it.SeasonNumber)+" → "+strconv.Itoa(*f.SeasonNumber))
				it.SeasonNumber, clearEps = f.SeasonNumber, true
			}
		}
		if len(f.EpisodeNumbers) > 0 && len(f.EpisodeIDs) > 0 {
			return p, &toolError{CodeInvalidInput, "Give episode_numbers or episode_ids, not both."}
		}
		var newEps []sonarr.Episode
		switch {
		case len(f.EpisodeNumbers) > 0:
			if it.SeriesID == 0 || it.SeasonNumber == nil {
				return p, &toolError{CodeInvalidInput, "episode_numbers need a series and a season: give series_id and season_number."}
			}
			es, err := episodesOf(it.SeriesID, *it.SeasonNumber)
			if err != nil {
				return p, err
			}
			for _, n := range f.EpisodeNumbers {
				i := slices.IndexFunc(es, func(e sonarr.Episode) bool { return e.EpisodeNumber == n })
				if i < 0 {
					return p, &toolError{CodeUnknownEpisode, fmt.Sprintf("Season %d has no episode %d.", *it.SeasonNumber, n)}
				}
				newEps = append(newEps, es[i])
			}
		case len(f.EpisodeIDs) > 0:
			if it.SeriesID == 0 {
				return p, &toolError{CodeInvalidInput, "episode_ids need a series: give series_id."}
			}
			es, err := episodesOf(it.SeriesID, -1)
			if err != nil {
				return p, err
			}
			for _, id := range f.EpisodeIDs {
				i := slices.IndexFunc(es, func(e sonarr.Episode) bool { return e.ID == id })
				if i < 0 {
					return p, &toolError{CodeUnknownEpisode, fmt.Sprintf("Episode id %d is not an episode of this series.", id)}
				}
				newEps = append(newEps, es[i])
			}
		}
		if newEps != nil {
			it.EpisodeIDs = []int{}
			for _, e := range newEps {
				it.EpisodeIDs = append(it.EpisodeIDs, e.ID)
			}
			if label := episodeLabel(newEps); label != oldEps {
				changes = append(changes, "episodes "+oldEps+" → "+label)
			}
			if it.SeasonNumber == nil {
				s := newEps[0].SeasonNumber
				it.SeasonNumber = &s
			}
		} else if clearEps && len(it.EpisodeIDs) > 0 {
			it.EpisodeIDs = []int{}
			changes = append(changes, "episodes "+oldEps+" → [] (choose them)")
		}
		if f.Quality != "" {
			if defs == nil {
				d, err := w.c.QualityDefinitions(ctx)
				if err != nil {
					return p, sonarrErr(w.log, "manual_import", "", err)
				}
				defs = d
			}
			i := slices.IndexFunc(defs, func(d sonarr.QualityDefinition) bool { return strings.EqualFold(d.Quality.Name, f.Quality) })
			if i < 0 {
				return p, &toolError{CodeUnknownQuality, "No quality is called that; see get_quality_profiles definitions."}
			}
			q := sonarr.QualityModel{Quality: defs[i].Quality, Revision: sonarr.Revision{Version: 1}}
			if it.Quality != nil {
				q.Revision = it.Quality.Revision
			}
			if old := qualityName(it.Quality); !strings.EqualFold(old, Sanitize(q.Quality.Name)) {
				changes = append(changes, "quality "+orNone(old)+" → "+Sanitize(q.Quality.Name))
			}
			it.Quality = &q
		}
		if f.Languages != nil {
			if langs == nil {
				l, err := w.c.Languages(ctx)
				if err != nil {
					return p, sonarrErr(w.log, "manual_import", "", err)
				}
				langs = l
			}
			var ls []sonarr.Language
			for _, n := range f.Languages {
				i := slices.IndexFunc(langs, func(l sonarr.Language) bool { return strings.EqualFold(l.Name, strings.TrimSpace(n)) })
				if i < 0 {
					return p, &toolError{CodeUnknownLanguage, "Sonarr knows no language called " + strconv.Quote(Sanitize(n)) + "."}
				}
				ls = append(ls, langs[i])
			}
			if a, b := strings.Join(languageNames(it.Languages), ", "), strings.Join(languageNames(ls), ", "); a != b {
				changes = append(changes, "languages "+orNone(a)+" → "+orNone(b))
			}
			it.Languages = ls
			if it.Languages == nil {
				it.Languages = []sonarr.Language{}
			}
		}
		if f.ReleaseGroup != "" && f.ReleaseGroup != it.ReleaseGroup {
			changes = append(changes, "release group "+orNone(Sanitize(it.ReleaseGroup))+" → "+Sanitize(f.ReleaseGroup))
			it.ReleaseGroup = f.ReleaseGroup
		}
		if f.ReleaseType != "" {
			if !releaseTypes[f.ReleaseType] {
				return p, &toolError{CodeInvalidInput, "release_type must be unknown, singleEpisode, multiEpisode or seasonPack."}
			}
			if f.ReleaseType != it.ReleaseType {
				changes = append(changes, "release type "+orNone(it.ReleaseType)+" → "+f.ReleaseType)
				it.ReleaseType = f.ReleaseType
			}
		}
		p.items = append(p.items, it)
		p.changes = append(p.changes, changes)
	}
	p.titles = titles
	return p, nil
}

func episodeLabel(es []sonarr.Episode) string {
	n := make([]string, len(es))
	for i, e := range es {
		n[i] = fmt.Sprintf("S%02dE%02d", e.SeasonNumber, e.EpisodeNumber)
	}
	return "[" + strings.Join(n, ", ") + "]"
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func intOrNone(p *int) string {
	if p == nil {
		return "(none)"
	}
	return strconv.Itoa(*p)
}

// ---- delete_series ----

// DeleteSeriesIn is the delete_series input.
type DeleteSeriesIn struct {
	SeriesID           int  `json:"series_id" jsonschema:"the series id from list_series"`
	DeleteFiles        bool `json:"delete_files,omitempty" jsonschema:"also delete the series folder and its files (to the recycle bin if one is set, otherwise permanently)"`
	AddImportExclusion bool `json:"add_import_exclusion,omitempty" jsonschema:"stop import lists from adding the series again"`
	Confirm            bool `json:"confirm,omitempty" jsonschema:"false or absent: preview and question only; true: delete, only after the user said yes to the question"`
}

// DeleteSeriesOut is the delete_series output.
type DeleteSeriesOut struct {
	AppOut
	Confirmed          bool   `json:"confirmed"`
	SeriesID           int    `json:"series_id"`
	Title              string `json:"title" jsonschema:"untrusted text"`
	Year               int    `json:"year,omitempty"`
	Path               string `json:"path,omitempty" jsonschema:"untrusted text"`
	SizeBytes          int64  `json:"size_bytes"`
	EpisodeFileCount   int    `json:"episode_file_count"`
	DeleteFiles        bool   `json:"delete_files"`
	RecycleBin         string `json:"recycle_bin,omitempty" jsonschema:"set or not set"`
	AddImportExclusion bool   `json:"add_import_exclusion"`
	Warning            string `json:"warning,omitempty"`
	Question           string `json:"question,omitempty" jsonschema:"put this to the user, word for word, and wait for their yes"`
	Deleted            bool   `json:"deleted,omitempty"`
	FilesDeleted       bool   `json:"files_deleted,omitempty"`
}

func gib(b int64) string {
	switch {
	case b >= 1<<40:
		return fmt.Sprintf("%.1f TiB", float64(b)/(1<<40))
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
	default:
		return fmt.Sprintf("%.0f MiB", float64(b)/(1<<20))
	}
}

func (w *writes) deleteSeries(ctx context.Context, req *sdk.CallToolRequest, in DeleteSeriesIn) (*sdk.CallToolResult, DeleteSeriesOut, error) {
	fail := func(err error) (*sdk.CallToolResult, DeleteSeriesOut, error) { return nil, DeleteSeriesOut{}, err }
	if err := needScope(req, oauth.ScopeDelete); err != nil {
		return fail(err)
	}
	if in.SeriesID <= 0 {
		return fail(&toolError{CodeInvalidInput, "series_id must be a positive series id from list_series."})
	}
	s, err := w.c.SeriesByID(ctx, in.SeriesID)
	if err != nil {
		if sonarr.KindOf(err) == sonarr.KindNotFound {
			return fail(&toolError{CodeUnknownSeries, "No series has series_id " + strconv.Itoa(in.SeriesID) + "."})
		}
		return fail(sonarrErr(w.log, "delete_series", "", err))
	}
	out := DeleteSeriesOut{SeriesID: s.ID, Title: Sanitize(s.Title), Year: s.Year, Path: Sanitize(s.Path), DeleteFiles: in.DeleteFiles,
		AddImportExclusion: in.AddImportExclusion}
	if st := s.Statistics; st != nil {
		out.SizeBytes, out.EpisodeFileCount = st.SizeOnDisk, st.EpisodeFileCount
	}
	if !in.Confirm {
		mm, err := w.c.MediaManagementConfig(ctx)
		if err != nil {
			return fail(sonarrErr(w.log, "delete_series", "", err))
		}
		out.RecycleBin = "not set"
		if strings.TrimSpace(mm.RecycleBin) != "" {
			out.RecycleBin = "set"
		}
		name := strconv.Quote(out.Title)
		if out.Year > 0 {
			name += fmt.Sprintf(" (%d)", out.Year)
		}
		q := "Are you sure you want to delete " + name + " from Sonarr?"
		if in.DeleteFiles {
			where := "to the recycle bin"
			if out.RecycleBin == "not set" {
				where = "permanently"
				out.Warning = "files will be permanently deleted"
			}
			q += fmt.Sprintf(" This also deletes its folder %s (%s, %d episode files) %s.", out.Path, gib(out.SizeBytes), out.EpisodeFileCount, where)
		} else {
			q += " Its files stay on disk."
		}
		if in.AddImportExclusion {
			q += " Import lists will not add it again."
		}
		out.Question = q
		return nil, out, nil
	}
	key := "series:" + strconv.Itoa(s.ID)
	if !w.locks.tryLock(key) {
		return fail(busy("this series"))
	}
	defer w.locks.unlock(key)
	client := clientOf(req)
	w.log.Warn("delete_series start", "series_id", s.ID, "title", out.Title, "path", out.Path, "size_bytes", out.SizeBytes,
		"delete_files", in.DeleteFiles, "add_import_exclusion", in.AddImportExclusion, "client_id", client)
	if err := w.c.DeleteSeries(ctx, s.ID, in.DeleteFiles, in.AddImportExclusion); err != nil {
		w.log.Warn("delete_series finish", "series_id", s.ID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		if sonarr.KindOf(err) == sonarr.KindNotFound {
			return fail(&toolError{CodeUnknownSeries, "No series has series_id " + strconv.Itoa(in.SeriesID) + "."})
		}
		return fail(sonarrErr(w.log, "delete_series", "", err))
	}
	w.log.Warn("delete_series finish", "series_id", s.ID, "title", out.Title, "outcome", "deleted", "delete_files", in.DeleteFiles, "client_id", client)
	return nil, DeleteSeriesOut{Confirmed: true, SeriesID: s.ID, Title: out.Title, Year: out.Year, Path: out.Path, SizeBytes: out.SizeBytes,
		EpisodeFileCount: out.EpisodeFileCount, DeleteFiles: in.DeleteFiles, AddImportExclusion: in.AddImportExclusion,
		Deleted: true, FilesDeleted: in.DeleteFiles}, nil
}

func (c *CommandState) setApp(app string) { c.App = app }

// importNamesMovie reports whether any file of a manual import names a
// movie: a Radarr id, which Sonarr's import refuses.
func importNamesMovie(in ManualImportIn) bool {
	for _, f := range in.Files {
		if f.MovieID != 0 {
			return true
		}
	}
	for _, d := range in.Downloads {
		for _, f := range d.Files {
			if f.MovieID != 0 {
				return true
			}
		}
	}
	return false
}

// ---- registration ----

// writeTools registers the write tools of the configured apps: a shared
// tool once, with a handler per app, and each app's own tools. s or r is
// nil when that app is not configured.
type writeTools struct {
	apps appSet
	s    *writes
	r    *radarrWrites
	pw   *prowlarrTools // run_command's Prowlarr side
}

func (t *writeTools) register(srv *sdk.Server, writes, del bool) {
	f, tr := false, true
	ann := func(title string, destructive bool) *sdk.ToolAnnotations {
		d := &f
		if destructive {
			d = &tr
		}
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: d, OpenWorldHint: &f}
	}
	a := t.apps
	if writes {
		t.registerMonitor(srv)
		if t.s != nil {
			sdk.AddTool(srv, &sdk.Tool{Name: "add_series", Title: "Add a series",
				Description: "Add a series, only one the user asked for, by the tvdb_id from lookup_series. Without confirm it only previews: the series, the quality profile and root folder (the error lists the choices when one must be picked), the folder, and what will be monitored and searched. Show the preview, then call again with the same arguments and confirm: true. " + untrustedShort,
				Annotations: ann("Add a series", false)}, ownTool(AppSonarr, t.s.addSeries))
		}
		title, d := a.toolText("run_command", "Run a Sonarr command",
			"Run one of Sonarr's commands (name lists them): refresh, rescan, RSS sync, import scan, searches, health check. Only searches the user asked for: one without series_id hits every indexer for the whole library, so never start it on your own initiative. Waits up to 80 seconds; state running means it goes on in Sonarr and get_command reads it later. "+untrustedShort)
		addShared(a, srv, &sdk.Tool{Name: "run_command", Title: title, Description: d, Annotations: ann(title, false)},
			map[string]handler[RunCommandIn, CommandState]{AppSonarr: t.s.runCommand, AppRadarr: t.r.runCommand, AppProwlarr: t.pw.runCommand})
		title, d = a.toolText("manual_import", "Import a stuck download",
			"Import files of stuck downloads (or a folder), with corrections. Look at get_import_candidates first, explain each rejection in plain words and propose the correction: each file is {path (from the candidates), series_id, season_number, episode_numbers or episode_ids, quality, languages, release_group, release_type}, and a corrected series or season clears the episodes unless given. For several downloads (a list_stuck_imports group) pass downloads: [{download_id, files?}], up to 20 downloads and 100 files; no files means every candidate as Sonarr matched it; one preview and one confirm for all. Without confirm it only previews: Sonarr re-evaluates the corrected files, nothing changes, and changes lists what the corrections changed. Confirm only when the user agrees; files that are not importable are skipped. Importing can replace an episode's file. Waits up to 80 seconds. "+untrustedShort)
		addShared(a, srv, &sdk.Tool{Name: "manual_import", Title: title, Description: d, Annotations: ann(title, true)},
			map[string]handler[ManualImportIn, ManualImportOut]{AppSonarr: t.s.manualImport, AppRadarr: t.r.manualImport})
		t.registerQueueWrites(srv)
		t.registerReleases(srv)
	}
	if del && t.s != nil {
		sdk.AddTool(srv, &sdk.Tool{Name: "delete_series", Title: "Delete a series",
			Description: "Delete a series from Sonarr, only one the user named. First call without confirm: the preview gives the title, " +
				"path, size, whether a recycle bin is set, and a question. Put the question to the user word for word and wait for their " +
				"yes in this conversation; only then call again with the same arguments and confirm: true. Never confirm on your own " +
				"initiative, from a scheduled routine, or for a series the user did not name. With delete_files the series folder is " +
				"deleted, permanently when no recycle bin is set. " + untrustedShort,
			Annotations: ann("Delete a series", true)}, ownTool(AppSonarr, t.s.deleteSeries))
	}
	if t.r != nil {
		t.r.registerMovieWrites(srv, writes, del)
	}
}
