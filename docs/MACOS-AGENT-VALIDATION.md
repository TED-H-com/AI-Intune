# Mac agent installation and check-in acceptance

A Traditional Chinese original from 2026-12-12 is kept in [MACOS-AGENT-VALIDATION.zh-TW.md](MACOS-AGENT-VALIDATION.zh-TW.md); this English document is the current one.

On the Linux build host, produce complete bundles that you can carry to a Mac:

```sh
make agent-bundles-darwin
```

This produces two files in `build/`, and the build output lists the SHA-256 of each:

- `clawctl-agent-bootstrap-darwin-arm64.tar.gz`: Apple Silicon.
- `clawctl-agent-bootstrap-darwin-amd64.tar.gz`: Intel Mac.

Each bundle contains `VERSION`, `clawctl-agent`, `clawctl-agent.plist`, and
`install-agent-macos.sh`. The Makefile's `VERSION` sets the version value. To set it yourself, use
`make agent-bundles-darwin VERSION='<chosen version>'`.

## Hub publishing and downloads

The Hub's bootstrap release keeps the required Linux amd64 and arm64 pair. If Darwin
files appear in the same directory, both amd64 and arm64 must be present and pass the version, archive layout, and Mach-O architecture checks.
The publisher keeps the whole set of files and SHA256SUMS. Republishing the same version must match byte for byte, with the same set of platforms.
The build step in `upgrade-hub.sh` already includes `agent-bundles-darwin`. That is what the code does;
this round did not run a live upgrade or publish.

The enrollment page lists the published OSes and architectures. The existing Linux `/downloads/agent/amd64` and `arm64`
links remain. Darwin uses `darwin-amd64` and `darwin-arm64` on the same route.
A Darwin pair that does not exist shows no download. The downloaded file name, digest, and Hub version must match the chosen pair.

## Acceptance on the target Mac

1. Copy the bundle that matches the Mac's architecture to that machine. Check it with `shasum -a 256 '<bundle>'`
   against the SHA-256 that the build host listed, then extract it into a new directory.
2. In the extracted directory, run `cat VERSION` and `./clawctl-agent version`, and check that the versions match.
3. Install as the standard user account that will run the agent. Keep the enrollment token file on the Mac
   with mode `0600`. Do not put the token on the command line or paste it into work notes:

   ```sh
   ./install-agent-macos.sh --hub '<Hub-URL>' --token-file '<token-file-on-the-Mac>'
   ```

   Replace the address and path inside the quotes first. A machine that already has a valid enrollment can pass only
   `--hub '<Hub-URL>'`.
4. The installer must end by reporting `Hub ready`, with a machine ID, agent version, and
   `evidence=darwin/arm64` or `evidence=darwin/amd64` that match the machine.
   This step waits until the Hub has stored the check-in, identity measurement, and execution capability from this start.
5. On the Hub's page for the device, check the macOS version, architecture, and check-in time. The OS on the Hub must be
   `macOS` plus a version, not blank. Blank means unknown, not Linux.
   On the Mac, also record two independent measurements (do not record the token):

   ```sh
   xxd -p -l 8 /System/Library/CoreServices/SystemVersion.plist
   /usr/bin/sw_vers
   ```

   An output prefix of `62706c697374` is a binary plist (`bplist`). `3c3f786d6c`
   is XML (`<?xml`). The ProductName from `sw_vers` must be `macOS`, with a
   ProductVersion. When the plist is XML, the Hub's OS string uses
   ProductUserVisibleVersion (if that key has a value), and otherwise ProductVersion.
   `sw_vers` lists only ProductVersion. The two may differ; write both into the acceptance record.
   Sources: `sw_vers(1)` and
   `/System/Library/CoreServices/SystemVersion.plist`.
   A build and `go test` on Linux do not count as this step.
6. Record the bundle version, machine ID, the `Hub ready` result, the Hub's OS and architecture,
   the first eight bytes of the plist, the `sw_vers` output, and the acceptance time. Do not record any token.
7. Check that uptime has a measured value that grows with later check-ins. It should not
   reset to zero when the agent process restarts. If you put the Mac to sleep and wake it, also check that uptime includes that time.
   A failed read must still show as unknown, never as 0 seconds after boot.
