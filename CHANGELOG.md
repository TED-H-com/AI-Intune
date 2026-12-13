# Changelog

All notable changes to AI-Intune are recorded here.
The format follows [Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/),
and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Each release gets a section headed `## [vX.Y.Z] - YYYY-MM-DD`.
The release workflow reads that section as the release notes, so keep the heading in exactly that shape.

## [Unreleased]

### Added

- An OpenAPI 3.1 description of the operator API in `docs/openapi/operator-v1.json`, served by the Hub at `GET /v1/operator/openapi.json` with the same sign-in or service token as other reads. It covers every operator JSON route with parameters, request bodies, success responses, the shared error envelope and both security schemes; tests fail when the router and the document disagree, or when a Hub response for machines, machine evidence, jobs, deployments, compliance, the software report or stale machines carries a field the document does not describe.
- Operators can rotate or revoke an enrolled Agent's credential from the device page, `clawctl-hub machine credential`, or the operator API, each with preview, reason, idempotent apply and audit. A rotated Agent switches to its new credential at its next check-in and the old one stops working 10 minutes after the new one is first used; revocation needs the device's name typed and refuses the Agent at once, showing "Credential revoked" until it is enrolled again with a new ticket. An Agent too old to rotate keeps working, and the device page shows the rotation waiting for an Agent update.

### Changed

- The enrollment, per-device installation, software inventory and profile reports, and the reports index, now give their headlines, states, next steps and limits in English in the operator API, `clawctl-hub report` and the CSV exports, and the CSV column headers are English; column order, field names, state codes and numbers are unchanged. The Traditional Chinese console still shows these reports in Chinese, and a test fails if Chinese text returns to those operator sources. The operator CLI and the Hub must run the same release, as before, because the CLI checks each report sentence against its own.
- The Hub now writes device state reasons and findings, compliance and setting-policy verdicts, bat-server connect reasons and the daily report (`clawctl-hub report`, `GET /v1/operator/daily-report`, notifications) in English, and durations read `45s`, `2m`, `1.5h` or `3d`. The Traditional Chinese console still shows each reason in Chinese, durations included, from catalog text matched to the reason's parts; reasons stored in the earlier Chinese wording still show as written, and a test fails if Chinese text returns to these packages.
- The Hub's channel, assigned user, registry notes, rename, Tailnet ignore, retention cleanup and restore drill refusals, its audit markers, and the reasons it records for dead signals, overlapping agents, OpenClaw silent failures and deployment events are now in English, and the Traditional Chinese console words them from its own catalog. Deployment events carry key=value evidence. Replays and audit readers still accept rows written in the earlier wording, and a test fails if they stop.
- Promotion lock reasons, catalog package and machine profile publication, machine profile assignment, deployment control, artifact fetch, configuration and compliance policy, and terminal session refusals and reasons are now English in the operator API, `clawctl-hub` and the audit log, and the console shows each in English or Traditional Chinese by its typed code; receipts and audit rows written before keep replaying with their earlier Chinese wording.
- Device actions, deployment blockers and outcomes, the enrollment limit, compliance grace periods, the ticket CSV, the event timeline and the data disclosure now speak English in the operator API, `clawctl-hub` and CSV exports; the console shows the same words in English and its own Chinese in zh-Hant. Upgrade `clawctl-hub` CLI and Hub together.

### Fixed

- First-run rough edges from the README walkthrough: an Apps fetch preview says whether the package source was unreachable or has no such version, an AI CLI sign-in check reads Not assigned instead of Fail on a machine whose profiles do not install that CLI, a Hub without Tailscale says Tailnet discovery is off instead of showing an error, the Traditional Chinese Apps Profiles and Assignments views no longer mix in English names, every `clawctl-hub` subcommand answers `--help`, new authenticator entries are named AI-Intune Hub, the Agent removes a used enrollment token file, and the setup, sign-in, account, and identity check pages send `Content-Language: en`.
- First-run rough edges from the README walkthrough, part 2: the Hub fetches packages through `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` with every intake rule kept, and the fetch page links to where each package lists its versions; a diagnostic job says it changes nothing instead of naming `openclaw/openclaw`; the Agent no longer logs BAT Server and orphan scope errors on a machine without AI CLIs; the device page's readiness panel speaks Traditional Chinese; Prometheus alert text and the Grafana dashboard are in English; and `clawctl-agent verify` reads a credential file the Agent has just replaced.

