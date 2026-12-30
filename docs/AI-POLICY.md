# AI roles and policy delivery

An AI role combines duties, tools, guidance and machine requirements. Publishing a revision leaves devices on their current assignments. Assign a specific revision to a device or channel to roll it out. Use the delivery report to see which agents have accepted a signed envelope.

## Set up signing

On the Hub host, create a key in a private directory outside the replicated database.

```sh
clawctl-hub ai-policy keygen --out /etc/clawctl/ai-policy.pem
```

The command creates a new file with mode `0600` and prints the key ID and public key. It refuses to overwrite a file. Keep a protected off-host copy separate from database backups.

Set `--ai-policy-signing-key /etc/clawctl/ai-policy.pem` on `clawctl-hub serve`, or set `CLAWCTL_AI_POLICY_SIGNING_KEY` to that path. The file must be a regular file with mode `0600`, at most 4 KiB, containing an Ed25519 private key in PKCS#8 PEM format. The Hub refuses symlinks. A missing or invalid configured file stops startup. Leave the path unset to allow publication with assignment and issuance off. Check signing state with `clawctl-hub ai-role list`.

## Write a draft

Save a UTF-8 JSON object in `draft.json`. The Hub assigns the revision. Omit `revision` or set it to zero.

```json
{
  "schema": "ai-role/v1",
  "role": "client",
  "duties": ["Review changes to client applications"],
  "tools": ["claude", "codex"],
  "guidance": {
    "allowed": ["Read project documentation"],
    "forbidden": ["Store credentials in project files"],
    "approval_required": ["Deploy to production"]
  },
  "requirements": {
    "mcp": {
      "allow": [{"id": "docs", "url": "https://mcp.example.com/docs/*"}],
      "deny": [{"id": "shell", "name": "shell-exec"}]
    },
    "usage": {"claude_code_metrics": false}
  }
}
```

- Use `ai-role/v1` and a role name matching `^[a-z][a-z0-9-]{0,31}$`. The draft limit is 256 KiB. The canonical document limit is 32 KiB. Keys must be known, lowercase and unique.
- Each duties or guidance list holds up to 32 distinct strings of 1 to 200 Unicode characters. Omit surrounding whitespace. Text and command arguments exclude controls, format and private-use characters, line and paragraph separators, and the replacement character. Keep secrets out of all text, URLs and commands.
- `tools` lists up to 16 distinct names from `agy`, `claude`, `codex`, `gemini`, `grok` and `openclaw`. The Hub sorts this list and preserves the order of other lists.
- Each MCP list holds up to 64 entries. Each `id` follows the role name rule and is unique across both lists. An allow entry names exactly one `url` or `command`. A deny entry may instead specify a `name` matching `^[A-Za-z0-9_-]{1,64}$`. A null or omitted allowlist leaves it unmanaged. An empty array permits no server.
- A URL begins with `http://` or `https://` and contains up to 512 printable ASCII bytes without spaces. A command is an array of 1 to 32 strings, each 1 to 512 UTF-8 bytes. `claude_code_metrics` is a boolean.

The preview lists paths on Linux, macOS and Windows. Claude Code enforces managed settings. Codex requirements are verified only and depend on administrator configuration. The role file gives agents advisory guidance. Desktop applications, IDE integrations and SDK in-process servers are outside these targets.

## Publish and roll out

Use Admin for changes and the helper install command. View can list roles, inspect revisions and read the delivery report. The HTTP commands accept `--hub-url URL` and `--json`. Each write previews the change, checks the exact confirmation, and applies the preview digest with the expected revision and an idempotency key.

```sh
clawctl-hub ai-role publish --file draft.json --confirm client
clawctl-hub ai-role show client --revision 1
clawctl-hub ai-role assign --channel canary --role client --revision 1 --confirm canary
clawctl-hub ai-policy report
clawctl-hub ai-role assign --channel stable --role client --revision 1 --confirm stable
```

Start with `canary`. Review delivery before assigning the same revision to `stable`. The first revision is 1. Changed content creates the next revision. Identical content returns `unchanged`. A pin stays on its revision until the scope is reassigned.

For one device, use its machine ID from `clawctl-hub machines list`. A machine role overrides the channel. Use `--none` to remove the effective role even when the channel assigns one, or `--inherit` to return to the channel assignment.

