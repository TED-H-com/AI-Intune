# Independent verifier: producer topology and failure domains

A Traditional Chinese original from 2026-12-12 is kept in [VERIFIER-TOPOLOGY.zh-TW.md](VERIFIER-TOPOLOGY.zh-TW.md); this English document is the current one.

> This document records the work from its P0 starting point in a private working note (not in this public repository) through 2026-09-13.
> First the producer topology was measured. Then the agent-03 fleet-peer runner went live. Finally the complete
> cross-failure-domain report entered the stable promotion gate. The job terminal state still uses only executor evidence. Do not confuse these two gates.

Measured on 2026-09-11. The live Hub at measurement time was `26dc534`. It was upgraded to `d1997d3` later the same day, and the topology facts did not change. Ledger: `~/.local/share/clawctl/clawctl.sqlite`.

## 1. What "independent" has to separate

A verifier is valuable because **it fails in different ways from the executor**, not because it runs
a command one more time. So "independent" is not an adjective. It is a table to answer row by row:

| What to separate | What is missed if it is shared |
|---|---|
| Process | An executor bug, panic, or OOM kill takes the verification step down with it |
| Host | A changed host, a full disk, a skewed clock, or a cgroup limit affects both sides at once |
| Credential | If one token is stolen, the attacker can both "do" the work and "say it is done" |
| Clock | The same skewed clock stamps both the executor's and the verifier's evidence |
| Network path | The same broken path silences both sides, and silence looks like nothing is wrong |
| Codebase | The same wrong idea of "what installed means" makes both sides answer wrong in the same way |
| Code path | Running twice in one program shares the same memory state and the same wrong premise |

A verifier that separates only the process and shares everything else can catch only "the executor crashed".
It cannot catch "the executor's definition of success is itself wrong". The second case is why this product exists
(`docs/PRODUCT.md` Foundation 2).

## 2. The starting topology: one domain

### 2.1 How evidence is produced

The executor runs the verification commands itself, in the same process, and then reports them:

* The rules and commands are in `cmd/clawctl-agent/openclaw_executor.go` (`unit_execstart`,
  `health`, `process_cmdline`, `version`, `rollback`, `stage`).
* `execDeps.verification` in the same file wraps the result in a
  `model.JobVerificationRequest`. `VerifiedAt` comes from `d.now()`, which is **the agent's own clock**.
* The report goes to `POST /v1/jobs/{id}/verifications` (`hub.agentRoutes` in `cmd/clawctl-hub/api.go`).
  Its boundary class is `nonOperatorAgent` (`nonOperatorRoutePolicies` in `cmd/clawctl-hub/operator_boundary.go`).

### 2.2 How the ledger records it

The INSERT in `Store.RecordVerification` (`internal/store/deploy.go`) **hardcodes** three provenance
columns, and it binds the write condition for the whole row to the job lease:

```sql
SELECT ?, job_id, machine_id, ?, ?, ?, ?, ?, ?, ?, ?, machine_id, ?, ?, 1, ?
  FROM jobs
 WHERE job_id = ? AND machine_id = ? AND lease_token = ?
   AND state IN (claimed, running, verifying)
```

* `producer_kind = 'executor_agent'`, `evidence_role = 'executor'`, and
  `authority = 'machine_bearer_lease'` (`JobVerificationProducerExecutorAgent`,
  `JobVerificationRoleExecutor`, and `JobVerificationAuthorityMachineLease` in `internal/store/deploy.go`).
* `producer_id` comes straight from `jobs.machine_id`. The caller does not supply it.
* The write requires **holding that job's lease**.

The last point is the key one. Today's data model is not "only the executor happens to write". It is
"**by structure, only the executor that holds the lease can write**". An independent verifier has no lease,
and it should never have one, so today it cannot write a single row. This is not an oversight. It is a door that has not been opened yet.

### 2.3 How the completion gate uses it

The gate in `Store.MarkSucceededIfVerified` (`internal/store/deploy.go`) requires at least one `trustedExecutor` row
(`producer_kind`, `evidence_role`, and `authority` all match, and `producer_id = jobs.machine_id`)
and `failed = 0`. In other words, **today's gate rests entirely on the executor's self-report**.