### Security

- Console and account pages no longer use inline `style` attributes, so the Hub's Content-Security-Policy now allows only the console's own stylesheet, by its sha256 hash, instead of `style-src 'unsafe-inline'`; the terminal page keeps `'unsafe-inline'` because xterm.js styles itself at run time. Pages look the same, except that the language switch is now a full 36px touch target, the danger red is a shared token, and phone layouts follow the 760px breakpoint only.

## [v0.1.0] - 2026-12-12

The first release of AI-Intune.

### Added

- Hub, Agent, and operator CLI for a self-hosted fleet of AI CLI hosts on Linux `amd64` and `arm64`, with macOS and Windows Agents.
- Fleet inventory from Agent check-ins: machine facts, versions, storage, processes, credential observations, software inventory, change reports, audit trail, and Prometheus metrics.
- One-time enrollment tokens, authenticated bootstrap downloads checked by size and SHA-256, and local admin sessions with MFA or Tailscale capability-based operator authentication.
- Versioned settings policies and compliance rules computed from facts the Hub measures, with an optional job block after a grace period.
- A per-machine action catalogue shared by the console, `machine actions`, and the operator API.
- A content-addressed artifact store, immutable package manifests and machine profiles, leased jobs with staged activation, verification, and rollback, and canary and stable deployment channels.
- Signed multi-arch Hub images on GHCR with SBOM and provenance attestations.
- The enrollment ticket page offers a keyed macOS installer for `arm64` and `amd64`; `./install-agent-macos.sh` reads the embedded Hub URL and enrollment token, and CI installs a Mac with it (#219).
- A Disk cleanup console page (`/tenant/disk-clean`) that lists disk-clean profiles and rollouts and lets an admin run the whole rollout from the browser: publish a profile, dry-run it, start a one-device canary, then continue to the rest or abandon, each with a review page, a frozen digest and one idempotency key (#220, #224).
- Console pages for the verifier registry under Tenant administration > Verifiers: list, detail, register with a preview and a bearer shown once, and revoke with a preview and a typed name (#216).
- A GitHub Release for each version tag: the Hub and the operator CLI for Linux `amd64` and `arm64`, the Agent for Linux, macOS, and Windows, and the six bootstrap bundles, with a `SHA256SUMS` file signed by cosign. `docs/RELEASE.md` explains how to check the checksums and the signature (#196).
- The console follows the browser language: a saved choice first, then `Accept-Language`, then English. The enrollment path, enrollment results, ticket revocation, the device table, the dashboard, and the device page are in English and Traditional Chinese (#197, #209, #215, #218, #223).
- A one-step Default AI CLIs machine profile for Linux, macOS, and Windows, built from the newest stored package versions, with a preview and a typed confirmation (#207).
- A read-only list of stale registry rows (never enrolled, or never reporting) in the console, the operator API (`GET /v1/operator/stale-machines`), the CLI, and MCP, with a link to each machine's retire flow (#195).
- CI enrolls real Agents on hosted macOS and Windows runners and requires each to report Online (#206).
- A product site with a live console demo built from the console's own pages, English product and security overviews, and security, contributing, and code of conduct guides (#193, #204, #208).

### Changed

- The console navigation shows the eight workloads of the admin center: Host readiness moved under Devices, Sign-ins under Apps, Channels and Secrets under Tenant administration, and Attention / Loops under Troubleshooting + support. Every page keeps one workload and rail item selected, disk and review pages included, and rail labels follow the console language (#254).
- The Hub now answers in English everywhere outside the console: operator API and machine API error messages, `/metrics` HELP text and error bodies, `clawctl-hub` subcommand output, log lines and Hub journal entries. Error codes, field names and HTTP statuses are unchanged. The page the Hub boundary returns when it refuses a browser request (cross-origin write, wrong address, sign-in unavailable) follows the browser language, and a test fails if Chinese text returns to the Hub's sources (#252).
- The Hub's device sync, diagnostic, lifecycle, enrollment ticket and limit, and verifier refusals, and the audit lines it writes for them, are now in English; the Traditional Chinese console keeps its own sentences. Replays still accept receipts and audit rows written in the earlier wording, and a test fails if they stop (#253).
- The Agent now writes its probe reasons, install and job errors, and unit summaries in English, so an English device page shows no Chinese from an upgraded Agent. The Hub still accepts the Chinese device-sync evidence that earlier Agents send, and a test fails if Chinese text returns to the Agent's sources.
- A device's Event timeline (`/machines/{id}/timeline`) and Data (`/machines/{id}/data`) pages and the Data disclosure page (`/tenant/data`) now follow the browser language: an English browser sees them in English, including each event, category, retention and refusal, and a Traditional Chinese browser sees what it saw before. The operator API JSON and the CSV exports are unchanged (#243).
- The job list, job evidence, terminal, and diagnostics pages, their error bodies, and the terminal's connection messages now follow the browser language; job states and phases keep their stored codes and only their labels change (#246).
- The device rename, notes, assigned-user, lifecycle, verifier-assignment, and Tailnet review pages, the registry cleanup, Tailnet, and Waiting to join pages, and the pages that refuse a device, compliance, configuration, or Apps form now follow the browser language. Refusal pages no longer switch to Traditional Chinese, and their status codes and API error codes are unchanged (#238).
- The Go module path is now `github.com/TED-H-com/AI-Intune`, the repository's own path, so `go install github.com/TED-H-com/AI-Intune/cmd/clawctl-hub@latest` resolves.
- Go 1.27.5 and current `golang.org/x/crypto`, `x/net`, `x/sys`, `x/sync`, and `x/exp` modules (#189).
- CI and Pages workflows pin every third-party action to a commit SHA (#190).
- The device page (`/machines/{id}`) now follows the browser language in full: an English browser sees every section in English, and the few English labels a Traditional Chinese browser saw are now in Chinese (#223).
- The README is written for evaluators and links the one-machine trial and the release downloads; engineering detail moved into `docs/` (#205, #212).
- `clawctl-hub --help` lists every command. Startup and CLI errors name the path or setting involved and the command that fixes it (#198, #214).
- Disk pages show only the actions an operator can use; where an action is unavailable, the page says why instead of showing a disabled button (#213).
- Updated Docker base images, GitHub Actions, and Go modules (#199, #200, #201, #202, #203).
- The Windows agent keeps reporting after the user signs out or the machine restarts: its scheduled task runs as the installing user with S4U logon, starts at boot and sign-in, and starts the agent again within a minute if it exits. Run `install-agent-windows.ps1` as Administrator; it replaces the earlier logon task (#230).
- Apps (`/apps`) and the pages it opens (package, profile, assignment and Default AI CLIs reviews, artifact detail, fetch review and fetch operation) follow the browser language: an English browser sees them in English, and the English labels a Traditional Chinese browser saw there are now in Chinese (#226).
- Device compliance (`/machines/compliance`) and device configuration (`/machines/configuration`) and their review pages now follow the browser language: an English browser sees them in English, including each rule's finding, and the English host setup link on Configuration is now in Chinese for a Traditional Chinese browser. Compliance rule results in the operator API also carry a typed `finding` code (#227).
- The device page's Machine profile and Checks panels, and the Checks page (`/checks`), follow the browser language instead of showing English and Chinese side by side. On the device page, Reachability no longer shows empty parentheses without an access path, and the operating system no longer ends in a separator when no version is reported (#228).
- The deployment pages (`/deployments`, `/deployments/{id}`, and the create and action reviews) now follow the browser language in full: an English browser sees them in English, and the English labels a Traditional Chinese browser saw are now in Chinese. The public demo shows the English deployments page (#229).
- Security: the Hub seals local admin TOTP secrets with AES-256-GCM under a key file next to the database (`<database>.totp.key`, created with mode `0600` on first start), so a copy of the database alone no longer allows an MFA bypass. The first start seals existing secrets in one transaction. Downgrading to an earlier Hub, including `ops/upgrade-hub.sh --rollback`, is not supported: it rejects every authenticator code on a sealed database, so restore the pre-upgrade backup instead. Keep a copy of the key file apart from database backups; on Fly, store it as the secret `CLAWCTL_TOTP_KEY` (#234).
- Every third-party container image in the Dockerfile, the Compose packs, the release workflow, and the ops scripts is pinned as `tag@sha256:<digest>`, and the Cloudflare Tunnel image moves from `latest` to `2026.12.0`. Dependabot now watches the Compose files too, and `ops/docker/test-image-pins.sh` fails when an unpinned image returns (#231).
- CI installs promtool from the Prometheus 3.17.0 release, checks the tarball against the release's `sha256sums.txt`, and runs `promtool check rules` and `promtool test rules` on every rule and rule-test file (#232).
- Schedules (`/tenant/schedules`, the schedule, form and review pages), Set up disabled schedules from Checks, and Offline alerts (`/tenant/offline-alerts`) follow the browser language, refusals included, instead of showing English and Chinese side by side; the Hub's own check on a refused schedule is shown as evidence. A disabled schedule no longer shows a next run time on its review, list or detail page: it says it is disabled and will not run. Operators without Admin no longer see write scripts as disabled options (#244).
- Maintenance (`/tenant/maintenance`), its cleanup and restore drill reviews, the restore drill page, and Updates (`/updates`) follow the browser language: an English browser sees them and their results in English, and the English labels a Traditional Chinese browser saw there are now in Chinese. Maintenance now says that a cleanup also deletes expired notifications and usage records, and action results declare their language to the browser (#236).
- The audit log (`/audit`) and the changes report (`/reports/changes`) follow the browser language: an English browser sees them in English, including their filters, coverage notes, evidence labels and query refusals. Audit action codes and stored values show as recorded, and the operator API and exports are unchanged (#235).
- The Reports pages (`/reports` and the enrollment, per-device installation status, software inventory, and published-and-assigned reports) follow the browser language: an English browser sees them in English, and a Traditional Chinese browser sees the same wording as before. CSV exports are unchanged (#237).
- Ticket usage (`/reports/tickets`), Sign-ins (`/signins`), Approvals (`/tenant/approvals`) and the device profile review follow the browser language instead of showing Chinese and English labels side by side, and the deployment, certificate, loop and disk setup refusal pages and deployment results do too. An unexpected Hub failure and the remaining plain-text error bodies answer in the request language with the same status codes; the log keeps the specific message (#245).
- The device list (`/machines`) opens on active devices, with retired devices one filter away and a heading per lifecycle when both show; the dashboard counts retired devices and links to that list instead of repeating it. A device that never reported reads "Waiting to enroll" or "Not reported yet", the device page opens on its own heading and names its OpenClaw and check-in rows in words, and refused list queries in the console and the operator API say how to recover (#247).
- The device disk page (`/machines/{id}/disk`) follows the browser language instead of showing paired labels; the audit log names each action and the changes report each change kind in the page language (filter values and the operator API keep the stored codes); schedule pages name execution modes; the plain-text answers of Apps, Deployments, Updates and the reports follow the request language; and the agent reports its no-op job excerpt in English (#248).

### Fixed

- The README path works as written: the one-machine trial starts from release downloads as well as from source, the README shows how to fetch and assign the Default AI CLIs profile, where to see what the Agent verified, and how to report a bug, and the site's install links point at sections that exist. The setup page names `journalctl --user -u clawctl-hub` and `docker logs clawctl-hub` (#251).
- The audit log can filter offline-alert settings changes; they were written but read back as an unknown action. A write refused while the Hub is upgrading now answers in the request language, the device page's disk growth panel follows the page language, audit and changes refusals send Content-Language, and the disk page shows the timer's measurement time in the console's time format (#249).
- The console shows typed states instead of raw booleans and implementation copy (#191).
- `publish-agent-bundles.sh` accepts the bundles that `make agent-bundles` builds. The bundle layout now lives in one file, `ops/agent-bundle-layout.txt` (#192).
- Disk-clean dry runs, canaries, and rollouts run on real Agents. The Hub pinned each job to the config digest, so every Agent rejected it with `job without artifact must have digest matching spec sha256`; jobs now pin the spec digest (#221).
- A Hub and an Agent on the same machine can enroll over loopback (`http://127.0.0.1`), so the one-machine trial ends Online. The Hub checks its public URL before it hands out any ticket or installer, and says what to set when Agents could not reach it (#198).
- The enrollment page no longer lists the Hub's own unnamed tailnet node as a device to enroll (#211).
- Stale counts, package lists, and links in the docs (#194).
- A deployment create preview for a channel no longer fails when one machine reports a malformed Node version. That machine is excluded as `unknown_node`, and the rest of the channel is planned. Retry previews behave the same (#233).

[Unreleased]: https://github.com/TED-H-com/AI-Intune/compare/v0.1.0...HEAD
[v0.1.0]: https://github.com/TED-H-com/AI-Intune/releases/tag/v0.1.0
