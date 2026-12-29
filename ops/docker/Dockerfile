# clawctl-hub — portable static image (CGO_ENABLED=0).
#
# Hub is a long-lived Go + SQLite process. Do NOT rewrite it as Vercel/Workers.
# In the advanced Tailscale pack the process must:
#   1. Bind a canonical literal Tailscale node IP:port (see CLAWCTL_LISTEN)
#   2. Reach the host tailscaled LocalAPI socket for operator WhoIs
#
# Therefore compose uses network_mode: host + a socket bind-mount.
# Build from the repository root:
#   docker build -f ops/docker/Dockerfile \
#     --build-arg CLAWCTL_VERSION=dev -t clawctl-hub:local .
#
# CLAWCTL_VERSION is baked into the Hub binary (main.version) and into the
# Linux, Darwin, and Windows agent bootstrap release. Hub loads that release from
# <dir of --db>/agent-bootstrap/<version> at startup (both amd64 and arm64
# are shipped for each OS). The default target stores the release in the image at
# /usr/local/share/clawctl/agent-bootstrap/<version>/. The hub-init target
# copies the same tree to /opt/clawctl-seed/... and the compose one-shot
# seeds it into the data volume on first use. Hub has no flag for another path.
#
# A named volume's root is not the image directory. Compose runs hub-init
# before hub to chown /var/lib/clawctl to uid 65532 and mode 0700.
# The hub-fly target is the Fly.io image (kernel tailscaled + Litestream).
# It is not the default build target. See ops/fly/README.md.

# ---- build ----
# The build stage runs on the builder's own platform and cross-compiles the
# Hub/agent for the target platform (BuildKit sets TARGETOS/TARGETARCH), so a
# multi-arch build (linux/amd64 + linux/arm64) needs no emulation. Without
# BuildKit both are empty and the binaries are built for the builder's arch.
FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .

ARG CLAWCTL_VERSION=dev
ARG CLAWCTL_COMMIT=unknown
ARG CLAWCTL_BUILD_TIME=unknown
ENV CGO_ENABLED=0
# Bundles are packed by ops/build-agent-bundles.sh (same archive layout the
# Hub checks). SHA256SUMS lists bundles then standalone helpers in
# Linux, Windows and Darwin pairs (amd64 then arm64):
# "<sha256><two spaces><filename>".
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    <<'EOF'
set -eu
version="${CLAWCTL_VERSION}"
case "$version" in
  "" )
    echo "CLAWCTL_VERSION is empty" >&2
    exit 1
    ;;
esac
case "$version" in
  *[!A-Za-z0-9._+-]* )
    echo "CLAWCTL_VERSION contains unsupported characters: $version" >&2
    exit 1
    ;;
esac
case "$version" in
  [A-Za-z0-9]* ) ;;
  * )
    echo "CLAWCTL_VERSION must start with a letter or digit: $version" >&2
    exit 1
    ;;
esac
if [ "${#version}" -gt 128 ]; then
  echo "CLAWCTL_VERSION is too long" >&2
  exit 1
fi

mkdir -p /out /src/build
ldflags="-s -w -X main.version=${version} -X main.commit=${CLAWCTL_COMMIT} -X main.buildTime=${CLAWCTL_BUILD_TIME}"

goos="${TARGETOS:-$(go env GOOS)}"
goarch="${TARGETARCH:-$(go env GOARCH)}"
GOOS="$goos" GOARCH="$goarch" go build -buildvcs=false -trimpath -ldflags "$ldflags" \
  -o /out/clawctl-hub ./cmd/clawctl-hub
GOOS="$goos" GOARCH="$goarch" go build -buildvcs=false -trimpath -ldflags "$ldflags" \
  -o /out/clawctl-agent ./cmd/clawctl-agent

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -trimpath \
  -ldflags "$ldflags" \
  -o /src/build/clawctl-agent-linux-amd64 ./cmd/clawctl-agent
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath \
  -ldflags "$ldflags" \
  -o /src/build/clawctl-agent-linux-arm64 ./cmd/clawctl-agent

for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -buildvcs=false -trimpath \
    -ldflags "$ldflags" -o "/src/build/clawctl-agent-darwin-$arch" ./cmd/clawctl-agent
done

for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -buildvcs=false -trimpath \
    -ldflags "$ldflags -H=windowsgui" -o "/src/build/clawctl-agent-windows-$arch" ./cmd/clawctl-agent
done

/src/ops/build-agent-bundles.sh "$version" linux
/src/ops/build-agent-bundles.sh "$version" windows
/src/ops/build-agent-bundles.sh "$version" darwin

