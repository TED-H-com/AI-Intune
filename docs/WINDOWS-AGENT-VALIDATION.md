# Windows agent installation and check-in acceptance

A Traditional Chinese original from 2026-12-12 is kept in [WINDOWS-AGENT-VALIDATION.zh-TW.md](WINDOWS-AGENT-VALIDATION.zh-TW.md); this English document is the current one.

On the Linux build host, produce complete bundles that you can carry to Windows:

```sh
make agent-bundles-windows
```

This produces two files in `build/`, and the build output lists the SHA-256 of each:

- `clawctl-agent-bootstrap-windows-amd64.tar.gz`: 64-bit x86 Windows.
- `clawctl-agent-bootstrap-windows-arm64.tar.gz`: ARM64 Windows.

Each bundle contains `VERSION`, `clawctl-agent.exe`, `clawctl-agent.task.xml`, and
`install-agent-windows.ps1`. The Makefile's `VERSION` sets the version value. To set it yourself, use
`make agent-bundles-windows VERSION='<chosen version>'`.

## Choose the task mode

Both modes run the GUI agent directly as the installing account with least privilege. The agent detaches
from a console unless started with `--console`. Commands run without a console window. Task Scheduler
starts the agent at the user's sign-in and checks every minute whether it needs restarting.

- `--task-mode background` is the default. S4U starts the agent in session 0 at boot without storing a
  password. Sign-out leaves the agent checking in. Commands run off the user's desktop.
- `--task-mode signed-in` uses InteractiveToken. Choose it for CLI sign-ins stored in Windows Credential
  Manager. Sign in as the installing account before running the installer. The agent runs only while
  that account is signed in. Sign-out stops check-ins and job execution until the next sign-in.

In background mode the agent and everything it starts run outside the interactive desktop.
None of them can show a window there. In signed-in mode they run on the signed-in user's desktop.
The agent and the programs it starts get no console window. A program that opens its own window
shows it on that desktop.

S4U limits:

- The agent runs as that account in session 0. It can read and write that account's profile and local files, and it can reach an HTTPS Hub.
- It has no network credentials. It cannot reach file shares as that account, and it cannot pass a proxy that requires Windows authentication.
- It cannot read EFS-encrypted files or DPAPI-protected secrets, such as CLI sign-ins stored in Windows Credential Manager.
  The sign-in state of such CLIs shows as signed out or unknown.
- The account needs the "Log on as a batch job" right. The Administrators group has it by default.
  When Group Policy removes this right, the task cannot start, Task Scheduler logs event 104, and the installer stops at
  Hub readiness.
- A standard user cannot register an S4U task, so run the installer in an Administrator PowerShell.

## Hub publishing and downloads

The Hub's bootstrap release keeps the required Linux amd64 and arm64 pair. If Windows
files appear in the same directory, both amd64 and arm64 must be present and pass the version, archive layout, and PE architecture and executable
checks. The publisher keeps the whole set of files and SHA256SUMS. Republishing the same version must match byte for byte, with the same set of platforms.
The build step in `upgrade-hub.sh` already includes `agent-bundles-windows`. That is what the code does;
this round did not run a live upgrade or publish.

The enrollment page lists the published OSes and architectures. The existing Linux and Darwin download links remain. Windows uses
`windows-amd64` and `windows-arm64` on the same route. A Windows pair that does not exist shows no download.

## Acceptance on the target Windows machine

1. Copy the bundle that matches the machine's architecture to that machine. Check the file's SHA-256 against the value that the build host listed,
   then extract it into a new directory.
2. In the extracted directory, run `Get-Content VERSION` and `.\clawctl-agent.exe version`, and check that the versions match.
3. Sign in as the user account that will run the agent, open an Administrator PowerShell, and install. Keep the enrollment token
   file on the machine, readable and writable only by the current user. Do not put the token on the command line or paste it into work notes:

   ```powershell
   .\install-agent-windows.ps1 --hub '<Hub-URL>' --token-file '<token-file-on-the-Windows-machine>'
   ```

   Replace the address and path inside the quotes. Add `--task-mode signed-in` for the interactive account.
   On an enrolled device, omit the token file.
4. Check for `Hub ready` with the device ID, agent version and `evidence=windows/amd64` or
   `evidence=windows/arm64`. The final `Managed` line names the version, task, mode and config path.
   This step waits until the Hub has stored the check-in, identity measurement, and execution capability from this start.
