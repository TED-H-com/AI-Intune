#!/usr/bin/env bash
# Public bootstrap. No credentials are embedded in this file.
set +x
set -Eeuo pipefail
umask 077
hub='@@CLAWCTL_PUBLIC_URL@@'
agent_user=${SUDO_USER:-}
root_prefix=''
log_file=''
trap 'exit 1' ERR
interrupted() {
  echo 'Join interrupted. Run the join command again.' >&2
  exit "$1"
}
trap 'interrupted 130' INT
trap 'interrupted 143' TERM
usage() {
  echo 'Usage: join.sh [--hub https://hub.example.com] [--user NAME]' >&2
  exit 2
}
while (($#)); do
  [[ -n ${2:-} && $2 != --* ]] || usage
  case "$1" in
    --hub) hub=$2; shift 2 ;;
    --user) agent_user=$2; shift 2 ;;
    --root-prefix) root_prefix=$2; shift 2 ;;
    *) usage ;;
  esac
done
fail() {
  if [[ -n $log_file ]]; then printf '%s\n' "$1" >>"$log_file"; fi
  echo "$1" >&2
  exit 1
}
[[ $(id -u) == 0 ]] || fail 'Run with sudo or as root with --user NAME.'
log_path=/var/log/clawctl-join.log
log_target=$root_prefix$log_path
mkdir -p -- "${log_target%/*}"
[[ ! -L $log_target && ( ! -e $log_target || -f $log_target ) ]] || fail 'Use a regular file for the join log.'
log_file=$log_target
: >>"$log_file"
chown 0:0 "$log_file"
chmod 0600 "$log_file"
printf '\n=== checking packages ===\n' >>"$log_file"
[[ $(uname -s) == Linux ]] || fail 'Joining requires Linux.'
[[ -n $agent_user && $agent_user != root && $agent_user =~ ^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}\$?$ ]] || fail 'Choose a non-root agent account with --user NAME.'
agent_uid=$(id -u -- "$agent_user" 2>/dev/null) || fail "Account $agent_user does not exist on this host. Create it, or run the command again with --user and an existing account."
[[ $agent_uid =~ ^[1-9][0-9]*$ ]] || fail 'The agent account must not be root.'
if [[ -z $root_prefix ]]; then PATH=$PATH:/usr/sbin:/sbin; fi
[[ -d $root_prefix/run/systemd/system ]] || fail 'Install systemd and boot with systemd as PID 1.'
case $(uname -m) in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) fail 'Supported architectures are amd64 and arm64.' ;; esac
ID=unknown VERSION_ID=unknown
if [[ -f $root_prefix/etc/os-release ]]; then
  # shellcheck disable=SC1091
  . "$root_prefix/etc/os-release"
fi
case "$ID:$VERSION_ID" in debian:13|ubuntu:22.04|ubuntu:24.04|ubuntu:26.04|ol:9|ol:9.*) ;; *) echo 'Warning: this distribution has not been validated for joining.' >&2 ;; esac

