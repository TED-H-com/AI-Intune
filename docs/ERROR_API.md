# Hub error API

The Hub error API is disabled by default. All four routes return 404 until you set `ERROR_INGEST_ENABLED=true`.

Set `ERROR_READ_TOKEN_FILE` to a file containing a dedicated opaque bearer token. Restrict file permissions to the Hub service account. The Hub trims surrounding whitespace and loads the token at startup. Restart the Hub after rotation. A missing, unreadable, or empty file denies all reads. The token grants only `errors:read`. Machine and administrator credentials do not grant read access.

## Upload

Send `POST /api/v1/machines/{id}/errors` with the machine bearer credential. The target and record machine IDs must match the authenticated machine. The Hub fills in omitted record machine IDs. Send a JSON array of up to 200 `errlog.Record` values and at most 256 KiB. Each record requires a timestamp, component, code, fingerprint, error/warn level and count between 1 and 1,000,000.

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
