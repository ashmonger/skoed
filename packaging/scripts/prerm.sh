#!/bin/sh
# prerm — stop the service before removal. Leaves /var/lib/skoed in
# place so an `apt remove` + re-install keeps existing cluster state.
#
# dpkg also runs this script with `upgrade` on every upgrade, from the
# installed package, before unpacking the new one. On upgrade, leave the
# unit running and enabled: dpkg replaces the binary by a rename, so the
# running process keeps its own copy, and postinst restarts an enabled
# unit on the new binary. Disabling it here left the service stopped
# after the next reboot.
set -eu

[ -d /run/systemd/system ] || exit 0

case "${1:-}" in
    upgrade|failed-upgrade)
        ;;
    deconfigure)
        # The package stays installed and postinst `configure` restarts
        # the unit if it is enabled, so do not disable it.
        systemctl stop skoed 2>/dev/null || true
        ;;
    *)
        # remove; also apk's pre-deinstall, which gets a version, but
        # Alpine has no systemd so the script exits above.
        if systemctl is-active --quiet skoed 2>/dev/null; then
            systemctl stop skoed || true
        fi
        if systemctl is-enabled --quiet skoed 2>/dev/null; then
            systemctl disable skoed || true
        fi
        ;;
esac
