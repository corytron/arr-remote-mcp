package mcp

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/corytron/sonarr-remote-mcp/internal/oauth"
	"github.com/corytron/sonarr-remote-mcp/internal/sonarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// remove_from_queue, mark_failed and remove_blocklist (design §5.3 "Release
// 2 writes", D16, D17). Each previews first and changes nothing until it is
// called again with confirm.

// ---- remove_from_queue ----

// RemoveFromQueueIn is the remove_from_queue input.
type RemoveFromQueueIn struct {
	DownloadID       string `json:"download_id" jsonschema:"the download_id from list_queue"`
	RemoveFromClient *bool  `json:"remove_from_client,omitempty" jsonschema:"also delete the download and its data in the download client; default true"`
	Blocklist        bool   `json:"blocklist,omitempty" jsonschema:"also blocklist the release so Sonarr never grabs it again; default false"`
	SkipRedownload   bool   `json:"skip_redownload,omitempty" jsonschema:"with blocklist, do not search for another release; default false"`
	Confirm          bool   `json:"confirm,omitempty" jsonschema:"false or absent: preview only; true: remove, only after the user agreed to the effects"`
}

// RemoveFromQueueOut is the remove_from_queue output.
type RemoveFromQueueOut struct {
	Confirmed      bool     `json:"confirmed"`
	DownloadID     string   `json:"download_id"`
	Title          string   `json:"title,omitempty" jsonschema:"the release name; untrusted text"`
	SeriesID       int      `json:"series_id,omitempty"`
	SeriesTitle    string   `json:"series_title,omitempty" jsonschema:"untrusted text"`
	EpisodeNumbers []int    `json:"episode_numbers,omitempty"`
	State          string   `json:"state,omitempty"`
	SizeBytes      int64    `json:"size_bytes,omitempty"`
	DownloadClient string   `json:"download_client,omitempty" jsonschema:"untrusted text"`
	Effects        []string `json:"effects,omitempty" jsonschema:"what removing does, in plain words; show them to the user"`
	RemovedRecords int      `json:"removed_records,omitempty" jsonschema:"queue records removed (a season pack has one per episode)"`
}

