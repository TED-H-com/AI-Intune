<p align="center">
  <img src="site/logo.svg" width="88" alt="AI-Intune logo">
</p>

<h1 align="center">AI-Intune</h1>

<p align="center">
  <strong>Know which AI machines actually work.</strong><br>
  A self-hosted control plane for the Linux, macOS and Windows machines that run AI agents and AI coding tools.
</p>

<p align="center">
  <a href="https://github.com/TED-H-com/AI-Intune/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/TED-H-com/AI-Intune/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/TED-H-com/AI-Intune/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/TED-H-com/AI-Intune"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/TED-H-com/AI-Intune"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

<p align="center">
  <a href="https://ted-h-com.github.io/AI-Intune/"><strong>Website</strong></a> ·
  <a href="https://ted-h-com.github.io/AI-Intune/demo/"><strong>Console demo</strong></a> ·
  <a href="docs/README.md">Documentation</a> ·
  <a href="README.zh-TW.md">繁體中文</a>
</p>

<p align="center">
  <a href="https://ted-h-com.github.io/AI-Intune/demo/dashboard.html"><img src="site/screenshots/dashboard.en.png" width="880" alt="The AI-Intune dashboard with a sample fleet of twelve machines"></a>
</p>

## Why AI-Intune

AI agents fail quietly. A process can stay up after its sign-in expired, its runtime changed or its disk filled. AI-Intune answers "what proves this machine is correct?" instead of "did the command run?".

The Hub keeps each claim apart: the last check-in it received, what the agent measured, what was assigned, what each job did and what an independent verifier saw. A machine counts as managed when:

- the Hub received its check-in,
- the pinned version passed verification on the machine, and
- the change is in the audit log.

## What you get

- **Fleet inventory.** Check-ins, operating system, AI CLI versions and sign-ins, disk and processes for every enrolled machine, with a daily summary, Prometheus metrics, and Telegram, Discord or webhook alerts.
- **Attention.** One list of health findings that lasted five minutes, each with its evidence. An admin can acknowledge a finding for up to seven days or defer it for up to 30, with a reason.
- **Enrollment.** One-time tickets and a keyed installer for each Linux or macOS machine, and one PowerShell command for a Windows PC. Each machine gets its own credential, and retirement revokes it.
- **App catalog.** Exact versions of Claude Code, Codex, Grok, Antigravity, the Node runtime and OpenClaw on all three systems, plus Hermes Agent and BAT Server on Linux. Every artifact is checked by SHA-256 and size.
- **Deployments.** Updates roll out in batches through the Canary and Stable rings. The agent verifies each result on the machine and rolls back a failed update.
- **Independent verification.** A verifier on another host checks results with its own credential, and Stable promotion waits for its report.
- **AI roles.** Publish a role and assign it to machines or channels. The Hub signs it, a helper applies it on Linux, macOS and Windows while keeping the user's other Claude Code settings, and receipts show where it is in effect.
- **AI usage.** Claude Code and OpenClaw token counts by machine, with alerts for a daily budget overrun, a high 15-minute rate or a suspected OpenClaw stall.
- **Configuration and compliance.** Versioned settings policies. Compliance uses only facts the Hub measures and can stop new jobs for a machine that stays noncompliant past its grace period.
- **Audit.** Fleet changes are previewed, confirmed, applied once even when retried, and committed together with their audit record.
- **Operator access.** A web console in English and Traditional Chinese, the `clawctl-hub` CLI, a browser terminal to Linux machines, and `clawctl-operator`, an MCP server and CLI for AI operators.

## See it

