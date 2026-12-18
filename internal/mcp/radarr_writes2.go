package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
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

// Radarr's releases, monitoring and renames, and its own write tools:
// add_movie, edit_movie and delete_movie (multi-app.md §5.2). Each handler is
// the twin of its Sonarr one: the same order of checks, preview then confirm,
// locks, waiting rule and log lines.

// maxMissingListed is how many missing movies a collection preview lists.
const maxMissingListed = 50

func (w *radarrWrites) err(tool, what string, err error) error {
	return appErr(AppRadarr, w.log, tool, what, err)
}

func (w *radarrWrites) movieErr(tool string, id int, err error) error {
	return w.err(tool, "movie "+strconv.Itoa(id), err)
}

func movieIDErr() error {
	return &toolError{CodeInvalidInput, "movie_id must be a positive movie id from list_movies."}
}

// ---- search_releases ----

func radarrReleaseOut(r radarr.Release) ReleaseOut {
	o := ReleaseOut{Title: Sanitize(r.Title), Indexer: Sanitize(r.Indexer), Protocol: Sanitize(r.Protocol), SizeBytes: r.Size,
		AgeHours: math.Round(r.AgeHours*10) / 10, Seeders: r.Seeders, Leechers: r.Leechers, Quality: rQuality(&r.Quality),
		Languages: rLanguages(r.Languages), CustomFmtScore: r.CustomFormatScore, Edition: Sanitize(r.Edition),
		Approved: r.Approved, Rejections: []string{}}
	for _, s := range r.Rejections {
		o.Rejections = append(o.Rejections, Sanitize(s))
	}
	return o
}

