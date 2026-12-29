# SPEC — AI-Intune / clawctl

A Traditional Chinese original from 2026-12-12 is kept in [SPEC.zh-TW.md](SPEC.zh-TW.md); this English document is the current one.

> This document answers "how does it work technically".
> Why we build it is in [PRODUCT.md](PRODUCT.md). The schedule and the open questions are in private working notes, not in this public repository.
>
> **Document precedence:** The field measurements, the debate conclusions, and the three model proposals are private working notes, not in this public repository. This document is the public specification here. When they conflict, those unpublished measurement notes win over this document. Measurements overturned several core assumptions from the debate, and this document has been rewritten in those places.

---

## 0. Seven things to know before you read this spec

These seven items are where the constraints of the whole design come from. They are not style preferences. Each one has a chain of design decisions that exist because of it.

1. **The pain is "I don't know", not "I can't press the button".** Observation comes first. Control can arrive a month later and nobody minds, and the observation half cannot break anything.
2. **Self-reports do not count.** If something can say that it is fine, its word cannot be evidence.
3. **OpenClaw's `status='ok'` does not mean the task succeeded.** In measurements, 64% of `ok` rows describe a failure (PHASE0 §1.2, private working notes, not in this public repository). So health has two layers, L1 liveness and L2 outcome, and the first version does not automate L2.
4. **The Agent runs as the user, not as root.** Every CLI credential is `0600` and belongs to that user, and **the user is different on every device** (`example-user` / `ubuntu` / `opc` / `example-user-b`).
5. **The denominator is 5 Linux devices plus 4 Windows devices, not 30.** "About 30" is the number of agents. The number is small enough that many distributed designs become overengineering. See §0.1.
6. **This does not start from zero.** An inventory single source of truth (`bat-servers.ps1`) and a working health monitor (`bat-connect.ps1`) already exist. This project adds **persistence, history, cross-device correlation, and an agent that lives on Linux**.
7. **The complexity ceiling is what one person can fix alone at midnight.** This is a hard architectural constraint, not a slogan. Any design that makes the maintainer afraid to touch it is wrong, however correct it is.

### 0.1 What a denominator of five devices changes

| Original design | The reality of 5 devices |
|---|---|
| Batched rollout with `batch_size=5` | **The first batch of a new deployment is 1 device.** When `batch_size` is omitted, the later batches are 1 device too. An explicit 2–5 sets only the size of each later batch. After the Hub judges the canary `succeeded`, the deployment pauses, and an explicit Continue is needed to open the next batch |
| A scheduler for ten tickets | 5 devices with one agent at a time on each, so peak concurrent use is at most 5. **With 10 tickets for 5 devices, contention over tickets most likely does not exist**. The gate will almost certainly never pass, and that is good news |
| PostgreSQL, distributed locks, queues | All overengineering. One SQLite file and one process |
| "3 of 30 failed" | "1 of 5 failed", but you must see the name of that 1 device at once |

**A small denominator does not mean a small problem.** At the time of measurement, the Claude sign-ins on all four remote devices **had expired** (137 days / 68 days / 13 days / just expired). The disk on agent-01 was 97% full, and its own agent had shouted URGENT three or more times in a row without anyone noticing. **The problem is not scale. It is visibility.**

---

## 1. Product definition

See [PRODUCT.md](PRODUCT.md). On the technical side you only need to remember this one shared pipeline. **Every item in the left menu is this pipeline, and there is no second one:**

```
assign desired state → create jobs → run in batches → verify independently → report results → handle exceptions
```

`Update` only changes the target version of a group. That one sentence removes half of the backend work.

The shared control-plane contract is in [CONTROL-PLANE-CONTRACT.md](CONTROL-PLANE-CONTRACT.md): **an operation has exactly one executor, but it needs evidence from two different failure domains, the executor side and the endpoint side**. The target normal path is that Web and CLI share one operator application service and API. Neither may write the database directly or compute success on its own. [API-SURFACE.md](API-SURFACE.md) lists each capability that has not moved yet, and a transitional state is not written up as done.

---

## 2. Architecture

### 2.1 Three roles, and none does another's job

| Role | Who | Responsibility | Explicitly does not |
|---|---|---|---|
| **Read and explain** | AI agent (human in the loop) | Reads evidence, writes plain language, gives recommendations | Does not set status colors and does not schedule jobs |
| **Act** | `clawctl-agent` (Go static binary) | Observes, runs jobs, runs verification | **Does not judge its own health** |
| **Judge life and death** | Hub | Collects evidence, computes state, issues jobs | Does not touch the data plane |

> The Agent reports **facts** (times, exit codes, file contents, whether a process exists). The Hub produces **verdicts** (Online / Degraded / Unreachable).
> The Agent must never write `status='Online'`. That would be a self-report.

### 2.2 Data flow

```
                      ┌──────────────────────────────────┐
   Browser ─────────▶ │  Hub                             │
   clawctl CLI        │   registry (denominator)         │──▶ Secret store
                      │   desired state · revision       │    (stores only secret_ref)
   Telegram ◀──────── │   jobs · evidence · verdicts     │
        ▲             │   daily notification             │
        │             └────────────────▲─────────────────┘
        │                              │
   healthchecks.io                     │  ⚠ only the Agent opens outbound connections
   (external dead man's                │     HTTP over Tailscale/WireGuard
    switch, not the Hub)               │     no inbound control port on the device
                      ┌────────────────┴─────────────────┐
                      │  Linux machine                   │
                      │   clawctl-agent (system unit,    │
                      │     explicit User=)              │
                      │    ├── adapters (read-only first)│
                      │    └── watchdog                  │
                      │   OpenClaw + gateway             │
                      │   claude / codex / grok / agy    │
                      │   bat-server ── tailnet ── BAT   │
                      └──────────────────────────────────┘
```

**Three hard rules:**

- **When the Hub is down, work that is already running on a device is not affected.** The Agent is pull-based. When the Hub comes back, the Agent keeps pulling the same revision.
- **Devices open no inbound control port.** There is no such thing as "the Hub connects in".
- **The Hub is not on the data plane.** BAT has a known tension with this rule. See §7.3. The first version chose not to build it.

### 2.3 Where the Hub runs

**The Hub must not run on a device it manages.** This is the mistake everyone makes by default. Everyone installs it on the GPU machine they know best. When that machine dies, they lose the service and the ability to know that the service died, at the same time.

- Settings shows the Hub's hostname
- If the Hub's hostname appears in the registry of devices that are not retired, **the Dashboard shows a persistent warning**
- The dead man's switch (healthchecks.io or an equivalent) must be outside the Hub

### 2.4 Which identity the Agent runs as (measured, not preferred)

**A systemd system unit with an explicit unprivileged `User=`, the same user as OpenClaw.**

Reason (PHASE0 §2.6, private working notes, not in this public repository): every CLI credential is `0600` and belongs to that user. A root daemon can read them (root can read anything), but that is an unneeded expansion of privilege, and telling "which account is in use now" needs the user's session context anyway. The unit is a system unit so that the system manager applies `ProtectSystem=strict` and `ProtectHome=read-only`. A user manager can skip them.

⚠️ **Run `loginctl enable-linger <user>`.** The Agent manages Hermes, OpenClaw, and BAT as user services of that user. Without linger, the user manager stops when the user logs out, and those services stop with it, while the device itself is fine. `ops/install-agent.sh` enables linger and starts the user manager in its own step (`user manager persistence`), before it starts the Agent service. It is a step, not a footnote.

### 2.5 systemd unit

This is `ops/clawctl-agent.service` with most of its comments left out. `ops/install-agent.sh` and `ops/upgrade-agent.sh` fill in the `@@...@@` placeholders before they write the unit to `/etc/systemd/system`.

