package bazarr

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
)

// Writes (research note §1.1 to §1.3, §5, §10). There are three, each one
// narrow call that changes one item, is never retried (only a GET is) and
// holds the connection for as long as Bazarr does: each takes its deadline
// from ctx (WriteTimeout caps a ctx that has none). A call that ran out of
// time is reported as KindUnreachable with TimedOut(err) true: the request
// may still have reached Bazarr and queued its work, so the caller reads the
// item before it tries again. Bazarr answers 204 with no body and no job id:
// "no error" means the call was accepted, not that a subtitle was found.
//
// Never sent, so no method for them: the series/movie actions search-wanted
// (every wanted item), scan-disk and sync; uploads; deleting a subtitle file;
// blacklist; translate, sync or any other change of a subtitle file; the
// manual provider downloads; /providers reset; the jobs queue; settings,
// restart, shutdown, backups, logs.

// actionSearchMissing is the one PATCH action the client can send.
const actionSearchMissing = "search-missing"

// langCode is a Bazarr language code: two or three letters, with an optional
// regional suffix ("pt-BR"), or one of its own ("ea", "spl").
var langCode = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,4})?$`)

func flag(b bool) string {
	if b {
		return "True"
	}
	return "False"
}

func (c *Client) write(ctx context.Context, method, path string, q url.Values) error {
	return c.Do(ctx, method, path, q, nil, nil, WriteTimeout)
}

// DownloadEpisodeSubtitle is PATCH /episodes/subtitles: ask Bazarr to search
// its providers for one subtitle of one episode in one language and download
// the best match. language is the code in the episode's missing list.
func (c *Client) DownloadEpisodeSubtitle(ctx context.Context, seriesID, episodeID int, language string, forced, hi bool) error {
	if seriesID <= 0 || episodeID <= 0 {
		return errors.New("bazarr: series and episode ids must be positive")
	}
	if !langCode.MatchString(language) {
		return errors.New("bazarr: not a language code")
	}
	q := url.Values{}
	q.Set("seriesid", strconv.Itoa(seriesID))
	q.Set("episodeid", strconv.Itoa(episodeID))
	q.Set("language", language)
	q.Set("forced", flag(forced))
	q.Set("hi", flag(hi))
	return c.write(ctx, http.MethodPatch, "/episodes/subtitles", q)
}

// DownloadMovieSubtitle is PATCH /movies/subtitles: the same for one movie.
func (c *Client) DownloadMovieSubtitle(ctx context.Context, movieID int, language string, forced, hi bool) error {
	if movieID <= 0 {
		return errors.New("bazarr: movie id must be positive")
	}
	if !langCode.MatchString(language) {
		return errors.New("bazarr: not a language code")
	}
	q := url.Values{}
	q.Set("radarrid", strconv.Itoa(movieID))
	q.Set("language", language)
	q.Set("forced", flag(forced))
	q.Set("hi", flag(hi))
	return c.write(ctx, http.MethodPatch, "/movies/subtitles", q)
}

// SearchMissingSeries is PATCH /series?seriesid=N&action=search-missing: search
// the providers for every missing subtitle of one series. It can be slow, and
// it can use up a provider's daily quota.
func (c *Client) SearchMissingSeries(ctx context.Context, seriesID int) error {
	if seriesID <= 0 {
		return errors.New("bazarr: series id must be positive")
	}
	q := url.Values{}
	q.Set("seriesid", strconv.Itoa(seriesID))
	q.Set("action", actionSearchMissing)
	return c.write(ctx, http.MethodPatch, "/series", q)
}

// SearchMissingMovie is PATCH /movies?radarrid=N&action=search-missing.
func (c *Client) SearchMissingMovie(ctx context.Context, movieID int) error {
	if movieID <= 0 {
		return errors.New("bazarr: movie id must be positive")
	}
	q := url.Values{}
	q.Set("radarrid", strconv.Itoa(movieID))
	q.Set("action", actionSearchMissing)
	return c.write(ctx, http.MethodPatch, "/movies", q)
}

// SetSeriesProfile is POST /series?seriesid=N&profileid=P: set one series'
// language profile. A nil profileID clears it ("none"): nothing is then
// missing for that series.
func (c *Client) SetSeriesProfile(ctx context.Context, seriesID int, profileID *int) error {
	if seriesID <= 0 {
		return errors.New("bazarr: series id must be positive")
	}
	if err := checkProfile(profileID); err != nil {
		return err
	}
	q := url.Values{}
	q.Set("seriesid", strconv.Itoa(seriesID))
	q.Set("profileid", profileParam(profileID))
	return c.write(ctx, http.MethodPost, "/series", q)
}

// SetMovieProfile is POST /movies?radarrid=N&profileid=P; nil clears it.
func (c *Client) SetMovieProfile(ctx context.Context, movieID int, profileID *int) error {
	if movieID <= 0 {
		return errors.New("bazarr: movie id must be positive")
	}
	if err := checkProfile(profileID); err != nil {
		return err
	}
	q := url.Values{}
	q.Set("radarrid", strconv.Itoa(movieID))
	q.Set("profileid", profileParam(profileID))
	return c.write(ctx, http.MethodPost, "/movies", q)
}

// checkProfile rejects a negative profile id.
func checkProfile(id *int) error {
	if id != nil && *id < 0 {
		return errors.New("bazarr: profile id must not be negative")
	}
	return nil
}

func profileParam(id *int) string {
	if id == nil {
		return "none"
	}
	return strconv.Itoa(*id)
}