amd64=clawctl-agent-bootstrap-linux-amd64.tar.gz
arm64=clawctl-agent-bootstrap-linux-arm64.tar.gz
dest="/out/agent-bootstrap/${version}"
mkdir -p "$dest"
install -m 0644 "/src/build/$amd64" "$dest/$amd64"
install -m 0644 "/src/build/$arm64" "$dest/$arm64"
: > "$dest/SHA256SUMS"
for name in "$amd64" "$arm64"; do
  digest=$(sha256sum "$dest/$name") || exit 1
  printf '%s  %s\n' "${digest%% *}" "$name" >> "$dest/SHA256SUMS"
done
for os in windows darwin; do
  for arch in amd64 arm64; do
    name="clawctl-agent-bootstrap-$os-$arch.tar.gz"
    install -m 0644 "/src/build/$name" "$dest/$name"
    digest=$(sha256sum "$dest/$name") || exit 1
    printf '%s  %s\n' "${digest%% *}" "$name" >> "$dest/SHA256SUMS"
  done
done
for os in linux windows darwin; do
  for arch in amd64 arm64; do
    name="clawctl-policy-helper-$os-$arch"
    if [ "$os" = windows ]; then name="$name.exe"; fi
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -buildvcs=false -trimpath \
      -ldflags "$ldflags" -o "/src/build/$name" ./cmd/clawctl-policy-helper
    if [ "$os" = windows ]; then
      # IMAGE_SUBSYSTEM_WINDOWS_CUI in the PE optional header.
      pe_offset=$(od -An -tu4 -j60 -N4 "/src/build/$name")
      subsystem=$(od -An -tx1 -j "$((pe_offset + 24 + 68))" -N2 "/src/build/$name" | tr -d ' \n')
      [ "$subsystem" = 0300 ] || { echo "$name: expected a Windows console executable" >&2; exit 1; }
    fi
    install -m 0644 "/src/build/$name" "$dest/$name"
    digest=$(sha256sum "$dest/$name") || exit 1
    printf '%s  %s\n' "${digest%% *}" "$name" >> "$dest/SHA256SUMS"
  done
done
chmod 0644 "$dest/SHA256SUMS"
chmod 0700 /out/agent-bootstrap "$dest"
EOF

# ---- volume init (one-shot; not the default build target) ----
# busybox supplies sh, chown, and chmod. The Hub image is distroless and
# cannot fix a root-owned volume itself.
FROM busybox:1.38.0@sha256:850f8d5ddea5167d5818f023fbbf809d9dcffc9d3c844e597e26b27b401ab7d5 AS hub-init
ARG CLAWCTL_VERSION=dev
ARG CLAWCTL_COMMIT=unknown
ARG CLAWCTL_BUILD_TIME=unknown
ENV CLAWCTL_VERSION=${CLAWCTL_VERSION}
COPY --from=build /out/agent-bootstrap /opt/clawctl-seed/agent-bootstrap
COPY ops/docker/hub-data-init.sh /usr/local/bin/hub-data-init.sh
COPY ops/prune-agent-bundles.sh /usr/local/bin/prune-agent-bundles.sh
USER 0:0
ENTRYPOINT ["/bin/sh", "/usr/local/bin/hub-data-init.sh"]

# ---- runtime (default target) ----
# Distroless: static binary, non-root, no shell. --listen defaults from
# CLAWCTL_LISTEN inside the binary (serveListenDefault); no shell expansion needed.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS hub

LABEL org.opencontainers.image.title="clawctl-hub" \
      org.opencontainers.image.description="clawctl fleet Hub (Go + SQLite); Tailscale operator auth" \
      org.opencontainers.image.source="https://github.com/TED-H-com/AI-Intune"

USER nonroot:nonroot

VOLUME ["/var/lib/clawctl"]

ENV CLAWCTL_DB=/var/lib/clawctl/clawctl.sqlite \
    CLAWCTL_REPORT_STAMP=/var/lib/clawctl/last-report.stamp

WORKDIR /var/lib/clawctl

COPY --from=build --chown=nonroot:nonroot /out/clawctl-hub /usr/local/bin/clawctl-hub
COPY --from=build --chown=nonroot:nonroot /out/clawctl-agent /usr/local/bin/clawctl-agent
# Same bytes the init image seeds onto the volume. Hub does not read this
# path; smoke-build.sh checks that the files are present in the image.
COPY --from=build --chown=nonroot:nonroot /out/agent-bootstrap /usr/local/share/clawctl/agent-bootstrap

