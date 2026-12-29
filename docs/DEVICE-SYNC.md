# Devices "sync device data" primitive

A Traditional Chinese original from 2026-12-12 is kept in [DEVICE-SYNC.zh-TW.md](DEVICE-SYNC.zh-TW.md); this English document is the current one.

## Decision

The job page shows the state and next step first. The receipt groups the desired document and its digest. A sync has no target version or artifact, so the page shows cross-failure-domain evidence and verifier assignments only if a report or assignment exists.

We chose "sync device data" as a named Devices remote action; it is now the twelfth entry in the catalog. It is not the existing diagnostic noop renamed.
The agent accepts one fixed `device-sync` job, and only after the Hub confirms that the job reached a terminal state does the agent queue the existing full
observation loop to run once right away. This action runs no shell, reads no path or URL that an operator supplies,
restarts no service and changes no device settings.

The first minimal slice delivers the executor and the capability handshake. The second, local slice builds a Store-owned canonical
preview/apply. The third slice turns it on: the Web console, the JSON API, the CLI and the Devices catalog entry all call that
one Store authority (see [Operator transports](#operator-transports)). The first two slices work like this:

- the agent accepts only resource `device/sync`, `irreversible=false`, a timeout of 1 to 300 seconds, and a fixed v1 spec with only
  `kind` / `schema_version`;
- the agent states `device_sync_v1=true` at every check-in. The Hub binds the report to that exact check-in and stores it, and the readiness receipt
  reads back from the same latest check-in;
- an old agent does not send this field, and the Store's latest capability projection stays `NULL`. The Hub does not guess the capability
  from the `agent_version` string;
- `maintenance_disk_clean_v1` is another field of the same handshake. It is not part of device-sync,
  and it is not inferred from the version string either. If an old agent leaves it out, the Hub does not create a disk-clean job. Whether the agent is ready still depends only on
  `device_sync_v1`, so that an old Hub does not block a new agent at startup. See [MAINTENANCE-DISK-CLEAN.md](MAINTENANCE-DISK-CLEAN.md);
- the Store preview digest binds the device name and lifecycle, the capability and `jobs_enabled` from the exact latest check-in, nonterminal-job
  occupancy, the timeout and the blockers. The preview also shows the latest check-in times and the `device:sync` revision; the digest leaves them out
  because every check-in and a sync on any device move them. Apply returns a typed rejection for an unconfirmed capability, a retired device, disabled jobs and a stale preview;
- selecting the latest check-in requires every `received_at` of that machine to be canonical RFC3339 in UTC with second precision,
  and the `sent_at` of the selected row too. A violation fails closed as a data-integrity refusal, not as a typed rejection
  the operator can fix. The preview shape and `preview_digest` do not change. The same canonical-strict rule also applies to
  the readiness receipt read-back, because `jobs_enabled` and `device_sync_v1` are bound to the same selected check-in. It must not
  switch to the parsed-instant max that the operator creation gate uses for profile assignment / diagnostic, or the two fields could come from different rows;
- the Store apply creates the fixed desired state, job, immutable idempotency receipt and audit in a single transaction,
  and failure injection proves that it leaves no orphan revision / desired state / job / receipt / audit;
- the audit of a typed rejection and its immutable receipt also succeed or fail together. After conditions improve, the same key/body still replays the original rejection,
  and any mismatch in the receipt, desired state or original audit fails closed without writing new evidence;
- a success / rejection replay also checks, field by field, the transport, Tailnet, authenticated principal,
  boundary decision and source-kind provenance against the original decision audit. When caller evidence is missing or the caller changed, the cache is invalid; it does not use a mere match on
  action / subject / digest / outcome to launder a new replay audit;
- the `display_name` of a cached success receipt must equal the original request's `confirm_display_name` character for character. Even if the receipt,
  audit subject and receipt hash are rewritten together, another name cannot pass as the target the operator confirmed at the time. This does not
  bind the receipt to the current registry name, so a later legitimate rename does not affect replay of the original request;
- replay rebuilds the non-retired machine snapshot and full impact at the time of success from the cached success receipt, and recomputes
  `preview_digest`. A receipt from an earlier Hub, whose digest also bound the check-in times and the revision, is recomputed with that digest.
  The bound preview facts inside the receipt cannot be replaced while keeping the original digest, even if the exact JSON and audit hash
  are rewritten together. The receipt's revision is checked against its desired state and job. The agent clock is still not ordered against the Hub clock;
- the success receipt states `created_by`, and it is checked against both the original request's server-derived creator and the durable desired-state
  row; if any of the three differ, the cache is invalid. When two writers share one preview, only the first gets the `device:sync`
  revision, and the second leaves a rejection decision for a stale preview;
- success replay also checks the original audit subject and requires the fixed sync job to keep zero dependency edges: it can neither depend on
  another job nor serve as a prerequisite for a downstream job. If either was rewritten, the cache is invalid; a job with a different target or one taking part in an extra
  dispatch graph cannot pass as the original receipt;
- a cached success receipt must state empty `blockers`, and `created_at` and both latest-check-in times must be
  canonical RFC3339 in UTC with second precision. The Hub-owned `latest_checkin_received_at` must not be later than the decision `created_at`;
  the agent-owned `latest_checkin_sent_at` takes no part in cross-clock ordering. Even if the receipt and audit hash are rewritten together, another representation
  or readiness received only in the future is still not accepted;
- when the same `(machine_id,sent_at)` check-in is resent, the payload and the capability are one atomic receipt: a successful withdrawal makes
  the sync preview reflect capability-unconfirmed / jobs-disabled at the same time, and a failed delete or reinsert keeps the old receipt intact;
- a completed success / rejection decision replays only from the immutable receipt. It is not decided again because the capability was later withdrawn, jobs were disabled
  or a new active job appeared. If the replay audit write fails for a while, the original decision and intent stay intact, and a retry with the same key
  can complete safely once audit recovers;
- success replay checks that the `device:sync` revision counter still exists and covers at least the receipt revision. A missing or
  rolled-back counter fails closed, but a higher revision allocated legitimately later does not invalidate the old receipt;
- success replay requires the receipt's `(resource kind, resource ID, revision)` to match exactly one row in the durable desired-state ledger.
  The shared writer's pre-write check and the schema unique index together guarantee that this fleet-wide number range is unique,
  and a write that bypasses the writer cannot copy a revision either. If the historical ledger was already ambiguous before the index was built, the Hub refuses to open; it does not replay
  authority, delete rows or pick a winner;
- when the same key is used by a different operation / request digest, the conflict audit must succeed before a typed conflict is returned. A temporary audit
  write failure does not change the original decision; the conflict can be retried after recovery, and the original key can still replay the original result;
- a rejected replay checks the cached outcome / response shape, the canonical error code / detail / created_at and the original
  rejection audit. If any is missing or rewritten, the cache is invalid, and no audit, revision or intent is written to fill the gap;
- success replay checks the job's machine, desired link, revision, created_at, artifact digest, irreversible flag and
  execution timeout against the durable row. If these creation-time fields were rewritten, the cache is invalid. The state / lease / terminal lifecycle
  still advances through the existing job state machine, but it must keep a canonical shape: `not_started` has no lease / terminal; the three active
  states have a 32-byte canonical raw-base64url fencing token and a full lease expiry, and no terminal; the four reachable terminal states
  clear the lease and have a terminal. A sync job with the fixed `irreversible=false` does not accept `manual_intervention`. The lease expiry /
  terminal time accepts only canonical RFC3339 in UTC with second precision. An active lease expiry must be strictly later than the job creation time, and a terminal
  must not be earlier than creation time (the same second is allowed). A `not_started` job must not carry executor evidence; independent verification rows are exempt.
  `succeeded` also requires exactly one fixed v1 executor verification row: machine lease
  provenance, `device_sync_request_accepted` / `agent observation queue`, exit 0, the fixed stdout (the current English sentence,
  or the Chinese sentence that an agent from before the upgrade still sends; see `model.DeviceSyncVerificationStdouts`), empty stderr and
  passed must all agree. stdout / stderr must be non-NULL exact values that the writer stored explicitly; missing does not equal empty, and no
  other executor evidence may be mixed in. The verification row ID must also meet the existing stored-identifier contract. Independent verifier
  evidence does not count toward this cardinality.
  Both the agent and Hub times of the verification must be canonical RFC3339 in whole UTC seconds;
  the Hub `received_at` must fall between job creation and the successful terminal state.
  A successful job must also have exactly the lease-bound executor's seq 1 `start` / seq 2 `finish` events, both with an exact `{}` payload;
  the event row IDs must meet the existing stored-identifier contract, the times must be canonical too, and only the Hub `received_at` is constrained to the interval from creation
  to the terminal state. The three Hub-owned receipt times must satisfy `start received_at <= verification received_at <= finish
  received_at`; equal values in the same whole UTC second are valid. Only the Hub `received_at` takes part in this ordering; the agent-owned `occurred_at` and
  `verified_at` are still checked only for canonical format and take no part in the ordering decision.
  An unknown state, a contradictory combination, a non-canonical token, ambiguous / backwards times, or wrong / missing verification cannot replay;
- success replay also checks the desired state's scope type / ID, resource kind / ID, revision, spec, created_at and
  created_by against the durable row. If any creation-time field was rewritten, the receipt does not replay and no authority is written to fill the gap;
- success replay requires the desired state that the receipt points to to link only to the original job. If a second job
  was attached to the same intent, the whole cache fails closed; extra execution authority cannot pass as part of the original decision;
- success replay requires the current machine lifecycle revision to cover at least the receipt revision. A receipt forged with a future revision that has not happened yet
  fails closed, but a legitimate retire / unretire after the job's terminal state does not invalidate the old decision;
- a cached success receipt accepts only the exact byte-canonical single JSON object that the writer produced with `json.Marshal`.
  Whitespace, reordered fields, equivalent escapes, a duplicate / unknown top-level field or a trailing document all make the cache
  invalid; a rewritten document cannot replay through the decoder's semantic normalization or last-key-wins behavior;
- the Store authority binds the fixed spec, machine lifecycle, latest capability,
  `jobs_enabled`, nonterminal-job occupancy, resource revision, typed confirmation, reason,
  idempotency receipt and audit in the same transaction.

## Operator transports

The three operation planes and the Devices catalog entry arrived together, and none of them writes a desired state or a job of its own.
Each one previews first and then applies with the preview's digest, the device's display name and a reason:

| Plane | Preview | Apply |
| --- | --- | --- |
| JSON API (`operate`) | `POST /v1/operator/machines/{id}/device-sync-preview` | `POST /v1/operator/machines/{id}/device-sync-jobs` with `Idempotency-Key`; `201` with `ETag` and `Location`, and a replay returns `200` with the same job |
| Web console (`operate`) | the "Sync device data" form on `/machines/{id}` posts to `/machines/{id}/device-sync-preview` | the confirm page posts to `/machines/{id}/device-sync-jobs` and redirects to `/jobs/{job-id}` |
| CLI | `clawctl-hub job create --kind device-sync --machine <id> --preview` | Replace `REASON` in the printed command with a quoted reason such as `'Refresh inventory'` and run it. |

The CLI names the device, shows its ID and timeout, and explains that the agent will send a fresh, full report without changing settings.
If the job is blocked, follow each printed next step and preview again. Otherwise, keep the printed `--confirm-name`, `--idempotency-key` and `--preview-digest`.
The digest limits creation to the job you reviewed. If the device state changes, preview again. If you lose the response, repeat the exact command with the same reason and key to get the same job.
Use `--preview --json` for the protocol fields.

- The JSON API takes no implied timeout: a body without `execution_timeout_seconds` is refused with `400 BAD_DEVICE_SYNC_TIMEOUT`. The console and CLI fill in 60 seconds.
- A device whose latest check-in does not say `device_sync_v1=true` previews with the `device_sync_capability_unconfirmed` blocker and no create button,
  and apply returns `409 DEVICE_SYNC_CAPABILITY_UNCONFIRMED`. A rename, a retire or restore, a job opened on the device, a changed capability or `jobs_enabled`, or another timeout after the preview returns
  `412 DEVICE_SYNC_PREVIEW_STALE`. A routine check-in or a sync on another device leaves the preview valid.
- A device past its check-in deadline previews with `not_reporting_since`, its last check-in. The console and CLI say the job starts when the
  device next asks the Hub for work and that its timeout counts from that start.
- While a compliance policy withholds jobs from the device, the preview returns `compliance_hold`: the policy and the rules the device fails.
  The console and CLI say the job waits until the device complies, and the page of the job says so until it starts.
- The Devices catalog (`GET /v1/operator/machines/{id}/actions`, `schema_version=9`) lists "Sync device data" among its named actions. It reads the same
  preview, so it is blocked with `device_sync_capability_unconfirmed` and the next step "Update the agent on that device, then wait for its next check-in" whenever create would refuse.
- A replay must come from the same principal and source as the original request, because the cached receipt binds the original audit provenance.

## Fixed protocol

| Field | Fixed value / limit |
| --- | --- |
| job kind | `device-sync` |
| resource | `device` / `sync`; the agent watermark is kept separately per resource |
| spec | `{"kind":"device-sync","schema_version":1}`; unknown, duplicate or a second JSON document are all refused |
| artifact | None; the job digest must be the SHA-256 of the exact spec bytes |
| irreversible | `false` |
| execution timeout | 60 seconds by default; only 1 to 300 seconds is accepted |
| executor effect | Accepts the sync request; after the Hub confirms the terminal state, the existing non-blocking nudge queues one full observation round |
| executor events | exact seq 1 `start` / seq 2 `finish`, both with a `{}` payload |
| executor evidence | fixed rule `device_sync_request_accepted` / command `agent observation queue`; it proves only that the executor accepted the request, and does not claim that the Hub has received a new observation |

After a sync, the machine state still reads only the observations the Hub has stored and their agent / Hub clocks. Do not scan agent logs,
do not treat the executor's success text as actual-state evidence, and do not use "job succeeded" in place of "the Hub `received_at` of a new observation
has moved forward".

## Threat model

| Risk | Enforced boundary |
| --- | --- |
| An old agent claims a job it does not recognize | The latest check-in must state `device_sync_v1=true`; missing or false cannot create a job. The preview shows the blocker, and apply returns `409 DEVICE_SYNC_CAPABILITY_UNCONFIRMED` |
| Sync turned into arbitrary remote execution | The spec has no command, path, URL or free text; the executor strictly decodes the fixed kind/schema and refuses a wrong scope, the irreversible flag and an out-of-range timeout |
| Replayed or rolled-back revision | Uses an independent `device:sync` watermark scope; apply allocates a monotonic revision, an immutable receipt and an idempotency key |
| Observation storm / resource exhaustion | Preview and apply require that the device has no nonterminal job; one terminal nudge has only one buffered signal slot, and repeated signals merge |
| Machine bearer privilege escalation | The agent still pulls only jobs for its own machine ID; a capability report is not operator authority and cannot create a job |
| Self-attestation posing as completion | Verification writes only "request accepted"; whether the new state arrived is judged only from the observation row the Hub received, not from logs or stdout |
| Hub and agent versions out of step | The capability is a nullable per-check-in fact, not guessed from a version string. An old Hub ignores the new JSON field, and an old agent's latest check-in produces no capability row |

This primitive touches no money, secrets, external accounts, public endpoints or system-level privileges. It keeps the agent's user identity,
outbound-only transport, per-machine bearer, lease fencing and the existing observation collector.

## Failure and recovery paths

- The Hub has not confirmed the capability: no job is created. First recover or upgrade that agent, then wait for a new Hub receipt.
- The agent receives a wrong spec, scope, irreversible flag or timeout: it refuses with `PRECONDITION_FAILED` before activation,
  and device settings do not change. After the producer is fixed, a new job must be created with a higher revision; the old lease is not claimed again.
- Lease renewal fails or the Agent stops: the executor context is canceled. The existing lease-expiry/manual-intervention flow handles it,
  and the same expired job is not handed to a second executor.
- The observation still has not arrived after the job's terminal state: the job only means that the sync request was accepted, and the page still shows the original observation as stale/unknown.
  Fix the observation error, then retry with a new revision. There is no machine configuration to roll back.
- The agent binary rolls back: the next check-in no longer carries the capability, the Store's latest value returns to NULL, and the entry point must disappear.
  A sync job that is queued but not yet run is safely refused by the old executor, and no substitute command runs.
- The Hub binary rolls back: the capability uses a separate optional table and adds no
  `machine_checkins` column that an old Hub does not recognize; an old Hub writes check-ins as usual and ignores that table. After the new Hub is restored, it judges
  the capability again from the latest check-in and does not guess from an old row. The previous release `85bbd2d --rollback-compatible` actually passed against the new schema.
- Data retention: a capability row is bound to the exact check-in by a composite foreign key. When the check-in expires, it is cascade-deleted in the same transaction,
  and the newest row keeps its existing protection. The data disclosure lists it under the "check-ins" category, and a dependent row without its own Hub time does not pass as permanent data.

## Enablement status

1. Done: the Store-owned canonical preview/apply and the atomic writer. The public adapters call only this authority.
2. Done: the Web, JSON, CLI and Devices catalog entry, with audit, replay and refusal tests on each plane.
3. Not done: deploying the agent device by device, so that a Hub readiness receipt proves each exact process has reported `device_sync_v1=true`.
   Until a device's agent is updated, its catalog row stays blocked.
4. Not done: with explicit authorization, pick one device other than agent-01 for a live drill, and verify "job terminal state" and "the Hub received a newer observation" separately.

agent-01 takes no part in deployments, drills or denominator adjustments.