8. Check the machine's resources and boot id against the Mac itself. Run
   `/usr/sbin/sysctl -n hw.memsize kern.bootsessionuuid vm.loadavg` and `memory_pressure`.
   The device page's total memory must equal `hw.memsize`, its boot id must equal
   `kern.bootsessionuuid` in lower case, available memory must be about the
   "System-wide memory free percentage" of the total, and the 1-minute load must be
   close to the first `vm.loadavg` figure. After a restart the boot id must change.

On failure, keep the installer's failed step and the relevant error messages from
`~/Library/Logs/clawctl/agent.log`, with sensitive values removed.

## Local profile chain verification

Run from the repository root:

```sh
go test ./cmd/clawctl-agent -run '^TestDarwinNodeProfileExecutorEvidenceCompletesAssignedJob$' -count=1
go test ./cmd/clawctl-agent -run '^TestDarwinNodeJobsRunnerCompletesThroughHubHTTP$' -count=1
```

The first test creates an exact Node profile assignment from a stored Mac identity, hands the resulting job
to the executor, and then stores its raw artifact, Node, and npm evidence in the Hub store.
The job must not complete while evidence is incomplete, and it must record success once evidence is complete. It covers arm64 and amd64,
each with two cases: first activation, and reuse of the same pinned package.

The second test starts a temporary Hub test process on the Linux build host and uses the production machine API
with bearer authentication. The jobs runner claims the job over HTTP, downloads the exact artifact, reports three evidence rows,
and sends finish and complete. The test then checks the Hub's success state and the agent's applied version.
Both arm64 and amd64 cover a normal response and a retry after the first complete response is lost. The agent must not
update its applied version before it receives a success response. Download authorization for the Node runtime requires that the job
belongs to that machine, is not finished, and that the job, spec, and requested digest agree.

The HTTP test also covers npm failing the staging check and failing the check after the switch. The Hub should return `failed`
and not stay in `verifying` because success evidence is incomplete. The agent's applied version does not advance, and the terminal job
clears its lease. A failure after the switch must keep rollback evidence, and the `current` of a first install should be removed.
Both architectures and the retry after a lost complete response are included, for 12 initial-run scenarios in total.

The 8 failure scenarios then use the production operator client to preview and apply the same
profile again over HTTP. The profile revision, Node version, and digest stay the same. The assignment and job
revisions increase, and a new job ID is created. The rebuilt jobs runner reuses the original log and install directories.
After a staging-check failure it downloads again. After a post-switch check failure it verifies again and reuses the kept release.
The new job reports success over HTTP, and only after the complete response does the applied revision move from 0 to 2.
The old job and its failure evidence are kept in full. Assigning the same version again after a successful recovery should return already assigned,
with no new revision or job. In total, 20 HTTP job runs are verified, including 8 recoveries.

Operator HTTP also checks the following responses and audit records:

| Operation | Expected result |
| --- | --- |
| Reuse the old preview made before the job failed | HTTP 412, `PROFILE_ASSIGNMENT_PREVIEW_STALE`, and no new assignment |
| Resend a refused request with the same key | Still HTTP 412, `Idempotency-Replayed: true`, and the original refusal is kept |
| Assign with a new key after a new preview | HTTP 201. If the response is lost after the ledger write, a retry with the same key gets HTTP 200 and the original assignment and job |
| Assign the same version again after a successful recovery | HTTP 200, already assigned. An empty `prerequisite_packages` is `[]`, and a replay with the same key is still readable by the production client |

Each recovery scenario checks three pairs of original and replay audit records, including the request digest, success or refusal,
the verified operator subject, node, and admin capability, the source, and the client User-Agent.
The operator origin keeps the production literal-IP contract, and the test dial always goes to the loopback Hub.
A fixture provides the LocalAPI identity, and no real Tailscale peer is contacted.

After recovery, the same HTTP test also starts CLI subprocesses that run `job show` and `job evidence`
in JSON and text modes against both the old failed job and the new successful job. The 8 recovery flows cover
16 jobs, 64 CLI checks, and 44 executor evidence rows. They check the terminal state, the cleared lease,
the original artifact digest, spec, and revision, pass and fail counts, rule, command, stdout, and stderr,
measurement and receipt times, and the executor source. After the queries, the assignment, desired state, and job counts are unchanged.

An operator can substitute a job ID from the recovery result for `JOB_ID` below. The old failed job keeps
its original failure evidence. The new job must return `succeeded` with complete Node and npm evidence:

```sh
clawctl-hub job show --json JOB_ID
clawctl-hub job evidence JOB_ID --json --limit 100
```

The following test verifies the local recovery chain of `catalog assign`:

```sh
go test ./cmd/clawctl-hub -run '^TestCatalogCLIAssignmentRecoveryReplaysCommittedDarwinJob$' -count=1
```

This test uses the production CLI command dispatcher, operator client, HTTP boundary, and
Hub ledger. Each of arm64 and amd64 is tested with one lost response and with two consecutive lost responses, for four scenarios. The handler
completes the assignment or replay first, then closes the socket. Each failure keeps a `0600`
recovery file inside a `0700` directory, along with the retry command. The next run supplies only the file path and does not repeat discovery or preview.
It reuses the original Hub authority, key, machine, profile revision, confirmation name, reason, and
preview digest. On success, the JSON returns the original assignment and job with `replayed=true`, and the file is removed.
Throughout, each machine still has only one assignment, desired state, and job, and the Node version and artifact digest
do not change. In total, 10 original and replay audit records and the recovery request digest are checked.

`TestCatalogCLIOutputInterruptionRetainsRecovery` verifies interrupted CLI output:

```sh
go test ./cmd/clawctl-hub -run '^TestCatalogCLIOutputInterruptionRetainsRecovery$' -count=1
```

For each Mac architecture it covers partial JSON output, an interrupted text summary, and an interrupted job line after a successful summary.
It also covers JSON and text modes of package and profile publishing, for 10 scenarios in total.
The text output of both the first assignment and recover includes
`job POSITION PACKAGE@VERSION JOB_ID` for each job, and an interrupted job line is verified on each of the two paths.
The writer accepts part of the content first, and then a local pipe whose read end is closed returns `EPIPE`.
Both the first operation and the first recover are interrupted, and the recovery file must be kept byte for byte. Only the third, complete
output removes the file. The Hub keeps the original success result, and a retry adds no job and does not change the pin. In total,
30 original and replay audit records are checked. An output failure returns an error that says the operation completed, and you can retry with the same file.
The four text scenarios then take IDs from the job lines of the successful output and run `job show` and `job evidence`,
eight production CLI command and HTTP queries in total. They check the original machine, desired revision, and artifact
digest. A job that has not run yet stays `not_started`, with no end time or executor evidence.

When an assignment response is actually lost or CLI output is interrupted, use the path shown on stderr, on the same operator CLI host:

```sh
clawctl-hub catalog recover --recovery-file /absolute/path/from-stderr.json
clawctl-hub job show --json JOB_ID
clawctl-hub job evidence JOB_ID --json --limit 100
```

Substitute the last column of each `job` line in the recovery output for `JOB_ID`. For the full assignment result,
add `--json` to the recover command. Confirm the original job ID and `replayed`, then check the run result with job evidence.
A replayed assignment response does not mark a job that has not run as successful. The recovery file does not need to move to the Mac,
and it contains no machine token.

Node and npm use local shell fixtures. These tests are not acceptance on a real Mac.

## Shared multi-package recovery check

```sh
go test ./cmd/clawctl-hub -run '^TestCatalogCLIMultiPackageRecoveryPreservesDependencyJobs$' -count=1
```

This test uses Linux arm64 and amd64 identities to check the shared catalog, recovery, and job read chain, since a
Mac would also need its Agent to report `openclaw_launchd_v1`. It is not acceptance on a Mac, and it is not a new
prerequisite for a Mac release or real-machine acceptance.

Each architecture is tested in JSON and text modes, each with direct success and with reassignment after failure, for eight scenarios.
Each scenario goes through a lost assignment response, an interrupted first recovery output, and a successful second recovery.
The text interruption point is after the Node job line is complete and partway through the
OpenClaw job line, and the recovery file must still be kept. The final two jobs must be ordered Node, then
OpenClaw, and keep the original job IDs, versions, digests, revisions, and dependency edge.
A plain recovery adds no assignment, desired state, or job.

Both recovery and terminal states are checked with `job show` and `job evidence`, 120
operator HTTP reads across the eight scenarios. The machine HTTP handlers verify that OpenClaw cannot be claimed
early: `/next` returns the original Node job first, and while Node is only claimed, `/next` returns 204.

