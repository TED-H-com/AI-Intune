# AI Group Policy v1

## 1. Purpose

AI Group Policy answers three questions for each enrolled machine.

1. Which AI role applies? The Hub resolves a machine override and a channel assignment to one published revision or no role.
2. What reached the machine? The agent acknowledges a signed assignment, a privileged helper reports what it applied, and the agent independently reads the files. The Hub combines these receipts into a verdict.
3. How much usage was measured? The Hub adds Claude Code token metrics and OpenClaw scheduled runs. It reports missing measurements and raises alerts for a daily budget, a high rate or a suspected stalled job.

For setup, rollout, review and recovery steps, see the [AI policy operator guide](../AI-POLICY.md).

## 2. Hard boundaries

- Policy inspection and application use three compiled system targets. They never search repositories, workspaces or worktrees, or read project instructions. A role cannot select a file path. The helper never executes a role's command strings.
- The agent initiates Hub traffic. The only policy-related listener is a loopback metrics receiver. Model requests and responses bypass the Hub.
- File evidence contains fixed identifiers, typed results, counts, digests of issued policy and machine-keyed tokens. It excludes local paths, file bytes, unkeyed file hashes, credentials, Git or project identity, prompts and transcripts.
- Each transaction changes at most one target on one machine. There is no batch erase. The helper preserves unrelated settings and rechecks the inspected version immediately before a change. Section 9 describes the remaining races with privileged writers.
- Repairing drift, re-creating a missing tracked file and taking over an existing file require explicit approval. A matching file can be tracked read-only.
- Findings, usage lights and the three compliance rules in this design never stop processes, withhold jobs or disable machines.
- Coverage is limited to the files in section 5. Desktop applications, IDE integrations and SDK in-process Model Context Protocol (MCP) servers are outside that boundary. A file match does not establish that a running tool has loaded the file.

## 3. Concepts

| Term | Meaning |
|---|---|
| Role | Named duties, tools, guidance and requirements. A revision is immutable and identified by its digest. |
| Tool | A program a role uses. Listing a tool does not install it or select targets. |
| Assignment | A `machine` or `channel` scope with its own `assignment_revision`. Mode `role` pins a role and revision. Mode `none` explicitly selects no role. Machine-only `inherit` defers to the channel. |
| Effective role | Machine `role` or `none` wins. Otherwise use the channel assignment, then no role. |
| Issue | A signed snapshot for one machine, including execution mode, a monotonically increasing `issue_revision` and an expiry. |
| Projection | The exact content a role requires of one file, either a set of keys or the whole file. |
| Helper | `clawctl-policy-helper`, installed separately by an administrator. It pins the machine ID and Hub public key and owns privileged writes. |
| Authority | A local record tied to file identity. `created` and `taken_over` allow subsequent clean updates. `none` records a match without write permission. |
| Version | An opaque, locally keyed identifier for the inspected identity, metadata and bytes. An approval binds this value or verified absence. |
| Receipts | **Delivered** records agent acceptance, **Applied** records helper results, and **Checked** records the agent's independent comparison. |

A pin can exist on a `monitor_only` machine. Only an unexpired `managed` issue permits policy writes. The helper can still inspect files under a monitor-only issue.

## 4. Role document `ai-role/v1`

### 4.1. Encoding and validation

This example shows a published role with whitespace added for readability.

```json
{
  "schema": "ai-role/v1",
  "role": "review",
  "revision": 1,
  "duties": ["Review changes"],
  "tools": ["claude", "codex"],
  "guidance": {
    "allowed": ["Read documentation"],
    "forbidden": ["Store credentials in settings"],
    "approval_required": ["Publish a release"]
  },
  "requirements": {
    "mcp": {
      "allow": [{"id": "docs", "url": "https://example.test/docs"}],
      "deny": []
    },
    "usage": {"claude_code_metrics": true}
  }
}
```

The shared decoder in `internal/aipolicy` requires valid UTF-8, one JSON value,
no trailing data except whitespace, no duplicate keys at any depth and no
unknown fields. Protocol keys match `^[a-z][a-z0-9_]{0,63}$`. The ordered
object reader for settings permits arbitrary user keys.

| Field | Rule |
|---|---|
| `schema`, `role` | `ai-role/v1` and a name matching `^[a-z][a-z0-9-]{0,31}$`. |
| `revision` | Omitted or zero in a draft. The Hub assigns a positive integer. |
| `duties`, `guidance.allowed`, `guidance.forbidden`, `guidance.approval_required` | Each list has 0 to 32 distinct strings of 1 to 200 Unicode code points. No surrounding whitespace. |
| `tools` | Up to 16 distinct entries from `agy`, `claude`, `codex`, `gemini`, `grok`, `openclaw`. |
| `requirements.mcp.allow` | Omitted or `null` leaves the allowlist unmanaged. An array limits access to its entries. An empty array allows no server. Up to 64 entries, each with `id` and exactly one `url` or `command`. |
| `requirements.mcp.deny` | Up to 64 entries, each with `id` and exactly one `name`, `url` or `command`. |
| `id`, `name` | IDs use the role name grammar and are unique across both lists. Server names match `^[A-Za-z0-9_-]{1,64}$`. A name alone cannot authorize a server. |
| `url` | Starts with `http://` or `https://`, at most 512 bytes, all in ASCII 0x21 through 0x7e. Claude Code patterns can contain `*`. |
| `command` | 1 to 32 strings of 1 to 512 UTF-8 bytes each. The first names the executable. |
| `requirements.usage.claude_code_metrics` | Boolean, false by default. |

Duties, guidance and command strings exclude Unicode categories Cc, Cf and Co,
U+2028, U+2029 and U+FFFD. They undergo no Unicode normalization. The secret
rules in section 10 reject matches in these strings and URLs. Validation returns
`role_invalid` with the offending field when available.

Drafts are limited to 256 KiB. Canonical encoding uses Go `json.Marshal` in
struct field order, sorts `tools` and preserves all other list order. Missing
lists become `[]` except for the nullable allowlist. The canonical role fits
in 32 KiB. Stored and delivered documents must equal their canonical bytes.
Throughout this design, a document digest is `sha256:` followed by the lowercase
hexadecimal SHA-256 of the indicated bytes. The role digest includes its revision.

### 4.2. Publication and assignment

Publication inserts revision 1 or increments the current revision in `ai_roles`.
Equal canonical content with the revision ignored returns `unchanged` and keeps
the current row. Preview returns the document, digest, current and proposed
revisions, list additions and removals, changes to allowlist presence and
metrics, target support, and the count of active pins to older revisions.

Assignments in `ai_role_assignments` supersede the previous row for the same
`scope_type` and `scope_id`. Any published revision can be pinned. Publishing
alone changes no assignment. The `canary` and `stable` channels can advance
independently. Channel preview includes active members without a machine
override. Machine preview addresses a registered machine. Each row gives the
before and after roles and eligibility (`managed`, `monitor_only`, `retired`
or `agent_update_required`).

The Hub hashes the following UTF-8 strings for `preview_digest`. Angle brackets
denote substitutions. Role, role revision and digest are empty for modes without
a role.

```text
ai-role:v1:<role>:<expected_revision>:<role_digest>
ai-role-assign:v1:<scope_type>:<scope_id>:<expected_assignment_revision>:<mode>:<role>:<role_revision>:<role_digest>
```

Publication wraps the role in `draft` and uses `expected_revision`.
Assignment sends `scope_type`, `scope_id`, `mode` and, for a pin, `role`
and `role_revision`. It uses `expected_assignment_revision`.
Apply rechecks the preview and expected revision in the write transaction.
The expected revision starts at zero for a new role or scope. Web and CLI
require the role name or scope ID as confirmation. The API uses the preview,
revision and `Idempotency-Key`. A new row returns 201, unchanged publication
returns 200, and successful replay returns 200 with `Idempotency-Replayed: true`.
The write records the actor and change under `ai-role-publish` or `ai-role-assign`.

## 5. Targets by operating system

| `file_id` | Linux | macOS | Windows | Mode |
|---|---|---|---|---|
| `claude-code/managed-settings` | `/etc/claude-code/managed-settings.json` | `/Library/Application Support/ClaudeCode/managed-settings.json` | `%ProgramFiles%\ClaudeCode\managed-settings.json` | `owned_keys` |
| `codex/requirements` | `/etc/codex/requirements.toml` | `/private/etc/codex/requirements.toml` | `%ProgramData%\OpenAI\Codex\requirements.toml` | `verify_only` |
| `clawctl/ai-role` | `/etc/clawctl/ai-role.json` | `/Library/Application Support/clawctl/ai-role.json` | `%ProgramData%\clawctl\ai-role.json` | `owned_file` |

Windows resolves Known Folders. The macOS Codex path avoids the `/etc` link.
All roles use the same table in `internal/aipolicy/targets.go`. Preview
returns each file ID, mode, OS paths, `deliver`, `enforced_by` and
`verified_by`. The verifier is `content_check` for all three targets.

| Target | Delivered | Enforcement | Verification |
|---|---|---|---|
| Claude Code managed settings | Yes | `claude_code` managed layer | Owned values |
| Codex requirements | No | `codex_if_admin_configured` | MCP identities |
| Role file | Yes | `none`, advisory instructions for agents | Whole file |

### 5.1. Claude Code settings

The helper always owns `deniedMcpServers`, including an empty deny list. It
owns `allowedMcpServers` only for a non-null allowlist. It maps `name`, `url`
and `command` to `serverName`, `serverUrl` and `serverCommand` respectively,
drops the IDs and preserves entry order. Enabling metrics adds exactly these
string values under `env`.

