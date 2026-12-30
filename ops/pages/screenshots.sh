#!/usr/bin/env bash
# Run from the repository root: ops/pages/screenshots.sh [OUT_DIR]
set -euo pipefail

out=${1:-site/screenshots}
browser=${CHROME:-}
if [[ -z "$browser" ]]; then
  for candidate in google-chrome chromium chromium-browser google-chrome-stable; do
    if command -v "$candidate" >/dev/null 2>&1; then
      browser=$candidate
      break
    fi
  done
fi
if [[ -z "$browser" ]] || ! command -v "$browser" >/dev/null 2>&1; then
  echo "Chrome or Chromium not found. Set CHROME to the browser executable." >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir -p -- "$out"
TZ=UTC CLAWCTL_DEMO_DIR="$work" go test ./internal/web -run '^TestDemoFleetExport$' -count=1

for name in dashboard device attention deployment ai-policy usage audit; do
  for lang in en zh-Hant; do
    page=$name.$lang
    png=$work/$page.png
    target=$out/$page.png
    if ! HOME="$work" "$browser" --headless --no-sandbox --disable-gpu --disable-dev-shm-usage \
        --disable-crashpad-for-testing --disable-crash-reporter --disable-breakpad \
        --disable-background-networking --disable-component-update --no-first-run --no-default-browser-check \
        --user-data-dir="$work/profile" --hide-scrollbars --force-device-scale-factor=1 \
        --window-size=1280,800 --screenshot="$png" "file://$work/demo/$page.html" >"$work/browser.log" 2>&1; then
      echo "$target: browser capture failed" >&2
      cat "$work/browser.log" >&2
      exit 1
    fi
    if [[ ! -s "$png" ]]; then
      echo "$target: missing or empty screenshot" >&2
      exit 1
    fi
    bytes=$(wc -c < "$png")
    if (( bytes > 250000 )); then
      echo "$target: $bytes bytes exceeds 250 KB" >&2
      exit 1
    fi
    # IHDR starts at byte 12. Width and height follow as big-endian uint32s.
    if ! read -r width height < <(od -An -j16 -N8 -tu4 --endian=big "$png") ||
        [[ "$width" != 1280 || "$height" != 800 ]]; then
      echo "$target: expected a 1280x800 PNG" >&2
      exit 1
    fi
    mv -- "$png" "$target"
    printf '%s: %d bytes\n' "$target" "$bytes"
  done
done
