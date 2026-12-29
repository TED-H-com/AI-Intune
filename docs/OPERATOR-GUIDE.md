# Operator guide: console workflows and CLI commands

This guide covers daily work on a running Hub. Each section names the console page and the equivalent `clawctl-hub` commands. To install a Hub and enroll the first machine, follow [AUTOPILOT.md](AUTOPILOT.md).

The CLI commands below discover the authenticated Hub and use the same application services as the console. An explicit `--db` selects the stopped-service break-glass path instead. The full route and command list is in [API-SURFACE.md](API-SURFACE.md). To call the operator API from your own tools, use the [OpenAPI 3.1 description](openapi/operator-v1.json); a running Hub also serves it at `/v1/operator/openapi.json`.

If a device link or form is refused, use the link below the message to return to the relevant list or form. For example, an unknown device links back to **All devices**. A refused language change keeps your current language and links back to the original page or the overview.

Press **Tab** to focus a table before entering its rows. If the table is wider than the panel, use **Left Arrow** and **Right Arrow** to see the other columns. Press **Tab** again to reach the next link or control.

## What the Hub records

The Hub keeps each claim separate instead of folding them into one green status:

| Evidence | Answers |
|---|---|
| Machine check-in | Is the management Agent present and current? |
| Probe facts | What is installed, running, expiring, full, or changed? |
| Desired state | Which exact package revision should this machine have? |
| Reported settings digest | Which settings is this machine running right now? |
| Job events | What was claimed, staged, activated, retried, or rejected? |
| Verification result | Which concrete rule passed or failed, with what output? |
| Assignment receipt | Which profile and dependency graph were committed? |
| Audit event | Who requested the change, from where, and under which capability? |

Every change follows the same sequence:

```text
read current state → preview exact impact → confirm typed target
→ apply with idempotency key → commit domain state + receipt + audit together
```

## Approve a machine waiting to join

