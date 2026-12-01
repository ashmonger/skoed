# Direct fix for a package upgrade that disables the service

## Context

On 2026-11-25, the UoR's home cluster (skoed1 in CT 666 on pve0, skoed2
in CT 667 on pve1) was upgraded from 0.3.2 to 0.5.0 with `dpkg -i`, and
skoed was started again by hand on both nodes. On 2026-11-29 around
09:03 UTC, both Proxmox hosts rebooted for a kernel update
(7.0.14-23 → 7.0.14-31). skoed did not start on either node, and the
cluster answered no DNS queries until 2026-12-01 17:10 UTC (about 2
days and 8 hours), when the service was enabled and started by hand.
Both nodes were then upgraded to v0.5.2 and enabled by hand again.

The chain, in `packaging/scripts/`:

1. On an upgrade, dpkg first calls the installed package's `prerm` with
   `upgrade` (Debian Policy 6.6).
2. `prerm.sh` does not look at its argument: it stops the service if it
   is active and runs `systemctl disable skoed` if it is enabled, as on
   a removal.
3. `postinst.sh` runs `systemctl daemon-reload` only. It does not enable
   or start the service, on purpose, so that a first install leaves the
   operator to edit `/etc/skoed/config.yaml` before
   `systemctl enable --now skoed`.
4. After any `.deb` upgrade, the service is therefore stopped and
   disabled. An operator who starts it with `systemctl start skoed`
   gets a running node that does not come back after the next reboot.

`prerm.sh` has this shape since the Debian package was added in b56612c
(M5.5, 2026-06-08); the first release with it is v0.1.0. dpkg runs the
`prerm.sh` of the installed package, so every `.deb` upgrade from 0.5.2
or an earlier version has the defect, including the upgrade to 0.5.3.
The `.apk` is built from the same scripts but is not affected: an apk
upgrade runs none of them, and on a host without `/run/systemd/system`
they skip systemd. The Docker image and the Helm chart do not use them.

## Problem

Rule 5 requires a validated functional specification before code. The
defect is in the package scripts, its cause is known, and it took the
UoR's DNS down for over two days. No functional scenario covers a
package upgrade: `specs/functional/native-packaging.feature` covers a
fresh install (`FS-PackagingDebInstallsCleanly`) and the systemd unit,
and `specs/functional/in-place-upgrade.feature` covers the upgrade
through the API, not through dpkg.

## Options considered

On an upgrade, dpkg runs the scripts in this order (Debian Policy 6.6):
the installed package's `prerm upgrade`, the new `preinst upgrade`, the
unpack and the old `postrm upgrade`, then the new `postinst configure`
with the old version as `$2`.

1. **Leave the unit alone in `prerm.sh` on an upgrade, and restart it
   in `postinst.sh`.** `prerm.sh` stops and disables the unit only on
   `remove`. On `deconfigure`, it stops the unit without disabling it,
   because the package stays installed and is configured again. On
   `upgrade` and `failed-upgrade`, it does nothing: dpkg replaces the
   binary by a rename, so the running process is not affected.
   `postinst.sh`, called with `configure` and a previous version (an
   upgrade, or a reinstall after `apt remove`), runs
   `systemctl daemon-reload` and then `systemctl restart skoed` only if
   the unit is enabled, so the new binary runs; a failed restart does
   not fail the upgrade. A first install is unchanged: no enable, no
   start, and the same next steps are printed.
2. **Only stop disabling in `prerm.sh`.** The unit stays enabled, but
   `postinst.sh` still starts nothing, so after the upgrade the unit is
   stopped (or, if `prerm.sh` no longer stops it, runs the old binary)
   until a manual restart or the next reboot.
3. **Enable and start the service in `postinst.sh` on every install.**
   Fixes upgrades, including the one from 0.5.2 or earlier, but it also
   starts skoed where the operator installed it and never enabled it,
   and on a first install it starts the daemon with the default
   configuration, before the operator edits it. That changes what
   `postinst.sh` prints and what the install page tells the operator to
   do (`docs/src/install/debian-ubuntu.md`).

Neither option 1 nor option 2 fixes the upgrade from 0.5.2 or an
earlier version: the old `prerm.sh` runs first and disables the unit,
before any script of the new package, and nothing records that the unit
was enabled. A marker written by the new `preinst.sh` would run too late
for the same reason.

## Decision

Option 1, approved directly by the UoR on 2026-12-01, who asked for a
hotfix release v0.5.3: v0.5.2 plus this fix only. The DNS overload
protection merged in master stays for v0.6.0. The fix is made on
`fix/package-enable` (task branch `work/5/pkgfix`, f6a8e91), with
`packaging/test-deb-upgrade.sh` (f173892), which checks a first install,
an upgrade with the unit enabled and with it disabled, the upgrade from
0.5.2 and the removal.

The upgrade from 0.5.2 or earlier leaving the unit disabled is a known
limitation, and `packaging/test-deb-upgrade.sh` asserts it: the operator
runs `systemctl enable --now skoed` right after that upgrade.

A retroactive functional scenario is owed, recorded in TODO.md. Unlike
`decisions/20261127-DirectFixAggregatorMapRace.md`, where
`FS-QueryLogAggregatesPerNodePerHour` already specified the counts the
crash broke, no scenario states what a package upgrade does to the
service, as in `decisions/20261125-DirectFixDnsServerDoubleStart.md`
and `decisions/20261127-WaitForUnassignedListenAddress.md`. The owed
scenario, in `specs/functional/native-packaging.feature`: a node whose
service is enabled and running before a `.deb` upgrade has it enabled
and running after the upgrade, and after a reboot.

## Consequences

* An upgrade from 0.5.3 to a later version keeps the service enabled
  and restarts it on the new binary. It neither starts nor restarts a
  disabled service: a stopped one stays stopped, and one started by hand
  without `enable`, as on the home cluster from 2026-11-25, keeps
  running the old binary until it is restarted
  (`systemctl enable --now skoed` or `systemctl restart skoed`).
* A first install is unchanged: the operator enables the service.
* `apt remove` still stops and disables the service.
* Every node upgraded with the `.deb` to 0.5.2 or an earlier version has
  its service disabled. The upgrade from 0.5.2 or earlier to 0.5.3
  stops and disables it on every `.deb` node, including one installed
  fresh and never upgraded, so the node is down at once. Its operator
  must run `systemctl enable --now skoed` right after that upgrade. The
  release notes and the upgrade pages say so.
* The outage lasted two days because nothing watched the DNS answers of
  the home cluster; monitoring is recorded in TODO.md.
* The exception is for this fix only. It does not lift Rule 5 for any
  other work.

## Related hypotheses

None.

## Affected features

* `packaging/scripts/prerm.sh`, `packaging/scripts/postinst.sh`,
  `packaging/test-deb-upgrade.sh`
* M5.5 native packaging (`specs/functional/native-packaging.feature`)
* `AGENTS.md` Rule 5 — the rule excepted here
