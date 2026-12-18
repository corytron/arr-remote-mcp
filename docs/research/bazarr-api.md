# Research: the Bazarr API that release 2 uses

Date: 2026-12-18 (issue #75). Bazarr 1.6 (source read at tag `v1.6.3`). Sources:
- Bazarr's source on GitHub, [`morpheus65535/bazarr`](https://github.com/morpheus65535/bazarr). The API resources are in [`bazarr/api`](https://github.com/morpheus65535/bazarr/tree/v1.6.3/bazarr/api).
- The swagger document each Bazarr serves at `/api/swagger.json` (public, no key). Its models are thin: most calls have no response model, so the source and the live calls settle the shapes.
- Read-only `GET` calls to a running Bazarr 1.6. No value from it appears here, except the version number.
- The client built from this record: `internal/bazarr/`. Where this file says "kept", it means a field the client declares. A field it does not declare is never decoded.

Contract: [multi-app.md](../multi-app.md) §6 (the Bazarr tools) and §5.4 (the waiting rule). Section 12 below says which facts were seen on a real Bazarr and which come from source alone.

## 1. Auth, base path and general shape

- **Base path:** `/api`. A Bazarr with a URL base serves `/<base>/api/...`, and the configured URL includes it. The client sets its API path to `/api` and nothing else.
- **Auth:** header `X-API-KEY`. The source also accepts the key as the query parameter `apikey` or a form field `apikey`. This server never uses those two, because a key in a URL ends up in logs. Only `GET /system/ping` and `GET /swagger.json` need no key. Any other route answers 401 without one.
- **One key, full power.** Bazarr has no read-only key and no scopes, so every limit lives in this server (allowlist of calls, `confirm` on writes).
- **Parameters go in the query string**, also for `PATCH` and `POST` (the resources use flask-restx `reqparse`). Only uploads use multipart, and none is sent. List filters use a repeated name with `[]`: `seriesid[]=7`, `radarrid[]=3`.
- **Booleans are strings.** Subtitle flags (`forced`, `hi`) go out as `True` or `False`. The download calls accept any case, but the client always sends this form. List filters in the source use lowercase `true` and `false` (this server sends none). Going the other way, Bazarr sends flags as `"True"`/`"False"` strings or as real booleans depending on the field, so the decoder (`flexBool`) accepts `true`, `"True"`, `1` and `null`.
- **Other string-typed values:** a series `year` is a string, a history `score` is a string such as `"92.5%"` or null, and a language profile's `cutoff` is an id or null. The decoders read each as a number or percent.
- **Success** of a write is `204` with an empty body. There is no job id in any answer.
- **Errors** are plain text with a status, not JSON (for example a `500` with a path-mapping hint when Bazarr cannot see a video file where Sonarr put it). The client maps 401, 404, 400/409 and others to its shared error kinds. It keeps the body text only for 400 and 409, so the path-mapping hint of a 500 does not reach the tool output.
- **Answers wrap rows** in `{"data": [...]}`, with `total` on the paged lists. Some routes send the bare list. `decodeRows` takes either, and an empty body or `null` is an empty list.
- **Ids are the Sonarr and Radarr ids.** `sonarrSeriesId`, `sonarrEpisodeId` and `radarrId` are the ids of Sonarr and Radarr themselves, so the `series_id` of a Sonarr tool is the `seriesid` of a Bazarr call. A new series is missing in Bazarr until its next sync from Sonarr, so a 404 for a known id can mean "not synced yet". Bazarr holds only episodes that have a file.
- **Untrusted text:** titles, history `description`, provider `status` (an error string from a third party), job names and `progress_message`, subtitle file names, tags. All of it goes through the server's sanitiser before output.

## 2. Status and health

| Call | Fields kept | Notes |
|---|---|---|
| `GET /system/status` | `bazarr_version`, `sonarr_version`, `radarr_version`, `timezone`, `start_time` | Wrapped in `data`. Cached 60 s. The link check uses it. Operating system, directories and CPU fields are not decoded. `timezone` is an IANA name and is the zone of history timestamps (section 6). `start_time` is read as an epoch number or RFC 3339, whichever comes |
| `GET /system/health` | `object`, `issue` per row | `data[]`. An empty list is healthy. Both fields are free text |
| `GET /system/ping` | none | No key. Not called by the client |

## 3. Badges

`GET /badges` returns, in one small answer, `episodes` and `movies` (the wanted counts), `providers` (the throttled count), `status` (the health issue count), and `sonarr_signalr` and `radarr_signalr` (the link state, for example `LIVE`). The client keeps all six; `announcements` is not decoded. Cached 10 s. It is the cheapest "what is going on" call, and the overview tool builds on it.

## 4. Providers

`GET /providers` lists the providers that are **currently throttled**, as `{name, status, retry}`. `status` is the reason text (or `Good`) and `retry` says when it comes back (`-` when now). The consequence: a healthy provider is not in the list, so an empty list means "none throttled", not "no providers configured". The client marks every row `throttled: true`.

`?history=true` lists the providers that ever supplied a subtitle. It is not read. A provider's real configuration (logins, API tokens) is in the settings, which are never called (section 11).

## 5. Wanted lists

| Call | Parameters sent | Fields kept |
|---|---|---|
| `GET /episodes/wanted` | `start`, `length` | `sonarrSeriesId`, `sonarrEpisodeId`, `seriesTitle`, `episode_number` (text such as `2x5`), `episodeTitle`, `seriesType`, `missing_subtitles[]`, `tags[]`; `total` |
| `GET /movies/wanted` | `start`, `length` | `radarrId`, `title`, `missing_subtitles[]`, `tags[]`; `total` |

- **Paging is `start` plus `length`**, not page numbers. Bazarr's default `length=-1` means every row, which is megabytes on a large library. The client always sends a length: default 25, at most 100. `has_more` is `start + rows < total`.
- Each `missing_subtitles` entry is `{name, code2, code3, forced, hi}`. The `code2` goes to the download call.
- "Missing" follows Bazarr's settings (whether an embedded track counts, series-type exclusions), so it can differ from what a player shows.
- A series or movie with no language profile has nothing missing. A show that "has no subtitles" may simply have no profile.

## 6. Series, episodes and movies: subtitle state

| Call | Parameters sent | Fields kept |
|---|---|---|
| `GET /series` | `seriesid[]=N` | per row: `sonarrSeriesId`, `title`, `year`, `monitored`, `ended`, `seriesType`, `profileId`, `episodeFileCount`, `episodeMissingCount`, `tags[]` |
| `GET /episodes` | `seriesid[]=N` | per episode: `sonarrEpisodeId`, `sonarrSeriesId`, `season`, `episode`, `title`, `monitored`, `subtitles[]`, `missing_subtitles[]` |
| `GET /movies` | `radarrid[]=N` | `radarrId`, `title`, `year`, `monitored`, `profileId`, `subtitles[]`, `missing_subtitles[]`, `tags[]` |

- Each `subtitles` entry has `name`, `code2`, `code3`, `forced`, `hi`, `path`, `file_size` and `embedded_track_id`. The client keeps the path only as a file name for display and treats a non-null `embedded_track_id` as an embedded track (which cannot be deleted or synced).
- **`/series` and `/movies` are looked up by id**, with the list filter. The client never asks for the whole list. The rows also carry `path`, `overview`, `poster`, `fanart` and `alternativeTitles`, none of which is declared. If the id is absent from `data`, the client reports not found.
- **`/episodes` has no paging**, and answers 404 when the series has no episode files. The client turns that 404 into an empty list (a lookup of `/series` tells a missing series from an empty one). One series can be a few hundred KB, so one series is read per call. The season filter is applied in the client, and rows are sorted by season and episode.
- `profileId` is null when no profile is set.
- Other `/series` and `/movies` parameters (`sort_by`, `missing`, `monitored`, `profileid`, `tags[]`, paging) exist in the source. They are not used.

## 7. History

| Call | Parameters sent | Notes |
|---|---|---|
| `GET /episodes/history` | `start`, `length`, optional `episodeid` | Newest first. There is **no series filter** |
| `GET /movies/history` | `start`, `length`, optional `radarrid` | Newest first |

- **Row fields kept:** `sonarrSeriesId`, `sonarrEpisodeId`, `radarrId`, title fields, `action`, `provider`, `language`, `score`, `description`, `subtitles_path`, `upgradable`, `blacklisted`, `matches[]`, `dont_matches[]` and `parsed_timestamp`. `timestamp` (text such as "3 minutes ago") is ignored.
- **Action codes** (from the web UI source): 0 deleted, 1 downloaded, 2 manual, 3 upgraded, 4 uploaded, 5 synced, 6 translated, 7 extracted. Any other number is reported as `unknown (N)`.
- **`score`** arrives as a string with a percent sign, or null. The client keeps a number in percent and null as absent. Bazarr's score is a percent of the best possible match for that kind of release, so it is comparable between rows but not between providers.
- **Time zone.** `parsed_timestamp` is local time with no zone, in a C-locale form such as `12/17/26 12:12:52` (month/day/year). The zone is the `timezone` of `GET /system/status`. The client parses it in that zone and gives RFC 3339 UTC. If Bazarr reports a name this system does not know (for example `Undefined`), UTC is assumed and the page says so (`zone_assumed`). The format list also accepts four-digit years and ISO forms, in case a release changes the locale.
- **A series filter costs a scan.** For `series_id` without an episode id, the client reads pages of 100 from the top, keeps the series' rows, and stops after 500 rows read. The page then reports how many rows it scanned, and `has_more` is true when it stopped before the end of the history.
- **`total` ignores the filter.** With `episodeid` or `radarrid` the rows are that item's, but `total` is still the count of the whole history (seen live: an id with no history answers no rows and the full total). So for a filtered page the client reports only the rows it has, and says there may be more when the page came back full.
- `description`, `subtitles_path` and `matches` are provider data and are untrusted text.

## 8. Language profiles and languages

| Call | Fields kept |
|---|---|
| `GET /system/languages/profiles` | `profileId`, `name`, `cutoff`, `items[]` (`id`, `language`, `hi`, `forced`, `audio_exclude`, `audio_only_include`), `mustContain[]`, `mustNotContain[]`, `originalFormat` |
| `GET /system/languages` | `name`, `code2`, `code3`, `enabled` |

- Profile item flags are the strings `"True"` and `"False"`, not booleans.
- `cutoff` is the id of an item, or null.
- `/system/languages` returns every language Bazarr knows, about 180. The client keeps only those with `enabled` true.
- Bazarr has a few codes of its own, such as `ea` and `spl` for Latin American Spanish. The client's language check accepts two or three letters, with an optional regional suffix like `pt-BR`.
- Both answers are cached 5 minutes.

## 9. The job list

`GET /system/jobs` returns the queue. Without a filter it returns every job, which on a busy instance is about a megabyte. With `?status=` it filters on the server.

- **Parameters sent:** `status`, one of `pending`, `running`, `failed`, `completed`. The client refuses a call without one of these four. Bazarr's own filter is applied by its own rule, so the client drops rows whose status differs from the one asked for, sorts newest first by `last_run_time`, and caps the list at 100 (default 25). The page carries the total.
- **Fields kept:** `job_id`, `job_name`, `status`, `last_run_time` (RFC 3339), `is_cancellable`, `progress_value`, `progress_max`, `progress_message`, `duration`. The unit of `duration` is not settled, so it is passed through as sent.
- **Counts by status** come from one unfiltered read, cached 10 s, which keeps only the counts. This is the one place the client reads the whole queue.
- **`job_name` is free text.** It holds titles, file paths and failure text, so it is untrusted, sanitised and length-capped.
- The queue has other routes (`PATCH`, `DELETE`, move to top or bottom). None is called.

## 10. Writes

Three calls, each narrow, none retried, none sent without `confirm` from the tool layer (multi-app.md §5). All three invalidate the client's caches. A write takes its deadline from the caller, and the client's own cap is 10 minutes. A call that runs out of time is reported as unreachable with a `timed_out` flag: the request may have reached Bazarr, so the caller reads the item's subtitles or history before trying again. A 204 means "accepted", not "a subtitle was found". The caller reads `get_subtitles` or `get_subtitle_history` afterwards.

### 10.1 Download a subtitle

| Call | Parameters |
|---|---|
| `PATCH /episodes/subtitles` | `seriesid`, `episodeid`, `language`, `forced`, `hi` |
| `PATCH /movies/subtitles` | `radarrid`, `language`, `forced`, `hi` |

- The verb is `PATCH`, not `POST`: in Bazarr's API `PATCH` here means "download", while `POST` uploads and `DELETE` deletes the subtitle file from disk. Only the `PATCH` forms are sent.
- Bazarr searches its providers and downloads the best match for the one language. Nothing is returned beyond 204 (or an error: 404 if nothing is found, 409 for a bad request, 500 for a path-mapping problem).
- `language` is the `code2` from the item's missing list. All ids must be positive, and the language must match the code pattern, or the client fails before any request.
- Waiting behaviour: for a movie, Bazarr queues the work and answers at once. For an episode, the source passes no job id and may run the search inside the request, so the tool layer applies the 20 s waiting rule (multi-app.md §5.4).
- Repeating the call downloads or upgrades again and writes another history row. It is not idempotent.

### 10.2 Search for every missing subtitle of one item

| Call | Parameters |
|---|---|
| `PATCH /series` | `seriesid`, `action=search-missing` |
| `PATCH /movies` | `radarrid`, `action=search-missing` |

- `action` is a constant in the client. The `PATCH /series` action list in the source is `scan-disk`, `search-missing`, `search-wanted` and `sync`. Only `search-missing` is ever sent.
- **`search-wanted` ignores `seriesid`** and searches every wanted item in the library. It is never used, and the client has no method for it. `scan-disk` and `sync` are not sent either.
- `search-missing` loops over the item's missing subtitles. For a series, the source suggests the request blocks until the loop is done, so the waiting rule applies. It can also use up a provider's daily quota and put the provider in the throttled list (section 4).
- The `PATCH /movies` actions are read from the swagger document and by analogy with series, not from the source.

### 10.3 Set a language profile

| Call | Parameters |
|---|---|
| `POST /series` | `seriesid`, `profileid` |
| `POST /movies` | `radarrid`, `profileid` |

- `profileid` is an id from `GET /system/languages/profiles`, or the word `none` to clear it. The client sends one id per call. (The route accepts repeated `seriesid` and `profileid`, paired by position, and fails with a 500 when the counts differ.)
- Bazarr recalculates the missing subtitles of the item, which is slow for a long series. With no profile, nothing is ever missing.
- The tool's preview reads the old and new profile names first (section 8).

## 11. Never called

| Route | Why |
|---|---|
| `GET` and `POST /system/settings` | Every stored credential is in it: provider logins, Sonarr and Radarr keys, Bazarr's own key, notification URLs. A read leaks them, a write can break the instance |
| `POST /system` (restart, shutdown), `POST /system/tasks` | Stops the app or runs a scheduled task. Needs a person |
| `/system/backups` (restore, delete, upload, create) | A restore replaces the database, and an upload takes an archive |
| `/system/logs` (`GET`, `DELETE`) | Unpaged, large, free text. `DELETE` rotates the log |
| `/plex/*`, `/jellyfin/*`, `/system/*/test`, `/files*` | Setup routes that take URLs and keys and make outbound calls to a caller-given host, or list the host's file system |
| `/webhooks/*`, `/system/account` | Inbound hooks and session login |
| `POST /episodes/subtitles`, `POST /movies/subtitles` (upload), `POST /subtitles` | Needs file bytes, and changes a file |
| `DELETE /episodes/subtitles`, `DELETE /movies/subtitles` | Deletes the subtitle file from disk |
| `PATCH /subtitles` (sync, translate, extract, mods) | Changes a subtitle file, and can run for minutes |
| `GET /providers/episodes`, `GET /providers/movies`, `POST /providers/*` | Manual provider search and picking a candidate. A search queries every provider, which can throttle the accounts. Left to a later release. Its rows carry a download URL and an opaque token that would stay server-side |
| `POST /providers` (`action=reset`) | Clears all throttling |
| `/episodes/blacklist`, `/movies/blacklist` | Blacklisting deletes the file and adds an entry. The history rows carry a `blacklisted` flag, which is read |
| `PATCH /series` and `/movies` with `search-wanted`, `scan-disk`, `sync` | Library-wide or file-touching (10.2) |
| `/system/jobs` `PATCH` and `DELETE` | Queue housekeeping |
| `GET /subtitles`, `GET /subtitles/contents`, `GET /subtitles/info` | Run ffprobe, return untrusted file text, or only parse names |
| `/system/announcements`, `/system/releases`, `/history/stats`, `/system/searches`, `/series/tags` | Cosmetic, large, or not needed yet |

## 12. Seen live and not seen

Seen by a read-only `GET` on a running Bazarr 1.6 (shapes and field names only):
- Auth: 401 without a key on the data routes, 200 for `/system/ping` and `/swagger.json`, 200 with the `X-API-KEY` header.
- The shapes and type quirks of `/system/status`, `/badges`, `/system/health`, `/providers`, the two wanted lists, `/series`, `/movies`, `/episodes`, both history lists, the profiles, the language list, and `/system/jobs` (flags as strings, `score` with a percent sign, `year` as a string, a zone-less `parsed_timestamp`, `?status=` filtering on the server, the unfiltered queue being about a megabyte).
- `length=-1` really returns the whole list, so every paged call sends a length.
- History's `total` ignoring the filter (§7).
- Every Bazarr read tool was then run through the server against that Bazarr, with a transport that refuses anything but `GET` (2026-12-18): `get_health`, `get_overview`, both wanted lists, the profiles, the job list in each status, and the subtitles and history of a series, an episode and a movie. That run found the `total` rule above, which the fake now follows.

Taken from source or the swagger document only:
- The `PATCH /series` and `PATCH /movies` action lists, and the claim that `search-wanted` ignores the id.
- Everything about `POST /series` and `POST /movies` (profile change), including the `none` value and the paired lists.
- The behaviour of `PATCH /episodes/subtitles` (inline, no job id) and of `search-missing` (blocks until done).
- The history action codes (from the web UI source; the codes seen live were a subset).
- The format of `start_time`, the unit of a job's `duration`, and job statuses beyond the four listed.

Writes: no write has been sent to a real Bazarr, with one exception. One `PATCH /movies/subtitles` (the best-match download) was sent to a real instance with the owner's approval, for a movie with no candidate in the wanted language. It answered 204 in a few milliseconds and no job id, the pending-job count rose by one and fell back within seconds, and nothing changed in the library and no history row was written. So that answer is seen. Every other write is verified against the fake Bazarr in `test/fake` only (made-up titles), which has the documented shapes but cannot confirm a real Bazarr's behaviour.
