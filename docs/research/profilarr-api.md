# Research: the Profilarr API that the server uses

Date: 2026-12-17 (issue #76). Profilarr researched: 2.3 (source read at tag v2.3.1). Sources:
- Profilarr's source on GitHub, [`Dictionarry-Hub/profilarr`](https://github.com/Dictionarry-Hub/profilarr): the OpenAPI document `docs/api/v1/openapi.yaml`, the route handlers under `src/routes/api`, and `docs/backend/api.md` and `docs/backend/jobs.md`. A shallow look at the 1.x tag, to see that nothing carries over.
- Read-only `GET` calls against a running Profilarr 2.3 with a scoped key. No real values from it appear here.
- One approved `POST` of a database pull (section 8).
- The client as built: `internal/profilarr`, and `internal/mcp/profilarr_tools.go` for the tools. The design target is [multi-app.md](../multi-app.md) (section 5.2 and the Profilarr row of section 6).

Paths below are relative to `/api/v1`. Example host: `http://192.0.2.8:6868`.

## 1. Version, auth and errors

- **Version.** Profilarr 2.x (Deno and SvelteKit) is a rewrite of 1.x (Flask): no 1.x route carries over. The client reads `version` from `GET /status` and refuses any major other than 2, with the text "unsupported version X: arr-remote-mcp needs Profilarr 2.x". A 404 on `/status` gets the hint that this is not Profilarr 2.x. The spec's own `info.version` has stayed at 1.0.0 across 2.0 to 2.3.1 while operations were added, so the gate is the app version, not the spec version. Between 2.0.0 and 2.3.1 the public API only grew.
- **Base path.** `/api/v1`. Every other path is internal to the web UI, has no stability promise, and refuses a key with 403. The server never calls one.
- **Auth.** The header `X-Api-Key`. Keys are made in Settings, named, shown once, and may expire (30 days, 90 days, 1 year or never). A session cookie also works on `/api/v1`, but the server only uses a key.
- **Scopes.** A key is scoped per area (System, Arr, Databases, Jobs, Backups, Announcements), each `read` or `write` (write includes read), or `all`. A key without access gets 403 and the message names the area. The server needs:

| Use | Scope |
|---|---|
| `GET /status`, `GET /databases`, `GET /jobs/{id}`, `GET /backups` | read on System, Databases, Jobs and Backups |
| `POST /databases/{id}/sync` (only when writes are on) | write on Databases, one more than the reads |

  The install guide asks for read on System, Arr, Databases and Jobs, plus write on Databases only if the pull is wanted. Arr is for a future read of `/arr`, which the client does not call (section 7). A scope is per area, not per operation: a key with write on Databases can also unlink and delete a database, so the limit that keeps those calls out is in this server (section 7). If Profilarr runs with `AUTH=off` behind a trusted proxy, keys are not checked at all.
- **Errors.** The body is `{"error": "..."}`. A missing or wrong key is 401 `Unauthorized`, an expired key is 401 `API key has expired`, a key lacking the area is 403. The core reads such a body as plain text, so the message keeps the raw JSON. The MCP layer cleans it, because it is untrusted. A 503 from a stopped Profilarr reads as `bad_response`; only a failed connection is `unreachable`.
- **Public route.** `GET /health` needs no key (200 healthy or degraded, 503 unhealthy). The server does not use it: a link check needs the version, which only `/status` gives.

## 2. Status and health

| Method and path | Scope | Cache | Notes |
|---|---|---|---|
| `GET /status` | System read | 10 s | The one-call dashboard. The link check also reads it, uncached, for the version only |

Fields kept:
- `version`, `uptime` (seconds), `timezone`.
- `databases[]`: `id`, `name`, `enabled`, `lastSyncedAt`, `syncStrategy`, `counts` (`customFormats`, `qualityProfiles`, `regularExpressions`, `delayProfiles`). This is the only route with the counts.
- `arrs[]`: see section 3.
- `jobs`: `active`, `queued`, `nextRunAt`.
- `backups`: `enabled`, `lastBackupAt`.
- `announcements.unread`.

Quirks:
- `/status` uses camelCase and real booleans, and `syncStrategy` is the string `manual` or `auto`. `/databases` is different (section 4). The client reads `0`, `1`, `true` and `false` all as booleans.
- `drift` (per Arr instance) is always `null` in 2.3 and is not decoded. The server makes no drift claim.
- Profilarr has no health list of its own. The `get_health` tool builds one from `/status`: a linked app whose state is `failed` is one issue (source `sync`, type `error`), plus the counts and the linked apps. When the read fails or the version is not 2.x, the answer says `reachable: false` with the reason, and nothing else.

## 3. Linked Arr instances and their sync state

Source: `arrs[]` in `GET /status`. The full list, `GET /arr`, is not called.

| Field | Kept | Notes |
|---|---|---|
| `id`, `name`, `type`, `enabled` | yes | `type` is `sonarr` or `radarr` (the spec's enum) |
| `sync.qualityProfiles` | yes | `count`, `status`, `lastSyncedAt` |
| `sync.delayProfiles` | yes | `configured`, `status`, `lastSyncedAt` |
| `sync.mediaManagement` | yes | same shape as delay profiles |
| `url`, `external_url` | never declared | The address Profilarr uses for the app. A type with no field for it cannot leak it |

How a state is read:
- Each section keeps its `status`; an empty one counts as `idle`. For quality profiles, `configured` is true when `count` is above 0.
- The state of one app is `failed` if any section is `failed`; otherwise the first section that is not `idle`; otherwise `idle`. Its last sync is the latest `lastSyncedAt` of the three.
- The values seen on a live instance were all `idle`. The other strings, and what a failed sync looks like, are from source only (section 8). The rule above is written to treat any unknown word as "not idle" and only the exact word `failed` as a fault.

## 4. Profile databases and their update state

| Method and path | Scope | Cache | Notes |
|---|---|---|---|
| `GET /databases` | Databases read | 10 s | Every linked database |
| `GET /databases/{id}` | Databases read | | One database. 404 when absent. The client does not call it: the list is short |

The fields differ from `/status` (snake_case, and integers for booleans), so the client merges the two for an overview: counts from `/status`, the rest from here (two reads).

| Field in `/databases` | Kept as | Notes |
|---|---|---|
| `id`, `name`, `enabled` | same | `enabled` is 0 or 1 |
| `repository_url` | `repository` | Reduced to scheme, host and path. A user, password, query or fragment is dropped, because a URL may hold a credential. The tool shows host and path only, and leaves it out for a private database |
| `sync_strategy` | `syncStrategy`, `syncEveryMinutes` | An integer of minutes here. 0 is `manual`, above 0 is `auto` with that interval |
| `auto_pull`, `is_private`, `local_ops_enabled`, `conflict_strategy` | same | `conflict_strategy` is `override`, `align` or `ask`. `local_ops_enabled` is shown as `local_changes` |
| `last_synced_at` | `lastPull` | The time of the last pull |
| `hasPat` | `hasToken` | A boolean only. Profilarr never returns the token itself |

Never declared, so never decoded: `uuid`, `git_user_name`, `git_user_email`, `local_path`, and any token.

## 5. Backups, as far as health reports them

- `GET /backups` (Backups read, cached 60 s) returns the archives, each with `filename`, `created`, `size` and `sizeFormatted`. The client decodes only `created`, and keeps a count and the newest date. File names are not decoded.
- `/status` gives `backups.enabled` and `lastBackupAt`. These two, and the count and newest date, are all the server says about backups. The count is not filled in the overview, which makes one read.
- The settings route, `GET /backups/settings` (`schedule`, `retentionDays`, `enabled` and more), is not called.

## 6. Jobs and the pull

**Reading a job.** `GET /jobs/{id}` (Jobs read, never cached) returns `id`, `jobType`, `status`, `source`, `createdAt`, `startedAt`, `finishedAt` and `result`. `result` is `null` or `{status, output, error, durationMs}`.
- `status` is `queued`, `running`, `success`, `failed` or `cancelled`. The job is done when it is `success`, `failed` or `cancelled`. Anything else is not done.
- `source` is `manual`, `schedule` or `system`. A null time is read as empty.
- `result.status` is the job's own outcome word (a pull with nothing new reports `skipped`). `output` and `error` may quote a repository or an app, so they are untrusted text.
- **Profilarr has no job list.** `GET /jobs` is 404 (an HTML page). Any job id can be read, not only the ones the API started. The server follows the ids it got from a pull, and `list_profilarr_jobs` (#99) reads the ids from 1 upward: on the real Profilarr they ran from 1 to 87 with none missing after three months, about one new job a day (the scheduled jobs keep their ids; each manual or system run gets a new one). Whether Profilarr ever drops old jobs is unseen, so the walk steps over up to 64 unknown ids in a row. A scheduled job keeps one id and shows `queued` between runs, with the last run in `result`.
- Job types in source include `pcd.sync`, `arr.sync.*`, `backup.create` and `arr.drift`. Only `pcd.sync` and `backup.create` can be started through v1.

**Pulling a database.** `POST /databases/{id}/sync` (Databases write), no body, never retried.
- It enqueues a `pcd.sync` job (a git fetch and pull of the linked repository) and answers 202 `{"jobId": N}` at once. A disabled database is refused with 400 `{"error": ...}`. An unknown id is 404. An answer with no job id is a `bad_response`.
- The tool checks `profilarr:write` first. Without `confirm` it only previews (name, enabled, strategy, last pull and what a pull does). A disabled database is refused before any request. With `confirm` it takes a lock on the database, sends the one `POST`, then reads the job with `GET /jobs/{id}` at growing intervals for at most 20 s (the waiting rule, [multi-app.md](../multi-app.md) section 5.4).
- If the job ends in time, the answer is `done` with its result. If not, it is `running` with the job id, and `get_profilarr_job` reads it later. A watcher keeps the lock until the job ends or 30 minutes pass. A job id Profilarr does not know (404) ends the wait.
- The pull can reach the linked apps, so the preview says it may. A pull with nothing new moved no app's sync time (section 8). One that brings changes has not been seen.

## 7. Never called

| Route | Why |
|---|---|
| `GET /arr` | Returns each app's address. The sync state comes from `/status`, so nothing here is needed |
| `POST /databases` | Links a repository: Profilarr clones any git URL, which reaches the LAN, and the call may carry a token |
| `PATCH /databases/{id}` | Takes a token, a git identity and a conflict strategy; `override` can replace local changes. Unknown fields are ignored silently, so a typo is a quiet no-op |
| `DELETE /databases/{id}` | Unlinks and deletes the clone on disk |
| `POST /backups`, `DELETE /backups/{filename}`, `POST /backups/upload`, `PATCH /backups/settings` | A backup or a restore has no use in chat and changes Profilarr's own state |
| `GET /backups/{filename}` | Downloads an archive. It holds the app database, with keys and tokens |
| `GET /announcements`, `GET /announcements/{id}`, `GET /openapi.json` | No use in chat |
| Every route outside `/api/v1` | Internal, session only, unstable. They are how profiles, custom formats and regular expressions are edited, and the server does not edit them |

Profiles, formats, regular expressions, delay profiles and naming are not in the public API as data. Only their counts are, in `/status`. The server does not read or write them, and it does not copy a browser session to reach the internal routes. No type in `internal/profilarr` has a field for an app's address, a token, a git identity or a file name, and none has a map (claude.ai drops a tool with a map in its schema).

## 8. Seen live and not seen

Read-only `GET` on a real Profilarr 2.3:
- `/status`, `/databases`, `/backups` and a job by id answered as described. Job ids of other types than a pull could be read.
- A scheduled job stays `queued` between runs, with no start or end time, and keeps the `result` of its last run. So a result on a job that has not finished is the previous run's, and the tool says so.
- Every Profilarr read tool was then run through the server against that Profilarr, with a transport that refuses anything but `GET` (2026-12-18).
- Job types seen there: `pcd.sync`, `backup.create`, `backup.cleanup`, `logs.cleanup`, `announcements.fetch`, `arr.upgrade`, `arr.drift`, `arr.version.check`, and `arr.sync.qualityProfiles`, `arr.sync.delayProfiles`, `arr.sync.mediaManagement`.
- `/status` and `/databases` differ in naming and in how booleans and `sync_strategy` are written (sections 2 and 4).
- `/health` is public, and every other path answered 401 without a key. A wrong key gets 401 after a short delay (a hash check).
- The live `openapi.json` listed the same 20 operations as the source.

One write, with the owner's approval: a `POST /databases/{id}/sync` on a database with nothing new to pull. It answered 202 with a job id in a few milliseconds. The job ended `success`, with result status `skipped`. The database's last pull moved, and no linked app's sync time moved. No other write was ever sent to a real Profilarr, and tests use a fake.

From source only, not seen on a real instance:
- Any sync `status` other than `idle`, including what a failed sync shows in `/status`, and what a failed job's `result` holds. The fake's strings for these are guesses.
- Whether a pull that brings changes pushes them to the linked apps.
- The scope matrix: only one key was tried, so the 403 for a missing area is from source.
- A disabled database refused with 400, and a 404 for an unknown database or job.
- Behaviour of a 1.x server on `/api/v1/status` (assumed 404).
- Whether a second pull while one is queued adds a job or reuses it (source suggests a unique index per job).
