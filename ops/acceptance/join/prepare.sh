#!/usr/bin/env bash
# PID 1 until exec. Install only the boot and console command prerequisites.
set -Eeuo pipefail
if [[ $1 != oraclelinux ]]; then
  export DEBIAN_FRONTEND=noninteractive
  packages=(systemd-sysv dbus curl ca-certificates openssl)
  if [[ $1 == ubuntu ]]; then packages+=(sudo); fi
  apt-get update -qq -o APT::Update::Error-Mode=any
  apt-get install -y --no-install-recommends "${packages[@]}"
else
  # The Oracle container layer loses the RPM file capabilities required by
  # newuidmap and newgidmap. Restore the distribution defaults before boot.
  rpm --setcaps shadow-utils
fi
useradd --create-home --shell /bin/bash sample-agent
case $1 in
  ubuntu)
    echo 'sample-agent ALL=(ALL) NOPASSWD: ALL' >/etc/sudoers.d/sample-agent
    chmod 0440 /etc/sudoers.d/sample-agent ;;
  debian)
    if command -v sudo || dpkg-query -W sudo 2>/dev/null; then exit 1; fi ;;
esac

cd /acceptance
chown -R root:root /acceptance
umask 077
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=Join-Test-CA \
  -addext 'basicConstraints=critical,CA:TRUE' -keyout ca.key -out ca.crt 2>/dev/null
openssl req -newkey rsa:2048 -nodes -subj /CN=hub.example.test -keyout server.key -out server.csr 2>/dev/null
echo 'subjectAltName=DNS:hub.example.test' >server.ext
openssl x509 -req -days 1 -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial \
  -extfile server.ext -out server.crt
if [[ $1 == oraclelinux ]]; then
  install -m 644 ca.crt /etc/pki/ca-trust/source/anchors/join.crt
  update-ca-trust
else
  install -m 644 ca.crt /usr/local/share/ca-certificates/join.crt
  update-ca-certificates
fi
# Keep script scratch and the Hub ledger on the container's disk.
systemctl mask tmp.mount
exec /sbin/init