```text
CLAUDE_CODE_ENABLE_TELEMETRY=1
OTEL_METRICS_EXPORTER=otlp
OTEL_EXPORTER_OTLP_METRICS_PROTOCOL=http/json
OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=http://127.0.0.1:19877/v1/metrics
OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE=delta
OTEL_METRICS_INCLUDE_ACCOUNT_UUID=false
OTEL_METRICS_INCLUDE_REPOSITORY=false
```

The endpoint and values are compiled constants. The projection digest covers
a JSON object with sorted keys, including only the owned members of `env`.

### 5.2. Role file

The `clawctl-ai-role-file/v1` object contains `schema`, `machine_id`,
`issue_revision`, `issued_at`, `expires_at`, `role_digest`, `offline` and the
canonical `role` object in that order. The advisory `offline` object sets
`keep_last_good` to true, `approval_required_ops` to `refuse` and `on_expiry`
to `keep_restrictions_drop_grants`. The digest covers the compact JSON plus
one final newline. A refreshed issue changes this file even when the role
revision stays the same.

### 5.3. Codex requirements

The agent can express a non-null allowlist with no URL wildcard and an empty
deny list. Other roles give `unsupported`. Each `mcp_servers.<id>.identity`
must match a URL or command. A bare command string represents an executable
without arguments. The longer form has `executable` and `args`, with each
argument an object containing `match = "exact"` and its `value`. Section 10
defines the comparison. The helper never writes, takes over or restores this file.

## 6. Issuance, envelope and signing

### 6.1. Key and wire format

`clawctl-hub serve` reads `--ai-policy-signing-key` or its default from
`CLAWCTL_AI_POLICY_SIGNING_KEY`. The value is a path. A configured file must
be regular, mode `0600`, at most 4 KiB, and hold an Ed25519 PKCS#8 PEM private
key. A symlink or invalid file stops startup. Local `ai-policy keygen` creates
the file exclusively and prints only `key_id` and `public_key`. The ID is
`aip1-` plus the first eight bytes of SHA-256 of the public key in lowercase
hex. The public key is `ed25519:` plus unpadded base64url. The Web shows the
signing state and key ID. The role list API supplies the public key as well.
Without a key, publication remains available and assignment and issuance stop.

| Canonical `ai-assignment/v1` fields in order | Meaning |
|---|---|
| `schema`, `key_id`, `machine_id` | Schema, signing ID and machine matching `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`. |
| `issue_revision`, `execution` | Positive per-machine revision and `managed` or `monitor_only`. |
| `role`, `role_revision`, `role_digest` | Name, positive revision and canonical digest. Revocation uses `null`, zero and an empty string. |
| `scope`, `scope_id`, `assignment_revision` | `machine` with the machine ID or `channel` with its name, and a positive assignment revision. A revocation without an assignment uses two empty strings and zero. |
| `issued_at`, `expires_at` | UTC RFC 3339, whole seconds with `Z`. Validity is positive and at most seven days. |

The envelope digest covers the exact canonical payload. Ed25519 signs
`clawctl-ai-assignment/v1` followed by a NUL byte and that payload. The
`ai-policy-bundle/v1` object has `schema`, `envelope` and `role`. The envelope's
`payload` and `signature` and the bundle's role bytes use standard base64.
Revocation requires an empty role string. The maximum bundle size is 64 KiB.
Both readers check canonical payload bytes, key ID, signature and the binding
between the role bytes and the signed name, revision and digest.

### 6.2. Check-in transaction

The Hub issues only for an active machine advertising `ai_policy_v1` with a
signer configured. It reads the effective role, execution policy and latest
issue in the check-in transaction. It issues in these cases.

- The first assignment has a role and execution is managed.
- An existing issue's role digest or execution mode changed. This includes revocation and switching to monitoring. A scope change with the same digest and execution can wait for refresh.
- At least 24 hours have elapsed since issuance, unless a revocation is complete.
- The accepted digest is nonempty and unknown in this machine's issue history, as can happen after a database restore. This also permits issuing a revocation. The Hub suppresses this trigger if the agent just rejected the latest issue.

The revision is the current Unix millisecond. If it would not exceed the latest
revision, issuance waits for a later check-in. The Hub stores the signed payload,
signature, digest, execution, assignment reference and seven-day lifetime in
`ai_policy_issues` keyed by machine and revision. Retention is 90 days with the
latest issue kept per machine.

A revocation is complete when the agent reports its digest and the latest
helper observation either reports `not_installed` or has `applied` for that
same revision and digest. The Hub reevaluates completion at each check-in.

## 7. Check-in fields

| Direction on `POST /v1/checkins` | Optional field | Meaning |
|---|---|---|
| Request | `ai_policy_v1`, `ai_file_restore_v1` | The agent sets both capabilities on all supported systems. They advertise policy handling and the restore job executor separately. |
| Request | `ai_policy` | `digest` of the accepted envelope, `state`, and on rejection `error` and `rejected_digest`. |
| Response | `ai_policy` | Latest `digest`, `public_key` and the `bundle` object. |

Agent states are `none`, `active`, `monitor_only`, `expired`, `revoked` and
`rejected`. Empty digests are omitted. Rejection requires both an allowed
error and a rejected digest. Other states forbid both. The Hub updates
capability even if the report is absent or invalid. In that case it keeps
previous valid evidence but uses empty digests for this response. With
signing enabled, the Hub attaches an existing issue only when its digest
differs from both request digests. This lets an agent recover a lost bundle
without repeatedly receiving one it rejected. The outer messages accept
unknown fields so older peers can ignore these additions.

## 8. Agent behavior

### 8.1. Acceptance and retry

The agent keeps its private files under `<config>/ai-policy/`, where `<config>`
is the agent configuration directory. It uses mode `0600` on Unix and private
access controls on Windows.

1. Ignore a delivery with a malformed outer digest. Enforce the bundle size limit. Read the fixed helper configuration with the safe reader. An installed helper's public key must match the delivery key. An unusable configuration rejects new deliveries. Without a helper, use the delivery key.
2. Reopen `bundle.json` for that key and machine. Only a verified stored bundle sets the agent's revision floor. Discard an invalid copy. Verify the incoming bundle and compare the computed and advertised envelope digests.
3. Check the machine ID and floor. Only a higher revision or the same revision with the same digest passes. Allow issuance at most ten minutes ahead. Validate the role, then require the current time to precede expiry.
4. On rejection, keep the valid accepted copy and record the rejection in `state.json`. For `not_yet_valid` or `expired`, first save the incoming bytes in `pending.json`. Retry locally on check-in. A pin change clears retries and rejections associated with the previous pin. An accepted copy under a different key yields `key_mismatch`.
5. On success, durably replace `bundle.json` before updating state and removing the pending copy. The agent publishes to an existing separate inbox on macOS and Windows, repeating the check at each check-in and writing only changed bytes. Windows inherits the inbox access list. On Linux the accepted file is the inbox copy.

The agent recomputes expiry at check-in. A rejection can report the digest
of a still-held bundle alongside the rejected digest. Only another clock
failure replaces a pending copy. Other verification failures leave it available
for retry under the same pin. A failure to save the accepted or pending copy
does not create a new rejection.

### 8.2. Observations

`POST /v1/observations:batch` keeps `schema_version` 1. The agent adds
`ai_policy_apply`, `ai_file_check` and `usage_receiver`. It sends each of the
first two when changed or six hours after its last successful send, at the next
observation. A change to `checked_at` alone does not count.

- `ai_policy_apply` has `helper` equal to `not_installed` for a missing config. Otherwise `installed` or `config_unusable` accompanies a validated `status` or a `status_state` describing a nonregular path or `invalid` document. The agent reads at most 64 KiB of status.
- The file check runs during observation collection. A changed bundle or helper report invalidates its five-minute cache. Default check-in and observation intervals are two and ten minutes respectively. A revocation stops checks once the helper reports `applied` for its digest.
- `ai-file-check/v1` carries `schema`, `ruleset_version`, `issue_revision`, `envelope_digest` and `files` in target order. Each entry has `file_id`, `path_state`, `content` and `secret`. A regular file adds `check_token`, the prefix `ct:` and 24 hex digits of HMAC-SHA256 over its bytes using a private 32-byte `check.key`. This identifies a finding. Approval uses a separate helper version.
- Only drifted Claude settings add `drift` with `categories` and `count`. The agent reads all three targets without elevation. It never sends the path, matching text or location of a credential.

## 9. Privileged helper `clawctl-policy-helper`

### 9.1. Distribution and installation

Agent join, install and upgrade leave the helper to an administrator. It runs
locally without a Hub connection. Releases provide a separate
`clawctl-policy-helper-<os>-<arch>.tar.gz` with one executable for each of
`linux`, `darwin` and `windows` on `amd64` and `arm64`. The Hub bootstrap
catalog accepts both architectures for an OS or neither. It checks executable
format, architecture, regular file type and a 64 MiB size limit.

For an active machine with a known platform, the Hub can return an install
command that downloads the binary, verifies its SHA-256 and pins the machine
and signing key. This requires a signing key, public URL and catalog entry.
The download query has one `expires` and one `sig`. A random 32-byte in-memory
key authenticates the target and Unix expiry with HMAC-SHA256. Links last one
hour and expire on Hub restart. The server accepts a future expiry at most
61 minutes away and rechecks the size and hash before serving. A refused
download returns 404. The link query stays out of logs.

