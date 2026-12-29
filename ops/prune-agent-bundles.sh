#!/bin/sh
# Keep named Hub releases separately from the most recent other installs.
set -eu
export LC_ALL=C TZ=UTC0

usage() {
  echo 'Usage: prune-agent-bundles.sh --state-dir DIR --keep 0..50 --keep-version VERSION [--keep-version VERSION ...]' >&2
  exit 2
}

valid_version() {
  case $1 in
    ''|[!A-Za-z0-9]*|*[!A-Za-z0-9._+-]*) return 1 ;;
  esac
  [ "${#1}" -le 128 ]
}

state=
keep=
protected=
while [ "$#" -gt 0 ]; do
  [ "$#" -ge 2 ] || usage
  case $1 in
    --state-dir)
      [ -z "$state" ] || usage
      [ -n "$2" ] || usage
      state=$2 ;;
    --keep)
      [ -z "$keep" ] || usage
      case $2 in ''|*[!0-9]*) usage ;; esac
      # Strip leading zeroes before range checks and shell arithmetic.
      keep=${2#"${2%%[!0]*}"}
      keep=${keep:-0}
      case $keep in [0-9]|[1-4][0-9]|50) ;; *) usage ;; esac ;;
    --keep-version)
      valid_version "$2" || usage
      protected="$protected $2" ;;
    *) usage ;;
  esac
  shift 2
done
if [ -z "$state" ] || [ -z "$keep" ] || [ -z "$protected" ]; then
  usage
fi

case $state in /*) ;; *) state=$PWD/$state ;; esac
root=$state/agent-bootstrap
if [ -L "$state" ] || [ -L "$root" ] || [ ! -d "$root" ]; then
  exit 0
fi
cd -P "$root"

version_dir() {
  [ ! -L "$1" ] && [ -d "$1" ] && valid_version "${1#./}" &&
    [ ! -L "$1/SHA256SUMS" ] && [ -f "$1/SHA256SUMS" ]
}

status=0
now=$(date +%s)
for path in ./.seed.* ./.publish.*; do
  if [ -L "$path" ] || [ ! -d "$path" ]; then continue; fi
  modified=$(stat -c %Y "$path")
  [ "$modified" -lt "$((now - 86400))" ] || continue
  if ! rm -rf "$path" 2>/dev/null; then
    echo 'Could not remove an old agent bootstrap staging directory.' >&2
    status=1
  fi
done

# Only validated names enter the sort. UTC timestamps retain fractions of
# a second on both BusyBox and GNU stat. Break exact ties by ascending name.
for path in ./*; do
  version_dir "$path" || continue
  name=${path#./}
  case "$protected " in *" $name "*) continue ;; esac
  modified=$(stat -c %y "$path")
  set -- "$@" "${modified% *} $name"
done
if [ "$#" -gt 0 ]; then
  ordered=$(printf '%s\n' "$@" | sort -k1,2r -k3,3)
  while read -r _ _ name; do
    if [ "$keep" -gt 0 ]; then
      keep=$((keep - 1))
      continue
    fi
    version_dir "./$name" || continue
    if rm -rf "./$name" 2>/dev/null; then
      printf 'Removed agent bootstrap %s\n' "$name"
    else
      printf 'Could not remove agent bootstrap %s.\n' "$name" >&2
      status=1
    fi
  done <<EOF
$ordered
EOF
fi
exit "$status"
