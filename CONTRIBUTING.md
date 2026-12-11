# Contributing to AI-Intune

AI-Intune is three Go binaries and a set of shell installers.
This guide covers the build, the checks that CI runs, and the rules a pull request must follow.

## Set up

You need:

- Go 1.27.5, the version in `go.mod`
- `make`
- `shellcheck`, for the installer and maintenance scripts
- Docker, only to build the Hub image under `ops/docker/`

All builds use `CGO_ENABLED=0`.
A static Agent still runs on a machine whose glibc is broken, which is when its report matters most.
SQLite comes from `modernc.org/sqlite`, which is pure Go.
Do not add a dependency that needs cgo.

## Build

```sh
make build        # build/clawctl-hub, build/clawctl-agent, build/clawctl-operator
make cross        # Linux amd64 and arm64 Agents
make cross-darwin
make cross-windows
make agent-bundles
```

## Test

Run the same checks as `.github/workflows/ci.yml` before you open a pull request:

```sh
gofmt -l .                # must print nothing
go mod tidy -diff         # must print nothing
go vet ./...
go test -count=1 ./...
bash ops/test-ops.sh
shellcheck ops/install-agent-macos.sh ops/test-install-agent-macos.sh
bash ops/test-install-agent-macos.sh
```

`make test` runs the Go tests and `ops/test-ops.sh` together, each in a temporary directory under `~/agent-work/tmp` that is removed when the run exits.
The ops tests make no network calls and do not touch `~/.config` or a real machine.

CI also runs `go test -race`, the maintenance-wrapper tests, the macOS installer tests on macOS, a darwin and windows cross-build, and a Hub image build.

## Rules

[AGENTS.md](AGENTS.md) holds the repository rules. They apply to people and agents alike.
The main rules:

- **Interface copy.** Every Web, CLI, installer, and API message states only the current state, the available action, the concrete impact, and the exact next step.
  Show unavailable data as a short typed state.
  Do not explain implementation, history, or gaps in the interface.
  `forbiddenInterfaceCopy` in `internal/web/interface_copy_test.go` enforces this. Extend it. Do not loosen it.
- **Delivery.** Finish a workflow across Web, CLI, API, persistence, audit, tests, documentation, and deployment before you start the next visible workflow.
  Remove the paths and compatibility helpers that a change replaces.
- **UI.** Follow [DESIGN.md](DESIGN.md) for layout and shared components.
- **Secrets.** Do not print or commit secrets. Configuration holds references, never values. See [docs/SECRETS.md](docs/SECRETS.md).

## Pull requests

- Title the pull request `type(scope): subject`, for example `fix(web): show typed states instead of implementation copy`.
- Fill in the pull request template.
- Keep CI green. A pull request with a failing check is not merged.
- Add a line under `## [Unreleased]` in [CHANGELOG.md](CHANGELOG.md) for a change that a user can see.
- Report a vulnerability through [SECURITY.md](SECURITY.md), not in a pull request.

By contributing, you agree that your contribution is licensed under the [Apache License 2.0](LICENSE).
