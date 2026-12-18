# Deploying arr-remote-mcp

The install guide is [docs/install.md](../docs/install.md). `compose.yaml` and `.env.example` here are the templates for **Docker Compose on any host**; the guide also has a ready-to-paste YAML for TrueNAS SCALE ("Install via YAML"). All values are placeholders.

## Docker Compose in short

1. Copy `.env.example` to `.env` and fill it in: the version tag and digest from the [Releases](https://github.com/corytron/arr-remote-mcp/releases) page, the public URL, the address to bind port 8921 on, Sonarr's URL as the container sees it, and the data path.
2. Put Sonarr's API key (Sonarr web UI, **Settings > General > Security > API Key**) in a file that holds only the key, and point `ARR_MCP_API_KEY_PATH` at it:

   ```sh
   umask 077; printf '%s' 'PASTE-THE-KEY-HERE' > sonarr_api_key
   chmod 644 sonarr_api_key   # the container's user must be able to read it
   ```

   The key is never printed by the server and the file stays out of git. To use an environment value instead, see the comments in `compose.yaml`.
3. Make the data folder writable by the container's user (default `65532:65532`): `mkdir -p data && sudo chown 65532:65532 data`.
4. Verify the image signature ([install guide, Updating](../docs/install.md#10-updating)), then `docker compose up -d` and `docker compose logs mcp`.

## How the container reaches Sonarr

`ARR_MCP_SONARR_URL` is resolved **inside** the container, so `localhost` is the container itself. Pick one:

- **Sonarr's LAN address and port**, for example `http://192.0.2.8:8989`: works when Sonarr publishes its port on the host.
- **The Docker host from the container**: add `extra_hosts: ["host.docker.internal:host-gateway"]` to the service and use `http://host.docker.internal:8989`.
- **Sonarr's container name**, when both are on one Docker network: add Sonarr's network to the service (`networks: [mcp, sonarr_default]`, with `sonarr_default` declared `external: true`) and use `http://sonarr:8989`.

If Sonarr has a URL base (Settings > General > Host), add it: `http://192.0.2.8:8989/sonarr`.

## Adding Radarr

Optional. Put Radarr's API key in its own file (`radarr_api_key`, as in step 2), uncomment the Radarr lines in `compose.yaml` and `.env`, and set `ARR_MCP_RADARR_URL` by the same rules as Sonarr's (Radarr's default port is 7878). After the restart, reconnect Claude so that it can approve Radarr: [install guide, Adding Radarr](../docs/install.md#adding-radarr).

## Adding Bazarr

Optional, and done the same way: Bazarr's API key in its own file (`bazarr_api_key`), the Bazarr lines in `compose.yaml` and `.env`, and `ARR_MCP_BAZARR_URL` (Bazarr's default port is 6767). After the restart, reconnect Claude: [install guide, Adding Bazarr](../docs/install.md#adding-bazarr).

## Adding Profilarr

Optional, and done the same way: a key made for this server in its own file (`profilarr_api_key`), the Profilarr lines in `compose.yaml` and `.env`, and `ARR_MCP_PROFILARR_URL` (Profilarr's default port is 6868). Which areas the key needs, and the reconnect: [install guide, Adding Profilarr](../docs/install.md#adding-profilarr).

## Adding Prowlarr

Optional, and done the same way: Prowlarr's API key in its own file (`prowlarr_api_key`), the Prowlarr lines in `compose.yaml` and `.env`, and `ARR_MCP_PROWLARR_URL` (Prowlarr's default port is 9696). What it adds, and the reconnect: [install guide, Adding Prowlarr](../docs/install.md#adding-prowlarr).

## Hardening that is already on

Read-only root filesystem, a tmpfs `/tmp`, non-root user, `cap_drop: ALL`, `no-new-privileges`, a 128 MiB memory limit, 100 processes, half a CPU, a 15 s stop grace and the binary's own `healthcheck`. The published port is bound to one address, never `0.0.0.0`: put an HTTPS edge in front (install guide, Part 5), and do not forward the port on your router.
