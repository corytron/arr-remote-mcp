# Research: the Prowlarr API that the Prowlarr tools use

Date: 2026-12-18 (issue #77). Sources, in order of weight:
- The client as built: `internal/prowlarr/`, with `internal/mcp/prowlarr_tools.go` and `internal/mcp/prowlarr_own.go` for how the tools use it, and `ProwlarrIndexerIDs` in `internal/sonarr` and `internal/radarr`.
- Prowlarr's source on GitHub, [`Prowlarr/Prowlarr`](https://github.com/Prowlarr/Prowlarr): the controllers and resources at the tag `v3.2.0.5840`, and the generated OpenAPI document `openapi.json` at the same tag. The document's `info.version` is the constant `1.0.0`, so only the tag ties it to a release. At fetch time it was byte-identical to the `develop` and `master` copies.
- Read-only `GET` calls against a running Prowlarr 3.2.0.5840 (branch `develop`, a pre-release). Latest stable at the time was 3.1.0.5799. No real values from that instance appear here.
- The Servarr pieces that Prowlarr shares with [Sonarr](sonarr-api.md) (status, health, commands, paging) are described there and only the differences are recorded here.

Each fact below is marked **[src]** (read in source or the OpenAPI document), **[live]** (seen in a read-only call), or both. Design context is in [`../multi-app.md`](../multi-app.md) (§5.2, §5.3, §6); decision D13 there is the read-only-fields rule.

## 1. Version, base path, auth, errors

- **Version researched:** Prowlarr 3.2 (the multi-app plan names 3.2). The running build reported 3.2.0.5840 [live]. The client reads `/system/status` and does not branch on the version.
- **Base path:** `/api/v1`, not `/api/v3` as in Sonarr and Radarr. There is no `/api/v3` [src, live]. An instance with a URL base serves `/<base>/api/v1/...`, and the configured URL includes it.
- **Auth:** the `X-Api-Key` header. Prowlarr also accepts the key as an `apikey` query parameter. **This server never puts the key in a query string**: URLs end up in logs and in rows that Prowlarr itself writes (sections 8 and 9). A request without a valid key gets 401 with an empty body [live].
- **Unauthenticated routes:** `GET /ping` answers 200 `{"status":"OK"}`, is cacheable for a year, and carries the build time in `Last-Modified`. The server does not use it [live].
- **Error shape:** a JSON object `{message, description}`. On 404 and 500 `description` holds a .NET stack trace with source paths [live]. Only `message` is shown; the stack trace is dropped.
- **Size of the API:** 128 operations in the OpenAPI document, 118 of them under `/api/v1`, against 240 in Sonarr's. 64 paths share a name with Sonarr and Radarr, but a shared name is not a shared shape: Prowlarr's `/indexer` is a definition manager, not a search provider with fixed settings [src].
- **Not in Prowlarr:** `/series`, `/movie`, `/queue`, `/calendar`, `/wanted`, `/episode`, `/qualityprofile`, `/rootfolder`, `/blocklist`, `/manualimport`, `/parse` and `/release`. Searching and grabbing sit under `/search` [src].
- **Paging:** `/history` is a paged `{page, pageSize, totalRecords, records}` envelope. `sortKey` is not validated: an unknown key answers 200 and falls back to `date`. `/indexer`, `/indexerstatus`, `/applications` and `/command` are unpaged arrays [src, live].
- **Enums** are camelCase strings in answers [src]: `protocol` `unknown|usenet|torrent`, `privacy` `public|semiPrivate|private`, `ApplicationSyncLevel` `disabled|addOnly|fullSync`, `HealthCheckResult` `ok|notice|warning|error`.

## 2. Status and health

| Call | Fields kept |
|---|---|
| `GET /system/status` | The shared status type (`version`, `appName`, `instanceName`, `startTime` and similar). Version 3.2.0.5840, SQLite, Docker, forms auth [live] |
| `GET /health` | `[{source, type, message, wikiUrl}]`, as Sonarr's. `wikiUrl` is decoded by the client, but the tools leave it out of Prowlarr's issues (no-URL rule in the output) |

- A Prowlarr with no enabled indexer reports an `error` from the source `IndexerCheck`, "No indexers enabled, Prowlarr will not return search results" [live]. Health messages are sanitised like any other third-party text.
- `get_overview` for Prowlarr combines `/health`, the indexer list, `/indexerstatus` and `/applications`, each part named in `errors` if it fails.

## 3. Indexers and their failure records

| Method, path | Parameters | Fields kept |
|---|---|---|
| `GET /indexer` | none | `id`, `name`, `implementation`, `protocol`, `privacy`, `enable`, `priority`, `appProfileId`, `tags`, and the embedded `status` |
| `GET /indexer/{id}` | the id | the same, plus `supportsRss`, `supportsSearch`, `supportsPagination` and `capabilities` |
| `GET /indexerstatus` | none | `indexerId`, `mostRecentFailure`, `disabledTill` (`initialFailure` is not decoded) |

- `capabilities` holds `limitsMax`, `limitsDefault`, `supportsRawSearch`, the parameter lists `searchParams`, `tvSearchParams`, `movieSearchParams`, `musicSearchParams`, `bookSearchParams`, and a `categories` tree. Each indexer row carries its full capabilities, which make a row large [live]. The list route therefore decodes none of it; only `get_indexer` does.
- The category tree has two levels (category, sub-category), so the output type has no recursive schema.
- **Failure model:** Prowlarr backs an indexer off after failures and re-enables it at `disabledTill` [src]. `GET /indexerstatus` lists only the indexers that are currently blocked, and the same record is embedded as `status` in the indexer row. The client takes the status route first and the embedded record second. An indexer with a status row is **failing**; not enabled is **disabled**; the rest are **up**. Counts: total, up, failing, disabled.
- `GET /indexer` and `GET /indexerstatus` are cached for 60 seconds; a write empties the cache. `GET /indexer/{id}` is not cached. An unknown id is a 404, shown as `not_found`.
- `sortName`, `definitionName`, `redirect`, `indexerUrls`, `fields` and the other row keys are not declared in any Go type, so they are never decoded.
- **`GET /indexer/schema`** is 6.4 MB (666 definitions) [live]. It is never called.

## 4. Indexer statistics

- `GET /indexerstats`, optionally with `startDate` and `endDate` (RFC 3339). The client sends both for a `days` window (1 to 3650) and neither for "everything Prowlarr has" [src].
- Answer: `{indexers[], userAgents[], hosts[]}`.
  - Indexer row: `indexerId`, `indexerName`, `averageResponseTime` (milliseconds [live]), `averageGrabResponseTime`, `numberOfQueries`, `numberOfGrabs`, `numberOfRssQueries`, `numberOfAuthQueries`, `numberOfFailedQueries`, `numberOfFailedGrabs`, `numberOfFailedRssQueries`, `numberOfFailedAuthQueries`.
  - `userAgents[]`: `userAgent`, `numberOfQueries`, `numberOfGrabs`. The user agent names the calling app (Sonarr, Radarr, Prowlarr), which answers "which app is using the indexers" without another call.
  - `hosts[]` holds the callers' addresses. **It is not declared in any type**, so it is never decoded [live].
- The failure counts are the way to tell "all indexers failed" from "no hits" after an empty search (section 8).

## 5. Applications and sync level

- `GET /applications` (cached 60 s). Kept: `id`, `name`, `implementation`, `syncLevel`, `enable`, `tags`. Not kept: `fields`, which holds the app's address, its API key (masked), the Prowlarr address as the app sees it, the sync categories and an optional user name and password [src, live].
- `syncLevel` is `disabled`, `addOnly` or `fullSync`. The client calls an application **synced** when it is enabled and its level is not `disabled`.
- One app profile ("Standard": RSS, automatic and interactive search on, minimum seeders 1) is the default; `appProfileId` is shown per indexer and no app profile route is called [live].
- `list_indexer_apps` joins this list with the indexer lists of the configured Sonarr and Radarr (section 11).

## 6. History and its event types

- `GET /history` with `page`, `pageSize` (default 50, at most 500 in the client, 50 in the tool), `sortKey=date`, `sortDirection=descending`, and optionally `indexerIds`, `eventType` and `successful=false`.
- **The filter takes a number, the answer carries a name.** An `eventType` name is a 400. The numbers follow the enum's order [src, live]:

| Tool name | Number sent | Name in the answer |
|---|---|---|
| `grabbed` | 1 | `releaseGrabbed` |
| `query` | 2 | `indexerQuery` |
| `rss` | 3 | `indexerRss` |
| `auth` | 4 | `indexerAuth` |
| (not filterable) | none | `indexerInfo`, shown as `info` |

  The tools offer the four names; an unknown name is refused before any request. Numbers 1 and 2 were confirmed live; 3 and 4 follow the enum order in the document [src].
- A row is `{id, indexerId, date, eventType, successful, data}`. `data` is decoded by an allowlist: `query`, `queryType`, `categories`, `source` (the calling app), `elapsedTime`, `queryResults`, `grabTitle`. The other keys (`url`, `host`, `cached`, `limit`, `offset`, `grabMethod`, search ids) are never decoded.
- **Quirk:** query and RSS rows hold `data.url`, which on many rows contains the key used for the call, and `data.host`, the caller's address. Both are dropped (section 9).
- An event filter on an instance with no history answers 200 with the same empty envelope whatever the value, so an empty answer proves nothing about a filter [live]. A page with no rows for an `indexer_id` that does not exist is `not_found` in the tool; the id is checked against `/indexer`.
- `GET /history/indexer` (a plain array) and `GET /history/since` exist and are not used.

## 7. Commands

- `GET /command` and `GET /command/{id}` give the Servarr command shape: `id`, `name`, `status` (`queued|started|completed|failed|aborted|cancelled|orphaned`), `trigger`, `priority`, `queued`, `started`, `ended`, `duration` (a .NET time span string), `message`. `get_command` reads these.
- `POST /command` takes `{"name": "<Name>"}`. The server allows three names and refuses everything else with `invalid_command`:

| Name | What it does [src] |
|---|---|
| `ApplicationIndexerSync` | Pushes the indexers to Sonarr and Radarr, as the six-hourly task does. It has a `forceSync` option that the server does not send |
| `CheckHealth` | Re-runs the health checks |
| `IndexerDefinitionUpdate` | Refreshes the indexer definitions (daily task) |

- The body is exactly `{"name": ...}`. The client refuses a body with any other key, because these three take no parameters.
- **Left out on purpose:** `ResetApiKey` (invalidates the key this server holds), `Restart`, `Shutdown`, `Backup`, `ClearHistory`, `CleanupHistory`, `ClearLog`, `DeleteLogFiles`, `ApplicationUpdate` and the rest [src]. There is no search command: searching is `GET /search`.
- Prowlarr returns the queued command, or an identical command already queued or running. The POST is never retried. `run_command` takes the lock `command:<name>` and needs the scope `prowlarr:write`.
- **Not settled:** whether Prowlarr reads command parameters at the top level of the body, as Radarr 7 does. The three allowed commands take none, so this does not matter yet.

## 8. Indexer search

- `GET /search` with `query`, `type` (`search`, `tvsearch` or `movie`), optional `indexerIds` (repeated), `categories` (repeated Newznab ids: TV 5000, Movies 2000) and `limit`. The client refuses an empty query. Timeout 80 s (the tool layer's own budget is 85 s). **Never retried**: each call queries outside indexers and counts against their limits.
- The answer is a flat array with no paging envelope. `limit` is passed to each indexer, so it is a per-indexer limit, and some indexers ignore it. In the one approved probe (section 12), a limit of 5 across the indexers returned hundreds of rows (hundreds of KB) in under 4 s, because one indexer ignored it. The tool therefore caps the total itself and reports `total` and `truncated`.
- **An empty array can mean "all indexers failed".** Prowlarr turns any exception other than a search-failed error (which is a 400 with a message) into an empty list [src]. The tool cannot tell the two apart; `get_indexer_stats` and `get_history` with `failed_only` show the failures.
- Row keys: `title`, `sortTitle`, `indexerId`, `indexer`, `protocol`, `size`, `age`, `ageHours`, `publishDate`, `categories[]`, `grabs`, `files`, `seeders`, `leechers`, `indexerFlags[]`, `imdbId`, `tmdbId`, `tvdbId`, `tvMazeId`, `fileName`, `infoHash`, `guid`, `infoUrl`, `commentUrl`, `downloadUrl`, `magnetUrl` [live].
- **Kept:** `title`, `size`, `age`, `ageHours`, `publishDate`, `seeders`, `leechers` (absent for usenet, so they are pointers and print as absent), `categories` (names), `indexerId`, `indexer`, `protocol`.
- **Why the links are dropped:** `downloadUrl` and `magnetUrl` both point at Prowlarr, in the form `{server}{base}/{indexerId}/download?apikey=<Prowlarr key>&link=...&file=...` [src], and this was confirmed by comparing them with the key in the one approved probe (the key was not printed). Magnet links go through the same proxy. `guid` can itself be a magnet link or a tracker address. See section 9.
- **Categories** come back as a tree and again as flat names like `TV/HD`. The client keeps the part before the `/`, once each.
- Results are cached by Prowlarr for 30 minutes so that a later grab works [src]. Nothing is grabbed here.

## 9. Never read into output, never written

| What | Why |
|---|---|
| `fields` of an indexer, application, download client, indexer proxy or notification | Settings that hold cookies, passkeys, passwords, API keys and webhook addresses. Masking is by each field's `privacy` tag and only the `apiKey` and `password` tags are masked as `********` [src]. A Discord or Slack webhook address is `normal` and comes back in clear [src]. Cardigann indexer fields named `password`, `apikey`, `cookie` and `passkey` are mostly tagged `normal` in the definitions, and the converter fills them from the stored value without a tag, so they may come back in clear [src]. This was **not** confirmed live (section 12). The allowlist rule holds either way |
| `baseUrl`, `indexerUrls`, `prowlarrUrl` | Addresses that can carry a passkey in the path or query, or give the network layout. The only use of an address is section 11, and the address is not kept |
| History `data.url` and `data.host` | The URL holds a key-like string on many rows; the host is the caller's address |
| Search `downloadUrl`, `magnetUrl` | They hold Prowlarr's own API key (section 8) |
| Search `guid`, `infoUrl`, `commentUrl`, `fileName`, `infoHash` | `guid` can be a magnet link; the others can carry tracker keys or identify the release |
| Stats `hosts` | Callers' addresses |
| Adding, editing, deleting an indexer, application, proxy, notification or download client | A `PUT` replaces the whole record and resets any `fields` that are not sent, so a client that rebuilds a record without a masked value (`********` round-trips) overwrites the stored secret [src]. Adding or editing an indexer also needs the secrets. Not offered |
| Grabbing through Prowlarr | Grabs stay with Sonarr and Radarr, which choose by quality and keep history |

No Go type in `internal/prowlarr` declares a map, a link, `fields`, a host or a secret, and a test walks the types by reflection to keep it so. What is not declared is never decoded, which holds in the logs too.

## 10. Enabling or disabling indexers

- `PUT /indexer/bulk` with a body of exactly `{"ids": [...], "enable": <bool>}` [src, spec]. The bulk resource is a partial editor: only the properties that are sent change, so tags, app profile, priority and seed limits are left alone. A full `PUT /indexer/{id}` is never used, for the reason in section 9.
- Ids are deduplicated, positive, 1 to 100. The answer (the edited indexers, with their settings) is **not decoded**. A fake answers 202 and 400 on any other key; the real status and body shape are unconfirmed.
- The tool `set_indexer_enabled` checks that every id exists, previews each change, and only on `confirm` takes the lock `indexer:<id>`, sends only the ids whose state differs, then re-reads the list and reports `changed[]` and `not_applied[]`. It needs `prowlarr:write` and is only registered when writes are on.
- A disabled indexer is not searched, not synced and not shown as failing.

## 11. Matching a synced indexer back to its Prowlarr id

Prowlarr creates a matching Torznab or Newznab indexer in Sonarr and Radarr. Its name ends in `(Prowlarr)`, its API key is masked, and its `baseUrl` setting ends in the Prowlarr indexer id, as `<address>/<id>/` [live]. Prowlarr keeps its own mapping from local to remote id internally and no call exposes it, and the ids in the apps are unrelated numbers. The only link is that address.

- `ProwlarrIndexerIDs` in `internal/sonarr` and `internal/radarr` calls `GET /indexer` (not cached) and decodes, from each row's `fields`, only the entry named `baseUrl`. The value goes straight to `IndexerIDFromSyncedURL`, which keeps one number and drops the rest: it cuts anything from `?` or `#`, strips trailing slashes and a trailing `/api`, takes the last path segment, and accepts positive digits of at most nine characters. The address is not stored, returned or logged. An indexer with no such number (added by hand) is left out.
- `list_indexer_apps` compares those ids with Prowlarr's own list and reports `in_sonarr` and `in_radarr` per indexer. An app that is not configured is not listed; an app that is configured but has no read grant is `not_granted`; a read error carries its code.
- Sonarr 5 and Radarr 7 both gave the same pattern [live]. A URL base before the id works; a trailing `/api` is tolerated because a Newznab address can end that way [src, not seen].

## 12. Seen live and not seen

**Seen with read-only calls against a real Prowlarr 3.2.0.5840** (an empty instance first, then one with indexers of three kinds, linked apps and download clients):
- Auth and base path: 401 without a key, `/api/v1`, `/ping` unauthenticated.
- `/system/status`, `/health`, `/indexer`, `/indexerstatus` (empty), `/indexerstats` (including `userAgents`), `/applications`, `/appprofile`, `/command`, `/history` (including paging, `sortKey` not validated, and the filter taking numbers only), `/indexer/schema` (size, field privacy counts), `/indexer/categories`.
- Secrets: a private tracker's cookie and the API keys of both Newznab indexers came back masked. The one clear field that looked like a secret was `userAgent`, which is not. Application and download client API keys were masked; user names were clear.
- The shape of a synced indexer in the other apps, and that every indexer was present in both.
- Search: **one approved `GET /search` on 2026-12-17**, sent with the owner's OK because it queries outside indexers. It was a single call with a blank query and `type=search`, once across all indexers and once for one indexer by id. It confirmed the row keys, the key-bearing links and the per-indexer `limit`.

**Writes: none was sent to a real Prowlarr.** The only non-`GET` calls in the tests go to the fake in `test/fake`: `POST /command` and `PUT /indexer/bulk`. The one search above is the only call that left the read-only rule, and it changed nothing in Prowlarr beyond its own query counters and history.

**Not seen, from source only:**
- A failing indexer's status row (`disabledTill`, `mostRecentFailure`, `initialFailure`) and how it looks in the embedded `status`. The fake follows the document.
- A private Cardigann tracker's settings, and so whether those secrets come back in clear.
- The answer of `PUT /indexer/bulk` and of `POST /command`, and whether a command takes top-level parameters.
- History event numbers 3 and 4 and the `indexerInfo` event; the `data` keys of an auth row.
- The all-failed search answer, and a usenet row's `seeders` (the fake has it null).
- Stats units other than milliseconds for the response times.
