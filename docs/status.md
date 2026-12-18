# Status

The single page of the present. Updated by the PR that changes it.

- **Renamed (D22, D26, #62):** the project is `arr-remote-mcp` from 2.0 on. Names only: the module, binary, image, registry entry, settings prefix (`ARR_MCP_`, old names still read), owner pages and icon. Tools, scopes, passkeys, connections and data are unchanged. The icon is provisional until the owner picks one.
- **Released:** 2.0 beta 1 "Lilo" (2026-12-17), the rename alone, with image `ghcr.io/corytron/arr-remote-mcp`, signed. Before it: 1.0 beta 5 "Stitch" (2026-12-16), which makes `get_overview` show up in claude.ai (#53) and adds `edit_series` (D21, #55; tested against the fake Sonarr only); beta 4 (2026-12-15) brought the speed work, beta 3 (2026-12-15) brought the release 2 tools, beta 2 (2026-12-15) fixed manual import on a real Sonarr, and beta 1 came out on 2026-12-14. Images of 1.0: `ghcr.io/corytron/sonarr-remote-mcp` (the old name), signed; the release notes give the tag and digest.
- **Contract:** [design.md](design.md), built on the owner's answers of 2026-12-14 (#1).
- **Built:** release 1 (design §5): library, health, quality profiles, queue and manual-import triage, add series, commands; delete series (off by default). Release 2 (D16–D18, #31): calendar, wanted, history, episodes, blocklist and release-name parsing; monitoring, renames, release search and grab, and queue and blocklist management. Tested against the fake Sonarr and running against the owner's Sonarr 5; the release 2 writes have not yet been run against a real Sonarr.
- **Speed (D19, D20, #47):** since beta 4: `get_overview`, several downloads per call, grouped stuck imports, smaller answers and tool list, a cache, a retry for reads, a per-call deadline and panic recovery. Tested against the fake Sonarr only.
- **Next:** the five-app build in steps ([multi-app.md](multi-app.md) §10, step 2 is the shared core and Radarr reads), and the review follow-ups (#6, #9, #17, #44, #49).