| Location | Linux | macOS | Windows |
|---|---|---|---|
| Executable | `/usr/local/libexec/clawctl/clawctl-policy-helper` | `/usr/local/libexec/clawctl/clawctl-policy-helper` | `%ProgramFiles%\clawctl\clawctl-policy-helper.exe` |
| Configuration and lock | `/etc/clawctl` | `/Library/Application Support/clawctl` | `%ProgramData%\clawctl` |
| Private state | `/var/lib/clawctl-policy` | `/Library/Application Support/clawctl-policy` | `%ProgramData%\clawctl-policy` |
| Readable status | `/var/lib/clawctl-policy-status` | `/Library/Application Support/clawctl-policy-status` | `%ProgramData%\clawctl-policy-status` |
| Inbox | `<agent home>/.config/clawctl/ai-policy` | `/Library/Application Support/clawctl-policy-inbox` | `%ProgramData%\clawctl-policy-inbox` |
| Trigger | Root systemd oneshot, path and timer | Root LaunchDaemon | SYSTEM scheduled task |

`install --machine ID --key PUBLIC_KEY [--agent-user ACCOUNT]` validates the
pin, opens or creates the configuration directory under a trusted parent, and
takes the lifecycle lock. It then resolves the account and inbox. These
initial filesystem changes can remain after a refused installation.

- Linux reads `User=` in the service section of `/etc/systemd/system/clawctl-agent.service`. It resolves the home directory at installation and restricts inbox components to `[A-Za-z0-9._@+-]+`. The agent creates this inbox.
- macOS discovery enumerates `/Users` for a single regular `Library/LaunchAgents/com.clawctl.agent.plist` and takes its owner. Installation creates the separate inbox for that user with mode `0700`. An existing inbox must already have that owner.
- Windows reads the principal of `\clawctl\clawctl-agent`. An explicit account can be a canonical SID or a user name resolved to a SID. The configuration stores the SID and the logical inbox `/ProgramData/clawctl-policy-inbox`. The helper and agent open it using the configured SID and the agent's own process SID respectively.

Installation prepares and checks the state, status, writable target, binary
and trigger directories and any separate inbox. On Unix new public directories
use `0755`, private state `0700` and the binary `0755`. On Windows new
directories have protected discretionary access control lists (DACLs). SYSTEM
and Administrators have full control. Public directories also grant Users read
and execute. The inbox grants the agent SID read, write, execute and delete.
Existing directories retain their permissions.

The helper creates a random 32-byte `token.key` at `0600` if missing and refuses
an unsafe or wrong-sized key. It copies the binary and writes
`ai-policy-helper.json` last, at `0644`. The `ai-policy-helper/v1` configuration
is limited to 4 KiB and holds `schema`, `machine_id`, `key_id`, `public_key`,
`agent_user`, `inbox` and `enabled`. First install enables it. Reinstallation
preserves a valid existing enabled setting and retains revision floors. Changing
either pin discards the held bundle. Windows moves an existing binary to
`clawctl-policy-helper.exe.old` during replacement, attempts to restore it on
failure and can defer deletion of a busy old binary until reboot.

### 9.2. Triggers and serialization

Installation registers the trigger and runs once under the same lock. Triggers
invoke `run`. Registration failure leaves the configuration available for retry.

| System | Activation and isolation |
|---|---|
| Linux | `clawctl-policy-helper.path` watches the inbox with `PathChanged`. `clawctl-policy-helper.timer` sets `OnBootSec=1min` and `OnUnitActiveSec=1min`. `clawctl-policy-helper.service` uses `Type=oneshot`, `ProtectSystem=strict`, `ProtectHome=read-only`, `PrivateNetwork=yes`, `PrivateTmp=yes`, `NoNewPrivileges=yes` and `UMask=0022`. `ReadWritePaths` allows the two target directories, state and status, each with a leading `-` to tolerate absence. |
| macOS | `/Library/LaunchDaemons/com.clawctl.policy-helper.plist` uses `RunAtLoad`, inbox `WatchPaths` and `StartInterval` of 60 seconds. |
| Windows | PowerShell registers `\clawctl\clawctl-policy-helper` for startup and one-minute repetition at highest privilege. `IgnoreNew` prevents overlapping instances. The execution limit is ten minutes. The recurring action runs the binary directly. |

`status` reads the public status without elevation or a lock. Other commands
require root or an elevated Windows token. They serialize on
`ai-policy-helper.lock` in the configuration directory for up to 60 seconds.
A timed-out `run` exits successfully without work. Administrative commands
return `lock_timeout`. Windows locks byte zero exclusively and restricts lock
file access to SYSTEM and Administrators. Purging never deletes the lock.

### 9.3. Safe access and file identity

The agent and helper use `internal/aipolicy/safefile` for system targets and
helper paths. They inspect objects through open descriptors or handles, keep
the target parent open and operate relative to it. Target reads are bounded
at 64 KiB. Only single-link regular files supply content.

| Platform | Walk and permissions |
|---|---|
| Unix | Start at `/`. Open components with `openat` and `O_NOFOLLOW`, directories with `O_DIRECTORY` and the leaf with `O_NONBLOCK`. Inspect with `fstat`. Require root ownership and no group or other writes. From the Linux agent home or macOS inbox downward the owner of that directory is also trusted. On Linux, a component at or below the agent home that the agent owns may also be writable by the agent's private group: one `/etc/group` entry whose members and primary-group accounts all have the agent's uid, read from `/etc/passwd` and `/etc/group` under the root rule. A member name that another uid also uses counts as another uid. The agent must not be root, and the component must have no POSIX access ACL. Anything those files do not prove fails the check. |
| Windows | Open the Known Folder and descend with `NtCreateFile` relative to each handle. Reject reparse points. Trust SYSTEM, Administrators and TrustedInstaller, adding the agent SID only for the delegated inbox. Require a DACL. Ignore inherit-only entries for the object, recognize owner and creator SIDs, and reject ordinary untrusted grants of delete, ownership or DACL changes, child deletion on directories, or data, append and attribute writes on files. Directory create rights alone are allowed. |

A Windows leaf shares read and delete, excluding concurrent writers. A failed
inspection open can yield `unreadable`. Commit retries are separate. Unix
identity is `u:<device>:<inode>`. Windows uses `w:<volume serial>:<128-bit file ID>`.
Numbers are hexadecimal. The helper derives two 32-hex-digit HMAC-SHA256
prefixes with `token.key`.

| Value | Input |
|---|---|
| `tok:` content token | `tok1`, NUL, file bytes |
| `ver:` version | `ver1`, identity, change time, size and bytes separated by NULs. Time and size are decimal. Unix uses change time in nanoseconds and Windows uses 100 ns units. |

Replacement or a change in metadata can invalidate an approval even when
the bytes match. A missing file has the precondition `absent`. Creation
requires the name still to be free.

### 9.4. Run and authority

The helper opens configuration, private state and key. Missing configuration
ends the run. Invalid configuration or unusable key produces `rejected` with
`config_invalid`. The `ai-policy-helper-state/v2` file `state.json` is limited
to 256 KiB. Absent or invalid state starts empty. It holds the base64 `bundle`,
`floors` for up to eight recently accepted machine and key pairs, `files`,
`backups` and terminal restore `jobs`. Recovery precedes the enabled check.

1. If disabled, report `disabled`. Otherwise read `bundle.json` and `restore-grant.json` in the inbox and remember their content tokens or path states.
2. Verify the bundle against the local pins and the pair's revision and digest floor. Persist a changed bundle and floor together before any target write. Reject invalid input without falling back to an older assignment. For an absent or unreadable inbox bundle, reverify the held copy. A clock rollback may make that copy appear early, in which case the helper still checks its role. Without a valid copy, report `no_bundle`. A symbolic link or unsafe permissions on the path to `bundle.json`, the file included, give `rejected` with `inbox_unsafe`. A second link, a file that is not regular or one over the size limit gives `bundle_invalid`.
3. Expired and monitor-only issues allow inspection only. Process a regular restore grant before ordinary application. An active grant reserves its file for this pass. The ordinary pass still inspects it for status.
4. Visit each writable target in table order. Persist record changes after each target, including adoption and loss of authority. Write `status.json` and, for a processed grant, `restore-result.json`. Repeat the pass once if either inbox input changed.

A file record contains `file_id`, `authority`, `identity`, `owned` and
`projection_digest`. A changed identity drops the record even if the replacement
has identical bytes. The helper compares the previous owned keys with their
recorded digest to detect local edits. It then checks the new projection plus
the absence of previously owned keys that are being released. This distinction
lets a clean file accept a role that adds or removes keys.

| Condition under a role, in decision order | Result |
|---|---|
| Unsafe or unreadable path | Report the path state and leave the file alone. |
| Missing file with a record | `drifted`. Re-creation needs approval. |
| Missing file without a record | Create just the projection with `created` authority when allowed. A missing parent prevents creation. |
| Invalid JSON object, duplicate keys, invalid UTF-8 or non-object settings `env` | `parse_failed`. |
| Previous projection changed | `drifted` with write authority, otherwise `takeover_required`. |
| Projection matches | Refresh the record. Report `applied` with write authority or `adopted` with `none`. |
| Mismatch without write authority | `takeover_required`. |
| Clean managed file needs a new projection | Merge or replace, keeping authority. Report `applied` on success. |

