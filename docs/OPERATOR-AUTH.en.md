# Security model: operator identity, permissions, and browser boundary

This document explains who can act on an AI-Intune Hub, with which credential, and what each check proves. It is the English version of the security model in [OPERATOR-AUTH.md](OPERATOR-AUTH.md).

OPERATOR-AUTH.md stays the full contract. Its sections 1 to 6 hold the exact route classification, the route counts that tests check against the code, and the recorded rollout evidence; this document links to its other sections instead of repeating them. Secret providers are in [SECRETS.md](SECRETS.md). Password storage, lockout, sessions, and MFA for public Hubs are in [Autopilot: security model and current limits](AUTOPILOT.md#security-model-and-current-limits).

## Credential planes

Each plane has its own credential. A credential from one plane is never accepted on another, and an authentication failure always returns the same message. The response does not say whether a credential was unknown, revoked, or from another plane.

| Plane | Who | Credential | What the Hub stores |
|---|---|---|---|
| Operator, `tailscale` mode | A person on a tailnet device | Tailscale node identity and app capabilities, checked on every request through LocalAPI `WhoIsForIP` | Nothing. Tailscale policy is the authority. |
| Operator, `local` mode | A person with a local account | Username or email, password, and TOTP code. The browser holds a session cookie. | Argon2id password hash, SHA-256 session hash, SHA-256 recovery-code hashes, and the TOTP secret sealed with AES-256-GCM under a key file kept outside the database |
| Operator automation | `clawctl-operator`, an AI operator, or a script | Scoped service token with a route allowlist, optional source CIDRs, and an expiry of at most 90 days | SHA-256 token hash |
| Machine | `clawctl-agent` on an endpoint | A one-time enrollment ticket, then a per-machine bearer | SHA-256 hash of the ticket and of the bearer |
| Verifier | An independent verifier on another host | Verifier bearer | SHA-256 hash, in a separate `verifiers` table |
| Error readers | Tools that read the fleet error API | `errors:read` token | See [Hub error API](ERROR_API.md) |

Both AI file restore POSTs require a human Admin. View access covers `GET /v1/operator/ai-file-restores`, including service tokens scoped to that route. Only the machine running the approved job can fetch `GET /v1/ai-policy/restore-grants/{job_id}` with its machine bearer.

A machine bearer sent to `POST /v1/verifications` returns 401. A verifier bearer sent to `POST /v1/jobs/{id}/verifications` returns 401. Neither bearer works as an operator credential.

Each plaintext secret appears once and is never shown again:

- A service token appears only in the creation response.
- A verifier credential appears only in the registration response. List, detail, preview, receipt, audit, and replay responses have no credential field. A lost credential cannot be recovered. Revoke the verifier and register a new one.
- An enrollment token appears only in the fresh create response. A replay of the same request returns a redacted receipt.

On the endpoint, the agent keeps its bearer in `~/.config/clawctl/agent.json`. The file is private. It has mode `0600` on Linux and macOS, and a protected DACL for the current user on Windows.

The Hub keeps the TOTP secret because it needs it to check codes. It seals the secret with AES-256-GCM under a key in `<database>.totp.key`, a `0600` file next to the database. A copy of the database alone is therefore not an MFA bypass. Read access to both the database and the key file is. [Required authenticator MFA](AUTOPILOT.md#required-authenticator-mfa) explains how to keep and restore the key file.

## What crosses the network

- **Endpoints open every connection.** The agent connects out to the Hub. A managed machine exposes no inbound control port. On a public Hub the transport is HTTPS. On a Tailscale-only Hub it is HTTP to the Hub's literal Tailscale IP, inside the tailnet's encrypted tunnel.
- **The agent sends measurements, not credentials.** Check-ins carry system facts, versions, processes, storage, and the sign-in status and expiry of each AI CLI. Token values are not part of an observation, and the machine evidence API excludes account IDs, tokens, and hashes by design.
- **Some log text crosses the network.** The agent sends journal error examples after it masks text shaped like a secret (bot tokens, `sk-` keys, bearer tokens). It also sends OpenClaw run summaries, truncated but not masked. The Hub caps job event payloads and verification excerpts at 64 KiB and verification commands at 16 KiB. It scrubs and truncates evidence again before any operator read.
- **Model traffic never passes through the Hub.** Model API keys and CLI sign-ins stay on the endpoint.
- **The Hub does not deliver secrets.** An endpoint that needs a secret pulls it from Bitwarden Secrets Manager itself, as described in [SECRETS.md](SECRETS.md#agent-pull-and-future-brokered-delivery).
- **The browser terminal goes through the Hub.** The Hub relays terminal frames over a WebSocket that the agent opens. The terminal needs the `operate` capability, and it works on Linux endpoints only. The `bat-server` that AI-Intune installs on the endpoint listens on `localhost` only.
- **Artifacts are content-addressed.** The agent checks each downloaded artifact against its SHA-256 digest and size.

## Operator authentication modes

The `clawctl-hub` binary defaults to `tailscale` mode. The recommended [Autopilot](AUTOPILOT.md) setup runs `local` mode. Set the mode with `CLAWCTL_AUTH_MODE` or `--auth-mode`.

- `tailscale`: a private mesh. The Hub listens on a literal Tailscale IP and authorizes each request with LocalAPI `WhoIsForIP` and exact app capabilities. There is no account login.
- `local`: local admin accounts behind public HTTPS. The `Host` header is pinned to `CLAWCTL_PUBLIC_URL`.
- `both`: a local session first. A request with no session cookie can fall back to `WhoIsForIP`, but only on a literal Tailscale listener with valid grants. A request with an invalid cookie never falls back.

Forwarded headers never establish operator identity in any mode. The [auth modes table](OPERATOR-AUTH.md#auth-modes) has the listener rules for each mode.

## What a Tailscale check proves

On every request that matches a registered UI or operator API route, the Hub does two things in order:

1. It requires the HTTP `Host` header to equal the literal Tailscale listener `IP:port` that was pinned at startup.
2. It calls `WhoIsForIP` with the connection's `Request.RemoteAddr` and the listener IP.

The Hub does not read `Forwarded`, `X-Forwarded-*`, `X-Real-IP`, `Tailscale-*`, or `Authorization` to decide who the operator is. A caller can set all of them.

The `Host` check pins the server authority. It is not an identity check. Without it, a malicious site that an authorized workstation visits could use DNS rebinding to point `evil.example` at the Hub and send requests that the browser treats as same-origin. The Hub accepts only the literal listener address. MagicDNS names and custom hostnames are refused until an explicit allowlist exists.

A successful check proves three things:

1. The source is a node that `tailscaled` knows, and the node has no tags.
2. The node has an explicit tailnet user profile with stable user and node IDs.
3. Tailscale returns the exact app capability that the route requires, for this source and this Hub destination.

It does not prove that the person at the keyboard just signed in or passed MFA. It is an assertion about the owner of the node. If you need Entra Conditional Access, fresh MFA, explicit logout, or a browser session, put oauth2-proxy or Entra OIDC in front of the operator plane.

The Hub host must run `tailscaled` 1.100.0 or later. Older daemons can ignore the destination when they return capabilities, so the Hub denies every request when the daemon is older. In `tailscale` mode, `--listen` must be an explicit Tailscale IP. A hostname, `0.0.0.0`, a LAN or public IP, or loopback is rejected before the database opens. If `CLAWCTL_PUBLIC_URL` is set, it must equal the URL derived from the listener.

The [English quick start](OPERATOR-AUTH.md#quick-start-english) has the grant snippet, the prefix rules, and the first-login checks.

## Capabilities

The Hub recognizes three fixed capability keys under a prefix that you set in `CLAWCTL_OPERATOR_CAPABILITY_PREFIX`, for example `example.com/cap/clawctl`:

```text
example.com/cap/clawctl-view
example.com/cap/clawctl-operate
example.com/cap/clawctl-admin
```

The keys do not imply each other. `admin` does not include `operate` or `view`. A full administrator needs all three keys in the Tailscale grant. Tailscale policy stays the authority, and the Hub does not invent a role hierarchy. Local accounts are different: each has one role, and the role includes the ones below it. `admin` holds all three capabilities, `operator` holds `view` and `operate`, and `viewer` holds `view`.

- `view` covers reads: every registered HTML and CSV `GET` except the terminal page, the terminal connection and the schedule forms (`operate`) and the account security, user, service-token, secrets and disk policy pages (`admin`), Prometheus `GET /metrics`, the operator read APIs, and evidence. One unsafe route that a person can call is `view`: the same-origin form that sets the caller's own navigation language. The legacy `POST /v1/operator/service-tokens/rotate` is also classified `view`, but a person gets 401 and a service token gets 403.
- `operate` covers Connect BAT, opening and using a terminal, deployment Continue and Retry, skipping a failed batch, diagnostic jobs, and assigning a verifier to a job.
- `admin` covers enrollment tickets, enrollment limits, channel assignment, machine lifecycle, registry renames and notes, settings and compliance policies, retention pruning, artifact fetch, Store packages, profiles and their assignments, deployment Create and Abandon, verifier registration and revocation, and the disk-clean rollout.

The Hub checks its route manifest against the registered routes at startup, in both directions. A route without a classification, a policy for a route that does not exist, a duplicate, or an invalid class stops the Hub from starting. Routes that bypass the operator boundary have their own manifest, and the two manifests cannot overlap. Those routes are the machine and verifier transports, `/healthz`, `/version`, the public account routes, and an opt-in signed chat webhook with its own provider authentication, described in [CHANNELS.md](CHANNELS.md). The exact route table and counts are in [section 2 of the full contract](OPERATOR-AUTH.md#2-the-three-capabilities-do-not-imply-each-other). A test compares those counts with the code.

## Local accounts, MFA, and lockout

The [Autopilot security model](AUTOPILOT.md#security-model-and-current-limits) is the reference. In summary:

- Passwords use Argon2id with a 12-character minimum.
- Five consecutive failures lock one account and client key pair for 15 minutes. IPv6 client keys group by /64.
- TOTP MFA is required by default in `local` and `both` modes. Ten consecutive second-factor failures lock authenticator codes for that account on every client key for one hour. A recovery code still works during that hour.
- Sessions expire after 12 hours idle or 7 days absolute. Cookies are HttpOnly and SameSite=Lax, with a Secure `__Host-` cookie under HTTPS.
- Login and setup share a token bucket of 10 requests per minute per client key.

To manage several accounts and their roles, see [Multiple admin accounts](OPERATOR-AUTH.md#multiple-admin-accounts).

## Fresh MFA for admin actions

A local session records when it last passed MFA. Routine unsafe admin actions, such as schedule changes, need MFA within the last 12 hours by default. Change the window with `CLAWCTL_ADMIN_MFA_WINDOW`. Dangerous actions need MFA within the last 5 minutes:

- Deleting machines or tenants.
- Changing authentication or MFA settings, including passwords and recovery codes.
- Minting, rotating, or revoking service tokens.
- Creating or editing users.
- Starting or changing a CLI sign-in. The confirmation form opens inside the console under **Apps → Sign-ins**, in the page language.

Account security, token management, and user changes also ask for the current password and an unused authenticator code. Recovery codes cannot authorize them. A JSON request outside the window returns 403 `MFA_STEP_UP_REQUIRED`. Tailscale grants do not assert recent MFA. [Routine administration and fresh MFA](OPERATOR-AUTH.md#routine-administration-and-fresh-mfa) has the details.

## Service tokens

A service token is how automation reaches a public Hub. A human admin creates it with a fresh password and authenticator check. Each token has a scope of `view`, `operate`, or `operator-admin`, an explicit list of allowed routes, optional source CIDRs, and an expiry of 30, 60, or 90 days. The Hub checks the route's own eligibility on every request, independently of the token's allowlist.

- Routes are human-only unless the manifest opts them in.
- `view` tokens reach read-only routes.
- `operate` tokens can also run catalog scripts in read mode.
- `operator-admin` tokens can create enrollment tickets, manage schedules, assign profiles, and create, continue, or retry deployments.
- No token can mint tokens, change users or authentication, run write scripts, approve disk actions, or acquire a human identity.
- A token cannot rotate itself. A human creates a replacement and revokes the old token.

Behind a proxy, the client address comes from a header only when the connection peer is in `CLAWCTL_TRUSTED_PROXIES`. [Scoped service-token boundary](OPERATOR-AUTH.md#scoped-service-token-boundary) and the sections after it in OPERATOR-AUTH.md have the full rules.

## HTTP and error contract

In `tailscale` mode, each operator request passes these checks in order:

```text
route classification → pinned Host → LocalAPI authorization → CrossOriginProtection → handler
```

| Condition | HTTP | Code |
|---|---:|---|
| `Host` is not the pinned listener address | 421 | `OPERATOR_AUTHORITY_REQUIRED` |
| Tailscale cannot find the peer, or the source is not a tailnet IP | 401 | `OPERATOR_IDENTITY_REQUIRED` |
| Tagged node, or no explicit user | 403 | `HUMAN_PRINCIPAL_REQUIRED` |
| Missing the exact capability | 403 | `OPERATOR_CAPABILITY_REQUIRED` |
| Cross-origin browser write | 403 | `CROSS_ORIGIN_REQUEST` |
| LocalAPI unreachable, timed out, or daemon too old | 503 | `AUTH_SOURCE_UNAVAILABLE` |
| Malformed app capability or route manifest | 503 | `AUTH_CONFIGURATION_INVALID` |

A denied `/v1/operator/*` request gets a JSON body `{"code","message"}`. A denied web route gets an HTML page. Unknown paths and wrong methods keep Go's 404 and 405.

Every operator response sends `Cache-Control: no-store`, a Content-Security-Policy with `frame-ancestors 'none'`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, and `Referrer-Policy: no-referrer`. HTTPS Hubs also send HSTS.

Browser writes go through Go's `http.CrossOriginProtection`, with no trusted origins and no bypass patterns. Requests without `Origin` or `Sec-Fetch-Site`, such as CLI requests, pass that check, but they still need the same capability. The Hub keeps no CSRF token of its own.

`GET /metrics` is a `view` route. It exposes machine IDs, names, and versions, so it needs the same authorization as the console. `/healthz` returns only `alive`, with no identity and no fleet data.

Every write follows preview, then apply:

- A preview changes no state. It returns a digest bound to the policy and lists what the change affects.
- An apply needs that digest and an `Idempotency-Key`. Without a preview it returns 428 `PREVIEW_REQUIRED`. With a stale preview it returns 412.
- An apply without a key returns 400 `IDEMPOTENCY_KEY_REQUIRED`.
- The same key with a different body returns 409 `IDEMPOTENCY_CONFLICT`.
- A replay returns the original result with `Idempotency-Replayed: true`. A replay of a rejection keeps the original error.

Machine lifecycle also needs the expected revision, a reason, and the machine's exact display name.

Retiring a machine stops its bearer from authenticating, but the Hub keeps the bearer hash and any pending ticket. Setting the machine back to active can restore that bearer immediately. Retirement is not credential rotation or revocation.

Agent credential rotation and revocation are their own admin actions (`machine credential` in the CLI, the credential panel on the machine page, and `/v1/operator/machines/{id}/credential-*` in the API). Neither is open to service tokens.

- Rotation records a request. The Agent sees `credential_rotation_requested` at its next check-in, exchanges its current credential at `POST /v1/agent/credential`, and writes the new one atomically. The Hub stores only the new hash, switches when the Agent first uses it, and accepts the old one for 10 more minutes. An Agent too old to rotate keeps working on its current credential, and the console shows the rotation waiting for an Agent update.
- Revocation needs the machine's exact display name. It clears every credential at once and an open terminal link closes within 5 seconds. The registry row and history stay. The way back is a new enrollment ticket; restoring a retired machine does not bring a revoked credential back.
- Rotation is routine hygiene. For a credential you believe was stolen, revoke it and enroll the machine again: a thief holding the current credential could also complete a rotation.

## Evidence that operators read

Operator reads return a safe projection, not raw database rows:

- Job lists and details omit the raw desired spec, event payloads, verifier commands, stdout, stderr, and free-form detail.
- The job evidence read (`schema_version` 6) shows the desired spec and verifier output after scrubbing. Each field is truncated to a stated limit and reports its byte count and any truncation. Raw payloads appear only as a byte count. Executor evidence and independent-verifier evidence are separate sections. A verdict counts as independent only when it comes from a registered verifier with its own bearer.
- The machine evidence read separates the producer of each fact from the agent that relayed it. It states that a systemd state is not a work outcome, and that OpenClaw `status=ok` does not mean a task succeeded. The credential section reports local file status and expiry, never account IDs, tokens, or hashes.

## Usage alerts

Usage alert settings require a human operator. View can read `GET /tenant/usage-alerts` and `GET /v1/operator/usage-alerts`. Admin can preview and apply changes through `POST /tenant/usage-alerts/preview`, `POST /tenant/usage-alerts/apply`, `POST /v1/operator/usage-alerts/preview` and `POST /v1/operator/usage-alerts`. The same permissions apply to `clawctl-hub usage-alerts`. All six routes exclude service tokens.

## CLI discovery

The `clawctl-hub` operator commands store no token and send no login header. In `tailscale` mode, the Hub checks every request again through LocalAPI. The CLI stores only the Hub origin, and it picks the origin in this order:

1. The `--hub-url` flag.
2. The `CLAWCTL_HUB_URL` environment variable.
3. The file `${XDG_CONFIG_HOME:-$HOME/.config}/clawctl/operator.json`, which has the single field `hub_url`.

An empty, malformed, or unsafe source fails instead of falling through to the next one. The endpoint must be `http://<literal Tailscale IP>:<port>` with no path, user info, query, or fragment. The CLI ignores ambient HTTP proxies and refuses redirects. It decodes responses strictly and rejects data that is inconsistent, even with a `2xx` status.

For a mutation whose response is lost, the CLI first writes a recovery receipt. The receipt goes in a `0700` directory with mode `0600`, and its private reason never reaches the terminal. The receipt can only replay the exact original request. Only an explicit `--db` flag lets a command open the database directly, and only while the Hub service is stopped.

## Audit

Every control write records four groups of fields:

- **Transport.** Source address, node and login name, and User-Agent.
- **Authority.** Stable Tailscale user ID, node stable ID, exact capability, auth method, and decision code. A request denied by the `Host` or cross-origin check records a `boundary_decision`.
- **Adapter.** `web`, `operator-api`, or `direct-db-cli`. A direct database command leaves the authority fields empty instead of inventing a person.
- **Domain.** Action, target, outcome, and, where they apply, the idempotency key and request digest.

The audit record commits in the same transaction as the change.

Denied requests are untrusted input, so their logging is bounded. Each minute, the first 12 denials go to the log, and unsafe-method denials have their own quota of 12 stored rows. The rest are counted in one summary row. The database keeps the newest 1,000 denial rows. Normal audit rows are not part of that limit. The audit page shows at most 50 denial rows by default, and `denials=all` shows every stored denial.

`/audit`, `GET /v1/operator/audit-events`, and `clawctl-hub audit` share one read. It can filter by `audit_id` (CLI `--audit-id`), machine, action, outcome, principal, capability, source, correlation, and time. The [data disclosure](OPERATOR-AUTH.md#5-audit) pages list which tables hold data about a machine and how long the Hub keeps each one. Verifier registration and revocation are audited without the credential.

Select an operator action in the device timeline to open its audit entry. **List service tokens** covers **All service tokens**. An empty target is expected for this action. For other actions, the console identifies a missing target under **Ledger issues**.

Reasons that operators type are limited to 500 characters and rejected when they look like a credential. See [Audit reason rules](OPERATOR-AUTH.md#audit-reason-rules).

## Rollout order for Tailscale mode

Save the policy before you change the binary. `/healthz` can be green while every console page returns 403, so a binary that is ahead of its grant locks administrators out.

1. Save the Tailscale grant.
2. From another authorized tailnet device, confirm that the Hub port is reachable.
3. Add `CLAWCTL_OPERATOR_CAPABILITY_PREFIX` to the Hub environment.
4. Run `./ops/stage-hub-unit.sh`. It updates the user unit and reloads systemd without restarting the Hub.
5. Run `./ops/upgrade-hub.sh`. Before it stops the live Hub, the candidate proves that it receives all three capabilities from LocalAPI. It then takes a database snapshot and keeps a rollback path.
6. From an authorized device, confirm that the top bar shows your login, your device, and the permissions View, Operate, Admin.
7. Test with an identity that can reach the port but lacks the capability, and confirm a 403. Confirm that a cross-site write changes nothing.

Section 6 of [OPERATOR-AUTH.md](OPERATOR-AUTH.md#6-rollout-order-and-measured-results) records the measurements from the live rollouts.

## Known limits

- Tailscale mode asserts who owns the node, not that the person just passed MFA.
- The Users page creates admin accounts. Give an account the operator or viewer role with `clawctl-hub add-user --role` or `clawctl-hub set-role` while the Hub is stopped.
- Read access to both the database and its TOTP key file is an MFA bypass. The Hub cannot rotate the TOTP key.
- Retirement blocks a machine bearer and reactivation restores it. Revocation is the action that removes it.
- A new enrollment ticket after a revocation creates a new registry row; it does not reattach to the old one.
- A keyed installer package holds an enrollment token and is password-equivalent until the ticket is used, revoked, or expires after 2 hours.
- Without a service token, the operator CLI and MCP server reach the Hub only in `tailscale` mode.