5. On the Hub's page for the device, check the Windows NT version, architecture, and check-in time. The OS on the Hub must be
   `Windows NT` plus the measured version. Blank means unknown.
6. Inspect `Get-ScheduledTask -TaskPath '\clawctl\' -TaskName clawctl-agent`. Check for `Running` and
   the selected principal logon type. For S4U, sign out or restart to the sign-in screen and check that
   the device stays Online. For InteractiveToken, sign out and back in and check for a fresh check-in.
7. Check the journal summary for `clawctl-agent.service`: it has a line count, or it is quiet (0 lines and no read failure).
   A read failure is kept separate from quiet. The summary has only line counts and message shapes; it is not a health verdict.
8. Record the bundle version, machine ID, the Hub ready result, the Hub's OS and architecture, and the acceptance time.
   Do not record any token.

On failure, keep the installer's failed step. A build and `go test` on Linux do not count as this step.

## Upgrade and recovery

Extract the new four-file bundle to a separate folder. From an Administrator PowerShell in that folder,
run `.\install-agent-windows.ps1 --hub '<Hub-URL>'` as the original account. Include
`--task-mode signed-in` on every upgrade that should use Credential Manager.

The installer checks the GUI executable, version, task definition and account before stopping anything.
It saves the task definition and state, executable and private configuration, then ends the old task,
agent and child processes. This also replaces earlier sign-in tasks whose console window stayed open.
The new agent must report fresh platform evidence to the Hub within 120 seconds. Use
`--readiness-timeout 300` to allow five minutes. The accepted range is 1 to 600 seconds.

If installation fails, the installer exits with an error. It restores the previous files and task and
restarts the agent if it was running. Check the version on the final line. If restoration fails, correct
the reported step and run the installer again.

On a first install with no previous configuration, a failure at `Hub readiness` leaves the agent,
configuration and running task in place. The installer exits with status 24. Check `/readiness`
for the first report. At earlier steps, rollback removes the new task and binary after the agent stops.
If enrollment succeeded, the private configuration stays in place. Retry the installer without a token.

Recovery keeps a rotated credential for the same device and Hub. Read the final line to decide
what to do next.

- `Previous agent kept: <version>. Run this installer again.` The first stop failed and the task remains registered.
- `Previous agent restored: <version>.` The previous task restarted the agent.
- `Previous agent restored: <version>. The agent is not running. Run this installer again.` There was no saved task to restart the agent.
- `Previous agent restored: <version>. Run this installer again.` The previous agent was stopped before installation.
- `Restore failed: <restore step>. Previous agent files: <snapshot directory>. Run this installer again.`
  Keep these files private. Copy them to a protected location before retrying if you need them later.
  A successful installation removes earlier installer backups from the same temporary directory.

The Windows acceptance run measures visible classic console and Windows Terminal windows against the
signed-in desktop's baseline. It must see the console-subsystem fixture before testing both upgrades.
It checks recovery from an agent that exits immediately, watches the signed-in agent through an
observation and an OpenClaw job, and checks that killing the agent ends the job's grandchild while
the same gateway process keeps answering health checks.

## Removing an AI CLI in CI acceptance

The plain Windows acceptance run in CI (`go run ./ops/acceptance --agent build/clawctl-agent.exe ...`) also removes an
AI CLI through the Hub and the Agent on a real Windows runner. Before the Agent starts, the driver lays out Grok release
`0.0.0-acceptance` in the Agent's home (`USERPROFILE` points there), under `.local\share\clawctl\grok`, the way an install
job leaves it on Windows: a release with its artifact marker, a read-only `bin\grok.exe` in a read-only `bin` folder,
and a `current` file holding `releases\0.0.0-acceptance`, because the Agent makes no links on Windows. That
`grok.exe` is a copy of the driver, so it can be started. Once the Agent is online, the driver asks the Hub for the
removal review until it reads "remove" and names that release. It then starts `grok.exe`, which only waits, and applies
the removal; the job must be turned down with a reason that names `grok.exe` and its process ID and says nothing was
deleted, and the folder must still be there. This proves the Agent lists the running programs on a real Windows
machine. The driver stops `grok.exe`, applies the removal again, waits for the `package-removal` job to succeed, checks
that the folder is gone, and waits until the review reads "already absent" from the Agent's next report. The run
prints a `removal:` line with both job IDs. The `--windows-installer` run does not remove anything.