# Resolve package names once, install in one transaction and check the tools
# again. Package commands must never consume the rest of a piped join script.
manager=''
if command -v apt-get >/dev/null; then manager=apt-get
elif command -v dnf >/dev/null; then manager=dnf
fi
declare -A missing=()
need() {
  local package=$2
  if [[ $manager == dnf || $ID == ol ]]; then package=${3:-$2}; fi
  if [[ $1 == /* ]]; then
    [[ -e $root_prefix$1 ]] || missing[$package]=1
  elif ! command -v "$1" >/dev/null; then
    missing[$package]=1
  fi
}
prerequisites() {
  local cmd
  missing=()
  for cmd in systemctl loginctl systemd-run busctl; do need "$cmd" systemd; done
  need /usr/lib/systemd/user/dbus.socket dbus-user-session dbus-broker
  if [[ ! -f $root_prefix/usr/lib/pam.d/systemd-user ]]; then
    need /etc/pam.d/systemd-user libpam-systemd systemd-pam
  fi
  need curl curl
  need python3 python3
  need hostname hostname
  need sshd openssh-server
  for cmd in shred stat install readlink cut tr tee head; do need "$cmd" coreutils; done
  need find findutils
  need xargs findutils
  need ps procps procps-ng
  need awk mawk gawk
  need grep grep
  need sed sed
  need getent libc-bin glibc-common
  need runuser util-linux
  need flock util-linux util-linux-core
  need usermod passwd shadow-utils
  need newuidmap uidmap shadow-utils
  need newgidmap uidmap shadow-utils
  need podman podman
}
install_missing() (
  umask 022
  case $manager in
    apt-get)
      export DEBIAN_FRONTEND=noninteractive
      apt-get update && apt-get install -y "$@" ;;
    dnf) dnf install -y "$@" ;;
    *) exit 1 ;;
  esac
)
prerequisites
if (( ${#missing[@]} )); then
  packages=("${!missing[@]}")
  if [[ -v missing[podman] ]]; then packages+=(slirp4netns fuse-overlayfs); fi
  if [[ -n $manager ]]; then printf 'Installing packages: %s.\n' "${packages[*]}"; fi
  install_missing "${packages[@]}" </dev/null >/dev/null 2>&1 || fail "Install ${packages[*]} and run the join command again."
  prerequisites
  if (( ${#missing[@]} )); then fail "Install ${!missing[*]} and run the join command again."; fi
  systemctl daemon-reload >/dev/null 2>&1 || fail 'Check systemd and run systemctl daemon-reload.'
fi
device_host=$(hostname) || fail 'Install hostname and set a valid hostname.'
[[ $device_host =~ ^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$ ]] || fail 'Set a valid hostname before joining.'
python3 -I - "$hub" <<'PY' || exit 2
import sys, urllib.parse
u=urllib.parse.urlsplit(sys.argv[1])
if u.scheme!='https' or not u.hostname or u.username or u.password or u.query or u.fragment or u.path not in ('','/') or any(c.isspace() for c in sys.argv[1]):
    sys.exit('Provide a public HTTPS Hub URL with --hub.')
PY
hub=${hub%/}
work=$(mktemp -d)
chmod 0700 "$work"
cleanup() {
  find "$work" -type f -exec shred -u -- {} + 2>/dev/null || true
  rm -rf -- "$work"
}
trap cleanup EXIT
step='checking prerequisites'
step_line=1
begin_step() {
  step=$1
  if [[ -n ${2:-} ]]; then printf '%s\n' "$2"; fi
  printf '\n=== %s ===\n' "$step" >>"$log_file"
  step_line=$(wc -l <"$log_file")
  step_line=$((step_line + 1))
}
join_failed() {
  trap - ERR
  tail -n +"$step_line" "$log_file" | tail -n 20 >&2 || true
  printf 'Joining failed during %s. Details: %s\n' "$step" "$log_path" >&2
  exit 1
}
trap 'join_failed' ERR
# Redact downstream output before it reaches the persistent log or terminal.
# Credentials stay in private files and are never passed to the filter on argv.
logged() {
  "$@" 2>&1 | python3 -I -c '
import json,pathlib,sys
p=pathlib.Path(sys.argv[1])
secrets=[]
for name in ("token", "ts-key"):
    f=p/name
    if f.exists(): secrets.append(f.read_text())
for name in ("poll.json", "response.json"):
    try:
        d=json.loads((p/name).read_text())
        secrets.extend(d.get(k, "") for k in ("device_secret", "enroll_token"))
        secrets.append((d.get("tailscale") or {}).get("auth_key", ""))
    except (OSError, ValueError): pass
for line in sys.stdin:
    for secret in secrets:
        if secret: line=line.replace(secret, "[REDACTED]")
    sys.stdout.write(line)
' "$work" >>"$log_file"
}
begin_step 'checking agent prerequisites' 'Checking this machine.'
# The Hub embeds the installer so preflight runs before any request. A checkout
# uses the adjacent source. Only the approved, verified bundle may enroll.
cat >"$work/install-agent.sh" <<'CLAWCTL_INSTALLER'
@@CLAWCTL_INSTALL_AGENT@@
CLAWCTL_INSTALLER
if [[ $(head -n 1 "$work/install-agent.sh") == @@* ]]; then
  cp -- "$(dirname -- "${BASH_SOURCE[0]}")/../install-agent.sh" "$work/install-agent.sh"
fi
if ! logged bash "$work/install-agent.sh" --prepare-join --user "$agent_user" --hub "$hub" </dev/null; then
  tail -n 1 "$log_file" >&2
  exit 1
fi
if [[ -f $work/already-joined ]]; then
  action=''
  if [[ -f $work/agent-started ]]; then action=' The agent service was started.'; fi
  if [[ -f $work/applier-started ]]; then action+=' The fleet applier was started.'; fi
  printf 'Already joined to %s.%s Check %s/readiness\n' "$hub" "$action" "$hub"
  exit 0
fi
begin_step 'configuring SSH' 'Configuring SSH.'
# systemd resolves aliases to the canonical fragment. Only enable its actual
# filename, never a symlink such as Debian's sshd.service.
ssh_service=''
for unit in ssh.service sshd.service; do
  fragment=$(systemctl show "$unit" --property=FragmentPath --value 2>/dev/null) || continue
  if [[ ${fragment##*/} == "$unit" && -f $fragment && ! -L $fragment ]]; then
    ssh_service=$unit
    break
  fi
