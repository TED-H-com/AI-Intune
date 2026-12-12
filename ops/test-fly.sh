#!/bin/bash
# Tests for Fly.io helper scripts
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
cd "$HERE/.." # repo root

run_test() {
  local name="$1"
  shift
  echo "--- RUN   $name"
  # Run outside an if condition so errexit remains active inside test bodies.
  "$@"
  echo "--- PASS  $name"
}

test_notify_env() {
  local tmpdir
  tmpdir=$(mktemp -d)
  trap "rm -rf '$tmpdir'" RETURN

  # 0. asserts default dir is /run/clawctl-notify and entrypoint does not chmod that dir
  if ! grep -q 'CLAWCTL_NOTIFY_OUT_DIR:-/run/clawctl-notify' ops/fly/notify-env.sh; then
    echo "fail: notify-env.sh does not default to /run/clawctl-notify"
    return 1
  fi
  if grep -E 'chmod [^#]*/run/clawctl-notify' ops/fly/entrypoint.sh; then
    echo "fail: entrypoint.sh chmods /run/clawctl-notify"
    return 1
  fi

  # 1. writes only set keys, mode 0600
  env -i CLAWCTL_NOTIFY_OUT_DIR="$tmpdir/1" TELEGRAM_BOT_TOKEN="token1" TELEGRAM_CHAT_ID="chat1" /bin/sh ops/fly/notify-env.sh
  if [[ ! -f "$tmpdir/1/notify.env" ]]; then echo "fail: no file"; return 1; fi
  if ! grep -q "TELEGRAM_BOT_TOKEN=token1" "$tmpdir/1/notify.env"; then echo "fail: missing token"; return 1; fi
  if grep -q "CLAWCTL_NOTIFY_WEBHOOK_URL=" "$tmpdir/1/notify.env"; then echo "fail: extra key"; return 1; fi
  mode=$(stat -c "%a" "$tmpdir/1/notify.env")
  if [[ "$mode" != "600" ]]; then echo "fail: mode is $mode"; return 1; fi

  # 2. refuses newline
  if env -i CLAWCTL_NOTIFY_OUT_DIR="$tmpdir/2" TELEGRAM_BOT_TOKEN="tok
en" TELEGRAM_CHAT_ID="chat" /bin/sh ops/fly/notify-env.sh 2>/dev/null; then
    echo "fail: accepted newline"
    return 1
  fi

  # 3. refuses token without chat id
  if env -i CLAWCTL_NOTIFY_OUT_DIR="$tmpdir/3" TELEGRAM_BOT_TOKEN="token" /bin/sh ops/fly/notify-env.sh 2>/dev/null; then
    echo "fail: accepted token without chat id"
    return 1
  fi

  # 4. does nothing when none set
  env -i CLAWCTL_NOTIFY_OUT_DIR="$tmpdir/4" /bin/sh ops/fly/notify-env.sh
  if [[ -d "$tmpdir/4" ]]; then echo "fail: created dir when none set"; return 1; fi

  # 5. refuses when CLAWCTL_NOTIFY_ENV preset + vars
  if env -i CLAWCTL_NOTIFY_ENV="/some/path" CLAWCTL_NOTIFY_OUT_DIR="$tmpdir/5" TELEGRAM_BOT_TOKEN="token" TELEGRAM_CHAT_ID="chat" /bin/sh ops/fly/notify-env.sh 2>/dev/null; then
    echo "fail: accepted when CLAWCTL_NOTIFY_ENV is preset"
    return 1
  fi
}

test_r2_env() {
  # 1. defaults
  out=$(env -i /bin/sh -c '. ops/fly/r2-env.sh >/dev/null && echo "$LITESTREAM_SYNC_INTERVAL $LITESTREAM_SNAPSHOT_INTERVAL $LITESTREAM_RETENTION $LITESTREAM_L0_RETENTION_CHECK_INTERVAL"')
  if [[ "$out" != "60s 24h 168h 5m" ]]; then echo "fail: bad defaults: $out"; return 1; fi

  # Cleanup cadence is independent of upload cadence and snapshot retention.
  out=$(env -i LITESTREAM_L0_RETENTION_CHECK_INTERVAL=15s /bin/sh -c '. ops/fly/r2-env.sh >/dev/null && echo "$LITESTREAM_SYNC_INTERVAL $LITESTREAM_SNAPSHOT_INTERVAL $LITESTREAM_RETENTION $LITESTREAM_L0_RETENTION_CHECK_INTERVAL"')
  if [[ "$out" != "60s 24h 168h 15s" ]]; then echo "fail: bad cleanup override: $out"; return 1; fi
  for invalid in 0s 5d 1.5h -1m '5 m'; do
    if env -i LITESTREAM_L0_RETENTION_CHECK_INTERVAL="$invalid" /bin/sh -c '. ops/fly/r2-env.sh' 2>/dev/null; then
      echo "fail: accepted cleanup interval $invalid"
      return 1
    fi
  done

  # 2. rejects bad durations
  if env -i LITESTREAM_SYNC_INTERVAL="5d" /bin/sh -c '. ops/fly/r2-env.sh' 2>/dev/null; then echo "fail: accepted 5d"; return 1; fi
  if env -i LITESTREAM_SYNC_INTERVAL="0s" /bin/sh -c '. ops/fly/r2-env.sh' 2>/dev/null; then echo "fail: accepted 0s"; return 1; fi
  if env -i LITESTREAM_SYNC_INTERVAL="1.5h" /bin/sh -c '. ops/fly/r2-env.sh' 2>/dev/null; then echo "fail: accepted 1.5h"; return 1; fi

  # 3. retention < snapshot
  if env -i LITESTREAM_SNAPSHOT_INTERVAL="48h" LITESTREAM_RETENTION="24h" /bin/sh -c '. ops/fly/r2-env.sh' 2>/dev/null; then
    echo "fail: accepted retention < snapshot"
    return 1
  fi

  # 4. derivation
  out=$(env -i R2_ACCOUNT_ID="12345678901234567890123456789012" /bin/sh -c '. ops/fly/r2-env.sh >/dev/null && echo "$R2_ENDPOINT"')
  if [[ "$out" != "https://12345678901234567890123456789012.r2.cloudflarestorage.com" ]]; then echo "fail: bad R2_ENDPOINT: $out"; return 1; fi
}

