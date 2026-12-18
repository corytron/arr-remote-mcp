# The docs folder

What each file here is for, and whether it describes the server as it is now or is a dated record.

[status.md](status.md) is the single page of the present. Every other note keeps its history as written. Where a note and `status.md` disagree about the present, `status.md` and the code win. What each release changed is in [`CHANGELOG.md`](../CHANGELOG.md). The working rules of the AI sessions that build the server are in [`CLAUDE.md`](../CLAUDE.md).

## Start here
- [status.md](status.md) (current): what is true now, what is released, what is open.
- [install.md](install.md) (current): installing the server (Docker Compose or TrueNAS SCALE), the edge, the passkey, connecting it to claude.ai, the stuck-import triage and troubleshooting. The templates it uses are in [`deploy/`](../deploy/README.md).

Outside this folder: the [README](../README.md) (what it does and why it is safe), [SECURITY.md](../SECURITY.md), [CONTRIBUTING.md](../CONTRIBUTING.md), [CODE_OF_CONDUCT.md](../CODE_OF_CONDUCT.md) and [NOTICE](../NOTICE).

## Contracts
- [design.md](design.md) (contract): the contract every change builds against, with a numbered decision index (§10) and open items (§11).
- [multi-app.md](multi-app.md) (contract, built in the 2.0 betas): the target for five apps on one connector (Sonarr, Radarr, Prowlarr, Bazarr, Profilarr) and the rename to `arr-remote-mcp`: settings, scopes, the tool list per app, what is never called, and the build order.

## Research
- [research/sonarr-api.md](research/sonarr-api.md) (record): the Sonarr v3 API as Sonarr 4 and 5 serve it (library, add, delete, health, commands, queue, manual import), with links to Sonarr's source. The facts behind §4 and §5 of the contract.
- [research/bazarr-api.md](research/bazarr-api.md) (record): the Bazarr API as Bazarr 1.6 serves it and as this server uses it, with what was seen on a real Bazarr and what comes from its source alone.
- [research/profilarr-api.md](research/profilarr-api.md) (record): the public API of Profilarr 2.3 as this server uses it, the key scopes it needs, and what was seen on a real Profilarr.
- [research/prowlarr-api.md](research/prowlarr-api.md) (record): the API of Prowlarr 3.2 as this server uses it, what is never read, and what was seen on a real Prowlarr.

Labels used above: **current** = kept true for the server as it is; **contract** = the specification a feature is built against; **record** = a dated note that stays as written.
