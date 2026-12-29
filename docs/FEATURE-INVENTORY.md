# Feature inventory: Intune-style workload / submenu parity

A Traditional Chinese original from 2026-12-12 is kept in [FEATURE-INVENTORY.zh-TW.md](FEATURE-INVENTORY.zh-TW.md); this English document is the current one.

> This is a maintained ledger of features and entry points. It answers four questions: where the native capability lives,
> whether the operator API, UI and CLI have parity, whether a person should trigger it by hand, and what it depends on before it is complete.
> For API security and success semantics, [API-SURFACE.md](API-SURFACE.md) and
> [CONTROL-PLANE-CONTRACT.md](CONTROL-PLANE-CONTRACT.md) remain the authority.

## States and boundaries

- `✅`: An entry point is available. For the operator JSON API, it means a stable canonical contract.
- `△`: Only part of read, detail or preview exists, or the Web or CLI still calls the Store directly.
- `—`: Not provided yet.
- A `No` in the "Manual action" column is a deliberate trust boundary, not a missing button. Only the
  per-machine bearer can call an Agent callback. A browser or operator credential must not stand in for an agent's claim, lease renewal or result report.
- Mutations in a normal runtime should converge on a domain service plus the operator JSON API. A direct-Store CLI
  should only be an explicit break-glass path, run with the service stopped and protected by the writer fence.

Source anchors: the machine API is registered in `cmd/clawctl-hub/api.go`, the operator routes and permission
manifest are in `cmd/clawctl-hub/operator_boundary.go`, the Web routes are in
`internal/web/web.go` and `internal/web/actions.go`, and the CLI dispatcher is in
`cmd/clawctl-hub/main.go`.

## Platform coverage

Direction (a private locked decision from 2026-09-19, not in this public repository): Linux, macOS and Windows are all first-class managed platforms. Only RDP comes later. The tables below describe the code and local tests in this tree, not hardware acceptance.

### Two software libraries

| Library | Locked rule | State in this tree |
|---|---|---|
| Default (always pinned) | Four CLIs (Claude, Codex, Grok/xAI, Antigravity) plus BAT | Claude Code, Codex, Grok and Antigravity have an official fetch, a standard catalog entry and an adapter. Linux BAT Server also has a pinned package path. Default AI CLIs publishes the pinned `default-ai-clis-<os>` profiles (linux, darwin, windows) in one action (Web, CLI, API). The per-device Connect BAT entry and the pinned BAT Server are different capabilities |
| Pinokio (optional) | Pinned when assigned or managed; an upgrade needs a check and an approval; may be cataloged unpinned | The Go catalog and adapters have no `pinokio`. The Pinokio discovery metadata described in [APP-CATALOG.md](APP-CATALOG.md) is not a delivered workflow |

Being in the catalog does not mean being installed on every device. An observed `cli_tool` (claude, codex, grok and others) is inventory, not a catalog pin. Node's darwin and windows wiring does not mean the default library is delivered.

### Matrix by OS

