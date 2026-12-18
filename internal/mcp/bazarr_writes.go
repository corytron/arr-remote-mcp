package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/bazarr"
	"github.com/corytron/arr-remote-mcp/internal/oauth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Bazarr's write tools (multi-app.md §5.2, §5.4): download_subtitles,
// search_missing_subtitles and set_subtitle_profile. Each checks the write
// scope first, previews without confirm, and on confirm takes the lock of
// its series, episode or movie.

// Status of a confirmed write (multi-app.md §5.4).
const (
	statusDone   = "done"
	statusQueued = "queued"
)

// await runs call against Bazarr and waits for it at most b.wait: the
// waiting rule of multi-app.md §5.4. The call runs in a goroutine with a
// context that is not the tool call's, so it goes on when this call has
// answered; release (the write's lock) is given up only when it has ended,
// however long that takes. A write is never retried. ended is false when it
// had not finished in time; its outcome is then only logged, when it comes.
func (b *bazarrTools) await(ctx context.Context, req *sdk.CallToolRequest, tool string, attrs []any, release func(), call func(context.Context) error) (ended bool, err error) {
	bg := b.bg
	if bg == nil {
		bg = context.Background()
	}
	cctx, cancel := context.WithTimeout(bg, bazarr.WriteTimeout)
	client := clientOf(req)
	b.log.Warn(tool+" start", append(slices.Clone(attrs), "app", AppBazarr, "client_id", client)...)
	res := make(chan error, 1)
	began := time.Now()
	go func() {
		defer cancel()
		// A panic here would end the process: it is logged, the lock is
		// freed and the caller gets an internal error instead.
		err := func() (err error) {
			defer func() {
				if p := recover(); p != nil {
					b.log.Error(tool+" panic", "app", AppBazarr, "panic", fmt.Sprint(p))
					err = errors.New("panic in a Bazarr write")
				}
			}()
			return call(cctx)
		}()
		release()
		outcome := "done"
		if err != nil {
			outcome = "error"
		}
		b.log.Warn(tool+" finish", append(slices.Clone(attrs), "app", AppBazarr, "outcome", outcome, "kind", bazarr.KindOf(err), "seconds", int(time.Since(began).Seconds()), "client_id", client)...)
		res <- err
	}()
	timer := time.NewTimer(b.wait)
	defer timer.Stop()
	select {
	case err := <-res:
		return true, err
	case <-timer.C:
		return false, nil
	case <-ctx.Done():
		return false, nil
	}
}

// enabledCodes lists the codes of the enabled languages, for an error.
func enabledCodes(ls []bazarr.Language) string {
	codes := make([]string, 0, len(ls))
	for _, l := range ls {
		codes = append(codes, l.Code2)
	}
	return strings.Join(codes, ", ")
}

// ---- download_subtitles ----

// DownloadSubtitlesIn is the download_subtitles input.
type DownloadSubtitlesIn struct {
	SeriesID        int    `json:"series_id,omitempty" jsonschema:"Sonarr's series id, with episode_id"`
	EpisodeID       int    `json:"episode_id,omitempty" jsonschema:"Sonarr's episode id; give this with series_id, or movie_id"`
	MovieID         int    `json:"movie_id,omitempty" jsonschema:"Radarr's movie id"`
	Language        string `json:"language,omitempty" jsonschema:"required: 2-letter code of an enabled language, e.g. en"`
	HearingImpaired bool   `json:"hearing_impaired,omitempty" jsonschema:"a hearing-impaired subtitle"`
	Forced          bool   `json:"forced,omitempty" jsonschema:"a forced (foreign parts only) subtitle"`
	Confirm         bool   `json:"confirm,omitempty" jsonschema:"true: do it, only after the user agreed to the preview; otherwise preview only"`
}