done
[[ -n $ssh_service ]] || fail 'Install openssh-server and reload systemd.'
logged systemctl enable --now "$ssh_service" || fail 'Check openssh-server and start the SSH service.'
begin_step 'starting join' 'Starting the join.'
# All credential-bearing requests use files, never argv or environment values.
python3 -I - "$device_host" "$arch" "$agent_user" >"$work/start.json" <<'PY'
import json,sys
json.dump(dict(hostname=sys.argv[1],os='linux',arch=sys.argv[2],user=sys.argv[3]),sys.stdout)
PY
wait_outcome() {
  printf '%s\n' "$1" >>"$log_file"
  printf '%s\n' "$1" >&2
  exit "$2"
}
request() {
  curl --silent --show-error --connect-timeout 10 --max-time "${3:-30}" --proto '=https' \
    -H 'Content-Type: application/json' --data-binary "@$work/$1" \
    -D "$work/response-headers" -o "$work/response.json" -w '%{http_code}' "$hub/v1/join/$2" 2>>"$log_file"
}
status=$(request start.json start) || wait_outcome "The Hub at $hub did not answer. No join code was received. Check that this machine can reach $hub, then run the join command again." 1
received=$SECONDS
if [[ $status != 200 ]]; then
  message=$(python3 -I - "$work" "$status" "$hub" <<'PY'
import json, pathlib, sys
work, status, hub = pathlib.Path(sys.argv[1]), sys.argv[2], sys.argv[3]
code = None
try:
    if status == "429":
        code = json.loads((work / "response.json").read_bytes()).get("error")
except (AttributeError, OSError, ValueError):
    pass
seconds = 60
try:
    values = []
    for line in (work / "response-headers").read_bytes().splitlines():
        if line.startswith(b"HTTP/"):
            values.clear()
        elif line.lower().startswith(b"retry-after:"):
            values.append(line.split(b":", 1)[1].strip())
    if len(values) == 1 and values[0].isdigit() and 0 < int(values[0]) <= 2147483647:
        seconds = int(values[0])
except (OSError, ValueError):
    pass
wait = f"{seconds} second" + ("s" if seconds != 1 else "") if seconds < 120 else f"{(seconds+59)//60} minutes"
if code == "Too Many Requests":
    print(f"The Hub is receiving too many join requests from this address. No join code was created. Run the join command again in {wait}.")
elif code == "JOIN_QUEUE_FULL":
    print(f"The Hub's join queue is full. No join code was created. Approve or reject waiting requests at {hub}/machines/join, or run the join command again in {wait}.")
else:
    print("The Hub did not start this join. No join code was created. Run the join command again.")
PY
  )
  wait_outcome "$message" 1
