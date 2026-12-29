# API, UI, and CLI capability inventory

A Traditional Chinese original from 2026-12-12 is kept in [API-SURFACE.zh-TW.md](API-SURFACE.zh-TW.md); this English document is the current one.

> This is the ledger of control-plane parity, not a marketing feature list. While a normal
> operation is still CLI-only, it stays in the "gap" column. High risk does not mean hiding the
> entry point. It means adding RBAC, preview, confirmation, idempotency, and audit. The shared
> success semantics are in [CONTROL-PLANE-CONTRACT.md](CONTROL-PLANE-CONTRACT.md).
> The complete list that maps all 498 HTTP operations (44 non-operator + 454 operator; 217 operator JSON)
> one by one to the native Store, the UI and CLI, and the Intune-style submenus
> is in [FEATURE-INVENTORY.md](FEATURE-INVENTORY.md).

The [OpenAPI 3.1 description of the operator API](openapi/operator-v1.json) covers every
operator JSON route: parameters, request bodies, success responses, the shared error
envelope, and the service-token and local-session security schemes. It is generated from
the route table and Go types by `TestOperatorOpenAPIDocumentIsGenerated`, and
`TestOperatorOpenAPIDocumentMatchesRouter` fails when the router and the document disagree.
`TestOperatorOpenAPIFullSchemasMatchHubResponses` validates full read schemas, including audit events, against
responses from a store-backed Hub and rejects fields the document does not list.
A running Hub serves the same document at `GET /v1/operator/openapi.json`, and the console
lists it at Tenant > API reference (`GET /tenant/api`) with a download link.

For operator and agent requests, HTTP 400 `BAD_REQUEST` identifies a field with the wrong JSON type. For example, `{"item_ids":["x"]}` returns `Set item_ids.0 to a whole number.` Array positions start at zero. A body that is not one JSON object, or is truncated, returns `Send the request body as one valid JSON object.` A read failure returns `The request body could not be read. Send the request again.`

The additional provider-authenticated `POST /v1/channels/{id}/inbound` operation
is off by default and uses its own signature/secret boundary. See [CHANNELS.md](CHANNELS.md).

## Public local-account routes (Autopilot)

These six operations are included in the 498-operation tally above (44 non-operator + 454 operator). The inventory/contract excludes these six public account operations and totals 492. Account routes return 404 in `tailscale` mode. In `local` / `both`, they pin Host to `CLAWCTL_PUBLIC_URL`, use locked security headers and Go CrossOriginProtection, and do not require an existing operator session.

| Method | Route | Authority / behavior |
|---|---|---|
| `GET`, `POST` | `/setup` | First account only; POST requires setup code, username and password, creates a session, and redirects to automatic TOTP enrollment. Returns 404 after an admin exists. |
| `GET`, `POST` | `/login` | Form and password authentication; creates a local session, or a five-minute source-bound pending login when MFA is enabled. Login/setup POSTs share resolved client-key limit 10/minute, burst 5. |
| `POST` | `/login/mfa` | Requires pending login cookie plus authenticator or unused recovery code; same resolved client-key limiter and per-(account, client key) lockout as password login. 10 consecutive second-factor failures across all client keys lock authenticator codes for the account for one hour; recovery codes still complete login. |
| `POST` | `/logout` | Revokes the presented session, clears cookie, redirects to login. |

| Method | Operator download route | Authority / behavior |
|---|---|---|
| `POST` | `/machines/{id}/keyed-installer` | Admin, locked browser security profile and CSRF checks; form `token` + bundle key `arch` (`amd64` / `arm64` for Linux, `darwin-amd64` / `darwin-arm64` for macOS); returns no-store archive embedding Hub URL and pending one-time token without redeeming it. Included in the operator tally above. |

In local mode operator routes use a local admin session, including `/metrics`; in `both`, sessions precede eligible WhoIs fallback. Forwarded identity headers and machine/verifier bearers never authorize operators. The Tailscale-specific explanations below describe the advanced mode. See [Autopilot](AUTOPILOT.md) for setup, expiry, lockout and recovery.

## 1. Four planes do not share authority

| Plane | Caller | Current boundary | Purpose |
|---|---|---|---|
| Agent transport | endpoint `clawctl-agent` | per-machine bearer after enrollment | heartbeats, observations, job claims, leases, events, verifications, artifacts |
| Operator | Web, CLI, automation | direct tailnet + LocalAPI `WhoIsForIP` + exact grants app capability; browser writes also pass stdlib CSRF | console reads, desired state, and orchestration writes |
| Verifier transport | independent verifier (external job runner, fleet peer, or hub prober) | per-verifier bearer issued once at registration; it lives in a different table and hash namespace from the machine bearer | writes only cross-failure-domain verification evidence |
| Read / telemetry | Prometheus, deadman | `GET /metrics` requires the operator `view` grant; a managed machine receives 403. `GET /healthz` stays a content-free public probe | health, metrics |

