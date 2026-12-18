package mcp

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/corytron/arr-remote-mcp/internal/oauth"
	"github.com/corytron/arr-remote-mcp/internal/prowlarr"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Prowlarr's own tools (multi-app.md §5.2). Indexer settings, addresses,
// guids and hashes are never read into an answer (§6).

// Limits of Prowlarr's own tools.
const (
	MaxIndexerCategories = 100
	MaxSearchQuery       = 200
	DefaultSearchLimit   = 50
	MaxSearchLimit       = 100
)

// ---- shaping ----

// IndexerCountsOut counts the indexers.
type IndexerCountsOut struct {
	Total    int `json:"total"`
	Up       int `json:"up" jsonschema:"enabled and not failing"`
	Failing  int `json:"failing" jsonschema:"enabled but failing lately"`
	Disabled int `json:"disabled" jsonschema:"switched off"`
}

// IndexerRow is one indexer, without its settings.
type IndexerRow struct {
	IndexerID         int    `json:"indexer_id"`
	Name              string `json:"name" jsonschema:"untrusted text"`
	Implementation    string `json:"implementation" jsonschema:"untrusted text"`
	Protocol          string `json:"protocol" jsonschema:"torrent or usenet"`
	Privacy           string `json:"privacy" jsonschema:"public, semiPrivate or private"`
	Enabled           bool   `json:"enabled"`
	Priority          int    `json:"priority"`
	Failing           bool   `json:"failing" jsonschema:"it failed lately and Prowlarr paused it"`
	MostRecentFailure string `json:"most_recent_failure,omitempty"`
	DisabledTill      string `json:"disabled_till,omitempty" jsonschema:"Prowlarr leaves it alone until then"`
}

func indexerRow(ix prowlarr.Indexer) IndexerRow {
	return IndexerRow{IndexerID: ix.ID, Name: Sanitize(ix.Name), Implementation: Sanitize(ix.Implementation), Protocol: Sanitize(ix.Protocol),
		Privacy: Sanitize(ix.Privacy), Enabled: ix.Enable, Priority: ix.Priority, Failing: ix.Failing,
		MostRecentFailure: sonarrTime(ix.MostRecentFailure), DisabledTill: sonarrTime(ix.DisabledTill)}
}

// ListIndexersOut is the list_indexers output.
type ListIndexersOut struct {
	Count    int              `json:"count"`
	Counts   IndexerCountsOut `json:"counts"`
	Indexers []IndexerRow     `json:"indexers" jsonschema:"by name"`
}

func (p *prowlarrTools) listIndexers(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, ListIndexersOut, error) {
	list, err := p.c.Indexers(ctx)
	if err != nil {
		return nil, ListIndexersOut{}, p.err("list_indexers", "", err)
	}
	c := prowlarr.CountIndexers(list)
	out := ListIndexersOut{Counts: IndexerCountsOut{Total: c.Total, Up: c.Up, Failing: c.Failing, Disabled: c.Disabled}, Indexers: []IndexerRow{}}
	for _, ix := range sortedIndexers(list) {
		out.Indexers = append(out.Indexers, indexerRow(ix))
	}
	out.Count = len(out.Indexers)
	return nil, out, nil
}

// ---- get_indexer ----

// GetIndexerIn is the get_indexer input.
type GetIndexerIn struct {
	IndexerID int `json:"indexer_id" jsonschema:"from list_indexers"`
}

// SubCategoryOut is a category under a top-level one.
type SubCategoryOut struct {
	ID   int    `json:"id"`
	Name string `json:"name" jsonschema:"untrusted text"`
}

// CategoryOut is a top-level category of an indexer.
type CategoryOut struct {
	ID            int              `json:"id"`
	Name          string           `json:"name" jsonschema:"untrusted text"`
	Subcategories []SubCategoryOut `json:"subcategories"`
}

// GetIndexerOut is the get_indexer output.
type GetIndexerOut struct {
	IndexerRow
	SupportsRSS       bool          `json:"supports_rss"`
	SupportsSearch    bool          `json:"supports_search"`
	SearchParams      []string      `json:"search_params" jsonschema:"the query parameters a plain search takes"`
	TVSearchParams    []string      `json:"tv_search_params"`
	MovieSearchParams []string      `json:"movie_search_params"`
	MusicSearchParams []string      `json:"music_search_params"`
	BookSearchParams  []string      `json:"book_search_params"`
	Categories        []CategoryOut `json:"categories" jsonschema:"at most 100"`
	Truncated         bool          `json:"truncated" jsonschema:"more categories than listed"`
}