```sh
clawctl-hub ai-role assign --machine box1 --role client --revision 1 --confirm box1
clawctl-hub ai-policy report --machine box1
clawctl-hub ai-role assign --machine box1 --none --confirm box1
clawctl-hub ai-role assign --machine box1 --inherit --confirm box1
```

The [operator API](API-SURFACE.md) previews the canonical document, digest, differences, targets and count of older pins. Assignment previews list affected machines, effective roles before and after, and delivery eligibility. Eligible service tokens can use `ai-role list`, `ai-role show` and `ai-policy report`. The `ai_policy` operator tool reads the report with an optional `machine_id`.
See the [AI Group Policy v1 design](design/ai-group-policy.md) for the protocol, file ownership rules and trust boundaries.

## Use the console

Open **Devices > AI policy** to check the signing key, published roles, assignments and each device's **Delivered** status. Select a role to see its document, files, revisions and assignments. Select a revision to inspect or assign that version.

- **Publish a role.** As an administrator, paste the `ai-role/v1` document and select **Preview publish**. Review the changes and files. Type the role name exactly and publish the revision. Existing assignments keep their revision.
- **Assign a role.** With signing configured, choose a device or channel and enter the device name or ID, or the channel name. Choose a role revision or **No role**. For a device, you can also choose **Use the channel assignment**. Select **Preview assignment**, review the affected devices and type the scope ID shown on the page. Select **Assign**.

The **Devices** table on **AI policy** shows **Delivered**, **Applied**, **Checked** and **In effect** for each active device, and the first metric counts devices where the role is in effect.

Select a device to open its **AI policy** section. It shows the effective role, assignment source, **Delivered**, **Applied**, **Checked**, **In effect** and **Policy helper** (state, version and report time). The latest issue follows with its issue time, expiry and mode. **Managed files** then shows the policy helper result, file check, credential scan and next step for each file. The next step uses the same sentence as its Attention finding. Administrators can use **Change role** here when signing is configured.

## Install the policy helper

Agent join, install and upgrade scripts never install, enable or run the policy helper. An administrator installs it separately on each device. It pins the machine ID and the Hub's public signing key and runs as root or Windows SYSTEM.

As Admin, open the device's **AI policy** section. **Install the policy helper** appears for a device with an effective role when the helper reports `not_installed`, `config_unusable` or a rejection with `machine_mismatch` or `key_mismatch`. The Hub needs a public URL, a signing key and a helper for the device's reported platform.

To request the same command for an active device from the CLI, use its machine ID.

```sh
clawctl-hub ai-policy helper-install --machine ID [--json] [--hub-url URL]
```

Copy the entire command block to the device. The link lasts one hour and expires on Hub restart. Request a fresh command if the link expires. The command downloads the helper into a temporary directory, checks its SHA-256 before installation and removes the directory on exit.

| Device | Where to run the command | Verification and installation |
|---|---|---|
| Linux | A root shell | `sha256sum -c -` verifies the file before `clawctl-policy-helper install`. |
| macOS | Terminal | `shasum -a 256 -c -` verifies the file before `sudo` runs the installer. |
| Windows | PowerShell as administrator | `Get-FileHash -Algorithm SHA256` verifies the file before `clawctl-policy-helper.exe install`. |

If installation prints `agent_user_ambiguous`, add `--agent-user <name>` to the `install` line inside the block. Replace `<name>` with the account running the agent and run the whole block again.

### Offline installation

From the Hub's [release](RELEASE.md), obtain `clawctl-policy-helper-<os>-<arch>.tar.gz` and the signed `SHA256SUMS`. Choose `linux`, `darwin` or `windows` and `amd64` or `arm64`. Verify the manifest signature and compare the archive's SHA-256 with its entry before extraction. Each archive contains one executable.

Get the machine ID from `clawctl-hub machines list` and the public key from `clawctl-hub ai-role list`. Transfer the verified archive and these values to the device. Extract it and run the following command as root from the extraction directory. On Windows, use `.\clawctl-policy-helper.exe` in elevated PowerShell.

```sh
./clawctl-policy-helper install --machine '<machine_id>' --key 'ed25519:<base64url>'
```

### Check and manage the installation

