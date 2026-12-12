# Changelog

All notable changes to AI-Intune are recorded here.
The format follows [Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/),
and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Each release gets a section headed `## [vX.Y.Z] - YYYY-MM-DD`.
The release workflow reads that section as the release notes, so keep the heading in exactly that shape.

## [Unreleased]

### Added

- Hub, Agent, and operator CLI for a self-hosted fleet of AI CLI hosts on Linux `amd64` and `arm64`, with macOS and Windows Agents.
- Fleet inventory from Agent check-ins: machine facts, versions, storage, processes, credential observations, software inventory, change reports, audit trail, and Prometheus metrics.
- One-time enrollment tokens, authenticated bootstrap downloads checked by size and SHA-256, and local admin sessions with MFA or Tailscale capability-based operator authentication.
- Versioned settings policies and compliance rules computed from facts the Hub measures, with an optional job block after a grace period.
- A per-machine action catalogue shared by the console, `machine actions`, and the operator API.
- A content-addressed artifact store, immutable package manifests and machine profiles, leased jobs with staged activation, verification, and rollback, and canary and stable deployment channels.
- Signed multi-arch Hub images on GHCR with SBOM and provenance attestations.
- The enrollment ticket page offers a keyed macOS installer for `arm64` and `amd64`; `./install-agent-macos.sh` reads the embedded Hub URL and enrollment token, and CI installs a Mac with it.
- A Disk cleanup console page (`/tenant/disk-clean`) that lists disk-clean profiles and rollouts and lets an admin run the whole rollout from the browser: publish a profile, dry-run it, start a one-device canary, then continue to the rest or abandon, each with a review page, a frozen digest and one idempotency key.
- Console pages for the verifier registry under Tenant administration > Verifiers: list, detail, register with a preview and a bearer shown once, and revoke with a preview and a typed name.

### Changed

- The Go module path is now `github.com/TED-H-com/AI-Intune`, the repository's own path, so `go install github.com/TED-H-com/AI-Intune/cmd/clawctl-hub@latest` resolves.
- Go 1.27.5 and current `golang.org/x/crypto`, `x/net`, `x/sys`, `x/sync`, and `x/exp` modules (#189).
- CI and Pages workflows pin every third-party action to a commit SHA (#190).
- The device page (`/machines/{id}`) now follows the browser language in full: an English browser sees every section in English, and the few English labels a Traditional Chinese browser saw are now in Chinese.
- The Windows agent keeps reporting after the user signs out or the machine restarts: its scheduled task runs as the installing user with S4U logon, starts at boot and sign-in, and starts the agent again within a minute if it exits. Run `install-agent-windows.ps1` as Administrator; it replaces the earlier logon task.
- Security: the Hub seals local admin TOTP secrets with AES-256-GCM under a key file next to the database (`<database>.totp.key`, created with mode `0600` on first start), so a copy of the database alone no longer allows an MFA bypass. The first start seals existing secrets in one transaction. Downgrading to an earlier Hub, including `ops/upgrade-hub.sh --rollback`, is not supported: it rejects every authenticator code on a sealed database, so restore the pre-upgrade backup instead. Keep a copy of the key file apart from database backups; on Fly, store it as the secret `CLAWCTL_TOTP_KEY`.

### Fixed

- The console shows typed states instead of raw booleans and implementation copy (#191).
- `publish-agent-bundles.sh` accepts the bundles that `make agent-bundles` builds. The bundle layout now lives in one file, `ops/agent-bundle-layout.txt` (#192).
- Disk-clean dry runs, canaries, and rollouts run on real Agents. The Hub pinned each job to the config digest, so every Agent rejected it with `job without artifact must have digest matching spec sha256`; jobs now pin the spec digest.