// strs is the sanitised, non-nil copy of a list of short words.
func strs(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = Sanitize(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (p *prowlarrTools) getIndexer(ctx context.Context, _ *sdk.CallToolRequest, in GetIndexerIn) (*sdk.CallToolResult, GetIndexerOut, error) {
	if in.IndexerID <= 0 {
		return nil, GetIndexerOut{}, &toolError{CodeInvalidInput, "indexer_id must be a positive indexer id from list_indexers."}
	}
	d, err := p.c.IndexerByID(ctx, in.IndexerID)
	if err != nil {
		return nil, GetIndexerOut{}, p.err("get_indexer", "indexer "+strconv.Itoa(in.IndexerID), err)
	}
	c := d.Capabilities
	out := GetIndexerOut{IndexerRow: indexerRow(d.Indexer), SupportsRSS: d.SupportsRss, SupportsSearch: d.SupportsSearch,
		SearchParams: strs(c.SearchParams), TVSearchParams: strs(c.TvSearchParams), MovieSearchParams: strs(c.MovieSearchParams),
		MusicSearchParams: strs(c.MusicSearchParams), BookSearchParams: strs(c.BookSearchParams), Categories: []CategoryOut{}}
	for _, cat := range c.Categories {
		if len(out.Categories) == MaxIndexerCategories {
			out.Truncated = true
			break
		}
		co := CategoryOut{ID: cat.ID, Name: Sanitize(cat.Name), Subcategories: []SubCategoryOut{}}
		for _, s := range cat.SubCategories {
			co.Subcategories = append(co.Subcategories, SubCategoryOut{ID: s.ID, Name: Sanitize(s.Name)})
		}
		out.Categories = append(out.Categories, co)
	}
	return nil, out, nil
}

// ---- get_indexer_stats ----

// GetIndexerStatsIn is the get_indexer_stats input.
type GetIndexerStatsIn struct {
	Days int `json:"days,omitempty" jsonschema:"only the last 1 to 3650 days; omit for all time"`
}

// IndexerStatRow is one indexer's use.
type IndexerStatRow struct {
	IndexerID             int    `json:"indexer_id"`
	Name                  string `json:"name" jsonschema:"untrusted text"`
	Queries               int    `json:"queries"`
	Grabs                 int    `json:"grabs"`
	RSSQueries            int    `json:"rss_queries"`
	AuthQueries           int    `json:"auth_queries"`
	FailedQueries         int    `json:"failed_queries"`
	FailedGrabs           int    `json:"failed_grabs"`
	FailedRSS             int    `json:"failed_rss"`
	FailedAuth            int    `json:"failed_auth"`
	AverageResponseMS     int    `json:"average_response_ms"`
	AverageGrabResponseMS int    `json:"average_grab_response_ms"`
}

// AppUseRow is the use of Prowlarr by one calling app.
type AppUseRow struct {
	App     string `json:"app" jsonschema:"the caller's name (Sonarr, Radarr, a browser...); untrusted text"`
	Queries int    `json:"queries"`
	Grabs   int    `json:"grabs"`
}

// GetIndexerStatsOut is the get_indexer_stats output.
type GetIndexerStatsOut struct {
	Days     *int             `json:"days,omitempty" jsonschema:"the window asked for; absent for all time"`
	Indexers []IndexerStatRow `json:"indexers" jsonschema:"by name"`
	Apps     []AppUseRow      `json:"apps" jsonschema:"the split by calling app"`
}

func (p *prowlarrTools) getIndexerStats(ctx context.Context, _ *sdk.CallToolRequest, in GetIndexerStatsIn) (*sdk.CallToolResult, GetIndexerStatsOut, error) {
	if in.Days < 0 || in.Days > prowlarr.MaxStatsDays {
		return nil, GetIndexerStatsOut{}, &toolError{CodeInvalidInput, "days must be 1 to " + strconv.Itoa(prowlarr.MaxStatsDays) + ", or omitted for all time."}
	}
	st, err := p.c.IndexerStats(ctx, in.Days)
	if err != nil {
		return nil, GetIndexerStatsOut{}, p.err("get_indexer_stats", "", err)
	}
	out := GetIndexerStatsOut{Indexers: []IndexerStatRow{}, Apps: []AppUseRow{}}
	if in.Days > 0 {
		d := in.Days
		out.Days = &d
	}
	for _, s := range st.Indexers {
		out.Indexers = append(out.Indexers, IndexerStatRow{IndexerID: s.IndexerID, Name: Sanitize(s.IndexerName), Queries: s.NumberOfQueries,
			Grabs: s.NumberOfGrabs, RSSQueries: s.NumberOfRssQueries, AuthQueries: s.NumberOfAuthQueries, FailedQueries: s.NumberOfFailedQueries,
			FailedGrabs: s.NumberOfFailedGrabs, FailedRSS: s.NumberOfFailedRss, FailedAuth: s.NumberOfFailedAuth,
			AverageResponseMS: s.AverageResponseTime, AverageGrabResponseMS: s.AverageGrabResponseTime})
	}
	slices.SortStableFunc(out.Indexers, func(a, b IndexerStatRow) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return a.IndexerID - b.IndexerID
	})
	for _, a := range st.UserAgents {
		out.Apps = append(out.Apps, AppUseRow{App: Sanitize(a.UserAgent), Queries: a.NumberOfQueries, Grabs: a.NumberOfGrabs})
	}
	return nil, out, nil
}

// ---- list_indexer_apps ----

// IndexerAppRow is an app Prowlarr syncs to.
type IndexerAppRow struct {
	SyncedAppOut
	Synced bool `json:"synced" jsonschema:"enabled, with a sync level other than disabled"`
}

// IndexerSyncRow is one Prowlarr indexer and where it is synced.
type IndexerSyncRow struct {
	IndexerID int    `json:"indexer_id"`
	Name      string `json:"name" jsonschema:"untrusted text"`
	Enabled   bool   `json:"enabled"`
	InSonarr  *bool  `json:"in_sonarr,omitempty" jsonschema:"a copy synced from it exists in this server's Sonarr; absent when Sonarr was not checked"`
	InRadarr  *bool  `json:"in_radarr,omitempty" jsonschema:"a copy synced from it exists in this server's Radarr; absent when Radarr was not checked"`
}

// NotCheckedOut names an app whose sync could not be checked.
type NotCheckedOut struct {
	App    string `json:"app"`
	Reason string `json:"reason" jsonschema:"not_granted, or the error code of the read"`
}

// ListIndexerAppsOut is the list_indexer_apps output.
type ListIndexerAppsOut struct {
	Apps       []IndexerAppRow  `json:"apps" jsonschema:"what Prowlarr syncs indexers to"`
	Indexers   []IndexerSyncRow `json:"indexers"`
	NotChecked []NotCheckedOut  `json:"not_checked" jsonschema:"apps whose side could not be checked: their column is left out"`
}

func (p *prowlarrTools) listIndexerApps(ctx context.Context, req *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, ListIndexerAppsOut, error) {
	var (
		apps []prowlarr.IndexerApp
		list []prowlarr.Indexer
		errs [2]error
	)
	forEachLimit(2, 0, func(i int) {
		if i == 0 {
			apps, errs[0] = p.c.IndexerApps(ctx)
		} else {
			list, errs[1] = p.c.Indexers(ctx)
		}
	})
	for _, err := range errs {
		if err != nil {
			return nil, ListIndexerAppsOut{}, p.err("list_indexer_apps", "", err)
		}
	}
	// Which Prowlarr indexers each configured app holds a synced copy of. An
	// app is read only when the token may read it.
	type side struct {
		name string
		read func(context.Context) ([]int, error)
		ids  []int
		skip string // why not checked
		done bool
	}
	var sides []*side
	if p.sonarr != nil {
		sides = append(sides, &side{name: AppSonarr, read: p.sonarr.ProwlarrIndexerIDs})
	}
	if p.radarr != nil {
		sides = append(sides, &side{name: AppRadarr, read: p.radarr.ProwlarrIndexerIDs})
	}
	forEachLimit(len(sides), 0, func(i int) {
		s := sides[i]
		if !hasScope(req, oauth.Scope(s.name, "read")) {
			s.skip = "not_granted"
			return
		}
		ids, err := s.read(ctx)
		if err != nil {
			s.skip = CodeInternal
			var te *toolError
			if errors.As(appErr(s.name, p.log, "list_indexer_apps", "", err), &te) {
				s.skip = te.Code
			}
			return
		}
		s.ids, s.done = ids, true
	})
	out := ListIndexerAppsOut{Apps: []IndexerAppRow{}, Indexers: []IndexerSyncRow{}, NotChecked: []NotCheckedOut{}}
	for _, a := range apps {
		out.Apps = append(out.Apps, IndexerAppRow{SyncedAppOut: syncedAppOut(a), Synced: a.Synced()})
	}
	for _, s := range sides {
		if !s.done {
			out.NotChecked = append(out.NotChecked, NotCheckedOut{App: s.name, Reason: s.skip})
		}
	}
	for _, ix := range sortedIndexers(list) {
		row := IndexerSyncRow{IndexerID: ix.ID, Name: Sanitize(ix.Name), Enabled: ix.Enable}
		for _, s := range sides {
			if !s.done {
				continue
			}
			in := slices.Contains(s.ids, ix.ID)
			if s.name == AppSonarr {
				row.InSonarr = &in
			} else {
				row.InRadarr = &in
			}
		}
		out.Indexers = append(out.Indexers, row)
	}
	return nil, out, nil
}

// ---- search_indexers ----

// SearchIndexersIn is the search_indexers input.
type SearchIndexersIn struct {
	Query      string `json:"query" jsonschema:"1 to 200 characters"`
	Kind       string `json:"kind,omitempty" jsonschema:"search (default), tv or movie"`
	IndexerIDs []int  `json:"indexer_ids,omitempty" jsonschema:"up to 100 ids from list_indexers; omit for every indexer"`
	Limit      int    `json:"limit,omitempty" jsonschema:"results to return, 1 to 100 (default 50)"`
}

// SearchResultOut is one result of search_indexers: no link, guid or hash.
type SearchResultOut struct {
	Title      string   `json:"title" jsonschema:"untrusted text"`
	Indexer    string   `json:"indexer" jsonschema:"untrusted text"`
	IndexerID  int      `json:"indexer_id"`
	Protocol   string   `json:"protocol"`
	SizeBytes  int64    `json:"size_bytes"`
	AgeHours   float64  `json:"age_hours"`
	Published  string   `json:"published,omitempty"`
	Seeders    *int     `json:"seeders,omitempty" jsonschema:"torrents"`
	Leechers   *int     `json:"leechers,omitempty" jsonschema:"torrents"`
	Categories []string `json:"categories" jsonschema:"untrusted text"`
}

// SearchIndexersOut is the search_indexers output.
type SearchIndexersOut struct {
	Count     int               `json:"count"`
	Total     int               `json:"total" jsonschema:"all results the indexers gave"`
	Truncated bool              `json:"truncated"`
	Results   []SearchResultOut `json:"results"`
}

var searchKinds = map[string]string{"": prowlarr.KindSearch, "search": prowlarr.KindSearch, "tv": prowlarr.KindTVSearch, "movie": prowlarr.KindMovie}

// checkIndexerIDs checks a list of indexer ids: positive, distinct, at most 100.
func checkIndexerIDs(ids []int, min1 bool) error {
	bad := func(msg string) error { return &toolError{CodeInvalidInput, "indexer_ids " + msg} }
	switch {
	case min1 && len(ids) == 0:
		return bad("needs 1 to 100 ids from list_indexers.")
	case len(ids) > prowlarr.MaxIndexerIDs:
		return bad("takes at most 100 ids.")
	}
	for i, id := range ids {
		if id <= 0 {
			return bad("must be positive ids from list_indexers.")
		}
		if slices.Contains(ids[:i], id) {
			return bad("may name each indexer once.")
		}
	}
	return nil
}

// unknownIndexers is an error naming the ids that are not among the indexers.
func unknownIndexers(ids []int, list []prowlarr.Indexer) error {
	var missing []string
	for _, id := range ids {
		if !slices.ContainsFunc(list, func(ix prowlarr.Indexer) bool { return ix.ID == id }) {
			missing = append(missing, strconv.Itoa(id))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return &toolError{CodeNotFound, "Prowlarr has no indexer with indexer_id " + strings.Join(missing, ", ") + "."}
}

func (p *prowlarrTools) searchIndexers(ctx context.Context, req *sdk.CallToolRequest, in SearchIndexersIn) (*sdk.CallToolResult, SearchIndexersOut, error) {
	fail := func(err error) (*sdk.CallToolResult, SearchIndexersOut, error) { return nil, SearchIndexersOut{}, err }
	if err := needScope(req, oauth.Scope(AppProwlarr, "write")); err != nil {
		return fail(err)
	}
	in.Query = strings.TrimSpace(in.Query)
	if n := utf8.RuneCountInString(in.Query); n < 1 || n > MaxSearchQuery {
		return fail(&toolError{CodeInvalidInput, "query must be 1 to 200 characters."})
	}
	kind, ok := searchKinds[in.Kind]
	if !ok {
		return fail(&toolError{CodeInvalidInput, "kind must be search, tv or movie."})
	}
	if err := checkIndexerIDs(in.IndexerIDs, false); err != nil {
		return fail(err)
	}
	limit := in.Limit
	if limit < 0 || limit > MaxSearchLimit {
		return fail(&toolError{CodeInvalidInput, "limit must be 1 to 100."})
	}
	if limit == 0 {
		limit = DefaultSearchLimit
	}
	if len(in.IndexerIDs) > 0 { // a cheap read, no indexer is asked
		list, err := p.c.Indexers(ctx)
		if err != nil {
			return fail(p.err("search_indexers", "", err))
		}
		if err := unknownIndexers(in.IndexerIDs, list); err != nil {
			return fail(err)
		}
	}
	client := clientOf(req)
	p.log.Warn("search_indexers start", "app", AppProwlarr, "kind", kind, "query_chars", utf8.RuneCountInString(in.Query),
		"indexers", len(in.IndexerIDs), "client_id", client)
	rs, err := p.c.Search(ctx, prowlarr.SearchQuery{Query: in.Query, Kind: kind, IndexerIDs: in.IndexerIDs})
	if err != nil {
		p.log.Warn("search_indexers finish", "app", AppProwlarr, "outcome", "error", "kind", prowlarr.KindOf(err), "client_id", client)
		return fail(p.err("search_indexers", "", err))
	}
	out := SearchIndexersOut{Total: len(rs), Results: []SearchResultOut{}}
	for _, r := range rs {
		if len(out.Results) == limit {
			break
		}
		out.Results = append(out.Results, SearchResultOut{Title: RedactURLs(Sanitize(r.Title)), Indexer: Sanitize(r.Indexer), IndexerID: r.IndexerID,
			Protocol: Sanitize(r.Protocol), SizeBytes: r.Size, AgeHours: math.Round(r.AgeHours*10) / 10, Published: sonarrTime(r.PublishDate),
			Seeders: r.Seeders, Leechers: r.Leechers, Categories: strs(r.Categories)})
	}
	out.Count = len(out.Results)
	out.Truncated = out.Total > out.Count
	p.log.Warn("search_indexers finish", "app", AppProwlarr, "outcome", "ok", "results", out.Total, "client_id", client)
	return nil, out, nil
}

// ---- set_indexer_enabled ----

// SetIndexerEnabledIn is the set_indexer_enabled input.
type SetIndexerEnabledIn struct {
	IndexerIDs []int `json:"indexer_ids" jsonschema:"1 to 100 ids from list_indexers"`
	Enabled    bool  `json:"enabled" jsonschema:"true: switch on; false: switch off"`
	Confirm    bool  `json:"confirm,omitempty" jsonschema:"false or absent: preview only; true: do it, only when the user agrees"`
}

// IndexerChange is one indexer of set_indexer_enabled.
type IndexerChange struct {
	IndexerID int    `json:"indexer_id"`
	Name      string `json:"name" jsonschema:"untrusted text"`
	Enabled   bool   `json:"enabled" jsonschema:"now"`
	Changes   bool   `json:"changes" jsonschema:"it differs from the wanted state"`
}

// SetIndexerEnabledOut is the set_indexer_enabled output.
type SetIndexerEnabledOut struct {
	AppOut
	Confirmed  bool            `json:"confirmed"`
	Enabled    bool            `json:"enabled" jsonschema:"the wanted state"`
	Indexers   []IndexerChange `json:"indexers" jsonschema:"each indexer asked for"`
	Effects    []string        `json:"effects" jsonschema:"what the change does"`
	Changed    []string        `json:"changed,omitempty" jsonschema:"names now in the wanted state; untrusted text"`
	NotApplied []string        `json:"not_applied,omitempty" jsonschema:"names Prowlarr did not change; untrusted text"`
	Status     string          `json:"status,omitempty" jsonschema:"done, or not_applied when a change did not hold"`
	Note       string          `json:"note,omitempty"`
}

func (p *prowlarrTools) setIndexerEnabled(ctx context.Context, req *sdk.CallToolRequest, in SetIndexerEnabledIn) (*sdk.CallToolResult, SetIndexerEnabledOut, error) {
	fail := func(err error) (*sdk.CallToolResult, SetIndexerEnabledOut, error) {
		return nil, SetIndexerEnabledOut{}, err
	}
	if err := needScope(req, oauth.Scope(AppProwlarr, "write")); err != nil {
		return fail(err)
	}
	if err := checkIndexerIDs(in.IndexerIDs, true); err != nil {
		return fail(err)
	}
	if in.Confirm {
		keys := make([]string, len(in.IndexerIDs))
		for i, id := range in.IndexerIDs {
			keys[i] = "indexer:" + strconv.Itoa(id)
		}
		if k, ok := p.wt().tryLockAll(keys); !ok {
			return fail(busy("indexer " + strings.TrimPrefix(k, "indexer:")))
		}
		defer p.wt().unlockAll(keys)
	}
	list, err := p.c.Indexers(ctx)
	if err != nil {
		return fail(p.err("set_indexer_enabled", "", err))
	}
	if err := unknownIndexers(in.IndexerIDs, list); err != nil {
		return fail(err)
	}
	out := SetIndexerEnabledOut{Enabled: in.Enabled, Indexers: []IndexerChange{}, Effects: []string{}}
	var change []int
	byID := map[int]prowlarr.Indexer{}
	for _, ix := range list {
		byID[ix.ID] = ix
	}
	for _, id := range in.IndexerIDs {
		ix := byID[id]
		differs := ix.Enable != in.Enabled
		out.Indexers = append(out.Indexers, IndexerChange{IndexerID: id, Name: Sanitize(ix.Name), Enabled: ix.Enable, Changes: differs})
		if differs {
			change = append(change, id)
		}
	}
	if len(change) > 0 {
		if in.Enabled {
			out.Effects = append(out.Effects, "A switched-on indexer is searched again, and Prowlarr's app sync brings it back to the synced apps.")
		} else {
			out.Effects = append(out.Effects, "A switched-off indexer is no longer searched, and Prowlarr's app sync then takes it out of the synced apps.")
		}
	}
	if !in.Confirm {
		return nil, out, nil
	}
	if len(change) == 0 {
		return fail(&toolError{CodeNothingToChange, "Nothing differs: every indexer is already " + map[bool]string{true: "enabled", false: "disabled"}[in.Enabled] + ". Nothing was sent to Prowlarr."})
	}
	client := clientOf(req)
	p.log.Warn("set_indexer_enabled start", "app", AppProwlarr, "enabled", in.Enabled, "indexer_ids", change, "client_id", client)
	// The change runs on a context the caller cannot cancel, with its own
	// deadline: a call that ends mid-request must not free the locks while
	// Prowlarr may still apply it.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := p.c.SetIndexersEnabled(wctx, change, in.Enabled); err != nil {
		p.log.Warn("set_indexer_enabled finish", "app", AppProwlarr, "outcome", "error", "kind", prowlarr.KindOf(err), "client_id", client)
		terr := p.err("set_indexer_enabled", "", err)
		var te *toolError
		if k := prowlarr.KindOf(err); k != prowlarr.KindRejected && k != prowlarr.KindUnauthorized && k != prowlarr.KindNotFound && errors.As(terr, &te) {
			// The request may have reached Prowlarr before it failed.
			return fail(&toolError{te.Code, te.Message + " The change may still have been applied: list_indexers shows the state Prowlarr holds."})
		}
		return fail(terr)
	}
	out.Confirmed, out.Status = true, "done"
	now, err := p.c.Indexers(ctx) // report what is now stored
	if err != nil {
		// The change is made: a failed re-read must not turn it into an error.
		p.log.Warn("set_indexer_enabled finish", "app", AppProwlarr, "outcome", "applied, re-read failed", "client_id", client)
		out.Note = "The change was sent, but Prowlarr could not be read back; list_indexers shows the state it holds."
		return nil, out, nil
	}
	for _, id := range change {
		i := slices.IndexFunc(now, func(ix prowlarr.Indexer) bool { return ix.ID == id })
		name := Sanitize(byID[id].Name)
		if i >= 0 && now[i].Enable == in.Enabled {
			out.Changed = append(out.Changed, name)
		} else {
			out.NotApplied = append(out.NotApplied, name)
			out.Status = "not_applied"
		}
	}
	for i := range out.Indexers {
		if j := slices.IndexFunc(now, func(ix prowlarr.Indexer) bool { return ix.ID == out.Indexers[i].IndexerID }); j >= 0 {
			out.Indexers[i].Enabled, out.Indexers[i].Changes = now[j].Enable, false
		}
	}
	p.log.Warn("set_indexer_enabled finish", "app", AppProwlarr, "outcome", "applied", "applied", len(out.Changed), "not_applied", len(out.NotApplied), "client_id", client)
	return nil, out, nil
}

// ---- registration ----

// register registers Prowlarr's own tools: the four reads always;
// search_indexers and set_indexer_enabled when writes are on.
func (p *prowlarrTools) register(s *sdk.Server, writes bool) {
	f, tr := false, true
	ro := func(title string) *sdk.ToolAnnotations {
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &f}
	}
	sdk.AddTool(s, &sdk.Tool{Name: "list_indexers", Title: "List indexers",
		Description: "Prowlarr's indexers by name: protocol, privacy, enabled, priority, whether each is failing lately (since when, paused until when), with counts of up, failing and disabled. No settings or addresses. " + untrustedProwlarr,
		Annotations: ro("List indexers")}, p.listIndexers)
	sdk.AddTool(s, &sdk.Tool{Name: "get_indexer", Title: "Get one indexer",
		Description: "One Prowlarr indexer by indexer_id: its list_indexers row plus what it supports (RSS, search, the search parameters) and its categories. No settings or addresses. " + untrustedProwlarr,
		Annotations: ro("Get one indexer")}, p.getIndexer)
	sdk.AddTool(s, &sdk.Tool{Name: "get_indexer_stats", Title: "Get indexer statistics",
		Description: "How Prowlarr's indexers were used: queries, grabs, RSS and auth queries, failures and average response times for each, and the split by calling app. days limits it to the last 1 to 3650 days; omit for all time. " + untrustedProwlarr,
		Annotations: ro("Get indexer statistics")}, p.getIndexerStats)
	sdk.AddTool(s, &sdk.Tool{Name: "list_indexer_apps", Title: "List indexer apps",
		Description: "The apps Prowlarr syncs indexers to, and for each indexer whether a synced copy exists in the Sonarr and Radarr this server is connected to (not_checked names an app that could not be checked). " + untrustedProwlarr,
		Annotations: ro("List indexer apps")}, p.listIndexerApps)
	if !writes {
		return
	}
	sdk.AddTool(s, &sdk.Tool{Name: "search_indexers", Title: "Search the indexers",
		Description: "Search Prowlarr's indexers by hand (kind search, tv or movie; indexer_ids narrows it). Only when the user asks, never in a loop: it queries outside indexers, takes seconds and counts against their limits. No links; nothing is grabbed. " + untrustedProwlarr,
		Annotations: &sdk.ToolAnnotations{Title: "Search the indexers", ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: &f, OpenWorldHint: &tr}},
		p.searchIndexers)
	sdk.AddTool(s, &sdk.Tool{Name: "set_indexer_enabled", Title: "Enable or disable indexers",
		Description: "Switch Prowlarr indexers on or off (indexer_ids, enabled), only as the user asked. Without confirm it only previews which change and the effects; show it, then call again with confirm: true. A switched-off indexer is no longer searched. " + untrustedProwlarr,
		Annotations: &sdk.ToolAnnotations{Title: "Enable or disable indexers", ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: &f, OpenWorldHint: &f}},
		ownTool(AppProwlarr, p.setIndexerEnabled))
}
