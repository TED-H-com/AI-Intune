# Releases: GitHub Release assets and signed Hub images

A version tag `vX.Y.Z` runs [`.github/workflows/release.yml`](../.github/workflows/release.yml). It publishes two signed multi-arch Hub images to GHCR and a GitHub Release with native binaries, agent bootstrap bundles, and a signed `SHA256SUMS`. A tag with a pre-release suffix, such as `v1.3.0-rc.1`, creates a GitHub pre-release.

## What a release carries

### GitHub Release assets

The assets are on the [releases page](https://github.com/TED-H-com/AI-Intune/releases). Asset names do not contain the version. So `https://github.com/TED-H-com/AI-Intune/releases/latest/download/<asset>` always serves the newest stable release.

| Asset | Contents |
|---|---|
| `clawctl-hub-linux-{amd64,arm64}.tar.gz` | `clawctl-hub` and `LICENSE` |
| `clawctl-operator-linux-{amd64,arm64}.tar.gz` | `clawctl-operator` and `LICENSE` |
| `clawctl-agent-{linux,darwin}-{amd64,arm64}.tar.gz` | `clawctl-agent` and `LICENSE` |
| `clawctl-agent-windows-{amd64,arm64}.tar.gz` | `clawctl-agent.exe` (built with `-H=windowsgui`) and `LICENSE` |
| `clawctl-agent-bootstrap-{linux,darwin,windows}-{amd64,arm64}.tar.gz` | The agent bootstrap bundles that the Hub serves at enrollment, packed by `ops/build-agent-bundles.sh` from `ops/agent-bundle-layout.txt` |
| `SHA256SUMS` | The SHA-256 of every `.tar.gz` asset |
| `SHA256SUMS.sigstore.json` | The cosign keyless signature of `SHA256SUMS`, with its Fulcio certificate and Rekor entry |

GitHub adds the source archives of the tag. `ops/release-notes.sh` prints the `## [vX.Y.Z] - YYYY-MM-DD` section of `CHANGELOG.md` as the release notes. Relative and root-relative links point to files at the release tag. Images point to raw content at that tag. Links with a scheme stay unchanged. When the section is missing or empty, the release uses GitHub's generated notes. Running the workflow again for an existing release replaces its assets and keeps its notes.

Every binary is built with `CGO_ENABLED=0`. `main.version` is the tag. The Hub also carries `main.commit`, the tagged commit, and `main.buildTime`, the commit's UTC committer time. The Hub images get the same three values, so a released Hub shows its commit in the page footer and on `/version`. The build time comes from the commit, so a rebuild of the tag with the same Go toolchain gives the same archives.

To build the assets locally, run `ops/build-release-assets.sh v1.2.3`. The script writes `build/release/v1.2.3/assets/` and, when `CHANGELOG.md` has the section, `build/release/v1.2.3/notes.md`.

### Hub images

| Image | Dockerfile target | Purpose |
|---|---|---|
| `ghcr.io/ted-h-com/clawctl-hub` | `hub` | the Hub (distroless, nonroot) |
| `ghcr.io/ted-h-com/clawctl-hub-init` | `hub-init` | one-shot volume init + agent bootstrap seed |

- Tags `vX.Y.Z` (the exact `CLAWCTL_VERSION` baked into the binaries), `X.Y.Z`, `X.Y`, and `latest` for stable versions.
- BuildKit SBOM and SLSA provenance (`mode=max`) attestations for each platform, stored in the image index.
- An SPDX SBOM per platform (syft), attached with `cosign attest --type spdxjson`.
- Cosign **keyless** signatures on the index and on each platform manifest. The workflow's GitHub OIDC token gets a short-lived Fulcio certificate, and the signature is recorded in the public Rekor transparency log. There is no long-lived signing key to store or leak.
- The SBOM files as a workflow artifact (90 days).

The images and `SHA256SUMS` have the same signer identity, so the same `cosign` issuer and identity flags verify both. The signed `SHA256SUMS.sigstore.json` travels with the downloads, so you can verify them without the GitHub API.

## Cutting a release

1. Add a `## [v1.2.3] - YYYY-MM-DD` section to `CHANGELOG.md` on `main`.
2. Push a signed tag:

   ```bash
   git tag -s v1.2.3 -m "v1.2.3"   # vMAJOR.MINOR.PATCH or vMAJOR.MINOR.PATCH-pre
   git push origin v1.2.3
   ```

   The workflow signs the images and `SHA256SUMS` itself and does not read the tag's signature. On a machine with no signing key, `git tag -a` releases the same way; `v0.1.0` is such a tag.

The workflow refuses tags that are not `vMAJOR.MINOR.PATCH[-pre]`, because the tag becomes `CLAWCTL_VERSION` and the agent bootstrap path. Three jobs run:

| Job | Does | Permissions beyond `contents: read` |
|---|---|---|
| `image` (one per image) | builds, signs, and pushes both images | `packages: write`, `id-token: write` |
| `release-assets` | runs `ops/build-release-assets.sh`, signs `SHA256SUMS`, uploads the assets as a workflow artifact (90 days) | `id-token: write` |
| `github-release` | after both, checks `SHA256SUMS` and creates the GitHub Release | `contents: write` |

The `github-release` job does not check out or build code. If you rerun it after a partial failure, it replaces the assets of the existing release and publishes a draft that an earlier run left.

The jobs run only in a public repository. A private copy of this repo under the same owner (for example a downstream fork that carries site overlays) skips them entirely, for tags, pull requests and manual runs. That way it can never push or sign over the public package names, or publish a release.

## First release checklist

1. Check that the latest pull request run of the Release workflow passed: both `image` dry runs and the `release-assets` dry run.
2. Add the `## [v0.1.0] - YYYY-MM-DD` section to `CHANGELOG.md` on `main`.
3. Push the tag `v0.1.0`, and wait for all three jobs to finish.
4. Make both GHCR packages public. New GHCR packages start private, and the workflow cannot change that. For `clawctl-hub` and for `clawctl-hub-init`, open the package from the organization's **Packages** tab, select **Package settings**, then **Change visibility** under **Danger Zone**, and select **Public**. If **Public** is not offered, an organization owner must first allow public packages in the organization's **Packages** settings.
5. On a machine that is not logged in to GHCR, check an anonymous pull and the image signatures:

   ```bash
   docker logout ghcr.io
   docker pull ghcr.io/ted-h-com/clawctl-hub:v0.1.0
   docker pull ghcr.io/ted-h-com/clawctl-hub-init:v0.1.0
   ```

   Then run the commands in [Verifying an image](#verifying-an-image).
6. On the same machine, download and verify the assets as in [Verifying downloads](#verifying-downloads).
7. Open the release page. Check the notes, the asset count (18), and that only `-pre` tags are marked as pre-release.

## Dry run

Every pull request that touches the workflow, `ops/docker/**`, `ops/build-release-assets.sh`, `ops/release-notes.sh`, `ops/build-agent-bundles.sh`, `ops/agent-bundle-layout.txt`, `Makefile`, `go.mod` or `go.sum` runs the same jobs, and so does a manual run (`workflow_dispatch`). The `image` jobs:

- build both platforms and push them to a throwaway registry inside the job,
- check that both platform manifests and the BuildKit attestations exist,
- generate and attest the SPDX SBOMs,
- sign with an **ephemeral key** (no Fulcio certificate, no Rekor entry),
- verify the signatures and attestations.

The `release-assets` job builds every asset as version `v0.0.0-dryrun.<commit>`, writes and checks `SHA256SUMS`, signs and verifies it with an ephemeral key, and uploads the assets and `SHA256SUMS` as a workflow artifact (7 days). The ephemeral signature is not uploaded.

The `github-release` job does not run. A pull-request run publishes nothing.

## Verifying downloads

Verify the signature of `SHA256SUMS` first, then the assets against it:

```bash
V=v1.2.3
base="https://github.com/TED-H-com/AI-Intune/releases/download/$V"
curl -fsSLO "$base/SHA256SUMS"
curl -fsSLO "$base/SHA256SUMS.sigstore.json"
curl -fsSLO "$base/clawctl-hub-linux-amd64.tar.gz"
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity "https://github.com/TED-H-com/AI-Intune/.github/workflows/release.yml@refs/tags/$V"
sha256sum -c --ignore-missing SHA256SUMS
```

`cosign` prints `Verified OK`, and `sha256sum` prints `OK` for each file that you downloaded. The exact certificate identity binds the signature to the tag `$V` of this workflow.

## Installing a native Hub from release assets

For a Hub with local admin accounts, the recommended Autopilot mode, use the release assets as in [Try it on one machine](AUTOPILOT.md#try-it-on-one-machine). On a server, install that `clawctl-hub` and publish the bundles as in [quick start B](AUTOPILOT.md#quick-start-b-bare-linux--systemd-with-your-own-reverse-proxy).

`ops/install-hub.sh` installs a Tailscale-only Hub as a systemd user service, so run it as the non-root account that owns the Hub. It takes the release's Hub binary and its two Linux bootstrap bundles. It runs from the tag's source archive and needs no Go:

```bash
V=v1.2.3
base="https://github.com/TED-H-com/AI-Intune/releases/download/$V"
for a in clawctl-hub-linux-amd64 clawctl-agent-bootstrap-linux-amd64 clawctl-agent-bootstrap-linux-arm64; do
  curl -fsSLO "$base/$a.tar.gz"
done
# Verify the downloads as in "Verifying downloads" first.
tar -xzf clawctl-hub-linux-amd64.tar.gz clawctl-hub
curl -fsSL "https://github.com/TED-H-com/AI-Intune/archive/refs/tags/$V.tar.gz" | tar -xz
"./AI-Intune-${V#v}/ops/install-hub.sh" --binary ./clawctl-hub --agent-bundles . \
  --listen 100.x.y.z:8787 --operator-capability-prefix example.com/cap/clawctl
```

To also serve macOS or Windows agents, download both bootstrap bundles of that OS into the same directory.

## Verifying an image

```bash
V=v1.2.3
for img in clawctl-hub clawctl-hub-init; do
  cosign verify "ghcr.io/ted-h-com/$img:$V" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-identity-regexp '^https://github\.com/TED-H-com/AI-Intune/\.github/workflows/release\.yml@refs/tags/v'
  cosign verify-attestation --type spdxjson "ghcr.io/ted-h-com/$img:$V" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-identity-regexp '^https://github\.com/TED-H-com/AI-Intune/\.github/workflows/release\.yml@refs/tags/v' \
    --platform linux/amd64 >/dev/null
done
docker buildx imagetools inspect "ghcr.io/ted-h-com/clawctl-hub:$V" --format '{{ json .SBOM }}' | head -c 400
```

## Running the release images

Use [`ops/docker/docker-compose.ghcr.yml`](../ops/docker/docker-compose.ghcr.yml) on top of the normal compose file. It replaces the local builds with the GHCR images:

```bash
# hub.env: CLAWCTL_VERSION=v1.2.3 (both images must be the same release)
docker compose -f ops/docker/docker-compose.yml -f ops/docker/docker-compose.ghcr.yml \
  --env-file ops/docker/hub.env pull
docker compose -f ops/docker/docker-compose.yml -f ops/docker/docker-compose.ghcr.yml \
  --env-file ops/docker/hub.env up -d
```

To run exactly the bytes you verified, pin by digest (`image@sha256:…`) in a local override.

The Fly image (`hub-fly` target) is not part of this workflow.

## Upgrading the command-line clients with the Hub

`clawctl-hub` and `clawctl-operator` read most of the Hub's answers strictly: an answer with a field the client does not know is refused, so a client never acts on an answer it cannot fully read. A newer Hub can add fields, so a client older than the Hub can refuse its answers. When that happens the error names the field and says the client is probably older than the Hub.

When you upgrade the Hub, install the `clawctl-hub` and `clawctl-operator` of the same release on every machine that runs them, from the same release assets. To compare versions, run `clawctl-hub version` or `clawctl-operator version` for the client, and read the Hub's from `GET /version` or the console footer.
