# Changelog

Every release of arr-remote-mcp (sonarr-remote-mcp before 2.0), newest first, with what changed since
the one before it, written for the people who run it. A version X.Y is the
GitHub release tagged `vX.Y` (a prerelease for testers is `vX.Y-beta.N`) and
has its own codename, which every build of it keeps. `## Unreleased` collects
what the next release changes. The Release workflow writes each GitHub release
from the entry that matches its tag (`tools/changelog`, design §9.3).

## Unreleased

## 2.0 beta 10 (2026-12-20)

One new tool for servers with deleting on, `delete_file` (#103): Claude can delete one episode file, or a movie's file, and keep the series or movie. It asks the same "Are you sure?" question first, and says whether the file is gone for good and whether the app stops monitoring the episode. Nothing to change in the configuration; start a new chat to see the tool.

### Added
- **`delete_file` (#103).** With deleting on, Claude can delete one episode file, or with Radarr a movie's file, and keep the series or movie: for a bad copy that should be replaced. It asks the same plain "Are you sure?" as `delete_series`, and the question says whether the file is deleted for good and whether the app will then stop monitoring the episode ("Unmonitor Deleted Episodes"), in which case it would not fetch a new copy by itself. Needs `ARR_MCP_ENABLE_DELETE=true` and the Delete box ticked when connecting; a connection that already has it needs nothing new. Start a new chat to see the tool.

### Changed
- **Shorter input descriptions (#103).** Some tool inputs repeated what their tool's description already says; those texts are shorter, so the tool list stays within its size limit. No behaviour changes.

## 2.0 beta 9 (2026-12-18)

One new read tool, `list_profilarr_jobs` (#99): Claude can say what Profilarr's queued jobs are, and which jobs finished or failed lately. Nothing to change in the configuration; start a new chat to see the tool.

### Added
- **`list_profilarr_jobs` (#99).** Claude can now say what Profilarr's queued jobs are, and which jobs finished or failed lately: each with its type, state, source, times and the outcome of its last run. A job's result text is not returned. Nothing to configure; start a new chat to see the tool.

## 2.0 beta 8 (2026-12-18)

Three fixes found by simulating millions of random timelines of the server's waiting, caching and permission rules and replaying them against the real code (#94). The one that matters most: a command could be started twice when a connection dropped at the moment it was sent. No new tools, and nothing to change in the configuration; Claude does not need to reconnect.

### Fixed
- **A command could be started twice when the caller disconnected at the wrong moment (#94).** If a connection dropped while a command was being sent to Sonarr, Radarr or Prowlarr, the server answered "unreachable" and freed the item, although the app had taken the command; a second call could then start it again. A write that is on its way is no longer given up when the caller disconnects.
- **A list could show the state from before a command for up to 30 seconds after the command finished (#94).** The read cache is now also emptied when a command, or a Profilarr pull, is seen to have ended.
- **A connection request that asks for no read permission is refused (#94)** instead of ending in a connection that can do nothing and still shows on the Connected apps page.

## 2.0 beta 7 (2026-12-18)

Prowlarr joins, and with it all five apps of the 2.0 plan are here: the server can now work with one Prowlarr, to see which indexers are up, failing or disabled, how each was used, and whether each reached Sonarr and Radarr, and, with writes on, to search across the indexers, run Prowlarr's app sync, and switch an indexer on or off after a preview. Nothing changes for a server without Prowlarr. After adding Prowlarr, reconnect Claude to approve it.

### Added
- **Prowlarr (#77).** Set `ARR_MCP_PROWLARR_URL` and Prowlarr's API key and the server also works with one Prowlarr ([Adding Prowlarr](https://github.com/corytron/arr-remote-mcp/blob/main/docs/install.md#adding-prowlarr)). `list_indexers`, `get_indexer` and `get_indexer_stats` show which indexers are up, failing or disabled and how each was used; `list_indexer_apps` shows whether each indexer reached your Sonarr and Radarr; `get_health`, `get_command` and `get_history` take `app: "prowlarr"`, and `get_overview` has a `prowlarr` section. With writes on: `search_indexers` searches across the indexers (it goes out to them, so Claude is told to use it only when you ask), `run_command` runs Prowlarr's app sync, health check and definition update, and `set_indexer_enabled` switches an indexer on or off after a preview. No indexer setting, address or key is ever shown, and nothing is grabbed through Prowlarr. The read tools were run against a real Prowlarr 3.2; the write tools were tested against a fake one.
- **Two new permissions, `prowlarr:read` and `prowlarr:write` (#77).** Prowlarr has its own block on the consent page, with one checkbox for its write tools (ticked by default). Reconnect Claude after adding Prowlarr. It has no delete tool and no delete permission.

## 2.0 beta 6 (2026-12-18)

Profilarr joins: the server can now work with one Profilarr, to see the linked profile databases, whether each linked Sonarr and Radarr is in sync, and how a pull ended, and, with a preview first, to have Profilarr pull a profile database. Nothing changes for a server without Profilarr. After adding Profilarr, reconnect Claude to approve it.

### Added
- **Profilarr (#76).** Set `ARR_MCP_PROFILARR_URL` and a Profilarr API key and the server also works with one Profilarr 2.x ([Adding Profilarr](https://github.com/corytron/arr-remote-mcp/blob/main/docs/install.md#adding-profilarr)). `list_profile_databases` shows the linked profile databases, `get_profilarr_job` how a job ended, `get_health` with `app: "profilarr"` whether each linked Sonarr and Radarr is in sync, and `get_overview` has a `profilarr` section. One write tool, with a preview first: `sync_profile_database` has Profilarr pull one database's repository. The key needs read on System, Databases and Jobs, and write on Databases for the pull. The read tools were run against a real Profilarr 2.3; the pull was tested against a fake one. With auto-pull off for a database, Profilarr only checks for updates, and the preview says so. `get_profilarr_job` shows pull jobs only.
- **Two new permissions, `profilarr:read` and `profilarr:write` (#76).** Profilarr has its own block on the consent page, with a checkbox for the pull (ticked by default). Reconnect Claude after adding Profilarr. It has no delete tool and no delete permission.

## 2.0 beta 5 (2026-12-18)

Bazarr joins: the server can now work with one Bazarr, to see which episodes and movies lack subtitles and what Bazarr did about it, and, with a preview first, to download a subtitle, search for the missing ones of a series or movie, or change a subtitle profile. Nothing changes for a server without Bazarr. After adding Bazarr, reconnect Claude to approve it.

### Added
- **Bazarr (#75).** Set `ARR_MCP_BAZARR_URL` and Bazarr's API key and the server also works with one Bazarr ([Adding Bazarr](https://github.com/corytron/arr-remote-mcp/blob/main/docs/install.md#adding-bazarr)). Five read tools: `list_wanted_subtitles`, `get_subtitles`, `get_subtitle_history`, `list_subtitle_profiles` and `list_subtitle_jobs`; `get_health` takes `app: "bazarr"` and `get_overview` has a `bazarr` section. Three write tools, each with a preview first: `download_subtitles` (one language, one episode or movie), `search_missing_subtitles` (one series or movie) and `set_subtitle_profile`. They take Sonarr's and Radarr's ids. Tested against a fake Bazarr, and the read tools against a real Bazarr 1.6 as well; the write tools have not been run against a real one.
- **Two new permissions, `bazarr:read` and `bazarr:write` (#75).** Bazarr has its own block on the consent page, with a checkbox for changes (ticked by default). Reconnect Claude after adding Bazarr: a connection made before gets none of its tools. Bazarr has no delete tool and no delete permission.

### Changed
- **A Bazarr write that takes longer than 20 seconds answers `queued` (#75)** and finishes in the background; the server never sends it twice, and a second change to the same item answers `busy` until the first has ended.
- **`get_health` leaves out the lists an app does not have (#75).** For Sonarr and Radarr the answer is unchanged. In the tool's output schema the six lists (download clients, indexers, import lists, notifications, root folders, disks) are now optional. `get_overview`'s output schema lists only the apps that are configured.

## 2.0 beta 4 (2026-12-18)

Radarr's write tools: with a Radarr added, the server can now also change it, with a preview before every change. With Sonarr alone every call works as before; write answers now say which app they are from. To give a connection Radarr's write tools, reconnect Claude and approve them.

### Added
- **Radarr's write tools (#74).** With Radarr configured and writes on, the nine write tools that Sonarr and Radarr share also work for Radarr: `run_command` (`MoviesSearch`, `RefreshMovie`, `RescanMovie`, `RssSync`, `DownloadedMoviesScan`, `RefreshMonitoredDownloads`, `CheckHealth`), `manual_import`, `remove_from_queue`, `mark_failed`, `remove_blocklist`, `search_releases`, `grab_release`, `set_monitored` (a movie or a collection) and `rename_files`. New tools `add_movie` and `edit_movie`, and `delete_movie` when deleting is on. Every one previews first. Tested against a fake Radarr, not yet against a real one.
- **Two new permissions, `radarr:write` and `radarr:delete` (#74).** Radarr's block on the consent page has a checkbox for changes (ticked by default) and, when deleting is on, one for deleting (unticked). A connection made before this release can read Radarr and nothing more: reconnect Claude to approve the write tools, then start a new chat.

### Changed
- **With Sonarr and Radarr both configured, the shared write tools need `app` (#74):** `run_command`, `manual_import`, `remove_from_queue`, `mark_failed`, `remove_blocklist`, `search_releases`, `grab_release`, `set_monitored` and `rename_files` take `app: "sonarr"` or `"radarr"`, as the read tools already do. With one app, `app` stays optional and every call works as before.
- **Every write's preview and answer says which app it is for (#74),** in a top-level `app`, also on a Sonarr-only server.
- **Monitoring a collection adds movies (#74).** `set_monitored` with a `collection_id` makes Radarr add the collection's movies that are missing from the library; the preview lists them. `add_movie` adds one movie and never its collection.
- **The start-up log and the Connected apps page name each app's write and delete permissions (#74)** when more than Sonarr is configured. A Sonarr-only server logs the lines it always did.

## 2.0 beta 3 (2026-12-18)

Radarr, read only: the same server can now also read one Radarr beside Sonarr. With Sonarr alone the tools and calls stay as they were; answers now say which app they are from, and `get_overview` groups Sonarr's parts under `sonarr`. When you add Radarr's address and key, reconnect Claude so it gets Radarr's permission.

### Added
- **Radarr, read only (#69).** Set `ARR_MCP_RADARR_URL` and `ARR_MCP_RADARR_API_KEY_FILE` (or `ARR_MCP_RADARR_API_KEY`) and the same server also reads one Radarr: `list_movies`, `get_movie`, `lookup_movie`, `list_collections`, and Radarr's health, quality profiles, queue, stuck imports, import candidates, commands, calendar, wanted movies, history, blocklist and release-name parsing. Nothing adds, searches for, imports or deletes a movie yet. How to add it: [Adding Radarr](https://github.com/corytron/arr-remote-mcp/blob/main/docs/install.md#adding-radarr).
- **Tools that both apps have take `app` (#69):** `get_health`, `get_quality_profiles`, `list_queue`, `list_stuck_imports`, `get_import_candidates`, `get_command`, `get_calendar`, `list_wanted`, `get_history`, `list_blocklist` and `parse_release` take `app: "sonarr"` or `"radarr"`, and their answers say which app they are for. With Sonarr alone, `app` is optional and every call works as before.

### Changed
- **Reconnect Claude after adding Radarr (#69).** A connection keeps the permissions it was given, so one made before Radarr was added gets `insufficient_scope` from Radarr's tools. Disconnect and reconnect the connector, approve Radarr on the consent page (it now has a block per app), and start a new chat.
- **`get_overview` has one section per app (#69).** Sonarr's status, health, queue, stuck imports, upcoming episodes, wanted counts and commands moved under `sonarr`, with Sonarr's status at `sonarr.status`; Radarr's are under `radarr`. An app that the connection may not read is named in `not_granted`.
- **Sonarr is no longer required (#69):** the server needs at least one app. A URL without its API key, or a key without its URL, stops the start with an error that names the setting.
- **`ARR_MCP_ENABLE_WRITES` and `ARR_MCP_ENABLE_DELETE` are switches for the whole server (#69),** also under their old `SONARR_MCP_` names: when Radarr's write tools arrive, they will cover those too. Today they only matter for Sonarr.
- **Error codes name the app (#69):** `radarr_unreachable`, `radarr_unauthorized`, `radarr_error` and `radarr_rejected` beside Sonarr's. Sonarr's codes are unchanged.
- **The owner pages name every configured app (#69):** one status tile per app on Connected apps, each connection's permissions grouped by app, and the footer lists the apps.
- **With Radarr added, `mark_failed` and `remove_blocklist` need `series_id` (#69).** History and blocklist ids are plain numbers in each app, so the server asks for the row's series and refuses a row that is not that series': an id read from Radarr cannot be acted on in Sonarr. Both answers now carry `app`. With Sonarr alone `series_id` stays optional.
- In `get_history`, `list_blocklist` and `get_import_candidates`, `series_id`, `episode_id` and `release_type` are left out when Sonarr gives none (they used to show as `0` or an empty text) (#69).
- A sign-in request that asks for a permission this server does not offer (an app or feature that is off) now gets the rest instead of an error (#69).

## 2.0 beta 2 (2026-12-18)

A new icon. Nothing else changes from beta 1.

### Changed
- The icon is now three stacked layers under a spark, in the browser tab, on the sign-in and owner pages and as the connector icon. Beta 1 shipped with a stand-in. A client that cached the old icon may show it for a while (#67).

## 2.0 beta 1 (2026-12-17)

The project is renamed `arr-remote-mcp`. Only names change: the tools, passkeys, connections and data carry over.

### Changed
- **The project is now `arr-remote-mcp`**, and the image is `ghcr.io/corytron/arr-remote-mcp`. The old image name gets no new versions. To upgrade, change the image name, tag and digest; nothing else has to change ([install guide](https://github.com/corytron/arr-remote-mcp/blob/main/docs/install.md#coming-from-sonarr-remote-mcp-a-release-before-20)). The public address stays the same, and so do your passkey, your connected Claude clients and the data folder (#62).
- **Settings start with `ARR_MCP_`** instead of `SONARR_MCP_`, with the same endings. Every old name is still read through the 2.0 line. The log has one WARN line at start for each old name in use, and a new name wins over an old one (#62).
- The server reports itself to MCP clients as `arr-remote-mcp` with the title "Arr". The sign-in and owner pages read "Arr Remote MCP", and there is a new icon. A passkey enrolled from now on shows the new name in its prompt; one enrolled earlier keeps working (#62).
- Not changed: every tool's name, input and output, the scopes `sonarr:read`, `sonarr:write` and `sonarr:delete`, and the data format (#62).

### Planned
- Radarr, Prowlarr, Bazarr and Profilarr on this connector, in later 2.0 betas ([docs/multi-app.md](https://github.com/corytron/arr-remote-mcp/blob/main/docs/multi-app.md), #59).

## 1.0 beta 5 (2026-12-16)

`get_overview` now shows up in claude.ai, and a series' type, quality profile and season folders can be changed without deleting the show.

### Added
- `edit_series`: change a series' type (standard, daily or anime), quality profile or season folders, with a preview first. A show added with the wrong type no longer has to be deleted and added again. The consent page's write line now reads "Add and edit series, …"; an existing connection with write access gets the tool without signing in again (#55).

### Fixed
- `get_overview` now shows up in claude.ai. claude.ai leaves out a tool whose schema has a map, and `queue.by_status` was one; it is now a list of `{status, count}`. A test keeps maps out of every tool's schema (#53).

## 1.0 beta 4 (2026-12-15)

Speed: fewer calls for the same job, smaller answers, and no waiting where Sonarr has already answered.

### Added
- `get_overview`: one call for "what is going on?", with health issues, the queue by status, stuck downloads grouped by series and reason, the next 7 days, the wanted counts and running commands. A part that fails is named in `errors` instead of failing the call (#47).
- Several downloads per call: `get_import_candidates` takes up to 20 `download_ids`, `manual_import` takes `downloads` (one preview and one confirm for a whole group), and `remove_from_queue` takes `download_ids` (#47).
- The error codes `lookup_unavailable` (Sonarr's metadata search is slow or down; `tvdb:<id>` still works) and `timeout` (a call ran past 85 seconds and was answered instead of cut off) (#47).
- `tool call` log lines carry `bytes`, the size of the answer, next to `ms` (#47).

### Changed
- `list_stuck_imports` now answers with groups (series, reason, count, `download_ids`); pass `detail: true` for every download as before (#47).
- `list_series` returns compact rows and at most 200 by default; `detail: true` gives the full rows and `limit` goes up to 500 (#47).
- Queue items leave out `left_bytes`, `eta`, `tracked_status` and `stuck` when they say nothing, and a status message no longer repeats the item's own title (#47).
- `get_health` reads its parts at the same time and still answers when one part fails, naming it in `errors` (#47).
- A command that ends at once no longer costs a 2 second wait: the first checks come after 100 ms, 250 ms, 500 ms and 1 s (#47).
- `mark_failed` and `remove_blocklist` take an optional `series_id` and look in the newest 50 rows first, so the usual case is one small read (#47).
- Quality profiles, languages, download clients, indexers and the series list are kept in memory for a short time (5 minutes, 60 seconds and 30 seconds). A change made in Sonarr's own pages can show that much later; changes made through this server show at once. A title lookup is kept for 10 minutes (#47).
- A read that fails in transit or with a 502, 503 or 504 is tried once more; writes are never retried, and neither are a release search or a scan of a download's files (#47).
- Tool descriptions are shorter (the tool list a client loads is about a fifth smaller), and the full untrusted-data warning now sits once in the server instructions with a short form on each tool (#47).

### Fixed
- A panic inside a tool is answered as the error `internal` and logged, instead of dropping the connection (#47).

## 1.0 beta 3 (2026-12-15)

Release 2: thirteen new tools to see what airs and what is missing, read history and the blocklist, change monitoring, rename files, pick and grab releases by hand, and manage the queue and blocklist.

### Added
- Write tools `remove_from_queue` (one download, all its records, with the effects spelled out), `mark_failed` (blocklist a grabbed release and let Sonarr search again) and `remove_blocklist`; each previews first and needs `confirm` (#36).
- Six new read tools: `get_calendar` (what airs in the next days), `list_wanted` (missing or below-cutoff episodes), `get_history`, `get_episodes` (every episode of a series with its file), `list_blocklist` and `parse_release`. History shows only a fixed set of fields, never download URLs or indexer identifiers (#34).
- `set_monitored` and `rename_files`: turn monitoring on or off for a series, some seasons or some episodes, and rename a series' (or a season's) episode files, each with a preview first and a confirm to apply (#35)
- `search_releases` and `grab_release`: pick a release by hand. The search asks every indexer for one episode or season and lists up to 50 releases without their links; the grab previews, then sends the chosen one to the download client, and a release Sonarr rejected needs your explicit agreement (#37)
- The consent page, the server's instructions and the README name all the new tools; the write checkbox now reads "Add series, change monitoring, run searches, grab releases, manage the queue and blocklist, import and rename files" (#42).

### Changed
- A link in a download client's message (queue status and errors, history failures, blocklist reasons) now shows only its scheme and host, since the rest can hold an indexer key (#42).
- `get_history` and `list_blocklist` answer "unknown series" for a series id that does not exist, instead of an empty list; `get_history(event_type: imported)` also counts imports from the series folder (#42).
- `get_episodes` stops at 500 episodes and says so (pass a season), and `get_calendar` says when it cut its list at 200 (#42).

## 1.0 beta 2 (2026-12-15)

Manual import works against a real Sonarr: in beta 1 it refused every file as "incomplete".

### Fixed
- `manual_import` no longer refuses every file as "incomplete" on a real Sonarr: it now reads the series from Sonarr's re-check reply, which gives only its id (#25).

### Changed
- The install guide, README and release notes say that verifying an image needs cosign 3 or later; cosign 2 reports "no signatures found" for a genuine image (#23).

## 1.0 beta 1 (2026-12-14)

The first prerelease. Claude can read your Sonarr library, queue and health, walk a stuck download through a previewed manual import, add a series and run searches, all behind your passkey and a consent page. Deleting a series stays off unless you turn it on.

### Added
- The server itself: OAuth 2.1 sign-in with a passkey, the consent page with "Add series, run searches and scans, and import stuck downloads" ticked by default and "Delete series" unticked (offered only with `SONARR_MCP_ENABLE_DELETE=true`), Connected apps with Sonarr's link state, and the settings `SONARR_MCP_PUBLIC_URL`, `SONARR_MCP_SONARR_URL` and `SONARR_MCP_SONARR_API_KEY` (#3).
- Read tools: `list_series`, `get_series`, `lookup_series`, `get_health` (Sonarr, health issues, download clients, indexers, import lists, notifications, root folders, disks), `get_quality_profiles`, `list_queue`, `list_stuck_imports`, `get_import_candidates` and `get_command`. A season pack shows as one queue item. Provider settings are never read into the output. (#5)
- Write tools: `add_series` (preview, then confirm), `run_command` (searches, refreshes, scans and health checks from an allowlist, awaited up to 80 s), `manual_import` (corrects and imports a stuck download, with a preview Sonarr re-evaluates and `allow_rejected` for files it still rejects) and, only with `SONARR_MCP_ENABLE_DELETE=true`, `delete_series` (a preview with a plain "Are you sure?" question). Every confirmed write is logged at WARN with the connected app's client id. (#8)
- The server refuses to start with a Sonarr API key that is blank or holds spaces or control characters, and its Sonarr client never follows a redirect (#6).
- The sign-in, consent and Connected apps pages take a Sonarr-like dark look with their own icon (#14).
- The README, install guide, deploy templates and security policy (#15).
- The design contract and the Sonarr API research note (#1).