```ini
[Unit]
Description=clawctl agent (fleet observation)
After=network-online.target
Wants=network-online.target
After=user@__CLAWCTL_AGENT_UID__.service
Wants=user@__CLAWCTL_AGENT_UID__.service

[Service]
Type=notify
NotifyAccess=main
User=@@CLAWCTL_AGENT_USER@@
Environment=HOME=@@CLAWCTL_AGENT_HOME@@
Environment=XDG_RUNTIME_DIR=/run/user/@@CLAWCTL_AGENT_UID@@
Environment=DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/@@CLAWCTL_AGENT_UID@@/bus
ExecStart=@@CLAWCTL_AGENT_BIN@@
Restart=always
RestartSec=5
WatchdogSec=90

# ⚠ Without this line, a kill during an install leaves orphan wget/tar processes holding files
KillMode=control-group

NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=read-only
ReadWritePaths=@@CLAWCTL_AGENT_HOME@@
PrivateTmp=false          # reads the auxiliary clues in /tmp/openclaw/
RestrictSUIDSGID=true
LockPersonality=true

CPUQuota=20%
MemoryHigh=224M
MemoryMax=256M

[Install]
WantedBy=multi-user.target
```

`ReadWritePaths` names only the agent user's home, as one mount. An approved disk quarantine renames items inside the home into `~/.local/state/ai-intune/quarantine`, and the kernel refuses a rename across mounts. `ProtectHome=read-only` keeps other users' homes, `/root` and `/run/user` read-only. `install-agent.sh` and `upgrade-agent.sh` render the home from the account's passwd entry: they stop before any change when `HOME` differs from it or the account does not own the resolved directory.

`WatchdogSec` **trusts only the heartbeat goroutine**. Heartbeat and job execution are two separate goroutines. When the job goroutine deadlocks, the heartbeat must still be able to report "I have been stuck in phase Y of job X for N seconds". The watchdog must not kill the whole unit so that it looks like a normal restart.

### 2.6 Why the Agent is a Go static binary

**When it upgrades a CLI written in Node, it must not take itself down too.**

- It does not depend on Node, Python, OpenClaw, or any CLI that it manages
- **It reads SQLite with a built-in library and does not shell out to `sqlite3`.** Measurements found that hub-01 does not even have `sqlite3` installed (PHASE0 §1.5, private working notes, not in this public repository)
- It upgrades itself twice a year with `ops/upgrade-agent.sh` or Ansible, **not through jobs**. Upgrading the Agent with a job is moving the ladder while you stand on it

---

## 3. Health model (the only truly original part of this project)

### 3.1 Why one light is not enough

Measured result: OpenClaw does have a success signal, but **it means "the agent's turn ended normally and produced text", not "the task goal was reached"**.

- Of the latest 400 rows with `status='ok'`, **257 (64%) have a summary that describes a failure**
- `agent-04-heartbeat` **successfully reported its own failure 12 or more times in a row**, while `consecutive_errors` stayed at 0

**This is the false green light that Foundation 2 predicted, and it is already in production.** So:

### 3.2 Two layers

| Layer | Question | Source | First version |
|---|---|---|---|
| **L1 liveness** | Is the schedule still running? | Maximum of `cron_run_logs.ts`, `task_runs.ended_at` | ✅ Judged automatically, reliable |
| **L2 outcome** | Did it do the right thing? | **No structured field** | ❌ Shows the raw text to a person |

**Hard rules for the UI:**

- The copy for an L1 green light says **when the last task finished**: `The last task finished %v ago` (zh-Hant console: 「最近一次跑完是 %v前」, from `judge.task_ago` in `internal/web/locale_catalog.go`). It must never say "healthy" or "normal"
- While L2 is not connected, the device detail page shows no standing caveat line about it. The interface copy rules in AGENTS.md ban commentary about unfinished features, and `forbiddenInterfaceCopy` in `internal/web/interface_copy_test.go` bans `成果判定未接通`, the opening words of the earlier line `成果判定未接通 — 此處綠燈只代表跑完了，不代表做對了` (outcome checking is not connected: a green light here only means it finished, not that it did the right thing)
- **Never parse the summary text to infer success or failure.** That is a variant of "scanning logs for keywords", which Foundation 2 rejected

> The only legitimate path to automating L2 in the future is **an independent verification command that the management side defines** (§6), not text mining.

### 3.3 Five layers of success, never collapsed into one boolean

| Layer | Meaning | Condition for green |
|---|---|---|
| `auth` | The sign-in is still valid | A real request succeeded, or an independent verify passed. **A credential file that has not expired can only be yellow** |
| `provider` | The upstream service works | The latest real call returned no 5xx / 429 |
| `tool` | The CLI runs | `discover` returns a binary path + version |
| `workflow` | The task finished | L1 has a qualifying completion event |
| `quality` | Did it do it right? | **Always `unknown`**. This version does not pretend that it can judge this |

### 3.4 Device state (derived: the Hub computes it, and the Agent must never write it)

```
NeverReported       not retired, and never checked in successfully
Online              the latest received_at is within the threshold
Degraded            online with a problem such as a stalled workload, expired credential, repeated agent restarts or low disk space
Unreachable         was online, and nothing arrived for more than "next due + grace"
IdentityConflict    credential or fingerprint conflict (both rows stay, not merged)
Hub unhealthy       the external dead man's switch did not fire (the Hub does not write this row itself)
```

For an unreachable device the reason gives the last Hub receipt and the deadline in UTC to the minute, for example “No check-in since 15:04 UTC; unreachable since 15:07 UTC”. The deadline is the receipt time plus the device's interval and a grace period, and a check-in is current through that instant. The grace is 90 seconds plus however much a fifth of the interval exceeds 24 seconds, so it always covers the agent's ±20% jitter: 90 seconds at the default 2 minutes, 186 seconds at 10 minutes and 786 seconds at 1 hour. The device's interval is the longer of the check-in interval the Hub answered its latest check-in with and the one in the settings that check-in reported, so a device that has not yet picked up new settings is held to the slower of the two, and settings assigned after the answer do not shorten the wait the device was already given. Without a recorded answer, or with an answered digest the Hub does not know, the Hub uses the settings it assigns now. A reported digest the Hub does not know adds nothing. After the Hub itself was down, a deadline that runs out after the Hub was last alive moves to the moment the Hub listened again plus the device's interval and grace, so check-ins missed only while the Hub was down do not make a device unreachable. The Hub keeps its newest 64 stops and applies them oldest first, so a second quick restart keeps what the first one gave. A deadline that ran out before the Hub went down stays where it was. State history uses “Check-ins stopped” with the span's timestamps. The Hub writes state history when it judges the fleet, every 30 seconds. A state that starts and ends between two judgements leaves no history row; the check-ins and evidence it came from still show it.

When check-ins show at least three distinct Agent start times in an hour, the Hub checks the automatic restart count for `clawctl-agent.service`. A positive count means systemd restarted the Agent, so the Hub reports a crash loop with that count (severity 4). For one automatic restart, the device page and daily report say “systemd restarted it once”. Without a unit observation, the Hub reports repeated restarts with an unknown cause (severity 3). Both make the device Degraded. A measured zero produces only a manual restart advisory (severity 1).

Disk pressure uses the bytes available to the Agent. Below 512 MiB the reason gives the amount free and warns that writes can fail. Otherwise the Hub divides available bytes by total bytes and rounds the percentage down. At 7% free or less it gives both percentage and amount, and at 8–15% it gives the percentage. The amount uses binary units.

A Degraded device's reason states its most severe problem. Among equally severe problems it states the first one the Hub checks: Agent restarts, reboots, stale observations and disk space come before the workload, sign-ins and memory. While that problem has no acknowledgement or deferral, the dashboard's status summary, the device's current assessment and the daily report all name it. Once it has one, the status summary and the daily report name the device's most severe problem without a decision, the first of equals.

