# Hub error API

[繁體中文](ERROR_API.zh-TW.md)

The Hub error API is disabled by default. All four routes return 404 until you set `ERROR_INGEST_ENABLED=true` and restart the Hub. While ingest is off, a read with a valid `errors:read` credential returns HTTP 404 with `{"code":"ERROR_INGEST_DISABLED","message":"Error records are off on this Hub."}`. All other reads return plain-text `404 page not found`. Uploads return the same plain-text 404 for every caller before checking machine credentials.

Set `ERROR_READ_TOKEN_FILE` to a file containing a dedicated opaque bearer token. Restrict file permissions to the Hub service account. The Hub trims surrounding whitespace and loads the token at startup. Restart the Hub after rotation. A missing, unreadable, or empty file denies all reads. The token grants only `errors:read`. Machine and administrator credentials do not grant read access.

## Upload

The Agent writes the first error for each fingerprint to its local log immediately. At the end of the next 60 seconds, it writes any repeats as one record with the first repeat’s `ts` and the sum of their `count` values. Each time it writes a repeat record, another 60-second window begins. After a window with no repeats, the next error is written immediately. Closing the log writes any pending repeats.

For example, three occurrences of the same error within a minute produce two records with counts of 1 and 2. With distinct timestamps, the Hub counts two records and three occurrences.

Send `POST /api/v1/machines/{id}/errors` with the machine bearer credential. The target and record machine IDs must match the authenticated machine. The Hub fills in omitted record machine IDs. Send a JSON array of up to 200 records and at most 256 KiB.

Each record needs an RFC3339 timestamp in `ts`, a nonempty `component` and `code`, a nonblank `fingerprint` of at most 128 bytes, a `level` of `warn` or `error`, and a `count` from 1 to 1,000,000. A missing or whitespace-only fingerprint is treated as absent. Surrounding spaces in a nonblank fingerprint count toward the byte limit.

If a decoded record fails a field check, the Hub refuses the entire batch with HTTP 400 and `INVALID_RECORD`. The message identifies the first failing record, counting from 1, and the field to correct. It omits all submitted values. Correct the field and resend the batch.

```json
{"code":"INVALID_RECORD","message":"Record 2: fingerprint must be 1 to 128 bytes."}
```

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

The **Error records** category in [Data disclosure](OPERATOR-GUIDE.md#see-what-the-hub-keeps-about-a-machine)
counts stored records and one row per device and hour with excess records. It uses the same receipt and hour cutoffs, including for the newest row.

The [agent uploader](OPERATOR-GUIDE.md#agent-error-upload) sends local agent and BAT
logs through the ingest route. The opt-in [issue filer](ERROR_ISSUES.md) reads
stored records and reports recurring errors to GitHub. Both Hub features remain
disabled by default and are enabled separately through their documented settings.

## Operator reads

With `ERROR_INGEST_ENABLED=true`, operators with View can open **Reports → Error records** at
`/reports/errors`. Select a fingerprint to open `/reports/errors/records`. The link carries
the exact fingerprint as a URL-encoded query value. A device's 24-hour count links to that
device's report. With ingest off, both pages return 200 with instructions to enable collection. The operator API returns 404
with code `error_records_off`. To enable collection, set `ERROR_INGEST_ENABLED=1` in the Hub environment and restart the Hub. Devices send records they kept while error records were off at their next check-in. The separate `/api/v1/errors/*` reads still require the
`errors:read` bearer.

| Operator GET | `clawctl-hub report errors` command | Result |
| --- | --- | --- |
| `/v1/operator/error-records/summary` | `top` | Fingerprints ordered by total occurrences, then fingerprint. Each row includes record and device counts, first and last receipt, and a preview of the latest matching record. Fingerprints over 128 bytes retain their counts and a shortened label with `fingerprint_too_long=true`. These rows omit the link and preview fields. |
| `/v1/operator/error-records/devices` | `devices` | Stored records, occurrences and last receipt by device and component. |
| `/v1/operator/error-records/limits` | `limits` | Records and occurrences refused per device and the latest affected UTC hour. |
| `/v1/operator/error-records/records` | `show --fingerprint FINGERPRINT` | Up to 50 records, newest receipt first. Ties use newest device time first, then device ID in descending order. The first record supplies the summary preview. |

Use `since=24h` (default), `7d` or `30d` and an optional `machine` ID.
Stored records use Hub receipt time. The device's `ts` is shown separately. The console displays both times and the start of each refusal hour in the Hub’s local time zone. It shows receipt times and hour boundaries to the second. An exact
`component` filter applies to summary, devices and records. Refusal totals include all components in the UTC hours that overlap the window,
including the entire first hour. Responses contain `rows`. Summary and devices return up to 200 rows
and set `more` when additional groups exist. To list records, supply the exact nonblank
`fingerprint` (up to 128 bytes). Pass `next_cursor` back as `cursor` with the same
fingerprint and filters to continue in the original window.

The CLI uses the same Hub discovery and `--hub-url` options as `report software`.
Use `--since`, `--machine`, `--component` and `--cursor` for the corresponding parameters
and `--json` for the operator response. The report is paged and has no whole-report export.

If the table changes a fingerprint or it starts or ends with whitespace, `top` prints a command below the table. Paste that command to keep the exact fingerprint and any `--since`, `--machine` and `--component` filters. For example, a fingerprint ending in a space can be selected with `clawctl-hub report errors show --fingerprint-encoded test%20spaces%20`.

Use either `--fingerprint` or `--fingerprint-encoded`. The encoded form represents each UTF-8 byte outside `A–Z a–z 0–9 . _ ~ -` as `%XX`. A space is `%20` and a literal plus is `%2B`. The byte limit applies to the decoded fingerprint.

### Reopen a record list

The operator API returns HTTP 400 with `BAD_REQUEST` for these selections.

| Selection | API message | CLI message |
| --- | --- | --- |
| Missing or blank fingerprint | Set fingerprint to list records. | Use --fingerprint to select error records. |
| Fingerprint over 128 bytes | Set fingerprint to at most 128 bytes. | Set --fingerprint to at most 128 bytes. |
| Empty, undecodable or mismatched cursor, or more than 30 days since the first page | This cursor is not valid for these filters. Remove cursor to start from the first page. | This cursor is not valid for these filters. Run the command again without --cursor. |

On the console, **Open the first page** removes the invalid cursor and keeps the fingerprint, period, device and component. For an unusable fingerprint or a malformed link, choose **Back to error records** to select a fingerprint at `/reports/errors`.

### Record display

The console and CLI text show **Version not reported** for an empty version and **No context supplied** for missing context, `null` or `{}`. The API and `--json` keep the original values.

Display text carries a `truncated` flag. Labels are limited to 256 bytes, first-line previews
to 512 bytes and multiline messages to 4,096 bytes. Context keeps up to six levels,
64 entries and 8,192 encoded bytes, with up to 1,024 bytes per key or string.
`context_truncated` marks a shortened context. Device states are `active`, `retired` and
`unknown`. An unknown device appears by ID.