func (w *radarrWrites) searchReleases(ctx context.Context, req *sdk.CallToolRequest, in SearchReleasesIn) (*sdk.CallToolResult, SearchReleasesOut, error) {
	fail := func(err error) (*sdk.CallToolResult, SearchReleasesOut, error) { return nil, SearchReleasesOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	for _, c := range []struct {
		given bool
		name  string
	}{{in.SeriesID != 0, "series_id"}, {in.SeasonNumber != nil, "season_number"}, {in.EpisodeID != 0, "episode_id"}} {
		if err := wrongAppID(AppRadarr, c.given, c.name); err != nil {
			return fail(err)
		}
	}
	if in.MovieID <= 0 {
		return fail(movieIDErr())
	}
	// Radarr answers an unknown id on GET /release with 500, so check first
	// (a cheap read that touches no indexer).
	m, err := w.c.MovieByID(ctx, in.MovieID)
	if err != nil {
		return fail(w.movieErr("search_releases", in.MovieID, err))
	}
	rs, err := w.c.SearchReleasesForMovie(ctx, in.MovieID)
	if err != nil {
		return fail(w.err("search_releases", "such movie", err))
	}
	title := Sanitize(m.Title)
	out := SearchReleasesOut{MovieID: m.ID, MovieTitle: title, Year: m.Year, Releases: []ReleaseOut{}}
	for _, r := range rs {
		if len(out.Releases) >= MaxReleases {
			break
		}
		if r.GUID == "" || r.IndexerID <= 0 { // nothing to grab it by
			continue
		}
		o := radarrReleaseOut(r)
		o.ReleaseKey = w.rel.put(releaseEntry{guid: r.GUID, indexerID: r.IndexerID, client: Sanitize(r.DownloadClient), sum: o,
			movieID: m.ID, movieTitle: title})
		out.Releases = append(out.Releases, o)
	}
	out.Count = len(out.Releases)
	return nil, out, nil
}

// ---- grab_release ----

func (w *radarrWrites) grabRelease(ctx context.Context, req *sdk.CallToolRequest, in GrabReleaseIn) (*sdk.CallToolResult, GrabReleaseOut, error) {
	fail := func(err error) (*sdk.CallToolResult, GrabReleaseOut, error) { return nil, GrabReleaseOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	e, ok := w.rel.get(in.ReleaseKey)
	if !ok {
		return fail(expired())
	}
	to := "the download client"
	if e.client != "" {
		to = e.client
	}
	out := GrabReleaseOut{MovieID: e.movieID, MovieTitle: e.movieTitle, Release: e.sum, Effects: []string{"Radarr sends this release to " + to}}
	if !e.sum.Approved {
		out.Effects = append(out.Effects, "Radarr rejected this release (see rejections): grabbing it needs allow_rejected, only after the user agrees")
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if !e.sum.Approved && !in.AllowRejected {
		return fail(&toolError{CodeRejected, "Radarr rejected this release. Explain each rejection to the user and, if they agree, call again with allow_rejected: true."})
	}
	lock := "release:" + in.ReleaseKey
	if !w.locks.tryLock(lock) {
		return fail(busy("this release"))
	}
	defer w.locks.unlock(lock)
	// Another confirm may have grabbed it between the read above and the lock.
	if _, ok := w.rel.get(in.ReleaseKey); !ok {
		return fail(expired())
	}
	client := clientOf(req)
	w.log.Warn("grab_release start", "app", AppRadarr, "title", short(e.sum.Title), "indexer_id", e.indexerID, "allow_rejected", in.AllowRejected, "client_id", client)
	err := w.c.GrabRelease(ctx, e.guid, e.indexerID)
	if err != nil {
		w.log.Warn("grab_release finish", "app", AppRadarr, "title", short(e.sum.Title), "indexer_id", e.indexerID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		if radarr.KindOf(err) == radarr.KindNotFound { // Radarr's own cache expired
			w.rel.drop(in.ReleaseKey)
			return fail(expired())
		}
		return fail(w.err("grab_release", "", err))
	}
	w.log.Warn("grab_release finish", "app", AppRadarr, "title", short(e.sum.Title), "indexer_id", e.indexerID, "outcome", "grabbed", "client_id", client)
	w.rel.drop(in.ReleaseKey) // a key grabs once; a retry is release_expired
	out.Confirmed, out.Title, out.DownloadClient = true, e.sum.Title, e.client
	return nil, out, nil
}

// ---- set_monitored ----

func (w *radarrWrites) setMonitored(ctx context.Context, req *sdk.CallToolRequest, in SetMonitoredIn) (*sdk.CallToolResult, SetMonitoredOut, error) {
	fail := func(err error) (*sdk.CallToolResult, SetMonitoredOut, error) { return nil, SetMonitoredOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	for _, c := range []struct {
		given bool
		name  string
	}{{in.SeriesID != 0, "series_id"}, {in.SeasonNumbers != nil, "season_numbers"}, {in.EpisodeIDs != nil, "episode_ids"},
		{in.MonitorNewItems != "", "monitor_new_items"}} {
		if err := wrongAppID(AppRadarr, c.given, c.name); err != nil {
			return fail(err)
		}
	}
	switch {
	case in.MovieID != 0 && in.CollectionID != 0:
		return fail(&toolError{CodeInvalidInput, "Give exactly one target: movie_id or collection_id, not both."})
	case in.MovieID == 0 && in.CollectionID == 0:
		return fail(&toolError{CodeInvalidInput, "Give exactly one target: movie_id (a movie) or collection_id (a collection)."})
	case in.MovieID < 0 || in.CollectionID < 0:
		return fail(&toolError{CodeInvalidInput, "movie_id and collection_id are positive ids from list_movies and list_collections."})
	}
	if in.CollectionID > 0 {
		return w.setCollectionMonitored(ctx, req, in)
	}
	var key string
	if in.Confirm {
		key = "movie:" + strconv.Itoa(in.MovieID)
		if !w.locks.tryLock(key) {
			return fail(busy("this movie"))
		}
		defer w.locks.unlock(key)
	}
	m, err := w.c.MovieByID(ctx, in.MovieID)
	if err != nil {
		return fail(w.movieErr("set_monitored", in.MovieID, err))
	}
	title := Sanitize(m.Title)
	out := SetMonitoredOut{MovieID: m.ID, MovieTitle: title, Year: m.Year, Title: title, Target: "movie", Changes: []string{}, NotApplied: []string{}}
	differs := m.Monitored != in.Monitored
	if differs {
		out.Changes = append(out.Changes, "movie: "+monitoredWord(m.Monitored)+" → "+monitoredWord(in.Monitored))
	} else {
		out.Effects = []string{"The movie is already " + monitoredWord(in.Monitored) + ": nothing to change."}
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if !differs {
		return fail(&toolError{CodeNothingToChange, "Nothing differs: the target is already " + monitoredWord(in.Monitored) + ". Nothing was sent to Radarr."})
	}
	client := clientOf(req)
	w.log.Warn("set_monitored start", "app", AppRadarr, "movie_id", m.ID, "target", "movie", "monitored", in.Monitored, "changes", 1, "client_id", client)
	if err := w.c.SetMoviesMonitored(ctx, []int{m.ID}, in.Monitored); err != nil {
		w.log.Warn("set_monitored finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.movieErr("set_monitored", m.ID, err))
	}
	m2, err := w.c.MovieByID(ctx, m.ID) // report what is now stored
	if err != nil {
		w.log.Warn("set_monitored finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "applied, re-read failed", "client_id", client)
		return fail(w.movieErr("set_monitored", m.ID, err))
	}
	out.Confirmed = true
	if m2.Monitored == in.Monitored {
		w.log.Warn("set_monitored finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "applied", "applied", 1, "not_applied", 0, "client_id", client)
		return nil, out, nil
	}
	out.NotApplied, out.Changes = out.Changes, []string{}
	w.log.Warn("set_monitored finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "applied", "applied", 0, "not_applied", 1, "client_id", client)
	return nil, out, nil
}

func (w *radarrWrites) setCollectionMonitored(ctx context.Context, req *sdk.CallToolRequest, in SetMonitoredIn) (*sdk.CallToolResult, SetMonitoredOut, error) {
	fail := func(err error) (*sdk.CallToolResult, SetMonitoredOut, error) { return nil, SetMonitoredOut{}, err }
	var key string
	if in.Confirm {
		key = "collection:" + strconv.Itoa(in.CollectionID)
		if !w.locks.tryLock(key) {
			return fail(busy("this collection"))
		}
		defer w.locks.unlock(key)
		// A write decides on what Radarr holds now, not on the cached
		// collection list a preview may use.
		w.c.Invalidate()
	}
	load := func() (radarr.CollectionPreview, error) {
		c, err := w.c.CollectionByID(ctx, in.CollectionID)
		if err != nil {
			return c, w.err("set_monitored", "collection "+strconv.Itoa(in.CollectionID), err)
		}
		return c, nil
	}
	c, err := load()
	if err != nil {
		return fail(err)
	}
	title := Sanitize(c.Title)
	out := SetMonitoredOut{CollectionID: c.ID, CollectionTitle: title, Title: title, Target: "collection", Changes: []string{}, NotApplied: []string{},
		MovieCount: c.MovieCount, InLibrary: c.InLibrary, MissingCount: len(c.Missing), MissingMovies: []MissingMovie{}, Effects: []string{}}
	for _, m := range c.Missing {
		if len(out.MissingMovies) >= maxMissingListed {
			break
		}
		out.MissingMovies = append(out.MissingMovies, MissingMovie{Title: Sanitize(m.Title), Year: m.Year})
	}
	differs := c.Monitored != in.Monitored
	if differs {
		out.Changes = append(out.Changes, "collection: "+monitoredWord(c.Monitored)+" → "+monitoredWord(in.Monitored))
	} else {
		out.Effects = append(out.Effects, "The collection is already "+monitoredWord(in.Monitored)+": nothing to change.")
	}
	switch {
	case !in.Monitored:
		out.Effects = append(out.Effects, "The movies already in the library keep their own monitoring.")
	case len(c.Missing) > 0:
		out.Effects = append(out.Effects, fmt.Sprintf("Radarr adds the %d movies of this collection that are not in the library, with the collection's own quality profile and root folder, and may search for them.", len(c.Missing)))
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if !differs {
		return fail(&toolError{CodeNothingToChange, "Nothing differs: the collection is already " + monitoredWord(in.Monitored) + ". Nothing was sent to Radarr."})
	}
	client := clientOf(req)
	w.log.Warn("set_monitored start", "app", AppRadarr, "collection_id", c.ID, "target", "collection", "monitored", in.Monitored, "missing", len(c.Missing), "client_id", client)
	if err := w.c.SetCollectionMonitored(ctx, c.ID, in.Monitored); err != nil {
		w.log.Warn("set_monitored finish", "app", AppRadarr, "collection_id", c.ID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.err("set_monitored", "collection "+strconv.Itoa(c.ID), err))
	}
	c2, err := load() // report what is now stored
	if err != nil {
		w.log.Warn("set_monitored finish", "app", AppRadarr, "collection_id", c.ID, "outcome", "applied, re-read failed", "client_id", client)
		return fail(err)
	}
	out.Confirmed = true
	if in.Monitored && len(c.Missing) > 0 {
		out.Effects = append(out.Effects, "Radarr adds the movies listed in missing_movies itself, in the background: this server added none. get_overview or list_movies shows them once Radarr has.")
	}
	if c2.Monitored == in.Monitored {
		w.log.Warn("set_monitored finish", "app", AppRadarr, "collection_id", c.ID, "outcome", "applied", "applied", 1, "not_applied", 0, "client_id", client)
		return nil, out, nil
	}
	out.NotApplied, out.Changes = out.Changes, []string{}
	w.log.Warn("set_monitored finish", "app", AppRadarr, "collection_id", c.ID, "outcome", "applied", "applied", 0, "not_applied", 1, "client_id", client)
	return nil, out, nil
}

// ---- rename_files ----

// movieRenamePlanID binds a rename confirm to its preview: the first 16 hex
// characters of SHA-256 over the movie and the sorted files and paths.
func movieRenamePlanID(movieID int, items []radarr.RenameItem) string {
	xs := slices.Clone(items)
	sort.Slice(xs, func(i, j int) bool { return xs[i].MovieFileID < xs[j].MovieFileID })
	h := sha256.New()
	fmt.Fprintf(h, "movie=%d\n", movieID)
	for _, it := range xs {
		fmt.Fprintf(h, "%d\x00%s\x00%s\n", it.MovieFileID, it.ExistingPath, it.NewPath)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (w *radarrWrites) renameFiles(ctx context.Context, req *sdk.CallToolRequest, in RenameFilesIn) (*sdk.CallToolResult, RenameFilesOut, error) {
	started := time.Now()
	fail := func(err error) (*sdk.CallToolResult, RenameFilesOut, error) { return nil, RenameFilesOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	if err := wrongAppID(AppRadarr, in.SeriesID != 0, "series_id"); err != nil {
		return fail(err)
	}
	if err := wrongAppID(AppRadarr, in.SeasonNumber != nil, "season_number"); err != nil {
		return fail(err)
	}
	if in.MovieID <= 0 {
		return fail(movieIDErr())
	}
	if in.Confirm && in.PlanID == "" {
		return fail(&toolError{CodeInvalidInput, "plan_id is required with confirm: pass the plan_id from the preview the user agreed to."})
	}
	var key string
	if in.Confirm {
		key = "movie:" + strconv.Itoa(in.MovieID)
		if !w.locks.tryLock(key) {
			return fail(busy("this movie"))
		}
	}
	locked := in.Confirm
	defer func() {
		if locked {
			w.locks.unlock(key)
		}
	}()
	m, err := w.c.MovieByID(ctx, in.MovieID)
	if err != nil {
		return fail(w.movieErr("rename_files", in.MovieID, err))
	}
	items, err := w.c.RenamePreview(ctx, m.ID)
	if err != nil {
		return fail(w.err("rename_files", "", err))
	}
	title := Sanitize(m.Title)
	out := RenameFilesOut{MovieID: m.ID, MovieTitle: title, Title: title, Count: len(items), PlanID: movieRenamePlanID(m.ID, items),
		Truncated: len(items) > maxRenamePreviewRows, Files: []RenameFileOut{}}
	var ids []int
	for i, it := range items {
		if i >= maxRenamePreviewRows {
			break
		}
		ids = append(ids, it.MovieFileID)
		out.Files = append(out.Files, RenameFileOut{MovieFileID: it.MovieFileID, ExistingPath: relPath(m.Path, it.ExistingPath), NewPath: relPath(m.Path, it.NewPath)})
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if out.PlanID != in.PlanID {
		return fail(&toolError{CodePreviewChanged, "The files to rename changed since the preview, so nothing was renamed. Preview again and show the user the new list."})
	}
	if len(ids) == 0 {
		return fail(&toolError{CodeNothingToRename, "No file needs renaming. Nothing was sent to Radarr."})
	}
	client := clientOf(req)
	w.log.Warn("rename_files start", "app", AppRadarr, "movie_id", m.ID, "files", len(ids), "client_id", client)
	cmd, err := w.c.PostCommand(ctx, map[string]any{"name": "RenameFiles", "movieId": m.ID, "files": ids})
	if err != nil {
		w.log.Warn("rename_files finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.err("rename_files", "", err))
	}
	sc, ended := w.await(ctx, started, sonarr.Command(cmd))
	logEnd := func(c sonarr.Command, done bool) {
		w.log.Warn("rename_files finish", "app", AppRadarr, "movie_id", m.ID, "command_id", c.ID, "status", c.Status, "ended", done, "client_id", client)
	}
	if ended {
		logEnd(sc, true)
	} else {
		w.log.Warn("rename_files running", "app", AppRadarr, "movie_id", m.ID, "command_id", sc.ID, "client_id", client)
	}
	locked = false // release now owns the lock
	w.release(key, sc, ended, logEnd)
	st := commandState(sc, ended)
	out.Confirmed, out.Command = true, &st
	return nil, out, nil
}

// ---- add_movie ----

// availabilities maps the tool's minimum_availability values to Radarr's.
var availabilities = map[string]string{"tba": "tba", "announced": "announced", "in_cinemas": "inCinemas", "released": "released"}

// availabilityName is a Radarr availability in the tool's own words.
func availabilityName(radarrName string) string {
	for k, v := range availabilities {
		if v == radarrName {
			return k
		}
	}
	if radarrName == "" {
		return "unknown"
	}
	return Sanitize(radarrName)
}

// pickRadarrProfile and pickRadarrRoot are pickProfile and pickRoot over
// Radarr's types: the same choices, the same error texts.
func pickRadarrProfile(ps []radarr.QualityProfile, want string) (radarr.QualityProfile, error) {
	sp := make([]sonarr.QualityProfile, len(ps))
	for i, p := range ps {
		sp[i] = sonarr.QualityProfile{ID: p.ID, Name: p.Name}
	}
	got, err := pickProfile(sp, want)
	if err != nil {
		return radarr.QualityProfile{}, err
	}
	return ps[slices.IndexFunc(ps, func(p radarr.QualityProfile) bool { return p.ID == got.ID })], nil
}

func pickRadarrRoot(rs []radarr.RootFolder, want string) (radarr.RootFolder, error) {
	sr := make([]sonarr.RootFolder, len(rs))
	for i, r := range rs {
		sr[i] = sonarr.RootFolder{Path: r.Path}
	}
	got, err := pickRoot(sr, want)
	if err != nil {
		return radarr.RootFolder{}, err
	}
	return rs[slices.IndexFunc(rs, func(r radarr.RootFolder) bool { return r.Path == got.Path })], nil
}

// AddMovieIn is the add_movie input.
type AddMovieIn struct {
	TmdbID              int    `json:"tmdb_id" jsonschema:"the tmdb_id from lookup_movie"`
	QualityProfile      string `json:"quality_profile,omitempty" jsonschema:"a profile name or id from get_quality_profiles; optional when there is only one"`
	RootFolder          string `json:"root_folder,omitempty" jsonschema:"a root folder path from get_health; optional when there is only one"`
	MinimumAvailability string `json:"minimum_availability,omitempty" jsonschema:"when Radarr may grab it: tba, announced, in_cinemas or released (default)"`
	Monitor             string `json:"monitor,omitempty" jsonschema:"movie_only (default) or none; a whole collection is monitored with set_monitored"`
	Search              bool   `json:"search,omitempty" jsonschema:"search for the movie once added; default false"`
	Confirm             bool   `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// AddMovieOut is the add_movie output: the preview, or the added movie.
type AddMovieOut struct {
	AppOut
	Confirmed           bool       `json:"confirmed"`
	TmdbID              int        `json:"tmdb_id"`
	Title               string     `json:"title" jsonschema:"untrusted text"`
	Year                int        `json:"year,omitempty"`
	Status              string     `json:"status,omitempty" jsonschema:"untrusted text"`
	Collection          string     `json:"collection,omitempty" jsonschema:"the collection it belongs to; untrusted text"`
	QualityProfile      ProfileRef `json:"quality_profile"`
	RootFolder          RootRef    `json:"root_folder"`
	Folder              string     `json:"folder" jsonschema:"the folder Radarr would give the movie; untrusted text"`
	MinimumAvailability string     `json:"minimum_availability"`
	Monitor             string     `json:"monitor"`
	Search              bool       `json:"search"`
	Effects             []string   `json:"effects"`
	AlreadyInLibrary    bool       `json:"already_in_library"`
	MovieID             int        `json:"movie_id,omitempty" jsonschema:"the library id, when already_in_library or once added"`
	SearchStarted       bool       `json:"search_started,omitempty"`
}

func (w *radarrWrites) addMovie(ctx context.Context, req *sdk.CallToolRequest, in AddMovieIn) (*sdk.CallToolResult, AddMovieOut, error) {
	fail := func(err error) (*sdk.CallToolResult, AddMovieOut, error) { return nil, AddMovieOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	if in.TmdbID <= 0 {
		return fail(&toolError{CodeInvalidInput, "tmdb_id must be a positive TMDB id from lookup_movie."})
	}
	if in.MinimumAvailability == "" {
		in.MinimumAvailability = "released"
	}
	avail, ok := availabilities[in.MinimumAvailability]
	if !ok {
		return fail(&toolError{CodeInvalidInput, "minimum_availability must be tba, announced, in_cinemas or released."})
	}
	if in.Monitor == "" {
		in.Monitor = "movie_only"
	}
	var monitor string
	switch in.Monitor {
	case "movie_only":
		monitor = radarr.MonitorMovieOnly
	case "none":
		monitor = radarr.MonitorNone
	default:
		return fail(&toolError{CodeInvalidInput, "monitor must be movie_only or none. A whole collection is monitored with set_monitored, where it is previewed."})
	}
	p, err := w.c.LookupByTMDB(ctx, in.TmdbID)
	if err != nil {
		return fail(w.err("add_movie", "movie with tmdb_id "+strconv.Itoa(in.TmdbID), err))
	}
	profiles, err := w.c.QualityProfiles(ctx)
	if err != nil {
		return fail(w.err("add_movie", "", err))
	}
	profile, err := pickRadarrProfile(profiles, in.QualityProfile)
	if err != nil {
		return fail(err)
	}
	roots, err := w.c.RootFolders(ctx)
	if err != nil {
		return fail(w.err("add_movie", "", err))
	}
	root, err := pickRadarrRoot(roots, in.RootFolder)
	if err != nil {
		return fail(err)
	}
	folder := p.Folder
	if folder == "" && p.Title != "" {
		folder = p.Title
		if p.Year > 0 {
			folder += " (" + strconv.Itoa(p.Year) + ")"
		}
	}
	out := AddMovieOut{TmdbID: in.TmdbID, Title: Sanitize(p.Title), Year: p.Year, Status: Sanitize(p.Status), Collection: Sanitize(p.Collection),
		QualityProfile: ProfileRef{profile.ID, Sanitize(profile.Name)}, RootFolder: RootRef{Sanitize(root.Path), root.FreeSpace},
		Folder: Sanitize(joinPath(root.Path, folder)), MinimumAvailability: in.MinimumAvailability, Monitor: in.Monitor, Search: in.Search,
		AlreadyInLibrary: p.InLibrary, MovieID: p.MovieID, Effects: []string{}}
	if folder != "" {
		out.Effects = append(out.Effects, "Radarr may create the folder "+out.Folder+" at once, if its \"create empty movie folders\" setting is on (this server does not read that setting).")
	}
	if in.Search && monitor == radarr.MonitorMovieOnly {
		out.Effects = append(out.Effects, "Radarr searches its indexers for the movie once it is added.")
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if out.AlreadyInLibrary {
		return fail(&toolError{CodeAlreadyAdded, "This movie is already in the library as movie_id " + strconv.Itoa(p.MovieID) + "."})
	}
	key := "tmdb:" + strconv.Itoa(in.TmdbID)
	if !w.locks.tryLock(key) {
		return fail(busy("this movie"))
	}
	defer w.locks.unlock(key)
	client := clientOf(req)
	w.log.Warn("add_movie start", "app", AppRadarr, "tmdb_id", in.TmdbID, "title", out.Title, "profile", out.QualityProfile.Name,
		"root_folder", out.RootFolder.Path, "monitor", in.Monitor, "search", in.Search, "client_id", client)
	added, err := w.c.AddMovie(ctx, radarr.AddMovieRequest{TmdbID: in.TmdbID, QualityProfileID: profile.ID, RootFolderPath: root.Path,
		Monitored: monitor == radarr.MonitorMovieOnly, MinimumAvailability: avail, Monitor: monitor,
		// Radarr does not search for a movie it does not monitor: the body says so too.
		SearchForMovie: in.Search && monitor == radarr.MonitorMovieOnly})
	if err != nil {
		w.log.Warn("add_movie finish", "app", AppRadarr, "tmdb_id", in.TmdbID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.err("add_movie", "movie with tmdb_id "+strconv.Itoa(in.TmdbID), err))
	}
	w.log.Warn("add_movie finish", "app", AppRadarr, "tmdb_id", in.TmdbID, "movie_id", added.ID, "outcome", "added", "client_id", client)
	out.Confirmed, out.MovieID, out.SearchStarted = true, added.ID, in.Search && monitor == radarr.MonitorMovieOnly
	return nil, out, nil
}

// ---- edit_movie ----

// EditMovieIn is the edit_movie input.
type EditMovieIn struct {
	MovieID             int    `json:"movie_id" jsonschema:"the movie id from list_movies"`
	QualityProfile      string `json:"quality_profile,omitempty" jsonschema:"profile name or id"`
	MinimumAvailability string `json:"minimum_availability,omitempty" jsonschema:"tba, announced, in_cinemas or released"`
	Confirm             bool   `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// EditMovieOut is the edit_movie output.
type EditMovieOut struct {
	AppOut
	Confirmed  bool     `json:"confirmed"`
	MovieID    int      `json:"movie_id"`
	Title      string   `json:"title" jsonschema:"untrusted text"`
	Year       int      `json:"year,omitempty"`
	Changes    []string `json:"changes" jsonschema:"only what differs, e.g. \"minimum_availability: announced → released\" (a profile name is untrusted text). After a confirm: the changes as Radarr now stores them"`
	NotApplied []string `json:"not_applied" jsonschema:"after a confirm: planned changes that Radarr does not show as stored; empty when all applied"`
}

func (w *radarrWrites) editMovie(ctx context.Context, req *sdk.CallToolRequest, in EditMovieIn) (*sdk.CallToolResult, EditMovieOut, error) {
	fail := func(err error) (*sdk.CallToolResult, EditMovieOut, error) { return nil, EditMovieOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "write")); err != nil {
		return fail(err)
	}
	if in.MovieID <= 0 {
		return fail(movieIDErr())
	}
	in.QualityProfile = strings.TrimSpace(in.QualityProfile)
	if in.QualityProfile == "" && in.MinimumAvailability == "" {
		return fail(&toolError{CodeInvalidInput, "Give at least one of quality_profile or minimum_availability."})
	}
	avail := ""
	if in.MinimumAvailability != "" {
		var ok bool
		if avail, ok = availabilities[in.MinimumAvailability]; !ok {
			return fail(&toolError{CodeInvalidInput, "minimum_availability must be tba, announced, in_cinemas or released."})
		}
	}
	if in.Confirm {
		key := "movie:" + strconv.Itoa(in.MovieID)
		if !w.locks.tryLock(key) {
			return fail(busy("this movie"))
		}
		defer w.locks.unlock(key)
	}
	load := func() (radarr.Movie, error) {
		m, err := w.c.MovieByID(ctx, in.MovieID)
		if err != nil {
			return m, w.movieErr("edit_movie", in.MovieID, err)
		}
		return m, nil
	}
	m, err := load()
	if err != nil {
		return fail(err)
	}

	// The plan: only what differs, each with a check for the re-read.
	var edit radarr.MovieEdit
	var changes []string
	var check []func(radarr.Movie) bool
	if in.QualityProfile != "" {
		profiles, err := w.c.QualityProfiles(ctx)
		if err != nil {
			return fail(w.err("edit_movie", "", err))
		}
		p, err := pickRadarrProfile(profiles, in.QualityProfile)
		if err != nil {
			return fail(err)
		}
		if p.ID != m.QualityProfileID {
			from := "profile " + strconv.Itoa(m.QualityProfileID)
			for _, q := range profiles {
				if q.ID == m.QualityProfileID {
					from = Sanitize(q.Name)
				}
			}
			id := p.ID
			edit.QualityProfileID = &id
			changes = append(changes, "quality_profile: "+from+" → "+Sanitize(p.Name))
			check = append(check, func(x radarr.Movie) bool { return x.QualityProfileID == id })
		}
	}
	if avail != "" && avail != m.MinimumAvailability {
		edit.MinimumAvailability = avail
		changes = append(changes, "minimum_availability: "+availabilityName(m.MinimumAvailability)+" → "+in.MinimumAvailability)
		check = append(check, func(x radarr.Movie) bool { return x.MinimumAvailability == avail })
	}
	out := EditMovieOut{MovieID: m.ID, Title: Sanitize(m.Title), Year: m.Year, Changes: changes, NotApplied: []string{}}
	if out.Changes == nil {
		out.Changes = []string{}
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if len(changes) == 0 {
		return fail(&toolError{CodeNothingToChange, "Nothing differs: the movie already has these settings. Nothing was sent to Radarr."})
	}
	client := clientOf(req)
	w.log.Warn("edit_movie start", "app", AppRadarr, "movie_id", m.ID, "changes", len(changes), "client_id", client)
	if err := w.c.EditMovie(ctx, m.ID, edit); err != nil {
		w.log.Warn("edit_movie finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.movieErr("edit_movie", m.ID, err))
	}
	m2, err := load() // report what is now stored
	if err != nil {
		w.log.Warn("edit_movie finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "applied, re-read failed", "client_id", client)
		return fail(err)
	}
	out.Confirmed, out.Changes = true, []string{}
	for i, ch := range changes {
		if check[i](m2) {
			out.Changes = append(out.Changes, ch)
		} else {
			out.NotApplied = append(out.NotApplied, ch)
		}
	}
	w.log.Warn("edit_movie finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "applied", "applied", len(out.Changes), "not_applied", len(out.NotApplied), "client_id", client)
	return nil, out, nil
}

// ---- delete_movie ----

// DeleteMovieIn is the delete_movie input.
type DeleteMovieIn struct {
	MovieID            int  `json:"movie_id" jsonschema:"the movie id from list_movies"`
	DeleteFiles        bool `json:"delete_files,omitempty" jsonschema:"also delete the movie folder and its file (to the recycle bin if one is set, otherwise permanently)"`
	AddImportExclusion bool `json:"add_import_exclusion,omitempty" jsonschema:"stop Radarr's import lists from adding the movie again"`
	Confirm            bool `json:"confirm,omitempty" jsonschema:"false or absent: preview and question only; true: delete, only after the user said yes to the question"`
}

// DeleteMovieOut is the delete_movie output.
type DeleteMovieOut struct {
	AppOut
	Confirmed          bool   `json:"confirmed"`
	MovieID            int    `json:"movie_id"`
	Title              string `json:"title" jsonschema:"untrusted text"`
	Year               int    `json:"year,omitempty"`
	Path               string `json:"path,omitempty" jsonschema:"untrusted text"`
	SizeBytes          int64  `json:"size_bytes"`
	HasFile            bool   `json:"has_file"`
	DeleteFiles        bool   `json:"delete_files"`
	RecycleBin         string `json:"recycle_bin,omitempty" jsonschema:"set or not set"`
	AddImportExclusion bool   `json:"add_import_exclusion"`
	Warning            string `json:"warning,omitempty"`
	Question           string `json:"question,omitempty" jsonschema:"put this to the user, word for word, and wait for their yes"`
	Deleted            bool   `json:"deleted,omitempty"`
	FilesDeleted       bool   `json:"files_deleted,omitempty"`
}

func (w *radarrWrites) deleteMovie(ctx context.Context, req *sdk.CallToolRequest, in DeleteMovieIn) (*sdk.CallToolResult, DeleteMovieOut, error) {
	fail := func(err error) (*sdk.CallToolResult, DeleteMovieOut, error) { return nil, DeleteMovieOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "delete")); err != nil {
		return fail(err)
	}
	if in.MovieID <= 0 {
		return fail(movieIDErr())
	}
	m, err := w.c.MovieByID(ctx, in.MovieID)
	if err != nil {
		return fail(w.movieErr("delete_movie", in.MovieID, err))
	}
	out := DeleteMovieOut{MovieID: m.ID, Title: Sanitize(m.Title), Year: m.Year, Path: Sanitize(m.Path), SizeBytes: m.SizeOnDisk, HasFile: m.HasFile,
		DeleteFiles: in.DeleteFiles, AddImportExclusion: in.AddImportExclusion}
	if !in.Confirm {
		mm, err := w.c.MediaManagementConfig(ctx)
		if err != nil {
			return fail(w.err("delete_movie", "", err))
		}
		out.RecycleBin = "not set"
		if strings.TrimSpace(mm.RecycleBin) != "" {
			out.RecycleBin = "set"
		}
		name := strconv.Quote(out.Title)
		if out.Year > 0 {
			name += fmt.Sprintf(" (%d)", out.Year)
		}
		q := "Are you sure you want to delete " + name + " from Radarr?"
		if in.DeleteFiles {
			where := "to the recycle bin"
			if out.RecycleBin == "not set" {
				where = "permanently"
				out.Warning = "files will be permanently deleted"
			}
			files := "no movie file"
			if out.HasFile {
				files = "its movie file"
			}
			q += fmt.Sprintf(" This also deletes its folder %s (%s, %s) %s.", out.Path, gib(out.SizeBytes), files, where)
		} else {
			q += " Its files stay on disk."
		}
		if in.AddImportExclusion {
			q += " Radarr's import lists will not add it again."
		}
		out.Question = q
		return nil, out, nil
	}
	key := "movie:" + strconv.Itoa(m.ID)
	if !w.locks.tryLock(key) {
		return fail(busy("this movie"))
	}
	defer w.locks.unlock(key)
	client := clientOf(req)
	w.log.Warn("delete_movie start", "app", AppRadarr, "movie_id", m.ID, "title", out.Title, "path", out.Path, "size_bytes", out.SizeBytes,
		"delete_files", in.DeleteFiles, "add_import_exclusion", in.AddImportExclusion, "client_id", client)
	if err := w.c.DeleteMovie(ctx, m.ID, in.DeleteFiles, in.AddImportExclusion); err != nil {
		w.log.Warn("delete_movie finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		return fail(w.movieErr("delete_movie", m.ID, err))
	}
	w.log.Warn("delete_movie finish", "app", AppRadarr, "movie_id", m.ID, "title", out.Title, "outcome", "deleted", "delete_files", in.DeleteFiles, "client_id", client)
	return nil, DeleteMovieOut{Confirmed: true, MovieID: m.ID, Title: out.Title, Year: out.Year, Path: out.Path, SizeBytes: out.SizeBytes, HasFile: out.HasFile,
		DeleteFiles: in.DeleteFiles, AddImportExclusion: in.AddImportExclusion, Deleted: true, FilesDeleted: in.DeleteFiles}, nil
}

// ---- registration ----

// registerMovieWrites registers Radarr's own write tools: add_movie and
// edit_movie when writes are on, delete_movie when deleting is on.
func (w *radarrWrites) registerMovieWrites(srv *sdk.Server, writes, del bool) {
	f, tr := false, true
	ann := func(title string, destructive bool) *sdk.ToolAnnotations {
		d := &f
		if destructive {
			d = &tr
		}
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: d, OpenWorldHint: &f}
	}
	if writes {
		sdk.AddTool(srv, &sdk.Tool{Name: "add_movie", Title: "Add a movie",
			Description: "Add a movie to Radarr, only one the user asked for, by the tmdb_id from lookup_movie. Without confirm it only previews: the movie, the quality profile and root folder (the error lists the choices when one must be picked), the folder, availability, monitoring and search. Show the preview, then call again with the same arguments and confirm: true. " + untrustedRadarr,
			Annotations: ann("Add a movie", false)}, ownTool(AppRadarr, w.addMovie))
		sdk.AddTool(srv, &sdk.Tool{Name: "edit_movie", Title: "Edit a movie",
			Description: "Change a movie's quality_profile or minimum_availability (tba, announced, in_cinemas, released), only as the user asked. Without confirm it only previews what differs; show it and confirm only when the user agrees. " + untrustedRadarr,
			Annotations: ann("Edit a movie", false)}, ownTool(AppRadarr, w.editMovie))
	}
	if del {
		sdk.AddTool(srv, &sdk.Tool{Name: "delete_movie", Title: "Delete a movie",
			Description: "Delete a movie from Radarr, only one the user named. First call without confirm: the preview has the title, path, size, recycle bin and a question. Put the question to the user word for word and wait for their yes; only then call again with confirm: true. With delete_files the folder goes too, permanently when no recycle bin is set. " + untrustedRadarr,
			Annotations: ann("Delete a movie", true)}, ownTool(AppRadarr, w.deleteMovie))
	}
}