When policy writes are suspended, a needed ordinary write gives `out_of_date`.
Settings merge replaces owned members, appends new ones, drops released ones
and removes `env` if these removals empty it. Other keys and their order
survive. Output uses two-space indentation and a final newline. The role file
uses exact whole-file bytes.

Revocation drops records for absent files, files without write authority and
settings with no previously owned members left, yielding `clear`. It leaves a
drifted projection untouched. Otherwise it removes the owned settings, deleting
the file only if the helper created it and it becomes empty. It deletes the
clean managed role file. Successful removal drops the record and gives `removed`.

### 9.5. One-file write protocol

The helper uses a single durable `journal.json`. Private state, journal and
backup writes use mode `0600`. Durable writes flush a sibling `.new` file,
rename it over the destination and flush the directory on Unix. Windows
creates the sibling exclusively after removing any leftover, flushes the
file and flushes the renamed handle. NTFS logs directory changes.

1. Check the proposed bytes in memory for size, parseability and the required projection. Refuse `too_large` or `write_failed` before changing the target.
2. Before replacement or deletion, save the inspected bytes in `backups/<slug>.<slot>`. The slug replaces `/` in the file ID with `_`. Five slots rotate from 0 through 4 per file. A failed backup stops this write with file result `write_failed`.
3. Choose a random 16-hex-digit transaction ID. For create or replace, verify absence of `.<target name>.clawctl-<transaction ID>` beside the target. Persist phase one of `ai-policy-helper-journal/v1` with `txn`, `op`, `file_id`, `temp`, `before`, `r_after`, `job` and `backups_next`. The `before` object holds identity and version, with empty identity and version `absent` for creation. A grant supplies job ID and tuple digest.
4. For create or replace, create the named temporary file exclusively, write and flush it, then durably add `temp_identity` to the journal. Unix sets `0644`. Windows inherits the directory DACL.
5. Immediately before each commit attempt, recheck grant and envelope expiry, the inbox bundle token and the target. Require absence for create or the inspected identity and version for replace and delete. A changed target gives `concurrent_change`. A changed bundle restarts selection up to twice, then suspends writes. Clean up only a temporary file with the recorded identity.
6. Commit with the operations below. A busy Windows commit allows at most five attempts 200 ms apart, each with fresh checks. Exhaustion yields `write_failed`.
7. Flush and inspect again. Require the temporary identity and intended content token, or absence after deletion. On mismatch keep the previous record, consume the backup slot and report `concurrent_change`. Do not overwrite the observed result.
8. After replace or delete, reread the original through its held descriptor. The lost-edit procedure below handles a changed content token.
9. Persist the resulting record or removal, absolute next backup slot and any terminal job outcome together. Only then remove the journal durably.

| Operation | Linux and macOS | Windows |
|---|---|---|
| `create` | Linux `renameat2` with `RENAME_NOREPLACE`, falling back on `EINVAL` to `linkat` and `unlinkat`. macOS `renameatx_np` with `RENAME_EXCL`. A taken name is a concurrent change. | Handle-relative POSIX rename without replacement. |
| `replace` | Atomic `renameat` over the target. | POSIX rename with replacement via `NtSetInformationFile`. |
| `delete` | Check identity again and `unlinkat`. | Check identity and set POSIX delete disposition on that handle. |

A Unix writer can edit the original through an already open descriptor. On
detecting this, the helper journals `lost_edit`, the previous record and a
second slot advance before backing up the edited bytes. It attempts to put
those bytes back only while its own committed identity and content still
match, or the deleted name remains absent. This is a fresh transaction with
the same admission checks. The result is `concurrent_change` even after a
successful put-back. Failure to save the edited bytes gives `write_failed`.

### 9.6. Recovery and status

Recovery never rewrites a target. It discards an undecodable journal. For a
valid journal it reopens the target parent. An unsafe parent leaves the
journal in place and suspends writes. An absent parent resolves a deletion
or lost edit from the journal and discards other pending changes.

| Evidence on restart | Recovery |
|---|---|
| Lost edit | Clean the journaled temporary name and record the saved prior record and next slot. Leave the target alone. |
| Create or replace without `temp_identity` | Remove only a trusted single-link regular scratch file by the recorded name. Discard the uncommitted transaction. |
| Target has `temp_identity` | Record the commit. If the Linux fallback left both names on that same two-link file, remove the temporary name first. |
| Only the temporary file has that identity | Remove it and discard the uncommitted transaction. |
| Neither name has the recorded identity | Retain the prior record. An unresolved grant job gets `concurrent_change`. |
| Delete | Record the removal if the target is absent. Otherwise discard the journal without changing the record. |

Recovery flushes the directory after cleanup and before recording a recovered
commit. A cleanup or flush error leaves recovery pending. Absolute slot indexes
and recorded job IDs make repeated recovery safe.

The helper writes status and restore results with mode `0644` on Unix and
inherited read access on Windows. `ai-policy-status/v2` includes
`helper_version`, `enabled`, `key_id`,
`machine_id`, `issue_revision`, `envelope_digest`, `checked_at`, `state`,
`error`, `rejected_digest` and `files`. Each file has `file_id`, `result`,
and when available `authority` and `version`. Under a role, both writable
files must be `applied` or `adopted` for overall `applied`. Under revocation
both must be `removed` or `clear`. Otherwise a managed pass gives `partial`.
`expired` and `monitor_only` retain inspection results. `disabled`, `rejected`
and `no_bundle` have empty file lists. Rejection identifies the held envelope
separately from the rejected payload when that payload decodes.

### 9.7. Disablement and uninstall

`disable` saves `enabled=false` and reports the disabled state. `enable` saves
true and runs the helper. Both require a configuration. If the configuration
directory is absent, `uninstall` returns success immediately. Otherwise it
removes the trigger and executable even after a partial installation.
On macOS it attempts to unload the job and proceeds with plist removal
even if `launchctl bootout` fails.
`uninstall --purge` first attempts journal recovery with valid configuration,
then also removes configuration, state, backups, status and the helper-created
inbox by known names, removing directories only when empty. The Windows inbox
requires the configured SID for cleanup. Neither form removes target files
or the Linux agent inbox. Purge resets the stored floors for a fresh install.

## 10. Shared checks

### 10.1. Path and content states

`path_state` is `regular`, `absent`, `symlink` (including a reparse point or
a linked ancestor), `alias` (multiple links), `not_regular`, `too_large`,
`unreadable` or `unsafe_permissions`. Only regular and absent paths permit
a content verdict. All other paths give `not_checked`.

- An absent writable file gives `absent`, or `matches` for a revocation. For a present role file, exact bytes give `matches`. Equivalent re-encoded content gives `format_only`. Other differences give `drifted` or `parse_failed`. Formatting alone still matters to the whole-file writer.
- Claude settings compare canonical JSON values with numbers preserved. The agent compares only currently owned keys. It ignores user keys and released keys. The helper also checks its local history as described in section 9.
- The Codex reader supports comments, bare, quoted and dotted keys, table headers, single-line basic and literal strings, decimal integers, booleans, inline tables and homogeneous arrays of strings or inline tables. Duplicate keys, multiline strings, floats, nondecimal integers, dates and arrays of tables can give `unsupported_syntax`. Malformed input gives `parse_failed`. Only the `mcp_servers` table affects identity comparison. An expressible role with no file or table gives `not_enforced`. Server count, IDs and exact identities determine `matches` or `drifted`.

| Claude drift category | Count |
|---|---|
| `mcp_added`, `mcp_removed` | Compare mapped entries as multisets. Count each excess or missing entry. A changed target counts once in each direction. |
| `order_changed` | One per list with the same multiset in a different order. |
| `key_missing` | One per missing owned key. |
| `value_invalid` | One per list that is not an array of objects. |
| `telemetry_changed` | One per differing owned environment value. |

### 10.2. Credential scan

The fixed `ai-file-rules/1` rules in `internal/aipolicy/secrets.go` scan the
entire regular file, including unrelated keys and files that fail to parse.
The agent reports `secret.status` as `found` with categories and total match
count, `none` for no match, or `not_checked` without a regular read. There is
no injection classifier.

| Category | Pattern recognized |
|---|---|
| `private_key` | PEM private key opening marker, including a key type. |
| `token_prefix` | At least 20 letters, digits, underscores or hyphens after `sk-ant-`, `sk-proj-` or `glpat-`. At least 32 alphanumerics after `sk-` or 30 after `gh[pousr]_`. At least 30 alphanumerics or underscores after `github_pat_`. At least 10 alphanumerics or hyphens after `xox[abposr]-`. The `AIza` pattern matches 35 following letters, digits, underscores or hyphens. |
| `bearer` | Case-insensitive bearer label, whitespace and at least 20 token characters. |
| `jwt` | Three base64url-like segments beginning with `eyJ`, with at least ten characters after the prefix and in each later segment. |
| `aws_key` | `AKIA` or `ASIA` and 16 uppercase letters or digits at word boundaries. |

## 11. Receipts, verdicts, compliance and findings

### 11.1. Evidence and receipts

`ai_policy_machine_state` holds one row per machine. It keeps the latest
capability and valid check-in report with `reported_at`, plus `apply_json`,
`apply_key`, `apply_received_at`, `apply_since`, `check_json`,
`check_received_at` and `check_since`. The Hub records receive times and keeps
the previous evidence on invalid input. The apply key hashes the report with
`checked_at` cleared. Each `since` changes only when that key or the check JSON
changes. Per-file versions and authority come from the stored helper status.

