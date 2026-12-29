# clawctl-hub Docker deploy

For the recommended local-admin + public HTTPS path, use the standalone [Autopilot Docker+Caddy pack](../../docs/AUTOPILOT.md). The existing instructions below describe the advanced Tailscale pack.

> **Any small Linux VPS / Docker host works** — not Oracle Cloud specific.  
> **Do not host the Hub on a build/CI machine** (that is a build environment, not a fleet console).

---

## Short version

### Locked architecture

- Keep **clawctl-hub (Go + SQLite)** — do **not** rewrite to Vercel/Workers.
- Docker Compose + volume `clawctl-data` for SQLite/state. `hub-data-init` sets that volume to uid **65532** (distroless nonroot) and mode **0700** before Hub starts, and seeds agent bundles and policy helpers on first use.
- **Operator auth = Tailscale app capabilities** (join a free tailnet; see [docs/OPERATOR-AUTH.md](../../docs/OPERATOR-AUTH.md)).
- Optional **Cloudflare Tunnel** for experimental agent ingress only — Hub does **not** trust `X-Forwarded-*` for operator identity; operator UI stays on the Tailscale IP.
- Storage split: SQLite = state and digests; optional R2/S3 = large blobs when configured; GitHub = code only.
- **Not Oracle-only.** Any small Linux VM / Docker host works. See [Where to run it (cost and fit)](../../docs/DEPLOY-OSS.md#where-to-run-it-cost-and-fit).
- **Do not host the Hub on a build/CI machine.**

### Hard constraint

`CLAWCTL_LISTEN` must be this host’s literal Tailscale `IP:port`. Hub has no production default port. `8787` is the conventional example. The grant `dst` port, `CLAWCTL_PUBLIC_URL`, agent `--hub`, and any tunnel origin must use that same port. Compose uses `network_mode: host` and mounts `/var/run/tailscale/tailscaled.sock`.

### Sizing and fresh VM setup

- **VM size**: At least 1 GB RAM free for the Hub (2 GB RAM VM recommended; building the image on a 1 GB VM can run out of memory — use the GHCR image via `docker-compose.ghcr.yml` from [docs/RELEASE.md](../../docs/RELEASE.md) instead, if published).
- **Fresh VM**: Install Docker Engine from Docker's official apt repo and Tailscale with its official script. Join with `sudo tailscale up` (or a tagged auth key via `--auth-key=file:PATH`). Close public SSH at the provider firewall, use Tailscale SSH, enable `unattended-upgrades`, and keep the VM single-purpose. Full instructions: [Fresh VM setup (Docker path)](../../docs/DEPLOY-OSS.md#fresh-vm-setup-docker-path).

### Steps

1. Join Tailscale on the VPS; note `tailscale ip -4`.
2. Save grants (`-view` / `-operate` / `-admin`) for that destination. See [docs/OPERATOR-AUTH.md#quick-start-english](../../docs/OPERATOR-AUTH.md#quick-start-english).
3. `cp ops/docker/hub.env.example ops/docker/hub.env` and set `CLAWCTL_LISTEN` + `CLAWCTL_OPERATOR_CAPABILITY_PREFIX`.  
   **Version note**: Env files are not shell-expanded, so `CLAWCTL_VERSION=$(git rev-parse --short HEAD)` inside `hub.env` is taken literally. Put the value printed by `git rev-parse --short HEAD` into `hub.env` (e.g. `CLAWCTL_VERSION=d217deb`), or `export CLAWCTL_VERSION="$(git rev-parse --short HEAD)"` in the shell before compose. Default `dev` or reusing a version never refreshes agent bundles or policy helpers in the volume. Always pass the git short SHA for real deploys.
4. `docker compose -f ops/docker/docker-compose.yml --env-file ops/docker/hub.env up -d --build`  
   Build arg `CLAWCTL_VERSION` (default `dev`) is `main.version`. Hub requires both Linux bundles at `/var/lib/clawctl/agent-bootstrap/<that version>/`. The [image seed](../../docs/DEPLOY-OSS.md#volume-owner-and-agent-bundles) contains agent bundles and separate policy helpers for Linux, macOS and Windows (amd64 and arm64), plus `SHA256SUMS`. The initializer copies them into the volume when that directory is absent. It does not replace an existing release.
5. **First login**: Open `http://<CLAWCTL_LISTEN>/` from an authorized tailnet browser. Verify operator identity in the top bar. See [OPERATOR-AUTH quick start](../../docs/OPERATOR-AUTH.md#quick-start-english).
6. **Enroll**: create ticket in UI → install agent on the machine → outbound check-in. To move existing agents to this Hub, see [docs/MOVE-AGENTS.md](../../docs/MOVE-AGENTS.md).
7. Optional tunnel — extra compose file, not `--profile tunnel`. Compose v5 interpolates profile-disabled services, so the token must not live in `docker-compose.yml`.  
   `docker compose -f ops/docker/docker-compose.yml -f ops/docker/docker-compose.tunnel.yml --env-file ops/docker/hub.env up -d`  
   With no `CLOUDFLARE_TUNNEL_TOKEN`, that command fails at interpolation. Agent experiments only.

### Agent installer retention

Set `CLAWCTL_KEEP_AGENT_BUNDLES` in `hub.env` or `autopilot.env` to a whole
number from 0 to 50 (default `2`). When `hub-data-init` copies a missing
version into the volume, it keeps that version and the specified number of
other versions, newest installation first. At `0` it keeps only the image's
version. A restart with that version present skips cleanup. A rolled-back
image restores its own bundles if they were removed. An invalid count skips
cleanup and prints a warning. Startup continues.

### Backups

The Docker pack has no continuous replication (Litestream is only in the Fly image today; see [docs/DEPLOY-FLY.md](../../docs/DEPLOY-FLY.md)). Stop the container and tar `clawctl-data`, and copy the archive off-host. Test each archive: extract it into a scratch directory on another machine and run `sqlite3 clawctl.sqlite 'PRAGMA integrity_check;'` (expect `ok`). The built-in `clawctl-hub restore-drill` checks only the standalone SQLite backups the Hub writes itself.

Smoke / fallback: `./ops/docker/smoke-build.sh` (falls back to `make hub` if Docker is missing).

See [docs/DEPLOY-OSS.md](../../docs/DEPLOY-OSS.md) for the full open-source deploy guide. Fly.io, the hosted example, is `docs/DEPLOY-FLY.md`. Cloudflare Containers is not implemented (it would need tsnet, Litestream, and a Durable Object keep-alive).

---

## Detailed version

### Architecture (locked)

| Layer | Approach |
|---|---|
| Hub | Keep Go + SQLite (`clawctl-hub`); **do not** rewrite it for Vercel / Workers |
| Runtime | Docker Compose + persistent volume `clawctl-data` |
| Operator identity | **Tailscale grants app capability** (see `docs/OPERATOR-AUTH.md`) |
| Public ingress | Optional Cloudflare Tunnel (for now only fit for **agent experiments**; the operator UI still goes through the Tailscale IP) |
| Object storage | SQLite = state and digests; large files go to object storage only when `R2_*` or `S3_*` is set, otherwise local artifacts are used. GitHub = code |

### Hard constraint

The Hub's `--listen` / `CLAWCTL_LISTEN` **must be this host's literal Tailscale IP:port** (for example `100.64.0.12:8787`).  
The Hub has **no** production default port. The `--listen` flag default `127.0.0.1:8770` is rejected. `8787` is only the conventional example. The grant `dst`, `CLAWCTL_PUBLIC_URL`, agent `--hub` and the tunnel origin must use the same port as `CLAWCTL_LISTEN`.  
`0.0.0.0`, `127.0.0.1`, LAN or public IPs, and hostnames are all rejected before the DB opens.  
That is why compose uses **`network_mode: host`** and mounts `tailscaled.sock`.

The Hub **does not trust** `X-Forwarded-*` or `Forwarded` for operator identity.

### Sizing and fresh VM setup

- **VM size**: The Hub needs at least 1 GB of free RAM. A 2 GB RAM VM is recommended, because building the image locally on a 1 GB VM can run out of memory (OOM). If the image is published, run the prebuilt GHCR image with `docker-compose.ghcr.yml` from `docs/RELEASE.md` instead.
- **Fresh VM**: Install Docker Engine from Docker's official apt repo, and install Tailscale with Tailscale's official script. Join the tailnet with `sudo tailscale up` (or with `--auth-key=file:PATH`, which reads a 0600 key file). Close public SSH at the cloud firewall, use Tailscale SSH, enable `unattended-upgrades`, and keep the VM single-purpose. Details: [Fresh VM setup (Docker path)](../../docs/DEPLOY-OSS.md#fresh-vm-setup-docker-path).

### Steps (any VPS)

1. **Join a free Tailscale tailnet** (install `tailscaled` on the host and note `tailscale ip -4`).
2. Write three app capability grants (`…-view` / `…-operate` / `…-admin`) into the Tailscale ACL, with `dst` pointing at that IP and the same port as `CLAWCTL_LISTEN` (`tcp:8787` is only the example). Details: [docs/OPERATOR-AUTH.md#quick-start-english](../../docs/OPERATOR-AUTH.md#quick-start-english).
3. Copy the env file and fill in the values:
   ```bash
   cp ops/docker/hub.env.example ops/docker/hub.env
   # CLAWCTL_LISTEN=$(tailscale ip -4):<port>   # 8787 is only the conventional example, not a Hub default
   # CLAWCTL_OPERATOR_CAPABILITY_PREFIX=example.com/cap/clawctl
   # CLAWCTL_VERSION=d217deb                  # hub.env is not shell-expanded; put the literal output of git rev-parse --short HEAD here, or run export CLAWCTL_VERSION="$(git rev-parse --short HEAD)" in the shell
   ```
4. **Build and start** (from the repo root). `hub-data-init` first sets the volume `clawctl-data` to uid **65532** and mode **0700**, and on first start seeds the agent bundles and policy helpers into `/var/lib/clawctl/agent-bootstrap/<version>/`. Only then does the Hub start:
   ```bash
   docker compose -f ops/docker/docker-compose.yml --env-file ops/docker/hub.env up -d --build
   ```
   The version comes from build arg `CLAWCTL_VERSION` (default `dev`), which is written both into the Hub's `main.version` and into the bundle directory name. At startup the Hub loads the bundles and policy helpers from `<db directory>/agent-bootstrap/<version>`; no other path can be set. Reusing the same version name does not overwrite the files already in the volume.
5. **First login**: From an **authorized tailnet device**, open `http://<CLAWCTL_LISTEN>/` and check that the top bar shows your login and capability.
6. **Enroll the first device**: open an enrollment ticket in the UI → run the agent installer on the target device → the agent checks in outbound. To move existing endpoints to this Hub, see [docs/MOVE-AGENTS.md](../../docs/MOVE-AGENTS.md).
7. (Optional) Cloudflare Tunnel. Do not use `--profile tunnel`: Compose v5 interpolates services whose profile is off, so a token in the main file would make every command fail. Put the token only in the overlay:
   ```bash
   # Set CLOUDFLARE_TUNNEL_TOKEN in hub.env and point the tunnel origin at http://<CLAWCTL_LISTEN>
   docker compose -f ops/docker/docker-compose.yml \
     -f ops/docker/docker-compose.tunnel.yml \
     --env-file ops/docker/hub.env up -d
   ```
   Without the token, this command fails at interpolation. The public hostname **cannot** serve the operator UI; agent experiments only.

### Backups

The Docker pack has no continuous replication yet (Litestream continuous backup is built only into the Fly image today; see `docs/DEPLOY-FLY.md`). Stop the container, archive `clawctl-data` with tar, and copy the archive off the host. Test each archive: extract it into a scratch directory on another machine and run `sqlite3 clawctl.sqlite 'PRAGMA integrity_check;'` (expect `ok`). The built-in `clawctl-hub restore-drill` checks only the standalone SQLite backups that the Hub writes itself.

### Without Docker

```bash
./ops/docker/smoke-build.sh   # falls back to make hub
# or keep the existing path: make hub && ./ops/install-hub.sh --listen … --operator-capability-prefix …
```

Full guide: `docs/DEPLOY-OSS.md`. Hosted example: `docs/DEPLOY-FLY.md` (Fly.io). Cloudflare Containers is not implemented yet.

The Autopilot pack uses a fixed bridge subnet as Hub trusted proxies and publishes no Hub port. Caddy v2.5+ appends the real client to `X-Forwarded-For` and ignores client-sent forwarded headers unless Caddy itself has `trusted_proxies` configured. See [Caddy documentation](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy).