// DownloadSubtitlesOut is the download_subtitles output.
type DownloadSubtitlesOut struct {
	AppOut
	Confirmed       bool     `json:"confirmed"`
	SeriesID        int      `json:"series_id,omitzero"`
	EpisodeID       int      `json:"episode_id,omitzero"`
	MovieID         int      `json:"movie_id,omitzero"`
	Title           string   `json:"title" jsonschema:"the episode or movie; untrusted text"`
	Language        string   `json:"language" jsonschema:"2-letter code"`
	LanguageName    string   `json:"language_name" jsonschema:"untrusted text"`
	Forced          bool     `json:"forced"`
	HearingImpaired bool     `json:"hearing_impaired"`
	State           string   `json:"state,omitempty" jsonschema:"in a preview: missing, present or not_in_profile"`
	Effects         []string `json:"effects,omitzero" jsonschema:"in a preview: what it will do"`
	Status          string   `json:"status,omitempty" jsonschema:"after a confirm: done or queued"`
	Note            string   `json:"note,omitempty"`
}

// subtitleState says whether a video has or lacks a subtitle of a kind.
func subtitleState(subs []bazarr.Subtitle, missing []bazarr.SubLang, code string, forced, hi bool) string {
	if slices.ContainsFunc(subs, func(s bazarr.Subtitle) bool {
		return strings.EqualFold(s.Code2, code) && s.Forced == forced && s.HI == hi
	}) {
		return "present"
	}
	if slices.ContainsFunc(missing, func(s bazarr.SubLang) bool {
		return strings.EqualFold(s.Code2, code) && s.Forced == forced && s.HI == hi
	}) {
		return "missing"
	}
	return "not_in_profile"
}

