#!/usr/bin/env bash
# Each case checks the complete tree, output and exit status in one diff.
set -euo pipefail
export LC_ALL=C
prune=$(cd "$(dirname "$0")" && pwd)/prune-agent-bundles.sh
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
failed=0

check() {
  local label=$1 expected=$2 removed=$3
  shift 3
  local dir="$work/$label" root="$work/$label/state/agent-bootstrap"
  local name rc=0 path=$PATH
  mkdir -p "$root"
  # File times run opposite to directory times. The two oldest are protected.
  local i=0
  for name in current previous alpha zulu beta gamma; do
    mkdir "$root/$name"
    touch -d "@$((1200000000 - i))" "$root/$name/SHA256SUMS"
    touch -d "@$((1000000000 + i))" "$root/$name"
    i=$((i + 1))
  done
  mkdir "$root"/{.seed.old,.publish.old,.seed.fresh,.publish.fresh}
  touch -d '25 hours ago' "$root"/{.seed.old,.publish.old}
  touch -d '23 hours ago' "$root"/{.seed.fresh,.publish.fresh}
  case "$label" in
    ties) touch -d '@1100000000' "$root"/{alpha,zulu} ;;
    fraction)
      touch -d '@1100000000.000000002' "$root/zulu"
      touch -d '@1100000000.000000001' "$root/alpha"
      ;;
    versions)
      mkdir "$root/v1.0-rc_2+test" "$root/$(printf '%0128d' 0)"
      touch "$root/v1.0-rc_2+test/SHA256SUMS" "$root/$(printf '%0128d' 0)/SHA256SUMS"
      ;;
    links)
      mkdir "$dir/state/target" "$root/manifest"
      touch "$dir/state/target/SHA256SUMS"
      ln -s ../target "$root/link"
      ln -s ../../target/SHA256SUMS "$root/manifest/SHA256SUMS"
      ln -s ../target "$root/.publish.link"
      ;;
    unrelated)
      for name in 'invalid name' -bad _bad .bad +bad "$(printf '%0129d' 0)"; do
        mkdir "$root/$name"
        touch "$root/$name/SHA256SUMS"
      done
      mkdir -p "$root/incomplete/nested" "$root/nonfile/SHA256SUMS"
      touch "$root/incomplete/nested/SHA256SUMS" "$root/file" "$root/.seed.file"
      ;;
    root-link) mv "$root" "$dir/state/releases"; ln -s releases "$root" ;;
    missing) mv "$root" "$dir/state/releases" ;;
    failure)
      mkdir "$dir/bin"
      cat >"$dir/bin/rm" <<'SH'
#!/bin/sh
for arg do
  case $arg in *beta) printf 'failure\ndetail\n' >&2; exit 1 ;; esac
done
exec /bin/rm "$@"
SH
      chmod +x "$dir/bin/rm"
      path="$dir/bin:$path"
      ;;
  esac

  cp -a "$dir/state" "$dir/want"
  printf 'status=%s\n' "$expected" >"$dir/expected"
  if [[ $expected != 2 && $label != root-link && $label != missing ]]; then
    rmdir "$dir/want/agent-bootstrap"/{.seed.old,.publish.old}
  fi
  if [[ -n $removed ]]; then
    for name in $removed; do
      rm -r -- "$dir/want/agent-bootstrap/$name"
      printf 'Removed agent bootstrap %s\n' "$name"
    done | sort >>"$dir/expected"
  fi
  if [[ $expected != 0 ]]; then echo warning >>"$dir/expected"; fi
  (cd "$dir/want" && find . -printf '%y %p %l\n' | sort) >>"$dir/expected"

  PATH="$path" "$prune" --state-dir "$dir/state" "$@" >"$dir/out" 2>"$dir/err" || rc=$?
  {
    printf 'status=%s\n' "$rc"
    sort "$dir/out"
    sed 's/^..*$/warning/' "$dir/err"
    (cd "$dir/state" && find . -printf '%y %p %l\n' | sort)
  } >"$dir/actual"
  if diff -u "$dir/expected" "$dir/actual"; then
    echo "ok - bundle retention: $label"
  else
    echo "not ok - bundle retention: $label"
    failed=$((failed + 1))
  fi
}

pins=(--keep-version current --keep-version previous)
check newest 0 'alpha zulu' --keep 2 "${pins[@]}"
check ties 0 'beta gamma zulu' --keep 1 "${pins[@]}"
check fraction 0 'alpha beta gamma' --keep 1 "${pins[@]}"
check versions 0 "alpha zulu beta gamma v1.0-rc_2+test $(printf '%0128d' 0)" --keep 0 "${pins[@]}"
check zero 0 'alpha zulu beta gamma' --keep 0 "${pins[@]}"
check links 0 'alpha zulu beta gamma' --keep 0 "${pins[@]}"
check unrelated 0 'alpha zulu beta gamma' --keep 0 "${pins[@]}"
check staging 0 '' --keep 50 "${pins[@]}"
check root-link 0 '' --keep 0 "${pins[@]}"
check missing 0 '' --keep 0 "${pins[@]}"
check failure 1 'alpha zulu gamma' --keep 0 "${pins[@]}"
check no-pin 2 '' --keep 0
check no-count 2 '' "${pins[@]}"
check no-value 2 '' "${pins[@]}" --keep
check bad-pin 2 '' --keep 0 "${pins[@]}" --keep-version ../other
check bad-option 2 '' --keep 0 "${pins[@]}" --unknown value
for count in '' -1 +2 1.5 51 999999999999999999999 abc; do
  check "invalid-$count" 2 '' --keep "$count" "${pins[@]}"
done
(( failed == 0 ))