test_restore_drill() {
  local tmpdir
  tmpdir=$(mktemp -d)
  trap "rm -rf '$tmpdir'" RETURN

  mkdir -p "$tmpdir/bin"
  local log_args="$tmpdir/litestream_args"
  local mktemp_log="$tmpdir/mktemp_dirs"

  # stub mktemp to log created tempdirs
  cat << EOF > "$tmpdir/bin/mktemp"
#!/bin/sh
res=\$(/bin/mktemp "\$@")
echo "\$res" >> "$mktemp_log"
echo "\$res"
EOF
  chmod +x "$tmpdir/bin/mktemp"

  # stub litestream
  cat << EOF > "$tmpdir/bin/litestream"
#!/bin/sh
echo "\$*" > "$log_args"
if [ "\$1" != "restore" ]; then exit 1; fi
shift
while [ \$# -gt 0 ]; do
  if [ "\$1" = "-o" ]; then out="\$2"; shift 2; continue; fi
  shift
done
touch "\$out"
EOF
  chmod +x "$tmpdir/bin/litestream"

  # stub sqlite3
  cat << 'EOF' > "$tmpdir/bin/sqlite3"
#!/bin/sh
case "$2" in
  "PRAGMA integrity_check;")
    echo "${INTEGRITY_RESULT:-ok}"
    ;;
  "SELECT count(*) FROM sqlite_master WHERE type='table';")
    echo "4"
    ;;
  "SELECT 1 FROM sqlite_master WHERE type='table' AND name='machine_registry';")
    echo "1"
    ;;
  "SELECT count(*) FROM machine_registry;")
    echo "2"
    ;;
  *)
    echo "0"
    ;;
