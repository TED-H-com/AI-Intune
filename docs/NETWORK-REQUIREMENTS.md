# Network requirements

What a firewall has to allow for AI-Intune. Every connection below is opened
from the side named, so neither the Hub nor a device needs an inbound port
other than the Hub's own listener.

The console shows the same lists under **Tenant administration → Network
requirements** (`/tenant/network`), with the host and port your devices reach
from this Hub's public address and the package fetch hosts one per line, ready
to paste into an allowlist.

## Devices

A device's Agent connects only to the Hub it enrolled with: the console URL in
`CLAWCTL_PUBLIC_URL`, or the Hub's Tailscale address in `tailscale` mode.
Check-ins, jobs, package downloads, evidence uploads and the terminal's
WebSocket all use that one origin. Nothing connects in to a device.

Packages reach a device from the Hub, not from their upstream hosts. The Agent
downloads the bytes the Hub stored and checks their SHA-256 before it installs
them. Two cases reach further:

- **OpenClaw on Linux, macOS and Windows:** the Agent runs `npm install` on the package file it
  got from the Hub. npm fetches any dependencies that package declares from
  the registry npm on the device is set to use, `registry.npmjs.org` unless
  you changed it.
- **`clawctl-agent secrets pull`:** with a Bitwarden provider, `bws` connects
  to the provider's server ([SECRETS.md](SECRETS.md)).

The Agent also talks to BAT Server and OpenClaw on `127.0.0.1`. Those
connections stay on the device and need no rule.

When the Agent's `agent.json` has a `proxy_url`, the Agent sends every Hub
request through that proxy and ignores the environment, `NO_PROXY` included.
On Windows, join's `-Proxy` sets it ([Corporate proxy](WINDOWS-AGENT-VALIDATION.md#corporate-proxy)).
Without it, the Agent uses `HTTPS_PROXY` and `NO_PROXY` of its own service. A
system service does not read a login shell's proxy settings;
[Corporate network](runbooks/CORPORATE-NETWORK.md) checks and repairs that.

## Hub inbound

The Hub listens on `--listen` (`CLAWCTL_LISTEN`, default `127.0.0.1:8770`).
Agents and operator browsers reach it at `CLAWCTL_PUBLIC_URL`, usually HTTPS
on port 443 through a reverse proxy or tunnel. In `tailscale` mode they reach
it on the tailnet at the listen address. The console loads every script, style
and font from the Hub itself, so a browser needs no other host.

## Hub package fetches

When an operator fetches a package (**Apps > Package fetches** or
`clawctl-hub artifact fetch`), the Hub connects to the hosts below over HTTPS
on port 443. A fetch refuses every other host, and follows a redirect only
where this table lists the host it leads to. The table is the one the Hub's
code uses, and a test keeps the two the same.

| Package | Host | What the Hub reads there |
| --- | --- | --- |
| `antigravity` | `antigravity-cli-auto-updater-974169037036.us-central1.run.app` | release manifest |
| `antigravity` | `storage.googleapis.com` | package file |
| `bat-server` | `api.github.com` | release metadata |
| `bat-server` | `github.com` | release asset link |
| `bat-server` | `objects.githubusercontent.com` | release asset (after a redirect) |
| `bat-server` | `release-assets.githubusercontent.com` | release asset (after a redirect) |
| `claude-code` | `downloads.claude.ai` | release manifest and package file |
| `codex` | `releases.openai.com` | release manifest and package file |
| `grok` | `registry.npmjs.org` | package metadata and package file |
| `hermes-agent` | `auth.docker.io` | pull token |
| `hermes-agent` | `production.cloudfront.docker.com` | image layers (after a redirect) |
| `hermes-agent` | `registry-1.docker.io` | image manifest and layers |
| `node-runtime` | `nodejs.org` | checksums and package file |
| `openclaw` | `registry.npmjs.org` | package metadata and package file |

Allow only the rows of the packages you fetch. Fetches go through the proxy in
`HTTPS_PROXY` when the Hub starts with one, and the checks above stay the same
through it ([Outbound proxy](APP-CATALOG.md#outbound-proxy)).

## Hub optional connections

Each of these exists only when you turn on the feature in the second column.

| Host | Feature | Setting |
| --- | --- | --- |
| `api.telegram.org` | Telegram notifications and channels | the notify env file ([DEPLOY-OSS.md](DEPLOY-OSS.md#notifications)), [CHANNELS.md](CHANNELS.md) |
| `discord.com` | Discord channels | [CHANNELS.md](CHANNELS.md) |
| the webhook URL you set | webhook notifications and channels | the notify env file, [CHANNELS.md](CHANNELS.md) |
| the ping URLs you set | daily report heartbeat | `CLAWCTL_REPORT_PING_URL`, `CLAWCTL_REPORT_PING_FAIL_URL` ([HUB-SETTINGS.md](HUB-SETTINGS.md#variables-without-a-flag)) |
| `api.github.com` | error issue filer | `ERROR_ISSUES_ENABLED` ([HUB-SETTINGS.md](HUB-SETTINGS.md#error-issue-filer)) |
| `api.tailscale.com` | Tailscale keys for Linux joins | `CLAWCTL_TAILSCALE_OAUTH_CLIENT_ID` and `CLAWCTL_TAILSCALE_OAUTH_CLIENT_SECRET` |
| the R2 or S3 endpoint you set | object storage for blobs | `R2_ENDPOINT` or `S3_ENDPOINT` ([HUB-SETTINGS.md](HUB-SETTINGS.md#object-storage)) |
| the Bitwarden server, `vault.bitwarden.com` by default | Bitwarden secret provider | `CLAWCTL_SECRETS_CONFIG` ([SECRETS.md](SECRETS.md)) |

These connections use the proxy in `HTTPS_PROXY` too, except Bitwarden, where
the `bws` program makes its own connection.

## What AI-Intune does not cover

The apps AI-Intune installs make their own connections once they run, for
example to sign in or to reach their model service. Those follow each app's
own requirements. So do Tailscale and time sync on the device.
