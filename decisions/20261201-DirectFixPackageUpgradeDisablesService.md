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
(M5.5, 2026-06-08); the first release with it is v0.1.0, so every
`.deb` upgrade to a version up to 0.5.2 has the defect. The `.apk` runs
the same scripts, but its `systemctl` calls are skipped on a host
without systemd (`/run/systemd/system`). The Docker image and the Helm
chart do not use them.

## Problem

Rule 5 requires a validated functional specification before code. The
defect is in the package scripts, its cause is known, and it took the
UoR's DNS down for over two days. No functional scenario covers a
package upgrade: `specs/functional/native-packaging.feature` covers a
fresh install (`FS-PackagingDebInstallsCleanly`) and the systemd unit,
and `specs/functional/in-place-upgrade.feature` covers the upgrade
through the API, not through dpkg.

## Options considered

1. **Disable only on removal, and keep the state across an upgrade.**
   `prerm.sh` runs `systemctl disable` only when called with `remove`.
   A new `preinst.sh` step records whether the unit was enabled and
   active, and `postinst.sh` enables and restarts it on an upgrade from
   that record. A first install is unchanged. Upgrades between versions
   that carry these scripts keep the unit enabled and running.
2. **Only stop disabling in `prerm.sh`.** The unit stays enabled, but it
   stays stopped after the upgrade until the next reboot or a manual
   start, because `postinst.sh` still starts nothing.
3. **Enable and start the service in `postinst.sh` on every install.**
   Fixes upgrades, but a first install starts the daemon with the
   default configuration, before the operator edits it, which changes
   what `postinst.sh` prints and what the install page tells the
   operator to do (`docs/src/install/debian-ubuntu.md`).

None of the three options helps the first upgrade from 0.5.2 or an
earlier version on its own: dpkg calls the installed package's
`prerm.sh` (step 1) before any script of the new package, so the unit
is already stopped and disabled when the new `preinst.sh` runs.

## Decision

Option 1, approved directly by the UoR on 2026-12-01, who asked for a
hotfix release v0.5.3: v0.5.2 plus this fix only. The DNS overload
protection merged in master stays for v0.6.0. The fix is made on
`fix/package-enable` (task branch `work/5/pkgfix`).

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
  and restarts it if it was running.
* A first install is unchanged: the operator enables the service.
* `apt remove` still stops and disables the service.
* Every node upgraded with the `.deb` to 0.5.2 or an earlier version has
  its service disabled. Its operator must run
  `systemctl enable --now skoed` once, including after the upgrade to
  0.5.3 itself, for the reason given under Options considered. The
  release notes and the upgrade pages say so.
* The outage lasted two days because nothing watched the DNS answers of
  the home cluster; monitoring is recorded in TODO.md.
* The exception is for this fix only. It does not lift Rule 5 for any
  other work.

## Related hypotheses

None.

## Affected features

* `packaging/scripts/prerm.sh`, `packaging/scripts/preinst.sh`,
  `packaging/scripts/postinst.sh`
* M5.5 native packaging (`specs/functional/native-packaging.feature`)
* `AGENTS.md` Rule 5 — the rule excepted here