esac
EOF
  chmod +x "$tmpdir/bin/sqlite3"

  local test_env="PATH=$tmpdir/bin:$PATH R2_ACCESS_KEY_ID=test_key R2_SECRET_ACCESS_KEY=test_secret LITESTREAM_BUCKET=test_bkt LITESTREAM_ENDPOINT=https://test.r2.cloudflarestorage.com"

  # 1. success
  out=$(env -i $test_env /bin/sh ops/fly/restore-drill.sh)
  if [[ "$out" != *"restore-drill: ok (4 tables, 2 machine_registry rows)"* ]]; then
    echo "fail: expected ok, got: $out"
    return 1
  fi

  # 2. --keep prints kept path and leaves file
  out=$(env -i $test_env /bin/sh ops/fly/restore-drill.sh --keep)
  if [[ "$out" != *"restore-drill: kept restored file at "* ]]; then
    echo "fail: expected kept message, got: $out"
    return 1
  fi
  kept_file=$(echo "$out" | sed -n 's/restore-drill: kept restored file at //p')
  if [[ ! -f "$kept_file" ]]; then
    echo "fail: kept file $kept_file does not exist"
    return 1
  fi
  rm -rf "$(dirname "$kept_file")"

  # 3. integrity failure exits non-zero and cleans up
  INTEGRITY_RESULT="corrupt database"
  set +e
  err_out=$(env -i $test_env INTEGRITY_RESULT="$INTEGRITY_RESULT" /bin/sh ops/fly/restore-drill.sh 2>&1)
  rc=$?
  set -e
  if [[ "$rc" -eq 0 ]]; then
    echo "fail: accepted integrity failure"
    return 1
  fi
  last_work=$(tail -n 1 "$mktemp_log")
  if [[ -d "$last_work" ]]; then
    echo "fail: integrity failure left work dir $last_work"
    return 1
  fi

  # 4. missing sqlite3 fails
  mkdir -p "$tmpdir/bin-nosqlite"
  cp "$tmpdir/bin/litestream" "$tmpdir/bin-nosqlite/litestream"
  cp "$tmpdir/bin/mktemp" "$tmpdir/bin-nosqlite/mktemp"
  for dir in /bin /usr/bin; do
    if [ -d "$dir" ]; then
      for f in "$dir"/*; do
        b=$(basename "$f")
        if [ "$b" != "sqlite3" ] && [ ! -e "$tmpdir/bin-nosqlite/$b" ]; then
          ln -s "$f" "$tmpdir/bin-nosqlite/$b" 2>/dev/null || true
        fi
      done
    fi
  done
  set +e
  err_out=$(env -i PATH="$tmpdir/bin-nosqlite" R2_ACCESS_KEY_ID=test_key R2_SECRET_ACCESS_KEY=test_secret LITESTREAM_BUCKET=test_bkt LITESTREAM_ENDPOINT=https://test.r2.cloudflarestorage.com /bin/sh ops/fly/restore-drill.sh 2>&1)
  rc=$?
  set -e
  if [[ "$rc" -eq 0 || "$err_out" != *"sqlite3 not found on PATH"* ]]; then
    echo "fail: expected sqlite3 missing message, got rc=$rc: $err_out"
    return 1
  fi

  # 5. unknown arg exits 2
  set +e
  err_out=$(env -i $test_env /bin/sh ops/fly/restore-drill.sh --unknown-flag 2>&1)
  rc=$?
  set -e
  if [[ "$rc" -ne 2 ]]; then
    echo "fail: unknown arg exited with $rc instead of 2: $err_out"
    return 1
  fi

  # 6. --timestamp VALUE and --timestamp=VALUE passed through to litestream
  env -i $test_env /bin/sh ops/fly/restore-drill.sh --timestamp 2026-01-02T03:04:05Z
  recorded=$(cat "$log_args")
  if [[ "$recorded" != *"-timestamp 2026-01-02T03:04:05Z"* ]]; then
    echo "fail: litestream args missing timestamp: $recorded"
    return 1
  fi

  env -i $test_env /bin/sh ops/fly/restore-drill.sh --timestamp=2026-01-02T03:04:05Z
  recorded=$(cat "$log_args")
  if [[ "$recorded" != *"-timestamp 2026-01-02T03:04:05Z"* ]]; then
    echo "fail: litestream args missing timestamp=: $recorded"
    return 1
  fi

  # 7. missing R2 vars fail and error does not contain secret
  fake_secret="super-classified-secret-xyz987"
  set +e
  err_out=$(env -i PATH="$tmpdir/bin:$PATH" R2_SECRET_ACCESS_KEY="$fake_secret" /bin/sh ops/fly/restore-drill.sh 2>&1)
  rc=$?
  set -e
  if [[ "$rc" -eq 0 || "$err_out" != *"missing required environment variables"* ]]; then
    echo "fail: expected missing variables error, got rc=$rc: $err_out"
    return 1
  fi
  if [[ "$err_out" != *"R2_ACCESS_KEY_ID"* || "$err_out" != *"LITESTREAM_BUCKET"* ]]; then
    echo "fail: expected missing variable names, got: $err_out"
    return 1
  fi
  if [[ "$err_out" == *"$fake_secret"* ]]; then
    echo "fail: error leaked secret!"
    return 1
  fi
}

run_test "test_notify_env" test_notify_env
run_test "test_r2_env" test_r2_env
run_test "test_restore_drill" test_restore_drill

test_entrypoint() (
  set -euo pipefail
  local tmpdir
  tmpdir=$(mktemp -d)
  trap 'rm -rf "$tmpdir"' EXIT
  mkdir -p "$tmpdir/bin" "$tmpdir/data"
  # Rewrite only host-specific absolute paths in a disposable script copy.
  # No real Hub, Tailscale, privilege changes, tun device, or network access.
  python3 - "$tmpdir" <<'PY'
import sys
from pathlib import Path
root = Path(sys.argv[1])
s = Path('ops/fly/entrypoint.sh').read_text()
s = s.replace('/usr/local/lib/clawctl-fly/', str(Path('ops/fly').resolve()) + '/')
s = s.replace('/usr/local/bin/', str(root / 'bin') + '/')
s = s.replace('/var/run/tailscale', str(root / 'socket-dir'))
s = s.replace('/run/clawctl', str(root / 'run'))
s = s.replace('[ ! -c /dev/net/tun ]', '[ "${STUB_TUN:-0}" != 1 ]')
s = s.replace('[ -S "$socket" ]', '[ -f "$socket" ]')
s = s.replace('[ ! -S "$socket" ]', '[ ! -f "$socket" ]')
(root / 'entrypoint.sh').write_text(s)
PY
  cat > "$tmpdir/bin/setpriv" <<'SH'
#!/bin/sh
printf '%s\n' "$*" >> "$STUB_LOG"
shift 4
exec "$@"
SH
  cat > "$tmpdir/bin/clawctl-hub" <<'SH'
#!/bin/sh
printf 'hub:%s:%s:%s:%s\n' "$CLAWCTL_AUTH_MODE" "$CLAWCTL_LISTEN" "${CLAWCTL_PUBLIC_URL:-}" "${CLAWCTL_TRUSTED_PROXIES:-}|${CLAWCTL_CLIENT_IP_HEADER:-}" >> "$STUB_LOG"
[ -z "${TS_AUTHKEY:-}${TELEGRAM_BOT_TOKEN:-}${TELEGRAM_CHAT_ID:-}${CLAWCTL_TOTP_KEY:-}" ] || exit 1
if [ -n "${CLAWCTL_NOTIFY_ENV:-}" ]; then
  [ "$(stat -c %a "$CLAWCTL_NOTIFY_ENV")" = 600 ] || exit 1
fi
SH
  cat > "$tmpdir/bin/litestream" <<'SH'
#!/bin/sh
printf 'litestream:%s\n' "$1" >> "$STUB_LOG"
[ -z "${TS_AUTHKEY:-}" ] || exit 1
if [ "$1" = replicate ]; then
  exec "$(dirname "$0")/clawctl-hub"
fi
SH
  cat > "$tmpdir/bin/tailscaled" <<'SH'
#!/bin/sh
printf 'tailscaled\n' >> "$STUB_LOG"
[ -z "${TS_AUTHKEY:-}" ] || exit 1
for arg do
  case $arg in --socket=*) touch "${arg#--socket=}" ;; esac
  case $arg in --statedir=*) touch "${arg#--statedir=}/tailscaled.state" ;; esac
 done
SH
  cat > "$tmpdir/bin/tailscale" <<'SH'
#!/bin/sh
printf 'tailscale\n' >> "$STUB_LOG"
[ -z "${TS_AUTHKEY:-}" ] || exit 1
case " $* " in
  *' ip -4 '*) echo 100.64.0.7 ;;
  *' up '*)
    for arg do
      case $arg in --auth-key=file:*) [ "$(stat -c %a "${arg#--auth-key=file:}")" = 600 ] || exit 1 ;; esac
    done ;;
esac
SH
  for command in chown chmod hub-data-init.sh; do
    printf '#!/bin/sh\nexit 0\n' > "$tmpdir/bin/$command"
  done
  # Keep real chmod for notify's mode checks; chown remains a stub.
  rm "$tmpdir/bin/chmod"
  chmod +x "$tmpdir/bin/"*
  boot() {
    : > "$tmpdir/calls"
    env -i PATH="$tmpdir/bin:$PATH" STUB_LOG="$tmpdir/calls" \
      CLAWCTL_DATA="$tmpdir/data" FLY_APP_NAME=stub-hub \
      CLAWCTL_NOTIFY_OUT_DIR="$tmpdir/notify" CLAWCTL_NOTIFY_CHOWN_TARGET='' \
      "$@" /bin/sh "$tmpdir/entrypoint.sh" > "$tmpdir/output" 2>&1
  }
  fail_boot() {
    local expected=$1; shift
    if boot "$@"; then echo "fail: entrypoint accepted invalid configuration"; return 1; fi
    grep -q "$expected" "$tmpdir/output"
    ! grep -q 'stub-private-secret' "$tmpdir/output"
  }
  boot
  grep -q '^hub:local:0.0.0.0:8787:https://stub-hub.fly.dev:172.16.0.0/12|Fly-Client-IP$' "$tmpdir/calls"
  ! grep -q tailscale "$tmpdir/calls"
  grep -q 'default CLAWCTL_PUBLIC_URL=https://stub-hub.fly.dev' "$tmpdir/output"
  grep -q -- '--reuid=65532 --regid=65532 --clear-groups --inh-caps=-all' "$tmpdir/calls"
  boot CLAWCTL_AUTH_MODE=local CLAWCTL_PUBLIC_URL=https://hub.example.com CLAWCTL_TRUSTED_PROXIES=192.0.2.1 CLAWCTL_CLIENT_IP_HEADER=X-Forwarded-For
  grep -q 'https://hub.example.com:192.0.2.1|X-Forwarded-For$' "$tmpdir/calls"
  boot CLAWCTL_TRUSTED_PROXIES=''
  grep -q ':|Fly-Client-IP$' "$tmpdir/calls"
  fail_boot 'https://' CLAWCTL_PUBLIC_URL=http://hub.example.com
  fail_boot 'contains whitespace' CLAWCTL_PUBLIC_URL='https://stub-private-secret .example.com'
  fail_boot 'https://' CLAWCTL_PUBLIC_URL=''
  fail_boot 'FLY_APP_NAME must' FLY_APP_NAME='stub-private-secret@invalid'
  fail_boot 'https://' FLY_APP_NAME=''
  fail_boot 'unsupported on Fly' CLAWCTL_AUTH_MODE=both
  fail_boot 'must be tailscale, local, or both' CLAWCTL_AUTH_MODE=invalid
  boot CLAWCTL_AUTH_MODE=local TS_AUTHKEY=stub-private-secret
  grep -q 'TS_AUTHKEY is ignored' "$tmpdir/output"
  ! grep -q tailscale "$tmpdir/calls"
  ! grep -q 'stub-private-secret' "$tmpdir/output"
  fail_boot 'must be tailscale, local, or both' CLAWCTL_AUTH_MODE=''
  fail_boot 'TS_AUTHKEY is required' TS_AUTHKEY=''
  fail_boot 'TS_AUTHKEY is required' CLAWCTL_AUTH_MODE=tailscale
  fail_boot 'contains whitespace' CLAWCTL_AUTH_MODE=tailscale TS_AUTHKEY='stub-private-secret key'
  fail_boot '/dev/net/tun is missing' CLAWCTL_AUTH_MODE=tailscale TS_AUTHKEY=stub-private-secret
  boot TS_AUTHKEY=stub-private-secret STUB_TUN=1
  grep -q 'defaulting to tailscale' "$tmpdir/output"
  grep -q '^hub:tailscale:100.64.0.7:8787:' "$tmpdir/calls"
  boot CLAWCTL_AUTH_MODE=tailscale TS_AUTHKEY=stub-private-secret STUB_TUN=1
  grep -q '^tailscaled$' "$tmpdir/calls"
  grep -q '^tailscale$' "$tmpdir/calls"
  grep -q '^hub:tailscale:100.64.0.7:8787:' "$tmpdir/calls"
  [ ! -e "$tmpdir/run/ts-authkey" ]
  ! grep -q 'stub-private-secret' "$tmpdir/output"
  printf 'persisted' > "$tmpdir/data/tailscale/tailscaled.state"
  boot STUB_TUN=1
  grep -q 'defaulting to tailscale' "$tmpdir/output"
  grep -q '^hub:tailscale:100.64.0.7:8787:' "$tmpdir/calls"
  boot CLAWCTL_AUTH_MODE=local TS_AUTHKEY=stub-private-secret
  grep -q '^hub:local:' "$tmpdir/calls"
  ! grep -q tailscale "$tmpdir/calls"
  ! grep -q 'stub-private-secret' "$tmpdir/output"
  boot CLAWCTL_AUTH_MODE=tailscale STUB_TUN=1
  grep -q '^hub:tailscale:100.64.0.7:8787:' "$tmpdir/calls"
  fail_boot 'TS_HOSTNAME must' CLAWCTL_AUTH_MODE=tailscale STUB_TUN=1 TS_HOSTNAME='bad/name'
  fail_boot 'TS_TAGS must' CLAWCTL_AUTH_MODE=tailscale STUB_TUN=1 TS_TAGS=untagged
  : > "$tmpdir/data/tailscale/tailscaled.state"
  boot
  grep -q '^hub:local:' "$tmpdir/calls"
  ! grep -q tailscale "$tmpdir/calls"
  rm -rf "$tmpdir/data/tailscale"
  boot
  [ ! -d "$tmpdir/data/tailscale" ]
  fail_boot 'CLAWCTL_PORT must' CLAWCTL_PORT=65536
  fail_boot 'contains whitespace' R2_SECRET_ACCESS_KEY='stub-private-secret key'
  fail_boot 'replication is incomplete' R2_SECRET_ACCESS_KEY=stub-private-secret
  fail_boot 'replication is incomplete' LITESTREAM_REQUIRED=1
  fail_boot 'must be a duration' LITESTREAM_SYNC_INTERVAL=5d
  fail_boot 'must be a duration' LITESTREAM_L0_RETENTION_CHECK_INTERVAL=5d
  boot R2_ACCOUNT_ID=12345678901234567890123456789012 R2_ACCESS_KEY_ID=stub-key R2_SECRET_ACCESS_KEY=stub-private-secret R2_BUCKET=stub-bucket TELEGRAM_BOT_TOKEN=stub-private-secret TELEGRAM_CHAT_ID=stub-chat
  grep -q '^litestream:restore$' "$tmpdir/calls"
  grep -q '^litestream:replicate$' "$tmpdir/calls"
  grep -q '^hub:local:0.0.0.0:8787:' "$tmpdir/calls"
  ! grep -q tailscale "$tmpdir/calls"
  ! grep -q 'stub-private-secret' "$tmpdir/output"
  touch "$tmpdir/data/clawctl.sqlite"
  boot R2_ENDPOINT=https://stub.example.com R2_ACCESS_KEY_ID=stub-key R2_SECRET_ACCESS_KEY=stub-private-secret R2_BUCKET=stub-bucket
  ! grep -q '^litestream:restore$' "$tmpdir/calls"
  grep -q '^litestream:replicate$' "$tmpdir/calls"
  totp_key="$tmpdir/data/clawctl.sqlite.totp.key"
  boot CLAWCTL_TOTP_KEY=stub-private-secret-key
  [ "$(cat "$totp_key")" = stub-private-secret-key ]
  [ "$(stat -c %a "$totp_key")" = 600 ]
  grep -q '^hub:local:' "$tmpdir/calls"
  if grep -q 'stub-private-secret' "$tmpdir/output"; then exit 1; fi
  boot CLAWCTL_TOTP_KEY=stub-private-secret-other
  [ "$(cat "$totp_key")" = stub-private-secret-key ]
  grep -q 'differs from' "$tmpdir/output"
  if grep -q 'stub-private-secret' "$tmpdir/output"; then exit 1; fi
  rm "$totp_key"
  boot CLAWCTL_TOTP_KEY="$(printf 'stub-private-secret-key\r\n')"
  [ "$(cat "$totp_key")" = stub-private-secret-key ]
  ln -sf "$tmpdir/elsewhere" "$tmpdir/data/clawctl.sqlite.totp.key"
  fail_boot 'refusing symlink' CLAWCTL_TOTP_KEY=stub-private-secret-key
  rm "$totp_key"
)

test_fly_configs() {
  python3 - <<'PY'
import tomllib
from pathlib import Path
public = tomllib.loads(Path('ops/fly/fly.toml').read_text())
private = tomllib.loads(Path('ops/fly/fly.tailscale.toml').read_text())
assert public['env']['CLAWCTL_AUTH_MODE'] == 'local'
assert public['env']['CLAWCTL_PORT'] == '8787'
assert 'CLAWCTL_OPERATOR_CAPABILITY_PREFIX' not in public['env']
assert private['env']['CLAWCTL_AUTH_MODE'] == 'tailscale'
assert 'http_service' not in private and 'services' not in private
service = public['http_service']
assert service['internal_port'] == 8787 and service['force_https'] is True
assert service['auto_stop_machines'] == 'off' and service['auto_start_machines'] is True
assert service['min_machines_running'] == 1
assert service['checks'] == [dict(method='GET', path='/healthz', grace_period='30s', interval='30s', timeout='5s')]
assert service['concurrency']['type'] == 'connections'
assert 0 < service['concurrency']['soft_limit'] < service['concurrency']['hard_limit']
for key in ('mounts', 'restart', 'vm', 'build'):
    assert public[key] == private[key]
assert public['vm'][0]['memory'] == '1024mb'
PY
}

run_test "test_entrypoint" test_entrypoint
run_test "test_fly_configs" test_fly_configs

# Each automation test runs in a subshell so PATH and stub state stay local.
test_autopilot() (
  set -euo pipefail
  tmpdir=$(mktemp -d)
  trap 'rm -rf "$tmpdir"' EXIT
  mkdir "$tmpdir/bin"
  export PATH="$tmpdir/bin:$PATH" STUB_DIR="$tmpdir" FLY_API_TOKEN=stub-auth
  unset FLY_VM_SIZE FLY_VM_MEMORY FLY_APP FLY_ORG FLY_REGION FLY_SECRETS_FILE FLY_PUBLIC_URL FLY_BUILDER FLY_SKIP_SNAPSHOT FLY_SNAPSHOT_TIMEOUT FLY_VERIFY_ATTEMPTS FLY_VERIFY_TIMEOUT
  cat > "$tmpdir/bin/fly" <<'STUB'
#!/bin/bash
set -euo pipefail
printf '%s\n' "$*" >> "$STUB_DIR/calls"
case "$1 $2" in
  'apps list')
    if [[ -e "$STUB_DIR/fallback" ]]; then
      echo '[{"Name":"test-hub"},{"Name":"fly-builder-keep"},{"Name":"fly-builder-new"}]'
    elif [[ "${STUB_MISSING:-0}" == 1 ]]; then echo '[]'
    else echo '[{"Name":"test-hub"},{"Name":"fly-builder-keep"}]'; fi ;;
  'volumes create') touch "$STUB_DIR/volume" ;;
  'volumes snapshots')
    if [[ "$3" == create ]]; then
      touch "$STUB_DIR/snapshot-$4"
      [[ "${STUB_SNAPSHOT:-}" != create-fail ]] || exit 1
    elif [[ ( -e "$STUB_DIR/snapshot-$4" || "${STUB_SNAPSHOT:-}" == reused ) && "${STUB_SNAPSHOT:-}" != missing ]]; then
      python3 -c 'import datetime,json,os; print(json.dumps([dict(id="vs_new",status="pending" if os.getenv("STUB_SNAPSHOT")=="pending" else "created",created_at="2000-01-01T00:00:00Z" if os.getenv("STUB_SNAPSHOT")=="stale" else datetime.datetime.now(datetime.timezone.utc).isoformat())]))'
    else echo '[]'; fi ;;
  'volumes list')
    if [[ "${STUB_MISSING:-0}" == 1 && ! -e "$STUB_DIR/volume" ]]; then echo '[]'
    elif [[ "${STUB_MULTI:-0}" == 1 ]]; then echo '[{"id":"vol_test","name":"clawctl_data"},{"id":"vol_second","name":"clawctl_data"},{"id":"vol_other","name":"other"}]'
    else echo '[{"id":"vol_test","name":"clawctl_data"},{"id":"vol_other","name":"other"}]'; fi ;;
  'machines list')
    if [[ -n "${STUB_MACHINES:-}" ]]; then printf '%s\n' "$STUB_MACHINES"
    elif [[ "${STUB_MISSING:-0}" == 1 ]]; then echo '[]'
    else echo '[{"id":"machine_test","config":{"guest":{"cpu_kind":"performance","cpus":1,"memory_mb":2048}}}]'; fi ;;
  'logs -a')
    echo 'unrelated log content that must stay private'
    echo "first-run setup: open ${STUB_LOG_URL:-https://test-hub.fly.dev}/setup and enter setup code stub-first-run-code" ;;
  'deploy .')
    for ((i=1; i<=$#; i++)); do
      if [[ "${!i}" == --config ]]; then
        i=$((i + 1))
        cp "${!i}" "$STUB_DIR/deployed.toml"
        break
      fi
    done
    if [[ -n "${STUB_TRANSIENT:-}" && ! -e "$STUB_DIR/once" ]]; then
      touch "$STUB_DIR/once"
      echo "$STUB_TRANSIENT"
      exit 1
    fi
    if [[ " $* " == *' --local-only '* ]]; then
      echo "${FLY_API_TOKEN} local output"
      [[ "${STUB_LOCAL_FAIL:-0}" == 0 ]] || exit 1
    elif [[ " $* " == *' --depot=false '* ]]; then
      touch "$STUB_DIR/fallback"
      case "${STUB_FAIL:-}" in
        transport) echo "${FLY_API_TOKEN} h2c failed to dial gRPC: Unavailable"; exit 1 ;;
        remote-build) echo 'Dockerfile RUN failed'; exit 1 ;;
      esac
    elif [[ "${STUB_FAIL:-}" == other ]]; then
      echo 'Dockerfile RUN failed'; exit 1
    elif [[ -n "${STUB_FAIL:-}" ]]; then
      echo "${FLY_API_TOKEN} authentication handshake failed: EOF"; exit 1
    fi ;;
  'apps destroy')
    if [[ "${STUB_CLEANUP_FAIL:-0}" == 1 && "$3" == fly-builder-new ]]; then exit 1; fi ;;
  'secrets import') cat >/dev/null ;;
esac
STUB
  cat > "$tmpdir/bin/curl" <<'STUB'
#!/bin/bash
printf '%s\n' "$*" >> "$STUB_DIR/curl-calls"
path=${*: -1}
if [[ "$path" == *"${STUB_CHECK:-/healthz}" ]]; then
  if [[ "${STUB_CURL_ONCE:-0}" == 1 && ! -e "$STUB_DIR/curl-once" ]]; then
    touch "$STUB_DIR/curl-once"
    printf 000
    exit "${STUB_CURL_RC:-52}"
  fi
  if [[ -n "${STUB_CURL_FAIL:-}" ]]; then printf 000; exit "$STUB_CURL_FAIL"; fi
  if [[ -n "${STUB_HTTP:-}" ]]; then printf '%s' "$STUB_HTTP"; exit 0; fi
fi
body=/dev/null
while [[ $# -gt 0 ]]; do
  if [[ "$1" == --output ]]; then body=$2; shift; fi
  shift
done
if [[ "$path" == */version ]]; then
  if [[ "${STUB_BAD_VERSION:-0}" == 1 ]]; then printf 'not-json' > "$body"
  else printf '{"commit":"%s"}' "${STUB_COMMIT:-$(git rev-parse HEAD)}" > "$body"; fi
