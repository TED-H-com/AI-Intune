#!/usr/bin/env bash
set -Eeuo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq -o APT::Update::Error-Mode=any
apt-get install -y --no-install-recommends systemd-sysv dbus curl ca-certificates openssl \
  python3 chromium libnss3-tools nodejs npm
if command -v sudo || dpkg-query -W sudo 2>/dev/null; then exit 1; fi
for user in sample-agent lab-user; do
  useradd --create-home --shell /bin/bash "$user"
done

cd /acceptance
chown -R root:root /acceptance
install -d /opt/lab-claude
cp pin/package*.json /opt/lab-claude/
npm ci --prefix /opt/lab-claude --no-audit --no-fund

umask 077
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=Lab-CA \
  -addext 'basicConstraints=critical,CA:TRUE' -keyout ca.key -out ca.crt 2>/dev/null
openssl req -newkey rsa:2048 -nodes -subj /CN=hub.example.test -keyout server.key -out server.csr 2>/dev/null
echo 'subjectAltName=DNS:hub.example.test' >server.ext
openssl x509 -req -days 1 -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial \
  -extfile server.ext -out server.crt
install -m 644 ca.crt /usr/local/share/ca-certificates/lab.crt
update-ca-certificates
mkdir -p /root/.pki/nssdb
certutil -N -d sql:/root/.pki/nssdb --empty-password
certutil -A -d sql:/root/.pki/nssdb -n Lab-CA -t 'C,,' -i ca.crt
systemctl mask tmp.mount
exec /sbin/init
