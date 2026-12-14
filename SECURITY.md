# Security policy

This is a personal project, offered as is under the Apache License 2.0. The
server is meant to face the internet, so security reports are welcome and are
handled in good faith, on a best-effort basis.

## Supported versions

Only the **latest release** on the
[Releases page](https://github.com/corytron/sonarr-remote-mcp/releases) is
supported, identified by its image tag (`vX.Y`) and digest. Older versions
get no fixes: update the app to the newest image. Prereleases for testers
(`vX.Y-beta.N`) are not supported versions: what you find in one goes to an
issue, or privately as below when it is security-sensitive.

## Reporting a vulnerability

Please do not open a public issue for anything security-sensitive. Use
GitHub's private vulnerability reporting on this repository (**Security >
Report a vulnerability**, or
<https://github.com/corytron/sonarr-remote-mcp/security/advisories/new>). If
that is not available to you, contact the author privately through his
GitHub profile, [@corytron](https://github.com/corytron), instead of posting
details anywhere public.

Include the version or image digest, what you found and how to reproduce it.
Replace your hostnames and addresses with placeholders, and never send a
Sonarr API key, a token or a passkey.

## What counts

- **Getting in without the owner's passkey:** any way to obtain a code, an
  access token or a refresh token, to start or keep a session, or to register
  a passkey, without the owner signing in.
- **Token handling:** a token accepted for the wrong audience or scope, a
  code or refresh token that can be replayed without the grant being revoked,
  a revoked login that still works, tokens or the API key written to a log,
  an error text or a file.
- **Reaching more than the server is allowed to do:** any way to make the
  server call a Sonarr endpoint or command outside its listed reads, its
  allowlisted commands and its writes (design §5); to add, search, import or
  delete without the `sonarr:write` or `sonarr:delete` scope, or while that
  feature is off; to delete a series without the "Are you sure?" step; to
  use its Sonarr API key for something else; or to make it call an address
  other than the configured Sonarr.
- **Untrusted text:** text from Sonarr, indexers, download clients or the
  file system (titles, overviews, release names, rejection reasons, paths)
  that reaches the assistant with markup or control characters the server
  promises to remove, or that is not labelled as data.
- **The image:** a published image that is not signed by this repository's
  Release workflow, or that contains a secret.
- **The edge templates in `deploy/`:** a template that, as written, leaves
  the origin open to anyone but the intended callers.

Not covered here: Sonarr itself, your download clients and indexers,
Cloudflare, your reverse proxy and your assistant's own handling of what the
tools return belong to their makers. What someone already on your LAN can do
to Sonarr directly is Sonarr's own threat model, not this server's.

## Trust boundaries

What the server relies on, in the order a request meets it ([design §2 and
§3](docs/design.md)).

1. **The edge** (Cloudflare and your reverse proxy). Limits who can reach the
   origin at all: Cloudflare's address ranges, Authenticated Origin Pulls and
   rules for the API paths. It is the first filter, not the last: the server
   checks every token itself and does not assume the edge did.
2. **The OAuth authorization server inside the container.** Issues short-lived
   access tokens and rotating refresh tokens to clients that present a valid
   client metadata document, with PKCE. A token is bound to this server's
   address and to its scopes: `sonarr:read`, plus `sonarr:write` (on by
   default, ticked at consent) and `sonarr:delete` (only when deleting is
   turned on, unticked at consent).
3. **The passkey owner.** The one person who can approve a client, from a
   passkey on their own device. Approving a client is the only way a token
   comes into being; the owner can list and revoke every session.
4. **The Sonarr API key.** The container holds one Sonarr API key. Sonarr
   has no narrower key: it is **full access to Sonarr**, so a compromised
   server or a stolen key could change anything in Sonarr, not only what this
   server's tools do. This is an accepted risk. The server's own code is
   limited by design: reads, an allowlist of commands, add series, manual
   import and, only when the owner turns it on, delete series (D13, D8), with
   a preview before every write that has one. Keep the container on a private
   network, give it the key as a file where you can, and regenerate the key
   in Sonarr if you suspect a leak.

## What is checked automatically

On every pull request and push to `main` (`tools/check.sh`, the same script
you run locally):

- gitleaks over the tree and the whole history, plus a scan for private
  addresses (`.gitleaks.toml`); GitHub secret scanning with push protection;
- `go vet`, staticcheck, `govulncheck`, the tests and a short run of the fuzz
  tests for the OAuth parsers and the text sanitiser;
- actionlint over the workflows, every action pinned to a commit SHA;
- a container build and a Trivy scan (HIGH and CRITICAL with a fix fail);
- CodeQL (Go and workflows), OpenSSF Scorecard, and Dependabot for Go
  modules, the base image and the actions.

Releases are signed with cosign (keyless) and carry an SBOM and provenance.

## What to expect

A first answer within a week. A fix is released as a new version and credited
in the release notes unless you would rather not be named. This is a
one-person project: there is no bounty and no support obligation.
