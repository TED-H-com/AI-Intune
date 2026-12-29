#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd -P)
TEST_DIR=$(mktemp -d)
trap 'rm -rf -- "$TEST_DIR"' EXIT
mkdir -p "$TEST_DIR/bin" "$TEST_DIR/stage/fleet-apply"
cat >"$TEST_DIR/stage/install-agent.sh" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
[[ $1 == --user && $2 == operator && $3 == --hub && $5 == --token-file && $7 == --no-tailscale ]]
[[ $(stat -c '%a' "$6") == 600 ]]
# Even a downstream installer printing a credential must stay out of output.
cat "$6" "${6%/*}/poll.json"
if [[ $JOIN_TEST_MODE == installer-status-* ]]; then exit "${JOIN_TEST_MODE##*-}"; fi
if [[ $JOIN_TEST_MODE == installer-failure ]]; then
  for ((i=1; i<=25; i++)); do echo "installer diagnostic $i"; done
  exit 23
fi
echo installed >"$JOIN_TEST_DIR/installed"
SH
cat >"$TEST_DIR/stage/fleet-apply/install.sh" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
[[ $# == 2 && $1 == --agent-user && $2 == operator ]]
if [[ $JOIN_TEST_MODE == applier-failure ]]; then
  echo 'Traceback (most recent call last):' >&2
  echo 'clawctl-fleet-apply.path did not start. Check: systemctl status clawctl-fleet-apply.path' >&2
  exit 1
fi
echo applied >"$JOIN_TEST_DIR/applied"
SH
tar -czf "$TEST_DIR/bundle.tar.gz" -C "$TEST_DIR/stage" install-agent.sh fleet-apply
cat >"$TEST_DIR/bin/stub" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
for arg in "$@"; do
  case "$arg" in *AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA*|*fixture-enrollment-secret*|*fixture-tailscale-secret*) echo 'Credential leaked on argv' >&2; exit 91 ;; esac
done
printf '%s ' "${0##*/}" "$@" >>"$JOIN_TEST_DIR/argv"
printf '\n' >>"$JOIN_TEST_DIR/argv"
case "${0##*/}" in
  uname) if [[ $1 == -s ]]; then echo Linux; else echo x86_64; fi ;;
  id)
    if [[ $# == 1 ]]; then echo 0
    elif [[ $JOIN_TEST_MODE == no-account ]]; then echo "id: '${!#}': no such user" >&2; exit 1
    else /usr/bin/id -u; fi ;;
  hostname) if [[ $JOIN_TEST_MODE == bad-hostname ]]; then echo 'bad host'; else echo host-b; fi ;;
  env) if [[ $1 != TARGET_USER=* ]]; then exec /usr/bin/env "$@"; fi ;;
  systemctl)
    case $1 in
      daemon-reload) [[ $JOIN_TEST_MODE != reload-failure ]] ;;
      --user) [[ $* == '--user is-active --quiet clawctl-agent.service' && $JOIN_TEST_MODE == already-legacy ]] ;;
      is-active)
        if [[ $3 == clawctl-fleet-apply.* ]]; then
          [[ -f $JOIN_TEST_DIR/$3.active ]]
          exit
        fi
        [[ $JOIN_TEST_MODE == active-agent || $JOIN_TEST_MODE == already-system || $JOIN_TEST_MODE == already-applier* ||
           ( -e $JOIN_TEST_DIR/restarted && $JOIN_TEST_MODE != already-inactive ) ]] ;;
      reset-failed) : >"$JOIN_TEST_DIR/$2.reset" ;;
      restart)
        [[ $JOIN_TEST_MODE != already-restart-failed ]] || exit 1
        : >"$JOIN_TEST_DIR/restarted" ;;
      show) readlink -f "$JOIN_TEST_DIR/root/usr/lib/systemd/system/$2" ;;
      enable)
        case $JOIN_TEST_MODE in
          interrupt-*) kill -s "${JOIN_TEST_MODE#interrupt-}" "$PPID" ;;
          *) [[ $JOIN_TEST_MODE != ssh-failure && $JOIN_TEST_MODE != already-enable-failed ]] ;;
        esac ;;
      start)
        [[ $JOIN_TEST_MODE != manager-failure ]] || exit 1
        if [[ $2 == clawctl-fleet-apply.* ]]; then
          [[ -f $JOIN_TEST_DIR/$2.reset ]] || exit 1
          if [[ $JOIN_TEST_MODE == already-applier-failed && $2 == clawctl-fleet-apply.path ]]; then
            echo 'systemctl diagnostic' >&2
            exit 1
          fi
          if [[ $JOIN_TEST_MODE == already-applier-inactive && $2 == clawctl-fleet-apply.timer ]]; then exit 0; fi
          : >"$JOIN_TEST_DIR/$2.active"
        fi ;;
    esac ;;
  getent) printf 'operator:x:%s:1001::%s/home:/bin/bash\n' "$(/usr/bin/id -u)" "$JOIN_TEST_DIR" ;;
  date) printf '2026-01-01T00:00:00Z\n' ;;
  clawctl-agent)
    [[ $* == 'verify --hub https://hub.example.com --since 2026-01-01T00:00:00Z --timeout 2m' &&
       $JOIN_TEST_MODE != already-verify-failed ]] ;;
  busctl) [[ $* == '--system status' && $JOIN_TEST_MODE != bus-failure ]] ;;
  loginctl)
    [[ $JOIN_TEST_MODE != linger-failure ]] || exit 1
    if [[ $1 == show-user ]]; then echo yes; fi ;;
  systemd-run)
    [[ $JOIN_TEST_MODE != podman-error ]] || exit 10
    if [[ $JOIN_TEST_MODE == podman-failure ]]; then echo false; else echo true; fi ;;
  runuser) [[ $1 == -u && $2 == operator && $3 == -- ]]; shift 3; exec "$@" ;;
  apt-get|dnf)
    [[ $JOIN_TEST_MODE != apt-failure ]] || exit 1
    if [[ $1 == install && $JOIN_TEST_MODE != apt-incomplete ]]; then
      case $* in
        *openssh-server*) ln -s "$0" "$JOIN_TEST_DIR/bin/sshd" ;;
        *procps-ng*) ln -s "$0" "$JOIN_TEST_DIR/bin/ps" ;;
      esac
    fi ;;
  sleep) echo "$(( $(<"$JOIN_TEST_DIR/elapsed") + $1 ))" >"$JOIN_TEST_DIR/elapsed" ;;
  sshd|chown|flock|podman|ps|usermod|newuidmap|newgidmap) : ;;
  tailscale)
    [[ $2 == --auth-key=file:* ]]
    keyfile=${2#--auth-key=file:}
    [[ $(stat -c '%a' "$keyfile") == 600 ]]
    [[ $(cat "$keyfile") == fixture-tailscale-secret ]]
    echo fixture-tailscale-secret # Must also be suppressed.
    ;;
  curl)
    output='' url='' headers=''
    while (($#)); do
      case "$1" in
        -o) output=$2;shift 2 ;;
        -D) headers=$2;shift 2 ;;
        -H) if [[ $2 == @* ]]; then [[ $(stat -c '%a' "${2#@}") == 600 ]]; fi;shift 2 ;;
        --data-binary) [[ $(stat -c '%a' "${2#@}") == 600 ]];shift 2 ;;
        https://*) url=$1;shift ;;
        *) shift ;;
      esac
    done
    case "$url" in
      */start)
        if [[ $JOIN_TEST_MODE == start-* ]]; then
          code='Too Many Requests' status=429 wait=45
          case $JOIN_TEST_MODE in
            start-transport) echo 'curl: (7) Connection refused' >&2; printf 000; exit 7 ;;
            start-full) code=JOIN_QUEUE_FULL wait=661 ;;
            start-minutes) wait=120 ;;
            start-seconds) wait=119 ;;
            start-one) wait=1 ;;
            start-missing) wait='' ;;
            start-invalid) wait='bad' ;;
            start-other) code=unknown ;;
            start-status) status=503 ;;
          esac
          if [[ -n $headers ]]; then
            [[ $headers == "${output%/*}/"* ]]
            printf 'HTTP/1.1 100 Continue\r\nRetry-After: 8\r\n\r\nHTTP/2 %s\r\n' "$status" >"$headers"
            if [[ -n $wait ]]; then printf 'rEtRy-AfTeR: %s\r\n' "$wait" >>"$headers"; fi
            printf '\r\n' >>"$headers"
          fi
          printf '{"error":"%s","detail":"private diagnostic"}' "$code" >"$output"
          if [[ $JOIN_TEST_MODE == start-malformed ]]; then echo 'private diagnostic' >"$output"; fi
          printf '%s' "$status"
          exit
        fi
        expires=900
        case $JOIN_TEST_MODE in
          offline|slow-download) expires=3 ;;
          bad-duration) expires='"3"' ;;
          zero-duration) expires=0 ;;
          long-duration) expires=901 ;;
        esac
        printf '{"join_code":"ABCD-2345","device_secret":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","poll_seconds":1,"expires_in":%s}' "$expires" >"$output"
        printf 200 ;;
      */bundle/*)
        [[ $JOIN_TEST_MODE != download-failure ]] || exit 22
        if [[ $JOIN_TEST_MODE == slow-download ]]; then echo 3 >"$JOIN_TEST_DIR/elapsed"; fi
        cp "$JOIN_TEST_DIR/bundle.tar.gz" "$output" ;;
      */poll)
        n=$(( $(<"$JOIN_TEST_DIR/polls") + 1 ))
        echo "$n" >"$JOIN_TEST_DIR/polls"
        case "$JOIN_TEST_MODE:$n" in
          transport:[123]|offline:*) echo 'Connection refused' >&2; exit 7 ;;
          transport:4) printf 202; exit ;;
          unavailable:1) printf 503; exit ;;
          limited:1) printf 429; exit ;;
          missing:*) printf 404; exit ;;
          reapprove:[12]) printf '{"state":"approval_expired"}' >"$output"; printf 410; exit ;;
        esac
        case "$JOIN_TEST_MODE" in
          rejected|expired) echo 'Poll diagnostic' >&2; printf '{"state":"%s"}' "$JOIN_TEST_MODE" >"$output";printf 410 ;;
          *) python3 -I - "$JOIN_TEST_DIR/bundle.tar.gz" >"$output" <<'PY'
