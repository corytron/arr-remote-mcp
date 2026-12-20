# Design note: five apps, one connector (and the rename to arr-remote-mcp)

Status: **target contract, not built** (issue #59, owner's decisions of 2026-12-17: D22–D26 in [design.md](design.md) §10). The server today is Sonarr only, and [design.md](design.md) stays the contract for what is built. Each build step in §10 moves its part of this note into `design.md` in the same PR that builds it. Where this note and `design.md` disagree about the present, `design.md` and the code win.

Research behind it: the published API of each app at the version the owner runs (Radarr 7.1, Bazarr 1.6, Profilarr 2.3, Prowlarr 3.2) and read-only calls to live instances. The per-app research record is written with each build step, as `docs/research/<app>-api.md`.

## 1. Goal

One remote MCP server and one connector for the apps a self-hosted media library runs on:

| App | What the assistant gets | API used |
|---|---|---|
| Sonarr | as today: 28 tools for the TV library, health, queue, stuck imports and safe writes | `/api/v3` |
| Radarr | the same for movies, plus minimum availability, release dates and collections | `/api/v3` |
| Prowlarr | which indexers fail and why, their statistics, whether they are synced to Sonarr and Radarr, a search across all of them | `/api/v1` |
| Bazarr | which episodes and movies lack subtitles, what Bazarr did, provider state; download subtitles, change a language profile | `/api` |
| Profilarr | whether profiles are in sync with Sonarr and Radarr, linked databases, job results; pull a database | public `/api/v1` only |

Every app is optional. A deployment configures one or more, and tools exist only for the apps it configures.

## 2. Name and what is renamed (D22)

The project becomes **`arr-remote-mcp`**, shown as "Arr Remote MCP".

| Renamed | Not renamed, on purpose |
|---|---|
| The GitHub repository (old URLs redirect), README, badges, templates | The scopes `sonarr:read`, `sonarr:write`, `sonarr:delete`: grants made before the rename stay valid |
| The Go module path, the `cmd/` folder and the binary | The stored passkey owner handle: changing it orphans enrolled passkeys. Only the name the authenticator shows changes |
| The container image and the MCP Registry name. The old ones stay as published, with a final note that points to the new name | The data directory layout and data format: a new build reads an old data directory as it is |
| MCP server info: `name: "arr-remote-mcp"`, `title: "Arr"` | The public address of an existing deployment (D24) |
| Settings (§3) | Tool names that exist today |
| Owner pages and artwork (§8) | |

The rename ships alone as **2.0 beta 1** (D26), with the Sonarr tools unchanged, before any new app (§10 step 1), so a fault in the rename is never mixed with a new feature.

## 3. Settings

The prefix becomes `ARR_MCP_`. Every `SONARR_MCP_*` name of today is still read through the 2.0 line: the new name wins, and each old name in use logs one WARN line at startup that names its replacement.

| Setting | Meaning |
|---|---|
| `ARR_MCP_<APP>_URL` | The app's URL as this container reaches it. `<APP>` is `SONARR`, `RADARR`, `PROWLARR`, `BAZARR` or `PROFILARR`. An app without a URL is off |
| `ARR_MCP_<APP>_API_KEY_FILE`, `ARR_MCP_<APP>_API_KEY` | The app's key. The file wins, and the variable is cleared from the environment after reading, as today |
| `ARR_MCP_PUBLIC_URL`, `_LISTEN`, `_DATA_DIR`, `_SESSION_KEY_FILE`, `_CLIENT_IDS`, `_TRUSTED_PROXY_HEADER`, `_TRUSTED_PROXY_CIDRS`, `_LOG_LEVEL` | As today |
| `ARR_MCP_ENABLE_WRITES` (default true), `ARR_MCP_ENABLE_DELETE` (default false) | As today, for every app (D7, D8) |

Rules:
- At least one app must be configured, or the server does not start. Sonarr is no longer required.
- A URL with no key, or a key with no URL, is a startup error that names the app.
- At startup the server reads each app's version and logs it. An app that does not answer is logged and retried by the link monitor; the server still starts, and that app's tools answer `<app>_unreachable`.
- **Keys:** Sonarr, Radarr, Prowlarr and Bazarr each have one key with full power. The limits are ours (§6). Profilarr keys are scoped: the install guide asks for a key with read on System, Arr, Databases and Jobs, plus write on Databases only if the database pull is wanted.

## 4. Scopes and consent

| Scope | Gives | Offered |
|---|---|---|
| `<app>:read` | that app's read tools | always, for each configured app |
| `<app>:write` | that app's writes except deletes | when writes are on |
| `sonarr:delete`, `radarr:delete` | `delete_series`, `delete_movie`, and each app's side of `delete_file` | only when deleting is on |
| `offline_access` | refresh tokens | always |

- The MCP endpoint needs a token with at least one `<app>:read`. The 401 challenge and the resource metadata list the read scope of every configured app, in place of today's `sonarr:read`.
- **Consent page:** one block per configured app. Read is a plain line. Write is a checkbox, ticked by default (D7). Delete is a checkbox, unticked by default (D8). The rules of [design.md](design.md) §3.1 hold: a box is offered whenever its feature is on, a scope is granted only when its box is ticked, `Verify` drops a scope whose feature or app is now off, and a refresh never widens a grant.
- **A connection made before the upgrade keeps its Sonarr scopes and gains nothing.** Tools of a new app answer `insufficient_scope` with a message telling the owner to reconnect. This is the cost of never widening a grant.
- Each tool checks the scope of the app it is called for: `list_queue(app: "radarr")` needs `radarr:read`.

## 5. Tools (D23)

### 5.1 Layout rules

- **Shared tools take `app`.** A tool whose request and answer have the same shape in Sonarr and Radarr is one tool with an `app` argument. Its enum lists only the configured apps that support the tool. A few also accept `prowlarr`, `bazarr` or `profilarr` where marked (§5.3).
- **`app` is required when its enum has more than one value, and optional when it has one.** There is no default among several apps: a call without `app` is then `invalid_input` and names the choices. So a Sonarr-only deployment keeps today's calls working unchanged, and a deployment that adds a second app gets a schema that demands the choice.
- **Ids are typed and must match the app.** `series_id`, `season_number` and `episode_id(s)` go with `app: "sonarr"`; `movie_id` and `collection_id` go with `app: "radarr"`. A call that mixes them is `invalid_input`, before any request is sent. Release keys are bound to the app that issued them (D17) and are refused by another.
- **Numeric row ids cannot be checked this way.** A history, blocklist, queue or command id is a plain number in each app, and the server cannot tell one app's 123 from another's. Two guards apply. First, `mark_failed` and `remove_blocklist` require the owning `series_id` or `movie_id` whenever more than one arr app is configured, and the server refuses (`not_found`) when the row does not belong to it. Second, as today (D8, no confirmation token), every write re-reads its target, and both the preview and the confirmed answer name the app and the title acted on; tool descriptions tell the assistant to show the preview first. The remaining risk, a confirm sent with a wrong `app` and no preview, is accepted on those terms. (Step 2 builds the first guard, and `app` in the answers of those two tools; the other writes name their app from step 3, when they take `app`: design.md §5.6.)
- **Every answer names its app** in a top-level `app` field, its rows carry typed ids (`series_id`, `movie_id`), and every preview of a write starts with the app and the title it will change. This is the guard against a right id sent to the wrong app. (As first written, every row carried `app`; one call is for one app, so the answer says it once: design.md D28.)
- **Tools for an app that is not configured are not registered.** A shared tool with one configured app has a one-value enum.
- **Answers that differ by app use one pattern, with no `oneOf` or `anyOf` in any schema.** A list item carries the union of fields, each optional (`series_id?`, `episode_id?`, `movie_id?`, ...), and only the fields of its app are set. Where the rows are a different kind of thing, the answer has one optional list per kind (`get_calendar` and `list_wanted`: `episodes?` for Sonarr, `movies?` for Radarr). A tool that reports on an app as a whole (`get_overview`, `get_health`) has one optional top-level object per app, with fixed keys: `sonarr?`, `radarr?`, `prowlarr?`, `bazarr?`, `profilarr?`.
- **Per-app tools keep plain names** in the style of today's (`list_movies`, `list_indexers`, `list_wanted_subtitles`). Names that exist today do not change.
- Locks gain the app: every lock key starts with its app (`sonarr:series:<id>`, `sonarr:download:<id>`, `sonarr:history:<id>`, `sonarr:blocklist:<id>`, `sonarr:command:<name>`, `sonarr:folder:<path>`, `sonarr:release:<key>`, `sonarr:tvdb:<id>`, and the same kinds under `radarr:` with `movie` and `tmdb`). A release key is made from the app as well as the release, and each app keeps its own store, so a key used with another app is `release_expired`.
- Every rule of [design.md](design.md) §5.1 holds for every app: structured output with a schema, snake_case, lists never null, sizes in bytes, RFC 3339 UTC times, untrusted text sanitized and labelled, no maps in any schema (#53), writes preview first and act on `confirm: true`.

### 5.2 The list (54 tools with every app and every write on)

**Across apps (1):**

| Tool | Notes |
|---|---|
| `get_overview` | One call for "what is going on", with one section per configured app **that the token holds `<app>:read` for**. Apps that are configured but not granted are named in `not_granted[]` and nothing else about them is returned. Sonarr as today. Radarr: health counts, queue and stuck counts, missing and cutoff totals, upcoming releases. Prowlarr: indexers up, failing and disabled. Bazarr: wanted counts, provider and job counts. Profilarr: sync state per app, last pull. A section that fails is reported in place and does not fail the call |

**Shared by Sonarr and Radarr (21), each with `app`:**

| Tool | Radarr differences |
|---|---|
| `get_health` | Same. Also accepts `prowlarr` (health, indexer and app counts), `bazarr` (status, health, providers, job counts by status) and `profilarr` (status and the sync state per linked app; the databases are in `get_overview` and `list_profile_databases`, D31) |
| `get_quality_profiles` | Adds the wanted language and `min_upgrade_format_score`. Custom formats come from the profile's own list only |
| `list_queue`, `list_stuck_imports` | One record per movie, so no season-pack merging |
| `get_import_candidates`, `manual_import` | A file is matched to a movie, not to a series, season and episodes |
| `get_command`, `run_command` | Also accept `prowlarr`. Each app has its own allowlist (§6) |
| `get_calendar` | A movie has three dates (cinema, digital, physical). Each row says which date fell in the window |
| `list_wanted` | Rows are movies, with minimum availability, release dates and whether the movie is available yet |
| `get_history` | `movie_id` in place of `series_id` and `episode_id`. Also accepts `prowlarr` (queries and grabs per indexer) |
| `list_blocklist`, `remove_blocklist`, `mark_failed`, `remove_from_queue` | Same |
| `parse_release` | Returns the movie match, year and edition |
| `search_releases`, `grab_release` | `movie_id` only. Release keys are per app (D17) |
| `rename_files` | No season scope |
| `delete_file` | Added after step 6 (#103, design.md §5.3, D35). `movie_file_id` (shown by `get_movie`) in place of `episode_file_id`. Needs the app's delete scope |
| `set_monitored` | A movie, or a collection with `collection_id`. Monitoring a collection makes Radarr add every movie of it that is missing from the library: the preview lists them (at most 50, with the total) and the confirmed answer repeats that total. Radarr adds them itself afterwards; the server does not, and does not wait for it (design.md D29) |

**Sonarr only (7):** `list_series`, `get_series`, `lookup_series`, `get_episodes`, `add_series`, `edit_series`, `delete_series`. Unchanged.

**Radarr only (7):**

| Tool | Scope | Notes |
|---|---|---|
| `list_movies(query?, detail?, limit?)` | read | From a cached, trimmed copy of the library (§6). Status, file and quality, size, minimum availability, collection |
| `get_movie(movie_id)` | read | One movie in full, with its file, release dates and alternate titles |
| `lookup_movie(term)` | read | The metadata provider, for a movie to add. Keyed by `tmdb_id` |
| `list_collections(query?, missing_only?, limit?)` | read | Collections with how many of their movies are in the library |
| `add_movie(tmdb_id, quality_profile?, root_folder?, minimum_availability?, monitor?, search?, confirm?)` | write | Preview shows the profile, root folder, folder and availability it would use, and says that Radarr may create the folder at once (the server does not read that setting). `monitor` is `movie_only` (default) or `none`: adding a whole collection goes through `set_monitored`, where it is previewed |
| `edit_movie(movie_id, quality_profile?, minimum_availability?, confirm?)` | write | Through the editor endpoint, sending only what differs (as D21): tested, the editor leaves a field that is not sent as it is. `minimum_availability` is `tba`, `announced`, `in_cinemas` or `released` |
| `delete_movie(movie_id, delete_files?, add_import_exclusion?, confirm?)` | delete | As `delete_series` (D8) |

**Prowlarr only (6):**

| Tool | Scope | Notes |
|---|---|---|
| `list_indexers` | read | Name, protocol, privacy, enabled, priority, and for a failing one the failure time and disabled-until time. A fixed list of fields, never the indexer's settings |
| `get_indexer_stats(days?)` | read | Per indexer: queries, grabs, failures of each kind, average response time. Also the split by calling app. The per-host rows are left out (they hold callers' addresses) |
| `list_indexer_apps` | read | The apps Prowlarr syncs to, with sync level, and for each indexer whether it is present in the configured Sonarr and Radarr (matched by the Prowlarr id in the synced indexer's address) |
| `search_indexers(query, kind?, indexer_ids?, limit?)` | write | Under `prowlarr:write`, annotated `openWorldHint` and not idempotent, and registered only when writes are on, as `search_releases` is in Sonarr: it queries outside indexers. A search across indexers. It takes seconds and counts against indexer limits: the description says so. `limit` is ours, applied after the answer (Prowlarr's limit is per indexer and not every indexer obeys it). Returns titles, size, age, seeders, categories and indexer; never a link, guid or hash |
| `set_indexer_enabled(indexer_ids, enabled, confirm?)` | write | Through the bulk endpoint, which changes only what is sent |
| `get_indexer(indexer_id)` | read | One indexer's capabilities and categories, for "can this indexer serve anime or 4K" |

**Bazarr only (8):**

| Tool | Scope | Notes |
|---|---|---|
| `list_wanted_subtitles(kind, page?, limit?)` | read | `kind` is `episodes` or `movies`. Each row has the missing languages and the Sonarr or Radarr id |
| `get_subtitles(series_id? \| movie_id?, season_number?)` | read | Present and missing subtitle languages per episode or for the movie, and the language profile |
| `get_subtitle_history(series_id?, episode_id?, movie_id?, limit?)` | read | What was downloaded, upgraded or failed: provider, language, score, what matched |
| `list_subtitle_profiles` | read | Language profiles and the enabled languages, to name a profile before a write |
| `list_subtitle_jobs(status, limit?)` | read | `status` is required (`running`, `failed`, `pending`, `completed`) and the list is capped; the answer always carries the counts by status |
| `download_subtitles(series_id? + episode_id? \| movie_id?, language, hearing_impaired?, forced?, confirm?)` | write | The best match for one item (an episode needs its `series_id` too: Bazarr's call takes both). For a movie, Bazarr queues the work and answers at once without a job id (tested). The episode call is untested, so both follow the waiting rule of §5.4 |
| `search_missing_subtitles(series_id? \| movie_id?, confirm?)` | write | Every missing subtitle of one series or movie, through Bazarr's `search-missing` action only (never `search-wanted`, which ignores the id and searches the whole library). Bazarr's source suggests this call waits until the work is done, so it follows the waiting rule of §5.4 |
| `set_subtitle_profile(series_id? \| movie_id?, profile, confirm?)` | write | Preview shows the old and new profile names |

**Profilarr only (3):**

| Tool | Scope | Notes |
|---|---|---|
| `list_profile_databases` | read | Linked databases: counts, sync strategy, last pull. Never a token |
| `get_profilarr_job(job_id)` | read | The result of one pull job, for the jobs this server started; a job of another kind is not shown |
| `list_profilarr_jobs(show?, limit?)` | read | Profilarr's jobs, waiting ones by default: type, state, source, times and last outcome, with no result text (added after step 6, #99; design.md §5.8) |
| `sync_profile_database(database_id, confirm?)` | write | Pulls the linked repository. Profilarr answers with a job id at once; the tool waits briefly for the job and returns its result, or the job id if it is still running |

### 5.3 What each shared tool accepts

| Tool | `app` values | Per-app inputs |
|---|---|---|
| `get_health` | every configured app | none |
| `get_quality_profiles`, `list_queue`, `list_stuck_imports`, `get_import_candidates`, `manual_import`, `get_calendar`, `list_wanted`, `list_blocklist`, `remove_blocklist`, `mark_failed`, `remove_from_queue`, `parse_release`, `search_releases`, `grab_release`, `rename_files`, `set_monitored` | `sonarr`, `radarr` | today's inputs, with `movie_id` (and for `set_monitored` `collection_id`) in place of `series_id`, `season_number(s)` and `episode_id(s)` for Radarr. In `manual_import` a Radarr file names a `movie_id` |
| `get_command` | `sonarr`, `radarr`, `prowlarr` | `command_id?` |
| `run_command` | `sonarr`, `radarr`, `prowlarr` | Sonarr as today. Radarr: `movie_ids?` for `MoviesSearch`, `RefreshMovie` and `RescanMovie` (`MoviesSearch` requires them; `RescanMovie` takes one, as Radarr's command does), `path?` for `DownloadedMoviesScan`. Prowlarr: no inputs beyond `name` |
| `get_history` | `sonarr`, `radarr`, `prowlarr` | Sonarr as today. Radarr: `movie_id?`, `download_id?`, `event_type?` (`grabbed`, `imported`, `failed`, `deleted`, `renamed`, `ignored`; the server sends the number). Prowlarr: `indexer_id?`, `event_type?` (`grabbed`, `query`, `rss`, `auth`), `failed_only?` |

A value for another app's input is `invalid_input`. Each tool checks `<app>:read` or `<app>:write` for the `app` it is called with; that covers the tools that take a non-arr app.

### 5.4 Errors and the answer of a write

- **Error codes.** Every `sonarr_*` code of design.md §5.4 has a twin per app (`radarr_unreachable`, `bazarr_unauthorized`, `prowlarr_error`, ...). The codes that name no app are unchanged (`invalid_input`, `insufficient_scope`, `not_found`, `timeout`, `busy`, `internal`). One code is new: `app_not_configured`, for an `app` value that is valid in general but off in this deployment, which can only happen when a client sends a value its schema did not offer.
- **The answer of a confirmed write** has `confirmed: true`, `app`, the title acted on, and `status`: `done` (the app finished and the answer holds the result), `queued` (the app took the work and will do it later; the answer names the read tool that will show the result) or `running` (the work started, and a `command_id` or `job_id` is returned for `get_command` or `get_profilarr_job`).
- **The waiting rule** for a call that may hold the connection (Bazarr's episode download and `search-missing`, Profilarr's pull): the server waits at most 20 s. If the app answers in time, the status is `done` or `queued` as the app's answer says. If not, the server stops waiting, leaves the work running in the app, and answers `queued` with a note that it is still in progress (Profilarr's pull answers `running` with its `job_id`, which `get_profilarr_job` reads). Such a call is never retried.

### 5.5 Size budget

Today's list is 28 tools in 23 KB. The budget for all five apps with every write on is **48 KB** of descriptions plus input schemas, held by the same test (design.md §8). Each build step states its measured size, and a step that would pass the budget trims texts first. A deployment pays only for the apps it configures: Sonarr alone stays near today's size.

Measured: step 2 (#69), Sonarr and Radarr reads with Sonarr's writes on: 32 tools, 27.5 KB. Sonarr alone: 28 tools, 23.9 KB (the `app` argument added 0.3 KB). Step 3 (#74), with Radarr's writes: 35 tools, 32.7 KB; Sonarr alone 28 tools, 24.3 KB. Step 4 (#75), with Bazarr: 43 tools, 37.7 KB (Bazarr's eight tools are 5.0 KB); the two-app list is unchanged. Step 5 (#76), with Profilarr: 46 tools, 39.0 KB (Profilarr's three tools are 1.3 KB). Step 6 (#77), all five apps: 52 tools, 42.3 KB (Prowlarr's six own tools are 2.8 KB). With `list_profilarr_jobs` (#99): 53 tools, 42.9 KB. With `delete_file` (#103): 54 tools, 43.3 KB; Sonarr and Radarr 36 tools, 33.2 KB; Sonarr alone 29 tools, 24.5 KB, after shortening input texts that repeated their tool's description.

## 6. Per-app rules

**Never called, on any app:** a route whose purpose is credentials or host settings (`/config/host`, Bazarr's settings routes, API-key reset); a full-replace `PUT` of a resource (the editor and bulk endpoints are used instead, as D18); backups and restores; restart, shutdown and update; log files.

**Read only into a fixed list of fields (D13):** the routes whose records carry provider settings, which `get_health`, `list_indexers`, `get_indexer` and `list_indexer_apps` need: indexers, download clients, import lists and notifications in Sonarr and Radarr, and indexers and applications in Prowlarr. From them the server keeps names, kinds, protocols, enabled flags, priorities and, for the sync check, the Prowlarr indexer id read from a synced indexer's address. The `fields` values, `baseUrl`, `prowlarrUrl` and `indexerUrls` never reach output or logs.

| App | Rules |
|---|---|
| Radarr | `GET /movie` returns the whole library with every file and image (megabytes), so it is read only into the cache and trimmed there, and `get_overview` never calls it. Collections likewise. `GET /customformat` is never called. History filters take the numeric event type. Wanted sort keys come from our own fixed list (Radarr accepts any). History details are an allowlist: download URLs are dropped (D17). `run_command` allowlist: `MoviesSearch`, `RefreshMovie`, `RescanMovie`, `RssSync`, `DownloadedMoviesScan`, `RefreshMonitoredDownloads`, `CheckHealth`. The library-wide missing and cutoff searches are left out: they cannot be limited to chosen movies |
| Prowlarr | Indexer, app, download-client, proxy and notification settings (`fields`) are never read into output and never written: they hold cookies, passkeys and API keys. History's `url` and `host` are dropped (the URL carries a key). Search results never include a link, and nothing is grabbed through Prowlarr: grabs stay with Sonarr and Radarr. `run_command` allowlist: `ApplicationIndexerSync`, `CheckHealth`, `IndexerDefinitionUpdate`. Adding, editing or deleting an indexer is not offered |
| Bazarr | The settings routes are never called (they return every stored credential). No upload, delete, translate or subtitle-modifying call in the first cut. The job list is always filtered and capped, and job names are untrusted text. Bazarr's local times without a zone are converted to UTC with its reported time zone; scores and flags sent as strings become numbers and booleans. Tags are passed through sanitized and are never used in test data |
| Profilarr | Only the public `/api/v1`. The internal routes are never used. Backup download, and link, change or delete of a database, are not offered. App addresses in answers are left out |

**Shared core.** The parts of `internal/sonarr` that do not know about series move to `internal/arr`: the HTTP client, retry rules, error codes, cache, link monitor, paging and the command poller. `internal/sonarr`, `internal/radarr` and `internal/prowlarr` hold types and app-specific calls on top of it. `internal/bazarr` and `internal/profilarr` are small clients of their own. Error codes gain the app: `radarr_unreachable`, `bazarr_unauthorized`.

## 7. Tests

- A fake for each app in `test/fake`, with made-up titles: a fake Radarr and Prowlarr on the base of the fake Sonarr, a fake Bazarr and a fake Profilarr.
- Goldens for `tools/list` in three configurations: Sonarr alone, Sonarr and Radarr, and all five; and for every tool's output.
- The size budget (§5.5) and the no-map test run with every app on.
- A test that every shared tool refuses an id kind that does not match `app`, that `mark_failed` and `remove_blocklist` refuse a row that does not belong to the named series or movie, and that every write preview and confirmed answer names the app.
- A test that `get_overview` and every tool that takes `app` return nothing about an app whose read scope the token lacks, and that each write checks the write scope of its `app`.
- A test that no output contains a `fields` entry, a URL with a query string from an app, or an address of an app.
- Contract tests against real apps stay local, read only, with `<APP>_CONTRACT_{URL,KEY}`.
- An upgrade test: a data directory and settings from the last `sonarr-remote-mcp` release start under the new build, and an existing token still works.

## 8. Owner pages and artwork

- Title, footer and brand read "Arr Remote MCP". The footer keeps "Unofficial · not affiliated with" and names the configured apps. No app's logo or marks are used (D12).
- "Connected apps" shows one status tile per configured app (reachable, version), and each connection's scopes grouped by app.
- The consent page is grouped by app (§4).
- A new neutral mark replaces the television mark, with the favicon, touch icon, 256 and 512 px icons and MCP server icons made from it. The owner picks the mark.

## 9. Deployment

- The new image is published under the new name. The old image name gets no new versions.
- An existing deployment switches the image and may keep every old setting name. Its data directory, passkeys and connections carry over.
- The public address of an existing deployment does not change (D24). A passkey is bound to the host name, and a client stores the connector by URL, so a move means enrolling again and adding the connector again. A move is its own later step.

## 10. Build order

| Step | Content |
|---|---|
| 1 | The rename alone: names, settings with the old names still read, pages and artwork, image and registry. Sonarr tools unchanged. **Built** (#62, 2.0 beta 1; the owner's mark in 2.0 beta 2, #67) |
| 2 | The shared core, `app` on the shared tools, scopes and consent per app, Radarr reads. **Built** (#69): design.md §3.1, §5.6, §7, D27, D28 |
| 3 | Radarr writes. **Built** (#74): design.md §3.1, §5.6, D29 |
| 4 | Bazarr: reads, then the three writes. **Built** (#75): design.md §3.1, §5.7, D30 |
| 5 | Profilarr. **Built** (#76): design.md §3.1, §5.8, D31 |
| 6 | Prowlarr. **Built** (#77): design.md §3.1, §5.9, D32 |

Each step is its own issue, PR and release, and moves its part of this note into `design.md`.

## 11. Open

- **Profilarr pull with changes:** a pull with nothing new pushes nothing to the linked apps (tested). Whether a pull that brings changes then pushes them is unseen; until it is, the preview says that it may.
- **Sonarr's `/api/v5`:** design.md O3 stands. Other tools already report Sonarr 5 as a v5 API.
- **Not seen live, for lack of a case:** a failing indexer's status row in Prowlarr, a private Cardigann tracker's settings, and a stuck import in Radarr. The fakes are built from the published shapes and checked against a real case when one turns up.
- **Later, by rank in the research:** Radarr credits and files; Bazarr provider search, picking a candidate and sync; a change feed across apps (design.md O1).

Settled by tests on the owner's apps (2026-12-17): the Radarr editor is partial; Radarr release rows and Prowlarr search rows carry links with Prowlarr's key, which are dropped; Bazarr's download call for a movie queues and returns at once (the episode call and `search-missing` are untested and follow the waiting rule of §5.4).
