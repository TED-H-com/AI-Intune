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

Use an admin identity for changes and View for reads. The HTTP commands accept `--hub-url URL` and `--json`. Each write previews the change, checks the exact confirmation, and applies the preview digest with the expected revision and an idempotency key.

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

The [operator API](API-SURFACE.md) previews the canonical document, digest, differences, targets and count of older pins. Assignment previews list affected machines, effective roles before and after, and delivery eligibility. Only the three reads accept eligible service tokens. The `ai_policy` operator tool reads the report with an optional `machine_id`.

## Use the console

Open **Devices > AI policy** to check the signing key, published roles, assignments and each device's **Delivered** status. Select a role to see its document, files, revisions and assignments. Select a revision to inspect or assign that version.

- **Publish a role.** As an administrator, paste the `ai-role/v1` document and select **Preview publish**. Review the changes and files. Type the role name exactly and publish the revision. Existing assignments keep their revision.
- **Assign a role.** With signing configured, choose a device or channel and enter the device name or ID, or the channel name. Choose a role revision or **No role**. For a device, you can also choose **Use the channel assignment**. Select **Preview assignment**, review the affected devices and type the scope ID shown on the page. Select **Assign**.

Select a device to open its **AI policy** section. It shows the effective role, assignment source and delivery receipt. The latest issue includes its issue time, expiry and mode. Administrators can use **Change role** here when signing is configured.

## Read Delivered

The receipt tracks the latest signed envelope at check-in. An accepted digest confirms agent receipt. It does not establish file contents or enforcement. Retired devices are excluded from the report. A single-machine report includes the latest issue revision, execution mode, envelope digest, issue time and expiry.

| State | Meaning |
|---|---|
| `none` | No role awaits delivery, or the agent accepted a revocation. |
| `agent_update_required` | A role is assigned and the machine has yet to report AI policy support. |
| `monitor_only` | The machine is monitoring only. A first role is withheld or the agent accepted a monitor-only envelope. |
| `pending` | The role awaits issuance or the latest issue awaits acknowledgement. |
| `rejected` | The agent rejected the latest envelope. Review the reported error code. |
| `delivered` | The agent echoed the latest managed role envelope digest. |

The Hub issues during check-in. Envelopes last seven days and refresh at check-in after 24 hours. Changing the role digest or execution mode also triggers issuance for an existing issue. The Hub retains issue history for 90 days and always keeps the latest issue per device. It retains published revisions and assignment history without an age limit.