func (b *bazarrTools) downloadSubtitles(ctx context.Context, req *sdk.CallToolRequest, in DownloadSubtitlesIn) (*sdk.CallToolResult, DownloadSubtitlesOut, error) {
	const tool = "download_subtitles"
	fail := func(err error) (*sdk.CallToolResult, DownloadSubtitlesOut, error) {
		return nil, DownloadSubtitlesOut{}, err
	}
	if err := needScope(req, oauth.Scope(AppBazarr, "write")); err != nil {
		return fail(err)
	}
	movie := in.MovieID > 0
	switch {
	case in.SeriesID < 0 || in.EpisodeID < 0 || in.MovieID < 0:
		return fail(&toolError{CodeInvalidInput, "series_id, episode_id and movie_id must be positive ids."})
	case movie && (in.SeriesID > 0 || in.EpisodeID > 0):
		return fail(&toolError{CodeInvalidInput, "Give one target: episode_id with series_id, or movie_id."})
	case !movie && in.EpisodeID == 0:
		return fail(&toolError{CodeInvalidInput, "Give one target: episode_id with series_id (Sonarr's ids), or movie_id (Radarr's id)."})
	case !movie && in.SeriesID == 0:
		return fail(&toolError{CodeInvalidInput, "episode_id needs its series_id too: Bazarr's episode download takes both."})
	}
	lang := strings.ToLower(strings.TrimSpace(in.Language))
	if lang == "" {
		return fail(&toolError{CodeInvalidInput, "language is required: the 2-letter code of an enabled language (list_subtitle_profiles lists them)."})
	}
	key := "episode:" + strconv.Itoa(in.EpisodeID)
	if movie {
		key = "movie:" + strconv.Itoa(in.MovieID)
	}
	handed := false
	if in.Confirm {
		if !b.locks.tryLock(key) {
			return fail(busy("this item"))
		}
		defer func() {
			if !handed {
				b.locks.unlock(key)
			}
		}()
	}

	// The target and the enabled languages, read side by side.
	var (
		title string
		subs  []bazarr.Subtitle
		miss  []bazarr.SubLang
		langs []bazarr.Language
		errs  [3]error
	)
	forEachLimit(2, 0, func(i int) {
		if i == 1 {
			langs, errs[1] = b.c.Languages(ctx)
			return
		}
		if movie {
			var m bazarr.MovieSubtitles
			m, errs[0] = b.c.Movie(ctx, in.MovieID)
			if errs[0] == nil {
				title = Sanitize(m.Title)
				if m.Year > 0 {
					title += " (" + strconv.Itoa(m.Year) + ")"
				}
				subs, miss = m.Subtitles, m.Missing
			}
			return
		}
		var si bazarr.SeriesInfo
		if si, errs[0] = b.c.Series(ctx, in.SeriesID); errs[0] != nil {
			return
		}
		var eps []bazarr.EpisodeSubtitles
		if eps, errs[2] = b.c.Episodes(ctx, in.SeriesID, nil); errs[2] != nil {
			return
		}
		for _, e := range eps {
			if e.EpisodeID == in.EpisodeID {
				title = fmt.Sprintf("%s S%02dE%02d %s", Sanitize(si.Title), e.Season, e.Episode, Sanitize(e.Title))
				subs, miss = e.Subtitles, e.Missing
				return
			}
		}
		errs[2] = &toolError{CodeNotFound, "Bazarr has no episode " + strconv.Itoa(in.EpisodeID) + " in series " + strconv.Itoa(in.SeriesID) + "."}
	})
	if errs[0] != nil {
		what := "series " + strconv.Itoa(in.SeriesID)
		if movie {
			what = "movie " + strconv.Itoa(in.MovieID)
		}
		return fail(b.err(tool, what, errs[0]))
	}
	if te, ok := errs[2].(*toolError); ok {
		return fail(te)
	}
	for _, err := range []error{errs[1], errs[2]} {
		if err != nil {
			return fail(b.err(tool, "", err))
		}
	}
	var name string
	for _, l := range langs {
		if strings.EqualFold(l.Code2, lang) {
			name = Sanitize(l.Name)
		}
	}
	if name == "" {
		return fail(&toolError{CodeInvalidInput, "Language " + Sanitize(in.Language) + " is not enabled in Bazarr. Enabled: " + enabledCodes(langs) + "."})
	}

	state := subtitleState(subs, miss, lang, in.Forced, in.HearingImpaired)
	out := DownloadSubtitlesOut{SeriesID: in.SeriesID, EpisodeID: in.EpisodeID, MovieID: in.MovieID, Title: title, Language: lang, LanguageName: name,
		Forced: in.Forced, HearingImpaired: in.HearingImpaired}
	if !in.Confirm {
		out.State = state
		out.Effects = []string{"Bazarr asks its subtitle providers for the best " + name + " match and downloads it; this counts against provider limits."}
		switch state {
		case "present":
			out.Effects = append(out.Effects, "A "+name+" subtitle is already there, and the download may replace it.")
		case "not_in_profile":
			out.Effects = append(out.Effects, "The video's language profile does not ask for this subtitle, so Bazarr may not keep it.")
		}
		return nil, out, nil
	}
	attrs := []any{"movie_id", in.MovieID, "series_id", in.SeriesID, "episode_id", in.EpisodeID, "language", lang}
	call := func(c context.Context) error {
		return b.c.DownloadMovieSubtitle(c, in.MovieID, lang, in.Forced, in.HearingImpaired)
	}
	if !movie {
		call = func(c context.Context) error {
			return b.c.DownloadEpisodeSubtitle(c, in.SeriesID, in.EpisodeID, lang, in.Forced, in.HearingImpaired)
		}
	}
	handed = true
	ended, err := b.await(ctx, req, tool, attrs, func() { b.locks.unlock(key) }, call)
	if bazarr.KindOf(err) == bazarr.KindNotFound {
		// The item was read a moment ago: Bazarr's 404 here is its answer
		// when it finds no subtitle.
		return fail(&toolError{CodeNotFound, "Bazarr found no subtitle for it in that language (or no longer holds the item). Nothing was downloaded."})
	}
	if err != nil {
		return fail(b.err(tool, "", err))
	}
	out.Confirmed, out.Status = true, statusQueued
	if ended {
		out.Note = "Bazarr took the download. get_subtitles shows the result."
	} else {
		out.Note = "Bazarr is still working on the download. get_subtitles shows the result when it is done."
	}
	return nil, out, nil
}

// ---- search_missing_subtitles ----

// SearchMissingSubtitlesIn is the search_missing_subtitles input.
type SearchMissingSubtitlesIn struct {
	SeriesID int  `json:"series_id,omitempty" jsonschema:"Sonarr's series id; give this or movie_id"`
	MovieID  int  `json:"movie_id,omitempty" jsonschema:"Radarr's movie id"`
	Confirm  bool `json:"confirm,omitempty" jsonschema:"true: do it, only after the user agreed to the preview; otherwise preview only"`
}