### 3.5 Time thresholds

| Item | Value | Why this number |
|---|---|---|
| Heartbeat interval | **2 minutes** ±20% jitter by default; a settings policy can assign 30 seconds to 1 hour | Jitter keeps 30 devices from hitting the Hub at the same second of every minute |
| Unreachable threshold | **Next due + grace**: 90s at the default interval, more for longer intervals so the ±20% jitter is covered. A deadline that runs out after the Hub was last alive moves to the Hub's restart + the interval + grace | ⚠️ A heartbeat interval equal to the offline threshold creates false red, and people turn off notifications in the first week |
| Observed state upload | 10 minutes by default; a settings policy can assign 1 minute to 24 hours | Slower than the heartbeat. A failed heartbeat does not mean stale state |
| State data stale | Last full observation received more than twice the device's observation interval ago, and never less than 20 minutes. A limit that runs out after the Hub was last alive moves to the Hub's restart + that limit. The device's observation interval is the longer of the one the Hub answered its latest check-in with and the one that check-in reported | Shows "The agent is online, but its state data has not been updated for N" |
| Silent failure | 8 hours with no qualifying completion event | |
| Job Stuck | Not terminal, and `now - last_event.received_at > 15 minutes` | |
| Job execution timeout | 15 minutes by default | |
| Clock untrustworthy | `abs(sent_at - received_at) > 120s` | |

**Life and death are always computed from the Hub's `received_at`.** If a device clock runs two days fast, `last_success` looks like one minute ago.

### 3.6 Limits of OpenClaw observation (follow them; each one bit us)

| Limit | What to do |
|---|---|
| **The database has two layouts, and both live in the fleet at the same time** | `2026.6.x` → `state/openclaw.sqlite` (`cron_jobs`+`cron_run_logs`+`task_runs`); `2026.5.x` → `tasks/runs.sqlite` (only `task_runs`). **Try both paths**. The columns are the same, so L1 is available in both |
| The WAL holds 5MB that is not checkpointed | Use `file:...?mode=ro`. **Do not use `immutable=1`**, which reads stale data |
| No `sqlite3` CLI | Read with the built-in Go library |
| `terminal_outcome` is NULL across the whole fleet | Upstream does not write it. **L2 has no structured source, and that holds on every device** |
| `cron_jobs.last_run_at_ms` is the **start** time | The finish time comes only from `cron_run_logs.ts` / `task_runs.ended_at` |
| `task_runs` keeps only 7 days, and `cron_run_logs` is a ring of 2000 rows per job | **The Hub is the only history**. Polling must be faster than the busiest job fills 2000 rows |
| Logs are in `/tmp/openclaw/` (tmpfs) | They are gone after a reboot. Use them only as auxiliary clues, not as a health criterion and not as history |
| `systemctl is-active` is always active because of `Restart=always` | Use `systemctl show -p ActiveEnterTimestamp` + count `~/.openclaw/logs/stability/*.json` |
| The webhook fires only when `summary` is not empty | **Failures are silent.** Pull is the only true source. The webhook is only a latency optimization |

### 3.7 Versions: three coordinates on one device

Measured on one device: CLI `2026.6.1` / gateway `2026.6.6` / upstream `2026.8.2`, while `openclaw --version` **reports only the CLI**, after several lines of inconsistency warnings.

So:

- Store the three coordinates **separately**, and show them separately in the UI. An old CLI and an old gateway need different fixes
- **No `--version` output can be trusted** (grok says 1.0.3 but is really 1.0.13; `bat-server` has no `--version` at all)
- Cross-check several sources (package.json / version.json / binary hash). **When they contradict each other, show the contradiction as it is. Do not pick one as the answer**
- `discover` must return `binary_path` + `pid` + the realpath of `/proc/<pid>/exe`. If the three disagree, the state is `Degraded`, and the copy says "**2.2.0 is installed, 2.1.0 is running**"

---

## 4. Data model

**Phase 1 migrates the final shape right away. Empty tables are cheap, and rewrites are expensive.** Phase 1 code writes only the registry, check-ins, observations, credential metadata, ticket occupancy, and notifications. `desired_*` / `jobs` stay empty.

The SQL below shows the shape each table must keep. `internal/store/schema.sql` is the schema that the Hub creates. It has more columns than these blocks, and four columns here are not in it: `machine_registry.os_release`, and `current_job_id`, `current_job_phase`, and `stalled_seconds` in `machine_checkins`.

Types follow SQLite (`TEXT` stores UUID / RFC3339, and JSON is stored as TEXT). **30 devices do not run PostgreSQL in the first year.** That would be one more process to back up, to upgrade, and to die on its own. The repository interface stays. The switch condition is "WAL write p99 > 100ms measured for a full week", not "it looks more professional".

### 4.1 Registry: the denominator

```sql
CREATE TABLE machine_registry (
  machine_id     TEXT PRIMARY KEY,
  hostname       TEXT NOT NULL,
  expected       INTEGER NOT NULL DEFAULT 1,  -- legacy column; the denominator does not read it
  tailscale_ip   TEXT,
  os_release     TEXT,
  unix_user      TEXT NOT NULL,               -- the user the agent runs as
  enrolled_at    TEXT,
  retired_at     TEXT,
  notes          TEXT
);
```

> **When the registry has 30 devices and only 27 check in, those 3 show a red light. They do not disappear from the screen.**
> This is the most important sentence in the whole data model. `retired_at IS NULL AND never checked in` = `NeverReported`, which takes one red slot.

### 4.2 Observations: append only, never overwrite

```sql
CREATE TABLE machine_checkins (
  machine_id           TEXT NOT NULL,
  sent_at              TEXT NOT NULL,
  received_at          TEXT NOT NULL,   -- life and death use only this
  agent_version        TEXT,
  boot_id              TEXT,            -- device reboot detection
  agent_started_at     TEXT,            -- distinct Agent starts
  agent_seq            INTEGER,         -- strictly increasing
  disk_free_bytes      INTEGER,
  current_job_id       TEXT,
  current_job_phase    TEXT,
  stalled_seconds      INTEGER,
  max_seen_revision    INTEGER,
  max_applied_revision INTEGER,
  PRIMARY KEY (machine_id, sent_at)
);

CREATE TABLE observed_state (
  observation_id TEXT PRIMARY KEY,
  machine_id     TEXT NOT NULL,
  measured_at    TEXT NOT NULL,
  received_at    TEXT NOT NULL,
  kind           TEXT NOT NULL,   -- openclaw / cli_tool / systemd / disk / credential
  subject        TEXT NOT NULL,   -- 'openclaw' / 'claude' / ...
  payload        TEXT NOT NULL,   -- JSON
  source         TEXT NOT NULL    -- agent_measurement / task_event
);
CREATE INDEX ix_observed_recent ON observed_state (machine_id, subject, measured_at DESC);
```

⚠️ **`observed_state` must not use `machine_id` as its PK to become a one-row-per-device snapshot.** The Gemini proposal was written that way, and measurements rejected it: upstream eats the history after 7 days / 2000 rows, so the Hub is the only history. And only an append-only table can answer "it was green today, and it died on Wednesday".

The Dashboard shows **the change since yesterday** by default, not a row of current red and green lights. Only an append-only table makes that possible.

### 4.3 Credentials: five words, not one boolean