The same run then removes the Node runtime. The driver lays out Node runtime release `0.0.0-acceptance` the same way,
and a script in the Agent's Startup folder (`APPDATA` points into the Agent's home), `acceptance-node-bot.cmd`, that
starts that release's `node.exe`. The first removal must be turned down with a reason that names `acceptance-node-bot`
and says the Node runtime was not removed, and the folder must still be there. On the way the Agent also reads the
runner's `Run` and `RunOnce` values and lists its scheduled tasks through Windows PowerShell, so the run proves those
reads work on a real Windows machine. The driver then deletes the script, sends the removal again, and waits for the
job to succeed, the folder to go and the review to read "already absent". The run prints a second `removal:` line with
both job IDs.

The Agent deletes the folder only when Windows names this user as its owner. The runner's agent runs elevated, so
Windows makes the Administrators group the owner of the folders it creates; the Agent also accepts the owner its own
token gives new files for that reason.

GitHub's Windows runners start with the system drive close to 15% free, where the Hub can report
“Only 15% of disk free”. Both runs also pass when that disk warning alone makes the machine Degraded
and the driver's own reading of the same volume shows at most 16% free, rounded down. The run
then prints an `acceptance: disk` line with the Hub's warning and the driver's reading. A low or critical disk, or any
other finding that degrades the machine, still fails the run.

## OpenClaw gateway task

The installer also registers a second scheduled task, `\clawctl\openclaw-gateway`, for the same account. It is
disabled, so it starts nothing until the Agent installs OpenClaw on this machine. It signs in with S4U at least
privilege in both modes and has a boot trigger and a sign-in trigger for that account. Its action is fixed:
`cmd.exe /d /s /c ""%USERPROFILE%\.local\share\clawctl\openclaw\gateway.cmd""`, with the account's real home
written in at install time. That launcher lives in the folder where the Agent keeps OpenClaw, and the Agent writes it
when it installs or upgrades OpenClaw, so the task runs whatever release the launcher names. Until then the file does
not exist. The installer refuses a home path with a quote or a percent sign, which cmd would misread.

Its security descriptor gives SYSTEM and Administrators full control and gives the account read, write and run
rights. With those rights the Agent, which runs with the account's filtered token, can enable the task, run it, end
it and disable it. It cannot give the task a new action: Task Scheduler refuses that to the account's token even with
those rights, which is why the action is fixed and the Agent changes the launcher instead. A reinstall or upgrade
leaves an existing gateway task as it is, because the Agent may have enabled it to run OpenClaw. Ending the task ends
only the cmd that runs the launcher; the program the launcher started keeps running, so to stop the gateway the Agent
ends the task and then ends what is left of it, which it may do because those processes are its own account's.

To check it on a machine:
`(Get-ScheduledTask -TaskPath '\clawctl\' -TaskName openclaw-gateway).Principal.LogonType` is `S4U`, its State is
`Disabled` until OpenClaw is installed, and its action's arguments name `gateway.cmd` in the account's home.

The Agent reads the task on every check-in, with the same rights. It asks Task Scheduler for the task's state and
its one action, and counts the task as AI-Intune's only when that action is cmd running the launcher in its own home,
exactly as the installer wrote it. It then reads `gateway.cmd`, but only a file in the exact form the Agent writes,
and takes from it the Node and the OpenClaw release the task would start. Last, it looks for a `node.exe` whose
command line runs OpenClaw from AI-Intune's folder, so it can say whether that process runs the release the launcher
names, and whether one is left running after the task ended. Each fact it cannot read leaves its own reason. The
device page shows a **Scheduled task** row with the task's state (disabled, queued, enabled and not running, or
running) where a Linux machine shows its systemd unit, and leaves out KillMode and the restart count; until the
Agent writes the launcher, the running directory says that AI-Intune has not written `gateway.cmd` yet.
`clawctl-hub machines evidence` prints `service=scheduled_task task_state=<state>`, and
`GET /v1/operator/machines/{id}/evidence` returns `"service": "scheduled_task"` with `"task_state"`. The
`--windows-installer` acceptance run reads the Hub's copy after the reinstall and fails unless the Hub shows the task
found, enabled and not running, with no launcher yet and no `node.exe` running OpenClaw, as the scheduled Agent read
it with its own token.