import hashlib,json,sys
d=dict(state='approved',display_name='Host-B',hub_url='https://hub.example.com',enroll_token='fixture-enrollment-secret',bundle=dict(sha256=hashlib.sha256(open(sys.argv[1],'rb').read()).hexdigest()),tailscale=dict(auth_key='fixture-tailscale-secret',tags=['tag:fleet'],hostname='host-b'))
import os
if os.environ['JOIN_TEST_MODE']=='monitor-only': d['monitor_only']=True
if os.environ['JOIN_TEST_MODE']=='no-tailscale': d.pop('tailscale')
if os.environ['JOIN_TEST_MODE']=='checksum-failure': d['bundle']['sha256']='0'*64
json.dump(d,sys.stdout)
PY
          printf 200 ;;
        esac ;;
      *) exit 90 ;;
    esac ;;
  *) exit 92 ;;
esac
SH
chmod +x "$TEST_DIR/bin/stub"
# Each trial gets an account, units, command search path and request log of its
# own. No apt, dnf, sudo or systemctl from the test host is reachable.
trial() (
  local mode=$1 expected=$2 rc=0 tool
  export JOIN_TEST_MODE=$mode JOIN_TEST_DIR="$TEST_DIR/$mode"
  local dir=$JOIN_TEST_DIR
  export CLAWCTL_SYSTEM_UNIT_DIR="$dir/system" CLAWCTL_SYSTEM_BIN_DIR="$dir/system-bin"
  mkdir -p "$CLAWCTL_SYSTEM_UNIT_DIR" "$CLAWCTL_SYSTEM_BIN_DIR"
  mkdir -p "$dir"/{bin,tmp,home,join,root/etc,root/run/systemd/system,root/usr/lib/systemd/system}
  mkdir -p "$dir/root/usr/lib/systemd/user" "$dir/root/etc/pam.d" "$dir/root/var/log"
  touch "$dir/root/usr/lib/systemd/user/dbus.socket" "$dir/root/etc/pam.d/systemd-user"
  if [[ $mode == no-fleet ]]; then
    tar -czf "$dir/bundle.tar.gz" -C "$TEST_DIR/stage" install-agent.sh
  else
    cp "$TEST_DIR/bundle.tar.gz" "$dir/"
  fi
  cp "$ROOT/ops/join/join.sh" "$dir/join/"
  echo 0 >"$dir/polls"
  echo 0 >"$dir/elapsed"
  # Advance the installer's clock only on fake sleeps and the slow download.
  if [[ $mode == offline || $mode == slow-download ]]; then
    # shellcheck disable=SC2016
    sed -i -E 's@\$?SECONDS@$(<"$JOIN_TEST_DIR/elapsed")@g' "$dir/join/join.sh"
  fi
  # shellcheck disable=SC2016 # Match the root guard literally in this unprivileged fixture.
  sed -e 's/\[\[ $EUID == 0 \&\&/[[ 0 == 0 \&\&/' -e "s#/usr/bin/podman#$dir/bin/podman#g" \
    "$ROOT/ops/install-agent.sh" >"$dir/install-agent.sh"
  printf 'ID=debian\nVERSION_ID=13\n' >"$dir/root/etc/os-release"
  local units=$dir/root/usr/lib/systemd/system
  touch "$units/ssh.service"
  ln -s ssh.service "$units/sshd.service"
  for tool in bash cat chmod cp cut dirname find grep head install ln mkdir mktemp mv readlink rm sed shred stat tail tee test tr wc xargs python3 awk; do
    ln -s "$(type -P "$tool")" "$dir/bin/$tool"
  done
  for tool in env uname id hostname systemctl busctl date sshd chown sleep tailscale curl runuser getent loginctl systemd-run newuidmap newgidmap usermod flock podman ps; do
    ln -s "$TEST_DIR/bin/stub" "$dir/bin/$tool"
  done
  case $mode in
    dnf)
      printf 'ID=ol\nVERSION_ID=9.9\n' >"$dir/root/etc/os-release"
      rm "$units"/ssh*.service
      touch "$units/sshd.service"
      ln -s sshd.service "$units/ssh.service"
      ln -s "$TEST_DIR/bin/stub" "$dir/bin/dnf"
      rm "$dir/bin/ps" ;;
    apt|apt-failure|apt-incomplete|reload-failure)
      ln -s "$TEST_DIR/bin/stub" "$dir/bin/apt-get"
      rm "$dir/bin/sshd" ;;
    no-bus) rm "$dir/root/usr/lib/systemd/user/dbus.socket" ;;
    no-pam) rm "$dir/root/etc/pam.d/systemd-user" ;;
    no-unit) rm "$units/ssh.service" ;;
    no-systemd) rmdir "$dir/root/run/systemd/system" ;;
    bad-home) rmdir "$dir/home" ;;
    bad-path) ln -s /dev/null "$dir/home/.config" ;;
    legacy-link)
      mkdir -p "$dir/home/.config/systemd/user"
      ln -s /dev/null "$dir/home/.config/systemd/user/clawctl-agent.service" ;;
    other-hub|already-*|invalid-config|unsafe-config)
      mkdir -p "$dir/home/.config/clawctl"
      local config="$dir/home/.config/clawctl/agent.json"
      printf '{"hub_url":"https://hub.example.com","machine_id":"sample-host-1","agent_token":"fixture"}\n' >"$config"
      if [[ $mode == other-hub ]]; then sed -i 's/hub.example/other.example/' "$config"; fi
      # A machine ID outside the Hub's shape: "sample-host-1" and a newline.
      if [[ $mode == already-odd-id ]]; then sed -i 's/"sample-host-1"/"sample-host-1\\n"/' "$config"; fi
      if [[ $mode == invalid-config ]]; then : >"$config"; fi
      chmod 600 "$config"
      if [[ $mode == unsafe-config ]]; then chmod 644 "$config"; fi
      case $mode in
        already-no-unit|already-odd-id|already-legacy|already-stopped-legacy)
          if [[ $mode != already-no-unit && $mode != already-odd-id ]]; then
            mkdir -p "$dir/home/.config/systemd/user"
            touch "$dir/home/.config/systemd/user/clawctl-agent.service"
          fi ;;
        already-*)
          touch "$CLAWCTL_SYSTEM_UNIT_DIR/clawctl-agent.service"
          if [[ $mode == already-applier* || $mode == already-both ]]; then
            touch "$CLAWCTL_SYSTEM_UNIT_DIR"/clawctl-fleet-apply.{timer,path}
          fi
          ln -s "$TEST_DIR/bin/stub" "$CLAWCTL_SYSTEM_BIN_DIR/clawctl-agent" ;;
      esac ;;
    missing-value) : ;;
    missing-*) rm "$dir/bin/${mode#missing-}" ;;
  esac
  if [[ $expected == flow ]]; then
    printf 'ID=ubuntu\nVERSION_ID=24.04\n' >"$dir/root/etc/os-release"
    printf '=== starting join ===\n' >"$dir/root/var/log/clawctl-join.log"
    chmod 0644 "$dir/root/var/log/clawctl-join.log"
  fi
  : >"$dir/argv"
  local args=("$dir/join/join.sh") user=operator
  if [[ $mode == bad-user ]]; then user=0invalid; fi
  if [[ $mode == no-account ]]; then user=absent-agent; fi
  if [[ $mode == debian ]]; then
    # Exercise the stdin invocation, including the embedded preflight copy.
    sed -e "/^@@CLAWCTL_INSTALL_AGENT@@$/r $dir/install-agent.sh" -e '/^@@CLAWCTL_INSTALL_AGENT@@$/d' "$dir/join/join.sh" >"$dir/public.sh"
    args=(-s --)
  else
    : >"$dir/public.sh"
  fi
  local hub=https://hub.example.com
  case $mode in
    invalid-url) hub=http://hub.example.com ;;
    installer-url) hub=https://localhost ;;
  esac
  args+=(--user "$user" --hub "$hub" --root-prefix "$dir/root")
  case $mode in
    usage) args+=(--unknown) ;;
    missing-value) args+=(--hub) ;;
  esac
  # Run from a folder another account could have written to: Python must not
  # import modules from it.
  mkdir -p "$dir/cwd/urllib"
  printf 'open("%s", "w").close()\n' "$dir/planted" >"$dir/cwd/json.py"
  cp "$dir/cwd/json.py" "$dir/cwd/urllib/__init__.py"
  cd "$dir/cwd"
  PATH="$dir/bin" TMPDIR="$dir/tmp" SUDO_USER='' bash "${args[@]}" <"$dir/public.sh" >"$dir/stdout" 2>"$dir/stderr" || rc=$?
  cd "$ROOT"
  if [[ -e $dir/planted ]]; then
    echo "FAIL join $mode: Python imported a module from the working directory" >&2
    exit 1
  fi
  cat "$dir/stdout" "$dir/stderr" >"$dir/output"
  if [[ $expected == flow ]]; then
    local log=$dir/root/var/log/clawctl-join.log polls
    polls=$(<"$dir/polls")
    trap 'echo "FAIL join flow $mode (installer exit $rc, $polls polls, assertion line $LINENO)" >&2' ERR
    cat >"$dir/want" <<'OUT'