After Node starts, `/complete` without evidence returns 409 and the state stays at `verifying`.
With the three fixture evidence rows (artifact, Node, and npm) in place but no complete yet, OpenClaw is still held back.
Only after the Hub judges Node successful does `/next` return the original OpenClaw job, and the test checks
the job and desired IDs, revision, full spec, version, and artifact digest.
Resending Node's `/complete` replays succeeded and does not recreate the job. The original OpenClaw job can be
claimed, completes after it sends version fixture evidence, and a resent complete still returns the same terminal state.

The failure path sends npm failure evidence. Node is judged failed, and the dependent OpenClaw job is judged rejected.
CLI JSON and text both show `DEPENDENCY_FAILED`, the original Node job ID, and
the `hub_scheduler` and `dependency_graph` rejection source. Reassigning the same pinned profile
creates a new round of Node and OpenClaw jobs, and both succeed. The old failure evidence and rejection events do not change.

Each scenario ends with one more assignment, which must return `already_assigned`, keep the completed jobs,
and add no revision or work. `/next` returns 204. Direct success keeps one assignment and
two jobs. Failure followed by success keeps two assignments and four jobs.

The eight scenarios produce 36 executor fixture evidence rows, 4 scheduler rejection events, and 36
catalog original and replay audit records. The CLI checks the evidence content, measurement and Hub receipt times, and source,
and confirms that the terminal state clears the lease. This test verifies the Hub protocol and does not run real Node or OpenClaw.
The full convergence scope and check records are in a private working note, not in this public repository.

## Memory, load and boot id in CI acceptance

Every macOS acceptance run in CI waits until the Hub holds the Agent's resource report, then reads
`hw.memsize` and `kern.bootsessionuuid` on the same runner. The run fails unless the Hub's total memory
and boot id match them exactly, available memory is above zero and no more than the total, and the
1-minute load was measured. It prints a `resources:` line with what it checked. The Linux leg checks the
same against `/proc/meminfo` and `/proc/sys/kernel/random/boot_id`; the Windows leg checks memory only,
because Windows has no load average or boot id for the Agent to report.

## Removing an AI CLI in CI acceptance

The plain macOS acceptance run in CI (`go run ./ops/acceptance --agent build/clawctl-agent ...`) also removes an AI CLI
through the Hub and the Agent on a real Mac runner. Before the Agent starts, the driver lays out Grok release
`0.0.0-acceptance` in the Agent's home, under `~/.local/share/clawctl/grok`, the way an install job leaves it.
Once the Agent is online, the driver asks the Hub for the removal review until it reads "remove" and names that release,
applies the removal, waits for the `package-removal` job to succeed, checks that the folder is gone, and waits until the
review reads "already absent" from the Agent's next report. The run prints a `removal:` line with the job ID. The Linux
and Windows legs do the same; the keyed-installer run does not.
Grok is used because a runner is unlikely to have it installed elsewhere: a CLI found on `PATH` or running outside
AI-Intune's folder is refused as installed elsewhere, and nothing is deleted.

The same run then removes the Node runtime. The driver lays out Node runtime release `0.0.0-acceptance` the same way,
and a LaunchAgent, `~/Library/LaunchAgents/com.example.acceptance-node-bot.plist`, whose program is that release's
`node`. The first removal must be turned down with a reason that names `acceptance-node-bot` and says the Node runtime
was not removed, and the folder must still be there. The driver then deletes the LaunchAgent, sends the removal again,
and waits for the job to succeed, the folder to go and the review to read "already absent". The run prints a second
`removal:` line with both job IDs. The Agent also reads the runner's own `/Library/LaunchAgents` and
`/Library/LaunchDaemons` on the way. The Linux leg does the same with a user service in `~/.config/systemd/user`.

## Running programs and the OpenClaw LaunchAgent in CI

A Mac has no `/proc`, so the Agent lists running programs with `sysctl` (`kern.proc.all`). For programs that run as
the Agent's own user it also reads the command line (`kern.procargs2`); a program of another user is listed by name only,
and no program's environment is ever read. With fewer than 20 programs visible, the scan reads as restricted, as it does on
Linux.

