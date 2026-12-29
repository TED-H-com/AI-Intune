# Deploy clawctl-hub on Fly.io

Run one always-on Hub with public HTTPS, a local admin, required authenticator MFA, and keyed Linux and macOS installers. Fly terminates TLS and supports the Hub's WebSocket connections. Tailscale is unnecessary for the recommended path. The same image also supports the [advanced Tailscale-only path](#advanced-tailscale-only-hub-on-fly).

## Autopilot on Fly (recommended)

Start with this repository checked out and flyctl installed (`fly` or `flyctl` on PATH). You do not need Go installed locally. The simple path is `deploy.sh`: authenticate with `fly auth login` or a Fly org token in `FLY_API_TOKEN`, then run from the repository root:

```sh
ops/fly/deploy.sh --org <your-org> --app <your-app-name> --region iad --dry-run
ops/fly/deploy.sh --org <your-org> --app <your-app-name> --region iad
# Optional: add --secrets-file ~/clawctl-fly/secrets.env (regular file, mode 0600).
```

The flags also accept `FLY_ORG`, `FLY_APP`, `FLY_REGION` (default `iad`), `FLY_SECRETS_FILE`, and `FLY_PUBLIC_URL` (`--public-url https://hub.example.com` for custom-domain checks). Dry-run prints the plan without calling Fly or making network requests. The script copies the config outside the repository, creates only missing resources, deploys with `--yes --ha=false`, scales to one Machine, and verifies HTTPS `/healthz`, `/version`, and `/setup` with bounded retries. It keeps the 3GB `clawctl_data` volume and never allocates a dedicated IPv4 or creates Postgres. R2 and Telegram are optional; unset `R2_*` / `LITESTREAM_*` is valid. The caller's secrets file is retained.

Before every deploy, the wrapper creates a Fly snapshot for **each `clawctl_data` volume**, including newly provisioned volumes. It polls `flyctl volumes snapshots list --json` until a new ID (absent from the pre-request inventory) has status `created`, a creation time after the request, and age at most 300 seconds. It prints the verified ID and volume. Creation, inventory, or verification failure blocks deployment. Polling defaults to 180 seconds per volume (`FLY_SNAPSHOT_TIMEOUT=1..9999`); each snapshot CLI call also has a 15-second timeout. GNU coreutils `timeout` is required. Dry-run prints the gate without calling Fly.

Emergency opt-out: `--skip-snapshot` or `FLY_SKIP_SNAPSHOT=1` emits a loud warning. Use only with a separately reviewed recovery plan. Snapshot IDs belong in private change evidence. Volume snapshots cover volume contents, not external objects or proof of SQLite application consistency; retain Litestream backups and rehearse restoration using a new volume created with `--snapshot-id`. This gate does not automatically roll back a release.

Choose `--builder auto|depot|remote|local` or `FLY_BUILDER` (default `auto`). Each builder gets up to three attempts with 2s/4s backoff for transient EOF, unexpected EOF, context deadline, handshake/list-workers, gRPC/h2c/Unavailable transport errors, and HTTP 500/502/503 responses. Other errors fail immediately. Auto falls back Depot → remote → local only after transient attempts are exhausted; local requires working `docker info`. Explicit builder modes retry but do not fall back. Raw build output is kept private and removed on exit; terminal output reports stage and classification. Dry-run prints the plan without probing Docker.

`depot` uses Depot without fallback; `remote` uses only `--depot=false`; `local` goes straight to `--local-only`. Classic builds can create a running `fly-builder-*` app. Both auto and remote modes compare app inventories before and after the classic build and destroy only new builder apps, even after a failed build, preserving pre-existing builders. Cleanup finishes before any local retry. Failed teardown warns with the builder name and exits non-zero; inspect and remove that specific builder after confirming its identity.

On restricted-egress hosts that allow only TCP 443 via an egress gateway, Depot's gRPC handshake can fail with EOF, and the classic builder stream can drop before an h2c upgrade returns 500. Local builds avoid those builder transports; the Fly image push only needs `registry.fly.io` over 443. Local Docker must still be able to obtain the Dockerfile's base images and build dependencies.

When `/setup` returns 200, use the value of `CLAWCTL_SETUP_CODE` supplied at startup. If you left it unset, the script prints the generated first-run setup code once on your terminal. Protect terminal and log access. Once an admin exists, `/setup` returns 404 and the script never prints an old code. Finish setup in the browser or use the non-browser helper:

```sh
# Save the first-run code privately in this file using a terminal editor.
install -m 600 /dev/null ~/clawctl-fly/setup-code
nano ~/clawctl-fly/setup-code
ops/fly/setup-admin.sh --app <your-app-name> --username <your-admin-name> \
  --setup-code-file ~/clawctl-fly/setup-code --out ~/clawctl-fly/admin-credentials.json
```

