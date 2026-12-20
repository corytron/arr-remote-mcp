# arr-remote-mcp

[![CI](https://github.com/corytron/arr-remote-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/corytron/arr-remote-mcp/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/corytron/arr-remote-mcp/badge)](https://scorecard.dev/viewer/?uri=github.com/corytron/arr-remote-mcp)
[![Latest release](https://img.shields.io/github/v/release/corytron/arr-remote-mcp?include_prereleases)](https://github.com/corytron/arr-remote-mcp/releases)
[![License](https://img.shields.io/github/license/corytron/arr-remote-mcp)](LICENSE)

[![Indexed on TensorBlock MCP Index](https://mcp-index.tensorblock.co/v1/servers/github-corytron-sonarr-remote-mcp-9ece9901/badge.svg)](https://www.tensorblock.co/mcp/servers/github-corytron-sonarr-remote-mcp-9ece9901)

**Documents:** [Install guide](docs/install.md) · [Design contract](docs/design.md) ·
[Changelog](CHANGELOG.md) · [Current state](docs/status.md) · [Docs index](docs/README.md) ·
[Security policy](SECURITY.md) · [License](LICENSE) and [notice](NOTICE)

A **remote Sonarr MCP server** (Model Context Protocol): Claude (a claude.ai **custom connector**, scheduled Claude tasks, Claude Code) reads your **TV library**, queue and health from your self-hosted Sonarr over the internet, and, with your say-so, adds a series, runs a search and fixes **stuck downloads with a manual import**. It runs as a small container next to Sonarr, behind an HTTPS edge, with its own OAuth 2.1 sign-in protected by your passkey. It is built for a **homelab**: one owner, one Sonarr.

**Renamed in 2.0:** this project was `sonarr-remote-mcp`. Radarr, Prowlarr, Bazarr and Profilarr have joined the same connector ([the plan](docs/multi-app.md)): it serves Sonarr and, when you add them, [Radarr](docs/install.md#adding-radarr), [Prowlarr](docs/install.md#adding-prowlarr), [Bazarr](docs/install.md#adding-bazarr) and [Profilarr](docs/install.md#adding-profilarr). Coming from a 1.0 release: [what to change](docs/install.md#coming-from-sonarr-remote-mcp-a-release-before-20).

An independent personal project, offered as is. It is not affiliated with, endorsed by or supported by Sonarr or Anthropic (Claude); see [License and trademarks](#license-and-trademarks). To try it: [what you need](#what-you-need), then the [install guide](docs/install.md).

## What it does

Most Sonarr MCP servers run on your own computer over stdio. This one is a **remote MCP** server: it sits on the internet (safely, see below), so a cloud assistant can reach it. It has 28 tools in five groups, and it starts with `get_overview`: one call that answers "what is going on?" with health issues, the queue, stuck downloads grouped by cause, the next week's episodes and the wanted counts.

- **Library:** `list_series` (every series with status, percent complete, size and next airing; more columns on request), `get_series` (one series in full, with every season), `get_episodes` (every episode of a series or season, with its file), `lookup_series` (search Sonarr's metadata source by title or `tvdb:<id>`, and see what is already in the library), `get_calendar` (what airs in the next days) and `list_wanted` (missing or below-cutoff episodes).
- **Health and quality:** `get_health` (Sonarr's version, every health issue, download clients, indexers, import lists, notifications, root folders and disk space) and `get_quality_profiles` (profiles and quality definitions).
- **Queue, history and stuck downloads:** `list_queue` (the download queue, newest first) and `list_stuck_imports` (downloads Sonarr will not import by itself, grouped by series and reason), then `get_import_candidates` (what Sonarr would import from one download or a whole group, and why it refuses). `get_history` (grabs, imports, failures, deletions and renames, without download links), `list_blocklist` (releases Sonarr will not grab again) and `parse_release` (how Sonarr reads a release name).
- **Writes** (on by default, with a preview before each; ask your assistant to fix, not to guess):
  - `add_series` adds a series you asked for, after showing the profile, root folder and folder it would use.
  - `edit_series` changes a series' type (standard, daily or anime), quality profile or season folders. `set_monitored` turns monitoring on or off for a series, some seasons or some episodes. `rename_files` renames a series' (or a season's) files to Sonarr's naming scheme.
  - `run_command` runs one of an allowlist of Sonarr commands (refresh, rescan, RSS sync, missing or cutoff-unmet search, a series, season or episode search, and so on) and waits for it. `get_command` reads one later.
  - `search_releases` asks every indexer for one episode or season and lists the releases; `grab_release` sends the one you pick to the download client, with an explicit agreement for a release Sonarr rejected.
  - `manual_import` imports the files of a stuck download with corrections (series, season, episodes, quality, language, release group): a preview first, then a confirm, and an explicit `allow_rejected` for a file Sonarr still rejects.
  - `remove_from_queue` removes one download (and says whether it leaves the download client, gets blocklisted, and triggers a new search), `mark_failed` blocklists a grabbed release so Sonarr searches again, and `remove_blocklist` lets Sonarr grab a release again.
- **Delete (off by default):** `delete_series` and `delete_file` (one episode file, or a movie's file) exist only if you set `ARR_MCP_ENABLE_DELETE=true`, and then ask a plain "Are you sure?" before they do anything.
- **Radarr** (when you add a Radarr): `list_movies`, `get_movie`, `lookup_movie` and `list_collections`, and the health, quality profile, queue, stuck-import, import-candidate, command, calendar, wanted, history, blocklist and release-name tools answer for Radarr too: they take `app: "sonarr"` or `"radarr"`. `get_overview` covers both. The write tools above work for Radarr the same way (commands, release search and grab, manual import, queue and blocklist, monitoring of a movie or a collection, renames), plus `add_movie`, `edit_movie` and, when deleting is on, `delete_movie`. See [adding Radarr](docs/install.md#adding-radarr).
- **Bazarr** (when you add a Bazarr): `list_wanted_subtitles`, `get_subtitles`, `get_subtitle_history`, `list_subtitle_profiles` and `list_subtitle_jobs` show which episodes and movies lack subtitles, what Bazarr downloaded and how its providers and jobs are doing. With writes on, `download_subtitles`, `search_missing_subtitles` and `set_subtitle_profile` act on one episode, movie or series at a time, each after a preview.
- **Profilarr** (when you add a Profilarr 2.x): `list_profile_databases`, `list_profilarr_jobs` and `get_profilarr_job` show the linked profile databases, Profilarr's scheduled and finished jobs, and how a pull ended, and `get_health` shows whether each linked Sonarr and Radarr is in sync. With writes on, `sync_profile_database` has Profilarr pull one database, after a preview.
- **Prowlarr** (when you add a Prowlarr): `list_indexers`, `get_indexer`, `get_indexer_stats` and `list_indexer_apps` show which indexers are up or failing, how they were used, and whether each reached Sonarr and Radarr; `get_health` and `get_history` take `app: "prowlarr"`. With writes on, `search_indexers` searches across them, `run_command` runs the app sync, and `set_indexer_enabled` switches an indexer on or off after a preview.

## What keeps it safe

- **You sign in with a passkey;** no passwords. Claude gets short-lived tokens you can revoke on a `/sessions` page, and approves each permission on a consent page with its own checkbox.
- **The API paths answer only Anthropic's published addresses** at the edge (Cloudflare Tunnel or your own proxy).
- **Writes are narrow and previewed.** Commands are an allowlist, there is no generic API pass-through, and every write shows a preview first. Writes can be switched off (`ARR_MCP_ENABLE_WRITES=false`) for a read-only connection.
- **Deleting is off unless you turn it on,** has its own scope and its own unticked checkbox, and needs a "yes" from you in the conversation.
- **Text from Sonarr, indexers and download clients is treated as data:** sanitised, capped and labelled, never as instructions. Provider settings are never read into the output.
- **A locked-down container:** distroless, non-root, read-only filesystem, no capabilities, a 128 MiB memory limit, signed images pinned by digest.
- **Honest risk:** Sonarr has only one kind of API key, and it has full access to Sonarr. The server's code is limited by design, but a stolen key or a compromised container is not. Keep it on a private network. See [SECURITY.md](SECURITY.md).

```
Claude ──HTTPS──> edge (Cloudflare Tunnel or your proxy) ──> arr-remote-mcp (port 8921) ──> Sonarr /api/v3
```

## Status

**Beta** (1.0 prereleases, the first is `v1.0-beta.1`). Tested against a fake Sonarr, and read-only against a real Sonarr 5. It uses Sonarr's `/api/v3`, which Sonarr v4 and v5 both serve. The write tools have not been run against a real Sonarr by the author. See [docs/status.md](docs/status.md) and the [changelog](CHANGELOG.md).

## What you need

- **Sonarr v4 or v5**, reachable from the machine that runs the container, and its **API key** (Sonarr web UI, **Settings > General > Security > API Key**)
- a host that runs **Docker Compose**, or **TrueNAS SCALE** ("Install via YAML")
- a domain name you control
- an edge: a free Cloudflare account (Cloudflare Tunnel), or your own reverse proxy on a VPS or router
- a device that holds a passkey (phone, laptop, or security key)
- a claude.ai plan with custom connectors

## Install in short

Follow **[docs/install.md](docs/install.md)**. In short:

1. Copy Sonarr's API key from its web UI, and decide how the container reaches Sonarr (its LAN address, the Docker host, or a shared Docker network).
2. Start the container: **Docker Compose** with [`deploy/compose.yaml`](deploy/compose.yaml) on any host, or **Apps > Discover Apps > Custom App ⋮ > Install via YAML** on TrueNAS SCALE. Pin the image by tag **and** digest.
3. Give it a public HTTPS name (Cloudflare Tunnel or your proxy), with the API paths limited to Anthropic's addresses.
4. Enrol your passkey: type the one-time code from the log into the server's setup page (not into a password app), and let your device save the passkey.
5. Add `https://arr-mcp.example.net/mcp` (your own name) as a custom connector in claude.ai and approve it.

Images: `ghcr.io/corytron/arr-remote-mcp`, `linux/amd64` and `linux/arm64`, signed with cosign. Each release's notes give the tag and digest.

## Updating

Check the release notes, optionally verify the signature (cosign 3 or later), then change the image tag **and** digest and recreate the container. Your passkey and connections are kept in the data volume. Details and rollback: [install guide, Updating](docs/install.md#10-updating).

```
cosign verify ghcr.io/corytron/arr-remote-mcp@sha256:<digest> \
  --certificate-identity-regexp '^https://github.com/corytron/arr-remote-mcp/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Use it

Turn the connector on in a chat and ask, for example:

- "How is my Sonarr doing? Any health issues, or a download client that is down?"
- "Which series in my library are less than 90% complete, and what airs next?"
- "Is there a series called *Example Show*? Add it with the default profile, and show me what you would do first."
- "Search for the missing episodes of season 2 of *Example Show*."
- **Stuck-import triage:** "Some downloads are stuck. List what Sonarr will not import, explain each reason in plain words, and for the ones that are fixable show me what a manual import would do. Don't import anything until I say so." Claude calls `list_stuck_imports`, then `get_import_candidates` for a whole group at once, explains each rejection, proposes a correction and shows one preview for all of them. You say yes, and it confirms. See [install guide, the stuck-import triage](docs/install.md#the-stuck-import-triage).

Manage connections and passkeys at `https://<your host>/sessions`.

## Help and security

- **Troubleshooting:** every log message and what to do: [install guide, Troubleshooting](docs/install.md#12-troubleshooting).
- **Reporting a problem:** open an [issue](https://github.com/corytron/arr-remote-mcp/issues). Never paste your API key, setup code, real hostnames or addresses, or your own library paths.
- **Security:** report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## Contributing

The project is spec-driven: [docs/design.md](docs/design.md) is the contract, and every change cites its section. Work goes issue → branch → pull request. `tools/check.sh` runs the same checks as CI (private-data scan, gitleaks, gofmt, vet, staticcheck, govulncheck, tests). See [CONTRIBUTING.md](CONTRIBUTING.md) and the [code of conduct](CODE_OF_CONDUCT.md). Build from source with Go (the version in `go.mod`) or `docker build .`.

## License and trademarks

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

Sonarr is a project of the Sonarr team. This project is independent and is not affiliated with, endorsed by or supported by Sonarr or Anthropic. It never uses Sonarr's logo. Claude and Anthropic are trademarks of Anthropic, PBC. Cloudflare is a trademark of Cloudflare, Inc.
