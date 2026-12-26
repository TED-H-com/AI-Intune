# Hub upgrades and installer retention

For a native Hub, run `./ops/upgrade-hub.sh` from the checkout of the release
you want to install. Set retention in the environment of that command. For
example, to keep only the bundles needed for the running Hub and its rollback
target, run `CLAWCTL_KEEP_AGENT_BUNDLES=0 ./ops/upgrade-hub.sh`.

| Setting | Default | What stays on disk |
| --- | --- | --- |
| `CLAWCTL_KEEP_AGENT_BUNDLES` | `2` | The new Hub version, the previous version when known, and this many other versions (a whole number from 0 to 50). |
| `CLAWCTL_KEEP_BACKUPS` | `10` | The newest database snapshots. The snapshot for the current upgrade is always kept, even at zero. |

The Hub reads installers from `agent-bootstrap/<version>/` beside its database.
A native upgrade cleans up bundles only after the new Hub passes verification.
A failed upgrade or `./ops/upgrade-hub.sh --rollback` leaves all releases in
place. Manual rollback starts the previous binary with its existing bundles.

[Docker](../../ops/docker/README.md#agent-installer-retention) and
[Fly](../DEPLOY-FLY.md#upgrades) keep the image's version and the configured
number of other versions. A rolled-back image restores its own bundles from
the image if missing. Restarting with the bundles already present skips cleanup.

Cleanup ranks other versions by directory modification time, newest first.
Ties go to the first name in byte order. It also removes staging directories
older than 24 hours. An invalid bundle count skips cleanup and prints a warning.
Cleanup errors do not block startup or change a successful upgrade's result.