The report lists active machines. An issue is outdated as soon as the effective
role digest or execution mode differs. An outdated issue cannot establish
success. A single-machine report includes the latest issue and, unless
Delivered is `none`, the three file IDs. It fills results only for a current
issue with matching envelope digests. Check details also require a role.
The check must carry a positive revision. The Hub uses the digest alone
to associate it with the issue.

| Receipt | Decision order |
|---|---|
| Delivered | An assigned role without capability gives `agent_update_required`. Without an issue, report `none` without a role, `monitor_only` for a withheld first role or `pending`. An outdated issue gives `pending`. Rejection of the latest digest gives `rejected` with a code. Acceptance of that digest gives `none` for a complete revocation, `monitor_only` for a monitoring role, otherwise `delivered`. The fallback is `pending`. |
| Applied | Delivered `none` gives `none`. A missing or outdated issue gives `pending`. Monitoring gives `monitor_only`. Missing observation gives `pending`. Missing helper gives `helper_not_installed`, unusable config gives `rejected` with `config_invalid`. Absent status gives `pending`, other unavailable status gives `problem` with `status_unreadable`. Report `disabled`, `rejected` or `expired` before checking the digest. For the latest digest, `applied` passes and `partial` gives `problem`. Otherwise report `pending`. |
| Checked | Delivered `none` gives `none`. Missing or outdated issue gives `pending`. Revocation gives `none`. A missing check, a different envelope digest or Applied `pending` gives `pending`. Both writable files must report `matches`, otherwise the result is `problem`. |

**In effect** requires Delivered `delivered`, Applied `applied` and Checked
`matches` together. Codex is reported separately. The helper summary shows
`unreported`, `not_installed`, `config_unusable`, `status_unavailable` or the
reported state, version, error and observation time.

### 11.2. Compliance

The board displays evidence for three parameterless rules. Their outcomes
are `pass`, `fail` or `unmeasured`. A machine that never checked in is
unmeasured (`never_reported`). The action evaluator removes all three rules
from current and historical `block_jobs` decisions. Publication with that
action requires at least one enforceable rule.

| Rule | Pass | Immediate failure | Pending grace from issue time |
|---|---|---|---|
| `ai_policy_delivered` | Delivered `delivered` | Agent rejection (`ai_policy_rejected`) | Two check-in intervals |
| `ai_policy_in_effect` | In effect | Agent rejection, missing helper (`ai_helper_missing`), Applied rejected, disabled, expired or problem (`ai_policy_not_applied`), or Checked problem (`ai_file_problem`) | Two check-in intervals plus two observation intervals plus one minute |

The rules use the machine's effective intervals. Missing evidence
(`ai_policy_unmeasured`), an unassigned role (`ai_role_unassigned`), absent
capability (`ai_policy_unsupported`), a monitoring receipt
(`ai_policy_monitor_only`) or a missing or outdated issue (`ai_policy_unissued`)
can leave a rule unmeasured. Delivery uses Delivered for monitoring and
unassignment, so it can pass during an accepted revocation. In effect checks
the effective role and also considers Applied for monitoring. Pending
(`ai_policy_pending`) fails at the grace boundary. Without a usable interval
it stays unmeasured.

`software_assignment` shares the install report comparison in `internal/installstate`.

| Per-assignment outcome | States |
|---|---|
| Pass | `removed`, `matches`, `assigned_no_version` with observed presence |
| Fail | `removal_pending`, `assigned_newer`, `assigned_older`, `incomparable`, `absent` |
| Unmeasured | `observed_no_version`, `unobserved`, `unreported` or unknown evidence |

Ignore `unassigned` rows. Any failure wins (`software_differs`). Otherwise
unmeasured evidence gives `software_unmeasured`, all assigned rows passing
gives `software_matches`, and no assignments gives `software_unassigned`
with an unmeasured verdict.

### 11.3. Attention

The Hub derives severity 2 `config` findings only for a capable machine with
a current issue and no completed revocation. For agent rejection and file
evidence it accepts an earlier issue of the same machine, role digest and
execution mode. This keeps findings stable across daily refreshes. File
evidence requires a role. Helper rejection also covers an unusable config.

| Code | Subject | Evidence and next step |
|---|---|---|
| `config.ai-policy-rejected` | `envelope` or `helper` | Rejection by that side. Check the code and correct configuration, pin or clock as appropriate. |
| `config.ai-file-unsafe` | File ID | Unsafe link, type, size or permissions on a writable target in managed mode. Correct the path locally. |
| `config.ai-file-unreadable` | File ID | Read, parse, write or concurrent change failure on a writable target in managed mode. Correct the file or writer locally. |
| `config.ai-file-takeover` | File ID | The helper reports `takeover_required` for a writable target in managed mode. Review the takeover on the machine page. |
| `config.ai-file-drifted` | File ID | The helper reports `drifted`, or the agent's check finds drifted content, for a writable target in managed mode. Review the restore on the machine page. |
| `config.ai-file-secret` | File ID plus `@` and the first 12 hex digits of `check_token` | A credential match in any target in either mode. Remove and rotate the credential. |

A writable file has at most one of the four file findings above, in the
order unsafe, unreadable, takeover, drifted. Credential findings are
independent. Acknowledgement and deferral bind to machine, kind, code and
subject. Changing the bytes changes the credential finding's identity. Attention
displays a file or side label. For an open drift or takeover finding whose
machine actions are available and whose restore preview succeeds for an
Admin, Attention links to the machine page's AI policy files, the findings
API sets `ai_file_restore` to the operation (`restore`, `takeover` or
`recreate`) and `clawctl-hub findings` prints the restore command. A refused
preview omits the step. A preview that fails for another reason marks the
machine's next steps unavailable.

## 12. Approved restore, takeover and re-creation

### 12.1. Preview and apply

An Admin approves one operation on one writable file. Preview is a read of
current state. It requires an active managed machine, a latest check-in with
jobs available and `ai_file_restore_v1`, an effective role and a verifiable,
unexpired latest issue for that role and execution mode. The Hub reads
the newest check-in by receive time and row ID. A null `jobs_enabled`
counts as enabled. The capability must match that check-in's send time.
The Hub verifies the issue revision and digest. It requires an installed,
enabled helper with status for that digest and reads its file result. A
missing version cannot authorize a write.

| Evidence | Operation | Effect |
|---|---|---|
| Present, `drifted`, `created` or `taken_over` | `restore` | Write the projection and keep authority. |
| Present, `takeover_required` | `takeover` | Write the projection and set `taken_over`. |
| `absent`, `drifted` | `recreate` | Create from the projection and set `created`. |

A restore uses the currently issued projection. For Claude Code the helper
merges owned keys, preserving other keys. For the role file it writes the
whole file. Neither operation reads a backup as its source.

The Hub hashes a canonical tuple in field order `machine_id`, `file_id`,
`operation`, `precondition`, `target_digest`, `issue_revision`, `role_digest`.
The precondition is the reported file version or `absent`. The target digest
covers the desired projection. The preview includes `tuple_digest`,
`preview_digest` (the digest of `ai-file-restore:v1:` followed by the tuple
digest), the machine ID and display name, file, operation, precondition,
target digest, issue revision, role name and revision, `drift` and
`secret_found`. A credential match calls for rotation even after a repair.

Apply requires `confirm_machine_id` equal to `machine_id`, the preview digest
and an `Idempotency-Key`. One write transaction repeats the checks, including
the absence of any open approval for the machine with a future deadline. It
compares the preview, creates a desired state of kind `ai-file-restore` for
the file and creates a job with a 900-second timeout. The canonical job spec
contains `kind`, `restore_id`, `file_id` and `tuple_digest`. Its
`model.SpecDigest` serves as the artifact digest.

The transaction records the idempotency result, audits `ai-file-restore` and
inserts `ai_file_restores`. Each immutable approval stores the tuple, its
digest, role and revision, actor, creation time, a deadline 30 minutes later
and a unique job ID. Only `outcome` and `finished_at` can be filled in, once.
A new apply returns 201 and a replay returns 200. History returns up to 20
rows per machine, newest first, with job state.

### 12.2. Grant and execution

1. The machine requests a grant for its running job. The Hub checks the live
   lease, open outcome and deadline, then rechecks managed execution, the
   effective role digest and latest issue revision. Each successful request
   yields a fresh signed grant for the same tuple. Expiry is the earliest of
   three minutes from now, lease expiry, approval deadline and issue expiry.
   There must be time left at whole-second precision.
2. The grant uses the signed wrapper, Ed25519 and the domain
   `clawctl-ai-restore/v1\x00`. The canonical `ai-restore-grant/v1` payload is
   `schema`, `key_id`, `machine_id`, `job_id`, `restore_id`, `file_id`,
   `operation`, `precondition`, `target_digest`, `issue_revision`,
   `role_digest`, `tuple_digest`, `issued_at`, `expires_at`. IDs for jobs and
   restores are 32 lowercase hexadecimal digits or `t` and 1 to 20 digits.
   The grant limit is 8 KiB.
3. The agent uses a 10-second request timeout and refuses redirects. It
   verifies the signature with the helper pin, checks the machine and job
   IDs, compares the remaining identifiers and tuple digest with the job
   spec and atomically replaces `restore-grant.json` in the inbox.
4. The helper checks the signature, key, machine, schema, IDs, writable file
   and recomputed tuple digest. A recorded job returns its result without a
   second write. Otherwise the helper checks freshness, the active envelope,
   its revision and role digest, managed mode, role presence and target digest.
   It inspects identity, safety and parsing again. For restore and takeover
   a present file with a non-object `env` fails this check on either target.
