#!/usr/bin/env bash
# Check an extracted agent-bootstrap/<version> directory or run a hub-init image.
set -euo pipefail

fail() { echo "agent-bootstrap image check: $*" >&2; exit 1; }
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

# Exercise repeated starts on the same private filesystem, with the exact
# BusyBox tools and seed files packaged in the hub-init image.
if [[ $# == 2 && $1 == --init ]]; then
  docker run --rm -i --pull=never --network none --name "clawctl-bundle-retention-$$" \
    --entrypoint /bin/sh "$2" -eu >"$work/actual" <<'SH'
root=/var/lib/clawctl/agent-bootstrap
own=$root/$CLAWCTL_VERSION
# A crashed attempt at this version is dropped before seeding; another
# version's recent staging directory is left for its own publisher.
mkdir -p "$root/.seed.$CLAWCTL_VERSION.crashed" "$root/.seed.other.fresh"
cd "$root"
for pair in oldest:1 recent:5 older:2 next:4 middle:3; do
  name=${pair%:*}
  mkdir "$name"
  touch "$name/SHA256SUMS"
  touch -d "@100000000${pair#*:}" "$name"
done

start() {
  /bin/sh /usr/local/bin/hub-data-init.sh >/dev/null 2>/warnings
  for os in linux windows darwin; do
    suffix=''
    if [ "$os" = windows ]; then suffix=.exe; fi
    for arch in amd64 arm64; do
      helper="$own/clawctl-policy-helper-$os-$arch$suffix"
      [ -f "$helper" ] && [ ! -L "$helper" ] && [ -s "$helper" ] && [ "$(stat -c %a "$helper")" = 644 ] || exit 1
    done
  done
  (cd "$own" && sha256sum -c SHA256SUMS >/dev/null)
  printf '%s warnings=%s' "$1" "$(wc -l </warnings)"
  for name in .seed.* *; do
    case "$name" in
      "$CLAWCTL_VERSION") continue ;;
      ".seed.$CLAWCTL_VERSION.crashed") printf ' crashed' ;;
      .seed.other.fresh) printf ' fresh' ;;
      *) printf ' %s' "$name" ;;
    esac
  done
  printf '\n'
}

start seed
mkdir extra
touch extra/SHA256SUMS
start restart
rm -r "$own"
start reseed
rm -r "$own"
CLAWCTL_KEEP_AGENT_BUNDLES=invalid start invalid
rm -r "$own"
CLAWCTL_KEEP_AGENT_BUNDLES=0 start zero

# Even a helper that fails before printing a diagnostic cannot block startup.
rm -r "$own"
printf 'exit 1\n' >/usr/local/bin/prune-agent-bundles.sh
start failure
SH
  diff -u - "$work/actual" <<'EXPECTED' || fail 'unexpected init retention'
seed warnings=0 fresh next recent
restart warnings=0 fresh extra next recent
reseed warnings=0 fresh extra recent
invalid warnings=1 fresh extra recent
zero warnings=0 fresh
failure warnings=1 fresh
EXPECTED
  echo 'Verified agent bootstrap retention on seed, restart and reseed'
  exit 0
fi

[[ $# == 1 && -d $1 ]] || fail "usage: $0 <agent-bootstrap/version directory> | --init IMAGE"
dir=$(cd -- "$1" && pwd -P)
version=${dir##*/}
[[ $version =~ ^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$ ]] || fail 'invalid version directory name'

# Require exactly the twelve canonical checksum lines, including their order.
for os in linux windows darwin; do
  for arch in amd64 arm64; do
    name="clawctl-agent-bootstrap-$os-$arch.tar.gz"
    [[ -f $dir/$name && ! -L $dir/$name ]] || fail "missing archive: $name"
    (cd -- "$dir" && sha256sum "$name") >> "$work/SHA256SUMS"
  done
done
for os in linux windows darwin; do
  suffix=''
  if [[ $os == windows ]]; then suffix=.exe; fi
  for arch in amd64 arm64; do
    name="clawctl-policy-helper-$os-$arch$suffix"
    [[ -f $dir/$name && ! -L $dir/$name && -s $dir/$name && $(stat -c %a "$dir/$name") == 644 ]] || fail "missing or invalid helper: $name"
    (cd -- "$dir" && sha256sum "$name") >> "$work/SHA256SUMS"
  done
done
[[ -f $dir/SHA256SUMS && ! -L $dir/SHA256SUMS ]] || fail 'missing checksum manifest'
cmp "$work/SHA256SUMS" "$dir/SHA256SUMS" || fail 'SHA256SUMS does not match the archives and helpers'
(cd -- "$dir" && sha256sum -c SHA256SUMS)

layout=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)/agent-bundle-layout.txt
awk '$1 == "darwin" { print $3 }' "$layout" > "$work/entries"
printf '%s\n' "$version" > "$work/VERSION"
for arch in amd64 arm64; do
  archive="$dir/clawctl-agent-bootstrap-darwin-$arch.tar.gz"
  tar -tzf "$archive" > "$work/actual-entries"
  cmp "$work/entries" "$work/actual-entries" || fail "unexpected Darwin $arch archive entries"
  tar -xOzf "$archive" VERSION > "$work/actual-version"
  cmp "$work/VERSION" "$work/actual-version" || fail "Darwin $arch VERSION mismatch"
  tar -xOzf "$archive" clawctl-agent > "$work/agent"
  # Little-endian MH_MAGIC_64, CPU_TYPE_X86_64 / CPU_TYPE_ARM64.
  header=$(od -An -tx1 -N8 "$work/agent" | tr -d ' \n')
  case "$arch:$header" in
    amd64:cffaedfe07000001|arm64:cffaedfe0c000001) ;;
    *) fail "Darwin $arch agent has invalid Mach-O magic or architecture" ;;
  esac
  if command -v file >/dev/null 2>&1; then
    file "$work/agent"
  fi
  tar -xOzf "$archive" install-agent-macos.sh > "$work/installer"
  if grep -Eq 'chmod[[:space:]]+[0-7]+[[:space:]]+--' "$work/installer"; then
    fail "Darwin $arch installer contains chmod mode --"
  fi
done
printf 'Verified all six agent bootstrap archives and policy helpers for %s\n' "$version"
