#!/usr/bin/env bash
# Run the Hub, agent, helper and browser in one disposable systemd guest.
set -Eeuo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
if (( $# )) && [[ $# != 2 || $1 != --only || -z ${2:-} ]]; then
  echo 'Usage: ops/test-ai-policy-lab.sh [--only E1,E2,...]' >&2
  exit 2
fi
export CGO_ENABLED=0
image=debian:13@sha256:db311a288aef4e4e0a3c2c1de9a948150774c7a16ac449fc117c899faff8902c
artifact=${AI_LAB_ARTIFACT_DIR:-build/ai-policy-lab}
work=$(mktemp -d)
cid=''
cleanup() {
  local status=$?
  set +e
  if [[ -n $cid ]]; then
    mkdir -p "$artifact"
    docker cp "$cid:/acceptance/out/." "$artifact/"
    docker rm -f "$cid" >/dev/null
  fi
  rm -rf -- "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo 'Building Hub, operator, bundles and lab'
make -j2 hub operator agent-bundles VERSION=acceptance >/dev/null
guest=$work/guest
mkdir -m 700 "$guest" "$guest/state" "$guest/out" "$work/bundles"
cp build/clawctl-agent-bootstrap-linux-*.tar.gz build/clawctl-policy-helper-linux-{amd64,arm64} "$work/bundles/"
bash ops/publish-agent-bundles.sh --version acceptance --source-dir "$work/bundles" \
  --state-dir "$guest/state" >/dev/null
cp build/clawctl-hub build/clawctl-operator ops/acceptance/lab/{prepare,notify}.sh "$guest/"
go build -trimpath -o "$guest/lab" ./ops/acceptance/lab
python3 - "$guest" <<'PY'
import json, pathlib, sys

source = pathlib.Path("ops/upstream")
pin = pathlib.Path(sys.argv[1]) / "pin"
pin.mkdir()
package = json.loads((source / "package.json").read_text())
lock = json.loads((source / "package-lock.json").read_text())
name = "@anthropic-ai/claude-code"
prefix = "node_modules/" + name
deps = {name: package["dependencies"][name]}
package["dependencies"] = deps
package["allowScripts"] = {name: package["allowScripts"][name]}
entries = lock["packages"]
if entries[prefix]["version"] != deps[name]:
    sys.exit("Claude Code manifest and lock disagree")
entries[""]["dependencies"] = deps
lock["packages"] = {k: v for k, v in entries.items()
                    if k in ("", prefix) or k.startswith(prefix + "-")}
for key, entry in lock["packages"].items():
    if key and (not entry["resolved"].startswith("https://registry.npmjs.org/") or not entry["integrity"]):
        sys.exit("Expected an integrity-pinned npm registry tarball")
for path, data in [("package.json", package), ("package-lock.json", lock)]:
    (pin / path).write_text(json.dumps(data) + "\n")
PY

echo 'Preparing Debian and starting systemd'
cid=$(docker create --name "clawctl-ai-lab-${work##*.}" --privileged --cgroupns=private \
  --env container=docker --hostname sample-host-1 --add-host hub.example.test:127.0.0.1 \
  "$image" bash /acceptance/prepare.sh)
docker cp "$guest" "$cid:/acceptance"
docker start "$cid" >/dev/null
deadline=$((SECONDS + 150))
until docker exec "$cid" bash -c '[[ $(</proc/1/comm) == systemd ]] && systemctl is-active --quiet multi-user.target' 2>/dev/null; do
  if (( SECONDS >= deadline )) || [[ $(docker inspect -f '{{.State.Running}}' "$cid") != true ]]; then
    echo 'Guest did not reach multi-user.target' >&2
    docker logs "$cid" 2>&1 | tail -n 15 >&2
    exit 1
  fi
  sleep 1
done
echo 'systemd is PID 1'
timeout 6000 docker exec -w /acceptance "$cid" ./lab "$@"