The machine bearer, the verifier bearer, and the operator credential never accept each other. A machine bearer sent to `POST /v1/verifications` gets 401, a verifier bearer sent to `POST /v1/jobs/{id}/verifications` also gets 401, and neither bearer works as an operator credential. Apart from a service token (`Authorization: Bearer cst_…`, see [Scoped service principals](#scoped-service-principals)), operator routes do not parse `Authorization`.
Instead they ask tailscaled on every request and check the `view`, `operate`, or `admin`
fixed capability that the route manifest names. None of the four planes inherits authority from another in code. A typed display name still only guards against a mistaken click. It is not a sign-in.
Tailscale proves the node and the owner signed in to that node. It is not a fresh keyboard or MFA assertion.
The full contract is in [OPERATOR-AUTH.md](OPERATOR-AUTH.md).

The operator auth boundary, the Tailscale grant, deterministic CLI discovery, and the writer fence shipped in
`bf39c04`. The enroll-token slice was accepted on a live Hub in `88fb5ff`. The latest on-host deployment evidence is in private work notes, not in this public repository.

## 2. Current JSON HTTP surface

### Agent transport

| Method | Route | Authority | Semantics |
|---|---|---|---|
| `POST` | `/v1/enrollments` | one-time enroll token | creates the machine credential |
| `POST` | `/v1/checkins` | machine bearer | Heartbeat and agent instance. The response includes `"error_ingest":true` when error collection is on. |
| `POST` | `/v1/observations:batch` | machine bearer | append actual-state observation |
| `POST` | `/v1/usage/batches` | machine bearer | append Claude Code usage windows |
| `GET` | `/v1/ai-policy/helper/{target}` | `expires`, `sig` | Download the policy helper for the named platform. The signed link expires after one hour or when the Hub restarts. |
| `GET` | `/v1/ai-policy/restore-grants/{job_id}` | machine bearer | Fetch the signed approval for the running job. The response uses `no-store`. |
| `POST` | `/api/v1/machines/{id}/errors` | machine bearer | With ingest enabled, an invalid field rejects the [batch](ERROR_API.md#upload) with HTTP 400 `INVALID_RECORD`. The message gives the one-based position and field rule, e.g. `Record 2: ts is required.` |
| `GET` | `/v1/jobs/next` | machine bearer | takes only its own next job; the response carries the resource kind/ID, revision, spec, and artifact digest. A machine under an active compliance action gets `204`. It can claim jobs again when the hold ends |
| `POST` | `/v1/agent/credential` | machine bearer, current credential only | Exchange the current credential for a new one, only while an operator-requested rotation waits; a replaced credential inside its 10-minute overlap, an unused new one, or no waiting rotation gets `409 CREDENTIAL_ROTATION_NOT_REQUESTED`. Strict `{"schema_version":1}` body; the new credential is returned once with `no-store`, and the Hub keeps only its hash. Asking again before the Agent uses it replaces the unused one |
| `GET` | `/v1/agent/readiness` | machine bearer | returns the latest Hub-owned check-in receipt for the machine ID of this credential. From the latest agent-measured identity evidence it returns `identity_received_at` (Hub clock), `identity_measured_at` (agent clock), OS, and arch; all four fields come from the same stored evidence row. macOS bootstrap compares the agent-measured time with the local start time. It succeeds once new evidence is recorded and resolves to the darwin/arch of the running binary, and the exact process and the fixed sync executor capability have been read back. Without a measured time it still waits for evidence. An older agent's capability stays unreported |
| `POST` | `/v1/jobs/{id}/claims` | machine bearer + lease rules | claims the job |
| `POST` | `/v1/jobs/{id}/lease:renew` | machine bearer + fencing token | renews the lease |
| `POST` | `/v1/jobs/{id}/events` | machine bearer + fencing token | appends an executor event; the same seq with a different canonical body returns `409 JOB_EVENT_CONFLICT` |
| `POST` | `/v1/jobs/{id}/verifications` | machine bearer + fencing token | append verification evidence |
| `POST` | `/v1/jobs/{id}/complete` | machine bearer + fencing token | asks the Hub to settle the terminal state from the evidence |
| `POST` | `/v1/jobs/{id}/reject` | machine bearer + fencing token | rejects the job before activation |
| `GET` | `/v1/capabilities` | machine bearer | protocol capability negotiation |
| `GET`, `HEAD` | `/v1/artifacts/{sha256}` | machine bearer + active exact job/digest binding | downloads only the Hub artifact bound to the current active job of that machine; no catalog enumeration or path substitution |
| `GET` | `/v1/ops-manifests/{id}` | assigned machine bearer; running exact job, live lease, manifest digest, consumed approval and current policy | Strict `job_id`/`digest` query. No-store signed private grant; helper verifies independently pinned local public key and renews before every mutation. Default signing authority is absent. |

### Verifier transport

| Method | Route | Authority | Semantics |
|---|---|---|---|
| `POST` | `/v1/verifications` | verifier bearer | appends cross-failure-domain verification evidence. Verifier writes use `schema_version=2`. A passing `openclaw.current_release` must carry a structured `observed_version`; failing rows and every other rule must not carry one. The INSERT…SELECT has the condition `verifiers.failure_domain <> jobs.machine_id`. The same failure domain or a revoked credential gets `403 VERIFIER_NOT_ELIGIBLE` and writes zero rows. It takes no lease token, does not change the lease, and has no part in the completion decision of `Store.MarkSucceededIfVerified` |
| `GET` | `/v1/verification-assignments` | verifier bearer | returns only assignments that an operator explicitly gave to this credential, whose job is already terminal, and that have no evidence from this verifier yet. There are no filter parameters and no listing of "which jobs am I eligible to verify". The separation rule allows the whole fleet minus one machine, and that is exactly the enumeration this plane must not offer. The response carries only the assignment, job, and machine identifiers and the assignment time, with no rule, command, or artifact digest |

The verifier bearer opens only these two routes. It cannot claim a job, renew a lease, report an event, or settle a terminal state.
It cannot read any operator read model either, and it never receives a command to run from the Hub. A verifier that runs commands sent by the Hub
is not a second judgment. It is a remote execution channel controlled by a single bearer. When the Hub host is enrolled, the failure domain of `hub_prober` must equal
its machine ID in the same registry. "A peer verifies itself" and "the hub prober verifies the Hub itself" are therefore the same comparison,
not two special cases. The literal value `hub` is accepted only when the Hub host is not in the registry at all.

### Operator

For `clawctl-hub job create`, use `--machine <machine-id>` with the ID from `clawctl-hub machines list`. With `--db`, you can also supply a unique display name.

The noop, device sync and collect diagnostics previews return `not_reporting_since`, the device's last check-in, when the device is past its check-in deadline by the rule the device page uses. The job then starts when the device next asks the Hub for work, and its timeout counts from that start. The field is absent while the device reports, and it is not part of `preview_digest`. While a compliance policy withholds jobs from the device, the same previews return `compliance_hold` with `policy_id`, `policy_revision` and only failing enforceable rules in `unmet`. The job waits until the hold ends. That field is absent otherwise and is not part of `preview_digest` either.

`clawctl-hub machines show <name-or-id>` and every `clawctl-hub machine` subcommand with `--machine` accept a device ID or an exact display name. For HTTP requests, use at most 256 UTF-8 bytes with no surrounding whitespace, control characters or formatting characters. IDs take precedence. Name lookup over HTTP requires `view`. If registrations share a name, the CLI lists their IDs, including retired registrations. Replace the name in the same command, as in `machines show <id>` or `machine timeline --machine <id>`. If no device matches, run `clawctl-hub machines list`. When accepting an identity, `machine identity` reports the outcome first and gives retry instructions only for retryable failures.
When there is no conflict, both identity endpoints return HTTP 409 `IDENTITY_NO_CONFLICT`. The CLI reports `<device> has no identity conflict. Nothing changed.` using the name when available or the supplied `--machine` value.

| Method | Route | UI | CLI transport | Current state |
|---|---|---|---|---|
| `GET` | `/v1/operator/machines` | All devices and Dashboard SSR share the in-process operator service directly | `machines` uses HTTP by default, discovered from explicit URL, then env, then `operator.json`; `--db` is stopped-service break-glass only, and the workload policy identity must match the value the Hub last published | `schema_version=2`; exact machine/display, repeatable state, lifecycle/reporting/channel, 1..100 limit, and filter-bound cursor; registry creation ceiling + live health, not a snapshot; safe presentation DTO. The denominator counts only active/retired. The top-level legacy `expected` count must equal `active`, and the per-row legacy `expected` is not counted again. An `expected` filter is refused because no manageable producer sets it |
| `GET` | `/v1/operator/stale-machines` | Devices > Registry cleanup (`/machines/lifecycle`) shares the same operator service | `clawctl-operator call stale_machines_list` / MCP `stale_machines_list`; bulk retirement uses host-local `clawctl-hub machine retire-stale` | `view`; read-only, `Cache-Control: no-store`. It keeps the eligibility of `store.StaleMachineCandidates`: enrollment not completed, never checked in, created at least 1 hour ago, no valid ticket or pending join, and either an active device with the same name that reports or created at least 24 hours ago. At most 100 rows per page, with a `created_at` + `machine_id` live keyset `cursor` / `next_cursor`. Each row lists at most 100 device IDs with the same name, marked by `related_truncated`. It does not retire or delete |
| `GET` | `/v1/operator/machines/{id}` | Machine detail SSR shares the in-process typed service directly for judgement, expectations/artifact/event evidence, monitor, identity, resources, and check-in/state history. The pending card reads a dedicated typed operator service, and BAT connect reads the coordinate-bearing `MachineConnect` v1 BFF projection. There is no raw Store bridge any more | `machines show <name-or-id>` (also `machine show`) uses discovery HTTP by default; human and JSON output read the same DTO | `schema_version=8` explicit bounded allowlist. Identity hints carry an active flag, an active count and the latest decision (kept identity, time and actor). v6 changed resource memory and load to typed absence: the Hub derives `mem_measured` from the fact that a total of 0 cannot be a measurement, and `load_1m` can be null because 0.00 is a valid measured value. v7 adds bounded LAN IPv4 identity evidence (see [LAN IPv4 identity evidence](#lan-ipv4-identity-evidence)). Hub judgement includes a 4 KiB reason and at most 100 findings. Expectations keep unconfigured, config read failure, and configured-but-no-applicable-rules apart, with at most 50 display definitions. Artifact observation lists observed/decoded/invalid/read_failed/exists/mtime and the agent/Hub clocks. Event evidence holds at most 20 operator-declared failure enums each and declared and undeclared counts, and keeps partial coverage, malformed, unknown, and truthful total/invalid/truncated. The artifact freshness probe does not read content and is not a work outcome. The event observer parses only structured enum fields that a person declared. It does not scan free text for keywords, and raw content does not enter the DTO. Dedicated config path fields and parser fields are structurally excluded. Artifact paths and bounded why/error text are display-only and may contain embedded paths; they are not scanned or masked for paths or secrets. Known dedicated secret fields are still structurally excluded. Active judgement must equal fleet state; a retired machine keeps its diagnosis with `affects_fleet_state=false`. Heartbeats are fixed at 24h / 1000 rows, state history at 20 segments, and identity hints at 100. The producer is the machine-bearer observer agent, not an independent verifier, and liveness uses only the Hub received_at. The monitor's `checkin_interval_seconds` is the interval the Hub holds the device to, and `unreachable_at` is when the device becomes unreachable without another check-in, by the same deadline as the judgement; it is absent before the first check-in. BAT URL/argv/listener and pending enrollment are still excluded. The HTML pending metadata now comes from the same service contract as `/enrollment-token` and returns no token or hash. BAT HTML separately uses `MachineConnect` v1, which has no HTTP route. It keeps observed/decoded/invalid, agent/Hub clocks, a limit of 20 listeners, bounded argv/why, the producer, and the coordinate source. The URL forms only from an explicit non-loopback listener or the latest decoded identity Tailscale IP, and never falls back to the enrollment-time registry IP |
| `GET` | `/v1/operator/machines/{id}/evidence` | Machine detail renders OpenClaw, CLI tools, credentials, occupancy, systemd observations, and run summaries and journals from the typed evidence of the same in-process service, no longer from raw `Store.Detail` fields | `machines evidence <machine-id>` uses discovery HTTP by default; `--db` is stopped-service break-glass only | `schema_version=6` typed bounded disclosure. OpenClaw/CLI keep CLI/gateway/upstream/running/package sources and source conflicts apart instead of folding them into one version; an unsupported raw version is shown but not parsed. Dedicated host path, DB location, and process ID fields are structurally excluded. Only observed/count/boolean values and a `same|different` relationship derived from agent path coordinates are public. A CLI tool also carries `process_scan` (`complete`, `restricted`, `unavailable`, or an empty string for an older agent), which says whether the process scan of this round finished. When the scan did not finish, `running_reason` must not be read as "not running". Bounded reason and raw text are not scanned or masked for paths, PIDs, or secrets. Credentials list six states, the verification method, the renewal history and bounded peers, and the agent/Hub clocks. Status is not session validity, and active account ID and secret fields are structurally excluded. Occupancy is aggregated only from the append-only Hub ledger of completed rounds. It keeps the upstream provider/source, does not use processes, and does not classify errors. Event details such as profile/session/job/model/raw error are structurally excluded, and the rows_seen / rows_without_provider and clocks of the latest scan are listed too. Systemd unit/name/state/restart/two clocks and each summary/journal section likewise have 1..100 rows and truthful total/truncated/invalid. The volatile MainPID is excluded, and `active/running` is not a work outcome. All text is scrubbed and truncated field by field with bytes/truncated/issues. It also separates observed/decoded/db_observed and read_failed/quiet/not-collected/undecodable, and always discloses the producer/relay, machine-bearer authority, non-independent verification, and the redaction differences between sections |
| `GET` | `/v1/operator/machines/{id}/safe` | The **Bot view** of machine detail renders the same JSON projection directly, so a person can audit what a bot will see first | MCP/operator-agent `machine_safe_detail` | `view`; `Cache-Control: no-store`; takes no query. It builds a detached JSON tree from the detail and evidence DTOs above, then recursively scrubs every string value. It masks credential assignments, Authorization/Bearer, common provider token prefixes, PEM private keys, userinfo URLs, JWTs, and tokens at least 20 characters long with a Shannon entropy of at least 4 bits/byte. It returns the `redactions` replacement count, `redacted`, sorted unique `redaction_flags`, and `scrubber_version`. This is heuristic defense in depth, not proof that no secret remains. Long, varied path components may be false positives; ordinary paths, UUIDs, and hex SHA-256 fixtures are kept. The route can be explicitly opted in through the service-token manifest and is **not in the Hermes default preset**. The original human detail and evidence do not change. |
| `GET` | `/v1/operator/jobs` | `/jobs` SSR shares the in-process operator service directly | `job list` uses HTTP by default, discovered from explicit URL, then env, then `operator.json`; `--db` is stopped-service break-glass only | machine/state/deployment/resource filters, 1..100 limit, opaque cursor; safe DTO and creation-ceiling live keyset |
| `GET` | `/v1/operator/jobs/{id}` | `/jobs/{id}` SSR shares the safe detail of the same in-process service | `job show <job-id>` uses discovery HTTP by default | the safe detail returns only desired/event/verification metadata, not raw evidence |
| `GET` | `/v1/operator/jobs/{id}/evidence` | `/jobs/{id}` SSR renders the typed evidence of the same in-process service; there is no raw Store-model bridge any more | `job evidence <job-id>` uses discovery HTTP by default; `--db` is stopped-service break-glass only | `schema_version=6` typed, bounded disclosure: desired spec, event metadata + payload byte count, the code/detail of the last rejection in the window, and verification rule/command/stdout/stderr. Each field is scrubbed of invalid UTF-8, control, and Cf characters and truncated at the `max_bytes` that the field reports (spec/command/stdout/stderr 16 KiB, rule_id 256, reported_phase and rejection code 64), with bytes/truncated/issues. `disclosure.max_field_bytes` is the largest of the field limits, not a per-field promise. Each section has 1..100 rows marked with total/truncated. The event producer can be the machine-bearer `executor_agent`, or `hub_scheduler` / `dependency_graph` when a dependency fails; a rejection carries the same producer projection. New event and verification rows store the producer ID/kind, evidence role, authority, and `provenance_recorded=true`, and a verification also stores the Hub `received_at`. A legacy row keeps `provenance_recorded=false`, and a legacy verification has `received_at=null`. The verification role in the executor section is still executor only. `independent` is a separate second section. Its verdict is one of eight: absent, producer_revoked, digest_mismatch, release_mismatch, stale, failed, release_unreported, or passed, and the first one that holds in that order of precedence wins. Each row carries the producer's kind, verifier ID, display name, failure domain, and state, the `verifier_bearer` authority, and the `independent_verifier` role. It keeps both the `reported_verified_at` that the verifier reports and the Hub `received_at`. Only the Hub compares `observed_digest` with the job digest, as `digest_matches_job`. `observed_version` binds only to a passing `openclaw.current_release`, and the Hub computes `version_matches_job` against the exact OpenClaw version in the desired spec. Neither trusts the verifier's conclusion, and neither parses stdout. `total` is the number of evidence rows, and `live_producers` is the number of distinct verifier identities that are still valid. Several rules or several assignments from the same verifier do not inflate the producer count. `disclosure.independent_verifier` is computed from the live producer count of this job, not a constant. When it is true, it still does not change the job completion gate: `Store.MarkSucceededIfVerified` still takes only executor evidence. Stable promotion decides separately from the complete fleet-peer report and the exact version. Each row of `independent.assignments` says who was assigned, when, and one of four mutually exclusive states (`reported`, `producer_revoked`, `waiting_for_job`, `awaiting_report`). That lets the `absent` verdict tell "nobody was assigned" apart from "someone was assigned but has not reported yet". A fleet peer counts as reported only when all three required rule IDs arrive after that assignment. The state is derived from existing facts; there is no state field that can be declared complete. It returns no raw payload, lease token, or `created_by` |
| `GET` | `/v1/operator/jobs/{id}/diagnostics` | `/jobs/{id}/diagnostics` SSR reads the same in-process service; job detail links to it for a collect diagnostics job | `job diagnostics <job-id>` uses discovery HTTP by default; `--db` is stopped-service break-glass only | `view`; not open to service tokens, because the bundle holds log lines. Returns the job, device and job state, and `received=false` with a null bundle until the Agent's bundle event arrives; then the redacted bundle as the Agent sent it (agent version and platform, uptime, root disk space, job journal watermarks, and up to 200 recent log lines) with the Hub `received_at`. Any other kind of job, or no job, is `404 JOB_NOT_FOUND`. Takes no query parameters. See [DIAGNOSTICS-BUNDLE.md](DIAGNOSTICS-BUNDLE.md) |
| `POST` | `/v1/operator/machines/{id}/diagnostic-noop-preview` | The Devices > Diagnostics confirmation page | `job create --kind noop --machine <id> --preview` | `operate`; binds the machine lifecycle, `jobs_enabled` from the latest heartbeat, active-job occupancy, timeout, and the fixed noop spec. When execution is unreported or disabled, it returns a typed blocker |
| `POST` | `/v1/operator/machines/{id}/diagnostic-noop-jobs` | Creates the job after a typed machine-name confirmation and redirects to job detail | `job create --kind noop --machine <id> --confirm-name <name> --reason <reason>` | `operate`; desired state, job, immutable receipt, and audit in one transaction; fresh `201`, replay `200`, with Location and a revision ETag |
| `POST` | `/v1/operator/machines/{id}/device-sync-preview` | Devices > the device page, Sync device data, then the confirmation page | `job create --kind device-sync --machine <id> --preview` | `operate`; binds the machine lifecycle, the latest check-in's `device_sync_v1` and `jobs_enabled`, active-job occupancy, timeout (1 to 300 seconds; the console and CLI fill in 60), and the fixed `device-sync` spec. An Agent that never said it can sync on request returns the `device_sync_capability_unconfirmed` blocker |
| `POST` | `/v1/operator/machines/{id}/device-sync-jobs` | Creates the job after a typed machine-name confirmation and redirects to job detail | `job create --kind device-sync --machine <id> --confirm-name <name> --reason <reason>` | `operate`; desired state, job, immutable receipt, and audit in one transaction; fresh `201`, replay `200`, with Location and a revision ETag. The job succeeds once the Agent accepts the request; the fresh report shows on the device page after its next observation |
| `POST` | `/v1/operator/machines/{id}/collect-diagnostics-preview` | Devices > the device page, Collect diagnostics, then the confirmation page | `job create --kind collect-diagnostics --machine <id> --preview` | `operate`; binds the machine lifecycle, the latest check-in's `collect_diagnostics_v1` and `jobs_enabled`, active-job occupancy, timeout (1 to 300 seconds; the console and CLI fill in 60), and the fixed `collect-diagnostics` spec. An Agent that never said it can collect diagnostics returns the `diagnostics_capability_unconfirmed` blocker |
| `POST` | `/v1/operator/machines/{id}/collect-diagnostics-jobs` | Creates the job after a typed machine-name confirmation and redirects to the job's diagnostics page | `job create --kind collect-diagnostics --machine <id> --confirm-name <name> --reason <reason>` | `operate`; desired state, job, immutable receipt, and audit in one transaction; fresh `201`, replay `200`, with Location and a revision ETag. The job succeeds once the Hub has the Agent's bundle; read it with `GET /v1/operator/jobs/{id}/diagnostics` |
| `GET` | `/v1/operator/artifacts` | Apps > Artifacts; Updates also consumes the same read model | `artifact list` uses discovery HTTP by default; `--db` is stopped-service break-glass only | status/version/limit/filter-bound cursor; bounded no-follow metadata-only scan. `available_unverified` in the list does not mean that this request hashed the bytes |
| `GET` | `/v1/operator/artifacts/{sha256}` | Artifact detail | `artifact show <artifact-id>` uses discovery HTTP by default | The canonical identity can be a 64-character lowercase SHA-256, or `invalid-<64hex>` for isolated malformed evidence. It checks through an already opened no-follow descriptor and returns `ready` / `verified_at` only when trusted material fully recomputes to the same SHA-256. It shares the single-directory rate limit and request cancellation with deployment preview/apply. The safe DTO returns no URL, path, or fetched-by identity |
| `GET` | `/v1/operator/catalog-manifests` | Apps > Store package list | `catalog package list` | `view`; package/kind/limit/filter-bound cursor; the public DTO returns only the canonical manifest, digest, and publication time |
| `POST` | `/v1/operator/catalog-manifests/standard-preview` | Store package settings, then review | `catalog package add --preview` | `admin`; generates a fixed Node/OpenClaw/Hermes/Claude Code/Codex/Grok/Antigravity/Linux BAT Server manifest from a verified artifact. OpenClaw binds the exact published Node. OpenClaw and Hermes are always mutually exclusive and belong to the same `primary-agent-runtime` exclusive group |
| `POST` | `/v1/operator/catalog-manifests` | Store typed package/version confirm | `catalog package add`: preview, private recovery, then apply | `admin`; fully verifies the artifact again; manifest, immutable receipt, and audit in the same transaction; fresh `201`, replay/already-published `200` |
| `GET` | `/v1/operator/machine-profiles` | Apps > Profiles list | `catalog profile list` | `view`; profile/limit/filter-bound cursor; returns only the public profile, digest, and publication time |
| `POST` | `/v1/operator/machine-profiles/preview` | Profile settings, then review | `catalog profile publish --preview` | `admin`; fully verifies the selected packages and returns the canonical profile/digest |
| `POST` | `/v1/operator/machine-profiles` | typed profile/revision confirm | `catalog profile publish`: preview, private recovery, then apply | `admin`; profile, immutable receipt, and audit in the same transaction; fresh `201`, replay/already-published `200` |
| `POST` | `/v1/operator/machine-profiles/default-preview` | Apps > Profiles > Default AI CLIs, then review | `catalog profile default --preview` | `admin`; body `{}`. For each package it takes the artifact with the highest numeric version in the Store, fully verifies it, and returns the manifests, the missing packages, the `default-ai-clis-<os>` (linux, darwin, windows) profiles, and the preview digest. When the content does not change, the revision and digest do not change; a newer version only becomes the next revision |
| `POST` | `/v1/operator/machine-profiles/defaults` | typed `default-ai-clis` confirm | `catalog profile default`: preview, private recovery, then apply; `catalog recover` replays with the original key and request | `admin`; body `confirm_profile_set`, `preview_digest`, `reason` + `Idempotency-Key`. Each manifest and profile goes through its own reviewed publish, receipt, and audit, and each sub-step key derives from the request key. A missing artifact returns `400 CATALOG_ARTIFACT_UNAVAILABLE`, a stale preview `412`, and a confirmation mismatch `428`. A new profile returns `201`; when everything is already published, or on replay, it returns `200` |
| `POST` | `/v1/operator/machines/{id}/profile-assignment-preview` | Apps > Assignments settings, then review | `catalog assign --preview` | `admin`; binds the exact active machine/platform/profile and resolves the full dependency order, prerequisites, job count, and blockers |
| `POST` | `/v1/operator/machines/{id}/profile-assignments` | typed machine-name confirm | `catalog assign`: preview, private recovery, then apply; `catalog recover --recovery-file` replays with the original key and request without a new preview. It clears the recovery only after the full output, and keeps the original file when output is interrupted | `admin`; one transaction creates dependency-ordered desired states, jobs, edges, receipt, and audit; fresh `201`, already assigned or replay `200`. A stale preview returns `412`, and a refused replay keeps its original code. An empty `prerequisite_packages` returns `[]` |
| `POST` | `/v1/operator/packages/{id}/removal-preview` | device page > Apps AI-Intune installed, then review | `catalog remove PACKAGE --machine ID --preview` (or `--channel NAME`) | `admin`, human only; body `{scope_type, scope_id}` with `machine` or `channel`. For each active device in the scope it returns `remove`, `already_absent` or `refused` with a typed reason (retired, monitor only, needed by an assigned package, unsupported OS, no check-in, jobs disabled, Agent too old, job pending, not measured, measurement failed, installed elsewhere, runs from a service of the user's own), plus counts and a preview digest. Unknown package `404 PACKAGE_NOT_FOUND`; unknown machine `404` |
| `POST` | `/v1/operator/packages/{id}/removals` | removal review confirm | `catalog remove PACKAGE --machine ID --reason R` | `admin`, human only; `{scope_type, scope_id, preview_digest, reason}` and `Idempotency-Key`. One transaction writes an absent desired state per changed device, a removal job for each `remove` device, a receipt and audit. Fresh `201`, replay `200` with `Idempotency-Replayed: true`; missing digest `428`, stale preview `412`, nothing to change `409 PACKAGE_REMOVAL_NO_DEVICE`. The Agent deletes only AI-Intune's managed root `~/.local/share/clawctl/<id>`; sign-in state, tokens and settings stay. For `bat-server` it first stops and disables `clawctl-bat-server.service`, keeps the folder if that fails, and the token and data in the folder go with it; this needs the Agent capability `package_removal_bat_server_v1`. For `node-runtime` the review keeps it while the last OpenClaw measurement found the gateway on it, the Agent refuses while any user service under `~/.config/systemd/user` starts it, and this needs `package_removal_node_runtime_v1`. For `openclaw` on the installer's `openclaw-gateway.service` the Agent stops and disables it, deletes AI-Intune's drop-in, reloads systemd and keeps the folder if any step fails; `~/.openclaw` and the unit file stay. On a Mac, where `openclaw` runs from AI-Intune's own LaunchAgent `ai.openclaw.gateway`, the device row carries `os: "darwin"` and its own sentence; the Agent boots the job out of `gui/<uid>`, waits up to a minute for the gateway to exit, deletes the plist and then the folder, and keeps the folder if any step fails. A LaunchAgent of the user's own with that label stays, and the Agent refuses only when it starts something in AI-Intune's folder; `~/.openclaw` stays, and a Mac has no hand-back. On a Windows PC, where `openclaw` runs in the installer's task `\clawctl\openclaw-gateway`, the device row carries `os: "windows"` and its own sentence; the Agent ends the task and the `node.exe` running the gateway from AI-Intune's folder, waits up to a minute, disables the task and then deletes the folder with `gateway.cmd`, and keeps the folder if the gateway does not stop. The task stays, disabled; a task whose action is no longer the installer's launcher is refused with nothing changed, `%USERPROFILE%\.openclaw` stays, and Windows has no hand-back. On a unit of the user's own the device row carries `hand_back`, `own_version`, `own_node` and, when the user's version is older or cannot be ordered, `hand_back_caveat`; the Agent deletes AI-Intune's drop-in, reloads systemd, checks that the unit now starts the user's own OpenClaw and, if the unit was running, restarts it and waits up to 90 seconds for it to answer on its `--port`. If any of that fails, the Agent puts the drop-in back, restarts AI-Intune's release if the unit was running and keeps the folder; besides `package-removal-absent`, its evidence has the rows `openclaw-handback-execstart` and, for a running unit, `openclaw-handback-health`. A start command the Agent could not read is refused as `own_service` with `own_reason`. This needs `package_removal_openclaw_v1`, and the hand-back also `package_removal_openclaw_handback_v1`. For `hermes-agent` the Agent stops and disables `clawctl-hermes.service`, deletes the image `~/.config/clawctl/hermes.env` names from rootless Podman and then deletes `hermes.env`, which is the path its evidence names; `~/.local/share/clawctl/hermes/data` stays, `hermes.env` stays if any step fails, and this needs `package_removal_hermes_v1`. A removal that stops before the Agent deleted anything or changed a service (a folder AI-Intune did not make, a service that would not stop, an OpenClaw hand-back fully put back) ends as a `rejected` job with `PRECONDITION_FAILED` and the reason, and sends no evidence; one that stops part way sends failed evidence, so the job reads `manual_intervention` |
| `POST` | `/v1/operator/artifact-fetches/preview` | Apps > Fetch settings, then review | `artifact fetch PACKAGE@VERSION --preview` | `admin`; OpenClaw binds the npm tarball SHA-512 and engine; Node runtime binds nodejs.org checksums and a deterministic multiarch bundle; Hermes binds the Docker Hub official image index, the full Linux amd64/arm64 OCI descriptor closure, and the deterministic bundle policy; Claude Code binds the downloads.claude.ai manifest; Codex binds releases.openai.com `release.json`; Grok binds `@xai-official/grok` on registry.npmjs.org; Antigravity binds the official manifest origin; BAT Server binds the GitHub release on api.github.com |
| `POST` | `/v1/operator/artifact-fetches` | typed package/version confirm | `artifact fetch`: preview, private recovery, then enqueue; `--wait` is available | `admin`; durable async enqueue. Fresh and replay success are both `202`, and a replay also carries header/body evidence. The operation, the immutable idempotency receipt, and the original audit are in the same transaction |
| `GET` | `/v1/operator/artifact-fetches` | Apps > Operations | `artifact fetch list` uses discovery HTTP by default | state/name/version filters; safe durable operation ledger with no tarball URL, run token, idempotency key, request digest, or private reason |
| `GET` | `/v1/operator/artifact-fetches/{id}` | Fetch operation detail | `artifact fetch show <operation-id>` uses discovery HTTP by default | queued/running/succeeded/failed, phase, monotonic progress, attempt, and result digest/size or a bounded failure |
| `GET` | `/v1/operator/updates` | The Updates Overview, Artifacts, Canary, and Stable views share the in-process service | —; a strict Go operator client has shipped | `schema_version=5`; channel/status/version/limit/cursor. At one evaluation instant it combines metadata-only artifacts, safe members, `last_observed_version` + Hub-trusted `last_observation_received_at`, the latest deployment, the rollout plan, and the stable promotion gate. The Stable promotion carries `independent_required`, the count of passing targets, and for each machine and job one of eleven typed states and the next step. Historical evidence without a freshness threshold is not called current |
| `GET` | `/v1/operator/deployments` | The All, Active, Paused-Stuck, and Finished ledger submenus share the in-process operator service. New runs a separate isolated metadata-only catalog scan and lists only `available_unverified` candidate material that has a trusted record | `deployment list` uses discovery HTTP by default; `--db` is stopped-service break-glass only | channel/state/stuck filters, 1..100 limit, filter-bound live keyset cursor; safe summary. The actual deployment preview/apply still fully verifies the artifact bytes. `schema_version` is shared with the detail (currently 4), and the cursor binds to that version: a cursor obtained before a version bump returns `400 BAD_REQUEST`, and listing starts again from the first page |
| `GET` | `/v1/operator/deployments/{id}` | Deployment detail shares the safe DTO | `deployment show` uses discovery HTTP by default | `schema_version=4`. It also carries `previous_release`: the latest deployment on the same channel and resource that is older than this one, has at least one Hub-succeeded job, and has a different version (`deployment_id`, `version`, `artifact_sha256`, `artifact_available`, `active_deployment_id`); `null` when there is none. Going back to the previous version means running the normal create preview with those three values, through the same canary and verification. When `active_deployment_id` is not `null`, that running or paused deployment still holds the resource; Abandon it or Continue it to the end first. It carries targets, the material summary, batch/revision, and three action eligibilities; an exhausted revision lists its blocker. Each target with an opened job carries `independent` (one of eight verdicts, rows, live_producers). There, `live_producers` counts the distinct verifier identities for the jobs of that target, not rule rows or reassignments. A target without an opened job is `null`: without a job there is nothing to verify. That differs from "a job exists but nobody verified it", which is `absent`. There is also a deployment-level `independent` rollup: `opened_targets`, `passed_targets`, the sum of per-target `live_producers`, and target counts for all eight verdicts, always listed. All of it derives from the targets, and the strict client rejects the whole response when they disagree. This rollup describes only that deployment. Stable promotion computes its gate separately from the latest canary lineage, assignments, the complete rule set, and the exact release version. No raw spec/created_by |
| `POST` | `/v1/operator/deployments/preview` | New deployment settings, then review | `deployment preview`, and an automatic preview before create | `schema_version=6`; verifies the artifact bytes again and fixes the target snapshot, the promotion decision, and `preview_digest`. When the same resource already has a running or paused deployment, it returns the blocker `active_resource_deployment` and `active_deployment_id` (otherwise `null`), with `create_allowed=false`. Each target carries `current_version`: the running OpenClaw version from observations that the Hub received within 20 minutes (`state.ObservationStale`). It is `null` without a fresh observation or with a malformed version, and does not block other targets. `current_version` counts toward `preview_digest`: when any target's version changes after the preview, apply returns `412 DEPLOYMENT_PREVIEW_STALE` and you must preview again. When a machine reports a malformed `node_version`, that target is `null` and excluded as `unknown_node`, without blocking other targets. Stable promotion returns `independent_targets` per target (machine/job, one of eleven states, typed next step) and the passing count. It fails closed when any effective successful canary target does not pass |
| `POST` | `/v1/operator/deployments` | typed channel/version confirm | `deployment create`: preview, then apply | `admin`; fresh `201`, successful replay `200`; a refused replay keeps its original error status; artifact/policy staleness and idempotency conflict stay explicitly apart |
| `POST` | `/v1/operator/deployments/{id}/continuation-preview` | detail, then Continue review | automatic preview before continue | `operate`; `schema_version=4`; the exact next batch or finish outcome, with the control/opened-batch precondition. When it includes stable promotion, it uses the same typed independent-evidence gate as the create preview |
| `POST` | `/v1/operator/deployments/{id}/pause-preview` | detail, then Pause review | automatic preview before pause | `operate`; `schema_version=4`; eligible only while the deployment is `running`, names the machines still waiting for a job, and its digest pins the control revision and opened batch. No typed confirmation, because a pause opens nothing |
| `POST` | `/v1/operator/deployments/{id}/pauses` | Pause with a reason | `deployment pause <id> --reason`: preview, then apply | `operate`; a reason is required. Writes `paused` and a boundary pause of kind `operator_paused` with the reason in one transaction; jobs already sent keep running. A deployment that is not `running` returns `DEPLOYMENT_NOT_RUNNING` (409). Continue resumes it. MCP does not call this route |
| `POST` | `/v1/operator/deployments/{id}/continuations` | typed channel confirm | `deployment continue`: preview, then apply | `operate`; only opens the next batch or finishes. A failed batch returns `DEPLOYMENT_CONTINUE_REFUSED`; failed targets are not treated as a retry |
| `POST` | `/v1/operator/deployments/{id}/skip-failed-batch-preview` | detail, then skip failed batch review | automatic preview before `deployment skip-failed-batch` | `operate`; the digest differs from the Continue digest; the opened batch must have a failed terminal state, and a next batch must remain |
| `POST` | `/v1/operator/deployments/{id}/skip-failed-batches` | typed channel confirm plus a reason | `deployment skip-failed-batch --confirm-channel <ch> --reason <why>`: preview, then apply | `operate`; the reason goes into the audit and the Hub event. MCP has no tool for this. It does not finish the deployment |
| `POST` | `/v1/operator/deployments/{id}/retry-preview` | detail, then Retry review | automatic preview before retry | `operate`; lists only exact terminal-failure identities and excludes silent/nonterminal targets |
| `POST` | `/v1/operator/deployments/{id}/retries` | typed channel/version confirm | `deployment retry`: preview, then apply | `operate`; creates a new attempt with `retry_of` lineage; fresh `201` |
| `POST` | `/v1/operator/deployments/{id}/abandonment-preview` | detail, then Abandon review | automatic preview before abandon | `admin`; lists the targets that will get no more jobs and requires every opened job to be terminal |
| `POST` | `/v1/operator/deployments/{id}/abandonments` | full deployment ID confirm | `deployment abandon`: preview, then apply | `admin`; paused to finished, keeping the original jobs and evidence |
| `GET` | `/v1/operator/machines/{id}/channel` | machine detail | `machine channel` in normal mode reads before the PUT | returns display name, channel, revision, and `ETag`; the CLI must not use the display name to fill in the typed confirmation automatically |
| `PUT` | `/v1/operator/machines/{id}/channel` | machine detail form | uses real HTTP by default, discovered from explicit URL, then env, then `operator.json`; `--db` is stopped-service break-glass only | requires JSON, `Idempotency-Key`, typed name, and `expected_revision`; persists success and rejection replays. The catalogue blocks changes on retired devices, before the first observation and during unfinished jobs. A request for the current channel still succeeds without changing the revision during an unfinished job. |
| `GET` | `/v1/operator/machines/{id}/assigned-user` | machine detail and the Devices assigned user column | `machine assigned-user` reads before writing; `machines show` shows the assigned user | `view`; returns the user ID, login name, and revision; `ETag` is `"assigned-user-revision-N"`. An unassigned device shows 未指派 (Unassigned) |
| `PUT` | `/v1/operator/machines/{id}/assigned-user` | `admin` previews the assignment, then types the machine name to confirm | `machine assigned-user --machine <name-or-id> --user USER_ID_OR_NONE --confirm-name NAME`; `--hub-url` or `--db` can be given | `admin`; JSON fields `user_id`, `expected_revision`, and `confirm_display_name`, and requires `Idempotency-Key`. Use a positive decimal Tailnet ID or `local:<UUID>` with the active account’s lowercase UUIDv4. `none` removes the assignment. The CLI prints the saved login or `unassigned` and the revision. A replay carries `Idempotency-Replayed: true`. An unavailable source returns `503 TAILNET_SOURCE_UNAVAILABLE`, a user not in the roster `400 ASSIGNED_USER_NOT_IN_ROSTER`, and invalid input `400 BAD_ASSIGNED_USER` |
| `GET` | `/v1/operator/machines/{id}/actions` | The device’s Actions table links to forms only for available actions, including on monitor-only devices | `machine actions --machine <name-or-id>` (`--json` prints the same DTO) | `view`; the device action catalogue at `schema_version=9`. Of the fourteen named actions, retire and restore appear only in the direction that changes state, so the assigned user of this device sees at most thirteen rows on a Linux device, and anyone else at most twelve. Only an administrator of a device in conflict sees `identity_accept`. Sync device data is blocked with `device_sync_capability_unconfirmed` until the device's latest check-in says its agent can sync on request, and Collect diagnostics is blocked with `diagnostics_capability_unconfirmed` until it says its agent can collect diagnostics. An expired unused ticket blocks `revoke_enrollment_token` with `enrollment_token_expired`. The situation includes the expiry time in UTC. The available flag of each action comes directly from the preview or read contract that guards its write path. Rename and registry notes editing are available for both active and retired devices; input and staleness are judged by their own dedicated previews. A blocked action returns a typed blocker, the current situation, and the next step; a blocker with no next step gets no made-up sentence. Only actions for which the principal holds the capability are listed, so a view-only principal gets an empty list instead of buttons that do nothing. Each action carries a closed `surface`. An `operator-api` action must point at a route that is really registered, is JSON, is an operator API, and requires the same capability. `surface=web` (`connect` and `open_terminal`) has no operator API path, and `method` / `path` are absent. `open_terminal` appears only for the assigned user of this device, and only on Linux devices. `TestEveryOperatorAPIMachineActionMatchesItsRegisteredRoute` guards this against the route table |
| `POST` | `/v1/operator/machines/{id}/display-name-preview` | The Rename review page of machine detail | `machine rename --machine <name-or-id> --set <name> --preview`; apply also calls it first when it has no replay coordinates | `admin`; read-only, `Cache-Control: no-store`. It checks 1..256 bytes, UTF-8, leading or trailing whitespace and control characters, and duplicates across the registry. The digest binds the machine ID, current name, new name, and fixed effects. The response states that the machine ID, agent, and device hostname do not change, that name-based expectations switch to the new name, and whether the pending enrollment ticket label will update |
| `PUT` | `/v1/operator/machines/{id}/display-name` | Applies after the typed confirmation on the review page, then redirects to detail by the immutable machine ID | `machine rename --machine <name-or-id> --set <name> --confirm-name <current> --reason <reason>`, HTTP operator API only | `admin`; requires JSON, `Idempotency-Key`, confirmation of the current name, a reason, and the preview digest. Apply checks the current name and uniqueness again. The registry name, the labels of every unredeemed ticket, the immutable receipt, and the audit are in the same transaction. The machine ID, agent credential, token/hash, hostname, and lifecycle do not change; name-based expectations match the new name from then on. Success and rejection replays both return the original decision and do not rename again |
| `POST` | `/v1/operator/machines/{id}/notes-preview` | The Registry notes review page of machine detail | `machine notes --machine <name-or-id> --set <notes> --preview`; apply also calls it first when it has no replay coordinates | `admin`; read-only, `Cache-Control: no-store`. Notes may be an empty string (clear). Otherwise they must be UTF-8 and at most 1000 bytes, with no leading or trailing whitespace, control characters, or format controls. The digest binds the machine ID, current name, old notes, new notes, and fixed effects |
| `PUT` | `/v1/operator/machines/{id}/notes` | Applies after the typed confirmation on the review page, then redirects to the device actions | `machine notes --machine <name-or-id> --set <notes> --confirm-name <current> --reason <reason>`; `--set ''` clears; HTTP operator API only | `admin`; requires JSON, `Idempotency-Key`, confirmation of the current name, a reason, and the preview digest. It writes back to the registry with a CAS on the current name and old notes. The receipt records only whether notes existed before and after the change, and the audit detail records only an update or a clear; neither copies the note content. The machine ID, device settings, and agent do not change. Both active and retired devices can be updated, and success and rejection replays do not write again |
| `POST` | `/v1/operator/machines/{id}/identity-preview` | `POST /machines/{id}/identity-preview` | `machine identity --machine <name-or-id> [--keep <hint>] --preview` | `admin`. Lists all reported and registered identities, report times, counts, active flags, the choice and the effect on reachability |
| `PUT` | `/v1/operator/machines/{id}/identity` | `POST /machines/{id}/identity` | `machine identity --machine <name-or-id> --keep <hint> --reason R --confirm-name NAME [--preview-digest DIGEST]` | `admin`. Requires the kept hint, exact name, reason, preview digest and idempotency key. The CLI accepts only a named identity, and with `--preview-digest` exactly the review that printed it. Commits one decision, registry update, audit entry and receipt. The audit detail, timeline and timeline CSV show each identity’s first and last UTC report times, count and which identity was kept. Replays return the original decision |
| `GET` | `/v1/operator/machines/{id}/lifecycle` | The native state source for the lifecycle actions on machine detail | `machine lifecycle --machine <name-or-id>` uses discovery HTTP by default | returns `active|retired`, a separate `lifecycle_revision` / `ETag`, the denominator that the lifecycle alone decides, whether the kept credential and pending ticket exist, whether verification and redemption are currently allowed, and the count of nonterminal jobs. It returns no legacy `expected` and no secret or hash |
| `POST` | `/v1/operator/machines/{id}/lifecycle-preview` | Machine detail, then the confirmation page | `machine lifecycle --set active|retired --preview`, or an automatic preview before apply | `admin`; binds the exact machine/revision/state, the denominator delta, channel and history retention, and the before-and-after effects on bearer verification and pending-ticket redemption. It also returns the preview-time `open_agent_session_count`, `attention_items_closed` (open Attention items a retirement closes) and `attention_items_quiet` (those of them acknowledged or deferred), which the preview digest does not bind; both Attention counts are 0 for a restore. `queued_jobs_withdrawn` counts the queued device actions the device has not claimed (sync device data, collect diagnostics, the diagnostic job); retiring ends them as `rejected`, and it is 0 for a restore. Retiring with any other nonterminal job returns the `nonterminal_jobs` blocker |
| `PUT` | `/v1/operator/machines/{id}/lifecycle` | The former `retire` / `unretire` Web routes both became the canonical apply adapter | `machine lifecycle --set ... --confirm-name ... --reason ...`; `--db` is stopped-service break-glass only | `admin`; both directions require the exact display name, a reason, the preview digest, the expected lifecycle revision, and `Idempotency-Key`. Retiring ends terminal sessions that are still open at apply time. Projection + transition event + immutable receipt + audit in the same transaction; fresh and replay both return `200`, and the apply response and receipt do not carry the preview-time session count |
| `POST` | `/v1/operator/machines/{id}/diagnostic-noop-preview` | Devices > Diagnostics, then confirmation | `job create --kind noop --machine <id> --preview`, or an automatic preview before apply | `operate`; fixed noop spec, binding the machine lifecycle, `jobs_enabled` from the latest heartbeat, active-job occupancy, timeout, and preview digest; unknown or false creates no job |
| `POST` | `/v1/operator/machines/{id}/diagnostic-noop-jobs` | typed machine-name confirm; redirects to job detail on success | `job create --kind noop --machine <id> --confirm-name ... --reason ...`; `--db` is stopped-service break-glass only | `operate`; fresh `201` / replay `200`; desired state, job, idempotency receipt, and audit in the same transaction; returns the job Location and revision ETag |
| `POST` | `/v1/operator/machines/{id}/device-sync-preview` | Devices > Sync device data, then confirmation | `job create --kind device-sync --machine <id> --preview`, or an automatic preview before apply | `operate`; fixed `device-sync` spec, binding the machine lifecycle, the latest check-in's `device_sync_v1` and `jobs_enabled`, active-job occupancy, timeout, and preview digest; an unconfirmed capability, unknown or false execution, or an active job creates no job |
| `POST` | `/v1/operator/machines/{id}/device-sync-jobs` | typed machine-name confirm; redirects to job detail on success | `job create --kind device-sync --machine <id> --confirm-name ... --reason ...`; `--db` is stopped-service break-glass only | `operate`; fresh `201` / replay `200`; desired state, job, idempotency receipt, and audit in the same transaction; returns the job Location and revision ETag |
| `POST` | `/v1/operator/machines/{id}/collect-diagnostics-preview` | Devices > Collect diagnostics, then confirmation | `job create --kind collect-diagnostics --machine <id> --preview`, or an automatic preview before apply | `operate`; fixed `collect-diagnostics` spec, binding the machine lifecycle, the latest check-in's `collect_diagnostics_v1` and `jobs_enabled`, active-job occupancy, timeout, and preview digest; an unconfirmed capability, unknown or false execution, or an active job creates no job |
| `POST` | `/v1/operator/machines/{id}/collect-diagnostics-jobs` | typed machine-name confirm; redirects to the job's diagnostics page on success | `job create --kind collect-diagnostics --machine <id> --confirm-name ... --reason ...`; `--db` is stopped-service break-glass only | `operate`; fresh `201` / replay `200`; desired state, job, idempotency receipt, and audit in the same transaction; returns the job Location and revision ETag |
| `POST` | `/v1/operator/enrollment-tokens/preview` | The Machines > Enrollment review page | `enroll-token` before create, or `--preview` | Checks the name and a lifetime of 60–86400 whole seconds. Returns the estimated expiry, active device count, limit status and policy-bound `preview_digest`. Creates no device, token or receipt |
| `POST` | `/v1/operator/enrollment-tokens` | review confirm | `enroll-token` in normal mode uses HTTP through discovery; `--db` is stopped-service break-glass only | requires the preview digest and `Idempotency-Key`. A fresh `201` returns the plaintext once, in that response only; a replay `200` returns only the redacted receipt. For recovery, revoke the original ticket if still valid. Retire the registration that never reported and create a new registration and ticket |
| `GET` | `/v1/operator/machines/{id}/enrollment-token` | The pending-ticket state on machine detail | —; the revoke CLI takes the more complete revocation preview directly | returns only the single unredeemed enrollment ticket of this machine and its expiry state. A missing, used, or revoked ticket, or ambiguous multiple tickets, never pass for an active credential or a successful result |
| `POST` | `/v1/operator/machines/{id}/enrollment-token/revocation-preview` | revoke review | `enroll-token revoke --preview`, or called automatically before the mutation | exact `{}` read-only preview; the digest binds the ticket identity and fixed effects: the registry row stays, the denominator changes by 0, and the active agent credential is unaffected |
| `POST` | `/v1/operator/machines/{id}/enrollment-token/revocations` | revoke confirm | `enroll-token revoke` in normal mode uses HTTP; `--db` is stopped-service break-glass only | requires the preview digest and `Idempotency-Key`; fresh `201`, redacted replay `200`. It deletes the exact pending ticket and commits the receipt, idempotency, and audit in the same transaction |
| `GET` | `/v1/operator/machines/{id}/credential` | machine page credential panel | `machine credential --machine <name-or-id>` (`--json` for the same DTO) | `view`; state (`none`, `active`, `rotation_waiting_agent`, `rotation_requested`, `rotation_issued`, `revoked`), issued, last rotated, rotation requested, previous credential valid until, revoked, and whether the latest check-in came from an Agent that can rotate. Never a credential or hash |
| `POST` | `/v1/operator/machines/{id}/credential-rotation-preview` | rotate review | `machine credential --rotate --preview`, or called before the apply | `admin`; exact `{}`; refuses revoked (`409 AGENT_CREDENTIAL_UNAVAILABLE`), retired (`409 MACHINE_RETIRED`) and already-rotating (`409 AGENT_CREDENTIAL_ROTATION_PENDING`) machines; digest binds the credential state |
| `POST` | `/v1/operator/machines/{id}/credential-rotations` | rotate confirm | `machine credential --rotate --reason R` | `admin`; `{preview_digest, reason}` and `Idempotency-Key`; fresh `201`, replay `200` with `Idempotency-Replayed: true`; request, receipt and audit in one transaction. State becomes `rotation_requested`, or `rotation_waiting_agent` when the latest check-in came from an Agent that cannot rotate |
| `POST` | `/v1/operator/machines/{id}/credential-revocation-preview` | revoke review | `machine credential --revoke --preview` | `admin`; exact `{}`; refuses a machine with no working credential; a retired machine can still be revoked |
| `POST` | `/v1/operator/machines/{id}/credential-revocations` | revoke confirm | `machine credential --revoke --reason R --confirm-name NAME` | `admin`; `{confirm_display_name, preview_digest, reason}` and `Idempotency-Key`; wrong name `428 AGENT_CREDENTIAL_CONFIRMATION_MISMATCH`; clears every credential at once, and an open terminal link closes within 5 seconds |
| `GET` | `/v1/operator/audit-events` | `/audit` SSR shares the same operator service | `audit [list] [--audit-id ID]` uses HTTP by default through deterministic discovery; `--db` is stopped-service break-glass only | `machine_name` gives the current device name or `null` when unavailable. Positive integer `audit_id` and machine/action/outcome/principal/capability/source-kind/correlation/time/denials filters, 1..100 limit, and filter-bound cursor; explicit safe allowlist, creation-ceiling live keyset, and bounded denial sampling |
| `GET` | `/v1/operator/fleet-health` | The dashboard's "Evidence that stopped arriving", "More than one agent on a device" and Hub log panels read the same operator service | `fleet-health` (`--json` prints the same DTO; exits non-zero after printing when a check could not be read) | `view`, open to service tokens; `schema_version=1`, `no-store`, and a query string is a 400. Three sections, each with its own `available` flag: `dead_signals` (last 6 hours, machines with at least 10 records, a column empty in every record), `double_agents` (last 24 hours, at least 5 minutes of overlap, with the peak number of agents at once, the overlap span and each agent run) and `hub_events` (the newest 200 events of the Hub's own log for the last 24 hours, oldest first, with `total` and `truncated`). A section whose read fails has `available=false` and no items, and the read still answers 200. The first two sections list problems only, so an empty list means none was found, not that the evidence is healthy |
| `GET` | `/v1/operator/openclaw-installs` | The Apps > OpenClaw page reads the same operator service | `openclaw-installs` (`--json` prints the same DTO) | `view`, open to service tokens; `schema_version=1`, `no-store`, and a query string is a 400. One item per active machine with `state` (`reported`, `not_measured` when the Agent does not measure OpenClaw, `no_report` when the machine never sent an OpenClaw report), `gateway_unit_found` (whether the Agent found the `openclaw-gateway` user unit; null unless reported), `version`, `release` (`ai_intune` when OpenClaw runs from the release folder AI-Intune manages, `other`, or `unknown`), `node_version`, `channel`, `measured_at`, `received_at` and `last_succeeded_job`; plus `active_machines`, `version_known`, `managed_releases` and `versions` (machines per version, most first). Agent text that is not safe to show comes back as null |
| `GET` | `/v1/operator/update-rings` | Updates > Update rings (`/updates/rings`) reads the same operator service | `rings list` (`--json` prints the same DTO) | `view`, open to service tokens; `schema_version=1`, `consistency=live`, `no-store`, and a query string is a 400. Canary then Stable, each with its order, machine and reporting counts, the Stable wait in business days (1 to 10; null on Canary), whether it is paused and by whom and why, the deployments rolling out to it (at most 20) and its latest deployment, plus every active machine in no ring, which no deployment reaches |
| `GET` | `/v1/operator/update-rings/{ring}` | The ring page (`/updates/rings/{ring}`) reads the same operator service | `rings show canary\|stable` (`--json` prints the same DTO) | `view`, open to service tokens; `schema_version=1`, `no-store`, a query string is a 400 and a ring other than `canary` or `stable` is a 404 `UPDATE_RING_NOT_FOUND`. The ring with its active machines, its 10 most recent deployments and how many active machines are in no ring |
| `POST` | `/v1/operator/update-rings/{ring}/pause-preview` | The ring page's Pause, then its review | `rings pause canary\|stable --reason <text> --preview` | `operate`; `no-store`, a query string is a 400 and the body is `{"reason"}` (required, at most 500 characters). Names the ring's running deployments, which stop before their next batch, the ring's revision and `preview_digest`; `allowed=false` with the blocker `ring_already_paused` when it is already paused. Changes nothing |
| `POST` | `/v1/operator/update-rings/{ring}/pause` | The review's Pause ring | `rings pause canary\|stable --reason <text>`: preview, then apply | `operate`; `Idempotency-Key`, `preview_digest` and `expected_revision` are required. Records who paused the ring, when and why in one transaction. No new deployment starts in the ring and no running deployment opens its next batch: each stops at its batch boundary with the kind `ring_paused` and the ring's reason, and jobs already sent finish. Moving machines in and out of the ring stays allowed. A stale preview is 412 `UPDATE_RING_PREVIEW_STALE`, a ring already paused is 409 `UPDATE_RING_ALREADY_PAUSED`, and a replay answers with `Idempotency-Replayed: true`. Audited as `ring-pause` |
| `POST` | `/v1/operator/update-rings/{ring}/resume-preview` | The ring page's Resume, then its review | `rings resume canary\|stable --preview` | `operate`; the body is `{}`. Names the deployments the pause stopped; `allowed=false` with the blocker `ring_not_paused` when the ring is not paused. Changes nothing |
| `POST` | `/v1/operator/update-rings/{ring}/resume` | The review's Resume ring | `rings resume canary\|stable`: preview, then apply | `operate`; the same key, digest and revision rules as pause. Clears the pause; the deployments it stopped stay paused and the receipt lists them, so each is continued on purpose. A ring that is not paused is 409 `UPDATE_RING_NOT_PAUSED`. Audited as `ring-resume` |
| `POST` | `/v1/operator/update-rings/{ring}/soak-preview` | The Stable ring page's wait setting, then its review | `rings soak stable --business-days <1-10> --reason <text> --preview` | `admin` with fresh MFA, not open to service tokens; `no-store`, a query string is a 400 and the body is `{"business_days","reason"}` (1 to 10 full business days; the reason is required, at most 500 characters). Stable only: Canary is a 400 `BAD_UPDATE_RING_SOAK`. Names the current and new wait, the ring revision and `preview_digest`, and, when a Canary release has finished, that release with its earliest promotion time under the current and the new wait and the gate's other reasons under the new one; `allowed=false` with the blocker `soak_unchanged` when Stable already waits that long. Changes nothing |
| `POST` | `/v1/operator/update-rings/{ring}/soak` | The review's Change the wait | `rings soak stable --business-days <1-10> --reason <text>`: preview, then apply | `admin` with fresh MFA; `Idempotency-Key`, `preview_digest` and `expected_revision` are required. Changes how many full business days Stable waits after Canary finishes before a promotion, in one transaction; the promotion gate reads the new wait at once. A stale preview is 412 `UPDATE_RING_PREVIEW_STALE`, the same wait again is 409 `UPDATE_RING_SOAK_UNCHANGED`, and a replay answers with `Idempotency-Replayed: true`. Audited as `ring-soak` |
| `POST` | `/v1/operator/deployments/expedite-preview` | The Stable create review's Skip the wait, then its review (`POST /deployments/expedite-preview`) | `deployment preview --channel stable --version <v> --expedite`, or `deployment create --channel stable ... --expedite --reason <text>`, which previews first | `admin` with fresh MFA, not open to service tokens; `no-store`, a query string is a 400 and the body is the create preview's. Stable only: any other channel is a 400 `BAD_DEPLOYMENT_REQUEST`. The `promotion` block is the Stable gate with only the business-day wait skipped, so every other check still applies, and the `expedite` block names the Canary deployment, how many business days the wait would skip and when it would end. When the wait is already over the blocker is `stable_wait_over` and `expedite.wait_already_over` is true. Changes nothing |
| `POST` | `/v1/operator/deployments/expedites` | The review's Skip the wait and create the deployment (`POST /deployments/expedite`); the deployment page then shows an Expedited badge and who skipped the wait, why and after which Canary | `deployment create --channel stable --version <v> --confirm-channel stable --confirm-version <v> --expedite --reason <text>`: preview, then apply | `admin` with fresh MFA; the create body with a required reason, `Idempotency-Key` and `preview_digest`. Creates the Stable deployment and records, in the same transaction, who approved skipping the wait, the reason, the Canary deployment and the business days skipped; the deployment read returns that record as `expedite`, and a retry of the deployment carries it over. A wait that is already over is 409 `DEPLOYMENT_EXPEDITE_NOT_NEEDED`; a create preview digest is refused as stale. Audited as `deployment-expedite` |
| `GET` | `/v1/operator/reports` | The `/reports` landing page shares the same operator service | `report list` (`--json` prints the same DTO) | `view`; the report list at `schema_version=7`. The error records report appears when ingest is enabled. Each report states what it answers, how wide its scope is, how far back it can see, and whether it can be exported whole. "How far back it can see" reads the current retention of this Hub and takes the smaller of that and the single-read limit of the report. It accepts no query parameter |
| `GET` | `/v1/operator/daily-report` | — | `report` uses HTTP by default through deterministic discovery; `--db` is stopped-service break-glass only | `view`; a preview of the daily report body at `schema_version=1`. `since_seconds` accepts only a canonical integer 1..2592000, default 86400. It returns the whole-second Hub evaluation time, the window start, the seconds, and the exact notification body. The GET sends no notification and writes no delivery record. The official client checks the time window, the 64 KiB body limit, UTF-8, the trailing newline, and terminal control characters again |
| `GET` | `/v1/operator/machines/{id}/timeline` | The Event timeline of machine detail | `machine timeline --machine <name-or-id>` (`--json` / `--csv`) | `view`; the single-device event timeline at `schema_version=1`, 1..30 days (default 7). Registry, health judgement, jobs, and operator actions form one list from newest to oldest. Each row comes from the reader that its own page uses, with no separate query. Each source states how many rows it read and whether it read the whole period. Both ends of the window are whole seconds, to match the audit time filter. An operator action’s `href` selects one `audit_id`, preserves the device and time window, and ends in `#audit-<id>`. The picker, Apply and Export keep the requested days. Each incomplete source adds a trailing `incomplete` CSV row with its English guidance. For operator actions the page and CSV link to all Audit results for this device and period |
| `GET` | `/v1/operator/data-disclosure` | The `/tenant/data` disclosure page shares the same operator catalogue | `data` (`--json` prints the same DTO) | `view`; the data disclosure at `schema_version=1`. 20 data categories cover 70 tables with device data. In 10 categories, some or all rows expire by age. The response lists the contents, source, free text, retention, effect of retirement and page for each category. The `timed` total includes AI usage, disk cleanup and loops. The Hub reports the current loop window in seconds. No query parameters are accepted |
| `GET` | `/v1/operator/openapi.json` | Tenant > API reference (`/tenant/api`) lists every operation from the same embedded document and links this download | Any HTTP client or code generator | `view`; service-token eligible; `Cache-Control: no-store`; takes no query. Returns the [OpenAPI 3.1 description](openapi/operator-v1.json) embedded in the Hub binary, byte for byte the file in the repository |
| `GET` | `/v1/operator/machines/{id}/data` | The Data section of machine detail | `machine data --machine <name-or-id>` (`--json` / `--csv`) | `view`; the same catalogue with per-device row counts, including error records and hourly counts above the limit. The oldest and newest times use the Hub clock. Undated rows count without affecting either time. Only categories with one retention period have a cutoff. It accepts no query parameter |
| `GET` | `/v1/operator/enrollment-report` | `/reports/enrollment` and `/reports/enrollment.csv` | `report enrollment` (`--json` / `--csv`) | `view`; the enrollment report at `schema_version=1`. The registry is the denominator, and each row falls in exactly one stage, each with "what this is" and "next step". "Has it checked in" reads the projection that the fleet list uses, and "has the ticket expired" reads the same SQL criterion that the device page uses. The only way out of the denominator is retirement. When the registry has more than 2,000 rows, it refuses to return an undercounted denominator. It accepts no query parameter |
| `GET` | `/v1/operator/software-report` | `/reports/software` and `/reports/software.csv`; the Tool versions panel of the overview reads the same report | `report software` (`--json` / `--csv`) | `view`; the software inventory at `schema_version=2`. The `headline` counts tools with `spread=0` separately, even when `installed_on` is positive. Only `spread=1` means one reported version. One cell per device per tool, with six mutually exclusive and exhaustive states, each with "what this is" and "next step". "Never reported" and "not on this device" are two different things and are not merged into one "none". The denominator shares the registry projection of the enrollment report. Retired devices do not appear and do not decide "which version is newest"; a tool that only a retired device had drops out entirely. "Newest" means the newest version seen in this fleet, not the newest upstream release. This Hub has no upstream version source, so that limitation ships with the report. Versions compare as dot-separated numbers; a version that cannot be compared is neither a baseline nor called behind. ⚠ Cells with something installed carry a second axis, `runtime`: whether that version describes the copy that is running. It has seven mutually exclusive and exhaustive values: what was measured is what runs; another file is running; the running file is no longer on disk; a process runs it but cannot say which file; process detection did not finish; no process running it was found; this observation says nothing about processes. Each comes with "what this is", "next step", and the two files it refers to. It is an axis independent of `shadowed`, not merged into one boolean. Only the second and third values count toward `misattributed`. "I do not know" is not a finding, and counting it would turn every cell in the fleet into a to-do item. `misattributed` comes before version mismatch in both the summary and the next step, because the versions in those cells were measured on a copy that is not running; comparing them for "which is newer" compares files nobody uses. `running_exe` is always the interpreter for a node CLI, so an exe that does not match the install path counts as "cannot say", not "another file". This axis does not answer "which copy did the Hub place": the agent does not report that in observations yet, and for the Hub to compare path shapes would be a guess. When the denominator exceeds 2,000 devices or reports exceed 200 tools, it refuses to return an undercounted inventory. It accepts no query parameter |
| `GET` | `/v1/operator/install-report` | `/reports/install` and `/reports/install.csv` | `report install` (`--json` / `--csv`) | `view`; per-device install state at `schema_version=2`. One cell per device per resource, with ten mutually exclusive and exhaustive states, each with "what this is" and "next step". "Assigned" is the last install intent that this device really received: the machine scope and the scope of its channel together, taking the row with the highest revision. The revision counter is keyed by **resource**, not scope, so the two scopes can always be ordered. The `MaxSeen` that the agent uses to block cross-scope downgrades follows the same rule, so this page never disagrees with what the device actually received. A `{"kind":"noop"}` diagnostic job is not an install intent and does not override the real assignment before it. Cases that do not match are split into five different answers instead of one "unknown": the assignment gives no version; the software is there but its version cannot be read; the device reports that it is not installed; the device reports but its report does not include this item; the device has never reported. Each of the five has its own next step. "Assigned is older than seen" is called neither behind nor an install failure: software can reach a device by a path other than assignment. That limitation ships with the report and is printed on every surface. Cells where the device reports the software installed answer a second question: **does the seen version describe the copy that is running**. `runtime` carries the same criterion and the same sentences as `ToolRuntimeOf` in the software inventory (`other_file`, `gone_file`, `same_file`, `unattributed`, `unscanned`, `idle`, `unstated`), plus the file that was measured and the file that is running. Only `other_file` and `gone_file` count toward `misattributed` / `misattributed_on`. That number comes **before "assigned differs from seen"** in both the summary line and the next step of the report, because the versions in those cells were measured on a file nobody runs, and comparing direction compares a file nobody uses. The production database on 2026-09-12 had exactly this cell on hub-01: acting on "assigned is older than seen" would have deployed an older version to a device that was fine. `misattributed_on` is an axis independent of `matching_on` / `differing_on`: a device where "assigned equals seen" can still have measured the wrong file. "Never assigned" is a positive state, not a blank. The denominator shares the registry projection of the enrollment report, and retired devices do not appear. When the denominator exceeds 2,000 devices or 200 resources, it refuses to return an undercounted report. It accepts no query parameter |
| `GET` | `/v1/operator/findings` | `GET /attention` | `findings list` | `view` · List open findings with current evidence, clearing times when known, the latest sync and available device actions. Items resolved in the last 14 days have no actions. `counts` covers the `machine` and `code` filters across all statuses and pages. `fleet_counts` covers the whole fleet. They match without either filter. Both include `confirming` and, when positive, `confirming_at`. Decisions include `actor` and `actor_name`. |
| `POST` | `/v1/operator/findings/decision-preview` | `POST /attention/decision-preview` | `findings acknowledge --preview` or `findings defer --preview` | `admin` · Preview up to 200 open items with a duration of at least 1 hour or a future deadline. Maximum 7 days for acknowledgement or 30 for deferral. Each item’s `current_decision` and `active_until` show the decision and deadline in effect now, if any. |
| `POST` | `/v1/operator/findings/decisions` | `POST /attention/decisions` | `findings acknowledge --confirm` or `findings defer --confirm` | `admin` · Apply the reviewed digest and deadline with an idempotency key. Each item has its own audit entry. In the applied receipt, `current_decision` and `active_until` show the new decision and deadline. `replaced_decision` shows the active decision the request ended, if any. |
| `POST` | `/v1/operator/findings/reopen-preview` | `POST /attention/reopen-preview` | `findings reopen --preview` | `admin` · Preview ending active decisions on up to 200 open items. The preview shows each item’s active decision in `current_decision` and its deadline in `active_until`. |
| `POST` | `/v1/operator/findings/reopens` | `POST /attention/reopens` | `findings reopen --confirm` | `admin` · End the previewed decisions with an idempotency key. The items need action again. The applied receipt shows the ended decision in `replaced_decision` and omits `current_decision` and `active_until`. |
| `GET` | `/v1/operator/update-report` | `/reports/updates` and `/reports/updates.csv` (Reports > Update status) | `report updates` (`--ring canary\|stable\|none`, `--held`, `--json` / `--csv`) | `view`; the update report at `schema_version=2`. One row per active device: its ring, the OpenClaw version it was asked for and whether that came from its ring or from the device itself (the same highest-revision rule as per-device install state; a removal says so), the version it last reported running and when, its place in the newest OpenClaw deployment that planned it (the deployment, its state, `expedited` when it is a Stable deployment that skipped the wait after Canary, its batch and this device's job, or that the plan left it out), its last check-in, and what holds it back. Holds are typed and listed in a fixed order: `no_ring`, `monitor_only`, `noncompliant`, `ring_paused` (with who paused it and why), `deployment_paused` (with the code `operator_paused`, `ring_paused`, `failed_batch` or `canary_hold` for a canary batch that finished and waits for Continue, and the reason a person gave), `excluded` (with the plan's exclusion code) and `job_failed` (this device's own job ended `failed`, `rejected`, `lease_expired` or `manual_intervention`, which is its code; no deployment retries it by itself). The three deployment holds count only while the device does not already run the version it was asked for. `machines` and `held` count every active device before the filter; `ring` (`canary`, `stable` or `none`) and `held=1` narrow the rows, held devices first. Each parameter may appear once, and any other is a 400. Retired devices do not appear, and over 2,000 active devices it refuses rather than undercount. The caveat ships with every read: a running version is what the device last reported, and only OpenClaw deployments count |
| `GET` | `/v1/operator/error-records/summary` | `/reports/errors` | `report errors top` | `view` with ingest enabled. Up to 200 fingerprints by occurrences, with the latest matching preview and receipt bounds |
| `GET` | `/v1/operator/error-records/devices` | `/reports/errors` | `report errors devices` | `view` with ingest enabled. Up to 200 device and component groups with stored records, occurrences and last receipt |
| `GET` | `/v1/operator/error-records/limits` | `/reports/errors` | `report errors limits` | `view` with ingest enabled. Counts of refused records and occurrences by device, with the latest affected UTC hour |
| `GET` | `/v1/operator/error-records/records` | `/reports/errors/records` | `report errors show --fingerprint FINGERPRINT` or `show --fingerprint-encoded VALUE` | `view` with ingest enabled. Up to 50 records for an exact, nonblank fingerprint of at most 128 bytes. A [400 BAD_REQUEST](ERROR_API.md#reopen-a-record-list) identifies a missing or overlong fingerprint or an invalid cursor. Remove `cursor` or `--cursor` to reopen the first page with the same filters. |
| `GET` | `/v1/operator/profile-report` | `/reports/profile` and `/reports/profile.csv` | `report profile` (`--json` / `--csv`) | `view`; publication versus assignment at `schema_version=2`. It answers the half that per-device install state cannot: a profile that was published but assigned to no device does not exist on that page, because the denominator there is devices. One row per published profile revision, with four mutually exclusive and exhaustive states, each with "what this is" and "next step": a device in the fleet runs this revision; only retired devices still have this revision; this profile has been published at a newer revision; published but assigned to no device. The last two are deliberately separate. The first of them is the expected look of an old revision, and the second is the row that must be seen. Each row splits every (package, version) it names into four states: assigned and seen; assigned but no device reports it; seen but never assigned; neither assigned nor seen. "Was it assigned" and "was it seen" are two independent axes, not merged into one "present or not". The first is about the job side; the second means someone installed it by a path other than assignment. Each cell's `seen_misattributed_on` also counts how many devices in `seen_on` measured a version that is not the running copy, and the report-wide `seen_misattributed` counts such cells. A device that measured the wrong file still counts as seen; this axis does not change the four states. For a cell with a wrongly measured file, the next step becomes checking the executable and its version in per-device install state (`operator.ProfilePackageNextStep`; the Hub and the client share the same rule). The next step on the summary row is still the state sentence. ⚠ "Was it assigned" reads the whole `desired_state` history (`FleetIntentVersions`), not the current intent. Answering "nobody was ever told to install it" with "nobody is told to install it now" would show a package that was assigned and later overridden as never assigned. An intent without a version does not count as a version. The denominator shares the registry projection of the enrollment report and per-device install state. Observations from retired devices do not count as "seen in the fleet", but the assignments on them are still listed. This Hub has no upstream version source, so it does not say whether a version is the newest, and that limitation ships with the report. When the denominator exceeds 2,000 devices or more than 500 profile revisions are published, it refuses to return an undercounted report. It accepts no query parameter |
| `GET` | `/v1/operator/enrollment-limit` | The Enrollment limit section of `/machines/enrollment` | `enrollment-limit` (`--json` prints the same DTO) | `view`; the enrollment limit at `schema_version=1`: whether a limit is set, how many devices it allows, how many are in the registry, how many more can be managed, and what to do to manage more once the limit is reached. The counted devices share the same SQL criterion and the same Go projection as the enrollment report denominator instead of each counting on its own. With no limit set it returns "no limit", not a limit of 0. It accepts no query parameter |
| `POST` | `/v1/operator/enrollment-limit/preview` | The review page for changing the limit | `enrollment-limit --set N --preview` or `--clear --preview`, called automatically before apply | `admin`; preview only. It checks a device count of 0..10000 and returns the current limit, the new value, how many devices are in the registry, whether it would block ticket creation right away, and the fact that a limit below the current count retires no device. The digest binds "what it changes to", not "how many devices there are now". The device count changes all the time, and binding it would invalidate a sound confirmation whenever a device checks in |
| `POST` | `/v1/operator/enrollment-limit` | review confirm | `enrollment-limit --set N --reason R` or `--clear --reason R` | `admin`; requires the preview digest, `expected_revision`, and `Idempotency-Key`; fresh and replay both return `200`. Clearing the limit is an upsert that writes `limit_set` as 0, not a row delete. `revision` only moves forward, so setting and then clearing the limit never makes a stale preview valid again. A replay returns today's limit, not what it was changed to then. A stale preview returns `412`, and creating a ticket at the limit returns `409`: that is the current fact of the fleet, not a malformed request |
| `GET` | `/v1/operator/changes` | `/reports/changes` SSR shares the same operator service | `report changes` uses HTTP by default through deterministic discovery; `--db` is stopped-service break-glass only | exact machine/repeatable kind/subject, a `(from,to]` window at second precision, 1..100 limit, and filter-bound cursor; transition + endpoint-delta typed safe DTO that lists retention/malformed/registry/state coverage |
| `GET` | `/v1/operator/tickets` | `/reports/tickets` and the CSV export share the same operator service | `tickets` uses HTTP by default through deterministic discovery; supports text/JSON/CSV; `--db` is stopped-service break-glass only | a fixed 1..30 day `[from,to]` Hub received-time snapshot, opaque provider filter, 100 providers and per-field evidence bounds, a 250,000 row / 32 MiB candidate budget; completed and verified are kept apart |
| `GET` | `/v1/operator/usage` | `/reports/usage`, `/reports/usage.csv` and the machine's AI usage section | `report usage` with optional `--json` or `--csv` | `view`, service token eligible. Claude Code and OpenClaw usage by active machine. Set `days` to 1 through 30 calendar days in the usage day zone including today (default 7). Set `machine` for one machine with daily rows. |
| `GET` | `/v1/operator/usage-alerts` | `/tenant/usage-alerts` | `usage-alerts` | `view`. Current day zone, thresholds and revision. Human operators only. |
| `POST` | `/v1/operator/usage-alerts/preview` | `/tenant/usage-alerts/preview` | `usage-alerts --preview` with value flags | `admin`. Preview all six settings and return the digest. Human operators only. |
| `POST` | `/v1/operator/usage-alerts` | `/tenant/usage-alerts/apply` | `usage-alerts` with reason and confirmation | `admin`. Apply with the preview revision, digest, reason, `USAGE ALERTS` and `Idempotency-Key`. Human operators only. |
| `GET` | `/v1/operator/tailnet` | `/settings/tailnet` SSR shares the same in-process operator service | `tailnet` uses HTTP by default through deterministic discovery; `--db` is stopped-service break-glass only | `view`; stable node ID, source observation time, peer count, unmanaged / online without heartbeat / retired but still online, and active ignore rules. An unavailable source does not pass for an empty list, and the response still returns the manageable local ignore rules |
| `POST` | `/v1/operator/tailnet/peer-ignore-preview` | Tailnet Settings ignore/unignore review | `tailnet ignore|unignore --preview`, or an automatic preview before apply | `admin`; fixes the stable peer ID, hostname snapshot, current and post-apply state, a 1..366 day expiry, reason, revision, and digest |
| `PUT` | `/v1/operator/tailnet/peer-ignores/{id}` | typed hostname confirm | `tailnet ignore|unignore --confirm-hostname ... --reason ...`; `--db` is stopped-service break-glass only | `admin`; expected revision, preview digest, and `Idempotency-Key`; rule, immutable receipt, and structured audit in the same transaction; fresh and replay both return `200` |
| `GET` | `/v1/operator/settings` | The Devices > Configuration board | `settings list` uses discovery HTTP by default | `view`; returns in one response the published policies, current assignments, each device's effective settings, verdict, and last report time, and the Hub defaults. The verdict is the first that holds in the order never_reported, unknown, mismatch, pending, applied; a device that cannot be measured is never applied |
| `POST` | `/v1/operator/setting-policies/preview` | Publish configuration policy, then review | `settings publish --preview` | `admin`; read-only; returns the current/next revision, canonical settings digest, preview digest, whether it is unchanged, and the number of devices that resolve to this policy today |
| `POST` | `/v1/operator/setting-policies` | typed policy-id confirm | `settings publish --reason ...` | `admin`; a mismatched `expected_revision` returns `409`, and a mismatched preview digest `412`. Publishing the same value again creates no new revision. Policy row, idempotency receipt, and audit in the same transaction; fresh `201`, replay/unchanged `200` |
| `POST` | `/v1/operator/setting-assignments/preview` | Assign configuration policy, then review | `settings assign --preview` | `admin`; read-only; returns the policy and revision in effect now, the values after assignment, the preview digest, and the number of devices this scope covers. A missing policy or revision returns `404`. For `scope=machine`, a `scope_id` that is not a registered machine ID returns `404 MACHINE_NOT_FOUND` and a retired machine returns `409 MACHINE_RETIRED`, as the assignment does |
| `POST` | `/v1/operator/setting-assignments` | typed scope-id confirm | `settings assign --reason ...` | `admin`; scope accepts only machine (it must exist and not be retired) or channel (canary or stable). Assigning the same digest creates no new assignment revision. Assignment, receipt, and audit in the same transaction; fresh `201`, replay/unchanged `200` |
| `GET` | `/v1/operator/compliance` | The Devices > Compliance board | `compliance list` uses discovery HTTP by default | `view`; returns in one response the published compliance policies, current assignments, each device's verdict and every rule result behind it (each with a typed `finding` code, the rule itself, and the compared values `observed` / `reported_version`, which the console uses to write the result in the browser language), how far the noncompliance action of the policy has gone on each device (not triggered, in grace, in effect), the number of devices whose jobs are held, and the verdict time. Verdicts and action states are computed on every read and never stored, because they depend on the current time |
| `GET` | `/v1/operator/ai-roles` | `/ai-policy` | `ai-role list` | `view` · Signing state, current role revisions, pin counts and current assignments. |
| `GET` | `/v1/operator/ai-roles/{role}` | `/ai-policy/roles/{role}` | `ai-role show ROLE` | `view` · Revision history, document and targets. Use `?revision=N` to select a revision. |
| `POST` | `/v1/operator/ai-roles/preview` | `/ai-policy/role-preview` | `ai-role publish` | `admin` · Validate the draft and return the canonical document, diff, targets, pin count and preview digest. |
| `POST` | `/v1/operator/ai-roles` | `/ai-policy/roles` | `ai-role publish` | `admin` · Publish with `expected_revision`, preview digest and Idempotency-Key. Existing assignments stay pinned. |
| `POST` | `/v1/operator/ai-role-assignments/preview` | `/ai-policy/assignment-preview` | `ai-role assign` | `admin` · Review effective roles and delivery eligibility by device. |
| `POST` | `/v1/operator/ai-role-assignments` | `/ai-policy/assignments` | `ai-role assign` | `admin` · Set a machine or channel assignment with `expected_assignment_revision`, preview digest and Idempotency-Key. |
| `GET` | `/v1/operator/ai-policy` | `/ai-policy`, `/machines/{id}` | `ai-policy report` | `view` · Effective roles and Delivered receipts. Use `?machine=ID` for latest issue details. |
| `GET` | `/v1/operator/ai-policy/helper-install` | `/machines/{id}` | `ai-policy helper-install --machine ID` | `admin` Use `?machine=ID` for the install command, SHA-256 and signed download link. Service tokens are refused. |
| `POST` | `/v1/operator/ai-file-restores/preview` | `/machines/{id}/ai-files/{file}/restore/preview` | `ai-policy restore` | `admin` Review the restore, takeover or re-creation of one file. |
| `POST` | `/v1/operator/ai-file-restores` | `/machines/{id}/ai-files/{file}/restore` | `ai-policy restore --confirm ID` | `admin` Confirm the machine ID and create a job. Requires `Idempotency-Key`. |
| `GET` | `/v1/operator/ai-file-restores` | `/machines/{id}` | `ai-policy restores` | `view` Use `?machine=ID` for the latest 20 approvals and outcomes. |
| `POST` | `/v1/operator/compliance-policies/preview` | Publish compliance policy, then review | `compliance publish --preview` | `admin`; read-only; returns the current/next revision, canonical rules digest, preview digest, whether it is unchanged, an explanation of what each noncompliance action will do and how the grace period is counted, and the number of devices this policy judges today |
| `POST` | `/v1/operator/compliance-policies` | typed policy-id confirm | `compliance publish --reason ...` | `admin`; a mismatched `expected_revision` returns `409`, and a mismatched preview digest `412`. `actions[]` is part of the policy document (the only kind today is `block_jobs`, with `grace_seconds` 0–86400), so changing the grace period or removing an action is a new revision. Preview and publish refuse `block_jobs` without at least one enforceable rule. The same rules and actions written in another order are the same document and create no new revision. Policy row, idempotency receipt, and audit in the same transaction; fresh `201`, replay/unchanged `200` |
| `POST` | `/v1/operator/compliance-assignments/preview` | Assign compliance policy, then review | `compliance assign --preview` | `admin`; read-only; returns the policy and revision in effect now, the rules and noncompliance actions after assignment, the preview digest, and the number of devices this scope covers. A missing policy or revision returns `404`. For `scope=machine`, a `scope_id` that is not a registered machine ID returns `404 MACHINE_NOT_FOUND` and a retired machine returns `409 MACHINE_RETIRED`, as the assignment does |
| `POST` | `/v1/operator/compliance-assignments` | typed scope-id confirm | `compliance assign --reason ...` | `admin`; scope accepts only machine (it must exist and not be retired) or channel (canary or stable). Assigning the same digest creates no new assignment revision. Assignment, receipt, and audit in the same transaction; fresh `201`, replay/unchanged `200` |
| `GET` | `/v1/operator/disk-clean/summaries` | The disk cleanup section of the maintenance page | `clawctl-operator call disk_clean_summaries` | `view`; takes no query. Returns devices that are assigned or have reported. Each row has the Hub verdict, whether it is stale, whether config_digest equals the assigned revision, the Hub's own disk_free_min_percent evaluation, and the attention of the script. The root object in the summary is read-only |
| `GET` | `/v1/operator/disk-clean/summaries/{id}` | As above, for one device | `clawctl-operator call disk_clean_summary` | `view`; a device that is not in the registry returns `404`. An enrolled device that is not assigned yet still returns a row, with the verdict stale |
| `POST` | `/v1/operator/disk-clean/profile-preview` | Disk cleanup page publish preview | `disk_clean_profile_preview` | `admin`; read-only. A closed profile document; unknown keys are refused. Returns the rendered conf, config_digest, and preview_digest. It does not promise the next revision number |
| `POST` | `/v1/operator/disk-clean/profiles` | Disk cleanup page publish confirm | `disk_clean_profile_publish` | `admin`; `expected_revision` is the current revision of this scope (0 if none). A mismatch returns `409`, and a mismatched preview digest `412`. The same conf creates no new revision. Fresh `201`, replay or unchanged `200`. Idempotency-Key and audit in the same transaction |
| `POST` | `/v1/operator/disk-clean/dry-run-preview` | Disk cleanup page dry-run review | `disk_clean_dry_run_preview` | `admin`; read-only. Names the devices that will run a reversible dry run. Capability, jobs, and jobs in progress are blockers and do not enter the digest |
| `POST` | `/v1/operator/disk-clean/dry-runs` | Disk cleanup page start dry run | `disk_clean_dry_run_apply` | `admin`; one reversible job per device, and it records the assignment. A blocker at apply returns `409`, not `412`. Fresh `201`, replay `200` |
| `POST` | `/v1/operator/disk-clean/canary-preview` | Disk cleanup page canary review | `disk_clean_canary_preview` | `admin`; read-only. The canary is exactly one device, and it must be in machine_ids. The other devices wait for continue |
| `POST` | `/v1/operator/disk-clean/canaries` | Disk cleanup page start canary (type the scope ID exactly) | `disk_clean_canary_apply` | `admin`; opens only the first batch, exactly that one device. Every target must already have a successful dry run of this revision. Fresh `201`, replay `200`. It creates no jobs for the other devices before continue |
| `POST` | `/v1/operator/disk-clean/continuation-preview` | Disk cleanup page deployment continue review | `disk_clean_continue_preview` | `admin`; read-only. The digest includes the current rollout state, so when reconcile changes the state between preview and apply, apply returns `412` |
| `POST` | `/v1/operator/disk-clean/continuations` | Disk cleanup page continue confirm (type the deployment ID exactly) | `disk_clean_continue_apply` | `admin`; requires preview_digest, expected_control_revision, and expected_opened_batch. Opens the other devices only when the canary succeeded and the state is paused. With no other devices it goes straight to finished without creating jobs |
| `POST` | `/v1/operator/disk-clean/abandonment-preview` | Disk cleanup page deployment abandon review | `disk_clean_abandon_preview` | `admin`; read-only. Abandoning opens no more jobs |
| `POST` | `/v1/operator/disk-clean/abandonments` | Disk cleanup page abandon confirm (type the deployment ID exactly) | `disk_clean_abandon_apply` | `admin`; refused while jobs in progress have not finished. The assignment stays. Fresh `201`, replay `200` |
| `GET` | `/v1/operator/maintenance/retention` | Tenant administration > Maintenance | the policy/status contract of `prune` | `view`; returns the canonical policy in seconds, the revision, and the latest prune time and deleted count, with never-run and zero-row runs told apart |
| `POST` | `/v1/operator/maintenance/retention/prune-preview` | Maintenance prune review | `prune`, or an automatic preview before apply | `admin`; fixes the evaluation time, policy, revision, exact boundary / deleted / protected-newest counts for 10 tables, `DELETE N ROWS`, and the digest; a zero-row result creates no apply request |
| `POST` | `/v1/operator/maintenance/retention/prunes` | typed `DELETE N ROWS` confirm | `prune --apply --reason ... --confirm ...`; an ambiguous retry reuses the original key, evaluation time, revision, digest, and the three policy values; `--db` is stopped-service break-glass only | `admin`; a stale revision or scope fails closed, and `Idempotency-Key` binds the canonical request. The delete, 8 retention log rows, the immutable receipt, and the structured audit are in the same transaction; fresh and replay both return `200` |
| `POST` | `/v1/operator/maintenance/restore-drill-preview` | Maintenance restore drill review | `restore-drill preview`, or an automatic preview before run | `admin`; fixes the name/size/mtime/SHA-256 of the latest standalone backup, the live expected values, `VERIFY filename`, and the digest; opens no operation |
| `POST` | `/v1/operator/maintenance/restore-drills` | typed `VERIFY filename` confirm | `restore-drill run --reason ... --confirm ...`; an ambiguous retry reuses both the original key and the preview digest; `--db` is stopped-service break-glass only | `admin`; durable async enqueue; operation, immutable receipt, and structured audit in the same transaction; fresh `202`, replay `200` |
| `GET` | `/v1/operator/maintenance/restore-drills` | Maintenance recent operations | `restore-drill list` | `view`; a 1..100 bounded newest-first ledger with queued/running/succeeded/failed and safe evidence |
| `GET` | `/v1/operator/maintenance/restore-drills/{id}` | Restore-drill operation detail | `restore-drill show <operation-id>` | `view`; the fixed backup identity, attempt/timestamps, and success counts or a typed failure; no run token, private reason, request digest, or idempotency key |
| `POST` | `/v1/operator/verifiers/preview` | The Tenant administration > Verifiers registration form, then the confirmation page | `verifier register --preview`, or called automatically before apply | `admin`; preview only. It checks the kind, display name, and failure domain (the domain of `fleet_peer_agent` / `hub_prober` must be a machine ID in the registry that is not retired). It returns the fixed policy (separation rule, `first-response-only`, revocation keeps the row, and `grants_deployment_gate=true` for `fleet_peer_agent` only) and a `preview_digest` that binds all three. It writes nothing to `verifiers`, `operator_idempotency`, or `audit_log` |
| `POST` | `/v1/operator/verifiers` | The registration confirmation page; the bearer is shown once, on the next page only | `verifier register`: preview, then apply | `admin`; requires the preview digest and `Idempotency-Key`; registry row, redacted receipt, and audit in one transaction. A fresh `201` returns the plaintext credential once, in that response only. A replay `200` has no credential field at all and returns `revoke_and_register`; there is no reissue |
| `GET` | `/v1/operator/verifiers` | `/tenant/verifiers` | `verifier list` | `view`; the active and revoked counts add up to the row count, and neither IDs nor display names repeat. Returns only the registry projection, with no credential or hash field |
| `GET` | `/v1/operator/verifiers/{id}` | `/tenant/verifiers/{id}` | `verifier show <verifier-id>` | `view`; state and `revoked_at` must agree, and all clocks are UTC. `last_seen_at` is when the Hub received the last write from that verifier, not a time the verifier declares |
| `POST` | `/v1/operator/verifiers/{id}/revocation-preview` | The revoke form on `/tenant/verifiers/{id}`, then the confirmation page | `verifier revoke --preview`, or called automatically before apply | `admin`; exact `{}` read-only preview; the digest binds the verifier identity and fixed effects: the registry row stays, existing evidence rows stay, and the number of jobs that lose their only producer does not exceed the number of affected evidence rows |
| `POST` | `/v1/operator/verifiers/{id}/revocations` | The revoke confirmation page (type the name exactly) | `verifier revoke`: preview, then apply; a retry needs `--expected-revision` | `admin`; requires the preview digest, `Idempotency-Key`, and a revision CAS. The credential stops working at once, and neither the row nor the evidence is deleted. The verdict of jobs where this verifier is the only producer becomes `producer_revoked`, and the display name stays taken |
| `POST` | `/v1/operator/verifiers/{id}/assignment-preview` | The assignment panel on `/jobs/{id}` | `verifier assign --preview`, or called automatically before apply | `operate`; exact `{"job_id":…}` read-only preview. Returns both identities, the current state of the job, and the fixed policy (separation rule, the job must be terminal before assignment, the Hub sends no commands, and only `fleet_peer_agent` grants the deployment gate). For a fleet peer, `satisfied_by` means all three exact rule IDs arrived after the same assignment; for other kinds, one evidence row is enough. The digest binds the verifier, failure domain, job, machine, and policy. It does not bind the job state on purpose, because a job that ends between preview and apply is expected, not stale |
| `POST` | `/v1/operator/verifiers/{id}/assignments` | The assignment panel on `/jobs/{id}` | `verifier assign`: preview, then apply | `operate`; requires the preview digest, an exactly matching `confirm_verifier_name`, and `Idempotency-Key`; assignment row, receipt, and audit in one transaction. The same verifier and job can be assigned again. A fleet peer leaves the polling list only after all three required rules arrive after that assignment. An assignment never decides whether the job succeeds or fails; only a finished fleet-peer report takes part in stable promotion |

Web SSR calls the same in-process operator service directly for the machines list, detail, and evidence. It does not hairpin back to its own
JSON route. The list cursor binds all filters and the registry insertion ceiling of the first page, so later pages exclude
machines created after that. `matched_total` is kept apart from the global totals inside the ceiling. This is still a **live keyset**: for existing rows, health,
channel, retire/unretire, and filter membership can change between pages. The evidence query of each response
is capped at the Hub `received_at` of that response's `evaluated_at`, but there is no atomic snapshot across queries or tables. After restore,
`VACUUM`, or stopped maintenance, drop the cursor. The DTO applies an invalid UTF-8/control/Cf
safe projection to the display name and keeps issues/altered-fields. It also leaves out the free-form reason, which can carry a path or agent error, and the
version the agent reports about itself. That evidence must wait for its own disclosure contract.
Jobs list and detail also share one operator service across Web, JSON, and CLI. The opaque list cursor binds the filter and
the per-traversal creation ceiling taken on the first page, so later pages never mix in jobs created after that. It is still a **live
keyset**, not a snapshot: the state, lease, and event/verification counts of existing jobs can change between pages.
With a state filter, members can even move in and out across pages, and total/state counts are only the values read at that evaluation.
A cursor is valid only for a continuous traversal of the same ledger generation. After stopped maintenance, restore, or a manual
`VACUUM`, drop the old cursor and read the first page again. The server does not treat the hidden rowid as a durable generation token.
A job can keep up to 128 immutable, ordered prerequisite edges on the same device. `/v1/jobs/next` returns only a runnable head whose
prerequisites all succeeded and for which the same resource has no lower nonterminal revision. Revisions of different resources
are not compared; the creation order picks between them. When any prerequisite enters failed/rejected/lease_expired/manual_intervention,
the Hub scheduler moves every descendant that has not started to rejected in the same transaction, and leaves one
`DEPENDENCY_FAILED` event for each. Both the claim SQL and a DB trigger block a child whose dependencies are not met.
The JSON safe projection leaves out the desired spec, raw event payload, verifier command, stdout/stderr, and
free-form detail. The safe Store query does not select these raw content columns either; events and verifications return only bounded metadata
and counts. The write limit for agent event payloads and verification excerpts is 64 KiB, and for the verification command
16 KiB. HTML job detail no longer has a raw Store-model bridge: `/jobs/{id}`, `GET /v1/operator/jobs/{id}/evidence`,
and `job evidence` share the typed disclosure contract of `operator.Service.JobEvidence` (`schema_version=6`).
The desired spec, the verifier rule/command/stdout/stderr, and the code/detail decoded from the last rejected event in the window
all go through an invalid UTF-8/control/Cf scrub and are truncated at the `max_bytes` each field reports (16 KiB for the spec and the verifier command/stdout/stderr,
256 bytes for rule_id, 64 bytes for reported_phase and the rejection code). Each carries bytes/truncated/issues. `disclosure.max_field_bytes`
is only the largest of the per-field limits, not a promise for each field. The raw event payload returns only
its byte count. Each section holds 1..100 items and states total/truncated. The rejection code also states whether it belongs to the set the protocol knows. Each event
names its producer: an agent callback is the `executor_agent` / machine bearer of the job's machine, and a dependency-graph verdict is
`hub_scheduler` / `dependency_graph`. The rejection projection must have the same producer as the original event.
The `verifications` section holds only executor rows. New event and verification rows save
producer/role/authority atomically, and verification rows also save the Hub `received_at`. Rows from before the upgrade state
`provenance_recorded=false`, and legacy verification rows have `received_at=null`.
Executor verification is still produced by the same client agent that ran the job, so it forms no failure domain beyond the executor,
and saving provenance does not make it dual observation. A second producer's rows come from a registered verifier and appear only in the separate `independent` section.
That section is always present, with verdict `absent` when no independent row exists. `disclosure.independent_verifier` is `true` only when that section has at least one producer that is not revoked.

Audit Web, JSON, and CLI also go only through `operator.Service.ListAudit`. Action can repeat. The other exact filters
are machine, outcome, principal, capability, source kind, correlation, and a time window in second-precision RFC3339.
The cursor binds all filters, the writer sequence of the last row, and the creation ceiling of the first page. `matched_total` is the
match count before denial sampling, and `total` is the visible total of the whole traversal after sampling. By default only the newest 50
`operator-denied` rows of the whole traversal are included; only `denials=all` turns sampling off. This is still a live keyset, not a snapshot. Unsafe denials themselves
are also protected by a bounded ring of the newest 1000 rows. After restore, VACUUM, or ring deletion, an old cursor has no durable
generation guarantee. The safe projection does not serialize ledger rows directly: a malformed time or result becomes `null` and comes with `issues`,
and invalid UTF-8 and Unicode control/format characters are replaced and listed in `altered_fields`.

The API and CLI `--json` include `schema_version`, `consistency` and either `creation_ceiling` (audit and machine lists) or `creation_ceilings` (changes).
The console and CLI summaries show counts and times. For `service-token-list`, an empty `subject` refers to all service tokens and carries no `empty_subject` issue.
For other actions, an empty `subject` requires `empty_subject`. The console displays **Target missing** for that issue.

Changes Web, JSON, and CLI go only through `operator.Service.ListChanges`. Registry creation, retire, unretire, and Hub
state history are durable transitions, one row each. Identity, credential, CLI, systemd, and OpenClaw only compare the
latest Hub-received observation at the start and at the end of the window, so they must not be called a complete event stream. The window is always `(from,to]`,
24 hours by default and at most 30 days. Ordering and membership use only Hub-owned time; the agent's `measured_at` is shown separately.
The cursor binds the exact filters, the window/evaluation instant, and the registry/lifecycle/state/observation/retention ceilings.
If retention deletes an observation row while pages are being read, the server returns `410 CHANGE_TRAVERSAL_GONE` instead of shifting the data.
Exact filters are pushed down to the Store. `total`, the compatibility field `matched_total`, and the kind counts all describe the complete filtered traversal,
and the two totals must be equal. One read checks at most 250,000 window observations, 250,000
malformed timestamps per selected source, 10,000 endpoint keys, 10,000 transitions, 32 MiB of candidate metadata,
and 32 MiB of endpoint payload. Past any of these it returns `422 CHANGE_READ_TOO_BROAD`. At most two
reads run at once. A request waits up to two seconds for a slot, then returns `429 CHANGE_READ_BUSY` if both remain in use.
A 10-second timeout returns `503 CHANGE_READ_TIMEOUT`. Both responses include `Retry-After: 1`. The console offers **Try again** with the original query. The safe DTO holds only fixed typed fields. Credential, CLI, and
systemd subjects keep only a public allowlist; an unknown value is always shown as `(redacted subject)` and cannot be used as a query filter.
Raw payloads, hostname/account/path/PID/argv, and free-form note/error/reason never leave the operator projection.
Coverage states retention, the start of registry/state transition tracking in the old ledger, and malformed or unplaceable timestamps.
An observation/registry/state source that a kind/subject filter excluded and that was not actually read returns
`not_applicable`, and the client checks that value against the request. The state source uses an append-only event ledger. The upgrade backfilled spans that still exist, but it does not pretend to rebuild
values that were overwritten in the same second before the upgrade.

Artifacts and the Standard Store are a complete native vertical slice. Apps has eight discoverable sub-menu items: Overview, OpenClaw, App catalog,
Profiles, Assignments, Installation packages, Package fetches, and Operations. It has package/profile
safe lists, artifact/fetch-operation safe detail, and preview/apply. The catalog list
only does a bounded, no-follow inspection of the sidecar, file type, and size, so a matching entry is stated as
`available_unverified`. Only detail recomputes the full SHA-256 on the descriptor it already opened, and returns `ready` when it matches.
A single malformed sidecar, orphan tarball, or size mismatch keeps its own `invalid` / `unavailable` evidence.
It does not turn the whole catalog into "zero", and it does not project the local path, upstream tarball URL, or fetched-by identity to the
operator.

The fetch policy supports exact `openclaw@semver`, `node-runtime@major.minor.patch`,
`hermes-agent@major.minor.patch`, `claude-code@major.minor.patch`, `codex@major.minor.patch`,
`grok@major.minor.patch`, `bat-server@major.minor.patch`, and `antigravity@major.minor.patch`. OpenClaw always fetches the exact tarball from
`https://registry.npmjs.org`, verifies the upstream SHA-512 while streaming, and computes the Hub SHA-256.
Node runtime always fetches `SHASUMS256.txt` from `https://nodejs.org` and pins six archives at once: Linux and Darwin `.tar.gz`
and Windows `.zip` (x64 and arm64). It verifies each SHA-256, then builds a deterministic gzip/tar bundle with canonical path, mode, owner,
and timestamp. The Windows zip's `node.exe` and `node_modules/` are rearranged as
the bundle's `bin/node.exe` and `lib/node_modules/`.
Hermes always fetches the exact `nousresearch/hermes-agent:v<version>` from Docker Hub, pins the upstream index
digest and the complete OCI descriptor closure for Linux amd64 and arm64, then builds a deterministic OCI gzip/tar bundle.
Claude Code always reads the exact `manifest.json` from `https://downloads.claude.ai/claude-code-releases`,
pins the SHA-256 of six official binaries for linux, darwin, and windows on amd64 and arm64,
then builds a deterministic gzip/tar bundle.
Codex always reads the exact release from `https://releases.openai.com/codex/releases/<version>/release.json`.
It requires `tag_name` to be `rust-v<version>` and downloads only six `codex-package-*.tar.gz` files: linux musl, darwin, and windows msvc,
each on amd64 and arm64. Each digest must match both release.json and
`codex-package_SHA256SUMS`, then it builds a deterministic gzip/tar bundle. The GitHub fallback and the `latest` channel
are not part of this intake. Antigravity reads six latest-pointer manifests from
`https://antigravity-cli-auto-updater-974169037036.us-central1.run.app`
and downloads the official files from `https://storage.googleapis.com`. Only the `major.minor.patch` that upstream publishes now can be fetched;
the version has no build id. The bundle is `antigravity/<os>-<arch>/<official file>` plus `manifest.json`.
Grok always fetches the exact `@xai-official/grok` and six `@xai-official/grok-<os>-<cpu>` platform packages from `https://registry.npmjs.org`.
BAT Server always reads the exact release of `tony1223/better-agent-terminal` from `https://api.github.com`. It refuses drafts and prereleases,
and takes only the linux amd64 and arm64 assets.
All eight sources turn off automatic redirects. Only BAT Server's release asset follows redirects by hand, at most 5,
inside GitHub release hosting, and checks the URL again at every hop. `HTTPS_PROXY`, `HTTP_PROXY`, and `NO_PROXY` at Hub process start
decide whether to use a proxy; a request cannot name a proxy. HTTPS through a proxy is a CONNECT tunnel to the fixed upstream host, TLS still verifies that host,
and the URL, host, size, and digest checks stay the same. Every source uses a private `0700` directory, `0600` temp files, fsync, and
an atomic publish checked for identity collisions. Preview and apply bind the same exact source identity. The source plan is for the worker only
and does not enter the public operation DTO.

The artifact fetch intent, the immutable idempotency receipt, and the original structured audit are in the same writer
transaction. The queue state is queued/running/succeeded/failed, and the phase is
queued/downloading/verifying/publishing/complete; progress only moves forward. Before READY the Hub does only
local recovery: it cleans stale temp files and replaces the old authority of every running operation. Real registry I/O
starts after READY: one runtime worker first reclaims running work oldest first, then keeps claiming the queue. Each
claim or reclaim creates a new run token, and progress or terminal writes from an old worker are fenced. A running row left by a temporary
terminal write failure is also reclaimed safely in the next round. The normal CLI `artifact list/show/fetch`
and `artifact fetch list/show` all use
deterministic discovery HTTP; only an explicit `--db` enters the stopped-service fence. Before it sends, an HTTP enqueue
creates a private recovery receipt with fsync, `0700`/`0600`, and no-clobber, bound to the exact request/key/reason/digest/
authority. An ambiguous response can only be replayed as is with `--recovery-file`, and the receipt is removed, inode-checked,
only after the full result is written. The Web/JSON safe operation does not return the worker URL/token, idempotency key, request digest, or private reason.

Updates no longer builds Store rows in HTML. `operator.Service.Updates` and
`GET /v1/operator/updates` combine, at the same caller-supplied evaluation instant, the artifact page, canary/stable
members, the last observed version and Hub receive time, the latest safe deployment, the rollout plan, and the stable promotion gate. This is a read/preview
composition, not a second deployment writer. The artifact is still metadata-only in the overview; real create and
promotion still go through Deployments preview/apply, which verifies the material bytes again.
The empty Updates screen links, in operating order, to three existing manual entry points: Package fetches to get a supported artifact, Devices
to assign a channel, and New deployment to preview a canary. When New deployment has no candidate material, it also links back to Package fetches and
Devices, instead of treating the read-only catalog as the next step. These links add no API contract.

In Apps, Profiles and Assignments are where changes start; `/reports/profile` is the read-only place to check. The three pages link to each other with
clear labels, and the empty screens of App catalog, Profiles, Assignments, Installation packages, and Operations each point to the
prerequisite they are missing. They still share the existing operator projections and mutation routes.

Deployments list and detail also return an explicit safe DTO; the Web template model does not take the raw desired spec, artifact
URL/provenance, or `created_by`. The list cursor binds the exact channel/state/stuck filters and the last keyset
position, but it is still a live traversal: the state, counts, stuck flag, and action eligibility of an existing deployment can change
between pages. Create, Continue, Retry, and Abandon are each split into preview and apply. Apply accepts only a canonical
lowercase `sha256:` preview digest. An existing deployment also binds `control_revision` and an `opened_batch` of at least 1,
and an exhausted `control_revision` always fails closed, with no integer rollover. Create and Retry return `201` when fresh, and Continue and Abandon
return `200` when fresh. Every successful replay returns `200`, `Idempotency-Replayed: true`, and a body with
`replayed=true`. The mutation, desired state and jobs, Hub event, receipt, and audit are in the same transaction. The same
key and body read the durable verdict first, and do not run again because the artifact was removed today or the target state changed. Create apply
requires all six planning fields to be stated. An explicit `0` for batch or timeout is also refused before the service and ledger.
Both initial and delayed batches bind the OpenClaw spec artifact to the job
template digest. A successful replay must also be cross-checked against the canonical success receipt, the original typed
confirmations bound to the request digest, the complete durable
deployment/job/target graph, and the one original success audit. Retry checks the whole ancestor lineage again.
The graph also constrains the deployment and desired-state identity, requires the target machine to still be in the registry and the job state to be a known value,
and requires the terminal state to match the `terminal_at` evidence. No leftover nonterminal deployment job for the same resource may be hidden
by a finished or corrupt ledger to slip past a new owner admission. A delayed batch or Continue that opens jobs again, Retry,
promotion, and cached-success evidence also check, one by one, the linked job artifact digest and OpenClaw spec.
A fresh finish-only Continue or Abandon does not depend on material that was taken down. Promotion also checks again the stored
batch plan of every attempt generation, so a legacy canary over the blast-radius limit cannot count as qualifying evidence.
A rejected replay trusts only the canonical rejection code/detail and the one original failed audit, and does not read today's fleet state.
Neither is trusted just because the cached JSON decodes.

The public contract for stable promotion is shared by deployment preview `schema_version=6`, deployment action
`schema_version=4`, and updates `schema_version=5`. `promotion.independent_required` is always stated, and
`independent_passed_targets` must equal the number of passed targets in `independent_targets`. Each target carries the exact
machine, `job_id`, one of eleven states, and the matching typed `next_step`. Only `canary_not_succeeded` may have an empty `job_id`; every other state must have an exact job. Duplicate job IDs are checked only among non-empty IDs. A strict client counts again and refuses a body with an unknown
state, a wrong next step, a duplicate machine, a duplicate non-empty job, a nil slice, or a claim of allowed while a target has not passed.
`release_mismatch` asks you to fix the problem and run the canary again; `release_unreported` asks you to upgrade the old verifier first, then assign again.
The gate applies only to stable promotion: job completion still uses only executor evidence.

In HTTP mode, `clawctl-hub deployment create|continue|skip-failed-batch|retry|abandon` atomically creates a
private canonical recovery receipt before apply. The default location is
`${XDG_STATE_HOME:-$HOME/.local/state}/clawctl/deployment-recovery/`; the directory is tightened to `0700` and the file
to `0600`. The receipt binds the full request, the idempotency key, the private reason, the explicit omission of the artifact,
and the exact HTTP/DB transport. After an ambiguous response, run the same action with
`--recovery-file <absolute-path>` to skip preview and replay the original request. The CLI removes the receipt with an inode-checked unlink
only after the full result is written; it keeps the receipt when apply or output is uncertain. Direct DB does not create the file by default,
but you can pass `--recovery-file` explicitly.

Machine channel, machine lifecycle, enroll-token create, pending-ticket revoke, Artifacts read/fetch, Updates read, Deployments read/control, Tailnet Settings, Retention Maintenance, and Restore-drill Maintenance
are the canonical operator vertical slices that have converged so far. This does not mean
the whole operator plane is done.
The optimistic revision of machine channel already blocks stale forms. LocalAPI app-cap authorization and
stdlib CSRF are already shared by the whole operator mux. The general `preview_digest` has landed for new lifecycle writes; mutations not yet migrated and a complete `correlation_id` are still stated gaps. CLI HTTP mode requires the operator to
pass `--confirm-name`. A new request generates a key by default and uses the GET revision. After an ambiguous response, you can reuse
the original `--idempotency-key` and `--expected-revision` as a pair and keep exactly the same canonical body.
The client accepts only a canonical `http://IP:port` with a literal Tailscale IP. It does not read the ambient proxy, does not follow
redirects, and requires the machine ID, requested channel, typed display name, revision, and
`ETag` of the success body to agree. Discovery does not read `agent.json`, where the machine bearer lives, and does not treat the server-side
`hub.env` / `CLAWCTL_PUBLIC_URL` as client authority.
Transport rejections such as `415`, malformed JSON, unknown fields, trailing content, and
oversized JSON leave a failed audit, but they do not take a place in the idempotency ledger and do not
pretend that a canonical digest was obtained. After you fix the request, you can keep the same key.
An unknown or miscased top-level field returns `400 BAD_REQUEST` with the fields that route accepts, for example
“Remove fields that are not allowed. Allowed fields: item_ids, decision, for_seconds, until, reason.” A miscased
field is named in its exact spelling, as in “Write the field as reason.” The reply does not repeat other field names
from the request.

Machine lifecycle `active` / `retired` is a registry state, not credential rotation. The native
read and preview project the lifecycle denominator, channel revision, kept agent credential, pending
enrollment tickets, and nonterminal jobs. Preview also returns the number of terminal sessions open on this device right now.
That number is a preview-time fact that the device being retired can change, so it does not enter the impact, preview digest, apply response, or
immutable receipt. The preview digest still binds the other effects and the separate `lifecycle_revision`. Retiring makes machine
bearer verification and redemption of unexpired pending tickets fail, and ends terminal sessions still open at apply time,
but it does not delete the credential, ticket, registry row, channel, or history. So when the device returns to `active`,
the kept bearer may pass verification again at once, and an unexpired ticket may become redeemable again. Both directions therefore require
a reason and an exact display-name confirmation. Active to retired must be refused while nonterminal jobs remain,
so that no job is left that nobody can pick up after the agent loses verification at once. A real transition commits the
projection, revision+1, an append-only lifecycle event, an immutable idempotency receipt, and the original structured
audit in the same writer transaction. A no-op also leaves a receipt and audit, but does not increase the revision or
create a transition event. The same key and body only replay the original verdict and do not reinterpret it against today's state.

Ticket preview, ticket creation, join approval and rename require a device name of 1–256 UTF-8 bytes.
The ticket, Tailnet candidate, join approval and rename fields count bytes as you type and block submission above 256 bytes.
Leading or trailing whitespace, control characters and Unicode format characters are invalid.
The operator API returns HTTP 400 with `BAD_DISPLAY_NAME` for tickets or `MACHINE_RENAME_INVALID` for rename.
For rename and notes, confirm the full stored name from the preview, even when it exceeds 256 bytes.
Save the ticket token when you create the ticket. It appears only once, after creation.

Console tickets last 2 hours. The CLI defaults to 24 hours and checks `--ttl` locally for whole seconds from `1m` through `24h`.
`enroll-token --preview` shows the change in the device total, the estimated UTC expiry and a creation command.
Replace `REASON` with a quoted reason. The command carries a new `--idempotency-key` and a `--preview-digest` that binds the exact name, lifetime, monitoring mode and policy.
At the limit, the CLI shows the active count and limit and omits the command. Retire unused devices or raise the limit, then preview again.

The machine registry row, token hash, redacted idempotency receipt, and
structured audit commit in the same transaction; the DB, audit, and response cache hold no plaintext token.
If a fresh response becomes ambiguous on the network, it is impossible, as a matter of information, to have both "the Hub neither keeps nor shows the plaintext again" and
"the client gets it back without loss". So a retry with the same key and body opens no new ticket and returns only the original machine receipt. Revoke the original ticket if it is still valid.
Retire the registration that never checked in, then preview and create a new registration and ticket with a new key. There is no
reissue for the original machine. For such a redacted
replay, the CLI keeps stdout empty and exits non-zero, so the receipt cannot be mistaken for a usable token.

Revoking a pending enrollment ticket and an active agent credential are two different capabilities. Revoking only makes a ticket that has not been
redeemed stop working. It does not delete the registry row, does not change the denominator, and does not rotate or revoke an agent bearer that is already active. Preview
uses an exclusive expiry boundary to state whether the ticket has expired. The revocation API and `clawctl-hub enroll-token revoke` can still remove an expired unused ticket. When apply races enroll redeem, one
SQLite writer transaction decides, and both cannot succeed. A revoke replay returns only the full receipt, with no secret or hash,
so the CLI treats it as success instead of running the delete again.

The live Hub takes a process-lifetime writer lock before `Store.Open`. Before any writable open of an existing DB, it
checks the 17 Phase-1 baseline tables, the exact column metadata, PK/UNIQUE/FK, and `schema_meta=1`. So every HTTP handler in the same process
is protected by the same fence, including Web forms that have not moved to the canonical JSON API and still call the store
directly. This solves a second Hub or direct process opening the ledger at the same time; it does not mean the Web has API parity.
The explicit `--db` of Machines/Jobs/Artifacts/Deployments read/control, machine-channel, and enroll-token first checks the canonical existing ledger, takes the lifecycle (upgrade)
and writer locks in order, refuses an active or stale maintenance marker, then proves that the managed systemd Hub for the same binary and
DB has fully stopped and checks the same schema identity again. Machines read also matches the expectations fingerprint the shell loaded
against the active workload policy the Hub last published in the DB, and refuses to give a verdict when they differ. Anything that does not match fails closed.
`job create --kind noop` already uses the canonical diagnostic preview/apply service and uses HTTP in normal mode.
With an explicit `--db` it uses the same service and the stopped-service fence. Not every other standalone direct CLI
uses these locks yet.

### Read and telemetry

| Method | Route | Purpose |
|---|---|---|
| `GET` | `/healthz` | Hub process readiness |
| `GET` | `/metrics` | Prometheus evidence. Accepts only the literal Tailscale `IP:port` Host pinned at startup. The registry denominator is the lifecycle-only `clawctl_machines_total`; the legacy `clawctl_machines_expected` is not exposed |

HTML, CSV, and `GET /downloads/agent/{arch}` are a browser/BFF surface; bundle download requires
the `view` capability. `amd64` / `arm64` (and `linux-amd64` / `linux-arm64`) are Linux ELF bundles, and
the existing URLs and `clawctl-agent-bootstrap-linux-*.tar.gz` file names stay the same. `darwin-amd64` / `darwin-arm64`
are Darwin Mach-O bundles, downloaded as `clawctl-agent-bootstrap-darwin-*.tar.gz`. The file list of each bundle is defined by
`ops/agent-bundle-layout.txt`. Each download reopens a
no-follow descriptor and checks the version, executable architecture, archive layout (Linux: the installer and systemd
units; Darwin: `install-agent-macos.sh` and the LaunchAgent plist), size, and SHA-256 again. These routes
do not pretend to be a stable JSON API.
When the console refuses a link or form, its HTML page keeps the 4xx status, navigation and a return link.
For example, an unknown device returns 404 with a link to `/machines`. An incomplete sign-in form returns 400
with a link to `/signins`. API responses and file downloads have their own formats.

`POST /preferences/navigation-language` is also a `view` HTML route, and it is the only unsafe route classed as `view`.
The form has exactly one `locale` (`en` / `zh-Hant`) and one `return_to`, and the URL has no query. A cross-site
POST is refused with `403 CROSS_ORIGIN_REQUEST` before the handler, and a denial audit is left. On success it
saves the console navigation preference in an HttpOnly, SameSite=Lax, Path=/ browser cookie, then returns with `303` to a same-site,
length-limited `return_to`. GET and HEAD pages keep their path and query.
Switching languages during review opens the original form by GET. Enrollment returns to `/machines/enrollment`
and device actions return to `/machines/{id}?section=actions`. Results and refusals use the local back page.
A missing or invalid return page on a POST response defaults to `/`.
An invalid form or unsupported language returns 400 without setting a cookie. The page links to the validated
`return_to` or to `/` if there is no single valid target.
Attention retains a valid device filter and returns to the fleet queue if the filter was refused.
The preference change writes nothing to the Store, audit, or any fleet state. English applies to the product bar,
workload/resource navigation, breadcrumb, document title, and the main region of every console page: each page takes every visible string from the message catalog and is registered in `localizedTemplates` in `internal/web/locale.go`, so its main region declares the request language.
The two route manifests, machine/public and operator, are cross-checked in both directions at startup and must not overlap.
The machine `/v1/` plane discriminator must be a literal, so a wildcard cannot cover
`/v1/operator/*` in the root mux.

## 3. Operator parity ledger

`✅` means available now. `△` means read/preview/detail only, or it still goes around the HTTP operator API.
`—` means not delivered yet; do not read it as deliberately left out.

| Capability | UI | Operator JSON API | CLI | Next convergence step |
|---|---:|---:|---:|---|
| Machines list / detail | ✅ list / △ detail evidence | ✅ list / △ detail evidence | ✅ list + show + evidence | List v2, detail v8, and machine evidence v6 have strict typed contracts. Detail v8 brings together the Hub judgement, bounded findings, expectation display definitions, artifact/event evidence, monitor, identity/resources, 24h check-ins, state history, and durable identity hints. Retired diagnosis and fleet state are kept apart by `affects_fleet_state`. Expectation/artifact/event text is display-only, with no path or secret content scanning. Artifact freshness does not read content and does not pose as an outcome. Events use only the operator-declared enum and the agent's structured counts, with no keyword scanning. Evidence v6 covers OpenClaw / CLI, credentials / occupancy, systemd, and run-summary/journal. Pending HTML and BAT connect now read the dedicated typed operator service and the coordinate-bearing BFF v1 respectively, and Machine detail HTML no longer has a raw Store bridge. Machine detail HTML shows the independent verification of the jobs it lists, read per job from the job evidence contract; the machine detail and evidence APIs still do not carry it, so read it per job with `GET /v1/operator/jobs/{id}/evidence` or `clawctl-hub job evidence <job-id>`. `7082e5d`, the pending bridge `faa0659`, and the BAT bridge `c82de07` / `713f276` passed live acceptance |
| Device channel read / change | ✅ | ✅ | ✅ | The CLI uses deterministic discovery GET+PUT by default. Typed confirmation and retry inputs are complete, and `--db` stays only as exact stopped-service break-glass. `bf39c04` passed live acceptance |
| Device assigned user read / change | ✅ | ✅ | ✅ | Choosing a Tailnet user or a local account, preview, name confirmation, version check, and request replay. `none` removes the assignment. An unavailable source and an empty roster are shown differently |
| enroll token create | ✅ | ✅ | ✅ | Canonical preview/create, one-time secret delivery, idempotency/recovery, and stopped-service `--db` are done. `88fb5ff` passed live acceptance |
| pending enrollment ticket read / revoke | ✅ | ✅ | ✅ | Canonical get + preview + idempotent revoke. It always shows that the registry row stays, the denominator change is 0, and the active credential is not affected |
| Enrollment limit | ✅ | ✅ | ✅ | The device count the limit uses and the denominator of the enrollment report share one rule. "No limit set" and "a limit of 0" are two different things. Changing the limit uses preview/`expected_revision`/idempotency, and clearing it is an upsert, not a row delete. The count that refuses someone is taken in the same writer transaction that opens the ticket |
| Software inventory | ✅ | ✅ | ✅ | Reads only the `cli_tool` observations the Hub already holds, and adds no field where the agent has to say "I did it" itself. "No observation" and "not installed" are two separate states. The overview table now reads the same operator projection, and `internal/web/toolmatrix.go` was removed. From `schema_version=2`, each cell also says whether that version describes the copy that is running. A 2026-09-12 measurement found that none of the 17 installed cells measured the copy that was running |
| Per-device install state (assigned intent versus observation) | ✅ | ✅ | ✅ | It compares two things the Hub knows itself: the last install intent and the latest tool observation. The intent is resolved by the same rule as the one the agent receives (machine ∪ channel, highest revision; the counter key is the resource, not the scope), so the page never disagrees with what the device actually received. A noop diagnostic job does not count as install intent. A mismatch is split into nine answers, each with its own next step, instead of being merged into one "unknown". "Assigned is older than seen" is not called a failure: this Hub cannot see install paths other than assignment, and that limit goes with the report to every plane |
| Update status (what each device was asked for, runs, and what holds it back) | ✅ | ✅ | ✅ | `/reports/updates` and its CSV, the report landing page and its sub-menu row, `GET /v1/operator/update-report` and `report updates` read one operator service. It reads only what the Hub holds: the ring, the last OpenClaw install intent, the newest running-version report and the newest OpenClaw deployment's plan. Each hold is a typed code with its sentence, so a held device is never just "unknown" |
| Error records | ✅ | ✅ | ✅ | [Reports → Error records](ERROR_API.md#operator-reads), the four `/v1/operator/error-records/` reads and `report errors` show receipt windows of 24 hours, 7 days or 30 days when error ingest is enabled |
| AI usage | Yes | Yes | Yes | [AI usage](AI-POLICY.md#usage-report), `GET /v1/operator/usage`, `report usage` and the operator agent tool `usage` show fleet token totals or daily counts for one machine. |
| Usage alerts | Yes | Yes | Yes | [Usage lights](AI-POLICY.md#usage-lights), `/tenant/usage-alerts`, `/v1/operator/usage-alerts` and `usage-alerts`. |
| Published versus assigned (profile publication versus assignment) | ✅ | ✅ | ✅ | Web, CSV export, the report landing page and its row in the sub-menu, the JSON API, the `report profile` subcommand, and the store readers (`FleetProfileAssignments`, `FleetIntentVersions`) are all delivered. One row is "one published revision × one package version it names", not one row per device. One row per device would leave a profile assigned to no device with no row at all in the export, and that is exactly why this report exists. The client counts every cell again itself, and even works out which state each row should be, because the four states differ by only one sentence. Only deployment is still missing |
| active agent credential rotate / revoke | ✅ machine page credential panel + review | ✅ GET + rotation/revocation preview/apply | ✅ `machine credential [--rotate|--revoke]` HTTP | Catalogue kinds `rotate_credential` / `revoke_credential`. Rotate: preview, reason, digest, `Idempotency-Key`, audit; the Agent rotates at its next check-in and the old credential stops 10 minutes after the new one is first used. Revoke adds a typed display name and refuses the Agent at once; the registry row and history stay and the way back is a new enrollment ticket. Not the pending-ticket revoke above |
| Accept identity | ✅ device actions and confirmation | ✅ preview and PUT | ✅ `machine identity` HTTP / break-glass | Another identity reporting restores the conflict |
| retire / unretire | ✅ machine detail + preview/confirm | ✅ GET/preview/PUT | ✅ `machine lifecycle` HTTP / break-glass | Retire preview states the number of terminal sessions open now, and that the ones still open at apply time will end; the count is not bound to the digest or receipt. The separate revision, typed confirm/reason, active-job blocker, and atomic event/receipt/audit are implemented and covered by contract tests. `c91695b` passed live acceptance (retired→retired no-op and CLI/JSON replay) |
| Connect BAT redirect | ✅ | — | — | Keeps the `MachineConnect` v1 typed BFF action, with no coordinate JSON route; the Hub is not a proxy. The Web hands only the four typed outcomes, the same measured projection, the reason, and the verified Actor to the injected operator service. The service fixes the action / subject / safe detail of the connect audit and refuses impossible shapes. The audit is best-effort button evidence: it does not block a redirect that was already measured, and it does not cover a URL copied by hand |
| artifact list / detail | ✅ | ✅ | ✅ HTTP | The list states metadata-only `available_unverified`. Only detail hashes fully to `ready`. A malformed item is isolated, and the safe DTO does not expose URL/path/provenance identity |
| artifact fetch / operation status | ✅ | ✅ | ✅ HTTP | Fixed npm/nodejs.org/Docker Hub/downloads.claude.ai/releases.openai.com/Antigravity manifest/api.github.com origins; OpenClaw, multi-platform Node runtime, Hermes OCI, Claude Code, Codex, Grok, Antigravity, and BAT Server intake; durable async queue/progress, startup recovery, run-token fencing, idempotency/audit, and a private CLI recovery receipt |
| updates overview / channel preview | ✅ | ✅ | ✅ `updates` HTTP | The native read model shares the artifact page, channel members, latest deployment, rollout, and promotion gate. Mutations still go through Deployments |
| deployment preview | ✅ | ✅ | ✅ HTTP | Shares the verified artifact, target snapshot, promotion policy, and digest |
| deployment create | ✅ | ✅ | ✅ HTTP | UI/API/CLI review and typed confirm. For each canary target, stable promotion requires the assigned active fleet peer to pass all three rules, and the structured release version to equal the exact canary version. The promote lock cannot be bypassed |
| deployment continue | ✅ | ✅ | ✅ HTTP | Control revision + opened-batch CAS, idempotency, and atomic audit. Stable promotion uses the same independent evidence gate |
| deployment skip failed batch | ✅ | ✅ | ✅ HTTP | Separate preview digest, required reason, typed channel confirm; opens the next batch without reopening the failed jobs. A plain `deployment continue` refused for a failed batch prints the skip command to run |
| deployment retry | ✅ | ✅ | ✅ HTTP | Preselects only exact terminal-failure targets; the new attempt has lineage |
| deployment abandon | ✅ | ✅ | ✅ HTTP | Full-ID confirmation + terminal-job gate + unopened impact |
| deployment list / detail | ✅ | ✅ | ✅ HTTP | Safe DTO shared by CLI and UI. Detail is `schema_version=4`. Each target with an open job carries one of eight independent verdicts, plus a rollup derived from the targets and `previous_release`. It does not expose the raw spec or created_by |
| noop protocol drill | ✅ Diagnostics sub-menu + preview/confirm | ✅ preview/apply | ✅ HTTP / break-glass | Fixed noop spec that does not change device settings; atomic desired/job/receipt/audit, then job detail after creation |
| global job list / detail / evidence | ✅ | ✅ safe projection + typed evidence | ✅ `job list/show/evidence` HTTP | Creation-ceiling pagination is still a live keyset. Raw evidence has become a typed bounded disclosure (`schema_version=6`). It labels the agent/Hub event producer, role/authority, row provenance, both clocks, and independence, and adds an independent evidence section with eight verdicts and expected / observed version, plus an assignment section. The fleet-peer verifier on agent-03 has written to the real ledger with its own bearer and failure domain |
| audit ledger | ✅ | ✅ safe projection | ✅ `audit [list]` HTTP | Full exact filters, creation-ceiling cursor, and bounded denial sampling are delivered |
| tailnet inventory reconcile | ✅ Tailnet Settings + Enrollment summary | ✅ `GET /v1/operator/tailnet` | ✅ HTTP / break-glass | Stable-ID reconcile, source observation time, and an unavailable typed state |
| ignore / unignore peer | ✅ preview/confirm | ✅ preview/PUT | ✅ `tailnet ignore|unignore` HTTP / break-glass | Reason, expiry, revision, typed hostname confirm, idempotency, and atomic audit |
| Device configuration policy (publish / assign / apply state) | ✅ Devices > Configuration + two confirmation pages | ✅ board/preview/publish/preview/assign | ✅ `settings list/publish/assign` HTTP | On every check-in the Hub sends the effective settings and their digest, and the agent sends back the digest it is **actually running**. The board decides whether the settings applied only by comparing these two digests; it does not count heartbeat intervals or read agent logs. Publishing the same values again creates no revision, and a mismatched `expected_revision` returns a clear `409`. The settings set holds only two intervals today: check-in and observation |
| Device compliance (rule publish / assign / verdict / noncompliance action) | ✅ Devices > Compliance + two confirmation pages | ✅ board/preview/publish/preview/assign | ✅ `compliance list/publish/assign` HTTP | Eight rules cover check-in age, Agent version, applied settings, free disk space, job acceptance, software assignments, AI policy delivery and whether the AI policy is in effect. The Hub computes the verdict and each result on every read. Devices without a policy are unevaluated. Missing measurements cannot establish compliance. A failure takes precedence over missing evidence. An enforceable failure lasting through the grace period triggers `block_jobs` and excludes the device from new deployments with reason `noncompliant`. Only enforceable rules count at each check-in and for the current action. A check-in without an enforceable failure resets the clock. Jobs resume when no enforceable rule fails |
| AI roles and delivery | ✅ Devices > AI policy, role page and two confirmation pages | ✅ | ✅ | [Publish, assign and check delivery](AI-POLICY.md) |
| prune | ✅ Maintenance preview/confirm | ✅ status/preview/apply | ✅ HTTP / break-glass | Shares the policy in seconds, evaluation time, revision, and exact counts for 10 tables. Typed destructive confirmation, protected-newest evidence, idempotency, and atomic delete/ledger/receipt/audit are delivered |
| restore drill | ✅ Maintenance preview/confirm/operation detail | ✅ preview/enqueue/list/detail | ✅ HTTP / break-glass | Fixes the standalone backup identity and SHA-256; durable async worker and startup fence. It runs the production schema migration and the SQLite quick check on a private copy, writes the completion stamp only on success, and never replaces the live DB |
| Changes read | ✅ | ✅ safe projection | ✅ `report changes` HTTP | Transition and endpoint-delta semantics are kept apart. Hub clock window, bounded paging, retention/malformed coverage, and raw-evidence redaction are delivered; bare `report` keeps the legacy daily preview |
| Ticket usage | ✅ filter/table/CSV | ✅ safe projection | ✅ `tickets` HTTP text/JSON/CSV | Fixed receive-time snapshot, provider drill-down, cost and string bounds, and coverage/disclosure are delivered. Executable leading text in CSV is neutralized |
| Independent verifier register / revoke | ✅ Tenant administration > Verifiers list / detail / register and revoke confirmation pages | ✅ preview/apply/list/detail/revoke-preview/revoke | ✅ `verifier list/show/register/revoke` HTTP / break-glass | The six canonical routes use the shared write contract (exact capability, read-only preview, `preview_digest`, typed confirmation, revision CAS, `Idempotency-Key`, state + receipt + audit in the same transaction, one-time secret) |
| Assignment (name a verifier to check one job) | ✅ `/jobs/{id}` panel + confirmation page | ✅ assignment-preview/assignments | ✅ `verifier assign` HTTP / break-glass | `operate`. The same failure domain is blocked at preview with `409 VERIFICATION_ASSIGNMENT_DOMAIN_CONFLICT`, instead of waiting for the evidence write to get 403. "Done" means the evidence exists (same job + verifier and `received_at >= assigned_at`); there is no claim / lease / state field. The verifier plane only gets the jobs assigned to it, so a stolen verifier bearer cannot see the jobs of the whole fleet |
| Cross-failure-domain evidence and the stable promotion gate | ✅ job evidence section + deployment / update review | ✅ job evidence v6 + deployment preview v6 + updates v5 | ✅ `job evidence` and deployment review | Job terminal state still uses only executor evidence, to avoid a deadlock where assignment can only happen after the terminal state. Stable promotion requires every effective successful canary job to have a complete three-rule report from an active `fleet_peer_agent`, and the structured version of `current_release` to equal the exact canary version. The Hub computes the eleven gate states and the exact next step, and Web / JSON / CLI show them the same way. The Hub does not parse stdout to guess the version |

### Software assignment compliance

Use `{"kind":"software_assignment"}` without parameters in `rules[]` or pass `--software-assignment` to `compliance publish`. The Hub uses the per-device installation report (schema 3). For each resource the highest revision in the machine and channel scopes wins, with machine scope winning ties. Ignore `unassigned` rows. A device that has never checked in returns `never_reported`.

| First applicable condition | Outcome | Finding | `observed` |
|---|---|---|---|
| Any `removal_pending`, `assigned_newer`, `assigned_older`, `incomparable` or `absent` | `fail` | `software_differs` | Failing items |
| Any `observed_no_version`, `unobserved` or `unreported` | `unmeasured` | `software_unmeasured` | Unmeasured items |
| At least one assigned item and all are `matches`, `assigned_no_version` or `removed` | `pass` | `software_matches` | Assigned items |
| No assigned items | `unmeasured` | `software_unassigned` | Omitted |

This rule affects the device verdict only. It never withholds jobs, contributes to the grace period or appears in `compliance_hold.unmet`. Use at least one of `checkin_max_age`, `agent_version`, `settings_applied`, `disk_free_min_percent` or `jobs_enabled` with `block_jobs`.

### AI policy compliance

Add either or both rules to `rules[]` without parameters, or use the corresponding flags with `clawctl-hub compliance publish`.

| Rule | Flag | What the Hub checks |
|---|---|---|
| `{"kind":"ai_policy_delivered"}` | `--ai-policy-delivered` | The device holds the AI policy issued for its role. A `delivered` receipt passes even if the helper reports a problem. A `rejected` receipt fails. |
| `{"kind":"ai_policy_in_effect"}` | `--ai-policy-in-effect` | The device holds the policy, the helper applied it and the managed files match. The rule fails if the device rejects the policy, the helper is missing, **Applied** is `rejected`, `disabled`, `expired` or `problem`, or **Checked** is `problem`. |

A device that has never checked in returns `never_reported`. Both rules return `unmeasured` when AI policy evidence is unavailable. **AI policy delivered** treats **Delivered** = `none` as unassigned. **AI policy in effect** checks for an empty effective role first, including while revocation is pending. Either case returns `ai_role_unassigned`. Both rules are unmeasured when **Delivered** is `agent_update_required` or `monitor_only`. The second rule is also unmeasured when **Applied** is `monitor_only`.

Until the Hub issues a policy for the current role and execution mode, a pending receipt gives `ai_policy_unissued`. After issue, `ai_policy_pending` is unmeasured until the [reporting deadline](AI-POLICY.md#compliance) and fails at that deadline. Its `observed` value is whole seconds since issue. Both rules affect the verdict only. They never withhold jobs, change the `block_jobs` grace period or appear in `compliance_hold.unmet`.

## 4. API or CLI

Normal runtime always prefers the structured API. The official CLI has only three roles: contract smoke, diagnostics, and
break-glass. If the CLI is only a wrapper around the same REST API, its passing only proves that another client
can follow the contract. It **does not count as a second piece of deployment success evidence**.

For an app update, the evidence chain is always:

1. The operator API accepts the request and fixes the targets and digest.
2. The only executor reports receipt / stage / activate / exit.
3. An actual-state verifier outside the executor reads the installed version, service, process, and probe on its own
   (from the endpoint when the Controller runs the work; from the Controller when the agent runs it).
4. The Hub gives a verdict only after it links the two pieces of evidence by operation / attempt / target.
5. It marks stable only if the observation window still agrees.

Steps 3 and 4 are both connected now. The three `verifiers` kinds map to three failure domains, and writes use
`verifiers.failure_domain <> jobs.machine_id` for structural isolation, so the same device can never be both the
executor and the verifier. The `fleet_peer_agent` on agent-03 has produced three-rule reports through a separate path. For each
canary target, stable promotion requires a complete report and the exact release version; a missing or wrong version fails closed.
The condition of `Store.MarkSucceededIfVerified` is still "one row of trusted executor evidence, zero failures", because verifier assignment is delivered only after
the job reaches a terminal state. Putting the independent gate into completion would create a deadlock.

When AWX/AAP is connected, runtime uses the official REST API. Inventory, template, credential, and workflow
configuration use the official Ansible collection / configuration-as-code. The `awx` CLI is a client generated from the same API,
so it stays for contract smoke and is never passed off as an independent observer.

## 5. Definition of Done for each new operator operation

- The stable JSON contract and the domain service share one set of validation.
- The UI has a discoverable entry point, impact preview, permissions, and the confirmation it needs. Until a failure domain is chosen, add no navigation entry,
  and show existing facts only on pages that already exist (the job evidence page).
- The CLI normal mode really calls the HTTP API, and keeps break-glass behind an explicit option.
- Success, domain rejection, replay, and conflict can all be looked up by idempotency / digest / correlation.
- The audit has a structured source kind, stable Tailscale user/node ID, the exact authorized
  capability, auth method/decision, and a separately stored transport provenance.
- API, UI, and CLI parity. `TestEveryOperatorOperationHasAConsoleRouteAndACLICommand` (`cmd/clawctl-hub/capability_parity_test.go`) holds one row for every operator JSON route: the console route that does the same thing, the `clawctl-hub` command that sends it, and, where a plane is missing, a `gap` that says why. A new operator route without a row fails the test. Each command line is run in process against a fixture Hub and must actually send the route it claims.
- **The same business operation requires the same capability on every plane.** The route manifest records only "which permission this route needs", not "which business operation this route is". The parity table supplies the missing link: for each operator JSON route it names the console routes of the same operation, and the test fails when they need a different permission. Per-route tests copied from the code cannot catch this: `5afb64b` opened the JSON route as operate and `729db66` opened the Web route as admin, and the per-route tests on both sides passed. Workflow rules such as `TestSettingWritesCostAdminOnEveryPlane` and `TestComplianceWritesCostAdminOnEveryPlane` still pin the exact capability.
- Executor evidence and verifier evidence from another failure domain carry separate role/source labels; two clients are not treated as two pairs of eyes.
- Unknown, a broken data source, and "really zero" are different states in the API and on screen.

`POST /machines/{id}/keyed-installer` is an Admin-only browser endpoint with the
locked security profile. It accepts `token` and the bundle key `arch` (`amd64` or
`arm64` for Linux, `darwin-amd64` or `darwin-arm64` for macOS) in a form body and
returns a non-cacheable bootstrap archive containing the Hub URL and a one-time
enrollment token beside the platform's installer, without redeeming it. Invalid, used, expired,
revoked, or mismatched tickets return the same generic 404 response.

### Local account security (operator View, every role)

All six routes require a local session principal; Tailscale principals receive 404. They need only View, so every role (admin, operator, viewer) can change its own password, authenticator and recovery codes and finish forced enrollment; each acts on the signed-in account alone. POSTs use the operator cross-origin protection and an IP limiter. Responses are no-store.

| Method | Route | Behavior |
|---|---|---|
| GET | `/account/security` | MFA status and password-change form; starts required enrollment automatically. |
| POST | `/account/security/totp/begin` | Pending secret, escaped otpauth URI and the URI as an inline SVG QR code; refuses replacement of enabled MFA. |
| POST | `/account/security/totp/confirm` | Confirms code, enables MFA, shows ten recovery codes once. |
| POST | `/account/security/totp/disable` | Refused with HTTP 400 while MFA enforcement is on; otherwise requires current password plus valid second factor. |
| POST | `/account/security/password` | Requires current password; changes password and revokes other sessions. |
| POST | `/account/security/recovery-codes/regenerate` | Requires current password and unused authenticator code; replaces all ten codes and shows them once with `Cache-Control: no-store`. Recovery codes are not accepted; failures count toward lockout; audit excludes codes. Host alternative: `regenerate-recovery-codes --db PATH --username U` (stop Hub first). |

MFA enforcement defaults on in `local` / `both`; local sessions without MFA redirect from operator HTML routes to `/account/security`, and other operator routes return 403 `MFA_ENROLLMENT_REQUIRED`. Enrollment and logout remain accessible. Explicit `CLAWCTL_REQUIRE_MFA=0` / `false` / `off` opts out with startup and UI warnings; invalid values refuse startup. Tailscale principals are unaffected.

## Admin users

`GET /account/users` lists username, email, role, disabled state, MFA enrollment
and creation time. `POST /account/users/create` (with a required `role` of
`admin`, `operator` or `viewer`), `/role`, `/disable`, `/enable`, `/email`,
and `/rename` require active local admin sessions and password/TOTP re-auth.
`/role` refuses your own account and keeps the admin role on the last active
admin. These seven operator HTML routes use CSRF protection, bounded bodies, IP limiting,
no-store responses and the standard forced MFA boundary. Tailscale principals
receive 404. See [operator authentication](OPERATOR-AUTH.md#multiple-admin-accounts).

## Embedded script jobs (phase 1)

`GET /v1/operator/script-catalog` requires `view` and returns an object with an `items` array. `POST /v1/operator/script-runs/preview`
and `POST /v1/operator/script-runs` require `operate` for read scripts; write entries
require `admin`. Bodies contain `script_id`, bare 64-hex `script_sha256`,
closed `args`, `targets` (1–50 explicit machine IDs), `reason`, and optional
`timeout_seconds`. Apply also requires the matching `preview_digest` and
`Idempotency-Key`. Targets must report `script_v1`, Linux and enabled execution,
with no active job. All target validation, job creation, receipt and audit are atomic.
Phase 1 uses explicit IDs; selectors can be resolved with the existing machine list.

The baseline entry is `fleet-probe-v1`: uptime, three load averages, root disk use percent,
and failed systemd unit count (`null` when unavailable). It exposes no host identity.
The embedded catalog is shared at build time; agents independently verify exact bytes,
validate arguments, refuse root execution, and use JSON stdin, a private working directory,
minimal environment and process-group timeout. Each stream is capped at 64 KiB and
redacted; SHA-256 covers the full original stream before redaction. Job verification
evidence contains capped stdout/stderr plus a `script_v1_metadata` record with duration,
exit code, timeout, truncation flags and full-stream hashes. Audit contains identities,
argument/output digests and status, never raw output. Catalog scripts are trusted reviewed
code; phase 1 does not introduce an OS filesystem sandbox or arbitrary command input.

Script preview/apply, schedule upsert/set-enabled preview/apply, and schedule
run-now share a process-local token bucket: 30 requests/minute per
verified authenticated subject (burst 30), plus 300 requests/minute globally (burst 300).
Changing node, source address, forwarded headers, action, or idempotency key does not
reset a subject's allowance. Admission runs before decoding or auditing and includes
apply replays and rejected requests. Exhaustion returns HTTP 429 with the existing
JSON `RATE_LIMITED` error, `Cache-Control: no-store`, and `Retry-After: 2`; it does not
write an audit row. Buckets reset on Hub restart and are not shared across processes.
Each admitted preview/apply request records one bounded audit row: script/hash and args
digest, counts and digests of the full ordered target/job lists. Apply receipts retain
all job IDs; completion audit remains per job. Job fanout, receipt, and request audit
still commit atomically.

### Catalog schedules

`GET /v1/operator/schedules` returns `{"items":[...]}` (an empty list is
`{"items":[]}`); `GET /v1/operator/schedules/{id}` returns a schedule object.
Both require view.
`POST /v1/operator/schedules/{operation}/{phase}` uses operations `upsert` and
`set-enabled`, phases `preview` and `apply`. Apply requires `preview_digest`,
`Idempotency-Key`, and `expected_revision` (zero for creation). The request includes
`reason`; upsert includes `name`, `script_id`, `script_sha256`, `args`, explicit
`targets`, `cron`, and `enabled`. `catch_up` must be false.
Preview and apply return a `ScheduleResult` object with `schedule`,
`preview_digest`, `replayed`, and `upcoming_runs`: the next five run times in UTC,
computed in the schedule's `tz`, starting at `schedule.next_run_at`. A disabled
schedule returns `[]`. A replayed apply returns the runs recorded with the receipt.
`POST /v1/operator/schedule-jobs/{id}/cancel` requires admin (or an allowlisted
`operator-admin` service token), `Idempotency-Key`, and `{"reason":"..."}`. It
cancels one scheduled job only while it is `not_started` and has never been
claimed (no lease); the job becomes `rejected` with an audit row
(`schedule-job-cancel`). It returns `{"job_id","schedule_id","machine_id","state","replayed"}`;
an unknown job is `404 SCHEDULE_JOB_NOT_FOUND`, a claimed or finished job is
`412 PRECONDITION_FAILED`, and the same key with another reason is
`409 IDEMPOTENCY_CONFLICT`. Every scheduled job also has a claim deadline: one
cron interval of its schedule plus a two-minute grace after creation. The
scheduler rejects an unclaimed `not_started` job past that deadline on its next
tick, with a `schedule-job-cancel` audit row whose reason is
`claim_deadline_expired`, so it blocks at most the slot right after its own.
Manual cancel stays available for doing that sooner.
`POST /v1/operator/schedules/{id}/run-now` requires `Idempotency-Key`, accepts `{}`,
and returns `{"job_ids":[...],"replayed":false}` (an empty array when no jobs are enqueued). Replays return the saved job IDs,
`replayed:true`, and `Idempotency-Replayed: true`, without enqueueing. Manual
receipts are separate from cron slots. Missed cron runs record `skipped_late` or
`skipped_restart`; one receipt marks the first missed slot and its bounded audit
describes the discarded interval. Mutations require operate
for read catalog scripts and admin for write catalog scripts. Jobs expose
`schedule_name` for supervision grouping. Numeric five-field cron uses UTC,
including lists, ranges, and steps; consecutive occurrences must be at least
five minutes apart. Results and read responses use `Cache-Control: no-store`.

The Schedules Web surface adds seven HTML operator routes. `GET /tenant/schedules`
and `GET /tenant/schedules/{id}` require view. `GET /tenant/schedules/new`,
`GET /tenant/schedules/{id}/edit`, `POST /tenant/schedules/preview`,
`POST /tenant/schedules/apply`, and `POST /tenant/schedules/{id}/run-now` require
operate. Mutations share the catalog script permission checks above, including
admin for write catalog scripts, and the preview/apply and run-now contracts.

`clawctl-hub schedules` covers the same five operations over HTTP: list, show,
save (upsert), enable/disable (set-enabled) and run-now. Every mutation needs a
reason, previews first, and applies only with `--confirm-name` equal to the
schedule's name. A failed apply or run prints the idempotency key, expected
revision and preview digest for an exact retry, which the Hub replays instead
of applying twice. The script hash comes from the local catalog, as in the
console.

The catalog also exposes `bat-sweep-report-v1`: bounded connector-host arrays,
required connector tree digest, optional excerpts (default false), admin approval
(write-equivalent catalog mode), fixed mapping file, agent user, Python 3, 600-second
maximum/default timeout and 64 KiB output. Existing script/schedule preview and
apply APIs are reused; see [BAT pilot](runbooks/BAT-SWEEP-PILOT.md).

The human View page `GET /checks`, linked from Reports and machine detail,
shows at most 25 machines per cursor page and the latest attempt for each of
these three report scripts. Machine detail uses the same allowlisted projection.
Badges distinguish no issues found, attention, urgent attention, failure, and no
result. The report status is independent of the script process exit status.
Only reviewed numeric/boolean metrics, validated BAT versions, fixed summaries
and sentences mapped from typed reasons enter HTML; raw output, findings data,
peer identities and account identifiers are excluded. Missing measurements stay
unknown. Times are normalized UTC. Old network reports lack `online_peer_count`,
`listen_baseline_available`, and `listen_ports_changed`; these remain unknown
rather than being inferred. New report bytes and example hashes include these
additive metrics.

With Operate access, the Checks selector lists devices that allow execution
and have not retired. Without a `target`, it selects the first available device.
`GET /checks?target=<id>` selects the linked device if available. Otherwise
Checks shows a notice and requires an explicit choice before preview. If no
devices are available, Checks hides the setup form.

`POST /checks/schedules/preview` requires Operate access and rechecks the
selected `target`. If the device is unavailable, the Hub returns HTTP 400
with a link back to Checks and records one rejected form in the audit log.
Otherwise the Hub previews all five examples through the existing schedule
upsert contract.
The preview shows the target name and first eight ID characters above the
save controls. Each request includes the check name and “saved disabled”
in the page language as its reason before the preview digest is calculated.
It shares schedule admission, authorization and audit behavior. Each confirmation
posts to the existing `/tenant/schedules/apply`, preserving revision, digest,
idempotency, MFA and CSRF checks. Every helper body has `enabled:false`,
`catch_up:false`, and UTC; no helper request enables a schedule. Confirmation is
per schedule, so partial setup is possible and existing names are never overwritten.
Example profiles and expected peers must be edited in Schedules before enabling.
Both new HTML routes are service-token ineligible and responses are no-store.

Three read-only entries support the OpenClaw retirement Phase 0 comparison.
All run as a non-root agent user on Linux, use isolated system Python 3 with
JSON stdin, have closed argument schemas and at most 64 KiB of redacted output.
They emit one JSON line with `schema_version:1`, `status` (`ok`, `warn`, `urgent`,
or `error`), `summary`, `metrics`, and typed `findings[].reason`. Missing CLIs,
configuration, malformed responses, and CLI timeouts produce structured errors
with process exit 0; consumers must inspect `status` rather than treating a
successful script process as a healthy observation. No raw CLI diagnostics,
tokens, OCIDs, account emails, remote writes, downloads, or installs appear in
their evidence. The existing runner still enforces the overall timeout and
hashes the original streams. Agents and Hub preserve the validated network
`metrics.listen_digest` through redaction so it can be reused as a baseline.

| Entry | Arguments and behavior | Timeout (default / maximum) |
| --- | --- | --- |
| `oci-cost-report-v1` | Required `profile` matching `^[a-z0-9-]{1,32}$`; optional numeric `warn_usd` (0) and `urgent_usd` (5), each 0–1,000,000 with urgent ≥ warn. MONTHLY COST query from the first of this month at 00:00 UTC through tomorrow at 00:00 UTC. Decimal USD amounts sum before strict `>` threshold comparisons. Metrics: `mtd_usd`, `currency`, `running_instances`, `period_start`, `period_end`. | 300 / 600 seconds |
| `network-watch-v1` | Optional `expected_peers` (≤32 hostnames), `resolve` (≤8 names; defaults `github.com`, `cloudflare.com`), `baseline_listen_digest` (64 lowercase hex), `baseline_listen_ports` (≤256 decimal port strings, 1–65535), and `mode` (`watch`, default, or `daily`). Checks Tailscale state/health, peer count, offline/missing expected peers, active DERP-only peers, default routes, DNS, system `cloudflared.service` active state, and external TCP listening ports. | 180 / 300 seconds |
| `bat-release-check-v1` | Empty args. Reads the updater's user systemd unit `BAT_INSTALL_DIR`, then its `VERSION` file or versioned symlink target, matching `bat-server-auto-update`. Uses anonymous HTTPS to the fixed public GitHub `tony1223/better-agent-terminal/releases/latest` endpoint. Numeric version comparison rejects drafts/prereleases. Metrics: `installed_version`, `latest_stable`, `newer_available`, `published_at`. HTTP 403/429 returns warn with `github_rate_limited_or_forbidden` and null release fields. | 60 / 120 seconds |

OCI lookup first uses the runner's fixed `/usr/bin:/bin` PATH, then the reviewed
`$HOME/.local/bin/oci` fallback (the observed pilot installation); jobs cannot
supply executable paths. The script inspects only section headers in
`~/.oci/config`. OCI CLI alone handles authentication and key access. A read-only
IAM availability-domain query obtains the selected profile's root compartment
internally, without exposing it. Instance count includes root and up to 32
accessible active child compartments **in the profile's configured region**;
it is not a cross-region inventory. Queries paginate, and limits or failures
produce an error rather than silently reporting a partial count/cost. Reasons
include `oci_cli_missing`, `profile_missing`, `oci_auth_failed`, and
`oci_permission_denied`. Profile failures must be triaged from typed reasons;
never paste OCI stderr or inspect key files. Successful empty OCI list responses
can have no stdout; these mean zero child compartments or zero running instances.

Network output contains counts and typed findings, never peer identities,
addresses, DNS answers, systemd diagnostics, or listener process details.
`listen_digest` is SHA-256 of numerically sorted unique external TCP ports,
each followed by LF (empty set hashes empty bytes). IPv4/IPv6 duplicates collapse;
loopback listeners are excluded. A changed digest raises `listen_ports_changed`.
Optional `baseline_listen_ports` must hash to the supplied digest; then metrics
include `added_ports` and `removed_ports` as integer arrays. A digest alone
cannot reveal a diff: `listen_diff_unavailable` reports that limitation.
No baseline state is written. Compare full Tailscale DNS names or hostnames via
`expected_peers`; only online, active peers with a relay and no direct/peer-relay
address count as DERP-only, avoiding false alarms for idle peers.

The reviewed OpenClaw entrypoints `run_network_watch_cron.py` and
`run_security_study_daily.py` also invoke credentialed router/Deco, WAN speed/event,
Cloudflare analytics, and historical correlation collectors. Those broader
checks need separately reviewed inputs before retirement; the new script
never imports or executes workspace code or reads those secret files.
`metrics.coverage_gaps` lists these four categories, and `mode:"daily"` always
raises `security_coverage_incomplete`. This is an explicit comparison gate;
these entries alone do not establish full OpenClaw anomaly parity.

[Disabled schedule examples](runbooks/retirement-phase0-schedules.example.json)
provide five independent upsert request bodies in one JSON array. Each ships
with `enabled:false`, `catch_up:false`, and a placeholder pilot target.
Replace the target, sample OCI profiles, and expected peer list before previewing;
submit each body
through the existing schedule upsert preview/apply contract. No live schedules
are created by the examples or tests. UTC cron values are `15 9 * * *` and
`20 9 * * *` for sample-oci-a/sample-oci-b, `17 */6 * * *` for network watch,
`45 3 * * *` for the daily security variant, and `0 10 * * *` for BAT.
UTC remains fixed across daylight-saving changes. BAT can later use up to
50 explicit machine targets under the existing API limit.

Before retiring any OpenClaw job, compare seven days of manually authorized
parallel observations: each OCI amount must differ by less than $0.01, BAT
stable/update decisions must agree, and every watcher anomaly must be covered.
Resolve profile errors and the network coverage gaps first. Enabling schedules
and performing this seven-day acceptance are separate operator actions.

## Read-only supervision

`GET /v1/operator/jobs-summary`, `GET /v1/operator/approvals-summary`, and
`GET /v1/operator/hub-status` require only `view`, return no-store JSON
(`schema_version=1`), and never enqueue work or write audit/approval records.

**Example usage for `GET /v1/operator/hub-status`:**
```bash
# Retrieve basic hub health, uptime, and version facts
curl -X GET "https://hub.example.com/v1/operator/hub-status" \
     -H "Authorization: Bearer <operator_token>"
```
The matching MCP tools are `jobs_summary`, `approvals_summary`, and `hub_status`.

A process-owned supervision service caches successful redacted DTOs for 30s;
`cached_at` is the computation completion timestamp, retained on cache hits so
clients can determine age. Keys use normalized filters; machine-scoped job
requests normalize `per_machine=true`. The bounded cache holds at most 32
entries and coalesces identical concurrent misses. All three routes share a
maximum of two computations; misses wait at most 100ms, then return HTTP 429
`SUPERVISION_BUSY`. Every admitted read, including cache hits, uses a shared
per-authenticated-subject token bucket (burst 10, refill 30/minute); exhausted
budgets return 429 `SUPERVISION_RATE_LIMITED`. Both responses include
`Retry-After: 2`. Identity comes only from the verified context principal's
stable subject, never forwarded headers, source IP, node, or session ID.
Limiter state is capped at 1,024 subjects; at capacity, new subjects are denied
until idle budgets can be reclaimed. Errors and canceled reads are not cached.

Jobs accept `kind`, `machine_id`, `window=24h|7d` (omit for both), and
`per_machine=true|false`. Groups use executor `spec.kind` (resource kind if
absent), plus `spec.script_id` when present; a machine filter also splits by
machine. This branch has no persisted scheduler: cadence and `missed_daily`
are null with a reason. Counts use the creation-time cohort, with inclusive
window starts and no future-created jobs. `lease_expired` maps to `timed_out`;
nonterminal states map to `pending`; manual intervention and unknown states
remain explicit. Duration is creation-to-terminal seconds, including queue wait,
using nearest-rank p50/p95. Last success is the newest successful terminal time
in the scanned cohort, including successes older than seven days.

Hub flags compare unsuccessful terminal runs (failed/rejected/timed-out/manual
intervention) to all terminal runs in 24h, strictly above 10%; latency compares
24h p95 to twice the inclusive seven-day p95. No samples/baseline means null.
The daily missed threshold is strictly above 26h when cadence becomes known.
Reads cap history at 10,000 rows and groups at 200, using existing creation-time
indexes before parsing bounded specs. `truncated` means counts are partial,
last-success evidence may be incomplete, and job threshold flags are null.
The kind filter applies within the bounded cohort (machine filtering precedes
the cap); it cannot claim a complete history for sparse kinds when truncated.

Approvals accept only `window=24h|7d`. A successful canonical preview-gated
audit mutation with a nonempty idempotency key and request digest counts as
`applied`; replay/transport markers, uncorrelated legacy rows, and session or
assigned-user operations are excluded. This observes the existing preview/apply
confirmation contract, not a separately persisted human approval. Successful
previews are pure reads and have no persisted creation event or pending record.
Consequently created/expired/abandoned counts, preview-to-apply percentiles,
oldest pending age and the >4h flag are null with an explicit reason. Failed
applies are not classified as human denials. The newest 10,000 audit rows in the
seven-day window bound the read; `truncated` marks partial applied counts.

Status includes process version/uptime, local DB/WAL byte sizes, the latest
completed persisted restore-drill result/time, and the latest backup evidence
referenced by a restore-drill operation (not a claim that newer backups do not
exist). It omits backup filenames, paths, raw errors, credentials and tokens.
Litestream sync telemetry is not recorded locally: its timestamp is null with
a reason. Active means non-retired registry machines; reporting means a Hub
check-in received within ten minutes; stale includes machines never reporting.
Read times describe evaluation, not a cross-table atomic snapshot.

### Scoped service principals

`GET /account/service-tokens` lists metadata; POST `/account/service-tokens/create` and `/revoke` require a human admin session, enrolled MFA, current password and authenticator code. Creation shows the plaintext once; listing never includes a secret or hash. Only SHA-256 is stored. Expiry is required and limited to 90 days.

Bearer `cst_` tokens authorize only `/v1/operator/*` JSON routes using the route capability map, required nonempty exact method/route-pattern allowlist, and optional source CIDRs against the configured client-IP resolver. Scopes are `view`, `operate`, and `operator-admin`. Explicitly eligible read-only view routes and the two read-script routes below accept service tokens. `operator-admin` additionally permits the routine administration routes below; other preview/apply and admin routes deny. Revocation is checked on every request. Audit principal is `service:<name>`. Browser CSRF and human session paths retain their existing checks.


The `hermes-default` preset includes jobs, approvals and Hub status reads,
read-only script runs, machine list, machine lifecycle, channel, assigned user,
actions and data reads, enrollment report and limit, profile report, and schedule
list and detail reads. Schedule changes still require `operator-admin`.
On startup, non-revoked tokens with exactly the previous Hermes route set
are upgraded once, regardless of route order, with an audit entry. Custom
allowlists, secrets, scopes and expiry dates are preserved. Machine detail
remains human-only because it includes evidence text that is not secret-redacted.
Enrollment-token reveal, machine evidence and timeline routes remain human-only.


### Service tokens and ad hoc catalog scripts

Hermes service tokens with `operate` scope may allowlist the read-script routes
`POST /v1/operator/script-runs/preview` (`script_run_preview`) and
`POST /v1/operator/script-runs` (`script_run_apply`). The manifest uses
`serviceEligibleReadScriptsOnly`; view-scope tokens cannot include these routes.
Both handler and store re-check the current embedded catalog on every preview
and apply, before digest validation or idempotency replay. The script must exist
with mode `read`. Unknown scripts and every other mode return 403
`SERVICE_TOKEN_READ_SCRIPTS_ONLY` with a denial audit row. Write scripts,
including the admin-approved write-equivalent `bat-sweep-report-v1`, remain
human admin only. A human write preview cannot authorize a token apply, and a
token preview cannot authorize an apply after the script becomes write-class.
The catalog includes read-class `fleet-probe-v1` and write-class
`bat-sweep-report-v1`.

Script request rate limits still apply to service tokens, shared across preview
and apply by stable `service:<name>` subject. Success and denial audits retain
that service identity. Existing bounded rate-limit denial auditing still applies.

Schedule list/get accepts explicitly allowlisted `view`, `operate`, and
`operator-admin` tokens. Schedule upsert and set-enabled preview/apply
(`POST /v1/operator/schedules/{operation}/{phase}`), and run-now
(`POST /v1/operator/schedules/{id}/run-now`), and scheduled-job cancel
(`POST /v1/operator/schedule-jobs/{id}/cancel`) accept explicitly allowlisted
`operator-admin` tokens. `view` and `operate` tokens cannot manage schedules.
Catalog approval, revision, preview digest, idempotency and rate-limit checks
still apply to delegated actions.
A valid token (scope, expiry, revocation and source CIDR all pass) calling an
eligible route that is not in its allowlist gets 403 `ROUTE_NOT_ALLOWLISTED`
and does not consume the failed-attempt rate-limit budget. Unknown, revoked or
expired tokens and source-CIDR mismatches keep the generic 401 `UNAUTHENTICATED`.
GET self remains service-token-only. POST rotate is retained as a compatibility route but all service-token scopes are forbidden from using it.

### Service token self and rotation

| Method | Route | Authentication | Response |
| --- | --- | --- | --- |
| GET | `/v1/operator/service-tokens/self` | Current service token only, CIDRs enforced | `id/name/scope/expires_at/max_expiry/allowlist` (null max means unlimited) |
| POST | `/v1/operator/service-tokens/rotate` | Forbidden for all service scopes | 403 `SERVICE_TOKEN_ACTION_FORBIDDEN` |

GET self needs no allowlist entry. POST rotate is a compatibility route and
returns 403 `SERVICE_TOKEN_ACTION_FORBIDDEN` for every service-token scope.
Humans create replacement credentials through the MFA-protected account page.

`operator-admin` adds explicitly allowlisted enrollment-ticket create
preview/apply, schedule list/get/upsert/set-enabled/run-now, profile assignment
preview/apply, and deployment create/continue/retry preview/apply. It includes
eligible view/read-script access. Lower scopes receive 403
`SERVICE_TOKEN_SCOPE_REQUIRED` for these admin routes. All scopes are forbidden
from deleting machines/tenants, changing MFA/authentication, managing users, and
minting/rotating service tokens (`SERVICE_TOKEN_ACTION_FORBIDDEN`). Unclassified
routes remain human-only. Preview, revision, approval and idempotency checks still apply.

Local human admin sessions use the default 12-hour routine MFA window
(`CLAWCTL_ADMIN_MFA_WINDOW`); dangerous actions use five minutes or the account
handler's stronger per-action checks. JSON actions outside the window return
403 `MFA_STEP_UP_REQUIRED`. See [Operator auth](OPERATOR-AUTH.md) for the dangerous
action list and shared 500-character Unicode audit reason rules. Fleet-specific
configuration belongs in the Private overlay.


## Phase 2 disk foundation (P2-01)

`ops_policies` stores immutable canonical disk policy revisions and SHA-256
identities. `GET /v1/operator/disk-ops/policies` returns up to 500 revision rows;
`GET /v1/operator/disk-ops/policies/{id}` returns the latest revision. Both
require human view and remain token-ineligible because policies include additive
protect paths. Built-in credentials/backups, generated images, active models,
user data and all repository roots are always protected.

Human admin `POST /v1/operator/disk-ops/policies/preview` accepts `id`, typed
`body`, `expected_revision` (0 for create), and `reason`. It returns normalized
policy, preview digest, revision, 30-minute `expires_at`, and warnings.
`POST /v1/operator/disk-ops/policies` requires the same request plus the preview's
`preview_digest`, `expires_at`, and `Idempotency-Key`. Fresh/replay responses
are 201/200. Authorization precedes replay. Revision replacement, revocation of
pending/approved ledger entries and rejection of queued consumed jobs, receipt
and audit commit atomically. Audit stores
digests, never policy paths. Disk changes default to off. Handoff, policy apply,
approval writes and cleanup admission return HTTP 412 (`DISK_WRITES_DISABLED`,
detail `Disk changes are off on this Hub.`) when off; `--disk-ops-v2-writes`
turns them on. Policy and approval previews and ownership rollback remain available.

MCP tools: `disk_policy_list`, `disk_policy_get`, `disk_policy_upsert_preview`,
`disk_policy_upsert_apply`; they share the operator service and strict HTTP client.
`GET /v1/operator/disk-ops/approvals` is the minimal view read (up to 500 rows),
with no paths/secrets; exact view-token allowlists may admit it. `approvals_summary`
adds `disk_ops` counts by state and oldest pending age across the complete ledger.
Expired pending/approved entries are projected as expired without authorizing work.

Approvals bind human actor, machine, operation, immutable policy revision/digest,
item/manifest digest and a 30-minute deadline. Trusted store entry points require
verified human admin authority; service tokens and optional agents cannot approve. A private
transaction helper consumes once together with job creation, receipt and audit;
retries return the same job receipt after authorization. Approval decisions have human-admin preview/apply pages and JSON routes.
Disk execution adapters are delivered separately. Future adapters must validate fresh
filesystem facts and dispatch admission; generic script routes grant no new writes.

Policy v1 defaults: user tmp 10 days, /var/tmp 14 days, Docker dangling/build cache
168 hours, journald 500 MiB, cargo 30 days, uv lock-aware native prune, npm verify
only, native holder-aware cache GC; thresholds warn 85%, critical 93%, deep report
strictly >80%; fixed quarantine TTL 7 days; scan maxima 500 items/200,000 entries/600s.
Unknown fields and unsafe bounds are rejected. Protection overrides approval.
Linux non-root agents advertise `disk_ops_v2` foundation support at check-in;
Hub reads only the exact latest receipt, never infers support from `script_v1`.
This capability alone does not provide a root helper or executable disk adapter.

Execution enablement requires reviewed adapters and a deployment-configured
canary. Deep operations must respect deployment-configured freeze windows;
planners and dispatch grants belong to later disk milestones.
Existing cleaner bytes, timers and fleet-disk-clean/v1 summaries are unchanged.


### Human-first disk administration

The Hub UI is complete without MCP, AI agents or chat notifications. Tenant
navigation includes **Disk policies** and **Approvals**. Human admin
`GET /tenant/disk-policies` and `GET /tenant/disk-policies/{id}` show immutable
revision history, canonical JSON/digest, safe-default creation and typed editing.
`?revision=N` selects a historical revision for inspection. Historical revisions
are read-only; changes start from the latest revision.

`POST /tenant/disk-policies/preview` displays a before/after diff and expiring
binding. `POST /tenant/disk-policies/apply` uses the same `DiskPolicyUpsert`
service as JSON/MCP. Local-account applies require the current password and an
enrolled authenticator code (unless MFA enforcement is explicitly disabled in
configuration). Tailscale applies reauthorize the human admin at the request
boundary and require typed ID confirmation; Tailscale provides no fresh MFA.
Credentials are never included in preview fields, receipts, audit details or errors.

Human view `GET /tenant/approvals` filters by `state`, `machine_id`, and `operation`
with pending/approved/rejected/expired/consumed states. Only admins see decision
buttons. `POST /tenant/approvals/preview` binds approve/reject to the current
pending record, original deadline, policy revision/digest, item digest, actor and
reason. `POST /tenant/approvals/apply` requires that binding, typed approval ID,
reauthentication and idempotency. A decision creates no execution job.
The canonical `DiskOpsApprovalDecision` service also backs human-admin JSON
`POST /v1/operator/disk-ops/approvals/{id}/decision/preview` and
`POST /v1/operator/disk-ops/approvals/{id}/decision`, plus optional MCP tools
`disk_approval_decision_preview` and `disk_approval_decision_apply`.
`disk_approval_list` and the JSON ledger read support the same filters.
All new mutations remain service-token-ineligible; disk writes default off.

Server-rendered forms use the existing operator CrossOriginProtection, pinned
Host and locked CSP. No new inline scripts are introduced. Public defaults are
generic; canaries, freeze windows and integration destinations come from deployment
configuration. Fixture screenshots and HTML are generated with
`ops/screenshots/phase2-disk.sh` into `docs/screenshots/phase2/p2-01/`.


Disk JSON policy and approval-decision applies accept boundary-verified human
Tailscale admins or local admins with a current session MFA proof. Authorization
precedes idempotency lookup, including retries. Expired sessions use the Hub UI
step-up flow. Previews remain available to authorized human admins.

A policy preview explicitly lists `removed_protect_paths`. Removing configured
protections requires the exact `acknowledge_removed_paths` array on apply, included
in the preview digest and checked against the current revision inside the write
transaction. The UI requires a separate **Remove protection** checkbox for each
path. Built-in protections remain unconditional. Success audits record only the
removed-path count and SHA-256 digest of the sorted removal set, never the paths.

MCP policy list/get and upsert receipts expose protected-path counts and per-path
SHA-256 digests instead of path strings, including previous policy bodies and
removed protections. Full policy bodies remain on the human UI/API. Approval
decision reasons are limited to 500 bytes, stripped of control characters before
digest binding, stored in `ops_approvals.decision_reason`, and included in the
success audit. Upgrades add this column without replacing existing ledger rows.

## Safe disk operations (P2-02)

The machine **Disk** page (`/machines/{id}/disk`) provides usage bars, policy
warning/critical thresholds (defaults 85/93), last safe-tier summary and skips,
an observation Preview, reviewed safe cleanup, and daily schedule creation/edit,
enable/disable, run-now review and recent job history. Forms use the existing
cross-origin/CSRF boundary and server-rendered templates without scripts. Apply
reauthenticates local human admins. Agents and notifiers are optional.

`disk-safe-preview-v2` (read) and `disk-safe-clean-v2` (write) have closed args:
`scope:user|root`, `policy_id`, `policy_digest`. The current canonical policy is
resolved inside the job transaction and pinned in the spec. The agent validates
that same closed contract and digest before executing its fixed adapter; arbitrary
configuration, commands, environment and executable paths are never job arguments.
Generic script preview/apply and schedule services supply digest binding,
idempotency and audit. Cleanup enqueue and claim require both the default-off
`disk_ops_v2_writes` flag and the exact latest `disk_ops_v2` capability. Disabled
flags, absent capabilities and revoked policy digests refuse execution. Scheduled
skips retain their reason in audit; manual admission returns the rejection.

Preview performs stat/no-atime observation only: no GC commands, locks, logs or
summary files. Directory traversal requires `O_NOATIME`; unavailable observation
or incomplete `/proc` descriptor visibility is a skip. Temporary-file cleanup is
owner-only, age-bound and descriptor-relative, with fresh inode/link/owner,
repository and holder checks immediately before unlink. Symlinks and non-regular
files are retained. User temp covers `/tmp`, `~/.cache/tmp`, `~/.local/tmp`; inaccessible
system temp is skipped rather than changing atime. All repository roots, credentials,
generated images, active models, lock files and additive protect paths override GC.

uv uses native prune, holder counts and a 60-second timeout (timeout is skipped,
never forced). npm uses native verify only with its locally fixed cache. Cargo is
explicitly unsupported until a tested native age-aware GC adapter exists. Docker
requires a verified local context/storage root and protection/holder visibility;
its only prune commands are `docker image prune -f --filter until=168h` and
`docker builder prune -f --filter until=168h`. Stronger Docker age policies are
skipped until a reviewed adapter supports them. Volumes, containers and system
prune are never permitted. Root scope returns category skips with the typed reason
`root_helper_missing`; this PR installs no helper, executes no journald vacuum,
and leaves root timers local-owned. The fixed future journald operation is vacuum
to 500 MiB only, without a restart.

Write runs share the existing user timer's scope lock. `last.json` retains only
`fleet-disk-clean/v1` fields; job output is `{summary, operation}` with separate
policy/ownership/protection/mount metadata. Cache estimates are upper bounds,
not promised GC savings. Reported freed bytes use observed file/cache shrinkage.

`GET /v1/operator/disk-ops/status/{machine_id}` and MCP `disk_ops_status` return
bounded mount usage, current policy thresholds, last safe-tier evidence, observation
preview, skips and ownership. Additional mounts come from adapter observations;
per-mount measurement times distinguish their age from the latest root check-in.
The read is human-view and service-token ineligible because mount paths are included.
MCP status uses mount/protection digests, fixed categories and note digests; private paths remain on the human API/UI. JSON script and schedule applies require boundary authorization before replay; local admins use the session MFA window and step up through the UI when it expires. Explicitly allowlisted operator-admin tokens may manage schedules.
Delegated cleanup approvals remain forbidden; operator-admin eligibility is limited to the routine routes listed above.

Daily templates use UTC, `catch_up=false`, one machine per schedule and explicit
operator hour/minute offsets; public defaults contain no fleet names or dates.
Root templates cannot be enabled without reviewed helper readiness (unavailable
in this PR). Safe-tier schedules are unaffected by deployment freeze windows;
canary selection and fleet enablement remain human deployment choices.

Safety fixtures: `bash ops/test-disk-safe-v2.sh`. UI fixture export/render:
`bash ops/screenshots/phase2-safe-disk.sh`; output is under
`docs/screenshots/phase2/p2-02/`. If the sandbox prevents headless Chromium, the
same script retains fixture HTML for rendering outside the sandbox.

Safe-tier observations and unlinks stop before exceeding the policy `max_items`
budget; incomplete results retain bounded counts and freed-byte evidence. Descriptor
protection uses device/inode identity, including held-directory descendants, and is
rechecked immediately before unlink. uv/npm inherit an anchored, no-follow cache
directory descriptor; cache replacement causes a deferred result. Disk-v2 job
evidence is human-only even for read scripts because output and pinned policy specs
contain private paths. MCP status remains a path-safe digest/category projection.
Docker keeps only the two fixed §4.1 age-filtered commands, including confirmation `-f`.

### Deep disk report surface (P2-03)

| Method | Route | Authority / behavior |
|---|---|---|
| POST | `/v1/disk-reports/{job_id}/chunks` | Machine bearer, active assigned deep job; 64 KiB payload, ordered sequence/digest retries, 2 MiB total |
| POST | `/v1/disk-reports/{job_id}/complete` | Machine bearer; canonical digest and <=500 item count |
| GET | `/v1/operator/disk-ops/reports` | View; optional machine_id, latest 100 finalized report summaries |
| GET | `/v1/operator/disk-ops/reports/{id}` | View; cursor and limit 1..100, sanitized display paths; exact-allowlisted view tokens eligible |
| GET | `/disk-reports/{id}` | Human viewer; full private path only for admin; category/confidence filters and human-admin action controls |

Manual deep scans use existing script preview/apply routes, human admin only,
with pinned policy/hash/mode, preview digest, idempotency and audit. No new
service-token writes. `disk_report_get` calls the same canonical read service.

Deep-report chunk and completion uploads share process-local admission: at most
2 concurrent requests per authenticated machine and 16 globally, with a 64-request
per-minute machine token bucket (burst 64). Throttling returns HTTP 429 with
`Retry-After`; neither client IP nor job ID resets the machine allowance. The
limiter retains at most 4096 machine buckets, evicting only idle fully refilled
entries. Job ownership, running state, lease and pinned read-script identity are
checked through the query-only pool before acquiring the SQLite writer, then
rechecked inside the writer transaction. Item IDs allow only ASCII letters,
digits, underscores and hyphens (1–128 bytes); `last_used` is empty or canonical
RFC3339Nano, and evidence sources are a fixed allowlist (atime, all-container
references, process start ticks, unknown or empty). Displayed free text uses the
shared bounded-text scrubber; raw private paths remain identity bindings.

### P2-04 human quarantine contract

Exact manifests and consumed human approvals bind pinned quarantine/delete/restore
jobs. Human mutations require admin and current session MFA or LocalAPI authorization; they are not token eligible.
MCP uses redacted projections; delegation remains deferred. Daily expiry
(`10 6 * * *` UTC) selects only due items from consumed original quarantine approvals
under the current policy. The assigned machine alone uploads private action receipts
and fetches signed grants. See [disk maintenance](MAINTENANCE-DISK-CLEAN.md#p2-04-human-decisions-quarantine-and-restore)
for routes, human UI, recovery, readiness and metrics.
## Timer handoff and disk alerts (P2-05)

Adds ten operator operations (six JSON, four HTML). The combined manifest totals
354 including public accounts, 348 excluding them; 319 operator (156 JSON,
163 HTML/plain), exact grants view=126 / operate=34 / admin=159.

| Method | Route | Admission |
| --- | --- | --- |
| GET | `/v1/operator/disk-ops/alerts` | View, exact-allowlisted view token eligible; redacted episodes |
| GET | `/v1/operator/disk-ops/ownership/{machine_id}/{scope}` | Human view; typed timer facts and fixed commands |
| POST | `/v1/operator/disk-ops/ownership/preview` | Human admin; handoff or rollback preconditions |
| POST | `/v1/operator/disk-ops/ownership` | Human admin, current session MFA or LocalAPI authorization, digest, expiry, revision, idempotency |
| POST | `/v1/operator/disk-ops/alerts/ack/preview` | Human admin; reason-bound review |
| POST | `/v1/operator/disk-ops/alerts/ack` | Human admin, current session MFA or LocalAPI authorization, digest, expiry, idempotency |
| GET | `/tenant/disk-alerts` | Human view; open/cleared history |
| POST | `/tenant/disk-alerts/ack/preview` | Human admin review |
| POST | `/tenant/disk-alerts/ack` | Human admin, session MFA or LocalAPI authorization |
| POST | `/machines/{id}/disk/ownership` | Human admin review/apply, session MFA or LocalAPI authorization |

MCP reads `disk_alerts_list` and `disk_ownership_get` use the same operator reads.
Mutations are token-ineligible. Local-account JSON applies require current session MFA; use the UI to step up when it expires.
Acknowledgement records a reason and never clears an alert. An acknowledged
critical alert is not sent again every six hours and is not counted in the banner;
its recovery is still sent. All browser mutations
retain the shared Host/CrossOriginProtection/locked CSP boundary.

## Secret reference status (Phase 1)

`GET /secrets` (HTML) and `GET /v1/operator/secrets` (JSON) require human
operator `admin`. Both are read-only, disable caching, and return only configured
name/reference/status metadata. See [SECRETS.md](SECRETS.md).

## Public build information

`GET /version` requires no authentication and returns only JSON build provenance:
`{"version":"dev","commit":"unknown","build_time":"unknown"}`.
No configuration or secrets are included. Unstamped local builds use these defaults.
Make builds stamp the Git commit and UTC build time. Docker builds accept
`CLAWCTL_VERSION`, `CLAWCTL_COMMIT`, and `CLAWCTL_BUILD_TIME`; the Fly wrapper
passes all three. The web footer also shows version and commit.

### Human service-token route editing

`POST /account/service-tokens/routes` is an admin-only web form action, not a
bearer API. Fields: token `id`, `revision` (the revision of the allowed routes
the page showed), repeated manifest `routes`, current `password`, and fresh TOTP
`code`. When the token's routes changed after the page was opened it answers
`409` and saves nothing. It uses the same CSRF/origin protection as other sensitive
account actions. See [Operator authentication](OPERATOR-AUTH.md#editing-service-token-routes)
for immediate grant semantics, rotation boundaries and audit diffs.

## Fly self-deployment safety (ops only)

`ops/fly/deploy.sh` verifies fresh snapshots of all `clawctl_data` volumes before deployment and retries transient builder failures before fallback. This host operation adds no Hub web, API, MCP, or store contract. Human operators use the script; see [Fly deployment](DEPLOY-FLY.md) for the explicit snapshot bypass and recovery limits.

Fly post-deploy verification retries `/healthz`, `/version` (exact built commit), and `/setup` with configurable attempts/timeouts and capped backoff. Exit 2 distinguishes a completed deployment with failed verification. This changes only the existing ops workflow; no Hub UI/API/store contract changes. See [verification retries](DEPLOY-FLY.md#post-deploy-verification-retries).

## Disk growth evidence

`GET /v1/operator/disk-ops/status/{machine_id}` includes a `growth` array,
ordered by descending GB/hour (first entry is the top growing mount). Each entry
contains `mount`, `gb_per_hour`, `window_minutes`, `coverage_minutes`, `samples`,
`known`, `sustained`, `measured_at`, and optional `time_to_full_hours`.
Unknown or stale evidence must not be interpreted as healthy. GB is decimal
(1,000,000,000 bytes); time-to-full assumes the measured positive rate continues.
The existing `disk_ops_status` MCP tool exposes the same numeric evidence with
`mount_digest` replacing mount paths, preserving its human-view authorization.

Human UI: `/tenant/disk-policies` configures optional `growth` policy fields
`gb_per_hour` (1–1,000,000) and `window_minutes` (10–1440), using existing
preview/apply and reauthentication. `/tenant/disk-alerts`, machine detail, and
`/machines/{id}/disk` display growth evidence and existing acknowledgement links.
The existing policy APIs accept the same optional object. Omission preserves old
canonical policy digests and inherits Hub defaults.

## Attention

On `/attention?machine=…`, use an exact device ID or display name. A shared name includes all matching registrations, even retired ones. An invalid filter returns 400 and an unknown device returns 404. Other queue counts cover the whole fleet. When multiple IDs share a name on the page, the console appends the first eight ID characters to that name in the queue, previews and receipts.

The dashboard and device list link each device with undecided open items to `/attention?machine=<id>`. With no active devices, Attention links to `/machines/enrollment`. A saved `/attention?receipt=…` is visible only to the operator who applied the action. If any target’s decision or deadline has changed, each changed target shows the original action time, its current state and a device link to `#needs`, `#quiet` or `#resolved`.

When registrations on the same page share a name, the dashboard, Checks (including the Target menu) and the enrollment report show the first eight characters of each device ID beside the name, even across sections. The device list uses the same labels in findings and tool version headings. The software inventory and the text output of `clawctl-hub report software` also distinguish shared names, for example `Fir · abcd1234`.

`GET /v1/operator/findings` and `clawctl-hub findings list --json` return the same items. In both `counts` and `fleet_counts`, `confirming` counts current findings waiting for the five-minute opening delay that have no open item or covering decision. The count excludes saved timers awaiting fresh evidence after a restart. When positive, `confirming_at` is the earliest such finding’s first observation plus five minutes, in UTC. The field is omitted at zero. The dashboard, Attention and the plain-text CLI footer show the 30-second window from `confirming_at` through the next check, with both UTC times shown to the second. A finding still present at that check joins Needs action.

An open item’s `evidence_state` describes the latest device overview. The field is omitted for resolved items and when the overview lacks the device.

The `machine` filter (`clawctl-hub findings list --machine ID|NAME`) selects an exact ID or all registrations with the exact current display name, including retired devices. No matching registration returns HTTP 404 `MACHINE_NOT_FOUND`. A matching registration with no matching items returns HTTP 200 with an empty list.

Invalid filters return HTTP 400 `BAD_REQUEST` with the correction for that field.

| Field | Message |
| --- | --- |
| `status` | Set status to needs-action, quiet or resolved. |
| `machine` | Set machine to a device name or ID of up to 256 bytes, without leading or trailing spaces. |
| `code` | Set code to a finding code of up to 128 bytes, without leading or trailing spaces. |
| `cursor` | Use next_cursor from the previous page with the same filters, or leave cursor out to start from the first page. |

The CLI checks `--status` before contacting the Hub. On a cursor error, rerun without `--cursor` or use the previous page’s value with the same filters.

Open items include `device_state` when known. `last_contact_at` records when the Hub last received a check-in and is omitted until one arrives. Resolved items omit both fields. Their `display_name` follows the registration’s current name. Their `last_decision` and `sync_job` are the last decision made and the latest device sync requested from `first_seen_at` through `changed_at`, inclusive. The decision is shown as it stood at closure. The sync job shows its current state, so a sync that finished after the item closed shows how it ended.

| State | Meaning |
| --- | --- |
| `current` | The latest evidence includes the finding. |
| `clearing` | The finding is absent. It stays in its queue and counts until the Hub confirms five minutes of continuous absence. |
| `not-reporting` | The device is unreachable or has never reported. `last_contact_at` gives the last check-in receipt time when known. |
| `not-evaluated` | An identity conflict pauses evaluation. |

In text output, `findings list` prints a separate evidence line for the last three states. It includes the absence and clearance times or the last report time in UTC when known. Every row in the text list shows the first eight characters of the device ID beside the name, for example `Dune · a1b2c3d4`. This includes single-item pages. Previews and receipts show the full ID for names shared by multiple devices in that output, for example `Dune (machine sample-device-a)`. JSON keeps `display_name` and `machine_id` separate.

For a clearing item, `absent_since` records the first observed absence and `clears_after` is five minutes later. The Hub checks every 30 seconds. The Hub keeps pending opening, severity and clearing times across restarts. Both fields are omitted until the Hub observes absence. After a restart, matching evidence restores the original times, and an elapsed timer takes effect on that check. Reachability and identity conflict timers follow the Hub's judgement on the first check. Other timers of a device whose last check-in is older than its interval and grace wait for its next check-in, even when a Hub stop keeps the device reachable. `action_kinds` lists relevant actions currently available to this operator on the device. For an open `reachability.never-reported` item with an expired ticket, an admin sees `["retire"]` when retirement is available. Only `device_sync` can appear while clearing. Resolved items return `[]`.

For an open `config.ai-file-drifted` or `config.ai-file-takeover` item, `ai_file_restore` is present only when the caller has Admin access and can open the preview for that device and file. This string gives the operation returned by `POST /v1/operator/ai-file-restores/preview`, one of `restore`, `takeover` or `recreate`. To request the preview, pass the item's `machine_id` and use its `subject` as `file_id`. A refusal omits the field and keeps available actions in `action_kinds`. A preview read error sets `actions_unavailable` for that item only.

For an open item, `sync_job` shows the device’s latest sync if it was requested at or after `first_seen_at`, is still unfinished, or ended at or after `first_seen_at`. The job includes `created_at` and, once finished, `finished_at`.

If the Hub cannot read a device’s actions, its open items include `"actions_unavailable": true` and `"action_kinds": []`. Other devices retain their actions. The Hub omits `actions_unavailable` for resolved items and when it finishes evaluating next steps, including when none are available. In text output, `clawctl-hub findings list` prints `Next steps unavailable.` in place of the commands.

For a cleared item, `resolved_at` records the first observed absence and `changed_at` records when the item left the queue. If `changed_at` is no later than `resolved_at`, the clearance time is unknown. Retirement closes open items immediately, sets both times to retirement and ends outstanding decisions. Restoring the device leaves those items resolved.

### Finding decision errors

Send each positive `item_ids` value once. HTTP 400 `FINDING_ITEMS_INVALID` returns `Select items by their positive item IDs.` for zero or negative IDs and `Select each open item once.` for duplicates.

Send either `for_seconds` or `until`. HTTP 400 `FINDING_DURATION_INVALID` returns `Choose a duration or an end time, not both.` when a preview or apply has both, `Choose a duration from 1 hour to 7 days.` (30 days for deferral) for a duration outside that range, and `Apply with the deadline from the preview.` when an apply has `for_seconds`. HTTP 400 `REASON_REQUIRED` returns `Enter the reason on one line without control characters.` for a reason with a line break or another control character, and `Enter a reason of 1 to 200 characters without credentials or surrounding spaces.` for other invalid reasons.

A refused preview names the items that prevent the decision.

- HTTP 400 `FINDING_NOT_OPEN` covers missing or cleared items and items on retired devices. For example, `Nothing changed. Item 999999 is unavailable. List findings and preview again.`
- HTTP 400 `FINDING_NOT_QUIET` means an item selected for reopening has no active decision. For example, `Nothing changed. Only acknowledged or deferred items can be reopened. Item 2 needs action. List findings with status quiet and preview again.`

When applying a reviewed preview, either code or HTTP 412 `PRECONDITION_FAILED` indicates that the submission no longer matches the preview. The message is `Nothing changed. Some selected items changed since the preview. List findings and preview again.` All these responses include `Cache-Control: no-store`.

The error’s `items` array follows request order. Each entry includes `item_id`, `machine_id`, `display_name`, `code` and `current_state`. The state is `needs-action`, `acknowledged`, `deferred`, `cleared`, `retired` or `unavailable`. Only `acknowledged` and `deferred` include the RFC 3339 deadline `until`. An unavailable item retains its ID with empty device and code fields. The CLI exits with an error. It shows the preview refusal or, for a stale confirmation, a table of all selected items and their current states.

## Loop episodes (UI first)

Human entry: **Troubleshooting + support → Loops** (`GET /attention/loops`), also linked from
machine detail with an inline episode panel. Human administrators can save a
threshold/window and acknowledge or resolve an episode with `POST /attention/loops`.
The operator boundary enforces admin scope and same-origin protection for writes;
service tokens cannot use these human actions. Each form carries an
`idempotency_key` and the `expected_revision` it was drawn at: a repeated submit
replays the first answer, and a form drawn before another administrator's change
is refused (`REVISION_CONFLICT`) instead of overwriting it. Every save,
acknowledgement and resolution, and every refusal, writes one audit row
(`loop-policy`, `loop-acknowledge`, `loop-resolve`).

`GET /v1/operator/loops?machine_id=<optional-id>` requires `view` and supports
explicit service-token route grants. MCP tool: `loops_list` with optional
`machine_id`; official client: `Client.Loops`. Returns `schema_version: 1`,
`policy` (`threshold`, `window_seconds`, `revision`), `items`, `limit: 200`, and
`coverage: "agent_reported_call_activity_only"`. Episodes are sorted open first,
then newest first, with opaque process/call signatures, machine ID, start/last
report/last progress timestamps, window call count, calls/minute, acknowledgement
and resolution timestamps, and a `revision` that moves only on a human decision. Unknown progress is null. This is bounded evidence,
not an all-clear or a task-success assertion. Responses are `Cache-Control: no-store`.
Unknown/duplicate query parameters are rejected. No raw tool names or arguments
are stored or returned by this feature.

Optional agent check-in extension (old agents may omit it): `call_activity`, up
to 64 unique process/call pairs. Each entry has `process_signature` and
`call_signature` (64 lowercase hex characters), `total_calls` (cumulative integer,
0–1,000,000,000,000), and `progress` (nonnegative monotonic checkpoint counter).
Use a fresh process signature after counter reset or process restart. Hash a
process-instance identifier and hash a canonical operation plus identical
arguments locally; use a keyed digest for sensitive/guessable inputs. Never send
raw arguments or secrets. Progress must represent an actual checkpoint/completion,
not a successful retry or heartbeat. The bundled agent reports its heartbeat
call counter and increments progress only after an observation upload succeeds.
Other tool integrations must populate this optional field. Generic job event
text cannot establish identical-call progress.

The first report establishes a baseline. Subsequent counter increases are
attributed to Hub receive time; retransmitted/regressed counters add nothing.
The detector sums deltas in `(now-window, now]` per machine/process/call pair.
Default: **more than 50 calls in 600 seconds**, configurable to 2–100,000 calls
and 60–3,600 seconds. A gap at least as long as the window establishes a fresh
baseline, avoiding historical offline bursts. Reports with progress discard that
pair's window and resolve its open episode. Rate is window calls × 60/window
seconds. Start time is the oldest counted report at episode creation; it remains
stable while counts/rate track subsequent reports. Actual call timestamps within
a batch are unknown. Silence or falling below threshold does not resolve an
incident; acknowledgement does not reset it. Manual resolution resets its window,
and continued calls can open a new episode. Policy edits apply on the next report.

Evidence is transactionally recorded with the check-in. Samples coalesce per
second and expire outside the active window on activity ingestion. Baselines
expire after 24 hours of inactivity; at most 64 tracked pairs per machine are
accepted until old baselines expire. Additional pairs are ignored. These bounds
and opt-in tool coverage mean missing episodes are never proof of health.

## TLS certificate monitors

Human workflow: **Tenant → Certificates** (`/tenant/certificates`). Viewers can
inspect all evidence; human administrators can add, edit, remove, and request a
probe using the server-rendered forms. Empty inventory links to the add form.
Refused form submissions keep the console navigation and link back to **Certificates**. A denied change returns HTTP 403. An invalid form, noninteger warning days or an unknown action returns HTTP 400.
The HTML and JSON adapters share the operator service; configuration mutations
and their actor-attributed audit records commit atomically. Stale revisions are
rejected. The existing operator boundary enforces authorization, same-origin
writes, and locked response headers. No deployment or renewal is performed.

| Method | Operator route | Permission / behavior |
| --- | --- | --- |
| GET | `/v1/operator/certificates` | View; `{items:[...]}`, unknown expiry first, then ascending whole days left |
| GET | `/v1/operator/certificates/{id}` | View; monitor configuration, revision, latest evidence, flags and next action |
| POST | `/v1/operator/certificates` | Human Admin; create a monitor |
| PUT | `/v1/operator/certificates/{id}` | Human Admin; replace configuration with current `revision` |
| DELETE | `/v1/operator/certificates/{id}` | Human Admin; JSON body `{ "revision": 1 }` |
| POST | `/v1/operator/certificates/{id}/probe` | Human Admin; same revision body, queues a probe within a minute |

Create/replace body (replace also requires `revision`):

```json
{
  "endpoint": "example.test:443",
  "expected": ["example.test", "www.example.test"],
  "owner": "Example service team",
  "notes": "Renew through the service certificate issuer; do not put secrets here.",
  "days": [30, 14, 7]
}
```

`endpoint` is `host:port` or `[IP]:port`, without a scheme, path, userinfo or
credentials. Expected names are concrete DNS names/IPs, not wildcard patterns.
`days` defaults to 30/14/7, accepts 1–10 thresholds between 1 and 3650, and reports
the smallest applicable threshold. Limits: 200 monitors, 64 expected names,
200 owner bytes, 2000 notes bytes. Every write needs an `Idempotency-Key`
header and returns `{id, revision, deleted, replayed}` with 200; a retried key
repeats its first answer (with `Idempotency-Replayed: true`), and the same key
with another body is 409 `IDEMPOTENCY_CONFLICT`. A missing revision is 428
`PRECONDITION_REQUIRED`, an older one 409 `REVISION_CONFLICT`, an unknown monitor
404 `CERTIFICATE_NOT_FOUND`, invalid fields 400 `CERTIFICATE_INVALID` and a
Hub at 200 monitors 409 `CERTIFICATE_LIMIT`. Every outcome, refusals included,
is audited in the same transaction as the change. Missing single reads return
404. Unsupported queries/unknown JSON fields are
rejected. These writes are human-only; service tokens can receive explicitly
granted read routes. MCP tools `certificate_list` and `certificate_get` use those
reads. Notes, issuer and certificate names are free text, **not secret-scanned**;
only grant reads to trusted principals. Do not enter credentials or secrets.

Hub sends TLS handshakes only, no HTTP payload or redirects. A dedicated loop
checks due monitors every minute, probes hourly, allows four concurrent probes,
and bounds each connection/handshake to five seconds. It collects the leaf's
not-after, issuer, DNS/IP SANs and explicit chain verification error using system
roots, intermediates, endpoint identity and current time. Expected hostnames are
checked with Go `x509.VerifyHostname`, including single-label wildcard semantics
and IP SAN matching. A private CA requires installation into Hub's system trust
store; verification cannot be disabled by monitor configuration.

Flags are independent: expired, expiring within the configured threshold, chain
invalid, SAN gap, probe failed, and stale probe. No observed certificate or an
observation older than three hours is stale. Failed connections retain the last
certificate evidence, update the attempt/error, and never make it fresh. Editing
configuration clears old evidence; revision fencing discards in-flight results
from older configurations. A manual probe retains evidence and queues an attempt.
The configured notifier and notification ledger receive condition-specific alerts
with daily successful-delivery deduplication and existing failure backoff. New
thresholds/conditions notify independently. Notification bodies contain generic
flags and a link to `/tenant/certificates`, excluding owner/notes/endpoint text.

## OOM kill attribution

UI: Machines → machine detail → **Recent OOM kills**, linked from the page heading
and attention next steps. Recent evidence also produces a memory fleet finding.

`GET /v1/operator/machines/{id}/oom-kills` (View capability; exact service-token
route grant required) returns `{schema_version: 1, evaluated_at, items: []}` with at most 64 events
from the last hour, newest first. No query parameters; missing machines return
404. Responses are no-store. Each item contains UTC time, source
(oomd, kernel, memcg), optional unit (systemd unit/container scope basename),
process, pressure_avg10 (percentage), and count (memcg delta).
Absent attribution is unknown. Counter times are observation times, not kill
times. Kernel and counter evidence may overlap and must not be summed.

Agent observation schema 1 adds optional oom_kills (maximum 64), retaining
compatibility with agents that omit it. Hub retains these in append-only
observed_state under kind/subject oom, governed by existing observation
retention. Reads inspect at most 128 batches received in the last two hours,
deduplicate overlapping identical events, and expire attention after one hour.
Agent times outside the last day or more than five minutes ahead are rejected;
the ordinary clock-skew signal still applies.

Kernel journal evidence falls back to a bounded ISO-timestamped dmesg read when
the journal supplies no kernel victim. Only extracted identity basenames
(128-character restricted alphabet), typed
timestamps/counters and numeric pressure are uploaded. No raw OOM log, command
line, environment, full cgroup path, host address or arbitrary error is uploaded
by this collector. Unit/process identities are operator-controlled metadata:
do not put credentials in names. This is not general secret redaction for
other observation fields.

MCP/operator-agent tool: `machine_oom_kills` with required `machine_id` and no
other arguments; read-only, forwarding to the same HTTP endpoint. The operator
client validates the bounded typed response before returning it to the tool.

### Host readiness

`GET /v1/operator/machines/{id}/readiness` (View, authenticated human operator;
no service-token grants) returns `machine_id`, `config`, Hub `received_at`, typed
`facts`, and `items` with `name`, `status` (`pass`, `fail`, `unknown`, `not_assigned`), `next_action`,
and `doc`, plus `config_revision`, the revision of the host's saved targets (1
before the first save). An AI CLI sign-in reads `not_assigned` when the fleet names no expected CLIs,
the machine's current profile does not install that CLI, and the CLI is not signed in.
Unknown machine returns 404. It uses the same projection as `/readiness`
and the machine detail panel. Admin-only `POST /readiness` configures measurement
targets from the UI. Optional `readiness_config` in check-in responses and
`readiness` in schema-v1 observations are backward compatible. Readiness is evidence,
not authorization to perform privileged operations; see operator-playbook's Host
readiness checklist for freshness and measurement limits.
The operator client and MCP `machine_readiness` tool expose the same read (human
network identity; no configuration writes). Unknown/missing CLI evidence is null.
`clawctl-hub machine readiness --machine <name-or-id>` prints the same checklist in the
page's sections (needs you, fixing itself, done), or with `--json` the same JSON.

Readiness adds `display_name`, `effective_config`, counts `needs_you`, `auto`,
`done`, and item `key`, `owner` (hub/you), `bucket` (done/auto/needs_you).
Existing status and host-only `config` semantics remain unchanged. Effective
targets inherit empty host fields from the single-row `fleet_readiness_profile`.
Admin `POST /readiness` with `scope=fleet` saves validated defaults and an atomic
`fleet_readiness_profile` audit entry; route policy is unchanged. Both readiness
forms (fleet defaults, and each host's targets on `/readiness` and on the machine
page) carry an `idempotency_key` and the `expected_revision` they were drawn at: a
repeated submit replays the first answer, a form drawn before another
administrator's change is refused (`REVISION_CONFLICT`, 409) instead of
overwriting it, targets out of bounds are refused (`READINESS_INVALID`, 400) and
an unknown machine is refused (`MACHINE_NOT_FOUND`, 404). Every save and every
refusal writes one audit row (`fleet_readiness_profile`, `host_readiness_config`)
in the same transaction as the change.
The profile selects expected CLIs (empty retains all four), up to 16 user units,
and automatic remediation (on when no fleet profile row exists; saved
`auto_remediate_user_units: false` remains off). Only listed expected user units
can be acted on; an empty list does nothing. Agent config adds comparable
`expected_user_units`
(sorted comma-separated names) and `auto_remediate`. Facts add `units`, keyed by
unit name, with nullable `loaded`, `enabled`, `active`, and optional
`remediation` (`at`, `action`, `ok`, bounded sanitized `reason`). Additive boolean
facts `oneshot`, `failed`, `masked`, and `disabled` preserve unit semantics without
raw systemd classes. `enabled` accepts enabled, enabled-runtime, static, indirect,
generated, and alias. Idle oneshot or static/indirect services pass unless their
last run failed, and are never repaired. Loaded, unmasked timers and long-running
services may be repaired when automatic remediation is on: disabled uses
`enable --now`, enabled but inactive/failed uses `start` (also the remediation
action). Never restart or use sudo;
at most one attempt per unit per hour per agent process.
Linux repair only enables/starts already-installed, unmasked expected user units,
at most once per unit per hour per agent process. No system-scope or unit-file
editing is performed. The profile change, rather than each local attempt, is audited.

### Host setup profile

Human UI: `GET /machines/host-profile` (View), linked from Configuration;
`POST /machines/host-profile` (human Admin, existing MFA/CSRF form boundary). The
form carries an `idempotency_key` and the profile's `expected_revision`: a repeated
submit replays the first answer, a form drawn before another change is refused
(`REVISION_CONFLICT`, 409), and every save and refusal writes one
`fleet_host_profile` audit row in the same transaction.
`GET /v1/operator/host-profile` (View, human operator, service-token ineligible)
returns `{profile,digest,hosts,revision}`: the optional typed fleet settings and Linux
host reports with display names, receipt times, item status and restart flag.
The strictly decoded operator client and read-only MCP `host_profile_get` expose
the same read. Linux check-in responses add `host_profile` and
`host_profile_digest`; observations add `host_profile_apply`. Reports retain `clawctl-fleet-apply/v1` and
add optional `machine_type` (laptop/desktop/server/unknown) and `profile_source`
(file/default:laptop/default:desktop/default:server/skipped), preserved in the
observation JSON and returned in each host's `result`. Older reports omit them.
Missing local profile files automatically use embedded chassis defaults; unknown
machines without a file report a skipped profile with an empty digest. Invalid
files still fail. See [HOST-PROFILE](HOST-PROFILE.md#built-in-defaults-when-the-profile-file-is-absent).
 No operator write
API or write MCP is introduced. See [HOST-PROFILE](HOST-PROFILE.md).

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
refused with `JOIN_NOT_WAITING`, and the page says where the request stands:
approved, with the name and time; collected; rejected or expired, with the
time; and the next step. Both change nothing and are audited. Approve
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
`last_contact_at` until the first contact since startup. An approved row
includes `approved_name` until its installer collects the approval. None of
these fields affects the preview or decision digest. If contact lapses, approval returns HTTP 409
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

**Example usage for `POST /v1/join/start`:**
```bash
# Start a new join session from an endpoint
curl -X POST "https://hub.example.com/v1/join/start" \
     -H "Content-Type: application/json" \
     -d '{"os": "windows", "arch": "amd64"}'
```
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

## New disk provisioning

`POST /machines/{id}/disks/approve` and `POST /machines/{id}/disks/cancel`
are human Admin browser forms with fresh MFA, CSRF checks and atomic audit rows.
The machine Disks panel is the write surface; there is no operator JSON write
or MCP write. Approve without `confirm=yes` returns the review page with a
`preview_digest` over the disk identity and setup, and an `idempotency_key`.
Approve with `confirm=yes` requires both: a missing key is 400, a missing digest
428, a changed disk or setup 412, an active job for the disk 400, and the same
key with a different setup 409. Cancel takes `job_id`, the job's `digest` as
`preview_digest`, and an `idempotency_key`; a job that changed state after it
was read is 412. A repeated form is a replay (header `Idempotency-Replayed`),
and every refusal is audited with outcome `failed`.
`GET /v1/operator/machines/{id}/disks` requires human View and
returns `{devices: [...], jobs: [{job, state, created_at, result, digest}]}`; read-only
MCP `machine_disks` requires `machine_id` and exposes the same read through the
strict operator client. These three routes are service-token ineligible.

Linux observations add `block_devices` and `disk_job_results`; check-in responses
add `disk_jobs` with immutable identity and approved setup values. The lifecycle
is pending → delivered → done/refused/failed; uncollected jobs expire at 24 hours
and pending cancellation becomes expired. Delivery is retried until a terminal
receipt. No wipe, force, overwrite or reuse fields are accepted. See
[New disk setup](HOST-PROFILE.md#new-disk-setup).

## Fleet Sign-ins

`GET /signins` provides the View page; `GET /v1/operator/signins` provides the
metadata-only JSON summary. Read-only MCP tool: `signins_list`. `clawctl-hub
signins` shows accounts needing attention, saved sign-ins for missing CLIs,
other missing CLIs and signed-in accounts. `--json` returns the same array.
A host has `needs_signin=true` when its account needs a sign-in on that machine:
signed out, saved sign-in invalid, last request failed, or expired beyond the
renewal grace period or unreadable (agy). A sign-in that expires soon or renews
on its next use is not counted. A group's `needs` counts its machines with
`needs_signin=true`, by the rule the dashboard and the Sign-ins page use.
A group with `saved_signin_issue` contains hosts with `not_installed=true` that
count toward `needs`. Values are `expired` (past the renewal grace period),
`failed` and `unknown` (unreadable agy sign-in). The field is otherwise omitted.
For an invalid saved sign-in the host status is `saved_signin_invalid`. Replace the saved sign-in
with a valid one or remove it. The device reports again at its next check-in.
The readiness checklist gives the same next step for a failed sign-in check.
Machine evidence and changes carry `failure_source` on `failed` credentials from `claude-automation` or `agy`.
Other failed credentials indicate a failed provider request.

None of these reads exposes login URLs, device codes, pasted codes, or credentials.
Admin HTML forms `POST /signins/start`, `POST /signins/{session}/code`,
`POST /signins/{session}/cancel`, and `POST /signins/notifications` require
fresh local MFA and same-origin form checks. The notification form also carries
an `idempotency_key` and the setting's `expected_revision`, so a repeated submit
replays and a form drawn before another change is refused (`REVISION_CONFLICT`). `POST /v1/agent/signins` accepts
machine-bearer sanitized results bound to that machine. A result whose CLI exit
failed the sign-in (`reason` `exit_failed`) may carry `exit_status`, 1 to 255;
the Hub keeps it with the session and treats an absent or out-of-range value as
unknown. CLI output never leaves the device. All Sign-ins responses
are no-store. Start, code submission, cancel, result, and preference changes
are audited atomically with their durable state.

### LAN IPv4 identity evidence

Machine detail schema v7 adds `identity.value.lan_ipv4` with `items`, `total`,
`invalid` (including duplicates), and `truncated`. At most 16 canonical unicast
IPv4 addresses are disclosed; loopback, link-local, multicast and Tailscale
100.64.0.0/10 are excluded. Invalid strings never leave the projection. Interface
names are excluded. The observer selects up interfaces excluding Tailscale,
Docker, virbr, bridge and container/tunnel interfaces. This is agent-measured
identity evidence with the existing agent/Hub clocks, not a connectivity test.
Older agents omit `lan_ipv4` and the Hub projects an empty list (UI: 未回報 (Not reported)).
The list, changes, service-token eligibility and BAT coordinate rules are unchanged.

## Monitoring-only enrollment profile

The console requires exactly one `monitor_only` form value, `true` (Monitor only)
or `false` (Managed), for ticket preview, ticket creation and join approval.
A missing or invalid mode returns HTTP 400 with a link back to the form.
No ticket or registration is created.

The operator API accepts an optional JSON boolean `monitor_only` for ticket preview
and creation. The value is included in the preview digest, semantic request identity,
audit and replay receipt. Omission retains managed enrollment and existing receipt identities.
The enrollment page, waiting-machine approval and `enroll-token --monitor-only`
select **只監控 / Monitor only**. Enrollment rejects an older agent or an unsafe
root applier without consuming the token. The join installer skips applier
installation for this profile. Installing the agent and its reporting service
is the initial enrollment step; this profile does not provision managed workloads.

The machine page shows the profile and acknowledgment state. Human administrators
use `POST /machines/{id}/execution-policy/preview` followed by
`POST /machines/{id}/execution-policy/apply`. Both are Admin HTML forms under the
existing origin, session and MFA boundary; service tokens cannot use them. Forms
accept `mode` (`managed` or `monitor_only`), `reason` and `revision`. Apply also
requires the preview's `preview_digest`, `idempotency_key` and `confirm=yes`.
The digest binds machine, old mode/revision, new mode and reason. Apply checks the
revision again and commits policy, idempotency receipt and audit together.
Every accepted change and replay is audited. Current work must finish or be
cancelled first. Existing enrolled machines must advertise current profile and
root-applier support. Switching pauses matching schedules and closes terminal
sessions; switching back never enables those schedules automatically.

Hub job creation, claiming, dispatch, script targeting (including read-only
reports), schedule targeting, terminal links/sessions, CLI sign-in starts/codes/
relays and root disk approvals/grants all refuse monitor-only machines. Machine
and sign-in pages hide their execution controls and explain the profile.
Heartbeats, observations, readiness and identity continue. Readiness remediation,
host profiles, disk jobs and sign-in commands are suppressed in check-in replies.

Protocol additions are optional and keep schema version 1: enroll/check-in
requests advertise `execution_policy_v1` and `monitor_only_supported`; upgraded
agents receive `execution_policy: {mode, revision}` and echo the accepted policy
on heartbeats. New agent execution starts blocked until a valid, non-regressing
policy is persisted. Missing, invalid, regressing or unpersistable policy refuses
execution; monitor-only cancels execution contexts and avoids job/sign-in/
terminal startup and root handoffs. Readiness remains observational. The local
root applier independently checks the fixed agent configuration before every
host/disk apply and before installation; unknown/malformed policy or unavailable
configuration refuses changes. An older applier must be updated or removed
before monitor-only enrollment or conversion; custom agent config paths with an
installed applier are ineligible because the root policy file is fixed.

Migration adds managed mode, revision 1 and no acknowledged support to existing
machines, preserving their current Hub behavior. Older agents receive no new
check-in policy field unless they opt in. Profile data contains only the two
allowlisted modes, revision, support and acknowledgment state; raw configuration,
credentials and host command output are never projected into profile HTML.

## Immediate offline alert settings

Six operator operations add three JSON and three HTML routes. These routes
remain human-only and use the shared Host/CrossOriginProtection/locked-CSP
boundary. Read requires view; all writes, including previews, require admin.

| Method | Route | Behavior |
| --- | --- | --- |
| GET | `/v1/operator/offline-alert-settings` | No-store `{minutes,revision}`, default 10 minutes, no query parameters |
| POST | `/v1/operator/offline-alert-settings/preview` | Closed `{minutes}` (1..1440); read-only current/next threshold and digest |
| POST | `/v1/operator/offline-alert-settings` | Closed `{minutes,expected_revision,preview_digest,reason,confirm}`; exact `OFFLINE ALERTS` confirmation and `Idempotency-Key`; settings, receipt and audit commit atomically; revision conflict 409, stale preview 412; replay 200 with replay header |
| GET | `/tenant/offline-alerts` | Discoverable tenant settings page with current threshold and delivery semantics |
| POST | `/tenant/offline-alerts/preview` | Shared canonical preview |
| POST | `/tenant/offline-alerts/apply` | Shared canonical apply and typed confirmation; redirects to current settings |

`clawctl-hub offline-alerts` read/preview/apply uses the same HTTP DTOs and strict
client. No new service-token eligibility or notification-channel configuration.
The per-machine durable latch `machine_offline_alerts` retains only episode and
Hub-clock delivery/dedupe metadata, is disclosed with state records, and
has no agent-controlled text or secret fields. See [Hub reliability](HUB-RELIABILITY.md#immediate-machine-offline-notifications)
for recovery hold, backoff, lifecycle handling and ambiguous-delivery limits.