fi
if [[ "$path" == */setup ]]; then printf '%s' "${STUB_SETUP_STATUS:-404}"; else printf 200; fi
STUB
  cat > "$tmpdir/bin/docker" <<'STUB'
#!/bin/bash
printf 'docker:%s\n' "$*" >> "$STUB_DIR/calls"
echo "${FLY_API_TOKEN} Docker daemon diagnostic"
exit "${STUB_DOCKER_FAIL:-0}"
STUB
  cat > "$tmpdir/bin/sleep" <<'STUB'
#!/bin/bash
exit 0
STUB
  chmod +x "$tmpdir/bin/"*
  reset_stub() { : > "$tmpdir/calls"; : > "$tmpdir/curl-calls"; rm -f "$tmpdir/fallback" "$tmpdir/volume" "$tmpdir/once" "$tmpdir/curl-once" "$tmpdir"/snapshot-*; }
  deploy() { bash ops/fly/deploy.sh --org test-org --app test-hub "$@" > "$tmpdir/output" 2>&1; }
  reset_stub
  deploy --dry-run
  grep -q 'apps create' "$tmpdir/output"
  grep -q 'volumes create' "$tmpdir/output"
  grep -q 'deploy ' "$tmpdir/output"
  [[ ! -s "$tmpdir/calls" && ! -s "$tmpdir/curl-calls" ]]

  reset_stub
  deploy
  grep -q '^deploy ' "$tmpdir/calls"
  ! grep -Eq '^(apps|volumes) create' "$tmpdir/calls"
  ! grep -q '^logs ' "$tmpdir/calls"
  ! grep -q 'stub-first-run-code' "$tmpdir/output"
  grep -q 'already closed' "$tmpdir/output"

  assert_vm() {
    python3 - "$tmpdir/deployed.toml" "$1" <<'PY_VM_TEST'
import json, sys, tomllib
with open(sys.argv[1], 'rb') as config:
    assert tomllib.load(config)['vm'] == [json.loads(sys.argv[2])]
PY_VM_TEST
  }
  assert_vm '{"cpu_kind":"performance","cpus":1,"memory":"2048mb"}'
  grep -q 'VM sizing source: preserved' "$tmpdir/output"
  reset_stub
  FLY_VM_SIZE=shared-cpu-2x FLY_VM_MEMORY=1gb deploy
  assert_vm '{"cpu_kind":"shared","cpus":2,"memory":"1024mb"}'
  reset_stub
  FLY_VM_SIZE=shared-cpu-2x FLY_VM_MEMORY=1gb deploy --vm-size performance-2x --vm-memory 4096mb
  assert_vm '{"cpu_kind":"performance","cpus":2,"memory":"4096mb"}'
  reset_stub
  deploy --vm-memory 3gb
  assert_vm '{"cpu_kind":"performance","cpus":1,"memory":"3072mb"}'
  reset_stub
  STUB_MACHINES='[]' deploy
  assert_vm '{"size":"shared-cpu-2x","memory":"1024mb"}'
  grep -q 'VM sizing source: fly.toml default' "$tmpdir/output"
  for invalid in shared-cpu-0x shared-cpu-65x performance-cpu-1x bad; do
    reset_stub
    if deploy --vm-size "$invalid"; then exit 1; fi
    [[ ! -s "$tmpdir/calls" ]]
  done
  for invalid in 255mb 129gb 2048 bad 1.5gb; do
    reset_stub
    if deploy --vm-memory "$invalid"; then exit 1; fi
    [[ ! -s "$tmpdir/calls" ]]
  done
  export STUB_MACHINES='[{"config":{"guest":{"cpu_kind":"shared","cpus":2,"memory_mb":1024}}},{"config":{"guest":{"cpu_kind":"performance","cpus":1,"memory_mb":2048}}}]'
  reset_stub
  if deploy; then exit 1; fi
  grep -q 'machines disagree' "$tmpdir/output"
  if grep -q '^deploy ' "$tmpdir/calls"; then exit 1; fi
  reset_stub
  deploy --vm-size performance-1x --vm-memory 2048mb
  assert_vm '{"cpu_kind":"performance","cpus":1,"memory":"2048mb"}'
  for guest in '{"cpu_kind":"bad","cpus":1,"memory_mb":2048}' '{"cpu_kind":"shared","cpus":true,"memory_mb":2048}' '{"cpu_kind":"shared","cpus":1,"memory_mb":255}'; do
    reset_stub
    if STUB_MACHINES="[{\"config\":{\"guest\":$guest}}]" deploy; then exit 1; fi
    grep -q 'invalid machine guest' "$tmpdir/output"
  done
  unset STUB_MACHINES
  reset_stub
  deploy --dry-run --vm-size performance-1x
  grep -q 'VM sizing source: override' "$tmpdir/output"
  [[ ! -s "$tmpdir/calls" ]]

  # Every endpoint survives a dropped connection; all requested curl failures retry.
  for endpoint in /healthz /version /setup; do
    for curl_rc in 6 7 28 52 56; do
      reset_stub
      STUB_CHECK=$endpoint STUB_CURL_ONCE=1 STUB_CURL_RC=$curl_rc deploy --verify-attempts 2 --verify-timeout 1
      grep -q "Verify $endpoint attempt 2/2:.*OK\|Verify $endpoint attempt 2/2: commit matches" "$tmpdir/output"
    done
    for failure in 7 28 52 56; do
      reset_stub
      result=0
      STUB_CHECK=$endpoint STUB_CURL_FAIL=$failure FLY_VERIFY_ATTEMPTS=2 deploy || result=$?
      [[ "$result" == 2 ]]
      grep -q 'deploy succeeded, verification failed' "$tmpdir/output"
      [[ $(grep -c "$endpoint$" "$tmpdir/curl-calls") == 2 ]]
      ! grep -q '^logs ' "$tmpdir/calls"
    done
    for http_status in 502 503 504; do
      reset_stub
      result=0
      STUB_CHECK=$endpoint STUB_HTTP=$http_status deploy --verify-attempts 2 || result=$?
      [[ "$result" == 2 ]]
      grep -q "transient HTTP $http_status" "$tmpdir/output"
    done
  done
  reset_stub
  result=0
  STUB_COMMIT=wrong deploy --verify-attempts 2 || result=$?
  [[ "$result" == 2 ]]
  grep -q 'commit mismatch' "$tmpdir/output"
  ! grep -q '^logs ' "$tmpdir/calls"
  reset_stub
  result=0
  STUB_BAD_VERSION=1 deploy --verify-attempts 2 || result=$?
  [[ "$result" == 2 ]]
  grep -q 'invalid version response' "$tmpdir/output"
  for invalid in 0 -1 abc 100; do
    reset_stub
    if deploy --verify-attempts "$invalid"; then exit 1; fi
    [[ ! -s "$tmpdir/calls" ]]
  done

  reset_stub
  STUB_MISSING=1 STUB_SETUP_STATUS=200 deploy
  grep -q '^apps create test-hub --org test-org$' "$tmpdir/calls"
  grep -q '^volumes create clawctl_data --region iad --size 3 -a test-hub --yes$' "$tmpdir/calls"
  [[ $(grep -c '^Setup code: stub-first-run-code$' "$tmpdir/output") == 1 ]]

  reset_stub
  STUB_SETUP_STATUS=421 deploy
  grep -q '421.*custom domain' "$tmpdir/output"
  grep -q 'https://test-hub.fly.dev/healthz$' "$tmpdir/curl-calls"
  grep -q 'https://test-hub.fly.dev/setup$' "$tmpdir/curl-calls"
  ! grep -q '^logs ' "$tmpdir/calls"

  reset_stub
  deploy
  grep -q 'Verified snapshot vs_new for volume vol_test' "$tmpdir/output"
  [[ $(grep -n '^volumes snapshots create' "$tmpdir/calls" | head -1 | cut -d: -f1) -lt $(grep -n '^deploy ' "$tmpdir/calls" | head -1 | cut -d: -f1) ]]
  for failure in missing stale pending reused create-fail; do
    reset_stub
    if STUB_SNAPSHOT=$failure FLY_SNAPSHOT_TIMEOUT=1 deploy; then exit 1; fi
    ! grep -q '^deploy ' "$tmpdir/calls"
  done
  reset_stub
  STUB_MULTI=1 deploy
  [[ $(grep -c '^volumes snapshots create' "$tmpdir/calls") == 2 ]]
  grep -q 'Verified snapshot vs_new for volume vol_second' "$tmpdir/output"
  ! grep -q '^volumes snapshots .*vol_other' "$tmpdir/calls"
  for option in flag env; do
    reset_stub
    if [[ "$option" == flag ]]; then deploy --skip-snapshot; else FLY_SKIP_SNAPSHOT=1 deploy; fi
    grep -q 'WARNING: SNAPSHOT SAFETY GATE DISABLED' "$tmpdir/output"
    ! grep -q '^volumes snapshots' "$tmpdir/calls"
  done
  reset_stub
  deploy --public-url https://hub.example.com
  grep -q 'https://hub.example.com/healthz$' "$tmpdir/curl-calls"
  grep -q 'https://hub.example.com/setup$' "$tmpdir/curl-calls"
  ! grep -q 'fly.dev' "$tmpdir/curl-calls"
  grep -q 'already closed' "$tmpdir/output"
  grep -q 'Next: open https://hub.example.com/setup' "$tmpdir/output"

  reset_stub
  if STUB_SETUP_STATUS=421 deploy --public-url https://hub.example.com; then
    echo 'fail: explicit URL mismatch accepted'; exit 1
  fi
  grep -q '421.*CLAWCTL_PUBLIC_URL' "$tmpdir/output"

  for invalid in http://hub.example.com https://hub.example.com/path https://hub.example.com/?q=x https://hub.example.com/#fragment https://user@hub.example.com https://-hub.example.com ''; do
    reset_stub
    if deploy --public-url "$invalid"; then echo 'fail: invalid public URL accepted'; exit 1; fi
    [[ ! -s "$tmpdir/calls" && ! -s "$tmpdir/curl-calls" ]]
  done

  reset_stub
  STUB_SETUP_STATUS=200 STUB_LOG_URL=https://hub.example.com deploy
  [[ $(grep -c '^Setup code: stub-first-run-code$' "$tmpdir/output") == 1 ]]
  ! grep -q 'unrelated log content' "$tmpdir/output"

  reset_stub
  FLY_PUBLIC_URL=https://hub.example.com:8443/ deploy
  grep -q 'https://hub.example.com:8443/healthz$' "$tmpdir/curl-calls"
  grep -q 'https://hub.example.com:8443/setup$' "$tmpdir/curl-calls"
  reset_stub
  FLY_PUBLIC_URL=https://hub.example.com deploy --dry-run
  grep -q 'Wait for https://hub.example.com/healthz' "$tmpdir/output"
  [[ ! -s "$tmpdir/calls" && ! -s "$tmpdir/curl-calls" ]]

  for builder_mode in depot remote local; do
    for message in 'Depot EOF' 'unexpected EOF' 'remote builder HTTP 500' 'remote builder HTTP 502' 'remote builder HTTP 503' 'context deadline exceeded'; do
      reset_stub
      STUB_TRANSIENT=$message deploy --builder "$builder_mode"
      [[ $(grep -c '^deploy ' "$tmpdir/calls") == 2 ]]
    done
  done
  reset_stub
  STUB_FAIL=depot deploy
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 4 ]]
  grep -q '^deploy .*--depot=false' "$tmpdir/calls"
  grep -q '^apps destroy fly-builder-new --yes$' "$tmpdir/calls"
  ! grep -q '^apps destroy fly-builder-keep' "$tmpdir/calls"
  reset_stub
  STUB_FAIL=transport deploy
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 7 ]]
  grep -q '^deploy .*--depot=false --local-only$' "$tmpdir/calls"
  grep -q '^docker:info$' "$tmpdir/calls"
  [[ $(grep -n '^apps destroy fly-builder-new' "$tmpdir/calls" | cut -d: -f1) -lt $(grep -n '^deploy .*--local-only' "$tmpdir/calls" | cut -d: -f1) ]]
  ! grep -q "$FLY_API_TOKEN" "$tmpdir/output"
  reset_stub
  if STUB_FAIL=transport STUB_DOCKER_FAIL=1 deploy; then exit 1; fi
  grep -q -- '--local-only' "$tmpdir/output"
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 6 ]]
  ! grep -q "$FLY_API_TOKEN" "$tmpdir/output"
  reset_stub
  if STUB_FAIL=remote-build deploy; then exit 1; fi
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 4 ]]
  grep -q '^apps destroy fly-builder-new' "$tmpdir/calls"
  ! grep -q '^docker:' "$tmpdir/calls"
  reset_stub
  STUB_FAIL=transport deploy --builder local
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 1 ]]
  grep -q '^deploy .*--local-only$' "$tmpdir/calls"
  ! grep -q -- '--depot=' "$tmpdir/calls"
  reset_stub
  FLY_BUILDER=local deploy --dry-run
  grep -q -- '--local-only' "$tmpdir/output"
  [[ ! -s "$tmpdir/calls" ]]
  reset_stub
  deploy --dry-run
  grep -q 'Fallback chain: Depot' "$tmpdir/output"
  grep -q -- '--local-only' "$tmpdir/output"
  reset_stub
  if STUB_FAIL=transport deploy --builder depot; then exit 1; fi
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 3 ]]
  reset_stub
  STUB_FAIL=depot deploy --builder remote
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 1 ]]
  grep -q '^apps destroy fly-builder-new' "$tmpdir/calls"
  reset_stub
  if STUB_FAIL=transport STUB_CLEANUP_FAIL=1 deploy; then exit 1; fi
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 6 ]]
  ! grep -q '^docker:' "$tmpdir/calls"
  reset_stub
  if STUB_FAIL=transport STUB_LOCAL_FAIL=1 deploy; then exit 1; fi
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 7 ]]
  ! grep -q "$FLY_API_TOKEN" "$tmpdir/output"
  reset_stub
  if STUB_FAIL=depot STUB_CLEANUP_FAIL=1 deploy; then echo 'fail: teardown failure accepted'; exit 1; fi
  grep -q 'Warning: builder teardown failed for fly-builder-new' "$tmpdir/output"
  reset_stub
  if STUB_FAIL=other deploy; then echo 'fail: unrelated failure accepted'; exit 1; fi
  [[ $(grep -c '^deploy ' "$tmpdir/calls") == 1 ]]

  reset_stub
  if deploy --destroy <<< 'nope'; then echo 'fail: wrong confirmation accepted'; exit 1; fi
  ! grep -q 'destroy' "$tmpdir/calls"
  printf 'test-hub\n' | deploy --destroy
  grep -q '^machines destroy machine_test -a test-hub --force$' "$tmpdir/calls"
  grep -q '^volumes destroy vol_test -a test-hub --yes$' "$tmpdir/calls"
  ! grep -q '^volumes destroy vol_other' "$tmpdir/calls"
  grep -q '^apps destroy test-hub --yes$' "$tmpdir/calls"
  ! grep -q '^deploy ' "$tmpdir/calls"
  reset_stub
  deploy --dry-run --destroy < /dev/null
  [[ ! -s "$tmpdir/calls" ]]

  reset_stub
  touch "$tmpdir/secrets"
  chmod 644 "$tmpdir/secrets"
  if deploy --secrets-file "$tmpdir/secrets"; then echo 'fail: insecure file accepted'; exit 1; fi
  ! grep -q '^secrets import' "$tmpdir/calls"
  chmod 600 "$tmpdir/secrets"
  deploy --secrets-file "$tmpdir/secrets"
  grep -q '^secrets import --stage -a test-hub$' "$tmpdir/calls"
  [[ -f "$tmpdir/secrets" ]]
)