Installation registers a recurring trigger and runs the helper once. Reinstall to pin a new key. Reinstallation preserves the enabled setting. The installed executable is `/usr/local/libexec/clawctl/clawctl-policy-helper` on Linux and macOS or `%ProgramFiles%\clawctl\clawctl-policy-helper.exe` on Windows. Run it with one of the following commands. All except `status` require root or an elevated administrator.

| Command | Effect |
|---|---|
| `status` | Read the current helper status. |
| `disable` | Stop applying changes and keep the current managed files. |
| `enable` | Resume applying policy and run once. |
| `run` | Run one policy check immediately. |
| `uninstall [--purge]` | Remove the trigger and executable. Add `--purge` to remove configuration, state, status and the helper-created inbox. This resets rollback protection for the next installation. |

Uninstall leaves managed files in place. To release the role's settings, assign **No role** on the Hub and wait for the enabled helper to apply the revocation before uninstalling.

## Read the policy report

Run `clawctl-hub ai-policy report` to see **Delivered**, **Applied**, **Checked**, **In effect** and **Helper** for each active device. Retired devices are excluded. A receipt with an error shows `state:error`.

Use `clawctl-hub ai-policy report --machine box1` to inspect the latest issue revision, execution mode, envelope digest, issue time and expiry. When **Delivered** has a state other than `none`, the report lists three files in order.

- `claude-code/managed-settings` covers the settings the role owns.
- `codex/requirements` is checked separately. Its result does not affect **Checked** or **In effect**.
- `clawctl/ai-role` holds the role document.

Each file line shows the helper result and authority, the path state, content comparison and secret check. A dash means no value for this issue. Use `--json` for drift and secret categories.

### Delivered

The agent reports which signed envelope it accepted at check-in.

| State | Meaning |
|---|---|
| `none` | No role awaits delivery, or revocation is complete. |
| `agent_update_required` | A role is assigned and the machine has yet to report AI policy support. |
| `monitor_only` | The machine is monitoring only. A first role is withheld or the agent accepted a monitor-only envelope. |
| `pending` | The role awaits issuance or the latest issue awaits acknowledgement. |
| `rejected` | The agent rejected the latest envelope. Review the reported error code. |
| `delivered` | The agent accepted the latest managed role or a revocation that still awaits completion. |

The Hub issues during check-in. Envelopes last seven days and refresh at check-in after 24 hours. Refresh stops for a revocation once the agent holds it and the helper has applied it or is absent. Changing the role digest or execution mode also triggers issuance for an existing issue. The Hub retains issue history for 90 days and always keeps the latest issue per device. It retains published revisions and assignment history without an age limit.

### Applied

| State | Meaning | Next step |
|---|---|---|
| `none` | No issue requires action. | No action needed. |
| `pending` | The Hub awaits an issue or a helper result for it. | Check **Delivered** and **Helper** after the next observation. |
| `monitor_only` | The issue allows monitoring only. | Select managed execution to allow writes. |
| `helper_not_installed` | The helper configuration is absent. | Install and configure the policy helper on the device. |
| `disabled` | The helper is disabled. | Enable the helper on the device to apply the role. |
| `expired` | The helper reports an expired envelope. | Check the device clock and the latest issue at the next check-in. |
| `rejected` | The helper rejected the envelope, its configuration or the path to its policy folder. | Review the code. For `config_invalid`, correct the helper configuration. For `inbox_unsafe`, make the agent account or administrators the only owners and writers of the policy folder and each folder above it, with no links. |
| `problem:status_unreadable` | The agent cannot read a valid helper status. | Check the status file and its permissions on the device. |
| `problem:partial` | The helper completed only part of the issue. | Inspect the file results with `--machine` and resolve the reported errors. |
| `applied` | The helper applied the latest issue. | Review **Checked** for the file comparison. |

**Helper** shows the last reported helper state and version. The status states are `applied`, `partial`, `expired`, `monitor_only`, `disabled`, `rejected` and `no_bundle`. For `no_bundle`, check **Delivered**. The JSON report includes the observation time and any rejection code.

| Helper state | Meaning | Next step |
|---|---|---|
| `unreported` | No helper observation has arrived. | Check the next agent observation. |
| `not_installed` | The configuration is absent. | Install the helper if the device needs a role. |
| `config_unusable` | The configuration cannot be used. | Check its contents and permissions. |
| `status_unavailable` | The status file is absent or unreadable. | Check that the helper runs and the agent can read its status. |