5. The operation must still fit the table. Takeover requires no write
   authority. Restore requires authority and a differing projection. A
   changed precondition yields `not_needed` only if the helper already has
   authority and the file matches. Otherwise it yields `precondition_changed`.
   The write protocol checks grant expiry again at commit admission and
   journals the job with the file update.
6. The helper publishes `ai-restore-result/v2` in `restore-result.json` in
   the status directory. It contains `schema`, `job_id`, `outcome` and
   `version_after` (new for `restored`, current for `not_needed`, empty
   otherwise). The helper records terminal outcomes in its job history,
   together with file state when writing. State writes prune history to
   the most recent 24 hours and at most 64 jobs. Transient `grant_expired` and
   `grant_invalid` leave no history entry. A run without a grant leaves
   the result file alone.
7. The agent polls every 5 seconds for up to 10 minutes while the runner
   renews the lease. It ignores another job's result. It refreshes an expired
   grant or one within 90 seconds of expiry, spacing refreshes at least
   30 seconds apart. A terminal outcome or `grant_invalid` ends the wait.
   On executor return it clears the slot only if the bytes still match its
   own grant. The runner then reports the result.

### 12.3. Judgment

The Hub requires the job's own leased machine executor evidence. The
verification has `rule_id` equal to `ai_file_restore`, `command` equal to
`ai-file-restore`, zero `exit_code`, empty `stderr_excerpt` and just the
outcome in `stdout_excerpt`. Only a passing `restored` or `not_needed` can
succeed. A result outside the contract gives `invalid_report`. Local error
text stays on the machine.

The `ai_file_restore_outcome` trigger records the outcome on the first
terminal job transition, including `job_failed`, `job_rejected` or
`lease_expired` without a verification. The reaper marks overdue approvals
for jobs that never started `expired`. A later claim cannot get a grant for
a closed approval. The row records the result. Retention keeps the newest
record per machine when pruning after 90 days.

## 13. Usage

### 13.1. Claude Code metrics receiver

Every 15 seconds and when the metrics flag changes, the agent updates the
receiver, closes old windows and attempts uploads. A verified stored role
with `claude_code_metrics` enabled selects the listener in either execution
mode, even after expiry. Revocation, no bundle or a role with metrics off
closes it. Queued uploads continue. Failure to obtain a local key or bind
sets `unavailable` and schedules a retry in five minutes. The other states
are `off` and `listening`.

The receiver accepts OTLP/JSON at `POST http://127.0.0.1:19877/v1/metrics`.
The media type is `application/json` with no encoding or `identity`. The
server allows two concurrent requests, 1 MiB per body and a 16 KiB header
limit. Header, read, write and idle timeouts are 5, 30, 30 and 60 seconds.
Success returns 200 and `{}`. Other paths, methods and media types give 404,
405 and 415. An invalid object gives 400, too much data 413 and excess
concurrency 503. No request content goes into responses or logs.

Only `sum` points of `claude_code.token.usage` under resource
`service.name=claude-code` contribute. Other metrics, resources and unrelated
attributes are discarded. Time fields and `asInt` accept decimal digit
strings or JSON integers. A nonnegative numeric `asDouble` rounds down.
Invalid points are skipped. Only string attributes below affect counts.

| Attribute | Treatment |
|---|---|
| `type` | Map `input`, `output`, `cacheRead`, `cacheCreation` to `input_uncached`, `output`, `cache_read`, `cache_write`. Skip any other type. |
| `model` | Lowercase, strip the optional regional or global provider prefix and provider version suffix, and change a trailing `@yyyymmdd` to `-yyyymmdd`. Keep only identifiers accepted by the shared family and version patterns in `internal/aipolicy/usage.go`. Map all other input to `other`. |
| `session.id` | Use the point attribute with resource fallback. Lowercase a UUID and compute `session_ref` as `hmac:` and the first 32 hex digits of HMAC-SHA256. Missing or invalid IDs give an empty reference. |

The machine keeps a separate random 32-byte key in `<config>/usage/hmac.key`
(mode `0600`) and replaces a key of the wrong size. Raw session IDs live only
during request handling. For numeric `aggregationTemporality` 1, add the
delta directly. For 2, retain the last value by `startTimeUnixNano` (zero
if omitted), normalized model, session reference and type. Add the difference
unless this is the first point or the counter decreased, in which case add
the full value. Skip other temporalities. Forget idle series after 24 hours.

The window key is the UTC minute of `timeUnixNano`, model and session
reference. Drop minutes older than seven days or more than five minutes
ahead of the agent. Each bucket saturates at 10^12. There are independent
limits of 10,000 open windows and 10,000 series. At capacity the agent drops
new keys.

### 13.2. Spool, upload and Hub storage

A minute closes 90 seconds after its end. Drop all-zero windows, sort by
`window_start`, `model`, `session_ref` and batch up to 500 records. A
`usage-batch/v1` body contains `schema`, `source` (`claude-code-otel`),
`batch_seq` and `records`. Each record contains the window key and the four
counts. The agent validates each batch against its clock.

The sequence is the larger of the previous sequence plus one and the current
Unix time in milliseconds. Persist it in `<cache>/usage/state.json` before
writing the exact request bytes to `<cache>/usage/spool/<sequence>.json`
with a zero-padded 20-digit sequence. Both files use `0600`. A local write
failure returns unsaved counts to memory. Startup uses the highest state or
spool sequence and discards malformed or misnumbered batches. Pruning drops
files whose oldest minute is over seven days old, then oldest files first
until the queue fits in 10 MiB.

Each step sends up to ten files oldest first to `POST /v1/usage/batches`
using the machine credential. Both execution modes can upload.

| Response | Agent action |
|---|---|
| 201 stored or 200 replay | Remove the file and reset backoff. |
| 400, 409, 413 | Log status and a recognized code or `unknown`, then remove the file. |
| 404 | Keep the file and pause for one hour. |
| 401 or 403 | Keep the file and pause for ten minutes. |
| Other response or transport failure | Keep the file and pause for one minute, doubling up to 30 minutes. |

The Hub caps the body at 256 KiB and decodes strictly. It checks schema and
source, nonempty records, record limit and positive sequence before looking
up the batch. The key is machine, source and sequence. The digest is SHA-256
over the marshaled batch. Matching digests return the original `batch_seq`,
`records` count and `received_at` with `Idempotency-Replayed: true`, even
after windows have aged. Different digests conflict.

For new batches each timestamp must round-trip as a whole RFC 3339 UTC
minute with `Z`, within eight days behind and five minutes ahead of Hub
time. Counts must be in 0 through 10^12 with at least one nonzero. Model
and session reference must pass the shared validators. Window keys must be
unique within a batch. The same key in separate batches contributes
additively, including late arrivals.

| Table | Stored evidence |
|---|---|
| `ai_usage_batches` | `machine_id`, `source`, `batch_seq`, `batch_digest`, `received_at`, `record_count` |
| `ai_usage_windows` | Machine, source, window fields, counts, sequence and Hub receive time. `ix_ai_usage_windows_recent` indexes machine and window start. |

The `ai_usage` retention class prunes both tables independently after 90
days by receive time, keeping the newest receive time per machine. The
tables appear in disclosure and machine holdings.

### 13.3. OpenClaw scheduled runs

The Hub derives counts from existing `ticket_occupancy_observation` evidence.
The SQLite and JSONL readers keep `total_tokens` nullable. An explicit zero
is measured. Omitted values, including zeros omitted by an older agent,
remain unknown. Only observations with a provider enter this ledger. The
first insertion for a machine, source, job and timestamp wins.

Reports and lights select one row per machine, `job_id` (null becomes the
empty string) and `measured_at` across both sources. Prefer a measured
count, then `cron_run_logs`, then the smallest `observation_id`. Count
`ok` as success and `error` as failure. Other statuses contribute only to
the run count. Sum measured tokens, count missing measurements separately
and take the latest successful timestamp. Unnamed runs contribute to totals
but cannot raise a stall. Stall subjects, the report's `jobs` array and
notification text use a job reference: `job-` and the first eight
hexadecimal digits of SHA-256 over the machine ID, a zero byte and the job
ID. If two jobs of a machine share a reference, the first job ID in
ascending order keeps it and the other job's runs do not enter stall
evaluation.

### 13.4. Usage report

Schema 2 covers active machines for 1 to 30 whole calendar days, default 7,
including today in the configured `day_zone`. The range includes `from` and
excludes `to`, the start of tomorrow. `first_day` and `last_day` are inclusive
local dates. Boundaries account for skipped or repeated midnight. The report
includes `evaluated_at`, `settings_revision`, `zone`, `days`, `machines` and
`totals`. Each machine includes its latest receiver state and report time
or null, both sources, a total, `partial` and `lights`. A machine query adds
`by_day` in reverse date order, including days without data.

| Source | Counts in the period | State without measurements |
|---|---|---|
| `claude` | Four buckets, their total, distinct nonempty session references and `last_window` | `no_data` when the effective role requests metrics, else `off` |
| `openclaw` | `runs`, `ok`, `failed`, `tokens`, `unknown_tokens`, `last_ok` | `no_data` when the latest tool observation says installed, otherwise `not_installed` or `not_reported` |

