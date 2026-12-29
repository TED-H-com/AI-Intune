# Intune alignment coverage matrix

A Traditional Chinese original from 2026-12-12 is kept in [INTUNE-COVERAGE-MATRIX.zh-TW.md](INTUNE-COVERAGE-MATRIX.zh-TW.md); this English document is the current one.

`docs/INTUNE-UI-REFERENCE.md` turns that reference manual into a contract for **layout and wording**.
This document is the **feature** half. It assigns every page of the manual to an area, maps each area
to what AI-Intune really has today, and states the gaps.

This is not a claim that AI-Intune implements Microsoft Intune or Microsoft Graph.
It is evidence for deciding what to build next, in place of ordering work by impression.

## 1. Source and counts

- Source: `/mnt/nas/Live_Data/intune.pdf`, 243,902,408 bytes
- SHA-256: `df22679d0ad6f0d6c7c5f1e09d3ece1de3a83c1b20f6f6c863efc5a382a10839`
  (the same hash that `docs/INTUNE-UI-REFERENCE.md` records, checked again on 2026-09-12)
- 6,220 pages and 836 articles. Every page belongs to an article, and no page is left over

**A structural fact that changes the amount of work**: the 836 articles have only 786 distinct titles. 48 titles appear
more than once, and the repeats take up **517 pages**. The whole endpoint security chapter (1,639–1,885) appears again
almost word for word at 3,185–3,431. The credential chapter (1,427–1,481) appears again at 4,112–4,296.
The "What's new" weekly notes (597–670) and (692–765) are two copies of the same article.

So the surface to align with is really **5,703 pages**, not 6,220.

## 2. Areas

Classification is keyword matching. The first area that matches, in priority order, is the primary area, and the rest are recorded as secondary areas.
So "Android app protection policies" lands in Apps, not in Platform-specific.
All 836 articles have a primary area, and 0 are unclassified.

| Articles | Pages | Area | Main page ranges |
| ---: | ---: | --- | --- |
| 123 | 1152 | Endpoint security (Security) | 3860–3964, 3983–4072, 4198–4269, 3436–3502 |
| 124 | 984 | Apps | 2851–3005, 2619–2747, 2503–2591, 2420–2491 |
| 83 | 519 | Enrollment | 1016–1092, 826–886, 892–937, 962–1004 |
| 71 | 510 | Configuration | 1886–1950, 2154–2215, 2088–2148, 1567–1600 |
| 70 | 468 | Third-party integration (Connectors) | 3517–3614, 3623–3695, 3144–3184, 2341–2376 |
| 43 | 366 | Reports and monitoring (Reports) | 4819–4973, 5752–5814, 5839–5862, 5281–5301 |
| 55 | 339 | Roles and tenant (RBAC/Tenant) | 412–496, 5124–5203, 384–405, 4446–4459 |
| 46 | 299 | Platform-specific (Platform) | 2748–2776, 1489–1516, 322–345, 4489–4512 |
| 30 | 267 | Tutorials and planning (Planning) | 6057–6104, 16–48, 248–268, 671–691 |
| 36 | 262 | Intune Suite agents | 5343–5405, 5055–5112, 4991–5041, 4403–4445 |
| 14 | 208 | Release notes | 692–766, 597–670, 5986–5997, 1655–1663 |
| 24 | 158 | Compliance | 3006–3067, 3075–3124, 3843–3859, 280–290 |
| 10 | 131 | Automation API | 5449–5510, 5669–5693, 5728–5738, 5594–5603 |
| 23 | 121 | Update management (Updates) | 4595–4633, 4547–4562, 4566–4579, 1308–1315 |
| 10 | 111 | Network and infrastructure (Network) | 3696–3742, 101–126, 352–375, 3803–3809 |
| 18 | 96 | Education | 6129–6149, 2837–2850, 5969–5979, 1093–1101 |
| 9 | 67 | Troubleshooting (Support) | 5425–5448, 5406–5417, 4395–4402, 177–183 |
| 21 | 65 | Device management (Devices) | 4742–4753, 5922–5931, 4780–4786, 346–351 |
| 15 | 49 | Data and privacy (Privacy) | 5236–5254, 5113–5123, 5220–5230, 6215–6220 |
| 11 | 48 | Conditional access (CA) | 3125–3137, 237–247, 3615–3622, 6165–6170 |