```sql
CREATE TABLE credential_profile (       -- the identity of a ticket
  profile_id          TEXT PRIMARY KEY,
  profile_name        TEXT UNIQUE NOT NULL,   -- 'claude-02' / 'grok-01'
  provider            TEXT NOT NULL,
  kind                TEXT NOT NULL,          -- oauth | api_key (cannot change after it is written)
  account_label       TEXT,
  secret_ref          TEXT,                   -- ⚠ api_key only. Must be NULL for oauth
  soft_cap_machines   INTEGER,                -- NULL until measured; the UI says "not measured"
  planned_rotation_at TEXT,
  revoked_at          TEXT,
  created_at          TEXT NOT NULL
);

CREATE TABLE credential_on_machine (    -- the state that this device can see
  machine_id          TEXT NOT NULL,
  profile_id          TEXT NOT NULL,
  status              TEXT NOT NULL,    -- configured|expires_soon|expired|unknown|failed
  reported_expiry_at  TEXT,
  last_refresh_at     TEXT,             -- one of the triple
  file_mtime          TEXT,             -- one of the triple
  verified_at         TEXT,
  verification_method TEXT,
  last_real_use_at    TEXT,
  last_error_category TEXT,
  last_error          TEXT,
  PRIMARY KEY (machine_id, profile_id)
);
```

**`configured` is not Auth OK.** It only means "the expiry time in the file has not passed yet". An expiry that cannot be read is `unknown`, **not** `configured` shown as green.

**`expires_soon` has no producer. Phase 1 measurements changed this on purpose; it was not missed.** This spec first said "`expires_soon` when 3 days or less remain". As soon as the code met real devices, that rule turned out to make **the whole fleet show yellow forever**. The claude access token has a nominal lifetime of 8 hours and renews in the background, and the measured remaining time was 2.3 hours. Any "less than N days remain" threshold is always true for it. A yellow light that is always on gets muted within days, and once it is muted this product has no reason to exist (this is exactly failure mode D1, which Grok named in the debate).

So the Agent reports only `expired` / `configured` / `unknown`, and the verdict layer does not compute anything from `expires_at` on its own. **The signal that really needs detecting is not "about to expire". It is "this ticket no longer renews itself".** That needs to see whether `last_refresh` has stopped moving, which is a comparison across time and across devices, not a constant threshold. That rule belongs to the Phase 2 history analysis, and it is the reason the triple `{expires_at, last_refresh, file_mtime}` exists.

> ✅ **Done on 2026-09-06, and it fixes the mirror image of the problem, on the "expired" side.**
> Three days of `observed_state` history showed that hub-01's claude renewed 8 times, each time a few minutes before expiry.
> In other words, **it renews only when it is used**. So when the device sits idle for 9 hours, this 8-hour ticket "expires", and then fixes itself the next time it is used.
> The alert log for 2026-09-05: `CredentialExpired` on hub-01/claude, hub-01/grok, and agent-02/claude
> each burned two rounds that day, an hour per round, and went out by themselves. That is the same kind of light as the deleted `expires_soon`, one that will always get muted.
>
> The current rule (`state.CredGrace`, the same rule in three places: the verdict, the morning report, and the Prometheus rules):
> **Expired for less than one lifetime = not used yet: visible, but no downgrade. More than one lifetime without renewal = it cannot renew: downgrade, and ask for a person.**
> Lifetime = `expires_at − file_mtime` (claude 8h, grok 6h, codex 10d), and the grace is capped at one day.
> A ticket whose lifetime cannot be computed gets no grace. From the append-only history, the Hub counts "how long it has watched, and how many times the ticket renewed itself".
> For each device and provider, the Hub takes the first observation it received for each distinct file time by the evaluation cutoff.
> It walks those observations in file-time order, using the first as a baseline. Each subsequent observation counts once if its status is
> `configured` or `expires_soon` and either `expires_at` or `last_refresh` is later than in the preceding observation or appears where that value was missing.
> Changing only the file time adds no renewal. A peer's latest renewal uses the file time of the last qualifying observation.
> The Hub cites another active device as renewing only if it has renewed at least once for the same provider and its latest report received by the evaluation time shows a usable sign-in.
> The report must be readable, with status `configured` or `expires_soon` and either no expiry or an expiry later than the evaluation time.
> The device's own “File written” time and lifetime use the current file.
> The watch duration and renewal count appear in the verdict sentence, on the detail page, and in `/metrics`
> (`clawctl_credential_lifetime_seconds` / `_refreshes_seen` / `_watched_seconds`).
> A sign-in whose file reports neither `expires_at` nor `last_refresh` reads "Renewals not reported" on the detail page.
> Effect on launch day: four `Degraded` devices became three, and the remaining three expired tickets (4 days / 16 days / 70 days) all really needed a new sign-in.
> The cross-device half **was done on 2026-09-06 at the provider level**: for a ticket that is past its grace without renewal, the verdict sentence adds
> "in that time the same provider's sign-in on hub-01 renewed itself 8 times (latest 2 hours ago)". This rules out "that whole provider is down",
> and points back at the session on this device. ⚠ The ticket registry (`credential_profile` / `ticket_static_assignment`) is still empty,
> so the Hub **cannot tell whether two devices use the same ticket**. The copy must say "the same provider", never "the same ticket".
> The first version of this copy also said outright that the ticket registry is not built yet. The current English sentence in
> `internal/state/sentence.go` does not; it ends with "the claude provider still renews, but this device's session stopped renewing".
> Peer evidence **only adds explanation and never lights a lamp**: a ticket within its grace is not escalated because of it, and configured is not touched at all.
> On launch day: the three sentences for agent-02/grok, agent-03/claude, and agent-04/claude all pointed to the 8 renewals on hub-01.

**A kicked session cannot be detected, so the triple works around it.** No field in the local file can express "the server revoked this session". So the Agent reports `{reported_expiry_at, last_refresh_at, file_mtime}`, and **the Hub compares across devices**: if the same ticket keeps updating on A while its mtime on B is stuck for three days, B was probably kicked. The judgment is on the Hub, not on the Agent.

### 4.4 The ledger of ten tickets: the first version records, it does not schedule

This is the only part of the platform with nothing ready-made to copy. **The lease engine can be missing, but the ledger cannot.** Without a ledger, the Phase 5 rotation stays a verbal story.

```sql
CREATE TABLE ticket_static_assignment (   -- the operator's intent
  profile_id  TEXT NOT NULL,
  machine_id  TEXT NOT NULL,
  assigned_at TEXT NOT NULL,
  assigned_by TEXT NOT NULL,
  desired     INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (profile_id, machine_id)
);

CREATE TABLE ticket_occupancy_observation (  -- occupancy ledger, append only
  observation_id      TEXT PRIMARY KEY,
  machine_id          TEXT NOT NULL,
  profile_id          TEXT NOT NULL,
  provider            TEXT NOT NULL,
  kind                TEXT NOT NULL,
  measured_at         TEXT NOT NULL,
  received_at         TEXT NOT NULL,
  occupant_evidence   TEXT NOT NULL,   -- ⚠ never write profile_id without evidence
  process_alive       INTEGER NOT NULL,
  last_success_at     TEXT,
  last_success_task_id TEXT,
  last_error_category TEXT,            -- rate_limit|auth|timeout|provider|network|none
  last_error_at       TEXT,
  source              TEXT NOT NULL
);

CREATE TABLE credential_ledger_event (    -- lifecycle, append only
  event_id    TEXT PRIMARY KEY,
  profile_id  TEXT NOT NULL,
  machine_id  TEXT,
  event_type  TEXT NOT NULL,  -- assigned|unassigned|deployed|revoked|observed_in_use
                              -- |success|rate_limited|auth_failed|machine_offline
                              -- |released_by_human
  occurred_at TEXT NOT NULL,
  received_at TEXT NOT NULL,
  evidence_ref TEXT,
  actor       TEXT NOT NULL   -- agent|operator|hub
);
```