A window or run gives state `data` and non-null `counts` even when the source
is no longer expected. `total_tokens` adds the two distinct workloads and is
null when neither has data. A missing expected source or any run without a
token count makes the total partial. A run with unknown tokens adds zero to the
sum and one to `unknown_tokens`. Sessions spanning midnight count once for
the period. Fleet totals add machine counts, including sessions keyed per
machine, take the latest timestamps and propagate any partial flag. Source
precedence is `data`, `no_data`, then `off` for Claude Code or `not_installed`
before `not_reported` for OpenClaw. Sums saturate at 10^15. No cost is
calculated.

Reads use bounded machine and time ranges on `ix_ai_usage_windows_recent`
and `ix_occupancy_machine`. CSV uses empty cells for null values. Fleet rows
include source states, counts, `partial`, `budget_light`, `rate_light` and
`stall_light`. Single-machine CSV gives counts and totals by day.

### 13.5. Usage lights and notifications

The singleton `ai_usage_alert_settings` holds a revision and six values.

| Setting | Default | Constraint |
|---|---|---|
| `day_zone` | `UTC` | Loadable time zone, 1 to 64 ASCII letters, digits or `_+/-`, excluding `Local` |
| `daily_budget_tokens`, `rate_15m_tokens` | Both null (off) | Each null or 1 through 10^12 |
| `stall_runs`, `stall_failures` | 3 each | Independent counts from 1 to 20 |
| `stall_hours` | 6 | 1 through 168 |

Preview hashes `usage-alert-settings:v1:`, the current settings JSON, a colon
and the proposed values JSON. Apply binds `expected_revision` and
`preview_digest`, requires a reason, `confirm` equal to `USAGE ALERTS` and an
idempotency key, and audits `usage-alert-settings`. Unchanged values keep
the revision.

Every 60 seconds the Hub evaluates active machines and then attempts
delivery. Token readings combine the same two sources as the report,
including only measured runs. Short intervals include the lower bound and
exclude now. The report computes current readings and also reflects open
episodes without advancing their timers.

| Light and states | Raise | End of episode |
|---|---|---|
| Budget (`off`, `within`, `over`) | `tokens_today` reaches the budget in the current zone day. Late arrivals for past days cannot raise it. | Close silently on a different day, disablement or a budget above the current total. |
| Rate (`off`, `not_enough_data`, `below`, `high`) | `tokens_15m` reaches the threshold and `data_minutes` covers at least three distinct minutes in the trailing hour, capped at 60. | Recover after 30 continuous minutes strictly below 80%. A gap over two minutes restarts that timer. Disabling closes silently. |
| Stall (`none`, `suspected`) | For a named job in the last eight days through now, the latest `stall_runs` each measured positive tokens and the latest `stall_failures` each failed. Within `stall_hours` there must be a run and no success. | Recover on a success later than the newest run at raise. Close silently after the job has no runs in the eight-day range. |

A stall needs enough runs for both counts. Its displayed jobs are the sorted
union of current matches and open stalls. A rate stays high through recovery
timing, even with sparse data. `ai_usage_alert_episodes` allows one open row
per machine, light and subject (day, empty string or job reference). It stores the
raise values, threshold, relevant run counts, newest run time, evaluation
and recovery timing and delivery timestamps. Retirement closes all open
episodes silently. Closed rows age out after 30 days.

With a notifier, the Hub selects up to 100 due messages oldest first. An
open episode needs one successful raise. Only a recovered episode with a
delivered raise can send a recovery, within 24 hours of closing. Kinds are
`usage-budget:<episode_id>`, `usage-rate:<episode_id>` and
`usage-stall:<episode_id>` with `:recovery` added for recovery. The sender
recognizes prior successes, respects retry backoff and rechecks eligibility
before reserving a send.

`ai_usage_alert_reservations` limits attempts in a rolling hour to 20 per
machine and 200 overall, independently of disk alerts. An unfinished or
delivered reservation blocks the same episode and lane for six hours.
Failure releases that hold and still counts against the hourly limits.
An unknown result retains the hold. Reservations age out after 48 hours.

## 14. Operator surfaces

The [operator guide](../AI-POLICY.md) covers installation, examples and
operating procedures. View gives read access. Admin adds the actions below.
Web review forms carry the preview digest and idempotency key, use the
console's cross-origin protection and require typed confirmation. Web
sessions and service tokens have separate access rules.

### 14.1. Web

| Route | Purpose |
|---|---|
| `GET /ai-policy` | Signing state, roles, pins, effective roles and fleet receipts |
| `GET /ai-policy/roles/{role}` | Document, targets, revisions and assignments. Optional `?revision=N` selects a revision. |
| `POST /ai-policy/role-preview`, `POST /ai-policy/roles` | Admin publication review and apply |
| `POST /ai-policy/assignment-preview`, `POST /ai-policy/assignments` | Admin assignment review and apply |
| `GET /machines/{id}#ai-policy` | Receipts, helper state, install command for Admin when available, file actions and latest restore |
| `POST /machines/{id}/ai-files/{file}/restore/preview`, `POST /machines/{id}/ai-files/{file}/restore` | Admin review and approval. Encode the slash inside the file ID as `%2F`. |
| `GET /jobs/{id}` | Execution and verification evidence |
| `GET /machines/compliance`, `GET /attention` | Rule evidence and actionable findings |
| `GET /machines/{id}#ai-usage` | Seven days of usage, receiver, lights and daily CSV link |
| `GET /reports/usage`, `GET /reports/usage.csv` | Fleet report and export with `days`. CSV also accepts `machine` for daily rows. |
| `GET /tenant/usage-alerts` | Current thresholds and day zone |
| `POST /tenant/usage-alerts/preview`, `POST /tenant/usage-alerts/apply` | Admin settings review and apply |

### 14.2. CLI

The following are `clawctl-hub` commands. Remote commands accept `--hub-url`.
Role, policy and report reads and mutations offer `--json`. Key generation
is local. The usage settings command always prints JSON.

| Command | Selection or action |
|---|---|
| `ai-role list`, `ai-role show ROLE [--revision N]` | Summary and published document |
| `ai-role publish --file DRAFT --confirm ROLE` | Preview and publish |
| `ai-role assign` | Select `--machine ID` or `--channel CHANNEL`, then `--role ROLE --revision N`, `--none` or machine-only `--inherit`. Confirm with `--confirm SCOPE`. |
| `ai-policy keygen --out PATH` | Create the signing key |
| `ai-policy report [--machine ID]` | Fleet or machine evidence |
| `ai-policy helper-install --machine ID` | Machine-specific install command |
| `ai-policy restore --machine ID --file FILE_ID [--confirm MACHINE_ID]` | Without confirmation print the preview and exit 2. With confirmation preview again and apply. Confirmed JSON output contains the result. |
| `ai-policy restores --machine ID` | Recent approvals and outcomes |
| `report usage [--machine ID] [--days N]` | Text, `--json` or `--csv` |
| `usage-alerts` | Read or change `--day-zone`, `--daily-budget`, `--rate-15m`, `--stall-runs`, `--stall-failures`, `--stall-hours`. Thresholds accept `off`. Use `--preview` for review or `--reason` and `--confirm` for apply. |

A retry of a usage settings change supplies all six values and the original
`--idempotency-key`, `--expected-revision`, `--preview-digest`, reason and
confirmation.

### 14.3. HTTP API

| Operator route | Access | Service token |
|---|---|---|
| `GET /v1/operator/ai-roles` | View | Eligible |
| `GET /v1/operator/ai-roles/{role}` with optional `revision` | View | Eligible |
| `POST /v1/operator/ai-roles/preview` | Admin | No |
| `POST /v1/operator/ai-roles` | Admin | No |
| `POST /v1/operator/ai-role-assignments/preview` | Admin | No |
| `POST /v1/operator/ai-role-assignments` | Admin | No |
| `GET /v1/operator/ai-policy` with optional `machine` | View | Eligible |
| `GET /v1/operator/ai-policy/helper-install?machine=ID` | Admin | No |
| `POST /v1/operator/ai-file-restores/preview` | Admin | No |
| `POST /v1/operator/ai-file-restores` | Admin | No |
| `GET /v1/operator/ai-file-restores?machine=ID` | View | Eligible |
| `GET /v1/operator/usage` with optional `machine` and `days` | View | Eligible |
| `GET /v1/operator/usage-alerts` | View | No |
| `POST /v1/operator/usage-alerts/preview` | Admin | No |
| `POST /v1/operator/usage-alerts` | Admin | No |

The read-only operator tools `ai_policy` and `usage` call the corresponding
report routes. Both accept `machine_id` and `usage` also accepts `days`.
Usage query keys occur at most once. `days` is a canonical integer and a
supplied `machine` must be nonempty without surrounding spaces.

| Other Hub route | Authority |
|---|---|
| `POST /v1/checkins`, `POST /v1/observations:batch` | Machine credential |
| `POST /v1/usage/batches` | Machine credential |
| `GET /v1/ai-policy/restore-grants/{job_id}` | Machine credential and live lease, with grant-specific execution check |
| `GET /v1/ai-policy/helper/{target}` | Time-limited signed download query |

## 15. Typed error codes

Codes are case-sensitive. File results, status and restore outcomes also
carry successful or informational states. The Web presents the state and
available next action. Receipts, API errors and audits keep structured codes.

