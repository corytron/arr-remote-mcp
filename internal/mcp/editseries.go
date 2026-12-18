package mcp

import (
	"context"
	"strconv"
	"strings"

	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// edit_series (design §5.3, D21): change a series' type, quality profile or
// season-folder setting through PUT /series/editor, which applies only the
// fields sent. Never PUT /series/{id}, a full replace (D18).

// EditSeriesIn is the edit_series input.
type EditSeriesIn struct {
	SeriesID       int    `json:"series_id" jsonschema:"the series id from list_series"`
	SeriesType     string `json:"series_type,omitempty" jsonschema:"standard, daily or anime"`
	QualityProfile string `json:"quality_profile,omitempty" jsonschema:"profile name or id"`
	SeasonFolder   *bool  `json:"season_folder,omitempty" jsonschema:"use season folders"`
	Confirm        bool   `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// EditSeriesOut is the edit_series output.
type EditSeriesOut struct {
	AppOut
	Confirmed  bool     `json:"confirmed"`
	SeriesID   int      `json:"series_id"`
	Title      string   `json:"title" jsonschema:"untrusted text"`
	Changes    []string `json:"changes" jsonschema:"only what differs, e.g. \"series_type: anime → standard\" (a profile name is untrusted text). After a confirm: the changes as Sonarr now stores them"`
	NotApplied []string `json:"not_applied" jsonschema:"after a confirm: planned changes that Sonarr does not show as stored; empty when all applied"`
	Note       string   `json:"note,omitempty" jsonschema:"what the change does not do by itself"`
}

// typeNote goes with a series_type change: the type decides how Sonarr
// searches and names, and the edit starts neither.
const typeNote = "The type decides how Sonarr searches for and names episodes. This starts no search and renames nothing: run_command searches, rename_files shows names that would change."

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (w *writes) editSeries(ctx context.Context, req *sdk.CallToolRequest, in EditSeriesIn) (*sdk.CallToolResult, EditSeriesOut, error) {
	fail := func(err error) (*sdk.CallToolResult, EditSeriesOut, error) { return nil, EditSeriesOut{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if in.SeriesID <= 0 {
		return fail(&toolError{CodeInvalidInput, "series_id must be a positive series id from list_series."})
	}
	in.QualityProfile = strings.TrimSpace(in.QualityProfile)
	if in.SeriesType == "" && in.QualityProfile == "" && in.SeasonFolder == nil {
		return fail(&toolError{CodeInvalidInput, "Give at least one of series_type, quality_profile or season_folder."})
	}
	if t := in.SeriesType; t != "" && t != "standard" && t != "daily" && t != "anime" {
		return fail(&toolError{CodeInvalidInput, "series_type must be standard, daily or anime."})
	}
	if in.Confirm {
		key := "series:" + strconv.Itoa(in.SeriesID)
		if !w.locks.tryLock(key) {
			return fail(busy("this series"))
		}
		defer w.locks.unlock(key)
	}
	load := func() (sonarr.Series, error) {
		s, err := w.c.SeriesByID(ctx, in.SeriesID)
		if err != nil {
			if sonarr.KindOf(err) == sonarr.KindNotFound {
				return s, unknownSeries(in.SeriesID)
			}
			return s, sonarrErr(w.log, "edit_series", "", err)
		}
		return s, nil
	}
	s, err := load()
	if err != nil {
		return fail(err)
	}

	// The plan: only what differs, each with a check for the re-read.
	var edit sonarr.SeriesEdit
	var changes []string
	var check []func(sonarr.Series) bool
	if in.SeriesType != "" && in.SeriesType != s.SeriesType {
		edit.SeriesType = in.SeriesType
		from := Sanitize(s.SeriesType)
		if from == "" {
			from = "unknown"
		}
		changes = append(changes, "series_type: "+from+" → "+in.SeriesType)
		check = append(check, func(x sonarr.Series) bool { return x.SeriesType == in.SeriesType })
	}
	if in.QualityProfile != "" {
		profiles, err := w.c.QualityProfiles(ctx)
		if err != nil {
			return fail(sonarrErr(w.log, "edit_series", "", err))
		}
		p, err := pickProfile(profiles, in.QualityProfile)
		if err != nil {
			return fail(err)
		}
		if p.ID != s.QualityProfileID {
			from := "profile " + strconv.Itoa(s.QualityProfileID)
			for _, q := range profiles {
				if q.ID == s.QualityProfileID {
					from = Sanitize(q.Name)
				}
			}
			edit.QualityProfileID = p.ID
			changes = append(changes, "quality_profile: "+from+" → "+Sanitize(p.Name))
			check = append(check, func(x sonarr.Series) bool { return x.QualityProfileID == p.ID })
		}
	}
	if in.SeasonFolder != nil && *in.SeasonFolder != s.SeasonFolder {
		want := *in.SeasonFolder
		edit.SeasonFolder = &want
		changes = append(changes, "season_folder: "+onOff(s.SeasonFolder)+" → "+onOff(want))
		check = append(check, func(x sonarr.Series) bool { return x.SeasonFolder == want })
	}

	out := EditSeriesOut{SeriesID: s.ID, Title: Sanitize(s.Title), Changes: changes, NotApplied: []string{}}
	if out.Changes == nil {
		out.Changes = []string{}
	}
	if edit.SeriesType != "" {
		out.Note = typeNote
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if len(changes) == 0 {
		return fail(&toolError{CodeNothingToChange, "Nothing differs: the series already has these settings. Nothing was sent to Sonarr."})
	}
	client := clientOf(req)
	w.log.Warn("edit_series start", "series_id", s.ID, "changes", len(changes), "client_id", client)
	if err := w.c.EditSeries(ctx, s.ID, edit); err != nil {
		w.log.Warn("edit_series finish", "series_id", s.ID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		if sonarr.KindOf(err) == sonarr.KindNotFound {
			return fail(unknownSeries(s.ID))
		}
		return fail(sonarrErr(w.log, "edit_series", "", err))
	}
	// Re-read and report what is now stored.
	s2, err := load()
	if err != nil {
		w.log.Warn("edit_series finish", "series_id", s.ID, "outcome", "applied, re-read failed", "client_id", client)
		return fail(err)
	}
	out.Confirmed, out.Changes = true, []string{}
	for i, ch := range changes {
		if check[i](s2) {
			out.Changes = append(out.Changes, ch)
		} else {
			out.NotApplied = append(out.NotApplied, ch)
		}
	}
	w.log.Warn("edit_series finish", "series_id", s.ID, "outcome", "applied", "applied", len(out.Changes), "not_applied", len(out.NotApplied), "client_id", client)
	return nil, out, nil
}