The classifier and the article tables are in `/tmp/ai-intune-pdf-audit/` (`classify.py`, `articles.json`,
`by-area.txt`). They are intermediate files that can be rebuilt, and they are not committed.

## 3. Status definitions

| Status | Meaning |
| --- | --- |
| Delivered | Web, CLI, API, persistence, audit, and tests all exist. An operator can use it today |
| Partial | The core path exists, but specific actions or views are missing. That row lists what is missing |
| Missing | Meaningful for this product, but no path exists at all |
| Not applicable | This product has no such managed object (phones, Apple or Google accounts, third-party MDM). Copying it would only produce an empty shell |

"Not applicable" is a judgment, not a shortcut. The rule in `docs/INTUNE-UI-REFERENCE.md` is:
**do not add a workload just to look like Intune**.

## 4. Matrix

### 4.1 Mapped, and delivered or partly delivered

| Area | AI-Intune destination | Status | What is missing |
| --- | --- | --- | --- |
| Configuration | `/machines/configuration`, `clawctl-hub settings`, `/v1/operator/settings` + `setting-policies` / `setting-assignments` | Delivered | Settings have only two intervals, check-in and measurement. No settings template library, no conflict resolution report, and no per-device column for why an apply failed |
| Compliance | `/machines/compliance`, `clawctl-hub compliance`, `/v1/operator/compliance` + `compliance-policies` / `compliance-assignments` | Delivered | Eight rules cover check-in age, Agent version, applied settings, free disk space, job acceptance, software assignments, AI policy delivery and whether the AI policy is in effect. `software_assignment` uses install status. This rule, `ai_policy_delivered` and `ai_policy_in_effect` affect the verdict only and never withhold jobs. No custom script rules. The only action, `block_jobs`, requires at least one enforceable rule. No compliance trend report. Intune's "notifications to end users" is not applicable: there is no separate end user to push to, because the operator who issues tickets and handles compliance is the person whose devices are managed. Windows being a first-class managed platform does not change this |
| Enrollment | `/machines/enrollment` (including the enrollment limit), `enroll-token`, `POST /v1/operator/enrollment-tokens`, `enrollment-limit`, `/v1/operator/enrollment-limit`, `/reports/enrollment`, `report enrollment`, `GET /v1/operator/enrollment-report` | Delivered | The enrollment report and the enrollment limit are both delivered. The devices the limit counts are the report's denominator. Revoking a ticket or letting it expire does not free a slot; only retiring a device does. Intune's "enrollment notifications" is not applicable: the operator who issues the ticket is the person whose devices are managed, so there is no other end user to notify. Hub check-in does not check the OS family. Linux, macOS, and Windows are all first-class managed platforms |
| Device management (Devices) | `/machines`, `/machines/{id}` (action catalog), `/machines/lifecycle`, `/readiness`, `machine actions` / `machine rename` / `machine notes`, `GET /v1/operator/machines/{id}/actions`, and display-name / notes preview/apply | Partial | The action catalog has fourteen named actions, each with its availability, its consequence, why it is blocked, and the next step. "Sync device data" asks the agent to collect and send a full report when the sync job finishes, without changing any setting. "Collect diagnostics" asks it for a small, redacted bundle of its version, disk space, job progress and recent log lines. `connect` and `open_terminal` run from the web console. `open_terminal` (Open terminal) appears only for the device's assigned user and only on Linux devices, so the assigned user sees at most thirteen rows and everyone else at most twelve. "Accept identity" appears only to an administrator of a device in conflict. "Rename" changes the display name in the Hub registry and updates the labels of unredeemed tickets in the same transaction. "Edit registry notes" changes only the Hub registry, and the receipt and audit do not copy the free text. Both keep the machine ID, the device configuration, and the agent. Intune has 30 named actions (sync, restart, collect diagnostics, remote lock, and so on); sync is now one of ours. Each of the rest still needs its own full vertical slice |
| Apps | `/apps` (store / packages / profiles / assignments / artifacts / fetch / operations / openclaw), `/signins`, `/reports/software`, `/reports/install`, `/reports/profile` | Delivered | The installed-software inventory and per-device install status are both delivered. `/reports/software` answers which tool is installed on which devices, which version each has, which devices lack it, and whether that version number describes the copy that is actually running. `/reports/install` answers whether what I told this device to install matches what I see on it. The assignment intent is the row with the highest revision across the two scopes, machine and channel, and the cells that this device reports as present also answer whether the version seen was measured on the copy that is actually running. That measured-the-wrong-file section and its count come before "assigned differs from seen" on all four surfaces, because those cells compare against a file that nobody is using. `/reports/profile` answers "this profile was published, and then what?", and also answers, for every "visible" cell, whether its version was measured on a copy that nothing runs. The count of wrongly measured devices is a subset of `seen_on`, and the problem cells are counted separately by revision × package version, not folded into a fifth assignment state. The Profiles and Assignments pages now read the same projection. Profiles says, for each version, how many devices are wearing it now, how many retired devices are still on it, and what that cell is. The Assignments registry says, for each device, which version it is wearing now and when and by whom it was assigned. A device with none says "no profile has been assigned yet" instead of staying blank. (On 2026-09-12 the production database had exactly that shape: 1 row in `machine_profiles` and 0 rows in `machine_profile_assignments`, so all five devices landed in that cell.) Uninstall intent is an action: on Linux, an admin can remove the copy of Claude Code, Codex, Grok, Antigravity, BAT Server, the Node runtime, OpenClaw or Hermes Agent that AI-Intune installed, on macOS the copy of Claude Code, Codex, Grok, Antigravity, the Node runtime or OpenClaw, and on Windows the copy of Claude Code, Codex, Grok, Antigravity, the Node runtime or OpenClaw, for one device or a channel, after a review that says per device what will happen (see the [Operator guide](OPERATOR-GUIDE.md#remove-an-app-ai-intune-installed)). The removal is an absent desired state plus a `package-removal` job, and it counts only when the Agent's next measurement no longer finds AI-Intune's folder (for Hermes Agent, whose data stays, its settings file). OpenClaw on the unit the Agent installer wrote, on a Mac from AI-Intune's own LaunchAgent, or on Windows in the gateway task the Agent installer registered (which stays, disabled), is stopped and removed; on a unit of the user's own it is handed back to the user's own install, which must answer before anything is deleted. Hermes Agent is stopped, its image and settings are deleted, and its data stays. The agent registers fourteen job kinds (`noop`, `device-sync`, `openclaw`, `node-runtime`, `hermes-agent`, `claude-code`, `codex`, `grok`, `bat-server`, `antigravity`, `maintenance`, `script_v1`, `package-removal`, `collect-diagnostics`). The Store lists eight packages: Node, OpenClaw, Hermes, Claude Code, Codex, Grok, Antigravity, and Linux BAT Server. Default AI CLIs publishes a pinned profile for each OS in one step. Pinokio is not a catalog package yet. Being listed does not mean that every device has it installed |
| Update management (Updates) | `/updates`, `/deployments`, channel (Canary / Stable) | Delivered | Canary and Stable are update rings with their own pages. A person can pause a ring; an admin sets how long Stable waits after Canary and can skip that wait for one urgent release (expedite). Reports > Update status (`/reports/updates`, `report updates`) lists, for each device, the OpenClaw version its ring asks for, the one it runs, where its last deployment stands and what holds it back |
| Reports and monitoring (Reports) | `/reports` (landing page), `/reports/changes`, `/reports/tickets`, `/reports/enrollment`, `/reports/software`, `/reports/install`, `/reports/updates`, `/reports/profile`, `/machines/{id}/timeline`, `/machines/{id}/data`, eight `.csv` exports, `/audit`, `report list`, `report enrollment`, `report software`, `report install`, `report updates`, `report profile`, `machine timeline`, `machine data` | Delivered | The reports are ten fixed lists. You cannot choose columns or save your own view. No scheduled delivery. The two paged reports (changes and audit) cannot be exported in full |
| Troubleshooting (Support) | `/machines/diagnostics`, `/attention/loops`, Collect diagnostics on `/machines/{id}`, `/jobs/{id}/diagnostics`, `job diagnostics`, `GET /v1/operator/jobs/{id}/diagnostics` | Partial | A noop job proves that the agent runs jobs without changing any setting. "Collect diagnostics" brings back one small, redacted bundle: agent version and platform, uptime, root disk space, job watermarks and the agent's newest 200 log lines. It collects no system logs, files or crash dumps, and it runs no remediation |
| Automation API | `/v1/operator/*` (169 JSON routes), `clawctl-hub` with 30 subcommands | Delivered | The Hub serves an OpenAPI 3.1 description at `GET /v1/operator/openapi.json`, and Tenant > API reference in the console lists every operation from it with its permission and service-token rule. The CLI `usage` summary exists now: `clawctl-hub --help` lists every subcommand |
| Network and infrastructure (Network) | `/settings/tailnet`, `/tenant/network`, [Network requirements](NETWORK-REQUIREMENTS.md) | Partial | Tenant > Network requirements says what a firewall has to allow: the Hub address devices reach, every host a package fetch contacts, and the optional connections each feature opens, from the same table the Hub's fetches use. Nothing tests from a device whether it can reach the Hub; a device that cannot shows as not checking in |
| Roles and tenant (RBAC/Tenant) | Tailnet WhoIs + app capability (view / operate / admin), local account roles (admin / operator / viewer) on `/account/users` and `clawctl-hub set-role`, `/tenant/maintenance`, `/tenant/data`, `/channels`, `/secrets` | Partial | Each local account has one of three fixed roles, and a tailnet user gets View, Operate or Admin from the app capability. No custom roles, no scope tags, no multiple-operator approval, and no tenant status page |
| Intune Suite agents | `/jobs`, `/jobs/{id}`, verifier dispatch | Partial | Activity and evidence exist. No "recommendations", no on-demand device query, and no anomaly report |

### 4.2 Mapped, not built yet

| Area | Why it matters for this product | Status |
| --- | --- | --- |
| Data and privacy (Privacy) | The Hub collects check-ins, observations, job events, and verifications. The manual uses 5,220–5,254 to explain what is collected, how long it is kept, and who gets it. | Delivered (`/tenant/data` and `/machines/{id}/data`) |
| Endpoint security (Security; the baseline part only) | The manual's 3,983–3,985 is titled "Local AI agent baseline - OpenClaw security baseline settings reference", but it points the other way: it is a baseline that **blocks** OpenClaw on Windows endpoints (WSL1 / WSL switches, and two Windows Firewall CSP rules that block outbound `node.exe`). Windows is a first-class managed platform, so these blocking values cannot be product policy. What we can borrow is the shape: a set of named settings, one baseline, and a compliance state for each device. | Missing |
| Platform-specific (Platform) | Linux, macOS, and Windows are all first-class managed platforms. Android, iOS, iPadOS, ChromeOS, and HoloLens are still not applicable. RDP comes later, and it is not the Windows agent. The current state is in the table below: Linux has shipped. On every pull request, CI enrolls the macOS Agent on a GitHub macOS runner (from the build and from the keyed installer, which starts the LaunchAgent) and the Windows Agent on a GitHub Windows runner (from the build and from `install-agent-windows.ps1`, whose S4U scheduled task Task Scheduler must start and restart), and reads each check-in back through a Hub. No package job has run on either platform, and neither Agent has run on someone's own machine for longer than a CI job. | Partial |

Direction, locked: the default library (the four CLIs Claude, Codex, Grok, and Antigravity, plus BAT) is always pinned. Pinokio is optional, pinned at assignment, and upgraded by check + approve. In this tree the Store lists eight packages: Node, OpenClaw, Hermes, and the four default CLIs plus BAT. Default AI CLIs publishes a pinned profile for each OS in one step. Listed ≠ installed. The table below is the state of the code, not hardware acceptance.

| Layer | Linux | macOS | Windows |
| --- | --- | --- | --- |
| Agent | Shipped; linux amd64 / arm64 | darwin amd64 / arm64 cross-compile passes; enrolls and checks in on a GitHub macOS runner in CI | windows amd64 / arm64 cross-compile passes; native probes are wired; enrolls and checks in on a GitHub Windows runner in CI |
| Enrollment | The systemd installer redeems the ticket | CI runs the keyed installer's `install-agent-macos.sh` with no flags; it redeems the ticket, starts the LaunchAgent, and the Hub receives the check-in | Credential ACLs and the Hub bootstrap bundle for both architectures are wired; CI runs `install-agent-windows.ps1`, also over the logon task of earlier releases, and the Hub receives the check-in |
| Service | systemd system unit + explicit unprivileged `User=`; the user manager keeps linger for the runtime units | LaunchAgent; no matching watchdog / CPU / memory limits | An S4U scheduled task for the installing account (starts at boot and at logon, restarts within one minute after it ends, needs no one logged in); no linger / watchdog / CPU / memory limits |
| Check-in | Check-in, heartbeat, and observations are live | XML plist first; for a binary or unreadable plist, identity comes from `sw_vers` with a timeout and an output limit; uptime is wired | NT version, native architecture, CPU, uptime, disk, and memory feed the shared probe; check-in / readiness after a credential restart has a local fixture; CI reads the check-in back on a GitHub Windows runner |
| Evidence | systemd / journal / `/proc` | Memory, 1-minute load, and boot_id from `sysctl`, checked against the Mac in CI acceptance; native measurement of services and logs is still missing | Native resource measurement, MachineGuid candidates, the clawctl-agent scheduled task state, and a one-hour Task Scheduler log summary; load / linger / boot_id stay unknown |
| Profile | Node / OpenClaw / Hermes | Node local HTTP / executor / recovery verified; the Agent installs, upgrades and rolls back OpenClaw as its own LaunchAgent (checked with real `launchctl` on a CI Mac), and the Hub sends a Mac the job once its Agent reports `openclaw_launchd_v1`; Hermes is still Linux only | Node local preview / apply / executor / Hub measurement evidence verified; the Agent installs, upgrades and rolls back OpenClaw in the installer's gateway task (checked on a CI Windows runner), and the Hub sends the job once the Agent reports `openclaw_scheduled_task_v1` and the task is measured; Hermes is still Linux only |
| Packaging | The Hub publishes / downloads the required Linux bundle for both architectures | The Hub can publish / download the full Darwin bundle for both architectures on the existing download route; older Linux-only releases stay readable | The Hub can publish / download the full Windows bundle for both architectures; older Linux-only and Linux+Darwin releases stay readable |

### 4.3 Not applicable

| Area | Pages | Why |
| --- | ---: | --- |
| Third-party integration (Connectors) | 468 | The content is MTD vendors, Jamf, certificate connectors, and NAC. AI-Intune has no third-party MDM or threat defense to connect to. |
| Education | 96 | School tenants, Apple School Manager, student devices. We have no such object. |
| Conditional access (CA) | 48 | It depends on the Microsoft Entra access control plane. AI-Intune's access boundary is Tailnet identity + app capability, already in `/settings/tailnet`. |
| Release notes | 208 | The interface rule in private working notes (not in this public repository): the product interface must not show development history, migration notes, or previews of what is coming. Those belong in the repository docs, not on operator screens. |
| Endpoint security (Security; the rest) | ~1,150 | BitLocker / FileVault / Defender / SCEP / PKCS / VPN / Wi-Fi / attack surface reduction are all full MDM control over end-user devices. Windows as a first-class managed platform means clawctl-agent (service / check-in / evidence / profile), not this whole chapter. |
| Apps (the SDK part) | ~330 | The Intune App SDK and App Wrapping Tool are for third-party app developers, not operator screens. |
| Tutorials and planning (Planning; licensing and trials) | ~80 | Subscriptions, licenses, trials. This product has no billing plane. |

## 5. Build order

Ordered by "real value to this product × how much else it blocks", not by page count in the manual.

1. ~~**Configuration**~~: Delivered. Setting policies, assignments, per-device apply status, audit, and the full set of Web / CLI / API.
   The only evidence of apply status is the digest that the agent sends back. The check-in interval and the logs do not count.
2. ~~**Compliance verdicts**~~: Delivered. Rule policies, assignments, each device's verdict with the result of every rule that produced it,
   audit, and the full set of Web / CLI / API. Rules are built only on facts that the Hub can measure. No rule reads a device's
   own claim about its compliance. The verdict is computed at read time and not stored, because it is a function of the current time.
3. ~~**Noncompliance actions**~~: Delivered. Actions live in the policy document, so they reuse the same preview / confirm / digest /
   audit flow, and the route count does not change. When enforceable rules fail continuously through the grace period, the Hub stops issuing it jobs, and that device is also kept out of
   new deployments (the exclusion reason is `noncompliant`, and the preview summary prints "held back by compliance", not "conflicts" or "lease expired"). Like the verdict,
   the action is computed at read time and not stored, so a device gets its jobs back as soon as its check-ins recover. How long counts as continuous is decided by evidence: the Hub judges again
   only enforceable rules at every check-in inside the grace window. A check-in without an enforceable failure restarts the count. A device that never checked in, or one that cannot be measured, triggers no
   action.
   "Change the channel after the deadline" was evaluated and not built. A channel is a fact that an operator writes, with its own preview and audit.
   Letting a verdict change it would make the verdict and the operator overwrite each other, and it is a stored write, which would destroy the property that
   "recovering clears it automatically".
4. ~~**Device action catalog**~~: Delivered. The fourteen named actions on `/machines/{id}` (connect, open terminal, diagnostic job, sync device data, collect diagnostics, rename,
   edit registry notes, deployment channel, revoke enrollment ticket, retire, restore management, rotate and revoke the Agent credential, and accept identity) are gathered into one catalog, and Web / CLI / API share the same judgment.
   Retire and restore show only the direction that changes the lifecycle. `connect` and `open_terminal` run from the web console.
   `open_terminal` appears only for the device's assigned user and only on Linux devices, so the assigned user sees at most thirteen rows and everyone else at most twelve. Only an administrator of a device in conflict sees accept identity.
   An expired unused ticket blocks **Revoke enrollment ticket** with `enrollment_token_expired`. The device page shows the reason and explains that a new ticket creates a new registration.
   ⚠ The catalog does not judge on its own whether any action can be done. Each available flag reads the preview that guards that write path directly,
   so the catalog never says "you can" and then refuses when you press it. A blocked action gives a typed blocker,
   the current situation, and the next step. A blocker with nothing to handle (no ticket waiting to be revoked) gets no hardcoded next step.
   Retire and restore management list only the direction that changes the state. The catalog lists only the actions for which this operator holds the capability,
   so a view-only operator does not even see the "Actions" section. It added 1 JSON route (`view`),
   and the original catalog added no Web route. The later vertical slices for rename and registry notes each added Web and JSON preview/apply routes.
   They change only the Hub registry, and do not pretend to change the remote hostname or the device configuration.
5. ~~**Report landing page**~~: Delivered. The `/reports` landing page answers three things before you click in: what this report
   counts, how far back it can look, and whether you can take the rows away in full. "How far back" reads this Hub's current
   retention period and takes the smaller of that and the report's limit for a single read. So if you shorten retention, this page changes with it, and the tickets'
   400-day ledger is not described as "this report can see 400 days".
   ⚠ The landing page does not compute any report's numbers again. Three of the four readers page by cursor, and `ListChanges`
   also has a concurrency gate and a time budget. A landing page with numbers would be slower than every report it links to, and it would fail
   for no good reason. Export is offered only for reports that are complete within their range. A paged report exports only the current page, and that file,
   once opened, looks exactly like the whole report.
   The single-device event timeline gathers the story that was spread over four pages into one line: registry (entered the registry, retired), health verdicts, jobs
   (opened, closed), and operator actions, newest first. Every row comes from the reader that its own page already uses, and the timeline
   does not query again on its own, so the job close time it shows is the same one that the job page shows. Each source states
   how many rows it read and whether it read the whole period, so a single total is never taken to mean "this is all that happened in this period".
   The picker, Apply and Export keep the requested 1–30 days. The timeline CSV appends one `incomplete` row per source that has more events.
   For operator actions, the source notice and CSV evidence link to all Audit pages for that device and period.
   Select an operator action to jump to its audit row. **View surrounding entries** keeps the device and time range.
   Two kinds of rows are left out on purpose: raw check-ins (one row a minute of noise; what changes is the state verdict) and the content of
   observations that the agent reports (`/reports/changes` answers that).
   The export contract was reduced to one: a BOM, UTC RFC 3339 times with nanoseconds, an empty cell for no value, every cell guarded against spreadsheet
   formulas, and if the column count or a control character does not match, the file is refused instead of producing one that is roughly right.
   It added 3 HTML / CSV routes and 2 JSON routes (all `view`).
6. ~~**Data and privacy disclosure**~~: Delivered. `/tenant/data` says what this Hub keeps for each device,
   and the single-device page says how many rows it actually keeps now. 20 data categories cover 70 tables with device data. In 10 categories, some or all rows expire by age.
   Each entry lists its contents, source, free text, retention, effect of retirement and where to view it.
   Error records include hourly totals over the device limit. AI usage, disk cleanup and loops list separate periods for different records.
   The per-device page counts undated rows and uses Hub times for the oldest and newest rows. Retirement leaves the cleanup rules in effect.
   It added 3 HTML / CSV routes and 2 JSON routes (all `view`).
7. ~~**Enrollment report**~~: Delivered. `/reports/enrollment` answers one question: did the devices we agreed to manage arrive?
   Issuing a ticket is someone saying plainly "I intend to manage this device", and from that moment the row is in the denominator. Every row in the registry
   lands in exactly one stage: managed, took a credential and never came back, waiting for it to arrive, ticket expired unused, no ticket to use, retired.
   Each comes with one sentence on what it is and one on what to do next. Devices that have not arrived are at the top, and the longest wait comes first.
   The `expected` switch was measured and not built. That column was never changed in production, it is written only when a ticket
   is issued, and making it writable would open another quiet way out of the denominator besides retirement. That is exactly
   what `Machine.InDenominator` (`internal/store/store.go`) explicitly excludes, and it is the shape of the bug that kept agent-03 invisible for seven weeks.
   This report judges no facts on its own: "has it checked in" reads the same projection as the fleet list, and "has the ticket expired" reads the same SQL rule
   as the single-device page, so the two pages never give two answers about the same device.
   It added 2 HTML / CSV routes and 1 JSON route (all `view`).
8. ~~**Enrollment limit**~~: Delivered. The "enrollment limit" on `/machines/enrollment` answers "can this Hub still take
   one more device?", and it can change that answer. The limit is an object that blocks issuing tickets, not a report: the count that blocks someone happens in
   the same writer transaction as issuing the ticket, not by marking the excess rows red on a report afterwards.
   The devices it counts share the same SQL rule and the same Go projection as the enrollment report's denominator, and are not counted twice. If the two counted separately,
   the screen would show "the report says 5 devices, the limit says 4", and neither number could tell you which one is right.
   So revoking a ticket or letting it expire does not free a slot; only retiring a device does. **agent-01 is still in the denominator**.
   No limit is not a limit of 0: a limit of 0 is a real value you can set, and it means nobody may enroll anything more. Removing the limit is an
   upsert, not a row delete, and `revision` only moves forward, so a stale preview cannot become valid again after a limit is set and then removed.
   It added 2 HTML routes (`admin`) and 3 JSON routes (1 `view`, 2 `admin`).
9. ~~**Software inventory**~~: Delivered. `/reports/software` answers "what is installed across the fleet, which version each has, and which devices
   lack it". It reads only the `cli_tool` observations that the Hub already collects. It adds no field where the agent has to say "I did it" about itself,
   and it does not rewrite observations into verdicts: "no observation" and "not installed" are two different things. A "never reported" cell means go look at that device's
   agent, and a "not on this device" cell means go install something. Both clocks (the one the agent measured, the one the Hub received) are kept.
   The only thing it can say is "the newest in this fleet is X, and this device has Y", not "this device should upgrade". This Hub
   has no upstream version source, so that limit ships with the report and is printed on the web console, in the terminal, and in JSON.
   The denominator shares the same registry projection as the enrollment report. Retired devices do not appear and do not decide "which version is newest";
   only a tool that only a retired device had drops out as a whole row. **agent-01 is still in the denominator**, and all six of its cells are "never reported".
   The inventory headline counts tools without reported versions separately. Only tools with one measured version count as consistent.
   The "tool versions" table on the overview now reads the same operator projection, and `internal/web/toolmatrix.go` has been removed.
   ⚠⚠ From `schema_version=2`, every cell answers a second question: **does that version number describe the copy that is actually running?**
   Measured on 2026-09-12 with 5 active devices, 6 tools, and 24 cells with observations, 17 cells had something installed, and **not one cell** could say "the file I read the version
   from is the file that is running": in 4 cells another file was running (on four devices openclaw was measured at
   `~/.local/bin/openclaw`, while `releases/<ver>/…/dist/index.js` was running), in 1 cell the running file was no longer on
   disk (agent-02's agy was measured at 1.2.2, and the process was running `agy.…​.old`), 3 cells could not say which file was running, and
   9 cells found no process running it. On those four devices the two version numbers happened to be the same today, so the screen was right. That was a coincidence.
   Only the first two kinds count toward `misattributed`: "I don't know" is not a finding, and counting it would turn 12 of the 17 cells into to-do items.
   It is independent of `shadowed` (all four of those cells have `shadowed` false), and in the summary and the next steps it comes before
   version mismatches. The overview table marks it too. It does not answer "which copy did the Hub put there". That needs the agent to first report "this file is under my
   release directory" in its observations. No route was added.
   It added 2 HTML / CSV routes and 1 JSON route (all `view`).
10. ~~**Per-device install status**~~: Delivered. `/reports/install` answers one question: does what I told this device to install match what I
   see on it? It compares two things that the Hub itself knows, the last install intent in the ledger and this device's latest
   tool observation, and it adds no field where the agent has to say "I did it" about itself.
   **"What was this device last told to install" takes the row with the highest revision across the two scopes, machine and channel.** The reason is that
   the revision counter is keyed by resource, not by scope, and the agent's MaxSeen follows exactly this rule. Querying only one scope
   gives a report that looks clean but is wrong (that is how the first measurement came up with "4 devices have no install intent").
   The diagnostic `{"kind":"noop"}` is not an install intent, and it must be dropped before the scope is marked as seen.
   A mismatch splits into five answers, each with its own next step, and they are not merged into one "unknown". **"Never assigned" is a first-class positive state**,
   not a blank cell. ⚠⚠ "Assigned is older than seen" is not a failure, and it must not be described as falling behind. The fleet starts from `releases/<ver>/`, and that
   path does not go through deployments, so the sentence "things can be installed by a path other than assignment" ships with the report to every surface.
   The denominator shares the same registry projection as the enrollment report and the software inventory. **agent-01 is still in the denominator**, and its cell is "never assigned".
   It added 2 HTML / CSV routes and 1 JSON route (all `view`).

Each item appears in the navigation only after it is finished under the vertical slice rule in private working notes (those notes are not in this public repository):
Web, CLI, API, persistence, audit, tests, docs, deployment. Finish one before opening the next.

## 6. UI / UX alignment

The layout contract is in `docs/INTUNE-UI-REFERENCE.md`. It comes after the feature gaps are filled,
because the rule in private working notes (not in this public repository) is: **do not draw Intune-shaped navigation for workflows that do not exist**.
The layout consistency check for the existing 189 HTML / BFF / CSV / download routes happens together with the fixes for each row in 4.1, not as a separate round.
