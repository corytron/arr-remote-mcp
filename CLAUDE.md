# arr-remote-mcp

Remote MCP server for Sonarr (Go, public, Apache-2.0). Sister of `corytron/truenas-remote-mcp` (local: `~/projects/truenas-duet-mcp`), whose code, tooling and ways of working it reuses. Spec-driven, with GitHub as the extended context.

## Rules
- **Spec first.** `docs/design.md` is the contract. Every change cites its section, and a departure updates the contract in the same PR. A decision made in chat goes into the decision index (§10), or an issue, in the same session. The Sonarr API facts live in `docs/research/sonarr-api.md`.
- **GitHub flow:** issue → branch `<kind>/<N>-<slug>` from `main` → PR "Closes #N" → `gh pr merge --auto --merge --delete-branch`. Never push to `main`. Questions for the owner go in an issue labelled `question`.
- **Public repo, private data:** no real hostnames, LAN or public IPs, tokens or keys in any tracked file, issue, PR or commit. The same goes for the owner's series titles, library paths or app names. Placeholders are at the top of `docs/design.md`, and test data uses made-up titles. Real values, the placeholder map and the ops log live in `local/` (gitignored), starting with `local/ops-log.md`. A leak in a PR stays in history.
- **The Sonarr API key** lives only in `local/sonarr.key` or the deploy environment. Never print it: pass it as `-H "X-Api-Key: $(cat local/sonarr.key)"`. Never write to the owner's Sonarr from tests or research: `GET` only.
- **Infrastructure (NAS, VPS, Cloudflare):** read freely. Every change is proposed with exact commands and an undo, and runs only after the owner's OK. Log it in `local/ops-log.md`. SSH aliases: `truenas`, `vps-wg`.
- **Security-sensitive code** (`internal/oauth`, `internal/passkey`, `internal/session`, the edge config) and diffs over ~200 lines: one reviewer per PR; fix blockers and majors; file the rest in one issue.
- **Codenames:** `.github/codenames.json` and `.github/codename-notes.json`. Every beta of X.Y keeps X.Y's name. Only the mechanics are public; the owner picks.
- **A new Markdown doc:** decide whether visitors to the GitHub page would find it useful. If so, link it from the README "Documents" line. A design note goes in `docs/README.md`.
- **A PR that changes behaviour** (what the server does, or what its docs say) adds a line under `## Unreleased` in `CHANGELOG.md`, written for the people who run it, with the issue number. The release notes are generated from it (`tools/changelog`, design §9.3). The header's prose also contains the literal text `## Unreleased`, so anchor edits on `^## Unreleased\n`.
- **No CI polling:** arm auto-merge and move on; at most one `gh pr checks N --watch` in the background.

## Commands
- `tools/check.sh` before every commit. It is what CI runs, in named jobs ("Go checks", "Secrets and private data", "Workflow lint", "Image", and the aggregate "Checks"). `tools/check.sh go|secrets|workflows|changelog` runs one part.
- `go test ./...`. The fake Sonarr lives in `test/fake`.

## Gotchas
- claude.ai caches a connector's tool list: a new chat picks up new tools.
- claude.ai silently leaves out a tool whose input or output schema has a map (`additionalProperties` as a schema): use a list of `{key, value}` objects. `TestNoMapSchemas` guards it (#53).
- The registry `server.json` needs a concrete transport URL with a scheme.
- gitleaks flags secret-looking test fixtures: build them from parts.
- Monte Carlo replays (design §8, D33): `waitsim`, `cachesim`, `scopesim` and `tokensim` live in `~/projects/gpu-toolkit`, and each port follows the Go code. A change to the waiting rule or the locks, the read cache, the scope rules or the token lifecycle changes the port in the same piece of work, and the 50 stored traces are emitted again (`--emit-traces 50`); a full check is 2,000 traces through `<TOOL>_TRACES=<dir>`. A random number in a trace can happen to contain a private value: `tools/check.sh secrets` says so, and that trace is swapped for another.

Layout: `cmd/arr-remote-mcp/`, `internal/{sonarr,mcp,oauth,passkey,session,config,datafmt,web,cli,termqr}/`, `test/fake/`, `deploy/` (templates with placeholders), `tools/`, `docs/`, `local/`.