### Checked

| State | Meaning | Next step |
|---|---|---|
| `none` | There is no role to check. A revocation releases the files. | No file check is needed. |
| `pending` | The latest issue, helper result or file check is still pending. | Check **Applied** and review the next agent observation. |
| `matches` | Both the managed Claude settings and the role file match. | Review **In effect**. |
| `problem` | At least one of those files differs or could not be verified. | Use `--machine` to inspect the path state and content for each file. |

**In effect** is `yes` when **Delivered** is `delivered`, **Applied** is `applied` and **Checked** is `matches`. For `no`, review the three receipts in order. A completed revocation shows `no` because the device has no active role.

## Restore, take over or re-create a file

On the machine page, open **AI policy**. An Admin can approve one file at a time on a managed machine with jobs enabled, a restore-capable agent and an enabled helper reporting the current role. The helper's report determines the action beside each writable file.

| Action | When it appears | What approval allows |
|---|---|---|
| **Restore** | An existing file the helper created or took over has drifted. | Rewrite the managed content. |
| **Take over** | The helper reports `takeover_required` for an existing file. | Give the helper authority over the managed content and rewrite it. |
| **Re-create** | The helper reports drift and the file is absent. | Create the file with the role's content. |

Review the machine, file path, effect and changed categories. For Claude settings, the helper rewrites the role's keys and preserves every other key. For the role file it writes the entire file. If the review flags a credential, rotate it. Type the exact machine ID to confirm. The Hub rechecks the preview and opens the new job. A changed preview requires a fresh review. Select the latest result beside the file to reopen its job.

### CLI and API

Use the file ID from `clawctl-hub ai-policy report --machine ID --json`. The first command prints a preview and exits with status 2. The second previews again and applies. The third shows up to 20 approvals, newest first. Add `--json` for the API response.

```sh
clawctl-hub ai-policy restore --machine ID --file FILE_ID
clawctl-hub ai-policy restore --machine ID --file FILE_ID --confirm ID
clawctl-hub ai-policy restores --machine ID
```

1. As a human Admin, send `machine_id` and `file_id` to `POST /v1/operator/ai-file-restores/preview`.
2. Send the same fields, the returned `preview_digest` and `confirm_machine_id` to `POST /v1/operator/ai-file-restores` with an `Idempotency-Key`. Reuse the key and body for retries to get the same job.
3. With View access, read `GET /v1/operator/ai-file-restores?machine=ID` for job states and outcomes. A service token scoped to this read can list approvals. The Hub retains approvals for 90 days and keeps the newest one per machine.

### Before the write

The approval deadline is 30 minutes after creation. Only the machine running the job can request a signed grant from `GET /v1/ai-policy/restore-grants/{job_id}`. The Hub checks the job lease, managed execution, effective role and latest issue. The grant expires at the earliest of three minutes from issuance, lease expiry, the approval deadline and policy expiry.

The helper verifies the signature, machine and validity period. It checks the active policy issue, role, execution mode and target digest again. It inspects the path and file, checks authority for the requested operation and compares the current file version or absence with the approved precondition. A changed file requires a new review unless the helper already manages it and it matches the role. A repeated job returns its recorded result.

### Outcomes

**Running** means the approval has no recorded outcome yet.

| Outcome | Meaning or next step |
|---|---|
| `restored`, `not_needed` | The helper wrote the role or the file already matched. Both count as success. |
| `precondition_changed`, `concurrent_change` | The file changed after approval or during the write. Check the latest file report and review again. |
| `target_changed`, `assignment_changed`, `monitor_only`, `no_role` | Check the role, assignment and execution mode before approving again. |
| `symlink`, `alias`, `not_regular`, `unsafe_permissions` | Check the file type, links and permissions on the machine. |
| `too_large`, `unreadable`, `parse_failed`, `write_failed` | Check file size, access and content on the machine. |
| `grant_invalid`, `grant_expired`, `grant_unavailable` | The machine could not verify or fetch a current approval. Check the job and policy before retrying. |
| `helper_not_installed`, `helper_timeout` | Install the helper or check that it responds. |
| `invalid_report`, `job_failed`, `job_rejected`, `lease_expired` | Open the job to check the machine's result, rejection or last report. |
| `expired` | The job had not started by the approval deadline. Preview again. |