Every screen below is a page of the [console demo](https://ted-h-com.github.io/AI-Intune/demo/), rendered by the console's own templates from a sample fleet.

| [One machine](https://ted-h-com.github.io/AI-Intune/demo/device.html) | [Deployment](https://ted-h-com.github.io/AI-Intune/demo/deployment.html) |
|---|---|
| <img src="site/screenshots/device.en.png" width="430" alt="One machine: check-ins, AI CLI versions and sign-ins, profile, jobs and actions"> | <img src="site/screenshots/deployment.en.png" width="430" alt="A canary rollout of the OpenClaw gateway with each target's batch, job and verification"> |
| [**AI policy**](https://ted-h-com.github.io/AI-Intune/demo/ai-policy.html) | [**AI usage**](https://ted-h-com.github.io/AI-Intune/demo/usage.html) |
| <img src="site/screenshots/ai-policy.en.png" width="430" alt="AI roles, their assignments and on how many devices each is in effect"> | <img src="site/screenshots/usage.en.png" width="430" alt="Claude Code and OpenClaw token counts by machine with budgets and rates"> |

## How it works

```mermaid
flowchart LR
  ops["Admins and AI operators<br>browser · clawctl-hub CLI · clawctl-operator"]
  hub["clawctl-hub<br>web console · API · SQLite ledger · audit log"]
  linux["clawctl-agent<br>Linux"]
  mac["clawctl-agent<br>macOS"]
  win["clawctl-agent<br>Windows"]
  ops -->|"HTTPS: password and TOTP, or a service token"| hub
  linux -->|"HTTPS, opened by the agent"| hub
  mac -->|HTTPS| hub
  win -->|HTTPS| hub
```

1. **Run the Hub.** One Linux server runs `clawctl-hub` behind Caddy with Docker Compose. The Hub keeps its ledger in SQLite and serves the web console and the operator API.
2. **Enroll machines.** Linux and macOS machines install `clawctl-agent` from a keyed installer, and a Windows PC joins with one PowerShell command. The agent connects out over HTTPS and opens no inbound port.
3. **Assign and verify.** Pin AI CLI versions, assign AI roles and roll out updates. The agent runs typed adapters instead of shell text and verifies each result on the machine. The Hub records the result with the time it received it.

Each plane has its own credential. A machine credential cannot authorize operator requests, and verifiers use a separate one. Model API keys and CLI sign-ins stay on the machine, and the Hub never proxies model traffic. A private deployment can use Tailscale identity instead of local accounts, as [docs/OPERATOR-AUTH.md](docs/OPERATOR-AUTH.md) describes.

## Quick start

To look around first, open the [console demo](https://ted-h-com.github.io/AI-Intune/demo/). To run a Hub on one Linux machine without a domain or Docker, follow [Try it on one machine](docs/AUTOPILOT.md#try-it-on-one-machine).

The recommended production setup is Autopilot: the Hub on one Linux server behind Caddy, with local admin accounts, required TOTP and a public HTTPS name. You need a Linux server with Docker Engine and the Compose plugin, a DNS name that points at it, and inbound TCP ports 80 and 443 open.

```bash
git clone https://github.com/TED-H-com/AI-Intune.git
cd AI-Intune
cp ops/docker/autopilot.env.example ops/docker/autopilot.env
chmod 600 ops/docker/autopilot.env
sed -i "s/^CLAWCTL_PUBLIC_HOST=.*/CLAWCTL_PUBLIC_HOST=hub.example.com/; s/^CLAWCTL_VERSION=.*/CLAWCTL_VERSION=$(git rev-parse --short HEAD)/" ops/docker/autopilot.env
docker compose -p clawctl-autopilot --env-file ops/docker/autopilot.env -f ops/docker/docker-compose.autopilot.yml up -d --build
docker compose -p clawctl-autopilot --env-file ops/docker/autopilot.env -f ops/docker/docker-compose.autopilot.yml logs hub
```

Replace `hub.example.com` with your DNS name. Then:

1. Open `https://hub.example.com/setup` and enter the value of `CLAWCTL_SETUP_CODE` used at startup. If you left it unset, enter the generated code from the current Hub log.
2. Create the admin account, add the TOTP secret to an authenticator app, and save the recovery codes.
3. Open **Devices > Enroll devices**, register a machine, and download its keyed installer for Linux or macOS from the ticket page.
4. On that machine, as the non-root account that will run the agent, extract the archive and run `./install-agent.sh` (`./install-agent-macos.sh` on a Mac).
5. Open the machine page and confirm a new check-in.
6. To install the default AI CLIs, fetch each package under **Apps > Package fetches**, select **Review Default AI CLIs** under **Apps > Profiles**, and assign the profile for the machine's operating system under **Apps > Assignments**. [Default AI CLIs profile](docs/APP-CATALOG.md#default-ai-clis-profile) says where to find each exact version.
7. Open **Jobs** on the machine page. Each job page shows what the agent verified and when the Hub received it.

[docs/AUTOPILOT.md](docs/AUTOPILOT.md) has the full steps, a bare Linux setup with your own reverse proxy, and hosted setups on [Fly.io](docs/DEPLOY-FLY.md#autopilot-on-fly-recommended), an [Oracle Cloud VM](docs/DEPLOY-OCI.md) and [GCP](docs/DEPLOY-GCP.md). Windows machines join with the command in the [Windows guide](docs/WINDOWS-AGENT-VALIDATION.md#one-command-join), and the [macOS guide](docs/MACOS-AGENT-VALIDATION.md) covers Macs. A private Hub reachable only over Tailscale is in the [open-source deploy guide](docs/DEPLOY-OSS.md).

## Platforms and packages

| Part | Linux | macOS | Windows |
|---|---|---|---|
| Hub `clawctl-hub` | amd64, arm64 | — | — |
| Agent `clawctl-agent` | amd64, arm64 · keyed installer | amd64, arm64 · keyed installer | amd64, arm64 · one-command join |
| Packages with typed install and verification adapters | Claude Code, Codex, Grok, Antigravity, Node runtime, OpenClaw, Hermes Agent, BAT Server | Claude Code, Codex, Grok, Antigravity, Node runtime, OpenClaw | Claude Code, Codex, Grok, Antigravity, Node runtime, OpenClaw |

Linux is the production path. On every pull request, CI enrolls the macOS and Windows agents on GitHub's runners, installs and removes packages through real jobs, and reads the results back through a Hub; the [macOS](docs/MACOS-AGENT-VALIDATION.md) and [Windows](docs/WINDOWS-AGENT-VALIDATION.md) guides list each check. New Claude Code, Codex and Grok releases arrive as weekly Dependabot pull requests that CI installs and probes, as [Fleet AI CLIs](docs/FLEET-AI-CLIS.md#new-upstream-releases) describes. The [App Catalog guide](docs/APP-CATALOG.md) covers the adapters, and the [feature inventory](docs/FEATURE-INVENTORY.md) tracks each workflow.

## Download or build

Each [GitHub release](https://github.com/TED-H-com/AI-Intune/releases) attaches prebuilt archives with a signed `SHA256SUMS`: the Hub and `clawctl-operator` for Linux, and the agent for Linux, macOS and Windows. [docs/RELEASE.md](docs/RELEASE.md#verifying-downloads) shows how to verify them.

To build the binaries yourself, use Go 1.27.5 and `make`:

```bash
make build           # build/clawctl-hub, build/clawctl-agent, build/clawctl-operator
make agent-bundles   # Linux agent bootstrap bundles that the Hub serves
```

## Documentation

- [Documentation index](docs/README.md) lists every document under `docs/`.
- [Autopilot](docs/AUTOPILOT.md) installs a public HTTPS Hub and enrolls machines.
- [Operator guide](docs/OPERATOR-GUIDE.md) covers daily console workflows and their CLI commands.
- [AI policy](docs/AI-POLICY.md) explains AI roles, the policy helper, receipts and AI usage.
- [Operator MCP and CLI](docs/OPERATOR-AGENT.md) connects AI operators to the Hub.
- [App Catalog and machine profiles](docs/APP-CATALOG.md) explains packages, profiles and jobs.
- [Open-source deploy guide](docs/DEPLOY-OSS.md) covers storage, backups and the Tailscale-only Hub.
- [API surface](docs/API-SURFACE.md) and the [control-plane contract](docs/CONTROL-PLANE-CONTRACT.md) are the reference for routes and contracts.
- [OpenAPI 3.1 description](docs/openapi/operator-v1.json) of the operator API, checked against the router. A running Hub serves it at `/v1/operator/openapi.json`.
- [Changelog](CHANGELOG.md) records changes by release.

## Security

Report a vulnerability privately as [SECURITY.md](SECURITY.md) describes. The security model for public Hubs, including password storage, lockout, sessions and MFA, is in [docs/AUTOPILOT.md](docs/AUTOPILOT.md#security-model-and-current-limits). Secret handling is in [docs/SECRETS.md](docs/SECRETS.md), and release signing is in [docs/RELEASE.md](docs/RELEASE.md).

## Report a bug

Open an issue with the [bug report form](https://github.com/TED-H-com/AI-Intune/issues/new/choose). Include the output of `clawctl-hub version` or `clawctl-agent version`, the steps and the exact error message. Remove tokens and keys from logs before you paste them. Report a vulnerability privately as [SECURITY.md](SECURITY.md) describes, not in an issue.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) for the build, the checks CI runs and the pull request rules.

## License

AI-Intune is licensed under the [Apache License 2.0](LICENSE).
