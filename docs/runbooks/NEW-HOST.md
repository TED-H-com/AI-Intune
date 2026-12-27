# New Linux host

## Fastest path: join command

Use Debian 13, Ubuntu 22.04, 24.04 or 26.04, or Oracle Linux 9 on amd64 or arm64.
Start with systemd as PID 1, Bash, curl, CA certificates and access to the HTTPS
Hub. The agent runs under an existing non-root account with a writable home.

Check `/machines/join` before starting. When all 20 slots are taken, the page
hides both commands. The page and `clawctl-hub joins` show the earliest expiry
in UTC. Approve or reject a waiting device or wait for expiry. Start the
installer once a slot is free.

From that account with sudo access, run

```sh
curl -fsSL https://hub.example.com/join.sh | sudo bash
```

From a root shell, replace `sample-agent` with the account name. Root needs no sudo package.

```sh
curl -fsSL https://hub.example.com/join.sh | bash -s -- --user sample-agent
```

Before requesting a code, join uses apt or dnf for missing tools, including
Python 3, OpenSSH server, util-linux (`runuser`), systemd-logind, the user D-Bus
session, Podman and the UID/GID mapping tools. It prepares account directories,
allocates subordinate IDs, enables linger, checks rootless Podman and starts
the host's SSH service. These changes persist after rejection or expiry.
If a check fails, install the named package or correct the service and retry.
If the system bus does not answer, check `systemctl status dbus.socket systemd-logind.service`.
See `/var/log/clawctl-join.log` for details.

If the Hub does not answer the start request, the command reports
`No join code was received.` and exits with status 1. Check that the machine
can reach the displayed Hub URL, then run the join command again.

Once the command prints a join code, keep it running.
Open `/machines/join` with a fresh administrator MFA session. Match the code, check that the installer
is waiting and choose a name. Check the live UTF-8 byte count. Shorten the name to 256 bytes or fewer before clicking **Approve**. The command verifies the agent bundle,
optionally connects Tailscale with a Hub-issued key and enrolls the agent.

Requests last 15 minutes, including the bundle download. While waiting for
approval, the installer retries unanswered polls every five seconds until expiry.
It announces the outage and recovery once each. Rejection exits with status 3, ordinary
expiry with 4 and an unanswered final check at expiry with 5. Other poll failures exit with 1. Run the command
again for a new code after any of these outcomes.

The Hub allows approval only within 30 seconds of installer contact. Check
the page or `clawctl-hub joins` for the last installer contact and approval state.
After a Hub restart, reload the page in a few seconds. If the installer still
has not asked, run the command again and approve the new code. **Reject**
works without a display name or mode. Choose **Monitor only** or **Managed**
for each approval. **Approve all** applies one mode to all selected devices
and includes only requests that
still need approval and have recent contact.

If an approval expires before collection, approve again while the code is valid
and the last installer contact is within 30 seconds. Each approval creates a new registration.
The earlier registration stays on the roster until you retire it.

Temporary credential files are private and shredded on exit. For managed joins,
the installer runs the bundled `fleet-apply/install.sh` when present.
If you see `Joined as <name>. The fleet applier did not start`, the agent is
enrolled but approved changes are not applied on this machine. The command
exits with status 1. Run `systemctl status clawctl-fleet-apply.path clawctl-fleet-apply.timer`,
correct the problem, then run the join command again.

A repeat for the same account and Hub requests no code. Join leaves an active
system or legacy user service running. It restarts an inactive system service
and verifies a fresh check-in. Without a system unit or active user service,
retire the device in the Hub, remove the indicated configuration file, then
run the command again. Use [Move agents](../MOVE-AGENTS.md) to change Hubs.

If `/etc/systemd/system/clawctl-fleet-apply.path` exists, repeat join also checks
the applier timer and path. It starts any inactive unit and adds
`The fleet applier was started.` to the `Already joined` line on recovery.
If a unit stays inactive, the command exits with status 1 and prints
`<unit> did not start. Check: systemctl status <unit>`. Run the indicated
command, correct the problem and retry.

Check `/readiness` after joining, or
run `clawctl-hub machine readiness --machine <id>`.

## Manual bootstrap

Use Ubuntu 22.04, 24.04, or 26.04, or Oracle Linux 9. Use amd64 or arm64.
Create the VM with a non-root account named `ops`, an SSH key, and sudo access.
Keep enough free disk for the agent, its jobs, and a 500 MB journal.
Clone this repository on the host. The scripts require Bash, Python 3, curl,
systemd, and the usual Linux account and file tools.

## Preview and prepare

Run as `ops` from the checkout:

```bash
bash ops/fleet/bootstrap/bootstrap-host.sh --hub https://hub.example.com --hostname host-a
bash ops/fleet/net/proxy-check.sh --hub https://hub.example.com
bash ops/fleet/net/ntp-check.sh
```

Preflight reads the OS, architecture, user, sudo readiness, disk, clock, DNS,
and Hub health directly and through `/etc/environment`'s proxy. It writes no
state or config. Fix failed checks before enrollment. See
[Corporate network](CORPORATE-NETWORK.md).

