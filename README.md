<p align="center">
  <img src="site/logo.svg" width="88" alt="AI-Intune logo">
</p>

<h1 align="center">AI-Intune</h1>

<p align="center">
  <strong>Self-hosted, evidence-first control for the machines that run AI coding agents.</strong>
</p>

<p align="center">
  <a href="https://github.com/TED-H-com/AI-Intune/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/TED-H-com/AI-Intune/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/TED-H-com/AI-Intune/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/TED-H-com/AI-Intune"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/TED-H-com/AI-Intune"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

<p align="center">
  <a href="https://ted-h-com.github.io/AI-Intune/">Website</a> ·
  <a href="README.zh-TW.md">繁體中文</a> ·
  <a href="docs/README.md">Documentation</a>
</p>

## What it is

AI-Intune is a self-hosted control plane for a fleet of Linux, macOS, and Windows machines that run AI coding agents such as Claude Code, Codex, and OpenClaw. It is for the operator or platform team that keeps those machines working: signed in, on the right versions, and doing useful work.

AI agents fail quietly. A process can stay alive after its sign-in expired, its runtime changed, or its disk filled. AI-Intune answers the question "what proves this machine is correct?" instead of "did the command run?". The Hub records each claim separately: the last check-in it received, what the Agent measured, what was assigned, what each job did, and what an independent verifier saw. A deployment counts as done only when a check proves the endpoint reached the intended state.

## Core capabilities

- **Fleet inventory.** A named register of every enrolled machine with check-in history, operating system facts, versions, storage, processes, and CLI sign-in state. A software report shows which tools are installed where, at which versions, and which machines never reported. Prometheus metrics, a daily summary, and Telegram, Discord, or webhook notifications are built in. A critical disk alert is sent again every six hours until an admin acknowledges it or the space is back. With error ingest on, **Reports → Error records** shows the errors Agents upload: the most frequent ones, the machines they affect, and each record.
- **Attention.** One list of the machines with a health finding that has lasted five minutes, such as a machine that stopped reporting, a disk that is running out of space, or an identity conflict, each with its evidence. An operator requests a device sync and checks the new evidence. An admin can acknowledge a finding for up to seven days or defer it for up to 30, with a reason. Both decisions pause reminders and leave the health verdict and the fleet counts unchanged. Reminders resume at the deadline, or sooner if the finding becomes more severe. The dashboard counts the items that need action, and the daily summary puts the machines whose open findings all have a decision on one line.
- **Enrollment.** One-time enrollment tickets, a keyed Linux or macOS installer for each machine, Windows join codes, a fleet-wide enrollment limit, and retirement that revokes a machine's credential. After a machine is rebuilt or replaced, an admin accepts its new identity; the Hub keeps the identity history and reports a conflict again if another identity appears.
- **[AI roles](docs/AI-POLICY.md).** Publish a role and assign a revision to a machine or channel. The Hub signs and delivers each machine's policy at check-in.
- **Policy helper.** On Linux, macOS, and Windows, the helper applies the role and preserves the user's other Claude Code settings.
- **Policy receipts.** **Delivered**, **Applied**, and **Checked** show whether each machine's role is **In effect**. Compliance rules can require delivery alone or the role in effect, and Attention flags rejected policies, unsafe or changed files, and files that need a takeover. The [design note](docs/design/ai-group-policy.md) describes the whole flow.
- **Managed file recovery.** An admin can review and approve a restore, takeover, or re-creation of one managed file at a time.
- **AI usage.** Reports show Claude Code tokens and sessions alongside OpenClaw scheduled runs, failures, and tokens. Usage lights and alerts flag a daily budget overrun, a high 15-minute rate, or a suspected OpenClaw stall.
- **Configuration and compliance.** Versioned settings policies assigned to machines or channels. A machine counts as applied only when its Agent reports the exact settings digest the Hub resolved. Compliance rules use only facts the Hub measures, and can stop new jobs for a machine that stays noncompliant past a grace period.
- **App catalog and deployments.** Content-addressed artifacts checked by SHA-256 and size, immutable package manifests and machine profiles with dependency resolution, and leased jobs that stage, activate, verify, and roll back. Deployments move through Canary and Stable rings in batches: an operator can pause a deployment or a whole ring, an admin sets how long Stable waits after Canary and can let one version skip that wait with a reason, and the update report shows where every machine stands. One **Default AI CLIs** action publishes a pinned profile for each operating system: Claude Code, Codex, Grok, and Antigravity everywhere, plus BAT Server on Linux.
- **App removal.** Remove an app that AI-Intune installed from one machine or a channel. The review names what goes and what stays, such as OpenClaw's own settings and data in `~/.openclaw`, and a job that changed nothing reads as rejected, not done.
- **Independent verification.** Verifiers run on another host with their own credential. Stable promotion waits for their report, and the job page shows their verdict apart from the executor's.
- **Audit and recovery.** Fleet changes such as enrollment, deployments, app removal, policy and profile assignment, disk cleanup, and retirement go through preview, confirm, and apply with an idempotency key, and the change commits with its audit record in one transaction. Account, password, MFA, and service token changes write their audit record in the same transaction as the change. Retention maintenance, backup restore drills, and CSV report exports are part of the console.
- **Operator access.** Local accounts with an admin, operator, or viewer role. A web console, the `clawctl-hub` CLI, a browser terminal to each Agent, and `clawctl-operator`, an MCP server and CLI for AI operators. On a public Hub it signs in with a scoped service token.