The `--windows-installer` acceptance run in CI proves those rights on a real Windows runner. After the first install,
the driver reads the gateway task and checks it is disabled, runs cmd with the launcher in the installing account's
home, belongs to that account and grants it read, write and run. The runner's account is the machine's built-in
Administrator, which Windows does not give a filtered token, so a task of its own always runs elevated and cannot show
what the Agent's least-privilege token may do. The driver therefore creates a second account, `clawctl-oc-probe`,
with a random password that stays in the driver, and puts it in Users and Administrators, as the Agent's account is,
and in Performance Log Users, which holds "Log on as a batch job" without administrator rights.

Task Scheduler on the runner refuses an S4U task for any account other than the one registering it. An
administrator and the local system account are both refused, even with "Log on as a batch job" granted to the
account by name, while an account's own S4U task is taken. That matches how the installer works: it runs elevated
as the Agent's account and registers both tasks for that account. So the probe account registers the installer's
template for itself twice, from an elevated task, once with the installer's security descriptor and once with Task
Scheduler's defaults, each running a launcher in the probe's folder. The runner gave that account an elevated token
even at least privilege with UAC on, so once the copies exist the account leaves Administrators. Under UAC the
Agent's filtered token only counts the Administrators group for deny entries, so for Task Scheduler's allow entries
the two are the same. The driver then starts a probe as a task of that account in session 0 at least privilege, the
way the Agent runs; the probe's own tasks sign in with the account's password, since S4U is refused for them.

The probe reads each copy, tries to register the copy's own action again, writes the copy's launcher so that it starts
a stand-in that only waits, enables the copy, starts it, waits for the stand-in to run in session 0 as the account
with the launcher's cmd as its parent, ends the task, waits for the stand-in to exit and disables the copy again. If
ending the task leaves the stand-in running, the probe ends it itself, as the Agent can for its own processes, and
says so; on GitHub's runner it does. Each task step tries the ScheduledTasks cmdlets first and the Task Scheduler COM interface second, and the
run prints an `oc-task:` line for each copy with the method that worked or why the step was refused. Every step but
registering the action again must work on the copy with the installer's grant, and that copy must still be disabled
with the installer's action afterwards. Registering the action again, and the other copy's result, are printed as
evidence only. The driver then enables the installer's own task, as the Agent will, and after the upgrade checks the
reinstall kept it enabled with its action and grant. It deletes the account and its profile at the end.

### Installing and upgrading OpenClaw in the task

The Windows Agent has an executor that installs, upgrades and rolls back OpenClaw in this task. Each check-in says
so (`openclaw_scheduled_task_v1`), and the Hub sends the device an OpenClaw job only once that check-in and its
latest measurement of this task agree. Before it writes anything it refuses a task that is missing, whose action is
not the installer's, or whose state it cannot read; a `gateway.cmd` it did not write; a `node.exe` that runs another
OpenClaw release than the launcher names; a port another program holds; and a machine without AI-Intune's Node
runtime (`node-runtime\current` naming a release with `bin\node.exe` and npm) or whose Node the release's engines
refuse. It installs the release with that Node and npm into `releases\<version>`, snapshots
`%USERPROFILE%\.openclaw\openclaw.json` and the database, ends the task and then every `node.exe` that runs
OpenClaw's gateway from AI-Intune's folder (it reads each one's command line again through the handle it ends it
with, and never ends another program), and waits until none is left. It then writes `current` as a pointer file,
writes `gateway.cmd` for the new release on AI-Intune's Node with the port the old gateway used, enables the task if
it was disabled and starts it. It checks the gateway's health, that Task Scheduler runs the task with the installer's
action and the launcher names the new release, that a `node.exe` runs AI-Intune's Node with that release, and the
version. If any check fails it ends the new gateway, puts the earlier settings, database, `current` and `gateway.cmd`
back and starts the task again if it was running; a first install that fails deletes `gateway.cmd` and disables the
task again. The task has no restart setting; instead `gateway.cmd` loops, so when the gateway exits the launcher waits
5 seconds and starts it again, as the systemd unit does on Linux and the LaunchAgent on a Mac. Ending the task ends
that loop. A launcher an earlier Agent wrote ran the gateway once; the Agent rewrites it on the next OpenClaw job, even
one for the release that is already current.

