# Installing and using arr-remote-mcp

This guide takes you from a running Sonarr and a domain name to Claude answering "what is stuck in my Sonarr queue, and why?" through a custom connector. Everything is done in web pages, a compose file or a YAML paste: Sonarr's web interface, your edge provider's dashboard, the server's own sign-in page and claude.ai.

It is written for the version in the [latest release](https://github.com/corytron/arr-remote-mcp/releases). The contract behind every statement here is [docs/design.md](design.md); section numbers in brackets (§5) point into it.

> **Important:** this is an independent personal project, offered as is, with no support obligation. It is in beta. Try it on a Sonarr whose library you can afford to have read by a cloud assistant, and keep the uninstall steps at hand.

A note on accuracy. The server was tested against a fake Sonarr and read-only against a real Sonarr 5. The edge and passkey parts (Parts 5 and 6) come from the sister project, [truenas-remote-mcp](https://github.com/corytron/truenas-remote-mcp), which shares that code and was checked on live systems; the Sonarr-specific steps here have not yet been followed end to end by a tester. Where a step is unchecked, it says so. If your screen differs, please open an issue with what you saw.

Every name and address in this guide is a placeholder: `192.0.2.8` stands for the machine that runs Sonarr (with Sonarr on port 8989), `arr-mcp.example.net` for the public name you give the server, and `198.51.100.10` for a VPS. Use your own values.

## Contents

- [1. Introduction](#1-introduction)
- [2. What you need](#2-what-you-need)
- [Part 1. Sonarr's API key, and how the container reaches Sonarr](#part-1-sonarrs-api-key-and-how-the-container-reaches-sonarr)
- [Part 2. The data folder](#part-2-the-data-folder)
- [Part 3. Install the container](#part-3-install-the-container)
- [Part 4. First start and the Sonarr link](#part-4-first-start-and-the-sonarr-link)
- [Part 5. The edge: a public HTTPS address](#part-5-the-edge-a-public-https-address)
- [Part 6. Enrol your passkey](#part-6-enrol-your-passkey)
- [Part 7. Connect Claude](#part-7-connect-claude)
- [Part 8. Using it](#part-8-using-it)
- [Adding Radarr](#adding-radarr)
- [Adding Bazarr](#adding-bazarr)
- [Adding Profilarr](#adding-profilarr)
- [Adding Prowlarr](#adding-prowlarr)
- [Part 9. Sessions and revoking](#part-9-sessions-and-revoking)
- [10. Updating](#10-updating)
- [11. Uninstalling](#11-uninstalling)
- [12. Troubleshooting](#12-troubleshooting)
- [13. Things that look wrong but are not](#13-things-that-look-wrong-but-are-not)
- [14. Limits](#14-limits)
- [Glossary](#glossary)

## 1. Introduction

### What it does

arr-remote-mcp is a small server that runs as a container next to your Sonarr. It lets Claude read your TV library, Sonarr's health and its download queue, and, unless you turn writes off, add a series, run searches and fix downloads that are stuck on import. It has 13 tools (Part 8):

- **Library:** the series list, one series in full with its seasons, and a title search of Sonarr's metadata source.
- **Health and quality:** Sonarr's version and health issues, its download clients, indexers, import lists, notifications, root folders and disks, and the quality profiles.
- **Queue and stuck imports:** the download queue, the downloads Sonarr will not import by itself with its reasons, and what a manual import would do.
- **Writes (on by default):** add a series, change monitoring, run a scan or search command, search for releases and grab one, import a stuck download with corrections, rename files, and manage the queue and blocklist (remove a download, mark a grab failed, unblock a release). Each has a preview first (commands and release searches excepted), and the consent page has a box for them, ticked by default.
- **Delete (off by default):** `delete_series` and `delete_file` (one episode file), only if you set `ARR_MCP_ENABLE_DELETE=true`, and then only after a plain "Are you sure?".

It speaks **MCP** (Model Context Protocol, the standard way an assistant such as Claude calls tools on another system). Unlike most Sonarr MCP servers, which run on your own computer, this one is a **remote** MCP server: claude.ai's servers reach it over the internet. That is why it has its own sign-in with a **passkey** (a login stored on your phone, laptop or security key, unlocked by your fingerprint, face or PIN; there is no password to steal).

### What Claude can and cannot do

The server logs in to Sonarr with one **API key** (§4). Sonarr has no narrower key: it is full access to Sonarr. What limits Claude is the server's own code:

- It calls only Sonarr's `/api/v3` reads, an allowlist of commands, adding a series, manual import and, when you turn it on, deleting a series (D13). There is no generic pass-through.
- It never edits series, profiles, indexers, download clients or Sonarr's settings, never renames or moves files, and never reads provider settings (the `fields` of indexers and clients, where passwords live) into what Claude sees.
- A write needs the app's write permission (`sonarr:write`, and `radarr:write` if you add Radarr), which you approve on the consent page (and can leave unticked for a read-only connection). Deleting needs `sonarr:delete` or `radarr:delete`, which exist only when you turn deleting on.

> **Important:** because the key is full access, anyone who stole it from the container could do anything in Sonarr. Keep the container on a private network, give it the key as a file where you can, and regenerate the key in Sonarr (Part 1) if you suspect a leak. See [SECURITY.md](../SECURITY.md).

Claude never sees the Sonarr API key, and the tokens Claude holds are never passed to Sonarr.

### How a request travels

```
Claude (Anthropic's servers, fixed outbound addresses)
   │  HTTPS to https://arr-mcp.example.net/mcp
   ▼
Edge: Cloudflare Tunnel (Part 5 A) or your own reverse proxy (Part 5 B)
   │  the API paths are accepted only from Anthropic's addresses
   ▼
arr-remote-mcp container (host port 8921 → container port 8080)
   │  checks Claude's token; you approved it once with your passkey
   ▼
Sonarr  http://192.0.2.8:8989/api/v3   (X-Api-Key)
```

Your own browser takes the same route when you sign in with your passkey, to approve Claude (Part 7) or to see and revoke connections (Part 9).

## 2. What you need

- **Sonarr v4 or v5**, running, with its web interface open to you. The server uses `/api/v3`, which both serve; Sonarr v3 is untested (D5).
- **A host that can run the container:** any machine with **Docker Compose**, or **TrueNAS SCALE** (the guide's second path, "Install via YAML"). The container must be able to reach Sonarr over the network.
- **A domain name you control**, for example `example.net`, so the server can have a public name such as `arr-mcp.example.net`. A passkey is tied to that name, so choose it once and keep it.
- **An edge**: something that gives the server a public HTTPS address. Either:
  - **A) a free Cloudflare account** with your domain on Cloudflare (recommended for most people; no VPS, no open ports at home), or
  - **B) your own reverse proxy** (Caddy, nginx or Traefik) on a VPS or router with a public address and a certificate.
- **A device that can hold a passkey**: a phone (iOS 16 or Android 9 and later), a laptop with Touch ID, Windows Hello or a password manager that stores passkeys, or a hardware security key. See [Part 6](#part-6-enrol-your-passkey) for how it works here.
- **A claude.ai plan that allows custom connectors.** Anthropic's help article ["Getting started with custom connectors using remote MCP"](https://support.claude.com/en/articles/11175166-getting-started-with-custom-connectors-using-remote-mcp) lists the plans.
- **Time:** about an hour the first time, most of it in Part 5.

You do **not** need SSH to Sonarr, Docker on your computer, or any change to Sonarr's settings.

## Part 1. Sonarr's API key, and how the container reaches Sonarr

### Step 1: get Sonarr's API key

The server logs in to Sonarr with Sonarr's **API key** (a long random string that acts as a login for programs).

1. Open Sonarr's web interface and go to **Settings > General**.
2. Under **Security**, find **API Key** and copy it.

You should now have a 32-character string. Keep it somewhere safe (a password manager is ideal); you paste it in Part 3. Do not paste it into a chat, an issue or a file that is committed to git.

> **Important:** the key is full access to Sonarr. If it leaks, change it in the same place, then update the server's copy (Part 3, "Changing a value later"). Every other program that uses the old key stops working until you update it.

*Path as given for Sonarr v4 and v5.*

### Step 2: choose how the container reaches Sonarr

The server needs **Sonarr's URL as the container sees it**, in the form `http://host:port` (or `https://`, with a URL base after the port if you set one under **Settings > General > Host**). It is resolved **inside** the container, so `localhost` means the container itself, not your machine. Pick the case that fits:

| Where Sonarr runs | `ARR_MCP_SONARR_URL` | Notes |
|---|---|---|
| On another machine, or on the same one with its port published | `http://192.0.2.8:8989` | The simplest. Use the machine's LAN address. |
| In Docker on the same host as this container | `http://host.docker.internal:8989` | Add `extra_hosts: ["host.docker.internal:host-gateway"]` to the service. |
| In Docker, as another container on a shared network | `http://sonarr:8989` | Join the service to Sonarr's Docker network and use its container name. |
| As a TrueNAS app | `http://192.0.2.8:8989` | Use the NAS address and the port the Sonarr app publishes (its web port). |

Sonarr's URL has no trailing slash and no credentials in it. A URL base is added after the port: `http://192.0.2.8:8989/sonarr`.

To check the URL from the host, run `curl -s -o /dev/null -w '%{http_code}\n' http://192.0.2.8:8989/ping`. You should see `200`. (This does not use the key.)

## Part 2. The data folder

The server keeps its state (connected clients, your passkey, owner sessions, and an internal key it generates) in one folder, mounted at `/data`.

- **Docker Compose:** make a folder next to the compose file and let the container's user (`65532:65532` by default) write to it: `mkdir -p data && sudo chown 65532:65532 data`.
- **TrueNAS SCALE:** go to **Datasets**, select the parent dataset you keep app data under (for example `tank/apps`), click **Add Dataset**, name it `arr-remote-mcp` and choose the **Apps** preset. The preset gives TrueNAS's built-in `apps` user (568) the right to write there; the YAML below runs the container as that user. The path is `/mnt/` plus the pool and dataset, for example `/mnt/tank/apps/arr-remote-mcp`.

> **Important:** never empty or delete this folder to "reset" the server: it holds your passkey and Claude's connection. An empty one means enrolling and connecting again.

## Part 3. Install the container

### Step 1: pick the release

Open the [Releases page](https://github.com/corytron/arr-remote-mcp/releases) and note, for the release you want:

- the **version tag**, for example `v2.0-beta.1`
- the **image digest**, a `sha256:` followed by 64 hexadecimal characters, printed in the release notes

The digest is a fingerprint of the exact image. Pinning both means you can never be handed a different image under the same name (D15). Checking the signature is optional; see [Updating](#10-updating).

### Path A: Docker Compose (any host)

1. Copy [`deploy/compose.yaml`](../deploy/compose.yaml) and [`deploy/.env.example`](../deploy/.env.example) into one folder, and rename `.env.example` to `.env`.
2. Put Sonarr's API key in a file called `sonarr_api_key` next to them, holding only the key:

   ```
   umask 077; printf '%s' 'PASTE-THE-KEY-HERE' > sonarr_api_key
   chmod 644 sonarr_api_key
   ```

   The container's user must be able to read the file, and the server refuses a key file that others can write to. If you would rather use an environment value, the comments in `compose.yaml` show how.
3. Fill in `.env` (the table below explains each value).
4. Start it: `docker compose up -d`.

### Path B: TrueNAS SCALE, "Install via YAML"

1. Go to **Apps > Discover Apps**. On the **Custom App** entry, click the **⋮** (three-dot) icon and choose **Install via YAML**. The **Add Custom App** screen opens.
2. **Name:** `arr-remote-mcp` (lower-case letters, digits and hyphens).
3. In **Custom Config**, paste the YAML below and change every line marked `CHANGE ME`.
4. Click **Save**.

```yaml
services:
  mcp:
    # CHANGE ME: version tag and digest from the release notes
    image: ghcr.io/corytron/arr-remote-mcp:v2.0-beta.1@sha256:<digest>
    user: "568:568"
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    pids_limit: 100
    mem_limit: 128m
    cpus: 0.5
    stop_grace_period: 15s
    tmpfs:
      - /tmp:size=16m,mode=1777
    ports:
      # CHANGE ME: the NAS address your edge reaches
      - "192.0.2.8:8921:8080"
    environment:
      # CHANGE ME: the public address, https and no path
      ARR_MCP_PUBLIC_URL: "https://arr-mcp.example.net"
      # CHANGE ME: Sonarr as the container sees it (Part 1, Step 2)
      ARR_MCP_SONARR_URL: "http://192.0.2.8:8989"
      # CHANGE ME: the API key from Part 1, Step 1
      ARR_MCP_SONARR_API_KEY: "paste-the-key-here"
      # Leave both empty until Part 5 tells you what to put here
      ARR_MCP_TRUSTED_PROXY_HEADER: ""
      ARR_MCP_TRUSTED_PROXY_CIDRS: ""
      ARR_MCP_LOG_LEVEL: "info"
      # "false" gives a read-only server (no add_series, run_command, manual_import)
      ARR_MCP_ENABLE_WRITES: "true"
      # "true" turns on delete_series (Part 8). Leave "false" unless you want it.
      ARR_MCP_ENABLE_DELETE: "false"
    volumes:
      # CHANGE ME: the dataset path from Part 2
      - /mnt/tank/apps/arr-remote-mcp:/data
    networks: [mcp]
networks:
  mcp:
    driver: bridge
```

You should now see `arr-remote-mcp` under **Apps > Installed**, first `Deploying`, then `Running` within a minute or two (the image is pulled first).

*Path from the TrueNAS 25.10 docs (Install Custom App screens); not checked on a live system with this image.*

### The values

| Value | What to put | Why |
|---|---|---|
| image tag and digest | the tag and `@sha256:…` from the release notes | Tags are never moved, so the tag alone always gets the same image; the digest is a stricter pin. |
| the published port | `<address>:8921:8080`, for example `192.0.2.8:8921:8080` | Publishes the server on port 8921 of that address only. With Cloudflare Tunnel on the same host, use its LAN address; with a VPN to a VPS (Part 5 B), the address on that VPN. Avoid `0.0.0.0` (every address). |
| `ARR_MCP_PUBLIC_URL` | `https://` plus the public name, nothing after it | The address Claude and your browser use. It is the OAuth issuer and the passkey's site name: changing it later means enrolling a new passkey and reconnecting Claude. |
| `ARR_MCP_SONARR_URL` | Sonarr as the container sees it (Part 1, Step 2) | Required, unless the server is for Radarr alone: it needs at least one app. |
| `ARR_MCP_SONARR_API_KEY` or `ARR_MCP_SONARR_API_KEY_FILE` | the key, or the path of a file holding it | One is required. The file wins when both are set. The server never logs the key and removes an environment value from its own environment once read. A blank key, or one with spaces or control characters, stops the server at start. |
| `ARR_MCP_RADARR_URL`, and `ARR_MCP_RADARR_API_KEY` or `ARR_MCP_RADARR_API_KEY_FILE` | optional: Radarr as the container sees it, and its key | Adds Radarr's tools ([Adding Radarr](#adding-radarr)). Give both or neither: a URL without a key, or a key without a URL, stops the server at start. |
| `ARR_MCP_BAZARR_URL`, and `ARR_MCP_BAZARR_API_KEY` or `ARR_MCP_BAZARR_API_KEY_FILE` | optional: Bazarr as the container sees it, and its key | Adds Bazarr's tools ([Adding Bazarr](#adding-bazarr)). Give both or neither, as for Radarr. |
| `ARR_MCP_PROFILARR_URL`, and `ARR_MCP_PROFILARR_API_KEY` or `ARR_MCP_PROFILARR_API_KEY_FILE` | optional: Profilarr 2.x as the container sees it, and a key made for this server | Adds Profilarr's tools ([Adding Profilarr](#adding-profilarr)). Give both or neither. |
| `ARR_MCP_PROWLARR_URL`, and `ARR_MCP_PROWLARR_API_KEY` or `ARR_MCP_PROWLARR_API_KEY_FILE` | optional: Prowlarr as the container sees it, and its API key | Adds Prowlarr's tools ([Adding Prowlarr](#adding-prowlarr)). Give both or neither. |
| `ARR_MCP_ENABLE_WRITES` | `true` (default) | `false` turns off `add_series`, `run_command` and `manual_import` and the `sonarr:write` scope. |
| `ARR_MCP_ENABLE_DELETE` | `false` (default) | `true` turns on `delete_series`, `delete_file` and the `sonarr:delete` scope (Part 8). The log says at start, at WARN, when it is on. |
| `ARR_MCP_TRUSTED_PROXY_HEADER`, `ARR_MCP_TRUSTED_PROXY_CIDRS` | empty for now | Filled in Part 5. |
| data folder | `<folder>:/data` | The folder from Part 2. |

Optional lines (§7): `ARR_MCP_CLIENT_IDS` (extra OAuth client_id addresses, comma separated, for MCP clients other than claude.ai and Claude Code, which are built in), `ARR_MCP_DATA_DIR` (default `/data`), `ARR_MCP_SESSION_KEY_FILE` (the session key from a file instead of generating one) and `ARR_MCP_LISTEN` (default `:8080`).

Leave the other lines as they are: they lock the container down (read-only filesystem, no Linux capabilities, a 128 MiB memory cap, its own network; §7).

### Changing a value later

- **Docker Compose:** edit `.env` or `compose.yaml` and run `docker compose up -d`.
- **TrueNAS:** go to **Apps > Installed**, click the `arr-remote-mcp` row, click **Edit** in **Application Info**, change the value and click **Update**.

The server restarts with the new settings.

### Reading the log

Several steps ask you to read the log.

- **Docker Compose:** `docker compose logs mcp` (add `-f` to follow it).
- **TrueNAS:** **Apps > Installed**, the `arr-remote-mcp` row, then in the **Workloads** card click the **Logs** icon next to the `mcp` container and click **Connect**.

Most lines are JSON (`{"time":…,"level":"INFO","msg":"listening",…}`); the one-time setup code (Part 6) is a plain line.

## Part 4. First start and the Sonarr link

Open the log. Within a few seconds of the start you should see:

- `"msg":"listening"` with `"resource":"https://arr-mcp.example.net/mcp"` and the version
- an INFO line `writes enabled: add_series, run_command and manual_import (preview first)` (or `writes disabled … read-only tools only`)
- an INFO line `delete disabled (set ARR_MCP_ENABLE_DELETE=true to enable delete_series)`, or, if you turned deleting on, a WARN line `delete enabled: …`. With more than Sonarr configured, the two lines name each app's permission instead (`writes enabled (preview first): each app's write tools need its write scope`)
- a WARN line `passkey: no passkey enrolled; a one-time setup code was written to stderr`, and the code itself (you need it in Part 6, not now)

If the log instead shows `configuration error: …`, the lines after it list every mistake; see [Troubleshooting](#12-troubleshooting). Whether the server can actually talk to Sonarr is shown later, on the **Connected apps** page (Part 6), in the status strip: **Reachable**, with Sonarr's version, or **Not connected**.

## Part 5. The edge: a public HTTPS address

Claude's servers must reach the server at `https://arr-mcp.example.net` with a valid certificate. The **edge** is whatever provides that. It also does two jobs for safety (§2):

- **Limits the API paths to Anthropic's addresses.** The paths Claude's servers call are refused from anywhere else. Your browser's pages stay open to the world, protected by your passkey and rate limits.
- **Tells the server who the real visitor is.** The server sees every connection coming from the edge. The edge adds a header with the visitor's address; you tell the server which header (`ARR_MCP_TRUSTED_PROXY_HEADER`) and from which address to believe it (`ARR_MCP_TRUSTED_PROXY_CIDRS`). Without this, the per-visitor limit on sign-in attempts treats everyone as one visitor.

The paths:

| Kind | Paths | Who calls them | Rule at the edge |
|---|---|---|---|
| API | `/mcp`, `/token`, `/revoke`, `/.well-known/oauth-protected-resource` (and below it), `/.well-known/oauth-authorization-server` | Claude's servers | allow only Anthropic's outbound addresses; block everything else |
| Owner pages | `/authorize`, `/login/…`, `/consent`, `/sessions…`, `/assets/…` | your browser | open |
| Health | `/healthz` | the container's own health check | do not publish; block at the edge |

**Anthropic's outbound addresses** are published on [platform.claude.com/docs/en/api/ip-addresses](https://platform.claude.com/docs/en/api/ip-addresses), under the outbound section (addresses Anthropic uses to connect to your systems, "for example, tool calls to your MCP server"). On 2026-12-13 they were:

```
160.79.104.0/21
153.61.208.0/20
```

> **Important:** check that page for changes before you set this up, and again whenever Claude suddenly cannot reach the server (D15). The page says the addresses "don't change without notice", not that they never change. Use the **outbound** list; the inbound list is for a different purpose. These addresses are shared by every Anthropic customer, so they are a filter, not a login: the OAuth tokens and your passkey are the real protection.

Pick one path:

- **A) Cloudflare Tunnel.** Recommended for most people: free, no port opened on your router, no VPS. *Written from Cloudflare's documentation; the author has not run this path.*
- **B) Your own reverse proxy.** For people who already run Caddy, nginx or Traefik on a VPS or router. *This is what the author runs (Cloudflare in front of Caddy on a VPS, joined to the server's host by WireGuard).*

### Path A: Cloudflare Tunnel

A **Cloudflare Tunnel** is an outbound connection from a small program, `cloudflared`, on your network to Cloudflare. Cloudflare receives the visitors at `arr-mcp.example.net` and passes them down the tunnel. Your domain must use Cloudflare's name servers.

#### A1. Create the tunnel

1. In the Cloudflare dashboard, go to **Networking > Tunnels** and click **Create a tunnel**. Choose the **Cloudflared** type if asked.
2. Name it `arr-remote-mcp` and click **Create Tunnel**.
3. Cloudflare shows install commands containing a long **token** (the part after `--token` or `tunnel run --token`). Copy only the token.

You should now see the tunnel listed as **Inactive** (or **Down**) until `cloudflared` runs.

*Path from Cloudflare's "Create a tunnel (dashboard)" page, 2026-12-13. Cloudflare renames dashboard menus from time to time; older pages call it Zero Trust > Networks > Tunnels.*

#### A2. Run cloudflared

Run `cloudflared` on the same host as the server, or anywhere that can reach the server's port 8921.

- **Docker Compose:** add a second service to your compose project, `cloudflared` from Cloudflare's image, with `command: tunnel --no-autoupdate run` and the token in the environment variable `TUNNEL_TOKEN`. Put it on the same network as the server so it can reach `mcp:8080`, or use the host address and port 8921.
- **TrueNAS SCALE:** go to **Apps > Discover Apps**, search for **Cloudflared**, click **Install**, paste the token from A1 into **Tunnel Token**, leave **Host Network** cleared and the rest at its defaults.

You should now see the tunnel as **Healthy** in the Cloudflare dashboard.

*Written from Cloudflare's, Docker's and TrueNAS's documentation; the exact `cloudflared` service lines and the TrueNAS app's fields are not checked on a live system.*

#### A3. Publish the hostname

1. In the Cloudflare dashboard, open the tunnel, go to its **Routes** tab, click **Add route** and choose **Published application**.
2. **Subdomain:** `mcp`. **Domain:** `example.net`. Leave the path empty.
3. **Service URL:** `http://192.0.2.8:8921` (the host address and the port from the `ports` line), or `http://mcp:8080` when `cloudflared` shares the compose network.
4. Save.

You should now see `arr-mcp.example.net` in the tunnel's routes. Cloudflare creates the DNS record and the certificate by itself. Use a single-level name such as `arr-mcp.example.net`: deeper names need a paid certificate.

#### A4. Limit the API paths (WAF rule)

1. In the Cloudflare dashboard, open your domain and go to **Security rules** (older dashboards: **Security > WAF > Custom rules**). Click **Create rule > Custom rules**.
2. **Rule name:** `arr-remote-mcp API from Anthropic only`.
3. Click **Edit expression** and paste:

   ```
   (http.host eq "arr-mcp.example.net" and (
     http.request.uri.path in {"/mcp" "/token" "/revoke" "/.well-known/oauth-authorization-server"}
     or starts_with(http.request.uri.path, "/.well-known/oauth-protected-resource")
   ) and not ip.src in {160.79.104.0/21 153.61.208.0/20})
   or (http.host eq "arr-mcp.example.net" and http.request.uri.path eq "/healthz")
   ```

4. **Action:** **Block**. Click **Deploy**.

The free plan allows five custom rules; this uses one.

> **Important:** turn **Bot Fight Mode** off for the zone (**Security > Bots**). It may challenge Claude's servers, which are not browsers, and a WAF rule cannot make an exception to it (D15).

*The menu path is from Cloudflare's WAF documentation; the expression uses documented fields but has not been tested by the author.*

#### A5. Tell the server about the tunnel

Cloudflare puts the visitor's address in the `CF-Connecting-IP` header (one address, set by Cloudflare). The connection the server sees comes from the `cloudflared` container (or the Docker gateway).

1. Leave both values empty for now (the server refuses to start with the header set and no addresses).
2. Finish Parts 6 and 7 first (they work without this), then open `https://arr-mcp.example.net/sessions`. The **Last IP** column of the Claude row shows the address of the `cloudflared` container: that is the address the server sees the proxy connect from.
3. Set both values and recreate the container (`docker compose up -d`, or **Update** on TrueNAS):

   ```yaml
   ARR_MCP_TRUSTED_PROXY_HEADER: "CF-Connecting-IP"
   ARR_MCP_TRUSTED_PROXY_CIDRS: "<that address>/32"
   ```

After the next connection from Claude, **Last IP** should show an address from Anthropic's ranges. If the `cloudflared` container's address changes after a restart (Docker can hand out a new one), use the whole Docker network instead, for example the `/16` that contains it; only containers on the host can use those addresses.

### Path B: your own reverse proxy

A **reverse proxy** is a web server that holds the certificate for `arr-mcp.example.net` and forwards requests to the server. Any proxy works; the examples use **Caddy** because it gets certificates by itself.

#### B1. The public hostname

1. At your DNS provider, create an `A` record for `arr-mcp.example.net` pointing to the proxy's public address, for example `198.51.100.10`.
2. Make sure the proxy can reach the server on port 8921: on the same network, or over a VPN such as WireGuard. The `ports` line must use the host address the proxy reaches.

> **Important:** do not forward port 8921 on your router straight to the server. The server has no certificate of its own; it expects the proxy in front.

#### B2. The proxy configuration

A Caddyfile for a proxy that faces the internet directly:

```
arr-mcp.example.net {
	@api {
		path /mcp /token /revoke /.well-known/oauth-authorization-server /.well-known/oauth-protected-resource*
		not remote_ip 160.79.104.0/21 153.61.208.0/20
	}
	respond @api 403
	respond /healthz 404
	request_body {
		max_size 1MB
	}
	reverse_proxy 192.0.2.8:8921
}
```

Caddy gets the certificate, refuses the API paths from anywhere but Anthropic's ranges, and sets `X-Forwarded-For` to the visitor's address (it ignores any `X-Forwarded-For` the visitor sends, unless you configure `trusted_proxies`). With nginx or Traefik, write the same three things: an allow list on the API paths, a block on `/healthz`, and `X-Forwarded-For` set to the connecting address (nginx: `proxy_set_header X-Forwarded-For $remote_addr;`, replacing, not appending).

**If Cloudflare sits in front of your proxy** (the author's setup): proxy the DNS record through Cloudflare, put the path rule in Cloudflare (A4), let the proxy accept connections only from [Cloudflare's addresses](https://www.cloudflare.com/ips/), and set the header from Cloudflare's: in Caddy, `reverse_proxy 192.0.2.8:8921 { header_up X-Forwarded-For {http.request.header.CF-Connecting-IP} }`. Cloudflare's **Authenticated Origin Pulls** (a client certificate Cloudflare shows your proxy) stops anyone from bypassing Cloudflare.

#### B3. Tell the server about the proxy

1. Find the address the server sees the proxy connect from: the proxy's address on the network or VPN that reaches the server (on a WireGuard tunnel, the proxy's tunnel address, for example `192.0.2.1`). If unsure, connect Claude first and read **Last IP** on `/sessions` (Path A, step A5.2).
2. Edit the configuration and set:

   ```yaml
   ARR_MCP_TRUSTED_PROXY_HEADER: "X-Forwarded-For"
   ARR_MCP_TRUSTED_PROXY_CIDRS: "192.0.2.1/32"
   ```

The server uses the **last** address in `X-Forwarded-For` (the one your proxy added), and only when the connection comes from an address in `ARR_MCP_TRUSTED_PROXY_CIDRS`.

### Check the edge (both paths)

From any computer, run (or open the first address in a browser):

```
curl -s https://arr-mcp.example.net/.well-known/oauth-protected-resource
```

From your home connection this should be **blocked** (`403`, or Cloudflare's block page), because you are not Anthropic. That proves the rule works. To see the answer itself, temporarily look from the host side, or trust Part 7: if Claude connects, it is answered.

The owner pages are open, so this works from anywhere:

```
curl -si https://arr-mcp.example.net/authorize | head -1
```

You should now see `HTTP/2 400` (or `HTTP/1.1 400`): the server answered and refused a request without parameters. A `502` or `521` means the edge cannot reach the server.

To check the API answers themselves, run these from a machine whose address you add to the rule temporarily (or before you add the rule):

```
curl -s https://arr-mcp.example.net/.well-known/oauth-protected-resource
curl -si -X POST https://arr-mcp.example.net/mcp | grep -i -E '^HTTP|^www-authenticate'
```

You should see a JSON document containing `"resource":"https://arr-mcp.example.net/mcp"`, then `HTTP/2 401` and `www-authenticate: Bearer resource_metadata="https://arr-mcp.example.net/.well-known/oauth-protected-resource/mcp", scope="sonarr:read"`. Remove the temporary address afterwards.

## Part 6. Enrol your passkey

The server has no passwords. You sign in to its pages (to approve Claude and to manage connections) with a **passkey**: a login your device creates and keeps for this one website, unlocked with Face ID, Touch ID, Windows Hello, your phone's screen lock, or a touch on a security key.

### How it works (read this first)

There are two different things in this part. Do not mix them up:

| | The **one-time setup code** | Your **passkey** |
|---|---|---|
| What it is | 16 characters such as `ABCD-EFGH-IJKL-MNOP`, printed in the server's log | A login your device creates and stores for you |
| Where it goes | You type it **into the server's web page**, once | Your browser creates it and saves it **by itself** in Apple Passwords / iCloud Keychain, Google Password Manager, 1Password, Windows Hello or your security key |
| What it does | Proves to the server that you are the owner (only someone who can read the server's log has it) | Signs you in from then on |
| How long it lasts | 15 minutes, one use; useless once a passkey exists | Until you remove it |

> **Important:** the setup code is **not** a password-manager "setup key" or a two-factor (authenticator, TOTP) code. Do not enter it in Apple Passwords, Google Authenticator or any other app. Assistants such as Siri may suggest that; it is the wrong path here. You only ever type it into the page in step 3 below.

### Enrol

1. **Get a fresh code.** Restart the server (`docker compose restart mcp`, or the restart icon in **Apps > Installed** on TrueNAS), then open its log ([Reading the log](#reading-the-log)) and find the plain line:

   `passkey: no passkey enrolled. One-time setup code (valid 15m0s): ABCD-EFGH-IJKL-MNOP`

   The 15 minutes start at that restart, so carry on straight away. Every restart prints a new code while no passkey exists.

   Under it the log prints a link, `passkey: or open https://arr-mcp.example.net/sessions#code=ABCD-EFGH-IJKL-MNOP`, and a QR code of the same link drawn in block characters.
2. **On the device that should hold the passkey** (your phone or computer), open `https://arr-mcp.example.net/sessions` in its normal browser (Safari, Chrome, Edge, Firefox).

   **Shortcut for a phone:** scan the QR code in the log with the phone's camera instead. It opens the same page with the code already filled in ("Code filled in from the QR"); check that it matches the log and go on to the **Create passkey** click in step 3. If the QR looks broken in the log viewer (gaps between the rows, for example), open the plain link instead: it does the same thing. The code travels after the `#` in the link, which browsers never send to a server, and the page removes it from the address bar at once.

   You should now see **Set up your passkey** and "No passkey is enrolled yet. Enter the one-time setup code from this server's log."
3. **Type the code into that page** and click **Create passkey**.
4. **Your device now offers to save a passkey** for `arr-mcp.example.net`. On a Mac or iPhone it says something like "Save a passkey for arr-mcp.example.net?"; on Windows, Windows Hello asks; with a security key, it asks you to touch the key. Confirm with Face ID, Touch ID, your PIN or a touch.

You should now see the **Connected apps** page with "No connected apps." and, under **Passkeys**, one row. The log shows `passkey: credential enrolled`. In Apple Passwords (or your password manager) you will find a new passkey for `arr-mcp.example.net`; you never need to open it.

Enrolment is now closed: the setup code stops working, and no new code is printed at start. Further passkeys can only be added by someone already signed in (below).

*Checked on a live system by a tester (Mac, Safari, Apple Passwords) with the sister project, truenas-remote-mcp, whose pages this server shares.*

### Add a second passkey (recommended)

If your only passkey is lost, the only way back in is `passkey reset` (Part 9), which also means enrolling again. Add a second one now:

1. On `/sessions`, click **Add another passkey**.
2. Confirm with your **first** passkey (the server asks for a fresh sign-in before it lets anyone add one).
3. Create the new passkey on the other device or security key.

> **Important:** passkeys **sync** within one ecosystem. A passkey saved in iCloud Keychain on your Mac is the same passkey on your iPhone and iPad: that is not a second passkey, and the **Synced** column on `/sessions` shows it. For a real backup, use a different ecosystem (for example Google Password Manager, 1Password or Windows Hello) or a hardware security key you keep somewhere safe.

### Signing in later

Whenever the server needs you (approving Claude in Part 7, opening `/sessions`), the page shows **Sign in with a passkey**. Click it and confirm with Face ID, Touch ID or your PIN; your device picks the right passkey by itself. Nothing to type.

## Part 7. Connect Claude

1. In claude.ai, go to **Customize > Connectors**, click **+ Add**, then **Add custom connector**. (Older versions of the help article say **Settings > Connectors**.)
2. **Remote MCP server URL:** `https://arr-mcp.example.net/mcp` (with `/mcp`).
3. Click **Continue**. Check the name Claude suggests and that the sign-in method is **OAuth**. Do not enter a client ID or secret. Click **Add**, then **Connect**.
4. Your browser opens `https://arr-mcp.example.net/authorize…` and asks for your passkey. Sign in.
5. You should now see **Authorize access**, with the warning **"Only approve if you just clicked Connect in your own claude.ai. Anyone can send you this link."**, the line "The application at **claude.ai** asks to:" and these lines (§3.1):
   - "Read your Sonarr library, queue and health" (`sonarr:read`), always.
   - "Stay connected" (`offline_access`).
   - A checkbox, **ticked by default**: "Add and edit series, change monitoring, run searches, grab releases, manage the queue and blocklist, import and rename files" (`sonarr:write`). It is there when writes are on. **Untick it for a read-only connection.**
   - A checkbox, **unticked by default**: "Delete series (and, when asked, their files)" (`sonarr:delete`). It is there only when you turned deleting on. Tick it only if you want Claude to be able to ask to delete.
6. Click **Approve**. You are sent back to claude.ai, and the connector shows as connected.

> **Important: why the warning.** claude.ai uses the same identity for every Claude user. A stranger who adds *your* server's address to *their* claude.ai could send you a genuine-looking approval link; approving it would give *their* account access to your library (and, with the boxes ticked, the power to add series and import files). The server cannot tell the two apart (D11). Approve only right after you clicked **Connect** yourself. If you ever approved one you did not start, revoke it on `/sessions` (Part 9).

> **Important: changing the boxes later.** A connection keeps the permissions it was approved with, and a refresh never widens them. If you turn writes or deleting on later, or approved without a box, a tool answers `insufficient_scope`: disconnect the connector in claude.ai and connect it again, ticking the box on the consent page.

*The claude.ai click path is from Anthropic's help article, 2026-12-13.*

### First test

In a new chat, click **+** at the lower left, choose **Connectors**, and turn on the Sonarr connector. Then ask:

- "Use the Sonarr connector: is Sonarr healthy?"
- "How many series are in my library?"

You should now see Claude call `get_health` or `list_series` (Claude asks for permission the first time) and answer. If it says Sonarr is not reachable (`sonarr_unreachable`), see [Troubleshooting](#12-troubleshooting).

## Part 8. Using it

### The tools

All 13 tools. The reads need `sonarr:read`; the three writes need `sonarr:write`; `delete_series` needs `sonarr:delete`. Text that comes from Sonarr, indexers, download clients and the file system is sanitised, capped and labelled as data (D9).

| Tool | What it does |
|---|---|
| `list_series` | The library, sorted by title: each series with its id, status, quality profile, path, episode and file counts, percent complete, size and next and previous airing. |
| `get_series` | One series in full, by its numeric id: the list fields plus overview, genres, release groups and every season (season 0 is specials) with monitored flag, counts, percent complete and size. |
| `lookup_series` | Searches Sonarr's metadata source (TVDB) by title, or `tvdb:<id>`: up to 20 results with the `tvdb_id` that `add_series` takes, and whether each is already in the library. |
| `get_health` | Whether Sonarr is reachable and its version; every health issue (errors first); download clients, indexers, import lists and notifications with enabled state and the issues that name them; root folders and disks with free space. Provider settings are never read. |
| `get_quality_profiles` | Quality profiles (allowed qualities, cutoff, upgrades, custom format scores) and quality definitions. |
| `list_queue` | The download queue, newest first, at most 200: one item per download (a season pack lists its episode numbers), with its `download_id`, series, status, Sonarr's import state, size, ETA, client, indexer and Sonarr's messages. |
| `list_stuck_imports` | Downloads Sonarr will not import by itself, with the reason in the messages. The same items as the queue, stuck ones only. |
| `get_import_candidates` | What Sonarr would import from one download (`download_id`) or one folder: each video file with the series, season and episodes Sonarr matched, quality, languages and the rejections. |
| `get_command` | One Sonarr command by `command_id`, or every queued or running command: status, result, times, message. |
| `add_series` | Adds a series by `tvdb_id`. Without `confirm` it previews the profile, root folder, the folder Sonarr will create, free space and the monitoring. With `confirm: true` it adds it. |
| `run_command` | Runs one allowlisted command and waits for it (up to 80 seconds; a longer one carries on in Sonarr and `get_command` reads it later): `RefreshSeries`, `RescanSeries`, `RssSync`, `DownloadedEpisodesScan`, `MissingEpisodeSearch`, `CutoffUnmetEpisodeSearch`, `SeriesSearch`, `SeasonSearch`, `EpisodeSearch`, `RefreshMonitoredDownloads`, `CheckHealth`. |
| `manual_import` | Imports the files of a stuck download (or a folder) with corrections. A preview first, then a confirm. See the next section. |
| `delete_series` | Only with `ARR_MCP_ENABLE_DELETE=true`. A preview, then a plain "Are you sure?". See "The delete guard". |
| `delete_file` | The same, for one episode file (or a movie's file): the series or movie stays. From 2.0 beta 10. |

Series are always named by their numeric id, which `list_series` and `lookup_series` give.

### The stuck-import triage

A download can finish and still not appear in your library: Sonarr leaves it in the queue as a warning ("Unknown Series", "Sample", "Not an upgrade", "matched to series by ID" and so on). This is the flow Claude follows (D6, D10); the tools enforce it:

1. **`list_stuck_imports`** lists every download Sonarr will not import by itself, each with its `download_id` and the reason in Sonarr's messages.
2. **`get_import_candidates`**, with a `download_id`, shows what Sonarr would import from it: every video file, the series, season and episodes it matched, the quality and language, whether importing would replace an existing file (`has_file`), and the **rejections**, the reasons Sonarr will not import that file as it is.
3. **An explained rejection.** Claude is told to explain each rejection in plain words ("Sonarr thinks this is episode 4 of season 2, but you already have a better copy", "this is a sample file, a few minutes long") and to propose a correction when there is one: the right series, season or episodes, a quality, a language or a release group. A rejection that is a real "no" (a sample, an unwanted quality) is better left alone.
4. **The `manual_import` preview.** Called without `confirm`, with the corrections, it re-checks the files with Sonarr's reprocess (this changes nothing in Sonarr) and returns, for each file, the series, season, episodes, quality and language it would import, what the corrections changed (`"season 1 → 2"`), any rejections that remain, and whether the file is importable. Claude shows you this.
5. **Confirm.** Only when you say yes does Claude call `manual_import` again with `confirm: true`. Files that are not importable are left out (and listed with `rejected` or `incomplete`), the rest go into one Sonarr import command, and the call waits for it. Nothing is imported twice: a second import of the same download answers `busy` while the first runs.
6. **`allow_rejected`.** A file whose only problem is Sonarr's rejections is skipped even on confirm. Setting `allow_rejected: true` imports it anyway. Claude is told to set it only after explaining each rejection and hearing you agree. It is the way to import a file Sonarr would not, so read the explanation before you say yes.

A request that makes it go smoothly: "Some downloads are stuck. Explain each one in plain words, preview a fix for the ones that are fixable, and wait for my yes before importing."

Every confirmed write is logged at WARN in the server's log, with the tool, the id and the client.

### The delete guard

`delete_series` is **off by default**. To use it, set `ARR_MCP_ENABLE_DELETE` to `true` ([Changing a value later](#changing-a-value-later)), restart, and connect the connector again with the **Delete series** box ticked on the consent page (it is unticked by default). Then:

1. Claude first calls it without `confirm`. Nothing is deleted. The preview gives the title, year, path, size on disk, the number of episode files, whether Sonarr's recycle bin is set and, if files would be deleted with no recycle bin, a warning that they will be permanently deleted. It also gives a ready-made "Are you sure?" question.
2. Claude puts that question to you in the chat, word for word, and waits for your yes. It is told never to confirm on its own initiative, from a scheduled routine, or for a series you did not name.
3. Only then does it call again with `confirm: true`. It can delete the series entry alone, or the files too when you asked (`delete_files`), and add an import exclusion.

**One file (`delete_file`, from 2.0 beta 10).** The same box and the same guard also let Claude delete a single episode file, or with Radarr a movie's file, and keep the series or movie: for a bad copy that should be replaced. Its question tells you two things that Sonarr's own delete button does not:

- whether the file goes to the recycle bin or is deleted for good;
- whether Sonarr will then **stop monitoring** that episode. It does when "Unmonitor Deleted Episodes" is on (Settings → Media Management), and then it does not fetch a new copy by itself. Claude's answer says what happened, and can turn monitoring back on when you ask.

There is no code to type: the guard is a plain "Are you sure?" and a preview you read (D8). Deleting is logged at WARN with the title, path, size and client. If you never want it, leave the flag off: the tool is then not even offered.

### Example questions

- "Is Sonarr healthy? Any health issues, or an indexer or download client that has failed?"
- "Which series are less than 90% complete?" and "What airs next?"
- "Look up *Example Show*." then "Add it, using the HD profile. Show me the preview first."
- "Search for the missing episodes of season 2 of *Example Show*."
- "What is in the download queue, and what is stuck?" followed by the triage above.
- "Run a rescan on *Example Show*." (a series scan, not a library-wide one)

A library-wide search (no series named) hits every indexer; Claude is told not to run one on its own initiative.

For a scheduled Claude task, set the read tools to **Always allow** in the connector's settings (a scheduled task cannot wait for your click), and leave the write tools on **Needs approval** so Claude asks you before each one. This release has no change feed; a routine can ask for `list_stuck_imports` or `get_health` and tell you about what it finds.

## Adding Radarr

Optional. From 2.0 beta 3 the same server can also read one Radarr: the movie library and its collections, Radarr's health, queue and stuck imports, calendar, wanted movies, history and blocklist. From 2.0 beta 4 it can also change it, with a preview before every change: add and edit a movie, change monitoring (of a movie or a collection), run Radarr's commands, search and grab a release, manage the queue and blocklist, import a stuck download and rename files. Deleting a movie is off unless you turn deleting on.

1. **Get Radarr's API key:** in Radarr, **Settings → General → Security → API Key**. As with Sonarr, it is full access to Radarr, so give it to the container as a file where you can.
2. **Add two settings** (Part 3, "Changing a value later"): `ARR_MCP_RADARR_URL`, Radarr as the container sees it (the rules of Part 1, Step 2 apply: `http://192.0.2.8:7878`, never `localhost`), and `ARR_MCP_RADARR_API_KEY_FILE` (or `ARR_MCP_RADARR_API_KEY`). In the Compose template they are the commented Radarr lines.
3. **Restart the container.** The log says `radarr reachable` with Radarr's version, and the **Connected apps** page shows a second tile.
4. **Reconnect Claude.** A connection made before Radarr was added keeps what it was granted and nothing more, so Radarr's tools answer `insufficient_scope` until you reconnect: in Claude, disconnect the connector and connect it again (Part 7). The consent page now has a block for each app. Radarr's block has its own checkbox for changes, ticked by default ("Add and edit movies, change monitoring, run searches, grab releases, manage the queue and blocklist, import and rename files", `radarr:write`): untick it to keep Radarr read only. If deleting is on it also has an unticked "Delete movies (and, when asked, their files)" (`radarr:delete`). Then start a new chat, because a chat keeps the tool list it started with. The same goes for a connection made on 2.0 beta 3: it can read Radarr, and it gets Radarr's write tools only after you reconnect and approve them.

What changes for Claude with two apps:

- **Tools that both apps have take `app`** (`sonarr` or `radarr`): `get_health`, `get_quality_profiles`, `list_queue`, `list_stuck_imports`, `get_import_candidates`, `get_command`, `get_calendar`, `list_wanted`, `get_history`, `list_blocklist` and `parse_release`. With one app configured, `app` is optional.
- **The write tools that both apps have take `app` too:** `run_command`, `manual_import`, `remove_from_queue`, `mark_failed`, `remove_blocklist`, `search_releases`, `grab_release`, `set_monitored` and `rename_files`. Every preview and answer says which app it is for.
- **Seven tools are Radarr's own:** `list_movies`, `get_movie`, `lookup_movie` and `list_collections`, and the writes `add_movie`, `edit_movie` and (only when deleting is on) `delete_movie`.
- **Monitoring a collection adds movies.** `set_monitored` with a `collection_id` makes Radarr add the collection's movies that are missing from the library. The preview lists them first; Radarr adds them itself after the confirm. `add_movie` adds one movie and never a collection.
- **`get_overview` reports on both**, one section per app. An app that the connection was not granted is named in `not_granted` and nothing else about it is returned.
- Movies are named by Radarr's numeric `movie_id`, series by Sonarr's `series_id`; the server refuses an id sent to the wrong app.

`ARR_MCP_ENABLE_WRITES` and `ARR_MCP_ENABLE_DELETE` are switches for the whole server: they cover Sonarr's and Radarr's tools alike. To allow changes in one app and not the other, leave the switch on and untick the other app's checkbox on the consent page.

Radarr's write tools were tested against a fake Radarr, not yet against a real one. Each shows a preview before it changes anything.

To run the server for Radarr alone, take out everything of Sonarr's, not only its address: in `compose.yaml` comment out `ARR_MCP_SONARR_URL`, `ARR_MCP_SONARR_API_KEY_FILE`, the `- sonarr_api_key` line under the service's `secrets` and the `sonarr_api_key` block under the top-level `secrets`. A Sonarr key left without its address stops the start with an error that says so.

## Adding Bazarr

Optional. From 2.0 beta 5 the same server can also work with one Bazarr: which episodes and movies lack subtitles, the subtitles a series or movie has, what Bazarr downloaded and why, its language profiles, its background jobs, throttled providers and health. With writes on it can also, after a preview: download the best subtitle in one language for one episode or movie, search for every missing subtitle of one series or movie, and change the language profile of a series or movie. It has no delete tool.

1. **Get Bazarr's API key:** in Bazarr, **Settings → General → Security → API Key**. It is full access to Bazarr, including its stored provider logins, so give it to the container as a file where you can.
2. **Add two settings** (Part 3, "Changing a value later"): `ARR_MCP_BAZARR_URL`, Bazarr as the container sees it (the rules of Part 1, Step 2 apply: `http://192.0.2.8:6767`, never `localhost`; include the URL base if Bazarr has one), and `ARR_MCP_BAZARR_API_KEY_FILE` (or `ARR_MCP_BAZARR_API_KEY`). In the Compose template they are the commented Bazarr lines.
3. **Restart the container.** The log says `bazarr reachable` with Bazarr's version, and the **Connected apps** page shows a tile for it.
4. **Reconnect Claude** (Part 7), as when adding Radarr: a connection made before keeps what it was granted and nothing more. The consent page has a block for Bazarr with a checkbox for changes, ticked by default ("Download subtitles, search for missing ones, change subtitle profiles", `bazarr:write`): untick it to keep Bazarr read only. Then start a new chat.

What to know:

- **Eight tools are Bazarr's own:** `list_wanted_subtitles`, `get_subtitles`, `get_subtitle_history`, `list_subtitle_profiles` and `list_subtitle_jobs`, and the writes `download_subtitles`, `search_missing_subtitles` and `set_subtitle_profile`. `get_health` takes `app: "bazarr"`, and `get_overview` has a `bazarr` section.
- **Bazarr's tools use Sonarr's and Radarr's ids:** the `series_id` and `episode_id` that Sonarr's tools return, and Radarr's `movie_id`. Bazarr can be used without Sonarr or Radarr on this server, but then Claude has no tool to look an id up.
- **A search can outlast the answer.** When Bazarr takes longer than 20 seconds, the tool answers `queued` and Bazarr carries on; the server does not send the request again. Ask for the subtitle history or the job list to see how it ended. A second change for the same series, episode or movie answers `busy` until the first has ended.
- **Searches count against your providers' limits.** The tools search for one episode, movie or series at a time, and never for the whole library.
- `ARR_MCP_ENABLE_WRITES=false` turns off Bazarr's write tools along with the others. `ARR_MCP_ENABLE_DELETE` does nothing for Bazarr.

Bazarr's tools were tested against a fake Bazarr. Its read tools were also run against a real Bazarr 1.6; its write tools have not been run against a real one.

## Adding Profilarr

Optional. From 2.0 beta 6 the same server can also work with one Profilarr (version 2.x; a 1.x is refused at start with "unsupported version"): whether each linked Sonarr and Radarr is in sync, the linked profile databases and when each was last pulled, and the result of a job. With writes on it can also, after a preview, have Profilarr pull one database's repository now.

1. **Make an API key for this server:** in Profilarr, **Settings → Security → API Keys**. Profilarr's keys are scoped by area. Give this one **read** on System, Databases and Jobs, and **write** on Databases only if you want the pull. A key with less answers 403, and the tool reports `profilarr_error`. The key is shown once.
2. **Add two settings** (Part 3, "Changing a value later"): `ARR_MCP_PROFILARR_URL`, Profilarr as the container sees it (the rules of Part 1, Step 2 apply: `http://192.0.2.8:6868`, never `localhost`), and `ARR_MCP_PROFILARR_API_KEY_FILE` (or `ARR_MCP_PROFILARR_API_KEY`). In the Compose template they are the commented Profilarr lines.
3. **Restart the container.** The log says `profilarr reachable` with its version, and the **Connected apps** page shows a tile for it.
4. **Reconnect Claude** (Part 7): a connection made before keeps what it was granted and nothing more. The consent page has a block for Profilarr with a checkbox for the pull, ticked by default ("Pull a profile database", `profilarr:write`): untick it to keep Profilarr read only. Then start a new chat.

What to know:

- **Four tools are Profilarr's own:** `list_profile_databases`, `get_profilarr_job`, `list_profilarr_jobs` (from 2.0 beta 9: Profilarr's schedule and its finished or failed jobs, without their result text) and the write `sync_profile_database`. `get_health` takes `app: "profilarr"`, and `get_overview` has a `profilarr` section.
- **A pull may change Sonarr and Radarr.** The tool only asks Profilarr to pull the repository. What Profilarr then pushes to the linked apps follows the sync settings you made in Profilarr, and the preview says so.
- **A pull that takes longer than 20 seconds answers `running`** with a job id; `get_profilarr_job` reads how it ended. A second pull of the same database answers `busy` until the first has ended.
- A repository is shown as host and path, and not at all for a private database. An access token is never shown.

Profilarr's read tools were run against a real Profilarr 2.3. The pull was tested against a fake Profilarr.

## Adding Prowlarr

Optional. From 2.0 beta 7 the same server can also work with one Prowlarr: which indexers are up, failing or disabled, how each was used, what was queried and grabbed, and whether each indexer has reached your Sonarr and Radarr. With writes on it can also search across the indexers, run Prowlarr's app sync, health check and definition update, and, after a preview, switch an indexer on or off.

1. **Copy Prowlarr's API key:** in Prowlarr, **Settings → General → Security → API Key**. Prowlarr has one key, with full power; what this server may do with it is limited by the server.
2. **Add two settings** (Part 3, "Changing a value later"): `ARR_MCP_PROWLARR_URL`, Prowlarr as the container sees it (the rules of Part 1, Step 2 apply: `http://192.0.2.8:9696`, never `localhost`), and `ARR_MCP_PROWLARR_API_KEY_FILE` (or `ARR_MCP_PROWLARR_API_KEY`). In the Compose template they are the commented Prowlarr lines.
3. **Restart the container.** The log says `prowlarr reachable` with its version, and the **Connected apps** page shows a tile for it.
4. **Reconnect Claude** (Part 7): a connection made before keeps what it was granted and nothing more. The consent page has a block for Prowlarr with one checkbox, ticked by default ("Search across indexers, run sync and health commands, enable or disable an indexer", `prowlarr:write`): untick it to keep Prowlarr read only. Then start a new chat.

What to know:

- **Six tools are Prowlarr's own:** `list_indexers`, `get_indexer`, `get_indexer_stats`, `list_indexer_apps`, and the writes `search_indexers` and `set_indexer_enabled`. `get_health`, `get_command`, `get_history` and `run_command` take `app: "prowlarr"`, and `get_overview` has a `prowlarr` section.
- **A search goes out to your indexers.** `search_indexers` takes seconds and counts against each indexer's limits, so it needs the write permission and Claude is told to use it only when you ask. Its results have no links, and nothing can be grabbed from them: grabbing stays with Sonarr and Radarr.
- **Switching an indexer off** stops searches on it, and Prowlarr's app sync then takes it out of Sonarr and Radarr. The preview says so.
- **`list_indexer_apps` reads Sonarr's and Radarr's indexer lists** to see whether each Prowlarr indexer arrived there. An app the connection may not read is named as not checked.
- No indexer setting, address, cookie or key is ever shown.

Prowlarr's read tools were run against a real Prowlarr 3.2. The search, the switch and the commands were tested against a fake Prowlarr.

## Part 9. Sessions and revoking

Open `https://arr-mcp.example.net/sessions` (sign in with your passkey). The **Connected apps** page shows (§3.2):

- **A status strip:** the version, each app's link state (**Reachable**, with the app's version, or **Not connected**; one tile per app you set up), whether writes and deleting are on, and the public host.
- **Connected apps:** every client you approved, with **Client** (its site, such as `claude.ai`), **Scope**, **Created**, **Last used** and **Last IP**. **Revoke** ends one; **Revoke all** ends every one. A revoked client must be connected again (Part 7).
- **Passkeys:** each passkey's short **ID**, **Created**, **Last used** and **Synced**. **Remove** deletes one; removing the last one is refused.
- **This browser:** **Sign out** ends this browser's session; **Sign out everywhere** ends every browser's session (connected apps keep working).
- **Add another passkey.**

Claude's access token lasts 15 minutes and is renewed automatically, with no end date while it is used (D3). Revoking deletes both tokens, so it takes effect at Claude's next request.

### When you cannot sign in: `revoke --all` and `passkey reset`

Two emergency commands work on the stored data directly. They need the server **stopped** (the running server keeps its database locked).

- `revoke --all`: ends every connected app and every browser session.
- `passkey reset`: deletes every passkey and browser session. The next normal start prints a new setup code (Part 6). Connected apps are not touched; revoke them on `/sessions` after you enrol again if needed.

**Docker Compose:** stop the server, run the command once in a throw-away container with the same data folder, and start it again:

```
docker compose stop mcp
docker compose run --rm --no-deps mcp passkey reset      # or: mcp revoke --all
docker compose up -d
```

**TrueNAS:** edit the app ([Changing a value later](#changing-a-value-later)). Under `mcp:`, change `restart: unless-stopped` to `restart: "no"` and add `command: ["passkey", "reset"]` (or `["revoke", "--all"]`), click **Update**, read the log, then edit it back (delete the `command` line, restore `restart: unless-stopped`) and start the app. *This method follows from how the image is built (its entrypoint is the binary); not checked on a live system.*

In the log you should see `removed every passkey and signed out every owner session; the next start prints a new setup code` (or `revoked 3 grant(s) and signed out every owner session`). If you see `error: open /data/oauth.db (is the server still running? stop it first): timeout`, the server was still running: stop it and repeat.

## 10. Updating

An update keeps everything (your passkey and connected Claude clients) as long as the data folder mounted at `/data` and the public hostname stay the same. A release that changes the stored data format says so in its notes and migrates the data on its first start; rolling back past such a release is refused with a clear message (`data in /data was written by format N (app vX); this build reads up to M: use that version or newer`) instead of misreading the data.

> **Important:** the passkey is tied to the public hostname. If you change `ARR_MCP_PUBLIC_URL`, stop the server, run `passkey reset` (Part 9), enrol a passkey again with the new setup code, and reconnect Claude to the new address.

### Optional: verify the signature

Every release image is signed by the project's release workflow (`release.yml`, on tags `v*`) with **cosign** (a tool that checks who built an image). On a computer with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) **3 or later** installed (cosign 2 looks for signatures in the old place and reports "no signatures found" even for a genuine image):

```
cosign verify ghcr.io/corytron/arr-remote-mcp@sha256:<digest> \
  --certificate-identity-regexp '^https://github.com/corytron/arr-remote-mcp/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

You should see `Verification for ghcr.io/corytron/arr-remote-mcp@sha256:… --` followed by "The cosign claims were validated" and "The code-signing certificate was verified". An image that fails was not built by the release workflow: do not install it, and report it ([SECURITY.md](../SECURITY.md)).

### Update

1. On the [Releases page](https://github.com/corytron/arr-remote-mcp/releases), note the new version tag and digest, and read the notes for anything to change.
2. Change the image to the new tag **and** digest: in `.env` (`ARR_MCP_VERSION`, `ARR_MCP_DIGEST`) and run `docker compose pull && docker compose up -d`, or edit the TrueNAS app's `image:` line and click **Update**.

You should now see, in the log, `"msg":"listening"` with the new `"version"`. Your passkey and connected apps are kept: they are in the data folder. TrueNAS's own **Update** badge does not apply to this app: the pinned image is changed only by you.

### Coming from sonarr-remote-mcp (a release before 2.0)

The project was called `sonarr-remote-mcp` until 2.0. Only the names changed: the tools, your passkey, your connected Claude clients and the data folder carry over.

1. **Change the image name** from `ghcr.io/corytron/sonarr-remote-mcp` to `ghcr.io/corytron/arr-remote-mcp`, with the new tag and digest. The old image name gets no new versions.
2. **Keep your settings as they are, or rename them.** Every `SONARR_MCP_...` setting is still read, as `ARR_MCP_...` with the same ending (`SONARR_MCP_SONARR_URL` is now `ARR_MCP_SONARR_URL`). For each old name still in use, the log has one line at start: `"level":"WARN"` with `SONARR_MCP_... is the old name of ARR_MCP_...`. When both names are set and the new one is not empty, the new one is used.
   - **Docker Compose, the short way:** keep your `compose.yaml` and `.env`. In the `image:` line of `compose.yaml`, change `sonarr-remote-mcp` to `arr-remote-mcp`. In `.env`, set the new version and digest. Then `docker compose pull && docker compose up -d`.
   - **Docker Compose, with the new `compose.yaml`:** the new file names its project `arr-remote-mcp`, so Compose treats it as a second server. Stop the old one first, or the new one cannot take port 8921 or open the data folder: `docker compose down` with the old file (or `docker compose -p sonarr-remote-mcp down`). Then take the new `compose.yaml`, rename the variables in `.env` (`sed -i 's/^SONARR_MCP_/ARR_MCP_/' .env`), set the new version and digest, and `docker compose up -d`. The network is now `arr-remote-mcp_mcp`: if a `cloudflared` from another Compose project joined the old network by name, change that name there.
   - **TrueNAS:** edit the app's `image:` line and click **Update**. The app keeps the name you gave it: where this guide says the `arr-remote-mcp` row, that is yours.
3. **Keep the public address.** The passkey is tied to it, and Claude stores the connector by its URL.
4. **Verify the signature** with the new repository name in `--certificate-identity-regexp`, as shown above. An image of 1.0 is verified with the old name.

In claude.ai the connector keeps the name you gave it. The page you sign in on now reads "Arr Remote MCP", and so does the passkey prompt for a passkey enrolled from now on.

To roll back, put the old image name, tag and digest back. If you renamed the settings, put the old names back too, because a 1.0 release reads only `SONARR_MCP_...` (`sed -i 's/^ARR_MCP_/SONARR_MCP_/' .env`, with your old `compose.yaml`). The data format did not change, so a 1.0 release reads the data again.

### Roll back

Put back the previous tag and digest (keep a note of them before you update). Release notes say when a version changes stored data in a way an older version cannot read.

## 11. Uninstalling

1. **Claude:** in claude.ai, **Customize > Connectors**, open the Sonarr connector and remove it.
2. **The server:** `docker compose down` (add `--rmi all` to remove the image), or on TrueNAS **Apps > Installed**, stop it and **Delete**.
3. **The data folder:** delete it (on TrueNAS, the dataset). This erases the passkeys and connections.
4. **The edge:** Path A: delete the `cloudflared` service or app (if nothing else uses it), the tunnel in **Networking > Tunnels**, the DNS record for `arr-mcp.example.net`, and the WAF rule. Path B: remove the site from the proxy and the DNS record.
5. **Sonarr's API key:** if you want the server's copy dead, generate a new key in Sonarr (**Settings > General > Security**) and update anything else that uses it. Delete the `sonarr_api_key` file.
6. **Your passkey:** in your device's password or passkey manager, delete the passkey for `arr-mcp.example.net`.

## 12. Troubleshooting

Start with the server's log ([Reading the log](#reading-the-log)). If it keeps restarting, the reason is in the last lines before each restart. A start with several configuration mistakes lists them all on consecutive lines after `configuration error:`.

| Where | What you see | What it means and what to do |
|---|---|---|
| Container | It starts and stops by itself, and the log shows nothing | Check the YAML or compose file for two settings on one line or a setting listed twice (the later one wins), and that the image tag exists. |
| Siri, Apple Passwords or an authenticator app | It asks for a "setup key" or offers to add a verification code | Wrong place. The one-time setup code is typed into the server's **Set up your passkey** page only (Part 6). |
| Log, at start | `configuration error: ARR_MCP_PUBLIC_URL is required` | The line is missing or empty. Fill it in (Part 3). |
| Log, at start | `configuration error: no app is configured: set ARR_MCP_SONARR_URL or ARR_MCP_RADARR_URL, with its API key` | The server needs at least one app. Fill in Sonarr's URL and key (Part 3), or Radarr's. |
| Log, at start | `configuration error: ARR_MCP_RADARR_URL is required: Radarr has an API key but no URL` (or the same for Sonarr) | A key was given for an app that has no URL. Add the URL, or remove the key lines. |
| Log, at start | `configuration error: ARR_MCP_PUBLIC_URL must be an https origin without a path` | It must be exactly `https://arr-mcp.example.net`: `https`, no `/mcp`, no trailing path. |
| Log, at start | `configuration error: ARR_MCP_SONARR_URL must be an http(s) URL such as http://192.0.2.8:8989, with no query or credentials` | Use `http://host:port`, optionally with a URL base after it (Part 1, Step 2). |
| Log, at start | `configuration error: ARR_MCP_SONARR_API_KEY or ARR_MCP_SONARR_API_KEY_FILE is required` | The key line is missing or empty. Paste the key from Part 1, Step 1, or point the file variable at a file. |
| Log, at start | `configuration error: the Sonarr API key is empty or contains spaces or control characters (copy it from Sonarr's Settings > General)` | The key has a stray space or newline. Copy it again; with a file, write it with `printf '%s'`. |
| Log, at start | `configuration error: ARR_MCP_SONARR_API_KEY_FILE: …` | The file is missing, unreadable by the container's user, not a regular file, or writable by group or others. |
| Log, WARN | `ARR_MCP_SONARR_API_KEY and ARR_MCP_SONARR_API_KEY_FILE are both set; using the file` | Remove one of them. |
| Log, at start | `configuration error: ARR_MCP_SESSION_KEY_FILE unset, internal key: … permission denied` | The container cannot write to `/data`. Check the data path, its owner and the `user:` line (Part 2). On TrueNAS the dataset needs the **Apps** preset and `user: "568:568"`. |
| Log, at start | `configuration error: ARR_MCP_TRUSTED_PROXY_HEADER requires ARR_MCP_TRUSTED_PROXY_CIDRS` | You set the header but not the address it is believed from. Set both, or neither (Part 5). |
| Log, at start | `configuration error: ARR_MCP_TRUSTED_PROXY_CIDRS: netip.ParsePrefix("192.0.2.1"): no '/'` | Each address needs a size: `192.0.2.1/32`. Separate several with commas. |
| Log, at start | `configuration error: ARR_MCP_LOG_LEVEL must be debug, info, warn or error` | Fix the value; `info` is the default. |
| Log, at start | `configuration error: config: ARR_MCP_ENABLE_WRITES must be true or false, got "…"` (or `…_ENABLE_DELETE`) | Use `true` or `false`. |
| Log, ERROR | `exiting` with `"err":"oauth store: timeout"` | Another copy of the server is using the same data folder. Make sure only one does, then start again. |
| Log, ERROR | `exiting` with `"err":"oauth store: open /data/oauth.db: permission denied"` | As for the `permission denied` row above. |
| Log, WARN | `passkey: no passkey enrolled; a one-time setup code was written to stderr` | Expected until Part 6. The code is on the plain line just before or after it. |
| Log, WARN | `passkey: setup code burned after too many wrong guesses` | Too many wrong codes were tried (perhaps by someone else). Restart for a new code. If you did not cause it, someone is probing your sign-in page. |
| Sign-in page | An error after **Create passkey** | The code was mistyped, already used, or older than 15 minutes, or the device declined to create the passkey. Restart and use the new code. |
| Log, WARN | `passkey: credential enrolled` / `passkey: credential removed` | A passkey was added or removed. Expected after your own changes; if not, check `/sessions` at once. |
| Log, ERROR | `passkey: sign count regression; credential may be cloned, sign-in refused` | A passkey reported a counter lower than before, which can mean it was copied. Sign in with another passkey and remove that one on `/sessions`; if you have no other, use `passkey reset` (Part 9). |
| Log, INFO | `oauth: client rejected` with `"client_id":"https://…"` | A client tried to connect with an identity that is not on the allowlist, or with a callback that does not match. claude.ai and Claude Code are built in; for another MCP client add its client_id address to `ARR_MCP_CLIENT_IDS`. If it was not you, nothing to do: the attempt was refused. |
| Log, WARN | `oauth: refresh token reuse; family revoked` | A renewal token was used twice. That can be a network retry, or a stolen token. The connection was ended for safety: reconnect Claude (Part 7) and look at `/sessions` for anything you do not recognise. |
| Log, WARN | `oauth: authorization code replayed; family revoked` | An approval was presented twice; the connection it created was ended. Reconnect Claude. |
| Log, ERROR | `oauth: …` with a database error | The data folder could not be written: a full disk or a storage problem. |
| Claude's answer | `sonarr_unreachable` | The server cannot reach Sonarr at `ARR_MCP_SONARR_URL`. Remember the URL is resolved inside the container (Part 1, Step 2): `localhost` is wrong. Check Sonarr is running and the port is published, and that the container and Sonarr share a network. |
| Claude's answer | `sonarr_unauthorized` | Sonarr refused the key: it is wrong, or was regenerated. Copy it again from Sonarr (Part 1, Step 1) and update the server (Part 3). |
| Claude's answer | `radarr_unreachable`, `radarr_unauthorized`, `radarr_error` | The same three, for Radarr: check `ARR_MCP_RADARR_URL` and Radarr's key. |
| Claude's answer | `bazarr_unreachable`, `bazarr_unauthorized`, `bazarr_error` | The same three, for Bazarr: check `ARR_MCP_BAZARR_URL` and Bazarr's key. |
| Claude's answer | `profilarr_unreachable`, `profilarr_unauthorized`, `profilarr_error` | The same three, for Profilarr: check `ARR_MCP_PROFILARR_URL` and the key. `profilarr_error` with "unsupported version" means a Profilarr 1.x; a key that lacks an area (Part "Adding Profilarr", step 1) also gives `profilarr_error`. |
| Claude's answer | `prowlarr_unreachable`, `prowlarr_unauthorized`, `prowlarr_error` | The same three, for Prowlarr: check `ARR_MCP_PROWLARR_URL` and Prowlarr's key. |
| Claude's answer | `insufficient_scope`, "This connection was not granted radarr:read" | Claude was connected before Radarr was added, or Radarr was not approved. Disconnect and reconnect the connector in Claude and approve Radarr on the consent page ([Adding Radarr](#adding-radarr)). |
| Claude's answer | `sonarr_error` or `sonarr_rejected` | Sonarr answered with an error, or refused what was asked (for example, a series that is already added). The message carries Sonarr's reason. |
| Claude's answer | `not_found` or `invalid_input` | The id, `download_id`, name or a value does not exist or does not fit. The message says which; ask Claude to list it again. |
| Claude's answer | `insufficient_scope` | The connection lacks the permission the tool needs. Disconnect and reconnect the connector and tick the box (Part 7). |
| Claude's answer | `busy` | Another write on the same series or download is still running (up to 30 minutes at most). Wait and try again; `get_command` shows it. |
| Claude's answer | `already_added`, `choose_profile` or `choose_root_folder` | The series is in the library already; or Sonarr has several profiles or root folders and you must say which. The message lists the choices. |
| Claude's answer | `nothing_to_import` | On a manual import confirm, no file was importable. Ask Claude to preview again and explain what is left. |
| Claude | `delete_series` is not offered | Deleting is off. Set `ARR_MCP_ENABLE_DELETE` to `true`, restart, and reconnect with the box ticked (Part 8). |
| Claude | `add_series`, `run_command` and `manual_import` are not offered | Writes are off. Set `ARR_MCP_ENABLE_WRITES` to `true` and restart. |
| Claude | A new tool or a changed one does not show up | claude.ai keeps a connector's tool list. Start a new chat. |
| claude.ai | "Couldn't connect" or a timeout when adding the connector | Claude's servers cannot reach the API paths: the edge is down, or the allow rule does not match Anthropic's current addresses. Check the [IP addresses page](https://platform.claude.com/docs/en/api/ip-addresses) for changes (D15) and the edge checks in Part 5. |
| Browser | `502`, `521` or "Bad gateway" at `arr-mcp.example.net` | The edge cannot reach the server: check it is running, the `ports` line uses the address the edge reaches, and the edge points at port 8921. |
| Browser | `403` on `/mcp` or `/.well-known/…` | Expected from anywhere but Anthropic's addresses: the edge rule works. |
| Log, WARN | `DEV INSECURE OWNER: …` | A development flag is set. It must never appear on your server: remove any `--dev-insecure-owner`. |

## 13. Things that look wrong but are not

- **`/healthz` returns `{"status":"ok"}` while Claude says `sonarr_unreachable`.** Health means "the server is running", not "Sonarr is reachable", so a Sonarr problem never makes the container restart over and over. Sonarr's link state is on `/sessions`.
- **Opening `https://arr-mcp.example.net/mcp` in a browser is refused.** Only Claude's servers may call it (Part 5), and even they need a token.
- **A season pack is one queue item.** It lists its episode numbers rather than one row per episode.
- **A confirmed `manual_import` returns `state: running`.** The import is still going in Sonarr after the 80-second wait; `get_command` reads it later.
- **A library search with no series is refused by Claude.** It hits every indexer, so Claude runs one only when you ask.
- **A new setup code appears after every restart until you enrol.** Each start issues a fresh code; the old one stops working.
- **The container's environment shows the API key in the TrueNAS edit screen.** TrueNAS keeps app settings in its configuration, visible to administrators only. Use the file form on Docker Compose.

## 14. Limits

- **One owner, and one of each app.** No multiple users and no several instances of an app.
- **Sonarr, Radarr, Prowlarr, Bazarr and Profilarr.** No Lidarr or Readarr.
- **Prowlarr: it can read indexers, search them and switch one on or off, nothing else.** It cannot add, edit or delete an indexer, an app or a download client, and it never shows or changes a settings value. Nothing is grabbed through Prowlarr.
- **Profilarr: it can read the state and pull a database, nothing else.** It cannot link, change or delete a database, edit a profile or custom format, push to Sonarr or Radarr, or touch backups.
- **Bazarr: no upload, delete, sync or translation of a subtitle, no manual pick among candidates, and none of Bazarr's settings.**
- **No Sonarr settings.** It cannot edit series, quality profiles, indexers, download clients, import lists or Sonarr's UI settings, rename or move files, or run Sonarr updates or backups. Adding a series, running allowlisted commands, importing a stuck download and (when on) deleting a series are the only changes.
- **Deleting is one series, one movie or one file at a time.** There is no bulk delete, and a deleted file is not blocklisted or searched for again by the delete itself.
- **Sonarr v4 and v5 through `/api/v3`.** Sonarr v3 is untested.
- **The Sonarr API key is full access** and is held by an internet-facing container (see "What Claude can and cannot do").
- **The edge allow list is only as current as you keep it** (D15). If Anthropic adds addresses, Claude fails until you update the rule.
- **Anyone on your network can reach port 8921 on the host.** The API still needs a token and the owner pages a passkey, but if you want to keep the port off your LAN, bind it to a VPN address (Path B) or to loopback with a tunnel on the same host.
- **No change feed in this release** (O1): a scheduled task asks for the current state each time.
- **Not tried:** Path A as a whole, the TrueNAS paths marked in this guide, Traefik and nginx, and the write tools against a real Sonarr.

## Glossary

- **API key:** a long secret string a program uses instead of a password to log in to Sonarr.
- **Apps preset:** a TrueNAS dataset setting that lets the built-in `apps` user (568) write to the dataset.
- **CIDR:** an address range written as address/size, such as `192.0.2.1/32` (one address) or `160.79.104.0/21` (2,048 addresses).
- **Cloudflare Tunnel / cloudflared:** Cloudflare's service that reaches your server through an outbound connection from the `cloudflared` program, so no port is opened at home.
- **Connector (custom connector):** claude.ai's name for a remote MCP server you add yourself.
- **cosign:** a tool that checks a container image's signature.
- **Digest:** the `sha256:…` fingerprint of one exact container image.
- **Download ID:** the id a download client gives a download; `list_stuck_imports` shows it and `get_import_candidates` and `manual_import` take it.
- **Edge:** whatever gives the server its public HTTPS address: Cloudflare, a reverse proxy, or both.
- **Manual import:** Sonarr's way of importing a downloaded file by hand, choosing the series, season and episodes, when it will not do it by itself.
- **MCP (Model Context Protocol):** the standard by which an assistant calls tools on another system.
- **OAuth:** the standard by which you let an app (Claude) use a service on your behalf without giving it your login; you approve once, and it gets tokens.
- **Passkey:** a login stored on your device and unlocked by fingerprint, face, PIN or a security key touch; tied to one site name, so it cannot be phished to another. Not the same as the one-time setup code.
- **Recycle bin:** a Sonarr setting (Media Management) that moves deleted files to a folder instead of erasing them.
- **Rejection:** Sonarr's reason for not importing a file as it is, such as a sample, an unknown series or "not an upgrade".
- **Reverse proxy:** a web server that holds the certificate and forwards requests to an app behind it.
- **Scope:** a permission Claude is granted: `sonarr:read`, `sonarr:write` or `sonarr:delete`.
- **Setup code:** the one-time, 15-minute code in the log that allows the first passkey.
- **Token:** a random string Claude presents on each request; access tokens last 15 minutes and are renewed with a refresh token.
- **WAF (web application firewall):** rules at the edge that block requests, here by path and address.
