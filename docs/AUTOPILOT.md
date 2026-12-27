# Autopilot: local admin, public HTTPS, keyed installer

The recommended OSS path is an Intune Autopilot-like flow: **register a device → download its keyed package → install → check in over HTTPS**. You run the Hub on Linux; endpoints need no tailnet membership or inbound control ports. This is the project's enrollment workflow, not Microsoft's Windows Autopilot service. Keyed packages cover Linux and macOS on amd64 and arm64. The ticket page offers the macOS packages when the Hub has the darwin agent bundles: the Docker, Fly and Oracle Cloud images include them, and a source build adds them with `make agent-bundles-darwin`.

```text
Operator browser -- HTTPS / session cookie --+
                                             v
Internet :80/:443 --> Caddy (TLS) --> hub:8787 --> SQLite + artifacts
                                             ^
Linux installer -- one-time enroll token -----+
Linux agent ----- HTTPS / machine bearer -----+
Browser terminal ===== WSS via Hub ===== agent outbound link
```

| Plane | Authentication |
|---|---|
| Operator Web UI | Local admin account, then a session cookie |
| Agent enrollment | One-time enrollment token exchanged for a long-lived per-machine bearer |
| Agent check-in / work | Machine bearer; it cannot authorize operator requests |
| Terminal | Operator session for the browser WSS connection; machine bearer for the agent's outbound link |
| Independent verifier | Separate verifier bearer; never a machine or operator credential |

## Try it on one machine

Run the Hub and one agent on the same Linux machine, with no domain, TLS, Docker, systemd or Tailscale. Agents accept plain HTTP only at `http://127.0.0.1:<port>` or `http://[::1]:<port>`, so this Hub enrolls only the machine it runs on.