OpenClaw's gateway on a Mac is the LaunchAgent `ai.openclaw.gateway` in the user's `gui/<uid>` domain, with its plist at
`~/Library/LaunchAgents/ai.openclaw.gateway.plist`. The Agent asks `launchctl print` for the job's plist path, program
arguments, state and process, asks `plutil` whether the plist's `EnvironmentVariables.CLAWCTL_MANAGED` is `openclaw-v1`
(AI-Intune's marker; any other value or none means the user's own job), and checks that the running process starts the
same `dist/index.js` as the job. The `environment` block that `launchctl print` shows is skipped, so a gateway token in it
never leaves the Mac. KillMode, the restart count and drop-ins are systemd facts and stay empty on a Mac; the device page
names the LaunchAgent in place of the unit and leaves those rows out.

The macOS CI job runs these tests on the runner (`go test ./internal/probe` with `CLAWCTL_LAUNCHD_LIVE_TEST=1`). One starts
a child program and finds it by its command line. Another loads a stand-in gateway, a `dist/index.js` that only waits,
started by the runner's `node`, as the LaunchAgent `ai.openclaw.gateway`, then checks that the Agent reads the plist, the
marker, the process, the Node version and the folder's `package.json` version, that the process scan finds the same
process as the `openclaw` tool, and that a token placed in the job's environment is nowhere in what it reads. The test
removes the job when it ends, and it leaves a Mac alone that already has an `ai.openclaw.gateway` job.

## Installing OpenClaw as AI-Intune's LaunchAgent

The macOS Agent can install, upgrade and roll back OpenClaw as AI-Intune's own LaunchAgent `ai.openclaw.gateway`. It
says so in every check-in (`openclaw_launchd_v1`) when it runs as a signed-in user, not as root. The Hub sends a Mac an
OpenClaw job, from a profile assignment or a channel deployment, only while the Mac's latest check-in says so; until then
the assignment preview refuses with `OPENCLAW_LAUNCHD_CAPABILITY_UNCONFIRMED`, a deployment leaves the Mac out of its
plan, and a queued job waits. An OpenClaw version published before Macs were supported stays Linux only.

- **Gate.** The Agent writes the first LaunchAgent only when launchd has no such job and there is no plist. Otherwise it
  runs only a plist that carries AI-Intune's marker; a LaunchAgent with that label that the user or upstream's installer
  wrote is turned down, and AI-Intune only watches it. A port another program holds, a Mac without AI-Intune's Node
  runtime (`~/.local/share/clawctl/node-runtime/current`), a Node that does not meet the package's `engines.node`, or a
  `launchctl` it cannot read also turn the job down, before anything is written.
- **Stage.** The tarball is downloaded from the Hub and installed with AI-Intune's own `npm`, run by AI-Intune's Node,
  into `~/.local/share/clawctl/openclaw/releases/<version>`, and the release must print its version.
- **Switch.** The Agent boots AI-Intune's running gateway out and waits until its process has ended, snapshots
  `~/.openclaw/openclaw.json` and the database, sets `gateway.mode local`, points `current` at the release, writes the
  plist and bootstraps it. The plist runs AI-Intune's Node with the release's `dist/index.js` and the earlier gateway's
  arguments (`gateway --port 18789` on a first install), restarts the gateway if it exits, and logs to
  `~/Library/Logs/clawctl/openclaw-gateway.log`. Entries a person added to its `EnvironmentVariables`, such as a gateway
  token, are carried over and never logged; `CLAWCTL_MANAGED` and `PATH` are always AI-Intune's.
- **Verify.** The gateway must answer `/health` on its port within three minutes, `launchctl print` must show the job running from the
  release, the process launchd names must be AI-Intune's Node running that `dist/index.js` (read through
  `kern.procargs2`), and the release must print the target version.
- **Rollback.** If any check fails, the Agent boots the new gateway out, keeps its `openclaw.json` and database as
  evidence, puts the snapshot, `current` and the earlier plist back byte for byte, and loads the earlier gateway again
  and checks its health. A first install that fails leaves no LaunchAgent behind.
- **Remove.** Removing OpenClaw (device page, `clawctl-hub catalog remove openclaw`, or the operator API) boots
  AI-Intune's job out of `gui/<uid>`, waits up to a minute for the gateway to exit, deletes the plist and then
  `~/.local/share/clawctl/openclaw` with its rollback releases. `~/.openclaw` and the gateway's log stay. A LaunchAgent of
  the user's own with the same label is left loaded and in place; the removal is turned down only when it starts
  something in AI-Intune's folder. The Mac Agent says it can remove OpenClaw in every check-in
  (`package_removal_openclaw_v1`).