func queueEffects(in RemoveFromQueueIn, removeFromClient bool, records int) []string {
	var fx []string
	if removeFromClient {
		fx = append(fx, "The download and its files are deleted from the download client.")
	} else {
		fx = append(fx, "The download leaves Sonarr's queue but stays in the download client, with its files.")
	}
	if records > 1 {
		fx = append(fx, fmt.Sprintf("All %d queue records of this download (one per episode) are removed together.", records))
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
	if in.DownloadID == "" {
		return fail(&toolError{CodeInvalidInput, "download_id is required: take it from list_queue."})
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

// ---- history events (the get_history shape, design §5.2) ----

// HistoryEventPreview is one history event as get_history shows it.
type HistoryEventPreview struct {
	HistoryID     int            `json:"history_id"`
	EventType     string         `json:"event_type" jsonschema:"grabbed, imported, failed, file_deleted, file_renamed or ignored"`
	Date          string         `json:"date"`
	SeriesID      int            `json:"series_id"`
	SeriesTitle   string         `json:"series_title,omitempty" jsonschema:"untrusted text"`
	EpisodeID     int            `json:"episode_id"`
	SeasonNumber  *int           `json:"season_number,omitempty"`
	EpisodeNumber *int           `json:"episode_number,omitempty"`
	SourceTitle   string         `json:"source_title" jsonschema:"the release name; untrusted text"`
	Quality       string         `json:"quality"`
	Languages     []string       `json:"languages"`
	DownloadID    string         `json:"download_id,omitempty"`
	Details       map[string]any `json:"details" jsonschema:"allowlisted facts about the event (indexer, release_group, size_bytes, protocol, download_client, message, reason, custom_format_score, imported_path); untrusted text"`
}

var historyEventNames = map[string]string{
	"grabbed": "grabbed", "downloadFolderImported": "imported", "downloadFailed": "failed",
	"episodeFileDeleted": "file_deleted", "episodeFileRenamed": "file_renamed", "downloadIgnored": "ignored",
}

// dataString reads one key of a history record's data map as text.
func dataString(m map[string]any, key string) string {
	switch v := m[key].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// historyDetails is the D17 allowlist of a history record's data map. Every
// other key, above all downloadUrl, nzbInfoUrl and guid, is dropped.
func historyDetails(data map[string]any) map[string]any {
	d := map[string]any{}
	text := func(out, key string) {
		if s := Sanitize(dataString(data, key)); s != "" {
			d[out] = s
		}
	}
	text("indexer", "indexer")
	text("release_group", "releaseGroup")
	text("protocol", "protocol")
	text("message", "message")
	text("reason", "reason")
	text("imported_path", "importedPath")
	if s := dataString(data, "downloadClientName"); s != "" {
		text("download_client", "downloadClientName")
	} else {
		text("download_client", "downloadClient")
	}
	if n, err := strconv.ParseInt(dataString(data, "size"), 10, 64); err == nil {
		d["size_bytes"] = n
	}
	if n, err := strconv.Atoi(dataString(data, "customFormatScore")); err == nil {
		d["custom_format_score"] = n
	}
	return d
}

func historyEventPreview(h sonarr.HistoryRow) HistoryEventPreview {
	kind := historyEventNames[h.EventType]
	if kind == "" {
		kind = Sanitize(h.EventType)
	}
	e := HistoryEventPreview{HistoryID: h.ID, EventType: kind, Date: sonarrTime(h.Date), SeriesID: h.SeriesID, EpisodeID: h.EpisodeID,
		SourceTitle: Sanitize(h.SourceTitle), Quality: qualityName(h.Quality), Languages: languageNames(h.Languages),
		DownloadID: Sanitize(h.DownloadID), Details: historyDetails(h.Data)}
	if h.Series != nil {
		e.SeriesTitle = Sanitize(h.Series.Title)
	}
	if h.Episode != nil {
		s, n := h.Episode.SeasonNumber, h.Episode.EpisodeNumber
		e.SeasonNumber, e.EpisodeNumber = &s, &n
	}
	return e
}

// ---- mark_failed ----

// MarkFailedIn is the mark_failed input.
type MarkFailedIn struct {
	HistoryID int  `json:"history_id" jsonschema:"the history_id of a grabbed event, from get_history"`
	Confirm   bool `json:"confirm,omitempty" jsonschema:"false or absent: preview only; true: mark it failed, only after the user agreed"`
}

// MarkFailedOut is the mark_failed output.
type MarkFailedOut struct {
	Confirmed bool                 `json:"confirmed"`
	HistoryID int                  `json:"history_id"`
	Event     *HistoryEventPreview `json:"event,omitempty" jsonschema:"the grabbed event, as get_history shows it"`
	Effects   []string             `json:"effects,omitempty" jsonschema:"what marking it failed does, in plain words; show them to the user"`
}

func (w *writes) markFailed(ctx context.Context, req *sdk.CallToolRequest, in MarkFailedIn) (*sdk.CallToolResult, MarkFailedOut, error) {
	fail := func(err error) (*sdk.CallToolResult, MarkFailedOut, error) { return nil, MarkFailedOut{}, err }
	if err := needScope(req, oauth.ScopeWrite); err != nil {
		return fail(err)
	}
	if in.HistoryID <= 0 {
		return fail(&toolError{CodeInvalidInput, "history_id must be a positive history id from get_history."})
	}
	lookup := func() (sonarr.HistoryRow, error) {
		h, ok, capped, err := w.c.GrabbedHistoryByID(ctx, in.HistoryID)
		if err != nil {
			return h, sonarrErr(w.log, "mark_failed", "", err)
		}
		if ok {
			return h, nil
		}
		if !capped {
			// Not among the grabbed events: tell a different event type from an unknown id.
			o, found, _, err := w.c.AnyHistoryByID(ctx, in.HistoryID)
			if err != nil {
				return h, sonarrErr(w.log, "mark_failed", "", err)
			}
			if found {
				return h, &toolError{CodeInvalidInput, "history_id must be a grabbed event; this one is " + historyEventPreview(o).EventType + "."}
			}
		}
		return h, &toolError{CodeNotFound, "Sonarr has no grabbed event " + strconv.Itoa(in.HistoryID) + " among the most recent " + strconv.Itoa(sonarr.ScanRowsLimit()) + " grabbed events (the only ones searched)."}
	}
	if !in.Confirm {
		h, err := lookup()
		if err != nil {
			return fail(err)
		}
		ev := historyEventPreview(h)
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

// BlocklistItemPreview is one blocklist item as list_blocklist shows it.
type BlocklistItemPreview struct {
	BlocklistID int      `json:"blocklist_id"`
	SeriesID    int      `json:"series_id"`
	SeriesTitle string   `json:"series_title,omitempty" jsonschema:"untrusted text"`
	EpisodeIDs  []int    `json:"episode_ids"`
	SourceTitle string   `json:"source_title" jsonschema:"the release name; untrusted text"`
	Quality     string   `json:"quality"`
	Languages   []string `json:"languages"`
	Date        string   `json:"date"`
	Protocol    string   `json:"protocol"`
	Indexer     string   `json:"indexer,omitempty" jsonschema:"untrusted text"`
	Message     string   `json:"message,omitempty" jsonschema:"untrusted text"`
}

func blocklistItemPreview(b sonarr.BlocklistRow) BlocklistItemPreview {
	it := BlocklistItemPreview{BlocklistID: b.ID, SeriesID: b.SeriesID, EpisodeIDs: append([]int{}, b.EpisodeIDs...),
		SourceTitle: Sanitize(b.SourceTitle), Quality: qualityName(b.Quality), Languages: languageNames(b.Languages),
		Date: sonarrTime(b.Date), Protocol: Sanitize(b.Protocol), Indexer: Sanitize(b.Indexer), Message: Sanitize(b.Message)}
	if b.Series != nil {
		it.SeriesTitle = Sanitize(b.Series.Title)
	}
	return it
}

// RemoveBlocklistIn is the remove_blocklist input.
type RemoveBlocklistIn struct {
	BlocklistID int  `json:"blocklist_id" jsonschema:"the blocklist_id from list_blocklist"`
	Confirm     bool `json:"confirm,omitempty" jsonschema:"false or absent: preview only; true: remove it from the blocklist, only after the user agreed"`
}

// RemoveBlocklistOut is the remove_blocklist output.
type RemoveBlocklistOut struct {
	Confirmed   bool                  `json:"confirmed"`
	BlocklistID int                   `json:"blocklist_id"`
	Item        *BlocklistItemPreview `json:"item,omitempty" jsonschema:"the blocklist item, as list_blocklist shows it"`
	Effects     []string              `json:"effects,omitempty" jsonschema:"what removing it does, in plain words"`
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
	lookup := func() (sonarr.BlocklistRow, error) {
		b, ok, _, err := w.c.BlocklistRowByID(ctx, in.BlocklistID)
		if err != nil {
			return b, sonarrErr(w.log, "remove_blocklist", "", err)
		}
		if !ok {
			return b, &toolError{CodeNotFound, "Sonarr has no blocklist item " + strconv.Itoa(in.BlocklistID) + " among the most recent " + strconv.Itoa(sonarr.ScanRowsLimit()) + " blocklist items (the only ones searched)."}
		}
		return b, nil
	}
	if !in.Confirm {
		b, err := lookup()
		if err != nil {
			return fail(err)
		}
		it := blocklistItemPreview(b)
		return nil, RemoveBlocklistOut{BlocklistID: b.ID, Item: &it, Effects: []string{
			"This release is taken off the blocklist, so Sonarr may grab it again.",
		}}, nil
	}
	key := "blocklist:" + strconv.Itoa(in.BlocklistID)
	if !w.locks.tryLock(key) {
		return fail(busy("this blocklist item"))
	}
	defer w.locks.unlock(key)
	client := clientOf(req)
	w.log.Warn("remove_blocklist start", "blocklist_id", in.BlocklistID, "client_id", client)
	if err := w.c.DeleteBlocklistRow(ctx, in.BlocklistID); err != nil {
		w.log.Warn("remove_blocklist finish", "blocklist_id", in.BlocklistID, "outcome", "error", "kind", sonarr.KindOf(err), "client_id", client)
		return fail(sonarrErr(w.log, "remove_blocklist", "blocklist item "+strconv.Itoa(in.BlocklistID), err))
	}
	w.log.Warn("remove_blocklist finish", "blocklist_id", in.BlocklistID, "outcome", "removed", "client_id", client)
	return nil, RemoveBlocklistOut{Confirmed: true, BlocklistID: in.BlocklistID}, nil
}

// ---- registration ----

func (w *writes) registerQueueWrites(s *sdk.Server) {
	f, t := false, true
	ann := func(title string, destructive bool) *sdk.ToolAnnotations {
		d := &f
		if destructive {
			d = &t
		}
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: d, OpenWorldHint: &f}
	}
	sdk.AddTool(s, &sdk.Tool{Name: "remove_from_queue", Title: "Remove a download from the queue",
		Description: "Remove one download from Sonarr's queue (all its records: a season pack has one per episode), only one the user named. " +
			"Defaults: remove_from_client true (the download and its files are deleted in the download client), blocklist false, " +
			"skip_redownload false (with blocklist, Sonarr searches for another release unless this is true). First call without confirm: " +
			"the preview lists the effects in plain words; show them to the user, and call again with the same arguments and confirm: true " +
			"only after they agree. Never run it on your own initiative. It holds the same lock as manual_import for that download. " + untrustedNote,
		Annotations: ann("Remove a download from the queue", true)}, w.removeFromQueue)
	sdk.AddTool(s, &sdk.Tool{Name: "mark_failed", Title: "Mark a grab as failed",
		Description: "Mark a grabbed release as failed: Sonarr blocklists it and, if automatic redownload is on, searches for another. " +
			"history_id must be a grabbed event from get_history, one the user named or agreed to. First call without confirm: the " +
			"preview shows the event and the effects; show them, and confirm only after the user agrees. It does not remove a download " +
			"still in the queue (remove_from_queue does). " + untrustedNote,
		Annotations: ann("Mark a grab as failed", false)}, w.markFailed)
	sdk.AddTool(s, &sdk.Tool{Name: "remove_blocklist", Title: "Remove a release from the blocklist",
		Description: "Take one release off Sonarr's blocklist, so Sonarr may grab it again; only one the user named. blocklist_id comes from " +
			"list_blocklist. First call without confirm: the preview shows the item; show it, and confirm only after the user agrees. One id per call. " +
			untrustedNote,
		Annotations: ann("Remove a release from the blocklist", false)}, w.removeBlocklist)
}