// SearchMissingSubtitlesOut is the search_missing_subtitles output.
type SearchMissingSubtitlesOut struct {
	AppOut
	Confirmed    bool     `json:"confirmed"`
	SeriesID     int      `json:"series_id,omitzero"`
	MovieID      int      `json:"movie_id,omitzero"`
	Title        string   `json:"title" jsonschema:"untrusted text"`
	MissingCount int      `json:"missing_count" jsonschema:"series: episodes with a missing subtitle; movie: missing languages"`
	Effects      []string `json:"effects,omitzero" jsonschema:"in a preview: what it will do"`
	Status       string   `json:"status,omitempty" jsonschema:"after a confirm: done or queued"`
	Note         string   `json:"note,omitempty"`
}

func (b *bazarrTools) searchMissing(ctx context.Context, req *sdk.CallToolRequest, in SearchMissingSubtitlesIn) (*sdk.CallToolResult, SearchMissingSubtitlesOut, error) {
	const tool = "search_missing_subtitles"
	fail := func(err error) (*sdk.CallToolResult, SearchMissingSubtitlesOut, error) {
		return nil, SearchMissingSubtitlesOut{}, err
	}
	if err := needScope(req, oauth.Scope(AppBazarr, "write")); err != nil {
		return fail(err)
	}
	if err := oneTarget(in.SeriesID, in.MovieID); err != nil {
		return fail(err)
	}
	movie := in.MovieID > 0
	key, what := "series:"+strconv.Itoa(in.SeriesID), "series "+strconv.Itoa(in.SeriesID)
	if movie {
		key, what = "movie:"+strconv.Itoa(in.MovieID), "movie "+strconv.Itoa(in.MovieID)
	}
	handed := false
	if in.Confirm {
		if !b.locks.tryLock(key) {
			return fail(busy("this " + strings.Fields(what)[0]))
		}
		defer func() {
			if !handed {
				b.locks.unlock(key)
			}
		}()
	}
	out := SearchMissingSubtitlesOut{SeriesID: in.SeriesID, MovieID: in.MovieID}
	if movie {
		m, err := b.c.Movie(ctx, in.MovieID)
		if err != nil {
			return fail(b.err(tool, what, err))
		}
		out.Title, out.MissingCount = Sanitize(m.Title), len(m.Missing)
	} else {
		si, err := b.c.Series(ctx, in.SeriesID)
		if err != nil {
			return fail(b.err(tool, what, err))
		}
		out.Title, out.MissingCount = Sanitize(si.Title), si.EpisodeMissingCount
	}
	if !in.Confirm {
		out.Effects = []string{"Nothing is missing, so there is nothing to search for."}
		if out.MissingCount > 0 {
			out.Effects = []string{"Bazarr asks every subtitle provider for each missing subtitle of this " + strings.Fields(what)[0] + "; this counts against provider limits and can take a while."}
		}
		return nil, out, nil
	}
	if out.MissingCount == 0 {
		return fail(&toolError{CodeNothingToChange, "Nothing is missing for this " + strings.Fields(what)[0] + ". Nothing was sent to Bazarr."})
	}
	attrs := []any{"series_id", in.SeriesID, "movie_id", in.MovieID, "missing", out.MissingCount}
	call := func(c context.Context) error { return b.c.SearchMissingSeries(c, in.SeriesID) }
	if movie {
		call = func(c context.Context) error { return b.c.SearchMissingMovie(c, in.MovieID) }
	}
	handed = true
	ended, err := b.await(ctx, req, tool, attrs, func() { b.locks.unlock(key) }, call)
	if err != nil {
		return fail(b.err(tool, what, err))
	}
	out.Confirmed = true
	if ended {
		out.Status = statusDone
		return nil, out, nil
	}
	out.Status = statusQueued
	out.Note = "Bazarr is still searching its providers. get_subtitles shows the result when it is done."
	return nil, out, nil
}

// ---- set_subtitle_profile ----

