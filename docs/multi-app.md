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
| `sonarr:delete`, `radarr:delete` | `delete_series`, `delete_movie` | only when deleting is on |
| `offline_access` | refresh tokens | always |

- The MCP endpoint needs a token with at least one `<app>:read`.
- **Consent page:** one block per configured app. Read is a plain line. Write is a checkbox, ticked by default (D7). Delete is a checkbox, unticked by default (D8). The rules of [design.md](design.md) §3.1 hold: a box is offered whenever its feature is on, a scope is granted only when its box is ticked, `Verify` drops a scope whose feature or app is now off, and a refresh never widens a grant.
- **A connection made before the upgrade keeps its Sonarr scopes and gains nothing.** Tools of a new app answer `insufficient_scope` with a message telling the owner to reconnect. This is the cost of never widening a grant.
- Each tool checks the scope of the app it is called for: `list_queue(app: "radarr")` needs `radarr:read`.

## 5. Tools (D23)

### 5.1 Layout rules

- **Shared tools take `app`.** A tool whose request and answer have the same shape in Sonarr and Radarr is one tool with a required `app` argument. Its enum lists only the configured apps that support the tool. A few also accept `prowlarr`, `bazarr` or `profilarr` where marked.
- **Ids are typed and must match the app.** `series_id`, `season_number` and `episode_id(s)` go with `app: "sonarr"`; `movie_id` goes with `app: "radarr"`. A call that mixes them is `invalid_input`, before any request is sent. Queue, history, blocklist, command and download ids belong to one app and are only valid with the `app` they came from.
- **Every item in an answer names its app**, and every preview of a write starts with the app and the title it will change. This is the guard against a right id sent to the wrong app.
- **Tools for an app that is not configured are not registered.** A shared tool with one configured app has a one-value enum.
- **Per-app tools keep plain names** in the style of today's (`list_movies`, `list_indexers`, `list_wanted_subtitles`). Names that exist today do not change.
- Locks gain the app: `radarr:movie:<id>`, `sonarr:series:<id>`.
- Every rule of [design.md](design.md) §5.1 holds for every app: structured output with a schema, snake_case, lists never null, sizes in bytes, RFC 3339 UTC times, untrusted text sanitized and labelled, no maps in any schema (#53), writes preview first and act on `confirm: true`.

### 5.2 The list (52 tools with every app and every write on)

**Across apps (1):**

| Tool | Notes |
|---|---|
| `get_overview` | One call for "what is going on", with one section per configured app. Sonarr as today. Radarr: health counts, queue and stuck counts, missing and cutoff totals, upcoming releases. Prowlarr: indexers up, failing and disabled. Bazarr: wanted counts, provider and job counts. Profilarr: sync state per app, last pull. A section that fails is reported in place and does not fail the call |

**Shared by Sonarr and Radarr (20), each with `app`:**

| Tool | Radarr differences |
|---|---|
| `get_health` | Same. Also accepts `prowlarr` (health, indexer and app counts), `bazarr` (status, health, providers, job counts by status) and `profilarr` (status, sync state per app, databases, backups) |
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
| `set_monitored` | A movie, or a collection with `collection_id` |

**Sonarr only (7):** `list_series`, `get_series`, `lookup_series`, `get_episodes`, `add_series`, `edit_series`, `delete_series`. Unchanged.

**Radarr only (7):**

| Tool | Scope | Notes |
|---|---|---|
| `list_movies(query?, detail?, limit?)` | read | From a cached, trimmed copy of the library (§6). Status, file and quality, size, minimum availability, collection |
| `get_movie(movie_id)` | read | One movie in full, with its file, release dates and alternate titles |
| `lookup_movie(term)` | read | The metadata provider, for a movie to add. Keyed by `tmdb_id` |
| `list_collections(query?, missing_only?, limit?)` | read | Collections with how many of their movies are in the library |
| `add_movie(tmdb_id, quality_profile?, root_folder?, minimum_availability?, monitor?, search?, confirm?)` | write | Preview shows the profile, root folder, folder and availability it would use |
| `edit_movie(movie_id, quality_profile?, minimum_availability?, confirm?)` | write | Through the editor endpoint, sending only what differs (as D21): tested, the editor leaves a field that is not sent as it is. `minimum_availability` is `tba`, `announced`, `in_cinemas` or `released` |
| `delete_movie(movie_id, delete_files?, add_import_exclusion?, confirm?)` | delete | As `delete_series` (D8) |

**Prowlarr only (6):**

| Tool | Scope | Notes |
|---|---|---|
| `list_indexers` | read | Name, protocol, privacy, enabled, priority, and for a failing one the failure time and disabled-until time. A fixed list of fields, never the indexer's settings |
| `get_indexer_stats(days?)` | read | Per indexer: queries, grabs, failures of each kind, average response time. Also the split by calling app |
| `list_indexer_apps` | read | The apps Prowlarr syncs to, with sync level, and for each indexer whether it is present in the configured Sonarr and Radarr (matched by the Prowlarr id in the synced indexer's address) |
| `search_indexers(query, kind?, indexer_ids?, limit?)` | read | A search across indexers. It takes seconds and counts against indexer limits: the description says so. `limit` is ours, applied after the answer (Prowlarr's limit is per indexer and not every indexer obeys it). Returns titles, size, age, seeders, categories and indexer; never a link, guid or hash |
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
| `download_subtitles(episode_id? \| movie_id?, language, hearing_impaired?, forced?, confirm?)` | write | The best match for one item. Bazarr queues the work and answers at once without a job id, so the tool answers `queued` and points to `get_subtitles` and `get_subtitle_history` for the result |
| `search_missing_subtitles(series_id? \| movie_id?, confirm?)` | write | Every missing subtitle of one series or movie. Answers `queued`, as above |
| `set_subtitle_profile(series_id? \| movie_id?, profile, confirm?)` | write | Preview shows the old and new profile names |

**Profilarr only (3):**

| Tool | Scope | Notes |
|---|---|---|
| `list_profile_databases` | read | Linked databases: counts, sync strategy, last pull. Never a token |
| `get_profilarr_job(job_id)` | read | The result of one job. Profilarr has no job list, so this serves the jobs this server started |
| `sync_profile_database(database_id, confirm?)` | write | Pulls the linked repository. Profilarr answers with a job id at once; the tool waits briefly for the job and returns its result, or the job id if it is still running |

### 5.3 Size budget

Today's list is 28 tools in 23 KB. The budget for all five apps with every write on is **48 KB** of descriptions plus input schemas, held by the same test (design.md §8). Each build step states its measured size, and a step that would pass the budget trims texts first. A deployment pays only for the apps it configures: Sonarr alone stays near today's size.

## 6. Per-app rules

**Never called, on any app:** a route that returns or changes credentials or host settings; a full-replace `PUT` of a resource (the editor and bulk endpoints are used instead, as D18); backups and restores; restart, shutdown and update; log files.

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
- The size budget (§5.3) and the no-map test run with every app on.
- A test that every shared tool refuses an id kind that does not match `app`, and that every write preview names the app.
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
| 1 | The rename alone: names, settings with the old names still read, pages and artwork, image and registry. Sonarr tools unchanged |
| 2 | The shared core, `app` on the shared tools, scopes and consent per app, Radarr reads |
| 3 | Radarr writes |
| 4 | Bazarr: reads, then the three writes |
| 5 | Profilarr |
| 6 | Prowlarr |

Each step is its own issue, PR and release, and moves its part of this note into `design.md`.

## 11. Open

- **Profilarr pull with changes:** a pull with nothing new pushes nothing to the linked apps (tested). Whether a pull that brings changes then pushes them is unseen; until it is, the preview says that it may.
- **Sonarr's `/api/v5`:** design.md O3 stands. Other tools already report Sonarr 5 as a v5 API.
- **Not seen live, for lack of a case:** a failing indexer's status row in Prowlarr, a private Cardigann tracker's settings, and a stuck import in Radarr. The fakes are built from the published shapes and checked against a real case when one turns up.
- **Later, by rank in the research:** Radarr credits and files; Bazarr provider search, picking a candidate and sync; a change feed across apps (design.md O1).

Settled by tests on the owner's apps (2026-12-17): the Radarr editor is partial; Radarr release rows and Prowlarr search rows carry links with Prowlarr's key, which are dropped; Bazarr's download call queues and returns at once.
