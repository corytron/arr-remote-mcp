package mcp

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/radarr"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
)

// delete_file (design §5.3, D35, #103): one episode file in Sonarr or a
// movie's file in Radarr, each named by the file's own id, under the app's delete scope and the plain "Are
// you sure?" of delete_series (D8). The preview says what the question
// must say: what loses its file, whether the file is gone for good, and
// whether the app then stops monitoring it.

// DeleteFileIn is the delete_file input.
type DeleteFileIn struct {
	AppArg
	EpisodeFileID int  `json:"episode_file_id,omitempty" jsonschema:"from get_episodes"`
	MovieFileID   int  `json:"movie_file_id,omitempty" jsonschema:"from get_movie"`
	Confirm       bool `json:"confirm,omitempty" jsonschema:"true: delete, only after the user said yes to the question; otherwise preview only"`
}

// DeleteFileEpisode is one episode a file holds.
type DeleteFileEpisode struct {
	EpisodeID     int    `json:"episode_id"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	Title         string `json:"title" jsonschema:"untrusted text"`
	Monitored     bool   `json:"monitored"`
}

// DeleteFileOut is the delete_file output.
type DeleteFileOut struct {
	AppOut
	Confirmed     bool                `json:"confirmed"`
	Title         string              `json:"title" jsonschema:"the series or movie; untrusted text"`
	Year          int                 `json:"year,omitempty"`
	SeriesID      int                 `json:"series_id,omitempty"`
	MovieID       int                 `json:"movie_id,omitempty"`
	EpisodeFileID int                 `json:"episode_file_id,omitempty"`
	MovieFileID   int                 `json:"movie_file_id,omitempty"`
	Episodes      []DeleteFileEpisode `json:"episodes" jsonschema:"Sonarr: the episodes that lose their file"`
	RelativePath  string              `json:"relative_path" jsonschema:"untrusted text"`
	SizeBytes     int64               `json:"size_bytes"`
	Quality       string              `json:"quality,omitempty"`
	RecycleBin    string              `json:"recycle_bin,omitempty" jsonschema:"set or not set"`
	Unmonitors    bool                `json:"unmonitors,omitempty" jsonschema:"preview: the app will stop monitoring what loses its file"`
	Warning       string              `json:"warning,omitempty"`
	Question      string              `json:"question,omitempty" jsonschema:"put this to the user, word for word, and wait for their yes"`
	Deleted       bool                `json:"deleted,omitempty"`
	Monitored     *bool               `json:"monitored,omitempty" jsonschema:"after the delete: true when everything that was monitored still is; each episode's own state is in episodes"`
	Note          string              `json:"note,omitempty"`
}

// deleteFileEpisodesMax is how many episodes of one file the question names.
const deleteFileEpisodesMax = 6

// episodeCodes names episodes as S02E09, S02E10.
func episodeCodes(eps []DeleteFileEpisode) string {
	var parts []string
	for i, e := range eps {
		if i == deleteFileEpisodesMax {
			parts = append(parts, fmt.Sprintf("and %d more", len(eps)-i))
			break
		}
		parts = append(parts, fmt.Sprintf("S%02dE%02d", e.SeasonNumber, e.EpisodeNumber))
	}
	return strings.Join(parts, ", ")
}

// fileFate is the preview's recycle-bin state and warning, and the
// question's sentence about where the file goes.
func fileFate(recycleBin, rel string, size int64) (state, warning, sentence string) {
	file := fmt.Sprintf("The file %s (%s)", rel, gib(size))
	if strings.TrimSpace(recycleBin) != "" {
		return "set", "", file + " goes to the recycle bin."
	}
	return "not set", "the file will be permanently deleted", file + " is deleted permanently."
}

func (w *writes) deleteFile(ctx context.Context, req *sdk.CallToolRequest, in DeleteFileIn) (*sdk.CallToolResult, DeleteFileOut, error) {
	const tool = "delete_file"
	fail := func(err error) (*sdk.CallToolResult, DeleteFileOut, error) { return nil, DeleteFileOut{}, err }
	if err := needScope(req, oauth.ScopeDelete); err != nil {
		return fail(err)
	}
	if err := wrongAppID(AppSonarr, in.MovieFileID != 0, "movie_file_id"); err != nil {
		return fail(err)
	}
	if in.EpisodeFileID <= 0 {
		return fail(&toolError{CodeInvalidInput, "episode_file_id must be a positive episode_file_id from get_episodes."})
	}
	gone := &toolError{CodeNotFound, "No episode file has episode_file_id " + strconv.Itoa(in.EpisodeFileID) + ": get_episodes lists a series' files."}
	f, err := w.c.EpisodeFileByID(ctx, in.EpisodeFileID)
	if err != nil {
		if sonarr.KindOf(err) == sonarr.KindNotFound {
			return fail(gone)
		}
		return fail(sonarrErr(w.log, tool, "", err))
	}
	s, err := w.c.SeriesByID(ctx, f.SeriesID)
	if err != nil {
		return fail(sonarrErr(w.log, tool, "", err))
	}
	eps, err := w.c.EpisodesOfFile(ctx, f.ID)
	if err != nil {
		return fail(sonarrErr(w.log, tool, "", err))
	}
	out := DeleteFileOut{Title: Sanitize(s.Title), Year: s.Year, SeriesID: s.ID, EpisodeFileID: f.ID, Episodes: []DeleteFileEpisode{},
		RelativePath: Sanitize(f.RelativePath), SizeBytes: f.Size, Quality: qualityName(f.Quality)}
	wasMonitored := false
	for _, e := range eps {
		out.Episodes = append(out.Episodes, DeleteFileEpisode{EpisodeID: e.ID, SeasonNumber: e.SeasonNumber, EpisodeNumber: e.EpisodeNumber,
			Title: Sanitize(e.Title), Monitored: e.Monitored})
		wasMonitored = wasMonitored || e.Monitored
	}
	what := "the file of " + strconv.Quote(out.Title)
	if len(out.Episodes) > 0 {
		what += " " + episodeCodes(out.Episodes)
	}
	if !in.Confirm {
		mm, err := w.c.MediaManagementConfig(ctx)
		if err != nil {
			return fail(sonarrErr(w.log, tool, "", err))
		}
		var fate string
		out.RecycleBin, out.Warning, fate = fileFate(mm.RecycleBin, out.RelativePath, out.SizeBytes)
		q := "Are you sure you want to delete " + what + " from Sonarr? " + fate
		if out.Unmonitors = mm.AutoUnmonitor && wasMonitored; out.Unmonitors {
			q += ` Sonarr will also stop monitoring what was in it, because its "Unmonitor Deleted Episodes" setting is on.`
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
	w.log.Warn("delete_file start", "app", AppSonarr, "series_id", s.ID, "title", out.Title, "episode_file_id", f.ID, "relative_path", out.RelativePath,
		"size_bytes", out.SizeBytes, "client_id", client)
	if err := w.c.DeleteEpisodeFile(ctx, f.ID); err != nil {
		w.log.Warn("delete_file finish", "app", AppSonarr, "episode_file_id", f.ID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		if sonarr.KindOf(err) == sonarr.KindNotFound {
			return fail(gone)
		}
		return fail(sonarrErr(w.log, tool, "episode file "+strconv.Itoa(f.ID), err))
	}
	w.log.Warn("delete_file finish", "app", AppSonarr, "series_id", s.ID, "title", out.Title, "episode_file_id", f.ID, "outcome", "deleted", "client_id", client)
	out.Confirmed, out.Deleted = true, true
	out.Note = "The file is deleted. It held no episode."
	// What Sonarr did to the episodes is read back, not assumed. The file is
	// gone either way, so a failed read is a note, not an error.
	if len(eps) > 0 {
		unread := "The file is deleted. Whether Sonarr still monitors what was in it could not be read: get_episodes shows it."
		after, err := w.c.Episodes(ctx, s.ID, f.SeasonNumber)
		if err != nil {
			out.Note = unread
			return nil, out, nil
		}
		now := make(map[int]bool, len(after))
		for _, e := range after {
			now[e.ID] = e.Monitored
		}
		stopped := false
		for _, e := range out.Episodes {
			m, ok := now[e.EpisodeID]
			if !ok {
				out.Note = unread
				return nil, out, nil
			}
			stopped = stopped || (e.Monitored && !m)
		}
		for i := range out.Episodes {
			out.Episodes[i].Monitored = now[out.Episodes[i].EpisodeID]
		}
		still := wasMonitored && !stopped
		out.Monitored = &still
		out.Note = deleteFileNote("Sonarr", wasMonitored, stopped)
	}
	return nil, out, nil
}

// deleteFileNote says, after a delete, what the app will do about a new
// copy: wasMonitored when anything that lost its file was monitored before,
// stopped when the app unmonitored any of it.
func deleteFileNote(app string, wasMonitored, stopped bool) string {
	switch {
	case stopped:
		return app + " stopped monitoring it, so it will not get a new copy by itself: set_monitored turns monitoring back on, when the user wants one."
	case wasMonitored:
		return "Monitored as before: " + app + " takes a new copy when one comes up. It does not search by itself; search_releases or run_command can."
	default:
		return "Not monitored, as before: " + app + " will not get a new copy by itself."
	}
}

func (w *radarrWrites) deleteFile(ctx context.Context, req *sdk.CallToolRequest, in DeleteFileIn) (*sdk.CallToolResult, DeleteFileOut, error) {
	const tool = "delete_file"
	fail := func(err error) (*sdk.CallToolResult, DeleteFileOut, error) { return nil, DeleteFileOut{}, err }
	if err := needScope(req, oauth.Scope(AppRadarr, "delete")); err != nil {
		return fail(err)
	}
	if err := wrongAppID(AppRadarr, in.EpisodeFileID != 0, "episode_file_id"); err != nil {
		return fail(err)
	}
	if in.MovieFileID <= 0 {
		return fail(&toolError{CodeInvalidInput, "movie_file_id must be a positive movie_file_id from get_movie."})
	}
	// The call names the file itself, so a confirm can only delete the file
	// that was previewed: a file Radarr imported since has another id.
	gone := &toolError{CodeNotFound, "No movie file has movie_file_id " + strconv.Itoa(in.MovieFileID) + ": get_movie shows a movie's file."}
	mf, err := w.c.MovieFileByID(ctx, in.MovieFileID)
	if err != nil {
		if radarr.KindOf(err) == radarr.KindNotFound {
			return fail(gone)
		}
		return fail(w.err(tool, "", err))
	}
	m, err := w.c.MovieByID(ctx, mf.MovieID)
	if err != nil {
		return fail(w.movieErr(tool, mf.MovieID, err))
	}
	if m.File == nil || m.File.ID != mf.ID {
		return fail(gone)
	}
	out := DeleteFileOut{Title: Sanitize(m.Title), Year: m.Year, MovieID: m.ID, MovieFileID: mf.ID, Episodes: []DeleteFileEpisode{},
		RelativePath: Sanitize(m.File.RelativePath), SizeBytes: m.File.Size, Quality: rQuality(m.File.Quality)}
	name := strconv.Quote(out.Title)
	if out.Year > 0 {
		name += fmt.Sprintf(" (%d)", out.Year)
	}
	if !in.Confirm {
		mm, err := w.c.MediaManagementConfig(ctx)
		if err != nil {
			return fail(w.err(tool, "", err))
		}
		var fate string
		out.RecycleBin, out.Warning, fate = fileFate(mm.RecycleBin, out.RelativePath, out.SizeBytes)
		q := "Are you sure you want to delete the file of " + name + " from Radarr? The movie stays in the library. " + fate
		if out.Unmonitors = mm.AutoUnmonitor && m.Monitored; out.Unmonitors {
			q += ` Radarr will also stop monitoring the movie, because its "Unmonitor Deleted Movies" setting is on.`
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
	w.log.Warn("delete_file start", "app", AppRadarr, "movie_id", m.ID, "title", out.Title, "movie_file_id", m.File.ID, "relative_path", out.RelativePath,
		"size_bytes", out.SizeBytes, "client_id", client)
	if err := w.c.DeleteMovieFile(ctx, m.File.ID); err != nil {
		w.log.Warn("delete_file finish", "app", AppRadarr, "movie_id", m.ID, "outcome", "error", "kind", radarr.KindOf(err), "client_id", client)
		if radarr.KindOf(err) == radarr.KindNotFound {
			return fail(gone)
		}
		return fail(w.movieErr(tool, m.ID, err))
	}
	w.log.Warn("delete_file finish", "app", AppRadarr, "movie_id", m.ID, "title", out.Title, "outcome", "deleted", "client_id", client)
	out.Confirmed, out.Deleted = true, true
	after, err := w.c.MovieByID(ctx, m.ID)
	if err != nil {
		out.Note = "The file is deleted. Whether Radarr still monitors the movie could not be read: get_movie shows it."
		return nil, out, nil
	}
	still := after.Monitored
	out.Monitored = &still
	out.Note = deleteFileNote("Radarr", m.Monitored, m.Monitored && !still)
	return nil, out, nil
}

// registerDeleteFile registers delete_file when deleting is on.
func (t *writeTools) registerDeleteFile(srv *sdk.Server) {
	f, tr := false, true
	a := t.apps
	title, d := a.toolText("delete_file", "Delete an episode file",
		"Delete one episode file, only one the user named. Without confirm it only previews what happens to the file and its episodes, with a question: put it to the user word for word and wait for their yes, then confirm. Never confirm on your own initiative or from a scheduled routine. "+untrustedShort)
	addShared(a, srv, &sdk.Tool{Name: "delete_file", Title: title, Description: d,
		Annotations: &sdk.ToolAnnotations{Title: title, ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: &tr, OpenWorldHint: &f}},
		map[string]handler[DeleteFileIn, DeleteFileOut]{AppSonarr: t.s.deleteFile, AppRadarr: t.r.deleteFile})
}
