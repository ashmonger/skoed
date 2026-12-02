#!/bin/sh
# postinst — wire up systemd. A first install does NOT enable or start
# the service; the operator runs `systemctl enable --now skoed` when
# ready. An upgrade restarts an enabled service on the new binary.
set -eu

if [ -d /run/systemd/system ]; then
    systemctl daemon-reload || true
fi

# Fix ownership in case dpkg ran scripts before nfpm's contents stanza
# set them. Harmless on first install.
chown -R skoed:skoed /var/lib/skoed /var/log/skoed 2>/dev/null || true

# dpkg passes the previously configured version as $2 on an upgrade (and
# on a reinstall after `apt remove`); it is empty on a first install.
#
# On an upgrade, dpkg runs the scripts in this order (Debian Policy 6.6):
#
#   1. old-prerm upgrade <new-version>
#   2. new-preinst upgrade <old-version>
#   3. unpack the new files, then old-postrm upgrade <new-version>
#   4. new-postinst configure <old-version>    this script
#
# The prerm of 0.5.2 and older disables the unit in step 1, before any
# script of the new package runs, and nothing records that the unit was
# enabled. So the upgrade from 0.5.2 or older leaves the unit disabled
# and stopped: the operator runs `systemctl enable --now skoed` right
# after it. We don't enable the unit here because that would also start
# skoed where the operator installed it but never enabled it.
upgrade() {
    [ -d /run/systemd/system ] || return 0
    if systemctl is-enabled --quiet skoed 2>/dev/null; then
        systemctl restart skoed || true
    else
        echo 'skoed upgraded; the service is not enabled: run "sudo systemctl enable --now skoed" to start it'
    fi
}

next_steps() {
    cat <<'NEXT'
skoed installed.

Next steps:
  1. Edit /etc/skoed/config.yaml (default is single-node + listen on :53).
  2. Enable and start the service:
        sudo systemctl enable --now skoed
  3. Open http://<host>:8080 and set your admin password.

Docs:  https://github.com/skoed/skoed
NEXT
}

case "${1:-}" in
    configure)
        if [ -n "${2:-}" ]; then
            upgrade
        else
            next_steps
        fi
        ;;
    abort-upgrade|abort-remove|abort-deconfigure)
        ;;
    *)
        # apk's post-install, which gets the new version.
        next_steps
        ;;
esac
