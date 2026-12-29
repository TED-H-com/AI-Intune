#!/usr/bin/env bash
# Build every GitHub Release asset for one version.
#
# Usage: ops/build-release-assets.sh vMAJOR.MINOR.PATCH[-pre]
#
# Output, replaced on every run:
#   build/release/<version>/assets/    the release assets and SHA256SUMS over them
#   build/release/<version>/notes.md   the CHANGELOG.md section "## [<version>] - ..."
#                                      as ops/release-notes.sh prints it, only when
#                                      that section exists and is not empty
#
# Every binary is built by the Makefile with CGO_ENABLED=0 and stamped with the
# version, the commit, and the commit's UTC time as the build time. A rebuild
# from the same commit with the same Go toolchain gives the same archives.
# .github/workflows/release.yml runs this script. It also runs locally on Linux
# with Go, make, GNU tar, and sha256sum.

set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
VERSION="${1:-}"
[[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "usage: $0 vMAJOR.MINOR.PATCH[-pre]" >&2; exit 2; }
GO="${GO:-$(command -v go || echo "$HOME/.local/go/bin/go")}"
HOST="$("$GO" env GOHOSTOS)/$("$GO" env GOHOSTARCH)"

cd "$ROOT"
COMMIT="$(git rev-parse HEAD)"
BUILD_TIME="$(TZ=UTC0 git show -s --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ HEAD)"

# asset name                                  file in build/                               entry in the archive ("-": copy the file as is)
read -r -d '' ASSETS <<'EOF' || true
clawctl-hub-linux-amd64.tar.gz                clawctl-hub-linux-amd64                      clawctl-hub
clawctl-hub-linux-arm64.tar.gz                clawctl-hub-linux-arm64                      clawctl-hub
clawctl-operator-linux-amd64.tar.gz           clawctl-operator-linux-amd64                 clawctl-operator
clawctl-operator-linux-arm64.tar.gz           clawctl-operator-linux-arm64                 clawctl-operator
clawctl-agent-linux-amd64.tar.gz              clawctl-agent-linux-amd64                    clawctl-agent
clawctl-agent-linux-arm64.tar.gz              clawctl-agent-linux-arm64                    clawctl-agent
clawctl-agent-darwin-amd64.tar.gz             clawctl-agent-darwin-amd64                   clawctl-agent
clawctl-agent-darwin-arm64.tar.gz             clawctl-agent-darwin-arm64                   clawctl-agent
clawctl-agent-windows-amd64.tar.gz            clawctl-agent-windows-amd64                  clawctl-agent.exe
clawctl-agent-windows-arm64.tar.gz            clawctl-agent-windows-arm64                  clawctl-agent.exe
clawctl-policy-helper-linux-amd64.tar.gz      clawctl-policy-helper-linux-amd64            clawctl-policy-helper
clawctl-policy-helper-linux-arm64.tar.gz      clawctl-policy-helper-linux-arm64            clawctl-policy-helper
clawctl-policy-helper-darwin-amd64.tar.gz     clawctl-policy-helper-darwin-amd64           clawctl-policy-helper
clawctl-policy-helper-darwin-arm64.tar.gz     clawctl-policy-helper-darwin-arm64           clawctl-policy-helper
clawctl-policy-helper-windows-amd64.tar.gz    clawctl-policy-helper-windows-amd64          clawctl-policy-helper.exe
clawctl-policy-helper-windows-arm64.tar.gz    clawctl-policy-helper-windows-arm64          clawctl-policy-helper.exe
clawctl-agent-bootstrap-linux-amd64.tar.gz    clawctl-agent-bootstrap-linux-amd64.tar.gz   -
clawctl-agent-bootstrap-linux-arm64.tar.gz    clawctl-agent-bootstrap-linux-arm64.tar.gz   -
clawctl-agent-bootstrap-darwin-amd64.tar.gz   clawctl-agent-bootstrap-darwin-amd64.tar.gz  -
clawctl-agent-bootstrap-darwin-arm64.tar.gz   clawctl-agent-bootstrap-darwin-arm64.tar.gz  -
clawctl-agent-bootstrap-windows-amd64.tar.gz  clawctl-agent-bootstrap-windows-amd64.tar.gz -
clawctl-agent-bootstrap-windows-arm64.tar.gz  clawctl-agent-bootstrap-windows-arm64.tar.gz -
EOF

make --no-print-directory GO="$GO" VERSION="$VERSION" COMMIT="$COMMIT" BUILD_TIME="$BUILD_TIME" \
  cross-hub-operator agent-bundles agent-bundles-darwin agent-bundles-windows

mkdir -p build/release
WORK="$(mktemp -d build/release/.work.XXXXXX)"
trap 'rm -rf -- "$WORK"' EXIT
OUT="$WORK/out"
mkdir -p "$OUT/assets"

while read -r asset file entry; do
  src="build/$file"
  [[ -f "$src" && ! -L "$src" ]] || { echo "missing $src" >&2; exit 1; }
  if [[ "$entry" == - ]]; then
    install -m 0644 "$src" "$OUT/assets/$asset"
    continue
  fi
  # Check the target and cgo in the build info. -trimpath leaves -ldflags out
  # of it, so run the binaries this host can run, and look for the Hub's
  # commit and build time (the footer and /version show them) in its bytes.
  arch="${file##*-}"
  os="${file%-*}"
  os="${os##*-}"
  info="$("$GO" version -m "$src")"
  for want in $'\tCGO_ENABLED=0' $'\tGOOS='"$os" $'\tGOARCH='"$arch"; do
    grep -Fq -- "$want" <<<"$info" || { echo "$src: build info lacks '${want#$'\t'}'" >&2; exit 1; }
  done
  if [[ "$entry" == clawctl-policy-helper.exe ]]; then
    # PE optional header, Subsystem = IMAGE_SUBSYSTEM_WINDOWS_CUI (3).
    pe_offset=$(od -An -tu4 -j60 -N4 "$src")
    subsystem=$(od -An -tx1 -j "$((pe_offset + 24 + 68))" -N2 "$src" | tr -d ' \n')
    [[ "$subsystem" == 0300 ]] || { echo "$src: expected a Windows console executable" >&2; exit 1; }
  fi
  # Packaging never executes the privileged helper.
  if [[ "$file" != clawctl-policy-helper-* && "$os/$arch" == "$HOST" && "$("$src" version)" != "$VERSION" ]]; then
    echo "$src: version is not $VERSION" >&2; exit 1
  fi
  if [[ "$file" == clawctl-hub-* ]] && ! { grep -aqF -- "$COMMIT" "$src" && grep -aqF -- "$BUILD_TIME" "$src"; }; then
    echo "$src: commit or build time is not stamped" >&2; exit 1
  fi
  stage="$WORK/$file"
  mkdir "$stage"
  install -m 0755 "$src" "$stage/$entry"
  entries=("$entry")
  if [[ "$file" != clawctl-policy-helper-* ]]; then
    install -m 0644 LICENSE "$stage/LICENSE"
    entries=(LICENSE "$entry")
  fi
  tar --sort=name --mtime="$BUILD_TIME" --owner=0 --group=0 --numeric-owner \
    -cf - -C "$stage" "${entries[@]}" | gzip -n -9 >"$OUT/assets/$asset"
done <<<"$ASSETS"

(cd "$OUT/assets" && LC_ALL=C sha256sum -- *.tar.gz >SHA256SUMS && sha256sum -c --strict --quiet SHA256SUMS)

if [[ -f CHANGELOG.md ]]; then
  # The workflow supplies the publishing repository. Local builds default to the module path.
  ops/release-notes.sh "$VERSION" CHANGELOG.md "${RELEASE_REPOSITORY_URL:-https://$("$GO" list -m)}" >"$OUT/notes.md"
  grep -q '[^[:space:]]' "$OUT/notes.md" || rm -f "$OUT/notes.md"
fi

DEST="build/release/$VERSION"
rm -rf -- "$DEST"
mv "$OUT" "$DEST"

echo "version=$VERSION commit=$COMMIT buildTime=$BUILD_TIME"
if [[ -f "$DEST/notes.md" ]]; then echo "notes: CHANGELOG.md section [$VERSION]"; else echo "notes: none in CHANGELOG.md, the release uses generated notes"; fi
(cd "$DEST/assets" && stat -c '%10s  %n' -- *)
echo "$DEST/assets"