# Conventional example port only. Hub has no production default port.
# The process binds CLAWCTL_LISTEN. The flag default 127.0.0.1:8770 is refused.
EXPOSE 8787

ENTRYPOINT ["/usr/local/bin/clawctl-hub"]
CMD ["--db", "/var/lib/clawctl/clawctl.sqlite", "--report-stamp", "/var/lib/clawctl/last-report.stamp"]

# ---- Fly.io (kernel tailscaled + Litestream). Not the default target. ----
# Every base image is pinned as tag@sha256 (ops/docker/test-image-pins.sh).
# The tailscale image publishes tailscaled and tailscale at /usr/local/bin.
# The litestream image publishes litestream at /usr/local/bin. Both stay in
# their own stages so this image does not run their entrypoints.
# Litestream stays at 0.5.17: 0.5.20 and 0.5.21 hold SQLite's write lock while
# they copy the whole database (on a first start, after a restore, and on the
# first start after 0.5.17), and on a large database that outlasts Hub's 10 s
# busy timeout. CI runs ops/docker/test-litestream-write-lock.sh on the
# binary of this image.
FROM tailscale/tailscale:v1.106.6@sha256:b6f00ab1c0a8423591e587847c58ac21f64c043fc644a161a7f85791dbd94f45 AS tailscale-bins
FROM litestream/litestream:0.5.17@sha256:4b02b9859a6b6b4087d8b8944e15f7e984bd7957cba322bbeee38b0e27b9656a AS litestream-bins

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c AS hub-fly
ARG CLAWCTL_VERSION=dev
ARG CLAWCTL_COMMIT=unknown
ARG CLAWCTL_BUILD_TIME=unknown
ENV CLAWCTL_VERSION=${CLAWCTL_VERSION} \
    CLAWCTL_DB=/var/lib/clawctl/clawctl.sqlite \
    CLAWCTL_REPORT_STAMP=/var/lib/clawctl/last-report.stamp \
    DEBIAN_FRONTEND=noninteractive

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates \
      iptables \
      iproute2 \
      util-linux \
      sqlite3 \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --system --gid 65532 nonroot \
 && useradd --system --uid 65532 --gid 65532 --no-create-home \
      --home-dir /var/lib/clawctl --shell /usr/sbin/nologin nonroot \
 && mkdir -p /var/lib/clawctl /var/run/tailscale /run/clawctl \
 && chmod 0700 /var/lib/clawctl /run/clawctl

COPY --from=tailscale-bins /usr/local/bin/tailscaled /usr/local/bin/tailscaled
COPY --from=tailscale-bins /usr/local/bin/tailscale /usr/local/bin/tailscale
COPY --from=litestream-bins /usr/local/bin/litestream /usr/local/bin/litestream
COPY --from=build /out/clawctl-hub /usr/local/bin/clawctl-hub
COPY --from=build /out/agent-bootstrap /opt/clawctl-seed/agent-bootstrap
COPY --from=build /out/agent-bootstrap /usr/local/share/clawctl/agent-bootstrap
COPY ops/docker/hub-data-init.sh /usr/local/bin/hub-data-init.sh
COPY ops/prune-agent-bundles.sh /usr/local/bin/prune-agent-bundles.sh
COPY ops/fly/entrypoint.sh /usr/local/bin/clawctl-fly-entrypoint
COPY ops/fly/notify-env.sh /usr/local/lib/clawctl-fly/notify-env.sh
COPY ops/fly/r2-env.sh /usr/local/lib/clawctl-fly/r2-env.sh
COPY ops/fly/restore-drill.sh /usr/local/bin/clawctl-restore-drill
COPY ops/fly/litestream.yml /etc/litestream.yml

RUN chmod 0755 /usr/local/bin/clawctl-hub /usr/local/bin/tailscaled \
      /usr/local/bin/tailscale /usr/local/bin/litestream \
      /usr/local/bin/hub-data-init.sh /usr/local/bin/clawctl-fly-entrypoint \
      /usr/local/lib/clawctl-fly/notify-env.sh /usr/local/lib/clawctl-fly/r2-env.sh \
      /usr/local/bin/clawctl-restore-drill \
 && chmod 0644 /etc/litestream.yml

VOLUME ["/var/lib/clawctl"]
# Fly public HTTPS uses fly.toml; the advanced pack uses Tailscale only.
ENTRYPOINT ["/bin/sh", "/usr/local/bin/clawctl-fly-entrypoint"]