### 2.4 What the live ledger shows

Measured at 2026-09-12 07:38Z:

```
verification rows by provenance:
  kind=executor_agent   role=executor            authority=machine_bearer_lease prov=0 rows=32 failed=3
  kind=executor_agent   role=executor            authority=machine_bearer_lease prov=1 rows=5  failed=0
  kind=fleet_peer_agent role=independent_verifier authority=verifier_bearer      prov=1 rows=18 failed=0
executor producer_id == target machine_id: 37 / 37
independent rows: 18, covering 6 jobs, from 1 verifier
independent rules: openclaw.current_release, openclaw.gateway_http, openclaw.unit_state
independent rows with observed_digest set: 0
independent verified_at -> received_at delta: min 0s, max 6s
verification_assignments: 6
```

All 37 executor rows are still self-reports, and `producer_id` equals the machine under test in 100% of them. That will not change,
because it is exactly the question those rows answer. What changed is a new layer: the runner on agent-03 wrote 18 rows,
and their `producer_id` is the verifier, not the machine under test.

The 32 rows with `prov=0` were written by old binaries from before the provenance columns existed.
`provenance_recorded=0` separates "we know who wrote it" from "we only assume who wrote it". Do not merge them into one column.

(After the broken-machine drill at 09:31Z, there were 21 rows, 7 jobs, and 1 `failed` job. See §4.3.)

`observed_digest` is **empty in all 18 independent rows**, and it should be. Installed OpenClaw is an unpacked
directory tree, not the job's artifact, so no hash of it can equal the job's digest.
`EvaluateIndependentVerdict` counts a digest as `digest_mismatch` only when it is **present and different**,
so an empty value is never misjudged. It also means that `passed` for these 6 jobs compared no digest at all.
That is why the sentence on screen changed in `5ebedf7` (see §4.3).

These old rows also have no structured `observed_version`. At that time the version existed only in stdout, and the Hub does not parse it.
On 2026-09-13 a read-only comparison of 8 `current_release` rows in the production ledger found that each existing sample happened to match
its job's version. That was a measurement of the gap, not a product criterion. From verifier write schema v2, a passing `current_release`
must also report the version. Old rows stay empty after the migration, the read model lists them as `release_unreported`,
and the stable gate does not fill the value from stdout to let a promotion through.

The time delta for independent rows is 0 to 6 seconds, unrelated to the -81 seconds in §2.5. The fast clock belongs to agent-04,
and here agent-04 is **the machine under test**, not the producer. The producer is agent-03, and its clock agrees with the Hub.
This is exactly the case that "each producer carries its own clock, and ordering always uses the Hub's received_at" is meant to handle.

### 2.5 The negative time delta needs its own section

The minimum `verified_at → received_at` is **-81 seconds**: the time the agent reported is later than the time the Hub received it.
The data is not corrupt. agent-04's clock runs about 80 seconds fast and is not synchronized (a known issue). This means:

**A time the agent reports about itself cannot be used for ordering or for judging freshness.**

Today there is only one producer, so this affects only the display. Once there is a second producer,
"the executor says it installed at 12:00, and the verifier says it saw the old version at 11:59" becomes a contradiction that **cannot be interpreted**,
unless each piece of evidence carries its own producer clock and ordering and freshness always use the Hub's `received_at`.
The contract must say this from the first day. It cannot wait until the problem appears.

## 3. What is shared today

| What to separate | Today | Notes |
|---|---|---|
| Process | ❌ Shared | The same `clawctl-agent` process verifies right after it executes |
| Host | ❌ Shared | Verification commands target the local systemd, `/proc`, and `127.0.0.1` |
| Credential | ❌ Shared | The same per-machine bearer, plus the same job lease |
| Clock | ❌ Shared | `VerifiedAt = d.now()`, the agent's own clock |
| Network path | ❌ Shared | The same agent-to-Hub Tailnet connection |
| Codebase | ❌ Shared | Rules and verdicts live in the same binary |
| Code path | ❌ Shared | The next step in the same execution flow |

