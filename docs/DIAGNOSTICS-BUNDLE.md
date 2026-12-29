# Devices "collect diagnostics" bundle

This document describes the diagnostics bundle an Agent sends when the Hub asks it to collect diagnostics.
It covers the bundle's shape and limits, how it travels, what it never holds, which Store authority creates the job and reads the bundle back,
and how an operator starts the job and reads the bundle from the console, the JSON API and the CLI.

## Decision

"Collect diagnostics" is a fixed device action, built on the same Store core as
[sync device data](DEVICE-SYNC.md). The Hub creates one fixed `collect-diagnostics` job; the Agent answers it with one small, redacted bundle
of facts it already knows. The job runs no shell, reads no path or URL that an operator supplies, uploads no file, restarts no service
and changes no device settings.

Operators start it from the device page, the JSON API or the CLI, and read the bundle on its own page, through the API or with
`job diagnostics` (see [Operator transports](#operator-transports)).

## What the bundle holds

The bundle is one JSON object, `schema_version` 1, that `model.DecodeDiagnosticsBundle` decodes strictly: unknown fields, a second JSON
document and times that are not UTC are refused.

| Field | What it holds |
| --- | --- |
| `collected_at` | When the Agent built the bundle, UTC, whole seconds |
| `agent` | Agent version, operating system, architecture, Go version, when the Agent process started, and whether it runs as root |
| `host` | Uptime, root disk free and total bytes, and how old the Agent's last observation is; uptime and observation age are `null` when the Agent could not read them |
| `journal` | The Agent's job watermark journal: for each resource, the highest revision it has seen and the highest it has applied, at most 64 entries, with `journal_omitted` counting the rest |
| `recent_log` | The newest Agent log lines, oldest first, at most 200 lines of at most 512 bytes each, with `omitted_lines` and `redacted_lines` counts |

The whole bundle is at most 48 KiB. When the log lines would push it past that, the Agent drops the oldest lines first and counts them
in `omitted_lines`. Before sending, the Agent decodes its own bundle with the same function the Hub uses, so it never sends one the Hub would refuse.

## What it never holds

- No credential. Each log line passes through `errlog.Redact` before it enters the Agent's in-memory ring, and the bundle validation refuses
  any text that `errlog.ContainsSecret` still flags, which also flags email addresses.
- No file contents, environment variables, process lists, shell history, configuration files or network captures.
- No log line from before the Agent process started. The ring lives in memory, holds only what this Agent process logged, and is gone when the process exits.
- No control characters or invalid UTF-8; each line is trimmed on a rune boundary.

## Fixed protocol

| Field | Fixed value / limit |
| --- | --- |
| job kind | `collect-diagnostics` |
| resource | `device` / `diagnostics`; its watermark scope is separate from `device` / `sync` |
| spec | `{"kind":"collect-diagnostics","schema_version":1}`; the executor refuses any other spec, resource, irreversible flag or timeout before it collects anything |
| artifact | None; the job digest is the SHA-256 of the exact spec bytes |
| irreversible | `false` |
| execution timeout | 60 seconds by default; only 1 to 300 seconds is accepted |
| executor events | seq 1 `start` with `{}`, seq 2 `diagnostics` with the bundle, seq 3 `finish` with `{}` |
| executor evidence | fixed rule `diagnostics_bundle_sent` / command `agent diagnostics bundle`; it proves only that the bundle was collected and sent with this job |
| capability | `collect_diagnostics_v1=true` at every check-in, stored per check-in like `device_sync_v1` |
| Windows | allowed, like `noop` and `device-sync` |

The Agent sends the `diagnostics` event before the verification and the finish event. If the Hub refuses the bundle, the Agent abandons the
job without applying its revision, so a refused bundle never shows as a finished job.

## Hub and Store authority

- At ingest, the Hub refuses a `diagnostics` event whose payload is not one valid bundle with `400 BAD_REQUEST`, and stores nothing for it.
  The error says what is wrong with the bundle and does not repeat its text.
- `Store.PreviewOperatorCollectDiagnostics` and `Store.ApplyOperatorCollectDiagnostics` share the fixed device action core with device sync:
  the preview pins the latest check-in and its capability, the machine lifecycle, `jobs_enabled`, nonterminal-job occupancy and the
  `device:diagnostics` revision; apply creates the desired state, job, immutable idempotency receipt and audit in one transaction, and
  returns a typed rejection for an unconfirmed capability, a retired device, disabled jobs, an active job or a stale preview. The audit action
  is `collect-diagnostics`.
- A success replay requires the exact `start` / `diagnostics` / `finish` transcript, with a valid bundle, from the job's own executor.
- `Store.JobDiagnosticsBundle` reads the bundle back. It trusts only an executor event with lease authority from the job's own machine,
  refuses a job with more than one bundle, and reports that no bundle has arrived until one does.
- The existing job evidence read shows only the bundle's size, not its contents.

## Operator transports

All three transports call the one Store authority above and need the `operate` capability to start a job and `view` to read a bundle.
Service tokens can do neither, because the bundle holds log lines.

| Step | Web console | JSON API | CLI |
| --- | --- | --- | --- |
| Preview | Device page > Collect diagnostics, with a timeout (60 seconds by default) and a reason; the confirmation page shows the device, the latest check-in and whether its Agent said it can collect diagnostics | `POST /v1/operator/machines/{id}/collect-diagnostics-preview` with `execution_timeout_seconds` (no default) | `clawctl-hub job create --kind collect-diagnostics --machine <id> --preview` |
| Create | Type the device name to confirm; the console then opens the job's diagnostics page | `POST /v1/operator/machines/{id}/collect-diagnostics-jobs` with `Idempotency-Key`, the typed name, the preview digest and a reason; fresh `201`, replay `200` | Replace `REASON` in the printed command with a quoted reason such as `'Investigate missed reports'` and run it. |
| Read | `/jobs/{id}/diagnostics`, linked from the job page; it says when the bundle has not arrived yet | `GET /v1/operator/jobs/{id}/diagnostics`; `received=false` and a null bundle until it arrives | `job diagnostics <job-id>`, or `--json` for the API's answer |

The CLI shows the device name, ID, timeout and what the redacted bundle will contain. Device settings stay unchanged.
If the job is blocked, follow each printed next step and preview again. Otherwise, keep the printed `--confirm-name`, `--idempotency-key` and `--preview-digest`.
The digest limits creation to the job you reviewed. If the device state changes, preview again. If you lose the response, repeat the exact command with the same reason and key to get the same job.
Use `--preview --json` for the protocol fields.

The create refuses an Agent that never said it can collect diagnostics with `409 COLLECT_DIAGNOSTICS_CAPABILITY_UNCONFIRMED`, and a
preview that no longer matches the device with `412 COLLECT_DIAGNOSTICS_PREVIEW_STALE`: a rename, a retire or restore, a job opened on
the device, a changed capability or `jobs_enabled`, or another timeout. A routine check-in or a collection on another device leaves the
preview valid. The Devices catalog
(`GET /v1/operator/machines/{id}/actions`, `schema_version=9`) lists "Collect diagnostics" from the same preview, blocked with
`diagnostics_capability_unconfirmed` and the next step "Update the agent on that device, then wait for its next check-in" whenever
create would refuse. The read answers `404 JOB_NOT_FOUND` for any job that is not a collect diagnostics job.

## Threat model

| Risk | Enforced boundary |
| --- | --- |
| An old Agent claims a job it does not recognize | The latest check-in must state `collect_diagnostics_v1=true`; missing or false cannot create a job |
| Diagnostics turned into arbitrary collection | The spec has no command, path, URL or free text; the bundle has a fixed shape with no free-form fields besides redacted log lines |
| A credential leaks through the log | Lines are redacted before they enter the ring, and both the Agent and the Hub refuse a bundle that still holds text that looks like a credential |
| A forged or second bundle | The reader trusts only the job's own executor with lease authority and refuses a second bundle event |
| Oversized payload | The bundle is capped at 48 KiB, 200 lines and 64 journal entries, checked by the Agent before sending and by the Hub at ingest |

## Retention

The bundle is stored as the payload of the job's `diagnostics` event and lives as long as that job's events. The Hub's retention pruning does
not remove job events today.

## Enablement status

1. Done: the bundle shape, the Agent collector, the capability handshake, the Hub ingest check, and the Store preview, apply and bundle reader.
2. Done: the Web console, the JSON API, the CLI and the Devices catalog entry, and the bundle page, API read and `job diagnostics` command.
3. Not done: deploying the Agent device by device, so that a Hub check-in proves each process reports `collect_diagnostics_v1=true`.