## Compliance

In **Devices > Compliance**, select either or both rules. Their results appear in **Evidence**. They affect the verdict only and never withhold jobs.

| Rule and passing finding | What passes | Grace from issue |
|---|---|---|
| `ai_policy_delivered` | The device holds the assigned AI policy. | Two check-in intervals |
| `ai_policy_in_effect` | The helper applied the delivered policy and both managed files match. | Two check-in intervals plus two observation intervals plus one minute |

For an assigned role in managed mode, device rejection fails both rules immediately (`ai_policy_rejected`). **AI policy in effect** also fails if the helper is missing (`ai_helper_missing`), **Applied** is `rejected`, `disabled`, `expired` or `problem` (`ai_policy_not_applied`), or a managed file fails verification (`ai_file_problem`).

Unmeasured findings include `never_reported`, `ai_policy_unmeasured`, `ai_role_unassigned`, `ai_policy_unsupported` and `ai_policy_monitor_only`. A pending policy without an issue for the current role and execution mode gives `ai_policy_unissued`. After issuance, `ai_policy_pending` stays unmeasured until the grace period ends, then fails if the receipt is still pending. The Hub uses the device's effective intervals and its own clock. A zero interval required by the rule keeps the pending result unmeasured.

## Attention findings

Attention uses file checks and helper file results from issues for this device's current role digest and execution mode. A daily refresh keeps that evidence until a new observation arrives. Under managed execution, Attention checks the two writable files, `claude-code/managed-settings` and `clawctl/ai-role`, for unsafe paths, read errors, takeover requests and drift. Each file gets at most one of these findings, in that order of precedence. A credential can produce a separate finding on the same file.

| Code | Subject | When it appears | Next step |
|---|---|---|---|
| `config.ai-policy-rejected` | `envelope` or `helper` | The agent rejects an issue for the current role and execution mode, the helper reports a rejection, or its configuration is unusable. | For `bundle_invalid`, `signature_invalid` or `role_invalid`, upgrade the agent or re-install the rejecting helper at the Hub's version. For `key_mismatch`, helper `machine_mismatch` or `config_invalid`, re-run the policy helper install. For helper `inbox_unsafe`, make the agent account or administrators the only owners and writers of the policy folder and each folder above it, with no links. For agent `machine_mismatch`, collect device diagnostics. For `revision_rollback`, check the Hub's clock. For `not_yet_valid` or `expired`, correct the device clock. |
| `config.ai-file-unsafe` | File ID | The file check path state or, failing that, the helper result is `symlink`, `alias`, `not_regular`, `too_large` or `unsafe_permissions`. | Replace a symbolic link with a regular file or folder, a hard-linked file with a single-link copy, or an irregular file with a regular file. Reduce oversized files to 64 KiB or less. For unsafe permissions, give administrators ownership and exclusive write access to the file or affected folder. |
| `config.ai-file-unreadable` | File ID | With no unsafe state, the first match is an `unreadable` path, `parse_failed` content, or a helper result of `unreadable`, `parse_failed`, `write_failed` or `concurrent_change`. | For agent read errors, allow every device user to read the file. For helper read errors, check the disk. Correct syntax for parse errors. For write errors, check free space and folder permissions. For concurrent changes, stop the other program writing the file. |
| `config.ai-file-takeover` | File ID | The helper reports `takeover_required` and the file has no unsafe or unreadable state. | An administrator reviews the takeover under **AI policy** → **Managed files** on the device page, with `clawctl-hub ai-policy restore --machine ID --file FILE_ID` or with `POST /v1/operator/ai-file-restores/preview`. |
| `config.ai-file-drifted` | File ID | The helper reports `drifted` or the file check reports `drifted` content. The file has no unsafe or unreadable state and the helper does not require takeover. | An administrator reviews the restore under **AI policy** → **Managed files** on the device page, with `clawctl-hub ai-policy restore --machine ID --file FILE_ID` or with `POST /v1/operator/ai-file-restores/preview`. |
| `config.ai-file-secret` | File ID + `@` + `check_token[3:15]` | The check reports `found` with a non-empty token on any of the three files, including `codex/requirements`, in either execution mode. | Remove the credential from the file and rotate it. |