// SetSubtitleProfileIn is the set_subtitle_profile input.
type SetSubtitleProfileIn struct {
	SeriesID int    `json:"series_id,omitempty" jsonschema:"Sonarr's series id; give this or movie_id"`
	MovieID  int    `json:"movie_id,omitempty" jsonschema:"Radarr's movie id"`
	Profile  string `json:"profile,omitempty" jsonschema:"required: a profile's name or id from list_subtitle_profiles, or none to clear it"`
	Confirm  bool   `json:"confirm,omitempty" jsonschema:"true: do it, only after the user agreed to the preview; otherwise preview only"`
}

// SetSubtitleProfileOut is the set_subtitle_profile output.
type SetSubtitleProfileOut struct {
	AppOut
	Confirmed  bool   `json:"confirmed"`
	SeriesID   int    `json:"series_id,omitzero"`
	MovieID    int    `json:"movie_id,omitzero"`
	Title      string `json:"title" jsonschema:"untrusted text"`
	OldProfile string `json:"old_profile" jsonschema:"its name, or none; untrusted text"`
	NewProfile string `json:"new_profile" jsonschema:"its name, or none; after a confirm: as Bazarr now holds it; untrusted text"`
	Status     string `json:"status,omitempty" jsonschema:"after a confirm: done, or queued when Bazarr had not answered in time"`
	Note       string `json:"note,omitempty"`
}

// pickBazarrProfile finds a profile by name (case-insensitive) or id. A nil
// profile with ok is "none".
func pickBazarrProfile(ps []bazarr.Profile, want string) (p *bazarr.Profile, err error) {
	want = strings.TrimSpace(want)
	if strings.EqualFold(want, "none") {
		return nil, nil
	}
	for i, q := range ps {
		if strings.EqualFold(q.Name, want) {
			return &ps[i], nil
		}
	}
	if id, perr := strconv.Atoi(want); perr == nil {
		for i, q := range ps {
			if q.ID == id {
				return &ps[i], nil
			}
		}
	}
	names := make([]string, 0, len(ps))
	for _, q := range ps {
		names = append(names, Sanitize(q.Name))
	}
	return nil, &toolError{CodeInvalidInput, "No subtitle profile " + strconv.Quote(Sanitize(want)) + ". Choose one of: " + strings.Join(names, ", ") + ", or none."}
}

func profileName(ps []bazarr.Profile, id *int) string {
	if id == nil {
		return "none"
	}
	for _, p := range ps {
		if p.ID == *id {
			return Sanitize(p.Name)
		}
	}
	return "profile " + strconv.Itoa(*id)
}

