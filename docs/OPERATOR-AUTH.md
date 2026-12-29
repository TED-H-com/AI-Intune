# Operator identity, permissions, and browser boundary

A Traditional Chinese original from 2026-12-12 is kept in [OPERATOR-AUTH.zh-TW.md](OPERATOR-AUTH.zh-TW.md); this English document is the current one.

For a shorter overview, start with the [security model](OPERATOR-AUTH.en.md). This file is the full contract.

## Auth modes

Local accounts are the default for the recommended [Autopilot quick start](AUTOPILOT.md). The binary itself defaults to `tailscale`; choose with `CLAWCTL_AUTH_MODE` or `--auth-mode`.

| Mode | Operator authentication and listener |
|---|---|
| `tailscale` | Advanced private mesh: literal Tailscale listener, LocalAPI WhoIs, exact capability grants; no local account login. |
| `local` | Autopilot: local admin session cookie, public Host pinned to `CLAWCTL_PUBLIC_URL`; wildcard/loopback listeners allowed. |
| `both` | Local session first; absent cookie may fall back to WhoIs only with a literal Tailscale listener and valid grants/LocalAPI. An invalid cookie never falls back. Wildcard/loopback listeners provide local auth only. |

Forwarded headers never establish operator identity. Local mode includes setup-code bootstrap, multiple admin accounts, login rate limits and lockout; see [Autopilot security and recovery](AUTOPILOT.md#security-model-and-current-limits). Without a service token, operator CLI/MCP uses the Tailscale path; on a public Hub, use a [service token](OPERATOR-AGENT.md#service-token-client). Local maintenance CLI commands are documented separately in Autopilot.

At `/setup`, enter the value of `CLAWCTL_SETUP_CODE` set at startup. If it was unset, use the generated code in the current Hub log. The Hub never logs a supplied code. Setup checks the setup code first and keeps the entered username on a refusal. Sign-in and account confirmation forms show the failure limits. When requests arrive too quickly, the form and the `Retry-After` header give the wait in seconds.

Account security can regenerate ten recovery codes with the current password and an unused authenticator code; recovery codes are not accepted. All previous codes are invalidated. Failures count toward the shared account/client lockout. New codes are shown once, and the regeneration audit contains no codes. Alternatively, stop the Hub and run `clawctl-hub regenerate-recovery-codes --db PATH --username U`, then restart it; the host command requires MFA enabled and prints one code per line.

## Quick start (English)

This existing quick start describes the advanced **tailscale** mode. For local accounts and HTTPS, start with [Autopilot](AUTOPILOT.md).

### Operator request checks
On every operator request (web console or `/v1/operator/*` API), the Hub verifies:
- **Authority / Host pinning**: The HTTP `Host` header must strictly match the literal Tailscale listener `IP:port` configured at startup (e.g. `100.64.200.2:8787` from `CLAWCTL_LISTEN`). Request headers like `Forwarded`, `X-Forwarded-*`, `X-Real-IP`, `Tailscale-*`, or `Authorization` are untrusted caller-controlled bytes and ignored for operator identity. This prevents DNS-rebinding attacks against authenticated browsers.
- **LocalAPI WhoIs**: The Hub inspects the connection peer via Tailscale LocalAPI `WhoIsForIP` (`Request.RemoteAddr` against the listener IP). The caller must be a non-tagged node owned by an explicit Tailscale user profile with stable user and node IDs.
- **Three capabilities**:
  - `<prefix>-view`: Read-only access to the web console, Prometheus `/metrics`, and viewing machines, jobs, deployments, artifacts, reports, and audit logs.
  - `<prefix>-operate`: Operational actions, including opening terminal sessions, terminal connect BATs, verifier dispatch/assignment, and deployment continue, skip failed batch and retry.
  - `<prefix>-admin`: Administrative mutations, including enrollment token creation/revocation, registration limits, channel assignments, machine lifecycle, policy publication, and retention pruning.
- **No implied inheritance**: Capabilities are strictly non-hierarchical (`admin` does NOT imply `operate` or `view`). To grant full administrative access, a Tailscale grant must explicitly include all three capability keys.
- **Daemon requirement**: The Hub host requires `tailscaled >= 1.100.0`. Earlier daemons may ignore destination scoping on capability lookups; the Hub fails closed if `tailscaled` is older.

### Choosing the capability prefix
The capability prefix format is strictly validated by `NamesForPrefix` as `<domain>/cap/<app>`:
- Exactly three slash-separated components.
- All lowercase, without whitespace.
- The domain must have at least two labels (e.g. `example.com`), each matching `^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`.
- `tailscale.com` and `tailscale.io` (and their subdomains) are reserved and rejected.
- The `<app>` slug must match `^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`.

Use a domain you control, e.g. `example.com/cap/clawctl`. If you do not have a custom domain, use your GitHub Pages domain: `<your-github-username>.github.io/cap/clawctl`.

Set the exact same value in `CLAWCTL_OPERATOR_CAPABILITY_PREFIX` (or `--operator-capability-prefix`).

### Tailnet policy configuration (HuJSON)
Merge the following snippet into your Tailnet policy file in the Tailscale Admin console (**Access controls**). Merge into existing `tagOwners` and `grants` sections; do not overwrite or replace the entire file. Use the editor's built-in validation before saving.

```hujson
  "tagOwners": {
    "tag:clawctl-hub":   ["autogroup:admin"],
    "tag:clawctl-agent": ["autogroup:admin"]   // optional, if you tag managed machines
  },
  "grants": [
    // 1. Operators: reach the Hub port AND get the three app capabilities.
    { "src": ["you@example.com"], "dst": ["tag:clawctl-hub"], "ip": ["tcp:8787"],
      "app": { "example.com/cap/clawctl-view": [{}], "example.com/cap/clawctl-operate": [{}],
               "example.com/cap/clawctl-admin": [{}] } },
    // 2. Managed machines (agents): reach the Hub port only, no capabilities.
    { "src": ["tag:clawctl-agent"], "dst": ["tag:clawctl-hub"], "ip": ["tcp:8787"] }
  ]
```

- **`dst`**: May be the tag (`tag:clawctl-hub`) if the Hub joined with a tagged auth key (such as Fly or Docker packs), or the Hub's literal Tailscale IP (e.g. `["100.64.200.2"]`) if running on a host joined interactively as a user (`tailscale up`).
- **`src` for operators**: The operator grant's `src` user gets the capabilities on every device logged in as that user; to narrow it, list specific devices instead.
- **`src` for agents**: May be `tag:clawctl-agent`, specific host IPs/names, or `autogroup:member`. If your tailnet policy still contains the default allow-all grant, grant 2 is already covered, but grant 1's `app` block is always required.
- **Port**: The port in `tcp:8787` must equal the port configured in `CLAWCTL_LISTEN` (or `--listen`).
- **Capabilities**: A view-only operator receives only `example.com/cap/clawctl-view`. Grant all three keys to full operators.

### Tagged Hub hosts
- `install-hub.sh`'s final homepage probe runs from the Hub host itself; on a tagged host it always fails with `HUMAN_PRINCIPAL_REQUIRED`. Use `install-hub.sh` on a host joined as a user, or use the Docker/Fly packs (which do not run that probe) and verify from your own device.
- On any tagged Hub host (the Fly pack, or a VM joined with a tagged auth key), operator CLI commands that call the Hub API from that host (e.g. `clawctl-hub machines`, `clawctl-hub enroll-token`) are rejected the same way. Use the web console, or the CLI / `clawctl-operator` from your own tailnet device that is logged in as the grant `src` user. Local-only commands (`clawctl-hub notify-check`, the stopped-service `--db` break-glass path) are unaffected.

### First-login verification
Open `http://<tailscale-ip>:<port>/` in a web browser from a device on your tailnet, logged in to Tailscale as the user specified in the grant's `src` (`you@example.com`).

- **Success**: The browser loads the clawctl operator console / dashboard with HTTP 200.
- **Common failures**:
  - **HTTP 403 Forbidden (`OPERATOR_CAPABILITY_REQUIRED`)**: The Tailscale user identity is missing the required capability (error detail: `Tailscale identity is missing <prefix>-view`). Verify that the `app` map in your Tailscale grant contains `<prefix>-view`.
  - **HTTP 403 Forbidden (`HUMAN_PRINCIPAL_REQUIRED`)**: The request arrived from a tagged machine rather than a personal user node (error detail: `operator plane accepts only non-tagged devices with explicit Tailscale users`). Ensure your browser is running on an operator device logged into Tailscale with a human account.
  - **HTTP 421 Misdirected Request (`OPERATOR_AUTHORITY_REQUIRED`)**: The request used a MagicDNS name (e.g. `http://hub-node.ts.net:8787/`) or another hostname instead of the literal listener address (error detail: `Open the Hub at its Tailscale IP and port`). You must browse to the exact literal `http://<tailscale-ip>:<port>/`.
  - **HTTP 503 Service Unavailable (`AUTH_SOURCE_UNAVAILABLE`)**: Tailscale LocalAPI is unreachable, `tailscaled` is not in the `Running` state, or the installed `tailscaled` version is older than `1.100.0`. Check `journalctl -u tailscaled` and ensure LocalAPI socket access is available.
  - **HTTP 503 Service Unavailable (`AUTH_CONFIGURATION_INVALID`)**: The Hub's configured destination IP does not match any Tailscale IP currently assigned to the host.

The sections below are the full contract and the test-pinned route tallies.

---

> The text below says that clawctl has no accounts, passwords, or cookie sessions of its own. That statement and the Tailscale identity contract apply to `tailscale` mode. For local accounts with public HTTPS, see [Autopilot](AUTOPILOT.md).

> **Status (2026-09-07 21:58Z): Live.** Tailscale grant, Hub env,
> deterministic CLI discovery, writer fence, and `88fb5ff` enroll-token slice are live; the boundary
> in this document is the formal operator plane contract.

Jobs, Deployments, Artifacts, Updates, and Machine Lifecycle routes use this live boundary. A candidate contract does not pass itself off as live acceptance.

`7c3c0bb` delivered the auth boundary first. `bf39c04` then put deterministic CLI discovery, the process-lifetime writer fence, and the upgrade lock handoff live. §6 keeps separate evidence for the two rollouts and does not backdate the later version's acceptance to the earlier one.

clawctl has no accounts, passwords, cookie sessions, or role database of its own. The Hub's operator plane uses the node identity, tailnet user, and grants app capabilities that Tailscale already maintains. Browser CSRF protection uses the Go standard library. This follows the project's principle: general capabilities belong upstream, and clawctl keeps only the meaning of which product operation needs which permission.

Upstream contracts:

- Tailscale grants app capabilities: <https://tailscale.com/docs/features/access-control/grants/grants-app-capabilities>
- Tailscale grants syntax: <https://tailscale.com/docs/reference/syntax/grants>
- Go LocalAPI `Client.WhoIsForIP`: <https://pkg.go.dev/tailscale.com/client/local#Client.WhoIsForIP>
- Go `http.CrossOriginProtection`: <https://pkg.go.dev/net/http#CrossOriginProtection>

## 1. What a check proves and what it does not

Every request that matches a registered UI or operator API route must first have an HTTP `Host` equal to the literal Tailscale listener `IP:port` pinned at startup. The Hub then calls `WhoIsForIP` with `Request.RemoteAddr` and that listener IP. The Hub does not read `Forwarded`, `X-Forwarded-*`, `X-Real-IP`, `Tailscale-*`, or `Authorization` to decide who the operator is. In the current direct-tailnet topology, those are only HTTP bytes that the caller can fill in.

The `Host` check does not treat a header as identity. It pins the server authority. Without it, when an authorized workstation browses a malicious site, that site could use DNS rebinding to point `evil.example` at the Hub and send requests that are same-origin for the malicious site itself. Only the literal listener authority is accepted today. MagicDNS and custom hostnames wait for an explicit allowlist, and the Hub does not guess them from DNS or from request headers.

A successful decision proves three things:

1. The source is a node without tags that tailscaled knows.
2. The node has an explicit tailnet user profile and stable user and node IDs.
3. For this source and this Hub destination, Tailscale returns the exact app capability that the route requires.

It does not prove that the person at the keyboard right now just completed sign-in or MFA. If Entra Conditional Access, fresh MFA, explicit logout, or a browser session is needed later, add oauth2-proxy or Entra OIDC in front of the operator plane. Do not rename the current node-owner assertion as that kind of guarantee.

The producer plane uses bearers, and there are two kinds: the machine bearer and the verifier bearer. They live in different tables and different hash namespaces, and neither accepts the other. A machine bearer sent to `POST /v1/verifications` returns 401, and a verifier bearer sent to `POST /v1/jobs/{id}/verifications` also returns 401. Neither can be used as an operator credential. Every authentication failure returns the same message, which does not reveal whether the credential is unknown, revoked, or from another plane. A verifier credential appears in plaintext once, in the fresh registration response. After that, list, detail, preview, receipt, audit, and replay have no such field. The only recovery from a lost credential is to revoke it and register again.

## 2. The three capabilities do not imply each other

An environment variable or a flag sets the required prefix explicitly, for example:

```text
CLAWCTL_OPERATOR_CAPABILITY_PREFIX=example.com/cap/clawctl
```

The Hub recognizes only three fixed keys, and they take no parameters:

```text
example.com/cap/clawctl-view
example.com/cap/clawctl-operate
example.com/cap/clawctl-admin
```

The code has no `admin ⇒ operate ⇒ view`. An administrator who needs the full console must get all three keys explicitly from Tailscale policy. This keeps the policy as the authority, and the Hub does not reinterpret it through a role hierarchy of its own.

Current route classification:

| Capability | Route |
|---|---|
| `view` | Prometheus `GET /metrics` (plain text; 403 without a grant); every registered HTML/CSV `GET` except the terminal page, the terminal connection, and the new and edit schedule forms (`operate`), and the account security, user, service-token, secrets, and disk policy pages (`admin`); the same-origin form `POST` that sets the console navigation language (the only unsafe `view` route that a person can call; the legacy `POST /v1/operator/service-tokens/rotate` is also classified `view`, but a person gets 401 and any service token gets 403 `SERVICE_TOKEN_ACTION_FORBIDDEN`); operator Machines, Jobs, Deployments, and Artifacts list and detail, Store packages, Profiles, job evidence, the collect diagnostics bundle (not open to service tokens), machine evidence, artifact-fetch operation list and detail, the Updates, Audit, Changes, and Reports landing pages, the daily report preview and the device event timeline (with CSV export), the data disclosure page and per-device retained data (with CSV export), the fleet health read, Tailnet and Retention reads, the enrollment limit read, the software inventory (with CSV export), the update report (with CSV export), machine-channel, machine-lifecycle, Agent credential state, pending enrollment-ticket metadata, verifier registry list and detail, and disk-clean summaries `GET` |
| `operate` | Connect BAT; opening a terminal; the terminal page; the terminal connection; Web and JSON preview/apply for deployment Continue/Retry, skip failed batch, the noop diagnostic, Sync device data, and Collect diagnostics; Web and JSON preview/apply for verifier assignment (naming a verifier to check one job); schedule create, edit, preview, apply, and run-now on the Web and in JSON, and catalog script-run preview/apply in JSON (a request that names a write-class script, or a schedule that runs one, requires `admin` instead, as does a script run of `disk-deep-report-v1` or a request body over 64 KiB) |
| `admin` | Web and JSON preview/apply for enroll-ticket create and pending-ticket revoke, Agent credential rotate and revoke, enrollment limit set and remove, channel assignment, machine lifecycle, identity acceptance, Hub registry rename and notes, Tailnet ignore, device configuration policy publication and assignment, device compliance policy publication and assignment, and retention prune; the operator machine-channel `PUT`; Web and JSON preview/apply for artifact fetch, Standard Store package publication, Profile publication and Assignment, and deployment Create/Abandon; Web (Tenant administration > Verifiers) and JSON preview/apply for verifier registration and revocation; Web and JSON preview/apply for disk-clean profile, dry-run, canary, continue, and abandon (the maintenance page is read-only) |

The rows name route groups. `operatorRoutePolicies` in `cmd/clawctl-hub/operator_boundary.go` holds the complete classification of every route.

With `ERROR_INGEST_ENABLED=true`, operators with `view` can read [error records](ERROR_API.md#operator-reads) in Reports, on device pages and through the operator API and CLI. A View service credential can read the four `/v1/operator/error-records/` operations on its allowlist. The separate `/api/v1/errors/*` reads still require the `errors:read` bearer.

This Tailscale surface excludes the 6 public account operations that [API-SURFACE.md](API-SURFACE.md) lists separately. It includes the new Admin keyed-installer download.

One more non-operator route is the opt-in signed chat webhook `POST /v1/channels/{id}/inbound`, which has its own provider authentication. See [CHANNELS.md](CHANNELS.md).

Both AI file restore POSTs require a human Admin. View access covers `GET /v1/operator/ai-file-restores`, including service tokens scoped to that route. Only the machine running the approved job can fetch `GET /v1/ai-policy/restore-grants/{job_id}` with its machine bearer.

The code route manifest has 492 operations: 38 non-operator routes and 454 operator routes. The operator manifest's exact capability tally is `view=173`, `operate=54`, and `admin=227`. Of the operator routes, 217 are `/v1/operator/*` JSON routes and 237 are HTML/BFF/CSV/download routes. A route manifest test pins these numbers, and implied inheritance from a higher capability cannot make them add up.
The 492-operation boundary includes the machine-bearer bootstrap readiness receipt and the Agent credential exchange, the operator-only bundle download, Tailnet Settings, Retention Maintenance, the AI usage report, the data disclosure page, the enrollment report, the daily report preview, the fleet health read, the OpenClaw installs read, the update rings read and pages, update ring pause and resume, the Stable wait setting, skipping the Stable wait for one version, the update report, the error records report, the Attention queue with its acknowledge, defer and reopen decisions, the enrollment limit, the software inventory, per-device installation status, the published versus assigned comparison, Hub registry rename and notes, Agent credential rotation and revocation, Sync device data, Collect diagnostics and its bundle read, the API reference page, the network requirements page, the verifier registry and verifier assignment, disk-clean summaries and publication, and the board, publish, dry run, canary, continue, and abandon steps of the disk-clean console page.

`GET /v1/operator/ai-policy/helper-install?machine=ID` requires Admin and refuses service tokens. Only Admin sees the install command on the device page. The signed link authorizes `GET /v1/ai-policy/helper/{target}` for one hour or until the Hub restarts.

Disk policy and approval-decision JSON applies accept boundary-authorized human
Tailscale admins or local admins with a current session MFA proof, checked before
idempotency replay. Expired local sessions use the Hub UI step-up flow.

At startup, the Hub compares the operator route manifest with the routes actually registered, in both directions. The 38 routes that bypass the operator boundary have their own complete manifest, and the two manifests cannot overlap. Those 38 are 33 machine transport routes, 2 verifier transport routes, `/healthz`, `/version`, and one signed chat webhook. Of these, `POST /v1/verifications` (write schema v2) and `GET /v1/verification-assignments` use the verifier bearer instead of the machine bearer. The manifest still classifies them as non-operator, because they also bypass the operator boundary.
Machine plane routes must have a literal second segment after `/v1/`, and that segment cannot be `operator`. Patterns such as `/v1/{plane}/...` and `/v1/{rest...}`, which could shadow the operator API in the root mux, are therefore rejected. A new route without a classification, a policy for a route that does not exist, a duplicate route, or an invalid classification makes the Hub refuse to start. The runtime still keeps its fail-closed checks.

`POST /api/v1/machines/{id}/errors` uses the machine bearer. `GET /api/v1/errors`, `GET /api/v1/errors/top` and `GET /api/v1/errors/limits` require a separate `errors:read` token. These four machine transport routes grant no operator authority. With ingest off, only reads with a valid read token receive a JSON 404 with `ERROR_INGEST_DISABLED`. Other reads and all uploads receive a plain-text 404. Uploads bypass authentication while ingest is off.

## 3. Tailscale grant for the Hub host

In the Tailscale admin console, under access controls, merge the following entry into the existing `grants` array. Do not overwrite the rest of the policy:

```json
{
  "src": ["operator@example.com"],
  "dst": ["100.64.200.2"],
  "ip": ["tcp:8787"],
  "app": {
    "example.com/cap/clawctl-view": [{}],
    "example.com/cap/clawctl-operate": [{}],
    "example.com/cap/clawctl-admin": [{}]
  }
}
```

Validate it with the Tailscale policy editor's own validation and test features before you save. This grant limits the source identity, the Hub destination, and TCP reachability together. The Hub then gets the destination-scoped app capability from `WhoIsForIP` and makes the application-level decision.

Then add this line to `~/.config/clawctl/hub.env` on the Hub host:

```text
CLAWCTL_OPERATOR_CAPABILITY_PREFIX=example.com/cap/clawctl
```

The file itself is not a credential, but it keeps the existing `0600` mode. `--listen` must be an explicit Tailscale IP (currently `100.64.200.2:8787`). A hostname, `0.0.0.0`, a LAN or public IP, and loopback are all rejected before the database opens. The authority destination is never derived from the HTTP `Host`. If `CLAWCTL_PUBLIC_URL` is still set, it must equal the derived `http://100.64.200.2:8787` exactly, apart from a trailing slash. There is no TLS termination or trusted hostname allowlist today, so any other URL is rejected before the database opens. It therefore cannot produce a daily report link or an enroll command that the UI would refuse.

Before every authorization, the Hub also confirms through LocalAPI that tailscaled is at least `1.100.0`. An older daemon may ignore `dst_ip` and return capabilities that are not limited to the destination, so the Hub always fails closed. The live machine currently runs `1.102.2`.

### 3.1 CLI discovery is not a second grant

The Tailscale grant above is a persistent policy, and the user does not run it again for every operation. For every HTTP request, the Hub checks the current source, destination, and capability again with the tailscaled LocalAPI. The CLI itself stores no token and does not fake a login header.

The only thing the CLI stores is the Hub origin. The normal order is fixed:

1. explicit `--hub-url`
2. `CLAWCTL_HUB_URL`
3. `${XDG_CONFIG_HOME:-$HOME/.config}/clawctl/operator.json`

`operator.json` has only one field:

```json
{"hub_url":"http://100.64.200.2:8787"}
```

A fresh `install-hub.sh` starts the service and proves with an HTTP 200 from the operator homepage that the local principal has `view`. It then writes this file atomically. It does not claim to have checked `operate` or `admin`. A forward `upgrade-hub.sh` works before it stops the live Hub. It uses the candidate and the environment that systemd actually resolves to prove the three separate keys `view,operate,admin` from one coherent LocalAPI `CapMap`, and only then writes the file atomically. Both scripts set the `clawctl` config directory to `0700` and the file to `0600`.

The scripts and Go's `os.UserConfigDir` use the same rule. When `XDG_CONFIG_HOME` is set, it must be a canonical absolute path, and the operator config is written under that root. Only when it is unset is `$HOME/.config` used. This rule applies only to operator client discovery. The systemd unit and `hub.env` stay at `$HOME/.config/systemd/user` and `$HOME/.config/clawctl`, and they do not move with a custom XDG root. Another operator workstation only needs to create the same file once, or set the environment variable. The browser still opens the URL directly and does not read the local CLI config. If the selected source is empty, malformed, or unsafe, the command fails at once and does not guess further down the list. `agent.json` holds the machine bearer, systemd parses `hub.env`, and `CLAWCTL_PUBLIC_URL` is a server assertion. None of the three is an operator discovery authority.

The client and the server share a strict endpoint parser. Today it accepts only `http://<canonical-literal-Tailscale-IP>:<nonzero-port>`, with no base path, userinfo, query, or fragment. The CLI turns off ambient HTTP proxies and refuses redirects. The machine mutation client checks that the machine ID, channel, display name, revision, and ETag match the original request. The Machines and Jobs read clients also strictly decode the schema, reject nested unknown, duplicate, or null fields and trailing body data, enforce size limits, and check cross-field invariants. They do not accept incomplete or contradictory data just because the HTTP status is `2xx`. Before any I/O, the Machines list client also validates all filters and the cursor. It checks the creation ceiling, page order and continuation, global and matched totals, state lower bounds, and safe projection evidence, and it rejects health evidence later than `evaluated_at`. The Deployment client also checks the preview schema, policy, and canonical lowercase `sha256:` digest, the canonical target order, artifact and promotion coherence, the control revision, retry lineage, fresh and replay status, and header and body replay evidence. Independent evidence in the Deployment detail follows the same rule. Every target with an opened job must carry one of eight verdicts. `absent` must have zero rows, and zero live producers must be `producer_revoked`. A target without an opened job must carry no verdict. The client recomputes the deployment-level rollup from the targets itself. `release_mismatch` and `release_unreported` must also sit in fixed positions. For Job evidence v6, the strict client also recomputes `version_reported` and `version_matches_job` and does not trust the verifier's judgement or stdout. If the rollup disagrees with the targets in any way, the whole response is rejected. The client does not pick one side as the answer.

Before any I/O, the Machine lifecycle strict client also rejects a non-canonical machine ID, state, revision, digest, typed confirmation or reason, and incomplete retry coordinates. The response must satisfy all of these invariants together: machine, state, and revision; `ETag`; fresh and replay header and body; denominator; credential authentication; pending-ticket redemption; retired timestamp; transition event; and blockers. The client does not accept a contradictory receipt just because the JSON decodes or the HTTP status is `2xx`.

The Artifact client likewise strictly decodes nested unknown, duplicate, and null fields and trailing body data. It checks size limits, status and count, digest and time, operation state, phase, and progress, and result and failure invariants. Without an explicit transport, `artifact list/show` and `artifact fetch list/show` must use deterministic discovery over HTTP. `artifact fetch` first gets a fixed-policy preview, then enqueues durably with a typed exact version, a reason, an `Idempotency-Key`, and the preview digest. The production CLI rejects `--registry` and `--max-bytes`, so a caller URL cannot become an SSRF authority. Only an explicit `--db` enters the stopped-service lifecycle, writer, and systemd fence.

Before it sends the apply, an HTTP artifact enqueue creates a private canonical recovery receipt. The receipt binds the exact request, the idempotency key, the private reason, the preview digest, and the normalized Hub authority. By default the parent directory is `0700` and the file is `0600`, and the receipt is fsynced and revalidated before the request goes out. After an ambiguous response, the only option is an exact replay with `artifact fetch --recovery-file <absolute-path>`. The receipt gets an inode-checked cleanup only after the complete result is printed. A clear 4xx rejection also clears it once the canonical decision arrives. A 5xx response or transport ambiguity keeps it for an exact replay. The private reason is never echoed to the terminal.

Like the Machines reads, `clawctl-hub job list`, `job show`, and `job evidence` must use the deterministic discovery over HTTP described above when no transport is explicit. A failure in discovery or in response validation must never fall back silently to SQLite. `deployment preview/create/list/show/continue/retry/abandon` follows the same rule. A mutation first previews. It then applies with the digest, the typed confirmation, the idempotency key, and, for an existing deployment, the control and opened-batch preconditions. The opened batch must be at least 1. When the control revision is exhausted, all three action eligibilities list a blocker and mutation is refused.
After an ambiguous response, only the complete original set of canonical inputs may be reused. Changing only the key or the revision is not allowed.
Before the apply, the four deployment HTTP mutations write the exact request, key, private reason, CAS pointers, and normalized Hub authority to a private canonical recovery receipt. By default the directory is `0700` and the file is `0600`, and the receipt is fsynced and revalidated before sending. The same action can replay it exactly with `--recovery-file`. The file gets an inode-checked cleanup only after the complete result is written, and the private reason never appears in the terminal.
Only an explicit `--db <absolute-canonical-existing-ledger>` enters the stopped-service lifecycle, writer, and systemd fence. `job create --kind noop` uses the canonical diagnostic preview/apply operator service. In normal mode it uses deterministic discovery over HTTP, and only an explicit `--db` enters the same stopped-service fence.

`clawctl-hub machines show <name-or-id>` and all `clawctl-hub machine` commands with `--machine` accept a device ID or an exact display name. For HTTP requests, use at most 256 UTF-8 bytes with no surrounding whitespace, control characters or formatting characters. Name lookup over HTTP requires only `view`. Using an enrolled ID directly requires only the permissions for the operation.

`clawctl-hub machine identity` uses discovery HTTP by default.
Web and JSON identity preview and acceptance require exact `admin` on locked routes ineligible for service tokens.
The operator confirms the display name and supplies a reason. The decision records the authenticated actor. The audit log and device timeline show each identity’s report times and count and mark the identity kept.
An explicit `--db` uses the stopped-service writer fence.

In normal mode, `clawctl-hub machine lifecycle` also uses only deterministic discovery over HTTP. Read, `--set active|retired --preview`, and apply all use the same strict client. Apply does not fill in the display name from the GET as the confirmation. It requires the operator to give `--confirm-name` and `--reason` explicitly. After an ambiguous response, the original `--idempotency-key`, `--expected-revision`, and `--preview-digest` may only be reused together, never mixed with a new preview. When an apply gets no answer, or a Hub error (HTTP 5xx) other than Hub busy, the CLI prints that retry as one exact `Retry:` command. A refusal (HTTP 4xx) says nothing changed and prints no retry. The retry states the outcome recorded for the request and, when the device has changed since, its current state and the command that applies the requested state again, addressed by machine ID and confirmed with the name the device has now. Only an explicit `--db` enters the same canonical service with the Hub stopped. The old top-level `retire` is only a safe alias. It no longer keeps a direct Store bypass without a revision or preview.

## 4. HTTP and error contract

The order is fixed:

```text
route classification → pinned Host authority → LocalAPI authorization → CrossOriginProtection → handler
```

Status codes:

| Condition | HTTP | code |
|---|---:|---|
| `Host` is not the pinned listener authority | 421 | `OPERATOR_AUTHORITY_REQUIRED` |
| Tailscale cannot find the peer, or the source is not a tailnet IP | 401 | `OPERATOR_IDENTITY_REQUIRED` |
| Tagged node, or no explicit user | 403 | `HUMAN_PRINCIPAL_REQUIRED` |
| Missing the exact capability | 403 | `OPERATOR_CAPABILITY_REQUIRED` |
| Cross-origin browser write | 403 | `CROSS_ORIGIN_REQUEST` |
| LocalAPI or socket failure, timeout, or daemon too old | 503 | `AUTH_SOURCE_UNAVAILABLE` |
| Malformed app capability or route manifest | 503 | `AUTH_CONFIGURATION_INVALID` |

An auth, Host, or CSRF denial on a registered `/v1/operator/*` route returns stable JSON `{"code","message"}`. A Web route returns an HTML explanation page. Unknown paths and method mismatches have no domain handler. They keep the 404 and 405 of Go `ServeMux` and are not disguised as a classified API contract. Every operator response sends `Cache-Control: no-store`, a CSP, `frame-ancestors 'none'`, `nosniff`, and `Referrer-Policy: no-referrer`.

The JSON operator routes (see §2 for the full count) include Machines, Jobs, Deployments, and Artifacts reads, job evidence, machine evidence, artifact-fetch preview, create, and operation read, Updates, Audit, and Changes reads, machine channel, machine lifecycle read, preview, and apply, enroll token, pending-ticket revoke, and Deployments create, continue, retry, and abandon preview and apply.
Every read requires exact `view`. Deployment Continue and Retry require exact `operate`. Create, Abandon, artifact fetch, and the other admin mutations require exact `admin`. A preview writes no state and returns a policy-bound digest with an explicit list of effects. An apply without a preview returns 428 `PREVIEW_REQUIRED`. An expired enrollment policy digest returns 412 `PREVIEW_STALE`, and a change to the deployment snapshot or material returns 412 `DEPLOYMENT_PREVIEW_STALE`. A plan with no machine that can be scheduled returns 409 `DEPLOYMENT_NO_INCLUDED_TARGETS`. The same idempotency key with a different body or operation returns 409 `IDEMPOTENCY_CONFLICT`. A fresh Deployment Create or Retry returns 201, and a fresh Continue or Abandon returns 200. A successful replay returns 200 with `Idempotency-Replayed: true`, and the body states `replayed=true`. A replayed rejection keeps the original domain error status and code and marks the replay with the same header. The error body does not pass itself off as a success receipt. All six planning fields of a Create apply must be explicit. A missing or null field, or an explicit `0` for batch or timeout, is stopped by an audited transport rejection before it reaches the service or the idempotency ledger. A cached Deployment success can replay only when all of these agree: the canonical success receipt, the original typed confirmations bound to the request digest, the action lifecycle, the complete durable deployment, job, and target graph, and the single original success audit. A Retry also checks its whole ancestor lineage again. The graph check covers the desired-state identity, the target machine registry, known job states, and terminal-state and `terminal_at` evidence. Owner admission also rejects a non-terminal job on the same resource that a finished or corrupt ledger hides. A delayed batch or Continue that opens jobs again, a Retry, a promotion, and cached-success evidence check the linked job artifact digest and OpenClaw spec job by job. A fresh finish-only Continue or Abandon does not depend on material that was taken down. Promotion lineage checks the stored batch plan again for every generation. A cached rejection is checked against the canonical rejection code and detail and the single original failed audit, without reading today's fleet state again. A corrupt or orphaned cache fails closed and does not copy a forged value into the audit.
A fresh enrollment create also returns 201, but only that response delivers the plaintext token. A replay returns only a redacted receipt. To recover, revoke the original ticket if it is still valid. Retire the registration that never reported, then create a new registration and ticket. There is no reissue for the original machine today, and the secret is never shown again or issued a second time.

An artifact fetch preview returns 200 and enqueues nothing. A fresh create and a successful replay both return 202, and `Idempotency-Replayed: true` together with `replayed=true` in the body proves a replay. If the metadata changed by the time of the apply, the apply returns 412 `ARTIFACT_FETCH_PREVIEW_STALE`. If an active operation already exists for the same package and version or the same material, it returns 409 `ARTIFACT_FETCH_ACTIVE`. A temporary registry or prepare failure returns 502. Nothing is enqueued and the key is not used up. An operation read requires only exact `view`, and enqueue and preview require exact `admin`. The worker-only tarball URL, run token, idempotency key, request digest, and private reason never enter the safe operation response.

The Jobs read list cursor fixes the original filters and the creation ceiling of the first page. Later pages do not include jobs created after the ceiling, but this is a **live keyset**, not a database snapshot. The state, lease, and event and verification counts of existing rows can still change, and rows can move in and out of a state filter between pages. A cursor is valid only for a continuous traversal of the same ledger generation. After stopped maintenance, a restore, or a manual `VACUUM`, discard old cursors and read the first page again. The server does not treat a hidden rowid as a durable generation token. The JSON detail returns only bounded metadata for desired state, events, and verifications. It deliberately omits the raw desired spec, event payloads, verifier commands, stdout and stderr, and free-form detail, and the safe Store query does not select raw content columns. Agent event payloads and verification excerpts are capped at 64 KiB when written, and verification commands at 16 KiB.
Beyond this safe projection, `GET /v1/operator/jobs/{id}/evidence` (exact `view`), `job evidence`, and the HTML job detail share the `schema_version=6` typed evidence DTO of `operator.Service.JobEvidence`. The desired spec, the verifier rule, command, and output, and the rejected code and detail are scrubbed. Each field is truncated to its own stated `max_bytes` and carries bytes, truncated, and issues. A raw payload returns only its byte count. HTML no longer has a raw Store-model bridge. Events and rejections name the producer: the executor agent or the Hub dependency scheduler. New event and verification rows record the producer ID and kind, role, authority, and row provenance, and verifications also store the Hub's received_at. Legacy rows keep provenance as not recorded and received_at as null.
`independent` is a separate second section. Its verdict is one of eight: `absent`, `producer_revoked`, `digest_mismatch`, `release_mismatch`, `stale`, `failed`, `release_unreported`, or `passed`. Each row carries the verifier's kind, ID, display name, failure domain, and revocation state, the `verifier_bearer` authority, and two time coordinates: the verifier's self-reported clock and the Hub's `received_at`. `current_release` also carries a structured `observed_version`. The Hub recomputes `version_reported` and `version_matches_job` against the exact OpenClaw version in the desired spec, without parsing stdout.
`disclosure.independent_verifier` is computed from the job's live producer count and is not a constant. A job that an independent producer reported on computes `true`, and a job without a report stays `false`.

v5 also added `independent.assignments`. Each row says which verifier was assigned to look at this job, when it was assigned, and which of four exclusive states applies: `reported` (independent evidence was sent), `producer_revoked` (the assigned verifier was revoked and will not report), `waiting_for_job` (it will be handed out when this job finishes), or `awaiting_report` (handed out, waiting for the report). This section exists so that the `absent` verdict can tell "nobody was assigned" apart from "someone was assigned but has not reported yet". Every state is derived from existing facts, and no field can be declared complete.
The role in the executor section is still only executor. An operator screen or API that reads both sections does not count as two observations.

`GET /v1/operator/machines/{id}/evidence` (exact `view`), `machines evidence`, and the machine HTML detail share Machine evidence v6 from `operator.Service.MachineEvidence`. The observer agent under the machine bearer collects both systemd data and journals: the first from systemd metadata, the second from `journalctl`. OpenClaw writes run summaries to its own sqlite, and the same observer agent relays them. Systemd metadata also lists the producer, agent and Hub clocks, an invalid count, and bounded paging. MainPID does not exist in the DTO: `systemd_main_pid_excluded=true`, and `systemd_state_is_work_outcome=false`. The DTO marks producer and relay separately and fixes `independent_verifier=false`, `status_is_outcome=false`, and `terminal_outcome_recorded=false`. An OpenClaw `status=ok` must never be read as task success. Journal err and example text get secret-shape redaction on the agent. Run summaries have no redaction step, so the two disclosure booleans must not be merged. All text is scrubbed field by field within bounds, and block fields keep only LF and TAB. Each response section holds 1..100 entries and returns a truthful total and truncated flag, and the strict client also has a 32 MiB response cap. `read_failed` is separate from quiet, and the agent's own line cap is separate from Hub byte truncation. A unit without a journal observation is listed as not collected, not as quiet. A journal that exists but cannot be decoded is counted separately as undecodable. The two in-process reads of the machine detail share an evaluation cutoff, but they are not an atomic snapshot across queries.
The credential section of the same DTO returns only local file status, the verification method, a bounded note and error, renewal history, and bounded peer evidence. It fixes `credential_status_is_session_validity=false`, and secret fields such as the active account ID, tokens, and hashes are excluded by structure. The Occupancy section discloses the OpenClaw producer, the observer-agent relay, and Hub aggregation separately. It uses only the completed-run ledger. It does not normalize providers, classify errors, or use processes as evidence, and it excludes profile, session, job, model, and raw-error event details. Both sections keep agent and Hub clocks and a truthful total, truncated flag, and invalid count.

Pending-ticket revoke also uses preview and idempotency. The preview digest binds the hidden ticket identity, the retained registry row, a denominator delta of 0, and an unaffected active agent credential. A fresh revoke returns 201. A replay of the same request returns 200 with the original redacted receipt. It never returns the token hash, and it never records a pending-ticket revocation as "active agent credential revoked".

Machine lifecycle GET requires exact `view`, and Web and JSON preview and apply require exact `admin`. A preview must include `expected_revision`. An apply also needs an `Idempotency-Key`, the preview digest, a reason, and the exact display name. A missing precondition or preview returns 428, and a stale revision or digest returns 412. Going from active to retired with a non-terminal job returns 409 `MACHINE_HAS_ACTIVE_JOB`, and an exhausted or damaged revision returns 409 `LIFECYCLE_REVISION_EXHAUSTED`.
A fresh apply and a successful replay both return 200, and `Idempotency-Replayed: true` together with `replayed=true` in the body proves a replay. A replayed rejection for the same key and body keeps the original status and code and does not re-evaluate today's credential, ticket, or job state. A malformed or oversized apply cannot produce a canonical digest. It therefore records only a `machine-lifecycle` transport rejection audit and does not take the idempotency key, so the same key can be used again after the bytes are fixed.
Retirement does not delete the bearer or the pending ticket. Restoring the machine to active can therefore immediately restore authentication with the kept bearer and redemption of an unexpired ticket. This is the safety contract of preview and typed confirmation, not credential rotation.

Agent credential GET requires exact `view`. Web and JSON preview and apply for rotation and revocation require exact `admin`, and neither is open to service tokens. The preview body is exactly `{}`. An apply needs the preview digest, a reason, and an `Idempotency-Key`, and a revocation also needs the exact display name (a mismatch returns 428 `AGENT_CREDENTIAL_CONFIRMATION_MISMATCH`). A fresh apply returns 201, and a replay returns 200 with `Idempotency-Replayed: true`. The request, receipt, and audit commit in one transaction, and neither the response nor the audit contains the credential or its hash. Rotation only records a request. The Agent sees `credential_rotation_requested` at its next check-in and calls `POST /v1/agent/credential` with its current credential to get a new one. The Hub stores only the hash of the new credential and switches at the moment the Agent first uses the new one. The old one keeps working for 10 more minutes. A rotation that is already waiting returns 409 `AGENT_CREDENTIAL_ROTATION_PENDING`. No usable credential (revoked or never enrolled) returns 409 `AGENT_CREDENTIAL_UNAVAILABLE`. Revocation clears every credential at once, and an open terminal connection closes within 5 seconds. The registry row and history stay. The way back is a new enrollment ticket, and restoring the machine to active does not bring a revoked credential back.

`/metrics` exposes machine IDs, names, and versions, so it is an exact `view` operator route. It passes the same boundary as the other operator routes: the pinned `Host`, plus LocalAPI authorization in tailscale mode or the session in local mode. `/healthz` returns only `alive`. It stays a liveness probe with no identity and no fleet data on purpose.

Following the upstream contract, `CrossOriginProtection` allows a non-browser CLI that sends no `Origin` or `Sec-Fetch-Site`. The CLI still goes through the same LocalAPI capability check, so this is not an auth bypass. The code adds no trusted origin or insecure bypass pattern and keeps no CSRF cookie or token lifecycle of its own.

## 5. Audit

Every connected control write stores transport, adapter, and the available domain correlation together. The HTTP adapter also stores authority:

- transport: source address, readable node and login, and User-Agent.
- authority: stable Tailscale user ID, node stable ID, exact authorized capability, auth method, and decision code. Request guards such as Host and CSRF also store `boundary_decision`.
- adapter: `web`, `operator-api`, or `direct-db-cli`, which bypasses HTTP on purpose. For `direct-db-cli` the `auth_*` fields stay NULL, and the UI shows "Source: direct-db-cli" instead of inventing a principal.
- domain correlation: action, target, outcome, and the idempotency key and request digest where they apply.

When Host, auth, or CSRF stops an unsafe method, it can leave only an `operator-denied` boundary row. The domain handler, state revision, and idempotency ledger are never touched. Denied traffic is untrusted input, and it must not be able to cause a disk DoS by writing every packet to SQLite or journald forever. The Hub therefore uses a global window with fixed cardinality. Each minute, the first 12 denials go to the log, and unsafe denials have their own quota of the first 12 persisted rows, so a flood of safe GETs cannot use up the first unsafe audit. The excess is aggregated into one summary on the first request of the next window. The database keeps only the newest 1000 `operator-denied` rows, and ordinary domain and control audit is not affected by this ring. The audit UI also shows at most 50 denial rows, which keeps normal actions visible. This is display sampling, not deletion of normal audit.

`/audit`, `GET /v1/operator/audit-events`, and `clawctl-hub audit [list]` share the same `operator.Service.ListAudit` safe read. It supports `audit_id` (CLI `--audit-id`), machine, repeatable action, outcome, principal, capability, source kind, correlation, an RFC3339 time window with second precision, denial mode, limit, and an opaque cursor. The cursor binds the exact filters, the last writer sequence, and the creation ceiling of the first page. `matched_total` is the number of matches before denial sampling, and `total` is the visible total for the whole traversal after sampling. By default only the newest 50 denials of the whole traversal are included, and only `denials=all` turns sampling off. The safe projection turns a malformed time or outcome into `null` with `issues`. It replaces invalid UTF-8 and Unicode control and format characters and lists them in `altered_fields`. It never serializes a private Store row directly. This is still a live keyset. The newest-1000 denial ring, a restore, or `VACUUM` can invalidate an old traversal, so the cursor does not claim a durable generation or a historical snapshot.

Device timeline links open the selected audit row with the action filter collapsed. The console names each issue in the selected language. A `service-token-list` event covers **All service tokens** and can have an empty subject without an `empty_subject` issue. Other events with empty subjects retain that issue.

`/reports/changes`, `GET /v1/operator/changes`, and `clawctl-hub report changes` also share the same `operator.Service.ListChanges` safe read, and both HTTP GETs require exact `view`. The exact machine, repeatable kind, subject, `(from,to]` window with second precision, limit, and cursor are validated before they reach the Store. The defaults are 24 hours and 50 rows per page. The limits are 30 days and 100 rows per page. The cursor fixes the filters, the window, and the ceiling of each append source. Retention can still make an old traversal fail closed with `410`, so it is not called a snapshot. Exact filters are pushed down into the Store, and both totals and the kind counts describe the filtered traversal. One read is limited to 250,000 observation window rows, 250,000 malformed timestamps per selected source, 10,000 endpoint keys, 10,000 transitions, 32 MiB of candidate metadata, 32 MiB of endpoint payload, two concurrent readers, and 10 seconds. An oversized request returns `422`. When both reads are in use, a request waits up to two seconds before returning `429`. A timeout returns `503`. Both retryable responses include `Retry-After: 1`, and the console offers **Try again** for the same request. Registry and state changes are individual transitions. An agent observation is an endpoint delta, and ordering trusts only the Hub receipt or transition time. The DTO contains no raw payload, hostname or account, path, PID, argv, or free-form reason. Subjects outside the allowlist are always masked and cannot be queried. The DTO also lists retention, registry and state transition migration, and malformed timestamp coverage. A source that the exact filters did not select returns `not_applicable`. State Changes reads the append-only event ledger. A value that the current span overwrote in the same second before the upgrade is lost, and it is not invented or backfilled.

Operators with `view` can read AI usage on `/reports/usage`, on a machine page, through `/reports/usage.csv` and with `clawctl-hub report usage`. A View service token can read `GET /v1/operator/usage` on its allowlist, including through the operator agent tool `usage`. The Web page and CSV download require an operator session.

Usage alert settings require a human operator. View can read `GET /tenant/usage-alerts` and `GET /v1/operator/usage-alerts`. Admin can preview and apply changes through `POST /tenant/usage-alerts/preview`, `POST /tenant/usage-alerts/apply`, `POST /v1/operator/usage-alerts/preview` and `POST /v1/operator/usage-alerts`. The same permissions apply to `clawctl-hub usage-alerts`. All six routes exclude service tokens.

`/reports/tickets`, `/reports/tickets.csv`, `GET /v1/operator/tickets`, and `clawctl-hub tickets` share the same typed ticket-usage read. The HTTP routes require exact `view` and accept no ETag or idempotency replay. A fixed `[from,to]` Hub receive-time snapshot covers at most 30 days. Candidate row and byte limits protect the query first, and the result is then projected into bounded provider, machine, agent, and error evidence that tracks truncation and issues. In normal mode the CLI uses deterministic Hub discovery. Only an explicit `--db` can enter the stopped-service, writer-fenced break-glass path.

`/tenant/data`, `/machines/{id}/data`, `/machines/{id}/data.csv`, `GET /v1/operator/data-disclosure`, `GET /v1/operator/machines/{id}/data`, `clawctl-hub data`, and `clawctl-hub machine data` share one data disclosure catalogue. All five HTTP GETs require exact `view` and accept no query parameter at all. The catalogue covers both the fleet and error databases. Retention follows the current Hub settings, fixed cleanup periods and rules for dependent records. For each category, the page declared as the place to see it, and the capability that page needs, are checked against the permission that the route actually requires in the route manifest. The per-device view counts the rows of each category with the oldest and newest, always by the Hub's own clock. A row without a Hub time still counts toward the row count, but it does not count toward oldest or newest and is not placed at any time. The disclosure pages only read, and retirement does not delete any row either. The only thing retirement changes is that no new rows arrive.

A row that the Host or CSRF check stopped before authorization says that authorization was not evaluated ("Authorization decision: not evaluated; the request was refused at the boundary."). An aggregated row says that the authorization result of each request was not kept. Only genuinely old rows are marked as legacy, and the audit page shows them as "Authorization evidence: not recorded". The auth fields of old rows are NULL, and no invented identity is backfilled.

The verifier registry has two actions, `verifier-register` and `verifier-revoke`, and the subject of both is the verifier's display name. The detail of a successful register has only `verifier_id`, `kind`, `failure_domain`, and the separation rule. A rejected intent also leaves a `failed` row with the rejection code.
The detail of a successful revoke has the verifier identity, `revision=n→n+1`, the number of affected evidence rows, the number of jobs that lost their only producer, and two fixed facts: the registry row is kept, and the evidence is kept. It does not carry the content of the kept evidence.
Neither action holds the plaintext credential. The credential never leaves the fresh response for any table.

## 6. Rollout order and measured results

1. Save the Tailscale grant first.
2. From another authorized tailnet device, confirm that TCP 8787 is reachable.
3. Add `CLAWCTL_OPERATOR_CAPABILITY_PREFIX`.
4. Run `./ops/stage-hub-unit.sh` first. It only updates the checked-in user unit atomically and runs
   `daemon-reload`, and it verifies that the PID, the numeric restart count, and the systemd `InvocationID` did not change. It does not
   stop, start, or restart the Hub. Before it opens, the lifecycle lock also sets the Hub's private state
   directory, once its owner and canonical path are confirmed, to `0700`, and it never truncates an existing lock. The production unit clears
   the auth variables from the manager's ambient environment, lets the same `hub.env` override them, and uses an explicit `--db`
   to pin the live ledger to the path that the upgrade script snapshots and restores.
5. Switch versions with the production `./ops/upgrade-hub.sh`. It does not parse `hub.env` itself. Instead, a systemd transient
   service runs the candidate with the same `EnvironmentFile` and the production sandbox. The candidate uses the same
   HTTP success contract and a coherent LocalAPI `CapMap` to verify that the Hub itself receives all three exact capabilities
   for its own trusted local destination. A failure exits before the live Hub stops, before the database opens, and before
   a snapshot is created. After the check passes, the script verifies the on-disk and loaded unit snapshot again, and only then
   moves on to snapshot, rollback, health, and agent recheck. After the self-probe succeeds and before the Hub stops, it also writes
   the proven origin to `operator.json`. This copies no app capability and no bearer into the CLI.
   The script holds the lifecycle (upgrade) lock from start to finish. Once the Hub has stopped cleanly, it also holds the writer lock before it touches
   the ledger. It releases the writer lock before it starts the Hub, so that the Hub takes its own process-lifetime lock. A maintenance
   marker spans this handoff and blocks HTTP mutations until the six acceptance checks of the candidate are complete. An explicit direct-DB
   break-glass that meets the marker refuses to run and does not treat the marker as permission to enter.
6. From an authorized device, confirm that the top bar of the homepage shows the login, the device, and the permissions View, Operate, Admin (檢視、操作、管理 in Traditional Chinese).
7. Run a 403 negative test with a test identity that has TCP 8787 reachability but lacks the required app capability.
   If the production grant also blocks TCP, create a temporary test grant that gives the port but no app key,
   and remove it after the test. Then test that a cross-site write does not change state.

`/healthz` belongs to the machine and public plane. Readiness alone can still be green while every operator UI page
returns 403. The order is therefore fixed: policy first, binary second, so that administrators are never locked out of the console.

**Measured 2026-09-07 15:45Z:** the visual editor had saved the exact grant from §3. The candidate's
LocalAPI self-probe received `view,operate,admin` in one call, with `100.64.200.2` as both source and destination.
The production `upgrade-hub.sh` moved the Hub from `864c372` to `7c3c0bb`. It first created the consistent snapshot
`clawctl-20260907T154537Z-before-7c3c0bb.sqlite` and then passed five acceptance checks.
After the rollout, the unit was `active/running` with `NRestarts=0` and listened only on `100.64.200.2:8787`. The homepage at the correct
authority returned 200, and a forged `Host: 127.0.0.1:8787` returned 421. Seven pages returned 200: Dashboard, Machines,
Apps, Deployments, Updates, Tickets, and Audit. The official Prometheus parser
read 39 metrics and 175 sample lines. Four managed agents checked in again within 20 to 44 seconds. A fifth machine is
declared and watched in the registry, but on purpose it has no agent installed, is not enrolled, and blocks automatic pushes. It is not a regression from this upgrade.

**Measured 2026-09-07 19:56 to 20:03Z:** the production `upgrade-hub.sh` moved the Hub from
`7c3c0bb` to `bf39c04` and created the separate snapshot `clawctl-20260907T195630Z-before-bf39c04.sqlite`
(`0600`, 73,732,096 bytes, SHA-256
`2a217f2de7bd12a54fb265bc4e33a328b01a16c3acd3eb744b08a5413e248586`). The candidate created the snapshot only after the
exact stopped-unit and recursive-cgroup check, the ledger path and schema check, and the quiescence check passed.
After the rollout, all six gates passed, and only then was the maintenance marker durably unlinked. After the last controlled
maintenance drill, the unit was `active/running` with PID `1441191` and `NRestarts=0`. It had only the
`100.64.200.2:8787` listener, and the writer lock was measured as contended. The homepage returned 200 and showed
`operator@example.com` and `view,operate,admin`. `operator.json` was the owner's `0600` file in a `0700` parent,
and it held no bearer.

With neither `--hub-url` nor `--db`, the installed CLI used discovery to change the live Hub from `canary` to `canary`,
and the revision stayed 0. A replay with the same key reported 「未重做」 (not redone), and the audit recorded `operator-api`,
`operator@example.com`, the exact admin capability, and the official client UA. An explicitly empty `CLAWCTL_HUB_URL`
failed closed before any network access, with 0 audit rows and unchanged state. With `NO_PROXY` cleared and unreachable
`HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY` set, the command still succeeded, which proves that the ambient proxy did not become a second authority.
While the Hub was active, an explicit `--db` was refused by writer-lock contention before SQLite opened. It succeeded only at
`inactive/dead/MainPID=0`, and the audit was marked `direct-db-cli` without an invented HTTP principal.
The official Prometheus parser read 39 metrics and 175 samples. All four installed agents checked in again within 100 seconds
of the last Hub start, and after the rollout the journal had no error pattern and nothing at warning or higher.
Before implementation, shell 225/225, the full Go test suite, `go vet`, the race detector, and the static build all passed.
Two independent adversarial reviews found no reproducible P0 or P1. This was the first upgrade from an old version that does not understand the new handoff
protocol, so `.prev` does not support the new manual `--rollback`. The automatic
rollback during this forward upgrade had its own recovery path. Rollouts that start from `bf39c04` also support the new manual protocol.

**Measured 2026-09-07 21:54 to 21:58Z:** `upgrade-hub.sh` moved from `bf39c04` to `88fb5ff` and created
`clawctl-20260907T215445Z-before-88fb5ff.sqlite` (`0600`, 75,075,584 bytes, SHA-256
`632c65fe85d750a072e075eabb27c602be3f9ee17305fa37e9e0b673fb784f5b`). All six gates passed. The Hub was
`active/running`, PID 1672651, `NRestarts=0`, with a single tailnet listener, and it held the writer lock. The official parser
read 39 metrics and 175 samples, all four agent heartbeats were fresh, and after the rollout the journal had nothing at warning or higher.

The live enroll acceptance with default discovery proved that preview writes no state. The fresh stdout held exactly one 32-byte base64url
secret, and the create stderr, the replay, and the audit held no plaintext. A replay with the same key and body exited nonzero with empty stdout, and the same key with a changed reason returned 409.
Revoking the ticket returned 303, and redeeming the original token afterwards returned 403 `ENROLL_TOKEN_INVALID`. The test machine was then retired, the active denominator returned to
5, and the permanent audit held fresh, replay, revoke, and retire entries with no plaintext. After the revocation was confirmed, the tmpfs secret was deleted.

## Multiple admin accounts

Sign in using a username or optional email; both are trimmed and case-insensitive.
Emails must be plain ASCII addresses (no display name); use the punycode A-label form for IDN domains.
Each local account has one role:

| Role | Gets | Typical use |
|---|---|---|
| `admin` | View, Operate and Admin | manage accounts, enrollment, policy and every write |
| `operator` | View and Operate | run day-to-day operations such as schedules, without account or policy changes |
| `viewer` | View | read the console and evidence |

Unlike Tailscale grants, a local role includes the roles below it, so an
`operator` can also read and an `admin` can do everything. A signed-in account
whose role lacks the permission a page or action needs gets a 403 page that names
the role and the permission it lacks, not a sign-in redirect. Every role can open
Account security for its own password, authenticator and recovery codes, so a new
viewer or operator can finish forced MFA enrollment. A step-up on an Operate
route, such as a schedule change, asks the operator for their own current password
and code; an Admin route still requires an admin account. Accounts created before
roles existed keep the `admin` role. Account security shows each account its own
role, and links to Service tokens and Users only for an admin.

Open `/account/users` from
Account security to create a user with a role, change a role, enable, disable,
rename users, or change/clear email. The page lists each user's role and says
what each role can do; a new user needs a role chosen on the form. A role change
applies to the user's next request.
Email and username must be unique. Every mutation requires your current password
and an unused current authenticator code (recovery codes are not accepted). When
MFA enforcement is explicitly disabled and you have no enrolled factor, password
alone is accepted. You cannot disable yourself or the last active admin, change
your own role, or take the admin role from the last active admin.
Disabling a user revokes all their sessions. Renaming preserves sessions.
A request that would leave the account as it is (enabling an enabled user,
disabling a disabled one, the same email or the same name) changes nothing,
says "No change" and is audited as such: a repeat enable keeps a sign-in the
user has under way, and a repeat disable keeps the first disabled time.
New users have no MFA and, with enforcement enabled (default), their first login
opens `/account/security` for forced enrollment; other routes stay blocked until
confirmation. Recovery codes appear once after confirmation.

With the Hub stopped, host maintenance commands require an existing database:

```sh
clawctl-hub add-admin --db PATH --username alice --email alice@example.com < password-file
clawctl-hub add-user --db PATH --username dana --role viewer --email dana@example.com < password-file
clawctl-hub set-role --db PATH --username dana --role operator
clawctl-hub set-email --db PATH --username alice --email alice@example.com
clawctl-hub set-email --db PATH --username alice --email ""
clawctl-hub rename-user --db PATH --username alice --new-username carol
clawctl-hub disable-user --db PATH --username bob
clawctl-hub enable-user --db PATH --username bob
clawctl-hub reset-admin-password --db PATH --username alice < password-file
```

`add-admin` reads a 12–256 byte password from stdin, like `bootstrap-admin`, and
works with existing accounts. `add-user` does the same for a new account with the
role named by the required `--role` (`admin`, `operator` or `viewer`). `set-role`
changes an account's role and refuses to take the admin role from the last active
admin. `reset-admin-password` selects the normalized
username; optional `--disable-mfa` forces enrollment again. Host disable also
protects the last active admin. User mutations are audit logged without passwords.
A host command that finds the account already as asked exits 0 and prints
`No change: bob is already disabled.` (or enabled, same email, same name), and
`set-role` with the role the account already has prints
`No change: bob already has this role.`

## Scoped service-token boundary

`operatorRoutePolicies.ServiceTokenEligible` is an explicit opt-in, defaulting to the human-only zero class. Read-script preview/apply use the distinct `serviceEligibleReadScriptsOnly` class described below. Other eligible routes are read-only `GET /v1/operator/*` routes with the view capability (GET patterns also serve HEAD). Routine enrollment, schedule, profile assignment and deployment routes use `serviceEligibleOperatorAdmin`. Failed-batch skips, diagnostics, verifier assignments and other unclassified mutations remain human-only. Deployment continuation and retry accept `operator-admin`, but not `operate`, even with a legacy allowlist. Future automation routes must be deliberately classified and tested.

Management requires a human admin session and MFA. Creation requires at least one exact registered method/route-pattern entry, each explicitly eligible; malformed or empty lists are rejected at creation and authentication. Route eligibility is checked on every bearer request independently of its allowlist. Tokens support `view`, `operate`, and `operator-admin` scopes, expiry and immediate revocation checks.

The boundary receives the Hub's configured `clientip.Resolver`: CIDRs, failure limiter keys, principal source and audit source use the resolved client address. `Fly-Client-IP`, `CF-Connecting-IP`, or `X-Forwarded-For` (selected case-insensitively) is trusted only when the connection peer matches `CLAWCTL_TRUSTED_PROXIES`, with `CLAWCTL_CLIENT_IP_HEADER` selecting the configured header. Untrusted peers cannot supply their own client identity; IPv6 limiter keys retain the shared /64 grouping.

### Cloudflare Tunnel client IP

When `cloudflared` runs on the host and Hub uses Docker bridge networking, the peer is the Docker bridge gateway (for example, `172.17.0.1`). Set `CLAWCTL_CLIENT_IP_HEADER=CF-Connecting-IP` and `CLAWCTL_TRUSTED_PROXIES=<gateway>/32` using the actual gateway, such as `172.17.0.1/32`. Never trust broad ranges. Only a trusted peer's single valid, unscoped IP value is honoured; invalid or multiple values fall back to the peer. See [Cloudflare Tunnel configuration](AUTOPILOT.md#cloudflare-tunnel).

Service request audit is written once after CSRF and downstream handling complete. The first final HTTP status determines success (`<400`); implicit responses are 200 and informational headers do not determine the outcome. Denied requests use the bounded operator-denial ledger. Audit write failures after a response are logged without rewriting the completed response.


The `hermes-default` preset includes jobs, approvals and Hub status reads,
read-only script runs, machine list, machine lifecycle, channel, assigned user,
actions and data reads, enrollment report and limit, profile report, and schedule
list and detail reads. Schedule changes still require `operator-admin`.
On startup, non-revoked tokens with exactly the previous Hermes route set
are upgraded once, regardless of route order, with an audit entry. Custom
allowlists, secrets, scopes and expiry dates are preserved. Machine detail
remains human-only because it includes evidence text that is not secret-redacted.
Enrollment-token reveal, machine evidence and timeline routes remain human-only.


### Service tokens and ad hoc catalog scripts

Hermes service tokens with `operate` scope may allowlist the read-script routes
`POST /v1/operator/script-runs/preview` (`script_run_preview`) and
`POST /v1/operator/script-runs` (`script_run_apply`). The manifest uses
`serviceEligibleReadScriptsOnly`; view-scope tokens cannot include these routes.
Both handler and store re-check the current embedded catalog on every preview
and apply, before digest validation or idempotency replay. The script must exist
with mode `read`. Unknown scripts and every other mode return 403
`SERVICE_TOKEN_READ_SCRIPTS_ONLY` with a denial audit row. Write scripts,
including the admin-approved write-equivalent `bat-sweep-report-v1`, remain
human admin only. A human write preview cannot authorize a token apply, and a
token preview cannot authorize an apply after the script becomes write-class.
The catalog includes read-class `fleet-probe-v1` and write-class
`bat-sweep-report-v1`.

Script request rate limits still apply to service tokens, shared across preview
and apply by stable `service:<name>` subject. Success and denial audits retain
that service identity. Existing bounded rate-limit denial auditing still applies.

Schedule list/get accepts explicitly allowlisted `view`, `operate`, and
`operator-admin` tokens. Schedule upsert and set-enabled preview/apply
(`POST /v1/operator/schedules/{operation}/{phase}`), and run-now
(`POST /v1/operator/schedules/{id}/run-now`) accept explicitly allowlisted
`operator-admin` tokens. `view` and `operate` tokens cannot manage schedules.
Catalog approval, revision, preview digest, idempotency and rate-limit checks
still apply to delegated actions.
GET self remains service-token-only. POST rotate is retained as a compatibility route but all service-token scopes are forbidden from using it.

## Service token rotation

The admin service-token page offers labeled inputs, 30/60/90-day expiries,
manifest-derived route checkboxes, optional source CIDRs, and the Hermes default
preset. Names use 1–64 letters, digits, hyphens or underscores. Scope `view`
permits read routes; `operate` additionally permits READ-only catalog scripts.
`operator-admin` additionally permits the explicitly classified routine admin routes.
Creation and chain revocation require the local admin session, password and
authenticator code. Non-secret form fields are validated before reauthentication;
factor failures and internal post-factor failures share the same generic 400 response. Plaintext appears
only in the creation response; all token responses use `Cache-Control: no-store`.

`GET /v1/operator/service-tokens/self` accepts the current bearer token with
source CIDR checks and returns metadata, including the route allowlist.
`clawctl-operator --token-file … mcp` uses that allowlist to list only the
tools whose Hub routes the token holds. The legacy POST rotate route is now
forbidden for all service scopes (`SERVICE_TOKEN_ACTION_FORBIDDEN`), including
self-rotation. Rotation-chain fields remain for stored-token compatibility.
Humans replace tokens through the MFA-protected creation page, install the new
credential, then revoke the old chain. Remove unattended rotation timers.


P2-04 signed disk grants use the machine plane, not operator credentials:
`GET /v1/ops-manifests/{id}` requires the assigned machine's active exact job and
manifest digest, consumed human approval, live deadline/lease and current policy.
The helper verifies the signature using an independently pinned root-owned public
key and renews authority before every mutation. Signing defaults off. All four
write action catalog entries are ineligible for service-token execution and
rejected by generic script/schedule admission. Dedicated human action dispatch uses exact operator routes, redacted MCP previews
and the reauthenticated UI. There is no agent delegation or delegated delete/restore path.

### P2-04 human quarantine contract

Exact manifests and consumed human approvals bind pinned quarantine/delete/restore
jobs. Human mutations require admin and current session MFA or LocalAPI authorization; they are not token eligible.
MCP uses redacted projections; delegation remains deferred. Daily expiry
(`10 6 * * *` UTC) selects only due items from consumed original quarantine approvals
under the current policy. The assigned machine alone uploads private action receipts
and fetches signed grants. See [disk maintenance](MAINTENANCE-DISK-CLEAN.md#p2-04-human-decisions-quarantine-and-restore)
for routes, human UI, recovery, readiness and metrics.
P2-05: ownership handoff/rollback and alert acknowledgement preview/apply are exact
human-admin routes, never service-token eligible. Applies require boundary
LocalAPI authorization or a current local session MFA proof; expired local
sessions use the step-up UI.
Authorization precedes receipt replay. All new browser mutations use the existing
cross-origin boundary. `disk_alerts_list` is a redacted view read eligible for exact
view-token allowlists; `disk_ownership_get` remains human-view only. No token can
change timer ownership or acknowledge alerts. `operator-admin` can configure
eligible cleanup schedules, subject to catalog and policy checks.

## Routine administration and fresh MFA

For local-account sessions with MFA enforcement enabled, login MFA (including a
recovery-code login) or successful authenticator enrollment records a durable
session MFA timestamp. Existing sessions without a timestamp need step-up on
their next admin action. Routine unsafe admin actions and schedule mutations use
a **12-hour** window by default. Set `CLAWCTL_ADMIN_MFA_WINDOW` to a positive Go
duration such as `8h` or `24h`; invalid, zero and negative values fail startup.
This window does not extend session idle/absolute expiry or revive revoked sessions.

The central dangerous-action classification in
`internal/operatorauth/service_scope.go` reserves fresh MFA for:

- Deleting machines or tenants.
- Changing authentication or MFA settings (including passwords and recovery codes).
- Minting, rotating or revoking service tokens.
- Creating or editing users (including enable/disable).
- Changing how long Stable waits after Canary (the ring's soak preview and apply), because a shorter wait lets a release reach the whole fleet sooner.
- Skipping the Stable wait for one version (the deployment expedite preview and apply), for the same reason.
- Starting or changing a CLI sign-in (Sign in, Sign in all, sending a code, cancelling, and the sign-in notification setting).

Dangerous actions use a five-minute window. Account security, token management
and user handlers retain their stronger per-action password/authenticator checks;
MFA enrollment verifies the new authenticator. Recovery codes cannot authorize
those admin changes. Tailscale LocalAPI grants keep their existing identity
contract; they do not assert recent human MFA. The explicit MFA-enforcement
opt-out retains its warning and existing password checks.

When a routine form's window expires, the step-up prompt explains why and posts
back to the original action. It preserves reason, preview digest, revision,
confirmation and idempotency inputs, while excluding credential fields. Failed
step-up retains those inputs for retry. Credentials are never echoed. JSON
requests outside the window return 403 `MFA_STEP_UP_REQUIRED`; use the Hub UI to
reauthenticate. Routine disk JSON applies can use a current session MFA proof.
A sign-in action shows the same prompt, with the same fields and 403 status,
inside the console under **Apps → Sign-ins** and in the page language.

`operator-admin` service tokens may create enrollment tickets, manage/run schedules,
assign profiles, and create/continue/retry deployments, subject to explicit route
allowlists and all normal mutation checks. They never acquire human identity or
access to the dangerous actions above. Lower scopes cannot invoke these admin
routes. Future admin routes require explicit opt-in.

## Audit reason rules

The shared validator exports `boundedtext.MaxReasonRunes = 500`. Reasons are
trimmed, must be valid UTF-8 and nonempty, and are counted in Unicode code points
rather than bytes. English, 中文 (Chinese), other Unicode letters, digits, hostnames such
as `host1.example.com`, commas and ordinary punctuation are accepted. Control
characters and line separators are rejected. Credential detection rejects clear
password/token/secret assignments, bearer tokens, PEM blocks, known token
prefixes and long diverse key-like runs. Do not include any credential in reasons.

Errors identify the failed rule, for example `reason is empty`,
`reason is 612 characters; maximum is 500`, or
`reason contains what looks like a credential (bearer token); remove it`.
The live counter shows the character count and the field’s limit, such as
`12/200` for an Attention decision or `12/500` for other audit reasons.
Reason text survives retries and MFA step-up.
Keep fleet-specific configuration and
operational values out of this public repository.

### Editing service-token routes

Human admins can expand **Edit allowed routes** for a live token at
`/account/service-tokens`. Check only the required routes and save with the
current password and a fresh, unused authenticator code. The same cross-origin
protection used by create/revoke applies. Bearer tokens cannot edit grants.
Only eligible routes from the existing route manifest are offered and accepted;
scope cannot be raised. Empty or duplicate grants are rejected. The form
carries the revision of the routes it showed; if another admin changed that
token's routes since the page was opened, the save answers `409`, changes
nothing, and asks you to reload and review the routes again.

Changes take effect immediately for that credential; its secret, CIDRs, scope,
and expiry stay unchanged. Rotated, revoked and expired credentials cannot be
edited. Rotation inherits the grants current at rotation time. Existing other
credentials in a chain retain their grants, including during overlap; revoke the
chain and create a replacement when every credential must lose authority.
The transactional `service-token-routes-edit` audit records each added/removed
route as an old-to-new grant diff, followed by a completion entry. Individual
entries avoid truncating large diffs; no token plaintext or factor is recorded.

### Host setup profile

`GET /machines/host-profile` and `GET /v1/operator/host-profile` require View.
`POST /machines/host-profile` requires human Admin and uses the existing locked
HTML MFA/CSRF boundary plus strict `operatorWebForm` decoding. All three routes
are service-token ineligible. The single-row save and `fleet_host_profile` audit
commit atomically. MCP `host_profile_get` is read-only and uses the same read
API. The root applier's account identity is installed locally, never supplied
by the Hub profile. See [HOST-PROFILE](HOST-PROFILE.md).

## One-command Linux and Windows join

Windows `amd64` and `arm64` endpoints can run `irm https://hub.example.com/join.ps1 | iex`
in an elevated PowerShell session under the intended agent account. The public
`GET /join.ps1` script templates the same HTTPS Hub URL and prints the join code,
approval page and expiry. Download it first to pass `-Hub`, `-LogFile` (default
`%ProgramData%\clawctl\join.log`) or `-JobsEnabled`. Windows defaults to
monitor-only (`jobs_enabled=false`) and installs a scheduled task that starts at boot.
It uses the approval's one-time enrollment token, verifies the approved SHA-256,
rejects archive traversal/links, and deletes temporary secrets. Windows joins
use public HTTPS without configuring Tailscale; Linux-only jobs remain blocked
at server dispatch and claim even when jobs are enabled. See the Windows
commands in [the Windows guide](WINDOWS-AGENT-VALIDATION.md#one-command-join).


Run `curl -fsSL https://hub.example.com/join.sh | sudo bash` from the intended
non-root agent account, then match its code at `/machines/join`. The page shows both
Linux commands while a slot is free. When all 20 slots are taken, the page
replaces the commands with the earliest expiry time in UTC. Both the page and
`clawctl-hub joins` tell you to approve or reject a waiting device or wait
for expiry. An approved request holds its slot until collection or expiry.
Tap a command to select all of it. As root, use
`curl -fsSL https://hub.example.com/join.sh | bash -s -- --user sample-agent`
with the existing non-root account in place of `sample-agent`. The public
`GET /join.sh` script uses the validated HTTPS `CLAWCTL_PUBLIC_URL`; `--hub`
and `--user` are explicit alternatives. Viewers can read waiting requests;
`POST /machines/join/decide` requires a human Admin and the enrollment MFA
window. An incomplete form or a missing decision or device returns HTTP 400
with console navigation and a link back to the waiting devices.
Choose **Monitor only** or **Managed** for Approve and Approve all.
A missing or invalid mode returns HTTP 400 before any device is approved.
Reject works without a mode.
Approve and Approve all require a request that still needs approval
and installer contact within 30 seconds. Reject also works without a display
name or recent contact. Approve all uses the suggested names, which capitalise the
first letter of each dash-separated word and preserve the rest (`host-b` → `Host-B`).
Each decision form carries a one-time `idempotency_key` and the
`preview_digest` of the request the administrator reviewed, which
`GET /v1/operator/joins` also returns. A repeated submit replays the decision
without minting a second ticket. A decision on a request whose state changed
since the page was drawn, such as one another administrator already approved or
rejected, is refused with `REVISION_CONFLICT`; one that is no longer waiting is
refused with `JOIN_NOT_WAITING`. Both change nothing and are audited. Approve
all is drawn only when two or more devices can still be approved; if it stops
at a refused device, the devices before it stay approved and the page names
them. After a reject, the console returns to `/machines/join?rejected=<code>`,
which names the rejected code and its host.

`GET /v1/operator/joins` and read-only MCP `join_requests_list` return metadata,
never credentials. The console and `clawctl-hub joins` show the last installer
contact and approval state, including approvals awaiting collection.
Add `--json` for the API document. There is no MCP join
write tool. Each row includes `installer_waiting`, true for 30 seconds after
the installer starts the request, downloads the bundle or polls. The Hub omits
`last_contact_at` until the first contact since startup. An approved row
includes `approved_name` until its installer collects the approval. None of
these fields affects the preview or decision digest. If contact lapses, approval returns HTTP 409
`JOIN_INSTALLER_NOT_WAITING`. The Hub audits and saves the refusal for that key
without creating a ticket or registration. Reload the page. If contact has
not resumed, rerun the join command and approve the new code.

Machine routes are `POST /v1/join/start`, `POST /v1/join/poll`, and
`GET /v1/join/bundle/{arch}`. Start accepts bounded strict JSON, permits five
requests per client IP per minute, and fails closed at 20 waiting/approved
requests globally. IPs use the existing trusted-proxy resolver. Join codes and
256-bit device secrets expire after 15 minutes; poll delivers approval once,
atomically marking the request redeemed. All join responses use no-store.
Start returns `expires_in`, the remaining whole seconds (900 for a new request).
Both installers count from receipt of that response, including download time.
They retry unanswered polls, HTTP 429 and 5xx every five seconds until expiry.
A 410 with `approval_expired` keeps the installer polling for a new approval.

If the Linux installer cannot reach the Hub on start, it reports
`No join code was received.` and exits with status 1. Check the connection
to the displayed Hub URL, then run the join command again.

HTTP 429 on start creates no code. The per-address limit returns
`{"error":"Too Many Requests"}` with `Retry-After: 60`. A full queue returns
`{"error":"JOIN_QUEUE_FULL"}` with `Retry-After` set to the seconds until the
earliest queued expiry (1–900). An administrator can approve or reject waiting
requests at `/machines/join`.
The script downloads the bundle while pending, then checks its SHA-256 from
the approved payload before extraction. Bundle access requires the matching
pending/approved, unexpired device secret, OS and architecture; redemption ends
that authority. Secrets stay out of URLs, argv, logs and operator reads.
Windows bundle keys are `windows-amd64` and `windows-arm64`; `linux-amd64`
and `linux-arm64` select Linux, as do the legacy `amd64` and `arm64` keys.
Approval selects the digest by OS and architecture; cross-OS downloads fail.

If the fleet applier fails to start after Linux enrollment, the command exits
with status 1. Check `systemctl status clawctl-fleet-apply.path clawctl-fleet-apply.timer`
and run the command again. A [repeat join](AUTOPILOT.md#join-a-linux-machine-over-https)
starts stopped applier units without requesting a new code.

Enrollment tickets use the canonical operator service, are single-use and
last 600 seconds. Optional Hub-issued Tailscale keys for Linux joins are single-use,
non-ephemeral, pre-authorised, tagged (default `tag:fleet`) and last 600 seconds.
OAuth client configuration is optional; without it the machine joins without
Tailscale. Deployment env names are `CLAWCTL_TAILSCALE_OAUTH_CLIENT_ID`,
`CLAWCTL_TAILSCALE_OAUTH_CLIENT_SECRET`, and `CLAWCTL_TAILSCALE_JOIN_TAG`.
`CLAWCTL_TAILSCALE_API_BASE` is accepted only in test binaries; production
always uses the official API. The CLI reads its key using `--auth-key=file:...`.

SQLite stores only device-secret hashes and request metadata. Minted credentials
are held in process memory for at most ten minutes and deleted on redemption.
After a restart or delivery expiry, approve again only while the code is valid
and the installer has contacted the Hub within the last 30 seconds.
Each approval creates a new ticket and registration.
An unused ticket expires, but its registration stays on the roster until retired.
Join decisions and their secret-free
`join_approve` / `join_reject` audit rows commit together. Rows older than seven
days past expiry are pruned lazily on start/list, without changing ledger retention.

## New disk approval boundary

`POST /machines/{id}/disks/approve` and `POST /machines/{id}/disks/cancel`
require a human Admin, the short dangerous-action MFA window for local sessions,
and the existing protected URL-encoded form boundary. They are locked HTML
routes, with no JSON/MCP write counterpart. `GET /v1/operator/machines/{id}/disks`
is locked human View; MCP `machine_disks` is read-only. All three are
service-token ineligible. Approval, pending cancellation and final result audit
rows commit in the same transaction as their state changes. An agent result can
finish only a delivered job assigned to its authenticated machine.

Sign-ins writes use human Admin web forms, fresh local MFA, and CSRF checks.
View grants authorize the status page and metadata-only JSON summary. Service
tokens can opt into the read-only JSON route; they cannot start, submit, cancel,
or change notifications. Login URLs and device codes appear only to human
administrators. Pasted codes are never durable or included in audit records.

Active Sign-ins pages use a fixed, CSP-hashed refresh script that pauses while
a code input is focused or contains text. No pasted code enters browser storage.

### Host-local stale machine retirement

Run `clawctl-hub machine retire-stale --db /path/to/clawctl.sqlite` to list
never-enrolled, unretired machines with zero check-ins. A machine qualifies after
one hour when its non-empty display name or hostname exactly matches either name
of an unretired machine with check-ins, or after 24 hours without a duplicate.
Live unused enrollment codes and pending join requests block selection.
`--json` includes each candidate's branches and duplicate machine IDs. The same
candidates are readable without host access at Devices > Registry cleanup, `GET
/v1/operator/stale-machines` (`view`) and MCP `stale_machines_list`.

The default is a read-only dry-run and can run beside a live Hub. Stop the Hub
before adding `--apply`; apply requires the existing maintenance checks, ledger
locks, and managed systemd stopped-unit proof. In Docker, use
`--apply --container-stopped`: this requires `/.dockerenv` and retains the upgrade
and writer locks, so a Hub holding the writer lock prevents apply.
Each candidate is rechecked, previewed, and retired through the audited operator
lifecycle service. Registry and history remain available. `--reason` overrides
the generated branch-specific reason. Apply reports individual results and totals,
continues after a machine fails, and exits with an error if any retirement fails.
