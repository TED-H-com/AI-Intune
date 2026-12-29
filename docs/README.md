# Documentation

Every document under `docs/`, grouped by purpose. The [README](../README.md) names the ones to start with. Every document is in English. The Traditional Chinese originals of the contracts and specifications are listed at the end.

## Start here

- [Product overview](PRODUCT.en.md)
- [Security model: operator identity, permissions, and browser boundary](OPERATOR-AUTH.en.md)
- [Secret providers](SECRETS.md)
- [Autopilot: local admin, public HTTPS, keyed installer](AUTOPILOT.md)

## Guides and references

- [AI roles and policy delivery](AI-POLICY.md)
- [AI policy lab](AI-POLICY-LAB.md) · [繁體中文](AI-POLICY-LAB.zh-TW.md)
- [App Catalog and machine profiles](APP-CATALOG.md)
- [Channels phase 3](CHANNELS.md)
- [Deploy clawctl-hub on Fly.io](DEPLOY-FLY.md)
- [Deploy the Hub on GCP (GCE VM)](DEPLOY-GCP.md)
- [Deploy the Hub on an Oracle Cloud VM](DEPLOY-OCI.md)
- [Open-source deploy guide: clawctl-hub on any cloud](DEPLOY-OSS.md)
- [Hub error API](ERROR_API.md)
- [Fleet error logging: implementation notes (issue filer)](ERROR_ISSUES.md)
- [Fleet AI CLIs](FLEET-AI-CLIS.md)
- [Fleet health probe](FLEET-PROBE.md)
- [Host setup profile](HOST-PROFILE.md)
- [Hub observation storage and diagnostics](HUB-PERFORMANCE.md)
- [Hub reliability: database contention, notify delivery, metrics](HUB-RELIABILITY.md)
- [Hub settings](HUB-SETTINGS.md)
- [Intune UI reference contract](INTUNE-UI-REFERENCE.md)
- [Machine Check-in Protocol & Node Management](MACHINE-CHECK-IN-PROTOCOL.md)
- [Disk-clean maintenance](MAINTENANCE-DISK-CLEAN.md)
- [Local maintenance timers](MAINTENANCE-TIMERS.md)
- [Monitoring: Prometheus, Alertmanager and Grafana](MONITORING.md)
- [Move agents to a new Hub](MOVE-AGENTS.md)
- [Network requirements](NETWORK-REQUIREMENTS.md)
- [Operator API: OpenAPI 3.1 description](openapi/operator-v1.json)
- [Operator MCP and CLI](OPERATOR-AGENT.md)
- [Operator guide: console workflows and CLI commands](OPERATOR-GUIDE.md)
- [Operator playbook](operator-playbook.md)
- [Releases: GitHub Release assets and signed Hub images](RELEASE.md)
- [Windows agent logging](windows-agent-logging.md)

## Contracts and specifications

- [API, UI, and CLI capability inventory](API-SURFACE.md)
- [Control-plane contract: API, CLI, and two-sided observation](CONTROL-PLANE-CONTRACT.md)
- [Devices "sync device data" action](DEVICE-SYNC.md)
- [Devices "collect diagnostics" bundle](DIAGNOSTICS-BUNDLE.md)
- [Feature inventory: Intune-style workload and submenu parity](FEATURE-INVENTORY.md)
- [Intune coverage matrix](INTUNE-COVERAGE-MATRIX.md)
- [macOS agent install and check-in validation](MACOS-AGENT-VALIDATION.md)
- [Operator identity, permissions, and browser boundary: full contract](OPERATOR-AUTH.md). The security model under **Start here** is the shorter introduction.
- [Technical specification](SPEC.md)
- [Independent verifier: producer topology and failure domains](VERIFIER-TOPOLOGY.md)
- [Windows agent install and check-in validation](WINDOWS-AGENT-VALIDATION.md)

## Design notes

- [AI Group Policy v1: roles, policy helper, receipts and usage](design/ai-group-policy.md)
- [Design: Fleet error logging, Hub upload, and automatic GitHub Issues](design/fleet-error-logging.md)
- [Hub as hands: moving bot procedures onto the Hub](design/HUB-AS-HANDS.md)
- [Hub Phase 2: Standard Operations](design/HUB-PHASE2-STANDARD-OPS.md)
- [Onboarding v2: add a machine in one action](design/ONBOARDING-V2.md)
- [Hub-Controlled Stable-Release Updates](design/stable-release-updates.md)

## Runbooks

- [BAT sweep report pilot](runbooks/BAT-SWEEP-PILOT.md)
- [Corporate network](runbooks/CORPORATE-NETWORK.md)
- [Generic deploy pattern](runbooks/DEPLOY-PATTERN.md)
- [Host migration](runbooks/HOST-MIGRATION.md)
- [Hub upgrades and installer retention](runbooks/UPGRADE-HUB.md)
- [New Linux host](runbooks/NEW-HOST.md)
- [Operator box SSH](runbooks/OPERATOR-BOX-SSH.md)
- [Runbooks](runbooks/README.md)
- [Restore drill (Fly Hub, Litestream → R2)](runbooks/RESTORE-DRILL.md)
- [Tool removal](runbooks/TOOL-REMOVAL.md)

## Screenshot evidence

- [Checks UI evidence](screenshots/checks/README.md)
- [Monitor-only UI evidence](screenshots/monitor-only/README.md)
- [P2-01 human UI fixtures](screenshots/phase2/p2-01/README.md)
- [P2-04 human disk actions](screenshots/phase2/p2-04/README.md)
- [P2-05 validation](screenshots/phase2/p2-05/VALIDATION.md)

## Documents in Traditional Chinese

- [Product overview, Chinese original](PRODUCT.md). The English version is under **Start here**.

These are the Traditional Chinese originals of the contracts and specifications as of 2026-12-12. They are no longer updated; the English documents above are the current ones.

- [API, UI, and CLI capability inventory](API-SURFACE.zh-TW.md)
- [Control-plane contract](CONTROL-PLANE-CONTRACT.zh-TW.md)
- [Devices "sync device data" action](DEVICE-SYNC.zh-TW.md)
- [Feature inventory](FEATURE-INVENTORY.zh-TW.md)
- [Intune coverage matrix](INTUNE-COVERAGE-MATRIX.zh-TW.md)
- [macOS agent install and check-in validation](MACOS-AGENT-VALIDATION.zh-TW.md)
- [Operator identity, permissions, and browser boundary](OPERATOR-AUTH.zh-TW.md)
- [Technical specification](SPEC.zh-TW.md)
- [Independent verifier topology](VERIFIER-TOPOLOGY.zh-TW.md)
- [Windows agent install and check-in validation](WINDOWS-AGENT-VALIDATION.zh-TW.md)