All seven are shared. So today's `verification_results` should be read as
**"the executor's structured self-report about its own work"**. It has value: it is much better than nothing, and the 3 failed rows
did stop something. But it is not a second pair of eyes. `independent_verifier=false` in the DTO is
an accurate description, not a conservative setting.

## 4. Candidate independent domains

None of the four options below needs anything bought or installed before it can be evaluated. Each column answers "does this option separate it?"

| | A. Same machine, different unit | B. Another fleet machine | C. Prober built into the Hub | D. AWX/AAP job |
|---|---|---|---|---|
| Process | ✅ | ✅ | ✅ | ✅ |
| Host | ❌ | ✅ | ✅ | ✅ |
| Credential | ✅ | ✅ | ✅ | ✅ |
| Clock | ❌ | ✅ | ✅ | ✅ |
| Network path | ❌ | ✅ | ✅ (goes in over the Tailnet instead) | ✅ |
| Codebase | ❌ | ❌ | ❌ | ✅ |
| Code path | ✅ | ✅ | ✅ | ✅ |
| New infrastructure | None | None | None | Needs AWX/AAP |
| Main drawback | Separates almost nothing | The same idea of "what installed means" | The Hub becomes a producer itself, and hub-01 is also a managed endpoint (§14.19) | Highest build cost |

Details that cannot be ignored:

* **B's network direction (corrected after measurement on 2026-09-11).** This item used to say "use a coordinate visible
  from outside, such as the gateway `/health`". The measurement showed that sentence was wrong. **The OpenClaw gateway listens only on `127.0.0.1:18789`**
  (measured on both hub-01 and agent-04, one listener each on the IPv4 and IPv6 loopback), so the Tailnet cannot see it.
  On the Tailnet, the machines expose only port 22, and Tailscale SSH answers it. So the only workable path for B is
  **to look from inside over Tailscale SSH**, not a pure network probe. It also means that B's rules look almost the same as D's (AWX/AAP runs Ansible
  over SSH). The only difference is that B does not separate the codebase. B is a cheap version of D, not a different kind of thing.
* **B's reachability (measured on 2026-09-11).** Peer-to-peer Tailscale SSH **works**.
  From agent-03, both `example-user-b@100.64.200.5` (agent-04) and `example-user@100.64.200.2` (hub-01)
  answer, with no ACL change. ⚠ The wrong user gets `Connection closed by <ip> port 22`.
  That looks a lot like an ACL refusal, but the user is simply wrong (see the same trap in `fleet-ssh-and-arch`).
  Confirm the user before you draw a conclusion. Do not rule this topology out because of one closed connection.