To start from a [GitHub release](https://github.com/TED-H-com/AI-Intune/releases) without Go, set `V` to the release tag. These commands download the Hub, the two Linux agent bundles and the tag's source, then start the Hub. Verify the three archives as in [Verifying downloads](RELEASE.md#verifying-downloads) before you run `clawctl-hub`.

```bash
V=v1.2.3
base="https://github.com/TED-H-com/AI-Intune/releases/download/$V"
mkdir clawctl-release && cd clawctl-release
for a in clawctl-hub-linux-amd64 clawctl-agent-bootstrap-linux-amd64 clawctl-agent-bootstrap-linux-arm64; do
  curl -fsSLO "$base/$a.tar.gz"
done
tar -xzf clawctl-hub-linux-amd64.tar.gz clawctl-hub
curl -fsSL "https://github.com/TED-H-com/AI-Intune/archive/refs/tags/$V.tar.gz" | tar -xz
install -d -m 700 "$HOME/clawctl-trial"
bash "AI-Intune-${V#v}/ops/publish-agent-bundles.sh" --version "$V" --source-dir . --state-dir "$HOME/clawctl-trial"
CLAWCTL_AUTH_MODE=local CLAWCTL_LISTEN=127.0.0.1:8787 CLAWCTL_PUBLIC_URL=http://127.0.0.1:8787 \
  ./clawctl-hub --db "$HOME/clawctl-trial/clawctl.sqlite"
```

To build from source instead, run these commands from the repository root, with Go and make installed:

```bash
make hub agent-bundles VERSION=trial
install -d -m 700 "$HOME/clawctl-trial"
bash ops/publish-agent-bundles.sh --version trial --source-dir build --state-dir "$HOME/clawctl-trial"
CLAWCTL_AUTH_MODE=local CLAWCTL_LISTEN=127.0.0.1:8787 CLAWCTL_PUBLIC_URL=http://127.0.0.1:8787 \
  ./build/clawctl-hub --db "$HOME/clawctl-trial/clawctl.sqlite"
```

If another program uses port 8787, choose a free port and use it in `CLAWCTL_LISTEN`, `CLAWCTL_PUBLIC_URL` and the addresses below.

Leave the Hub running. Open `http://127.0.0.1:8787/setup` and enter the value of `CLAWCTL_SETUP_CODE` used at startup. If you left it unset, use the generated code in the current Hub log. Create the admin and confirm TOTP as in step 3 below. Register this machine at `http://127.0.0.1:8787/machines/enrollment` and download its keyed Linux installer from the ticket page. In a second terminal, with the archive name your browser saved:

```bash
mkdir -m 700 "$HOME/clawctl-trial/agent"
tar xzf ~/Downloads/clawctl-agent-MACHINE-linux-amd64.tar.gz -C "$HOME/clawctl-trial/agent"
cd "$HOME/clawctl-trial/agent"
./clawctl-agent enroll --hub "$(cat hub-url)" --token-file enroll-token
./clawctl-agent --console
```

In a third terminal, `"$HOME/clawctl-trial/agent/clawctl-agent" verify` prints `Hub ready` after the first check-in. `http://127.0.0.1:8787/machines` then lists the machine with a check-in from a few seconds ago. When its status is not **Online**, the reason follows the status, for example low disk space.

To see the Agent run a job and report what it verified, without installing software, open the machine page. Under **Diagnostics**, enter a reason, select **Preview diagnostic job**, and confirm with the machine name. The job page opens. Reload it after the Agent's next poll, usually within a minute, to see **Succeeded** and the Agent's verification evidence. To install the AI CLIs, follow [Default AI CLIs profile](APP-CATALOG.md#default-ai-clis-profile).

To run the agent as a service instead, run `./install-agent.sh` from the same directory as the non-root account that runs the agent. This account needs sudo. From a root shell, use `./install-agent.sh --user NAME` for an existing non-root account. Both paths need systemd and skip Tailscale for a `127.0.0.1` Hub. To enroll other machines, give the Hub an HTTPS name with quick start A or B.

## Join a Linux machine over HTTPS

Use a Hub with a trusted HTTPS URL and published Linux bundles. The join command supports Debian 13, Ubuntu 22.04, 24.04 and 26.04, and Oracle Linux 9 on amd64 and arm64. Boot with systemd and have Bash, curl and CA certificates available. Choose an existing non-root account with a writable home.

From the agent account with sudo access, run the command shown at `/machines/join`.

```sh
curl -fsSL https://hub.example.com/join.sh | sudo bash
```

From a root shell, replace `sample-agent` with the account name. Root uses `runuser` from util-linux and needs no sudo package.

```sh
curl -fsSL https://hub.example.com/join.sh | bash -s -- --user sample-agent
```

Before requesting a code, the script uses apt or dnf to install missing packages, prepares the account directories and subordinate IDs, enables linger, verifies rootless Podman and starts OpenSSH. These changes remain if the request expires or is rejected. If a prerequisite fails, follow the package or service instruction and retry.

If the Hub does not answer the start request, the command reports `No join code was received.` and exits with status 1. Check that this machine can reach the displayed Hub URL, then run the join command again.

Once a code appears, keep the command running through a short Hub outage. It retries until the code expires. As an administrator, match the displayed code at `/machines/join`, check that the installer contacted the Hub within 30 seconds, choose a name, select **Monitor only** or **Managed** and approve. After a Hub restart, reload the page in a few seconds. If the installer still has not asked, rerun the command and approve the new code. Each approval creates a registration that counts toward the device total until retired.

The join and ticket forms show how many UTF-8 bytes the device name uses. Use 1–256 bytes without leading or trailing spaces. If the counter exceeds 256, shorten the name before approving or previewing the ticket. If the console asks you to choose a mode, return to the form and select **Monitor only** or **Managed** before trying again.

If the command reports `Joined as <name>. The fleet applier did not start`, the agent is enrolled but approved changes are not applied on this machine. Run `systemctl status clawctl-fleet-apply.path clawctl-fleet-apply.timer`, correct the problem, then run the join command again.

Confirm a fresh check-in at `/readiness`. For the same account and Hub, a repeat join keeps the existing registration and requests no code.

- An active system service or legacy user service stays running.
- If the installed system service is inactive, the command enables and restarts it, then waits up to two minutes for Hub readiness. If that fails, check `systemctl status clawctl-agent.service`.
- If the system unit is missing and the legacy user service is inactive or absent, retire the device in the Hub, remove the indicated `agent.json` file, then run the join command again.
- If the fleet applier path unit is installed, the command starts any stopped applier timer or path unit. On success, `Already joined` includes `The fleet applier was started.` if either needed starting. If a unit stays inactive, the command exits with status 1 and prints `<unit> did not start. Check: systemctl status <unit>`.

If the system bus is unavailable, check `systemctl status dbus.socket systemd-logind.service` before retrying. To move to a different Hub, follow [Move agents](MOVE-AGENTS.md). See the [new host runbook](runbooks/NEW-HOST.md) for package requirements and diagnostics.

### Join command results

For Linux, use the exit status of `join.sh` (the Bash command in the pipeline).

| Status | Result |
| --- | --- |
| 0 | Joined or already joined. Check `/readiness`. |
| 1 | Failures include an unanswered start request, a Hub address refused by the installer, and a fleet applier that did not start after enrollment or on retry. Follow the final instruction. |
| 2 | Invalid arguments or a Hub address refused by `join.sh` itself. Check the command and the public HTTPS URL. |
| 3 | The Hub rejected the request. Run the command again to request approval. |
| 4 | The join code expired. Run the command again for a new code. |
| 5 | The Hub did not answer before the code expired. Check connectivity and run the command again. |
| 130 / 143 | Interrupted by SIGINT / SIGTERM. Run the command again. |

On Windows, `irm https://hub.example.com/join.ps1 | iex` runs in the current PowerShell session. There is no separate process status. `join.ps1` contains no `exit` statement. It returns normally on success and raises a terminating error with one final message on failure.

If Windows enrollment succeeds and the Hub has yet to confirm the first report, the agent, its configuration and its scheduled task stay in place. Check `/readiness`. A repeat join to the same Hub starts a stopped agent through its registered task. If the task is missing or the user belongs to another Hub, retire the device in the original Hub, remove the file named by the command, then run the command again. See [Windows recovery](WINDOWS-AGENT-VALIDATION.md#upgrade-and-recovery).

## Quick start A: Docker + Caddy

Use a Linux server with Docker Engine and the Compose plugin, a domain you control, and this repository checked out. See [fresh VM Docker setup](DEPLOY-OSS.md#fresh-vm-setup-docker-path) for host prerequisites; Tailscale is unnecessary for this pack.

1. Point a DNS **A record** such as `hub.example.com` to the server's public IPv4 address. Open inbound TCP **80 and 443** in the cloud firewall and host firewall. Any AAAA record must also reach this server. Keep these ports available for Caddy and certificate renewal.
2. From the repository root, prepare the configuration:

   ```bash
   cp ops/docker/autopilot.env.example ops/docker/autopilot.env
   chmod 600 ops/docker/autopilot.env
   git rev-parse --short HEAD
   ```

   Edit `autopilot.env`: set `CLAWCTL_PUBLIC_HOST=hub.example.com` and set `CLAWCTL_VERSION` to the literal Git SHA printed above. Env files do not execute shell substitutions. Use a new version for each build: the initializer never overwrites existing bundles for the same version. Leave `CLAWCTL_SETUP_CODE` commented out to generate a code.
3. Build and start the **standalone** pack:

   ```bash
   docker compose -p clawctl-autopilot --env-file ops/docker/autopilot.env -f ops/docker/docker-compose.autopilot.yml up -d --build
   docker compose -p clawctl-autopilot --env-file ops/docker/autopilot.env -f ops/docker/docker-compose.autopilot.yml logs hub
   ```

   Use the value of `CLAWCTL_SETUP_CODE` set at startup. If you left it unset, read the generated code from the current Hub log. Visit `https://hub.example.com/setup`, enter the code, and create the admin (username: 3–64 letters, digits, dots, underscores or hyphens; password: at least 12 characters, at most 256 bytes). Then scan/enter the TOTP secret in an authenticator app and save the recovery codes before continuing to the dashboard. Setup closes after the first account exists. Later visits use `/login`. The Hub never logs a supplied code. Protect access to the logs.
4. In the Web console's enrollment workflow, review the name and expiry. Confirming adds the device to the registry and counts it immediately. Download the **keyed installer** for its OS and architecture from the token result page (`linux/amd64`, `linux/arm64`, `darwin/amd64` or `darwin/arm64`). That response is the one-time secret delivery: keep the token/package private. Downloading does not redeem the ticket or extend its TTL. If the result is lost, revoke the pending ticket and issue a fresh one.
5. Transfer the archive privately to that Linux endpoint. As the **non-root account that will run the agent**, with sudo available:

   ```bash
   mkdir -m 700 clawctl-enrollment
   tar xzf /path/to/clawctl-agent-MACHINE-linux-amd64.tar.gz -C clawctl-enrollment
   cd clawctl-enrollment
   ./install-agent.sh
   ```

   Use the `arm64` archive for ARM. The archive extracts files directly into the chosen directory. The installer reads adjacent `hub-url` and mode-0600 `enroll-token` files. HTTPS automatically skips Tailscale installation/join; `--no-tailscale` explicitly skips it too (and can be used with an already reachable HTTP tailnet URL). Explicit `--hub` and `--token-file` flags override embedded values. The endpoint needs systemd, systemd-logind and outbound HTTPS. From a root shell, run `./install-agent.sh --user NAME` with util-linux installed. Only a non-root installer needs sudo. After success, delete the downloaded archive and any transfer copies. Open the machine page and verify a new Hub-received check-in and reported identity; installer exit alone is not fleet evidence.
6. On a Mac, transfer the `darwin` archive the same way. As the **user who will run the agent**, not root and without sudo:

   ```bash
   mkdir -m 700 clawctl-enrollment
   tar xzf /path/to/clawctl-agent-MACHINE-darwin-arm64.tar.gz -C clawctl-enrollment
   cd clawctl-enrollment
   ./install-agent-macos.sh
   ```

   Use the `amd64` archive for an Intel Mac. The installer reads the same adjacent `hub-url` and `enroll-token` files, installs the agent in `~/.local/bin`, enrolls, removes `enroll-token`, loads the `com.clawctl.agent` LaunchAgent for that user and waits for the Hub to receive a check-in. The Mac needs outbound HTTPS only; explicit `--hub` and `--token-file` flags override the embedded values. Delete the archive afterwards and check the machine page as in step 5.

The initializer prepares the data volume as UID 65532, mode 0700, and seeds versioned agent bundles. Hub has **no published port** and no Tailscale socket. Caddy owns ports 80/443, certificate storage (`caddy_data`), and configuration storage (`caddy_config`). Its [automatic HTTPS](https://caddyserver.com/docs/automatic-https) obtains and renews certificates; its [reverse_proxy](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy) preserves Host for this HTTP upstream and supports WebSocket upgrades by default, including terminal WSS. No extra upgrade stanza is required. Forwarded headers do not supply Hub identity.

Keep the Compose project name and volumes stable across upgrades. Back up the Hub ledger/artifacts and Caddy state; `down -v` deletes volumes. See [storage and backup](DEPLOY-OSS.md#5-storage-split); this project's data volume is normally `clawctl-autopilot_clawctl-data`, unlike the advanced pack's explicitly named `clawctl-data`. The notify override can be layered on this pack as described in `autopilot.env.example`; keep `-p clawctl-autopilot` because the legacy override declares a different project name. Its mode-0600 notify file must be owned by UID 65532. R2/S3 settings use the existing [OSS storage configuration](DEPLOY-OSS.md#5-storage-split).

## Quick start B: bare Linux / systemd with your own reverse proxy

Use a separate Hub host and a non-root service account. The existing `ops/install-hub.sh` is the advanced Tailscale installer; for local mode, prepare the binary and user service directly. From the repository root, with Go and make installed:

```bash
version=$(git rev-parse --short HEAD)
make hub agent-bundles agent-bundles-darwin VERSION="$version"
install -d -m 755 "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -d -m 700 "$HOME/.config/clawctl" "$HOME/.local/share/clawctl"
install -m 755 build/clawctl-hub "$HOME/.local/bin/clawctl-hub"
bash ops/publish-agent-bundles.sh --version "$version" --source-dir build --state-dir "$HOME/.local/share/clawctl"
install -m 644 ops/clawctl-hub.service "$HOME/.config/systemd/user/clawctl-hub.service"
```

Create `~/.config/clawctl/hub.env`, mode 0600:

```dotenv
CLAWCTL_AUTH_MODE=local
CLAWCTL_LISTEN=127.0.0.1:8787
CLAWCTL_PUBLIC_URL=https://hub.example.com
```

The supplied user unit pins the database to `~/.local/share/clawctl/clawctl.sqlite`; a custom unit can instead use `CLAWCTL_DB` or `--db`. The existing unit's Tailscale-only comments describe its default mode; the explicit local mode above permits loopback. Enable lingering and start:

```bash
sudo loginctl enable-linger "$(id -un)"
systemctl --user daemon-reload
systemctl --user enable --now clawctl-hub
journalctl --user -u clawctl-hub -n 50 --no-pager
```

Terminate TLS at your own proxy on the same host and forward to `http://127.0.0.1:8787`. The proxy **must pass Host unchanged** (`hub.example.com`) and support **WebSocket upgrade**. For example, use this Caddy site block:

```caddyfile
hub.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

Do not add forwarded identity semantics. Follow steps 3–6 above for setup and enrollment after HTTPS is reachable.

## Quick start C: Fly.io

Use [Autopilot on Fly (recommended)](DEPLOY-FLY.md#autopilot-on-fly-recommended) for a hosted Hub without Tailscale: create the app and volume, stage optional R2/Telegram secrets, deploy the `hub-fly` image with `ops/fly/fly.toml`, use the supplied `CLAWCTL_SETUP_CODE` or the generated code from `fly logs`, and create your admin with TOTP and recovery codes. Fly provides HTTPS at `https://<app>.fly.dev`; choose any custom domain before enrolling machines with keyed installers. Backups are optional but recommended.

## Quick start D: Oracle Cloud VM

Use [Oracle Cloud](DEPLOY-OCI.md) when you want the same Docker + Caddy pack on an Always Free Ampere VM. `ops/oci/provision.sh` creates the VCN and the VM; cloud-init installs Docker and opens host ports 80 and 443 (Oracle's Ubuntu images reject those ports even when the security list allows them). `ops/oci/install-hub.sh` repeats that setup on a VM you already have and can enroll the first admin with TOTP. Without a domain you get a `sslip.io` URL; choose a real name before enrolling machines.

## Headless admin and lost-password recovery

Both commands require an **existing initialized Hub database**, explicit `--db` and `--username`, and read the password from **stdin**, not a password flag. Run as the database owner. Stop the Hub for this maintenance workflow, then restart it. `bootstrap-admin` creates only the first account; `reset-admin-password` changes the selected admin password, clears lockout, and revokes that account's sessions.

`regenerate-recovery-codes --db PATH --username U` is also available for an MFA-enabled admin; it prints ten new recovery codes and takes no password on stdin. Stop the Hub before running it.

For the bare user service (replace the command with `reset-admin-password` for recovery):

```bash
systemctl --user stop clawctl-hub
read -r -s -p 'New admin password: ' admin_password; printf '\n'
printf '%s\n' "$admin_password" | "$HOME/.local/bin/clawctl-hub" bootstrap-admin \
  --db "$HOME/.local/share/clawctl/clawctl.sqlite" --username admin
unset admin_password
systemctl --user start clawctl-hub
```

For Docker, after Hub has initialized its database:

```bash
docker compose -p clawctl-autopilot --env-file ops/docker/autopilot.env -f ops/docker/docker-compose.autopilot.yml stop hub
read -r -s -p 'New admin password: ' admin_password; printf '\n'
printf '%s\n' "$admin_password" | docker compose -p clawctl-autopilot --env-file ops/docker/autopilot.env \
  -f ops/docker/docker-compose.autopilot.yml run --rm --no-deps -T hub bootstrap-admin \
  --db /var/lib/clawctl/clawctl.sqlite --username admin
unset admin_password
docker compose -p clawctl-autopilot --env-file ops/docker/autopilot.env -f ops/docker/docker-compose.autopilot.yml start hub
```

Use the account's existing username when resetting. Headless bootstrap needs no setup code because it requires local database access. Its first browser login goes straight to TOTP enrollment when enforcement is on. A generated setup code is held only as a digest in process memory, rotates on restart, and works until the first admin is created. An explicitly configured code stays the same across restarts until you change it.

## Environment and flags

| Setting | Actual behavior |
|---|---|
| `CLAWCTL_AUTH_MODE` / `--auth-mode` | `tailscale` (binary default), `local`, or `both`. The Autopilot pack explicitly selects `local`. A flag overrides the env value. |
| `CLAWCTL_LISTEN` / `--listen` | `tailscale`: canonical literal Tailscale node IP and nonzero port only. `local` / `both`: canonical literal IP and nonzero port, including wildcard, loopback, LAN or public IP; no hostname. IPv6 uses brackets. Flag default is `127.0.0.1:8770`; the examples explicitly use 8787. |
| `CLAWCTL_PUBLIC_URL` | Required in `local` / `both`: HTTPS origin, or HTTP only on localhost/loopback for development with a loopback listen IP (127.0.0.0/8 or ::1); startup refuses HTTP with a wildcard, LAN, public or Tailscale listen IP. Agents enroll over HTTP only at `http://127.0.0.1:<port>` or `http://[::1]:<port>`; for any other URL agents refuse, the Hub issues no enrollment tickets or keyed installers and names the URL to set. No userinfo, path (except a trailing slash), query or fragment. Pins the accepted public Host and determines secure cookies. In `tailscale`, optional but must match `http://<listen>`. |
| `CLAWCTL_REQUIRE_MFA` | Defaults **on** when unset in `local` / `both`; irrelevant in `tailscale`. Accepts `1` / `true` / `on` and `0` / `false` / `off`; other values (including empty) refuse startup. Opting out logs a WARNING and shows a persistent warning for local sessions on the dashboard and Account security. |
| `CLAWCTL_SETUP_CODE` | Optional first-run code in `local` / `both`; omit to generate and log it. If supplied, requires at least 16 characters after removing whitespace/hyphens; comparisons are case-insensitive. Empty is invalid before the first admin exists. |
| `CLAWCTL_TRUSTED_PROXIES` | Comma/space separated proxy CIDRs or bare IPv4/IPv6 addresses (/32 or /128). Default empty ignores forwarded headers. Invalid entries and prefixes broader than IPv4 /8 or IPv6 /16 refuse startup. |
| `CLAWCTL_CLIENT_IP_HEADER` | `X-Forwarded-For` (default), `Fly-Client-IP`, or `CF-Connecting-IP` (case-insensitive); other values refuse startup. |
| `CLAWCTL_DOCKER_SUBNET` | Compose bridge subnet and Hub trusted proxies; default `172.31.87.0/24`. Override if it collides. |
| `CLAWCTL_DB` / `--db` | SQLite path; its parent must be private and owned by the service user. The Docker image's explicit `--db` pins `/var/lib/clawctl/clawctl.sqlite`. |
| `CLAWCTL_PUBLIC_HOST` | Compose/Caddy input only: public DNS hostname used to construct `CLAWCTL_PUBLIC_URL`. |
| `CLAWCTL_VERSION` | Docker build arg/image tag and agent-bundle version, not a Hub runtime setting. Use a unique Git SHA per build. |

## Client IP and reverse proxies

The Docker+Caddy pack configures this for you: its fixed bridge subnet is both the Compose IPAM subnet and `CLAWCTL_TRUSTED_PROXIES`, and the Hub has no published port. Only containers on that network can reach it. Override `CLAWCTL_DOCKER_SUBNET` if it collides. Caddy v2.5+ appends the real client to `X-Forwarded-For` and ignores client-sent forwarded headers unless its own `trusted_proxies` is configured ([Caddy documentation](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy)).

For a bare-metal proxy on the same host, bind Hub to loopback and set:

```env
CLAWCTL_TRUSTED_PROXIES=127.0.0.1,::1
CLAWCTL_CLIENT_IP_HEADER=X-Forwarded-For
```

Trust only your proxy's actual source addresses and ensure it sanitizes forwarded headers. Empty trust uses the TCP peer; without configuration every proxied client shares one IP. Trusted XFF chains are walked right-to-left (at most 32 entries), skipping trusted hops. The first untrusted IP wins; malformed entries fall back to the last trusted hop, and all-trusted chains fall back to the peer. `Fly-Client-IP` and `CF-Connecting-IP` must contain exactly one header value and one IP without a port. XFF entries with ports or empty entries are malformed; surrounding spaces are accepted. `Forwarded` and `X-Real-IP` are never used. This affects account limiter, lockout, audit/session source addresses and enrollment limits; operator identity, Host checks and WhoIs continue to use their existing boundary.

For Fly public HTTP mode use:

```env
CLAWCTL_TRUSTED_PROXIES=172.16.0.0/12
CLAWCTL_CLIENT_IP_HEADER=Fly-Client-IP
```

On Fly the rightmost `X-Forwarded-For` entry is the app's own edge address. Fly staff describe fly-proxy egress as `172.16.0.0/16`, but `172.19.x` has been observed, hence `/12`. Fly 6PN private networking is IPv6 `fdaa::/16` and is not trusted by this setting. The Fly entrypoint supplies these defaults in local mode; see [the Fly deployment guide](DEPLOY-FLY.md).

### Cloudflare Tunnel

With `cloudflared` on the host and Hub in Docker bridge networking, the direct peer is the Docker bridge gateway (for example, `172.17.0.1`). Use the actual gateway address:

```env
CLAWCTL_CLIENT_IP_HEADER=CF-Connecting-IP
CLAWCTL_TRUSTED_PROXIES=172.17.0.1/32
```

Trust only that gateway `/32`, never broad ranges. The header must contain exactly one valid, unscoped IP; invalid or multiple values fall back to the peer address. Untrusted peers cannot override the client IP.

## Security model and current limits

- Public HTTPS exposes the login surface to the Internet. Tailscale-only deployments instead keep it privately reachable within the mesh. TLS protects transport; it does not make the public service invisible.
- Console tickets expire **2 hours** after creation and work once. The [CLI ticket preview](OPERATOR-GUIDE.md#name-a-device-and-create-a-ticket) defaults to 24 hours. It shows the change in the device total and the command to create the ticket. At the limit, retire unused devices or raise the limit and preview again. A keyed package is password-equivalent until its ticket is used, revoked or expires. It embeds the Hub URL and token, and is delivered with `Cache-Control: no-store`. The extracted token file is removed after successful enrollment; archived or copied tokens are not erased remotely.
- The resulting machine bearer is long-lived. If stolen, retire the compromised machine credential and re-enroll with a new ticket; `--reenroll` alone does not revoke the old Hub credential. See [Moving agents](MOVE-AGENTS.md).
- Passwords use **Argon2id** and a **12-character minimum** (enforced as 12 bytes). **5 consecutive failures** lock only that **(account, client key)** pair for **15 minutes**. IPv4 keys use the address; IPv6 keys use its /64 prefix (IPv4-mapped IPv6 uses IPv4). An attacker can lock out their own key; an admin on another key is unaffected. Audit/session sources retain the full address. Completing login resets only its pair; with MFA enabled, password verification alone does not clear failures; password reset clears all pairs. Rows older than 24 hours are pruned opportunistically. At least 50 failures across IPs in one rolling hour produce one audit signal per hour; the signal itself blocks nothing. Password and second-factor failures both feed this signal. Distributed guessing is slowed by Argon2id, per-IP buckets, the password minimum, required MFA, and the account-wide second-factor lock below.
- Login/setup POSTs share a per-client-key token bucket: **10/minute**, burst **5**. Enrollment uses **30/minute**, burst **30**. Behind a proxy, configure trusted proxies or every client shares the proxy IP, bucket and lockout pair. Each limiter holds at most 4096 buckets, pruning idle entries and evicting the least recently updated bucket when full so new admin sources remain eligible. An evicted attacker regains only a fresh burst.
- Sessions expire after **12 hours idle** or **7 days absolute**. Cookies are HttpOnly and SameSite=Lax; HTTPS uses a Secure `__Host-` cookie. HTTPS mode emits HSTS. Go `CrossOriginProtection` checks browser writes; Host is pinned to `PUBLIC_URL`. `/metrics` requires an operator session in local mode; `/healthz` remains a content-free public probe and is exempt from the Host check on Hub directly. Through the Docker pack's Caddy, a foreign Host on any path returns 421 at the edge: `curl -H 'Host: wrong.example' https://<host>/login`. The in-network `docker run` check in [OCI verification](DEPLOY-OCI.md#checks) is an optional deeper check of Hub itself.
- **TOTP MFA is required by default in local and both modes** and currently supports **multiple admin accounts**. Local admin authorizes all three operator capabilities. Without a token, operator **CLI/MCP transport is Tailscale-mode only**; on a public HTTPS Hub, use a service token with `clawctl-operator --token-file` (see [Service token client](OPERATOR-AGENT.md#service-token-client)). The local maintenance commands above are separate from that HTTP transport.

## Advanced: private mesh + WhoIs

Keep the existing [Tailscale operator contract](OPERATOR-AUTH.md) and [advanced Fly pack](DEPLOY-FLY.md#advanced-tailscale-only-hub-on-fly) for a private mesh deployment. `both` mode accepts local sessions first and can fall back to WhoIs when no session cookie is present. An invalid session cookie does not fall back. WhoIs requires a **literal Tailscale listener**, a reachable LocalAPI, and the configured capability prefix/grants. With a wildcard or loopback listener, `both` has no WhoIs fallback. Public account routes require the public Host even in `both`; direct tailnet operator routes additionally accept the configured Tailscale listener authority. A proxy cannot manufacture a tailnet identity.

Hub-driven Tailscale provisioning and Cloudflare Tunnel automation remain out of scope. The Fly pack supports public Autopilot as its primary path and Tailscale-only as its advanced path; `both` is refused on Fly.

### Required authenticator MFA

The first admin enrolls during setup: after the account and session are created, the Hub opens **Account security** with a QR code, the same secret as base32 text and as an `otpauth` URI, and a confirmation form automatically. Scan the QR code with your authenticator app, or type the base32 secret, then confirm its six-digit code. The Hub draws the QR code itself; no third-party library is used. Save the ten recovery codes immediately: they are shown only once, stored as SHA-256 hashes, and each works once. Continue to the dashboard after saving them. Admins created with `bootstrap-admin` enter the same enrollment on their first login.

Login then requires your password followed by an authenticator or recovery code. Authenticator codes allow one 30-second step of clock skew on either side; used steps cannot be replayed. Bad second-factor attempts share the password login's **(account, client key)** five-attempt / fifteen-minute lockout and client IP limiter. They also count per account across every client key: **10 consecutive second-factor failures** lock authenticator codes for that account on every key for **one hour**. During that hour a recovery code still completes login and clears the lock. A successful second factor, password reset or MFA reset clears the count; submissions refused by either lock do not count. Reaching the second factor requires the password, so this lock means the password is known: sign in with a recovery code and change it. Pending logins expire after five minutes and bind to the full resolved client IP, including behind explicitly trusted proxies. Audit sources retain the full resolved address; IPv6 lockout/limiter keys use /64 prefixes.

MFA enforcement defaults on in `local` / `both`. Until enrollment is confirmed, operator HTML routes redirect to Account security, and JSON routes return HTTP 403 with `MFA_ENROLLMENT_REQUIRED`. Enrollment and logout remain available. Tailscale principals are unaffected. `CLAWCTL_REQUIRE_MFA=0` (also `false` / `off`) explicitly opts out: startup logs `WARNING: MFA enforcement disabled by CLAWCTL_REQUIRE_MFA=0; local admin accounts can sign in with a password only`, and local sessions show a persistent warning on the dashboard and Account security. An enrolled account still requires its second factor when enforcement is disabled.

While enforcement is on, disabling MFA in Account security is refused: only the host CLI can remove it. When explicitly opted out, disabling requires your current password and a valid authenticator or recovery code. You can also change your password there; other sessions are revoked. For a lost authenticator and exhausted recovery codes, stop the Hub and run `clawctl-hub reset-admin-password --db PATH --username U --disable-mfa`, supplying the new password through stdin as described above, then restart. This host recovery revokes all sessions and clears MFA; enforcement forces re-enrollment at the next login. Password reset without this flag preserves MFA.

Account security can regenerate ten recovery codes with the current password and an unused authenticator code; recovery codes are not accepted. All previous codes are invalidated. Failures count toward the shared account/client lockout. New codes are shown once, and the regeneration audit contains no codes. Alternatively, stop the Hub and run `clawctl-hub regenerate-recovery-codes --db PATH --username U`, then restart it; the host command requires MFA enabled and prints one code per line.

The Hub must keep each TOTP secret to check codes, so it seals the secret with AES-256-GCM before it stores it. The sealed value is bound to its account: copied to another account, it does not open. The 256-bit key is in a separate file next to the database, named after it with `.totp.key` added, for example `clawctl.sqlite.totp.key`. The Hub creates the file with mode `0600` on first start and logs its path. A copy of the database alone, such as a Litestream replica or a `backups/` snapshot, therefore does not allow an MFA bypass. Read access to both the database and the key file still does, so protect the data directory and any archive that holds both. Audit rows record MFA enable/disable/failure and recovery-code use/regeneration without secrets or codes.

Save a copy of the key file away from your database backups, for example in a password manager. A database restored without its key file cannot check authenticator codes. The Hub refuses to start when the key file is missing and the database holds sealed secrets, when the key does not open them, or when group or other can read the file. The startup error names the file and the affected accounts. Put the saved key file back with mode `0600` and start again. Without the saved key, stop the Hub and run `clawctl-hub reset-admin-password --db PATH --username U --disable-mfa` for each named account, with a new password on stdin as above. Each of those accounts then enrolls a new authenticator at its next login. The Hub has no key rotation command.

Linux agents use the root-owned `/usr/local/bin/clawctl-agent` in the system unit. Installation replaces the binary atomically and restores its SELinux label when SELinux is enabled. Any existing `~/.local/bin/clawctl-agent` stays available for legacy units and rollback.

For observation and check-in only, pass `--no-container-runtime` to skip podman installation, subordinate ID setup, and the rootless readiness probe. Hub-pushed Hermes container jobs need podman; the default still sets it up.

## Multiple admin accounts

Sign in using a username or optional email; both are trimmed and case-insensitive.
Emails must be plain ASCII addresses (no display name).
Each account has a role: `admin` (everything), `operator` (read and day-to-day
operations, no account or policy changes) or `viewer` (read only); see
[account roles](OPERATOR-AUTH.md#multiple-admin-accounts). Open `/account/users` from
Account security to create a user with a role, change a role, enable, disable,
rename users, or change/clear email.
Email and username must be unique. Every mutation requires your current password
and an unused current authenticator code (recovery codes are not accepted). When
MFA enforcement is explicitly disabled and you have no enrolled factor, password
alone is accepted. You cannot disable yourself or the last active admin, change
your own role, or take the admin role from the last active admin.
Disabling a user revokes all their sessions. Renaming preserves sessions.
New users have no MFA and, with enforcement enabled (default), their first login
opens `/account/security` for forced enrollment; other routes stay blocked until
confirmation. Recovery codes appear once after confirmation.

With the Hub stopped, host maintenance commands require an existing database:

```sh
clawctl-hub add-admin --db PATH --username alice --email alice@example.com < password-file
clawctl-hub add-user --db PATH --username dana --role viewer < password-file
clawctl-hub set-role --db PATH --username dana --role operator
clawctl-hub set-email --db PATH --username alice --email alice@example.com
clawctl-hub set-email --db PATH --username alice --email ""
clawctl-hub rename-user --db PATH --username alice --new-username carol
clawctl-hub disable-user --db PATH --username bob
clawctl-hub enable-user --db PATH --username bob
clawctl-hub reset-admin-password --db PATH --username alice < password-file
```

`add-admin` reads a 12–256 byte password from stdin, like `bootstrap-admin`, and
works with existing accounts. `add-user` does the same for a new account with the
required `--role`. `reset-admin-password` selects the normalized
username; optional `--disable-mfa` forces enrollment again. Host disable also
protects the last active admin. User mutations are audit logged without passwords.
A host command that finds the account already as asked exits 0 and prints
`No change: bob is already disabled.` (or enabled, same email, same name).

## Linux agent proxy settings

The Linux installer detects `HTTPS_PROXY`, `HTTP_PROXY`, and `NO_PROXY` (upper and lower case) in `/etc/environment` and the invoking environment. Invoking values override the same variable name; a missing case is copied from the other case. `NO_PROXY` supports CIDRs, for example `hub.example.com,10.0.0.0/8`. System services do not read `/etc/environment` themselves.

Detected settings are saved in `/etc/systemd/system/clawctl-agent.service.d/10-proxy.conf` before the agent starts. The file is mode 0644, or 0600 when values contain possible URL credentials. Unsafe values (control characters, double quotes, backslashes, or `%`) are skipped with a warning that names only the variable. The file is parsed as data, without shell expansion.

Use `--no-proxy-dropin` to skip detection and writing. With no detected settings, an existing drop-in is preserved. To change settings, edit the drop-in with `sudoedit`, then run `sudo systemctl daemon-reload` and `sudo systemctl restart clawctl-agent.service`. Reenrollment rollback keeps the drop-in, including when it removes a newly installed unit; agent upgrades also preserve it. Review `NO_PROXY` when moving to a different Hub.

Agent upgrades with `ops/upgrade-agent.sh` (local or SSH) use non-interactive
`sudo -n`. A narrow sudoers drop-in can authorize the default
`/usr/local/bin` binary publication and specific service commands. The rendered
unit is compared with `/etc/systemd/system/clawctl-agent.service` without sudo;
identical units skip installation. A unit update and its loaded service contract
are checked before the installed agent binary or managed runtime units change.
Already enabled services skip enable.

At startup the agent reports jobs blocked until it accepts and saves the Hub's
execution policy. A changed policy or effective jobs state schedules a follow-up
check-in within one second, so readiness verification can observe the accepted
state without waiting for the normal heartbeat interval. Unchanged policies and
unsuccessful check-ins retain the regular interval and retry handling.

Changed units require full sudo password authorization for installing the unit
and moving it into place; these commands are intentionally outside the narrow
rule. If authorization fails, rerun interactively after authenticating full sudo
access on the target (for example, `sudo -v` in the operator's terminal). The
upgrade itself never prompts. A refused unit install, failed rename or reload,
or loaded-contract mismatch leaves the installed agent binary and running process
unchanged. If the unit file was already replaced, it remains on disk; a retry
reloads systemd when `NeedDaemonReload=yes`, even when the file compares equal.
SELinux relabeling runs only when SELinux is active
and also requires authorization outside the narrow rule. Non-default
`CLAWCTL_SYSTEM_BIN_DIR` or `CLAWCTL_SYSTEM_UNIT_DIR` values still work with
suitable sudo access, but the default-path narrow sudoers rule will not match.