CI's Windows job proves this with real npm and the real Task Scheduler: it registers the installer's task for the
runner's account (without triggers), lays out a Node runtime from the runner's Node, and has the executor install a
stand-in OpenClaw, upgrade it, and refuse a release whose gateway never starts, after which the earlier release must
serve again with its `gateway.cmd` unchanged. It then ends that gateway's `node.exe` and waits for the launcher to
start it again. It removes the task before acceptance installs the Agent.

The `--windows-installer` acceptance run then does the same through the Hub, as an operator would, with
`--openclaw-task`. Once the Hub reads the installer's gateway task as the scheduled Agent sees it, the driver packs
the runner's `node.exe` and `node_modules\npm` as a Node runtime release (`bin\node.exe` and
`lib\node_modules\npm`) and three stand-in OpenClaw releases, copies them into the Hub's artifact store beside
`--db` in WSL with the same `wsl.exe` and distribution, publishes their standard manifests from the operator API's
preview, and assigns a profile three times. The first assignment must install the Node runtime and OpenClaw in
`\clawctl\openclaw-gateway`, the second must upgrade OpenClaw, and the third names a release whose gateway never
starts: that job must fail and leave the second release answering `/health`. After each job the Hub's OpenClaw read
must name the release that serves, from AI-Intune's folder, on the packed Node. The run then removes OpenClaw
through the Hub: it writes a file in `%USERPROFILE%\.openclaw`, waits for the removal review to read "remove" and name
`\clawctl\openclaw-gateway`, applies the removal and waits for the `package-removal` job to succeed and the next
review to read "already absent". The gateway's port must be free, `gateway.cmd` and AI-Intune's OpenClaw folder must
be gone, the task must still be there, disabled, with the launcher the installer registered, and the file in
`.openclaw` must still be there. It refuses a runner where the gateway's port is taken, and once it has
unregistered the tasks it ends the `node.exe` the gateway task started from AI-Intune's OpenClaw folder. The run
prints an `openclaw:` line with the job IDs.

## AI policy helper in CI acceptance

After OpenClaw removal, the `--windows-installer --ai-policy` run uses the Hub's install command to install the
policy helper and apply the `acceptance` role. It verifies that the administrator's Claude Code managed settings
stay byte-for-byte unchanged until a restore grant authorizes takeover, then checks both MCP lists on disk and
the Hub's **In effect** result. The `ai-policy:` lines record the SYSTEM account, service logon, highest run level,
boot and one-minute triggers, and two task readings with advancing `LastRunTime` values at most 90 seconds apart
and `LastTaskResult` equal to zero both times. They also record the Windows build, NTFS system volume, SDDL for
`%ProgramData%`, `%ProgramFiles%`, the helper inbox and `%ProgramFiles%\ClaudeCode`, and the settings file's SDDL
before and after takeover. The run measures the time from inbox delivery to helper result for the assignment,
grant and revocation. Each must take at most 90 seconds. Revocation removes both MCP keys and the role file while
preserving `permissions`. The run records both file results, uninstalls the helper with `--purge`, verifies that
the task, executable, configuration, state, status and inbox are gone and the Hub reports `not_installed`, then
deletes the test settings file and the `ClaudeCode` directory if it created that directory.

## Recovery when join enrolled the device but the scheduled task install failed

First read the redacted installer diagnostics in `%ProgramData%\clawctl\join.log`. If join completed
enrollment but failed while it registered the scheduled task, download and extract the fixed Windows bundle.
Open an Administrator PowerShell as the user account that enrolled, and run this in the extracted directory:

```powershell
.\install-agent-windows.ps1 --hub '<hub>' --jobs-enabled false --binary '<exe>'
```

Replace `<hub>` with the Hub URL and `<exe>` with the path to the `clawctl-agent.exe` for the machine's architecture.
When `%APPDATA%\clawctl\agent.json` already exists, the installer skips enrollment, reinstalls and starts the
scheduled task, and finally verifies Hub readiness. No new enrollment token is needed.

## Real-machine profile acceptance

On this checked-in Windows machine, preview a profile that contains only an exact Node runtime version,
and check that the target is windows and that the package version and artifact digest are pinned. After assignment, check the
Node and npm run verification that the job reports (`bin/node.exe`). This still needs results from a real Windows machine. Packaging and
cross-compiling on Linux are not real-machine acceptance.