* **What B can see (measured from agent-03 against agent-04 on 2026-09-11).** B can see three things: the release path
  that the `openclaw/current` symlink resolves to (the version actually installed, answered by the file system, not by the agent's self-report),
  whether the gateway answers on `127.0.0.1:18789`, and the unit's `ActiveState`, `SubState`, and `MainPID`.
  The first two are meaningful. The third is the weakest: under §1, `active/running` is not a work result, so it can be reported only as a rule of its own,
  never as a pass. This machine cannot see the artifact digest. A peer sees the unpacked release directory,
  not the artifact tarball, so `observed_digest` should stay empty (the contract allows it, and an empty value never counts as a clash).
  Do not fill in a hash that can be computed but means something else.
* **C's self-verification problem.** When the Hub verifies hub-01's work, it verifies the host it runs on (§14.19).
  Verifying hub-01's work with C is not independent. Verifying the other three machines is.
* **D separates the codebase.** It is the only option that can catch "both sides answer wrong in the same way", and the only one that needs new infrastructure.
* **agent-01 is not on any option's producer list.** It has never checked in, and it stays in the denominator on purpose.

A private working note (not in this public repository) already set the order: **finish the contract, fixtures, and scenario tests
first, then decide whether to connect AWX/AAP**. Those tests were completed with `d1997d3`.

### 4.1 What was chosen (2026-09-11)

**B (another fleet machine, `fleet_peer_agent`). In the first phase it only observes and does not enter the deployment gate.**

The reason to observe first is in §6. Until real machines have measured "what it will stop, and what it will stop by mistake",
wiring independent evidence into the gate only puts an unmeasured criterion on the promotion path. Both measurements were completed in §4.3,
and from 2026-09-13 it is part of stable promotion. The job completion gate in `Store.MarkSucceededIfVerified` is still unchanged.

The first problem the runner has to solve is **how it knows which job to verify**. The verifier plane originally had a single route,
`POST /v1/verifications`, and could not read jobs. §4.2 has the answer. §4.3 describes the runner itself.
It has existed since `5ebedf7` and has already written evidence on real machines.

### 4.2 Assignment: how the runner knows which job to verify (chosen 2026-09-12)

Do not choose either of the two paths that used to be written here:

* **Give the runner an operator `view` grant as well, so it can read the job list.** Measurement showed that this path is worse than expected.
  The human-principal gate in `internal/operatorauth/operatorauth.go` refuses tagged nodes,
  and it also refuses nodes without a `UserProfile.LoginName`. `tailscale status --json` shows that no node in this
  tailnet has a tag today, and every node is owned by `operator@example.com`. So this path works today only
  because a daemon borrows a person's identity. The moment the fleet is tagged correctly, it breaks.
* **Add a "list the jobs I am eligible to verify" route to the verifier plane.** A job ID is 16 bytes from
  crypto/rand (`newID()` in `internal/store/store.go`), so a stolen verifier
  bearer is nearly inert today: it cannot guess job IDs. An enumeration route is exactly the step that turns it from inert into dangerous.
  The separation rule allows **the whole fleet minus one machine**, and that is exactly what this route would hand over.

The third path was chosen: **assignment**. The operator names which verifier should look at which job, and the verifier plane
can read only the jobs assigned to it. A stolen bearer can then see exactly what the operator
already meant to hand it, and nothing more.

It lives in `verification_assignments` (`assignment_id`, `job_id`, `verifier_id`, `assigned_at`,
`assigned_by`) and three routes: `POST /v1/operator/verifiers/{id}/assignment-preview` and
`POST /v1/operator/verifiers/{id}/assignments` (both exact `operate`), and
`GET /v1/verification-assignments` (verifier bearer). Four design decisions are worth writing down:

1. **No state column.** A fleet-peer assignment is "done" when the same `job_id` and
   `verifier_id` pair has received all three exact rule IDs after that assignment's `assigned_at`. One rule repeated three times does not count as three,
   and two producers that each send half cannot be combined. For other verifier kinds, which do not grant the gate, one row of evidence is still enough.
   There is no claimed_at, lease, or expiry, so there is no whole lifecycle that can drift away from the facts. This is the same rule as
   "Self-reports are not evidence" in `PRODUCT.md` Foundation 2: no column can be declared complete.
2. **An assignment is handed out only after the job reaches a terminal state.** Under the freshness rule in §5 item 3,
   evidence produced before the executor finishes is stale by definition. So the Hub does not hand it out; otherwise it would only mass-produce rows that are guaranteed to be stale.
   The assignment itself can be made early. "Verify this job after it lands" is valid, and the job page shows what it is waiting for.
3. **An assignment carries no commands.** The rules are compiled into the verifier's own program. A verifier that runs commands sent by the Hub
   is not a second judgment. It is a remote execution channel controlled by a single bearer. So `commands_supplied_by_hub`
   is part of the policy and goes into the preview digest. Changing it invalidates every old preview.
4. **Gate authority is tied to the kind.** `grants_deployment_gate` is in the policy, and only one kind grants it:
   `fleet_peer_agent=true`, `external_job_runner=false`, `hub_prober=false`. It grants only stable
   promotion, not the job terminal state. Not a word of `Store.MarkSucceededIfVerified` changed.

The assignment section of the job page has four mutually exclusive states: `reported`, `producer_revoked`, `waiting_for_job`, and
`awaiting_report`. They exist so that the `absent` verdict can tell "nobody was assigned"
apart from "someone was assigned but has not reported yet". The two look the same on screen but mean opposite things.

### 4.3 Runner: `clawctl-agent verifier` (`5ebedf7`, live on agent-03 since 2026-09-12)

The second pair of eyes finally has a program. It shares one binary with the agent, but it uses a different credential
and asks a different question:

```
clawctl-agent verifier --hub URL --token-file T --targets F [--dry-run]
```

`--token-file` is a 0600 file that holds only the verifier bearer. **Nothing is inherited from the agent configuration.**
`agent.json` is multi-line JSON and cannot even pass the format check in `readSecretFile`, so sharing it by accident
is ruled out by structure. `--targets` belongs to this verifier alone. It maps machine_id to ssh destination.
The Hub does not know, and does not need to know, how the runner reaches that machine.

It runs once and exits. **Running it on a schedule is systemd's job.** A verifier that schedules itself grows a whole lifecycle of claims,
leases, and expiry that has nothing to do with evidence, and that is exactly what the assignment table in §4.2 deliberately leaves out.

#### Three rules, compiled into the binary

| rule_id | What it measures remotely | Pass condition |
|---|---|---|
| `openclaw.current_release` | `readlink ~/.local/share/clawctl/openclaw/current` | Points to `releases/<single version segment>`, and puts that version segment in the structured `observed_version` |
| `openclaw.gateway_http` | `curl -w '%{http_code}' http://127.0.0.1:18789/health` | The status code is `200` |
| `openclaw.unit_state` | `systemctl --user show openclaw-gateway.service -p LoadState -p ActiveState -p SubState -p NRestarts` | `ActiveState=active` and `SubState=running` |

All three go over SSH, because the gateway listens only on `127.0.0.1:18789` and the Tailnet has no service to probe (measured in §4).
All three commands are **single-line POSIX sh**. They go into the evidence's `command` field unchanged and with shell quoting.
Evidence that a third person cannot paste back into a terminal and rerun is only a claim that asks to be believed.

`openclaw.gateway_http` **judges only the status and does not read the body**. The gateway's `{"ok":true}` is what it says about itself.
"It answers 200 on that port" is the observation. This is what `PRODUCT.md` Foundation 2 looks like in this program.

`openclaw.unit_state` splits the output into `key=value` lines and does not rely on position. `systemctl show` returns properties in **its own order**,
not the order of the `-p` flags. The drill measured this directly: hub-01 and agent-04 answered starting with `LoadState`, agent-02 answered starting with
`NRestarts`, and both orders are in the ledger.

`observed_digest` always stays empty. §2.4 gives the reason. Only a passing
`openclaw.current_release` rule reports `observed_version`. The Hub refuses a version on any other rule or on a failed row.

#### Unobserved is not a verdict

SSH cannot reach the machine, the remote machine lacks curl or systemctl, or the machine is not in `--targets`. In all three cases the runner **writes no evidence**.
The assignment stays "handed out, waiting for a report", and the command exits non-zero and says what to fix. Writing unobserved as `failed`
would let a healthy machine's network problem contaminate the promotion decision.

Measurement is also **all or nothing per job**: if one of the three rules is unobserved, the runner sends no rows at all. The transfer itself still
POSTs row by row, so if the connection drops partway, the Hub may receive only part of it. That is why the assignment completion rule also requires
all three exact rule IDs from the same producer. A partial report keeps appearing in the polling list and does not pretend to be done.

#### What the first real-machine drill measured

The verifier `agent-03 peer verifier` (`fleet_peer_agent`, failure_domain = agent-03)
verified 6 finished jobs on hub-01, agent-04, and agent-02 from agent-03. All 18 rows of evidence passed:

| Machine under test | `openclaw/current` | gateway | unit |
|---|---|---|---|
| hub-01 | `releases/2026.6.6` | `200` | `active/running`, restarts 2 |
| agent-04 | `releases/2026.5.26` | `200` | `active/running`, restarts 0 |
| agent-02 | `releases/2026.5.20` | `200` | `active/running`, restarts 0 |

**The three machines run three different versions**, and this is the first time something other than the machines under test said so.

The transfer-failure path also ran on real machines. With targets pointed at an unreachable address, all three rules printed
unobserved, no row was written, the command exited 1, and the assignment stayed `awaiting_report`. After the address was corrected, one more run completed it.
The second run **handled only that one job**, because "done" is derived from evidence and jobs that already reported do not appear again.

#### Two defects the drill caught along the way

* The `passed` sentence used to say 「而且 digest 與這張工作單相同」 ("and the digest matches this job"). Rows that report no digest also
  land on `passed`, so the sentence described "not compared" as "compared and equal". Web and CLI both changed it.
  The console now says "no row's digest conflicts with this job" (zh-Hant: 「沒有一列的 digest 與這張工作單相衝突」),
  and the CLI says "with no digest conflicting with this job".
* Every successful assignment wrote **two** audit rows. The store recorded one in its own transaction,
  but the returned result did not carry `Audited`, so the fallback in the service layer added another.
  `verifier revoke` had the same shape. Both now set the field in the result constructor.
  Audit seq 56–65 in the live ledger keep those duplicate rows, because an append-only ledger is never edited after the fact.
  From seq 66 the rows have the fixed shape.

#### How it runs on a schedule now (agent-03, 2026-09-12)

It does not use `ops/upgrade-agent.sh`. That script **changes the agent version**: it replaces the
`clawctl-agent` binary and the three units (agent, hermes, and openclaw) together, then restarts the agent.
Attaching the verifier to it would push agent-03's agent from `fb0e269` to the latest version just to install a second pair of eyes,
and make agent-03 the only machine in the fleet on a different version. That is a separate decision and should not ride along with this one.

So the verifier is an installation of its own, fully separate from the agent plane:

| Item | Location |
|---|---|
| binary | `~/.local/bin/clawctl-verifier` (arm64, built from the same source as the agent but a separate copy) |
| unit | `~/.config/systemd/user/clawctl-verifier.service`, `Type=oneshot` (source: `ops/clawctl-verifier.service`) |
| timer | `~/.config/systemd/user/clawctl-verifier.timer`, `OnCalendar=*:0/15` (source: `ops/clawctl-verifier.timer`) |
| bearer | `~/.config/clawctl/verifier.token`, `0600` |
| targets | `~/.config/clawctl/verifier-targets.json` |

`clawctl-agent.service` was not touched at all. It is still `fb0e269`, `active/running`, restarts 0.
Both unit files have sources in the repository (`ops/`) that are byte-identical to the two copies on the machine, and
`TestVerifierUnitKeepsTheSecondPairOfEyesSeparateAndScheduled` pins their content contract.
**The cost needs to be stated plainly.** What is checked in is the content, not the install step. No script installs them,
so the next verifier version change needs a manual scp plus `daemon-reload`.
Folding it into the fleet upgrade flow has not been done yet.

⚠ The timer uses `OnCalendar`, not `OnUnitActiveSec`. The first version used `OnBootSec` plus
`OnUnitActiveSec`, and after installation `NEXT` in `list-timers` was empty. `Persistent=` works only for
calendar timers and is silently ignored with monotonic timers. That means a run missed while the machine was off
would never be caught up, and the assignment would sit at "waiting for a report" with nobody knowing why. Only after the switch to `OnCalendar=*:0/15`
did `NEXT` have a value, and it was seen running by itself at 09:30:08Z (nobody started it).

⚠ On this machine, `journalctl --user -u clawctl-verifier.service` returns "No journal files were
found." That **does not mean there is no output**. The user has no journal file of its own, and the messages land in the system journal.
To read them, use `journalctl _SYSTEMD_USER_UNIT=clawctl-verifier.service`. On the same machine,
`clawctl-agent.service` behaves the same way, so this is an existing condition, not something this installation caused.

#### Making it say "wrong" once (2026-09-12 09:31Z, agent-04)

Before this, it had proved only one thing: when everything is normal, it can say so. As evidence, a verifier that always says OK
is the same as no verifier, so a failure was caused on purpose.

On agent-04, `systemctl --user stop openclaw-gateway.service` stopped the gateway. A job the runner had not verified was then assigned
(`a35906a30b9f635c61c552f4ba1a9c05`, which the executor itself reported as `succeeded`), the runner ran, and the service was started again.
From the stop until it answered `200` again took about 32 seconds in total (09:31:46Z to 09:32:18Z).

| rule | Result | What it measured |
|---|---|---|
| `openclaw.current_release` | Passed | `current=releases/2026.5.26` (the stop did not affect the symlink) |
| `openclaw.gateway_http` | **Failed** | `http_code=000` |
| `openclaw.unit_state` | **Failed** | `LoadState=loaded` `ActiveState=inactive` `SubState=dead` |

All three rows have `exit_code` `0`. These are **observed bad news**, not unobserved results. So the job's independent verdict
is `failed`, while the executor evidence for the same job is still `succeeded`. For the first time, something other than the machine under test
said "it reports success, but it is not running now".

⚠ The recovery measured a window that produces false failures. Right after `systemctl --user start`, the unit is
`active/running`, but the port needs **about 20 more seconds** to answer `200` (`000` at t+5, t+10, and t+15 seconds,
and `200` only at t+20 seconds). A repeat on agent-04 on 2026-09-13 had the unit active/running throughout, HTTP still `000` at t+13,
and `200` at t+15.

So when it joined the gate, a narrow settling policy was chosen. Only when the unit is already active/running, the gateway is observable but
has not passed, and all three rules are observable, does the runner retry the gateway every 5 seconds, for at most 30 seconds. An inactive unit
records a failure at once. If a retry becomes unobserved, the runner sends no rows at all. This absorbs the normal 15–20 second startup window from both measurements,
but it does not rewrite a stopped service, an SSH failure, or a missing tool as a pass. `unit_state` and `gateway_http` remain two separate
rules, because active/running by itself is not a work result.

#### Joining the stable promotion gate (2026-09-13)

Stable promotion requires a complete fleet-peer report for every effective successful canary job, and
the structured version from `current_release` must equal the exact OpenClaw version that the canary deploys.
The gate has eleven states: `unassigned`, `awaiting_report`, `incomplete_report`, `producer_revoked`,
`digest_mismatch`, `release_mismatch`, `stale`, `failed`, `canary_not_succeeded`, `release_unreported`, and `passed`.
The denominator of the score is every machine in this canary. A machine whose canary job did not succeed (excluded, no job opened, failed, or not finished) is listed as `canary_not_succeeded`, and the next step is to fix it and rerun the canary.
Web, JSON, and CLI all show the job, state, and next step for each machine. The Hub does not parse stdout to guess the version. When an old verifier reports no version,
the next step is to upgrade it and assign again. When the version is wrong, the next step is to fix it and rerun the canary. The job terminal state still depends only on the executor, because a verifier assignment reaches the runner only after the terminal state.
Putting this requirement into `Store.MarkSucceededIfVerified` would deadlock.

The latest assignment requires a new complete report, and an old pass does not carry over. A failure, digest clash,
or release mismatch received after an effective assignment cannot be washed out by assigning again. The canary must be rerun. A stale result, or a field missing because the verifier is old,
can be verified again by a new assignment after the upgrade. The gate uses only the Hub's
`received_at` and excludes rows after the evaluation instant. `reported_verified_at` grants no authority to promote.

The deployment order is fixed. Upgrade the Hub first (it creates the `observed_version` column and accepts only write v2). Then replace the verifier
runner on agent-03 on its own. In the short window when the two versions disagree, a POST returns an explicit 400, the assignment stays awaiting or unreported, and no compatibility helper
fills the value from old stdout. Stable promotion can pass only after the new runner's first complete report.

## 5. What the contract must guarantee whichever option is chosen

These rules do not depend on who the producer is, so they can be set now, and they should be:

1. **The two credentials are not interchangeable.** A machine bearer cannot write `evidence_role='independent_verifier'`.
   A verifier credential cannot write an executor row and never gets a job lease. The store's write
   condition must enforce this, not an if in a handler. The executor side already works this way today (§2.2).
2. **Evidence is bound to the exact operation, attempt, and target.** An independent verification row must name the job, that attempt,
   and the artifact digest it actually observed. `current_release` also carries a structured version. A digest or version that does not match has its own state,
   `digest_mismatch` or `release_mismatch`, which is neither a fail nor a pass.
3. **The two time coordinates travel separately.** Each producer carries its own clock, and ordering and freshness always use the Hub's
   `received_at`. The -81 seconds in §2.5 is the reason.
4. **`unknown` is not a pass.** No independent evidence, stale evidence, a digest mismatch, a version mismatch, an unreported version,
   and a revoked verifier must each be a **distinct** typed state. They cannot be merged into one "did not pass", and they can never count as a pass.
5. **Keep the `provenance_recorded` split.** "We know who wrote it" and "we only assume who wrote it" cannot share a column.
6. **Nobody flips the boolean.** `independent_verifier` is computed from the number of live independent producers for the job.
   If no producer has written a row, it is `false` by itself. If one has, it is `true` by itself.
   There is no "decide to flip the flag" action, so nobody can flip it to make things look good.

### 5.1 Where the six rules live now (`d1997d3`, live since 2026-09-11)

| Rule | Where it is implemented | Status |
|---|---|---|
| 1 Credentials are not interchangeable | `verifiers` and machine credentials are two tables with two sets of hashes. The isolation condition is in the INSERT…SELECT WHERE of `RecordIndependentVerification` (`verifiers.failure_domain <> jobs.machine_id`), not in an if in a handler | Done |
| 2 Bound to the exact operation and target, digest, and version | Each row carries the job ID and `observed_digest`. `current_release` also carries `observed_version`. The Hub makes both the digest and the version comparison, and a mismatch is its own mismatch verdict | Done. An attempt ID still does not exist in the job model and is not faked |
| 3 Two separate time coordinates | `reported_verified_at` (self-reported by the verifier) and `received_at` (Hub) are stored in separate columns. Liveness and the `stale` decision use only the latter | Done |
| 4 `unknown` is not a pass | Eight verdicts in a fixed priority order: `absent`, `producer_revoked`, `digest_mismatch`, `release_mismatch`, `stale`, `failed`, `release_unreported`, `passed`. The six other than `failed` and `passed` are each a separate state, and none of them is a pass or a rule failure | Done |
| 5 The `provenance_recorded` split | Independent rows always write `provenance_recorded=1`. `producer_kind`, `producer_id`, and `verifier_id` come from the `verifiers` row itself, not from a column default | Done |
| 6 The boolean follows the evidence | `independent_verifier` is computed from the live producer count. The strict client now accepts two self-consistent shapes (a live producer exists, or every producer is revoked) and refuses a body whose flag and row count contradict each other. Fail-closed did not loosen. Only what it checks changed, from "always false" to "must be self-consistent" | Done |

Since 2026-09-12 the live ledger has independent evidence, so `independent_verifier` computes to `true` for verified jobs
and is still `false` for the rest. Both values are computed; nobody decides them.
`Store.MarkSucceededIfVerified` still accepts "one trusted executor row, zero failures". Only stable promotion additionally requires
a complete fleet-peer report for every effective successful target of the latest canary.

## 6. What cannot be done yet

* Do not build a "verified" UI first.
* Do not rename the executor's self-report to verified, current, or healthy.
* Do not treat `unknown` as a pass to make the gate look good.
* Do not treat `independent_verifier` as a flag that can be flipped. It is computed from the live producer count, so it cannot be flipped in the first place.
* Do not split Tenant administration > Verifiers into a read-only page. The list, detail, registration, and revocation shipped together.
  Keeping only half of them goes back to "you can see it, but you must go back to typing commands". That is a half-finished product, not parity.
* Do not put independent evidence into the job completion gate. An assignment is handed out only after the job reaches a terminal state. If the job waited for the assignment in turn,
  it would deadlock. Independent evidence takes part only in stable promotion.
* Do not let rows from `external_job_runner` or `hub_prober` grant the stable gate. In this version only the measured
  `fleet_peer_agent` kind can. The kind-specific `grants_deployment_gate` is a contract, not a UI hint.
* Do not widen the 30-second settling into a general retry. Wait only when the unit is already active/running and the gateway is still observable.
  An inactive unit fails at once, and anything unobserved stays pending. The number comes from two measurements of 15–20 seconds.
* Do not let the Hub send the runner its rules. `VerificationAssignmentsResponse` has no rule, command, or digest
  field, and it must never grow one. A verifier that runs commands sent by the Hub is not a second judgment.
  It is a remote execution channel controlled by a single bearer.
* Do not let the runner write unobserved as `failed`. An SSH failure is the runner's problem, not the problem of the machine under test.
