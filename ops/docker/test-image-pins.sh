#!/usr/bin/env bash
# Every third-party container image is pinned as name:tag@sha256:<digest>.
# Static check; no Docker daemon or registry access. Scans Dockerfile FROM
# lines, `image:` keys in YAML (Compose files and workflows), and IMAGE=
# assignments in shell scripts. Our own images (clawctl-*, ghcr.io/ted-h-com/*)
# are versioned by CLAWCTL_VERSION and are skipped.
#   bash ops/docker/test-image-pins.sh [ROOT]   (default: this repository)
set -euo pipefail
root=${1:-$(cd "$(dirname "$0")/../.." && pwd)}
pinned='^[a-z0-9][a-z0-9._/-]*:[A-Za-z0-9_][A-Za-z0-9._-]*@sha256:[0-9a-f]{64}$'

files() { find "$root" \( -name .git -o -name node_modules \) -prune -o -type f \( "$@" \) -print; }

refs=$(
  files -name 'Dockerfile*' | while IFS= read -r f; do
    # FROM [--flag=value]... REF [AS NAME]. A later FROM of a stage name is local.
    awk -v f="${f#"$root"/}" 'toupper($1) == "FROM" {
      i = 2; while ($i ~ /^--/) i++
      if (!(tolower($i) in stage) && $i != "scratch") print f ":" FNR "\t" $i
      if (toupper($(i + 1)) == "AS") stage[tolower($(i + 2))] = 1
    }' "$f"
  done
  files -name '*.yml' -o -name '*.yaml' | while IFS= read -r f; do
    awk -v f="${f#"$root"/}" '$1 == "image:" || ($1 == "-" && $2 == "image:") {
      v = $0; sub(/^[[:space:]]*(-[[:space:]]+)?image:[[:space:]]*/, "", v)
      sub(/[[:space:]]+#.*$/, "", v); gsub(/["\047]/, "", v)
      if (v != "") print f ":" FNR "\t" v
    }' "$f"
  done
  files -name '*.sh' | while IFS= read -r f; do
    awk -v f="${f#"$root"/}" 'match($0, /^[[:space:]]*(export[[:space:]]+)?[A-Z_]*IMAGE=["\047]?[^"\047 ]+/) {
      v = substr($0, RSTART, RLENGTH); sub(/^[^=]*=["\047]?/, "", v); print f ":" FNR "\t" v
    }' "$f"
  done
)

checked=0 bad=0
while IFS=$'\t' read -r where ref; do
  [ -n "$where" ] || continue
  case $ref in clawctl-* | ghcr.io/ted-h-com/*) continue ;; esac
  checked=$((checked + 1))
  if ! [[ $ref =~ $pinned ]] || [[ $ref == *:latest@* ]]; then
    echo "FAIL: $where: $ref is not pinned as name:<release tag>@sha256:<digest>" >&2
    bad=$((bad + 1))
  fi
done <<<"$refs"

[ "$checked" -gt 0 ] || { echo "FAIL: no third-party image references found under $root" >&2; exit 1; }
[ "$bad" -eq 0 ] || exit 1
echo "ok - $checked third-party image references pinned by digest"
