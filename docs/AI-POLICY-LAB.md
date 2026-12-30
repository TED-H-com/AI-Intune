# AI policy lab

[繁體中文](AI-POLICY-LAB.zh-TW.md) · [AI roles and policy delivery](AI-POLICY.md)

The lab checks what happens on a device after an administrator assigns an AI role. It compares Hub receipts with the files on disk, the operator CLI and the pages an administrator uses to review changes. It also follows usage from collection through notification and recovery.

## Run the lab

Use a Linux host with Bash, Make, Python 3, the Go version in `go.mod` and Docker with permission to start privileged containers. Use a trusted checkout on an isolated runner. Docker needs the pinned Debian 13 image. The guest needs access to Debian package mirrors and the npm registry for the locked Claude Code release.

From the repository root, run

```sh
bash ops/test-ai-policy-lab.sh
```

Allow **75–80 minutes** for a full run. The lab uses real check-ins, five-minute finding delays and a 30-minute rate recovery period. One disposable guest runs systemd, the Hub at `hub.example.test`, the agent, the root policy helper and Chromium. The runner publishes no ports, mounts no host directories and removes the guest on exit.

To run selected scenarios with their setup, join, role and helper prerequisites, use

```sh
bash ops/test-ai-policy-lab.sh --only E2,E3
```

The rate recovery wait runs only with E7. The **AI policy lab** workflow runs on pull requests to `main`, pushes to `main` and manual dispatch.

## What each scenario checks

| ID | Evidence for a pass |
| --- | --- |
| E1 | Both managed files belong to root with mode 0644. The deny entry and seven telemetry settings match the role. The API and CLI agree on delivery, application and checks. The device shows **In effect** and both compliance rules pass. |
| E2 | An unrelated setting survives. Editing an owned key opens a finding. **Review restore** leads to a typed confirmation, a verified job, an audit record and a cleared finding. |
| E3 | A second edit after approval makes the restore fail with `precondition_changed`. The edited bytes remain intact and the approval is audited. |
| E4 | A symbolic link above the settings file stops writes across two helper passes. The device gives a repair step. Any unsafe-file finding clears after repair. |
| E5 | Assigning no role removes the owned settings and the role file while keeping the unrelated setting. |
| E6 | The pinned Claude Code CLI lists a test MCP server before assignment and omits it after denial. This checks the tool separately from the Hub receipts. |
| E7 | Synthetic token measurements reach the usage report without a raw session ID. The rate light turns high, sends one alert and recovers after sustained low usage. |
| E8 | Three failed scheduled runs with token usage trigger a stall alert. A successful run clears it. Reports and notifications identify the job by reference. |
| E9 | An approved quarantine of a duplicate archive runs as the agent's user, which cannot read other users' open files. The job skips the archive with `holder_visibility_incomplete`, the archive keeps its path, inode and bytes, and the restore preview answers `PRECONDITION_FAILED`. |
| E10 | Separate macOS and Windows CI jobs check native helper installation, application, takeover, revocation and removal. |
| E11 | The helper adopts matching administrator settings. A change needs a Web takeover. The next revision applies automatically. |
| E12 | Monitor-only delivery leaves the file unchanged across a revision. Switching back to managed execution applies that revision. |
| E13 | Replacing the settings with an identical copy changes the inode. The next revision waits for **Review takeover** and an administrator's approval. |
| E14 | From the helper installation on, the agent account's `.config` folder is writable by the account's private group, as on Ubuntu. Adding another account to that group makes the helper report `inbox_unsafe` without changing managed files, and the device names the next step. Removing the account restores **In effect**. |

## Read the result

Start with the first failed row. The table shows seconds spent in each scenario and its first failure. **PASS** means all checks passed. **FAIL** records a failed check or step. Independent checks continue after a failed assertion. **BLOCKED** identifies a missing prerequisite or a device that could not return to its managed baseline. **SKIPPED** means the selection omitted the scenario. **CI** points to the native jobs. A failure or blocked row gives exit code 1.

The runner copies evidence to `build/ai-policy-lab`. Set `AI_LAB_ARTIFACT_DIR` to choose another directory. CI uploads the directory even on failure.

- Search `lab.log` by scenario ID for actions, wait deadlines, last observations and the final table.
- Compare `hub.log`, `clawctl-agent.log` and `clawctl-policy-helper.log` with the job or receipt in question.
- Check `notify.log` for alert and recovery messages. The guest captures delivery locally.
- Open the full-page PNGs in `screens/` at 390, 768 and 1440 pixels. Each page check covers HTTP status, heading count, inline styles, overflow and table accessibility.
- Check the **secrets** row for the scan of all artifacts and exported journals against the runtime credentials.
