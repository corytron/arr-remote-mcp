# Research: the Sonarr API that release 1 uses

Date: 2026-12-14 (issue #1). Sources:
- Sonarr's source on GitHub, [`Sonarr/Sonarr`](https://github.com/Sonarr/Sonarr). Branch `main` is Sonarr 4. Branch `develop` is Sonarr 5, which has both `src/Sonarr.Api.V3` and a new `src/Sonarr.Api.V5`.
- The generated OpenAPI document, [`src/Sonarr.Api.V3/openapi.json`](https://github.com/Sonarr/Sonarr/blob/main/src/Sonarr.Api.V3/openapi.json), also published at [sonarr.tv/docs/api](https://sonarr.tv/docs/api/).
- Read-only `GET` calls against a running Sonarr 5 `develop` build. No real values from it appear here.

Paths below are relative to `src/` on `main` unless a branch is named.

## 1. Which API version

| Sonarr | `/api/v3` | `/api/v5` |
|---|---|---|
| 3.x | yes (older shapes: language profiles, no custom formats) | no |
| 4.x (`main`) | yes | no |
| 5.x (`develop`) | yes, served alongside v5 (checked: `GET /api/v3/system/status` returns 200 on a 5.0 build) | yes |

**Decision (D5 in the contract):** the server speaks **`/api/v3` only**. That one dialect covers Sonarr 4 and 5, which is nearly every install today. Sonarr 3 may work, but it is not tested (it has no `customFormats` or per-item `languages`). `/api/v5` can be added behind the same `sonarr` package interface if v3 is ever removed.

**Auth:** the `X-Api-Key` header, with the key from Settings → General (`config.xml` `<ApiKey>`). A wrong key gets 401. The key gives full admin access. Sonarr has no scoped keys, so every limit lives in this server: an allowlist of endpoints and commands.

**URL base:** an instance with a URL base (Settings → General) serves `/<base>/api/v3/...`. The configured Sonarr URL includes it.

## 2. Library

- `GET /api/v3/series` → `SeriesResource[]` (`Sonarr.Api.V3/Series/SeriesResource.cs`). Fields used: `id`, `title`, `year`, `tvdbId`, `imdbId`, `status` (`continuing`, `ended`, `upcoming`, `deleted`), `ended`, `monitored`, `monitorNewItems` (`all`, `none`), `seriesType` (`standard`, `daily`, `anime`), `network`, `path`, `rootFolderPath`, `qualityProfileId`, `seasonFolder`, `tags`, `added`, `previousAiring`, `nextAiring`, `statistics` and `seasons[]`.
- `statistics` (`SeriesStatisticsResource`): `seasonCount`, `episodeFileCount`, `episodeCount` (monitored and aired, or with a file), `totalEpisodeCount`, `sizeOnDisk`, `releaseGroups[]`, `percentOfEpisodes`.
- `seasons[]` (`SeasonResource`): `seasonNumber`, `monitored`, `statistics` (`SeasonStatisticsResource`: the same counts, plus `previousAiring` and `nextAiring`). Season 0 is specials.
- `GET /api/v3/series/{id}` returns one series. Measured: a library of about 130 series returns about 1 MB of JSON (images, alternate titles and translations are most of it). The tool output therefore keeps only the fields above and caps the text fields.
- `GET /api/v3/episode?seriesId=&seasonNumber=` → `EpisodeResource[]`: `id`, `seasonNumber`, `episodeNumber`, `title`, `airDateUtc`, `hasFile`, `monitored`, `episodeFileId`. Manual import uses this to turn episode numbers into episode ids.

## 3. Adding a series

- `GET /api/v3/series/lookup?term=` (`SeriesLookupController`) searches Sonarr's metadata proxy (SkyHook, TVDB-based). `term` may be free text or `tvdb:<id>`. Each result is a `SeriesResource`, and `id` is non-zero only when the series is already in the library.
- `POST /api/v3/series` with a lookup result, plus:
  - `qualityProfileId`
  - `rootFolderPath`
  - `seasonFolder`
  - `monitored`
  - `seriesType`
  - `monitorNewItems`
  - `tags`
  - `addOptions` (`AddSeriesOptions`): `monitor` (`MonitorTypes`, see below), `searchForMissingEpisodes`, `searchForCutoffUnmetEpisodes`, `ignoreEpisodesWithFiles`, `ignoreEpisodesWithoutFiles`.
  
  Sonarr builds `path` from the root folder and the series folder format. A duplicate `tvdbId` is refused with 400 (a validation error).
- `MonitorTypes` (`NzbDrone.Core/Tv/MonitoringOptions.cs`): `unknown`, `all`, `future`, `missing`, `existing`, `firstSeason`, `lastSeason`, `latestSeason` (obsolete), `pilot`, `recent`, `monitorSpecials`, `unmonitorSpecials`, `none`, `skip`. The tool accepts every value except `unknown`, `latestSeason` and `skip`.
- `GET /api/v3/rootfolder` → `{id, path, accessible, freeSpace, totalSpace, unmappedFolders[]}`.
- `GET /api/v3/qualityprofile` → `{id, name, upgradeAllowed, cutoff, items[], minFormatScore, cutoffFormatScore, minUpgradeFormatScore, formatItems[]}`. `items` is a tree: an entry holds either a `quality` or a named group of `items`, and each has `allowed`. In Sonarr 4 and later, languages are not a profile setting: they are custom formats. `languageProfileId` survives on series as a dead field.

## 4. Deleting a series

- `DELETE /api/v3/series/{id}?deleteFiles=<bool>&addImportListExclusion=<bool>` (`SeriesController.DeleteSeries`). With `deleteFiles=true` Sonarr deletes the series folder: to the recycle bin when one is set (Settings → Media Management), otherwise permanently. The call returns at once. Deleting the files runs in the request on Sonarr 4 and 5.
- The preview gets everything it shows from `GET /series/{id}`: `path`, `statistics.sizeOnDisk` and `statistics.episodeFileCount`. Whether a recycle bin is set comes from `GET /api/v3/config/mediamanagement` (`recycleBin`, a path or empty), which the preview reports so the "Are you sure?" can say whether deleted files are recoverable.

**Deleting one file (#103), read in the source (`develop`) and by read-only `GET`s on a real Sonarr 5 and Radarr 7:**
- `DELETE /api/v3/episodefile/{id}` (`EpisodeFileController.DeleteEpisodeFile`); an unknown id is 404, "Episode file not found". `MediaFileDeletionService.DeleteEpisodeFile` refuses with 409 when the series' root folder is missing or empty, moves the file to the recycle bin when one is set and deletes it otherwise, then removes the file record even when the file was already gone from disk. A bulk form, `DELETE /episodefile/bulk`, exists and is not used.
- **A manual delete can unmonitor.** `EpisodeService.Handle(EpisodeFileDeletedEvent)` clears the file from its episodes and, for a manual delete with `autoUnmonitorPreviouslyDownloadedEpisodes` on ("Unmonitor Deleted Episodes" in Settings → Media Management, part of `GET /config/mediamanagement`), sets them unmonitored. Sonarr's own delete button goes the same way. The real Sonarr had it on, with no recycle bin.
- `GET /episodefile/{id}` answers one file (`seriesId`, `seasonNumber`, `relativePath`, `size`, `quality`); `GET /episode?episodeFileId=` its episodes, one or several.
- Radarr: `DELETE /api/v3/moviefile/{id}` (`MovieFileController.DeleteMovieFile`), 404 for an unknown id, the same root-folder refusals and recycle bin; `MovieService.Handle(MovieFileDeletedEvent)` unmonitors the movie when `autoUnmonitorPreviouslyDownloadedMovies` is on. A movie's file id is `movieFile.id` of `GET /movie/{id}`, and `GET /moviefile/{id}` answers the file with its `movieId`.
- Neither delete starts a search or adds to the blocklist.
- The tool's preview was run through the server against both real apps with a transport that refuses anything but `GET` (2026-12-20): four `GET`s for an episode file, three for a movie. No delete was sent to a real app.

## 5. Health and what Sonarr connects to

- `GET /api/v3/health` → `HealthResource[]`: `{source, type, message, wikiUrl}`. `type` is `ok`, `notice`, `warning` or `error`, and `source` is the check's class name.
- **Sonarr has no per-provider status endpoints.** `/indexerstatus` and `/downloadclient/status` are 404 on Sonarr 5, and no such controllers exist on `main`. Failing providers are reported through health checks instead:
  - `IndexerStatusCheck`, `IndexerLongTermStatusCheck`, `IndexerRssCheck`, `IndexerSearchCheck`, `IndexerJackettAllCheck`
  - `DownloadClientCheck`, `DownloadClientStatusCheck`, `DownloadClientRootFolderCheck`, `DownloadClientSortingCheck`, `DownloadClientRemovesCompletedDownloadsCheck`
  - `ImportListStatusCheck`, `ImportListRootFolderCheck`
  - `NotificationStatusCheck`
  - `RootFolderCheck`, `RemotePathMappingCheck`, `MountCheck`
  
  These live in `NzbDrone.Core/HealthCheck/Checks/`. The health tool groups messages by these sources against the configured providers.
- The configured providers:
  - `GET /api/v3/downloadclient`: `{id, name, implementation, protocol, enable, priority, removeCompletedDownloads, removeFailedDownloads, tags, fields[]}`
  - `GET /api/v3/indexer`: `{id, name, implementation, protocol, enableRss, enableAutomaticSearch, enableInteractiveSearch, priority, ...}`
  - `GET /api/v3/importlist`: `{id, name, implementation, enableAutomaticAdd, ...}`
  - `GET /api/v3/notification`: `{id, name, implementation, on*, ...}`
  
  **`fields[]` holds the provider's settings, including passwords and API keys (masked as `********` by Sonarr 4 and later, but not by older versions). It is never read into our output.**
- `GET /api/v3/system/status`: `{appName, instanceName, version, branch, osName, isDocker, startTime, authentication, urlBase, databaseType, ...}`.
- `GET /api/v3/diskspace` → `{path, label, freeSpace, totalSpace}[]`, for every mount Sonarr sees.

## 6. Commands

- `POST /api/v3/command` with `{name, ...fields}` (`Sonarr.Api.V3/Commands/CommandController.cs`) returns a `CommandResource` at once: `{id, name, commandName, status, result, queued, started?, ended?, duration?, message?, body, trigger}`. `GET /api/v3/command/{id}` reads it later, and `GET /api/v3/command` lists recent ones.
- `status` (`NzbDrone.Core/Messaging/Commands/CommandStatus.cs`): `queued`, `started`, `completed`, `failed`, `aborted`, `cancelled`, `orphaned`. `result` is `unknown`, `successful` or `unsuccessful`.
- Identical commands are de-duplicated by Sonarr: posting one whose name and body equal a queued or started command returns that command (`NzbDrone.Core/Messaging/Commands/CommandQueueManager.cs`, `Push`). A repeated `RssSync` is therefore harmless.
- Command bodies (`NzbDrone.Core/...Command.cs`):

| Name | Fields | Effect |
|---|---|---|
| `RefreshSeries` | `seriesIds[]` (Sonarr 4+; older `seriesId`), `isNewSeries` | Re-reads metadata, then rescans disk. With no ids: every series |
| `RescanSeries` | `seriesId?` | Rescans disk for one series, or all |
| `RssSync` | none | Fetches every indexer's RSS feed now |
| `DownloadedEpisodesScan` | `path?`, `downloadClientId?`, `importMode` | Imports finished downloads (a path, or the download clients' completed folders) |
| `MissingEpisodeSearch` | `seriesId?`, `monitored` | Searches for missing monitored episodes |
| `CutoffUnmetEpisodeSearch` | `seriesId?`, `monitored` | Searches for upgrades below the profile cutoff |
| `SeriesSearch` | `seriesId` | Searches every monitored episode of a series |
| `SeasonSearch` | `seriesId`, `seasonNumber` | Searches one season |
| `EpisodeSearch` | `episodeIds[]` | Searches specific episodes |
| `RefreshMonitoredDownloads` | none | Re-reads the download clients' queues |
| `CheckHealth` | none | Re-runs the health checks |
| `ManualImport` | `files[]`, `importMode` | See §7 |

  Every other command is outside the allowlist. That includes `RenameFiles`, `RenameSeries`, `MoveSeries`, `DeleteLogFiles`, `ApplicationUpdate`, `Backup`, `ClearBlocklist` and `ResetApiKey`.

## 7. Manual import: the triage path

### 7.1 Finding stuck downloads
- `GET /api/v3/queue?page=&pageSize=&includeUnknownSeriesItems=true&includeSeries=false&includeEpisode=false` → `{page, pageSize, totalRecords, records[]}` (`Sonarr.Api.V3/Queue/QueueResource.cs`). Fields used:
  - `id`, `downloadId`, `title`
  - `seriesId?`, `episodeId?`, `seasonNumber?`
  - `quality`, `languages`, `customFormatScore`
  - `size`, `sizeleft`
  - `status`, `trackedDownloadStatus`, `trackedDownloadState`
  - `statusMessages[{title, messages[]}]`, `errorMessage`
  - `downloadClient`, `indexer`, `protocol`, `outputPath`
  - `added`, `estimatedCompletionTime`
- `trackedDownloadState` (`NzbDrone.Core/Download/TrackedDownloads/TrackedDownload.cs`, enum `TrackedDownloadState`): `downloading`, `importBlocked`, `importPending`, `importing`, `imported`, `failedPending`, `failed`, `ignored`. `trackedDownloadStatus` is `ok`, `warning` or `error`.
- **Stuck** means `importBlocked` or `importPending` with a warning or error, or `failedPending`. These are the downloads Sonarr will not import by itself.
  - Typical `statusMessages`: "Found matching series via grab history, but release was matched to series by ID. Automatic import is not possible", "No files found are eligible for import", "Episode … was not found in the grabbed release", "Not an upgrade for existing episode file(s)", "Sample".
  - Measured on a real instance: queue items in `importBlocked` with exactly this shape, which is the release 1 motivating case.
- Queue items with `status: delay` (held by a delay profile) have no `trackedDownloadState`. They are not stuck.
- **One record per episode.** The v3 queue maps a tracked download to one record per episode it covers (`QueueService`), so a season pack is several records sharing a `downloadId` and the download's full `size`. With `includeSeries=true&includeEpisode=true` each record carries its `series` and `episode`, which gives the episode numbers without more calls.
- Records held by a delay profile (pending releases, `status: delay`) have **no `downloadId`** and no tracked state: Sonarr has not sent them to a client yet. Measured on a real instance.
- The `id` in `/queue` changes over time. It is not stable across Sonarr restarts. **`downloadId` is the stable key**, and every triage tool uses it.

### 7.2 Candidates and rejections
- `GET /api/v3/manualimport?downloadId=<id>&filterExistingFiles=true` (or `folder=<path>`, optionally `seriesId`, `seasonNumber`) → `ManualImportResource[]` (`Sonarr.Api.V3/ManualImport/ManualImportController.cs`, `ManualImportResource.cs`). Each candidate has:
  - `path`, `relativePath`, `folderName`, `name`, `size`
  - `series?` (a full series), `seasonNumber?`, `episodes[]` (full episodes)
  - `releaseGroup`, `quality`, `languages[]`, `customFormats[]`, `customFormatScore`, `qualityWeight`
  - `indexerFlags`, `releaseType` (`unknown`, `singleEpisode`, `multiEpisode`, `seasonPack`), `downloadId`
  - `rejections[{reason, type}]`, where `type` is `permanent` or `temporary`
  - `id`, a hash of the path that is not stable, so we key on `path`
  
  The scan reads the download folder and parses it. It changes nothing.
- It can be slow: about 1 s per large folder measured, longer on network storage. With neither `downloadId` nor `folder` it returns HTTP 500 (measured), so the tool always sends one of them.

### 7.3 Re-evaluating corrected metadata (the preview)
- `POST /api/v3/manualimport` with `ManualImportReprocessResource[]`: `{path, seriesId, seasonNumber?, episodeIds[], quality, languages[], releaseGroup, downloadId, indexerFlags, releaseType}` (`ManualImportReprocessResource.cs`). This is `ReprocessItems`: Sonarr re-runs its import decision on the corrected values and returns each item with fresh `rejections`, `customFormats` and `customFormatScore`. **It changes nothing on disk or in the database**, which makes it the right preview for a correction.
- The reply is the same `ManualImportReprocessResource[]`, not `ManualImportResource`: the series comes back as `seriesId` only, with **no `series` object**, and there is no `relativePath`, `name` or `size`. `episodes` is filled and `episodeIds` is cleared (`ManualImportController.ReprocessItems`).

### 7.4 Doing the import (the confirm)
- `POST /api/v3/command` with `{name: "ManualImport", importMode: "auto"|"move"|"copy", files: [ManualImportFile]}` (`NzbDrone.Core/MediaFiles/EpisodeImport/Manual/ManualImportCommand.cs`, `ManualImportFile.cs`). Each file is `{path, folderName?, seriesId, episodeIds[], episodeFileId?, quality, languages[], releaseGroup, indexerFlags, releaseType, downloadId}`.
  - `auto` lets Sonarr choose: move for a download client that does not seed, copy (hard link where possible) otherwise.
- **The command imports what it is given, even if rejected.** `ManualImportService.Execute` builds each decision as `new ImportDecision(localEpisode)` with no rejections, without re-running the rejection specifications, which is how the UI can import a rejected file once the user has chosen. The server therefore checks the rejections itself: a file still permanently rejected after reprocessing needs an explicit `allow_rejected` (contract §5).
- The outcome is the command's `status` and `result`. Per-file success is visible afterwards as the queue item leaving the queue, and in `GET /api/v3/history?downloadId=` (`downloadFolderImported` events).

### 7.5 Lookups used for corrections
- `GET /api/v3/qualitydefinition` → `{id, quality{id, name, source, resolution}, title, weight, minSize, maxSize, preferredSize}`. Sizes are MB per minute of runtime. A quality name the user gives (for example `WEBDL-1080p`) is resolved against `quality.name` here. The revision (`{version, real, isRepack}`) is kept from the candidate unless the user says it is a proper or repack.
- `GET /api/v3/language` → `{id, name}[]`, the language names to resolve.

## 8. Untrusted text

Series titles and overviews come from metadata providers, while release titles, file names, status messages and health messages come from indexers, download clients or the file system. All of it is data from other people's software and is treated as untrusted (contract D9): stripped of markup and control characters, capped, and returned only in labelled fields.

## 9. Release 2 endpoints (contract §5.2, §5.3, D16–D18)

From the v5-develop OpenAPI spec (`src/Sonarr.Api.V3/openapi.json`) and read-only probing of a Sonarr 5. Each build PR confirms its shapes and adds what it learns here.

- **Volume.** A long-running library has tens of thousands of history rows and thousands of blocklist rows. `history`, `blocklist` and `wanted/*` are paged (`page`, `pageSize`, `sortKey`, `sortDirection`) and return `{page, pageSize, totalRecords, records[]}`. Ask for one page; never page through everything.
- **Secrets in history and the blocklist.** A history record's `data` map holds per-event keys. For `grabbed` these include `downloadUrl`, `nzbInfoUrl` and `guid`, which for many indexers carry the indexer's API key. Blocklist rows carry similar fields. Read named keys only (contract §5.2 `get_history.details`).
- **Error bodies.** An unknown id returns 404 with a JSON body whose `description` is a .NET stack trace. Map it to `not_found` and pass none of it on.
- **`/episodefile` needs `seriesId`** (or `episodeFileIds`); without one it fails.
- **`PUT /series/{id}` replaces the whole resource.** A partial body can reset fields. Monitoring changes go through `PUT /series/editor` (`seriesIds`, `monitored`, `monitorNewItems`), `POST /seasonpass` (`series[{id, seasons[{seasonNumber, monitored}]}]`) and `PUT /episode/monitor` (`episodeIds`, `monitored`). (Taken from Sonarr's behaviour in general; not tried here, since writes were off limits.)
- **Queue removal.** `DELETE /queue/bulk` takes `{ids}` plus `removeFromClient`, `blocklist`, `skipRedownload` and `changeCategory` query flags. The ids are queue record ids: one per episode, so a season pack has several (§7.1).
- **One history or blocklist row by id.** Neither `GET /history/{id}` nor `GET /blocklist/{id}` exists (only `DELETE /blocklist/{id}`), and `/history` has no id filter. `sortKey=id` is **ignored**: history sorts by `date` or `series.sortTitle`, the blocklist by `date`, `indexer`, `series.sortTitle` or `sourceTitle`, and any other key falls back to `date`. Date order is not id order (rows of one season pack share a date), so no search by position works. The tools scan newest-first pages (`pageSize=250`, at most 20 pages = 5000 rows, 20 s) for the id; `mark_failed` scans `eventType=1` and, when that fails, one unfiltered scan to tell a non-grabbed event (`invalid_input`) from an unknown id. In the query `eventType` is the enum's number (`grabbed` = 1 of `unknown, grabbed, seriesFolderImported, downloadFolderImported, downloadFailed, episodeFileDeleted, episodeFileRenamed, downloadIgnored`), while the response carries the name. A history `data` map holds only string values (or null).
- **Mark failed.** `POST /history/failed/{id}` takes a `grabbed` history id. Sonarr marks the download failed, blocklists the release and, if automatic redownload is on, searches again.
- **Interactive search.** `GET /release?episodeId=` (or `seriesId&seasonNumber`) runs a live search on every enabled indexer and can take tens of seconds. The results are cached in Sonarr for 30 minutes, keyed by indexer id and guid. `POST /release` with `{guid, indexerId}` grabs from that cache and answers 404 once it has expired. Results carry `downloadUrl`, `magnetUrl`, `infoUrl`, `commentUrl` and `infoHash`; none of them may be passed on.
- **Season pass leaves unlisted seasons alone** (Sonarr `SeasonPassController.cs`, v5-develop). For each listed series it sets `series.Monitored` only if `monitored` is given, and sets a season's flag only for the season numbers in `seasons[]`; a season not listed keeps its flag, and a season number the series lacks is skipped without error. With no `monitoringOptions` it calls `SetEpisodeMonitoredStatus(series, null)`, which saves the series "without changing the episodes". So a season-only update changes no episode's flag. An unknown series id makes `Single()` throw (a 500, not a 404), so check the series first. The answer is `202 {}`.
- **Editor and episode-monitor answers.** `PUT /series/editor` and `PUT /episode/monitor` answer 202 (the series or episodes as saved); the spec lists `SeriesEditorResource` (`seriesIds`, `monitored`, `monitorNewItems`, `qualityProfileId`, `seriesType` (`standard`, `daily`, `anime`), `seasonFolder`, `rootFolderPath` with `moveFiles`, `tags` with `applyTags`: optional fields that apply only when present), `EpisodesMonitoredResource` (`episodeIds`, `monitored`) and `SeasonPassSeriesResource` (`id`, `monitored`, `seasons[SeasonResource]`). A season is `{seasonNumber, monitored, statistics}`; a series carries `monitorNewItems` (`all` or `none`).
- **`GET /rename` shape, probed read-only.** Each item has `id`, `seriesId`, `seasonNumber`, `episodeNumbers[]`, `episodeFileId`, `existingPath`, `newPath`, both **relative to the series folder** (`Season 01/x.mkv`, never absolute; a changed season folder format shows as a move between folders). `id` and `episodeFileId` are the same number. `seasonNumber` is optional; without it the whole series is listed.
- **ReleaseResource fields** (OpenAPI): `rejections` is an array of plain strings (not objects), `languages` is `[{id, name}]`, `protocol` is `unknown|usenet|torrent`, `seeders`/`leechers`/`downloadClient`/`indexer`/`guid` are nullable, and `ageHours` is a number. `POST /release` takes `{guid, indexerId}` (the other fields are optional) and echoes the posted body back, so its reply names no download client. An unknown episode or series id on `GET /release` is a 500 (from the Sonarr source, not a live check). The server decodes only an allowlist, so the URL fields and `infoHash` are never read.
- **Rename preview.** `GET /rename?seriesId&seasonNumber` lists `{episodeFileId, seasonNumber, episodeNumbers, existingPath, newPath}`. The `RenameFiles` command takes `{seriesId, files:[episodeFileId]}`.
- **Parse.** `GET /parse?title=` is a pure read that returns `parsedEpisodeInfo`, the matched `series` and `episodes`, `languages` and custom formats.
- **Shapes checked on a live Sonarr 5 (keys only).**
  - `/calendar`, `/wanted/missing`, `/wanted/cutoff`: episode records (`seriesId`, `seasonNumber`, `episodeNumber`, `title`, `airDateUtc`, `hasFile`, `monitored`, `episodeFileId`, `id`), plus `series` (`includeSeries`) and `episodeFile` (`includeEpisodeFile`, also honoured by `/wanted/cutoff`; `/wanted/missing` lacks it). `/wanted/cutoff` adds `lastSearchTime`. `/wanted/*` sort by `sortKey=episodes.airDateUtc` (bare `airDateUtc` works too) and answer `monitored=true` by default.
  - `/history`: the `eventType` filter takes Sonarr's integer enum (grabbed 1, seriesFolderImported 2, downloadFolderImported 3, downloadFailed 4, episodeFileDeleted 5, episodeFileRenamed 6, downloadIgnored 7), not the name. It is an array: a repeated key (`eventType=1&eventType=3`) answers the union (checked: the two totals add up). `seriesIds` filters by series (singular `seriesId` is ignored); an unknown id answers 200 with an empty page, as does `/blocklist?seriesIds=`. Free-text messages (`downloadFailed` `data.message`, blocklist `message`) often end in a link from the download client ("Aborted, cannot be completed - <URL>"); today they are help links, but nothing keeps an indexer link with a key out. `data` is a map of strings; a `grabbed` record's carries `downloadUrl`, `nzbInfoUrl`, `guid`, `indexer`, `downloadClientName`, `releaseGroup`, `size`, `protocol`, `customFormatScore`; an import's carries `importedPath`, `droppedPath`, `fileId`.
  - `/blocklist` records: `seriesId`, `episodeIds[]`, `sourceTitle`, `languages`, `quality`, `customFormats`, `date`, `protocol`, `indexer`, `message`, `series`, `id`.
  - `/episode?seriesId=<unknown>` answers 200 with `[]`, not 404: check the series first for `unknown_series`.
  - `/parse`: `{title, parsedEpisodeInfo{seasonNumber, episodeNumbers[], absoluteEpisodeNumbers[], fullSeason, special, quality, releaseGroup, ...}, series?, episodes[], languages[], customFormats[], customFormatScore}`; `series` is absent and `episodes` empty when no library series matches.
- `/api/v5` is not in the v5-develop OpenAPI file; v3 stays the API (D5).
