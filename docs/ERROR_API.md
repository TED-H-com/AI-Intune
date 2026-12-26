# Hub error API

The Hub error API is disabled by default. All four routes return 404 until you set `ERROR_INGEST_ENABLED=true`. While ingest is off, a read with a valid `errors:read` credential returns HTTP 404 with `{"code":"ERROR_INGEST_DISABLED","message":"Error records are off on this Hub."}`. All other reads return plain-text `404 page not found`. Uploads return the same plain-text 404 for every caller before checking machine credentials.

Set `ERROR_READ_TOKEN_FILE` to a file containing a dedicated opaque bearer token. Restrict file permissions to the Hub service account. The Hub trims surrounding whitespace and loads the token at startup. Restart the Hub after rotation. A missing, unreadable, or empty file denies all reads. The token grants only `errors:read`. Machine and administrator credentials do not grant read access.

## Upload

Send `POST /api/v1/machines/{id}/errors` with the machine bearer credential. The target and record machine IDs must match the authenticated machine. The Hub fills in omitted record machine IDs. Send a JSON array of up to 200 `errlog.Record` values and at most 256 KiB. Each record requires a timestamp, component, code, non-empty fingerprint of at most 128 bytes, error/warn level and count between 1 and 1,000,000.

The Hub stores up to 240 new records per machine in a rolling hour of Hub receipt time, across all components. Receipt times count in whole seconds. It processes records in input order. A record uses one slot regardless of its `count`. The Hub ignores repeats of a stored `(machine_id, fingerprint, ts)` key, even at the limit.

A successful upload returns three counts, for example `{"inserted":1,"dropped":0,"limited":2}`.

- `inserted` counts new records stored.
- `dropped` counts records that contain recognized secrets or fail the record schema after the Hub redacts metadata, messages and nested context.
- `limited` counts records omitted because the machine reached its limit. Each upload of an unstored record at the limit contributes to the totals.

## Read

Use the `errors:read` bearer token for all three reads. Set `since` to an inclusive RFC3339 timestamp. It defaults to 30 days ago.

- `GET /api/v1/errors?since=&component=&machine=&limit=` returns stored records by record timestamp, newest first. Component and machine filters match exactly. The limit defaults to 200 and accepts 1–1000.
- `GET /api/v1/errors/top?since=` returns up to 200 fingerprint groups ordered by total count, with `fingerprint`, `first_seen`, `last_seen`, `count`, and distinct `machines`. Counts sum stored record counts within the selected timestamp window.
- `GET /api/v1/errors/limits?since=` returns one row per machine and UTC receipt hour with limited records. Rows start at or after `since`, newest hour first, then by machine ID. The response is `[]` when no rows match.

Each read accepts only the parameters listed for it, once each. An empty value uses the default. Unknown or repeated keys and malformed query encoding return HTTP 400 with `INVALID_QUERY` and the accepted parameter names. Invalid timestamps return `INVALID_SINCE`. An invalid record limit returns `INVALID_LIMIT`. The Hub checks the read credential before validating the query.

In this example, `GET /api/v1/errors/limits?since=2026-01-01T12:00:00Z` returns one row for two limited records whose `count` values total seven occurrences.

```json
[{"machine_id":"machine-a","hour":"2026-01-01T12:00:00Z","records":2,"occurrences":7}]
```

The Hub logs the machine ID and UTC hour on the first limited record for each machine in that hour.

## Storage and retention

Error telemetry is stored in `<hub database path>.errors.sqlite` with its own WAL and writer. A batch commits in one transaction before acknowledgment, without acquiring the fleet database writer. Include this file and its SQLite WAL state in any backup that must preserve error history. Schema creation is additive and idempotent at store open, following the main store schema initialization pattern.

The Hub's automatic pruning removes error records and hourly totals older than 30 days. The cutoff applies to each record's receipt time and each total's UTC hour. The retention log counts only deleted error records. `clawctl-hub prune` and its preview cover the fleet database and leave error records to the automatic pruning. Fingerprint aggregates include only retained records.

The [agent uploader](OPERATOR-GUIDE.md#agent-error-upload) sends local agent and BAT
logs through the ingest route. The opt-in [issue filer](ERROR_ISSUES.md) reads
stored records and reports recurring errors to GitHub. Both Hub features remain
disabled by default and are enabled separately through their documented settings.

## Operator reads

With `ERROR_INGEST_ENABLED=true`, operators with View can open **Reports → Error records** at
`/reports/errors`. Select a fingerprint to open `/reports/errors/records`. The link carries
the exact fingerprint as a URL-encoded query value. A device's 24-hour count links to that
device's report. With ingest off, both pages return 200 with instructions to enable collection. The operator API returns 404
with code `error_records_off`. To enable collection, set `ERROR_INGEST_ENABLED=1` in the Hub environment and restart the Hub. The separate `/api/v1/errors/*` reads still require the
`errors:read` bearer.

| Operator GET | `clawctl-hub report errors` command | Result |
| --- | --- | --- |
| `/v1/operator/error-records/summary` | `top` | Fingerprints ordered by total occurrences, then fingerprint. Each row includes record and device counts, first and last receipt, and a preview of the latest matching record. Fingerprints over 128 bytes retain their counts and a shortened label with `fingerprint_too_long=true`. These rows omit the link and preview fields. |
| `/v1/operator/error-records/devices` | `devices` | Stored records, occurrences and last receipt by device and component. |
| `/v1/operator/error-records/limits` | `limits` | Records and occurrences refused per device and the latest affected UTC hour. |
| `/v1/operator/error-records/records` | `show --fingerprint FINGERPRINT` | Up to 50 records, newest receipt first. Ties use newest device time first, then device ID in descending order. The first record supplies the summary preview. |

Use `since=24h` (default), `7d` or `30d` and an optional `machine` ID.
Stored records use Hub receipt time. The device's `ts` is shown separately. The console displays both times and the start of each refusal hour in the Hub’s local time zone. An exact
`component` filter applies to summary, devices and records. Refusal totals include all components in the UTC hours that overlap the window,
including the entire first hour. Responses contain `rows`. Summary and devices return up to 200 rows
and set `more` when additional groups exist. Records requires `fingerprint`. Pass
`next_cursor` back as `cursor` with the same filters to continue in the original window.

The CLI uses the same Hub discovery and `--hub-url` options as `report software`.
Use `--since`, `--machine`, `--component` and `--cursor` for the corresponding parameters
and `--json` for the operator response. The report is paged and has no whole-report export.

Display text carries a `truncated` flag. Labels are limited to 256 bytes, first-line previews
to 512 bytes and multiline messages to 4,096 bytes. Context keeps up to six levels,
64 entries and 8,192 encoded bytes, with up to 1,024 bytes per key or string.
`context_truncated` marks a shortened context. Device states are `active`, `retired` and
`unknown`. An unknown device appears by ID.
