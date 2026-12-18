package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// remove_from_queue, mark_failed and remove_blocklist (design §5.3 "Release
// 2 writes", D16, D17). Each previews first and changes nothing until it is
// called again with confirm.

// ---- remove_from_queue ----

// RemoveFromQueueIn is the remove_from_queue input.
type RemoveFromQueueIn struct {
	AppArg
	DownloadID       string   `json:"download_id,omitempty" jsonschema:"the download_id from list_queue"`
	DownloadIDs      []string `json:"download_ids,omitempty" jsonschema:"1 to 20 distinct download_ids instead of download_id"`
	RemoveFromClient *bool    `json:"remove_from_client,omitempty" jsonschema:"also delete the download and its files in the download client; default true"`
	Blocklist        bool     `json:"blocklist,omitempty" jsonschema:"also blocklist the release; default false"`
	SkipRedownload   bool     `json:"skip_redownload,omitempty" jsonschema:"with blocklist, do not search for another release; default false"`
	Confirm          bool     `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// RemoveFromQueueOut is the remove_from_queue output.
type RemoveFromQueueOut struct {
	AppOut
	Confirmed      bool     `json:"confirmed"`
	DownloadID     string   `json:"download_id,omitempty"`
	Title          string   `json:"title,omitempty" jsonschema:"the release name; untrusted text"`
	SeriesID       int      `json:"series_id,omitempty"`
	SeriesTitle    string   `json:"series_title,omitempty" jsonschema:"untrusted text"`
	EpisodeNumbers []int    `json:"episode_numbers,omitempty"`
	MovieID        int      `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle     string   `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	State          string   `json:"state,omitempty"`
	SizeBytes      int64    `json:"size_bytes,omitempty"`
	DownloadClient string   `json:"download_client,omitempty" jsonschema:"untrusted text"`
	Effects        []string `json:"effects,omitempty" jsonschema:"what removing does, in plain words; show them to the user"`
	RemovedRecords int      `json:"removed_records,omitempty" jsonschema:"queue records removed (a season pack has one per episode)"`
	// The download_ids form (D19): the preview lists each download, the
	// confirm what was removed and what was not in the queue.
	Downloads []QueueDownloadOut `json:"downloads,omitempty" jsonschema:"download_ids form, preview: each download, or its error"`
	Removed   []RemovedDownload  `json:"removed,omitempty" jsonschema:"download_ids form, confirm: the downloads removed"`
	NotFound  []string           `json:"not_found,omitempty" jsonschema:"download_ids form, confirm: ids that were not in the queue"`
}

// QueueDownloadOut is one download of a download_ids preview.
type QueueDownloadOut struct {
	DownloadID     string   `json:"download_id" jsonschema:"untrusted text"`
	Title          string   `json:"title,omitempty" jsonschema:"the release name; untrusted text"`
	SeriesID       int      `json:"series_id,omitempty"`
	SeriesTitle    string   `json:"series_title,omitempty" jsonschema:"untrusted text"`
	EpisodeNumbers []int    `json:"episode_numbers,omitempty"`
	MovieID        int      `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle     string   `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	State          string   `json:"state,omitempty"`
	SizeBytes      int64    `json:"size_bytes,omitempty"`
	DownloadClient string   `json:"download_client,omitempty" jsonschema:"untrusted text"`
	Effects        []string `json:"effects,omitempty" jsonschema:"effects of this download alone; the shared effects are in the result's effects"`
	Error          string   `json:"error,omitempty" jsonschema:"not_found: the download is not in the queue"`
}

// RemovedDownload is one download a confirmed download_ids call removed.
type RemovedDownload struct {
	DownloadID     string `json:"download_id" jsonschema:"untrusted text"`
	MovieID        int    `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle     string `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	RemovedRecords int    `json:"removed_records"`
}

// MarshalJSON writes the confirm of the download_ids form with not_found
// always present.
func (o RemoveFromQueueOut) MarshalJSON() ([]byte, error) {
	if o.Removed != nil {
		nf := o.NotFound
		if nf == nil {
			nf = []string{}
		}
		return json.Marshal(struct {
			App       string            `json:"app"`
			Confirmed bool              `json:"confirmed"`
			Removed   []RemovedDownload `json:"removed"`
			NotFound  []string          `json:"not_found"`
		}{o.App, o.Confirmed, o.Removed, nf})
	}
	type plain RemoveFromQueueOut
	return json.Marshal(plain(o))
}

func packEffect(records int) string {
	return fmt.Sprintf("All %d queue records of this download (one per episode) are removed together.", records)
}

func queueEffects(in RemoveFromQueueIn, removeFromClient bool, records int) []string {
	var fx []string
	if removeFromClient {
		fx = append(fx, "The download and its files are deleted from the download client.")
	} else {
		fx = append(fx, "The download leaves Sonarr's queue but stays in the download client, with its files.")
	}
	if records > 1 {
		fx = append(fx, packEffect(records))
	}
	switch {
	case in.Blocklist:
		fx = append(fx, "This release is blocklisted: Sonarr will not grab it again.")
		if in.SkipRedownload {
			fx = append(fx, "Sonarr does not search for another release.")
		} else {
			fx = append(fx, "Sonarr searches for another release.")
		}
	default:
		fx = append(fx, "The release is not blocklisted, so Sonarr may grab it again.")
		if in.SkipRedownload {
			fx = append(fx, "skip_redownload has no effect without blocklist.")
		}
	}
	return fx
}

func (w *writes) removeFromQueue(ctx context.Context, req *sdk.CallToolRequest, in RemoveFromQueueIn) (*sdk.CallToolResult, RemoveFromQueueOut, error) {
	fail := func(err error) (*sdk.CallToolResult, RemoveFromQueueOut, error) {
		return nil, RemoveFromQueueOut{}, err
	}
	if err := needScope(req, oauth.ScopeWrite); err != nil {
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
	lookup := func() ([]sonarr.QueueItem, error) {
		recs, err := w.c.QueueByDownload(ctx, in.DownloadID)
		if err != nil {
			return nil, sonarrErr(w.log, "remove_from_queue", "", err)
		}
		if len(recs) == 0 {
			return nil, &toolError{CodeNotFound, "No download in the queue has that download_id."}
		}
		return recs, nil
	}
	describe := func(recs []sonarr.QueueItem) RemoveFromQueueOut {
		it := queueItems(sonarr.QueuePage{Records: recs})[0]
		return RemoveFromQueueOut{DownloadID: it.DownloadID, Title: it.Title, SeriesID: it.SeriesID, SeriesTitle: it.SeriesTitle,
			EpisodeNumbers: it.EpisodeNumbers, State: it.State, SizeBytes: it.SizeBytes, DownloadClient: it.DownloadClient,
			Effects: queueEffects(in, removeFromClient, len(recs))}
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
	w.log.Warn("remove_from_queue start", "download_id", short(in.DownloadID), "records", len(ids), "remove_from_client", removeFromClient,
		"blocklist", in.Blocklist, "skip_redownload", in.SkipRedownload, "client_id", client)
	if err := w.c.RemoveQueueRecords(ctx, ids, removeFromClient, in.Blocklist, in.SkipRedownload); err != nil {
		w.log.Warn("remove_from_queue finish", "download_id", short(in.DownloadID), "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		return fail(sonarrErr(w.log, "remove_from_queue", "queue item", err))
	}
	w.log.Warn("remove_from_queue finish", "download_id", short(in.DownloadID), "outcome", "removed", "records", len(ids), "client_id", client)
	return nil, RemoveFromQueueOut{Confirmed: true, DownloadID: out.DownloadID, RemovedRecords: len(ids)}, nil
}

// MaxQueueDownloads is the most downloads one remove_from_queue takes in
// download_ids (D19).
const MaxQueueDownloads = 20

// removeFromQueueBatch is remove_from_queue with download_ids: one queue
// read, one preview, one DELETE /queue/bulk (design §5.3).
func (w *writes) removeFromQueueBatch(ctx context.Context, req *sdk.CallToolRequest, in RemoveFromQueueIn) (*sdk.CallToolResult, RemoveFromQueueOut, error) {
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
		return fail(sonarrErr(w.log, "remove_from_queue", "", err))
	}
	if !in.Confirm {
		out := RemoveFromQueueOut{Downloads: make([]QueueDownloadOut, len(ids)), Effects: queueEffects(in, removeFromClient, 1)}
		for i, id := range ids {
			recs := groups[id]
			if len(recs) == 0 {
				out.Downloads[i] = QueueDownloadOut{DownloadID: Sanitize(id), Error: CodeNotFound}
				continue
			}
			it := queueItems(sonarr.QueuePage{Records: recs})[0]
			d := QueueDownloadOut{DownloadID: it.DownloadID, Title: it.Title, SeriesID: it.SeriesID, SeriesTitle: it.SeriesTitle,
				EpisodeNumbers: it.EpisodeNumbers, State: it.State, SizeBytes: it.SizeBytes, DownloadClient: it.DownloadClient}
			if len(recs) > 1 {
				d.Effects = []string{packEffect(len(recs))}
			}
			out.Downloads[i] = d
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
		removed = append(removed, RemovedDownload{DownloadID: Sanitize(id), RemovedRecords: len(recs)})
	}
	if len(removed) == 0 {
		return fail(&toolError{CodeNotFound, "No download in the queue has any of those download_ids."})
	}
	client := clientOf(req)
	logIDs := make([]string, len(ids))
	for i, id := range ids {
		logIDs[i] = short(id)
	}
	w.log.Warn("remove_from_queue start", "download_ids", logIDs, "records", len(recordIDs), "remove_from_client", removeFromClient,
		"blocklist", in.Blocklist, "skip_redownload", in.SkipRedownload, "client_id", client)
	if err := w.c.RemoveQueueRecords(ctx, recordIDs, removeFromClient, in.Blocklist, in.SkipRedownload); err != nil {
		w.log.Warn("remove_from_queue finish", "download_ids", logIDs, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		return fail(sonarrErr(w.log, "remove_from_queue", "queue item", err))
	}
	w.log.Warn("remove_from_queue finish", "download_ids", logIDs, "outcome", "removed", "records", len(recordIDs), "not_found", len(notFound), "client_id", client)
	return nil, RemoveFromQueueOut{Confirmed: true, Removed: removed, NotFound: notFound}, nil
}

// ---- mark_failed ----

// MarkFailedIn is the mark_failed input.
type MarkFailedIn struct {
	AppArg
	HistoryID int  `json:"history_id" jsonschema:"the history_id of a grabbed event, from get_history"`
	MovieID   *int `json:"movie_id,omitempty" jsonschema:"Radarr: the event's movie_id as get_history shows it"`
	SeriesID  *int `json:"series_id,omitempty" jsonschema:"the event's series_id as get_history shows it: narrows the search, so an old event is found fast"`
	Confirm   bool `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// MarkFailedOut is the mark_failed output.
type MarkFailedOut struct {
	AppOut
	Confirmed  bool          `json:"confirmed"`
	HistoryID  int           `json:"history_id"`
	MovieID    int           `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle string        `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	Event      *HistoryEvent `json:"event,omitempty" jsonschema:"the grabbed event, as get_history shows it"`
	Effects    []string      `json:"effects,omitempty" jsonschema:"what marking it failed does, in plain words; show them to the user"`
}

func (w *writes) markFailed(ctx context.Context, req *sdk.CallToolRequest, in MarkFailedIn) (*sdk.CallToolResult, MarkFailedOut, error) {
	fail := func(err error) (*sdk.CallToolResult, MarkFailedOut, error) { return nil, MarkFailedOut{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if in.HistoryID <= 0 {
		return fail(&toolError{CodeInvalidInput, "history_id must be a positive history id from get_history."})
	}
	if err := wrongAppID(AppSonarr, in.MovieID != nil, "movie_id"); err != nil {
		return fail(err)
	}
	if terr := w.apps.needOwner(AppSonarr, in.SeriesID != nil, "series_id", "get_history"); terr != nil {
		return fail(terr)
	}
	seriesID, err := seriesFilter(in.SeriesID)
	if err != nil {
		return fail(err)
	}
	lookup := func() (sonarr.HistoryRow, error) {
		h, ok, capped, err := w.c.GrabbedHistoryByID(ctx, in.HistoryID, seriesID)
		if err != nil {
			return h, sonarrErr(w.log, "mark_failed", "", err)
		}
		if ok {
			return h, nil
		}
		if !capped {
			// Not among the grabbed events: tell a different event type from an unknown id.
			o, found, _, err := w.c.AnyHistoryByID(ctx, in.HistoryID, seriesID)
			if err != nil {
				return h, sonarrErr(w.log, "mark_failed", "", err)
			}
			if found {
				return h, &toolError{CodeInvalidInput, "history_id must be a grabbed event; this one is " + historyEvent(o).EventType + "."}
			}
		}
		return h, &toolError{CodeNotFound, notInScan("grabbed event", "grabbed events", in.HistoryID, seriesID, "get_history")}
	}
	if !in.Confirm {
		h, err := lookup()
		if err != nil {
			return fail(err)
		}
		ev := historyEvent(h)
		return nil, MarkFailedOut{HistoryID: h.ID, Event: &ev, Effects: []string{
			"Sonarr marks this grab as failed.",
			"This release is blocklisted: Sonarr will not grab it again.",
			"Sonarr searches for another release if automatic redownload is on in its settings.",
			"If the download is still in the queue or the download client, it is not removed by this; use remove_from_queue for that.",
		}}, nil
	}
	key := "history:" + strconv.Itoa(in.HistoryID)
	if !w.locks.tryLock(key) {
		return fail(busy("this history event"))
	}
	defer w.locks.unlock(key)
	if _, err := lookup(); err != nil {
		return fail(err)
	}
	client := clientOf(req)
	w.log.Warn("mark_failed start", "history_id", in.HistoryID, "client_id", client)
	if err := w.c.MarkHistoryFailed(ctx, in.HistoryID); err != nil {
		w.log.Warn("mark_failed finish", "history_id", in.HistoryID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		return fail(sonarrErr(w.log, "mark_failed", "history event "+strconv.Itoa(in.HistoryID), err))
	}
	w.log.Warn("mark_failed finish", "history_id", in.HistoryID, "outcome", "marked", "client_id", client)
	return nil, MarkFailedOut{Confirmed: true, HistoryID: in.HistoryID}, nil
}

// ---- remove_blocklist ----

// RemoveBlocklistIn is the remove_blocklist input.
type RemoveBlocklistIn struct {
	AppArg
	BlocklistID int  `json:"blocklist_id" jsonschema:"the blocklist_id from list_blocklist"`
	MovieID     *int `json:"movie_id,omitempty" jsonschema:"Radarr: the item's movie_id as list_blocklist shows it"`
	SeriesID    *int `json:"series_id,omitempty" jsonschema:"the item's series_id as list_blocklist shows it: narrows the search, so an old item is found fast"`
	Confirm     bool `json:"confirm,omitempty" jsonschema:"true: apply, only after the user agreed to the preview; otherwise preview only"`
}

// RemoveBlocklistOut is the remove_blocklist output.
type RemoveBlocklistOut struct {
	AppOut
	Confirmed   bool           `json:"confirmed"`
	BlocklistID int            `json:"blocklist_id"`
	MovieID     int            `json:"movie_id,omitempty" jsonschema:"radarr"`
	MovieTitle  string         `json:"movie_title,omitempty" jsonschema:"radarr; untrusted text"`
	Item        *BlocklistItem `json:"item,omitempty" jsonschema:"the blocklist item, as list_blocklist shows it"`
	Effects     []string       `json:"effects,omitempty" jsonschema:"what removing it does, in plain words"`
}

func (w *writes) removeBlocklist(ctx context.Context, req *sdk.CallToolRequest, in RemoveBlocklistIn) (*sdk.CallToolResult, RemoveBlocklistOut, error) {
	fail := func(err error) (*sdk.CallToolResult, RemoveBlocklistOut, error) {
		return nil, RemoveBlocklistOut{}, err
	}
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if in.BlocklistID <= 0 {
		return fail(&toolError{CodeInvalidInput, "blocklist_id must be a positive id from list_blocklist."})
	}
	if err := wrongAppID(AppSonarr, in.MovieID != nil, "movie_id"); err != nil {
		return fail(err)
	}
	if terr := w.apps.needOwner(AppSonarr, in.SeriesID != nil, "series_id", "list_blocklist"); terr != nil {
		return fail(terr)
	}
	seriesID, err := seriesFilter(in.SeriesID)
	if err != nil {
		return fail(err)
	}
	lookup := func() (sonarr.BlocklistRow, error) {
		b, ok, _, err := w.c.BlocklistRowByID(ctx, in.BlocklistID, seriesID)
		if err != nil {
			return b, sonarrErr(w.log, "remove_blocklist", "", err)
		}
		if !ok {
			return b, &toolError{CodeNotFound, notInScan("blocklist item", "blocklist items", in.BlocklistID, seriesID, "list_blocklist")}
		}
		return b, nil
	}
	if !in.Confirm {
		b, err := lookup()
		if err != nil {
			return fail(err)
		}
		it := blocklistItem(b)
		return nil, RemoveBlocklistOut{BlocklistID: b.ID, Item: &it, Effects: []string{
			"This release is taken off the blocklist, so Sonarr may grab it again.",
		}}, nil
	}
	key := "blocklist:" + strconv.Itoa(in.BlocklistID)
	if !w.locks.tryLock(key) {
		return fail(busy("this blocklist item"))
	}
	defer w.locks.unlock(key)
	if seriesID > 0 { // the caller named the item's series: check it still holds
		if _, err := lookup(); err != nil {
			return fail(err)
		}
	}
	client := clientOf(req)
	w.log.Warn("remove_blocklist start", "blocklist_id", in.BlocklistID, "client_id", client)
	if err := w.c.DeleteBlocklistRow(ctx, in.BlocklistID); err != nil {
		w.log.Warn("remove_blocklist finish", "blocklist_id", in.BlocklistID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		return fail(sonarrErr(w.log, "remove_blocklist", "blocklist item "+strconv.Itoa(in.BlocklistID), err))
	}
	w.log.Warn("remove_blocklist finish", "blocklist_id", in.BlocklistID, "outcome", "removed", "client_id", client)
	return nil, RemoveBlocklistOut{Confirmed: true, BlocklistID: in.BlocklistID}, nil
}

// seriesFilter checks an optional series_id: positive when given.
func seriesFilter(p *int) (int, error) {
	if p == nil {
		return 0, nil
	}
	if *p <= 0 {
		return 0, &toolError{CodeInvalidInput, "series_id must be a positive series id, as get_history or list_blocklist shows it."}
	}
	return *p, nil
}

// notInScan is the not_found message of a lookup by id that scanned the
// newest rows (design §4): it says what was searched, and with a series
// filter that the id was not among that series' rows.
func notInScan(one, many string, id, seriesID int, tool string) string {
	n := strconv.Itoa(sonarr.ScanRowsLimit())
	if seriesID > 0 {
		return "Sonarr has no " + one + " " + strconv.Itoa(id) + " among the " + many + " of series " + strconv.Itoa(seriesID) +
			" (the most recent " + n + " are searched). Check the series_id: it must be the one " + tool + " shows for this " + one + "."
	}
	return "Sonarr has no " + one + " " + strconv.Itoa(id) + " among the most recent " + n + " " + many + " (the only ones searched)."
}

// ---- registration ----

func (t *writeTools) registerQueueWrites(srv *sdk.Server) {
	f, tr := false, true
	ann := func(title string, destructive bool) *sdk.ToolAnnotations {
		d := &f
		if destructive {
			d = &tr
		}
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: d, OpenWorldHint: &f}
	}
	a := t.apps
	title, d := a.toolText("remove_from_queue", "Remove a download from the queue",
		"Remove a download from the queue (download_id), or several at once (download_ids, 1 to 20), only ones the user named. By default the download and its files are also deleted in the download client. Without confirm it only previews the effects in plain words; show them and confirm only after the user agrees. Never run it on your own initiative. "+untrustedShort)
	addShared(a, srv, &sdk.Tool{Name: "remove_from_queue", Title: title, Description: d, Annotations: ann(title, true)},
		map[string]handler[RemoveFromQueueIn, RemoveFromQueueOut]{AppSonarr: t.s.removeFromQueue, AppRadarr: t.r.removeFromQueue})
	title, d = a.toolText("mark_failed", "Mark a grab as failed",
		"Mark a grabbed release as failed: Sonarr blocklists it and, if automatic redownload is on, searches for another. history_id is a grabbed event from get_history that the user named or agreed to; pass that event's series_id too. Without confirm it only previews the event and the effects; show them and confirm only after the user agrees. It does not remove a download still in the queue (remove_from_queue does). "+untrustedShort)
	addShared(a, srv, &sdk.Tool{Name: "mark_failed", Title: title, Description: d, Annotations: ann(title, false)},
		map[string]handler[MarkFailedIn, MarkFailedOut]{AppSonarr: t.s.markFailed, AppRadarr: t.r.markFailed})
	title, d = a.toolText("remove_blocklist", "Remove a release from the blocklist",
		"Take one release off the blocklist so Sonarr may grab it again, only one the user named. blocklist_id and series_id come from list_blocklist. Without confirm it only previews the item; show it and confirm only after the user agrees. "+untrustedShort)
	addShared(a, srv, &sdk.Tool{Name: "remove_blocklist", Title: title, Description: d, Annotations: ann(title, false)},
		map[string]handler[RemoveBlocklistIn, RemoveBlocklistOut]{AppSonarr: t.s.removeBlocklist, AppRadarr: t.r.removeBlocklist})
}