fi
logged python3 -I - "$work" <<'PY'
import json,pathlib,re,sys
p=pathlib.Path(sys.argv[1]); d=json.loads((p/'response.json').read_text())
assert re.fullmatch('[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}', d['join_code'])
assert re.fullmatch('[A-Za-z0-9_-]{43}',d['device_secret'])
assert isinstance(d['poll_seconds'],int) and 1<=d['poll_seconds']<=60
if type(d.get('expires_in')) is not int or not 1<=d['expires_in']<=900:
    sys.exit('Invalid join expiry.')
(p/'expires-in').write_text(str(d['expires_in']))
(p/'poll.json').write_text(json.dumps(dict(device_secret=d['device_secret'])))
(p/'headers').write_text('Authorization: Bearer '+d['device_secret']+'\n')
(p/'code').write_text(d['join_code']); (p/'interval').write_text(str(d['poll_seconds']))
PY
deadline=$((received + $(<"$work/expires-in")))
code=$(<"$work/code")
printf 'Join code: %s\nOpen %s/machines/join and approve this code.\n' "$code" "$hub"
begin_step 'downloading agent bundle' 'Downloading the agent.'
# Fetch while pending: redemption ends the device secret's download authority.
# The approved payload supplies the authoritative SHA-256 before extraction.
logged curl --silent --show-error --fail --connect-timeout 10 --max-time 120 --proto '=https' \
  -H "@$work/headers" "$hub/v1/join/bundle/$arch" -o "$work/bundle.tar.gz" || {
  echo "Could not download the pending join bundle for linux/$arch. Check that the Hub publishes this architecture's bundle." >>"$log_file"
  false
}
begin_step 'waiting for approval' 'Waiting for approval.'
interval=$(<"$work/interval")
approval_notice=0
offline=0
status=''
expired="Join code $code expired. Run the join command again."
while (( (remaining = deadline - SECONDS) > 0 )); do
  # Test the assignment here so curl errors never enter the ERR trap.
  status=$(request poll.json poll "$((remaining < 30 ? remaining : 30))") || status=000
  case "$status" in
    200|202|410)
      if ((offline)); then echo 'The Hub answered. Waiting for approval.'; offline=0; fi ;;
    *)
      printf '%(%Y-%m-%d %H:%M:%S)T Poll failed: %s\n' -1 "$status" >>"$log_file"
      case "$status" in
        000|''|429|5??)
          remaining=$((deadline - SECONDS))
          if (( !offline && remaining > 0 )); then
            minutes=$(((remaining + 59) / 60))
            unit=minutes
            if ((minutes == 1)); then unit=minute; fi
            printf 'The Hub is not answering. Trying again for up to %d more %s.\n' "$minutes" "$unit"
          fi
          offline=1 ;;
        *) wait_outcome 'The Hub could not check this join. Run the join command again.' 1 ;;
      esac ;;
  esac
  case "$status" in
    200) break ;;
    410)
      state=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1])).get("state","expired"))' "$work/response.json" 2>>"$log_file") || state=expired
      case "$state" in
        rejected) wait_outcome 'The Hub rejected this join request. To ask again, run the join command again.' 3 ;;
        approval_expired)
          if (( !approval_notice )); then
            echo 'Approval expired. Ask the administrator to approve this code again.' >&2
            approval_notice=1
          fi ;;
        *) wait_outcome "$expired" 4 ;;
      esac ;;
  esac
  remaining=$((deadline - SECONDS))
  if ((remaining > 0)); then sleep "$((remaining < interval ? remaining : interval))"; fi