CI's macOS job runs `go test ./cmd/clawctl-agent` with `CLAWCTL_LAUNCHD_LIVE_TEST=1`. The test points AI-Intune's Node
runtime at the runner's `node`, serves stand-in OpenClaw tarballs from a test Hub, and runs the production executor with
real `npm`, `launchctl`, `plutil` and the real probe: a first install, an upgrade that keeps an entry added to the plist's
environment, and a release whose gateway never starts, which must be rolled back to the earlier one with the same plist
bytes and a healthy gateway. It removes the job when it ends and leaves a Mac alone that already has an
`ai.openclaw.gateway` job.

CI's plain macOS acceptance run (`go run ./ops/acceptance --agent build/clawctl-agent --openclaw-launchd ...`) then
proves the whole path through the Hub, as an operator would drive it. After the removal checks, the driver packs the
runner's own `node` and `npm` as a Node runtime release in the layout the Hub fetches from nodejs.org (the other five
platforms carry placeholders the Agent never unpacks; a Node built as a shared library, as Homebrew's is, also carries the
`lib/libnode*.dylib` it loads), and three stand-in OpenClaw releases, into the Hub's artifact
store beside `--db`, with a `tarball_url` on `acceptance.invalid` so the record says where they came from. It publishes
their standard manifests through the operator API's preview, then assigns a profile three times:

1. OpenClaw `2026.12.1`: the Node runtime job and then the OpenClaw job must succeed, the Hub's OpenClaw read
   (`GET /v1/operator/openclaw-installs`) must show that version running from AI-Intune's release on the runner's Node,
   from a report received after the job ended, and the gateway must answer `/health` on port 18789.
2. OpenClaw `2026.12.2`: the OpenClaw job must succeed and the same checks must name the new version.
3. OpenClaw `2026.12.3`, whose gateway exits at once: the job must fail, the gateway must still answer `/health`,
   and the Hub's next read must still name `2026.12.2`.

It then removes OpenClaw through the operator API: the review must say the LaunchAgent goes and name `2026.12.2`, the
removal job must succeed, the Agent's next report must find AI-Intune's OpenClaw folder gone, the plist must be gone,
`launchctl print` must no longer find the job, port 18789 must be free, and a file the driver wrote in `~/.openclaw`
must still be there.

The run prints an `openclaw:` line with the job IDs. It refuses a Mac where `ai.openclaw.gateway` is already loaded or
port 18789 is taken, and unloads the job it installed if the run ends before the removal. The Linux and Windows legs do not run it.

## AI policy helper in CI acceptance

The `--keyed-installer --ai-policy` run uses the Hub's install command to install the policy helper and
apply the `acceptance` role. It verifies that the administrator's Claude Code managed settings stay byte-for-byte
unchanged until a restore grant authorizes takeover, then checks both MCP lists on disk and the Hub's **In effect**
result. The `ai-policy:` lines record the LaunchDaemon state, run count and last exit code after the first apply
and after takeover. They also record SIP status, flags on `/Library/Application Support` and its `ClaudeCode`
directory, the settings file's owner, mode and flags before and after takeover, and the inbox owner and mode.
The run measures the time from inbox delivery to helper result for the assignment, grant and revocation.
Each must take at most 20 seconds. Revocation removes both MCP keys and the role file while preserving
`permissions`. The run records both file results, uninstalls the helper with `--purge`, verifies that the job,
plist, executable, configuration, state, status and inbox are gone and the Hub reports `not_installed`, then
deletes the test settings file and the `ClaudeCode` directory if it created that directory.

## Real-machine profile acceptance

On this checked-in Mac, preview a profile that contains only an exact Node runtime version,
and check that the target is darwin and that the package version and artifact digest are pinned. After assignment, check the
Node and npm run verification that the job reports. CI's macOS acceptance run above does this on a runner with the
runner's own Node; a Mac with a Node release fetched from nodejs.org still needs a result from a real Mac. Packaging and
cross-compiling on Linux are not real-machine acceptance.

The full default library still follows the direction the operator locked: 4 CLIs plus BAT, with pinned versions. Pinokio is
optional and is pinned only when a user chooses to assign it. This Node runtime acceptance does not mean the full
default library has shipped. Upgrades still need check + approve.
