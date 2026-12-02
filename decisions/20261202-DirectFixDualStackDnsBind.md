# Direct fix for the DNS bind conflict with both address families

## Context

The package installs `packaging/config.example.yaml` as
`/etc/skoed/config.yaml`, with `dns.listen.ipv4: true` and
`dns.listen.ipv6: true`. With it, the daemon exits at start on Debian 13
with:

```
start dns server: listen tcp 0.0.0.0:53: bind: address already in use
```

The chain, in `apps/skoed/internal/dns/server.go`:

1. `Server.Start` bound IPv4 with the "udp" and "tcp" networks on
   0.0.0.0.
2. For a wildcard address and those networks, Go opens an IPv6 socket on
   [::] with IPV6_V6ONLY cleared (`favoriteAddrFamily`), so the IPv4
   listener was a dual-stack listener on [::]:53.
3. The IPv6 listener ("udp6"/"tcp6" on [::]:53, IPV6_V6ONLY set) then
   collided with it, and whichever bound second failed with EADDRINUSE.

Go sets IPV6_V6ONLY itself on both sockets, so the host's
`net.ipv6.bindv6only` plays no part, contrary to the TODO entry.

## Problem

Rule 5 requires a validated functional specification before code. The
UoR asked on 2026-12-02 that the package start with its own default
config ("skoed HAVE TO have a running base config in the package"). The
behavior is already specified by `FS-PackagingDebInstallsCleanly`
(`specs/functional/native-packaging.feature`): once enabled, the service
reports active (running). The fix makes the code meet it.

## Options considered

1. **Bind each family on its own socket.** "udp4"/"tcp4" on 0.0.0.0 and
   "udp6"/"tcp6" on [::]. Both bind whatever the sysctl says, and the
   `ipv4`/`ipv6` flags mean what they say.
2. **One dual-stack socket when both flags are set.** Also fixes the
   start, but keeps a socket whose family depends on Go's defaults, and
   an IPv4-only node would keep answering on IPv6.
3. **Ship a config with IPv4 only.** Hides the issue for the package and
   leaves it for every operator who enables both families.

## Decision

Option 1, on `fix/default-config` (task branch `work/6/default-config`,
commits 3d424ef and 4b7e101). The admission reader and the in-flight cap
are set on every UDP listener, so both families take their queries from
the same per-node bucket. When both families are enabled and no IPv6
socket can be created (a host booted with `ipv6.disable=1`), `Start`
logs one line and listens on IPv4 only; an IPv6-only config still fails
to start.

## Consequences

* The package starts with its default config. On Debian 13, the .deb
  installed fresh, `systemctl enable --now skoed` gave an active service
  answering on 127.0.0.1 and ::1 (UDP and TCP).
* A node configured with `ipv4: true, ipv6: false` no longer answers on
  IPv6. It did before only through the dual-stack socket, which
  `specs/technical/dns-engine.md` does not describe.
* The IPv4-only fallback is new behavior with no scenario. A retroactive
  scenario is owed in `specs/functional/dual-stack-dns.feature` (e.g.
  `FS-DualStackDnsIPv4OnlyWhenIPv6Unavailable`), with a note in the
  listener table of `specs/technical/dns-engine.md`. It is unit-tested
  with an injected probe error only; no host with `ipv6.disable=1` was
  available.
* The fallback is taken on any error from the IPv6 probe, not only
  EAFNOSUPPORT. Narrowing it is left for the retroactive scenario.
* The exception is for this fix only. It does not lift Rule 5 for any
  other work.

## Related hypotheses

None.

## Affected features

* `apps/skoed/internal/dns/server.go` — `Server.Start`
* M11 native packaging (`specs/functional/native-packaging.feature`)
* Dual-stack DNS (`specs/functional/dual-stack-dns.feature`)
* `AGENTS.md` Rule 5 — the rule excepted here
