# Control-plane contract: API, CLI, and two-sided observation

A Traditional Chinese original from 2026-12-12 is kept in [CONTROL-PLANE-CONTRACT.zh-TW.md](CONTROL-PLANE-CONTRACT.zh-TW.md); this English document is the current one.

> This document defines one shared meaning for "an operation really finished" in AI-Intune. The UI, the CLI, the Hub, AWX/AAP, and the endpoint agent must all follow it. No single implementation may invent its own definition of success.

---

## 1. Three hard product rules

1. **Every operator capability must be in the UI.** The CLI can stay for automation, debugging, and break-glass, but no normal workflow may stay CLI-only for good. Internal transport APIs do not need to become raw buttons. The state, evidence, and errors they produce must be visible in the UI.
2. **The interface follows the Intune information architecture.** Start with the fleet headline, then drill down through Machines, Apps, Deployments, Updates, Reports, and Settings. Every number links to the affected devices and their evidence.
3. **Upstream owns generic capabilities, and clawctl owns only product semantics.** Inventory, credentials, job execution, workflow, schedule, RBAC, and job events go to AWX/AAP first. clawctl keeps desired state, promotion policy, AI-agent-specific observations, evidence correlation, and the final verdict.

## 2. One executor, two pairs of eyes

One operation **can have only one writer / executor**. The Controller and the endpoint agent must never both try to install the same app. Otherwise retry, rollback, lock, and attribution all race each other.

At least two different failure domains observe the result:

| Role | Question it answers | Typical evidence | Can it change state? |
|---|---|---|---|
| Executor | What did I receive and run? | upstream job ID, exit code, event stream, artifact digest | Only the executor can |
| Independent actual-state verifier | What is the target actually like now? | installed version, process argv, service unit, probe, applied digest | No, it only reads. It must sit in a failure domain outside the executor |
| Hub | Does the evidence from both sides match the policy? | correlation, freshness, quorum, promotion window | It only issues the verdict |

The second pair of eyes is not a fallback. The executor must still do its normal work successfully on its own. The second observer catches partial failures such as "the command succeeded but the state did not change", "an old event taken as this run's success", and "the service started and then died at once".

### 2.1 Two valid topologies

- **The Controller executes and the client agent verifies:** AWX/AAP runs versioned automation over the existing tailnet/SSH. `clawctl-agent` only reads the local actual state and reports it independently.
- **The client agent executes and the Controller verifies:** The Hub keeps the outbound pull job. When the job finishes, AWX/AAP checks the actual state with an independent, read-only credential.

`clawctl-agent` stays outbound-only in both topologies and opens no inbound port of its own. The Controller may use only the SSH control plane that already exists on the device, under the tailnet and the upstream credential/RBAC. Without that existing control plane, the topology is unavailable. Nobody may quietly open a port instead.

Each deployment picks one of the two topologies when it is created. The writer never changes in the middle of an attempt. When the executor is lost, the attempt must be fenced and enter unknown/manual intervention. The other side must not quietly take over.

### 2.2 Identity and isolation of the independent verifier

The second pair of eyes needs an identity that is not a device agent. Only then can the Hub prove in its ledger that the two pieces of evidence come from different sources.
The `verifiers` table is that identity:

| kind | What the failure domain means | Check at registration |
|---|---|---|
| `external_job_runner` | A free-form label for an external automation platform (for example AWX/AAP) | Length and characters only |
| `fleet_peer_agent` | The machine ID of another enrolled device | Must be a row in the same registry that is not retired |
| `hub_prober` | The Hub host's machine ID in the same registry. It is the literal value `hub` only when the Hub host is not enrolled | When the Hub host is enrolled, it must equal that row and must not claim the literal value `hub`. Otherwise it would pass the write comparison and verify the very device it runs on |

All three kinds put their failure domain in the same namespace as `jobs.machine_id`. So there is only one isolation rule,
and it lives in the WHERE clause of the INSERT…SELECT: `verifiers.failure_domain <> jobs.machine_id`.
"A peer verifying itself" and "a Hub prober verifying the Hub itself" are therefore the same comparison, not two special cases.
When the rule fails, zero rows are written and the Hub returns `403 VERIFIER_NOT_ELIGIBLE`.

Verifier credentials and machine credentials live in two tables with two sets of hashes. Neither works in the other's place,
and the verifier plane has only two routes. `POST /v1/verifications` sends evidence, and
`GET /v1/verification-assignments` reads the jobs the verifier was named for. A verifier cannot claim a job, renew a lease,
report an event, or receive a terminal state. Revoking a verifier keeps its registry row and every evidence row it wrote,
because deleting them would leave the existing evidence with no owner.

Independent evidence takes no part in a job's terminal state. The condition in `Store.MarkSucceededIfVerified` is still "one row of trusted executor evidence
and zero failures". This is a deliberate timing boundary. Verifier assignments go out only after the job reaches a terminal state. The reverse, requiring
a verifier before a job can finish, would create a loop that nothing can break.

Independent evidence does take part in **stable promotion**. An operator must assign every effective successful canary job
to an active `fleet_peer_agent` in a different failure domain. After the latest assignment, that same producer
must send all three rules: `openclaw.current_release`, `openclaw.gateway_http`, and `openclaw.unit_state`. The target is `passed`
only when all three pass, the structured `observed_version` of `current_release` equals the exact version the canary deploys, and there is
no digest or release clash. The Hub does not parse stdout to guess the version. `external_job_runner` and `hub_prober`
can still produce independent evidence, but they carry `grants_deployment_gate=false` and never clear stable promotion.

This rule was measured on real devices twice first. On 2026-09-12, with the agent-04 gateway stopped, the verifier correctly returned `failed`,
while the executor of the same job still showed `succeeded`. On restart, the unit reached `active/running` first, and HTTP recovered about 20 seconds
later. A second measurement on 2026-09-13 saw HTTP recover at t+15 seconds. So the runner retries the gateway every 5 seconds, for at most 30 seconds, only when the unit is already active/running,
the gateway is observable but not yet passing, and all three rules are observable. If the unit
is not active, the runner fails at once. If something becomes unmeasurable during the retries, the whole report is not sent. This wait absorbs the normal startup
window that was measured. It never turns an inactive unit or a transport failure into a pass.

### 2.3 Eight verdicts for independent evidence

The Hub takes the first verdict that holds, in a fixed order of priority. Six of them are neither a pass nor a rule failure:

| verdict | Meaning |
|---|---|
| `absent` | No second producer has written evidence for this job |
| `producer_revoked` | Every producer that wrote evidence has been revoked |
| `digest_mismatch` | The artifact digest the second producer saw differs from the job's |
| `release_mismatch` | `current_release` passed, but its structured version differs from the job's exact OpenClaw version |
| `stale` | All evidence arrived before the job ended |
| `failed` | At least one rule failed |
| `release_unreported` | `current_release` passed, but it reported no structured version |
| `passed` | All rules passed, there is no digest clash, and the structured version equals the job's |

The Hub computes `digest_matches_job` itself and does not trust the verifier's own conclusion.
The Hub also computes `version_matches_job`, against the exact OpenClaw version in the job's desired spec.
`observed_version` may appear only on a passing `openclaw.current_release`. When an old verifier has no such field, the verdict is
`release_unreported`. A string in stdout that looks the same never clears the gate.
`reported_verified_at` (reported by the verifier) and `received_at` (observed by the Hub) are stored separately,
and only `received_at` decides liveness.

`total`/`rows` count every evidence row. `live_producers` counts the distinct `verifier_id` values that are still valid
on the same job. One verifier that sends three rules at once, or sends three more after a later reassignment, counts as one producer.
After the verifier is revoked, its historical rows stay in `total` but no longer count in `live_producers`. Each deployment target uses
the same per-job rule. The number of rules or reports must never be written as the number of second pairs of eyes.

### 2.4 How a verifier knows which job to verify

A verifier does not browse jobs and does not pick its own. An operator names the pairing in one `verification_assignments` row
(`assignment_id`/`job_id`/`verifier_id`/`assigned_at`/`assigned_by`).
`GET /v1/verification-assignments` returns only the jobs named for this credential.
The reason is blast radius. A job ID is 16 bytes from crypto/rand, so a leaked verifier bearer
is nearly inert today. It has to know a job ID before it can write anything. An endpoint that lists "the jobs I may verify"
would turn the bearer into a list of the whole fleet minus one device.

This table deliberately has no state column. "Done" is derived from evidence. For a `fleet_peer_agent`, the same producer
must send all three exact rule IDs after that `assigned_at`. Repeating one rule does not make three kinds, and two producers
that each send half cannot be combined. Other verifier kinds, which do not grant the gate, complete their assignment once one evidence row exists.
So a runner can never mark its own work done, whatever it says. It also does not need the whole claim/lease/expiry lifecycle,
which would drift away from the evidence.

An assignment carries no commands. The rules to verify are compiled into the verifier's own program. A verifier that runs commands sent by the Hub
is not a second judgment. It is a remote execution channel controlled by a single bearer.

The Hub hands out an assignment only after the job reaches a terminal state. Under the freshness rule, evidence produced before the executor finishes is stale anyway,
so the Hub does not mass-produce rows that are sure to expire. The assignment itself can be created early, and the job page shows what it is waiting for.

Assigning is `operate`. The write uses the same conditions as other writes: preview, typed confirmation, `Idempotency-Key`, and a single transaction.
Only the complete report for a fleet-peer assignment becomes input to stable promotion. The assignment itself is not a pass,
and it does not change the job's terminal state.