| Layer | Linux | macOS | Windows |
| --- | --- | --- | --- |
| Agent | Shipped; linux amd64 and arm64 | darwin amd64 and arm64 cross-compile; enrolls and checks in on a GitHub macOS runner in CI | windows amd64 and arm64 cross-compile; native probes are wired; enrolls and checks in on a GitHub Windows runner in CI |
| Enrollment | The systemd installer redeems the ticket | CI runs the keyed installer's `install-agent-macos.sh` with no flags; it redeems the ticket, starts the LaunchAgent, and the Hub receives the check-in | Credential ACL and the Hub bootstrap two-architecture set are wired; CI runs `install-agent-windows.ps1`, also over the logon task of earlier releases, and the Hub receives the check-in |
| Service | systemd system unit plus an explicit unprivileged `User=`; the user manager keeps linger for runtime units | LaunchAgent; no matching watchdog, CPU limit or memory limit | S4U scheduled task of the installing account (starts at boot and at sign-in, starts again within one minute after it stops, needs no signed-in user); no linger, watchdog, CPU limit or memory limit |
| Check-in | Check-in, heartbeat and observations are live | XML plist first; for a binary or unreadable plist, identity comes from `sw_vers` with a timeout and an output limit; uptime is wired | NT version, native architecture, CPU, uptime, disk and memory feed the shared probe; check-in and readiness after a credential restart have a local fixture; CI reads the check-in back on a GitHub Windows runner |
| Evidence | systemd, journal, `/proc` | Memory, 1-minute load and boot_id from `sysctl`, checked against the Mac in CI acceptance; running programs from `sysctl` (command lines for the Agent's own user); the OpenClaw gateway's LaunchAgent `ai.openclaw.gateway`, checked on a CI Mac; other services and logs still lack native measurement | Native resource measurement, MachineGuid candidate, clawctl-agent scheduled task state and a one-hour Task Scheduler log summary; load, linger and boot_id stay unknown |
| Profile | Node, OpenClaw, Hermes | Node local HTTP, executor and recovery are verified; the Agent installs, upgrades and rolls back OpenClaw as its own LaunchAgent `ai.openclaw.gateway`, checked with real `launchctl` on a CI Mac, and the Hub sends a Mac the job once its Agent reports `openclaw_launchd_v1`; Hermes is still Linux only | Node local preview, apply, executor and Hub measurement evidence are verified; the Agent installs, upgrades and rolls back OpenClaw in the installer's gateway task `\clawctl\openclaw-gateway`, checked on a CI Windows runner, and the Hub sends the job once the Agent reports `openclaw_scheduled_task_v1` and the task is measured; Hermes is still Linux only |
| Packaging | The Hub publishes and downloads the required Linux two-architecture set | The Hub can publish and download the full Darwin two-architecture set through the existing download route; old Linux-only releases stay readable | The Hub can publish and download the full Windows two-architecture set; old Linux-only and Linux+Darwin releases stay readable |

The Hub schema is platform-neutral. In `internal/store/schema.sql`, `machine_registry.os` and `arch` are TEXT with no CHECK. In `internal/catalog/catalog.go`, `Platform{OS,Arch}` has no enum, and `validPlatform` in the same file only applies identifier rules, so the strings `"darwin"` and `"windows"` both pass. A string that passes does not mean that an adapter or installer exists.

[AI roles and delivery](AI-POLICY.md) covers immutable publication, machine and channel assignments, signed check-in bundles and delivery receipts.

## Baseline of 492 production operations

This count is by HTTP method and route: 38 non-operator operations and 454 operator
operations. Of the operator operations, 217 are operator JSON and 237 are HTML/BFF/CSV/download. By exact
capability, the operator operations split into `view=173`, `operate=54` and `admin=227`. Route, API, service, Web and CLI
contract tests pin these numbers. The 492-operation surface includes the Agent bootstrap download protected by operator view, Tailnet Settings, Maintenance, Disk cleanup, Ticket usage, the AI usage report, the data disclosure pages, the enrollment report, the daily report preview, the fleet health read, the OpenClaw installs read, the update rings read and pages, update ring pause and resume, the Stable wait setting, skipping the Stable wait for one version, the update report, the error records report, the Attention queue with its acknowledge, defer and reopen decisions, the enrollment limit, the software inventory, per-device install state, the release and assignment comparison, Hub registry rename and registry notes, the admin center navigation language preference, Agent credential rotation and revocation, Sync device data, Collect diagnostics and its bundle read,
and the verifier transport, which opens only two routes.
This is the repository's route manifest baseline. Records from the live binary are private work notes and are not in this public repository. The two can differ before a deployment.
When you add or remove a route or change a method, update this section and the route manifest test together.

### Machine and verifier transport, telemetry (38)

| # | Method / route | Native source | Manual action | Operator presentation |
|---:|---|---|---|---|
| 1 | `POST /v1/enrollments` | `cmd/clawctl-hub/api.go` | No; the agent redeems a one-time ticket | Enrollment shows the ticket and the device result, and does not redeem the ticket for the agent |
| 2 | `POST /v1/checkins` | `cmd/clawctl-hub/api.go` | No; agent callback | Device > Monitor shows freshness, agent instance and version. The response includes `"error_ingest":true` when error collection is on. |
| 3 | `POST /v1/observations:batch` | `cmd/clawctl-hub/api.go` | No; agent callback | Device inventory / discovered apps / health evidence |
| 4 | `POST /v1/usage/batches` | `cmd/clawctl-hub/usage_api.go` | No; agent callback | Stored per device as AI usage; replays return the stored receipt |
| 5 | `GET /v1/jobs/next` | `cmd/clawctl-hub/jobs.go` | No; agent polling | Jobs queue and the read-only state of each device; carries the resource kind and ID so the Agent can pick an independent revision watermark; a device under a compliance action in effect gets `204` |
| 6 | `GET /v1/agent/readiness` | `cmd/clawctl-hub/api.go` | No; bootstrap verification | Returns the latest Hub-owned check-in receipt of the authenticated device; the candidate installer binds it to this process start, the exact agent version, jobs-enabled and the fixed `device_sync_v1` executor capability; for an old agent that field is null |
| 7 | `POST /v1/jobs/{id}/claims` | `cmd/clawctl-hub/jobs.go` | No; agent callback | Job detail shows the target device and the lease state; the ledger does not store a separate claimant identity |
| 8 | `POST /v1/jobs/{id}/lease:renew` | `cmd/clawctl-hub/jobs.go` | No; agent callback | Job detail shows expiry and remaining time |
| 9 | `POST /v1/jobs/{id}/events` | `cmd/clawctl-hub/jobs.go` | No; agent callback | Job detail shows phase, sequence and time; the table does not reveal the raw payload |
| 10 | `POST /v1/jobs/{id}/verifications` | `cmd/clawctl-hub/jobs.go` | No; agent callback | Job detail shows verifier evidence |
| 11 | `POST /v1/jobs/{id}/complete` | `cmd/clawctl-hub/jobs.go` | No; agent callback | Shows the final state that the Hub reaches from the evidence |
| 12 | `POST /v1/jobs/{id}/reject` | `cmd/clawctl-hub/jobs.go` | No; agent callback | Shows the rejection reason; the operator cannot reject on the agent's behalf |
| 13 | `GET /v1/capabilities` | `cmd/clawctl-hub/jobs.go` | No; protocol negotiation | Device > Monitor shows protocol compatibility |
| 14 | `GET /v1/artifacts/{sha256}` | `cmd/clawctl-hub/artifacts.go` | No; machine download | Apps > Artifacts shows provenance and digest; an operator fetch is a separate operation |
| 15 | `HEAD /v1/artifacts/{sha256}` | `cmd/clawctl-hub/artifacts.go` | No; machine probe | Same as above |
| 16 | `GET /healthz` | `cmd/clawctl-hub/api.go` | No; probe | Tenant administration > Service health |
| 17 | `POST /v1/verifications` | `cmd/clawctl-hub/verifier_api.go` | No; independent verifier callback | Verifier write schema v2; a passing `openclaw.current_release` must carry a structured `observed_version`. The producer of job evidence is the verifier on the registry, not this device's agent |
| 18 | `GET /v1/verification-assignments` | `cmd/clawctl-hub/verifier_api.go` | No; independent verifier polling | Returns only work that an operator assigned to this credential, whose job is already terminal and whose assignment is not yet complete; a fleet peer needs the same producer to send all three exact rule IDs, and other kinds need one row. No filter, no eligibility listing, and no rule, command or digest sent down by the Hub |
| 19 | `GET /v1/agent/terminal-link` | `cmd/clawctl-hub/agent_terminal_link.go` | No; the agent keeps the terminal connection open | This device's agent connects to the Hub with the machine bearer, and the input and output of an open terminal pass through this connection; operators do not call this route |

Machine bearer and operator auth do not inherit from each other. The implementation boundary is in
`cmd/clawctl-hub/api.go` and `cmd/clawctl-hub/operator_boundary.go`. Verifier bearer does not inherit from either of them,
and its resolver is in `cmd/clawctl-hub/verifier_api.go`.

| 20 | `POST /v1/disk-reports/{job_id}/chunks` | machine typed report channel | No | Active assigned read job, sequence/digest, 64 KiB chunks, 2 MiB total |
| 21 | `POST /v1/disk-reports/{job_id}/complete` | machine typed report channel | No | Canonical report digest/item-count binding; private paths never audited |

| 22 | `GET /v1/ops-manifests/{id}` | signed private disk action grant | No; assigned machine only | Active exact job/lease/digest, consumed human approval, current policy; renewed at every mutation boundary |

| 23 | `POST /v1/disk-actions/{job_id}/results` | Machine credential | No | Private exact action receipts; immutable replay ledger |

| 24 | `POST /v1/channels/{id}/inbound` | Signed provider webhook | Chat commands | Disabled by default; Telegram secret / Discord signature, allowlist, canonical permissions and one-time approvals; see CHANNELS.md |
| 25 | `GET /version` | JSON | Public | Build version, commit and build time only |
| 26 | `GET /join.sh` | Embedded public script | No | Secret-free Linux join command |
| 27 | `POST /v1/join/start` | Join service | No | Rate-limited device request with remaining seconds in `expires_in` |
| 28 | `POST /v1/join/poll` | Join service | No | Device secret body; single-use approval delivery |
| 29 | `GET /v1/join/bundle/{arch}` | Join service | No | Pending/approved device bearer; expires with request |
| 479 | `GET /v1/ai-policy/helper/{target}` | `internal/helperdist` | No | Signed policy helper download. The link expires after one hour or on Hub restart. |
| 30 | `POST /v1/agent/signins` | Agent transport | No | Machine bearer; sanitized sign-in updates only |
| 31 | `GET /join.ps1` | Embedded public script | No | Secret-free Windows join; monitor-only by default |

| 32 | `POST /api/v1/machines/{id}/errors` | `cmd/clawctl-hub/errors_api.go` | No | Machine bearer, opt-in ingest, sanitized batches for the authenticated machine. [HTTP 400 INVALID_RECORD](ERROR_API.md#upload) rejects the batch and names the record and field without echoing values, e.g. `Record 2: level must be warn or error.` |
| 33 | `GET /api/v1/errors` | `cmd/clawctl-hub/errors_api.go` | No | `errors:read`. Accepts `since`, `component`, `machine` and `limit` once each. [Responses with ingest off](ERROR_API.md) |
| 34 | `GET /api/v1/errors/top` | `cmd/clawctl-hub/errors_api.go` | No | `errors:read`. Error aggregates accept only `since`, once. |
| 442 | `GET /api/v1/errors/limits` | `cmd/clawctl-hub/errors_api.go` | No | The `errors:read` token grants access to limited record and occurrence totals by machine and UTC hour when ingest is enabled. Accepts only `since`, once. |
| 384 | `POST /v1/agent/credential` | `cmd/clawctl-hub/agent_credential_api.go` | No; Agent exchanges its credential | Machine bearer; answers only while an operator-requested rotation waits (`409 CREDENTIAL_ROTATION_NOT_REQUESTED` otherwise); returns the new credential once, `no-store`; the Hub keeps only its hash and switches when the Agent first uses it |
| 481 | `GET /v1/ai-policy/restore-grants/{job_id}` | `cmd/clawctl-hub/api.go` | No, machine bearer | Fetch the signed approval for the running job. The response uses `no-store`. |

### Operator HTML/BFF and JSON (454)

| # | Method / route | Type | Manual action | Notes |
|---:|---|---|---|---|
| 35 | `GET /metrics` | plain text | Read | Requires the operator view grant. A caller without that grant, including every managed machine, receives 403. `/healthz` stays public. |
| 36 | `GET /` | HTML | Read | **Needs action** counts undecided open items. **Devices with problems** counts degraded, unreachable, never-reported and conflicting devices. A device with an item needing action links to its Attention queue, including when Online. |
| 37 | `GET /machines` | HTML | Read | All devices. **Review findings and next steps** opens the device’s Attention queue when an item needs action. |
| 38 | `GET /machines/enrollment` | HTML | Read / create entry | Enrollment page and the Tailnet candidate comparison |
| 39 | `GET /machines/{id}` | HTML | Read | Device detail; judgement, expectation/artifact/event, monitor/identity/resources/history and machine evidence all render from typed bounded DTOs; pending metadata reads the dedicated typed operator service; BAT coordinates read the `MachineConnect` v1 typed BFF, and no raw Store bridge remains |
| 40 | `GET /jobs` | HTML | Read | Global Jobs list, filters and keyset paging; SSR shares the in-process operator service |
| 41 | `GET /jobs/{id}` | HTML | Read | Job detail; desired/verifier evidence and rejection detail render from a typed bounded evidence DTO (scrub, truncation by each field's `max_bytes`, agent/Hub provenance), and no raw Store-model bridge remains; independent evidence shows the row count and the count of distinct live verifier identities separately, so several rules or reassignments of one verifier do not pass as several pairs of eyes |
| 42 | `GET /apps` | HTML | Read | Eight Apps submenus: Overview, OpenClaw, Store, Profiles, Assignments, Artifacts, Fetch and Operations; Profiles says for each version how many devices run it now and which slot it fills, and Assignments says for each device in the registry which version it runs now; both pages and `/reports/profile` read the same `ProfileReport` |
| 43 | `GET /apps/artifacts/{id}` | HTML | Read / full verification | Artifact safe detail; shows `ready` only after a full SHA-256 recomputation |
| 44 | `GET /apps/artifact-fetches/{id}` | HTML | Read | Durable fetch operation safe detail |
| 45 | `GET /deployments` | HTML | Read | Deployment list |
| 46 | `GET /deployments/{id}` | HTML | Read | Deployment detail; the Previous release block carries the previous version into the create preview (admin); when another deployment is still running or paused, the page lists that deployment and its next step instead; the targets table has a cross-failure-domain evidence column (for each target with an opened job: verdict, rows, distinct usable producers), and a header line counts "how many of the N devices with an opened job a second producer reported as passed". A target without an opened job stays empty and gets no verdict |
| 47 | `GET /updates` | HTML | Read / preview | Artifacts, channel members, recent deployments and the rollout gate from the shared native Updates model |
| 48 | `GET /reports/tickets` | HTML | Read | Ticket usage. The picker, Apply and Export keep the requested 1–30 days |
| 49 | `GET /reports/tickets.csv` | CSV | Read / download | Browser export, not a stable JSON API |
| 50 | `GET /audit` | HTML | Read | Newest entries first, 1–100 per page. Individual timeline actions open the selected `audit_id` above the filters with Actions collapsed |
| 51 | `POST /machines/{id}/connect` | BFF | Yes | Redirects to BAT; the Web does not proxy the remote session |
| 52 | `POST /apps/artifact-fetches/preview` | HTML form | Yes, preview | Exact-version intake review against the fixed production registry |
| 53 | `POST /apps/artifact-fetches` | HTML form | Yes | Typed package/version, idempotent durable enqueue and atomic audit |
| 54 | `POST /machines/{id}/retire` | HTML form | Yes | Stable Web apply route; the canonical lifecycle service now requires preview, revision, typed confirmation and idempotency |
| 55 | `POST /machines/{id}/unretire` | HTML form | Yes | Stable Web apply route; shares one atomic lifecycle writer and the full confirmation with retire |
| 56 | `POST /enrollments/preview` | HTML form | Yes, preview | Choose Monitor only or Managed. A missing or invalid mode returns HTTP 400. |
| 57 | `POST /enrollments` | HTML form | Yes | Confirms the reviewed mode and shows the ticket once. A missing or invalid mode returns HTTP 400. |
| 58 | `POST /machines/{id}/revoke-token/preview` | HTML form | Yes, preview | Shows the exact pending-ticket identity and the fixed impact |
| 59 | `POST /machines/{id}/revoke-token` | HTML form | Yes | **Revokes only the pending enrollment ticket**, not the active credential |
| 60 | `POST /machines/{id}/channel` | HTML form | Yes | The Web adapter calls the canonical channel service |
| 61 | `POST /deployments/preview` | HTML form | Yes, preview | Canonical create preview; pins the artifact, target snapshot and policy digest |
| 62 | `POST /deployments` | HTML form | Yes | Canonical create apply; typed channel/version, idempotency, atomic audit |
| 63 | `POST /deployments/{id}/continue-preview` | HTML form | Yes, preview | Canonical; the exact next batch or the finish outcome |
| 64 | `POST /deployments/{id}/continue` | HTML form | Yes | Canonical; control revision and opened-batch precondition |
| 65 | `POST /deployments/{id}/retry-preview` | HTML form | Yes, preview | Canonical; lists only the exact terminal-failure targets |
| 66 | `POST /deployments/{id}/retry` | HTML form | Yes | Canonical; creates a new attempt with lineage |
| 67 | `POST /deployments/{id}/abandon-preview` | HTML form | Yes, preview | Canonical; lists the targets that get no new job |
| 68 | `POST /deployments/{id}/abandon` | HTML form | Yes | Canonical; full-ID confirmation, terminal-job gate |
| 69 | `GET /v1/operator/machines/{id}/channel` | JSON | Read | Canonical; returns revision / `ETag` |
| 70 | `PUT /v1/operator/machines/{id}/channel` | JSON | Yes | Canonical; typed confirmation + revision + idempotency |
| 71 | `POST /v1/operator/enrollment-tokens/preview` | JSON | Yes, preview | Canonical; returns a policy-bound preview digest |
| 72 | `POST /v1/operator/enrollment-tokens` | JSON | Yes | Canonical; the plaintext token is returned once, only in the fresh response |
| 73 | `GET /v1/operator/machines/{id}/enrollment-token` | JSON | Read | Canonical; returns only the metadata of the single pending ticket, never the hash or secret; fails closed when several tickets make it ambiguous |
| 74 | `POST /v1/operator/machines/{id}/enrollment-token/revocation-preview` | JSON | Yes, preview | Canonical; the digest binds the exact ticket and the impact policy |
| 75 | `POST /v1/operator/machines/{id}/enrollment-token/revocations` | JSON | Yes | Canonical; fresh `201`, redacted replay `200`, atomic audit |
| 76 | `GET /v1/operator/machines` | JSON | Read | Schema v2; safe DTO, machine/display/state/lifecycle/reporting/channel filters, 1..100 paging, a filter-bound registry-creation ceiling live keyset; the denominator counts only active/retired, and legacy `expected` is not counted again; the `expected` filter is not accepted |
| 77 | `GET /v1/operator/machines/{id}` | JSON | Read | Schema v8 typed detail with active identity flags and the latest decision; safe summary + Hub judgement / 100 findings + at most 50 expectation display definitions and bounded artifact/event evidence + monitor/identity/resources/check-ins/state history. Keeps clocks and unknown/read-failed/invalid/truncated; artifact freshness does not read content and does not pass as an outcome, and events use only operator-declared enums and structured counts, with no keyword scan; connect/pending excluded |
| 78 | `GET /v1/operator/jobs` | JSON | Read | Jobs list read slice; filters, creation-ceiling live keyset and safe DTO |
| 79 | `GET /v1/operator/jobs/{id}` | JSON | Read | Job safe detail; omits the desired spec, raw event payload and verifier command/output (typed evidence is row 104) |
| 80 | `GET /v1/operator/artifacts` | JSON | Read | Metadata-only catalog list; `available_unverified` does not pass as byte verification |
| 81 | `GET /v1/operator/artifacts/{sha256}` | JSON | Read / full verification | Safe detail; full SHA-256 recomputation on a no-follow descriptor |
| 82 | `POST /v1/operator/artifact-fetches/preview` | JSON | Yes, preview | Exact OpenClaw pins the npm origin, SHA-512 and engine; exact Node runtime pins the nodejs.org checksums and a deterministic multiarch bundle; exact Hermes pins the Docker Hub official image index and the full Linux amd64/arm64 OCI closure; exact Claude Code pins the downloads.claude.ai manifest and the linux/darwin/windows amd64/arm64 binary SHA-256; exact Codex pins releases.openai.com `release.json`, `rust-v<version>`, six codex-package archives and `codex-package_SHA256SUMS`; exact Grok pins `@xai-official/grok` and six platform packages on registry.npmjs.org; exact BAT Server pins the GitHub release on api.github.com; exact Antigravity pins six latest-pointer manifests and accepts only the version that upstream publishes now |
| 83 | `POST /v1/operator/artifact-fetches` | JSON | Yes | Durable enqueue; fresh and replay both return `202`, and a replay also carries header/body evidence; idempotency and audit in the same transaction |
| 84 | `GET /v1/operator/artifact-fetches` | JSON | Read | Durable operation list; state/name/version filters |
| 85 | `GET /v1/operator/artifact-fetches/{id}` | JSON | Read | Operation phase/progress/result, or a bounded failure code/detail |
| 86 | `GET /v1/operator/updates` | JSON | Read / preview | `schema_version=5`; artifacts, channel members, latest deployment, rollout plan, and a stable promotion gate that shows eleven independent evidence states and the next step for each canary target |
| 87 | `GET /v1/operator/deployments` | JSON | Read | Canonical safe list; channel/state/stuck filters, live keyset cursor |
| 88 | `GET /v1/operator/deployments/{id}` | JSON | Read | Canonical safe detail (`schema_version=4`); also carries `previous_release`: the latest deployment on the same channel and resource that is older than this one, has at least one job the Hub marked succeeded, and has a different version (`deployment_id`, `version`, `artifact_sha256`, `artifact_available`, `active_deployment_id`); `null` when there is none. Going back to the previous version means running the ordinary create preview with these three values, through the same canary and verification. Targets, material summary, action eligibility; each target with an opened job carries `independent` (one of eight verdicts / rows / distinct live_producers), and a target without an opened job has `null`; a deployment-level rollup (opened/passed targets, the sum of live producers per target, target counts for the eight verdicts) is derived from the targets, not a second source of truth; does not return the raw spec or created_by |
| 89 | `POST /v1/operator/deployments/preview` | JSON | Yes, preview | `schema_version=6`; create preview; verifies the artifact bytes again and pins the targets (including each device's `current_version`, counted in the digest) and the promote verdict; when the same resource already has a running or paused deployment, returns `active_resource_deployment` and `active_deployment_id`; stable requires, for each device, that an active fleet peer sends all three required rules after the latest assignment, and that the structured version of `current_release` equals the canary's exact version |
| 90 | `POST /v1/operator/deployments` | JSON | Yes | Create apply; fresh `201`, successful replay `200`; a refused replay keeps the original error status/code |
| 91 | `POST /v1/operator/deployments/{id}/continuation-preview` | JSON | Yes, preview | continue/finish preview |
| 92 | `POST /v1/operator/deployments/{id}/continuations` | JSON | Yes | optimistic precondition + idempotent apply |
| 93 | `POST /v1/operator/deployments/{id}/retry-preview` | JSON | Yes, preview | exact terminal-failure retry scope |
| 94 | `POST /v1/operator/deployments/{id}/retries` | JSON | Yes | New attempt, fresh `201`, lineage receipt |
| 95 | `POST /v1/operator/deployments/{id}/abandonment-preview` | JSON | Yes, preview | Terminal-job gate and unopened impact |
| 96 | `POST /v1/operator/deployments/{id}/abandonments` | JSON | Yes | Paused → finished; full-ID confirmation |
| 97 | `GET /v1/operator/audit-events` | JSON | Read | Safe allowlist audit read; `audit_id` filter, `machine_name`, creation-ceiling cursor and bounded denial sampling |
| 98 | `GET /reports/changes` | HTML | Read | Time range, evaluation time, counts, coverage and paging. Busy and timeout pages keep navigation and retry the same query with **Try again** |
| 99 | `GET /v1/operator/changes` | JSON | Read | Transition + endpoint-delta safe DTO; Hub clock, bounded filters/window/paging, retention/malformed disclosure |
| 100 | `GET /machines/lifecycle` | HTML | Read | Devices > Registry cleanup; the same candidates and paging as `GET /v1/operator/stale-machines`; an admin previews and confirms retirement from the device page |
| 101 | `POST /machines/{id}/lifecycle-preview` | HTML form | Yes, preview | The Web adapter calls the canonical lifecycle service; the retire confirmation also shows the count of terminal sessions open now, and says that sessions still open at apply time end; restore does not show this retirement impact |
| 102 | `GET /v1/operator/machines/{id}/lifecycle` | JSON | Read | Safe current projection; returns `lifecycle_revision` / `ETag`, and only active/retired decide the denominator; does not return legacy `expected` or a credential/token hash |
| 103 | `POST /v1/operator/machines/{id}/lifecycle-preview` | JSON | Yes, preview | `admin`; also returns `open_agent_session_count`, `attention_items_closed`, `attention_items_quiet` and `queued_jobs_withdrawn`, preview-time facts that the digest and receipt do not bind; the other retention and access impacts bind the exact revision; retiring withdraws queued device actions the device has not claimed, and any other non-terminal job blocks active→retired |
| 104 | `PUT /v1/operator/machines/{id}/lifecycle` | JSON | Yes | `admin`; typed name/reason, preview digest, revision, idempotency; retire ends the terminal sessions still open at apply time; projection/event/receipt/audit commit atomically |
| 105 | `GET /v1/operator/jobs/{id}/evidence` | JSON | Read | `view`; `schema_version=6` typed bounded evidence: desired spec, event metadata + payload bytes, the last rejected code/detail, verification rule/command/stdout/stderr; each field is scrubbed and truncated by its self-reported `max_bytes` (16 KiB / 256 / 64), with 1..100 items per section; events and rejections name the agent or Hub scheduler producer; new event and verification rows name producer/role/authority and row provenance, and verifications also carry the Hub received_at; legacy rows say that this was not recorded; an `independent` section adds eight verdicts, the verifier's kind / ID / display name / failure domain / revocation state, the `verifier_bearer` authority, two clocks and the expected / observed version; the Hub compares both digest and version matches, and stdout does not take part in the version check; `independent_verifier` is computed from the job's live producer count, not a constant; does not return the raw payload or lease token |
| 106 | `GET /v1/operator/machines/{id}/evidence` | JSON | Read | `view`; `schema_version=6` typed bounded OpenClaw/CLI/credential/occupancy/systemd/run-summary/journal evidence; a systemd unit carries `measured` / `reason` and a CLI tool carries `process_scan`, which separate "could not ask" from "really absent"; version sources and conflicts are not merged, and the raw version is shown but not parsed; dedicated host paths, DB location, PID, credential secret/account and occupancy event identity are structurally excluded; each section has clocks, truthful totals/invalid, producer/relay, redaction differences and strict-client coherence |
| 107 | `GET /machines/diagnostics` | HTML | Read / create entry | Devices > Diagnostics; lists the devices in the registry and the noop protocol drill form |
| 108 | `POST /machines/{id}/diagnostic-noop-preview` | HTML form | Yes, preview | `operate`; shows timeout, heartbeat execution state, active-job occupancy, fixed impact and blockers |
| 109 | `POST /machines/{id}/diagnostic-noop-jobs` | HTML form | Yes | `operate`; typed machine-name confirmation, and on success redirects to the canonical job detail |
| 110 | `POST /v1/operator/machines/{id}/diagnostic-noop-preview` | JSON | Yes, preview | `operate`; pins the noop spec, machine lifecycle, latest `jobs_enabled`, active jobs and preview digest; execution unknown/false returns a typed blocker |
| 111 | `POST /v1/operator/machines/{id}/diagnostic-noop-jobs` | JSON | Yes | `operate`; fresh `201` / replay `200`; atomic desired state, job, idempotency receipt and audit, returns Location/ETag |
| 112 | `POST /apps/store/packages/preview` | HTML form | Yes, preview | `admin`; builds a fixed Node/OpenClaw/Hermes/Claude Code/Codex/Grok/Antigravity/Linux BAT Server manifest review from a verified artifact |
| 113 | `POST /apps/store/packages` | HTML form | Yes | `admin`; canonical token, typed package/version confirmation and atomic publication/audit |
| 114 | `POST /apps/profiles/preview` | HTML form | Yes, preview | `admin`; selects exact packages and shows the full resolution result |
| 115 | `POST /apps/profiles` | HTML form | Yes | `admin`; canonical token, typed profile/revision confirmation and atomic publication/audit |
| 116 | `POST /apps/profile-assignments/preview` | HTML form | Yes, preview | `admin`; shows the exact machine/profile, dependency order, jobs, prerequisites and blockers |
| 117 | `POST /apps/profile-assignments` | HTML form | Yes | `admin`; typed machine-name confirmation, and atomically creates desired states/jobs/edges/receipt/audit |
| 118 | `GET /v1/operator/catalog-manifests` | JSON | Read | `view`; safe package/kind filters and a filter-bound keyset cursor |
| 119 | `POST /v1/operator/catalog-manifests/standard-preview` | JSON | Yes, preview | `admin`; full artifact verification, pins the Node/OpenClaw/Hermes/Claude Code/Codex/Grok/Antigravity/Linux BAT Server manifest and the exact dependency/conflict contract |
| 120 | `POST /v1/operator/catalog-manifests` | JSON | Yes | `admin`; typed package/version/digest confirmation, fresh `201`, replay/already-published `200` |
| 121 | `GET /v1/operator/machine-profiles` | JSON | Read | `view`; safe profile filter and a filter-bound keyset cursor |
| 122 | `POST /v1/operator/machine-profiles/preview` | JSON | Yes, preview | `admin`; validates the selected packages and pins the canonical profile digest |
| 123 | `POST /v1/operator/machine-profiles` | JSON | Yes | `admin`; typed profile/revision/digest confirmation, fresh `201`, replay/already-published `200` |
| 124 | `POST /v1/operator/machines/{id}/profile-assignment-preview` | JSON | Yes, preview | `admin`; resolves the compatible dependency graph and the exact job impact |
| 125 | `POST /v1/operator/machines/{id}/profile-assignments` | JSON | Yes | `admin`; fresh `201` / replay `200`; atomic desired states, dependency-ordered jobs, edges, receipt and audit |
| 126 | `GET /downloads/agent/{arch}` | download | Read / download | `view`; the existing `amd64` / `arm64` and Linux aliases, plus the published `darwin-amd64` / `darwin-arm64`. Every download reopens a no-follow descriptor and checks the version, ELF / Mach-O architecture, archive layout, size and SHA-256 again |
| 127 | `GET /settings/tailnet` | HTML | Read | `view`; shows the source observation time, stable peer identity, and the not-enrolled / ignored / online-without-heartbeat / retired-but-online categories |
| 128 | `POST /settings/tailnet/peer-ignore-preview` | HTML form | Yes, preview | `admin`; pins the peer stable ID, current hostname, expiry, reason and revision |
| 129 | `POST /settings/tailnet/peer-ignores` | HTML form | Yes | `admin`; typed hostname confirmation, preview digest, revision, idempotency and atomic audit |
| 130 | `GET /v1/operator/tailnet` | JSON | Read | `view`; canonical reconcile DTO; an unavailable source is kept apart from an empty list, local active ignore rules stay readable, and no collection is null |
| 131 | `POST /v1/operator/tailnet/peer-ignore-preview` | JSON | Yes, preview | `admin`; stable node ID identity, 1..366-day expiry and the current rule revision |
| 132 | `PUT /v1/operator/tailnet/peer-ignores/{id}` | JSON | Yes | `admin`; fresh and replay both return `200`, and the replay header and body match; domain state, receipt and audit commit atomically |
| 133 | `GET /tenant/maintenance` | HTML | Read | `view`; shows the current retention policy, revision, last cleanup and restore drill state |
| 134 | `POST /tenant/maintenance/retention/prune-preview` | HTML form | Yes, preview | `admin`; uses the current Hub policy to pin the evaluation time, revision, the delete and keep counts of ten tables, and the protected newest evidence |
| 135 | `POST /tenant/maintenance/retention/prunes` | HTML form | Yes | `admin`; literal `DELETE N ROWS`, reason, revision, preview digest and idempotency; deletion, retention ledger, receipt and audit commit atomically |
| 136 | `GET /v1/operator/maintenance/retention` | JSON | Read | `view`; canonical policy, revision, and a latest state that tells never-run apart from zero-row-run |
| 137 | `POST /v1/operator/maintenance/retention/prune-preview` | JSON | Yes, preview | `admin`; may state the policy and evaluation time explicitly to the second; returns the exact boundaries/counts/confirmation/digest |
| 138 | `POST /v1/operator/maintenance/retention/prunes` | JSON | Yes | `admin`; fresh and replay both `200`; a stale revision or scope fails closed, and the domain deletion and its evidence commit atomically |
| 139 | `GET /tenant/maintenance/restore-drills/{id}` | HTML | Read | `view`; shows queued/running/succeeded/failed, the pinned backup identity, and the result or a typed failure |
| 140 | `POST /tenant/maintenance/restore-drill-preview` | HTML form | Yes, preview | `admin`; pins the name/size/mtime/SHA-256 of the latest standalone backup, the live expected values and `VERIFY filename` |
| 141 | `POST /tenant/maintenance/restore-drills` | HTML form | Yes | `admin`; durable enqueue after confirmation, then redirects to the operation detail; does not replace the production database |
| 142 | `POST /v1/operator/maintenance/restore-drill-preview` | JSON | Yes, preview | `admin`; strict empty object; returns the pinned backup identity, live expected values, confirmation and digest |
| 143 | `POST /v1/operator/maintenance/restore-drills` | JSON | Yes | `admin`; durable async enqueue, fresh `202` / replay `200`; operation, receipt and audit commit atomically |
| 144 | `GET /v1/operator/maintenance/restore-drills` | JSON | Read | `view`; bounded newest-first durable operation ledger |
| 145 | `GET /v1/operator/maintenance/restore-drills/{id}` | JSON | Read | `view`; safe operation detail; does not return the run token, private reason or idempotency material |
| 146 | `GET /v1/operator/tickets` | JSON | Read | `view`; fixed `[from,to]` Hub receive-time snapshot, 1..30 days and an opaque provider filter; bounded, scrubbed provider, machine, agent and error evidence |
| 147 | `POST /v1/operator/verifiers/preview` | JSON | Yes | `admin`; pure preview; returns the policy and a `preview_digest` bound to kind, name and failure domain; only `fleet_peer_agent` has `grants_deployment_gate=true`; writes zero rows |
| 148 | `POST /v1/operator/verifiers` | JSON | Yes | `admin`; canonical; fresh `201` returns the plaintext credential once, and replay `200` carries no credential and returns `revoke_and_register` |
| 149 | `GET /v1/operator/verifiers` | JSON | Read | `view`; the active and revoked counts match the rows, and there is no credential or hash field |
| 150 | `GET /v1/operator/verifiers/{id}` | JSON | Read | `view`; state matches `revoked_at`, and `last_seen_at` is the write time that the Hub observed |
| 151 | `POST /v1/operator/verifiers/{id}/revocation-preview` | JSON | Yes | `admin`; exact `{}`; fixed impact: the registry row and existing evidence are kept |
| 152 | `POST /v1/operator/verifiers/{id}/revocations` | JSON | Yes | `admin`; revision CAS + `Idempotency-Key`; the credential stops working but the row and evidence are kept, and a job whose only producer this was moves to `producer_revoked` |
| 153 | `POST /v1/operator/verifiers/{id}/assignment-preview` | JSON | Yes, preview | `operate`; exact `{"job_id":…}`, read only; the digest binds both identities and the fixed policy (separation rule, kind-specific satisfied_by and gate, assignment needs a terminal job, the Hub sends no commands) and deliberately does not bind the job state |
| 154 | `POST /v1/operator/verifiers/{id}/assignments` | JSON | Yes | `operate`; preview digest + literal `confirm_verifier_name` + `Idempotency-Key`; assignment row, receipt and audit in the same transaction; the same failure domain is refused with `409`. A fleet peer is complete only when all three required rules arrive after the same assignment; other kinds need one row |
| 155 | `POST /jobs/{id}/verifier-assignment-preview` | HTML form | Yes, preview | `operate`; the job page lists only active verifiers in a different failure domain; the confirmation page carries the reason and the preview digest |
| 156 | `POST /jobs/{id}/verifier-assignments` | HTML form | Yes | `operate`; the writer compares the literal verifier name confirmation in the same transaction; on success, 303 back to the job page, which then shows the assignment as waiting for a report |
| 157 | `GET /machines/configuration` | HTML | Read | `view`; the Devices > Configuration board: published policies, current assignments, each device's effective settings, verdict and last report time
| 158 | `POST /machines/configuration/policy-preview` | HTML form | Yes, preview | `admin`; read only; returns the current and next revision, canonical settings digest, preview digest and the count of affected devices
| 159 | `POST /machines/configuration/policies` | HTML form | Yes | `admin`; typed policy-id confirmation; publishing the same values again creates no new revision, and an `expected_revision` mismatch returns a conflict
| 160 | `POST /machines/configuration/assignment-preview` | HTML form | Yes, preview | `admin`; read only; returns the policy in effect now and the values after the assignment; a missing policy or revision returns `404`
| 161 | `POST /machines/configuration/assignments` | HTML form | Yes | `admin`; typed scope-id confirmation; assignment, receipt and audit in the same transaction
| 162 | `GET /v1/operator/settings` | JSON | Read | `view`; the same operator service as the Web board; the verdict is the first that holds in the order never_reported, unknown, mismatch, pending, applied
| 163 | `POST /v1/operator/setting-policies/preview` | JSON | Yes, preview | `admin`; writes zero rows; `preview_digest` binds the canonical settings
| 164 | `POST /v1/operator/setting-policies` | JSON | Yes | `admin`; fresh `201`, replay/unchanged `200`; policy row, receipt and audit in the same transaction
| 165 | `POST /v1/operator/setting-assignments/preview` | JSON | Yes, preview | `admin`; writes zero rows; returns the count of devices that this scope covers
| 166 | `POST /v1/operator/setting-assignments` | JSON | Yes | `admin`; scope accepts only machine (must exist and not be retired) or channel; the same digest creates no new assignment revision
| 167 | `GET /machines/compliance` | HTML | Read | `view`; the Devices > Compliance board: four verdict counts, the published policies and what they do on noncompliance, the current assignments, and for each device its verdict, the result of every rule behind it, and how far each action has gone (not triggered / in grace period / in effect); when a policy carries actions, one more line counts the devices whose jobs are held back
| 168 | `POST /machines/compliance/policy-preview` | HTML form | Yes, preview | `admin`; read only; rules come from checkboxes with one row per rule kind, and actions also have one row per kind (checkbox + grace seconds), so this flat form cannot express a repeated rule or a repeated action
| 169 | `POST /machines/compliance/policies` | HTML form | Yes | `admin`; typed policy-id confirmation; the same rules and actions written in another order are the same policy and create no new revision; the confirmation page always carries back each action's grace seconds, because 0 means "takes effect as soon as the device is judged noncompliant", not "left empty"
| 170 | `POST /machines/compliance/assignment-preview` | HTML form | Yes, preview | `admin`; read only; returns the policy in effect now and the rules and actions after the assignment; a missing policy or revision returns `404`
| 171 | `POST /machines/compliance/assignments` | HTML form | Yes | `admin`; typed scope-id confirmation; assignment, receipt and audit in the same transaction
| 172 | `GET /v1/operator/compliance` | JSON | Read | `view`; verdicts and action states are computed on read and not stored, and the response carries the verdict time; each device comes back with the pass / fail / unmeasured result of every rule and the state of every action, plus the count of devices whose jobs are held back
| 173 | `POST /v1/operator/compliance-policies/preview` | JSON | Yes, preview | `admin`; writes zero rows; `preview_digest` binds the canonical rules
| 174 | `POST /v1/operator/compliance-policies` | JSON | Yes | `admin`; fresh `201`, replay/unchanged `200`; policy row, receipt and audit in the same transaction
| 175 | `POST /v1/operator/compliance-assignments/preview` | JSON | Yes, preview | `admin`; writes zero rows; returns the count of devices that this scope covers
| 176 | `POST /v1/operator/compliance-assignments` | JSON | Yes | `admin`; scope accepts only machine (must exist and not be retired) or channel; the same digest creates no new assignment revision
| 177 | `GET /v1/operator/machines/{id}/actions` | JSON | Read | `view`; the `schema_version=9` device action catalog. Each action carries a closed `surface` (`operator-api` / `web`); a `web` action has no operator API path, so `method` / `path` are absent rather than filled with a path that cannot do the job. Of the fourteen named actions, retire / restore shows only the direction that changes state, so the device's assigned user sees at most thirteen rows on a Linux device and everyone else at most twelve. Only an administrator of a device in conflict sees `identity_accept`. Sync device data is blocked with `device_sync_capability_unconfirmed` until the device's latest check-in says its agent can sync on request, and Collect diagnostics with `diagnostics_capability_unconfirmed` until it says its agent can collect diagnostics. An expired unused ticket blocks revocation with `enrollment_token_expired`. `connect` and `open_terminal` are the two `surface=web` actions, and `open_terminal` appears only for the device's assigned user and only on a Linux device; each action's availability comes straight from the preview/read contract that guards its write path, and the catalog does not judge it a second time; rename and registry notes are available for active and retired devices, and their own dedicated previews judge the input; lists only the actions for which the principal holds the capability
| 178 | `GET /reports` | HTML | Read | `view`; the reports landing page. Before you open a report, it says what it answers, how wide its scope is, how far back it can see and whether it can be exported whole; "how far back" is the smaller of the current retention period and the report's single-read limit; only a report that is complete within its scope gets an export link
| 179 | `GET /v1/operator/reports` | JSON | Read | `view`; the canonical DTO of the same report list; accepts no query parameter
| 180 | `GET /machines/{id}/timeline` | HTML | Read | `view`; the event timeline of one device. Registry, health judgement, jobs and operator actions form one line from newest to oldest, and each row comes from the reader that its own page uses; each source states how many rows it read and whether it read them all. The picker and Apply keep the requested 1–30 days (default 7). The one-day summary starts with **Last day:**. Incomplete operator actions link to Audit for the same device and period
| 181 | `GET /machines/{id}/timeline.csv` | CSV | Read / download | `view`; exports the selected period’s events, then one `incomplete` row per affected source with English guidance and, for operator actions, the Audit path. The file name includes the machine ID. The ticket CSV rules apply (BOM, UTC RFC 3339 nanosecond times, per-cell spreadsheet formula protection)
| 182 | `GET /v1/operator/machines/{id}/timeline` | JSON | Read | `view`; the canonical DTO of the same timeline; both ends of the window round to whole seconds to match the audit time filter, and only `days` is accepted
| 183 | `GET /tenant/data` | HTML | Read | `view`; 20 data categories cover 70 tables with device data. In 10 categories, some or all rows expire by age. Each entry lists contents, source, free text, retention, effect of retirement and where to view it. AI usage, disk cleanup and loops list their separate periods.
| 184 | `GET /machines/{id}/data` | HTML | Read | `view` shows per-device counts including error records and hourly totals above the limit. Only categories with one period have a cutoff. Undated rows count without affecting the oldest and newest times.
| 185 | `GET /machines/{id}/data.csv` | CSV | Read / download | `view`; exports exactly the categories on screen, no more and no fewer; follows the same CSV contract as tickets and the timeline (BOM, UTC RFC 3339 nanosecond times, per-cell spreadsheet formula protection)
| 186 | `GET /v1/operator/data-disclosure` | JSON | Read | `view`; the `schema_version=1` canonical DTO of the disclosure page; accepts no query parameter
| 187 | `GET /v1/operator/machines/{id}/data` | JSON | Read | `view`; the canonical DTO of the same per-device retained data; accepts no query parameter
| 188 | `GET /reports/enrollment` | HTML | Read | `view`; the enrollment report. Did the devices you meant to manage arrive? Each registry row falls in exactly one stage (enrolled / took a credential and never came back / waiting for it / ticket expired unused / no usable ticket / retired), each with "what this is" and "next step"; devices that have not arrived come first, the longest waiting at the top; accepts no query parameter
| 189 | `GET /reports/enrollment.csv` | CSV | Read / download | `view`; exports exactly the rows on screen, no more and no fewer; follows the same CSV contract as tickets, the timeline and the data disclosure (BOM, UTC RFC 3339 nanosecond times, per-cell spreadsheet formula protection)
| 190 | `GET /v1/operator/enrollment-report` | JSON | Read | `view`; the `schema_version=1` canonical DTO of the enrollment report; accepts no query parameter; refuses to return an undercounted denominator when the registry has more than 2,000 rows
| 191 | `POST /machines/enrollment/limit-preview` | HTML | Yes | `admin`; the review page for changing the enrollment limit. Three cards together show the current limit, the new limit and how many devices are in the registry; an empty count field is refused, not read as 0; a limit below the current count says plainly that it cannot retire any device
| 192 | `POST /machines/enrollment/limits` | HTML | Yes | `admin`; confirm. Requires the preview digest, `expected_revision` and an idempotency key; removing the limit takes the same path and records who removed it
| 193 | `GET /v1/operator/enrollment-limit` | JSON | Read | `view`; the `schema_version=1` canonical DTO of the enrollment limit; the device count shares one SQL rule with the enrollment report's denominator; with no limit set it returns "no limit", not a limit of 0; accepts no query parameter
| 194 | `POST /v1/operator/enrollment-limit/preview` | JSON | Yes | `admin`; pure preview, checks 0..10000 devices; the digest binds "what to change it to", not "how many devices there are now"
| 195 | `POST /v1/operator/enrollment-limit` | JSON | Yes | `admin`; fresh and replay both return `200`; an expired preview returns `412`, and a ticket that hits the limit returns `409`; a replay returns today's limit, not the value it was changed to then
| 196 | `GET /reports/software` | HTML | Read | `view`; the software inventory. The headline counts tools without reported versions separately, including installed tools whose version is unknown. What is installed across the fleet, which version each is, which devices lack it, and whether that version describes the copy that is running; one cell per device per tool, six mutually exclusive and exhaustive states (same as the newest on the fleet / older than the newest on the fleet / cannot compare / installed but the version cannot be read / not on this device / never reported), each with "what this is" and "next step"; cells where something is installed carry a second axis (the measured file is the running file / the running file is another file / the running file is no longer on disk / a process runs it but cannot say which file / process detection did not finish / no process running it was found / this observation says nothing about processes) and the two files it names; the "the running file is another file" and "no longer on disk" cells get their own section ahead of version mismatches; "newest" means the newest version seen on the fleet, and that limitation stays on screen; accepts no query parameter
| 197 | `GET /reports/software.csv` | CSV | Read / download | `view`; one row is "one device × one tool", no more and no fewer cells, with 15 columns including "Version source", "File the version was measured on" and "Running file"; follows the same CSV contract as tickets, the timeline, the data disclosure and the enrollment report (BOM, UTC RFC 3339 nanosecond times, per-cell spreadsheet formula protection)
| 198 | `GET /v1/operator/software-report` | JSON | Read | `view`; the `schema_version=2` canonical DTO of the software inventory (`runtime` / `misattributed` / `runtime_states`; adding a field means raising the version by 1, and the strict decoder refuses a whole document with an unknown field); accepts no query parameter; refuses to return an undercounted inventory when the denominator exceeds 2,000 devices or the report exceeds 200 tools
| 199 | `GET /reports/install` | HTML | Read | `view`; per-device install state. Which devices did I tell to install what, and what do I see on them? One cell per device per resource, ten mutually exclusive and exhaustive states (assigned matches seen / assigned is newer than seen / assigned is older than seen / cannot compare / the assignment states no version / installed but the version cannot be read / assigned but not on this device / assigned but this item cannot be seen / assigned but this device never reported / never assigned), each with "what this is" and "next step"; "assigned" takes the highest revision among the machine scope and the scope of the device's channel, the same rule as what the agent actually receives; "assigned is older than seen" is not described as behind or failed, and the sentence "software can reach a device by paths other than assignments" stays on screen; cells that the device reports as present also answer "does the seen version describe the copy that is running" (the same rule and sentences as the software inventory); cells measured on the wrong file get their own section ahead of "assigned differs from seen" and are also marked in every cell of the resource × device table, and the summary card and the report's line both carry that count; accepts no query parameter
| 200 | `GET /reports/install.csv` | CSV | Read / download | `view`; one row is "one device × one resource", no more and no fewer cells; follows the same CSV contract as tickets, the timeline, the data disclosure, the enrollment report and the software inventory (BOM, UTC RFC 3339 nanosecond times, per-cell spreadsheet formula protection); `Version source` / `File the version was measured on` / `Running file` each take their own column, because someone sorting by `Seen version` can tell only from those columns that the row measured the wrong file
| 201 | `GET /v1/operator/install-report` | JSON | Read | `view`; the `schema_version=2` canonical DTO of per-device install state (`misattributed`, `runtime_states`, `runtime` on each row, `misattributed_on` for each resource); accepts no query parameter; refuses to return an undercounted report when the denominator exceeds 2,000 devices or there are more than 200 resources
| 202 | `GET /reports/profile` | HTML | Read | `view`; releases and assignments. What happened after this profile was published? Each published revision has four states (devices run it / only retired devices still run it / published to a newer version / published but assigned to no device), and each (package, version) it names has four states (assigned and seen / assigned but no device reported it / not assigned but seen / neither assigned nor ever seen); "published but assigned to no device" and "names a version this Hub has never seen" each have their own section and are not buried in the big table; cells whose seen version was measured on a file that nobody runs get one more section, ahead of "assigned to no device", and the per-version table also lists how many devices were measured wrong; accepts no query parameter
| 203 | `GET /reports/profile.csv` | CSV | Read / download | `view`; one row is "one published revision × one package version it names", no more and no fewer rows. With one row per device instead, a profile assigned to no device would have no row in the file; the devices running it share one cell and retired ones are marked; `Measured on the wrong file` is its own column, and devices measured on the wrong file still count toward how many devices saw it; follows the same export pipeline as tickets, the timeline, enrollment, the software inventory and install state (BOM, formula neutralization, UTC, the limitation sentence as the last column)
| 204 | `GET /v1/operator/profile-report` | JSON | Read | `view`; the `schema_version=2` canonical DTO of the release and assignment comparison; four states for each published profile revision, and four states for each (package, version) it names; each cell's `seen_misattributed_on` is a subset of `seen_on`, and the report-wide `seen_misattributed` counts cells, neither creating a fifth state; for a cell measured on the wrong file, the next step changes to checking the executable and its version in per-device install state; "was it ever assigned" reads the whole `desired_state` history, not the current intent; accepts no query parameter; refuses to return an undercounted report when the denominator exceeds 2,000 devices or there are more than 500 published versions
| 205 | `POST /machines/{id}/display-name-preview` | HTML | Yes, preview | `admin`; the rename review of the device actions. Lists the current name, new name, immutable machine ID, the key changes of name-based expectations, and whether the pending enrollment ticket label changes too; requires a reason but does not write it
| 206 | `POST /machines/{id}/display-name` | HTML | Yes | `admin`; applies through the canonical service after a literal confirmation of the current name; on success it still redirects to the detail by machine ID; a replay does not rename again
| 207 | `POST /v1/operator/machines/{id}/display-name-preview` | JSON | Yes, preview | `admin`; read only, no-store; checks the new name's format and duplicates across the registry; the digest binds the current name and the fixed impact
| 208 | `PUT /v1/operator/machines/{id}/display-name` | JSON | Yes | `admin`; registry name, unredeemed ticket label, immutable receipt and audit in the same transaction; machine ID, agent credential, token/hash, hostname, channel and lifecycle do not change; stale preview `412`, missing or mismatched confirmation `428`, duplicate name `409`
| 209 | `POST /machines/{id}/notes-preview` | HTML | Yes, preview | `admin`; the registry notes review of the device actions; shows the old value, new value, reason and fixed impact; requires a reason but does not write it
| 210 | `POST /machines/{id}/notes` | HTML | Yes | `admin`; applies through the canonical service after a literal confirmation of the current display name; success and replay both redirect to the actions area by machine ID
| 211 | `POST /v1/operator/machines/{id}/notes-preview` | JSON | Yes, preview | `admin`; read only, no-store; an empty string clears the notes, any other notes are limited to 1000 bytes of UTF-8 with no leading or trailing whitespace; the digest binds the old and new values
| 212 | `PUT /v1/operator/machines/{id}/notes` | JSON | Yes | `admin`; notes CAS, immutable receipt and audit in the same transaction; the receipt and audit do not copy the free text; machine ID, device settings and agent do not change; stale preview `412`, missing preview or mismatched name `428`
| 213 | `GET /v1/operator/daily-report` | JSON | Read | `view`; `schema_version=1`; the running Hub builds the exact notification body from its own expectations, public URL and restore drill section; 1 second to 30 days, default 24 hours; does not send and does not write a notification receipt; `clawctl-hub report` uses only this API in normal mode, and enters the stopped-service fence only with an explicit `--db`
| 214 | `POST /preferences/navigation-language` | HTML form | Yes, browser preference | `view` · Switch between `en` and `zh-Hant`. The same-origin form sends one `locale` and one bounded local `return_to`. GET and HEAD pages keep their URL. Reviews return to the original form by GET. Action results and refusals return to their back page. An invalid switch returns 400 with navigation and a link to the validated return page or `/`. Cross-site POST returns `CROSS_ORIGIN_REQUEST`. An HttpOnly SameSite=Lax cookie stores the choice without a Store or audit write. Without the cookie the console follows `Accept-Language` and defaults to English. |
| 215 | `GET /v1/operator/machines/{id}/assigned-user` | JSON | Read | `view`; user identifier, sign-in name, version and `ETag` |
| 216 | `PUT /v1/operator/machines/{id}/assigned-user` | JSON | Yes | `admin`; checks the Tailnet roster or active local account, name confirmation, version, request replay and audit; `none` removes the assignment |
| 217 | `POST /machines/{id}/assigned-user-preview` | HTML form | Read / preview | `admin`; shows the current and target user and keeps the expected version; requires the device name |
| 218 | `POST /machines/{id}/assigned-user` | HTML form | Yes | `admin`; applies the assignment or its removal, then returns to the device detail; an unavailable source and an empty roster are shown differently |
| 219 | `GET /machines/{id}/terminals/{session}` | HTML | Read / input | `operate`; a terminal that this operator opened on this device, which shows output as it arrives and accepts input. The device page's "Open terminal" posts to row 219 |
| 220 | `POST /machines/{id}/terminals` | HTML | Yes | `operate`; the device page's "Open terminal" posts here; opens a terminal on this device and, on success, goes to that terminal page; sending the same open request again returns to the same terminal |
| 221 | `GET /machines/{id}/terminals/{session}/socket` | HTML | Read / input | `operate`; the terminal connection. This operator's terminal page sends and receives the session's input and output over this connection. The device page's "Open terminal" posts to row 219 |
| 222 | `POST /deployments/{id}/skip-failed-batch-preview` | HTML form | Yes, preview | `operate`; skip failed batch, labeled on its own. An empty reason is refused before the review. The digest differs from Continue |
| 223 | `POST /deployments/{id}/skip-failed-batch` | HTML form | Yes | `operate`; confirms the channel. The reason goes into the audit and a Hub event. Failed jobs are not reopened. Cannot close the last batch as finished |
| 224 | `POST /v1/operator/deployments/{id}/skip-failed-batch-preview` | JSON | Yes, preview | `operate`; the same eligibility as the HTML route. Cannot run when the opened batch has no failed terminal state or there is no next batch |
| 225 | `POST /v1/operator/deployments/{id}/skip-failed-batches` | JSON | Yes | `operate`; a plain Continue on a failed batch returns `DEPLOYMENT_CONTINUE_REFUSED`. MCP does not call this route |
| 226 | `GET /v1/operator/disk-clean/summaries` | JSON | Read | `view`; disk-clean summaries that are assigned or reported. Hub verdict, expiry, digest, disk_free_min_percent and attention. Accepts no query |
| 227 | `GET /v1/operator/disk-clean/summaries/{id}` | JSON | Read | `view`; one device. Returns 404 when the registry has no such device. An enrolled device without an assignment still returns stale |
| 228 | `POST /v1/operator/disk-clean/profile-preview` | JSON | Yes, preview | `admin`; renders the conf and digest, writes no revision |
| 229 | `POST /v1/operator/disk-clean/profiles` | JSON | Yes | `admin`; expected_revision, preview_digest, Idempotency-Key. The same conf creates no new revision. Fresh 201, replay or unchanged 200 |
| 230 | `POST /v1/operator/disk-clean/dry-run-preview` | JSON | Yes, preview | `admin`; names the dry-run targets. Blockers do not enter the digest |
| 231 | `POST /v1/operator/disk-clean/dry-runs` | JSON | Yes | `admin`; one reversible job per device. Fresh 201, replay 200 |
| 232 | `POST /v1/operator/disk-clean/canary-preview` | JSON | Yes, preview | `admin`; the canary is exactly one device |
| 233 | `POST /v1/operator/disk-clean/canaries` | JSON | Yes | `admin`; opens only the first batch. Creates no job for the other devices before continue |
| 234 | `POST /v1/operator/disk-clean/continuation-preview` | JSON | Yes, preview | `admin`; the digest includes the current state |
| 235 | `POST /v1/operator/disk-clean/continuations` | JSON | Yes | `admin`; opens the other devices only after a pause and a successful canary |
| 236 | `POST /v1/operator/disk-clean/abandonment-preview` | JSON | Yes, preview | `admin`; abandoning opens no new job |
| 237 | `POST /v1/operator/disk-clean/abandonments` | JSON | Yes | `admin`; refused while a job in progress has not finished. The assignment stays |
| 238 | `POST /machines/{id}/keyed-installer` | download | Read / download | `admin`; verified Linux or macOS bootstrap plus Hub URL and one-time enrollment token; no redemption; no-store |

| 239 | `GET /account/security` | HTML | Read | `view`; every role, own account only; local sessions only; Tailscale principals receive 404 |
| 240 | `POST /account/security/totp/begin` | HTML | Mutation | `view`; every role, own account only; local sessions only; Tailscale principals receive 404 |
| 241 | `POST /account/security/totp/confirm` | HTML | Mutation | `view`; every role, own account only; local sessions only; Tailscale principals receive 404 |
| 242 | `POST /account/security/totp/disable` | HTML | Mutation | `view`; every role, own account only; local sessions only; Tailscale principals receive 404 |
| 243 | `POST /account/security/password` | HTML | Mutation | `view`; every role, own account only; local sessions only; Tailscale principals receive 404 |
| 244 | `POST /account/security/recovery-codes/regenerate` | HTML | Mutation | `view`; every role, own account only; local sessions only; password plus authenticator required; replaces ten codes, shown once; shared lockout and audit without codes; host alternative `regenerate-recovery-codes` |
| 245 | `GET /account/users` | HTML | Read | `admin`; active local session only; password and current TOTP for mutations |
| 246 | `POST /account/users/create` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 247 | `POST /account/users/disable` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 248 | `POST /account/users/enable` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 249 | `POST /account/users/email` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 250 | `POST /account/users/rename` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations |
| 251 | `GET /v1/operator/script-catalog` | JSON | Read | `view`; embedded catalog metadata and closed args schema |
| 252 | `POST /v1/operator/script-runs/preview` | JSON | Preview | `operate` for read scripts; validated explicit targets and audit |
| 253 | `POST /v1/operator/script-runs` | JSON | Mutation | Matching preview digest, idempotency key; atomic catalog job fanout and audit |
| 254 | `GET /v1/operator/schedules` | JSON | Read | `view`; bounded schedule list with revision, next run, pause reason and last jobs |
| 255 | `GET /v1/operator/schedules/{id}` | JSON | Read | `view`; stored schedule configuration and run metadata |
| 256 | `POST /v1/operator/schedules/{operation}/{phase}` | JSON | Preview / Mutation | `operate` for read scripts, `admin` for write scripts; `upsert` / `set-enabled`, `preview` / `apply`; apply binds preview digest, expected revision and idempotency key; returns the next five runs |
| 257 | `POST /v1/operator/schedules/{id}/run-now` | JSON | Mutation | `operate` for read scripts, `admin` for write scripts; required Idempotency-Key, saved job-ID replay, approved hash and overlap guard |
| 258 | `GET /v1/operator/jobs-summary` | JSON | Read | `view`; bounded supervision counts, latency and Hub threshold flags |
| 259 | `GET /v1/operator/approvals-summary` | JSON | Read | `view`; observed approvals; disk_ops ledger counts/oldest pending age; legacy unpersisted preview metrics remain null |
| 260 | `GET /v1/operator/hub-status` | JSON | Read | `view`; uptime, storage sizes, restore evidence and machine coverage; no paths or secrets |

| 261 | `GET /account/service-tokens` | HTML | Admin | Local human session and MFA; service token management |
| 262 | `POST /account/service-tokens/create` | HTML | Admin | Local human session and MFA; service token management |
| 263 | `POST /account/service-tokens/revoke` | HTML | Admin | Local human session and MFA; service token management |
| 264 | `GET /v1/operator/service-tokens/self` | JSON | Read | Service token only; own metadata, no allowlist requirement |
| 265 | `POST /v1/operator/service-tokens/rotate` | JSON | Yes | Service token only; newest chain token; 10-minute overlap |
| 266 | `GET /v1/operator/disk-ops/policies` | JSON | Read | Human view; immutable disk policy history; paths included, token-ineligible |
| 267 | `GET /v1/operator/disk-ops/policies/{id}` | JSON | Read | Human view; latest revision; token-ineligible |
| 268 | `POST /v1/operator/disk-ops/policies/preview` | JSON | Preview / Mutation | Human admin; normalized policy/revision/digest/30-minute expiry |
| 269 | `POST /v1/operator/disk-ops/policies` | JSON | Preview / Mutation | Human admin; default-off flag, preview binding, idempotency and atomic audit |
| 270 | `GET /v1/operator/disk-ops/approvals` | JSON | Read | View; path-free ledger, exact view-token allowlist eligible |
| 271 | `GET /tenant/disk-policies` | HTML | Read | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 272 | `GET /tenant/disk-policies/{id}` | HTML | Read | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 273 | `POST /tenant/disk-policies/preview` | HTML | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 274 | `POST /tenant/disk-policies/apply` | HTML | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 275 | `GET /tenant/approvals` | HTML | Read | Human view; state/machine/operation filters; decisions visible to admins only |
| 276 | `POST /tenant/approvals/preview` | HTML | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 277 | `POST /tenant/approvals/apply` | HTML | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 278 | `POST /v1/operator/disk-ops/approvals/{id}/decision/preview` | JSON | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |
| 279 | `POST /v1/operator/disk-ops/approvals/{id}/decision` | JSON | Preview / Mutation | Human admin; canonical service, no integration required; preview binding and reauthentication on UI apply |

| 280 | `GET /v1/operator/disk-ops/status/{machine_id}` | JSON | Read | Human view; path-bearing status; token-ineligible |
| 281 | `GET /machines/{id}/disk` | HTML | Read | Human view; status, previews, safe cleanup and schedules |
| 282 | `POST /machines/{id}/disk/actions` | HTML | Preview / Mutation | Human admin; CSRF, preview binding, apply reauthentication and audit |

The inventory excludes six public account routes; API-SURFACE includes them.

HTML/BFF handlers are in `internal/web/web.go`, `internal/web/actions.go`,
`internal/web/terminal_open.go`,
`internal/web/verifier_assignment_actions.go` and `internal/web/assigned_user.go`.
The terminal connection is in `cmd/clawctl-hub/operator_terminal_socket.go`.
The 216 operator JSON routes (Secrets status comes from `internal/web/secrets.go`) are in `cmd/clawctl-hub/operator_api.go`, `cmd/clawctl-hub/operator_disk_clean_api.go`,
`cmd/clawctl-hub/operator_assigned_user_api.go`,
`cmd/clawctl-hub/operator_deployment_api.go`, `cmd/clawctl-hub/operator_artifact_api.go`,
`cmd/clawctl-hub/operator_artifact_fetch_api.go`, `cmd/clawctl-hub/operator_update_api.go`,
`cmd/clawctl-hub/operator_audit_api.go`, `cmd/clawctl-hub/operator_change_api.go`,
`cmd/clawctl-hub/operator_machine_lifecycle_api.go`, `cmd/clawctl-hub/operator_diagnostic_api.go`,
`cmd/clawctl-hub/operator_ticket_api.go`, `cmd/clawctl-hub/operator_report_api.go`,
`cmd/clawctl-hub/operator_enrollment_limit_api.go`,
`cmd/clawctl-hub/operator_machine_rename_api.go`,
`cmd/clawctl-hub/operator_catalog_api.go`, `cmd/clawctl-hub/operator_retention_api.go`,
`cmd/clawctl-hub/operator_restore_drill_api.go`,
`cmd/clawctl-hub/operator_verification_assignment_api.go` and the other `cmd/clawctl-hub/operator_*_api.go` files. The shared
domain service is in `internal/operator/`.

| 283 | `GET /v1/operator/disk-ops/reports` | operator.DiskReports | No | View; finalized summaries, no private paths |
| 284 | `GET /v1/operator/disk-ops/reports/{id}` | operator.DiskReport | No | View; cursor/limit <=100; sanitized display paths |
| 285 | `GET /disk-reports/{id}` | operator.DiskReportHuman | No | Human viewer; admin may see full paths; exact human decisions, quarantine and restore available |
| 286 | `POST /v1/operator/disk-ops/actions/preview` | JSON | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 287 | `POST /v1/operator/disk-ops/actions/decide` | JSON | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 288 | `GET /v1/operator/disk-ops/quarantine/{machine_id}` | JSON | Read | P2-04 human-only quarantine / restore |
| 289 | `POST /v1/operator/disk-ops/restores/preview` | JSON | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 290 | `POST /v1/operator/disk-ops/restores` | JSON | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 291 | `POST /disk-reports/{id}/actions` | HTML form | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 292 | `POST /disk-actions/apply` | HTML form | Human admin + fresh reauth | P2-04 human-only quarantine / restore |
| 293 | `GET /machines/{id}/quarantine` | HTML | Read | P2-04 human-only quarantine / restore |
| 294 | `POST /machines/{id}/quarantine/restore` | HTML form | Human admin + fresh reauth | P2-04 human-only quarantine / restore |

| 295 | `GET /v1/operator/disk-ops/alerts` | JSON | No | P2-05; exact view permission; shared operator service and audited human mutations |
| 296 | `GET /v1/operator/disk-ops/ownership/{machine_id}/{scope}` | JSON | No | P2-05; exact view permission; shared operator service and audited human mutations |
| 297 | `POST /v1/operator/disk-ops/ownership/preview` | JSON | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 298 | `POST /v1/operator/disk-ops/ownership` | JSON | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 299 | `POST /v1/operator/disk-ops/alerts/ack/preview` | JSON | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 300 | `POST /v1/operator/disk-ops/alerts/ack` | JSON | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 301 | `GET /tenant/disk-alerts` | HTML | No | P2-05; exact view permission; shared operator service and audited human mutations |
| 302 | `POST /tenant/disk-alerts/ack/preview` | HTML | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 303 | `POST /tenant/disk-alerts/ack` | HTML | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 304 | `POST /machines/{id}/disk/ownership` | HTML | Yes | P2-05; exact admin permission; shared operator service and audited human mutations |
| 305 | `GET /tenant/schedules` | HTML | No | `view`; schedule list |
| 306 | `GET /tenant/schedules/new` | HTML | No | `operate`; new schedule form |
| 307 | `GET /tenant/schedules/{id}` | HTML | No | `view`; schedule detail |
| 308 | `GET /tenant/schedules/{id}/edit` | HTML | No | `operate`; edit schedule form |
| 309 | `POST /tenant/schedules/preview` | HTML | Yes, preview | `operate`; upsert/set-enabled preview; write catalog scripts require admin |
| 310 | `POST /tenant/schedules/apply` | HTML | Yes | `operate`; digest-bound, idempotent upsert/set-enabled apply; write catalog scripts require admin |
| 311 | `POST /tenant/schedules/{id}/run-now` | HTML | Yes | `operate`; idempotent manual run; write catalog scripts require admin |
| 312 | `GET /secrets` | HTML | Read | `admin`; read-only secret reference status; never values |
| 313 | `GET /v1/operator/secrets` | JSON | Read | `admin`; name/ref/status only; never values |
| 314 | `GET /channels` | HTML | Read | `view`; channel health and metadata bindings |
| 315 | `GET /v1/operator/channels` | JSON | Read | `view`; safe channel inventory |
| 316 | `POST /channels/{operation}` | HTML | Write | `admin`; save/remove/bind/unbind, bot save/remove and chat allowlist save/remove; Idempotency-Key, channel settings revision and audit row on each; same-origin |
| 317 | `POST /secrets/test` | HTML form | Write | `admin`; configured ref test fetch; audited and same-origin; status only |
| 318 | `POST /account/service-tokens/routes` | HTML form | Human admin + fresh MFA | Exact manifest route edits; per-route old-to-new audit diff |
| 319 | `GET /attention/loops` | HTML | Read | `view`; loop episode list, policy, coverage and actionable empty state |
| 320 | `POST /attention/loops` | HTML form | Write | `admin`; policy update and acknowledge/resolve actions; key, revision and audit row on each |
| 321 | `GET /v1/operator/loops` | JSON | Read | `view`; bounded agent-reported loop evidence; optional machine filter |
| 322 | `GET /tenant/certificates` | HTML | Yes | View; TLS evidence, empty state and next actions |
| 323 | `POST /tenant/certificates` | HTML form | Yes | The Hub audits administrator changes and probe requests. Refusals keep navigation and link back to Certificates (403 for access, 400 for invalid form, days or action) |
| 324 | `GET /v1/operator/certificates` | JSON | Yes | View; sorted certificate inventory |
| 325 | `GET /v1/operator/certificates/{id}` | JSON | Yes | View; certificate configuration and latest evidence |
| 326 | `POST /v1/operator/certificates` | JSON | Yes | Human Admin; create certificate monitor |
| 327 | `PUT /v1/operator/certificates/{id}` | JSON | Yes | Human Admin; revision-checked configuration replacement |
| 328 | `DELETE /v1/operator/certificates/{id}` | JSON | Yes | Human Admin; revision-checked removal |
| 329 | `POST /v1/operator/certificates/{id}/probe` | JSON | Yes | Human Admin; revision-checked queued probe |
| 330 | `GET /v1/operator/machines/{id}/oom-kills` | JSON | Read | `view`; recent typed OOM attribution; machine detail UI and MCP |
| 331 | `GET /readiness` | HTML | Read | View; grouped Needs you / Fixing itself / Done, fleet defaults and next actions |
| 332 | `POST /readiness` | HTML | Yes | Human Admin; configure machine targets or audited fleet defaults; key, revision and audit row on each |
| 333 | `GET /v1/operator/machines/{id}/readiness` | JSON | Read | View; same checklist as UI and MCP; `clawctl-hub machine readiness` prints it in the page's sections or, with `--json`, as the same document. Groups with `saved_signin_issue` count toward `needs` even when the CLI is absent. |
| 334 | `GET /v1/operator/machines/{id}/safe` | JSON | Read | `view`; opt-in service-token route and MCP `machine_safe_detail`; recursive secret-shape/high-entropy scrub with counts and flags; machine detail Bot view renders the same projection; excluded from Hermes defaults |
| 335 | `GET /machines/join` | HTML | Read | View approval state, last installer contact and both Linux join commands when space is available, or the next expiry when full |
| 336 | `POST /machines/join/decide` | HTML form | Yes | Human Admin and fresh MFA. Approval requires installer contact within 30 seconds. Reject without a name. Each decision uses a key, reviewed digest and audit row |
| 337 | `GET /v1/operator/joins` | JSON | Read | View request metadata including `last_contact_at` and `installer_waiting` via MCP `join_requests_list` or `clawctl-hub joins --json` |
| 338 | `GET /machines/host-profile` | HTML | Read | View; Linux host setup profile and status |
| 339 | `POST /machines/host-profile` | HTML form | Yes | Human Admin; audited fleet host profile; key and revision |
| 340 | `GET /v1/operator/host-profile` | JSON | Read | View; same profile and host reports; MCP `host_profile_get` |
| 341 | `POST /machines/{id}/disks/approve` | HTML form | Yes | Human Admin + fresh MFA; single-use new disk setup, atomic audit |
| 342 | `POST /machines/{id}/disks/cancel` | HTML form | Yes | Human Admin + fresh MFA; pending jobs only, atomic audit |
| 343 | `GET /v1/operator/machines/{id}/disks` | JSON | Read | View; machine disk facts and setup results; read-only MCP `machine_disks` |
| 344 | `GET /signins` | HTML | Yes | View; fleet sign-in status and login panels |
| 345 | `GET /v1/operator/signins` | JSON | Yes | View; metadata only, no URLs or codes; A host with an invalid saved sign-in shows `saved_signin_invalid`. `clawctl-hub signins` prints it in the page's sections or, with `--json`, as the same document |
| 346 | `POST /signins/start` | HTML form | Yes | Admin + fresh MFA + CSRF; start one or several logins |
| 347 | `POST /signins/{session}/code` | HTML form | Yes | Admin + fresh MFA + CSRF; code delivered once from memory |
| 348 | `POST /signins/{session}/cancel` | HTML form | Yes | Admin + fresh MFA + CSRF; cancel login |
| 349 | `POST /signins/notifications` | HTML form | Yes | Admin + fresh MFA + CSRF; optional channel notification; key and revision |
| 350 | `GET /checks` | HTML | Read | `view`; read-only fleet check results. Operators must choose a device if the linked device is unavailable |
| 351 | `POST /checks/schedules/preview` | HTML form | Preview | `operate`; target name and short ID, five disabled schedules with localized reasons. Unavailable targets return HTTP 400 |
| 352 | `GET /v1/operator/offline-alert-settings` | JSON | Read | `view`; No-store threshold and revision |
| 353 | `POST /v1/operator/offline-alert-settings/preview` | JSON | Yes | `admin`; Read-only threshold preview and digest |
| 354 | `POST /v1/operator/offline-alert-settings` | JSON | Yes | `admin`; Revision, digest, confirmation, idempotency and audit |
| 355 | `GET /tenant/offline-alerts` | HTML | Read | `view`; Current threshold and notification rules |
| 356 | `POST /tenant/offline-alerts/preview` | HTML form | Yes | `admin`; Review current and proposed threshold |
| 357 | `POST /tenant/offline-alerts/apply` | HTML form | Yes | `admin`; Canonical confirmed apply |
| 358 | `POST /machines/{id}/execution-policy/preview` | HTML form | Yes, preview | Human admin; audited profile preview |
| 359 | `POST /machines/{id}/execution-policy/apply` | HTML form | Yes | Human admin + fresh MFA; exact preview, revision, reason, confirmation and request key |
| 360 | `POST /v1/operator/schedule-jobs/{id}/cancel` | JSON | Yes | `admin` (or operator-admin service token); cancels one scheduled job that is still `not_started` and never claimed; required reason and Idempotency-Key, receipt replay and audit |
| 361 | `GET /v1/operator/stale-machines` | JSON | Read | `view`; registry candidates that never finished enrollment and never reported, at most 100 per page, live keyset `cursor`; MCP `stale_machines_list` |
| 362 | `POST /v1/operator/machine-profiles/default-preview` | JSON | Yes, preview | `admin`; Default AI CLIs: takes the highest-version artifact in the Store for each package, and returns the manifests, missing packages, three per-OS profiles and the preview digest |
| 363 | `POST /v1/operator/machine-profiles/defaults` | JSON | Yes | `admin`; typed `default-ai-clis` and digest confirmation; publishes the reviewed manifests and profiles one by one, with derived sub-step keys, receipt and audit; fresh `201`, already-published/replay `200` |
| 364 | `POST /apps/profiles/default-preview` | HTML form | Yes, preview | `admin`; Default AI CLIs review: packages, missing artifacts and the profile revision for each OS |
| 365 | `POST /apps/profiles/default` | HTML form | Yes | `admin`; typed `default-ai-clis` confirmation; the result page lists the published profiles and links to Assignments |
| 366 | `GET /tenant/disk-clean` | HTML | Read | `view`; the latest revision, targets and dry-run evidence of each scope, and the latest 50 rollouts (shown in the state that the next reconcile will give). Reading writes nothing; an admin also gets the publish, dry-run and canary forms, and actions for each rollout that can continue or be abandoned |
| 367 | `POST /tenant/disk-clean/profile-preview` | HTML form | Yes, preview | `admin`; renders the conf, freezes the preview digest and one idempotency key, writes no revision |
| 368 | `POST /tenant/disk-clean/profiles` | HTML form | Yes | `admin`; reuses the preview's digest, expected revision and key. A replay returns the original result, and the same conf creates no new revision |
| 369 | `POST /tenant/disk-clean/dry-run-preview` | HTML form | Yes, preview | `admin`; names the targets and lists each device's blockers. No confirm button while a blocker exists |
| 370 | `POST /tenant/disk-clean/dry-runs` | HTML form | Yes | `admin`; one reversible job per device |
| 371 | `GET /tenant/verifiers` | HTML | Read | `view`; the verifier registry and the active and revoked counts; an `admin` also sees the registration form |
| 372 | `GET /tenant/verifiers/{id}` | HTML | Read | `view`; one verifier's kind, failure domain, report count and whether it counts for stable; an `admin` also sees the revoke form for an active verifier |
| 373 | `POST /tenant/verifiers/preview` | HTML form | Yes, preview | `admin`; reason required; calls `PreviewVerifier` and freezes the digest and one request key |
| 374 | `POST /tenant/verifiers` | HTML form | Yes | `admin`; `RegisterVerifier`; a fresh result shows the bearer once, only on this page (`no-store`), and a replay carries no bearer and gives the steps to revoke and register again |
| 375 | `POST /tenant/verifiers/{id}/revocation-preview` | HTML form | Yes, preview | `admin`; reason required; lists the count of kept reports and the count of jobs that depend only on this verifier |
| 376 | `POST /tenant/verifiers/{id}/revocations` | HTML form | Yes | `admin`; literal name entry, revision CAS, digest and request key; a replay returns the original result |
| 377 | `POST /tenant/disk-clean/canary-preview` | HTML form | Yes, preview | `admin`; the canary can only be chosen from devices that passed a dry-run, and is exactly one device; the other named devices wait for continue. Lists each device's blockers, and there is no confirm button while a blocker exists |
| 378 | `POST /tenant/disk-clean/canaries` | HTML form | Yes | `admin`; literal scope ID entry, reusing the preview's digest and key; creates a job only for the canary, and a replay returns the original result |
| 379 | `POST /tenant/disk-clean/rollouts/{id}/continuation-preview` | HTML form | Yes, preview | `admin`; reason required; gives a confirmation page only when the canary succeeded and the rollout is paused, and lists how many devices run next |
| 380 | `POST /tenant/disk-clean/rollouts/{id}/continuations` | HTML form | Yes | `admin`; literal rollout ID entry, expected control revision / opened batch, digest and key; opens the other devices, or finishes when there are none |
| 381 | `POST /tenant/disk-clean/rollouts/{id}/abandonment-preview` | HTML form | Yes, preview | `admin`; reason required; gives a confirmation page only after all jobs end, and lists the devices that ran and the waiting devices that will not run |
| 382 | `POST /tenant/disk-clean/rollouts/{id}/abandonments` | HTML form | Yes | `admin`; literal rollout ID entry, expected control revision / opened batch, digest and key; opens no more jobs, and the assignment stays |
| 383 | `GET /v1/operator/openapi.json` | JSON | Read | `view`; service-token eligible; returns the [OpenAPI 3.1 description](openapi/operator-v1.json) itself, covering every operator JSON route, the shared error envelope and two security schemes; the route table generates the document, and a parity test checks it against the router; accepts no query parameter |
| 385 | `GET /v1/operator/machines/{id}/credential` | JSON | Read | `view`; Agent credential state, when it was issued, last rotated or revoked, and whether the Agent can rotate; never a credential or hash |
| 386 | `POST /v1/operator/machines/{id}/credential-rotation-preview` | JSON | Yes, preview | `admin`; refuses a revoked, retired or already-rotating machine; digest binds the credential state |
| 387 | `POST /v1/operator/machines/{id}/credential-rotations` | JSON | Yes | `admin`; reason, digest and Idempotency-Key; fresh `201`, replay `200`; audit in the same transaction; an Agent that cannot rotate leaves the rotation waiting |
| 388 | `POST /v1/operator/machines/{id}/credential-revocation-preview` | JSON | Yes, preview | `admin`; refuses a machine with no working credential; retired machines can still be revoked |
| 389 | `POST /v1/operator/machines/{id}/credential-revocations` | JSON | Yes | `admin`; typed display name (`428` on mismatch), reason, digest and Idempotency-Key; refuses the Agent at once; registry row and history stay |
| 390 | `POST /machines/{id}/credential-rotation-preview` | HTML form | Yes, preview | `admin`; required reason; review page with the overlap and the old-Agent warning |
| 391 | `POST /machines/{id}/credential-rotations` | HTML form | Yes | `admin`; carries the preview digest and request key; redirects to the machine's credential panel |
| 392 | `POST /machines/{id}/credential-revocation-preview` | HTML form | Yes, preview | `admin`; required reason; review page asks for the display name |
| 393 | `POST /machines/{id}/credential-revocations` | HTML form | Yes | `admin`; typed display name, digest and request key; the machine page then shows "Credential revoked" |
| 394 | `POST /v1/operator/packages/{id}/removal-preview` | JSON | Yes, preview | `admin`, human only; `{scope_type, scope_id}` for one device or one channel; each device reads remove, already gone or refused with the reason; digest binds every decision |
| 395 | `POST /v1/operator/packages/{id}/removals` | JSON | Yes | `admin`, human only; reason, digest and Idempotency-Key; each device with AI-Intune's copy gets a removal job, done only when its next measurement no longer finds the copy |
| 396 | `POST /apps/packages/{id}/removal-preview` | HTML form | Yes, preview | `admin`; required reason; review page lists each device's outcome in the page's language |
| 397 | `POST /apps/packages/{id}/removals` | HTML form | Yes | `admin`; digest and request key; redirects to the device page or the install report |
| 398 | `POST /channels/test` | HTML form | Write | `admin`; sends a test message through one configured channel; audited and same-origin; changes no Hub setting |
| 399 | `POST /machines/{id}/device-sync-preview` | HTML form | Yes, preview | `operate`; required reason; shows timeout, the latest check-in and whether its Agent said it can sync on request, job execution, active jobs and blockers |
| 400 | `POST /machines/{id}/device-sync-jobs` | HTML form | Yes | `operate`; typed machine-name confirmation, preview digest and request key; on success redirects to the job detail |
| 401 | `POST /v1/operator/machines/{id}/device-sync-preview` | JSON | Yes, preview | `operate`; pins the fixed `device-sync` spec, machine lifecycle, the latest check-in's `device_sync_v1` and `jobs_enabled`, active jobs and preview digest |
| 402 | `POST /v1/operator/machines/{id}/device-sync-jobs` | JSON | Yes | `operate`; fresh `201` / replay `200`; atomic desired state, job, idempotency receipt and audit, returns Location/ETag |
| 403 | `POST /machines/{id}/collect-diagnostics-preview` | HTML form | Yes, preview | `operate`; required reason; shows timeout, the latest check-in and whether its Agent said it can collect diagnostics, job execution, active jobs and blockers |
| 404 | `POST /machines/{id}/collect-diagnostics-jobs` | HTML form | Yes | `operate`; typed machine-name confirmation, preview digest and request key; on success redirects to the job's diagnostics page |
| 405 | `GET /jobs/{id}/diagnostics` | HTML | Read | `view`; the redacted bundle a collect diagnostics job sent: agent version and platform, uptime, root disk space, job journal watermarks and recent log lines, or a note that it has not arrived yet; any other kind of job is a 404 |
| 406 | `POST /v1/operator/machines/{id}/collect-diagnostics-preview` | JSON | Yes, preview | `operate`; pins the fixed `collect-diagnostics` spec, machine lifecycle, the latest check-in's `collect_diagnostics_v1` and `jobs_enabled`, active jobs and preview digest |
| 407 | `POST /v1/operator/machines/{id}/collect-diagnostics-jobs` | JSON | Yes | `operate`; fresh `201` / replay `200`; atomic desired state, job, idempotency receipt and audit, returns Location/ETag |
| 408 | `GET /v1/operator/jobs/{id}/diagnostics` | JSON | Read | `view`, not open to service tokens; the job, device and state, `received`, the Hub `received_at` and the redacted bundle, or `received=false` and a null bundle until it arrives; any other kind of job is `404 JOB_NOT_FOUND` |
| 409 | `GET /tenant/api` | HTML | Read | `view`; the operator API reference built from the embedded OpenAPI document the Hub serves at `GET /v1/operator/openapi.json`: base address, sign-in and service tokens, the preview and apply rule, errors, and every operation by tag with its method, path, summary, permission and service-token rule; a query string is a 400 |
| 410 | `POST /account/users/role` | HTML | Mutation | `admin`; active local session only; password and current TOTP for mutations; you cannot change your own role, and the last active admin keeps the admin role |
| 411 | `GET /reports/daily` | HTML | Read | `view`; previews the daily report even when delivery is off, built now by the same code as `GET /v1/operator/daily-report` for the last 1, 3, 7 or 30 days (`?days=`); sends nothing; any other query is a 400 |
| 412 | `GET /v1/operator/fleet-health` | JSON | Read | `view`, open to service tokens; the dashboard's fleet-wide checks from one shared operator read: evidence that stopped arriving (last 6 hours, machines with at least 10 records), machines where more than one Agent reports (last 24 hours, at least 5 minutes of overlap) and the newest 200 events of the Hub's own log for the last 24 hours with `total` and `truncated`. Each section has its own `available` flag, so a section that could not be read says so instead of failing the read or looking clean; the first two list problems only, so an empty list is not proof of health. `no-store`; a query string is a 400; `clawctl-hub fleet-health` prints it and exits non-zero when a check could not be read |
| 413 | `GET /v1/operator/openclaw-installs` | JSON | Read | `view`, open to service tokens; the same read as the console's Apps > OpenClaw page: every active machine with the OpenClaw version it last reported, whether that copy runs from the release folder AI-Intune manages, its Node version, its channel and its last OpenClaw job that succeeded, plus how many machines run each version. A machine whose Agent does not measure OpenClaw is `not_measured`, a machine with no OpenClaw report is `no_report`, and Agent text that is not safe to show comes back as null. `no-store`; a query string is a 400; `clawctl-hub openclaw-installs` prints it as a table or, with `--json`, as the same document |
| 414 | `GET /tenant/network` | HTML | Read | `view`; what a firewall has to allow: the host and port devices reach from the Hub's public address (with a warning when it is a loopback address), the hosts a package fetch contacts by package from the same table the fetchers use, an allowlist of those hosts one per line, and the Hub's optional connections with the setting that turns each on; a query string is a 400 |
| 415 | `GET /updates/rings` | HTML | Read | `view`; Updates > Update rings: Canary then Stable with their machines, the Stable wait in business days, whether each is paused, what is rolling out and the latest deployment, and the active machines in no ring with a link to them in the machine list; any query is a 400 |
| 416 | `GET /updates/rings/{ring}` | HTML | Read | `view`; one ring's settings, its active machines with state, last check-in and OpenClaw version, its deployments rolling out and its 10 most recent; a ring other than `canary` or `stable` is a 404 and any query is a 400 |
| 417 | `GET /v1/operator/update-rings` | JSON | Read | `view`, open to service tokens; the same read as `GET /updates/rings` (`schema_version=1`, `consistency=live`, `no-store`); a query string is a 400 |
| 418 | `GET /v1/operator/update-rings/{ring}` | JSON | Read | `view`, open to service tokens; the same read as the ring page; 404 `UPDATE_RING_NOT_FOUND` for a ring other than `canary` or `stable`; a query string is a 400 |
| 419 | `POST /deployments/{id}/pause-preview` | HTML form | Yes, preview | `operate`; Pause on the deployment page. An empty reason is refused before the review; the review names the machines still waiting for a job and has no typed confirmation |
| 420 | `POST /deployments/{id}/pause` | HTML form | Yes | `operate`; control revision and opened-batch precondition, digest and key. The deployment reads paused with the person's reason, and the page names Continue as Resume |
| 421 | `POST /v1/operator/deployments/{id}/pause-preview` | JSON | Yes, preview | `operate`; the same eligibility as the HTML route: only a `running` deployment can be paused |
| 422 | `POST /v1/operator/deployments/{id}/pauses` | JSON | Yes | `operate`; reason required; 409 `DEPLOYMENT_NOT_RUNNING` when the deployment is not running. MCP does not call this route |
| 423 | `POST /updates/rings/{ring}/pause-preview` | HTML form | Yes, preview | `operate`; Pause on the ring page. An empty reason or one over 500 characters is refused before the review; the review names the running deployments that stop at their next batch and says jobs already sent finish |
| 424 | `POST /updates/rings/{ring}/pause` | HTML form | Yes | `operate`; digest, ring revision and key. The ring reads paused with who, when and the reason, each running deployment stops at its next batch with that reason, and a new deployment in the ring is refused |
| 425 | `POST /updates/rings/{ring}/resume-preview` | HTML form | Yes, preview | `operate`; Resume on the ring page. The review names the deployments the pause stopped and says they stay paused |
| 426 | `POST /updates/rings/{ring}/resume` | HTML form | Yes | `operate`; digest, ring revision and key. The receipt links each deployment the pause stopped, so each is continued from its own page |
| 427 | `POST /v1/operator/update-rings/{ring}/pause-preview` | JSON | Yes, preview | `operate`; the same review as the HTML route; `ring_already_paused` when it is already paused |
| 428 | `POST /v1/operator/update-rings/{ring}/pause` | JSON | Yes | `operate`; reason, `Idempotency-Key`, `preview_digest` and `expected_revision` required; 409 `UPDATE_RING_ALREADY_PAUSED`, 412 `UPDATE_RING_PREVIEW_STALE`. `clawctl-hub rings pause` |
| 429 | `POST /v1/operator/update-rings/{ring}/resume-preview` | JSON | Yes, preview | `operate`; names the deployments the pause stopped; `ring_not_paused` when it is not paused |
| 430 | `POST /v1/operator/update-rings/{ring}/resume` | JSON | Yes | `operate`; the same rules as pause; 409 `UPDATE_RING_NOT_PAUSED`. Deployments the pause stopped stay paused. `clawctl-hub rings resume` |
| 431 | `POST /updates/rings/{ring}/soak-preview` | HTML form | Yes, preview | `admin` with fresh MFA; Stable only. The Stable ring page takes 1 to 10 full business days and a reason; the review names the latest Canary release, both earliest promotion times and whether the new wait holds it back or lets it through |
| 432 | `POST /updates/rings/{ring}/soak` | HTML form | Yes | `admin` with fresh MFA; digest, ring revision and key. The receipt shows the new and the old wait and the reason; the same wait again is refused as no change |
| 433 | `POST /v1/operator/update-rings/{ring}/soak-preview` | JSON | Yes, preview | `admin` with fresh MFA; the same review as the HTML route; `soak_unchanged` when Stable already waits that long, and Canary is a 400 `BAD_UPDATE_RING_SOAK` |
| 434 | `POST /v1/operator/update-rings/{ring}/soak` | JSON | Yes | `admin` with fresh MFA; reason, `Idempotency-Key`, `preview_digest` and `expected_revision` required; 409 `UPDATE_RING_SOAK_UNCHANGED`, 412 `UPDATE_RING_PREVIEW_STALE`. `clawctl-hub rings soak stable` |
| 435 | `POST /v1/operator/deployments/expedite-preview` | JSON | Yes, preview | `admin` with fresh MFA; Stable only. The create preview with the Stable gate's business-day wait skipped and every other check kept; names the Canary deployment, the business days skipped and when the wait would end; `stable_wait_over` when the wait is already over. `clawctl-hub deployment preview --expedite` |
| 436 | `POST /v1/operator/deployments/expedites` | JSON | Yes | `admin` with fresh MFA; the create body with a required reason, `Idempotency-Key` and `preview_digest`; records who skipped the wait and why, and a retry carries it over; 409 `DEPLOYMENT_EXPEDITE_NOT_NEEDED` when the wait is already over. `clawctl-hub deployment create --expedite` |
| 437 | `POST /deployments/expedite-preview` | HTML form | Yes, preview | `admin` with fresh MFA; Stable only. The plain Stable create review offers Skip the wait while the wait after Canary is still running and asks for a reason; this review names the Canary release, the business days skipped and when the wait would end, and keeps every other check |
| 438 | `POST /deployments/expedite` | HTML form | Yes | `admin` with fresh MFA; digest, reason, typed channel and version and key. The deployment page shows an Expedited badge with who skipped the wait, why, after which Canary and when it would have ended |
| 439 | `GET /v1/operator/update-report` | JSON | Read | `view`; `schema_version=1`; one row per active device with its ring, the OpenClaw version it was asked for and through which scope, the version it last reported running, its place in the newest OpenClaw deployment and its last check-in, and the typed holds that keep it from the next update (`no_ring`, `monitor_only`, `noncompliant`, `ring_paused`, `deployment_paused`, `excluded`); `ring=canary\|stable\|none` and `held=1` filter the rows, the counts cover every active device; over 2,000 active devices it refuses. `clawctl-hub report updates` |
| 440 | `GET /reports/updates` | HTML | Read | `view`; Reports > Update status. Which OpenClaw version each device's ring asks for, which one it runs, where its last deployment stands and what holds it back, held devices first; filters by ring and held only, the held count over every active device, each hold as a sentence with the reason a person gave shown as written, including a device whose own job failed, and the Expedited badge on a Stable deployment that skipped the wait |
| 441 | `GET /reports/updates.csv` | CSV | Read / download | `view`; the same filter as the page; one row per device, with the holds joined in one column; the same CSV contract as the other reports (BOM, UTC RFC 3339 nanosecond times, per-cell spreadsheet formula protection) |
| 443 | `POST /v1/operator/machines/{id}/identity-preview` | JSON | Read | `admin` reviews a choice, all identities, reachability and the preview digest |
| 444 | `PUT /v1/operator/machines/{id}/identity` | JSON | Yes | `admin` confirms the display name, kept hint, reason, digest and idempotency key |
| 445 | `POST /machines/{id}/identity-preview` | HTML form | Read | `admin` reviews identities and the effect of acceptance |
| 446 | `POST /machines/{id}/identity` | HTML form | Yes | `admin` accepts the reviewed identity and returns to device properties |
| 447 | `GET /reports/errors` | HTML | Read | `view`. HTTP 200 with setup instructions when ingest is off. Most frequent errors, totals by device and component, and counts of records not stored |
| 448 | `GET /reports/errors/records` | HTML | Read | `view`. HTTP 200 with setup instructions when ingest is off. Messages and context for one fingerprint, 50 records per page. **Back to error records** opens the summary for a missing, blank or overlong fingerprint or malformed query. **Open the first page** drops an invalid cursor and keeps the filters. |
| 449 | `GET /v1/operator/error-records/summary` | JSON | Read | `view` with ingest enabled. Top 200 fingerprints by occurrences. `clawctl-hub report errors top` |
| 450 | `GET /v1/operator/error-records/devices` | JSON | Read | `view` with ingest enabled. Top 200 device and component pairs. `clawctl-hub report errors devices` |
| 451 | `GET /v1/operator/error-records/limits` | JSON | Read | `view` with ingest enabled. Refusals by device and latest UTC hour. `clawctl-hub report errors limits` |
| 452 | `GET /v1/operator/error-records/records` | JSON | Read | `view` with ingest enabled. Newest Hub receipt first. `clawctl-hub report errors show --fingerprint FINGERPRINT` or `show --fingerprint-encoded VALUE` requires a nonblank fingerprint of at most 128 bytes. For an [invalid or expired cursor](ERROR_API.md#reopen-a-record-list), omit `cursor` or `--cursor` and retry. |
| 453 | `GET /v1/operator/findings` | JSON | Read | `view` · List open findings with current evidence, clearing times when known, the latest sync and available device actions. If actions cannot be read, only that device’s open items carry `actions_unavailable: true`. Items resolved in the last 14 days have no actions. Open items show `last_contact_at` when known. Resolved items omit it and `device_state`. Unknown devices return 404 `MACHINE_NOT_FOUND`. `counts` covers the `machine` and `code` filters across all statuses and pages. `fleet_counts` covers the whole fleet. They match without either filter. Both include `confirming` and, when positive, `confirming_at`. Decisions include `actor` and `actor_name`. |
| 454 | `POST /v1/operator/findings/decision-preview` | JSON | Yes, preview | `admin` · Preview up to 200 open items with a duration of at least 1 hour or a future deadline. Maximum 7 days for acknowledgement or 30 for deferral. Each item’s `current_decision` and `active_until` show the decision and deadline in effect now, if any. |
| 455 | `POST /v1/operator/findings/decisions` | JSON | Yes | `admin` · Apply the reviewed digest and deadline with an idempotency key. Each item has its own audit entry. In the applied receipt, `current_decision` and `active_until` show the new decision and deadline. `replaced_decision` shows the active decision the request ended, if any. |
| 456 | `POST /v1/operator/findings/reopen-preview` | JSON | Yes, preview | `admin` · Preview ending active decisions on up to 200 open items. The preview shows each item’s active decision in `current_decision` and its deadline in `active_until`. |
| 457 | `POST /v1/operator/findings/reopens` | JSON | Yes | `admin` · End the previewed decisions with an idempotency key. The items need action again. The applied receipt shows the ended decision in `replaced_decision` and omits `current_decision` and `active_until`. |
| 458 | `GET /attention` | HTML | Read | `view` · Review findings and last check-in receipts by device. Open and decided rows show the latest sync and available actions. When next steps are unavailable, the row links to the device. Filter by exact device ID or name, including retired registrations. Other queue counts remain fleet-wide. Attention links to enrollment when no device is active. Shared names on a page include the first eight ID characters, including in previews and receipts. The dashboard, Attention and the `findings list` footer show the count being confirmed and a 30-second UTC window starting at the first five-minute deadline, with seconds shown. Clearing items stay counted until confirmed. Retirement closes items immediately. The daily summary header and names line include devices with decisions on every open item. A device also gets its own line while the Hub confirms a new finding. Its decision count includes items that are clearing. Device lines name undecided causes, including open items awaiting fresh evidence or clearance. |
| 459 | `POST /attention/decision-preview` | HTML form | Yes, preview | `admin` · Preview acknowledgement or deferral. |
| 460 | `POST /attention/decisions` | HTML form | Yes | `admin` · Apply a decision with the preview digest and idempotency key. Only the operator who applied the decision can revisit the receipt. If a decision or deadline changes, the receipt shows the original action time, current state and queue link for each changed target, including cleared items and retired devices. A stale confirmation shows current states and offers a fresh preview for eligible items. |
| 461 | `POST /attention/reopen-preview` | HTML form | Yes, preview | `admin` · Preview reopening an item. |
| 462 | `POST /attention/reopens` | HTML form | Yes | `admin` · Reopen with the preview digest and idempotency key. The receipt confirms the return to Needs action while every item remains there. Otherwise each changed item shows the reopening time, current state and queue link. |
| 463 | `GET /v1/operator/ai-roles` | JSON | Read | `view` · Signing state, current role revisions, pin counts and current assignments. |
| 464 | `GET /v1/operator/ai-roles/{role}` | JSON | Read | `view` · Revision history, document and targets. Use `?revision=N` to select a revision. |
| 465 | `POST /v1/operator/ai-roles/preview` | JSON | Yes, preview | `admin` · Validate the draft and return the canonical document, diff, targets, pin count and preview digest. |
| 466 | `POST /v1/operator/ai-roles` | JSON | Yes | `admin` · Publish with `expected_revision`, preview digest and Idempotency-Key. Existing assignments stay pinned. |
| 467 | `POST /v1/operator/ai-role-assignments/preview` | JSON | Yes, preview | `admin` · Review effective roles and delivery eligibility by device. |
| 468 | `POST /v1/operator/ai-role-assignments` | JSON | Yes | `admin` · Set a machine or channel assignment with `expected_assignment_revision`, preview digest and Idempotency-Key. |
| 469 | `GET /v1/operator/ai-policy` | JSON | Read | `view` · Effective roles and Delivered receipts. Use `?machine=ID` for latest issue details. |
| 480 | `GET /v1/operator/ai-policy/helper-install` | JSON | Read | `admin`; Use `?machine=ID` for the device-specific install command. |
| 470 | `GET /ai-policy` | HTML | Read | `view` · Signing state, roles, assignments and delivery by device. |
| 471 | `GET /ai-policy/roles/{role}` | HTML | Read | `view` · Role document, files, revisions and assignments. |
| 472 | `POST /ai-policy/role-preview` | HTML form | Yes, preview | `admin` · Review the revision, changes and files. |
| 473 | `POST /ai-policy/roles` | HTML form | Yes | `admin` · Type the role name to publish the revision. |
| 474 | `POST /ai-policy/assignment-preview` | HTML form | Yes, preview | `admin` · Review roles before and after assignment and delivery eligibility. |
| 475 | `POST /ai-policy/assignments` | HTML form | Yes | `admin` · Type the scope ID to confirm the assignment. |
| 476 | `GET /reports/usage` | HTML | Read | `view`. Claude Code and OpenClaw usage by machine with fleet totals. |
| 477 | `GET /reports/usage.csv` | CSV | Read / download | `view`. One row per machine or, with `machine`, one row per day. |
| 478 | `GET /v1/operator/usage` | JSON | Read | `view`. Usage for 1 to 30 calendar days in the usage day zone, default 7. Set `machine` for daily counts. `clawctl-hub report usage`. |
| 482 | `GET /v1/operator/ai-file-restores` | JSON | Read | `view`; Use `?machine=ID` for the latest 20 approvals and outcomes. |
| 483 | `POST /v1/operator/ai-file-restores/preview` | JSON | Preview | `admin`; Review the restore, takeover or re-creation of one file. |
| 484 | `POST /v1/operator/ai-file-restores` | JSON | Write | `admin`; Confirm the machine ID and create a job. Requires `Idempotency-Key`. |
| 485 | `POST /machines/{id}/ai-files/{file}/restore/preview` | HTML | Preview | `admin`; Review the restore, takeover or re-creation of one file. |
| 486 | `POST /machines/{id}/ai-files/{file}/restore` | HTML | Write | `admin`; Confirm the machine ID and open the job page. |
| 487 | `GET /v1/operator/usage-alerts` | JSON | Read | `view`. Read usage thresholds and the day zone. |
| 488 | `POST /v1/operator/usage-alerts/preview` | JSON | Yes, preview | `admin`. Compare the six proposed values with current settings. |
| 489 | `POST /v1/operator/usage-alerts` | JSON | Yes | `admin`. Apply a confirmed preview with `Idempotency-Key`. |
| 490 | `GET /tenant/usage-alerts` | HTML | Read | `view`. Usage lights and notification rules. |
| 491 | `POST /tenant/usage-alerts/preview` | HTML form | Yes, preview | `admin`. Review changes and the reason. |
| 492 | `POST /tenant/usage-alerts/apply` | HTML form | Yes | `admin`. Type `USAGE ALERTS` to confirm. |

When registrations on the same page share a name, the dashboard, Checks (including the Target menu) and the enrollment report show the first eight characters of each device ID beside the name, even across sections. The device list uses the same labels in findings and tool version headings. The software inventory and the text output of `clawctl-hub report software` also distinguish shared names, for example `Fir · abcd1234`.

### Findings in the CLI and API

An open item shows the device’s latest sync unless it ended before the Hub first saw the finding.

`clawctl-hub findings list` accepts `--machine ID|NAME` for a device ID or an exact name. A shared name includes all matching devices. The list shows clearing and last report times in UTC when known, and explains when an identity conflict pauses evaluation. Every row in the text list shows the first eight characters of the device ID beside the name, for example `Dune · a1b2c3d4`. This includes single-item pages. Previews and receipts show the full ID for names shared by multiple devices in that output, for example `Dune (machine sample-device-a)`. The CLI checks `--status` before sending the request. The API identifies the invalid filter or cursor in a 400 `BAD_REQUEST` response.

For a decision or reopen preview or apply, 400 `FINDING_NOT_OPEN`, 400 `FINDING_NOT_QUIET` and 412 `PRECONDITION_FAILED` include [the selected items’ current states](API-SURFACE.md#finding-decision-errors) in request order. The CLI exits with an error. At preview, the CLI and Attention name unavailable IDs or identify items that still need action. Only acknowledged or deferred items can be reopened. List them with `clawctl-hub findings list --status quiet`. A stale confirmation shows each selected item’s current state.

## Workload / submenu parity matrix

### Home > Overview / Service health

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Fleet overview | `operator.Service.ListMachines`; `internal/operator` | ✅ Dashboard, SSR shares the in-process service | ✅ Machines safe summary slice | ✅ `machines` HTTP | Read | Ancillary diagnostics such as dead signals, double agents and Hub events still wait for a typed API |
| Dead signals / double agents | `internal/store/deadsignal.go`; `internal/store/doubleagent.go` | ✅ | — | — | Read | Add to the overview/alerts read API; keep the difference between unknown and zero |
| Hub events / fleet tools | `internal/store/hubevents.go`; `internal/store/fleettools.go` | ✅ | — | — | Read | Build a diagnostics read API, then add drilldown |
| Hub health / metrics | `GET /healthz` is a public probe; `GET /metrics` requires the operator view grant and a managed machine receives 403 | △ Summary | view | — | No; probe/scrape | The Health submenu only shows results and does not wrap them as a mutation |

### Devices > All devices

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Machine list / status | `operator.Service.ListMachinesPage`; `internal/operator` | ✅ canonical filters/paging | ✅ `GET /v1/operator/machines` schema v2 | ✅ `machines` HTTP | Read | machine/display/state/lifecycle/reporting/channel filters; creation-ceiling live keyset; received-at evidence cutoff; traversal restarts after restore/VACUUM and does not claim an atomic snapshot |
| Machine detail | `operator.Service.MachineDetail` + `MachineEvidence` + `MachineSafe`; `internal/operator` | ✅ typed human detail/evidence and auditable Bot view | ✅ human detail/evidence unchanged; opt-in `GET /v1/operator/machines/{id}/safe` recursively scrubs every string and reports redaction count/flags | ✅ `machines show` + `machines evidence`; MCP `machine_safe_detail` | Read | Human DTOs retain their existing bounded display text. Bot view uses a detached combined detail/evidence JSON tree and the reusable `internal/scrubguard` heuristic for credential assignments, authorization values, provider prefixes, private-key PEM, credential URLs, JWTs and high-entropy strings. The service-token editor labels it “scrubbed machine detail”; it is not in Hermes defaults. Heuristics can false-positive on long diverse path components and cannot prove all secrets absent. |
| Registry display-name rename | `ApplyOperatorMachineRename`; display-name preview + `PUT` | ✅ Device action preview/confirm | ✅ | ✅ `machine rename` HTTP only | Yes | Unique name, typed current-name confirmation, stale preview, idempotent replay and atomic registry/pending-ticket-label/receipt/audit; name-based expectations switch to the new name, and machine ID, agent, hostname, channel and lifecycle do not change |
| Device assigned user | `MachineAssignedUser/ChangeMachineAssignedUser` | ✅ Detail, Devices column and preview/confirm | ✅ `GET/PUT assigned-user` | ✅ `machine assigned-user` HTTP / database; `machines show` | Yes | Use a Tailnet user ID, `local:<UUID>` for a local account, or `none` to clear. The CLI prints the saved login or `unassigned` and the revision. Includes name confirmation, version check, request replay and audit |
| Registry notes | `ApplyOperatorMachineNotes`; notes preview + `PUT` | ✅ Device action preview/confirm | ✅ | ✅ `machine notes` HTTP only | Yes | An empty string clears the notes; typed current-name confirmation, CAS on the old notes, stale preview, idempotent replay and atomic registry/receipt/audit; the receipt and audit record only presence and action and do not copy the free text; device settings and agent do not change |
| Actual-state history | checkins/observations; `internal/store/store.go` | ✅ bounded recent history | ✅ detail v8 | ✅ `machines show` | Read | Source provenance, two clocks and a truthful limit/truncated already exist; if an arbitrary range is needed later, add a separate keyset endpoint, and do not present 24h/20 segments as the full history |

### Devices > Monitor / Agent

For repeated Agent restarts, the Hub reports a crash loop only when systemd restarted the Agent. Without that measurement it reports an unknown restart cause and marks the device Degraded. A measured zero is advisory.

The dashboard, device list, device page and Attention show the Hub's status reason in the page language. The CLI, API and daily report use English. An unreachable reason gives the last check-in and the check-in deadline in UTC. The daily report shows when the Hub marked a group unreachable separately from the devices’ last check-ins. Disk findings give the share or amount of space available to the Agent in whole percentages or binary units.

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Agent version / instance | `CheckinPoint`; `internal/store/store.go` | ✅ Latest value + heartbeat strip | ✅ detail v8 | ✅ `machines show` | Read | Agent version, boot ID, sequence, uptime and distinct start/boot identities are all typed; fields that an old agent does not send stay null/unknown |
| Job execution readiness | heartbeat `jobs_enabled`; `machine_checkins` | ✅ Diagnostics preview | ✅ diagnostic preview/apply | ✅ `job create --preview` | Read / preflight | Enabled by default at enrollment; the diagnostic desired state and job are created only when the latest value is true, and unknown/false returns a typed blocker |
| Observation freshness | `Detail` / observations | ✅ | ✅ detail v8 | ✅ `machines show` | Read | The latest Hub receive time, the agent's measured/sent clocks, clock skew and absent/undecodable are kept apart; liveness uses only received_at |
| Protocol capabilities | check-in `device_sync_v1` + `GET /v1/agent/readiness`; `GET /v1/capabilities` | — | — | agent only | No; agent negotiation | The ninth Devices candidate is "sync device data"; the fixed executor/capability receipt and the Store-only canonical preview/apply have landed, but there is no public operator create path yet, and the Devices catalog still does not show it. Support for an old agent is not guessed from its version |
| Expected tools / units | `FleetTools`, machine detail resources | ✅ Partial | — | — | Read | A unified compliance/evidence view; depends on the detail API |

### Devices > Enrollment

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Enrollment preview | canonical service; `internal/operator/service.go` | ✅ Enrollment submenu | ✅ | ✅ | Yes, safe preview | Ticket, Tailnet, join approval and rename forms show a live UTF-8 byte count and require a name of 1–256 bytes |
| Enrollment ticket create | canonical service; `internal/operator/service.go` | ✅ | ✅ | ✅ | Yes | Add an enrollment list/history read model; do not store the plaintext token |
| Agent redeem ticket | `POST /v1/enrollments` | Shows the result only | machine API only | agent `enroll` | **No; agent callback** | The response is a versioned authority receipt; the agent strictly refuses unknown, duplicate or trailing JSON, and when the machine/token/interval/settings identity is incomplete it writes no settings and does not enable deploy jobs. A missing, wrong or expired ticket fails explicitly; no operator or browser redeem action is added |
| Pending ticket get | `OperatorPendingEnrollToken` | ✅ One per device; several fail closed | ✅ per-machine GET | ✅ revoke preview | Read | Later, add a cross-machine list and expiry/state filters |
| Pending ticket revoke | `ApplyOperatorEnrollTokenRevocation` | ✅ The device page offers preview and confirmation until expiry | ✅ | ✅ HTTP / break-glass | Yes | Digest, idempotency, stale-state and an atomic redacted receipt/audit are in place |

#### Credential terminology is a security contract

`POST /machines/{id}/revoke-token` revokes only an **enrollment ticket that has not been redeemed**. The handler
enters the same transaction through the canonical operator service. It is not
"revoke agent token". Rotating or revoking an active Agent credential is a separate pair of actions
(`rotate_credential` / `revoke_credential`, see the lifecycle table below). Retire stops authorization only because the
authentication query excludes retired machines, see `internal/store/store.go`;
it must not pass as credential rotation or revocation either.

The features and screens are always split into three:

1. Pending enrollment ticket revoke.
2. Active Agent credential rotate / revoke: rotate issues the new credential at the next check-in, and the old one keeps working for 10 more minutes after the Agent
   first uses the new one; revoke refuses at once, and the way back is a new enrollment ticket.
3. Machine retire/unretire (registry lifecycle, a reversible state).

### Devices > Registry cleanup and lifecycle

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Registry cleanup | `ListStaleMachineCandidates`; `GET /v1/operator/stale-machines` | ✅ `/machines/lifecycle` paged candidates | ✅ | ✅ `call stale_machines_list` | Read | The same eligibility as `clawctl-hub machine retire-stale`; devices with the same name are only for cross-checking; retire one device through the existing preview/confirm on its page, or a whole batch with the host-local `retire-stale --apply` |
| Accept identity | `ApplyOperatorMachineIdentity` | ✅ device actions and confirmation | ✅ preview and PUT | ✅ `machine identity` HTTP / break-glass | Yes | An active device in conflict keeps one identity until another reports |
| Lifecycle read | `OperatorMachineLifecycle`; `GET /v1/operator/machines/{id}/lifecycle` | ✅ machine detail entry | ✅ | ✅ `machine lifecycle` HTTP / break-glass | Read | The safe projection lists the revision, denominator, channel, credential/ticket availability and non-terminal jobs; no secret or hash is exposed; `c91695b` completed the live rollout |
| Retire | `ApplyOperatorMachineLifecycle`; preview + `PUT .../lifecycle` | ✅ preview/confirm | ✅ | ✅ HTTP / break-glass | Yes | The preview lists the count of terminal sessions open now; the Web caveat and the CLI preview say that sessions still open at apply time end. The count is not bound to the digest or receipt; the independent `lifecycle_revision`, typed name/reason, digest/idempotency, atomic event/receipt/audit, the withdrawal of unclaimed queued device actions and the `nonterminal_jobs` blocker have contract tests |
| Restore active | The same canonical lifecycle service/API | ✅ preview/confirm | ✅ | ✅ HTTP / break-glass | Yes | Keeps the registry, history and channel; states that after a restore a retained bearer can authenticate again at once and an unexpired pending ticket can be redeemed again, and does not pass as credential rotation |
| Agent credential rotate | `operator.Service.RotateAgentCredential`; preview + `POST .../credential-rotations` | ✅ machine page credential panel → review | ✅ | ✅ `machine credential --rotate` | Yes | The Hub stores only hashes. The Agent learns of the request at its next check-in, exchanges its current credential over `POST /v1/agent/credential` and writes the new one atomically; the Hub switches on first use and accepts the old one for 10 more minutes. An Agent that cannot rotate keeps working and the console shows the rotation waiting for an Agent update |
| Agent credential revoke | `operator.Service.RevokeAgentCredential`; preview + `POST .../credential-revocations` | ✅ preview, typed display name | ✅ | ✅ `machine credential --revoke --confirm-name` | Yes, high risk | Refuses the Agent at once and the machine shows "Credential revoked"; the registry row and history stay. The way back is a new enrollment ticket, which enrolls a new registry row; restoring a retired machine does not bring a revoked credential back |

### Devices > Configuration

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Settings board | `operator.SettingBoard`; `GET /v1/operator/settings` | ✅ `/machines/configuration` | ✅ | ✅ `settings list` | Read | Each device's effective settings sit beside the digest it reports; `settingpolicy.Judge` decides the verdict with the worst evidence first |
| Publish settings policy | `ApplyOperatorSettingPolicy`; preview + `POST /v1/operator/setting-policies` | ✅ preview/confirm | ✅ | ✅ `settings publish` | Yes | Revisions are immutable, the same values create no new revision, and the `expected_revision` CAS, preview digest, idempotency and audit are in the same transaction |
| Assign settings policy | `ApplyOperatorSettingAssignment`; preview + `POST /v1/operator/setting-assignments` | ✅ preview/confirm | ✅ | ✅ `settings assign` | Yes | Scope is machine or channel; machine wins over channel, which wins over the defaults; a retired device cannot be assigned |
| Compliance board | `operator.ComplianceBoard`; `GET /v1/operator/compliance` | ✅ `/machines/compliance` | ✅ | ✅ `compliance list` | Read | Beside each device's verdict sit the results of every rule behind it and how far each action has gone; `compliance.Judge` computes the verdict and `compliance.DecideActions` computes the actions on read, and neither is stored, because both are functions of the current time |
| Publish compliance policy | `ApplyOperatorCompliancePolicy`; preview + `POST /v1/operator/compliance-policies` | ✅ preview/confirm | ✅ | ✅ `compliance publish` | Yes | Rules can only rest on facts that the Hub measures; noncompliance actions are written in the same policy document, so changing a grace period is a new revision; the same rules and actions in another order are the same policy and create no new revision; the `expected_revision` CAS, preview digest, idempotency and audit are in the same transaction |
| Assign compliance policy | `ApplyOperatorComplianceAssignment`; preview + `POST /v1/operator/compliance-assignments` | ✅ preview/confirm | ✅ | ✅ `compliance assign` | Yes | Scope is machine or channel; machine wins over channel; a device without an assigned policy is "not assigned", not compliant |
| Noncompliance actions | `compliance.DecideActions`; `store.ComplianceBlocksJobs` / `ComplianceBlockedMachines` | ✅ Board action column + held-back device count | ✅ Board and two previews | ✅ `compliance publish --block-jobs-after` | Read | The only consequence is holding back jobs (grace 0–86400 seconds): `GET /v1/jobs/next` returns `204`, and the deployment preview also excludes that device and prints "A compliance action is in effect, so this device takes no new jobs and none is opened for it." "Noncompliant for how long" is proven by every check-in in the grace-period window, judged again; one passing check-in restarts the count; actions are not stored, and they lift on their own when check-ins recover; a device that never checked in or that cannot be measured does not trigger an action |
| Device action catalog | `operator.MachineActions`; `GET /v1/operator/machines/{id}/actions` | ✅ The "Actions" section of the device page | ✅ | ✅ `machine actions` | Read | `schema_version=9`; fourteen named actions (connect, open terminal, diagnostic job, sync device data, collect diagnostics, rename, edit registry notes, deployment channel, revoke enrollment ticket, retire, restore management, rotate Agent credential, revoke Agent credential, accept identity). `connect` and `open_terminal` are the two `surface=web` actions: connect uses the `MachineConnect` v1 BFF, which has no coordinate JSON route, and open terminal uses the device page's `POST /machines/{id}/terminals`, so the catalog gives them no operator API path. `open_terminal` appears only for the device's assigned user and only on a Linux device, so the assigned user sees at most thirteen rows and everyone else at most twelve. Only an administrator of a device in conflict sees `identity_accept`. An expired unused ticket blocks **Revoke enrollment ticket** with `enrollment_token_expired`. Each action's availability comes straight from the preview/read contract that guards its write path; rename and registry notes are available for active and retired devices, and their dedicated previews judge their input; retire / restore management lists only the direction that changes state, and a view-only principal does not see the actions section |
| Apply state | `machine_checkins.settings_digest` | ✅ Board state column | ✅ The board's `verdict` | ✅ `settings list` | Read | The only evidence is the digest that the agent sends back. It does not count heartbeat intervals or read agent logs; that would be the self-attestation that foundation two of `docs/PRODUCT.md` forbids |
| Settings set | `internal/settingpolicy` | ✅ | ✅ | ✅ | — | Only two intervals exist now, check-in (30s–1h) and observation (1m–24h), and observation must not be shorter than check-in. Adding a field means raising `SchemaVersion` and extending `Validate` together |

### Devices > Channel assignments

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Channel read/change | `ApplyOperatorMachineChannel`; `internal/store/operator.go` | ✅ machine detail | ✅ GET/PUT | ✅ HTTP | Yes | The vertical slice is complete; next add a list filter/bulk preview, without opening a separate direct-Store path |
| Update rings | `operator.Service.UpdateRings` / `UpdateRing` over `update_rings`; `internal/operator/update_rings.go` | ✅ Updates > Update rings and the ring page | ✅ `GET /v1/operator/update-rings`, `/{ring}` | ✅ `rings list`, `rings show` | Read | Canary and Stable as ordered rings with their machines, Stable wait, pause and deployments, and the machines in no ring. Pause and resume shipped (MR-56c), so did the Stable wait setting (`rings soak stable`, MR-56d-1) and skipping that wait for one release (expedite, MR-56d-2: the Stable create review, `deployment create --expedite` and the operator API) |
| Deployment pause | `ApplyOperatorDeploymentPause`; preview + `POST /v1/operator/deployments/{id}/pauses` | ✅ Pause on the deployment page, preview then apply | ✅ | ✅ `deployment pause --reason` | Yes | Reuses `deployment_boundary_pauses` with kind `operator_paused`; Resume is the existing Continue, which re-runs every guard before the next batch. Pausing a whole ring shipped in MR-56c |

### Devices > Remote assistance

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Connect BAT | `operator.Service.MachineConnect` / `RecordMachineConnectAudit`; `internal/web/actions.go` | ✅ | No proxy API needed | — | Yes | Keep the redirect/BFF; the same typed projection decides availability and audit, and the Web does not write the Store directly; the button audit is best-effort and does not cover a copied URL. This is a single-device connection, not the pinned BAT package in the default catalog; RDP comes later |

### Apps > Discovered apps / OpenClaw

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Installed OpenClaw versions | `operator.Service.OpenClawInstalls` over `LatestOpenClawInstallObservations`; `internal/operator/openclaw_installs.go` | ✅ OpenClaw submenu | ✅ `GET /v1/operator/openclaw-installs` | ✅ `openclaw-installs` | Read | The console page, the API and the CLI share one read: each active machine's version, whether it runs a release AI-Intune installed, its Node version and its last succeeded OpenClaw job, plus machines per version. Failed/unknown drilldown is still open |
| Latest install result | `LatestSucceededJobForResource` | △ | — | job list | Read | Link to deployment/job/evidence, so success is not judged from the version string alone |
| Other discovered resources | observation inventory | △ machine detail | — | — | Read | Define resource-kind navigation; do not turn unsupported resources into actions |

The Apps UI now has eight submenus: "Overview, OpenClaw, Store, Profiles, Assignments, Artifacts, Fetch,
Operations". OpenClaw observations, deployable packages/profiles, machine assignments, Hub material
and the asynchronous intake ledger appear separately, see `internal/web/templates/apps.html`.

### Apps > Store / Profiles / Assignments

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Contract |
|---|---|---:|---:|---:|---|---|
| Standard package preview/publish | `PreviewStandardCatalogManifest/PublishStandardCatalogManifest` | ✅ Store | ✅ GET/POST preview/publish | ✅ `catalog package` HTTP | Yes | Fixed Node / OpenClaw / Hermes / Claude Code / Codex / Grok / Antigravity / Linux BAT Server manifests, with the artifact fully verified again; OpenClaw binds an exact published Node; OpenClaw and Hermes conflict and both belong to `primary-agent-runtime`. Pinokio is not on this path yet |
| Profile preview/publish | `PreviewMachineProfile/PublishReviewedMachineProfile` | ✅ Profiles | ✅ GET/POST preview/publish | ✅ `catalog profile` HTTP | Yes | A profile stores only directly selected packages; publication verifies the exact material and the canonical digest |
| Default AI CLIs | `PreviewDefaultProfiles/ApplyDefaultProfiles` | ✅ Profiles > Default AI CLIs | ✅ POST `machine-profiles/default-preview` / `defaults` | ✅ `catalog profile default` HTTP + recovery | Yes | Each package takes the highest-version artifact in the Store; there is one `default-ai-clis-<os>` each for linux, darwin and windows; unchanged content keeps its revision, and a newer version becomes the next revision through a preview; reviewed publish, receipt and audit step by step |
| How the published revisions are doing now | `operator.Service.ProfileReport` | ✅ Profiles | ✅ `GET /v1/operator/profile-report` | ✅ `report profile` | Read | Each revision carries "how many devices run it now", "how many more retired devices are still on it" and a next step for each of four mutually exclusive states; ⚠ it reads the same projection as `/reports/profile`, not a count of its own |
| Profile assignment | `PreviewMachineProfileAssignment/AssignMachineProfile` | ✅ Assignments | ✅ POST preview/apply | ✅ `catalog assign` HTTP | Yes | Choosing OpenClaw expands to Node; choosing Hermes binds the exact OCI; a different profile creates an append-only supersession; desired states in dependency order, jobs, edges, receipt and audit are in the same transaction |
| Who runs which revision now | `operator.Service.ProfileReport` read the other way | ✅ Assignments | ✅ Same as above | ✅ Same as above | Read | One row for each device in the registry: the current assignment's `id@revision`, assignment time and who assigned it; a device without one says "No profile has been assigned yet" instead of a blank. ⚠ A device can run only one revision (`FleetProfileAssignments` returns only the row with the largest `assignment_revision`), and the reverse report refuses on the spot otherwise; retired devices are neither in the denominator nor on the form |

The Store and Profiles lists are both bounded safe DTOs with a filter-bound keyset cursor. A Web apply carries a server-generated
canonical token; for every CLI mutation, the CLI builds a private recovery receipt from the preview, and the same request can be replayed exactly.
⚠ The "published revisions" on the Profiles and Assignments pages now read `ProfileReport` instead of `ListMachineProfiles`.
The latter has a cap of 100 revisions and **truncates silently**, so once the 101st revision was published, those two pages would miss it with no sign on screen.
The report side refuses past 500 revisions; it does not truncate.

### Apps > Artifacts

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Artifact list/detail | `operator.Service.ListArtifacts/ArtifactDetail`; `internal/artifact/catalog.go` | ✅ Artifacts submenu + safe detail | ✅ `GET` list/detail | ✅ `artifact list/show` HTTP / break-glass | Read | The list does only a bounded no-follow metadata inspection and returns `available_unverified`; only the detail fully recomputes SHA-256 from the opened descriptor and returns `ready` on success; detail and deployment preview/apply share a single-directory rate limit and caller cancellation; one broken sidecar/orphan does not bring down the whole catalog |
| Official artifact fetch preview/enqueue | `PreviewArtifactFetch/ApplyArtifactFetch`; `internal/artifact/fetch.go` | ✅ Fetch review/apply | ✅ `POST` preview/create | ✅ `artifact fetch` HTTP / break-glass | Yes, high risk | Accepts exact `openclaw@semver`, `node-runtime@major.minor.patch`, `hermes-agent@major.minor.patch`, `claude-code@major.minor.patch`, `codex@major.minor.patch`, `grok@major.minor.patch`, `bat-server@major.minor.patch` and `antigravity@major.minor.patch`; fixed npm / nodejs.org / Docker Hub / downloads.claude.ai / releases.openai.com / Antigravity manifest / api.github.com origins. Antigravity accepts only the version upstream publishes now. Claude Code pins the SHA-256 of the six linux / darwin / windows amd64 / arm64 binaries in the official manifest. Codex pins `rust-v<version>` in `release.json`, the six `codex-package` archives and `codex-package_SHA256SUMS`. Both build a deterministic bundle. Grok pins `@xai-official/grok` and the six platform packages on npm. BAT Server pins the exact GitHub release of `tony1223/better-agent-terminal`; a release asset follows at most 5 redirects by hand, only inside GitHub release hosting, and each hop is verified again. No arbitrary origin, proxy, automatic redirect, Codex GitHub fallback, `latest` channel or request-defined size cap is accepted |
| Fetch operation list/detail | `ArtifactFetchOperations/ArtifactFetchOperation`; `internal/store/artifact_fetch.go` | ✅ Operations submenu + safe detail | ✅ `GET` list/detail | ✅ `artifact fetch list/show` HTTP / break-glass | Read | Durable queued/running/succeeded/failed ledger; shows the downloading/verifying/publishing/complete phase, monotonic progress, attempt and bounded failure |
| Machine artifact download | `GET/HEAD /v1/artifacts/{sha256}` | Evidence only | machine API only | agent only | **No; agent callback** | The UI does not call the machine route; the bearer can download only the digest bound to that machine's current active exact job, and cannot list or change the path; artifact/detail shows serving readiness |

The fetch enqueue, the immutable idempotency receipt and the original structured audit are in one writer transaction.
Only one active operation is allowed at a time for the same package/version or material identity. At startup the Hub only cleans stale temp files
and rotates the existing `running` authority, then reports READY; only the runtime worker reclaims running work oldest-first,
then processes the durable queue. Every claim/reclaim switches the run token, so an old worker's progress/terminal write fails
the fencing check; a running row left by a transient terminal-write failure is safely reclaimed in the next round. The worker-only tarball URL, run token,
idempotency key, request digest and private reason do not enter the safe operation DTO; the artifact read does not return a filesystem
path or the fetched-by identity either. Before enqueue, the HTTP CLI builds an fsync'd, `0700`/`0600`, no-clobber private
recovery receipt; an ambiguous response can only be replayed with the original request via `--recovery-file`, and the receipt is cleared only after the full output.

### Updates > Overview / Artifacts / Canary / Stable

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Update read model | `operator.Service.Updates`; `internal/operator/update_read.go` | ✅ Updates overview / Artifacts / Canary / Stable | ✅ `GET /v1/operator/updates` | —; a strict Go client has shipped | Read / preview | `schema_version=5`; one evaluation instant combines a metadata-only artifact page, channel members, last-observed versions + Hub receive times, the latest safe deployment, the rollout plan and the stable promotion gate; stable carries machine/job, eleven gate states and a typed next step for each target; the channel/status/version/limit/cursor filters share the artifact contract, and without a freshness threshold it does not claim current |

Updates is a read/preview composition, not a second deployment writer. A real create/promotion still goes through
the canonical preview/apply of Deployments. The artifact list in Updates is still metadata-only; to get a full hash proof of the
current bytes, open the Apps artifact detail or go through deployment preview/apply.

### Deployments > All deployments / Details

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| List/detail | `operator.Service.ListDeployments/DeploymentDetail` | ✅ Five submenus + safe detail | ✅ | ✅ HTTP / break-glass | Read | Already shares the revision, target, batch, material and action-eligibility safe DTO; revision exhaustion is listed as a blocker; the list is a filter-bound live keyset, not a snapshot |
| Create / promotion preview | `operator.Service.PreviewDeploymentCreate` | ✅ settings → review | ✅ | ✅ HTTP / break-glass | Yes, preview | `schema_version=6`; fixes the targets (including each device's `current_version`), the policy digest and the artifact identity with bytes verified again; stable promotion requires a complete report from an active fleet peer and the exact release version for every effective successful canary job |

### Deployments > Create / Rollout controls

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Create | `ApplyDeploymentCreate` | ✅ typed channel/version | ✅ | ✅ HTTP / break-glass | Yes, high risk | Preview digest, verified actor, idempotency receipt and mutation/audit are in the same transaction; the promote lock cannot be bypassed |
| Continue | `ApplyDeploymentContinue` | ✅ typed channel | ✅ | ✅ HTTP / break-glass | Yes | CAS binds the control revision/opened batch (batch at least 1, revision not exhausted); opens only the next batch or finishes, and does not reopen existing failed jobs |
| Retry | `ApplyDeploymentRetry` | ✅ typed channel/version | ✅ | ✅ HTTP / break-glass | Yes | Accepts only the exact terminal-failure identities in the preview, and creates a new attempt with traceable lineage |
| Abandon | `ApplyDeploymentAbandon` | ✅ full-ID confirmation | ✅ | ✅ HTTP / break-glass | Yes, high risk | Every opened job must be terminal; lists the unopened targets, then paused → finished |

All four mutations share one Store transaction primitive: deployment / desired state / jobs,
hub event, idempotency receipt and structured audit commit together. A replay with the same key/body returns the original receipt;
a different body/operation returns a conflict. A replay goes through the persisted decision and does not quietly redo the work because the artifact was removed today.
A create apply must list all six planning fields, and an explicit batch/timeout of `0` is also refused. The preview
digest of all four applies must be a canonical lowercase `sha256:`, and the opened batch of an existing deployment must be at least 1.
When the control revision is negative or at its cap, every lifecycle writer that has to increment the revision fails closed. The OpenClaw spec and job template digest bind the same material in both the initial and the delayed
batch transaction. A successful replay holds only when the canonical success receipt,
the original typed confirmations bound to the request digest, the complete durable
deployment/job/target graph and the single original success audit all agree; Retry also verifies the whole ancestor
lineage again. A refused replay verifies the canonical rejection and the exact failed audit, and does not depend on today's fleet state.
A corrupt/orphan cache always fails closed.
An opened target also requires a globally unique `job_id` with correct machine/desired/revision binding. In reverse, every job under the
deployment's `desired_id` must link back to exactly one matching target of the same deployment. Desired-state
channel/resource/revision identity, target machine registry existence, known job state and the
match between terminal state and `terminal_at` are graph invariants too. A non-terminal job on the same resource hidden by a finished/corrupt deployment
fails closed in new-owner admission, UI projection and the writer transaction; it cannot
open a new job or release the owner. A delayed batch / Continue, Retry, promotion and cached-success
evidence that would open jobs again also check each linked job's artifact digest and OpenClaw spec one by one. A fresh finish-only Continue / Abandon does not depend on material
that has been taken down. Promotion also verifies the stored batch plan again for every generation in the lineage, and refuses legacy evidence beyond the
batch-size blast radius.
The Web list/detail receives only the operator safe DTO and no longer puts the raw desired spec or `created_by` into the template model.
Before apply, a normal HTTP CLI mutation automatically builds a `0700`/`0600` private recovery receipt,
bound to the exact request/key/transport, and it does not show the private reason in the terminal. After an ambiguous response, it replays with
`--recovery-file` on the same action, and deletes the receipt only after the result is fully written out.

### Devices > Jobs / Monitor

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Global job list | `operator.Service.ListJobs`; `internal/operator/job_read.go` | ✅ `/jobs` submenu | ✅ `GET /v1/operator/jobs` | ✅ `job list` HTTP | Read | Supports machine/state/deployment/resource filters and a live keyset; the creation ceiling only blocks newly inserted rows and does not freeze mutable state |
| Job detail / desired state | `operator.Service.JobDetail` + `JobEvidence`; `internal/operator/job_read.go`, `job_evidence.go` | ✅ safe summary + typed evidence | ✅ `GET /v1/operator/jobs/{id}` safe detail + `/evidence` typed disclosure | ✅ `job show` / `job evidence` HTTP | Read | The safe detail returns only desired metadata; the desired spec and rejection detail are disclosed by the `schema_version=6` evidence DTO instead (scrub, truncation by the per-field `max_bytes`, bytes/truncated/issues, code_known, event producer, eight independent verdicts, expected / observed version, the dispatch segment) |
| Lease state | claim/renew Store methods; `internal/store/deploy.go` | ✅ status/expiry | ✅ safe status/expiry | ✅ list/show | **No; agent callback** | Observation only, with no operator claim/renew button; the lease token does not enter the read DTO |
| Job prerequisite graph | `job_dependencies` + `NextJobForMachine`; `internal/store/deploy.go` | ✅ terminal state/evidence | ✅ safe job state/evidence | ✅ `job show/evidence` | **No; Hub writer** | At most 128 immutable ordered edges on the same machine; runnable only when all succeed; the Hub scheduler converges a terminal failure downstream into `DEPENDENCY_FAILED`; claim SQL + DB trigger block it in two layers; revisions on the same resource are ordered, and different resources follow creation order |
| Event stream + payload | `JobEvents`; `internal/store/deploy.go` | ✅ typed metadata + payload bytes; rejected detail is scrubbed/truncated | ✅ safe metadata; the evidence DTO returns payload bytes and the rejected code/detail | ✅ `job evidence` | **No; agent callback / Hub scheduler** | The raw payload is never disclosed (only the byte count); the code/detail of the last rejected event in the window is decoded and scrubbed; each row names the executor-agent or dependency-graph producer |
| Verification evidence | `JobVerifications`; `internal/store/deploy.go` | ✅ typed rule/command/stdout/stderr (scrub, truncation by the per-field `max_bytes`) + producer/role/two clocks | ✅ safe counts; the evidence DTO returns typed rule/command/output, `reported_verified_at` and the optional Hub `received_at` | ✅ `job evidence` | **No; agent callback** | A new row atomically records producer/role/authority/Hub clock; legacy rows do not backfill a clock that does not exist. The producer of the executor segment is still the executor agent of the job's machine |
| Cross-fault-domain evidence | `Store.RecordIndependentVerification` + `EvaluateIndependentVerdict` + stable promotion gate; `internal/store/verifier.go`, `promote.go` | ✅ the evidence section of `/jobs/{id}` + the per-target gate in deployment / update review | ✅ evidence DTO v6, deployment preview v6, updates v5 | ✅ `job evidence` and deployment review | **No; verifier callback** | The job's terminal state still comes only from the executor; only stable promotion requires the complete three-rule report from an active fleet peer and the exact release version. The eight evidence verdicts and eleven gate states each have an exact next step |
| Independent verifier registry | `Store.RegisterVerifier` / `RevokeVerifier`; `internal/store/verifier.go`, `operator_verifier.go` | ✅ Tenant administration > Verifiers: list, detail, register preview→apply (the bearer shows only once), revoke preview→apply | ✅ six routes: preview/apply/list/detail/revoke-preview/revoke | ✅ `verifier list/show/register/revoke` | Yes; `admin` preview→apply | The agent-03 fleet peer is live; only `fleet_peer_agent` grants the stable gate, and revoke keeps the row and its evidence |
| Noop protocol drill | `operator.Service.CreateDiagnosticNoop`; `internal/store/operator_diagnostic.go` | ✅ `/machines/diagnostics` preview/apply | ✅ preview/create | ✅ `job create --kind noop` HTTP / break-glass | Yes, diagnostic | Fixed noop spec, no change to device settings; revision, occupancy, typed confirm, idempotency and atomic audit are complete |

The `/jobs` and detail Web adapters share the canonical in-process operator service. JSON / CLI use an explicitly listed
safe projection. They do not serialize the Store model directly, and they do not output the desired spec, raw event payload, verifier
command, stdout/stderr or free-form detail; the safe Store query does not select raw content even at the database layer.
Agent event payload / verification excerpts are capped at 64 KiB on write, and the verification command at 16 KiB,
so that a single row cannot blow up. `internal/web/templates/job.html` no longer holds a raw Store-model bridge: the desired spec,
verifier rule/command/output and the rejection code/detail decoded from the raw payload all go through the `schema_version=6` typed DTO of `operator.Service.JobEvidence`
(invalid UTF-8/control/Cf scrub, each field truncated by its self-reported `max_bytes` with bytes/truncated/issues,
1..100 rows per segment, rejection `code_known` / `payload_decodable`). `GET /v1/operator/jobs/{id}/evidence` and
`job evidence` return the same DTO. The event/rejection producer clearly separates the executor agent from the Hub dependency scheduler.
A new event/verification row stores the producer ID/kind, role, authority and row provenance; verification also stores the Hub
received_at, and a legacy row keeps provenance as not recorded / received_at null. The verdict of the `independent` segment is one of eight
(`absent` / `producer_revoked` / `digest_mismatch` / `release_mismatch` / `stale` / `failed` /
`release_unreported` / `passed`), and the first one that holds in a fixed precedence order wins.
Each row carries the second producer's kind / verifier ID / display name / failure domain / state, the `verifier_bearer` authority,
and two clocks: the verifier's self-reported `reported_verified_at` and the Hub's `received_at`. The Hub derives `digest_matches_job`
by comparing `observed_digest` with the job digest, and derives `version_matches_job` by comparing the exact version in the desired spec
with the `observed_version` of `current_release`. It does not trust the verifier's conclusion and does not parse stdout.
`independent_verifier` is computed from the job's live producer count. It is not a constant, and it does not change the completion decision.
`independent.assignments`:
each row says who was assigned to watch this job and when, and which of four mutually exclusive states it is in: `reported` / `producer_revoked` / `waiting_for_job` /
`awaiting_report`. This lets `absent` tell "nobody was assigned" apart from "someone was assigned but has not reported yet".
Every state is derived from existing facts, and no field can be declared complete. List pagination is a **creation-ceiling live keyset**: the first page pins the job rows
that existed at that time as the ceiling, and later pages leave out rows inserted afterwards. Mutable fields such as state, lease and event/verification counts
are not snapshotted; membership in a state filter can change between pages, and total/counts should also be read as each page's verdict at that moment.
A cursor applies only to a continuous traversal of the same ledger generation. After stopped maintenance, a restore or a manual `VACUUM`,
discard the old cursor and read the first page again; the hidden rowid cannot serve as a durable generation token.
The agent claim, renew, event, verification, complete and reject callbacks still accept only the per-machine bearer; none of them
became a manual action because of the operator read slice.

### Endpoint security > Tailnet

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Roster / reconcile | `operator.Service.Tailnet`; `internal/operator/tailnet.go` | ✅ Tailnet Settings + Enrollment summary | ✅ | ✅ HTTP / break-glass | Yes, reconcile | Source observation time, unavailable state and four reconcile categories are fixed |
| Ignored peers list | `TailnetPeerIgnores`; `internal/store/tailnet_operator.go` | ✅ active rules | ✅ | ✅ `tailnet` | Read | Stable peer ID, hostname snapshot, reason, expiry, revision |
| Ignore / unignore | `PreviewTailnetPeerIgnore` / `ApplyTailnetPeerIgnore` | ✅ preview/confirm | ✅ | ✅ HTTP / break-glass | Yes | Expiry of 1..366 days, typed hostname confirm, revision, idempotency, atomic audit |

Enrollment shows only the ignored count and a hint, see `internal/web/templates/enrollment.html`.

### Reports > Tickets / Audit / Changes

When active devices share a display name, the daily report adds the first eight characters of each machine ID to the name, as in `Delta · a1b2c3d4`. This applies across all sections, even when only one of those devices appears in a section. The **Scheduled checks** section preserves the full device name (up to 256 UTF-8 bytes) for individual results and for devices outside all enabled schedules.

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Tickets ledger | `operator.Service.ListTicketsContext`; `internal/operator/ticket_read.go` | ✅ Intune-style filter/table/detail/CSV | ✅ `GET /v1/operator/tickets` | ✅ HTTP-first text/JSON/CSV; only an explicit `--db` enters the fenced break-glass | Read / export | Shipped: a fixed `[from,to]` received-time snapshot, 7/14/30 UI window, 1..30 API bound, opaque provider filter, cost cap and safe evidence projection |
| AI usage | `operator.Service.UsageReport` | Fleet report, machine page and CSV | `GET /v1/operator/usage` | `report usage` text, JSON or CSV | Read / export | Token totals by machine with partial totals marked. |
| Usage alerts | `operator.Service.UsageAlertSettings` | `/tenant/usage-alerts` | `/v1/operator/usage-alerts` | `usage-alerts` | Read / preview / apply | Per-device daily budget, rate and suspected OpenClaw stalls. |
| Audit ledger | `operator.Service.ListAudit`; `internal/store/audit_read.go` | ✅ Full filters / paging | ✅ safe read | ✅ HTTP / break-glass | Read | Shipped: an explicit allowlist, malformed evidence, creation-ceiling keyset and bounded denial sampling; a traversal must restart across restore/VACUUM |
| Changes typed read | `operator.Service.ListChanges`; `internal/operator/change_read.go` | ✅ `/reports/changes` | ✅ `GET /v1/operator/changes` | ✅ `report changes` HTTP; bare `report` keeps the daily preview | Read | Registry/state are per-row transitions; observations are an `(from,to]` endpoint delta; Hub clock, bounded paging, safe DTO and retention/malformed coverage have shipped |

The audit log names issues in the console language. **List service tokens** targets **All service tokens** (CLI `all service tokens`).
Only other actions with an empty subject have the `empty_subject` issue. The API and `--json` retain the issue codes.
For `audit list`, `report changes` and `machines list`, the text summaries show counts and times. JSON also includes schema, consistency and paging details.

The audit action filter can repeat. The other exact filters are audit ID, machine, outcome, principal, capability, source kind,
correlation and an RFC3339 time window with second precision. `matched_total` is the match count before denial sampling. By default only the newest 50
`operator-denied` rows of the whole traversal are included; only an explicit `denials=all` turns sampling off. The safe DTO projects a malformed time / result
as `null` plus `issues`, and replaces invalid UTF-8 and Unicode control/format characters and lists them in
`altered_fields`. The cursor binds the filters, writer sequence and creation ceiling. It is still a live keyset, and
the denial ledger is a bounded ring of the newest 1000 rows, so it cannot serve as a durable token across a restore, VACUUM or ring deletion.

The registry/state records in Changes come from Hub append-only transitions; identity, credential, CLI, systemd and
OpenClaw compare only the newest observation at each end of the window. Ordering and `(from,to]` membership always use Hub-owned
time; the agent's `measured_at` is listed separately and takes no part in the decision. The opaque cursor fixes the exact filters, the window/evaluation
instant and five source ceilings. If retention deletes an observation that a continuation depends on, the old traversal
fails at once with `410`. Exact filters are pushed down into the Store, and `total` / `matched_total` and the kind counts count only the filtered
set. A single query is hard-limited to 250,000 observation window rows, 250,000 malformed
timestamps for each selected source, 10,000 endpoint keys, 10,000 transitions, 32 MiB of candidate metadata, 32 MiB of endpoint
payload, two concurrent reads and 10 seconds. Oversized requests return `422`. When both slots remain occupied for two seconds,
the API returns `429 CHANGE_READ_BUSY`. A timeout returns `503 CHANGE_READ_TIMEOUT`. Both retryable responses include `Retry-After: 1`.
The safe projection does not output raw payload, hostname/account, path/PID/argv or free-form text. Unknown credential /
CLI / systemd subjects are always masked and cannot be queried. Retention, old-ledger registry/state transition
tracking and malformed/unplaceable timestamps all count toward coverage; a source that the filter did not select is listed as
`not_applicable`. A same-second overwrite of the current state span
is also captured by the append-only event ledger; the migration backfills only surviving spans and does not claim to rebuild lost values.

### Tenant administration > Maintenance

| Feature | Native source / API | UI | Operator API | CLI | Manual action | Next step / dependencies |
|---|---|---:|---:|---:|---|---|
| Retention status | `operator.Service.RetentionStatus`; `internal/store/operator_retention.go` | ✅ Maintenance + Dashboard evidence | ✅ | ✅ preview | Read | Policy, revision, never-run/zero-row-run and the last deletion count share a typed contract |
| Prune preview/apply | `PreviewRetentionPrune` / `ApplyRetentionPrune` | ✅ preview/confirm | ✅ | ✅ HTTP / break-glass | Yes, destructive | Evaluation time, policy, counts for ten tables, protected newest, typed `DELETE N ROWS`, revision, idempotency, atomic retention ledger/audit |
| Restore drill preview/run/status | `operator.Service`; `internal/restoredrill`; `internal/store/restore_drill.go` | ✅ preview/confirm/operation detail | ✅ preview/enqueue/list/detail | ✅ HTTP / break-glass | Yes, high risk | Fixed standalone backup identity and SHA-256; durable async worker/startup fence; the schema migration and SQLite quick check run on a private copy; the completion stamp is written only on success; the live DB is not replaced |
| Disk-clean rollout | `operator.Service` disk-clean; `internal/store/maintenance.go`; `internal/store/maintenance_board.go` | ✅ Disk cleanup board; publish, dry run, canary, continue and abandon each have a preview/confirm | ✅ | ✅ `disk_clean_*` | Yes; dry run is reversible, canary and continue delete files (per the profile) | All five steps go through the same operator service, preview digest and idempotency key; an action appears only when the rollout allows it |

## CLI transport debt

The normal mode of only these commands goes through the operator HTTP API: `machines list/show/evidence`, `job list/show/evidence`, `audit [list]`, the whole `deployment` group, `artifact list/show/fetch` (including
the `artifact fetch list/show` operation status),
`enroll-token` create / revoke, `machine channel`, `machine lifecycle`, `tailnet`, `prune` and `restore-drill`. See
`cmd/clawctl-hub/machinescmd.go`, `cmd/clawctl-hub/enrollcmd.go`, `cmd/clawctl-hub/enrollrevcmd.go`,
`cmd/clawctl-hub/machinecmd.go`, `cmd/clawctl-hub/jobreadcmd.go`, `cmd/clawctl-hub/deploymentcmd.go`,
`cmd/clawctl-hub/artifactreadcmd.go`, `cmd/clawctl-hub/artifactfetchcmd.go` and
`cmd/clawctl-hub/auditcmd.go`, `cmd/clawctl-hub/reportchangescmd.go`, `cmd/clawctl-hub/tailnetcmd.go`,
`cmd/clawctl-hub/prunecmd.go`, `cmd/clawctl-hub/restoredrillcmd.go`. Only the local-account break-glass commands
(`add-admin`, `add-user`, `bootstrap-admin`, `reset-admin-password`, `regenerate-recovery-codes`, `set-email`, `rename-user`, `disable-user`, `enable-user`, `set-role`)
open a writable Store directly with `openExisting`, see `cmd/clawctl-hub/local_accounts.go`. The status of each command:

`clawctl-hub machines show <name-or-id>` and every `clawctl-hub machine` subcommand with `--machine` accept an ID or an exact display name. For HTTP requests, use at most 256 UTF-8 bytes with no surrounding whitespace, control characters or formatting characters. For a shared name, replace the name with one of the listed IDs and repeat the command. For an unknown name, run `clawctl-hub machines list`.

| CLI | Current capability | Submenu/API it should converge on |
|---|---|---|
| `machines` | machine list / safe detail / typed free-text evidence | Devices > All devices; `machines evidence` supports a per-section `--limit`; by default it uses deterministic discovery over HTTP, and only an explicit `--db` enters the stopped-service break-glass |
| `enroll-token --preview` | Check `--ttl` locally (whole seconds from `1m` to `24h`). Review the device total and expiry. Replace `REASON` with a quoted reason in the printed command. Keep the digest and request key to retry the same ticket. At the limit, retire unused devices or raise the limit and preview again. | Devices > Enrollment |
| `machine identity` | Preview and accept the identity of a rebuilt or replaced device. The audit log, timeline and timeline CSV show the identities, report times, counts and kept choice. If there is no conflict, both commands identify the device and report that nothing changed. | Device actions > Accept identity |
| `machine lifecycle`; `retire` alias | read/preview/apply active/retired | Machine detail > Lifecycle; the preview states each effect in one sentence (device total, agent sign-in, history, pending enrollment tickets, and on retire the terminal sessions open now) and ends with the exact `Apply:` command; apply prints one sentence (`Retired <name> (<id>).`, `Restored <name> (<id>).` or `No change: …`); an apply whose answer is lost prints the exact `Retry:` command; both directions need a typed confirm/reason; only an explicit `--db` enters the stopped-service canonical service |
| `report`, `report changes`, `tickets` | legacy daily preview, typed Changes, typed Ticket usage text/JSON/CSV; `tickets` uses discovery HTTP by default, and only an explicit `--db` enters the stopped-service fenced break-glass | Reports |
| `report usage` | Fleet usage or daily rows with `--machine ID`, in text, JSON or CSV | Reports |
| `tailnet` | reconcile, stable-ID ignore/unignore; HTTP by default, and only an explicit `--db` enters the stopped-service canonical service | Endpoint security > Tailnet |
| `prune` | retention preview/apply; HTTP by default, and only an explicit `--db` enters the stopped-service canonical service | Tenant administration > Maintenance |
| `restore-drill` | restore preview/run/list/show; HTTP by default, and only an explicit `--db` enters the stopped-service canonical service | Tenant administration > Maintenance; the durable async operation/status and writer-fenced break-glass have converged |
| `job list`, `job show`, `job evidence` | filtered global list, safe detail, typed bounded evidence (`--limit` 1..100) | Devices > Jobs; deterministic discovery HTTP by default, and only an explicit `--db` enters the stopped-service fenced break-glass |
| `audit [list]` | Audit events include current device names (`machine_name`). Use `--audit-id ID` to select one entry. | Reports > Audit; deterministic discovery HTTP by default, and only an explicit `--db` enters the stopped-service fenced break-glass |
| `job create` | noop protocol drill | Devices > Diagnostics; Web, operator JSON, HTTP CLI and stopped-service `--db` share the canonical service |
| `deployment` | preview/create/list/show/continue/retry/abandon | Deployments; normal read/preview goes over HTTP, and the four mutations go preview → private recovery → apply; only an explicit `--db` enters the stopped-service canonical service |
| `artifact` | list/show/fetch; fetch list/show is the operation status | Apps > Artifacts / Fetch / Operations; deterministic discovery HTTP by default, and only an explicit `--db` enters the stopped-service fenced break-glass; the HTTP enqueue has a private recovery receipt |
| `catalog` | package list/add, profile list/publish, machine assign/recover | Apps > Store / Profiles / Assignments; deterministic discovery HTTP only; every apply runs a preview first and builds a private canonical recovery receipt after the typed confirmation; package / profile / assign / recover clear it only after the full output, and a broken pipe keeps the original file for a retry |

Full command anchors: `cmd/clawctl-hub/main.go`,
`cmd/clawctl-hub/tickets.go`, `cmd/clawctl-hub/jobcmd.go`, `cmd/clawctl-hub/jobreadcmd.go`,
`cmd/clawctl-hub/deploymentcmd.go`, `cmd/clawctl-hub/artifactreadcmd.go`,
`cmd/clawctl-hub/artifactfetchcmd.go`, `cmd/clawctl-hub/auditcmd.go`,
`cmd/clawctl-hub/catalogcmd.go`, `cmd/clawctl-hub/catalogrecovery.go`,
`cmd/clawctl-hub/reportchangescmd.go` and `cmd/clawctl-hub/machinelifecyclecmd.go`.

## Delivery order and dependencies

| Priority | Vertical slice | Reason / prerequisites |
|---|---|---|
| Delivered | Shared list reads: Machines / Jobs / Deployments | All have a safe DTO, a shared service, filters, bounded paging and a creation-ceiling live keyset; all state that they are not a cross-page snapshot |
| Delivered | Reports Changes typed safe read | Web / JSON / CLI share the operator service; Hub clock, transition/endpoint-delta semantics, safe DTO, bounded paging and retention/lifecycle/malformed coverage have shipped |
| Delivered | Machine Lifecycle | Native read/preview/apply for retire/restore, an independent revision, the active-job blocker, atomic transition/idempotency/audit and UI/API/CLI parity have shipped; the retained bearer/pending-ticket restore semantics are spelled out; `c91695b` passed live acceptance (retired→retired no-op and CLI/JSON replay) |
| Delivered | Noop protocol Diagnostics | Devices > Diagnostics, operator JSON and the HTTP-first CLI share the fixed-spec preview/apply; revision, active-job occupancy, typed confirm, idempotency and atomic desired/job/receipt/audit have shipped; `c16d17c` passed live acceptance |
| Delivered | Deployment preview/create/continue/retry/abandon | Already share artifact provenance, target snapshot, promote lock, control revision, idempotency, audit and the UI/API/CLI adapters; stable promotion also requires a complete three-rule report from an active fleet peer for each canary target |
| Delivered | Artifact list/detail/fetch operation + Updates read | The artifact catalog, fixed-origin async intake, durable recovery/fencing and the Apps Artifacts / Fetch / Operations have API/UI/CLI adapters; the Updates composition has API/UI/strict operator client, all sharing native services |
| Delivered | Standard Store / Profiles / Assignments | Verified artifact → fixed Node/OpenClaw/Hermes/Claude Code/Codex/Grok/Antigravity/Linux BAT Server manifest → reviewed profile → dependency-expanded machine assignment that can be superseded; the Web, 8 operator JSON routes, the strict Go client and the HTTP CLI share native services; every apply has typed confirmation, idempotency, atomic audit and exact recovery |
| Delivered | Audit safe read | The Web, JSON and CLI of Reports > Audit share the native operator service, with full filters, safe projection, creation-ceiling cursor and bounded denial sampling |
| Delivered | Jobs evidence disclosure | Web / JSON / CLI share the `operator.Service.JobEvidence` v6 typed bounded DTO (scrub, truncation by the per-field `max_bytes`, 1..100 rows); the HTML raw Store-model bridge is gone; event/rejection tells the executor agent from the Hub dependency scheduler, verification stores producer/role/authority and Hub received_at, and legacy rows say not recorded; the independent segment and the dispatch segment appear separately, and `independent_verifier` is derived from live producer evidence |
| Delivered | Machine systemd/run-summary/journal evidence disclosure | Web / JSON / CLI share the `operator.Service.MachineEvidence` v2 typed bounded DTO (v6 now); systemd producer/two clocks/invalid, MainPID omission, state is not an outcome, and for text the producer/relay, redaction differences and read-failed/quiet/not-collected/undecodable are all spelled out; the HTML raw unit and free-text bridge fields are gone; `ecb0175` passed live acceptance |
| Delivered | Machine credential/occupancy evidence disclosure | `MachineEvidence` was raised to v3; the six credential states / verification method / renewal history / bounded peers and the occupancy completed-run Hub-ledger aggregation all have producer, clocks, bounded text, total/truncated/invalid; active account ID, secret fields and profile/session/job/model/raw-error event details are structurally excluded, and the HTML `Store.Detail` credentials/occupancy bridge is deleted; `b5d86fc` passed live acceptance |
| Delivered | Machine OpenClaw/CLI evidence disclosure | `MachineEvidence` was raised to v4; OpenClaw install/runtime/DB and CLI tool rows have a typed allowlist, clocks, paging/invalid, independent version source/conflict and a display-only raw version. Dedicated host path / DB location / PID fields are excluded, leaving only count/boolean/relationship; bounded reason/raw text states that its content is not scanned. The HTML `Store.Detail.OpenClaw` / `CLITools` bridge and queries are deleted; `a45c022` passed live acceptance |
| Delivered | Machine monitor/identity/resources/recent-history typed detail | `MachineDetail` was raised to v3; 24h/1000 check-ins, 20 state spans, 100 non-expiring identity hints and identity/resources observations all have a bounded allowlist, agent/Hub clocks, unknown/invalid/truncated, machine-bearer producer and exclusion disclosure. Host identity/Tailscale IP are stated as included; connect/pending/expectation paths are excluded; the state reason is display-only and is not parsed or scanned for paths. The HTML and human/JSON CLI now read the typed sections; `12a5866` passed live acceptance |
| Delivered | Machine judgement/finding typed detail | `MachineDetail` was raised to v4; the Hub-derived state/reason and the 100-row finding page all have bounded text, total/invalid/truncated and explicit disclosure. An active judgement locks the fleet state; a retained diagnosis of a retired device states `affects_fleet_state=false`. Text is not parsed or scanned for paths/secrets, and known dedicated secret fields are structurally excluded; the HTML and human/JSON CLI now read the typed judgement; `9a77c99` passed live acceptance |
| Delivered | Machine expectation/artifact/event typed detail | `MachineDetail` was raised to v5; the three states unconfigured/read-failed/no-applicable, 50 display definitions, artifact stat and 20-entry event enum/count pages all have clocks, unknown/invalid/truncated. Artifact freshness does not read content and is not an outcome; event failure enums are declared by the operator and free text is not scanned; config-path dedicated fields/parser fields/raw content are excluded; the HTML and human/JSON CLI now read the typed expectations; `7082e5d` passed live acceptance |
| Delivered | Machine pending enrollment typed HTML read | The pending card on the device detail now reads the existing `operator.Service.PendingEnrollToken`, sharing with `GET /v1/operator/machines/{id}/enrollment-token` a contract that holds only identity/timestamps/expired; token plaintext/hash does not enter the page model, and several unredeemed tickets or a malformed identity fail closed. `store.Detail.Pending` and its query are deleted; `faa0659` passed live acceptance |
| Delivered | Machine BAT connect typed BFF | The device detail and the connect POST share the `MachineConnect` v1 typed projection; the public detail (v5 at this delivery, v7 now) still excludes coordinates, the BFF has no separate JSON route, and the HTTP decoded detail cannot reach the private source either. Only a literal HTTPS IP, a valid port, and an explicit listener or the latest decoded identity IP are accepted; the registry IP is display-only and never forms a URL. Observed/decoded/invalid, two clocks, a 20-entry bound, bounded display text and producer/disclosure are kept; credentials are excluded, the Hub does not proxy, and invalid/unavailable fail closed. The four button audit outcomes have their identity / shape fixed by the operator service, and Web direct `RecordAudit` calls are 0; a failed audit write does not block the redirect, and a copied URL is not covered. The HTML raw `Store.Detail` bridge is deleted; `c82de07` / `713f276` passed live acceptance |
| Delivered | Tailnet Settings | Web / operator JSON / strict client / HTTP-first CLI share the stable-ID reconcile and ignore preview/apply; source freshness, typed confirmation, expiry/revision, idempotency and atomic audit have contract tests; `8abdd43` / `8df9d5a` passed live acceptance |
| Delivered | Retention Maintenance | Tenant administration > Maintenance, operator JSON, the strict client and the HTTP-first `prune` share the policy/revision-bound preview/apply; typed destructive confirmation, protected-newest counts, idempotency and delete/ledger/receipt/audit atomicity are pinned by contract tests; `320e0fb` passed production read/preview acceptance, and no data was deleted to test the deployment |
| Delivered | Restore-drill Maintenance | Tenant administration > Maintenance, operator JSON, the strict client and the HTTP-first `restore-drill` share the pinned-backup preview and durable async enqueue/list/detail; the worker verifies against the production schema on a private copy, and the startup/run-token fence, typed failure, idempotency and atomic operation/receipt/audit are pinned by contract tests; `b2dced9` was deployed to production and passed a non-destructive drill and replay acceptance with operation `d40a949ad11d569a45ba8f865f791c31` |
| Delivered | Dispatch (assign a named verifier to check one job) | The job page panel, confirmation page, operator JSON preview/apply, strict client and `verifier assign` share one write contract; `verification_assignments` has no claimed_at / lease / state column. A fleet peer must send all three required rules after the latest assignment, and a partial report stays pending; other verifier kinds need one row. The Hub sends no commands, and a verifier bearer cannot see jobs it is not assigned to |
| Delivered | Independent actual-state verifier and stable promotion gate | The agent-03 fleet-peer runner reports three rules compiled into the binary over an independent bearer / host / SSH path; the 15–20 second HTTP window of a normal start is absorbed by a 5-second interval and at most 30 seconds of settling. The job's terminal state does not wait for the verifier; only stable requires a complete report for each canary target; `current_release` also returns a structured version, and the Hub judges the canary's exact version. Web / JSON / CLI show eleven gate states and the exact next step |
| Pending | Pinned delivery of the four default CLIs + BAT | Claude Code, Codex, Grok, Antigravity and Linux BAT Server already have official fetch, adapter, standard catalog, measurement path and Default AI CLIs per-OS profiles. Cross-platform acceptance on real devices is still to do |
| Pending | Pinokio optional catalog | Pin the version at assignment, upgrade check + approve. This tree has no Pinokio catalog / adapter |
| Pending | Minimal Windows agent slice | A first-class platform like macOS. In this tree Windows amd64 / arm64 already cross-compiles; credential ACL, the user scheduled task installer / observation, the Task Scheduler record summary, the Hub bootstrap two-architecture bundle and the Node runtime adapter are wired; real-device enrollment and OpenClaw / Hermes are still to do |
| P2 | Reports Tickets + Apps drilldowns | The exact upper bound for Tickets, truncation/disclosure evidence and the HTTP-first CLI have shipped; what is left is unified export/filter and resource/deployment linkage |

Before any new operator mutation enters the UI, it must have shared validation, preview/impact, permissions,
the required confirmation, idempotency/revision, structured audit and API/UI/CLI parity tests. The single source for the detailed Definition
of Done stays `docs/API-SURFACE.md`; this document does not repeat the implementation spec.

Catalog scheduler: durable SQLite schedules and unique slot receipts; Hub ticks
at 30 seconds, skips overlap and unavailable targets, discards missed slots on
restart, and pauses changed script hashes with `script_changed`. Configuration
uses revision checks and preview/apply receipts. Scheduled jobs remain normal
`script_v1` jobs, audited as `scheduler:<name>` and attributed by schedule name.

BAT sweep report pilot: embedded `bat-sweep-report-v1`, read-only connector
calls from an admin-approved digest-pinned connector tree, structured JSON
classifications (excerpts off by default), bounded reads, fixed no-symlink mapping
and explicit unknown cleanup/Jev gates; disabled
hourly schedule example and [comparison runbook](runbooks/BAT-SWEEP-PILOT.md).

P2-01 disk policy security: JSON applies reject local-account sessions before
replay (local users apply through the reauthenticated UI); protection removals
require per-path digest-bound acknowledgement; MCP projects only path counts and
digests; sanitized decision reasons are retained on the approval ledger and audit.
See `docs/API-SURFACE.md` for the exact request fields and transport restrictions.

### P2-03 deep disk analysis

Delivered: pinned read catalog scanner, private typed chunk/complete channel,
30-day finalized / 24-hour incomplete report retention, audited conditional
minute slots, fresh strictly-above-policy pressure trigger, and shared six-hour
manual/weekly/pressure coalescing. The machine Disk UI previews/applies manual
reports and Sunday UTC templates with an explicit offset; the ranked viewer
filters the full report before pagination and uses human-readable sizes.
JSON and optional MCP `disk_report_get` expose sanitized display paths. Human
admins can inspect full paths in HTML. P2-04 adds exact human approval, rejection, quarantine and restore controls;
agent delegation remains deferred.

### P2-04 human quarantine contract

Exact manifests and consumed human approvals bind pinned quarantine/delete/restore
jobs. Human mutations require admin and fresh reauth; they are not token eligible.
MCP uses redacted projections; delegation remains deferred. Daily expiry
(`10 6 * * *` UTC) selects only due items from consumed original quarantine approvals
under the current policy. The assigned machine alone uploads private action receipts
and fetches signed grants. See [disk maintenance](MAINTENANCE-DISK-CLEAN.md#p2-04-human-decisions-quarantine-and-restore)
for routes, human UI, recovery, readiness and metrics.
### P2-05 timer handoff and disk alerts

Delivered: machine Ownership panel with local timer facts, canary agreement table,
reauthenticated handoff/rollback reviews and exact local commands; fleet Disk alerts
history and reason-bound acknowledgement; authenticated global alert banner;
MCP `disk_alerts_list`, `disk_ownership_get`; disk status and hub supervision counts.
Six JSON and four HTML operations are listed in
[API-SURFACE](API-SURFACE.md#timer-handoff-and-disk-alerts-p2-05).
Root helper is unavailable in the current adapter, so root remains local-owned.
Screenshots use generic fixture data under `docs/screenshots/phase2/p2-05/`.

## Fly self-deployment safety (ops only)

`ops/fly/deploy.sh` verifies fresh snapshots of all `clawctl_data` volumes before deployment and retries transient builder failures before fallback. This host operation adds no Hub web, API, MCP, or store contract. Human operators use the script; see [Fly deployment](DEPLOY-FLY.md) for the explicit snapshot bypass and recovery limits.

Fly post-deploy verification retries `/healthz`, `/version` (exact built commit), and `/setup` with configurable attempts/timeouts and capped backoff. Exit 2 distinguishes a completed deployment with failed verification. This changes only the existing ops workflow; no Hub UI/API/store contract changes. See [verification retries](DEPLOY-FLY.md#post-deploy-verification-retries).

## Sustained disk growth alerts

Humans configure growth thresholds on Disk policies and review critical growth
episodes on Disk alerts; machine detail and Disk pages show the top growing
mount, GB/hour, coverage, samples, and estimated hours to full. Empty states link
to configuration or explain the next agent observation. Acknowledgement,
notifications, retries, and recovery use existing disk alert flows. The operator
status API and path-digested MCP disk status expose the same evidence.

## Agent no-progress loop episodes

| Capability | Human UI | Operator API / MCP | Coverage |
|---|---|---|---|
| Loop evidence and machine panel | Attention / Loops; machine detail | `GET /v1/operator/loops`; `loops_list` | Optional check-in activity; bundled agent reports heartbeat calls and observation-upload progress |
| Threshold and window | Admin form on Attention / Loops | Human UI only | Generic default >50 calls / 10 minutes; bounded sliding window |
| Acknowledge / resolve | Admin episode buttons | Human UI only | Ack preserves evidence; progress or manual resolution closes an episode; continued calls may reopen |

Legacy agents and uninstrumented tools have unknown coverage. The detector
excludes job-event prose from identical-call evidence. Empty states link to
machines and explain the reporting prerequisite. No process control or deployment
is performed by loop detection. See [API surface](API-SURFACE.md#loop-episodes-ui-first).

### TLS certificate expiry and SAN coverage

- **UI:** Tenant → Certificates (`/tenant/certificates`): add/edit/remove endpoint,
  concrete expected hostnames, owner/notes and warning-day thresholds; queue a
  probe; inspect issuer, SANs, missing names, verification errors, attempt and
  observation times, sorted days remaining and next action. Empty state leads to
  the add form. View reads; human Admin manages configuration.
- **Monitoring:** opt-in inventory (no default targets), hourly TLS-only probes,
  five-second timeout/four concurrent probes, system chain verification, correct
  DNS wildcard/IP SAN matching, default 30/14/7 expiry warnings, expired,
  chain-invalid, SAN-gap, probe-failed and stale evidence flags. Existing notifier
  ledger/backoff handles daily condition alerts. No certificate issuance or deploy.
- **Automation:** operator API CRUD/read and queued probes; MCP `certificate_list`
  and `certificate_get`. Shared operator service and atomic mutation auditing;
  revision checks protect edits and fence probes. See `docs/API-SURFACE.md`.
- **Tests:** generated certificates served by `httptest` TLS servers cover trust,
  expiry, wildcard depth and missing SANs; store tests cover revisions and retained
  evidence, and UI/API/MCP/client tests cover the operator workflows.

## Linux OOM kill attribution

- Human UI: machine detail **Recent OOM kills** with time, source, unit/container,
  process, optional memory pressure, and actionable missing-evidence guidance.
  Machines/fleet attention flags recent OOM evidence through a memory finding.
- Collection: bounded system journal parsing for systemd-oomd and kernel kills;
  cgroup v2 local oom_kill counter deltas after a baseline observation.
  Missing access/platform support is unknown, never proof of no kills.
- Read API: GET /v1/operator/machines/{id}/oom-kills, using the same operator
  service as the UI. Existing observation uploads remain schema-1 compatible.
- Limits: last hour, maximum 64 events, overlapping reports deduplicated;
  raw logs and command lines excluded. Counter evidence can overlap kernel
  evidence. The first counter read after agent startup establishes a baseline.
- MCP/operator-agent: read-only `machine_oom_kills` mirrors the human detail panel.

- **Host readiness:** fleet `/readiness` and machine-detail panel list pass/fail/unknown
  checks with concrete next actions and documentation links. An AI CLI that no assigned
  profile installs reads Not assigned instead of Fail. Administrators configure
  access path, scoped sudoers drop-in, and user backup service. Linux agents report
  typed facts; older agents/other OSes remain unknown. Hub derives heartbeat age and
  channel bindings. Read API: `GET /v1/operator/machines/{id}/readiness`; CLI:
  `clawctl-hub machine readiness --machine <name-or-id>`.

## Updates and profile task guidance

- **Updates:** the overview gives humans an ordered Fetch → channel assignment →
  canary preview path. Artifact, channel, deployment, and preview empty states link
  to the prerequisite that can resolve them. New Deployment uses the same Fetch and
  Machines actions when no supported artifact candidate exists.
- **Profiles:** Apps → Profiles publishes a profile and Apps → Assignments applies it
  to a machine. Reports → Published and assigned is explicitly read-only and links back to both
  task pages. Empty Store/catalog/profile/assignment/operation states point to their
  next available UI action.
- These are navigation and copy contracts over existing UI/API capabilities; they do
  not add a writer or bypass preview/confirmation gates.

Readiness includes fleet expected CLIs and user units, inherited targets and
per-host counts in the read API/MCP. Linux repair is on by default when no fleet
profile has been saved; admins can save an explicit off setting in Fleet defaults.
Only listed expected user units can be acted on; an empty list does nothing.
Repair enables/starts only already-installed unmasked expected timers and
long-running user services, once per unit per hour per agent process; never
oneshot/static/indirect services, masked/not-found units, restart, sudo, system
scope or unit-file edits. Profile changes carry an atomic audit entry.

- **Host setup profile:** Machines → Configuration → Host setup profile edits
  optional Linux host choices; Admin form saves an atomic audit. A separate root
  applier consumes data from the unprivileged agent and repairs drift. The same
  profile and per-host reports are readable through the operator API and MCP
  `host_profile_get`. No managed defaults. See [HOST-PROFILE](HOST-PROFILE.md).

## One-command Linux and Windows join

Windows `amd64` and `arm64` endpoints can run `irm https://hub.example.com/join.ps1 | iex`
in an elevated PowerShell session under the intended agent account. The public
`GET /join.ps1` script templates the same HTTPS Hub URL and prints the join code,
approval page and expiry. Download it first to pass `-Hub`, `-LogFile` (default
`%ProgramData%\clawctl\join.log`) or `-JobsEnabled`. Windows defaults to
monitor-only (`jobs_enabled=false`) and installs a scheduled task that starts at boot.
It uses the approval's one-time enrollment token, verifies the approved SHA-256,
rejects archive traversal/links, and deletes temporary secrets. Windows joins
use public HTTPS without configuring Tailscale; Linux-only jobs remain blocked
at server dispatch and claim even when jobs are enabled. See the Windows
commands in [the Windows guide](WINDOWS-AGENT-VALIDATION.md#one-command-join).


Run `curl -fsSL https://hub.example.com/join.sh | sudo bash` from the intended
non-root agent account, then match its code at `/machines/join`. The page shows both
Linux commands while a slot is free. When all 20 slots are taken, the page
replaces the commands with the earliest expiry time in UTC. Both the page and
`clawctl-hub joins` tell you to approve or reject a waiting device or wait
for expiry. An approved request holds its slot until collection or expiry.
Tap a command to select all of it. As root, use
`curl -fsSL https://hub.example.com/join.sh | bash -s -- --user sample-agent`
with the existing non-root account in place of `sample-agent`. The public
`GET /join.sh` script uses the validated HTTPS `CLAWCTL_PUBLIC_URL`; `--hub`
and `--user` are explicit alternatives. Viewers can read waiting requests;
`POST /machines/join/decide` requires a human Admin and the enrollment MFA
window. An incomplete form or a missing decision or device returns HTTP 400
with console navigation and a link back to the waiting devices.
Choose **Monitor only** or **Managed** for Approve and Approve all.
A missing or invalid mode returns HTTP 400 before any device is approved.
Reject works without a mode.
Approve and Approve all require a request that still needs approval
and installer contact within 30 seconds. Reject also works without a display
name or recent contact. Approve all uses the suggested names, which capitalise the
first letter of each dash-separated word and preserve the rest (`host-b` → `Host-B`).
Each decision form carries a one-time `idempotency_key` and the
`preview_digest` of the request the administrator reviewed, which
`GET /v1/operator/joins` also returns. A repeated submit replays the decision
without minting a second ticket. A decision on a request whose state changed
since the page was drawn, such as one another administrator already approved or
rejected, is refused with `REVISION_CONFLICT`; one that is no longer waiting is
refused with `JOIN_NOT_WAITING`. Both change nothing and are audited. Approve
all is drawn only when two or more devices can still be approved; if it stops
at a refused device, the devices before it stay approved and the page names
them. After a reject, the console returns to `/machines/join?rejected=<code>`,
which names the rejected code and its host.

`GET /v1/operator/joins` and read-only MCP `join_requests_list` return metadata,
never credentials. The console and `clawctl-hub joins` show the last installer
contact and approval state, including approvals awaiting collection.
Add `--json` for the API document. There is no MCP join
write tool. Each row includes `installer_waiting`, true for 30 seconds after
the installer starts the request, downloads the bundle or polls. The Hub omits
`last_contact_at` until the first contact since startup. Neither field affects
the preview or decision digest. If contact lapses, approval returns HTTP 409
`JOIN_INSTALLER_NOT_WAITING`. The Hub audits and saves the refusal for that key
without creating a ticket or registration. Reload the page. If contact has
not resumed, rerun the join command and approve the new code.

Machine routes are `POST /v1/join/start`, `POST /v1/join/poll`, and
`GET /v1/join/bundle/{arch}`. Start accepts bounded strict JSON, permits five
requests per client IP per minute, and fails closed at 20 waiting/approved
requests globally. IPs use the existing trusted-proxy resolver. Join codes and
256-bit device secrets expire after 15 minutes; poll delivers approval once,
atomically marking the request redeemed. All join responses use no-store.
Start returns `expires_in`, the remaining whole seconds (900 for a new request).
Both installers count from receipt of that response, including download time.
They retry unanswered polls, HTTP 429 and 5xx every five seconds until expiry.
A 410 with `approval_expired` keeps the installer polling for a new approval.

If the Linux installer cannot reach the Hub on start, it reports
`No join code was received.` and exits with status 1. Check the connection
to the displayed Hub URL, then run the join command again.

HTTP 429 on start creates no code. The per-address limit returns
`{"error":"Too Many Requests"}` with `Retry-After: 60`. A full queue returns
`{"error":"JOIN_QUEUE_FULL"}` with `Retry-After` set to the seconds until the
earliest queued expiry (1–900). An administrator can approve or reject waiting
requests at `/machines/join`.
The script downloads the bundle while pending, then checks its SHA-256 from
the approved payload before extraction. Bundle access requires the matching
pending/approved, unexpired device secret, OS and architecture; redemption ends
that authority. Secrets stay out of URLs, argv, logs and operator reads.
Windows bundle keys are `windows-amd64` and `windows-arm64`; `linux-amd64`
and `linux-arm64` select Linux, as do the legacy `amd64` and `arm64` keys.
Approval selects the digest by OS and architecture; cross-OS downloads fail.

If the fleet applier fails to start after Linux enrollment, the command exits
with status 1. Check `systemctl status clawctl-fleet-apply.path clawctl-fleet-apply.timer`
and run the command again. A [repeat join](AUTOPILOT.md#join-a-linux-machine-over-https)
starts stopped applier units without requesting a new code.

Enrollment tickets use the canonical operator service, are single-use and
last 600 seconds. Optional Hub-issued Tailscale keys for Linux joins are single-use,
non-ephemeral, pre-authorised, tagged (default `tag:fleet`) and last 600 seconds.
OAuth client configuration is optional; without it the machine joins without
Tailscale. Deployment env names are `CLAWCTL_TAILSCALE_OAUTH_CLIENT_ID`,
`CLAWCTL_TAILSCALE_OAUTH_CLIENT_SECRET`, and `CLAWCTL_TAILSCALE_JOIN_TAG`.
`CLAWCTL_TAILSCALE_API_BASE` is accepted only in test binaries; production
always uses the official API. The CLI reads its key using `--auth-key=file:...`.

SQLite stores only device-secret hashes and request metadata. Minted credentials
are held in process memory for at most ten minutes and deleted on redemption.
After a restart or delivery expiry, approve again only while the code is valid
and the installer has contacted the Hub within the last 30 seconds.
Each approval creates a new ticket and registration.
An unused ticket expires, but its registration stays on the roster until retired.
Join decisions and their secret-free
`join_approve` / `join_reject` audit rows commit together. Rows older than seven
days past expiry are pruned lazily on start/list, without changing ledger retention.

## New disk setup

Delivered: machine **Disks** panel, readiness count/link, human approval and
pending cancellation, Linux check-in delivery and result receipts, strict operator
read client and read-only MCP `machine_disks`. Root execution accepts only empty,
identified disks and ext4/xfs; there is no wipe, force, overwrite or reuse option.
Fixture validation does not constitute real hardware acceptance. See
[HOST-PROFILE](HOST-PROFILE.md#new-disk-setup).