## One-command join

To enroll a Windows `amd64` or `arm64` machine with a public HTTPS Hub, open **PowerShell as Administrator** under the account that will run the agent. Replace the example Hub, and run:

```powershell
irm https://hub.example.com/join.ps1 | iex
```

Match the printed `Join code: XXXX-XXXX` at `https://hub.example.com/machines/join` and approve before expiry while the installer is waiting. The Hub requires contact within 30 seconds. After a restart, reload the page in a few seconds. If contact has not resumed, rerun the command and approve the new code. If the approval expires first, approve again while the installer waits. Check the live byte count before approval and keep the device name within 256 UTF-8 bytes. Choose **Monitor only** or **Managed** in the approval form. Each approval counts toward the device total until you retire the registration.

PowerShell displays the Hub's expiry and counts the remaining seconds from receipt of the code, including the bundle download. It retries unanswered polls, HTTP 429 and 5xx every five seconds until expiry. A rejected or expired request ends the join and leaves the interactive session open. A failed `-File` run returns a nonzero status.

A repeat join to the same Hub uses the registered `\clawctl\clawctl-agent` task. It starts a stopped
agent and waits up to 30 seconds for the installed executable to run. Check `/readiness`.
If the task is missing or the account belongs to another Hub, retire the device in the original
Hub, remove `%APPDATA%\clawctl\agent.json`, then run the join command again. Restore an unreadable
or invalid configuration before joining.

The bootstrap verifies the approved bundle checksum and installs a scheduled task that runs the agent as that account at startup and at sign-in, whether or not anyone is signed in. Windows joins use the public HTTPS Hub and do not configure Tailscale.

A Windows join defaults to monitor-only (`jobs_enabled=false`). Observations and check-ins continue, and jobs stay off. To turn on supported Windows jobs, download the script and run it with options:

```powershell
Invoke-WebRequest https://hub.example.com/join.ps1 -OutFile .\join.ps1
.\join.ps1 -Hub https://hub.example.com -JobsEnabled -LogFile "$env:ProgramData\clawctl\join.log"
```

`-Hub` overrides the templated Hub URL. `-LogFile` defaults to `%ProgramData%\clawctl\join.log`. The script writes progress, the join code, and the expiry there for detached runs, without credentials. It deletes temporary enrollment secrets on success and on failure. It refuses to replace the configuration of an account that is already enrolled. The Hub blocks Linux-only jobs even with `-JobsEnabled`.

Join downloads use OS-qualified keys: `/v1/join/bundle/windows-amd64`, `/windows-arm64`, `/linux-amd64`, or `/linux-arm64`. The legacy `/amd64` and `/arm64` keys stay Linux-only. Until approval is redeemed, the device secret authorizes only its requested OS and architecture. Both join scripts download while the join is pending, and verify the approved SHA-256 before extraction. Docker and Fly images include both Windows bundles. A source build produces them with `make agent-bundles-windows`, and `ops/publish-agent-bundles.sh` publishes them beside the required Linux pair.

## Corporate proxy

Download and run join with the proxy from an Administrator PowerShell session:

```powershell
Invoke-WebRequest -UseBasicParsing https://hub.example.com/join.ps1 -Proxy http://proxy.example.com:8080 -OutFile .\join.ps1
.\join.ps1 -Hub https://hub.example.com -Proxy http://proxy.example.com:8080
```

Join saves `proxy_url` in `%APPDATA%\clawctl\agent.json` before starting the
agent. It takes precedence over environment proxies, including `NO_PROXY`.
HTTP and HTTPS proxy URLs without credentials, query strings or fragments are
accepted. Omitting `-Proxy` leaves the existing environment proxy behavior in place.

Reinstall or upgrade with `install-agent-windows.ps1` preserves `proxy_url`
and other existing configuration fields. Use `--proxy URL` on that installer
to set or replace it. The task launches the GUI-subsystem agent executable
directly as the installing user. In background mode it starts with S4U logon and least privilege, 30 seconds
after startup or that user's sign-in, and again within a minute if it exits. It
needs no `cmd` wrapper or machine-wide environment changes. S4U gives the agent
no network credentials, so a proxy that requires Windows authentication refuses
it. DNS and proxy connection failures use the bounded Hub retry backoff;
the agent continues its normal polling after that budget expires.