Checking this machine.
Configuring SSH.
Starting the join.
Join code: ABCD-2345
Open https://hub.example.com/machines/join and approve this code.
Downloading the agent.
Waiting for approval.
OUT
    if [[ $mode == start-* ]]; then
      [[ $rc == 1 && $polls == 0 && ! -e $dir/installed ]]
      head -n 3 "$dir/want" >"$dir/start-want"
      local wait='45 seconds'
      case $mode in
        start-minutes) wait='2 minutes' ;;
        start-seconds) wait='119 seconds' ;;
        start-one) wait='1 second' ;;
        start-missing|start-invalid) wait='60 seconds' ;;
      esac
      case $mode in
        start-transport)
          grep -Fqx 'curl: (7) Connection refused' "$log"
          echo "The Hub at $hub did not answer. No join code was received. Check that this machine can reach $hub, then run the join command again." ;;
        start-full) echo "The Hub's join queue is full. No join code was created. Approve or reject waiting requests at $hub/machines/join, or run the join command again in 12 minutes." ;;
        start-other|start-status|start-malformed) echo 'The Hub did not start this join. No join code was created. Run the join command again.' ;;
        *) echo "The Hub is receiving too many join requests from this address. No join code was created. Run the join command again in $wait." ;;
      esac >>"$dir/start-want"
      mv "$dir/start-want" "$dir/want"
      [[ $(wc -l <"$dir/stderr") == 1 && $(tail -n 1 "$log") == "$(tail -n 1 "$dir/want")" ]]
      if grep -q 'private diagnostic' "$log"; then return 1; fi
    fi
    case $mode in
      transport|unavailable|limited)
        echo 'The Hub is not answering. Trying again for up to 15 more minutes.' >>"$dir/want"
        echo 'The Hub answered. Waiting for approval.' >>"$dir/want"
        if [[ $mode == transport ]]; then
          [[ $polls == 5 && $(grep -c 'Connection refused' "$log") == 3 ]]
        else
          [[ $polls == 2 ]]
          if [[ $mode == unavailable ]]; then grep -q '503' "$log"; else grep -q '429' "$log"; fi
        fi ;;
      reapprove)
        [[ $polls == 3 ]]
        printf '%s\n' 'Approval expired. Ask the administrator to approve this code again.' | cmp - "$dir/stderr" ;;
    esac
    case "$mode" in
      approved|no-tailscale|transport|unavailable|limited|reapprove|applier-failure)
        [[ -f $dir/installed ]]
        echo 'Checking the approved agent.' >>"$dir/want"
        if [[ $mode != no-tailscale ]]; then echo 'Configuring Tailscale.' >>"$dir/want"; fi
        echo 'Installing the agent.' >>"$dir/want"
        echo 'Installing the fleet applier.' >>"$dir/want"
        if [[ $mode == applier-failure ]]; then
          [[ $rc == 1 && ! -f $dir/applied && $(wc -l <"$dir/stderr") == 1 ]]
          grep -Fqx 'clawctl-fleet-apply.path did not start. Check: systemctl status clawctl-fleet-apply.path' "$log"
          echo 'Joined as Host-B. The fleet applier did not start, so approved changes are not applied on this machine. Check: systemctl status clawctl-fleet-apply.path clawctl-fleet-apply.timer, then run the join command again.' >>"$dir/want"
          [[ $(tail -n 1 "$log") == "$(tail -n 1 "$dir/want")" ]]
        else
          [[ $rc == 0 && -f $dir/applied ]]
          [[ $mode == reapprove || ! -s $dir/stderr ]]
          echo 'Joined as Host-B. Progress is on https://hub.example.com/readiness' >>"$dir/want"
        fi ;;
      monitor-only) [[ $rc == 0 && -f $dir/installed && ! -f $dir/applied ]] ;;
      no-fleet) [[ $rc == 0 && -f $dir/installed && ! -f $dir/applied ]] ;;
      rejected)
        [[ $rc == 3 ]]
        echo 'The Hub rejected this join request. To ask again, run the join command again.' >>"$dir/want" ;;
      expired|slow-download)
        [[ $rc == 4 ]]
        if [[ $mode == slow-download ]]; then [[ $polls == 0 ]]; fi
        echo 'Join code ABCD-2345 expired. Run the join command again.' >>"$dir/want" ;;
      offline)
        [[ $rc == 5 && $polls == 3 ]]
        [[ $(wc -l <"$dir/stderr") == 1 ]]
        echo 'The Hub is not answering. Trying again for up to 1 more minute.' >>"$dir/want"
        echo 'The Hub did not answer before join code ABCD-2345 expired. Run the join command again.' >>"$dir/want" ;;
      missing)
        [[ $rc == 1 && $polls == 1 ]]
        echo 'The Hub could not check this join. Run the join command again.' >>"$dir/want" ;;
      *-duration) [[ $rc != 0 && $polls == 0 && ! -f $dir/installed ]] ;;
      download-failure|checksum-failure|installer-failure|installer-status-*) [[ $rc == 1 && ! -f $dir/installed && ! -f $dir/applied ]] ;;
    esac
    if grep -Eq 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA|fixture-enrollment-secret|fixture-tailscale-secret' "$dir/output" "$dir/argv" "$dir/root/var/log/clawctl-join.log"; then echo "Credential leaked" >&2; exit 1; fi
    [[ $(grep -c '^=== starting join ===$' "$dir/root/var/log/clawctl-join.log") == 2 ]]
    [[ $(stat -c '%a' "$dir/root/var/log/clawctl-join.log") == 600 ]]
    case "$mode" in
      monitor-only|no-fleet) if grep -q 'Installing the fleet applier.' "$dir/output"; then return 1; fi ;;
      checksum-failure|*-duration|installer-status-*) ;;
      reapprove) cmp -s "$dir/want" "$dir/stdout" ;;
      download-failure)
        grep -q 'Joining failed during downloading agent bundle. Details: /var/log/clawctl-join.log' "$dir/output"
        grep -q 'Could not download the pending join bundle for linux/amd64' "$dir/output" ;;
      installer-failure)
        grep -q 'Joining failed during installing agent' "$dir/output"
        [[ $(tail -n 1 "$dir/output") == 'Joining failed during installing agent. Details: /var/log/clawctl-join.log' ]]
        grep -q 'installer diagnostic 25' "$dir/output"
        ! grep -q 'installer diagnostic 5$' "$dir/output" ;;
      *) cmp -s "$dir/want" "$dir/output" ;;
    esac
  elif [[ $expected == success ]]; then
    [[ $rc == 0 && -f "$dir/installed" ]] || return 1
    local unit=ssh.service
    if [[ $mode == dnf ]]; then unit=sshd.service; grep -q '^dnf .*procps-ng' "$dir/argv" || return 1; fi
    if [[ $mode == apt ]]; then grep -q '^apt-get .*openssh-server' "$dir/argv" || return 1; fi
    grep -Fq "systemctl enable --now $unit " "$dir/argv" || return 1
    if grep -q 'has not been validated' "$dir/output"; then return 1; fi
    if [[ $(grep -c '^systemctl enable --now ssh' "$dir/argv") != 1 ]]; then return 1; fi
    grep -q '^runuser -u operator -- ' "$dir/argv" || return 1
  else
    if grep -q '^curl ' "$dir/argv"; then echo "$mode reached the Hub" >&2; return 1; fi
    case $mode in
      already-system|already-legacy|already-start|already-applier|already-both) [[ $rc == 0 ]] || return 1 ;;
      usage|missing-value|invalid-url) [[ $rc == 2 ]] || return 1 ;;
      interrupt-INT) [[ $rc == 130 ]] || return 1 ;;
      interrupt-TERM) [[ $rc == 143 ]] || return 1 ;;
      *) [[ $rc == 1 ]] || return 1 ;;
    esac
    case $mode in
      already-system|already-legacy|already-no-unit|already-odd-id|already-stopped-legacy)
        if grep -Eq '^systemctl (reset-failed|enable|restart)|^clawctl-agent verify' "$dir/argv"; then return 1; fi ;;
      already-applier|already-both)
        [[ -f $dir/clawctl-fleet-apply.timer.active && -f $dir/clawctl-fleet-apply.path.active ]] || return 1 ;;
      already-start|already-verify-failed)
        grep -E '^(systemctl (reset-failed|enable|restart)|date |clawctl-agent verify)' "$dir/argv" | sed 's/ $//' | cmp -s - <(cat <<'ORDER'
systemctl reset-failed clawctl-agent.service
systemctl enable clawctl-agent.service
date -u +%Y-%m-%dT%H:%M:%SZ
systemctl restart clawctl-agent.service
clawctl-agent verify --hub https://hub.example.com --since 2026-01-01T00:00:00Z --timeout 2m
ORDER
        ) || return 1
        grep -q '^runuser -u operator -- .*clawctl-agent verify ' "$dir/argv" || return 1 ;;
      already-*) if grep -q '^clawctl-agent verify' "$dir/argv"; then return 1; fi ;;
      bus-failure) if grep -q '^loginctl enable-linger' "$dir/argv"; then return 1; fi ;;
    esac
    local progress=()
    case $mode in
      apt-failure|apt-incomplete|reload-failure) progress=('Installing packages: openssh-server.') ;;
      no-unit|ssh-failure|interrupt-*) progress=('Checking this machine.' 'Configuring SSH.') ;;
      installer-url|active-agent|legacy-link|unsafe-config|linger-failure|manager-failure|podman-failure|podman-error|bad-home|bad-path|already-*|bus-failure|other-hub|invalid-config)
        progress=('Checking this machine.') ;;
    esac
    [[ $(wc -l <"$dir/output") == $((${#progress[@]} + 1)) ]] || return 1
    if (( ${#progress[@]} )); then
      head -n "${#progress[@]}" "$dir/output" | cmp -s - <(printf '%s\n' "${progress[@]}") || return 1
    fi
    case $mode in
      already-*|bus-failure|linger-failure|interrupt-*|no-account) [[ $(tail -n 1 "$dir/output") == "${expected/CONFIG_PATH/${config:-}}" ]] || return 1 ;;
      *) tail -n 1 "$dir/output" | grep -Fiq "$expected" || return 1 ;;
    esac
    if [[ $mode != usage && $mode != missing-value ]]; then
      [[ $(stat -c '%a' "$dir/root/var/log/clawctl-join.log") == 600 ]] || return 1
    fi
  fi
  [[ -z $(find "$dir/tmp" -mindepth 1 -print -quit) ]]
)
failed=0
while read -r mode expected; do
  if ! trial "$mode" "$expected"; then echo "FAIL join preflight $mode"; failed=1; fi
done <<'CASES'
debian success
apt success
dnf success
apt-failure openssh-server
apt-incomplete openssh-server
reload-failure daemon-reload
usage Usage:
missing-value Usage:
invalid-url public HTTPS Hub URL
installer-url DNS hostname
interrupt-INT Join interrupted. Run the join command again.
interrupt-TERM Join interrupted. Run the join command again.
bad-user non-root agent account
no-account Account absent-agent does not exist on this host. Create it, or run the command again with --user and an existing account.
active-agent agent is running
legacy-link legacy agent unit
unsafe-config ownership
no-systemd systemd
missing-systemctl systemd
missing-busctl systemd
missing-loginctl systemd
missing-systemd-run systemd
missing-runuser util-linux
missing-getent libc-bin
missing-shred coreutils
missing-python3 python3
missing-curl curl
missing-sshd openssh-server
missing-usermod passwd
missing-flock util-linux
missing-ps procps
missing-xargs findutils
missing-awk mawk
missing-hostname hostname
missing-find findutils
missing-grep grep
missing-sed sed
no-bus dbus-user-session
no-pam libpam-systemd
missing-newuidmap uidmap
missing-newgidmap uidmap
missing-podman podman
no-unit openssh-server
ssh-failure openssh-server
bus-failure The system bus is not answering. Check: systemctl status dbus.socket systemd-logind.service
linger-failure Check systemd-logind and enable linger for operator.
manager-failure systemd
podman-failure podman
podman-error podman
bad-hostname hostname
bad-home home
bad-path home
already-system Already joined to https://hub.example.com. Check https://hub.example.com/readiness
already-legacy Already joined to https://hub.example.com. Check https://hub.example.com/readiness
already-start Already joined to https://hub.example.com. The agent service was started. Check https://hub.example.com/readiness
already-applier Already joined to https://hub.example.com. The fleet applier was started. Check https://hub.example.com/readiness
already-both Already joined to https://hub.example.com. The agent service was started. The fleet applier was started. Check https://hub.example.com/readiness
already-applier-failed clawctl-fleet-apply.path did not start. Check: systemctl status clawctl-fleet-apply.path
already-applier-inactive clawctl-fleet-apply.timer did not start. Check: systemctl status clawctl-fleet-apply.timer
already-enable-failed The agent service did not reach the Hub. Check: systemctl status clawctl-agent.service
already-restart-failed The agent service did not reach the Hub. Check: systemctl status clawctl-agent.service
already-inactive The agent service did not reach the Hub. Check: systemctl status clawctl-agent.service
already-verify-failed The agent service did not reach the Hub. Check: systemctl status clawctl-agent.service
already-no-unit Already enrolled to https://hub.example.com without an agent service. Retire device sample-host-1 in that Hub, remove CONFIG_PATH, and run the join command again.
already-stopped-legacy Already enrolled to https://hub.example.com without an agent service. Retire device sample-host-1 in that Hub, remove CONFIG_PATH, and run the join command again.
already-odd-id Already enrolled to https://hub.example.com without an agent service. Retire the device in that Hub, remove CONFIG_PATH, and run the join command again.
other-hub different Hub
invalid-config config
CASES
(( failed == 0 )) || exit 1
printf 'join preflight: Debian without sudo, SSH units, packages, account, runtime and repeat join passed\n'
for mode in start-transport start-address start-full start-seconds start-minutes start-one start-missing start-invalid start-other start-status start-malformed approved monitor-only no-tailscale no-fleet transport unavailable limited offline slow-download missing reapprove rejected expired bad-duration zero-duration long-duration download-failure checksum-failure installer-failure applier-failure installer-status-3 installer-status-4 installer-status-5; do
  trial "$mode" flow
done
printf 'join script: approval, optional installer, private files, argv/output secrecy, rejection, expiry and failure cleanup passed\n'

python3 - "$ROOT" <<'PY'
import pathlib, sys
root = pathlib.Path(sys.argv[1])
s = (root/'ops/join/join.ps1').read_text()
for text in ("[switch]$JobsEnabled", "$jobs = 'false'", "--jobs-enabled $Jobs", "--token-file $TokenFile", 'WindowsBuiltInRole]::Administrator', 'Join code:', '/machines/join', 'expires_at', 'poll_seconds', 'Get-FileHash', 'SHA256', 'Unsafe agent archive member.', 'Set-JoinPrivate $work $true', 'Remove-Item -LiteralPath $work'):
    assert text in s, text
assert s.index('Get-FileHash') < s.index('Expand-JoinBundle $archive')
assert s.index('Invoke-RestMethod @proxyOptions') < s.index('[Diagnostics.Stopwatch]::StartNew()') < s.index('bundle/windows-$arch') < s.index('$outcome = Wait-JoinApproval')
assert '$Hub/v1/join/poll' in s[s.index('function Wait-JoinApproval'):s.index('$work = $null')]
for step in ('Checking this machine.', 'Starting the join.', 'Downloading the agent.', 'Waiting for approval.', 'Checking the approved agent.', 'Installing the agent.'):
    assert s.count("Write-JoinProgress '" + step + "'") == 1, step
assert '[Console]::Error.WriteLine($message)' not in s and 'throw $message' in s
assert '*> $null' not in s, 'installer diagnostics must not be discarded'
for text in ('function Protect-JoinInstallerOutput', 'function Invoke-JoinInstaller',
             '$Text.Replace($secret,', '(?:token|secret)', r'\bbearer',
             '*>&1', '$LASTEXITCODE -ne 0',
             '$line = Protect-JoinInstallerOutput ([string]$_) $Secrets',
             'Add-Content -LiteralPath $LogFile -Value $line',
             'Last redacted output lines:', '$tail.Count -gt 10',
             '@($approved.enroll_token, $started.device_secret)',
             "Invoke-JoinInstaller (Join-Path $stage 'install-agent-windows.ps1')"):
    assert text in s, text
capture = s[s.index('function Invoke-JoinInstaller'):s.index('function Read-JoinBlock')]
assert capture.index('Protect-JoinInstallerOutput ([string]$_)') < capture.index('Add-Content')
assert 'Write-Host' not in capture and '[Console]' not in capture.split('$engine =', 1)[1]
assert "[string]$Proxy = ''" in s
assert '--jobs-enabled $Jobs @proxyArgs' in s
assert "@('--proxy', $Proxy)" in s
installer = (root / 'ops/install-agent-windows.ps1').read_text()
install = installer[installer.index("$Step = 'agent stop'"):]
assert install.index('Set-AgentConfig $ConfigFile $JobsEnabled $Proxy') < install.index('Start-ScheduledTask -TaskName $TaskName')
assert '-NotePropertyName proxy_url -NotePropertyValue $Proxy' in installer
assert '$env:HTTP_PROXY = $Proxy' in s and '$env:HTTPS_PROXY = $Proxy' in s
assert '$proxyOptions.Proxy = $Proxy' in s
assert s.count('@proxyOptions') == 3
import xml.etree.ElementTree as ET
task = ET.fromstring((root/'ops/clawctl-agent.task.xml').read_text())
ns = {'t': 'http://schemas.microsoft.com/windows/2004/02/mit/task'}
assert task.find('t:Settings/t:Hidden', ns).text == 'true'
assert task.find('t:Actions/t:Exec/t:Command', ns).text == '@@CLAWCTL_AGENT_BIN@@'
assert task.find('t:Actions/t:Exec/t:Arguments', ns) is None
for wrapper in ('cmd.exe', 'powershell.exe', '.bat', '.cmd'):
    assert wrapper not in (root/'ops/clawctl-agent.task.xml').read_text().lower()
assert s.count("$started.device_secret) $Proxy") == 1
assert "'--proxy' {" in installer
assert '$Proxy = [string]$args[$i + 1]' in installer
stop = installer[installer.index('function Stop-ManagedAgent'):installer.index('function Restore-Agent')]
assert stop.index('Stop-ScheduledTask -InputObject $task') < stop.index('Unregister-ScheduledTask -InputObject $task')
assert install.index('\nStop-ManagedAgent\n') < install.index('Register-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -Xml $TaskXml')
assert '-Xml $TaskXml -Force -ErrorAction Stop' in installer
installer = (root/'ops/install-agent-windows.ps1').read_text()
for text in ('jobs_enabled', '--monitor-only', 'Register-ScheduledTask', 'enroll --hub $Hub --token-file $TokenFile'):
    assert text in installer, text
assert installer.index("$TaskXml = $TaskXml -replace") < installer.index('Register-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -Xml $TaskXml')
assert 'encoding="UTF-16"' in installer
assert 'Fail "Scheduled task registration failed"' in installer
print('Windows bootstrap: static encoding, redacted diagnostics, monitor-only, approval, digest, private-file and cleanup checks passed.')
PY
if command -v pwsh >/dev/null 2>&1; then
  mkdir "$TEST_DIR/powershell"
  python3 - "$TEST_DIR/powershell" <<'PY'
import io, pathlib, sys, tarfile
root = pathlib.Path(sys.argv[1])
files = ['VERSION', 'clawctl-agent.exe', 'install-agent-windows.ps1', 'clawctl-agent.task.xml']
for mode in ['valid', 'traversal', 'backslash', 'absolute', 'symlink', 'hardlink', 'duplicate', 'missing', 'truncated']:
    with tarfile.open(root/f'{mode}.tar.gz', 'w:gz', format=tarfile.USTAR_FORMAT) as t:
        for name in files[:-1] if mode == 'missing' else files:
            entry = tarfile.TarInfo(name); entry.size = 4
            t.addfile(entry, io.BytesIO(b'test'))
        if mode not in ('valid', 'missing', 'truncated'):
            names = {'traversal':'../escape', 'backslash':'..\\escape', 'absolute':'C:/escape', 'duplicate':'VERSION'}
            entry = tarfile.TarInfo(names.get(mode, 'link'))
            if mode in ('symlink', 'hardlink'):
                entry.type = tarfile.SYMTYPE if mode == 'symlink' else tarfile.LNKTYPE
                entry.linkname = '../escape'
            t.addfile(entry)
    if mode == 'truncated':
        (root/f'{mode}.tar.gz').write_bytes(b'not gzip')
PY
  pwsh -NoProfile -File "$ROOT/ops/join/test-windows.ps1" -Fixtures "$TEST_DIR/powershell"
else
  printf 'skip: pwsh is not available; PowerShell parse/extraction/redaction tests not run.\n'
fi

# The Fly and Compose images share this initializer. Optional OS pairs must
# survive image-to-volume seeding, including on a rerun of the same release.
ln -s "$(type -P true)" "$TEST_DIR/bin/chown"
export PATH="$TEST_DIR/bin:$PATH"
seed="$TEST_DIR/seed/agent-bootstrap/windows-test"
data="$TEST_DIR/hub-data"
mkdir -p "$seed"
for target in linux-amd64 linux-arm64 windows-amd64 windows-arm64; do
  printf '%s\n' "$target" >"$seed/clawctl-agent-bootstrap-$target.tar.gz"
done
printf 'fixture sums\n' >"$seed/SHA256SUMS"
CLAWCTL_VERSION=windows-test CLAWCTL_DATA="$data" CLAWCTL_SEED="$TEST_DIR/seed" sh "$ROOT/ops/docker/hub-data-init.sh" >"$TEST_DIR/seed-output"
for target in linux-amd64 linux-arm64 windows-amd64 windows-arm64; do
  cmp "$seed/clawctl-agent-bootstrap-$target.tar.gz" "$data/agent-bootstrap/windows-test/clawctl-agent-bootstrap-$target.tar.gz"
done
CLAWCTL_VERSION=windows-test CLAWCTL_DATA="$data" CLAWCTL_SEED="$TEST_DIR/seed" sh "$ROOT/ops/docker/hub-data-init.sh" >>"$TEST_DIR/seed-output"
rm "$seed/clawctl-agent-bootstrap-windows-arm64.tar.gz"
if CLAWCTL_VERSION=windows-test CLAWCTL_DATA="$data" CLAWCTL_SEED="$TEST_DIR/seed" sh "$ROOT/ops/docker/hub-data-init.sh" >"$TEST_DIR/seed-output" 2>&1; then
  echo 'Incomplete Windows seed accepted' >&2; exit 1
fi
printf 'Docker/Fly bootstrap: complete Windows pair is seeded and incomplete pairs are rejected.\n'