The drift or takeover finding clears five minutes after both the helper and the file check stop reporting the change.

Acknowledgements and deferrals bind to the machine and the finding key (`Kind|Code|Subject`). A changed file that contains a credential has a new token and opens a new finding. An earlier acknowledgement or deferral does not carry over.

## Claude Code usage collection

When the stored role enables `claude_code_metrics`, the agent receives Claude Code's OTLP/JSON metrics at `http://127.0.0.1:19877/v1/metrics`. This applies in managed and monitor-only modes. The receiver stays on after the issue expires. Revoking the role or turning off metrics stops the receiver. The agent still finishes and uploads open windows.

The agent keeps only token counts for uncached input, output, cache reads and cache writes, grouped by UTC minute, model and a keyed session reference. Unrecognized models become `other`. The agent converts a session UUID to a reference with a private HMAC key. A missing or invalid UUID gives an empty reference. The agent discards the raw ID, every other attribute, prompts and all other metrics. The key stays on the device.

The key is in `<config>/usage/hmac.key`. The agent queues batches in `<cache>/usage/spool/` and saves the last batch sequence in `<cache>/usage/state.json`. The default directories belong to the account running the agent.

| System | `<config>` | `<cache>` |
|---|---|---|
| Linux | `~/.config/clawctl` | `~/.cache/clawctl` |
| macOS | `~/Library/Application Support/clawctl` | `~/Library/Caches/clawctl` |
| Windows | `%APPDATA%\clawctl` | `%LOCALAPPDATA%\clawctl` |

On Linux, `XDG_CONFIG_HOME` and `XDG_CACHE_HOME` override the default base directories. When `CLAWCTL_CONFIG` specifies a configuration file, its parent directory is `<config>`.

A window closes 90 seconds after its minute ends. The agent removes a batch when its oldest window starts more than 7 days ago. If the spool exceeds 10 MiB, the agent removes the oldest batches first.

The agent uploads up to 10 batches per pass, oldest first, to `POST /v1/usage/batches` with the machine credential. Each batch holds up to 500 windows. The agent removes accepted batches (HTTP 201 or 200) and logs and removes refusals (400, 409 or 413). Other failures keep the batch queued. A 404 pauses uploads for one hour. A 401 or 403 pauses them for 10 minutes. Other failures start a one-minute pause that doubles on each retry up to 30 minutes. A successful upload resets the delay.

Each observation reports `usage_receiver` to the Hub. The state is `off` when no verified role enables collection, `listening` when the receiver is ready, or `unavailable` when it cannot start. If another process uses port 19877, the state stays `unavailable` until the port is free and the agent binds it. The agent retries every five minutes.

## Usage report

Open **Reports > AI usage** at `/reports/usage` to see every active machine and the fleet totals. Choose **Today**, **7 days**, **14 days** or **30 days** and select **Show**. The report covers 1 to 30 calendar days in the usage day zone including today, with 7 days by default. It includes measurements from midnight on the first day up to, but excluding, midnight after the last day.

Select a machine to open **AI usage** on its page. **Usage collection** shows whether the agent's local Claude Code receiver is collecting, unavailable, off or has never reported. The table shows the last seven days, newest first. **Export CSV** gives one row per machine from the fleet report or one row per day from the machine page. Empty cells mean there was no measurement. A measured zero appears as 0.

- **Claude Code** adds uncached input, cache reads, cache writes and output tokens for windows that start in the period. Sessions count distinct non-empty references on each machine. A session that spans midnight counts once in each day's row and once in the period total. The Hub expects metrics when the effective AI role enables `requirements.usage.claude_code_metrics`. A machine role or an explicit `none` takes precedence over the channel role.
- **OpenClaw** counts scheduled runs, failed runs and measured tokens. Each job at a given time on a machine counts once across both run logs. The Hub prefers a measured token count, then the SQLite run log. Only `error` counts as failed and only `ok` updates the last success time. The Hub expects runs when the latest OpenClaw tool observation shows it installed.

**Data** means at least one window or run occurred in the period. An expected source without measurements shows **No data**. Otherwise Claude Code shows **Off** and OpenClaw shows **Not installed** or **Not reported**, depending on the last software observation.

