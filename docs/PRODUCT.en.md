# Product overview: AI-Intune

This document says what AI-Intune is, who it is for, and what success looks like. The technical design is in [SPEC.md](SPEC.md). The Chinese original of this overview is [PRODUCT.md](PRODUCT.md). Section numbers match, so a reference such as "PRODUCT.md §5.5" or "Foundation 2" points to the same section in both files.

## 1. In one sentence

AI-Intune is a self-hosted operations console for Linux, macOS, and Windows machines that run AI agents. One person can maintain it. On one page it shows which machines stopped checking in, which run the wrong version, which lost a sign-in, and which have not finished real work for a long time. Every status on that page links to the evidence behind it.

The CLI and backend services use the code name `clawctl`.

### Three product rules

1. **Every operator function and API has a UI.** The CLI exists for automation, diagnostics, and break-glass recovery. No normal workflow may stay CLI-only. The [API surface](API-SURFACE.md) marks the routes that have no UI yet.
2. **The console reads like Intune.** You start from a fleet headline, then drill down through Devices, Apps, Endpoint security, Agents, Reports, Tenant administration, and Troubleshooting + support. Every number links to machines and evidence.
3. **Stay close to upstream tools.** The goal is to hand generic inventory, execution, workflow, credentials, and RBAC to upstream systems such as AWX or Ansible Automation Platform. That adapter does not exist yet. It is step 4 of the implementation order in the [control-plane contract](CONTROL-PLANE-CONTRACT.md#7-current-state-and-implementation-order). AI-Intune writes only desired state, AI agent health semantics, promotion policy, the correlation of the two observations, and the verdict.

The formal boundaries of the API, the CLI, and two-sided verification are in the [control-plane contract](CONTROL-PLANE-CONTRACT.md).

## 2. Whose problem this is

The first user was one operator with a small fleet, inventoried on 2026-09-02:

- Five Linux machines: a home GPU host, three Oracle Cloud VMs, and one office machine. Four of them ran OpenClaw, each at a different version.
- Four Windows clients, where people sat and where credentials and existing monitoring tools lived. Windows is now a managed platform equal to Linux and macOS.
- About 40 agents and subagents spread across those machines.
- About ten personal AI accounts: two or three Claude, two Grok, two GPT, and three Gemini, plus a set of API keys.

These agents did real operations work. On the day of the inventory, the Claude sign-ins on all four remote machines had expired, at 137, 68, and 13 days and one just expired. One VM had a 97% full disk, and its own management agent had written URGENT three times without anyone seeing it.

The problem was never scale. It was visibility. The operator's own words, translated:

> I have no idea which machine runs which version, which ones got logged out, which OpenClaw instances have errors, how much each one used of its API quota, which ones expired and need me to sign in again, which CLI is on the wrong version, or what software needs to be installed. Just finding the right machine to SSH into is killing me.
>
> In the agent era, a lot of errors are silent.

## 3. Two foundations

Every design choice in the project traces back to these two judgments.

### Foundation 1: The problem is "I don't know", not "I can't act"

None of the pain points above asks for more buttons. SSH is painful because you first have to guess which machine is broken. Once you find it, the commands take no time.

So observation comes first, and control can wait. Observation cannot break anything, and it removes most of the pain. This is why Phase 1 was read-only and why the dashboard matters more than batch deployment.

### Foundation 2: Self-reports are not evidence

If a component can say that it is fine, its statement cannot count as evidence. This rule rejects three natural approaches that all produce false green lights:

| Approach | Why it fails |
|---|---|
| Let OpenClaw or an AI agent write a `health.json` that says "I am fine" | A stuck agent can still write "I am fine". |
| Scan logs for keywords such as `429` or `Unauthorized` | The worst errors are, by definition, the ones with no error in the log. |
| Treat a green deployment tool run as "installed" | A green run proves only that SSH connected and the command finished. |

Health has only two valid sources:

1. The machine just finished a real task, and recorded the time, the account it used, and the cost.
2. After the work, a program that is independent of the component under test ran a verification command, and the command passed or failed.

This rule is why `verification_results` is a separate table, why the Hub marks a job `succeeded` only after it checks the evidence, and why credential state is never collapsed into one boolean.

## 4. What success looks like

### 4.1 The one rule for every feature

If a feature does not reduce how often a person must be present, it is decoration.

### 4.2 Measurable outcomes

| Measure | Before | Target |
|---|---|---|
| Time to notice a broken machine | Unknown, usually after the damage | One morning notification, or 10 seconds on the dashboard |
| From "something is wrong" to "on the right machine" | Look up IPs, guess hostnames, open SSH: minutes to tens of minutes | Two clicks on the dashboard |
| OAuth renewal | Sign-ins drop at random times | Known a week ahead and handled in one sitting |
| "Is this machine doing work?" | Only whether the process is alive, which it always is | The time of the last task that really finished |
| Result of upgrading 30 machines | "The command was sent" | "30 verified installed, 3 rolled back, and each one links to its evidence" |

### 4.3 Still in use after three months

The most common way a one-person operations tool dies is neglect, not breakage. A neglected green light is more dangerous than no light, because you still trust it. Two product requirements follow:

- **The Hub sends one message every morning.** With no changes it still sends `alive; 0 changes`, so that a missing message means the Hub is down, not that the day was quiet.
- **Something outside the Hub checks that the message arrived on time.** A Hub that reports its own health is also self-reporting. [`ops/deadman.sh`](../ops/deadman.sh) is that external check, and it must run on another machine.

### 4.4 The complexity ceiling

The upper limit of complexity is what one person can fix alone at midnight. A monitoring system that you are afraid to touch is the same as no monitoring. A design that makes the single maintainer afraid to change it at night is wrong, however correct its architecture is.

## 5. What it is not

These items are out of scope on purpose.

| Not | Why |
|---|---|
| A central wallet for OAuth tokens | If the Hub collected and redistributed tokens, every account's keys would sit behind one dashboard. A breach of the console should cost you a dashboard, not ten accounts. Tokens and model API keys stay on the machine that uses them. |
| A proxy or gateway for AI traffic | Routing the data plane through the Hub would stop all work whenever the Hub is down. Subscription accounts cannot be proxied anyway. The Hub never carries model traffic. |
| A general remote shell | A system that sends arbitrary shell strings is a mass backdoor. Scripts are versioned catalog entries with a digest and a timeout, not free text. The browser terminal is a separate, per-machine action that needs the `operate` capability. |
| A full log platform | The Hub stores platform events: who did what to which machine, when, and with what result. Application logs stay in your existing systems. |
| An AI that fixes things by itself | AI explains and recommends. It does not set status colors, schedule the next job, rotate keys, or switch models. |
| A full MDM | Linux, macOS, and Windows are managed platforms, but there is no DEP, ABM, mobile, or conditional access. RDP comes later and is not the Windows agent. Each OS uses its own service manager: systemd, launchd, or a Windows user scheduled task. |
| A general RMM or asset inventory | AI-Intune copies Intune's management logic, such as detection rules and the check-in model, not its breadth. |

## 5.5 Platform coverage

Linux, macOS, and Windows are all first-class managed platforms. RDP comes later. The table below is what the code in this repository does today. Linux runs in production. On every pull request, CI enrolls the macOS and Windows Agents on GitHub's macOS and Windows runners and reads their check-ins back through a Hub, including the installer each platform's operators use. That proves enrollment and check-in, not package jobs or months of use on someone's own machine.

### Two software libraries

1. **Default, always pinned.** Four CLIs: Claude Code, Codex, Grok, and Antigravity, plus BAT (Connect BAT is the default connection). Each has an intake from its official source, a standard catalog manifest, and an adapter. BAT Server is Linux-only. **Apps > Profiles > Default AI CLIs** publishes one pinned profile per OS in one step: all five on Linux, the four CLIs on macOS and Windows ([App catalog](APP-CATALOG.md#default-ai-clis-profile)).
2. **Pinokio, optional.** The upstream store can float, but an assignment pins the version, and upgrades need a check and an approval. This repository has no Pinokio intake or assignment flow yet.

A package in the catalog is not installed on every machine. Node runtime, Claude Code, Codex, Grok, and Antigravity have package paths for Linux, macOS, and Windows. OpenClaw installs on Linux, on macOS as a LaunchAgent, and on Windows in the scheduled task that the Agent installer registers; Hermes Agent and BAT Server support Linux only. On macOS and Windows these package paths are checked with fixture tests only; no package job has run on those platforms in CI yet. Tokens stay on each machine.

### By operating system

| Layer | Linux | macOS | Windows |
|---|---|---|---|
| Agent | Shipped for `amd64` and `arm64` | Built for `amd64` and `arm64`. Enrolls and checks in on GitHub's macOS runners in every CI run. | Built for `amd64` and `arm64`, with native probes. Enrolls and checks in on GitHub's Windows runners in every CI run. |
| Enrollment | systemd installer redeems a ticket. Keyed installer and one-command join. | Keyed installer from the ticket page. CI downloads it from a Hub, runs `install-agent-macos.sh` with no flags, and the LaunchAgent checks in. | Credential ACL and Hub bootstrap bundles. One-command join. CI runs `install-agent-windows.ps1`, also over the logon task that earlier releases set up, and the Agent checks in. |
| Service | systemd system unit with an explicit unprivileged `User=` | LaunchAgent for the installing user. No watchdog, CPU, or memory limits. | Installing user's scheduled task with S4U logon, started at boot and sign-in and restarted within a minute. Runs whether or not anyone is signed in; CI checks that Task Scheduler starts it outside any sign-in session and again after it stops. No LocalSystem service. |
| Check-in | Check-in, heartbeat, and observation are live | OS identity from `SystemVersion.plist`, falling back to a bounded `sw_vers`. Uptime is measured. | NT version, native architecture, CPU, uptime, disk, and memory through the shared probe |
| Evidence | systemd, journal, and `/proc` | Memory, the 1-minute load and `boot_id` from `sysctl`, checked against the Mac in every CI run. Services and logs are not measured natively yet. | Native resource measurements, a MachineGuid identity candidate, the agent's task state, and a one-hour Task Scheduler log summary. Load and `boot_id` stay unknown. |
| Packages | All adapters | Node runtime, the four CLIs, and OpenClaw as a LaunchAgent. Hermes is Linux-only. | Node runtime and the four CLIs. OpenClaw and Hermes are Linux-only. |
| Bundles | The Hub publishes and serves Linux bundles for both architectures | The Hub can publish and serve Darwin bundles | The Hub can publish and serve Windows bundles |

The Hub registry and catalog schema do not restrict the platform: `machine_registry.os` and `arch` are free text, and `catalog.Platform` has no enum. When no executor fits a platform, the Hub does not create a job.

### Linux

Shipped. Enrollment, check-in, observation, jobs, and verifiers are live. The five Linux machines in the 2026-09-02 inventory were the measured fleet at the time, not a reason to support only Linux.

### macOS

The agent builds for both Mac architectures. On every pull request, CI enrolls it on a GitHub macOS runner twice: once from the build, and once from the keyed installer the ticket page offers, which installs the LaunchAgent for the current user and checks in. **It has not been run for longer than a CI job on someone's own Mac, and no package job has run on macOS yet.**

Done:

- `make cross-darwin` builds Darwin binaries, and `make agent-bundles-darwin` builds the bootstrap bundle with the binary, installer, plist, and `VERSION`.
- `ops/install-agent-macos.sh` installs the binary, enrolls, renders `ops/clawctl-agent.plist`, runs `launchctl bootstrap`, and verifies.
- The probe reads `SystemVersion.plist`. When the file is binary or unreadable, it runs `sw_vers` with a timeout and an output limit. On failure the OS version stays unknown.
- The Node runtime executor supports Darwin `amd64` and `arm64`. Local tests cover preview, apply, pinned jobs, download authorization, success, failure, and retry. These are fixture tests, not proof that Node runs on a Mac.
- Uptime uses the system's continuous clock.
- Memory, the 1-minute load and `boot_id` come from `sysctl`: total memory from `hw.memsize`, available memory from the kernel's available share (`kern.memorystatus_level`, the figure `memory_pressure` prints), load from `vm.loadavg`, and `boot_id` from `kern.bootsessionuuid`, which changes at every boot. CI acceptance on a macOS runner checks the Hub's copy against `sysctl` on the same Mac. A value that cannot be read stays unknown.

Known gaps:

- The plist and the install script run in CI on a fresh runner only, not across a sign-out, restart, or upgrade.
- Several probe sources are Linux-only: `/etc/machine-id`, `systemctl --user`, and `journalctl --user`.
- launchd has no equivalent of `Type=notify`, `WatchdogSec`, `CPUQuota`, or `MemoryMax`.
- The Hermes adapter is Linux-only.

The [macOS validation guide](MACOS-AGENT-VALIDATION.md) lists the steps for a real machine.

### Windows

The agent cross-compiles for `amd64` and `arm64`. Native probes measure the NT version, native architecture, uptime, disk, and memory. MachineGuid is only an identity candidate. When a value cannot be measured, it stays unknown. The probe does not guess Windows 10 or 11 from the build number, and it does not report an emulated process architecture as the hardware architecture.

The agent creates and checks its credential file with a protected DACL for the current user and no inherited entries. The Hub can publish Windows bootstrap bundles with the executable, the scheduled task, and a PowerShell installer. Observation reports the state of the `\clawctl\clawctl-agent` task and a one-hour summary of the Task Scheduler Operational log. On every pull request, CI enrolls the Agent on a GitHub Windows runner, installs it with `install-agent-windows.ps1` over the logon task of earlier releases, and checks that Task Scheduler runs one Agent outside any sign-in session and starts it again after it stops. The Node runtime executor supports Windows, checked by fixture tests only; no package job has run on Windows yet. There is no LocalSystem service, and there are no OpenClaw or Hermes adapters. The [Windows validation guide](WINDOWS-AGENT-VALIDATION.md) lists the steps for a real machine.

## 6. Why build it instead of installing an existing product

Existing device management products such as Intune, Lansweeper, and osquery with Fleet are mature. They share one blind spot. They understand operating systems, not AI agents.

They can answer which packages a machine has, which ports are open, and how much disk is left. They cannot answer these questions:

- "This Claude sign-in expires on Thursday."
- "This machine last finished a real task eight hours ago."
- "Which machine holds this account right now."

Those three questions are this user's whole problem.

The strategy is to borrow capabilities and draw the boundary ourselves. systemd, launchd, or Task Scheduler keeps the process running. Tailscale or public HTTPS carries the network. SQLite stores the ledger, and Prometheus collects metrics. AI-Intune does not rewrite any of these. Nobody had defined what "healthy", "succeeded", and "evidence" mean for an AI agent, and that layer is the one thing this project writes.

The integration tradeoffs are in [SPEC.md §7](SPEC.md#7-open-source-integration-decisions).

## 7. What Intune taught us

The value of Intune is not its left-hand menu, which you can copy in three days. The value is that every item carries the question "how do I know it really succeeded?"

Every Intune app and policy needs a detection rule. The rule names the evidence that a machine sends back to prove that an install happened. Intune does not let you save an app without one. That is why Intune can say "3 of 200 machines failed". It reports that it checked and found 3 wrong machines, not that it sent a command.

AI-Intune copies this rule and makes it stricter. A detection rule must exist, and the rule must also say who produces the answer. The operator defines it, a program independent of the component under test runs it, and the run records the command, the exit code, an output summary, and the verification time.

Intune has no answer to copy for scheduling ten accounts across dozens of machines. That is the one part of this platform that is unique and not fully designed.

## 8. Feature map

The console follows Intune's navigation, because that grouping is sound. Behind every item is the same pipeline:

```
assign desired state → create jobs → run in batches → verify independently → report results → handle exceptions
```

An update only changes a group's target version. No separate mechanism is needed.

The navigation rail today has eight workloads: Dashboard, Devices, Apps, Endpoint security, Agents, Reports, Tenant administration, and Troubleshooting + support. Host readiness sits under Devices, Sign-ins under Apps, Channels and Secrets under Tenant administration, and Attention / Loops under Troubleshooting + support. The table maps the product areas to their status in this repository.

| Area | What it is | Status |
|---|---|---|
| Dashboard | Status slices and the change since yesterday. No logs. | Shipped |
| Devices | The registry, which is the denominator, plus check-ins, detail pages, enrollment, configuration, and compliance. Connect BAT sits at the bottom of the detail page. | Shipped |
| Apps | The default library and the optional Pinokio library. The Store has Node, OpenClaw, Hermes, Claude Code, Codex, Grok, Antigravity, and Linux BAT Server. Every version needs a detection rule and an artifact digest. **Apps > Profiles > Default AI CLIs** publishes one pinned profile per OS in one step. | Shipped, except Pinokio. Removing an app works on Linux, on macOS for Claude Code, Codex, Grok, Antigravity, the Node runtime, and OpenClaw, and on Windows for Claude Code, Codex, Grok, Antigravity, the Node runtime, and OpenClaw. |
| Policies | Central assignment of environment variables and API keys, checked continuously | Not built. Settings policies exist for the check-in and observation intervals only. |
| Scripts | One-time actions from a versioned catalog. A run records only whether it succeeded. | Shipped |
| Deployments | How a rollout went: affected machines, successes, failures, and where it stopped | Shipped |
| Updates | Available versions, the version each canary and stable channel points to, and the update rings, which a person can pause with a reason and where an admin sets how long Stable waits after Canary and can skip that wait for one urgent release | Shipped |
| Reports | The same accumulated results seen from another angle, not a second data set | Shipped |
| Settings | Enrollment, package sources, Tailscale, and permissions | Partly shipped. Each local account has one of three fixed roles: admin, operator, or viewer. There are no custom roles or scope tags. |

### Planned, not built yet

These are part of the design, and none of them is in the code yet:

- **Pinokio library:** optional discovery of community apps, pinned when assigned and upgraded only after a check and an approval ([App catalog](APP-CATALOG.md#default-library-and-pinokio-intake)).
- **Policies:** central environment variables and API keys, checked continuously.
- **AWX or Ansible Automation Platform adapter:** step 4 of the [implementation order](CONTROL-PLANE-CONTRACT.md#7-current-state-and-implementation-order).
- **Hermes and BAT Server on macOS and Windows:** today both install on Linux only.
- **Endpoint security baseline:** a named set of settings with a compliance state for each device ([coverage matrix](INTUNE-COVERAGE-MATRIX.md#42-mapped-not-built-yet)).
- **Reports you shape:** chosen columns, saved views, and scheduled delivery. Today there are ten fixed reports.

**Apps and scripts are separate.** An app has a state, such as installed, not installed, or a specific version, and you can ask for its state at any time. A script is a one-time action. The two are checked in completely different ways.

**BAT is not in the main menu.** Each menu item acts on the whole fleet, and a terminal acts on one machine. Putting them side by side invites you to click into one machine after every red light, which is the firefighting that this product replaces.

**Monitor-only machines.** At enrollment you can choose **Monitor only** for a device that should report health and observations only. Its **Actions** table links to each available form, including registry changes and retirement for administrators. Blocked actions such as credential rotation show their status and next step. Device jobs and terminal access are omitted. The Hub and the agent both refuse jobs (read-only scripts included), the terminal, CLI sign-in, and host or disk changes. No host applier is installed. Changing the management mode needs an admin preview, a confirmation, and an audit reason. When a machine returns to managed mode, its schedules stay paused until a person checks and enables them.

## 9. Delivery principles

1. **Each phase ends with something usable.** At the end of Phase 1 you should open the product every morning, even though it could not write anything.
2. **Every delivered workflow works in the UI.** A phase can deliver less, but it cannot leave a delivered capability shell-only. The data model and API take their final shape from the start.
3. **Build the half that cannot break anything first.** Read-only features have no rollback problems and show results fastest.
4. **Do not write unresolved questions into the spec as if they were solved.** Mark what is unverified as unverified.

## 10. Defaults for the first person who clones this repository

Someone will clone this repository, follow the README, and add their own ten accounts. That person will not read the design debates. They will use the defaults. So the defaults are other people's security floor:

- The agent makes outbound connections only. A managed machine opens no inbound control port.
- OAuth tokens and model API keys do not leave the machine.
- The `bat-server` that AI-Intune installs listens on `localhost` only. The browser terminal reaches it through the agent's outbound link.
- No machine upgrades unless an admin creates a deployment. An admin fetches an exact upstream version first, and the deployment moves through the canary and stable channels.
- A package in the catalog is not installed on every machine. The default four CLIs plus BAT count as delivered only when they are pinned.

A new upstream release of Claude Code, Codex or Grok is only detected and only opens a pull request: Dependabot opens it, and CI checks that the probe and the Agent read the new version ([Fleet AI CLIs](FLEET-AI-CLIS.md#new-upstream-releases)). BAT Server and Antigravity are not watched yet.

A CLI whose version the probe cannot read is still read and reported, and the Hub starts no sign-in for it on that machine until the probe reads the version again ([Fleet AI CLIs](FLEET-AI-CLIS.md#sign-in-from-the-hub)). Installs check the exact version they installed.

If you loosen these defaults, you own the risk.