> ⚠️ **Real devices overturned the column definitions above once. The implementation follows `internal/store/schema.sql`.**
>
> This section first said "prefer `task_event`". Measurements showed that **upstream has no `task_event` table at all**,
> on any of the five devices. The occupancy evidence that is really available is the cron run record, and the two layouts
> keep it in different places:
>
> | layout | Location | Measured provider fill rate |
> |---|---|---|
> | consolidated (2026.6.x) | `cron_run_logs` table | hub-01 3315/4035 |
> | split (2026.5.x) | `~/.openclaw/cron/runs/*.jsonl` | agent-02 2793/2942 |
>
> Two more columns changed. The full reasons are in the comments in `schema.sql`:
>
> - **`last_error_category` became `last_error_text`.** Mapping free text to
>   `rate_limit|auth|timeout|…` is a variant of "scanning logs for keywords", which Foundation 2 rejected.
>   And the most common message measured is `cron: job interrupted by gateway restart`,
>   which fits none of the categories above. A hard classification can only classify wrongly.
> - **`profile_id` is always NULL for now, and that is correct.** We have evidence that "the openai
>   provider was used", and no evidence of "which ticket was used". Filling it in anyway breaks the hard rule below.
>
> ⚠️ **Always store provider as the upstream raw text, without normalizing it.** In measurements hub-01 writes `openai`
> and agent-02 writes `openai-codex`. They are two names for the same codex subscription under different
> OpenClaw versions. Merging them automatically hides a real difference. Splitting them automatically looks like a ticket swap that never happened.

**Two rules:**

- `ticket_occupancy_observation` **records only turns that really finished**, with the provider, the time,
  the session_key, and the raw error text. A turn without a provider is not entered in the ledger, but **it must be counted and shown**.
  In measurements, the turns that lack a provider are mostly the failed turns, which are exactly the ones where you most want to know "which ticket was in use then".
  A ledger that quietly drops three tenths of its data looks exactly like a complete ledger.
  **Never use `process_alive` to pretend that a ticket is occupied.**
- When a device is Unreachable, the Hub **does not release** its oauth occupancy automatically (the session is still on that disk), and does not mark an api_key as returned either. The ledger writes `machine_offline`, and a person releases it with `released_by_human`. **Treating offline as returning the key creates a hole where the books have a ticket that the world does not.**

⚠️ **BAT hot-swaps `~/.codex/auth.json`**, so telling "which ticket is in use now" must also read `activeAccountId` in `~/.codex/codex-accounts.json`. Otherwise the answer is wrong.

### 4.5 Desired state and jobs

```sql
CREATE TABLE desired_state (
  desired_id    TEXT PRIMARY KEY,
  scope_type    TEXT NOT NULL,   -- machine | channel (canary/stable) ⚠ no arbitrary tags
  scope_id      TEXT NOT NULL,
  resource_kind TEXT NOT NULL,
  resource_id   TEXT NOT NULL,
  revision      INTEGER NOT NULL,
  spec          TEXT NOT NULL,
  created_at    TEXT NOT NULL,
  created_by    TEXT NOT NULL
);

CREATE TABLE revision_counters (
  resource_scope TEXT PRIMARY KEY,
  current_revision INTEGER NOT NULL
);

CREATE TABLE jobs (
  job_id            TEXT PRIMARY KEY,   -- created by the Hub; the idempotency key
  machine_id        TEXT NOT NULL,
  desired_id        TEXT NOT NULL,
  revision          INTEGER NOT NULL,
  state             TEXT NOT NULL,
  lease_token       TEXT,               -- fencing token
  lease_expires_at  TEXT,
  execution_timeout INTEGER NOT NULL DEFAULT 900,
  artifact_digest   TEXT,
  irreversible      INTEGER NOT NULL DEFAULT 0,
  created_at        TEXT NOT NULL,
  terminal_at       TEXT
);

CREATE TABLE job_dependencies (
  job_id              TEXT NOT NULL,
  prerequisite_job_id TEXT NOT NULL,
  position            INTEGER NOT NULL CHECK (position >= 0 AND position < 128),
  PRIMARY KEY (job_id, prerequisite_job_id),
  UNIQUE (job_id, position)
);

CREATE TABLE job_events (
  event_id            TEXT PRIMARY KEY,
  job_id              TEXT NOT NULL,
  seq                 INTEGER NOT NULL,
  phase               TEXT NOT NULL,
  occurred_at         TEXT NOT NULL,
  received_at         TEXT NOT NULL,
  payload             TEXT NOT NULL,
  producer_kind       TEXT NOT NULL,
  producer_id         TEXT NOT NULL,
  evidence_role       TEXT NOT NULL,
  authority           TEXT NOT NULL,
  provenance_recorded INTEGER NOT NULL,
  UNIQUE (job_id, seq)
);

CREATE TABLE verification_results (   -- ⚠ a separate table, not a column of a job
  verification_id TEXT PRIMARY KEY,
  job_id          TEXT NOT NULL,
  machine_id      TEXT NOT NULL,
  rule_id         TEXT NOT NULL,
  command         TEXT NOT NULL,   -- the command that actually ran
  exit_code       INTEGER,
  stdout_excerpt  TEXT,
  stderr_excerpt  TEXT,
  passed          INTEGER NOT NULL,
  verified_at     TEXT NOT NULL
);
```

`job_dependencies` is a machine-local, ordered, immutable DAG. The Hub hands a job to the agent only when every prerequisite
has reached `succeeded`. A database trigger also stops an older Hub or direct SQL from changing a blocked
child from `not_started` to `claimed`. When any prerequisite reaches a failed terminal state, the scheduler moves every downstream job to `rejected`
on that device's next poll, and writes a `DEPENDENCY_FAILED` event with producer=`hub_scheduler` and
authority=`dependency_graph`. While a lower revision of the same resource is still
not terminal, a higher revision must not jump ahead. Revision counters of different resources are independent, and the Hub picks jobs from each resource's runnable head
in creation order.

`verification_results` is a separate table because the evidence from the executor and from the second producer must both keep their identity and role.
It cannot be collapsed into one result that the Agent declares itself. `jobs.state='succeeded'` takes only executor-role evidence that the Hub has checked.
A fleet-peer actual-state report produced after the job is terminal goes to the stable promotion gate separately, and neither replaces the other.
A job that nobody has claimed (`not_started`) must carry no execution evidence (no executor event or executor verification row). Independent verification rows are exempt from this.

### 4.6 Groups follow the blast radius

Overlapping tags such as `linux` / `gpu` / `client-A` are fine as **classification**. As the scope of `desired_state` they are a problem. So `scope_type` allows only `machine` or `channel`.

**`canary` means "if it breaks, I lose an afternoon", not "the hardware is newer".**

---

## 5. API

Principle: **the Agent only makes outbound calls.** No API exists that the Hub calls into a device.

### 5.1 Agent → Hub

