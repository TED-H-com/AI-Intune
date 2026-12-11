#!/usr/bin/env bash

set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
BUILD="$ROOT/build"
VERSION="${1:-}"
TARGET_OS="${2:-linux}"
[[ "$VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$ ]] || { echo "Invalid bundle version" >&2; exit 2; }
[[ "$TARGET_OS" == linux || "$TARGET_OS" == darwin || "$TARGET_OS" == windows ]] || { echo "Unsupported bundle OS" >&2; exit 2; }

LAYOUT="$ROOT/ops/agent-bundle-layout.txt"
mapfile -t layout < <(awk -v os="$TARGET_OS" '$1 == os { print $2, $3, $4 }' "$LAYOUT")
(( ${#layout[@]} > 0 )) || { echo "No $TARGET_OS entries in $LAYOUT. Restore it with 'git checkout -- ops/agent-bundle-layout.txt' and build again." >&2; exit 1; }

WORK="$(mktemp -d "$BUILD/.agent-bundles.XXXXXX")"
trap 'rm -rf -- "$WORK"' EXIT

for arch in amd64 arm64; do
  binary="$BUILD/clawctl-agent-$TARGET_OS-$arch"
  [[ -f "$binary" && ! -L "$binary" ]] || { echo "Missing $binary" >&2; exit 1; }
  stage="$WORK/$TARGET_OS-$arch"
  mkdir "$stage"
  files=()
  for row in "${layout[@]}"; do
    read -r mode entry source <<<"$row"
    case "$source" in
      @version) printf '%s\n' "$VERSION" >"$stage/$entry"; chmod "$mode" "$stage/$entry" ;;
      @agent) install -m "$mode" "$binary" "$stage/$entry" ;;
      *) install -D -m "$mode" "$ROOT/$source" "$stage/$entry" ;;
    esac
    files+=("$entry")
  done
  output="$BUILD/clawctl-agent-bootstrap-$TARGET_OS-$arch.tar.gz"
  candidate="$WORK/clawctl-agent-bootstrap-$TARGET_OS-$arch.tar.gz"
  tar --sort=name --mtime='UTC 1970-01-01' --owner=0 --group=0 --numeric-owner \
    -cf - -C "$stage" "${files[@]}" | gzip -n >"$candidate"
  chmod 0644 "$candidate"
  mv -f "$candidate" "$output"
  printf '%s  %s\n' "$(sha256sum "$output" | awk '{print $1}')" "$(basename "$output")"
done