| Area | Codes and interpretation |
|---|---|
| Role and assignment | 400 `role_invalid`, 404 `role_not_found` or `scope_not_found`, 409 `signing_key_unavailable` or `revision_conflict`, 412 `stale_preview`, 428 `missing_expected_revision` |
| Idempotency | `IDEMPOTENCY_KEY_REQUIRED`, `IDEMPOTENCY_CONFLICT` |
| Machine and helper download | 404 `MACHINE_NOT_FOUND`, 409 `MACHINE_PLATFORM_UNKNOWN`, `MACHINE_PLATFORM_UNSUPPORTED`, `HELPER_DOWNLOAD_UNAVAILABLE` or `signing_key_unavailable` |
| Envelope and local state | `bundle_invalid`, `signature_invalid`, `key_mismatch`, `machine_mismatch`, `revision_rollback`, `not_yet_valid`, `expired`, `role_invalid`, `no_bundle`, `config_invalid`, `inbox_unsafe` |
| File results | `applied`, `adopted`, `out_of_date`, `takeover_required`, `drifted`, `removed`, `clear`, `symlink`, `alias`, `not_regular`, `too_large`, `unreadable`, `unsafe_permissions`, `parse_failed`, `write_failed`, `concurrent_change` |
| Restore request | 400 `target_not_writable` or `confirmation_mismatch`, 403 `MACHINE_MONITOR_ONLY`, 404 `MACHINE_NOT_FOUND`, 412 `stale_preview` |
| Restore conflict (409) | `jobs_disabled`, `agent_update_required`, `no_role`, `assignment_changed`, `helper_not_installed`, `disabled`, `nothing_to_restore`, `restore_in_progress` |
| Grant request | 404 `grant_unavailable`, 409 `grant_expired` or `assignment_changed` |
| Terminal helper outcomes | `restored`, `not_needed`, `precondition_changed`, `target_changed`, `assignment_changed`, `monitor_only`, `no_role`, `concurrent_change`, `write_failed`, `parse_failed` and the six unsafe path results in section 10 |
| Transient helper and agent outcomes | `grant_invalid`, `grant_expired`, `grant_unavailable`, `helper_not_installed`, `helper_timeout` |
| Additional approval row outcomes | `invalid_report`, `expired`, `job_failed`, `job_rejected`, `lease_expired` |
| Usage ingest | 400 `BAD_REQUEST`, `SCHEMA_UNSUPPORTED` or `WINDOW_INVALID`, 413 `BATCH_TOO_LARGE`, 409 `DIGEST_CONFLICT` |
| Usage report and settings | `BAD_REQUEST`, `MACHINE_NOT_FOUND`, `USAGE_ALERT_INVALID`, `REASON_REQUIRED`, `CONFIRMATION_MISMATCH`, `PRECONDITION_REQUIRED`, `SETTING_POLICY_CONFLICT`, `PREVIEW_STALE` |
| Helper commands | Exit 1 for command-level `write_failed` or `trigger_failed`, 2 for `unsupported_os`, `agent_user_ambiguous`, `not_privileged`, `unsafe_permissions`, `not_installed` or `config_invalid`, 3 for `lock_timeout`. Bad arguments print usage and exit 2. A missing status file reports `not_installed` with exit 0. |

## 16. Security and privacy

The helper trusts its administrator-controlled configuration, pinned key,
local state and signed inputs. An inbox writer supplies bytes only. All
policy targets and operations are compiled in. The helper does not search
target directories. Directory enumeration for macOS account discovery
and scanning the agent's own spool serves separate purposes.

| Party or event | Consequence and limit |
|---|---|
| Compromised agent account | Can suppress delivery or fabricate host observations, usage and job reports. The helper checks machine identity, signature, revision floor, expiry and local file state independently. An old grant also faces job history and the version precondition. |
| Compromised signer | Can issue valid roles, change MCP policy, enable the fixed metrics destination, insert advisory instructions or sign restore grants. Role validation limits the vocabulary and size. A grant still binds one target, projection and precondition. The policy protocol gives no general file read or command execution primitive. |
| Local privileged writer | Can change a name between final inspection and commit. Post-commit inspection and backups reduce risk. A Unix writer holding the old file open can still lose an edit after the helper's final reread. Windows sharing excludes a simultaneous write handle. |
| Local metrics producer | A process on the machine can submit counts to the loopback listener. Usage is host-reported evidence. Limits bound memory and storage. |

Keep the signing key separate from the replicated database and back it up
securely. Configure only its path. File and session HMAC keys stay local.
Backups can contain credentials and require private storage. The metrics
receiver discards email, account, organization and repository attributes.
Authorized readers can correlate a session reference within a machine and
see job references for suspected stalls. No prompts, transcripts or
local configuration bytes are required to calculate the report.

## 17. Rollback and local escape hatches

- Publish a corrective revision and move the affected pins, or pin an earlier published revision. An effective digest change produces a fresh issue at check-in. The machine's revision floor still applies.
- Assign `none` to request cleanup of clean managed files. Inspect drift separately. Use `inherit` to resume channel selection on a machine.
- Local administrators can use `clawctl-policy-helper disable` to suspend writes while leaving contents in place, and `enable` to resume. Uninstall and purge have the distinct effects in section 9.
- Changing execution to `monitor_only` causes a new issue for a previously issued machine. Writes stop when the helper processes that issue. A change in Hub state alone cannot recall an offline copy.
- With the Hub offline or signing disabled, the helper can use its verified copy until expiry. Expiry freezes writes and leaves existing restrictions in place. Changing the pinned signing key requires local helper installation with the new pin.
- The outer check-in and observation contracts retain schema version 1. A peer that ignores optional fields can continue exchanging base reports. If the upload route returns 404, the bounded spool follows the one-hour retry policy.

## 18. Verification

### 18.1. Unit, integration and mutation tests

| Layer | What to verify |
|---|---|
| Shared policy package | Canonical round trips, strict decoding, identifiers and limits, signatures, time and revision checks, projection ownership, ordered merge, TOML comparisons and credential categories. Fuzz object parsing, merges, TOML, bundles and role drafts. |
| Agent and helper | Private state and pin changes, pending clock retries, safe traversal on each OS, permissions, simultaneous writers, interruption at journal boundaries, repeated recovery, slot replacement and grant replay. Check target bytes and identity as well as status. |
| Store and Hub | Transactional publication and assignment, concurrent previews, restored database clocks, revocation, receipt precedence, grace boundaries, action exclusion, lease and verification checks, immutable outcomes, retention and disclosure. |
| Usage | Receiver limits, attribute filtering, cumulative resets, durable sequencing, restart and replay, unknown versus zero, source selection, calendar boundaries, query plans, saturating totals, alert timing, reservations and retry behavior. |
| Operator interfaces | Route registration, permission and service-token parity, strict client decoding, CLI confirmation and exit behavior, Web review forms, links, localized copy and CSV columns. |

Mutation testing checks whether the tests can detect a broken invariant.
Change one behavior in isolation, run the relevant tests and require a
failure for the intended reason. If a meaningful change survives, add a
test that distinguishes it. Restore the implementation and verify that the
same tests pass.

### 18.2. End-to-end scenarios

These are acceptance scenarios. Exercise the real Hub, database, agent,
helper, HTTP and CLI in isolated environments. Use a browser for Web flows,
a capturing notifier for alerts and native hosts for OS trigger behavior.

| ID | Setup and expected observation |
|---|---|
| E1 | Assign a role. Observe delivery, creation of both writable files, matching independent checks, In effect on the Web and a passing `ai_policy_in_effect` rule. |
| E2 | Edit an owned setting. Review drift on the machine page, preview and confirm restore, then follow the job through a version-checked replacement to matching files. |
| E3 | Edit again between approval and execution. Expect `precondition_changed`, an unchanged local edit, a failed job and the approval audit entry. |
| E4 | Substitute a symbolic link for the Linux Claude Code directory. Expect `symlink`, no write through the link and an unsafe-file finding with the corrective action. |
| E5 | Assign `none` to a clean installation. Verify removal of owned keys and the managed role file, preservation of unrelated keys and completion of revocation. |
| E6 | In isolation, use a pinned Claude Code build and a known denied MCP server. Verify the tool omits the server from its list. This is tool-level acceptance evidence outside the three receipts. |
| E7 | Send synthetic OTLP/JSON metrics. Follow minute windows through upload and the usage page. Cross the rate threshold, capture a notification and verify timed recovery. |
| E8 | Feed scheduled-run observations with positive tokens and consecutive errors. Verify a suspected stall followed by recovery on a later `ok`. |
| E9 | Run an approved disk quarantine through a real agent that runs as a regular user. Verify the job skips the item with `holder_visibility_incomplete`, the item keeps its path, inode and bytes, and the restore preview answers `PRECONDITION_FAILED`. |
| E10 | On macOS and Windows, install the helper with the native agent present. Check the LaunchDaemon's runs or the SYSTEM task's startup and repeating triggers. Measure delivery to application, take over an administrator file by grant, revoke, preserve unrelated settings and verify removal of the trigger and executable on purge. |
| E11 | Start with matching administrator settings. Verify `adopted`, then `takeover_required` without a write on a changed role. Approve takeover on the Web. Verify `taken_over` and a later clean update. |
| E12 | Switch a managed machine to monitoring. Verify a new issue, `monitor_only` and unchanged files. Switch back and verify application resumes. |
| E13 | Replace a helper-created settings file with a byte-identical new file. Change the role. Verify loss of authority and no write until an approved takeover. |
| E14 | On Linux, make the agent's `.config` writable by the agent's private group and verify the role applies. Add another account to that group. Expect `inbox_unsafe`, unchanged managed files and the next step on the machine page. Remove the account and verify In effect. |