| Method | Path | Use |
|---|---|---|
| `POST` | `/v1/enrollments` | Exchange a one-time enroll token for a credential ⚠ see the note below |
| `GET`  | `/v1/capabilities` | Which resource kinds / adapter versions the Hub supports |
| `POST` | `/v1/checkins` | Heartbeat (2 minutes). **UPSERT-only**. The same row carries a nullable executor capability, and `device_sync_v1` from an old agent stays unreported |
| `POST` | `/v1/observations:batch` | Observed state (10 minutes) in batches. A batch with more than 64 credentials, a credential larger than 16 KiB (16384 bytes) as JSON, a provider named twice, or a new provider that would give the device more than 64, is refused (400 `invalid credential evidence`) and nothing in it is stored |
| `POST` | `/v1/usage/batches` | Upload up to 256 KiB of Claude Code usage with a machine bearer. Send `schema` = `usage-batch/v1`, `source` = `claude-code-otel`, a positive integer `batch_seq` and 1 to 500 `records`. Each record gives the UTC minute `window_start`, `model`, `session_ref` and four token counts (`input_uncached`, `cache_read`, `cache_write`, `output`). A new batch returns 201 with a receipt (`batch_seq`, the `records` count and `received_at`). A replay returns 200 with the original receipt and `Idempotency-Replayed: true`. A different digest for the same sequence returns 409 `DIGEST_CONFLICT`. Exceeding either limit returns 413 `BATCH_TOO_LARGE`. Invalid JSON or sequence returns 400 `BAD_REQUEST`, an unsupported schema or source returns 400 `SCHEMA_UNSUPPORTED`, and empty or invalid records return 400 `WINDOW_INVALID`. |
| `GET`  | `/v1/jobs/next` | Pull a job (pull-based) |
| `POST` | `/v1/jobs/{id}/claims` | Get a lease + fencing token |
| `POST` | `/v1/jobs/{id}/lease:renew` | Renew the lease |
| `POST` | `/v1/jobs/{id}/events` | Phase events (with a strictly increasing `seq`) |
| `POST` | `/v1/jobs/{id}/verifications` | Verification results |
| `POST` | `/v1/jobs/{id}/complete` | Finish |
| `POST` | `/v1/jobs/{id}/reject` | **Legitimate rejection**, see §5.2 |

⚠ **Note (2026-09-06): the implementation shipped a bearer token, not the mTLS written here.**
That was a deliberate deviation. When Phase 4 started, the decision was reopened, and the result was **not to go back to mTLS**.
Instead, the three properties that mTLS was meant to protect became enforced invariants. The reasons, what those three **cannot stop**,
and the triggers for reopening this decision are all in private working notes (PHASE1 §4, not in this public repository).
This row keeps its original text because that text is what the spec wants. A deviation must stay visible.
We do not rewrite the spec to match the current state.

**`/v1/checkins` must be UPSERT-only.** 30 devices with jitter call it, and retries collide. Any non-idempotent implementation creates duplicate rows at the first network glitch.

### 5.2 The Agent may legitimately reject a job

**Rejection is a first-class result, not an error.** An agent that can only say yes can only do the wrong thing when it meets something it should not do.

| Rejection code | When |
|---|---|
| `STALE_REVISION` | The received revision < the local `max_seen_revision` for the same `(resource_kind, resource_id)` |
| `DUPLICATE_JOB_ID` | This job_id is already terminal → replay the original result |
| `ARTIFACT_HASH_MISMATCH` | The digest of the download does not match |
| `LEASE_INVALID` | The fencing token expired or was taken over |
| `IRREVERSIBLE_MIGRATION` | Marked irreversible, and needs a person to confirm |
| `PRECONDITION_FAILED` | Not enough disk, a missing dependency, an unsupported CLI version |
| `UNSPECIFIED_MODEL_SWITCH` | Asks to switch models without naming the model explicitly |

Only the Hub scheduler writes `DEPENDENCY_FAILED`. The agent's `/reject` allowlist does not accept this code.

### 5.3 Revisions: two watermarks, not one

The Agent's journal is keyed by `(resource_kind, resource_id)`, and for each resource it keeps
`max_seen_revision` and `max_applied_revision` **at the same time**. Revisions of different apps, runtimes, or policies
do not block each other. The Hub's claim response must carry both `resource_kind` and
`resource_id`, and the Agent picks the watermark by that identity before it runs the job.

Keeping only `max_applied` leaves this hole: while a device is offline, the Hub issues 41,
42, and 43 for the same resource. They arrive out of order after the device comes back, and the Agent applies 43 first and then receives 41.
If applying 43 failed, comparing only `max_applied` lets 41 succeed, so the device **successfully downgrades and shows all green**.

**To go back to an older version, the Hub must issue a rollback desired state with a higher revision.** There is no "go backward" operation.

### 5.4 Hub → people

| Path | Use |
|---|---|
| `GET /reports/tickets` | Ticket usage from §4.4, defaulting to 7 days. Apply and Export keep the requested 1–30 days |
| `GET /machines/{id}` | The detail page (`Connect BAT` is at the **very bottom**) |
| `POST /deployments/{id}/continue` | **`Continue next batch`, not `Retry all`** |

---

## 6. Adapter

### 6.1 Interface

```go
type Adapter interface {
    Name() string
    SupportedVersions() semver.Range

    Discover(ctx) (Installed, error)      // binary_path, pid, /proc/<pid>/exe, the three version coordinates
    AuthStatus(ctx) (CredStatus, error)   // one of the five words + the triple
    Install(ctx, Spec) error
    Configure(ctx, Spec) error
    StartLogin(ctx, Level) (LoginSession, error)
    Verify(ctx, Rule) (VerificationResult, error)
    Rollback(ctx, Snapshot) error         // ⚠ config + data, not only the binary
}
```

### 6.2 Unknown version means read-only

When the CLI version is not in `SupportedVersions()`: **`Discover` and `AuthStatus` keep running, and every write is disabled**. The tool is marked `unsupported`, but it still reports the binary path and the raw version string.

Reason: a wrong read at worst shows something wrong. A wrong write breaks the device. And CLIs change their formats far more often than we can keep up.

### 6.3 Adapter stop-loss

**When the same Adapter shows a format error on 3 devices in a row, the Hub marks that Adapter `broken` and stops every write job for that CLI.**

This blocks this case: a CLI release replaces JSON with SQLite, and the Adapter keeps reading the old file (now a dead file). It reads stale data that **looks completely normal**. The same parse failure on three devices is the signal that "upstream changed its format", not three coincidences.

### 6.4 Four levels of interactive sign-in

| Level | What it needs | How |
|---|---|---|
| 1 | device code | Fully automatic. The Hub shows the code for a person to enter |
| 2 | stdin/stdout | The Agent runs it on the person's behalf and reports phases |
| 3 | Full TTY | The Agent starts a PTY |
| 4 | More complex | **Fall back to BAT, and the person does it** |

The first version does only level 1 + level 4. The two middle levels wait until they are really needed.

A sign-in started from the console waits until the device picks it up. Without a live agent connection, that happens at the device's next check-in, and Sign-ins says **Queued: waiting for <device>'s next check-in, due by <time>.** The time is the latest the next check-in can arrive: the last check-in received plus the check-in interval and a fifth of it for the agent's jitter, the same time the device page shows. Past that time, and for a device that never checked in, it reads **Queued: waiting for <device>'s next check-in.** Once the device is unreachable it reads **Queued: <device> has not checked in since <date and time>.**

When the CLI's exit fails the sign-in, the Agent reports the exit status and nothing the CLI printed. Sign-ins then says **Could not sign in: <command> exited with status <n>. Run <command> on <device> to see its message, then sign in again.** The command is the one the Agent ran, such as `claude setup-token`. Without a reported status, the existing failure sentence is followed by the same next step.

One rule decides which machines need a sign-in: an account there is signed out, its saved sign-in is invalid, its last request failed, or its sign-in has expired beyond the renewal grace period or cannot be read (agy). A sign-in that expires soon, or that expired and renews on its next use, needs nothing. The dashboard's **Sign in again on …** sentence, the daily report's `Sign in again on …` line, the Sign-ins count and `clawctl-hub signins` all count by this rule, so they name the same machines. Each machine the sentence names links to **Sign-ins**. When a CLI is installed but has no credential, the device page's **Sign-in credentials** row shows that machine's Sign-ins status and note in place of **Not installed**, with a link to **Sign-ins** when the machine needs a sign-in.

### 6.5 Recipes for offline credential expiry (measured)