The verifier side is `clawctl-agent verifier` (since `5ebedf7`). It reads a verifier bearer with mode 0600,
asks `GET /v1/verification-assignments`, measures the remote device with rules **compiled into its own program**, writes evidence, and exits after one run.
It inherits nothing from the agent configuration and does not schedule itself. Since `6272eb5`, a
`Type=oneshot` unit with an `OnCalendar=*:0/15` timer runs it periodically on agent-03. Its binary, unit, and credential
are all separate from the managed agent (the agent stayed at `fb0e269` and was not upgraded along with it). The three kinds of "cannot measure"
(ssh fails, the remote device lacks a tool, or the device is not in the verifier's targets file) never write evidence. That assignment stays in "waiting for it to report",
because a transport problem of the runner is not a verdict on the device under test. Details and the first real-device drill are in
[VERIFIER-TOPOLOGY.md](VERIFIER-TOPOLOGY.md) §4.3.

### 2.5 Eleven independent evidence states for stable promotion

The eight job evidence verdicts answer "which independent rows does this job have". The promotion gate answers a different question: "has the fleet peer
named in the current assignment handed in a complete report that is good enough to clear the gate". The two must not share one enum. The gate produces
eleven states and next steps, in a fixed order of priority:

| state | Current situation | Next step |
|---|---|---|
| `unassigned` | No fleet-peer assignment that can grant the gate | Assign a verifier |
| `awaiting_report` | Assigned, but no row for this assignment has arrived | Wait for the verifier to report |
| `incomplete_report` | The same producer has not sent all three required rules | Rerun the verifier |
| `producer_revoked` | There is a report, but its producer has been revoked | Assign an active verifier |
| `digest_mismatch` | The non-empty digest the verifier reported conflicts with the job | Rerun the canary |
| `release_mismatch` | The structured OpenClaw version the verifier saw is not the canary version | Fix it, then rerun the canary |
| `stale` | The complete rows do not fall in the usable window after the job's terminal state | Assign again |
| `failed` | At least one usable rule did not pass | Fix it, then rerun the canary |
| `canary_not_succeeded` | This device's canary job did not succeed (excluded, never created, failed, or unfinished) | Fix it, then rerun the canary |
| `release_unreported` | `current_release` reported no structured version | Upgrade, then assign the verifier again |
| `passed` | All three required rules from the same active fleet peer passed | None |

⚠⚠ The latest assignment requires a new complete report, and an old pass never carries over on its own. But a failed result, a digest clash,
or a release mismatch received after a valid assignment cannot be washed away by assigning again either. The canary must run again. A stale result, and an old
verifier that sent no structured version, can be corrected after an upgrade with a fresh complete report from a new assignment. Every comparison uses the Hub's
`received_at` and excludes rows later than this evaluation instant. The time a verifier
reports is only displayed and never grants the gate. Every Hub time in these comparisons must be canonical
RFC3339 in UTC, to the second, ending in `Z`. If any assignment `assigned_at`, independent `received_at`, or job `terminal_at` is not in that form,
the gate refuses to decide and does not guess the order. A partial POST keeps the assignment in the polling list instead of treating "one row received"
as "complete".

## 3. API or CLI

| Situation | First choice | Reason |
|---|---|---|
| Normal web operation | clawctl operator API | Stable, verifiable, and supports idempotency/RBAC/audit |
| Normal clawctl CLI operation | The same operator API | The CLI is another client, not a second set of business logic |
| AWX/AAP runtime | Official REST API | Has structured job IDs, events, status, and OAuth |
| AWX/AAP platform configuration | Official Ansible collection / configuration as code | Follows the upstream schema and migrations |
| Upstream has only a stable CLI | A version-pinned adapter inside the Hub | Still exposes the same operator API to clients. Stops writing on an unknown version |
| Official CLI | read-only smoke test, diagnostics, break-glass | If the CLI only wraps the same API, it can verify only the contract. It does not count as independent deployment evidence |
| Local Ansible with no Controller | `ansible-runner` | Uses its artifact/event model and does not parse terminal output itself |

The web server does not shell out to the `awx` CLI. When both the API and the official CLI are tested, label the results separately as `api_contract` and `cli_contract`. Two successes must never count as two-sided observation.

⚠⚠ When a web form is rejected while it is parsed and no canonical request digest can be built yet, the audit is still operator domain
evidence. The web layer does not decide the action, subject, or detail itself. The web layer passes only a typed rejection code, the original request key,
and the `Actor` that the same boundary verified. The operator service fixes the audit shape, rejects codes that are not listed, and writes the record
best-effort. This kind of transport rejection creates no idempotency receipt and changes no business state.
The first convergence point is the malformed enrollment-limit apply. Its two codes are fixed as
`ENROLLMENT_LIMIT_FORM_INVALID` and `ENROLLMENT_LIMIT_FORM_REVISION_INVALID`. The second typed
ownership convergence point is the malformed retention apply. It accepts only
`RETENTION_FORM_EVALUATED_AT_INVALID` and `RETENTION_FORM_COORDINATES_INVALID`, and it does not write unparsed
coordinates into the audit. The third convergence point is the malformed deployment apply. The web layer passes only one of four typed actions
(`create`, `continue`, `retry`, `abandon`), the path target, and the verified `Actor`. The operator
fixes the canonical audit action, the subject, and the `BAD_REQUEST` detail. An invalid path target is recorded only as
`deployment action`, and the raw target never goes into the audit. An action that is not listed is refused and not written. This boundary does not mean
that the existing web ownership of the Connect click audit moved along with it. Connect is only the fourth convergence point. The web layer passes only one of four typed outcomes
(`detail_unavailable`, `projection_unavailable`, `address_unavailable`, `redirected`),
the same `MachineConnect` measured projection, the reason, and the verified `Actor`. The operator service fixes the
`connect` action, the machine/display/URL subject, and a safe detail. It rejects a shape whose identity does not match or whose available, URL, and why fields
contradict each other. This is best-effort evidence that the button was used. A failed audit write cannot block a redirect that was already measured, and
copying the BAT URL straight from the page leaves no record. Production web code no longer calls `s.store.RecordAudit` directly.
restore-drill used to have one more web fallback audit
for "the operator succeeded but returned no operation ID". A Store fresh or replay success returns only after a valid
operation has been written and read back, so that branch could not be reached. It was removed outright instead of being moved into a new compatibility path.

### Agent check-in response

A successful `POST /v1/checkins` response includes `"error_ingest":true` when the Hub accepts error uploads and omits the field when collection is off. The Agent uses the latest successful response. The first announcement after startup or after a response without the flag clears a pending one-hour HTTP 404 delay and triggers an immediate retry. A later 404 starts a new delay. Repeated announcements leave it in place. See [error uploads](ERROR_API.md#upload).

## 4. The closed loop of one app update

```text
UI / CLI
  │  create operation (Idempotency-Key + preview digest)
  ▼
clawctl operator API
  │  freeze targets + desired revision + correlation ID
  ▼
The only executor (Controller or client agent)
  │  receipt → stage → activate → executor result
  ▼
Independent actual-state verifier on the other side
(Controller executes → endpoint verifies; agent executes → Controller verifies)
  │  evidence bound to operation/attempt/target/artifact
  ▼
Hub verdict
  ├─ applied + stable → only then can a stable deployment be created
  ├─ failed          → roll back or stop the batch
  └─ unknown         → keep the scene as it is, manual intervention
```

Success must be shown layer by layer. It must never be squeezed into one green boolean:

1. `accepted`: the control plane accepts the request and fixes the targets.
2. `dispatched`: the only executor receives the same operation/attempt.
3. `executed`: the executor finishes, and the artifact digest and exit status match.
4. `applied`: a verifier outside the executor proves that the target's actual state matches the desired state.
5. `stable`: no silent failure occurs during the observation window, and the independent observations still agree.

API `2xx`, CLI exit code `0`, and an Ansible job `successful` can each prove only the first few layers. None of them can declare `stable` alone.

## 5. Canonical operator API

The target structure is `UI adapter → operator application service ← HTTP API ← CLI`. Adapters then connect the same service to AWX/AAP, the agent protocol, and the database. The web BFF does not need to make an HTTP round trip to itself, but it must not write its own validation or business logic. The CLI's normal mode must really go through the HTTP API, so that the transport contract is tested. Except for explicit stopped-service recovery, no normal workflow may change SQLite directly.

In this round, the Machines read slice follows this structure and provides `GET /v1/operator/machines` and
`GET /v1/operator/machines/{id}`. Web SSR shares the same in-process operator service directly
and does not hairpin to its own HTTP endpoint. The CLI `machines` normal mode goes over HTTP by default with deterministic discovery.
Only an explicit `--db` enters stopped-service break-glass. The JSON is built from an explicit allowlist DTO
and never serializes the Store model directly. The fleet list still does not output a free-form judgement reason or the version the agent reports about itself.
Detail v8 uses an explicit disclosure to publish the Hub judgement, bounded finding messages, expectation display definitions, artifact/event evidence, agent version, host identity, resources, check-ins, and state history.
A direct read must first prove that the workload policy the shell loaded matches the identity the Hub last published. List v2 supports
exact machine/display, state/lifecycle/reporting/channel filters, a 1..100 limit, and an opaque cursor.
The cursor is bound to the filters and to the registry creation ceiling of the first page. Later pages exclude newly created machines, but the health,
channel, retire/unretire, and membership of existing machines stay live. Health evidence on each page is capped at the Hub receive time of that response's
`evaluated_at`. It is not a snapshot across queries or tables. A cursor must be discarded after a restore, a `VACUUM`, or
stopped maintenance. The list has reached parity. Detail v8's judgement, expectations/artifact/events, monitor, identity/resources,
bounded 24-hour check-ins, bounded state history, and non-expiring identity hints are all typed, and so are MachineEvidence v6's
OpenClaw/CLI, credentials, occupancy, systemd metadata, and run-summary/journal. Detail v3 fixed
received_at as the liveness clock. It keeps sent_at/measured_at but does not trust them as liveness coordinates. Host identity and the Tailscale IP
are explicitly included. Expectations keep three states (unconfigured/read-failed/no-applicable) and at most 50 display definitions.
Artifact and event observations keep observed/decoded/invalid/read-failed, two clocks, and bounded counts. The artifact
freshness probe does not read content and does not stand for a work outcome. The operator declares event failure types. The observer parses only structured
enum fields and does not scan free text for keywords, and raw content never enters the DTO. Config-path-only fields and parser fields are excluded. The artifact
path and why/error are bounded display text. They may contain paths and are not scanned for paths or secrets. BAT connect coordinates and pending enrollment are explicitly excluded. The Hub derives
the judgement, but its input may contain machine evidence that was not independently verified. An active judgement must agree with the fleet state. A retired
judgement keeps its diagnosis with `affects_fleet_state=false`. The judgement reason, up to 100 finding messages, and the state-history
reason are bounded display text only. They are not parsed and not scanned for paths or secrets, so the text may keep embedded paths. Known dedicated secret fields
are excluded by the DTO structure. The pending ticket HTML reads the existing typed operator contract. The BAT HTML reads the coordinate-bearing `MachineConnect` v1 BFF projection. The machine detail HTML no longer has a raw Store bridge.
Machine detail HTML has an independent verification section for the jobs it lists. For each job a verifier reported on or was
assigned to, it shows the verdict, the row count, live producers and each assignment's state, read from the same job evidence
contract as `GET /v1/operator/jobs/{id}/evidence`, and it links to that job's own section. The machine detail and machine evidence
APIs still do not carry this, so a script reads it per job, and detail as a whole stays marked `△`. Jobs and stable promotion
already use the independent verifier.

Machine evidence v6 is shared by the HTML detail, `GET /v1/operator/machines/{id}/evidence`, and
`machines evidence` through `operator.Service.MachineEvidence`. ⚠ Since v5, systemd units have
`measured`/`reason`, which separate "systemctl could not be asked" from "systemctl says this unit does not exist". Since v6,
CLI tools have `process_scan` (`complete`/`restricted`/`unavailable`, where an empty string means an
old agent that does not send this field yet). It makes "did this round's process scan itself finish" a typed value instead of a sentence.
`process_scan` is a closed enum string, in the same class as `path_source`/`daemon_reach`, and it is not in the evidence text
policy table. A strict client rejects the whole document on a value it does not know. ⚠ Never write `present ⇒ process_scan == complete`.
A PATH hit sets `present=true` regardless of what `/proc` can see. The systemd observation and the journal both have
the observer agent under the machine bearer as their producer, but they are still different evidence types. Systemd publishes only the bounded
unit/name, present, active/sub state, active-enter, restart count, and the agent/Hub clocks. The volatile MainPID
is excluded by the Store DTO structure itself. `systemd_state_is_work_outcome=false`, so active/running must never be taken as work success.
The producer of the run summary is OpenClaw.
OpenClaw first writes it into its own sqlite, and the observer agent then relays it under the machine bearer. The producer of the journal is the
observer agent, which reads it from `journalctl`. The Hub verifies neither part independently, so the DTO fixes
`independent_verifier=false`. It also uses two booleans to keep apart the facts that the journal already had secret-shape redaction on the agent side and that the summary has no
redaction step at all. All free text may only get an invalid UTF-8/control/Cf scrub and per-field byte
truncation. It must never be parsed, scanned for keywords, or used to derive state or outcome.

OpenClaw observations and CLI tool rows are also produced by the observer agent under the machine bearer. The DTO keeps
the version sources separate (CLI/gateway/upstream/running/package JSON and others) along with `version_sources_disagree`. The Hub does not pick one source to pose as the
canonical version. An unsupported `version_raw` is bounded block text that is only displayed, never parsed. Dedicated host paths for the unit/binary/runtime/
release/DB and process PIDs do not exist in the Store/API DTO. Only existence, counts, writability, restarts,
the clocks of each part, and the `same|different` relationship that the agent first derived from the path coordinates are published. These relationships are not paths the Hub
rebuilt. The bounded reason/raw text is also not scanned or masked for paths, PIDs, or secrets, and the contract must state this limit.

Credential rows are also produced by the observer agent under the machine bearer. The status keeps six enum words and the verification
method. `configured` means only that the expiry time in the local file has not passed. It is not session validity. The DTO keeps the bounded note/error,
the file/refresh/expiry clocks, the Hub observation clocks, and an append-only refresh history. For the active account it returns only
`active_account_selected`/count, never an identifier. Tokens, hashes, and other secret-bearing fields do not exist in the Store/API DTO.
`refreshes_seen` counts new file times whose first observation is `configured` or `expires_soon` and shows a newly available or later expiry or refresh time compared with the preceding file.
The device's `file_mtime` describes its current file. Each peer's `file_mtime` describes its most recent qualifying renewal.
Only active peers with at least one renewal for the same provider and a usable sign-in appear.
The latest report received by the evaluation time must be readable and show `configured` or `expires_soon`. Any reported `expires_at` must be later than the evaluation time.
Each row lists at most six peers. A shared provider does not establish that the devices hold the same ticket.

The console and CLI use the credential source to distinguish an invalid saved sign-in from a failed provider request.
Machine evidence and changes carry `failure_source` on failed credentials from `claude-automation` or `agy`.
This field explains the status.
It does not create a change event or enter `changed_fields`. No other source value is disclosed.

Occupancy rows aggregate only rounds that really finished, from the Hub's append-only `ticket_occupancy_observation`. They do not read processes or credential files.
The OpenClaw task log is the producer, the observer agent is the relay, and the Hub is the aggregator. provider/source keep the upstream text as it is, without normalizing,
and errors are only counted, not classified. The profile ID, session/occupant evidence, job/model, tokens, and the raw error never enter the DTO. Each
provider/source lists at most six agents and returns an exact total/truncated. The latest OpenClaw DB scan also lists
`rows_seen`/`rows_without_provider` and the agent/Hub clocks. When the format cannot be trusted, it uses `observation_invalid` and never fills the gap with a guess.

This DTO fixes four meanings that must not be merged. (1) `lines_are_lower_bound` means the agent hit the source line cap, while
`EvidenceText.truncated` means the Hub hit that field's byte cap. (2) `read_failed=true` plus `err` means nothing was heard, which differs from
a quiet source that was read successfully with `lines=0`. (3) `units_without_journal` means this round did not collect it, not that it was quiet. Bytes that arrived
but whose payload cannot be decoded are counted separately as `undecodable`. (4) OpenClaw `status=ok` means only that the round ended and produced text. The DTO fixes
`status_is_outcome=false` and `terminal_outcome_recorded=false`. The existence of the OpenClaw observation and of the DB section
is tracked separately with `observed`/`db_observed`, and every list returns a truthful pre-limit total/truncated.

For an active registration in identity conflict, an administrator previews with
`POST /v1/operator/machines/{id}/identity-preview` and applies with `PUT /v1/operator/machines/{id}/identity`.
Device actions and `machine identity` use the same service. A review without a choice proposes the most recently seen hint. Accepting always names the hint to keep.
Without a conflict, preview and acceptance return HTTP 409 `IDENTITY_NO_CONFLICT`. The CLI names the device or repeats the supplied target and reports that nothing changed.
The digest binds the device, display name, declaration, choice, all hints and the last report time and count
of every other hint. Reports from the chosen identity leave the review valid.
The exact display name, reason, digest and idempotency key authorize one decision, registry update,
`identity-accept` audit entry and receipt in one transaction. Hint history stays intact.
The device receipt shows the current account username or, if absent, the stored principal.
Audit and timeline show the operator, accepted hint (scrubbed to 256 bytes on read) and reason.
The audit record retains the stable principal. Its success detail lists every identity in the order shown at acceptance, with first and last report times in UTC, report counts and the kept choice. Equal times appear once. An identity known only from registration has zero reports and no report time.
The timeline and its CSV export include this detail on the acceptance row, even when no health transition was recorded. Replaying a decision returns the original receipt without adding another entry.
The latest decision by write order keeps its chosen hint active alongside the registry declaration
and any identities reported since that decision. A second active identity restores the conflict
before workload recovery is evaluated, even when its receipt time predates the decision.

Devices > Lifecycle uses the same structure. `GET /v1/operator/machines/{id}/lifecycle`,
`POST /v1/operator/machines/{id}/lifecycle-preview`, and
`PUT /v1/operator/machines/{id}/lifecycle` share `operator.Service` and the one canonical Store
writer. The web console enters the preview/confirm page from machine detail. The old
retire/unretire POST stays only as a stable adapter to the same apply. The CLI `machine lifecycle` normal mode goes over HTTP with
deterministic discovery. Only an explicit `--db` can call the same service directly, and only when the Hub is fully stopped.
The read returns `active|retired`, a separate `lifecycle_revision` / `ETag`, the denominator, the channel, whether a
credential and a pending ticket are kept, and whether verification and redemption are allowed right now. It never returns the legacy `expected` or a secret/hash.
The preview binds these impacts, the exact revision, and the number of non-terminal jobs. It also returns
`open_agent_session_count`, which only means the number of terminal sessions open on this device at preview time. That number never enters the
impact, the preview digest, the apply response, or the immutable receipt, so a device being retired cannot make the
preview stale by opening and closing sessions. A retire preview also returns `attention_items_closed`, the device's open
Attention items at preview time, and `attention_items_quiet`, those of them acknowledged or deferred; neither enters the digest or receipt.
Retirement closes every open item and ends its decisions in the same transaction, and a restore reopens none: a finding still present opens a
new item after five minutes. A retire preview also returns `queued_jobs_withdrawn`: the device actions queued for the device
(sync device data, collect diagnostics, the diagnostic job) that it has not claimed. Retirement ends them as `rejected` in the
same transaction, and the count does not enter the digest or receipt. active→retired is refused with the `nonterminal_jobs`
blocker when any other non-terminal job exists, because the agent loses authentication as soon as the device is retired. A
preview that counted a queued device action becomes stale when the device claims it.

Retire blocks machine bearer authentication and redemption of an unexpired pending enrollment ticket, and it ends the
terminal sessions that are still open at apply time. The number shown in the preview does not promise that exactly that many sessions end at apply time. Retire keeps the
registry row, history, channel, credential, and ticket. So restoring to active is also a high-risk change. The kept
bearer may pass authentication again at once, and an unexpired ticket may be redeemed again. Both directions require
a reason, exact display-name confirmation, a preview digest, the expected lifecycle revision, and an
`Idempotency-Key`. A real transition commits the projection/revision, an append-only lifecycle event, the immutable
receipt, and the original structured audit in one transaction. A no-op leaves only the receipt/audit, does not increase the revision,
and creates no event. Both successful and refused replays use the original verdict and do not reinterpret later state. This
contract has Store/service/API/strict-client/Web/CLI contract tests, and `c91695b` passed live acceptance (the real-device record is a private working note and is not in this public repository).

Renaming in Devices changes the **Hub registry display name** and leaves the remote hostname unchanged.
New names for tickets, join approvals and renames must fit in 1–256 UTF-8 bytes. The console shows the byte count while editing. Confirmations still require the full current name.
`POST /v1/operator/machines/{id}/display-name-preview` and
`PUT /v1/operator/machines/{id}/display-name` lock the target by its immutable machine ID. The preview digest
also binds the current name, the new name, and the fixed impact, and the apply requires the operator to type the current name exactly. If the current name changed before the apply,
the apply is refused as a stale preview or a confirmation mismatch. The new present state is never reinterpreted as the old decision.

⚠⚠ The display name is also the match key for expectation rules and the metadata of unredeemed enrollment tickets.
So after a successful rename, name-based expectations naturally match the new name. The Web, CLI, and JSON
previews must say so. The labels of all unredeemed tickets bound to the same machine ID are updated in the same transaction,
and neither the token plaintext nor its hash changes. Otherwise the existing redemption path would refuse them because the ticket name would not match the registry name.
If any one of the registry name, the pending-ticket labels, the immutable idempotency receipt, or the structured audit is missing, the whole write
rolls back. The machine ID, machine bearer, agent, device hostname, channel, and active/retired lifecycle
all stay unchanged. Both active and retired registry rows can be renamed.

Editing registry notes in Devices is another Hub-only mutation. Notes live only in
`machine_registry.notes`. They never become machine configuration, never dispatch a job, and never require the agent
to report back. The preview digest binds the immutable machine ID, the current display name, the old notes, the new notes, and
the fixed impact. The apply also requires exact current-name confirmation, a reason, and an `Idempotency-Key`, and it uses a CAS on the
old notes to block concurrent updates. An empty string is an explicit intent to clear. The CLI must not read a missing `--set`
as a clear. Both active and retired rows can be updated.

⚠⚠ Notes are free text written by people. The audit and the immutable idempotency receipt must prove who updated or cleared them, when, and why,
but they must not copy the notes' content. The receipt stores only whether notes existed before and after the change.
The audit detail stores only the named action and the unchanging impact. The canonical request digest still binds the exact content,
so reusing a key with different content conflicts, and a successful replay does not need the free text in a permanent receipt.

The Jobs read slice follows the same `UI adapter → operator service ← HTTP API ← CLI` structure. It adds
`GET /v1/operator/jobs`, `GET /v1/operator/jobs/{id}`, and the global HTML `GET /jobs`. Web SSR
shares the in-process service. `job list`/`job show` go over HTTP with deterministic discovery by default, and only
an explicit `--db` can enter the stopped-service fence. The list cursor binds the filters and the per-traversal
creation ceiling of the first page, so later pages never include jobs inserted after it. This is still a **creation-ceiling live keyset**,
not a snapshot. The state, lease, and event/verification counts of existing rows can change between pages, and state-filtered
membership can also move across pages. A cursor applies only to a continuous traversal within the same ledger generation. After stopped
maintenance, a restore, or a manual `VACUUM`, discard the old cursor and start again from the first page, because the hidden rowid
is not a durable generation token.

Operator JSON uses a separate safe projection. desired returns only identity/scope/resource metadata, event
returns only sequence/phase/time, and verification returns only limited result metadata. The desired spec, raw event payload,
verifier command, stdout/stderr, free-form detail, and lease token are always omitted, and the safe Store query
does not select raw content columns. Writes of agent event payloads and verification excerpts are capped at 64 KiB, and verification
commands at 16 KiB. HTML job detail no longer has a raw Store-model bridge. The desired spec, the verifier
rule/command/output, and the rejection code/detail decoded from the raw event payload are disclosed by the `schema_version=6` typed evidence DTO of `operator.Service.JobEvidence`
(scrubbed, each field truncated to its self-reported `max_bytes`, with bytes/truncated/issues, and 1..100 items per part).
`GET /v1/operator/jobs/{id}/evidence` (exact `view`) and `job evidence` return the same document. The raw payload returns only its byte count.
The producer of events and rejections is either the machine's executor agent (under the machine bearer lease) or the Hub scheduler,
which produces `DEPENDENCY_FAILED` from the dependency graph. Agent callbacks do not accept this Hub-only code.
New event/verification rows atomically store the producer ID/kind, role, authority, and row provenance. Verification also stores
`provenance_recorded=true` and the Hub received_at. The migration does not invent a receive time for legacy rows, which keep
`provenance_recorded=false`/`received_at=null`. `MarkSucceededIfVerified` also does not accept verifier-role-only evidence
in place of executor evidence. The DTO also has an `independent` part (the eight verdicts, the verifier identity, two clocks,
the Hub-computed `digest_matches_job`/`version_matches_job`, and the expected/observed version).
`independent_verifier` is computed from the job's number of live producers, not a constant.
The live ledger already has independent verification from agent-03's `fleet_peer_agent`, produced with a different bearer, on a different host, over a different SSH path.
Executor provenance is still the original machine bearer, and neither part replaces the other.
The noop diagnostic is already a canonical operator operation. The Diagnostics web page, two operator JSON mutations,
and the `job create --kind noop` HTTP CLI share `operator.Service.CreateDiagnosticNoop`. The preview binds the machine
name and lifecycle, `jobs_enabled`, active-job occupancy, the timeout, and the fixed `{"kind":"noop"}` spec. It shows the OpenClaw
revision without binding it, because every OpenClaw deployment and every noop in the fleet moves it. The apply uses a typed
display name, a reason, the preview digest, and an idempotency key to create the desired state, job, receipt, and audit atomically.
The per-machine bearer boundary of the agent claim/lease/event/verification/complete/reject callbacks is unchanged.

The ninth remote action in Devices is "sync device data". The noop is not renamed. The first minimal slice only builds a fixed
`device-sync` v1 executor and a capability handshake. The spec has no command/path/URL/free text, the resource is fixed
as `device/sync` with `irreversible=false`, and the timeout is 1 to 300 seconds. The agent states
`device_sync_v1=true` explicitly in its check-in. The Hub stores it bound to that exact check-in and returns a readiness receipt from the same latest check-in. An old agent
stays null, and the Hub never guesses from a version string. Executor evidence only says the sync request was accepted. Only after the Hub confirms the job's terminal state
does it schedule the existing observation loop, which does not mean that a new observation has arrived. The public preview/apply and the Devices entry point are not
built yet, so no such job is created for old agents today. The threat model, recovery, and the gates for turning it on later are in
[DEVICE-SYNC.md](DEVICE-SYNC.md).

Deployments now use the same structure as well. Safe list/detail, create preview/apply, and the
preview/apply of continue/retry/abandon are all owned by `operator.Service`. The web console has five submenus: All, Active,
Paused/Stuck, Finished, and New. The HTML adapter no longer receives the raw spec/created_by.
The CLI normal mode calls the same 10 JSON operations with deterministic discovery. Only an explicit `--db`
enters the stopped-service fence and calls the same service directly. Every apply binds a canonical lowercase
`sha256:` preview digest. An existing deployment also does a CAS on the control revision and on the opened batch, which is at least 1.
When the control revision is already at its maximum, or is negative in the ledger, no increment is allowed. The deployment, desired state, jobs,
Hub event, idempotency receipt, and audit commit in one writer transaction. A replay with the same key/body
uses the original verdict and does not depend again on today's artifact or fleet state. Create apply must list all six planning fields in JSON:
channel, version, artifact, batch, timeout, and irreversible. A missing or null field,
or an explicit `0` for batch/timeout, cannot borrow a domain default to get another canonical spelling. The OpenClaw spec artifact and the job template
digest must match in the writer transaction of the initial create and of every delayed batch opening. A split-authority ledger
can only finish or abandon and can never grow another job. A successful replay must match the canonical success receipt. It rechecks the
typed channel/version/deployment confirmation against the original request digest, then checks the complete durable
deployment/job/target graph and exactly one original success audit. Retry also rechecks the whole terminal, material-coherent
ancestor lineage. A refused replay checks only the canonical rejection code/detail and exactly one original failed audit.
Today's deployment or fleet state never changes a historical verdict. A corrupt or orphaned cache is never replayed.
The `job_id` of an opened target must also be globally unique, and the job's machine/desired/revision must match the
target/deployment. In the other direction, every job under the deployment's own `desired_id` must link back to exactly one
matching target of that deployment. The graph also requires that the desired state's channel/resource/revision identity
still matches the deployment, that every target machine still exists, that the job state is a known value, and that a terminal state
has exactly its `terminal_at` evidence. The preview projection and every writer
transaction that opens a new job or releases an owner recheck all of this. Owner admission also scans every deployment-owned non-terminal job on the same resource.
Damaged work, legacy work with a wrong link, or work hidden behind a finished row can never get a second execution authority. A delayed batch/Continue, Retry, promotion, or cached-success evidence
that opens jobs again also checks each linked job's
artifact digest and OpenClaw spec one by one. A fresh finish-only Continue/Abandon does not depend on material that has been withdrawn. Promotion rechecks
the stored batch plan for every generation of canary attempt. An old ledger that exceeds the batch-size blast radius can never become evidence for promotion.

A normal HTTP mutation from the CLI must have an fsynced private recovery receipt before apply.
The receipt binds the complete request, the key, the reason, the CAS pointers, and the one normalized Hub authority.
`--recovery-file` can only replay the original action exactly as it was and does not accept a different set of request/transport flags.
The receipt can be deleted only after the whole result is written out. Otherwise it must be kept.

Artifacts/Updates use the same structure. The catalog list is a bounded no-follow metadata inspection,
and matching bytes may only be called `available_unverified`. Only artifact detail computes the full
SHA-256 on an already opened descriptor and returns `ready`. Detail and deployment preview/apply share a single-directory hash rate limit and caller cancellation.
A broken sidecar, an orphan, or a replaced tarball is its own unavailable/invalid evidence
and cannot wash the whole catalog to zero. The safe projection does not return the filesystem path, the upstream tarball URL, or the fetched-by
identity. The Updates service combines, at the same evaluation instant, this metadata-only catalog, the channel members,
the last observed version with the Hub receive time, the latest deployment, the rollout plan, and the stable promotion gate. It does not build a separate
update writer. A historical observation without a freshness threshold must never be marked current.

Artifact intake accepts only exact `openclaw@semver`, `node-runtime@major.minor.patch`,
`hermes-agent@major.minor.patch`, `claude-code@major.minor.patch`, `codex@major.minor.patch`, `grok@major.minor.patch`,
`bat-server@major.minor.patch`, and `antigravity@major.minor.patch`. The OpenClaw production origin is fixed as
`https://registry.npmjs.org`. Node runtime always reads the official
`SHASUMS256.txt` from `https://nodejs.org`, pins six archives (Linux/Darwin `.tar.gz` and Windows `.zip`, x64/arm64), and builds a
deterministic multi-platform bundle. Claude Code always reads the official `manifest.json` from `https://downloads.claude.ai/claude-code-releases`
and pins six binaries (linux/darwin/windows, amd64/arm64). Codex always reads the official release from
`https://releases.openai.com/codex/releases/<version>/release.json`, requires
`tag_name` to be `rust-v<version>`, and pins six
`codex-package` archives (linux musl, darwin, and windows msvc, each amd64/arm64) and `codex-package_SHA256SUMS`. Hermes always resolves the exact official image tag on Docker Hub, pins the upstream index digest
and the complete Linux amd64/arm64 OCI descriptor closure, and then builds a deterministic multi-platform OCI bundle.
Grok always takes the exact `@xai-official/grok` and its six `@xai-official/grok-<os>-<cpu>` platform packages from `https://registry.npmjs.org`.
BAT Server always reads an exact release of `tony1223/better-agent-terminal` from `https://api.github.com`, refuses drafts and prereleases,
and takes only the linux amd64/arm64 assets. Antigravity reads six per-platform manifests, each naming only the version upstream publishes now, from
`https://antigravity-cli-auto-updater-974169037036.us-central1.run.app` and downloads the official files from `https://storage.googleapis.com`.
A request cannot change the origin, the redirect policy, the proxy, or the max-bytes policy. The proxy comes only from the Hub process's `HTTPS_PROXY`, `HTTP_PROXY`, and `NO_PROXY`. The preview fixes the upstream
identity, and the apply rereads the metadata before a durable enqueue. The private typed source plan is passed as canonical JSON only at the Store/worker
boundary and never enters a public DTO. The operation, the idempotency receipt, and the original audit share one
transaction. Before READY, the Hub only cleans up stale temp files and rotates every running authority, and runs no
upstream I/O. After READY, the single runtime worker first reclaims running work oldest first and then keeps claiming the queue.
A run token fences progress and terminal writes from an old worker, and an unfinished terminal write is reclaimed safely
in the next round. CLI HTTP enqueue also first creates an fsynced private recovery receipt with `0700`/`0600`.
A 5xx or transport ambiguity accepts only a replay of the original request, and a definite 4xx refusal completes the receipt cleanup.
Queued or running artifact fetches are also part of the rollback compatibility gate, so a durable intent that is still in progress
is never left to an old binary that does not understand this table or the worker protocol.
The eight Apps submenus (Overview, OpenClaw, Store, Profiles, Assignments, Artifacts, Fetch, and Operations)
and their detail/actions all consume these native services. Store/Profile/Assignment share one
artifact-aware operator service. It builds fixed Node/OpenClaw/Hermes/Claude Code/Codex/Grok/Antigravity/Linux BAT Server manifests from verified material.
OpenClaw is bound to an exact published Node. OpenClaw and Hermes exclude each other and both belong to the `primary-agent-runtime` exclusive group.
Profile preview verifies the bytes again. Assignment preview resolves the whole dependency graph, and apply creates the
dependency-ordered desired states, jobs, edges, idempotency receipt, and audit in one transaction.
An apply of a different profile creates the next append-only assignment with `supersedes_assignment_id`. The endpoint adapter
handles the OpenClaw ↔ Hermes stop/disable, enable/start, runtime identity check, and failure recovery.
The `jobs_enabled` creation gate for profile assignment and the noop diagnostic uses the check-in that is latest in real time
(instant) after strict RFC3339 parsing, not the `received_at` string that is largest in dictionary order. Parsable offset forms take part
in the comparison normally. The gate does not use the device-sync contract, which is canonical-strict over the whole history, so old rows that do not affect the result cannot block
a valid operation on an existing live route. If any `received_at` cannot be parsed, the gate always fails closed, because skipping it could let an older
enabled row win. Both preview and apply refuse and create no authority row. Preview is still an autocommit
read, with no new transaction.
Web, operator JSON, the strict Go client, and the HTTP CLI share the same preview/digest/apply contract. The CLI
creates a private canonical recovery receipt before the mutation, and it replays the original request exactly on an ambiguous response.

The current production surface is fixed at
492 operations (38 non-operator + 454 operator; 217 operator JSON + 237 HTML/BFF/CSV/download), and the exact auth tally is
`view=173`/`operate=54`/`admin=227`. This is a contract fixed by the manifest test. The real-device record is a private working note and is not in this public repository.

`GET /v1/operator/ai-policy/helper-install?machine=ID` is an Admin read with `Cache-Control: no-store`. Supply only `machine`, once, with a nonempty ID and no surrounding whitespace. The response includes the platform, file name, size, SHA-256, signed URL, expiry, shell and install command.

`GET /v1/ai-policy/helper/{target}` accepts only `expires` and `sig`, once each. The Hub checks the target, expiry and signature, then verifies the file size and SHA-256 again. Refusals return HTTP 404.

The admin center's navigation language is a browser presentation preference, not fleet state. The top right holds a same-origin form,
`POST /preferences/navigation-language`, which accepts only `zh-Hant`/`en` and stores the choice in an HttpOnly, SameSite=Lax,
Path=/ cookie. The return location must be a single same-site request URI of bounded length with no control or format characters.
GET and HEAD pages retain the current path and query. Switching languages during review returns to the form by GET.
Action results and refusals use the local back link’s path and query. A POST response without a valid return page uses `/`.
An Attention preview or refusal returns to the queue with the valid device filter, or to the fleet queue if the filter was refused.
A malformed form or unsupported language returns HTTP 400 in the current language with console navigation.
The back link uses the single validated return location or `/` if none is available. The preference stays unchanged.
This `view` route writes no fleet data or audit record and creates no third language fallback. It is the only
unsafe `view` route that the startup check allows, and a cross-site POST is still refused before the handler. Without a cookie, the language comes from `Accept-Language`.
`en` selects English, `zh-Hant`/`zh-TW`/`zh-HK`/`zh-MO` select Traditional Chinese, and `zh-CN` and other languages are skipped.
When none of them match, the language is English. Responses carry `Content-Language` and `Vary: Cookie, Accept-Language`. Both languages cover the
product bar, workload/resource navigation, breadcrumbs, and the document title. Every console page is registered in
`localizedTemplates` in `internal/web/locale.go`, so its main content follows the request language as well. Every word on these pages comes
from the message catalog in `internal/web/locale_catalog.go`, every key has both languages, and tests block text written directly into these
templates and fail when a page template is left out of `localizedTemplates`.

Retention maintenance shares one operator service across the web console, operator JSON, the strict client, and the HTTP-first CLI.
Status lists the active policy, the revision, and the latest cleanup. The preview fixes the Hub
evaluation time, the policy to the second, the revision, the exact boundary/deleted/protected-newest counts for ten tables,
and `DELETE N ROWS`. The apply recomputes the same preview, fails closed on a stale scope/revision, and commits the deletion, the per-table retention ledger, the immutable idempotency receipt, and the structured
audit in one transaction. The Hub prunes `ai_usage_windows` and `ai_usage_batches` independently after 90 days by `received_at`, keeping all rows at each device’s latest receipt time in each table. A zero-row preview creates no apply action. An explicit direct DB still has to pass the stopped-service writer fence.

`ai_usage_alert_settings` stores one tenant policy and its revision. The minute sweep closes open episodes on retirement and prunes `ai_usage_alert_episodes` more than 30 days after closure. Each new reservation prunes `ai_usage_alert_reservations` older than 48 hours. Both machine tables appear in AI usage disclosure.

Audit read is shared by `/audit`, `GET /v1/operator/audit-events`, and `clawctl-hub audit [list]` through
`operator.Service.ListAudit`. The output uses an explicit safe allowlist. A malformed time or result is kept as evidence with `null` plus `issues`.
Invalid UTF-8 and Unicode control/format characters are replaced and listed in `altered_fields`. All exact filters
and the last writer sequence are bound into the opaque cursor, and the first page also fixes a creation ceiling. `matched_total`
is the number of matches before denial sampling. By default only the latest 50 `operator-denied` rows of the traversal are included, and only an explicit
`denials=all` shows them all. This is a live keyset, not a snapshot. Unsafe denials also have a bounded ring of the latest 1000 rows,
so after a restore, a VACUUM, or a ring deletion, an old cursor cannot be treated as a durable generation token.

A positive decimal `audit_id` (CLI `--audit-id`) selects one entry within the other filters. Each entry carries the current `machine_name`, or `null` when unavailable. Links from individual timeline actions end in `#audit-<id>`. The matching row appears above the filters with **Actions (select any)** collapsed. **View surrounding entries** keeps the device and period.

When operator actions are incomplete, the timeline links to `/audit` with `machine_id`, inclusive whole-second UTC RFC 3339 `from` and `to`, and `denials=all`. The link covers every action and allows paging. The timeline CSV appends one `incomplete` row per affected source at the window end, with the source label, English guidance and empty detail. Only the operator actions notice includes an evidence path, the same Audit link. Event totals exclude these rows.

For `service-token-list`, an empty subject means **All service tokens**. The store and client require `empty_subject` only for other actions with an empty subject. The console translates the issue codes in `issues` into the selected language.

The console uses the same action and source labels in the audit log and device timeline. Finding decisions use the Attention title and the recorded subject. Expand **Identifiers** for the original target. Stored detail stays in its original language.

The `action` filter and the `unknown_action` mark on a row both come from the canonical action directory in `store`.
**When you add a new audit action, change the write side and this directory together.** Missing the read side causes no compile error,
but every row that action writes is marked as evidence the product does not recognize, and no filter can find it
(`945e198` fixed this for `verification-assign`, and a test now compares the declarations with the directory).

Changes read is shared by `/reports/changes`, `GET /v1/operator/changes`, and
`clawctl-hub report changes` through `operator.Service.ListChanges`. Registry create/retire/unretire
and Hub state history are shown transition by transition. Agent observations show only the `(from,to]` endpoint delta
and explicitly do not claim the sequence of events in between. The default window is 24 hours and the longest is 30 days. All membership and order use the Hub-owned
receipt/transition time. The agent's `measured_at` is an untrusted coordinate shown separately. The cursor binds the exact filters,
the window, the evaluation instant, and every append-source/retention ceiling. If retention shifts the traversal, the read
fails closed with `410`. The Store pushes the exact filters down first, and after filtering, the traversal's `total`/`matched_total` must be
equal. Kind counts also count only that set. Each read checks at most 250,000 observation window rows, 250,000 malformed timestamps per selected
source, 10,000 endpoint keys, 10,000 transitions, 32 MiB of candidate
metadata, and 32 MiB of endpoint payload. An oversized read returns `422`. When both read slots are in use, the request waits up to two seconds for a slot.
Cancellation ends the wait. If both slots remain occupied, the API returns `429 CHANGE_READ_BUSY`. The 10-second read deadline includes the wait.
A timeout returns `503 CHANGE_READ_TIMEOUT`. Both responses include `Retry-After: 1`. The console keeps its navigation and links **Try again** to the same request URI. The typed safe DTO never serializes the Store payload directly and never outputs hostname/account/path/PID/argv or
free-form note/error/reason. Non-public credential/CLI/systemd subjects are always masked the same way and cannot be queried.
The systemd `present` field has three states. `true` means the unit was measured as existing. `false` always comes with `measured=true`
and means that systemctl answered explicitly that there is no such unit. `null` comes with `measured=false` and means that this round got no answer
from systemctl (including old agents that do not send `measured` yet), and that cell also outputs no `restarts`.
⚠ When `present=true`, `measured` is always null. `model.Unit` has no `Present ⇒ Measured`
invariant, so projecting `measured=false` would turn an old agent's zero value into "not measured". The agent's reason text
never enters this DTO. When a field or the meaning of a field in the public change DTO changes, `ChangeReadSchemaVersion` must go up
(it is 2 today). The cursor binds the same constant, so raising it also rejects old cursors and requires a new query.
Retention, the registry/state transition migration, and malformed or unplaceable timestamp coverage are all part of the response
contract. A source that the exact filters exclude, and that is therefore not read at all, is listed as `not_applicable`. The current-span
projection of state can be overwritten within the same second, so Changes reads only the
append-only transition event ledger that a trigger maintains. An upgrade backfills surviving spans, but it stays partial for same-second values that vanished before the upgrade.

The AI usage report at `/reports/usage`, the machine page, `/reports/usage.csv`, `GET /v1/operator/usage`, `clawctl-hub report usage` and the operator agent tool `usage` share `operator.Service.UsageReport`. The report index uses schema version 7 and the usage response uses version 2. The report covers 1 to 30 calendar days in the usage day zone including today, default 7. The API returns one row per active machine. Selecting `machine` returns that machine with daily rows, newest first. An expected source without data or a scheduled run without a token count makes the total partial.

The report gives `settings_revision`, inclusive `first_day` and `last_day` in `zone`, and per-machine budget, rate and stall lights. `GET /v1/operator/usage-alerts` reads the six settings with View. Admin previews at `POST /v1/operator/usage-alerts/preview` and applies at `POST /v1/operator/usage-alerts` with `Idempotency-Key`. The console at `/tenant/usage-alerts` and `clawctl-hub usage-alerts` share the preview, revision check and `usage-alert-settings` audit action.

Ticket usage read is shared by `/reports/tickets`, `/reports/tickets.csv`, `GET /v1/operator/tickets`, and
`clawctl-hub tickets` through `operator.Service.ListTicketsContext`. The query is a transaction snapshot over a fixed
`[from,to]` of the Hub's `received_at`, 7 days by default and 30 days at most, and it can drill down exactly with a SHA-256 opaque provider reference.
The console keeps the requested 1–30 days selected when applying filters and exporting CSV.
Before it materializes rows, the Store fixes limits of 250,000 candidate rows and 32 MiB of evidence bytes. The operator DTO then fixes
100 providers, 50 machines per provider, 50 agents, 5 error variants, and 256-byte identity and 2048-byte
error text. All text uses the shared scrub/truncation metadata. Finished rounds and successful verification are kept apart, and when the check-in rate is below 80%,
scheduling eligibility is false. The web console, JSON, terminal, and spreadsheet-safe CSV all read only this typed projection.

Data disclosure is shared by `/tenant/data`, `/machines/{id}/data`, `/machines/{id}/data.csv`,
`GET /v1/operator/data-disclosure`, `GET /v1/operator/machines/{id}/data`, `clawctl-hub data`, and
`clawctl-hub machine data` through one catalog. It answers "what does this Hub hold about this device".
20 data categories cover 70 tables with device data. In 10 categories, some or all rows expire by age.
The catalogue lists source, contents, free text, retention, effect of retirement and a page for each category.
It covers both databases, including dependent and shared data. Each table counts once.

- The **Error records** category includes device warnings and errors after Hub redaction, one row per fingerprint and device timestamp. The Hub stores up to 240 records per device in a rolling hour. It counts excess records and occurrences in one row per device and UTC hour. Records expire after 30 days from receipt and totals after 30 days from the start of the receipt hour, including the newest row.
- **Disk cleanup** keeps completed reports and pressure records for 30 days from creation and incomplete uploads for 24 hours. Each device and scope keeps up to 10 timer entries for 14 days, always retaining the latest. Cleared alerts expire 90 days after clearing. Canary results cover 90 UTC calendar days including today. A new notification reservation clears budget entries older than 48 hours. Growth samples expire 25 hours after receipt. Approvals, manifests, quarantine and restore records, expiry jobs, summaries, assignments, ownership, the last timer receipt, open alerts and latest mount rates have no age limit.
- **No-progress loop evidence** uses the current sampling window. When any device reports activity, the Hub clears samples at least one window old and stream baselines idle for more than 24 hours. Progress and resolution clear the corresponding samples. Episode history has no age limit.
- The **Assignments** category includes device readiness settings, the fleet readiness profile and the setup profile shared by Linux hosts.

The per-device view counts all rows. Only rows with a Hub time contribute to the oldest and newest times.
Six categories have a single cutoff. Check-ins, observations, ticket usage and silent failures protect the newest row in each group.
Health history expires after resolution or the end of a decision. The four categories with multiple periods list their individual rules.
Disclosure is read-only. Retirement deletes no rows and leaves retention in effect.

The enrollment report is shared by `/reports/enrollment`, `/reports/enrollment.csv`, `GET /v1/operator/enrollment-report`,
and `clawctl-hub report enrollment` through `operator.Service.EnrollmentReport`. It answers one question: did the devices we agreed
to manage show up? Opening a ticket means someone explicitly said "I plan to manage this device", and from that moment the row is in the denominator.
Every row in the registry falls into exactly one stage: managed, took the credential and never came back, waiting for it to arrive, ticket expired unused, no usable ticket, or
retired. The console, JSON, terminal and CSV give the same meaning and next steps for each stage.

The dashboard, device list and device header show "Waiting to enroll" only for a usable ticket.
For "Ticket expired unused" or "No usable ticket", retire the registration. A new ticket creates a new registration.
Restoring management lets the device reuse a valid credential or unexpired ticket it still has.

⚠ This report decides no fact on its own. "Has it checked in" reads the last check-in in the `machineSummariesFrom`
projection that the fleet list uses. "Has the ticket expired" reads the same SQL predicate that the device page uses,
`enrollmentTicketExpiredPredicate`. If each computed its own answer, the screen would show the same device with two
answers on two pages. An `expires_at` that cannot be parsed always counts as expired, the same rule as the redemption path. A device that has checked in but has no redemption time
cannot happen under the protocol, so it fails the whole report instead of being forced into some stage.

There is only one way out of the denominator: retirement. Neither revoking nor expiring a ticket makes a registry row disappear. "You said you would manage it, but it never came" is part
of the facts, and hiding it is exactly the shape of the bug where agent-03 was invisible for seven weeks. When the registry cannot be read in full (more than 2,000 rows) or the unused tickets
cannot be read in full (more than 5,000), both refuse to return an undercounted list, because an undercounted denominator looks like the whole.

⚠⚠ The denominator looks only at the lifecycle. Every row with `retired_at IS NULL` counts, and every row with `retired_at IS NOT NULL` does not.
The `expected` field that still exists in the old Machines list schema/response takes no part in verdicts, list recounts, the dashboard, the weekly report, or Hub
host identification. It must not become a second way for a device to leave the denominator quietly. The lifecycle read/preview/apply DTOs have removed that field,
and new immutable receipts use v2. v1 receipts can still be replayed strictly. Prometheus uses only `clawctl_machines_total` for the
unretired registry denominator. It no longer outputs `clawctl_machines_expected`, which had the same value but implied a different rule, and Grafana queries only the former.

The enrollment limit is shared by `/machines/enrollment`, `POST /machines/enrollment/limit-preview`,
`POST /machines/enrollment/limits`, `GET /v1/operator/enrollment-limit`,
`POST /v1/operator/enrollment-limit/preview`, `POST /v1/operator/enrollment-limit`, and
`clawctl-hub enrollment-limit` through `operator.Service.EnrollmentLimit`/`PreviewEnrollmentLimit`/
`SetEnrollmentLimit`. It answers "can this Hub take one more device", and it can change that answer: how many devices are in the registry now,
what the limit is, how many more can be managed, and what to do to manage more once the limit is reached.

⚠ The device count that the limit uses must equal the enrollment report's denominator, device by device. The two share one SQL predicate,
`enrollmentDenominatorPredicate`, and one Go projection, instead of each writing its own. If each computed its own count,
the screen could show "the report says 5" while "the limit says 4", and neither number could tell you which one is right. So revoking a ticket
or letting it expire never frees a slot. Only retirement does, the same rule as in the report section.

⚠ No limit set is not a limit of 0. A limit of 0 is a value you can really set, and it means that nobody may enroll any more devices. On screen, the two sentences
mean opposite things. Removing the limit is one upsert that writes `limit_set` as 0, not a deletion of the row. `revision` may only
move forward, and `revision` is the test for "is what you saw still the current one". A version number that could go backward would
make a long-expired preview valid again after the limit is set and then removed. Keeping the row also means that "who removed the limit, and why"
can be answered without searching the audit log. An empty count field must never be read as 0, and the count must never be trimmed with TrimSpace. A field that fixes its own
input would turn `" 4"` and `"4"` into two requests that look the same but have different canonical request digests.

Changing the limit goes through preview/apply. The preview digest covers "what to change it to", not "how many devices there are now". How many
devices there are is a fact the fleet changes at any moment, and putting it in the digest would invalidate a perfectly good confirmation whenever a device checks in.
Staleness is blocked by the `expected_revision` precondition, which is compared exactly on submit. The limit itself does not block a preview. Only
the actual ticket creation is blocked. That count happens in the same writer transaction as the ticket creation, because creating a ticket adds a registry row.

`clawctl-hub enroll-token --preview` shows the current and projected device totals, token lifetime and estimated UTC expiry.
The printed command carries the reviewed digest and a fresh request key. At the limit, the preview shows the count and limit and asks the operator to retire unused devices or raise the limit before previewing again. It offers no creation command.

At the limit, creating a ticket returns `409 ENROLLMENT_LIMIT_REACHED`. It is a fact about the fleet right now, not a malformed
request. The same body succeeds after one device is retired or the limit is raised, and a 400 would tell the caller to change a body that is not
wrong. A stale preview returns `412 ENROLLMENT_LIMIT_PREVIEW_STALE`. Every limit change and every enrollment that the limit blocks
leaves an audit record, including those blocked before anything is written to the store.

The software inventory is shared by `/reports/software`, `/reports/software.csv`, `GET /v1/operator/software-report`,
`clawctl-hub report software`, and the **Tool versions** card on the overview, through
`operator.Service.SoftwareReport`. It answers "what is installed across the fleet, which version each device has, and which devices lack it".
It reads only the `cli_tool` observations that the Hub already receives and adds no field that asks the agent to say "I did it" on its own.
The inventory headline on the Web, in the CLI and in JSON counts tools by distinct versions. Only tools with one measured version count as consistent.
Tools without a version include installed tools whose version could not be read. If all tools lack versions, the headline says “none with a reported version”.
Otherwise it gives the count with multiple versions, or the count with one version if there is no drift, followed by the count without versions when that count is positive.
The overview says “No tool versions reported yet.” when its table has no version values.
“Tool versions match.” requires at least one version and no tool with multiple versions.
When a tool has more than one version, the overview names it and the devices behind the newest version in the fleet,
one line per tool for up to three tools, then “+N more” and a link to the software inventory.
A cell that is behind shows its version, “behind”, and the newest version.
Each device the overview names links to the CLI tools on its device page. The software inventory's table of tools
with version differences names the devices behind in its next step, each linked the same way, and the device page's
CLI tools row shows “behind” and the newest version next to its version. All three read the same set of devices behind.

⚠⚠ The biggest danger in this report is not miscounting but saying too much. This Hub has no upstream version source. It does not know
the latest version of claude or what openclaw released today. So the only thing it can say is "the newest in this fleet is
X, and this device has Y", not "this device should upgrade". That second sentence needs a fact we do not have. When the whole fleet
is two months behind, this report is all green. That is not a bug. It is the limit of what the report can say honestly, and that limit ships
with the report (`SoftwareReportCaveat`) and is printed on the web page, in the terminal, and in JSON. Without that sentence, an all-green table would
be read as "everything is up to date".

⚠ A cell has six mutually exclusive and exhaustive states, all stated positively: same as the newest in the fleet, older than the newest in the fleet, cannot
compare, installed but the version cannot be read, not on this device, and never reported. The last two must stay apart. The first means "this device reported,
and said it does not have the tool". The second means "this device has never reported this tool". The next steps are completely different. One needs something
installed, and the other needs someone to look at that device's agent. Merging both into one "no" makes silence look like a known answer.
The same rule governs the summary line. When no device has a tool installed, the summary may say "none have it" only if every device has reported.
Otherwise it must give two separate numbers: how many devices do not have it and how many have never reported.

⚠ The denominator is the number of unretired devices in the registry, and it shares the same `machineSummariesFrom` projection as the enrollment report. Devices come from
the registry, not from observations. Letting observations decide which devices exist would make "the ones that reported" the denominator, and a device that has never
reported is exactly the one that most needs to be seen. Retired devices do not appear and do not decide "which version is newest". A tool that only a retired
device ever had is left out entirely. Keeping it would make every device in the fleet "never reported" for that tool, and that row would never turn green,
even though nobody is missing anything. The tool list is the union of subjects that have appeared in observations, not a hard-coded table (that table lives
on the agent side).

⚠⚠ Versions are always compared as dot-separated numbers, never as strings. In a real measurement, hub-01's grok reported 1.0.3 and agent-02's reported
1.0.13. A string comparison would say that 1.0.3 is newer, and the screen would tell someone to downgrade agent-02. If any part is not purely numeric
(`1.0.3-beta`), the versions cannot be compared. A version that cannot be compared neither takes part in choosing "the newest" nor is described as behind, because
a guessed "behind" would make someone change a device that is actually fine. Candidates must be sorted before one is chosen. The first version
ranged over a map directly, so when the map happened to yield the incomparable one first, the whole row's baseline became empty (measured as 1 failure
in 30 runs), and a light that is wrong now and then gets dismissed as noise.

⚠⚠ A cell has a second axis: does that version describe the copy that is actually running (`operator.ToolRuntimeOf`,
`schema_version=2`). There are seven mutually exclusive and exhaustive states. The copy whose version was measured is the copy that is running. A different file
is running. The running file is no longer on disk. A process runs it but cannot say which file it runs. Process detection
did not finish. No process running it was found. This observation says nothing about processes. The last four must stay apart. "A different file
is running" is a finding. "Cannot say which file it runs" is a fact about the Hub itself. "Process detection
did not finish" is this round's measurement boundary (`model.CLITool.ProcessScan` is not `complete`). "No process running
it was found" can be said only when the scan really finished. ⚠ Old agents do not send `process_scan`, so their cell still lands in
"not found". Scanning the `running_reason` sentence instead is forbidden here (`docs/PRODUCT.md` Foundation 2), so until the fleet
finishes upgrading, an empty value can only conservatively keep today's answer. If these were merged into one "does not match", the one case that needs a person to act would be
buried in a pile of "I don't know". This axis and `shadowed` are two independent axes and must never be combined into one boolean. `shadowed` asks whether
the PATH a person uses and the PATH the daemon uses resolve to the same file. This axis asks whether the file whose version I measured is the same file that the live
process is running.

⚠⚠ Measured on 2026-09-12 (5 enrolled devices, 6 tools, 24 cells with observations): 17 cells had something installed, and **not one cell** could say "the file
whose version I measured is the file that is running". In 4 cells a different file was running (the openclaw on hub-01, agent-02, agent-03, and
agent-04, each measuring `~/.local/bin/openclaw` (`/usr/bin/openclaw` on agent-02) while running
`~/.local/share/clawctl/openclaw/releases/<ver>/…/dist/index.js`). In 1 cell the running file was no longer
on disk (agent-02's agy measured 1.2.2, while the live process ran `agy.1787036247195252617.old`). 3 cells
could not say which file was running, and 9 cells found no process running it. The two versions of openclaw on the four devices happened to match today,
so the screen was right. That was luck, not a guarantee. If anyone runs `npm i -g openclaw@<new-version>`, the screen shows the new version at once, while
the old release is still what actually runs.

⚠ Only "a different file is running" and "the running file is no longer on disk" count toward `misattributed`
(`ToolRuntimeMisattributed`). "Cannot say" and "no process running it was found" do not. Counting "I don't
know" as a finding would turn every cell in the fleet into a to-do item, and then nobody would look at this number again. In the measurement, 12 of the 17 cells
fell into those two states. `misattributed` comes before version mismatch in both the summary line and the next step. The versions in those cells were measured on
copies that are not running, so comparing them to see "which is newer" compares files that nobody uses, and the version mismatch verdict itself
cannot be trusted yet. The same sentence is also printed on the **Tool versions** table on the overview. That is the page most people look at, and when a "Tool versions
match." table describes a set of files that nobody is running, the page becomes a reassuring lie.

⚠ This axis does **not** answer "which copy did the Hub put there". That needs knowledge of the Hub's own install layout, and the agent does not yet
put "this file is under my release directory" into its observations. Having the Hub match path shapes would be guessing. For a node CLI, `running_exe`
is always `/usr/bin/node`, which says nothing about which copy is running. So only
`running_script`, or a `running_exe` that really matches this tool's own install path, counts as saying which
file is running. An exe that does not match counts as "cannot say", not as "a different file". Calling an interpreter a second install would tell someone
to remove a file that does not exist. "No process running it was found" is also not stated as "it is not running". The agent encodes "cannot read
/proc", "restricted view", and "scanned and really found none" as one prose sentence, and judging state by scanning strings is forbidden.

The version can be what the tool says about itself, or it can be read from `package.json`. The latter must say clearly that the tool itself did not say it, because
when the tool is broken, the version in the file differs from the version that actually runs. When the denominator exceeds 2,000 devices or more than 200
tools are reported, the report refuses to return an undercounted inventory, for the same reason as the enrollment report. This report reads the newest row for each device, and
retention pruning always keeps the newest row of every `(machine_id, kind, subject)` group, so its retention disclosure is
`newest_kept`, not `unbounded`, and not a normal retention window.

The per-device install status is shared by `/reports/install`, `/reports/install.csv`, `GET /v1/operator/install-report`, and
`clawctl-hub report install` through `operator.Service.InstallReport`. It answers "is what I told this device to install
the same as what I see on it". It compares two things that the Hub knows itself: the last install intent in the ledger, and
the device's newest tool observation.

⚠⚠ "What was this device last assigned to install" is not "this device's own row". Deployments are always channel-scoped, so most of what a device
receives has no machine-scope row at all. The correct answer is the row with the highest revision across the two scopes `machine:<id>` and `channel:<its channel>`
together. This holds because the counter key of `createDesiredStateTx`
is `resourceKind+":"+resourceID`, **the resource, not the scope**, so one resource shares one
number sequence across the whole fleet. The agent's `MaxSeen`, which blocks cross-scope downgrades, follows the same rule, so this page cannot disagree with the row
that the device actually received. Querying only the channel or only the machine gives a report that looks clean but is wrong. The first
measurement queried only the channel and concluded that "4 of the 5 devices have no install intent". Querying both scopes together showed that all 4
did have one, and that 3 matched exactly.

⚠ Every revision on this resource number sequence must be unique. After `createDesiredStateTx` assigns a number and before it writes, it checks whether the same
`(resource_kind, resource_id, revision)` already exists. The schema's
`ux_desired_state_resource_revision` unique index is a backstop, so even a write that bypasses the shared writer cannot create
an ambiguous duplicate number. If the ledger already had a collision before the index was created, this Hub refuses to open. It deletes no rows, picks no winner, and does not change the
counter. If one number mapped to two different `desired_state` rows, the agent's `MaxSeen` and receipt replay would both lose
their one readable authority.

⚠ A `{"kind":"noop"}` diagnostic job is not an install intent. `validateDeploymentMaterial` never treated it as deployable
material, and in the measured fleet, 12 of 22 machine-scope rows were noop, and the **last** machine-scope row on all four devices was
noop. So `FleetInstallIntents` drops noop **before** it marks "this scope has been seen". Otherwise one
diagnostic job would erase the real assignment before it, and the screen would say that this device was never assigned anything.

⚠ A cell has ten mutually exclusive and exhaustive states, all stated positively: assigned matches seen, assigned is newer than seen, assigned
is older than seen, cannot compare, the assigned row states no version, installed but the version cannot be read, assigned but not on this device, assigned but
this item is not visible, assigned but this device has never reported, and never assigned. The middle five are all "does not line up", but each asks a person to do something
completely different: look at the content of that assignment, look at why this device cannot report a version, look at the jobs for this resource, look at what this device
reported, or look at whether the agent is reporting at all. So they stay five different answers and are not merged into one "unknown". "Never
assigned" is a state of its own, not a blank. A blank on screen is read as "could not look it up", while the fact here is "nobody has told it
to install anything yet".

⚠⚠ "Assigned is older than seen" is not a failure, and it must never be described as behind or as a failed install. hub-01 really runs a version newer than its assignment,
because all four devices start from `releases/<ver>/`, and that path does not go through deployment. This Hub cannot see install paths
outside assignments, so that limit ships with the report (`InstallReportCaveat`) and is printed on the web page, in the terminal, in CSV, and in JSON.
Without that sentence, a row of "assigned is older than seen" would be read as someone tampering with this device, and the next step would become rolling back a good
device. The next step for this cell is "decide which side is right", not "fix it".

⚠⚠ That limit catches "someone installed something by another path". It does not catch "the version I measured is not the copy that is running
at all". So the cells where this device reports that it has the item answer a second question. `InstallRow.Runtime` carries the same rule and the same sentences as the software inventory's
`ToolRuntimeOf` (`other_file`/`gone_file`/`same_file`/
`unattributed`/`unscanned`/`idle`/`unstated`), along with the file whose version was measured and the file that is running. Only `other_file`
and `gone_file` count toward `Misattributed`/`MisattributedOn` (`ToolRuntimeMisattributed`). Counting "cannot
say" as well would turn every cell in the fleet into a to-do item, and then nobody would look at this number again.

⚠⚠ This number **comes before "assigned differs from seen"** in both the summary line and the next step. On 2026-09-12,
hub-01 in the production database was exactly that cell. Its version was measured on the login copy, while the `releases/<ver>/` copy was running. Acting on "assigned is older
than seen" would first deploy a device that is actually fine back to the old version. It is also **an axis independent of `MatchingOn`/`DifferingOn`,
not part of them**. A cell where "assigned matches seen" can still be measured on a file that has been unlinked
(agent-02's `agy` in production is one), and that cell looks the safest. The client recounts cell by cell, and
the file names must line up. For `other_file`, the two sides must really be two files (`SameToolFile`). The three states that can say which
file is running must state it, and the four states that cannot must stay blank.

⚠ Version comparison shares the same dot-separated numeric comparator as the software inventory, for the same reason: a string comparison would say that 1.0.3 is newer than 1.0.13. The observed
version can be what the tool says about itself or can be read from `package.json`, and every surface marks the latter's source. The denominator
is the number of unretired devices in the registry, sharing the same projection as the enrollment report and the software inventory. Beyond 2,000 devices or 200 resources,
the report refuses to return an undercounted report. `desired_state` is not among the ten pruned tables, so the assignment side has no retention problem. The observation
side is `newest_kept`, like the software inventory.

Published and assigned is shared by `/reports/profile`, `/reports/profile.csv`, `GET /v1/operator/profile-report`, and
`clawctl-hub report profile` through `operator.Service.ProfileReport`. It answers "this profile was published,
and then what?"

⚠⚠ The per-device install status uses devices as its denominator, so a profile assigned to no device does not exist on that page at all.
This page's denominator is **published revisions**, and the only reason it exists is to draw those rows. The shape of the production database
on 2026-09-12: `machine_profiles` had 1 row (`openclaw-standard` rev 1, naming openclaw
2026.9.2), `machine_profile_assignments` had 0 rows, none of the 22 rows in `desired_state` mentioned
2026.9.2, and the four of the five enrolled devices that reported openclaw were on 2026.6.10, 2026.6.6, 2026.5.26, and
2026.5.20. So the only row in production would be "published and assigned to no device", and the package version it names would be
"never assigned and never seen". On the per-device install status page, none of this is visible at all.

⚠ A published revision has four mutually exclusive and exhaustive states: devices in the fleet run this revision; only retired
devices still have this revision; this profile has been published at a newer revision; and published and assigned to no device. The last two are deliberately
separate. Nobody running it while a newer revision exists is what an old revision should look like. Nobody running it while it is the newest revision is the
finding. Each (package, version) it names has four more states: assigned and seen; assigned but no device reports it;
not assigned but seen; and never assigned and never seen. "Was it assigned" and "was it seen" are two independent
axes. Merging them into one "yes or no" would put two opposite findings in one cell. The first is about jobs, and the second means that someone
installed it by a path other than assignment.

⚠⚠ `SeenOn` only answers whether a device has a file with that version. It cannot answer whether that file is the copy that is running.
So `SeenMisattributedOn` separately counts the devices in `SeenOn` that the shared `ToolRuntimeOf` judges as `other_file` or
`gone_file`. Those devices **still count toward `SeenOn`**, because the file really was installed. Subtracting them would describe a profile
that is already installed as "no device reports it", and then tell someone to assign it again. It is also not a fifth package state.
"Has this Hub assigned it" and "which copy did the seen version come from" are two independent questions. Putting it back into the states would split four states
into eight. The report-wide `SeenMisattributed` counts cells of "one revision × one package version", not
devices. The same device can appear under the same package version in several profiles. The client recounts this total cell by cell and rejects
a response with `SeenMisattributedOn > SeenOn`.

⚠⚠ "Has this Hub ever assigned this version" reads the whole `desired_state` history
(`FleetIntentVersions`), not the current intent. The current intent returns only the last row for each resource in each scope. Using it
to answer a past-tense question would show a package version that was assigned and later overwritten as never assigned. An intent with no version does not count
as a version. A row that says "assigned but did not say which version" cannot answer "was this version ever assigned".

⚠ The denominator shares one roster projection with the enrollment report and the per-device install status. Observations from retired devices do not count as
"seen on the fleet", but the assignments on those devices are still listed. This Hub has no upstream version source, so it does not say "that version is the latest".
That limit goes out with the report (`ProfileReportCaveat`), and the web page, CSV, and JSON all print it. One exported row is
"one published revision × one package version it names", not one row per device. One row per device would leave a profile that is assigned to no device
with no rows at all in the file, and in a spreadsheet 0 rows looks exactly like "this profile does not exist".

Which install a cell's version describes is answered by `operator.ToolRuntimeOf`. It reads the same tool observation
and nothing more.

⚠⚠ The shape of the production fleet on 2026-09-12: each of the four enrolled devices had **two** openclaw installs. The Hub measured the version of
the one on the person's PATH (`path_source=login`), while the process that was actually alive ran
the copy at `~/.local/share/clawctl/openclaw/releases/<ver>/…`. A deployment puts the files in `releases/<ver>/` and points
the unit there. It **deliberately leaves alone** the copy on the person's PATH, so the two copies always exist side by side. That day both copies had the same version,
so the screen was right. That was luck, not a guarantee. If anyone runs `npm i -g openclaw@<new-version>`, the screen shows the new version at once while the old release
keeps running. The per-device install status then says "the assigned version is older than the one seen", and someone rolls back a device
that is fine. In that same measurement, **not one** of the 24 (device, tool) cells could say "the file I measured the version of is the file that is
running". 4 cells were another file or a file that had been deleted, 4 could not say which file was running, and 16 found no process
running the tool.

⚠ There are seven states. They are mutually exclusive and exhaustive, and every one is a positive statement: the measured copy is the copy that is running; another file is running;
the running file is no longer on disk; a process exists but it cannot say which file it runs; process detection did not finish; no process was found
running it; this observation says nothing about processes. The last four are kept apart on purpose. "Process detection did not finish" means the scan itself
was cut short. "No process found" means "I scanned". "Says nothing about processes" means "it said nothing". Merging them into one "does not match" would bury the one
state that needs a person to act under a pile of "I don't know". The paths of both files go out with the state. When "another file is running" does not
name the two files, the reader does not know which copy to remove. The "measured copy" is the real file after resolving symlinks,
not the name on PATH. Two symlinks that point to the same file are not two installs, and what you remove is the file.

⚠⚠ For a node CLI, `running_exe` is always `/usr/bin/node`, so it says nothing about which copy is running.
So only `running_script`, or a `running_exe` that really matches this tool's own install path, counts as naming
the running file. An exe that does not match counts as "cannot say", not as "another file". Calling an interpreter
"a second install on this device" would send the next person to look for a file that does not exist. For the same reason, when it cannot say, the path field
stays blank. A "running file" filled in with `/usr/bin/node` would get quoted. ⚠ A file that has already been unlinked is the exception.
That is a fact `/proc` reports, and it does not depend on recognizing which copy it is. So it is a state of its own, and it is not downgraded to
"cannot say" just because it does not match the install path.

⚠⚠ On the agent side, "no process found" is really three facts: `/proc` cannot be read, the view of `/proc` is restricted, or the scan finished
and really found nothing. The agent now reports which one in a structured field, `process_scan` (machine evidence v6): `complete`,
`restricted`, or `unavailable`. When that field is present and is not `complete`, the cell says "process detection did not finish" (`unscanned`).
Only an old agent that does not send `process_scan` still states this **only as a sentence** (`RunningReason` in `probe.go`). The Hub must not
scan that sentence to decide a state (Foundation 2), so for such an agent the cell says the same "no process found running it" for all three,
and that sentence must not be upgraded to "it is not running". The latter is a claim the Hub cannot prove, and two of the three
facts mean "I cannot see".

⚠ This section does **not** answer "which copy did the Hub place". That needs the Hub to know its own install layout, and the agent does not yet
report "this file is under my release directory" in its observation. Having the Hub compare what paths look like would be guessing. Takeover (turning
the unmanaged copy into a managed one) waits for that field. "Everything is managed" is a state that gets recomputed, not a one-time
migration. A person can reinstall with `npm i -g` at any time, and a list of "migrated" devices starts lying three days later.

The daily report preview is served by `GET /v1/operator/daily-report` and `clawctl-hub report`, which share the running Hub's
`buildReport`. The normal CLI no longer opens SQLite on its own. It discovers the Hub from an explicit URL, the environment, or `operator.json`.
If discovery fails, the command fails, and it does not fall back to the local DB. So the preview reads the expectations the service process has loaded,
the pinned public URL, and the restore drill stamp, not a similar world rebuilt by another shell process.

When active devices share a display name, the daily report adds the first eight characters of each machine ID to the name, as in `Delta · a1b2c3d4`. This applies across all sections, even when only one of those devices appears in a section. When the reason already states the identity conflict, the device line gives it once, as in `Ora: Identity conflict: this device reports more than one machine identity`.

⚠⚠ This GET only produces "the body that would be generated now". It does not call `deliver` and does not write a notification receipt. One read
cannot use up today's daily report that has not been sent yet. The window is given by `since_seconds`: the default is 24 hours, the minimum is 1 second, and the maximum is 30 days.
The response also carries the Hub's whole-second `evaluated_at`, `since`, and `window_seconds`. The official client must recompute all three
and reject a body that is over 64 KiB, has no trailing newline, or contains terminal control or format characters. The compatibility path with an explicit `--db` works only when the Hub
is fully stopped. It reuses the upgrade→writer locks, ledger identity, maintenance, and exact unit stopped proof,
and requires the shell expectations to match the identity of the workload policy the Hub last published. It is not a normal transport.

The dashboard's fleet-wide checks are served by `GET /v1/operator/fleet-health` and `clawctl-hub fleet-health`, which share
`operator.Service.FleetHealth` with the dashboard itself. The read has three sections: evidence that stopped arriving, machines where more
than one Agent reports, and the newest 200 events of the Hub's own log for the last 24 hours with `total` and `truncated`. Each section reads
on its own and carries `available`. A failed read marks that section unavailable, logs the reason in the Hub's process log and still answers
200, so one broken query does not hide the other two. The dashboard shows the same "could not be read" panel instead of leaving the section
out, and the CLI prints it and exits non-zero. ⚠ The first two sections report problems only. An empty list means none was found in the
window; it is not proof that the evidence is healthy, and no surface words it as "all clear".

The installed OpenClaw versions are served by `GET /v1/operator/openclaw-installs` and `clawctl-hub openclaw-installs`, which share
`operator.Service.OpenClawInstalls` with the console's Apps > OpenClaw page. Each active machine gets one item: `reported` with whether the
`openclaw-gateway` user unit was found, the version, the Node version and whether OpenClaw runs from the release folder AI-Intune manages; `not_measured` when the Agent sends
OpenClaw evidence without the install facts; or `no_report` when it never sent any. Version and Node strings that fail the deployment
identifier rule, and paths that are relative or carry control characters, come back as null or `unknown`, so Agent text is never shown
as a fact. The read also names each machine's last OpenClaw job that succeeded, so a version is never the only proof of an install.

The update rings are served by `GET /v1/operator/update-rings`, `GET /v1/operator/update-rings/{ring}` and `clawctl-hub rings list|show`,
which share `operator.Service.UpdateRings` and `UpdateRing` with the console's Updates > Update rings pages. Canary and Stable are the only
rings, each a row in `update_rings` that an upgraded Hub seeds with a Stable wait of one business day and no pause, which is what the
promotion gate already does. A machine's deployment channel is its ring, so a machine is in at most one ring; the list read also names
every active machine in no ring, because no deployment reaches it. These reads change nothing.

How long Stable waits after Canary is changed by `POST /v1/operator/update-rings/{ring}/soak-preview` and `/soak`,
`clawctl-hub rings soak stable` and the Stable ring page, which share `operator.Service.PreviewUpdateRingSoak` and `ApplyUpdateRingSoak`.
Only Stable has a wait, from 1 to 10 full business days. Each apply needs `admin` with fresh MFA, the preview digest, the ring revision,
an idempotency key and a reason of at most 500 characters, and is audited as `ring-soak`. The stable promotion gate reads the wait from
the ring on every check, so a change applies to the next promotion check with no restart. The preview names the latest Canary release
that finished, its earliest promotion time under the current and the new wait, and whether the new wait holds it back or lets it
through, because the wait is only one of the gate's reasons. Setting the wait Stable already has is refused with 409
`UPDATE_RING_SOAK_UNCHANGED`, so the audit log never records a change that did nothing.

One version can skip that wait. `POST /v1/operator/deployments/expedite-preview` and `/v1/operator/deployments/expedites`, and
`clawctl-hub deployment preview|create --channel stable --expedite`, share `operator.Service.PreviewDeploymentExpediteContext` and
`ApplyDeploymentExpediteContext`. The expedite gate is the Stable gate with only the business-day wait skipped: Canary must still have
finished with every canary machine reporting a healthy observation after its job ended, and every other reason still holds. It is its own
action, not a flag on create, so it always needs `admin` with fresh MFA and a reason, is never open to service tokens, and is audited
as `deployment-expedite`; a create preview digest does not apply to it. The apply records who approved it, the reason, the Canary
deployment, the business days skipped and when the wait would have ended in `deployment_expedites`, in the same transaction as the
deployment; the deployment read returns it as `expedite`, and a retry of that deployment inherits it with `inherited_from`. When the
plain gate already lets the version through, the expedite is refused with 409 `DEPLOYMENT_EXPEDITE_NOT_NEEDED`, so no record says a
wait was skipped that was already over.

A ring is paused and resumed by `POST /v1/operator/update-rings/{ring}/pause-preview`, `/pause`, `/resume-preview` and `/resume`,
`clawctl-hub rings pause|resume` and the ring page, which share `operator.Service.PreviewUpdateRingPause` and `ApplyUpdateRingPause`.
Each apply needs `operate`, the preview digest, the ring revision and an idempotency key, and is audited as `ring-pause` or `ring-resume`.
A pause needs a reason of at most 500 characters. While a ring is paused no deployment is created in it and no deployment in it opens
another batch: the driver stops each at its next batch boundary with the kind `ring_paused` and the ring's reason, and jobs already
sent finish. Machines can still be moved in and out of the ring. Resume clears the pause only; the deployments it stopped stay paused
until each is continued, so nothing restarts without someone choosing it. Creating, continuing, skipping or retrying in a paused ring
is refused with 409 `RING_PAUSED`.

### 5.1 UI coverage rules

Every operator API operation must have all of these:

- a discoverable UI entry;
- preview, impact, and irreversibility warnings;
- an audit of the operation, target, actor, time, request digest, and result;
- executor evidence and verifier evidence from another failure domain, traceable on the same page;
- a retry, abandon, or manual-intervention path on error;
- a matching CLI client, for automation and break-glass use.

High-risk operations are not hidden back in the CLI. Instead the UI adds permissions, typed confirmation, preview, and maintenance mode.

The six verifier register and revoke routes now have UI parity under Tenant administration > Verifiers: `GET /tenant/verifiers`,
`GET /tenant/verifiers/{id}`, `POST /tenant/verifiers/preview`, `POST /tenant/verifiers`, `POST /tenant/verifiers/{id}/revocation-preview`,
and `POST /tenant/verifiers/{id}/revocations`. The first verifier (the fleet-peer runner on agent-03) is already live.

### 5.2 Common write conditions

Every mutation must have:

- an `Idempotency-Key` and a canonical body digest; the same key with a different body returns a conflict;
- a `preview_digest` produced by the preview; when the targets or the policy change, the run returns precondition failed;
- an end-to-end `correlation_id`, a per-target `attempt_id`, and the executor job ID;
- the request actor, the source (UI/CLI/automation), the Hub receipt time, and an audit event;
- optimistic concurrency / a revision guard;
- a one-time secret that appears only once, in the fresh response; a replay does not contain the field at all (it is not masked, the field is absent),
  and the only recovery path is "revoke, then recreate"; there is no reissue;
- explicit timeout, cancel, retry, and fencing semantics.

### 5.3 Common evidence fields

Every piece of verification evidence contains at least:

- `evidence_id` (deduplicable), `operation_id`, `attempt_id`, `target_id`;
- `producer_id`, producer type, evidence role (executor / verifier), adapter/version, and credential scope;
  for independent evidence, the producer also stores the verifier ID, kind, display name, failure domain, and revocation state;
- expected value, observed value, artifact/config digest;
- target observed time, Hub received time, freshness limit;
- rule ID/version, command/probe identity, exit code, and a bounded output summary;
- verdict (`pass` / `fail` / `unknown`) and failure class.

If the same sequence number arrives with a different body digest, it must be refused as a replay conflict. The first copy must never be kept silently.

## 6. Upstream and in-house boundary

| Capability | System of record | What clawctl keeps |
|---|---|---|
| Inventory / hosts / groups | AWX/AAP | upstream ID, machine mapping, extra product metadata |
| Credentials / execution environments | AWX/AAP | reference and capability; no copy of secrets |
| Job templates / workflows / schedules | AWX/AAP | template mapping, policy binding, correlation |
| Runtime jobs / events | AWX/AAP | normalized summary, upstream link, hash of required evidence |
| Endpoint actual state | clawctl observations | raw bounded evidence, freshness, producer identity |
| Desired state / channel / revision | clawctl | complete product state |
| Canary promotion / silent-failure gate | clawctl | policy, verdict, and evidence |
| UI navigation / fleet verdict | clawctl | Intune-like view model |

Webhooks are only used to speed up updates. Periodic reads of the official API are the convergence truth. Never read or write the AWX/AAP private database, and do not fork its UI.

### 6.1 Upstream boundary of the UI

- [AI Solutions Intelligence Dashboard](https://github.com/microsoft/AI-Solutions-Intelligence-Dashboard) and [AI-in-One Dashboard](https://github.com/microsoft/AI-in-One-Dashboard) are Power BI analytics products. We borrow only their KPIs and drill-down, and do not use Power BI as a control plane. When data is missing they may leave only a blank visual. `unavailable ≠ zero` with an explicit unknown label is a rule clawctl holds on its own, and it is not credited to these two repos.
- [Intune Dashboard](https://github.com/haavarstein/intune-dashboard/blob/main/docs/FEATURES.md) is a client-side portal that reads Microsoft Graph directly. We borrow its overview → filtered list → detail flow, and do not copy its Intune-only data model or its browser token boundary.
- clawctl stays a thin SSR/BFF that can be deployed on its own, and does not fork the AWX UI. When AAP has an official plugin route, clawctl mounts only through that official route. Free AWX uses the same standalone UI and API adapter.
- Do not add a second set of SPA business logic for looks. Generic widgets can follow mature upstream components, but verdicts, permissions, and mutations always stay in the server-side operator API.

## 7. Current state and implementation order

Today the Hub's JSON API contains both the agent transport and a clearly classified operator plane. The canonical
operator vertical slices are machine channel, machine lifecycle, machine registry rename, enroll-token create, pending enrollment-ticket
revoke, Artifacts read/async fetch, Updates read, and full Deployments read/control. The read plane also has
safe reads for Machines, Jobs, and Reports Changes. Machines run-summary/journal evidence and Jobs evidence
both use a service/API shared by Web, JSON, and CLI. The noop diagnostic also uses one service shared by the Diagnostics web page, the JSON API, and the HTTP CLI.
Only an explicit `--db` takes the stopped-service break-glass path.
Artifacts and Deployments each share their native service across Web, JSON, and CLI, and the normal CLI no longer opens the ledger directly. These migrated
CLIs enter the stopped-service break-glass path only with an explicit `--db`. That path requires an existing canonical ledger. It takes the
lifecycle (upgrade) lock and then the writer locks, in that order, **refuses** an active or stale maintenance marker, has systemd
prove that the same managed binary and DB are exactly stopped, and then checks the full Phase-1 schema identity. The other standalone CLI processes
that are not migrated yet are still listed as debt. The existing deployment already has revision, lease/fencing,
stage/activate/rollback, artifact digest, promotion window, silent-failure gate, canonical control
transaction, and safe presentation. The verification ledger already stores producer, role, and authority, and the Hub received_at.
The second producer is live on agent-03: the `verifiers` registry, a one-time verifier bearer, evidence writes isolated inside the INSERT by
`verifiers.failure_domain <> jobs.machine_id`, and the job read model's
eight verdicts (see §2.2 and §2.3). The same set of verdicts is also wired into deployment detail: one verdict for each target that has a job,
plus a rollup derived from the targets. So "how many devices in this batch has the second producer spoken about"
can be read at the deployment level. Stable promotion separately computes eleven gate states from the dispatch, producer kind, three required rules,
Hub receipt time, structured exact release version, and evaluation upper bound. The detail rollup itself is not a gate.
Job completion still uses only executor evidence. Creating a stable release requires every effective successful canary target
to pass this independent gate.

Upgrade and rollback hold the upgrade lock for the whole lifecycle. After the Hub has stopped cleanly, the script takes the writer
lock before it can read, snapshot, quarantine, or restore the ledger. Before it starts the managed Hub, the shell must release its writer
lock, so it does not deadlock with the Hub's own process-lifetime lock. The script still holds the upgrade lifecycle lock.
The maintenance marker that was already created spans this handoff, so even a candidate that has opened the DB can only read until
six acceptance checks pass (single process, health, unique build info, complete home page, `NRestarts=0`, writer lock really held by the Hub).
Only then is the marker durably unlinked. Any automatic or manual recovery also keeps the marker until the recovered Hub passes acceptance.
If a recovery that has started fails acceptance, it first makes the installed binary non-executable, stops and drains the process,
and keeps the marker and the DB exactly as they are. It does not guess which rollback coordinate should overwrite writes that may be legitimate.
Direct break-glass neither creates nor borrows this marker.
When it sees a marker it must refuse instead, because the marker means the previous lifecycle has not finished safely.

Flock is a cooperation protocol between legitimate writers. The state directory must stay private `0700`, and participants must not
rename or unlink the ledger, the SQLite sidecars, or the lock pathname while holding the lock. It does not claim to defend against a program that fully controls the same UID.
Such an attacker does not need to get around flock, because it can already tamper with the ledger directly.

[API-SURFACE.md](API-SURFACE.md) is the source of truth for current item-by-item parity and gaps. A capability that is not checked in that table cannot be claimed as part of the control plane just because the CLI can do it.

So the order is:

1. Machines list, Reports > Changes, Devices > Lifecycle, and Devices > Diagnostics parity are all live (`aa22597`/`3351cab`/`c91695b`/`c16d17c`). Jobs HTML raw evidence has been changed to a typed evidence disclosure (`f6cdd6d`/`bb1698a` are live). Machines detail machine evidence, monitor/identity/resources/history, judgement/findings, and expectations/artifact/events have converged on a typed contract, in that order (detail v5 `7082e5d` is live). The pending HTML bridge converged on a dedicated operator contract in `faa0659`, and the BAT connect bridge converged on a typed BFF in `c82de07`/`713f276`. The next step handles the other CLI-only and direct-Store capabilities.
2. Apply the idempotency, preview precondition, and atomic audit/replay pattern that Deployments already ships to the remaining Web and CLI mutations, and add unified correlation. `cmd/clawctl-hub/safe_write_inventory_test.go` lists every mutating operator and console route; its pending list is now empty, so a new write without the pattern fails the test unless it is exempt with a reason. Schedule Run now, certificate monitor writes, and disk setup approve/cancel follow it. A route the test exempts carries a one-line reason: terminal open and scheduled job cancel are keyed and audited, and need no reviewed revision because each re-checks everything it depends on in the transaction that writes. The account administration forms (service token routes and revoke, and creating, disabling, enabling, renaming or changing the email of an admin) ask for the current password on every submit, and a single-use authenticator code whenever the admin has one (the service token forms always require it); the service token route edit also carries the revision of the routes the page showed, and a stale edit answers `409` and saves nothing.
3. The producer- and role-aware schema for deployment evidence, the agent-03 fleet-peer runner, and the stable promotion
   gate are done. Jobs still reach their final state from executor evidence. Only stable requires a full three-rule report from another failure domain.
4. Connect the AWX/AAP adapter: first read-only inventory and job visibility, then the single-executor topology.
5. Put every operator capability into the Intune-like UI, with an API/UI/CLI parity test for each one.

Until these five steps are done, adding one more button does not count as finishing the control plane.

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


Disk JSON policy and approval-decision applies accept only freshly boundary-verified
human Tailscale admins. Local-account sessions have no action-bound JSON reauthentication
proof and are rejected before idempotency lookup, including retries; use the Hub UI
password/TOTP apply flow. Previews remain available to authorized human admins.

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
MCP status uses mount/protection digests, fixed categories and note digests; private paths remain on the human API/UI. JSON script and schedule applies by admins require fresh LocalAPI authorization before decoding or replay; local sessions use reauthenticated UI applies.
No new token-eligible writes or delegated cleanup approvals are implemented.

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

P2-03 deep disk analysis shares canonical operator services across server-rendered
UI, JSON and MCP. Read scans require disk_ops_v2 and pinned immutable policy;
manual enqueue is human-admin preview/apply with idempotency and audit. Report
chunks authenticate the active assigned machine job and bind sequence, chunk
hash, final canonical digest and item count. Private paths never enter audit or
ordinary projections; only human-admin HTML can reveal them. Partial/truncated
inventory never means clean. Pressure evaluates active non-retired machines with fresh check-ins and >80%
(default policy) usage, sharing six-hour coalescing with weekly/manual scans.
Only enqueue and bounded coalesce decisions persist minute slots and audit rows;
routine below-threshold/unavailable checks leave no durable trigger evidence.
P2-04 enables exact human-admin cleanup decisions; no delegated approvals.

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
jobs. Human mutations require admin and fresh reauth; they are not token eligible.
MCP uses redacted projections; delegation remains deferred. Daily expiry
(`10 6 * * *` UTC) selects only due items from consumed original quarantine approvals
under the current policy. The assigned machine alone uploads private action receipts
and fetches signed grants. See [disk maintenance](MAINTENANCE-DISK-CLEAN.md#p2-04-human-decisions-quarantine-and-restore)
for routes, human UI, recovery, readiness and metrics.
P2-05 adds ten operator operations: ownership and alert reads, bound human-admin
handoff/rollback/ack reviews and applies, and the fleet alerts UI. See
[API surface](API-SURFACE.md#timer-handoff-and-disk-alerts-p2-05). Ownership defaults
local-owned, and enqueue/claim/start enforce hub-owned. Handoff requires machine-authenticated disabled timer/service evidence with a
Hub receipt after the transition and an exact echoed Hub revision/nonce. Timer
evidence is ordered by Hub receipt sequence, rate limited and retained in bounded
history. Rollback atomically disables schedules and enters rollback-pending;
local ownership and its re-enable command return only after all matching jobs
are terminal. Replays are audited. Stable notification key cooldowns and persisted
per-machine/global delivery budgets prevent flapping from bypassing throttles. Root
helper absence fails closed. Canary comparison uses daily policy-bound read previews;
alerts use persisted episodes and the existing notifications ledger. P2-04 retains
its exact human quarantine/restore operations; P2-05 adds no privileged agent actions.

Inbound chat is an opt-in provider-authenticated front end over the same operator service; see [CHANNELS.md](CHANNELS.md).

### Host profile data handoff

`GET /machines/host-profile` is the human View surface; only human Admin can
`POST /machines/host-profile`. The audited fleet profile is optional and Linux
only. `GET /v1/operator/host-profile` and read-only MCP `host_profile_get` return
the same profile and per-host status. The check-in adds `host_profile` and
`host_profile_digest`; the agent validates the digest and atomically saves data.
A separate root service applies the fixed vocabulary and embedded templates;
observations relay `host_profile_apply`. Reports retain `clawctl-fleet-apply/v1` and
add optional `machine_type` (laptop/desktop/server/unknown) and `profile_source`
(file/default:laptop/default:desktop/default:server/skipped), preserved in the
observation JSON and returned in each host's `result`. Older reports omit them.
Missing local profile files automatically use embedded chassis defaults; unknown
machines without a file report a skipped profile with an empty digest. Invalid
files still fail. See [HOST-PROFILE](HOST-PROFILE.md#built-in-defaults-when-the-profile-file-is-absent).
 This is not an arbitrary job executor,
and does not relax the observer's privilege boundary or enable root Hub jobs.
See [HOST-PROFILE](HOST-PROFILE.md) for ownership, validation and evidence limits.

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

## New disk provisioning contract

The machine Disks panel is the human approval surface. Two Admin + fresh-MFA
HTML POSTs (`/machines/{id}/disks/approve`, `/machines/{id}/disks/cancel`) and one
View JSON GET (`/v1/operator/machines/{id}/disks`) are additive, human-only routes.
MCP `machine_disks` is read-only and calls the strict operator client. Readiness
links to eligible disks; existing disks are facts only. There is no wipe, force,
overwrite or reuse control. Both POSTs follow the safe-write pattern of §7 step 2:
approve needs the review's `preview_digest` and an `idempotency_key`, cancel
needs the job's `digest` and a key, replays return the first outcome, and
refusals are audited in the same transaction as the ledger row.

`disk_setup_jobs` binds one single-use ID to machine, device, serial/WWN, model,
exact byte size and approved mount/filesystem/label/owner. Active disk identities
are unique. Pending approvals expire after 24 hours or may be cancelled;
delivery is retryable and final results are idempotent. Atomic audit actions are
`disk_setup_approve`, `disk_setup_cancel`, `disk_setup_result`. Linux agent files
are unprivileged data; the root applier independently checks identity and empty
state immediately before acting, reserves the ID durably, stops on failure and
retains receipts forever for replay protection. Agent-relayed results are host
facts, not independent verification. See [HOST-PROFILE](HOST-PROFILE.md#new-disk-setup)
for the checks and compromised-account limitation.

## Fleet Sign-ins

The server-rendered `/signins` page groups metadata-only auth_health observations
across hosts. Start, paste-back, cancellation and optional notification settings
are human Admin forms with fresh local MFA and CSRF checks. Sessions are bound to
one machine/CLI/slot, single active, and expire in 15 minutes. URL/device-code
projections and once-delivered pasted codes are volatile, never SQL or audit
payloads. Agent delivery uses the existing link or the check-in response. Linux
login PTYs run as user-manager services outside the agent home sandbox; each
service has a hard runtime limit and control-group cleanup. The read-only
`GET /v1/operator/signins`, MCP `signins_list` and `clawctl-hub signins` expose
status without URLs or codes. No MCP write tools are added. Notification settings default off and reuse
Channels with a 12-hour per-item deduplication window.
