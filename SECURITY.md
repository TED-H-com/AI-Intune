# Security policy

## Report a vulnerability

Report vulnerabilities through GitHub private vulnerability reporting:
[open a private security advisory](https://github.com/TED-H-com/AI-Intune/security/advisories/new).
The report stays private between you and the maintainers until a fix is published.

Do not open a public issue, pull request, or discussion for a vulnerability.

Include in the report:

- the component and version or commit
- the steps that reproduce the problem
- what an attacker gains
- any logs or proof of concept, with secrets removed

## Scope

These parts of this repository are in scope:

- the Hub, `clawctl-hub` (`cmd/clawctl-hub`), and its web console and API
- the Agent, `clawctl-agent` (`cmd/clawctl-agent`)
- the operator CLI, `clawctl-operator` (`cmd/clawctl-operator`)
- the installers and maintenance scripts under `ops/`
- the release images `ghcr.io/ted-h-com/clawctl-hub` and `ghcr.io/ted-h-com/clawctl-hub-init`

Vulnerabilities in third-party AI CLIs that AI-Intune installs or observes belong to those projects.
Report them upstream.

## Supported versions

Security fixes go to the latest release and to `main`.

## Security model

These documents describe the security boundaries that a report can test against:

- [docs/SECRETS.md](docs/SECRETS.md) covers secret references, providers, and caching.
- [docs/OPERATOR-AUTH.en.md](docs/OPERATOR-AUTH.en.md) covers credential planes, operator authentication, capabilities, and the browser boundary. The full contract is [docs/OPERATOR-AUTH.md](docs/OPERATOR-AUTH.md).
- [docs/RELEASE.md](docs/RELEASE.md) covers signed release images and how to verify them with `cosign`.