| CLI | File | Field | Lifetime |
|---|---|---|---|
| claude | `~/.config/claude-automation/oauth-token`; absent → `~/.claude/.credentials.json` | setup-token shape; fallback `.claudeAiOauth.expiresAt` (ms epoch) | automation expiry not encoded |
| codex | `~/.codex/auth.json` | The JWT `exp` decoded from `.tokens.access_token` | About 10 days |
| grok | `~/.grok/auth.json` | `.["https://auth.x.ai::<uuid>"][].expires_at` | About 6 hours |
| agy (`gemini` slot) | `~/.gemini/antigravity-cli/antigravity-oauth-token` | `.token.refresh_token`; expiry only without refresh token | refreshable on use |
| openclaw | — | **No expiry field at all** | ❌ |

**Three traps you will hit:**

1. ⚠️ **Never use `id_token` for codex.** It lives 1 hour, it had already expired when measured, and the system still worked. Judging by it makes **every device show red**. Use `access_token`.
2. ⚠️ **grok's top-level key is dynamic** (`https://auth.x.ai::<uuid>`, different for each account). Do not hardcode it. Iterate over the keys.
3. ⚠️ **BAT hot-swaps `~/.codex/auth.json`**, so also read `activeAccountId` in `codex-accounts.json`.

Credential probes are offline file inspections. Claude automation uses a plain setup-token line; agy uses JSON. See [Fleet AI CLIs](FLEET-AI-CLIS.md#agent-credential-observations) for file safety checks and the additive `source` contract. Refreshable agy and long-lived Claude automation report `configured` without `expires_at`; legacy Gemini credentials are ignored when agy is present.

A `failed` credential from `claude-automation` or `agy` means **Saved sign-in invalid**.
The device rejected the local file before making a request. Its finding reads
`<provider> saved sign-in invalid: <reason>`. For other sources,
including an omitted source, `failed` means **Last request failed**.

---

## 7. Open-source integration decisions

The strategy is **borrow capabilities, and draw the boundaries ourselves**.

### 7.1 Use

| Tool | What we borrow | Why we do not write it ourselves | Connected? |
|---|---|---|---|
| **systemd** | Process lifecycle, watchdog, the Agent system unit that drops privileges with `User=`, and the runtime user units | Writing our own supervisor is rebuilding a worse systemd | ✅ `ops/*.service` (⚠ the watchdog lesson is in private working notes PHASE1 §5.6, not in this public repository) |
| **Tailscale** | Network reachability, identity, and **an independent witness for the registry** | Hole punching, ACLs, key rotation: we want to touch none of them | ✅ `internal/tailnet` |
| **SQLite** | Persistence for the first year | 30 devices. Zero operations, single-file backup | ✅ |
| **Ansible** | **The push half**: install the agent, change versions, converge each device's policy | We do not write our own SSH loops and parallelism. ⚠ It is **not** the control plane, and it does not do acceptance (see 7.2) | ✅ Ran on four devices. The playbook is in private working notes, not in this public repository |
| **healthchecks.io** | External dead man's switch | **Must be outside the Hub.** A Hub that says it is healthy is self-reporting | ✅ `CLAWCTL_REPORT_PING_URL` |
| **Go modernc.org/sqlite** | Pure-Go SQLite reads | No cgo, so the binary stays static, and the devices have no `sqlite3` | ✅ |
| **Linux `/proc`** | Whether a process exists | No `ps` spawn. ⚠ Only `cmdline`/`comm` are readable; **`exe` needs ptrace** (see private working notes PHASE1 §5.10, not in this public repository) | ✅ `internal/probe` |

#### The Tailscale row later grew a second use

At first we only meant to borrow "network reachability". During implementation it turned out to answer a more important question:

> **The registry is the denominator, but we wrote the registry ourselves.**
> It can never answer "is there a device that exists and that I forgot to put in the registry".

`tailscale status --json` is a device list that **we did not produce**. The difference between the two lists is what you are not watching.
The first run on real devices: 11 devices on the tailnet, 5 in the registry, 6 outside the registry.

The reverse half is more valuable: `agent-01` is "never reported" on the Hub,
while Tailscale says it is online. So that row gains one more sentence:
the device is alive, and it is the agent that is not talking to the Hub.
"The device is dead" and "the agent is not reporting" need completely different next steps, and the Hub alone cannot tell them apart.

⚠ But Tailscale is not the truth either. It only knows the devices that have Tailscale installed.
The copy may only ever say "one more independent source says...".
And when `tailscale` cannot be queried, the answer must be "this source is not available", not "0 devices outside the registry".
For an empty, clean answer with no bad news, the first thing to suspect is whether you asked the right place (private working notes PHASE1 §5.9, not in this public repository).

#### The dead man's switch became two

`ops/deadman.sh` (agent-02) catches hub-01 going down, but it cannot catch agent-02 itself going down,
or the whole fleet going down together. `CLAWCTL_REPORT_PING_URL` is completely outside the fleet.
The two are not duplicates. They cover different failure surfaces, and both have equally strict meaning:
**only the daily run, and only after the notification was really delivered**, stamps or pings.

### 7.2 Do not use

| Tool | Why not |
|---|---|
| **Ansible as the control plane** | Push-based. If a device is offline, the change never happened, with no "do it later" and no state machine. ⚠ **This objection was right until 2026-09-05. Now it is only half right. See "The missing state machine is now in place" below** |
| **osquery / Fleet** | They understand the OS, but **not OAuth expiry or the last success time**. The operating cost is higher than the time they save. The first year keeps only the interface |
| **OTel / Loki** | Same as above. And they cannot answer the registry denominator question |
| ~~**Grafana**~~ | ⚠ **On 2026-09-05 this row was withdrawn and changed to "use".** The original reason, "it cannot answer the registry denominator question", was not wrong. The mistake was to treat that as a reason not to use it. clawctl answers the denominator question itself (the lifecycle-only `clawctl_machines_total`), and Grafana only draws what already has an answer. Putting four lines from different sources on one time axis is something a hand-written web page cannot do, and it is not worth writing ourselves. `ops/prometheus/grafana/` has ten panels (one text panel and nine query panels), and `check-dashboard.sh` checks the `expr` of every query panel against real data |
| **PostgreSQL** | One more process to back up, to upgrade, and to die on its own. The switch condition is in §4 |
| **Vault** | 30 devices, 1 user. `secret_ref` + file permissions are enough |
| **Existing RMM** | What we copy from Intune is the management logic, not the breadth of features |

#### The missing state machine is now in place (2026-09-05)

The original objection to Ansible as the control plane had three parts: **push-based**, **if a device is offline the change never happened**,
and **no state machine**. The first two still hold today. The third no longer does.

Prometheus is that state machine. It knows who is online (`up`), who checks in
(`clawctl_machine_last_checkin_age_seconds`), and which version each device runs
(`clawctl_agent_info`), and none of this **goes through Ansible**. So the Intune model
fits together:

```
declare intent  →  Ansible converges  →  Prometheus verifies it really landed
(git / ssh.json)   (agent.yml)           (verify.sh)
```

⚠⚠ The key is the third box, and it is not an extra. It is the point. **Ansible saying `changed` does not count.**
The dual-agent incident of 2026-09-03 had exactly this shape: the deployment script reported success,
and each of three devices had a second agent that systemd did not manage. It ran for more than six hours,
both agents honestly sent heartbeats, and every light on the Hub was green.
**A success report that the pusher writes about itself** is the same kind of thing as an empty dashboard.

Measured (the 2026-09-05 push of `b94ec3b`): after `agent.yml` reported success on all four devices,
`verify.sh` first saw **2/4**, and reached 4/4 only after about 30 seconds. That wait is the evidence.
It was waiting for the devices to speak for themselves, for the Hub to receive it, and for Prometheus to scrape it.
It was not reading Ansible's report.

The first two parts were not solved. They were only **divided up**:
- Ansible is not responsible for "do it later when the device is offline". It fails on the spot, and that device shows
  as ⬛ or ❌ in `verify.sh`, never counted as green.
- "Do it later" is still the job of the agent pull side (§3 jobs).
  **The push half deliberately does not retry, because a push that retries by itself makes people think that it is a pull.**

### 7.3 BAT: the tradeoff that must be stated

Measured (PHASE0 §3, private working notes, not in this public repository): `bat-server` v3.2.5 **has no HTTP endpoint at all**, its certificate CN is `rcgen self signed cert` and it is valid until **the year 4096**, and its handshake **does no authentication at all** (a wrong token, no token, and any Origin all get `101`).

| Path | Verdict |
|---|---|
| iframe embed | ❌ No HTTP endpoint to embed |
| Browser connects directly with `wss://` | ❌ Browsers hard-reject this kind of self-signed certificate |
| Hub reverse proxy | ⚠️ The only workable path, **but it makes the Hub one hop on the data plane** |

**The first version's decision: no proxy.** `Connect BAT` only shows the correct Tailscale address and one command to copy, and you connect with the BAT desktop client.

Reason: **the pain is "I don't know which device", not "opening a terminal is hard".** Showing the address already removes about eighty percent of that pain, and it fully keeps "the control plane and the data plane are separate".

If someone builds the proxy, **it must be an explicit tradeoff written in the documents**, not something added quietly so that a demo looks good, and it must be possible to turn it off in one step. Also: an unauthenticated handshake means anything that can reach that tailnet address can open a connection. Today the network layer blocks that. If the Hub proxies, the Hub becomes that "anything", which **amplifies the existing risk**. It is not neutral.

(Good news: BAT already has JSON-RPC calls such as `claude:auth-status` and `codex:auth-login`, so running a sign-in on someone's behalf later needs no protocol of our own.)

---

## 8. UX

### 8.1 The left menu shows only delivered items

Menu items for a phase that has not started are **not drawn at all**. A grayed-out button makes people check again, every time, that it still cannot be pressed.

The Phase 1 UI has just two pages: **Dashboard + Machines**.

### 8.2 The first Dashboard screen is four sentences, not a row of dots

1. **The registry denominator**: Online / Degraded / Unreachable / NeverReported / conflict, each clickable
2. **What changed since yesterday**
3. **Which ticket is about to expire, has already failed, or is contended this hour**
4. **Whether any deployment is stuck** (only from Phase 4; this slot is empty before that)

The copy must be sentences:

> Node `gpu-07` reported 32 seconds ago; the OpenClaw process is running; `claude-02` last finished 11 hours ago.

### 8.3 The morning report is the product, and the web console is the drill-down

- **One message every day, always.** With no changes it still sends `alive; 0 changes`, so that "nothing arrived" clearly means "the Hub is dead". It goes out at `--report-at`, Hub time. If the Hub starts after that time and today's report has not gone out, it sends the report about a minute after it starts
- **Every undecided problem of a reporting device is named once.** It appears as the cause on the device's status line, as a sign-in or workload line, or on its own `name — problem` line after them. Acknowledged, deferred and advisory findings are not listed
- **Sign in again on …** names every device that needs a sign-in, by the rule the dashboard's sentence uses (§6.4), whether or not its findings have decisions. It leads the sign-in lines; past four devices it gives three names and the count
- **At most 5 fleet status lines.** Beyond that it writes `+12 more in hub`. **Scheduled checks** follows separately and keeps full device names up to 256 UTF-8 bytes for individual results and devices outside all enabled schedules.
- When the same Degraded item lasts more than 7 days, the first line changes to `still broken since Sep 1`, **instead of adding one more light**
- The morning report goes over the public internet (Telegram), and the Hub UI can stay on the tailnet. Nobody wants to connect a VPN first thing in the morning to see it
- **14 days in a row without opening the web console does not mean it is abandoned.** The success measure is "the morning report is accurate, and people trust it"
- **The Hub can mark several devices unreachable together even when their check-ins stopped at different times.**
  The report groups devices the Hub marked unreachable within five minutes. A group must include at least two devices and at least half of the non-retired devices that have ever checked in.
  The line gives the time or range of known last check-ins, then when the Hub marked the group unreachable.
  If only some check-ins are known, it names the devices missing a prior check-in. If none are known, it omits the check-in times.
  When only some devices came back, it lists them separately from those still unreachable.
  A device that came back and later became unreachable again counts as came back; its own line reports the later outage.
  A device marked again within the group's five minutes counts as still unreachable with the group only when another device in the group was marked after the device's last check-in and no more than five minutes after the new mark.
  The report checks the Hub log for restarts, stalls, clock jumps and slow reconciliation.
  A Hub event can explain the group only if it occurred strictly after the latest known check-in.
  If none of the devices has a recorded check-in before the outage, the usual event window and priority still apply.
  ⚠ When no event qualifies, the report must **say plainly that there is no explanation**. It must not write "the Hub is fine".
  The Hub cannot see its own network outage, and "the observer was ruled out" is a sentence it never measured

### 8.4 Every light expands to its evidence

The command that actually ran, the exit code, an output excerpt, the verification time. A light you cannot click into is the same as no light.

For open Attention items, **Latest device sync** (`sync_job`) shows the device’s most recent sync unless it ended before the Hub first saw the finding.

---

## 9. Three major risks

### Risk 1: the health model collapses into "the process is alive"

**It has already happened, and we know it.** Success events exist, but their meaning is wrong (§3.1).

Handling: split into L1 and L2. L1 is automatic, reliable, and answers eighty percent of the pain. L2 shows the raw text to a person, and the L1 copy never claims health. **Do not fill this hole with log keywords, wrapper heartbeats, or a health JSON that the agent writes itself.** All three are self-reports.

### Risk 2: the control plane does too much at once, 18 succeed and 12 get stuck, people turn off the morning report, and every green light after that is a corpse

Handling:

- After Phase 3, **it must be used for one full calendar month** before anyone may start writing jobs
- The first version of jobs **covers only one app, OpenClaw**
- When a new deployment omits `batch_size`, the first batch is 1 device and the later batches are 1 device too. Explicit later batches can go up to 5. Any failed batch pauses the deployment, with no auto-continue. After the canary succeeds, it also pauses, and an explicit Continue is needed to expand. Existing in-flight deployments (`pause_after_canary=0`) still have the driver open the next batch automatically
- `Stuck` is first-class and has its own filter. The first button is "list those 12 devices", not "push again"
- Canary promotion is locked until "one full working day has passed **and** the canary set has no silent failure"

### Risk 3: anxiety about ten tickets grows a scheduler before there is data

Handling: occupancy and the ledger are written from Phase 2, but **the scheduler has a hard gate** (the weekly table ritual in the private working notes, which are not in this public repository), and by default it is not written in the first year.

Most of the time the answer is "the static assignment points at the wrong place". Change the assignment, wait seven days, and it is solved, and that needs no code at all. The system only gives sentences ("`claude-01` seen on 8 devices, peak 5; `claude-03` seen on 0 devices. Move 3 devices to `claude-03`"), **not a button that does it automatically**.

---

## 10. For the first person who clones this repo

**The defaults are other people's baseline.** That person will not read the five rounds of our debate. They will only use the defaults.

- `bat-server` binds to a private network address and does not open to the public internet
- The Agent only makes outbound calls, and devices open no inbound control port
- OAuth tokens do not leave the node
- A new upstream release is only detected and only opens a PR. **It is never released automatically**
- A CLI with an unknown version: reads continue, **writes are disabled**
- The first batch of a new deployment is 1 device and stops on failure. After the canary succeeds, an explicit Continue is needed

Anyone who loosens these takes the responsibility.