func (b *bazarrTools) setProfile(ctx context.Context, req *sdk.CallToolRequest, in SetSubtitleProfileIn) (*sdk.CallToolResult, SetSubtitleProfileOut, error) {
	const tool = "set_subtitle_profile"
	fail := func(err error) (*sdk.CallToolResult, SetSubtitleProfileOut, error) {
		return nil, SetSubtitleProfileOut{}, err
	}
	if err := needScope(req, oauth.Scope(AppBazarr, "write")); err != nil {
		return fail(err)
	}
	if err := oneTarget(in.SeriesID, in.MovieID); err != nil {
		return fail(err)
	}
	if strings.TrimSpace(in.Profile) == "" {
		return fail(&toolError{CodeInvalidInput, "profile is required: a profile's name or id from list_subtitle_profiles, or none."})
	}
	movie := in.MovieID > 0
	key, what := "series:"+strconv.Itoa(in.SeriesID), "series "+strconv.Itoa(in.SeriesID)
	if movie {
		key, what = "movie:"+strconv.Itoa(in.MovieID), "movie "+strconv.Itoa(in.MovieID)
	}
	handed := false
	if in.Confirm {
		if !b.locks.tryLock(key) {
			return fail(busy("this " + strings.Fields(what)[0]))
		}
		defer func() {
			if !handed {
				b.locks.unlock(key)
			}
		}()
	}
	read := func() (title string, id *int, err error) {
		if movie {
			m, err := b.c.Movie(ctx, in.MovieID)
			return Sanitize(m.Title), m.ProfileID, err
		}
		s, err := b.c.Series(ctx, in.SeriesID)
		return Sanitize(s.Title), s.ProfileID, err
	}
	var (
		title string
		old   *int
		ps    []bazarr.Profile
		errs  [2]error
	)
	forEachLimit(2, 0, func(i int) {
		if i == 0 {
			title, old, errs[0] = read()
		} else {
			ps, errs[1] = b.c.Profiles(ctx)
		}
	})
	if errs[0] != nil {
		return fail(b.err(tool, what, errs[0]))
	}
	if errs[1] != nil {
		return fail(b.err(tool, "", errs[1]))
	}
	want, err := pickBazarrProfile(ps, in.Profile)
	if err != nil {
		return fail(err)
	}
	var wantID *int
	if want != nil {
		id := want.ID
		wantID = &id
	}
	out := SetSubtitleProfileOut{SeriesID: in.SeriesID, MovieID: in.MovieID, Title: title, OldProfile: profileName(ps, old), NewProfile: profileName(ps, wantID)}
	if !in.Confirm {
		return nil, out, nil
	}
	if (old == nil && wantID == nil) || (old != nil && wantID != nil && *old == *wantID) {
		return fail(&toolError{CodeNothingToChange, "It already has this profile (" + out.OldProfile + "). Nothing was sent to Bazarr."})
	}
	// The waiting rule (design §5.7): the call runs on its own context and
	// keeps the lock until it ends, so a cancelled tool call cannot leave a
	// change half reported.
	attrs := []any{"series_id", in.SeriesID, "movie_id", in.MovieID}
	call := func(c context.Context) error { return b.c.SetSeriesProfile(c, in.SeriesID, wantID) }
	if movie {
		call = func(c context.Context) error { return b.c.SetMovieProfile(c, in.MovieID, wantID) }
	}
	handed = true
	ended, err := b.await(ctx, req, tool, attrs, func() { b.locks.unlock(key) }, call)
	if err != nil {
		return fail(b.err(tool, what, err))
	}
	out.Confirmed = true
	if !ended {
		out.Status = statusQueued
		out.Note = "Bazarr has not answered yet. get_subtitles shows the profile it holds."
		return nil, out, nil
	}
	// The change is made: a failed re-read must not turn it into an error.
	out.Status = statusDone
	_, now, err := read()
	if err != nil {
		out.Note = "The change was sent, but Bazarr could not be read back; get_subtitles shows the profile it holds."
		return nil, out, nil
	}
	out.NewProfile = profileName(ps, now)
	if (now == nil) != (wantID == nil) || (now != nil && *now != *wantID) {
		out.Note = "Bazarr does not show the new profile yet; get_subtitles shows what it holds."
	}
	return nil, out, nil
}

// registerWrites registers Bazarr's three write tools.
func (b *bazarrTools) registerWrites(s *sdk.Server) {
	f := false
	ann := func(title string, open bool) *sdk.ToolAnnotations {
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: &f, OpenWorldHint: &open}
	}
	sdk.AddTool(s, &sdk.Tool{Name: "download_subtitles", Title: "Download a subtitle",
		Description: "Have Bazarr fetch the best subtitle in one language for one episode (series_id with episode_id) or movie (movie_id), only as the user asked. Without confirm it previews; show it, then confirm: true. It may replace an existing subtitle. status queued: Bazarr is on it. " + untrustedBazarr,
		Annotations: ann("Download a subtitle", true)}, ownTool(AppBazarr, b.downloadSubtitles))
	sdk.AddTool(s, &sdk.Tool{Name: "search_missing_subtitles", Title: "Search for missing subtitles",
		Description: "Have Bazarr search its providers for every missing subtitle of one series (series_id) or movie (movie_id), only as asked. Without confirm it previews; show it, then confirm: true. It counts against provider limits and can take minutes: queued means Bazarr is still at it. " + untrustedBazarr,
		Annotations: ann("Search for missing subtitles", true)}, ownTool(AppBazarr, b.searchMissing))
	sdk.AddTool(s, &sdk.Tool{Name: "set_subtitle_profile", Title: "Set a subtitle profile",
		Description: "Set the language profile of one series (series_id) or movie (movie_id) in Bazarr, by the profile's name or id from list_subtitle_profiles, or none to clear it, only as the user asked. Without confirm it previews the old and new profile; show it, then confirm: true. " + untrustedBazarr,
		Annotations: ann("Set a subtitle profile", false)}, ownTool(AppBazarr, b.setProfile))
}