Open **Devices → Join a device** (`/machines/join`). The page shows the Linux
commands for both sudo and a root shell when a slot is free. Tap a command to select all of it.
When all 20 slots are taken, the page hides both commands. The page and
`clawctl-hub joins` show the earliest expiry in UTC. Reject a waiting device,
approve one and wait for its installer to collect the approval, or wait for expiry.
For PowerShell, use the
[Windows guide](WINDOWS-AGENT-VALIDATION.md#one-command-join).
Keep the installer running and match its code. An administrator with fresh
MFA can approve a recent request or reject a request without entering a
name. The page, Attention and `clawctl-hub joins` count only the requests
waiting for approval, including an expired approval whose installer is asking
again. A request whose installer stopped asking offers only **Reject**:
run the join command on the device again and approve the new code. An
approved request shows the name it was approved with until its installer
collects the approval. A decision on a request that is no longer waiting
changes nothing; the page says whether the request was approved, under which
name and when, collected, rejected or expired, and the next step. After **Reject**, the page names the rejected code and
host; that installer stops. **Approve all** appears for two or more requests eligible for approval
and uses their suggested names. Choose **Monitor only** or **Managed** before approval. The same mode applies to every device in **Approve all**.

Run `clawctl-hub joins` to see the last installer contact and whether each
request awaits approval or collection. `clawctl-hub joins --json` returns the same fields as
`GET /v1/operator/joins`. The Hub omits `last_contact_at` until the first
contact after startup. Approval requires `installer_waiting` to be true,
meaning the installer contacted the Hub within 30 seconds. A stale approval
attempt returns HTTP 409 `JOIN_INSTALLER_NOT_WAITING`. Reload the page after
a few seconds. If contact has not resumed, run the join command again and
approve the new code.

The installer retries unanswered polls until its 15-minute code expires.
If the approval expires first, check for recent contact before approving again.
Each approval creates a new registration. Retire the earlier registration
to remove it from the active roster.

## Install the policy helper

Joining a device leaves policy helper installation to an administrator. As Admin, open the device's **AI policy** section and copy the **Install the policy helper** command, or run `clawctl-hub ai-policy helper-install --machine ID`. Run the entire block on that device as root on Linux, in Terminal on macOS or in PowerShell as administrator on Windows. The signed link expires after one hour or on Hub restart. See [Install the policy helper](AI-POLICY.md#install-the-policy-helper) for offline installation and helper commands.

## Upgrade a Windows agent and identify a console window

Extract the current Windows bundle into a new folder. Sign in as the account that installed the agent.
In that folder, open PowerShell as Administrator and run the following command with your Hub URL.

```powershell
.\install-agent-windows.ps1 --hub '<Hub-URL>'
```

An existing device keeps its enrollment. The default background task runs through sign-out and reboot.
For CLI sign-ins kept in Windows Credential Manager, add `--task-mode signed-in` each time you install
or upgrade. Check-ins and jobs then stop at sign-out. Check the final line for the installed mode and
version or the result of restoring the previous agent. See [Windows validation](WINDOWS-AGENT-VALIDATION.md#upgrade-and-recovery).

In background mode the agent and everything it starts run outside the interactive desktop.
None of them can show a window there. In signed-in mode they run on the signed-in user's desktop.
The agent and the programs it starts get no console window. A program that opens its own window
shows it on that desktop.

To find what owns an open console or terminal, run the read-only diagnostic from the repository on
the desktop showing the window.

```powershell
.\ops\windows-console-windows.ps1
.\ops\windows-console-windows.ps1 -Json
```

The first list shows each managed agent's process ID, session, start time and descendant count
(`Programs`). The second lists visible console and terminal windows by class, handle, owner ID,
program name and executable path, start time, session and parent chain. `Arguments` counts arguments.
`Files` lists existing file paths found in arguments or the title. Other argument and title text stays private.

`ManagedAgent` is `yes` for a chain containing the installed agent and `unknown` for a terminal host
sharing an agent session without that chain. Otherwise it is `no`. The diagnostic uses the agent task's
action when readable and the caller's local installation path otherwise. JSON returns `Agents` and
`Windows` arrays. Run it in each affected session.

## Name a device and create a ticket

Use 1–256 bytes of valid UTF-8 for a ticket, join approval or rename. Omit leading
and trailing whitespace, control characters and Unicode format characters.
The console counts bytes as you type, including in names suggested by Tailnet.
For example, 100 copies of `機` use 300 bytes. Shorten the name until the counter
shows at most 256 bytes.

In the console, choose **Monitor only** or **Managed** and check the mode on the preview.
If the mode is missing or invalid, return to the form and select it again. No ticket or registration was created.

Preview a ticket before creating it.

```sh
clawctl-hub enroll-token --preview --ttl 2h 'Lab laptop'
```

1. Check the name, the change in the device total and the estimated UTC expiry. The device counts as soon as you create the ticket. The timer starts then. The CLI accepts whole seconds from `1m` through `24h` and defaults to `24h`.
2. Under **To create exactly this ticket, run**, replace `REASON` with a quoted reason such as `'New lab device'` and run the whole command. Keep the printed `--idempotency-key`, `--preview-digest`, validity period, monitoring mode and Hub selection together.
3. Save the token immediately. Repeating that command returns the same registration without showing the token again. If you lost an unused token, revoke the ticket if it is still valid. Retire the unused registration and preview a new ticket.

To rename a device or edit its notes, select it by ID in the console or use
`clawctl-hub machine rename` or `clawctl-hub machine notes` with `--machine ID`.
Confirm the full current name shown in the preview, even if it exceeds 256 bytes.

## Limit enrollment

The enrollment limit counts every device in the registry except retired devices, just like **Reports → Enrollment**. A revoked or expired ticket still counts. A limit of zero blocks all new enrollments.

At the limit, `enroll-token --preview` shows the active device count and the limit and omits the creation command. Retire unused devices or raise the limit, then preview again.

Set, change, or remove the limit under **Enrollment limit** on the enrollment page, or from the CLI:

```bash
clawctl-hub enrollment-limit
clawctl-hub enrollment-limit --set 50 --reason 'licence ceiling' --preview
clawctl-hub enrollment-limit --set 50 --reason 'licence ceiling'
clawctl-hub enrollment-limit --clear --reason 'licence ceiling lifted'
```

The preview states the current limit, the new limit, and how many machines are on the register. A limit below the current count retires nothing.

## Publish and assign an app profile

In **Apps**, fetch the official artifacts, publish their standard packages, publish a profile that selects OpenClaw or Hermes, and assign that profile to an enrolled machine. The assignment preview shows the complete resolved graph and the current assignment it replaces before you apply it.

For OpenClaw, the sequence is:

```text
fetch official artifacts
→ publish Node runtime
→ publish OpenClaw bound to that runtime
→ publish machine profile
→ preview assignment
→ apply assignment
→ inspect job and verification evidence
```

On a Mac, OpenClaw runs as AI-Intune's own LaunchAgent `ai.openclaw.gateway` in the signed-in user's `gui/<uid>` domain, on AI-Intune's Node runtime, and the Agent checks it and rolls it back the way it does `openclaw-gateway.service` on Linux. The Hub sends a Mac an OpenClaw job only once the Mac's latest check-in says its Agent can install it (`openclaw_launchd_v1`), which takes an Agent from this release running as the signed-in user rather than root. Until then the assignment preview refuses with `OPENCLAW_LAUNCHD_CAPABILITY_UNCONFIRMED`, an OpenClaw channel deployment leaves the Mac out of its plan, and a job already queued for it waits. An OpenClaw version published before this release lists Linux only and stays that way, so a Mac needs a version published since. Removing OpenClaw from a Mac is described under [Remove an app AI-Intune installed](#remove-an-app-ai-intune-installed).

On a Windows PC, OpenClaw runs in the scheduled task `\clawctl\openclaw-gateway` that the Agent installer registers, on AI-Intune's Node runtime. The task starts `gateway.cmd` in the Agent's OpenClaw folder, and the Agent rewrites that launcher to switch releases, checks the gateway and rolls it back the way it does on Linux and macOS. The launcher starts the gateway again 5 seconds after it exits. The Hub sends a Windows PC an OpenClaw job only once two things agree: the device's latest check-in says its Agent can install it (`openclaw_scheduled_task_v1`, from an Agent of this release), and its latest measurement found the gateway task with the launcher the installer registered. An Agent installed by an older installer has no such task, so run `install-agent-windows.ps1` again on the device. Until then the assignment preview refuses with `OPENCLAW_SCHEDULED_TASK_UNCONFIRMED`, an OpenClaw channel deployment leaves the device out of its plan, and a job already queued for it waits. An OpenClaw version published before this release does not list Windows and stays that way, so a Windows PC needs a version published since. OpenClaw's own project does not support Windows Server; AI-Intune does not refuse it, and its CI tests run on Windows Server. Removing OpenClaw from a Windows PC is described under [Remove an app AI-Intune installed](#remove-an-app-ai-intune-installed). Hermes is Linux only for now.

For Hermes, fetch and publish `hermes-agent`, publish a profile that contains it, and assign it. OpenClaw and Hermes are mutually exclusive primary runtimes. Assigning one stops and disables the other, keeps the selection across reboots, and verifies the live service and the exact runtime identity. If verification fails, the Agent restores the previous runtime. [APP-CATALOG.md](APP-CATALOG.md) describes manifests, profiles, and the execution graph.

## Remove an app AI-Intune installed

A device page lists **Apps AI-Intune installed**: what the Agent last measured in the folders where AI-Intune installs apps. Each installed app has a **Review removing** button. The review lists every device in the scope and what removal would do there: remove AI-Intune's copy, record that it is already gone, or change nothing and say why (for example the device is monitor only, another assigned app needs it, or a job for it is still running). Nothing changes until you confirm with a reason.

Removal works on Linux for Claude Code, Codex, Grok, Antigravity, BAT Server, the Node runtime, OpenClaw and Hermes Agent, on macOS for Claude Code, Codex, Grok, Antigravity, the Node runtime and OpenClaw, and on Windows for Claude Code, Codex, Grok, Antigravity, the Node runtime and OpenClaw. For any other app on a Mac or a Windows PC, the review says which systems its removal works on and changes nothing there. It deletes only AI-Intune's own folder for the app, `~/.local/share/clawctl/<app>` (on Windows `%USERPROFILE%\.local\share\clawctl\<app>`; Hermes Agent is different; see below). On Windows, right before it deletes anything, the Agent lists the running programs and changes nothing while one of them was started from the app's folder; the job names it and its process ID, for example `grok.exe (process 4416) is running from AI-Intune's Grok folder, so Grok was not removed and nothing was deleted`. Close it and send the removal again. If the Agent cannot list the running programs, nothing is removed and the job says so. A program that only has a file in the folder open, or uses the folder as its working folder, is not found, and neither is one the Agent is not allowed to look at, such as another user's. Windows does not delete a file in use, so such a program can still stop the delete part way; the job then needs manual intervention and names the file it could not delete. Close the program, and once the Agent's next report reaches the Hub, review and send the removal again. A copy installed some other way is never touched: the review changes nothing on a device whose command on the path is that other copy. Sign-in state, tokens and settings stay. The install report shows **Removal requested** until the Agent reports the app gone, then **Removed**.

BAT Server is different in two ways. The Agent first stops and disables its user service, `clawctl-bat-server.service`, and only deletes the folder once systemd no longer has it; if the service does not stop, the folder stays and the job reports why. And the access token and data that AI-Intune made for BAT Server live in that folder, so they go with it. A `bat-server.service` of the user's own is a different unit and is never touched. Removing BAT Server needs an Agent that reports it can (`package_removal_bat_server_v1`); the review names an older Agent as too old.

The Node runtime is what OpenClaw runs on, so it stays while OpenClaw needs it: the review keeps it on a device where OpenClaw is assigned or where the last measurement found OpenClaw's gateway set up on AI-Intune's Node with OpenClaw there to run (the gateway running, or its OpenClaw folder present). Right before it deletes anything, the Agent also reads the user services in `~/.config/systemd/user`; if one still starts AI-Intune's Node, nothing is removed and the job names that service. The `openclaw-gateway.service` that the Agent installer writes on every Linux machine does not count while systemd says it is neither running nor enabled; AI-Intune's OpenClaw drop-in for it does count. A Node of the user's own is never touched. Removing the Node runtime needs an Agent that reports it can (`package_removal_node_runtime_v1`).

On a Mac, AI-Intune's OpenClaw runs on its Node runtime too, so the review also keeps the runtime while AI-Intune's OpenClaw LaunchAgent is there, even while launchd has not loaded it because nobody is signed in. On a Windows PC, AI-Intune's OpenClaw runs on its Node runtime too, so the review keeps the runtime while the last measurement found AI-Intune's gateway task with OpenClaw there to run (its `node.exe` running, or its OpenClaw folder present). The AI CLIs are programs of their own. What can still need it on either system is something set up by hand, so right before it deletes anything the Agent reads where such programs are started from, and keeps the Node runtime while one of them names its folder. On a Mac that is the launchd jobs in `~/Library/LaunchAgents`, `/Library/LaunchAgents` and `/Library/LaunchDaemons`. On Windows it is the Startup folders (the user's own and the one for all users), the `Run` and `RunOnce` values under `HKCU` and `HKLM`, and the scheduled tasks the user can see. A job, file, value or task counts when it names a path under `.local/share/clawctl/node-runtime/`, written with either slash, in any letter case, through `~` or `%USERPROFILE%`, or relative to a shortcut. The job then changes nothing and names it, for example `com.example.bot still starts from AI-Intune's Node runtime (/Users/ann/Library/LaunchAgents/com.example.bot.plist)`. A program that reaches the runtime only through a link of its own or its `PATH` is not found, and neither is a Windows service, a Mac login item added in System Settings, another user's Startup folder or a program started by hand, so move such a program first. If the Agent cannot list the scheduled tasks, nothing is removed and the job says so. A Mac or Windows Agent from before this release reports that it cannot remove the Node runtime, and the review names it as too old.

OpenClaw can be removed when it runs from the `openclaw-gateway.service` that the Agent installer wrote; AI-Intune knows that unit by its header line, `# AI-Intune managed OpenClaw unit v1`. The Agent stops and disables the unit, deletes AI-Intune's drop-in for it, reloads systemd, and then deletes AI-Intune's OpenClaw folder, including the earlier releases kept for rollback. If any systemd step fails, the folder stays and the job says which step. The installer's unit file stays, disabled, as it was before OpenClaw was installed. The user's OpenClaw data in `~/.openclaw` stays, and a Hermes Agent that installing OpenClaw stopped is not started again. When OpenClaw runs from a unit of the user's own, AI-Intune took over an install the user already had, and removing OpenClaw hands that unit back. The review names the user's own OpenClaw version and the Node it runs on, as the Agent last read them from the unit with AI-Intune's drop-in set aside, and says so when that version is older than AI-Intune's release or the two cannot be compared, because AI-Intune's release may have changed the data in `~/.openclaw`. The Agent deletes AI-Intune's drop-in, reloads systemd and checks that the unit now starts the user's own OpenClaw. If the unit was running, the Agent restarts it and waits up to 90 seconds for the user's OpenClaw to answer on the port its start command names, and only then deletes AI-Intune's OpenClaw folder. If any of that fails, the Agent puts its drop-in back as it was, restarts AI-Intune's release if the unit was running, keeps the folder and says what happened. A unit that was stopped stays stopped. The review changes nothing when the Agent could not read how the unit starts OpenClaw without the drop-in, for example a start command that uses a variable or AI-Intune's own Node, and says how to hand it back by hand; the Agent also turns down a running unit whose start command names no `--port`, because it could not check that the user's OpenClaw answers. Handing OpenClaw back needs an Agent that reports it can (`package_removal_openclaw_handback_v1`). An `openclaw` command of the user's own on the path does not stop the removal; it is not AI-Intune's copy and stays. Removing OpenClaw needs an Agent that reports it can (`package_removal_openclaw_v1`). Once OpenClaw is gone and its gateway no longer runs, the Node runtime can be removed too.

On a Mac, AI-Intune's OpenClaw runs from its own LaunchAgent `ai.openclaw.gateway`, the plist in `~/Library/LaunchAgents` that carries AI-Intune's mark, and the review says the LaunchAgent goes too. The Agent boots the job out of the signed-in user's `gui/<uid>` domain, waits up to a minute for the gateway to exit, deletes the plist and then deletes AI-Intune's OpenClaw folder, including the earlier releases kept for rollback. If launchd will not let the job go, nothing is deleted and the job reads **Rejected**; if the gateway left launchd but did not exit, or the plist could not be deleted, the folder stays and the job says so. AI-Intune never takes over a LaunchAgent it did not write, so one of the user's own with the same label stays loaded and its file stays; the removal is turned down only when that LaunchAgent starts something in AI-Intune's OpenClaw folder, which deleting the folder would break, and the job names the LaunchAgent. The user's OpenClaw data in `~/.openclaw` and the gateway's log stay. A Mac has nothing to hand back. Removing OpenClaw from a Mac needs a Mac Agent from this release (`package_removal_openclaw_v1`); the review names an older one as too old. Once the LaunchAgent is gone, the Node runtime can be removed too.

On a Windows PC, AI-Intune's OpenClaw runs in the scheduled task `\clawctl\openclaw-gateway` that the Agent installer registered, and the review says the task is disabled. Right after the check for programs running from the folder, the Agent ends the task and every `node.exe` still running OpenClaw's gateway from AI-Intune's OpenClaw folder (ending the task alone leaves that `node.exe` running), waits up to a minute for them to exit, and disables the task. It then deletes AI-Intune's OpenClaw folder, including `gateway.cmd` and the earlier releases kept for rollback. The task itself stays, disabled, as the installer left it, because the Agent's account may end, start, enable and disable it but not delete it or change what it runs; installing OpenClaw again writes `gateway.cmd` and enables it. The user's OpenClaw data in `%USERPROFILE%\.openclaw` stays. If the task no longer runs the `gateway.cmd` the installer registered, it is not AI-Intune's to stop: nothing changes, the job reads **Rejected**, and running `install-agent-windows.ps1` again puts the task back. The removal is also turned down, with nothing changed, when the Agent cannot ask Task Scheduler about the task or list the `node.exe` processes, or when the task will not disable and nothing was running. If the gateway does not stop within the minute, or the task will not disable after the gateway was stopped, the folder stays and the job reads **Needs manual intervention**. Another `node.exe`, such as one started by hand, is not touched. Removing OpenClaw from a Windows PC needs a Windows Agent from this release (`package_removal_openclaw_v1`); the review names an older one as too old. Once OpenClaw's folder is gone, the Node runtime can be removed too.

Hermes Agent keeps the data the user set up in it (its configuration, keys and memory) in `~/.local/share/clawctl/hermes/data`, and removing Hermes keeps that folder. What goes is what AI-Intune made for it: the Agent stops and disables `clawctl-hermes.service`, removes a leftover `clawctl-hermes` container, deletes the one image that `~/.config/clawctl/hermes.env` names from the user's rootless Podman, deletes staging folders an interrupted install left, and deletes `hermes.env` last. Before it changes anything, it checks that `hermes.env` is exactly the file the Hermes job writes and asks systemd and Podman about the unit and the image; if any of that fails, nothing changes and the job says why. If a later step fails, `hermes.env` stays, so a second removal can finish. The unit file stays, disabled; without `hermes.env` it cannot start. Images the user pulled, OpenClaw and its unit are not touched, and an OpenClaw that installing Hermes stopped is not started again. The Hub counts Hermes as removed when the Agent's next measurement no longer finds `hermes.env`. Removing Hermes Agent needs an Agent that reports it can (`package_removal_hermes_v1`).

When a removal stops before the Agent deleted anything or changed a service, the job reads **Rejected**: the device still has the app as it was, and the job says why. That covers a folder AI-Intune did not make, a service that would not stop, and an OpenClaw hand-back that the Agent fully put back. When it stops part way, for example after a service was stopped or part of a folder was deleted, the job reads **Needs manual intervention** and says how far it got. Either way the review offers the removal again once the job is over, and once the cause is fixed, removing the app again finishes what the first one started.

From the CLI, preview first and then confirm:

```bash
clawctl-hub catalog remove claude-code --machine MACHINE_ID --preview
clawctl-hub catalog remove claude-code --machine MACHINE_ID --reason "moving to another tool"
```

`--channel NAME` removes the app from every device in a channel. Removal needs an admin and is not available to service tokens.

## Review updates before a deployment

**Updates** shows each deployment channel, canary and stable, with its machines, its latest deployment, and what deploying each fetched artifact would reach: how many machines, conflicts, missing packages, machines with an unknown Node runtime, batches, and anything that blocks it. It only reads. You start the deployment from **Deployments**.

```bash
clawctl-hub updates
clawctl-hub updates --channel canary --status available_unverified
clawctl-hub updates --json
```

## Publish and assign Agent settings

Open **Devices → Configuration** to see the settings each Agent should run beside the settings it reported running. Publish a policy and assign it to a machine or a channel. For a machine, the console takes its machine ID or the exact name of one active device; a name that several active devices share needs the machine ID from the device page. The CLI and API take the machine ID. The Hub hands the resolved values to the Agent on its next check-in. Machine assignments win over channel assignments, and channel assignments win over the Hub defaults. A channel assignment reaches every machine in that channel at its next check-in. It is not held back for Canary or split into batches the way a deployment is, so assign a new policy to `canary` first and to `stable` once the canary machines show it applied.

A machine counts as applied only when it reports the exact digest the Hub resolved for it. Every other state, such as never reported, unknown, waiting for the next check-in, or running other settings, is shown as its own state and never as applied.

```bash
clawctl-hub settings list
clawctl-hub settings publish --policy tighter-checkin \
	--checkin 90s --observation 5m --preview
clawctl-hub settings publish --policy tighter-checkin \
	--checkin 90s --observation 5m --reason 'shorten fleet check-in'
clawctl-hub settings assign --scope channel --scope-id canary \
	--policy tighter-checkin --revision 1 --reason 'canary first'
```

Publishing the same values again keeps the current revision. Check-in intervals accept 30s to 1h, and observation intervals accept 1m to 24h. An observation interval cannot be shorter than its check-in interval.

The Hub judges each machine by the longer of each interval it answered the machine's latest check-in with and the same interval in the settings that check-in reported, so a machine that has not picked up new settings yet is never judged by the faster one. A faster assignment counts from the machine's next check-in. The machine is unreachable when its check-in interval and a grace period run out: 90 seconds at the default 2 minutes, more for longer intervals so the agent's ±20% jitter is covered, for example 186 seconds at 10 minutes. Its state data is stale after twice its observation interval, never less than 20 minutes. A limit that runs out after the Hub was last alive counts again from the Hub's restart.

## Judge the fleet against a compliance policy

Open **Devices → Compliance** to see each machine's verdict beside the rule results it follows from. Publish a rule set and assign it to a machine or a channel. For a machine, the console takes its machine ID or the exact name of one active device; a name that several active devices share needs the machine ID from the device page. The CLI and API take the machine ID. The Hub judges every machine against it on every read. Machine assignments win over channel assignments. A machine with no assignment reads as unevaluated, not compliant. A channel assignment counts for every machine in that channel from the next read, with no Canary wait or batches, so try a rule set that uses `--block-jobs-after` on `canary` first.

The six rules cover the age of the last check-in, Agent version, applied settings, free disk space, whether the Agent accepts jobs, and software assignments. Each rule passes, fails, or is unmeasured. A failure makes the device noncompliant. With no failures, a missing measurement keeps the device out of the compliant count.

Select **Software assignment** or use `--software-assignment` with no value. Open **Reports → Installation status** to check individual items. The highest revision for each resource wins across device and channel assignments, with the device winning a tie.

- An item passes when its version matches, when it is present and the assignment specifies no version, or when the Agent confirms removal of the managed copy.
- A missing item, a version difference in either direction, versions that cannot be compared, or a pending removal fails the rule.
- If nothing fails, the rule is unmeasured when a required version or report is missing or no software is assigned. A device that has never checked in keeps that verdict.

Software differences affect the board and device verdicts. They never withhold jobs or count toward a grace period.

The Hub computes verdicts when you read them and never stores them. A machine can move from compliant to noncompliant with no new check-in, because the Hub measures check-in age against its own clock at the moment of the read.

Use `--block-jobs-after` with at least one rule other than software assignment. When an enforceable rule fails, the Hub checks the device's check-ins during the grace period. A check-in with no failing enforceable rule resets the clock. Once continuous failure reaches the limit, the device receives no new jobs and is excluded from new deployments. Jobs resume automatically when no enforceable rule fails. The board shows which devices are in grace, their deadlines and how many are blocked. Job previews list the policy and the failed rules responsible for the hold.

```bash
clawctl-hub compliance list
clawctl-hub compliance publish --policy fleet-floor \
	--checkin-max-age 15m --settings-applied --software-assignment --preview
clawctl-hub compliance publish --policy fleet-floor \
	--checkin-max-age 15m --settings-applied --software-assignment \
	--block-jobs-after 1h --reason 'fleet floor'
clawctl-hub compliance assign --scope channel --scope-id canary \
	--policy fleet-floor --revision 1 --reason 'canary first'
```

The same rules in any order are the same rule set and keep the current revision. Check-in age accepts 60s to 168h in whole seconds. Free-disk floors accept 1 to 99 percent. A version rule compares the Agent's reported version with the exact string you published. `--block-jobs-after` accepts 0 to 24h in whole seconds, where 0 blocks as soon as an enforceable rule fails. Changing it publishes a new revision.

## Read a device's status

“No check-in since 15:04 UTC; unreachable since 15:07 UTC” shows when the Hub last heard from the device and when the next check-in's grace period ended. The deadline includes the device's check-in interval and a grace period: 90 seconds at the default interval, more for longer intervals. Until the device reports the settings the Hub answered it with, its check-in interval is the longer of the answered one and the one it last reported. When the Hub itself was down, a device whose deadline ran out after the Hub stopped gets its interval and grace again from the moment the Hub listened again, so a Hub restart alone, or several quick ones, does not mark devices unreachable. The reason shows minutes. For the exact deadline, open **Check-ins** on the device page and read **Marked unreachable at**.

The Hub can record the change later, for example after a restart. When the daily report groups devices, it shows their last known check-ins separately from when the Hub marked them unreachable. If only some came back, it names both sets. Check each device still unreachable even if the Hub restarted.

“Only 10% of disk free” means the Agent can use that share of total capacity. Filesystems can reserve blocks, so subtracting the **Use%** value in `df` from 100 can give a different answer. Compare the amount with **Avail** on the same filesystem, using the same binary units (MiB or GiB).

“The agent restarted 6 times in an hour; restart cause unknown” means the Hub saw repeated starts without a systemd measurement for `clawctl-agent.service`. The device stays Degraded. The Hub reports a crash loop only when systemd restarted the Agent. For example, “The agent restarted 6 times in an hour; crash-loop (systemd restarted it once)” means the Hub saw six distinct start times in the past hour and systemd reported one automatic restart. A measured zero gives a manual restart advisory.

## Review Attention

Open **Troubleshooting + support → Attention**. If there are no active devices, select **Enroll devices** to register one.

On the dashboard, **Needs action** counts open items without a current decision. **Devices with problems** counts active devices that are degraded, unreachable, waiting for their first check-in or in conflict. One device can have several open items. On the dashboard or device list, **Review findings and next steps** opens the device’s Attention queue whenever it has an item needing action, even while it is Online.

**Status summary** on the dashboard and device list names the first device that has a finding without a current decision. It names the finding the device's **Current assessment** names; once that finding has a decision, it names the device's most severe finding without one. Among equally severe findings, the assessment names the first the Hub checks: Agent, reboot, observation and disk checks come before workload, sign-in and memory checks. When every finding on the devices that need attention is acknowledged or deferred, it gives the number of those devices instead. Under **All current findings**, a finding with a current decision shows the decision and its end time, for example **Acknowledged until 2026-01-02 13:00 UTC**.

The dashboard, Attention and the `findings list` footer show how many findings are being confirmed. The first finding joins **Needs action** if it is still present at the next check after five minutes. The notice shows the 30-second window in UTC, including seconds, for example **12:05:46 UTC** to **12:06:16 UTC**. Findings covered by a current decision are excluded.

Use an exact device ID or display name in `/attention?machine=…`. A shared name includes every matching registration, including retired devices. The heading shows the scope. When two devices on the page share a name, compare the first eight characters of their IDs beside the name in the queue, preview, confirmation results and receipts. Select the device name in the queue to see its evidence. Select **View whole fleet** to remove the filter. Other queue counts always cover the fleet.

When registrations on the same page share a name, the dashboard, Checks (including the Target menu) and the enrollment report show the first eight characters of each device ID beside the name, even across sections. The device list uses the same labels in findings and tool version headings. The software inventory and the text output of `clawctl-hub report software` also distinguish shared names, for example `Fir · abcd1234`.

When active devices share a display name, the daily report adds the first eight characters of each machine ID to the name, as in `Delta · a1b2c3d4`. This applies across all sections, even when only one of those devices appears in a section.

A non-advisory health finding opens an item after five continuous minutes. The first-seen time includes those five minutes. A change in severity or disappearance also needs five minutes. While a device is unreachable, has never reported or has an identity conflict, only those three state conditions can open or clear. Other items wait for fresh evidence. Retirement closes the device’s open items and ends its decisions immediately. After restoration, a persistent finding opens a new item after the usual five minutes. The last section lists items cleared or retired in the past 14 days.

The Hub keeps all three five-minute timers across restarts. A device's saved timers wait while it has an identity conflict. They also wait for its next check-in while its last check-in is older than its interval and grace, even when a Hub stop keeps the device reachable. A matching finding then uses the original start time, even if five minutes have already passed. The Hub evaluates reachability and identity conflicts immediately.

An absent finding stays in its queue and count during the five-minute clearing period. Attention shows when the Hub first observed the absence and the earliest clearance time once both are known. The Hub checks every 30 seconds. If a device stops reporting, **Last check-in received** shows the same time as the device page. An identity conflict pauses evaluation of other findings until the conflict is resolved.

For cleared items, `resolved_at` is the first observed absence and `changed_at` is when the item left the queue. When the clearance time is unknown, the console shows only the first absence. For retired items, both times record retirement.

An open item shows the device’s latest sync unless it ended before the Hub first saw the finding.

1. Both **Needs action** and **Acknowledged or deferred** show available actions and the latest device sync. Resolved rows show neither. If **Next steps unavailable** appears, select it to open the device page. Follow an action under the finding to open the device’s **Actions** section. Only actions available to you on that device appear. While clearing, the only possible action is **Device sync**. Check **Latest device sync** for its request time or its outcome and finish time. Select the job state for details. A successful sync alone does not clear an item.
2. For a known issue, select up to 200 items. Administrators can **Acknowledge** for up to seven days or **Defer** for up to 30 days. Choose a duration, enter a reason of 1 to 200 characters, and preview the devices and deadline. The console trims surrounding whitespace before preview and confirmation. To replace a decision, select items under **Acknowledged or deferred** and choose **Preview new decision**. Compare the current decision, operator and reason with the proposed decision before confirming.
3. Both decisions pause reminders. Device health and fleet health counts stay unchanged. The daily report header and the **Acknowledged or deferred** names line include every device with at least one open item and active decisions on all its open items. If the Hub is still confirming a new finding on one of those devices, the device also gets its own line. The header keeps the full count even when the names line falls outside the first five lines. A device’s count of acknowledged or deferred items includes those still clearing. The device's status line names the same finding as **Status summary**, and every other undecided finding of a reporting device gets its own `name — finding` line. One `Sign in again on …` line names the devices the dashboard asks you to sign in on. If none is currently present, the status line gives the count of acknowledged or deferred findings, then names the strongest remaining undecided open item after a semicolon, with its evidence state and any others counted. A clearing item shows the UTC time it clears, as **Attention** does, for example `sample-host-1 identity conflict → degraded (1 acknowledged or deferred); Device identity conflict — absent now, clears after 00:50 UTC if it stays absent`. Reminders resume at the deadline or sooner if the item's severity increases. A decision survives the same finding clearing and returning before its deadline. Use **Reopen** to end it early.

Only the operator who applied a decision can see its receipt. While the decision and deadline still match every item, the receipt shows the effect and the device and finding or batch size. Revisit the receipt after a decision changes, expires or is reopened, an item clears or a device retires. Each changed item shows the original action and time, its current state and **Open in the queue**. A reopening receipt also updates if the item leaves **Needs action**.

Switching languages on a result or refusal page follows its back link. An Attention preview or refusal returns to the filtered queue when the filter is valid. An invalid filter returns to the whole fleet. On a saved receipt the switch keeps the receipt and device filter.

If a preview names unavailable items, check the current list and select only open items on active devices. To reopen items, use **Acknowledged or deferred**. Items under **Needs action** already receive reminders.

If confirmation fails because an item, decision, reason or deadline changed, check the current state of each selected item. Select **Preview again** to reuse the reason and duration for the items still eligible. Review the new deadline before confirming.

List items with `clawctl-hub findings list --status needs-action`. The list uses the English finding name and subject from Attention. A line below the finding shows when it went absent and when it can clear, when the device last reported, or why evaluation stopped. Times are in UTC. For example, a clearing item can show `Absent since 2026-01-02 12:00 UTC. Clears after 2026-01-02 12:05 UTC if it stays absent.`

**Last contact** is the last check-in receipt. For open items, the **Device sync** line and `sync_job` in `--json` show the device’s latest sync unless it ended before the Hub first saw the finding. Each row includes a command or console path for each available action. Use `--status quiet` to read existing decisions. Use `--machine ID|NAME` to filter by device ID or exact name. A shared name includes every device with that name. Add `--code disk.space` to narrow the list by finding code. For the next page, keep the same filters and supply the printed `--cursor`. If the Hub refuses the cursor, omit it to start again or use the value printed by the previous page.

Every row in the text list shows the first eight characters of the device ID beside the name, for example `Dune · a1b2c3d4`. This includes single-item pages. Previews and receipts show the full ID for names shared by multiple devices in that output, for example `Dune (machine sample-device-a)`. Use the full ID from `--json` or `machines list` to filter by one registration.

For an open `config.ai-file-drifted` or `config.ai-file-takeover` finding, an administrator can select **Review restore** or **Review takeover** in Attention to go to **AI policy** → **Managed files** on the device page. When the preview is available to you, `findings list` prints `clawctl-hub ai-policy restore --machine ID --file FILE_ID` after the device actions. The JSON item then includes `ai_file_restore` alongside `action_kinds`. Its string value is `restore`, `takeover` or `recreate`. A refused preview leaves other available actions in place.

If the Hub cannot read a device’s actions, `findings list` prints `Next steps unavailable.` for its open items. In `--json`, those items have `"actions_unavailable": true` and an empty `action_kinds` list. A read error for a file preview affects only that item.

Use `--status resolved` to see the outcome, first observed absence for cleared items and when each item left the queue. In `--json`, `last_contact_at` is the Hub’s last check-in receipt when known. Resolved items omit `last_contact_at` and `device_state`, keep the decision as it stood at closure and the device sync requested before closure with its final state, and use the current device name.

The machine filter matches an exact ID or every registration with that exact name, including retired devices. An unknown device returns HTTP 404 `MACHINE_NOT_FOUND` and the command exits with an error. Run `clawctl-hub machines list` to check the ID. A known device with no matching items returns an empty list.

1. Preview the decision and check the items, any decisions being replaced, and the deadline.

   ```sh
   clawctl-hub findings acknowledge --item 1,2 --until 8h --reason 'Scheduled inspection' --preview
   ```

   Use `defer` for a longer delay. Durations start at one hour. A future RFC 3339 deadline can be closer than an hour. To resume reminders early, run `clawctl-hub findings reopen --item 1 --reason 'Check again' --preview`.
2. Run the complete `--confirm` command printed by the preview. It carries the absolute deadline (except for reopen), `--preview-digest` and `--idempotency-key`. If the response is lost, repeat that exact command. A replay shows when the decision was already recorded. Both the preview and the receipt label the previous decision with `replaces:` for acknowledgement or deferral and `ends:` for reopening.
3. Run `clawctl-hub findings list --status quiet` to check an acknowledgement or deferral. After reopening, check `--status needs-action`. If a selected item or decision changed after preview, the confirmation command exits with an error and shows the current state of each selection. Review the list and preview only the eligible items.

   ```text
   Nothing changed. These items changed since the preview:
   ID  DEVICE  FINDING             CURRENT STATE
   8   Dune    Device unreachable  Device retired
   Run clawctl-hub findings list, then preview again.
   ```

A refused preview names the affected IDs and gives the command for the relevant list. For example, an acknowledgement of a missing item and a request to reopen an item that needs action give these messages, respectively.

```text
Nothing changed. Item 999999 is unavailable. Run clawctl-hub findings list to see current items.
Nothing changed. Only acknowledged or deferred items can be reopened. Item 2 needs action. Run clawctl-hub findings list --status quiet.
```

For scripts, `--preview --json` prints a receipt with `preview_digest`, `idempotency_key` and, for acknowledge or defer, `until`. Pass those values to the corresponding flags with the same items, action and reason.

In API and CLI JSON previews, each item’s `current_decision` and `active_until` show the decision and deadline in effect now. In applied receipts they show the state after the request. Both fields are absent when no decision is active, including after reopening. Only an applied receipt includes `replaced_decision`, and only when the request ended an active decision.

The operator API lists items at `GET /v1/operator/findings`. Both the API and CLI JSON return `counts` for the selected machine and code across all statuses and pages, plus `fleet_counts` for the whole fleet. Both include `confirming`. When it is positive, `confirming_at` gives the earliest five-minute deadline. POST `item_ids`, `decision` (`acknowledged` or `deferred`), `reason` and either `for_seconds` or `until` to `/v1/operator/findings/decision-preview`. Durations start at the Hub clock and range from one hour to seven days for acknowledgement or 30 days for deferral. A future RFC 3339 deadline can be closer than an hour. The Hub truncates fractions to seconds. POST the same targets, decision and reason with the returned `until` and `preview_digest` to `/v1/operator/findings/decisions`. Omit `for_seconds` on apply. For reopening, POST IDs and reason to `/v1/operator/findings/reopen-preview`, then add the digest for `/v1/operator/findings/reopens`. Use an `Idempotency-Key` on each apply and reuse it for retries of the same request.

For HTTP 400 `FINDING_NOT_OPEN` or `FINDING_NOT_QUIET` and HTTP 412 `PRECONDITION_FAILED`, read [the current states in the API error](API-SURFACE.md#attention) in request order before previewing again.

### Request a fresh report or diagnostics

Run the `job create --preview` command shown by `clawctl-hub findings list`. For `clawctl-hub job create`, use `--machine <machine-id>` with the ID from `clawctl-hub machines list`. With `--db`, you can also supply a unique display name.

```sh
clawctl-hub job create --kind device-sync --machine sample-id --preview
clawctl-hub job create --kind collect-diagnostics --machine sample-id --preview
```

Device sync requests a fresh, full report. Diagnostics requests a small, redacted bundle of the agent version, disk space, job progress and recent log lines. Neither changes device settings.

1. Check the effect, device name, ID and timeout. Both jobs default to 60 seconds. To change the timeout, add `--timeout SECONDS` to the preview. If the job is blocked, follow each next step and preview again. If the device is past its check-in deadline, the preview says when it last checked in: the job starts when the device next asks the Hub for work, and its timeout counts from that start. If a compliance policy is withholding jobs from the device, the preview names the policy and each failing rule responsible for the hold. The job waits until the hold ends.
2. Under **To create exactly this job, run**, replace `REASON` with a quoted reason such as `'Investigate missed reports'`. Run the whole command. It includes the quoted device name, any nondefault timeout and your explicit `--hub-url` or `--db` selection.
3. Keep `--preview-digest` and `--idempotency-key` together. The digest ties the request to the device you reviewed. A rename, a retire or restore, or a job opened on that device means you preview again; a routine check-in or a job on another device does not. If you lost the response, repeat the exact command with the same reason and key to get the same job.

Omitting both flags makes the CLI preview the current state again, create the job, and print the command that repeats that request safely. For scripts, `--preview --json` returns the protocol fields, including `preview_digest`. Supply your own unique key with that digest and reuse it only for the same request.

## Act on one machine

Run `clawctl-hub machines show <name-or-id>` (also `machine show`) to see device details. Supply an exact display name or a device ID, for example `clawctl-hub machines show sample-host-1`. The same lookup rules apply to every `clawctl-hub machine` command with `--machine`. IDs take precedence. Over HTTP, use up to 256 UTF-8 bytes with no surrounding whitespace, control characters or formatting characters. For a longer name, find the ID with `clawctl-hub machines list`. Looking up a name over HTTP requires `view`. If the name is shared, the command lists the matching IDs, including retired registrations. Replace the name where it appeared, as in `machines show <id>` or `machine timeline --machine <id>`. If there is no match, run `clawctl-hub machines list`.

To assign a local account, run `clawctl-hub machine assigned-user --machine ID --user local:<UUID> --confirm-name NAME` with the account’s lowercase UUIDv4 and the exact device name. For a Tailnet user, supply the numeric user ID. To clear the assignment, use `--user none`. The command prints the saved login or `unassigned` and the assignment revision. Check the current assignment with `clawctl-hub machines show ID`.

The machine page, `clawctl-hub machine actions`, and `GET /v1/operator/machines/{id}/actions` all read the same catalogue.

- The table shows each listed action’s effect and current availability. Refresh the page after a device check-in or a job finishes.
- Select an available action in the table or follow a next step from **Attention** to open its form under **Actions**. This also works on monitor-only devices.
- A blocked action has no form. Its row shows the current state and the next step, if one is available.
- **Revoke enrollment ticket** is available while the ticket is unused and valid. After expiry, the row shows `enrollment_token_expired` in JSON and the device page hides the form. For a device that has never checked in, **Attention** and `findings list` then offer admins only **Retire**. A new enrollment ticket creates a new registration.
- To change the deployment channel, the device must be active, have reported an observation and have no unfinished jobs.
- Retire and restore are two directions of one action. Only the direction that changes something is listed.
- The catalogue lists only actions that the operator's capabilities cover. A view-only operator sees no action section.

To review a conflict, run `clawctl-hub machine identity --machine 'Lab laptop' --preview`.
If the preview or confirmation says `Lab laptop has no identity conflict. Nothing changed.`, no identity needs to be accepted.
For a conflict, [verify which identity to keep](operator-playbook.md#resolve-an-identity-conflict).
After acceptance, the device timeline, its CSV export and the audit log show the first and last UTC report times and count for each identity, with the kept identity marked. Use `clawctl-hub machine timeline --machine <id>` or `clawctl-hub audit list --action identity-accept` to review decisions.

To retire a device, run `clawctl-hub machine lifecycle --machine sample-host-1 --set retired --preview`. The preview states each effect in one sentence and ends with the command that applies it:

```text
Device sample-host-1 (<id>)
It leaves the device total.
Its agent can no longer sign in.
Its history is kept.
Apply: clawctl-hub machine lifecycle --machine '<id>' --set retired --reason REASON --confirm-name 'sample-host-1'
```

When the device has open Attention items, the retire preview in the console and the CLI adds a line such as `Closes 3 Attention items (2 needing action, 1 acknowledged or deferred).` The restore preview adds `Current findings return as new Attention items after five minutes.`

When the device has **Sync device data**, **Collect diagnostics** or diagnostic jobs that it has not started, the retire preview adds a line such as `Withdraws 2 queued jobs that have not started.` and the retirement ends those jobs as rejected. Any other unfinished job keeps **Retire** unavailable until it ends. If the device starts one of those jobs before you apply, the apply is refused and you preview again.

Replace `REASON` with a quoted reason and run the `Apply:` command. It prints `Retired sample-host-1 (<id>).` To restore the device, preview with `--set active`; its apply prints `Restored sample-host-1 (<id>).` A device already in the chosen state prints `No change: sample-host-1 is already retired.` or `No change: sample-host-1 is already in service.` If the Hub's answer does not arrive, or the Hub answers with a server error (HTTP 5xx) other than busy, run the `Retry:` command printed with the error. A refusal prints `Retire refused. Nothing changed.` with the reason. It prints the outcome of the original request. If the device has changed since, it says so, for example `This request retired sample-host-1 (<id>) earlier; it is in service now.`, followed by a `Retire again:` or `Restore again:` command that names the device by ID and confirms the name it has now.

## Review Tailnet inventory

This section applies to Hubs that use Tailscale. Open **Endpoint security** to compare the peers Tailscale observes with the managed roster. Ignore rules target the stable node ID, need a reason and an expiry, and are reviewed before you confirm them.

```bash
clawctl-hub tailnet
clawctl-hub tailnet ignore --peer-id node-id --reason 'personal device' --preview
clawctl-hub tailnet ignore --peer-id node-id --reason 'personal device' \
	--confirm-hostname laptop --days 30
```

If the Tailnet source is unavailable, reads exit non-zero but still print the locally stored active ignore rules, so you can still remove existing exceptions.

## Run retention maintenance

Open **Tenant administration → Maintenance** to inspect the active retention policy and its latest completed run. An admin can preview the exact deleted and retained counts and the protected newest evidence, then type the displayed `DELETE N ROWS` confirmation.

```bash
clawctl-hub prune
clawctl-hub prune --apply --reason 'scheduled retention maintenance' \
	--confirm 'DELETE 42 ROWS'
```

Use the exact row count that the preceding preview printed. `42` is an example. The preview is read-only. Apply commits the deletions, the retention ledger, the idempotency receipt, and the audit evidence in one transaction.

## Correct a certificate monitor form

If **Tenant administration → Certificates** shows **Certificate monitor not saved**, follow the link back to **Certificates**.
Use an administrator account to make changes. Reload the form for an unknown field or action. Enter warning days as whole numbers, such as `30 14 7`.

## Run a backup restore drill

The Hub selects the newest `clawctl-*.sqlite` file by modification time in the
`backups` directory next to its database. `ops/upgrade-hub.sh` writes a backup
there before an upgrade. If no backup is available, place a readable standalone
backup there and reopen **Maintenance**.

Open **Tenant administration → Maintenance** to preview the newest standalone backup. Review its pinned identity and SHA-256, type the displayed `VERIFY filename` confirmation, and follow the background operation to completion.

```bash
clawctl-hub restore-drill preview
clawctl-hub restore-drill run --reason 'quarterly recovery verification' \
	--confirm 'VERIFY clawctl-YYYYMMDDTHHMMSSZ-before-revision.sqlite'
clawctl-hub restore-drill list
clawctl-hub restore-drill show OPERATION_ID
```

The worker copies the pinned backup into a private temporary file, validates it with the production schema, and compares the restored registry evidence with the live control plane. It writes a completion stamp only after success. The drill never replaces the live database or changes the backup. For the Fly and Litestream drill, see [runbooks/RESTORE-DRILL.md](runbooks/RESTORE-DRILL.md).

## Review jobs and reports

- **Agents** shows desired-state jobs, leases, event history, and verification evidence.
- **Reports** lists every report this Hub produces before you open one: what it answers, how far back it can see under the current retention policy, and whether it can be exported whole.
- **Reports → Enrollment** shows which machines on the register have turned up. Each row states when someone declared the machine, whether its ticket is waiting or expired unused, whether the machine ever reported, how long it has been waited for, and what to do next. Only retirement excludes a device from the total.
  The dashboard, device list and device header show **Waiting to enroll** while a ticket is usable.
  For **Ticket expired unused** or **No usable ticket**, retire that registration. To enroll the device,
  issue a new ticket, which creates a new registration. Restore management only to reuse an existing
  valid credential or unexpired ticket.
- **Reports → Software inventory** shows what is installed across the fleet, at which versions, and where it is missing. Every machine gets a cell for every tool. The summary counts tools with no reported version separately, including installed tools whose versions could not be read. If no tool has a version, the summary says “none with a reported version”. "Never reported" sends you to that machine's Agent, and "not on this machine" sends you to install the tool. "Newest" means the newest version seen in this fleet, because the Hub has no upstream version source. The dashboard says “No tool versions reported yet.” until at least one version appears in the table. When a tool has more than one version, the dashboard, the inventory's table of tools with version differences and the device page's CLI tools row name the devices behind the newest version; each name links to that device's CLI tools.
- **Reports → Installation status** shows what the Hub told each machine to install beside what it sees there. The assigned value is the highest-revision intent across the machine's own scope and its channel's scope, which is the rule the Agent applies. The report shows which version is newer. The software assignment rule counts either direction as a difference. "Never assigned" is its own state.
- **Reports → Update status** shows, for each device, the OpenClaw version its ring asks for, the one it last reported running, where the newest OpenClaw deployment stands for it, and what holds it back: no ring, monitor only, a compliance action, a paused ring, a deployment that paused before its batch, or a plan that left it out. Held devices come first, and **Held back only** and the ring links narrow the list. A device already running the version it was asked for is not held by the deployment.
- **Reports → Error records** appears when error ingest is on. Choose 24 hours, 7 days or 30 days of Hub receipts. Filter by device ID or component, then open a fingerprint to read its messages and context. **Not stored** shows totals across all components and the latest affected UTC hour for each device. A device page links its 24-hour count to the filtered report. See [Error records](ERROR_API.md#operator-reads) for paging and JSON output.
- **Reports → Ticket usage** shows data received by the Hub. Choose 7, 14 or 30 days, or open a link such as `/reports/tickets?days=2`. The picker, **Apply** and **Export** keep any requested period from 1 to 30 days. You can also filter by provider.
- On a machine, open **AI policy** to [restore, take over or re-create a file](AI-POLICY.md#restore-take-over-or-re-create-a-file). An Admin reviews the changes and types the machine ID to approve the job. Select the latest result beside the file to open its job.
- **Reports > AI usage** shows Claude Code tokens and sessions, OpenClaw runs, failures and measured tokens, and the combined total for each active machine. Choose **Today** or a period of up to 30 calendar days in the usage day zone. Select a machine for seven days of daily counts and the collection state. **Partial** means an expected source has no data or a run has an unknown token count. **Export CSV** downloads the displayed period. See [Usage report](AI-POLICY.md#usage-report).
- **Tenant administration > Usage alerts** shows the day zone and the rules behind each machine's daily budget, 15-minute rate and OpenClaw stall lights. Run `clawctl-hub usage-alerts` to read them. As Admin, try `clawctl-hub usage-alerts --daily-budget 500000 --preview`. To apply, replace `--preview` with `--reason 'Daily allowance' --confirm 'USAGE ALERTS'`. See [Usage lights](AI-POLICY.md#usage-lights).
- A machine's page has an **Independent verification** section after its jobs. It lists each of those jobs that a verifier in another failure domain reported on or was assigned to, with what the verifier reported and each assignment's state. `clawctl-hub job evidence JOB_ID` prints the same for one job.
- A machine's **Event timeline** lists registry changes, health verdicts, jobs, and operator actions for that machine, newest first. Choose **Last day**, **Last 7 days** (default) or **Last 30 days**. A link with another valid period, such as `?days=2`, selects **Last 2 days** for **Apply** and **Export**. The one-day total starts with **Last day:**.
  Each source shows its row count and whether it covers the period. For incomplete operator actions, select **Read every operator action for this period in Audit** and page through the results. `clawctl-hub machine timeline` prints the matching `clawctl-hub audit list --machine … --from … --to … --denials all` command instead. For other incomplete sources, choose a shorter period. At **Last day**, check the count of recent state changes or events from the newest jobs.
  The browser and CLI timeline CSV files end with one `incomplete` row per affected source. **What happened** gives the same guidance in English. For operator actions, **Evidence** contains the Audit path for this device and period. These notices do not count toward the event total.
- **Reports → Daily report** previews the report for the last 1, 3, 7, or 30 days without sending it. With no destination, Reports shows delivery is off. Set `CLAWCTL_NOTIFY_ENV` or `CLAWCTL_NOTIFY_CMD` and restart the Hub to enable delivery. The daily report goes out every day at the time set by `--report-at`, Hub time, and covers the time since the last report that went out. If the Hub starts after that time and today's report has not gone out, it sends the report about a minute after it starts. `clawctl-hub report` prints the same text in a terminal.
  **Scheduled checks** keeps device names up to 256 UTF-8 bytes in full, both on individual check results and on the list of devices outside all enabled schedules.

```bash
clawctl-hub job list
clawctl-hub job evidence JOB_ID
clawctl-hub report list
clawctl-hub report usage --days 1
clawctl-hub report usage --machine MACHINE_ID --days 7 --csv
clawctl-hub report enrollment --csv
clawctl-hub report software --csv
clawctl-hub report install --csv
clawctl-hub report updates --held
clawctl-hub report errors top --since 7d
clawctl-hub report errors devices --component agent
clawctl-hub report errors limits --machine MACHINE_ID
clawctl-hub report errors show --fingerprint FINGERPRINT
clawctl-hub tickets --days 14 --json
clawctl-hub tickets --days 14 --csv
clawctl-hub machine timeline --machine MACHINE_ID --days 7 --csv
```

**Saved sign-in invalid** means that the device could not use its saved Claude automation or agy sign-in. Replace the saved sign-in with a valid one or remove it. The device reports again at its next check-in. A failed provider request appears as **Last request failed**. Check `machines evidence` for the current credential status and `report changes` for earlier observations.

`clawctl-hub signins` lists saved sign-ins that need attention even when their CLI is missing. For other issues with a missing CLI, install the CLI and sign in again on the device, or remove the saved sign-in there. `signins --json` identifies these groups by `saved_signin_issue` and includes them in `needs`. The first line counts the machines that need a sign-in by the same rule as the dashboard's **Sign in again on …** sentence and **Apps → Sign-ins**.

`report errors limits` counts only refusals. The Hub can store records in a window with no refusals. The console shows Hub receipt times to the second in the Hub’s local time zone. The console and `report errors show` display **Version not reported** and **No context supplied** for missing values.

For `report errors show`, copy the exact fingerprint from `report errors top`. If a fingerprint differs from its displayed text or has leading or trailing whitespace, paste the `show --fingerprint-encoded` command below the table. It keeps your time, device and component filters. The decoded fingerprint must contain at least one non-whitespace character and fit in 128 bytes. If the cursor is invalid or more than 30 days old, run the same command without `--cursor`. In the console, choose **Open the first page** to keep your filters or **Back to error records** to select a fingerprint when the link is incomplete. See [record list errors](ERROR_API.md#reopen-a-record-list) and [繁體中文](ERROR_API.zh-TW.md#重新開啟記錄清單).

Each `report` and `timeline` command also prints a table when you leave out `--csv`. Ticket completion counts are kept apart from verification success.

A report is offered as an export only when the file holds the whole report for its range. Cursor-paged reports are not exported, because the file would hold one page and look like the whole report. Every export has a byte order mark, UTC RFC 3339 timestamps, an empty cell for an absent value, and spreadsheet-formula protection on every cell.

### Trace an operator action and review changes

[繁體中文](OPERATOR-AUTH.zh-TW.md#5-audit)

Open a device’s **Event timeline** and select an operator action. The audit log opens at that entry, even when several actions happened in the same second. The filters follow the entry. Expand **Actions (select any)** to change the action filter or choose **View surrounding entries** to see the same device and time range.

**Reports → Audit log** lists entries newest first. Choose 1 to 100 rows per page. **List service tokens** targets **All service tokens**. For an action that needs a target, **Target unreadable** and **Target missing** mean the entry has no recorded target.

**Reports → Changes** shows the time range, when the Hub evaluated the report, and matching counts. If change history is busy, wait a few seconds and select **Try again** to keep the same filters and page. If the query times out, shorten the time range or filter by device.

```bash
clawctl-hub audit list --audit-id AUDIT_ID
clawctl-hub audit list --action service-token-list
clawctl-hub report changes --machine MACHINE_ID
```

Use `--json` with `audit list`, `report changes` or `machines list` for schema, consistency and paging details.

## Run catalog scripts on a schedule

**Schedules** runs a catalog script on chosen machines by cron. Saving, enabling or disabling a schedule shows a preview first, with the next runs in the schedule's time zone, and applies only when you type the schedule's name. Read scripts need operate; write scripts need admin. Run now starts one run straight away without touching the cron times.

```bash
clawctl-hub schedules
clawctl-hub schedules save --name nightly-probe --script fleet-probe-v1 \
	--target MACHINE_ID --cron '0 2 * * *' --tz Asia/Taipei \
	--reason 'nightly fleet probe' --preview
clawctl-hub schedules save --name nightly-probe --script fleet-probe-v1 \
	--target MACHINE_ID --cron '0 2 * * *' --tz Asia/Taipei \
	--reason 'nightly fleet probe' --confirm-name nightly-probe
clawctl-hub schedules disable nightly-probe --reason 'pause for maintenance' --confirm-name nightly-probe
clawctl-hub schedules run-now nightly-probe --confirm-name nightly-probe
```

If an apply or a run fails partway, the command prints the idempotency key, revision and digest to send again, so a retry can't run the script twice.

## See what the Hub keeps about a machine

Open **Tenant administration → Data disclosure** to read every kind of data the Hub keeps about machines. 20 data categories cover 70 tables with device data. In 10 categories, some or all rows expire by age. Each entry describes the records, who produced them, any free text and what survives retirement. A machine’s **Data** page includes the row count and oldest and newest times. It shows a cutoff when a single period applies.

The Hub keeps observation text as each device sends it. Follow the **Observations** link to **Changes** to see differences between observations.

The **Error records** category counts stored warnings and errors plus one row for each hour when the device exceeded the limit. The Hub keeps both for 30 days, including the newest record. **AI usage**, **Disk cleanup** and **No-progress loop evidence** list the records that expire and those that stay. Retirement leaves these rules in effect.

```bash
clawctl-hub data
clawctl-hub machine data --machine MACHINE_ID
clawctl-hub machine data --machine MACHINE_ID --csv
```

The list of tables comes from the schema, and the list of pruned tables comes from the code that deletes them.

## Call the Hub from a script

Open **Tenant administration → API reference** to see every request the operator API accepts, grouped as the [OpenAPI document](openapi/operator-v1.json) groups them. Each row gives the method, the path, what the request does, the permission it needs, and whether a service token may call it. The page also gives the Hub's base address and links the same document the Hub serves at `GET /v1/operator/openapi.json`, so an HTTP client or code generator can read it directly. An admin creates service tokens on the **Service tokens** page under Account.

## Open the firewall for the Hub and its devices

Open **Tenant administration → Network requirements** to see what a firewall has to allow. The page gives the host and port devices reach, taken from this Hub's public address, and warns when that address is on the Hub's own computer. It lists every host a package fetch contacts by package, from the same table the Hub's fetches use, with all of them one per line for an allowlist, and the optional connections the Hub opens only when you turn their feature on. [NETWORK-REQUIREMENTS.md](NETWORK-REQUIREMENTS.md) has the details.

## Move machines to another Hub

To move enrolled machines to a new Hub or change their Hub URL, follow [MOVE-AGENTS.md](MOVE-AGENTS.md).

## Agent files on an endpoint

### Agent configuration file

The Agent keeps its Hub URL and machine credential in `agent.json`. The path is `$CLAWCTL_CONFIG` when set. Otherwise it is `clawctl/agent.json` in the user configuration directory, which is `~/.config` on Linux, or `$XDG_CONFIG_HOME` when set. `enroll` writes the file, the running Agent rewrites it when it adopts published Agent settings, and `verify` reads it. The running Agent sets a 96 MiB Go soft memory limit unless `GOMEMLIMIT` is set.

### Agent local error log

The Agent writes redacted JSON Lines diagnostics to `~/.local/share/clawctl/logs/errors.jsonl` on Linux, `~/Library/Logs/clawctl/errors.jsonl` on macOS, or `%ProgramData%\AI-Intune\logs\errors.jsonl` on Windows. Set `error_log` in `agent.json` to use another path. `AI_INTUNE_ERROR_LOG` takes precedence. The Agent creates the directory when needed. If it cannot resolve the home directory or open the file, the Agent keeps running without uploading its own errors. The startup log and recent lines in collect-diagnostics show the error and which setting to change. Set that path to a writable file and restart the Agent.

The log rotates at 10 MiB and keeps five files in total: the active file and `.1` through `.4`. Records include the machine ID, Agent version, severity, and a stable dotted error code. On restart, an unterminated final line is separated from new records.

The Agent writes the first error for each fingerprint immediately, so it survives a restart. At the end of the next 60 seconds, it writes any repeats as one record with the time of the first repeat. Each repeat record starts another 60-second window. After a window with no repeats, the next error is written immediately. Closing the log writes pending repeats. A restart before the window ends can lose pending repeats.

The part of the Agent that meets a failure records it under one of five codes:

| Code | Level | Recorded when |
|---|---|---|
| `agent.hub.unreachable` | warn | The Hub did not answer a call: no connection, no name resolution, a timeout, or a connection that closed before the answer. Every such call is counted under one fingerprint, whichever call it was. A record's context names the call it began with and the reason. |
| `agent.hub_call.failed` | error | The Hub answered a call with an error, or with an answer the Agent refuses. |
| `agent.job.failed` | error | A job, or the loop that runs jobs, could not go on. |
| `agent.observation.failed` | warn | A measurement came back incomplete. The Agent sends the part it has. |
| `agent.runtime.failed` | error | Anything else failed on this machine. |

Lines in the Agent's own log that report progress, such as a retry or a wait the Hub asked for, are not records. While the Hub does not answer, that log says so three ways: once when it starts (`the Hub did not answer (POST /v1/checkins: …); the Agent keeps trying`), once an hour while it lasts (`the Hub has not answered for 1h0m0s; failed calls: 121 …`), and once when the Hub is back (`the Hub answers again after 1h1m0s; failed calls: 124`).

### Agent error upload

The Agent uploads its error log and the numbered rotations every 60 seconds with its machine credential, to the ingest route in [ERROR_API.md](ERROR_API.md). Each request holds at most 200 records and 256 KiB of JSON. Records are redacted again before upload, and the source logs stay unchanged. Upload positions are stored in `error-upload-cursor.json` beside `agent-state.json` and resume after a restart, rotation, or truncation. A Hub 404 pauses uploads for one hour, including across Agent restarts. Devices send records they kept while error records were off at their next check-in. The first check-in announcing collection after startup or after collection was off ends the pause. Another 404 starts a new pause even if the Hub keeps announcing collection. Each source gets at most 10 batches and 4 MiB of input scanning per pass, shared across its rotations. Progress through a discarded oversized line survives restarts. The Hub stores at most 240 new records from one machine in a rolling hour and counts the records over that limit. Once the Hub has acknowledged an upload, the Agent does not send its records again, including the ones over the limit.

BAT logs default to `~/.bat/logs/errors.jsonl` on Linux and macOS, and `%LOCALAPPDATA%\BAT\logs\errors.jsonl` on Windows. To read the BAT logs of other Linux or macOS users, set `bat_users` in `agent.json` to an array of usernames. To replace the BAT defaults on any platform, set `bat_error_logs` to an array of paths, or set `AI_INTUNE_BAT_ERROR_LOGS` to comma-separated paths, which takes precedence over the configuration. The Agent needs read access to these files.

Set `AI_INTUNE_ERROR_UPLOAD=off` to turn off uploads. Incomplete lines wait for a newline. Invalid records and records over the request limit are skipped without changing the source logs.