done
if ((offline)); then wait_outcome "The Hub did not answer before join code $code expired. Run the join command again." 5; fi
[[ $status == 200 ]] || wait_outcome "$expired" 4
begin_step 'verifying approved bundle' 'Checking the approved agent.'
logged python3 -I - "$work" "$hub" <<'PY'
import hashlib,json,pathlib,re,sys
p=pathlib.Path(sys.argv[1]); d=json.loads((p/'response.json').read_text())
assert d['hub_url']==sys.argv[2] and d['state']=='approved'
assert re.fullmatch('[a-f0-9]{64}',d['bundle']['sha256'])
assert hashlib.sha256((p/'bundle.tar.gz').read_bytes()).hexdigest()==d['bundle']['sha256'], 'Agent bundle checksum does not match'
for name,value in [('token',d['enroll_token']),('name',d['display_name'])]:
    assert isinstance(value,str) and value and len(value)<=4096 and '\n' not in value
    (p/name).write_text(value)
assert type(d.get('monitor_only',False)) is bool
(p/'monitor-only').write_text('true' if d.get('monitor_only',False) else 'false')
if d.get('tailscale'):
    t=d['tailscale']; assert all(re.fullmatch('tag:[a-z0-9-]{1,63}',x) for x in t['tags'])
    assert re.fullmatch('[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}',t['hostname'])
    assert isinstance(t['auth_key'],str) and 0<len(t['auth_key'])<=4096
    (p/'ts-key').write_text(t['auth_key']);(p/'ts-tags').write_text(','.join(t['tags']));(p/'ts-host').write_text(t['hostname'])
PY
if [[ -f $work/ts-key ]]; then
  begin_step 'configuring Tailscale' 'Configuring Tailscale.'
  if ! command -v tailscale >/dev/null; then
    logged curl -fsSL --proto '=https' https://tailscale.com/install.sh -o "$work/tailscale-install.sh"
    logged bash "$work/tailscale-install.sh"
  fi
  logged systemctl enable --now tailscaled.service
  logged tailscale up --auth-key="file:$work/ts-key" --hostname="$(<"$work/ts-host")" \
    --advertise-tags="$(<"$work/ts-tags")" --ssh=false --timeout=60s
  shred -u -- "$work/ts-key"
fi
begin_step 'extracting agent bundle'
mkdir "$work/bundle"
# Reject traversal and links before extracting an approved archive as root.
logged python3 -I - "$work/bundle.tar.gz" "$work/bundle" <<'PY'
import pathlib,sys,tarfile
with tarfile.open(sys.argv[1]) as t:
    for m in t.getmembers():
        p=pathlib.PurePosixPath(m.name)
        assert not p.is_absolute() and '..' not in p.parts and (m.isfile() or m.isdir())
    # Members were validated above; works on Python 3.9 (Oracle Linux 9).
    t.extractall(sys.argv[2])
PY
# Keep the bootstrap and secrets root-owned; the installer drops privilege for
# account files and enrollment while performing system setup as root.
begin_step 'installing agent' 'Installing the agent.'
logged bash "$work/bundle/install-agent.sh" --user "$agent_user" --hub "$hub" \
  --token-file "$work/token" --no-tailscale
if [[ $(<"$work/monitor-only") != true && -f $work/bundle/fleet-apply/install.sh ]]; then
  begin_step 'installing fleet applier' 'Installing the fleet applier.'
  logged bash "$work/bundle/fleet-apply/install.sh" --agent-user "$agent_user" ||
    wait_outcome "Joined as $(<"$work/name"). The fleet applier did not start, so approved changes are not applied on this machine. Check: systemctl status clawctl-fleet-apply.path clawctl-fleet-apply.timer, then run the join command again." 1
fi
printf 'Joined as %s. Progress is on %s/readiness\n' "$(<"$work/name")" "$hub"
