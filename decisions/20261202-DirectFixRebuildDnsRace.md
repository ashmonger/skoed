# Direct fix for the DNS rebuild race and the pre-boot DNSCrypt start

## Context

The DNS handler of a node is rebuilt after every replicated change.
`decisions/20261125-DirectFixDnsServerDoubleStart.md` moved the plain
UDP/TCP server into a `dnsengine.ServerHolder`, which ignores a rebuild
before `main` starts it and locks every access. The other state of the
rebuild stayed in `main` as variables captured by the `rebuildDNS`
closure, without a lock. The chain, in `apps/skoed/cmd/skoed/main.go`
before the fix:

1. `api.NewApp(..., rebuildDNS)` registers `rebuildDNS`. It runs on the
   FSM apply goroutine after every committed entry, and on API handler
   goroutines through `App.RebuildDNSFromCfg` (settings changes).
2. `rebuildDNS` writes `dnsCache` when caching is turned on or off or
   `max_entries` changes, and writes `dnscryptSrv` when it starts the
   DNSCrypt server. It reads `encryptedSrv` and `dnscryptSrv`.
3. `main` writes `encryptedSrv` and `dnscryptSrv` when it starts the
   servers and reads them at shutdown. The metrics scrape reads
   `dnsCache`, and `App.SetDNSCache`/`App.GetDNSCache` write and read
   `App.dnsCache` from the rebuild and from the cache API handlers.
4. None of these accesses is locked, so two rebuilds, or a rebuild and
   any of these readers, race. Two rebuilds can also both see
   `dnscryptSrv == nil` and both try to start DNSCrypt.
5. A joining node replays the Raft log while `main` starts. If the
   DNSCrypt keys are already replicated, the first `rebuildDNS` builds a
   handler and starts DNSCrypt with it, before `main` has set `dhcpMgr`
   and `onDeviceNew`. That handler has no DHCP name lookup and no
   new-device hook until the next replicated change, and `main` then
   skips its own DNSCrypt start because `dnscryptSrv` is set. Likewise,
   `main` built the DoH/DoT handler from the startup snapshot, so a
   change applied between that snapshot and the DoH/DoT start was not
   seen by DoH/DoT until the next change.

## Problem

Rule 5 requires a validated functional specification before code. The
defects are internal to the DNS wiring, their causes are known, and the
UoR asked on 2026-12-02 to fix the group-2 bugs of `TODO.md` directly.
No DNS behavior specified by a scenario changes: the fix makes every
server use a handler built after startup, as the plain server already
does.

## Options considered

1. **One mutex for the rebuild state, the cache in an atomic pointer.**
   The rebuild state moves into a `dnsWiring` type in `cmd/skoed`.
   `Boot`, `Rebuild` and `Shutdown` hold one mutex for their whole run,
   so they never overlap. `Rebuild` does nothing until `Boot` has
   started every server, and `Boot` builds one handler from a fresh
   snapshot for the plain, DoH/DoT/DoH3 and DNSCrypt servers. The cache
   is read without the lock by the metrics scrape and the cache API, so
   it is an `atomic.Pointer`, and so is `App.dnsCache`.
2. **An atomic pointer for every field.** Removes the data race, but two
   rebuilds can still interleave (the older handler can be installed
   last, or DNSCrypt started twice), and a pre-boot rebuild still needs
   a separate flag checked and set with the start.
3. **Queue the pre-boot rebuilds and replay them after the start.**
   Keeps every change, but the start already reads a fresh snapshot that
   holds them, so the replay would only rebuild the same handler again.

## Decision

Option 1. The query path is not changed and takes no new lock: DNS
queries read none of the wiring fields and get the handler from each
server's swappable handler, as before. The mutex is taken only by a
rebuild, the boot, and the shutdown, which already wait on the
`ServerHolder` lock; the lock order is always the wiring mutex, then
the holder's. A rebuild that arrives while `main` starts the servers
waits, then applies its configuration to the started servers; a rebuild
before that does nothing, since its change is already in the snapshot
`Boot` reads. The fix is made on `fix/rebuilddns-race`.

`main` starts the DoH/DoT/DoH3 listeners from `startEncryptedDNS` and
DNSCrypt from `startDNSCrypt`, both called with the wiring mutex held,
so the DNS servers start in the same order as before. The block page
server now starts after the DNS servers instead of between the plain
and the encrypted ones, and a failed DoH/DoT/DoH3 or DNSCrypt start
still stops the process at boot.

No retroactive functional scenario is owed: the scenarios of the DNS,
DoH/DoT and DNSCrypt features already state that a change made through
the API applies to every transport. The ordering is covered by the unit
tests of `dnsWiring`.

## Consequences

* A rebuild no longer races with another rebuild, the boot, the
  shutdown, the metrics scrape, or the cache API.
* No DNS server starts with a handler built before `main` finished
  wiring. On a joining node with DNSCrypt keys, DNSCrypt starts at boot
  instead of during the Raft replay.
* A rebuild during the boot waits for the servers to start (the time to
  bind the listeners, and to start the ACME HTTP-01 listener when ACME
  is enabled), and so does the FSM apply goroutine that calls it.
* The DNS engine, DoH/DoT/DoH3, DNSCrypt, DNS cache, ACME, overload,
  local DNS and enrollment acceptance tests pass after the fix (93
  passed, 1 skipped for lack of a Kubernetes cluster).
* The exception is for this fix only. It does not lift Rule 5 for any
  other work.

## Related hypotheses

None.

## Affected features

* `apps/skoed/cmd/skoed/dnswiring.go` (new) and `main.go` — DNS wiring
  at boot and on rebuild
* `apps/skoed/internal/api/app.go` — `SetDNSCache`/`GetDNSCache`
* M1 DNS engine, M4 DoH/DoT, M4.7 DNS cache controls, M8 DNSCrypt
* `AGENTS.md` Rule 5 — the rule excepted here
