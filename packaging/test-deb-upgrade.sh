#!/usr/bin/env bash
# test-deb-upgrade.sh — check what the maintainer scripts do to the unit
# on install, upgrade and removal.
#
# Usage: test-deb-upgrade.sh <old.deb> <new.deb> <newer.deb>
#
# <old.deb> is skoed 0.5.2 or older, whose prerm disables the unit on
# upgrade. <new.deb> and <newer.deb> carry the scripts under test, with
# two increasing versions so the second one upgrades the first.
#
# Get <old.deb> from the v0.5.2 release:
#
#   curl -fLO https://github.com/ashmonger/skoed/releases/download/v0.5.2/skoed_0.5.2_amd64.deb
#
# Build <new.deb> and <newer.deb> from this tree with nfpm, after
# `make build` (or with any skoed binary copied to apps/skoed/skoed):
#
#   for v in 0.5.3~rc1 0.5.3~rc2; do
#       SKOED_VERSION=$v nfpm pkg --packager deb \
#           --config packaging/nfpm.yaml --target dist/
#   done
#
# which gives dist/skoed_0.5.3~rc1-1_amd64.deb and
# dist/skoed_0.5.3~rc2-1_amd64.deb.
#
# It needs root and a booted systemd (PID 1), so it does not run in the
# plain docker container used by test-deb.sh. Run it in a throwaway
# container or VM: it installs, upgrades, removes and purges skoed, and
# writes /etc/skoed/config.yaml with a test config on non-standard ports.
# On exit, it purges skoed and removes /etc/skoed, /var/lib/skoed,
# /var/log/skoed and its LXC drop-in. So it refuses to run where a skoed
# package is already installed, unless SKOED_TEST_PURGE_OK=1 is set.

set -euo pipefail

OLD="${1:?usage: $0 <old.deb> <new.deb> <newer.deb>}"
NEW="${2:?usage: $0 <old.deb> <new.deb> <newer.deb>}"
NEWER="${3:?usage: $0 <old.deb> <new.deb> <newer.deb>}"

if [ "$(id -u)" -ne 0 ] || [ ! -d /run/systemd/system ]; then
    echo "needs root and a running systemd" >&2
    exit 2
fi

status="$(dpkg-query -W -f '${db:Status-Status}' skoed 2>/dev/null || true)"
if [ -n "$status" ] && [ "$status" != not-installed ] \
        && [ "${SKOED_TEST_PURGE_OK:-}" != 1 ]; then
    echo "skoed is $status here and this test purges it;" \
        "set SKOED_TEST_PURGE_OK=1 to run anyway" >&2
    exit 2
fi

FAILED=0
fail() { echo "FAIL: $*"; FAILED=1; }
ok() { echo "ok:   $*"; }

DROPIN=/etc/systemd/system/skoed.service.d/lxc.conf

purge() {
    dpkg --purge skoed >/dev/null 2>&1 || true
    if [ -e "$DROPIN" ]; then
        rm -f "$DROPIN"
        rmdir --ignore-fail-on-non-empty "$(dirname "$DROPIN")"
    fi
    systemctl daemon-reload
}

cleanup() {
    purge
    rm -rf /etc/skoed /var/lib/skoed /var/log/skoed
}
trap cleanup EXIT

install_deb() {
    DEBIAN_FRONTEND=noninteractive dpkg -i --force-confold "$1" >/dev/null
}

# Use ports nothing else listens on, so the daemon starts anywhere.
write_config() {
    cat >/etc/skoed/config.yaml <<'EOF'
node:
  id: upgrade-test
  raft_address: 127.0.0.1:17000
  api_address: 127.0.0.1:18080
  data_dir: /var/lib/skoed
  dns:
    listen:
      port: 15353
      ipv4: true
      ipv6: false
EOF
    # Unprivileged LXC refuses these sandboxing options, same drop-in as
    # scripts/proxmox-create.sh.
    if [ "$(systemd-detect-virt -c 2>/dev/null || true)" = lxc ]; then
        mkdir -p "$(dirname "$DROPIN")"
        printf '[Service]\nProtectKernelTunables=no\nProtectKernelModules=no\nProtectControlGroups=no\n' \
            >"$DROPIN"
        systemctl daemon-reload
    fi
}

enabled() { systemctl is-enabled --quiet skoed 2>/dev/null; }

# Wait up to 15 s for the unit to settle in `active`.
active() {
    local _
    for _ in $(seq 1 15); do
        systemctl is-active --quiet skoed && return 0
        sleep 1
    done
    return 1
}

main_pid() { systemctl show -p MainPID --value skoed; }

# The process runs the binary dpkg just unpacked, not the replaced one.
runs_new_binary() {
    local pid
    pid="$(main_pid)"
    [ "$pid" -gt 0 ] && [ "$(readlink "/proc/$pid/exe")" = /var/lib/skoed/bin/skoed ]
}

start_service() {
    write_config
    systemctl enable --now skoed
    active || fail "$1: skoed does not start, check the test config"
}

expect_running() {
    if enabled; then ok "$1: enabled"; else fail "$1: not enabled"; fi
    if active; then ok "$1: active"; else fail "$1: not active"; fi
    if runs_new_binary; then ok "$1: runs the unpacked binary"; else fail "$1: runs a replaced binary"; fi
}

expect_stopped() {
    if enabled; then fail "$1: enabled"; else ok "$1: not enabled"; fi
    if systemctl is-active --quiet skoed; then fail "$1: active"; else ok "$1: not active"; fi
}

echo "==> first install: the package neither enables nor starts the unit"
purge
install_deb "$NEW"
expect_stopped "first install"

echo "==> upgrade, unit enabled and running: still enabled, restarted"
start_service "new package"
before="$(main_pid)"
install_deb "$NEWER"
expect_running "upgrade"
after="$(main_pid)"
if [ "$after" -gt 0 ] && [ "$after" != "$before" ]; then
    ok "upgrade: restarted"
else
    fail "upgrade: not restarted"
fi

echo "==> upgrade, unit disabled and stopped: still disabled and stopped"
purge
install_deb "$NEW"
write_config
install_deb "$NEWER"
expect_stopped "upgrade of a disabled unit"

echo "==> upgrade from 0.5.2 or older: its prerm disables the unit (known)"
purge
install_deb "$OLD"
start_service "old package"
install_deb "$NEW"
expect_stopped "upgrade from old"

echo "==> remove: the unit is stopped and disabled"
systemctl enable --now skoed
active || fail "new package: skoed does not start"
dpkg -r skoed >/dev/null
expect_stopped "remove"

purge
if [ "$FAILED" -ne 0 ]; then
    echo "==> FAILED"
    exit 1
fi
echo "==> OK"