The total adds the available token counts. **Partial** means an expected source has no data or a run has an unknown token count. The fleet total is partial if any machine is partial. With neither source measured, the total is **No data** if a source was expected and **Not collected** otherwise.

Use `clawctl-hub report usage` for the fleet or `clawctl-hub report usage --machine ID --days 14` for daily rows. Add `--json` or `--csv` to select the format. The same report is available through `GET /v1/operator/usage` with optional `days` and `machine` query parameters and the read-only operator agent tool `usage` with optional `days` and `machine_id`.

## Usage lights

The fleet report shows three lights for each active device. Open a device to see today's token count, recent activity and affected jobs. The lights always describe current conditions, even on a 30-day report. The Hub evaluates them every minute. Budget and rate count both Claude Code and measured OpenClaw tokens, including runs without a job reference. Each OpenClaw run counts once.

- **Daily budget** starts **Off** (`off`). A configured device is **Within budget** (`within`) until it reaches the daily threshold. **Over budget** (`over`) opens one alert for the device and day. Midnight in the day zone starts a new budget. Changing to a different calendar day, turning the budget off or raising it above the current count closes the alert without a recovery message.
- **15-minute rate** starts **Off** (`off`). With fewer than three distinct minutes of data in the last hour, it shows **Not enough data** (`not_enough_data`). Otherwise it shows **Below threshold** (`below`) or **Rate high** (`high`) when the last 15 minutes reach the threshold. An open alert stays high until the rate remains strictly below 80% for 30 minutes. A gap of more than two minutes between checks restarts the timer. Recovery sends one notice. Turning the rate off ends the alert silently.
- **OpenClaw stall** shows **None** (`none`) or **Suspected stall** (`suspected`) with the affected job references. The Hub checks eight days of runs per named job. By default the last three runs must each use tokens, the last three must each report `error`, and the last six hours must contain a run and no `ok`. A later success clears the alert and triggers recovery. Eight days without a run clears it silently.

  Each reference starts with `job-` followed by the first eight lowercase hexadecimal characters of the SHA-256 hash of the machine ID, a zero byte and the OpenClaw job ID, in that order. To find the job on the device, substitute the machine ID and each candidate job ID in `printf '%s\0%s' MACHINE_ID JOB_ID | sha256sum | cut -c1-8`. Match the output to the eight characters after `job-`.

Open **Tenant administration > Usage alerts** at `/tenant/usage-alerts`. View can read the rules. Admin can preview changes, enter a reason and type `USAGE ALERTS` to apply. The IANA day zone defaults to `UTC` and also sets usage report days. Leave either token threshold blank to turn it off, or enter 1 to 1000000000000. Set the token-consuming and failed run counts independently from 1 to 20 and the hours without success from 1 to 168.

```sh
clawctl-hub usage-alerts
clawctl-hub usage-alerts --day-zone Asia/Taipei --daily-budget 500000 --rate-15m 40000 --preview
clawctl-hub usage-alerts --day-zone Asia/Taipei --daily-budget 500000 --rate-15m 40000 --reason 'Team allowance' --confirm 'USAGE ALERTS'
```

The CLI prints JSON. Omitted values retain their settings. Use `off` for either token threshold and `--stall-runs`, `--stall-failures` and `--stall-hours` for the stall rule. To retry an uncertain apply, supply all six original values, the same reason and confirmation, and the printed `--idempotency-key`, `--expected-revision` and `--preview-digest`.

`GET /v1/operator/usage-alerts` returns the settings and revision. Send `day_zone`, `daily_budget_tokens`, `rate_15m_tokens`, `stall_runs`, `stall_failures` and `stall_hours` to `POST /v1/operator/usage-alerts/preview`. Use JSON `null` for an off threshold. To apply, send those values to `POST /v1/operator/usage-alerts` with `expected_revision` from `current.revision`, `preview_digest`, `reason`, `confirm` set to `USAGE ALERTS` and a unique `Idempotency-Key` header. Repeating the same request and key replays its result. Unchanged values keep their revision. These settings routes require a human operator.

Usage report schema 2 includes `settings_revision`, `first_day`, `last_day` and each machine's `lights`. Fleet CSV ends with `budget_light`, `rate_light` and `stall_light`. Daily CSV retains the daily counts. Alerts use the Hub's configured notification channels. A recovery requires delivery of its original alert. Retirement closes open alerts silently.