Use `--url https://hub.example.com` for a custom origin. `--setup-code` is also accepted, but a file avoids shell history and process arguments. The helper generates a random password, enrolls RFC 6238 SHA1 TOTP (six digits, 30 seconds), and saves username, password, TOTP secret, and ten recovery codes to a new mode-0600 file. It refuses overwrites and prints only the file path and enrollment status. It uses one keep-alive HTTPS connection: MFA is bound to the full client IP, so opening a new TCP connection for each request can fail when egress IP rotates. First-run setup creates `__Host-clawctl_session` directly; it does not use `hub_pending_mfa`.

To remove a disposable app, preview first, then type the exact app name when prompted (piped input also works). Destroy never deploys:

```sh
ops/fly/deploy.sh --app <your-app-name> --destroy --dry-run
ops/fly/deploy.sh --app <your-app-name> --destroy
```

Destroy removes the app's machines, its `clawctl_data` volumes, and the app. It is irreversible. The manual steps below are the expanded form of the deploy path.

**Only these account setup steps require Ted's / your own accounts:**

- **Required: Fly signup**, the payment method Fly requires, and `fly auth login` in step 1.
- **Optional but recommended: Cloudflare R2 enablement, bucket creation, and the first bucket-scoped API token.** Follow [Cloudflare R2 setup](#cloudflare-r2-setup-optional). Hub runs without R2; leave every `R2_*` / `LITESTREAM_*` setting unset in that case.

The remaining deployment steps are commands and Hub setup. Telegram is optional; use existing bot/chat credentials if you already have them.

### 1. Install flyctl and log in

```sh
curl -L https://fly.io/install.sh | sh
export PATH="$HOME/.fly/bin:$PATH"
fly auth login
```

### 2. Prepare the app and volume

Copy the config **out of the Git tree** so edits do not dirty the build version:

```sh
mkdir -p ~/clawctl-fly
cp ops/fly/fly.toml ~/clawctl-fly/fly.toml
```

Edit `app` to a unique name and `primary_region` to your preferred region (for example `iad`). Replace `<your-app-name>` and `<your-region>` below with those values. Run from the repository root:

```sh
fly apps create <your-app-name> --org <your-org>
fly volumes create clawctl_data --region <your-region> --size 3 -a <your-app-name> --yes
```

This config selects `CLAWCTL_AUTH_MODE=local`, port 8787, public HTTP service with forced HTTPS, and one always-on Machine. No capability prefix or Tailscale auth key is needed. The entrypoint defaults `CLAWCTL_PUBLIC_URL` to `https://<your-app-name>.fly.dev` from `FLY_APP_NAME` and logs that URL. A configured URL must be HTTPS. `both` is refused: a public wildcard listener cannot provide the literal Tailscale listener required for WhoIs. Use either this pack or the private pack.

### 3. Stage optional secrets

If you are running without backups or notifications and want a generated setup code, skip this step. Otherwise create a mode-0600 file outside the repository:

```sh
install -m 600 /dev/null ~/clawctl-fly/secrets.env
nano ~/clawctl-fly/secrets.env
```

Add only the settings you intend to use, one `NAME=value` per line (no quotes or spaces). Replace the placeholders; omit unused groups entirely:

```dotenv
R2_ACCOUNT_ID=REPLACE-ME
R2_ACCESS_KEY_ID=REPLACE-ME
R2_SECRET_ACCESS_KEY=REPLACE-ME
R2_BUCKET=REPLACE-ME
# Optional notifications (both values required):
# TELEGRAM_BOT_TOKEN=REPLACE-ME
# TELEGRAM_CHAT_ID=REPLACE-ME
# Optional explicit first-run code, at least 16 characters:
# CLAWCTL_SETUP_CODE=REPLACE-WITH-A-LONG-PRIVATE-CODE
# Optional fail-closed backups:
# LITESTREAM_REQUIRED=1
# Optional off-host daily-report deadman switch:
# CLAWCTL_REPORT_PING_URL=https://hc-ping.com/REPLACE-ME
```

`R2_ENDPOINT` can replace `R2_ACCOUNT_ID`. The complete R2 group enables both Litestream SQLite replication and Hub artifact storage. Partial replication settings refuse startup. Keep setup codes and credentials private; pass the file through stdin:

```sh
fly secrets import --stage -a <your-app-name> < ~/clawctl-fly/secrets.env
shred -u ~/clawctl-fly/secrets.env
```

### 4. Deploy and create your admin

From the repository root:

```sh
fly deploy . \
  --config ~/clawctl-fly/fly.toml \
  --dockerfile ops/docker/Dockerfile \
  --build-target hub-fly \
  --build-arg CLAWCTL_VERSION="$(git rev-parse --short HEAD)" \
  --ha=false --yes
fly scale count 1 -a <your-app-name> --yes
fly logs -a <your-app-name>
```

Read the generated first-run setup code from the Hub log; protect log access. Press Ctrl-C to stop following logs. If you supplied `CLAWCTL_SETUP_CODE`, use that value instead: it is not printed. Open **`https://<your-app-name>.fly.dev/setup`**, enter the code, and create your admin (username: 3–64 letters, digits, dots, underscores or hyphens; password: at least 12 characters, at most 256 bytes). Add the displayed TOTP secret to your authenticator, confirm a six-digit code, and save the one-time recovery codes. MFA is required by default. Setup closes after the first admin exists; subsequent sign-ins use `/login`.

Then keep a copy of the TOTP key outside the R2 replica. Hub seals the authenticator secrets with `/var/lib/clawctl/clawctl.sqlite.totp.key`, and Litestream replicates only the database. Store the file's contents as the Fly secret `CLAWCTL_TOTP_KEY`:

```sh
fly ssh console -a <your-app-name> -C "cat /var/lib/clawctl/clawctl.sqlite.totp.key" \
  | sed 's/^/CLAWCTL_TOTP_KEY=/' | fly secrets import --stage -a <your-app-name>
```

When the volume has no key file, the entrypoint writes it from that secret before Hub starts, so a database restored from R2 can still check authenticator codes. When both exist and differ, Hub uses the file and the entrypoint logs a warning.

Account security can regenerate ten recovery codes with the current password and an unused authenticator code; recovery codes are not accepted. All previous codes are invalidated. Failures count toward the shared account/client lockout. New codes are shown once, and the regeneration audit contains no codes. Alternatively, stop the Hub and run `clawctl-hub regenerate-recovery-codes --db PATH --username U`, then restart it; the host command requires MFA enabled and prints one code per line.

### 5. Optional custom domain — choose before enrolling machines

```sh
fly certs add hub.example.com -a <your-app-name>
fly certs show hub.example.com -a <your-app-name>
```

Configure your domain's DNS using the CNAME or A+AAAA records reported by `fly certs show`. Once the certificate and DNS are ready:

```sh
fly secrets set CLAWCTL_PUBLIC_URL=https://hub.example.com -a <your-app-name>
```

For a custom domain, pass `--public-url https://hub.example.com` (or set `FLY_PUBLIC_URL`) to check that origin and show its setup URL. The URL must be HTTPS with a DNS host, an optional port, and no path, query, fragment, or userinfo; a trailing slash is allowed. This selects the checks URL; configure `CLAWCTL_PUBLIC_URL` separately. Without an explicit URL, a fly.dev setup response of HTTP 421 reports the custom domain and leaves the successful deployment intact.

Hub pins the operator Host to `CLAWCTL_PUBLIC_URL`. `/` and `/login` return 421 for a wrong Host. `/healthz` intentionally does not enforce Host so Fly's probe works; it is not a Host validation test. Never allocate a dedicated IPv4. After switching domains, the `fly.dev` URL stops serving the operator UI. Open `https://hub.example.com/login` (or `/setup` if no admin exists). Agents enrolled with the old `hub-url` must re-enroll against the new URL; choose the domain before enrolling machines. See [Moving agents](MOVE-AGENTS.md).

### 6. Enroll your first machine

Fastest path: run `curl -fsSL https://hub.example.com/join.sh | sudo bash`
from the Linux agent account with sudo access. From a root shell without sudo, run
`curl -fsSL https://hub.example.com/join.sh | bash -s -- --user sample-agent`
with the existing non-root account name. Match the code at `/machines/join`.
Choose **Monitor only** or **Managed** and approve while the installer is waiting,
within 30 seconds of its last contact.
After a Hub restart, reload the page in a few seconds. If contact has not
resumed, rerun the command and approve the new code. Each approval creates a
registration that remains on the roster until retired.
Set `CLAWCTL_PUBLIC_URL` to the public HTTPS origin and publish agent bundles.
Optional Fly secret names for Hub-issued Tailscale keys:

- `CLAWCTL_TAILSCALE_OAUTH_CLIENT_ID`
- `CLAWCTL_TAILSCALE_OAUTH_CLIENT_SECRET`
- `CLAWCTL_TAILSCALE_JOIN_TAG`

Use an OAuth client allowed to create auth keys for the chosen tag. Without
these credentials, join works without Tailscale. See the [new host runbook](runbooks/NEW-HOST.md).

The keyed installer remains available:

In the Hub Web console, register a machine and download its **keyed installer** from the token result page: Linux or macOS, amd64 or arm64. A Mac installs with `./install-agent-macos.sh` as in step 6 of [Autopilot quick start A](AUTOPILOT.md#quick-start-a-docker--caddy). The package contains a one-time enrollment token and the public Hub URL; transfer it privately. If lost, revoke the pending ticket and issue a new one.

On the endpoint, as the non-root account that will run the agent, with sudo available:

```sh
mkdir -m 700 clawctl-enrollment
tar xzf /path/to/clawctl-agent-MACHINE-linux-amd64.tar.gz -C clawctl-enrollment
cd clawctl-enrollment
./install-agent.sh
```

Use the arm64 archive for ARM. HTTPS enrollment skips Tailscale automatically. The endpoint needs systemd, systemd-logind and outbound HTTPS. A root shell can run `./install-agent.sh --user NAME` with util-linux in place of sudo. Delete the archive and transfer copies after success. Verify a fresh Hub-received check-in and identity on the machine page. HTTPS check-in alone does not hold a live WebSocket. The agent dials `/v1/agent/terminal-link` only after a local bat-server endpoint exists. See [Autopilot](AUTOPILOT.md) for the full enrollment and security model.

### 7. Verify backups and keep the Hub current

Check `https://<your-app-name>.fly.dev/healthz` (or your custom domain), then follow [verification, Telegram, and restore drill](#verification-telegram-and-restore-drill). The restore drill requires R2 replication variables; it does not work without R2. Run it after R2 is configured and monthly thereafter. It restores to a temporary directory and never touches the live database. Follow [upgrades](#upgrades) to deploy each new commit with a unique version while keeping the same volume and one Machine.

Public mode defaults to `CLAWCTL_TRUSTED_PROXIES=172.16.0.0/12` (fly-proxy egress) and `CLAWCTL_CLIENT_IP_HEADER=Fly-Client-IP`. On Fly the rightmost X-Forwarded-For entry is the app's edge IP. 6PN uses IPv6 `fdaa::/16` and is not trusted. Explicit proxy/header settings, including empty trust, are respected; see [client IP configuration](AUTOPILOT.md#client-ip-and-reverse-proxies).

### Cloudflare Tunnel alternative

The allowed `CLAWCTL_CLIENT_IP_HEADER` values are `X-Forwarded-For` (default), `Fly-Client-IP`, and `CF-Connecting-IP`, case-insensitively. For `cloudflared` on the host with Hub in Docker bridge networking, the peer is the bridge gateway (for example, `172.17.0.1`). Set `CLAWCTL_CLIENT_IP_HEADER=CF-Connecting-IP` and `CLAWCTL_TRUSTED_PROXIES=<gateway>/32` using the actual gateway. Never trust broad ranges; see [Cloudflare Tunnel configuration](AUTOPILOT.md#cloudflare-tunnel).

## Advanced: Tailscale-only Hub on Fly

This private pack preserves the existing Tailscale behavior: no public HTTP service; operators and agents reach the literal Tailscale IPv4. Use `ops/fly/fly.tailscale.toml`. Its `[env]` explicitly sets `CLAWCTL_AUTH_MODE = "tailscale"`. Do not add a public service to its config.

### What you need

*   **Fly.io**: An account with a payment card on file. Install the CLI: `curl -L https://fly.io/install.sh | sh` (ensure `~/.fly/bin` is in your `PATH`). Authenticate with `fly auth login`. Alternatively, create an access token in the Fly dashboard (Account → Access Tokens) and export it without leaving it in shell history: `read -rs FLY_API_TOKEN && export FLY_API_TOKEN` (paste token, press Enter) — never put it directly on a command line.
*   **Tailscale**: A tailnet you control.
*   **Cloudflare R2** (Optional but recommended): For database replication and blob storage.
*   **Telegram Bot** (Optional): For built-in notifications.

### Tailscale Setup

You need to configure your tailnet ACLs to allow operators to reach the Hub and to allow the Hub to identify them.

1.  See [OPERATOR-AUTH.md#quick-start-english](OPERATOR-AUTH.md#quick-start-english) for the complete policy example and the first-login check.
2.  In your tailnet ACLs, add `tagOwners` for `tag:clawctl-hub`.
3.  Add the operator grant with app capabilities (e.g. `example.com/cap/clawctl-view`, `-operate`, and `-admin`).
4.  Add an agent-to-Hub network grant on the port you will use (the default example is `8787`).
5.  Generate a new Auth Key in the Tailscale admin panel. Make it **tagged** (`tag:clawctl-hub`), **pre-approved**, **single-use** (the Fly volume will persist the state after the first boot), and **not ephemeral** (an ephemeral node is removed when offline, which would change the Hub's IP). A short expiry (e.g. 1 day) is fine because it is used once.

### Prepare Configuration

Do NOT edit `ops/fly/fly.tailscale.toml` directly in the Git tree. Doing so makes `git describe` produce a `-dirty` version string, which bakes a dirty version into your deployments. Note that `git rev-parse --short HEAD` names the commit you have checked out — check out the commit you mean to deploy.

1.  Copy the file out of the tree:
    ```sh
    mkdir -p ~/clawctl-fly && cp ops/fly/fly.tailscale.toml ~/clawctl-fly/fly.tailscale.toml
    ```
2.  Edit `~/clawctl-fly/fly.tailscale.toml`:
    *   Change `app` to a unique name.
    *   Change `primary_region` to your preferred region (e.g., `iad`).
    *   Set `CLAWCTL_OPERATOR_CAPABILITY_PREFIX` to match your Tailscale ACL capability domain.

### Create App and Volume

Run these commands from the repository root:

```sh
fly apps create <your-app-name>
fly volumes create clawctl_data --region <your-region> --size 3 -a <your-app-name>
```
*Note: `--size 3` creates a 3 GB volume.*

### Set Secrets Safely

Secrets should be passed via stdin to avoid leaking them in your shell history. Create `secrets.env` in `~/clawctl-fly`, not in the repository (keeps it out of git), without exposing it to other users:

1.  Initialize a restricted file:
    ```sh
    install -m 600 /dev/null ~/clawctl-fly/secrets.env
    ```
    Edit it with a terminal editor, e.g. `nano ~/clawctl-fly/secrets.env`. Populate it with one `NAME=value` per line, no quotes, no spaces:
    ```env
    TS_AUTHKEY=tskey-auth-REPLACE-ME
    R2_ACCOUNT_ID=REPLACE-ME
    R2_ACCESS_KEY_ID=REPLACE-ME
    R2_SECRET_ACCESS_KEY=REPLACE-ME
    R2_BUCKET=REPLACE-ME
    # Optional:
    TELEGRAM_BOT_TOKEN=REPLACE-ME
    TELEGRAM_CHAT_ID=REPLACE-ME
    CLAWCTL_REPORT_PING_URL=https://hc-ping.com/REPLACE-ME
    # LITESTREAM_REQUIRED=1
    ```
    *Note: `CLAWCTL_REPORT_PING_URL` is an optional healthchecks.io-style ping sent after each daily report, serving as an off-host deadman switch for a Hub you cannot watch from the same host.*
2.  Import them:
    ```sh
    fly secrets import --stage -a <your-app-name> < ~/clawctl-fly/secrets.env
    ```
3.  Securely delete the file:
    ```sh
    shred -u ~/clawctl-fly/secrets.env
    ```

### Deploy

Deploy using the explicit version of your current Git commit. From the repository root:

```sh
fly deploy . \
  --config ~/clawctl-fly/fly.tailscale.toml \
  --dockerfile ops/docker/Dockerfile \
  --build-target hub-fly \
  --build-arg CLAWCTL_VERSION="$(git rev-parse --short HEAD)" \
  --ha=false
```

Then scale the machine count to precisely 1:

```sh
fly scale count 1 -a <your-app-name>
```

### Find Tailscale IP and Enroll

1.  Find your new machine's Tailscale IPv4 address:
    ```sh
    fly ssh console -a <your-app-name> -C "tailscale ip -4"
    ```
2.  From a tailnet device logged in as a user with operator grants, open `http://<that-ip>:<CLAWCTL_PORT>/` in your browser (e.g., `http://100.x.y.z:8787/`). See [OPERATOR-AUTH.md#quick-start-english](OPERATOR-AUTH.md#quick-start-english) for the first-login check.
3.  Open `http://<that-ip>:<CLAWCTL_PORT>/machines/enrollment` from your own device, create the enrollment, download the bootstrap archive for the endpoint's architecture, and run the install command shown there (see README "Enroll an endpoint").

*Note: Do not run Hub API commands such as `clawctl-hub machines` or `clawctl-hub enroll-token` through `fly ssh console`; they are rejected because the caller is the tagged Hub node (`HUMAN_PRINCIPAL_REQUIRED`). Use the web console or the CLI / `clawctl-operator` from your own tailnet device. See [OPERATOR-AUTH.md](OPERATOR-AUTH.md). Local-only commands (`tailscale ip -4`, `notify-check`, `clawctl-restore-drill`) are fine over ssh.*

Check `http://<that-ip>:<CLAWCTL_PORT>/healthz` and follow the shared verification and backup steps below.

## Cost note

This shape uses one `shared-cpu-2x` machine with 1 GB (`1024mb`) of RAM and a 3 GB volume. This is roughly $8/month (about $0.70/month more than `shared-cpu-1x`, whose 6.25% CPU baseline was too small: after a redeploy resets the Fly burst balance, litestream compaction plus Hub work got the machine quota-throttled) at the time of writing; check the [Fly pricing page](https://fly.io/docs/about/pricing/) for exact current numbers. Cloudflare R2's free tier usually covers the storage and operations needed at the default 10 s sync interval.

## Cloudflare R2 setup (optional)

1.  In Cloudflare dashboard: navigate to **R2 Object Storage** → enable it (Cloudflare asks for a payment method even for the free tier).
2.  Click **Create bucket** and choose a name (e.g. `clawctl-backup`).
3.  Go to **R2** → **Manage API tokens** → **Create API token**.
4.  Set Permissions to **Object Read & Write**, choose **Apply to specific buckets only**, and pick your bucket.
5.  Click **Create API Token**, then copy the **Access Key ID** and **Secret Access Key** (shown once).
6.  Find your **Account ID** on the R2 overview page (also inside the S3 endpoint URL).

*Note: Configuring this single `R2_*` group enables BOTH Litestream DB replication (saving to the `clawctl/litestream/...` prefix, configurable via `LITESTREAM_PATH`) and the Hub's artifact/evidence blob store (saving to the `blobs/` prefix) in the same bucket.*

## Verification, Telegram, and restore drill

1.  Check `/healthz` on your public HTTPS origin, or the literal Tailscale listener for the advanced pack.
2.  Check the logs to ensure there are no startup errors:
    ```sh
    fly logs -a <your-app-name>
    ```
3.  If Telegram is configured, test your notifier (`notify-check` verifies the token and chat via Telegram `getMe`/`getChat` and sends no message). The entrypoint writes `/run/clawctl-notify/notify.env` and exports `CLAWCTL_NOTIFY_ENV` only for the Hub process; an ssh session does not have it. The command must be:
    ```sh
    fly ssh console -a <your-app-name> -C "clawctl-hub notify-check --notify-env /run/clawctl-notify/notify.env"
    ```
4.  If R2 is configured, run the **Restore Drill** to verify Litestream replication (recommend doing this monthly). Fly exposes app secrets as environment variables to `fly ssh console` commands, so the drill can read the R2 settings:
    ```sh
    fly ssh console -a <your-app-name> -C clawctl-restore-drill
    ```
    This restores the latest replica into a fresh temp directory, checks integrity, prints table counts, and cleans up. It never touches the live database.

    **Off-host variant**: On any Linux machine, install Litestream 0.5.x and SQLite 3, put your `R2_*` variables into a `0600` file (`r2.env`), and run:
    ```sh
    set -a; . ./r2.env; set +a; sh ops/fly/restore-drill.sh --config ops/fly/litestream.yml
    ```

    For the full off-host procedure (sandboxing, credentials, comparing with live, pass criteria) see [runbooks/RESTORE-DRILL.md](runbooks/RESTORE-DRILL.md).

## Litestream tuning

You can tune replication parameters by setting these Fly secrets (using the `secrets.env` method).

| Variable | Default | Description | Tradeoff |
|---|---|---|---|
| `LITESTREAM_SYNC_INTERVAL` | `60s` | How often WAL changes sync to R2. | Lower = smaller RPO (data loss window) but higher R2 Class A API costs. |
| `LITESTREAM_SNAPSHOT_INTERVAL` | `24h` | How often a full database snapshot is written. | Lower = faster restore time, but uses more R2 storage and PUTs. |
| `LITESTREAM_RETENTION` | `168h` | How long snapshots and WAL files are kept. | Higher = longer recovery window, but uses more R2 storage. Must be >= snapshot interval. |
| `LITESTREAM_L0_RETENTION_CHECK_INTERVAL` | `5m` | How often Litestream checks for expired, already-compacted L0 files. | Longer intervals reduce R2 LIST requests but leave eligible L0 files in local and remote storage longer. |

Measured on Litestream 0.5.17, the L0 cleanup scans the retained L1 file history on every pass.
Its upstream `15s` default repeats that scan 5,760 times per day, with more LIST
pages as history grows. This image uses `5m` (288 passes per day). This changes
cleanup scheduling only: the `60s` sync interval, compaction intervals, `24h`
snapshot interval, and `168h` snapshot retention remain unchanged. Expired L0
files can remain until the next cleanup pass; they are still removed only after
compaction and the L0 retention period. Set the new variable to `15s` to restore
the previous cadence. Changing the sync interval alone does not change cleanup
polling. Total request savings depend on the backup history and other operations.

After an upgrade, verify the `starting L0 retention monitor` log reports
`interval=5m0s`, run the restore drill above, and compare the bucket's hourly
`ListObjects` counts. The setting requires this version of the image; setting
the environment variable alone on an older image does not change its config.

## Volume layout and Litestream

| Path | Owner | What it is |
|---|---|---|
| `/var/lib/clawctl` | 65532, mode 0700 | SQLite parent. Hub refuses another owner or any group/other bit. |
| `clawctl.sqlite`, `-wal`, `-shm` | 65532 | The ledger. Hub opens it in WAL mode. |
| `clawctl.sqlite.writer.lock`, `.upgrade.lock` | 65532 | Local locks. Not part of the SQLite replica. |
| `clawctl.sqlite.totp.key` | 65532, mode 0600 | Key that seals the admin TOTP secrets. Not part of the SQLite replica; keep a copy in the `CLAWCTL_TOTP_KEY` secret. |
| `agent-bootstrap/<version>/` | 65532 | Agent bundles and standalone policy helpers for Linux, macOS and Windows (amd64 and arm64), plus `SHA256SUMS`. See the [file list](DEPLOY-OSS.md#volume-owner-and-agent-bundles). Seeded once. An existing release is not replaced. |
| `tailscale/` | root, mode 0700 | tailscaled state. Excluded from the chown. |

Litestream and Hub both run as uid/gid 65532, so the database, the WAL, the shared-memory file, and Litestream's sidecar directory stay owned by 65532. Hub refuses other owners.

SQLite settings Hub already uses (`internal/store` open): `journal_mode=WAL`, `foreign_keys=ON`, `busy_timeout=10000`, immediate transactions. The WAL autocheckpoint is SQLite's default (1000 pages). Litestream 0.5 needs WAL. `busy_timeout` of 10 seconds is how long Hub waits if Litestream holds a lock. Litestream copies the whole database when it cannot follow the WAL from where it stopped, for example after a restore or on the first start of a newer Litestream. The image ships Litestream 0.5.17, which lets Hub write during that copy. Litestream 0.5.20 and 0.5.21 hold the write lock for the whole copy, so on a large database Hub stops at start with `database is locked`. `ops/docker/test-litestream-write-lock.sh <litestream binary>` checks a Litestream build for this. `writer.lock` is a separate file. A restored database does not need the old lock file; Hub creates it. Do not copy `tailscale/` into the replica.

On boot, if `clawctl.sqlite` is absent, the entrypoint runs `litestream restore -if-db-not-exists -if-replica-exists` as uid 65532. An existing database is not overwritten. Litestream then runs `replicate -exec` and supervises Hub. If Hub exits, Litestream exits and Fly restarts the machine (`restart` policy `always`). `SIGTERM` goes to Litestream (PID 1), which forwards it so Hub's shutdown can finish and Litestream can flush. `kill_timeout` is 30 seconds.

## Upgrading an existing Tailscale Fly Hub

Before deploying the new image, copy `CLAWCTL_AUTH_MODE = "tailscale"` into the `[env]` section of your existing out-of-tree `fly.toml`. Keep its private service configuration and volume. The entrypoint also auto-detects non-empty persisted Tailscale state or a set `TS_AUTHKEY` when the mode is unset, preserving older deployments. An explicit mode always wins; explicit local mode warns and discards `TS_AUTHKEY`.

## Upgrades

`CLAWCTL_VERSION` is baked into `main.version` and into `agent-bootstrap/<version>/`. Keep an explicit version (e.g. current commit hash) on deploy:

```sh
fly deploy . \
  --config ~/clawctl-fly/fly.toml \
  --dockerfile ops/docker/Dockerfile \
  --build-target hub-fly \
  --build-arg CLAWCTL_VERSION="$(git rev-parse --short HEAD)" \
  --ha=false
```

The init step seeds that version only when its directory is absent. Reusing a version string leaves the already seeded bundles in place without re-seeding. Keep the volume and public URL stable. For the advanced pack, use `--config ~/clawctl-fly/fly.tailscale.toml`; the Tailscale IP stays if the volume stays.

To change installer retention, set `CLAWCTL_KEEP_AGENT_BUNDLES = "2"` in
the `[env]` section of your Fly configuration. Use a whole number from 0 to 50.
When the image seeds its bundles, it keeps its version plus the most recently
installed other versions (two by default, none at `0`). Restarting with that
version present skips cleanup. A rolled-back image restores its own bundles
if they were removed. An invalid count skips cleanup and prints a warning.
The Machine continues starting.

## Troubleshooting

*Note: Never delete the volume. It holds the Hub database and enrollment state; in the advanced pack the Tailscale IP is also the Hub's identity to your agents. If you must move agents to a new Hub, see [MOVE-AGENTS.md](MOVE-AGENTS.md).*

| Symptom | What to check |
|---|---|
| Depot handshake / `failed to list workers` | `deploy.sh` in auto mode retries with `--depot=false`, cleans up new builders, then tries `--local-only` if the classic builder has a transport error and local Docker is usable. If teardown fails, inspect the named builder; do not remove pre-existing builders. |
| MFA says `Pending login expired` | Pending login is bound to the full client IP. Use one keep-alive HTTPS connection when egress changes per TCP connection; `setup-admin.sh` does this for setup and TOTP confirmation. |
| Public UI returns `421` (wrong host) | `CLAWCTL_PUBLIC_URL` must match the browser's HTTPS origin. After a domain switch, use the new domain; the old Host is refused. |
| Public health check failing | Check `fly logs` for startup/config/volume errors; `CLAWCTL_PORT` and `http_service.internal_port` must both be 8787. Probe is GET `/healthz`; it needs no admin session. |
| Setup code absent from logs | Setup is closed once an admin exists; use `/login`. An explicit `CLAWCTL_SETUP_CODE` is never logged. See Autopilot recovery if credentials are lost. |
| All clients share rate limits or one IP | Check trusted proxy CIDRs and `Fly-Client-IP`; defaults trust only fly-proxy IPv4 egress, not 6PN. Empty or incorrect trust uses the proxy peer IP. |
| `both` refused on Fly | Choose `local` or `tailscale`; public wildcard listening cannot supply literal Tailscale WhoIs identity. |
| `TS_AUTHKEY is required` | No state file yet. Set the Fly secret. The key is not echoed. |
| `/dev/net/tun is missing` | The machine is not a Firecracker VM with a tun device. |
| `tailscale up failed` | Auth key tags, `tagOwners`, and `TS_TAGS` (default `tag:clawctl-hub`). |
| Advanced Tailscale listen refused / Hub exits before the DB opens | `CLAWCTL_LISTEN` must be the Tailscale IP from `tailscale ip -4`, not `0.0.0.0`, loopback, or a public IP. There is no auth-bypass flag. |
| Advanced Tailscale `AUTH_SOURCE_UNAVAILABLE` | LocalAPI socket mode `0660`, group 65532, and a running tailscaled. Hub does not trust `X-Forwarded-*`. |
| `Hub cannot read notify file` | Should not happen with the built-in path; verify `/run/clawctl-notify` is owned by `65532:65532` mode `0700` and `notify.env` is mode `0600`. |
| `notify-check: no env file` | Pass `--notify-env /run/clawctl-notify/notify.env`; if the file is missing, the `TELEGRAM_*` secrets were not set when the machine started (`fly secrets list`, then `fly secrets deploy`). |
| Ownership errors on the data dir | Hub and Litestream must be uid 65532. `tailscale/` must stay root. Do not chown the whole volume to root after init. |
| Replication refused at boot | A partial `R2_*` set is a hard error. Unset them all, or set access key, secret, bucket, and endpoint (or account id). |
| `restore-drill: missing required environment variables` | Required replication variables (`R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`, `LITESTREAM_BUCKET`, `LITESTREAM_ENDPOINT`) are not set in the environment. |
| `CLAWCTL_NOTIFY_ENV is already set` | Operator mounted a custom notify file but also passed Fly secrets. Remove one. |
| Restore drill fails integrity check | `restore-drill.sh` reports `integrity check failed`. Corrupted replica or partial upload. Check Litestream logs. |

Build the image locally when Docker is available:

```sh
./ops/docker/smoke-build.sh
```

That builds the `hub-fly` target, checks `tailscaled`, `tailscale`, `litestream`, `clawctl-hub`, and the bundle files, and checks that Tailscale mode fails clearly with no `TS_AUTHKEY`. It also parses both Fly config files. For local-only static validation, run `CLAWCTL_SMOKE_STATIC_ONLY=1 bash ops/docker/smoke-build.sh`; `bash ops/test-fly.sh` uses only local stubs.

### Post-deploy verification retries

A rollout can succeed while an edge connection drops during verification. Each
check gets six attempts by default, with a 10-second total curl timeout per
attempt and 1/2/4/8/8-second backoff (8 seconds maximum). Configure
`--verify-attempts` / `FLY_VERIFY_ATTEMPTS` (1–99) and
`--verify-timeout` / `FLY_VERIFY_TIMEOUT` (1–999 seconds per attempt).
Each check is bounded by attempts × timeout plus the intervening backoffs.
Flags override environment values; dry-run makes no requests.

Every failed observation is retried through that budget, including curl
6/7/28/52/56 (DNS, refused/reset/dropped connection, timeout), HTTP 502/503/504,
and stale or malformed version responses. Logs name the endpoint, attempt,
status/classification, and delay without printing response bodies or curl errors.
`/healthz` must return 200; `/version` must return 200 with a JSON `commit`
matching the full Git HEAD passed to the image build. `/setup` accepts 200
(first run) or 404 (already configured). The existing implicit fly.dev 421
custom-domain guidance remains; an explicit public-origin 421 fails verification.

Exit 2 means **deploy succeeded, verification failed**; exit 1 covers earlier
configuration/provision/build failures. Inspect the deployed app and public
origin, and recheck health and commit before deciding whether another deploy is
needed. Setup logs are read only after all endpoint checks pass.

`deploy.sh` preserves existing machine CPU and memory sizing in its temporary config.
The checked-in `[[vm]]` is a first-deploy default only. Override CPU with
`--vm-size shared-cpu-Nx|performance-Nx` (1..64 CPUs) and memory with
`--vm-memory MEM` (integer `mb` or `gb`, 256..131072mb). Environment alternatives
are `FLY_VM_SIZE` and `FLY_VM_MEMORY`; flags win, and each override replaces only
its corresponding field. Machines that disagree require overrides for the differing
fields. Invalid guest inventory blocks deployment. Dry-run reports the sizing
policy without contacting Fly; existing sizing is resolved on the real run.

## GCP alternative

Fly remains the cheaper default. If you have GCP free credits, see
[Deploy on a GCE VM](DEPLOY-GCP.md) for IAP-only SSH, Cloudflare Tunnel,
R2 replication, and the migration and rollback runbook.