test_setup_admin() (
  set -euo pipefail
  tmpdir=$(mktemp -d)
  trap 'rm -rf "$tmpdir"' EXIT
  # Execute the embedded Python with a fake HTTPSConnection; no socket is opened.
  python3 - "$tmpdir" <<'PY'
import base64, hashlib, hmac, http.client, json, os, runpy, struct, sys, time
from pathlib import Path
root = Path(sys.argv[1])
script = Path('ops/fly/setup-admin.sh').read_text().split("<<'PY'\n", 1)[1].rsplit('\nPY', 1)[0]
(root / 'setup.py').write_text(script)
secret = base64.b32encode(b'local-test-key-only').decode().rstrip('=')
requests = []
instances = []
closed_setup = False
lose_connection = False
class Response:
    will_close = False
    def __init__(self, status, body='', location=None, cookie=False):
        self.status, self.body, self.location, self.cookie = status, body, location, cookie
    def read(self): return self.body.encode()
    def getheader(self, name): return self.location
    def getheaders(self):
        return [('Set-Cookie', '__Host-clawctl_session=stub; Secure; Path=/')] if self.cookie else []
class Connection:
    def __init__(self, *args, **kwargs):
        self.sock = None
        instances.append(self)
    def connect(self): self.sock = object()
    def close(self): pass
    def request(self, method, path, body, headers):
        from urllib.parse import parse_qs
        fields = parse_qs(body or '')
        requests.append((method, path))
        assert headers['Connection'] == 'keep-alive'
        if path == '/setup':
            assert len(fields['password'][0]) >= 24
            assert fields['setup_code'] == ['local-code']
            self.response = Response(404) if closed_setup else Response(303, location='/account/security?enroll=1', cookie=True)
        elif method == 'GET':
            assert '__Host-clawctl_session=stub' in headers['Cookie']
            spaced = ' '.join(secret[i:i+4] for i in range(0, len(secret), 4))
            self.response = Response(200, f'<code>{spaced}</code><code>otpauth://totp/test</code>')
        else:
            digest = hmac.new(b'local-test-key-only', struct.pack('>Q', int(time.time())//30), hashlib.sha1).digest()
            offset = digest[-1] & 15
            expected = (struct.unpack('>I', digest[offset:offset+4])[0] & 0x7fffffff) % 1000000
            assert fields['code'] == [f'{expected:06d}']
            self.response = Response(200, '<pre>' + '\n'.join(f'local-recovery-{i}' for i in range(10)) + '</pre>')
    def getresponse(self):
        if lose_connection:
            self.sock = None
            self.response.will_close = True
        return self.response
http.client.HTTPSConnection = Connection
os.environ['SETUP_ADMIN_CODE'] = 'local-code'
def execute(output):
    sys.argv = ['setup.py', 'https://test-hub.fly.dev', 'test-admin', '', str(output)]
    runpy.run_path(str(root / 'setup.py'), run_name='__main__')
output = root / 'credentials'
execute(output)
assert len(instances) == 1
assert requests == [('POST', '/setup'), ('GET', '/account/security?enroll=1'), ('POST', '/account/security/totp/confirm')]
assert output.stat().st_mode & 0o777 == 0o600
saved = json.loads(output.read_text())
assert saved['totp_secret'] == secret and len(saved['recovery_codes']) == 10
try: execute(output)
except SystemExit as error: assert error.code != 0
else: raise AssertionError('overwrite accepted')
closed_setup = True
try: execute(root / 'closed')
except SystemExit as error: assert error.code != 0
else: raise AssertionError('closed setup accepted')
assert not (root / 'closed').exists()
closed_setup = False
lose_connection = True
try: execute(root / 'disconnected')
except SystemExit as error: assert error.code != 0
else: raise AssertionError('lost keep-alive connection accepted')
assert not (root / 'disconnected').exists()
PY
)

test_autopilot_shellcheck() {
  if command -v shellcheck >/dev/null 2>&1; then
    shellcheck ops/fly/deploy.sh ops/fly/setup-admin.sh
  else
    echo 'shellcheck not installed; skipping automation lint'
  fi
}

run_test "test_autopilot" test_autopilot
run_test "test_setup_admin" test_setup_admin
run_test "test_autopilot_shellcheck" test_autopilot_shellcheck