These packages have typed install and verification adapters today:

| Package | Platforms |
|---|---|
| Claude Code, Codex, Grok, Antigravity, Node runtime, OpenClaw | Linux, macOS, Windows (`amd64`, `arm64`) |
| Hermes Agent, BAT Server | Linux (`amd64`, `arm64`) |

A pin file records the Claude Code, Codex and Grok releases the probe was last checked against. Dependabot checks every week and opens a pull request for a new release, and CI installs it there, running only the install scripts the pin file names, and checks that the probe and the install check read its version. See [Fleet AI CLIs](docs/FLEET-AI-CLIS.md#new-upstream-releases).

The Agent runs on all three operating systems. Linux is the production path. On every pull request, CI enrolls the macOS and Windows Agents on GitHub's macOS and Windows runners and reads their check-ins back through a Hub. On macOS, CI also installs from the keyed installer and its LaunchAgent checks in. On Windows, CI also installs with `install-agent-windows.ps1`, checks that Task Scheduler runs the Agent outside any sign-in session and starts it again after it stops, and watches the signed-in desktop while the Agent runs: no window opens there, and an upgrade closes the console window an earlier installation left open. On both runners the Hub then sends real package jobs: the Agent removes an AI CLI and the Node runtime, and installs, upgrades, rolls back and removes a stand-in OpenClaw on the Node runtime the Hub installed, with the runner's real npm; its gateway runs under launchd on the Mac and Task Scheduler on Windows. The [App Catalog guide](docs/APP-CATALOG.md) describes the adapters, and the [feature inventory](docs/FEATURE-INVENTORY.md) tracks each workflow.

## Quick start

The recommended production setup is Autopilot: a Hub on one Linux server behind Caddy, with local admin accounts, required TOTP, and a public HTTPS name. Endpoints connect out over HTTPS and need no inbound port and no VPN.

You need a Linux server with Docker Engine and the Compose plugin, a DNS name that points at it, and inbound TCP ports 80 and 443 open. To try AI-Intune first on one Linux machine, with no domain or Docker, follow [Try it on one machine](docs/AUTOPILOT.md#try-it-on-one-machine). It starts from a release download or from source.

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
4. On that machine, as the non-root account that will run the Agent, extract the archive and run `./install-agent.sh` (`./install-agent-macos.sh` on a Mac).
5. Open the machine page and confirm a new check-in.
6. To install the default AI CLIs, fetch each package under **Apps > Package fetches**, select **Review Default AI CLIs** under **Apps > Profiles**, and assign the profile for the machine's operating system under **Apps > Assignments**. [Default AI CLIs profile](docs/APP-CATALOG.md#default-ai-clis-profile) says where to find each exact version.
7. Open **Jobs** on the machine page. Each job page shows what the Agent verified and when the Hub received it.

[docs/AUTOPILOT.md](docs/AUTOPILOT.md) has the full steps, a bare Linux setup with your own reverse proxy, and hosted setups on [Fly.io](docs/DEPLOY-FLY.md#autopilot-on-fly-recommended), an [Oracle Cloud VM](docs/DEPLOY-OCI.md), and [GCP](docs/DEPLOY-GCP.md). To enroll Windows machines, use the join command in the [Windows guide](docs/WINDOWS-AGENT-VALIDATION.md#one-command-join). For macOS, see the [macOS guide](docs/MACOS-AGENT-VALIDATION.md). A private Hub reachable only over Tailscale is an advanced option in the [open-source deploy guide](docs/DEPLOY-OSS.md).

To build the binaries yourself, use Go 1.27.5 and `make`:

```bash
make build           # build/clawctl-hub, build/clawctl-agent, build/clawctl-operator
make agent-bundles   # Linux Agent bootstrap bundles that the Hub serves
```

Each [GitHub release](https://github.com/TED-H-com/AI-Intune/releases) attaches prebuilt archives with a signed `SHA256SUMS`: the Hub and `clawctl-operator` for Linux, and the Agent for Linux, macOS, and Windows. [docs/RELEASE.md](docs/RELEASE.md#verifying-downloads) shows how to verify them. To run a Hub from these archives without Go or Docker, follow [Try it on one machine](docs/AUTOPILOT.md#try-it-on-one-machine).

## Architecture

```text
 Operator: browser, clawctl-hub CLI, clawctl-operator (MCP)
        |  HTTPS: session cookie + TOTP, or scoped service token
        v
 clawctl-hub ---- SQLite ledger, content-addressed artifacts, audit
        ^
        |  HTTPS, opened by the endpoint: one-time enrollment token, then a per-machine bearer
 clawctl-agent on each Linux, macOS, or Windows machine
```

- **`clawctl-hub`** is the control ledger, web console, and API. It keeps the ledger in one SQLite database and the error records Agents upload in a second one beside it, with optional R2 or S3 storage for artifacts.
- **`clawctl-agent`** is a static Go binary on each endpoint. It checks in, measures the machine, runs jobs through typed adapters, and verifies the result. It opens every connection itself, so endpoints expose no control port. It records each failure once in a local error log, under one of five codes, and counts the calls a Hub does not answer as one condition.
- **`clawctl-operator`** is a CLI and MCP server over the Hub's operator API.

Each plane has its own credential. A machine bearer cannot authorize operator requests, and verifiers use a separate bearer. Model API keys and CLI sign-ins stay on the endpoint, and the Hub never proxies model traffic. A private deployment can replace local accounts with Tailscale identity and capability grants, as described in [docs/OPERATOR-AUTH.md](docs/OPERATOR-AUTH.md).

## Security

Report a vulnerability privately as described in [SECURITY.md](SECURITY.md). The security model for public Hubs, including password storage, lockout, sessions, and MFA, is in [docs/AUTOPILOT.md](docs/AUTOPILOT.md#security-model-and-current-limits). Secret handling is in [docs/SECRETS.md](docs/SECRETS.md), and release signing is in [docs/RELEASE.md](docs/RELEASE.md).

## Documentation

- [Documentation index](docs/README.md) lists every document under `docs/`.
- [Autopilot](docs/AUTOPILOT.md) installs a public HTTPS Hub and enrolls machines.
- [Operator guide](docs/OPERATOR-GUIDE.md) covers daily console workflows and their CLI commands.
- [Operator MCP and CLI](docs/OPERATOR-AGENT.md) connects AI operators to the Hub.
- [App Catalog and machine profiles](docs/APP-CATALOG.md) explains packages, profiles, and jobs.
- [Open-source deploy guide](docs/DEPLOY-OSS.md) covers storage, backups, and the Tailscale-only Hub.
- [API surface](docs/API-SURFACE.md) and the [control-plane contract](docs/CONTROL-PLANE-CONTRACT.md) are the reference for routes and contracts.
- [OpenAPI 3.1 description](docs/openapi/operator-v1.json) of the operator API, checked against the router. A running Hub serves it at `/v1/operator/openapi.json`.
- [Changelog](CHANGELOG.md) records changes by release.

## Report a bug

Open an issue with the [bug report form](https://github.com/TED-H-com/AI-Intune/issues/new/choose). Include the output of `clawctl-hub version` or `clawctl-agent version`, the steps, and the exact error message. Remove tokens and keys from logs before you paste them. Report a vulnerability privately as [SECURITY.md](SECURITY.md) describes, not in an issue.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) for the build, the checks CI runs, and the pull request rules.

## License

AI-Intune is licensed under the [Apache License 2.0](LICENSE).