For optional Tailscale enrollment, put a short-lived auth key in a root-owned
file outside the checkout, mode 0600. Never put its value in a command.
Add `--tailscale-auth-key-file /root/tailscale-key --hostname host-a`.
Bootstrap installs Tailscale with its official installer when it is missing,
sets `--ssh=false`, verifies its IPv4 address, and shreds the key after success.
Without a key, this phase is skipped. The keyed agent installer can also set up
Tailscale. Do not pass a shredded key to a later enrollment.

## Apply host settings

```bash
sudo bash ops/fleet/bootstrap/bootstrap-host.sh --apply --resume \
  --hub https://hub.example.com --hostname host-a \
  --phases preflight,journald,disk-clean,ai-cli,linger
```

This caps journald at 500 MB without restarting it, enables linger for `ops`,
and calls optional timer and AI CLI installers when present. The timer installer
is called with `--scope user` and `--scope root`, plus `--plan` or `--apply`.
The AI CLI installer receives `--plan` or `--apply`. Missing scripts are skipped.
`FLEET_TIMERS_INSTALLER` and `FLEET_AI_CLI_INSTALLER` override the delegated installer paths for tests and custom checkouts.
Non-root apply prints root commands and records `needs-root`; it does not invoke sudo.
Review each printed single-line command before running it.

State lives in `~/.local/state/fleet-bootstrap/state.json`. When invoked through
sudo, this is the invoking user's home. Each phase has a status and UTC time.
`--resume` skips only `done`; failed, skipped, and needs-root phases are retried.
Omit `--resume` to reassess completed phases after changing the Hub or options.
Existing config files get `.bak-<UTC stamp>` backups before changes.
`--state-dir` and `--root-prefix` support isolated tests; the prefix redirects
config files only, not service commands. Do not use it as a service sandbox.

## Enroll one host

On the Hub, create an enrollment ticket and download the keyed Linux package
for the host architecture. Transfer it privately. See
[Fly keyed installer](../DEPLOY-FLY.md#6-enroll-your-first-machine).
Stage it as `ops`, outside the checkout:

```bash
mkdir -m 700 "$HOME/clawctl-enrollment"
tar xzf /path/to/keyed-linux-package.tar.gz -C "$HOME/clawctl-enrollment"
chmod 600 "$HOME/clawctl-enrollment/enroll-token"
bash ops/fleet/bootstrap/bootstrap-host.sh --phases agent \
  --package-dir "$HOME/clawctl-enrollment" --hub https://hub.example.com
bash ops/fleet/bootstrap/bootstrap-host.sh --apply --phases agent \
  --package-dir "$HOME/clawctl-enrollment" --hub https://hub.example.com
systemctl is-active clawctl-agent
```

The staged directory must be owned by `ops` and mode 0700. Its token must be
owned by `ops` and mode 0600. Run this phase as `ops`, not root. The staged
`install-agent.sh` runs as `ops` and runs its own sudo preflight, so a host that
needs a sudo password asks for it there. If bootstrap itself runs under sudo, it
hands the installer to `ops` with `runuser`. Installer output is shown, but
passed through a filter that replaces the token file's value with `[redacted]`
(the installer does not print it; the filter is a second guard).
A failed enrollment is recorded as failed; inspect service status and retry.
Bootstrap accepts `--token-file`, `--no-tailscale`, `--no-container-runtime`,
`--no-proxy-dropin`, and `--reenroll` for the staged installer.
For migration, follow [Moving agents](../MOVE-AGENTS.md).

Verify the expected identity and a fresh Hub-received check-in on the machine
page. Local service status alone is not enrollment evidence. Then remove the
staged directory, archive, and transfer copies. Keep config backups private.

After SSH through Tailscale works, consider closing public TCP 22 in the cloud
firewall manually. Bootstrap disables Tailscale SSH; use OpenSSH over the tailnet
unless you separately enable Tailscale SSH and configure its policy. Test access
before changing firewall rules.

## Daily check

```bash
systemctl is-active clawctl-agent
bash ops/fleet/net/proxy-check.sh --hub https://hub.example.com
bash ops/fleet/net/ntp-check.sh
```

Check the latest check-in and evidence on the Hub. Review timer status and disk
space. Disk-clean behavior is described in [maintenance](../../ops/maintenance/README.md).

## Automatic host setup

Install the root applier for the agent service account, then open
**Machines → Configuration → Host setup profile** to choose Linux settings.
The initial profile manages nothing. Preview and apply the bootstrap phase:

```sh
bash ops/fleet/bootstrap/bootstrap-host.sh --phases applier
sudo bash ops/fleet/bootstrap/bootstrap-host.sh --apply --resume --phases applier
```

Bootstrap selects `fleet-apply/install.sh` from a supplied `--package-dir` when
present; otherwise it uses the checkout installer. Plan prints the root step;
apply records success only after installation, and resume retries failures.
The installer needs the non-root agent account (`--agent-user` when run directly).
See [Host setup profile](../HOST-PROFILE.md) for drift repair, status and rollback.

For a new empty Linux data disk, use the machine's **Disks → Approve disk setup**
form after installing the root applier. Review the identity and owner first. See
[New disk setup](../HOST-PROFILE.md#new-disk-setup) for safety checks and results;
existing disks are never wiped or reused.
