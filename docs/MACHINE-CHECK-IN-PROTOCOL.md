# Machine Check-in Protocol & Node Management

This document defines the strict HTTP/gRPC contracts for machine check-ins, how evidence hashing is validated, deployment batching rules, and node recovery procedures.

## 1. Machine Check-in HTTP/gRPC Contracts

The communication between the endpoint agent and the Hub strictly uses these defined contracts.

- **Check-in frequency:** Agents must check-in within their defined grace period (typically 30s to 1h interval).
- **Endpoint Identity:** Check-in requires the agent's persistent identity token. A check-in will be rejected with an authentication failure if the identity token is malformed, missing, or revoked.
- **Payload:** The payload must include operating-system facts, disk space, agent version, installed features/packages state, and running process info. The state is represented as a structured JSON object over HTTP or Protocol Buffers over gRPC.
- **Time Synchronization:** The Hub determines the freshness of a check-in solely by its own clock upon receipt. The agent's local clock is not trusted for check-in freshness.
- **Settings Resolution:** In the HTTP response (or gRPC stream), the Hub provides the desired state and the resolved settings digest for that specific agent profile.
- **Credential rotation fields:** An Agent that can rotate its credential sends `"credential_rotation_v1": true` in every check-in. While an operator-requested rotation waits, the check-in response carries `"credential_rotation_requested": true`. Both fields are omitted when false, so an Agent that does not know them ignores them and keeps working. The Hub records the latest check-in's capability, and the console shows a rotation as waiting for an Agent update when the latest check-in came from an Agent without it.
- **Credential exchange:** `POST /v1/agent/credential` with the machine bearer and the exact body `{"schema_version":1}` returns `{"schema_version":1,"machine_id":"...","agent_token":"..."}` once, with `Cache-Control: no-store`. It answers only while a rotation waits; otherwise it returns `409 CREDENTIAL_ROTATION_NOT_REQUESTED`. The Hub stores only the SHA-256 of the new credential.

## 2. Evidence Hashing Specification

Evidence submitted by the endpoint agent or an independent verifier must follow these hashing rules:

- **Algorithm:** SHA-256 is the only supported algorithm for hashing evidence payloads, files, and state bundles.
- **Format:** The digest must be represented as a 64-character lowercase hex string.
- **Verification:** The Hub recalculates the SHA-256 hash of any incoming evidence payload before recording it. If the hash does not match, the payload is immediately rejected.
- **State Signatures:** When checking in, the agent includes the SHA-256 hash of its currently applied settings. The Hub considers a machine's settings "applied" *only* when this hash exactly matches the digest the Hub resolved for it.

## 3. Deployment Batching Rules

To ensure control plane reliability and prevent thundering herds, the Hub enforces batching rules:

- **Canary vs. Stable:** All deployments must clear a canary gate before stable promotion. A deployment starts by targeting a small percentage of nodes.
- **Concurrency Limit:** The Hub will only allow a bounded number of agents to transition states simultaneously.
- **Independent Verification Requirement:** Stable promotion requires that the effective successful canary jobs possess an active, fully reported validation from the fleet-peer agent or an independent verifier.
- **Failures Threshold:** If the failure rate of a batch exceeds the configured threshold, the rollout is paused.

## 4. Node Recovery Guide

When a node stops checking in or loses its identity, standard recovery steps are:

- **Missed check-in.** For a device that has checked in, the Hub adds its check-in interval and a grace period to the last receipt time: 90 seconds plus however much a fifth of the interval exceeds 24 seconds, so the agent's ±20% jitter never counts as a miss. The check-in interval is the longer of the one the Hub answered the latest check-in with and the one in the settings that check-in reported; without a recorded answer the Hub uses the one it assigns now. If the deadline runs out after the Hub itself went down, it moves to the moment the Hub listened again plus the interval and grace. Once that deadline passes without another check-in, the device becomes `Unreachable`. The reason gives both times in UTC.
- **Credential Rotation:** The Agent writes the new credential atomically (temporary file, owner-only permissions, rename) before it uses it, then keeps using it. Until the Agent first authenticates with the new credential, the current one keeps working, so a crash between the exchange and the write leaves the Agent on its current credential; at its next check-in it asks again and the Hub replaces the unused credential. Before it asks, the Agent saves `agent.json` unchanged; when that or the real write fails, it keeps its current credential, logs the error once, and tries again 5 minutes later, doubling to at most an hour. The Hub audits the first credential it issues in a rotation and each request from a new source address, not the same Agent asking again from the same address. Its process log has at most one credential line per machine per hour; the next line after the hour says how many issues it left out, because an older Agent that cannot write `agent.json` asks again at every check-in. Once the Agent uses the new one, the Hub accepts the previous one for 10 more minutes, which covers requests already in flight and a crash just after the switch.
- **Credential Revocation:** A revoked Agent receives HTTP 401 on every request, and an open terminal link closes within 5 seconds. The registry row and its history stay. To manage the machine again, the operator creates a new enrollment ticket; enrolling with it creates a new registry row.
- **Re-enrollment:** Run the agent installation bootstrap again with the new `Join code` or enrollment token.
- **State Reset:** If the node's local database or persistent storage is corrupted, remove the local agent directory entirely and execute a fresh install. The Hub will re-push the canonical desired state on the first successful check-in.
