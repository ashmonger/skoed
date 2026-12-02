# Install on Debian / Ubuntu

skoed ships a Debian package built by [nfpm](https://nfpm.goreleaser.com/).
Tested on Debian 12 (bookworm), Debian 13 (trixie), Ubuntu 24.04 LTS.

## Quick install

```sh
# Grab the latest .deb from the GitHub releases page.
ARCH=$(dpkg --print-architecture)          # amd64 or arm64
VERSION=0.6.0
curl -fsSLO "https://github.com/skoed/skoed/releases/download/v${VERSION}/skoed_${VERSION}_${ARCH}.deb"

# Install (apt auto-resolves the adduser dependency).
sudo apt install -y "./skoed_${VERSION}_${ARCH}.deb"

# Edit /etc/skoed/config.yaml first, then enable + start.
sudo systemctl enable --now skoed
sudo systemctl status skoed --no-pager
```

## What the package installs

| Path | Purpose |
|------|---------|
| `/usr/bin/skoed` | the binary (statically linked, ~9 MB) |
| `/lib/systemd/system/skoed.service` | hardened systemd unit |
| `/etc/skoed/config.yaml` | default config (conffile — your edits survive upgrades) |
| `/var/lib/skoed/` | data dir, owned by `skoed:skoed` (mode 0700) |
| `/var/log/skoed/` | log dir, owned by `skoed:skoed` |

## systemd unit details

The unit runs as the unprivileged **`skoed`** user, with
`AmbientCapabilities=CAP_NET_BIND_SERVICE` so port 53 binds without
root. Other hardening: `NoNewPrivileges`, `ProtectSystem=strict`,
`ProtectHome`, `PrivateTmp`, `ProtectKernelTunables`,
`RestrictNamespaces`, `RestrictRealtime`, `LockPersonality`,
`ReadWritePaths` scoped to `/var/lib/skoed` + `/var/log/skoed`.

## Upgrade

```sh
sudo apt install -y ./skoed_<new-version>_${ARCH}.deb
```

From 0.5.3 on, the upgrade restarts skoed on the new binary if the
service is enabled. It neither starts nor restarts a disabled service: a
stopped one stays stopped, and one started by hand without `enable`
keeps running the old binary until it is restarted. Run
`sudo systemctl enable --now skoed` or `sudo systemctl restart skoed` to
run the new binary.

Up to 0.5.2, the package stops and disables the service on every
upgrade: the node is down at once, and the service does not start again
after a reboot. The upgrade from 0.5.2 or an earlier version, including
the upgrade to 0.5.3, still runs the old package's removal script, so
run this right after it:

```sh
sudo systemctl enable --now skoed
```

Conffiles (`/etc/skoed/config.yaml`) are preserved by default. dpkg
will prompt only if YOU edited the file AND we shipped a new default
in the new release.

## Remove

```sh
sudo apt remove skoed        # stops + disables; preserves data
sudo apt purge  skoed        # also wipes /var/lib/skoed + /etc/skoed + the user
```

## Next

- [Set the admin password](../first-run/auth-setup.md)
- [Bootstrap a 3-node cluster](../cluster/bootstrap.md)
