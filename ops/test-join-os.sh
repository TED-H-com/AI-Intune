#!/usr/bin/env bash
# Run one Linux join in a disposable systemd guest. No host ports or mounts.
set -Eeuo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
case ${1:-} in
  debian:13)       IMAGE=debian:13@sha256:db311a288aef4e4e0a3c2c1de9a948150774c7a16ac449fc117c899faff8902c ;;
  ubuntu:24.04)    IMAGE=ubuntu:24.04@sha256:fe81560990fae86dc4743202b2cb4d3df98d0bcf949173cecef15ce1127ef852 ;;
  oraclelinux:9)   IMAGE=oraclelinux:9@sha256:fe6f2a591face1a085f6523975410619b81252043e4c8310e76d69335b33ff1a ;;
  *) echo 'Usage: ops/test-join-os.sh debian:13|ubuntu:24.04|oraclelinux:9' >&2; exit 2 ;;
esac
export CGO_ENABLED=0
work=$(mktemp -d)
target=${1%:*}
artifact=${JOIN_ARTIFACT_DIR:-build/join-$target}/clawctl-join.log
cid=''
cleanup() {
  local status=$?
  set +e
  if [[ -n $cid ]]; then
    if (( status != 0 )); then
      mkdir -p "${artifact%/*}"
      if docker cp "$cid:/var/log/clawctl-join.log" "$artifact" 2>/dev/null; then
        echo "Device log saved to $artifact" >&2
      fi
    fi
    docker rm -fv "$cid" >/dev/null || status=1
  fi
  rm -rf -- "$work" || status=1
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo "[$1] Building Hub, agent bundles and join acceptance driver"
make -j2 hub agent-bundles VERSION=acceptance >/dev/null
mkdir -m 700 "$work/guest" "$work/guest/state" "$work/bundles"
cp build/clawctl-agent-bootstrap-linux-*.tar.gz "$work/bundles/"
bash ops/publish-agent-bundles.sh --version acceptance --source-dir "$work/bundles" \
  --state-dir "$work/guest/state" >/dev/null
cp build/clawctl-hub "$work/guest/"
go build -trimpath -o "$work/guest/accept" ./ops/acceptance/join

echo "[$1] Preparing the OS and starting systemd"
# systemd needs a writable cgroup hierarchy for user managers and mount
# namespaces for the agent sandbox. Keep Docker's cgroup namespace private.
cid=$(docker create --name "clawctl-join-test-$target-${work##*.}" --privileged --cgroupns=private \
  --env container=docker --hostname sample-host-1 --add-host hub.example.test:127.0.0.1 \
  "$IMAGE" bash /prepare.sh "$target")
docker cp ops/acceptance/join/prepare.sh "$cid:/prepare.sh"
docker cp "$work/guest" "$cid:/acceptance"
docker start "$cid" >/dev/null
deadline=$((SECONDS + 150))
until docker exec "$cid" bash -c '[[ $(</proc/1/comm) == systemd ]] && systemctl is-active --quiet multi-user.target' 2>/dev/null; do
  if (( SECONDS >= deadline )) || [[ $(docker inspect -f '{{.State.Running}}' "$cid") != true ]]; then
    echo "[$1] OS preparation or systemd startup failed" >&2
    docker logs "$cid" 2>&1 | tail -n 12 >&2
    exit 1
  fi
  sleep 1
done
echo "[$1] systemd is PID 1"
timeout 420 docker exec -w /acceptance "$cid" ./accept "$target"
