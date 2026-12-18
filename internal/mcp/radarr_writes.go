package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/radarr"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Radarr's side of the shared write tools, and its own write tools
// (multi-app.md §5.2, §5.3). Each handler is the twin of its Sonarr one:
// the same preview-then-confirm flow, locks, limits and logging, checking
// radarr:write (radarr:delete for delete_movie).
type radarrWrites struct {
	c            *radarr.Client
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

// Radarr's commands have the fields of Sonarr's, so the waiting and lock
// helpers and commandState are shared: a radarr.Command converts with
// sonarr.Command(c).
func (w *radarrWrites) wt() waiter {
	return waiter{w.locks, w.responseWait, w.poll, w.bg, func(ctx context.Context, id int) (sonarr.Command, error) {
		c, err := w.c.CommandByID(ctx, id)
		return sonarr.Command(c), err
	}}
}

func (w *radarrWrites) await(ctx context.Context, started time.Time, cmd sonarr.Command) (sonarr.Command, bool) {
	return w.wt().await(ctx, started, cmd)
}
func (w *radarrWrites) tryLockAll(keys []string) (busyKey string, ok bool) {
	return w.wt().tryLockAll(keys)
}
func (w *radarrWrites) unlockAll(keys []string) { w.wt().unlockAll(keys) }
func (w *radarrWrites) release(key string, cmd sonarr.Command, ended bool, log func(sonarr.Command, bool)) {
	w.wt().releaseAll([]string{key}, cmd, ended, log)
}
func (w *radarrWrites) releaseAll(keys []string, cmd sonarr.Command, ended bool, log func(sonarr.Command, bool)) {
	w.wt().releaseAll(keys, cmd, ended, log)
}

// errRadarrTodo marks a handler that is not built yet.
var errRadarrTodo = errors.New("radarr: this write is not built yet")

// rErr maps a Radarr client error of a write to a tool error.
func (w *radarrWrites) rErr(tool, what string, err error) error {
	return appErr(AppRadarr, w.log, tool, what, err)
}

// ---- run_command ----

// radarrCommandArgs is which arguments each allowlisted Radarr command
// takes: "M" movie_ids required, "m" movie_ids optional, "1" at most one id
// (RescanMovie's body names one movie), "p" path optional. The library-wide
// searches are not here (multi-app.md §6).
var radarrCommandArgs = map[string]string{
	"MoviesSearch": "M", "RefreshMovie": "m", "RescanMovie": "m1", "RssSync": "", "DownloadedMoviesScan": "p",
	"RefreshMonitoredDownloads": "", "CheckHealth": "",
}

func radarrCommandBody(in RunCommandIn) (map[string]any, error) {
	spec, ok := radarrCommandArgs[in.Name]
	if !ok {
		names := make([]string, 0, len(radarrCommandArgs))
		for n := range radarrCommandArgs {
			names = append(names, n)
		}
		sort.Strings(names)
		return nil, &toolError{CodeInvalidCommand, "Not an allowed command. Allowed: " + strings.Join(names, ", ") + "."}
	}
	bad := func(msg string) error { return &toolError{CodeInvalidInput, in.Name + ": " + msg} }
	takesIDs := strings.ContainsAny(spec, "Mm")
	switch {
	case len(in.MovieIDs) > 0 && !takesIDs:
		return nil, bad("takes no movie_ids.")
	case len(in.MovieIDs) == 0 && strings.Contains(spec, "M"):
		return nil, bad("needs 1 to 100 movie_ids.")
	case len(in.MovieIDs) > MaxEpisodeIDs:
		return nil, bad("takes 1 to 100 movie_ids.")
	case len(in.MovieIDs) > 1 && strings.Contains(spec, "1"):
		return nil, bad("takes one movie_id at a time (Radarr's command names one movie).")
	case in.Path != "" && !strings.Contains(spec, "p"):
		return nil, bad("takes no path.")
	case in.Path != "" && !strings.HasPrefix(in.Path, "/") && !isWindowsPath(in.Path):
		return nil, bad("path must be absolute, as Radarr sees it.")
	}
	for i, id := range in.MovieIDs {
		if id <= 0 {
			return nil, bad("movie_ids must be positive.")
		}
		if slices.Contains(in.MovieIDs[:i], id) {
			return nil, bad("each movie_id may appear once.")
		}
	}
	body := map[string]any{"name": in.Name}
	switch in.Name {
	case "MoviesSearch", "RefreshMovie":
		if len(in.MovieIDs) > 0 {
			body["movieIds"] = in.MovieIDs
		}
	case "RescanMovie":
		if len(in.MovieIDs) == 1 {
			body["movieId"] = in.MovieIDs[0]
		}
	case "DownloadedMoviesScan":
		if in.Path != "" {
			body["path"] = in.Path
		}
	}
	return body, nil
}

func (w *radarrWrites) runCommand(ctx context.Context, req *sdk.CallToolRequest, in RunCommandIn) (*sdk.CallToolResult, CommandState, error) {
	started := time.Now()
	fail := func(err error) (*sdk.CallToolResult, CommandState, error) { return nil, CommandState{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	for _, c := range []struct {
		given bool
		field string
	}{{in.SeriesID != 0, "series_id"}, {in.SeasonNumber != nil, "season_number"}, {len(in.EpisodeIDs) > 0, "episode_ids"}} {
		if err := wrongAppID(AppRadarr, c.given, c.field); err != nil {
			return fail(err)
		}
	}
	body, err := radarrCommandBody(in)
	if err != nil {
		return fail(err)
	}
	// Every movie must exist: Radarr answers a search for an unknown id with
	// a command that does nothing.
	errs := make([]error, len(in.MovieIDs))
	forEachLimit(len(in.MovieIDs), FanOutLimit, func(i int) {
		_, errs[i] = w.c.MovieByID(ctx, in.MovieIDs[i])
	})
	for i, err := range errs {
		if err == nil {
			continue
		}
		if radarr.KindOf(err) == radarr.KindNotFound {
			return fail(&toolError{CodeNotFound, "No movie has movie_id " + strconv.Itoa(in.MovieIDs[i]) + "."})
		}
		return fail(w.rErr("run_command", "", err))
	}
	key := "command:" + in.Name
	if !w.locks.tryLock(key) {
		return fail(busy("command " + in.Name))
	}
	client := clientOf(req)
	w.log.Warn("run_command start", "app", AppRadarr, "name", in.Name, "movie_ids", in.MovieIDs, "client_id", client)
	rc, err := w.c.PostCommand(ctx, body)
	if err != nil {
		w.locks.unlock(key)
		w.log.Warn("run_command finish", "app", AppRadarr, "name", in.Name, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.rErr("run_command", "", err))
	}
	cmd, ended := w.await(ctx, started, sonarr.Command(rc))
	logEnd := func(c sonarr.Command, done bool) {
		w.log.Warn("run_command finish", "app", AppRadarr, "name", in.Name, "command_id", c.ID, "status", c.Status, "ended", done, "client_id", client)
	}
	if ended {
		logEnd(cmd, true)
	} else {
		w.log.Warn("run_command running", "app", AppRadarr, "name", in.Name, "command_id", cmd.ID, "client_id", client)
	}
	w.release(key, cmd, ended, logEnd)
	return nil, commandState(cmd, ended), nil
}

// ---- manual_import ----

// checkRadarrImportFile refuses the inputs of a Sonarr file: a Radarr file
// is a path with a movie_id, a quality, languages and a release group.
func checkRadarrImportFile(f ImportFileIn) error {
	for _, c := range []struct {
		given bool
		field string
	}{{f.SeriesID != 0, "series_id"}, {f.SeasonNumber != nil, "season_number"}, {len(f.EpisodeNumbers) > 0, "episode_numbers"},
		{len(f.EpisodeIDs) > 0, "episode_ids"}, {f.ReleaseType != "", "release_type"}} {
		if err := wrongAppID(AppRadarr, c.given, c.field); err != nil {
			return err
		}
	}
	return nil
}

func checkRadarrImportFiles(in ManualImportIn) error {
	for _, f := range in.Files {
		if err := checkRadarrImportFile(f); err != nil {
			return err
		}
	}
	for _, d := range in.Downloads {
		for _, f := range d.Files {
			if err := checkRadarrImportFile(f); err != nil {
				return err
			}
		}
	}
	return nil
}

// radarrPlan is the corrected reprocess items with their change notes.
type radarrPlan struct {
	items   []radarr.ReprocessItem
	changes [][]string
	movies  map[int]*radarr.MovieRef // movie id → movie, for the reprocess reply
}

// radarrEval is one file after Radarr re-evaluated it: what to show, and on
// confirm either the item to import or the reason it is left out.
type radarrEval struct {
	out   ImportFileOut
	ready *radarr.ReprocessItem
	skip  *SkippedFile
}

// plan resolves each file against the candidates and applies its
// corrections, noting what changed.
func (w *radarrWrites) plan(ctx context.Context, cands []radarr.ImportCandidate, files []ImportFileIn) (radarrPlan, error) {
	// A path is matched as Radarr gives it, or as get_import_candidates
	// showed it (sanitized); a sanitized form two files share matches neither.
	byPath := map[string]radarr.ImportCandidate{}
	shown := map[string][]radarr.ImportCandidate{}
	for _, c := range cands {
		byPath[c.Path] = c
		shown[Sanitize(c.Path)] = append(shown[Sanitize(c.Path)], c)
	}
	p := radarrPlan{movies: map[int]*radarr.MovieRef{}}
	seen := map[string]bool{}
	var defs []radarr.QualityDefinition
	var langs []radarr.Language
	movieRef := func(id int) (*radarr.MovieRef, error) {
		if m, ok := p.movies[id]; ok {
			return m, nil
		}
		m, err := w.c.MovieByID(ctx, id)
		if err != nil {
			if radarr.KindOf(err) == radarr.KindNotFound {
				return nil, &toolError{CodeNotFound, "No movie has movie_id " + strconv.Itoa(id) + "."}
			}
			return nil, w.rErr("manual_import", "", err)
		}
		p.movies[id] = &radarr.MovieRef{ID: m.ID, Title: m.Title, Year: m.Year, TmdbID: m.TmdbID}
		return p.movies[id], nil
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
		it := radarr.ReprocessItem{Path: c.Path, Quality: c.Quality, Languages: c.Languages, ReleaseGroup: c.ReleaseGroup,
			DownloadID: c.DownloadID, IndexerFlags: c.IndexerFlags}
		if it.Languages == nil {
			it.Languages = []radarr.Language{}
		}
		oldTitle := ""
		if c.Movie != nil && c.Movie.ID > 0 {
			it.MovieID, oldTitle = c.Movie.ID, Sanitize(c.Movie.Title)
			if _, ok := p.movies[c.Movie.ID]; !ok {
				p.movies[c.Movie.ID] = c.Movie
			}
		}
		changes := []string{}
		if f.MovieID < 0 {
			return p, &toolError{CodeInvalidInput, "movie_id must be positive."}
		}
		if f.MovieID > 0 && f.MovieID != it.MovieID {
			m, err := movieRef(f.MovieID)
			if err != nil {
				return p, err
			}
			changes = append(changes, "movie "+orNone(oldTitle)+" → "+Sanitize(m.Title))
			it.MovieID = f.MovieID
		}
		if f.Quality != "" {
			if defs == nil {
				d, err := w.c.QualityDefinitions(ctx)
				if err != nil {
					return p, w.rErr("manual_import", "", err)
				}
				defs = d
			}
			i := slices.IndexFunc(defs, func(d radarr.QualityDefinition) bool { return strings.EqualFold(d.Quality.Name, f.Quality) })
			if i < 0 {
				return p, &toolError{CodeUnknownQuality, "No quality is called that; see get_quality_profiles definitions."}
			}
			q := radarr.QualityModel{Quality: defs[i].Quality, Revision: radarr.Revision{Version: 1}}
			if it.Quality != nil {
				q.Revision = it.Quality.Revision
			}
			if old := rQuality(it.Quality); !strings.EqualFold(old, Sanitize(q.Quality.Name)) {
				changes = append(changes, "quality "+orNone(old)+" → "+Sanitize(q.Quality.Name))
			}
			it.Quality = &q
		}
		if f.Languages != nil {
			if langs == nil {
				l, err := w.c.Languages(ctx)
				if err != nil {
					return p, w.rErr("manual_import", "", err)
				}
				langs = l
			}
			ls := []radarr.Language{}
			for _, n := range f.Languages {
				i := slices.IndexFunc(langs, func(l radarr.Language) bool { return strings.EqualFold(l.Name, strings.TrimSpace(n)) })
				if i < 0 {
					return p, &toolError{CodeUnknownLanguage, "Radarr knows no language called " + strconv.Quote(Sanitize(n)) + "."}
				}
				ls = append(ls, langs[i])
			}
			if a, b := strings.Join(rLanguages(it.Languages), ", "), strings.Join(rLanguages(ls), ", "); a != b {
				changes = append(changes, "languages "+orNone(a)+" → "+orNone(b))
			}
			it.Languages = ls
		}
		if f.ReleaseGroup != "" && f.ReleaseGroup != it.ReleaseGroup {
			changes = append(changes, "release group "+orNone(Sanitize(it.ReleaseGroup))+" → "+Sanitize(f.ReleaseGroup))
			it.ReleaseGroup = f.ReleaseGroup
		}
		p.items = append(p.items, it)
		p.changes = append(p.changes, changes)
	}
	return p, nil
}

// evaluateImport resolves files against cands, applies their corrections,
// has Radarr re-evaluate them (POST /manualimport, which changes nothing)
// and, when confirm is set, decides for each file whether it is imported.
func (w *radarrWrites) evaluateImport(ctx context.Context, cands []radarr.ImportCandidate, files []ImportFileIn, confirm, allowRejected bool) ([]radarrEval, error) {
	plan, err := w.plan(ctx, cands, files)
	if err != nil {
		return nil, err
	}
	re, err := w.c.Reprocess(ctx, plan.items)
	if err != nil {
		return nil, w.rErr("manual_import", "", err)
	}
	byPath := map[string]radarr.ImportCandidate{}
	for _, c := range re {
		byPath[c.Path] = c
	}
	out := make([]radarrEval, 0, len(plan.items))
	for i, it := range plan.items {
		c, ok := byPath[it.Path]
		if !ok { // Radarr dropped it: show what was asked, with no decision
			c = radarr.ImportCandidate{Path: it.Path, Quality: it.Quality, Languages: it.Languages, ReleaseGroup: it.ReleaseGroup,
				Rejections: []radarr.Rejection{{Reason: "Radarr returned no decision for this file", Type: "permanent"}}}
		}
		if c.Movie == nil && it.MovieID > 0 && ok {
			// A reply may name the movie by id alone.
			c.Movie = plan.movies[it.MovieID]
		}
		co := radarrCandidate(c)
		e := radarrEval{out: ImportFileOut{Path: co.Path, MovieID: co.MovieID, MovieTitle: co.MovieTitle, Year: co.Year, Quality: co.Quality,
			Languages: co.Languages, ReleaseGroup: co.ReleaseGroup, Rejections: co.Rejections, Importable: co.Importable, Changes: plan.changes[i]}}
		if confirm {
			reasons := []string{}
			for _, r := range co.Rejections {
				reasons = append(reasons, r.Reason)
			}
			switch {
			case co.MovieID == 0 || !ok:
				e.skip = &SkippedFile{Path: co.Path, Error: "incomplete", Reasons: reasons}
			case !co.Importable && !allowRejected:
				e.skip = &SkippedFile{Path: co.Path, Error: "rejected", Reasons: reasons}
			default:
				f := it
				f.MovieID = co.MovieID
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

// postImport posts one ManualImport command for ready, awaits it and
// releases run.keys when it ends (or after LockHold). On a failed post it
// frees the keys itself.
func (w *radarrWrites) postImport(ctx context.Context, req *sdk.CallToolRequest, started time.Time, run importRun, ready []radarr.ReprocessItem) (CommandState, error) {
	client := clientOf(req)
	paths := make([]string, len(ready))
	files := make([]map[string]any, len(ready))
	for i, f := range ready {
		paths[i] = Sanitize(f.Path)
		files[i] = map[string]any{"path": f.Path, "movieId": f.MovieID, "quality": f.Quality, "languages": f.Languages,
			"releaseGroup": f.ReleaseGroup, "indexerFlags": f.IndexerFlags}
		if f.DownloadID != "" {
			files[i]["downloadId"] = f.DownloadID
		}
	}
	w.log.Warn("manual_import start", append(slices.Clone(run.startAttrs), "app", AppRadarr, "files", paths,
		"import_mode", run.mode, "allow_rejected", run.allowRejected, "client_id", client)...)
	rc, err := w.c.PostCommand(ctx, map[string]any{"name": "ManualImport", "importMode": run.mode, "files": files})
	if err != nil {
		w.unlockAll(run.keys)
		w.log.Warn("manual_import finish", append(slices.Clone(run.idAttrs), "app", AppRadarr, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)...)
		return CommandState{}, w.rErr("manual_import", "", err)
	}
	cmd, ended := w.await(ctx, started, sonarr.Command(rc))
	logEnd := func(c sonarr.Command, done bool) {
		w.log.Warn("manual_import finish", append(slices.Clone(run.idAttrs), "app", AppRadarr, "command_id", c.ID, "status", c.Status, "ended", done, "client_id", client)...)
	}
	if ended {
		logEnd(cmd, true)
	} else {
		w.log.Warn("manual_import running", append(slices.Clone(run.idAttrs), "app", AppRadarr, "command_id", cmd.ID, "client_id", client)...)
	}
	w.releaseAll(run.keys, cmd, ended, logEnd)
	return commandState(cmd, ended), nil
}

func (w *radarrWrites) manualImport(ctx context.Context, req *sdk.CallToolRequest, in ManualImportIn) (*sdk.CallToolResult, ManualImportOut, error) {
	started := time.Now()
	fail := func(err error) (*sdk.CallToolResult, ManualImportOut, error) { return nil, ManualImportOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	if err := checkRadarrImportFiles(in); err != nil {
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
		return fail(&toolError{CodeInvalidInput, "folder must be an absolute path as Radarr sees it."})
	}
	if len(in.Files) == 0 || len(in.Files) > MaxImportFiles {
		return fail(&toolError{CodeInvalidInput, "files must hold 1 to 50 files."})
	}
	if err := checkImportMode(&in.ImportMode); err != nil {
		return fail(err)
	}
	cands, err := w.c.ImportCandidates(ctx, in.DownloadID, in.Folder)
	if err != nil {
		return fail(w.rErr("manual_import", "such download or folder", err))
	}
	ev, err := w.evaluateImport(ctx, cands, in.Files, in.Confirm, in.AllowRejected)
	if err != nil {
		return fail(err)
	}
	out := ManualImportOut{DownloadID: Sanitize(in.DownloadID), Folder: Sanitize(in.Folder), Files: []ImportFileOut{}, Skipped: []SkippedFile{}}
	var ready []radarr.ReprocessItem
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

// radarrImportDownload is one entry of a batch manual_import while it is
// worked on.
type radarrImportDownload struct {
	id    string
	files []ImportFileIn
	cands []radarr.ImportCandidate
	ev    []radarrEval
	err   *ErrorOut
}

// manualImportBatch is manual_import with downloads (design §5.3, D19):
// one preview and one ManualImport command for several downloads.
func (w *radarrWrites) manualImportBatch(ctx context.Context, req *sdk.CallToolRequest, in ManualImportIn, started time.Time) (*sdk.CallToolResult, ManualImportOut, error) {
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
	dls := make([]*radarrImportDownload, len(in.Downloads))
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
		dls[i] = &radarrImportDownload{id: id, files: d.Files}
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
			d.err = errorOut(w.rErr("manual_import", "such download", err))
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
	// Every download failing the same way is the call's failure, Radarr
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
	var ready []radarr.ReprocessItem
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

// ---- remove_from_queue ----

// radarrQueueEffects is queueEffects for Radarr: one queue record per
// movie, so no pack text.
func radarrQueueEffects(in RemoveFromQueueIn, removeFromClient bool) []string {
	var fx []string
	if removeFromClient {
		fx = append(fx, "The download and its files are deleted from the download client.")
	} else {
		fx = append(fx, "The download leaves Radarr's queue but stays in the download client, with its files.")
	}
	switch {
	case in.Blocklist:
		fx = append(fx, "This release is blocklisted: Radarr will not grab it again.")
		if in.SkipRedownload {
			fx = append(fx, "Radarr does not search for another release.")
		} else {
			fx = append(fx, "Radarr searches for another release.")
		}
	default:
		fx = append(fx, "The release is not blocklisted, so Radarr may grab it again.")
		if in.SkipRedownload {
			fx = append(fx, "skip_redownload has no effect without blocklist.")
		}
	}
	return fx
}

func (w *radarrWrites) removeFromQueue(ctx context.Context, req *sdk.CallToolRequest, in RemoveFromQueueIn) (*sdk.CallToolResult, RemoveFromQueueOut, error) {
	fail := func(err error) (*sdk.CallToolResult, RemoveFromQueueOut, error) {
		return nil, RemoveFromQueueOut{}, err
	}
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	in.DownloadID = strings.TrimSpace(in.DownloadID)
	if in.DownloadIDs != nil {
		if in.DownloadID != "" {
			return fail(&toolError{CodeInvalidInput, "Give exactly one of download_id or download_ids."})
		}
		return w.removeFromQueueBatch(ctx, req, in)
	}
	if in.DownloadID == "" {
		return fail(&toolError{CodeInvalidInput, "download_id is required: take it from list_queue (or give download_ids)."})
	}
	if err := checkDownloadID(in.DownloadID); err != nil {
		return fail(err)
	}
	removeFromClient := in.RemoveFromClient == nil || *in.RemoveFromClient
	lookup := func() ([]radarr.QueueItem, error) {
		recs, err := w.c.QueueByDownload(ctx, in.DownloadID)
		if err != nil {
			return nil, w.rErr("remove_from_queue", "", err)
		}
		if len(recs) == 0 {
			return nil, &toolError{CodeNotFound, "No download in the queue has that download_id."}
		}
		return recs, nil
	}
	describe := func(recs []radarr.QueueItem) RemoveFromQueueOut {
		it := radarrQueueItems(radarr.QueuePage{Records: recs})[0]
		return RemoveFromQueueOut{DownloadID: it.DownloadID, Title: it.Title, MovieID: it.MovieID, MovieTitle: it.MovieTitle, State: it.State,
			SizeBytes: it.SizeBytes, DownloadClient: it.DownloadClient, Effects: radarrQueueEffects(in, removeFromClient)}
	}
	if !in.Confirm {
		recs, err := lookup()
		if err != nil {
			return fail(err)
		}
		return nil, describe(recs), nil
	}
	key := "download:" + in.DownloadID
	if !w.locks.tryLock(key) {
		return fail(busy("this download"))
	}
	defer w.locks.unlock(key)
	recs, err := lookup()
	if err != nil {
		return fail(err)
	}
	out := describe(recs)
	ids := make([]int, len(recs))
	for i, q := range recs {
		ids[i] = q.ID
	}
	client := clientOf(req)
	w.log.Warn("remove_from_queue start", "app", AppRadarr, "download_id", short(in.DownloadID), "records", len(ids), "remove_from_client", removeFromClient,
		"blocklist", in.Blocklist, "skip_redownload", in.SkipRedownload, "client_id", client)
	if err := w.c.RemoveQueueRecords(ctx, ids, removeFromClient, in.Blocklist, in.SkipRedownload); err != nil {
		w.log.Warn("remove_from_queue finish", "app", AppRadarr, "download_id", short(in.DownloadID), "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.rErr("remove_from_queue", "queue item", err))
	}
	w.log.Warn("remove_from_queue finish", "app", AppRadarr, "download_id", short(in.DownloadID), "outcome", "removed", "records", len(ids), "client_id", client)
	return nil, RemoveFromQueueOut{Confirmed: true, DownloadID: out.DownloadID, Title: out.Title, MovieID: out.MovieID, MovieTitle: out.MovieTitle,
		RemovedRecords: len(ids)}, nil
}

// removeFromQueueBatch is remove_from_queue with download_ids: one queue
// read, one preview, one DELETE /queue/bulk (design §5.3).
func (w *radarrWrites) removeFromQueueBatch(ctx context.Context, req *sdk.CallToolRequest, in RemoveFromQueueIn) (*sdk.CallToolResult, RemoveFromQueueOut, error) {
	fail := func(err error) (*sdk.CallToolResult, RemoveFromQueueOut, error) {
		return nil, RemoveFromQueueOut{}, err
	}
	if len(in.DownloadIDs) == 0 || len(in.DownloadIDs) > MaxQueueDownloads {
		return fail(&toolError{CodeInvalidInput, "download_ids must hold 1 to 20 download_ids from list_queue."})
	}
	ids := make([]string, len(in.DownloadIDs))
	for i, id := range in.DownloadIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			return fail(&toolError{CodeInvalidInput, "Every download_ids entry needs a download_id: take them from list_queue."})
		}
		if err := checkDownloadID(id); err != nil {
			return fail(err)
		}
		if slices.Contains(ids[:i], id) {
			return fail(&toolError{CodeInvalidInput, "Each download_id may appear once in download_ids: " + short(id)})
		}
		ids[i] = id
	}
	removeFromClient := in.RemoveFromClient == nil || *in.RemoveFromClient
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = "download:" + id
	}
	if in.Confirm {
		if k, ok := w.tryLockAll(keys); !ok {
			return fail(busy("download " + short(strings.TrimPrefix(k, "download:"))))
		}
		defer w.unlockAll(keys)
	}
	groups, err := w.c.QueueByDownloads(ctx, ids)
	if err != nil {
		return fail(w.rErr("remove_from_queue", "", err))
	}
	if !in.Confirm {
		out := RemoveFromQueueOut{Downloads: make([]QueueDownloadOut, len(ids)), Effects: radarrQueueEffects(in, removeFromClient)}
		for i, id := range ids {
			recs := groups[id]
			if len(recs) == 0 {
				out.Downloads[i] = QueueDownloadOut{DownloadID: Sanitize(id), Error: CodeNotFound}
				continue
			}
			it := radarrQueueItems(radarr.QueuePage{Records: recs})[0]
			out.Downloads[i] = QueueDownloadOut{DownloadID: it.DownloadID, Title: it.Title, MovieID: it.MovieID, MovieTitle: it.MovieTitle,
				State: it.State, SizeBytes: it.SizeBytes, DownloadClient: it.DownloadClient}
		}
		return nil, out, nil
	}
	var recordIDs []int
	removed, notFound := []RemovedDownload{}, []string{}
	for _, id := range ids {
		recs := groups[id]
		if len(recs) == 0 {
			notFound = append(notFound, Sanitize(id))
			continue
		}
		for _, q := range recs {
			recordIDs = append(recordIDs, q.ID)
		}
		it := radarrQueueItems(radarr.QueuePage{Records: recs})[0]
		removed = append(removed, RemovedDownload{DownloadID: Sanitize(id), MovieID: it.MovieID, MovieTitle: it.MovieTitle, RemovedRecords: len(recs)})
	}
	if len(removed) == 0 {
		return fail(&toolError{CodeNotFound, "No download in the queue has any of those download_ids."})
	}
	client := clientOf(req)
	logIDs := make([]string, len(ids))
	for i, id := range ids {
		logIDs[i] = short(id)
	}
	w.log.Warn("remove_from_queue start", "app", AppRadarr, "download_ids", logIDs, "records", len(recordIDs), "remove_from_client", removeFromClient,
		"blocklist", in.Blocklist, "skip_redownload", in.SkipRedownload, "client_id", client)
	if err := w.c.RemoveQueueRecords(ctx, recordIDs, removeFromClient, in.Blocklist, in.SkipRedownload); err != nil {
		w.log.Warn("remove_from_queue finish", "app", AppRadarr, "download_ids", logIDs, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.rErr("remove_from_queue", "queue item", err))
	}
	w.log.Warn("remove_from_queue finish", "app", AppRadarr, "download_ids", logIDs, "outcome", "removed", "records", len(recordIDs), "not_found", len(notFound), "client_id", client)
	return nil, RemoveFromQueueOut{Confirmed: true, Removed: removed, NotFound: notFound}, nil
}

// ---- mark_failed and remove_blocklist ----

// movieFilter checks the movie_id of a history or blocklist write:
// positive when given.
func movieFilter(p *int) (int, error) {
	if p == nil {
		return 0, nil
	}
	if *p <= 0 {
		return 0, &toolError{CodeInvalidInput, "movie_id must be a positive movie id, as get_history or list_blocklist shows it."}
	}
	return *p, nil
}

// radarrNotInScan is the not_found message of a lookup by id that scanned
// the newest rows (design §4), for Radarr.
func radarrNotInScan(one, many string, id, movieID int, tool string) string {
	n := strconv.Itoa(radarr.ScanRowsLimit())
	if movieID > 0 {
		return "Radarr has no " + one + " " + strconv.Itoa(id) + " among the " + many + " of movie " + strconv.Itoa(movieID) +
			" (the most recent " + n + " are searched). Check the movie_id: it must be the one " + tool + " shows for this " + one + "."
	}
	return "Radarr has no " + one + " " + strconv.Itoa(id) + " among the most recent " + n + " " + many + " (the only ones searched)."
}

// rowMovie is the movie of a history or blocklist row.
func rowMovie(id int, ref *radarr.MovieRef) (int, string) {
	if id == 0 && ref != nil {
		id = ref.ID
	}
	return id, rMovieTitle(ref)
}

func (w *radarrWrites) markFailed(ctx context.Context, req *sdk.CallToolRequest, in MarkFailedIn) (*sdk.CallToolResult, MarkFailedOut, error) {
	fail := func(err error) (*sdk.CallToolResult, MarkFailedOut, error) { return nil, MarkFailedOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	if in.HistoryID <= 0 {
		return fail(&toolError{CodeInvalidInput, "history_id must be a positive history id from get_history."})
	}
	if err := wrongAppID(AppRadarr, in.SeriesID != nil, "series_id"); err != nil {
		return fail(err)
	}
	if terr := w.apps.needOwner(AppRadarr, in.MovieID != nil, "movie_id", "get_history"); terr != nil {
		return fail(terr)
	}
	movieID, err := movieFilter(in.MovieID)
	if err != nil {
		return fail(err)
	}
	lookup := func() (radarr.HistoryRow, error) {
		h, ok, capped, err := w.c.GrabbedHistoryByID(ctx, in.HistoryID, movieID)
		if err != nil {
			return h, w.rErr("mark_failed", "", err)
		}
		if ok {
			if id, _ := rowMovie(h.MovieID, h.Movie); movieID > 0 && id != movieID {
				ok = false
			}
		}
		if ok {
			return h, nil
		}
		if !capped {
			// Not among the grabbed events: tell a different event type from an unknown id.
			o, found, _, err := w.c.AnyHistoryByID(ctx, in.HistoryID, movieID)
			if err != nil {
				return h, w.rErr("mark_failed", "", err)
			}
			if found {
				return h, &toolError{CodeInvalidInput, "history_id must be a grabbed event; this one is " + radarrEventName(o.EventType) + "."}
			}
		}
		return h, &toolError{CodeNotFound, radarrNotInScan("grabbed event", "grabbed events", in.HistoryID, movieID, "get_history")}
	}
	if !in.Confirm {
		h, err := lookup()
		if err != nil {
			return fail(err)
		}
		ev := radarrHistoryEvent(h)
		return nil, MarkFailedOut{HistoryID: h.ID, MovieID: ev.MovieID, MovieTitle: ev.MovieTitle, Event: &ev, Effects: []string{
			"Radarr marks this grab as failed.",
			"This release is blocklisted: Radarr will not grab it again.",
			"Radarr searches for another release if automatic redownload is on in its settings.",
			"If the download is still in the queue or the download client, it is not removed by this; use remove_from_queue for that.",
		}}, nil
	}
	key := "history:" + strconv.Itoa(in.HistoryID)
	if !w.locks.tryLock(key) {
		return fail(busy("this history event"))
	}
	defer w.locks.unlock(key)
	h, err := lookup()
	if err != nil {
		return fail(err)
	}
	id, title := rowMovie(h.MovieID, h.Movie)
	client := clientOf(req)
	w.log.Warn("mark_failed start", "app", AppRadarr, "history_id", in.HistoryID, "client_id", client)
	if err := w.c.MarkHistoryFailed(ctx, in.HistoryID); err != nil {
		w.log.Warn("mark_failed finish", "app", AppRadarr, "history_id", in.HistoryID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.rErr("mark_failed", "history event "+strconv.Itoa(in.HistoryID), err))
	}
	w.log.Warn("mark_failed finish", "app", AppRadarr, "history_id", in.HistoryID, "outcome", "marked", "client_id", client)
	return nil, MarkFailedOut{Confirmed: true, HistoryID: in.HistoryID, MovieID: id, MovieTitle: title}, nil
}

func (w *radarrWrites) removeBlocklist(ctx context.Context, req *sdk.CallToolRequest, in RemoveBlocklistIn) (*sdk.CallToolResult, RemoveBlocklistOut, error) {
	fail := func(err error) (*sdk.CallToolResult, RemoveBlocklistOut, error) {
		return nil, RemoveBlocklistOut{}, err
	}
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	if in.BlocklistID <= 0 {
		return fail(&toolError{CodeInvalidInput, "blocklist_id must be a positive id from list_blocklist."})
	}
	if err := wrongAppID(AppRadarr, in.SeriesID != nil, "series_id"); err != nil {
		return fail(err)
	}
	if terr := w.apps.needOwner(AppRadarr, in.MovieID != nil, "movie_id", "list_blocklist"); terr != nil {
		return fail(terr)
	}
	movieID, err := movieFilter(in.MovieID)
	if err != nil {
		return fail(err)
	}
	lookup := func() (radarr.BlocklistRow, error) {
		b, ok, _, err := w.c.BlocklistRowByID(ctx, in.BlocklistID, movieID)
		if err != nil {
			return b, w.rErr("remove_blocklist", "", err)
		}
		if ok {
			if id, _ := rowMovie(b.MovieID, b.Movie); movieID > 0 && id != movieID {
				ok = false
			}
		}
		if !ok {
			return b, &toolError{CodeNotFound, radarrNotInScan("blocklist item", "blocklist items", in.BlocklistID, movieID, "list_blocklist")}
		}
		return b, nil
	}
	if !in.Confirm {
		b, err := lookup()
		if err != nil {
			return fail(err)
		}
		it := radarrBlocklistItem(b)
		return nil, RemoveBlocklistOut{BlocklistID: b.ID, MovieID: it.MovieID, MovieTitle: it.MovieTitle, Item: &it, Effects: []string{
			"This release is taken off the blocklist, so Radarr may grab it again.",
		}}, nil
	}
	key := "blocklist:" + strconv.Itoa(in.BlocklistID)
	if !w.locks.tryLock(key) {
		return fail(busy("this blocklist item"))
	}
	defer w.locks.unlock(key)
	// The answer names the movie, so the row is read again under the lock.
	b, err := lookup()
	if err != nil {
		return fail(err)
	}
	it := radarrBlocklistItem(b)
	client := clientOf(req)
	w.log.Warn("remove_blocklist start", "app", AppRadarr, "blocklist_id", in.BlocklistID, "client_id", client)
	if err := w.c.DeleteBlocklistRow(ctx, in.BlocklistID); err != nil {
		w.log.Warn("remove_blocklist finish", "app", AppRadarr, "blocklist_id", in.BlocklistID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.rErr("remove_blocklist", "blocklist item "+strconv.Itoa(in.BlocklistID), err))
	}
	w.log.Warn("remove_blocklist finish", "app", AppRadarr, "blocklist_id", in.BlocklistID, "outcome", "removed", "client_id", client)
	return nil, RemoveBlocklistOut{Confirmed: true, BlocklistID: in.BlocklistID, MovieID: it.MovieID, MovieTitle: it.MovieTitle}, nil
}
