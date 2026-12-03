# Direct fix for the Raft entry size of local DNS writes

## Context

`TODO.md` reports that each `local-dns` write adds 45–56 KB to the Raft
log, and that writes slow down as records accumulate: 132 writes/s on an
empty list, 11 writes/s at 12,000 records. The chain, from
`apps/skoed/internal/api/handlers/local_dns.go`:

1. `CreateLocalDNSEntry`, `UpdateLocalDNSEntry` and
   `DeleteLocalDNSEntry` change the entry inside `App.WithWriteLock`.
2. `WithWriteLock` (`apps/skoed/internal/api/app.go`) reads the whole
   replicated config with `Store.Snapshot`, applies the change to it, and
   commits it with `Cluster.ImportFromM1`, as one `config.import` command.
3. That command holds every replicated setting and every stored local
   DNS entry, so its size is the size of the config plus about 90 bytes
   per entry, and every node rewrites all the config buckets when it
   applies it.
4. The Raft log grows by that size at each write, and the time to
   encode, replicate, store and apply one write grows with the number of
   entries.

Measured on CT 101 before the fix, with the tests added for it:

* through the handlers, on a single-node cluster with an empty config,
  a create commits 747 bytes with 1 stored entry and 902,676 bytes with
  10,000 (`TestLocalDNSWriteRaftEntrySizeDoesNotGrow`);
* through the API of a one-node cluster, a create adds 4,797 bytes to
  the Raft log with 0 to 49 stored entries and 10,197 bytes with 50 to
  99, its audit entry included
  (`TestClusterConfigSyncLocalDnsRaftEntrySize`).

The 45–56 KB in `TODO.md` were probably measured on a node whose config
holds more settings than these test configs.

The FSM has had a `local_dns.upsert` command (one entry) and a
`local_dns.delete` command (one id) since M2 (c89e008, 2026-06-01), and
`specs/technical/raft-fsm.md` already lists them as the commands for
local DNS writes. `Cluster.UpsertLocalDNS` and `Cluster.DeleteLocalDNS`
commit them, but no handler called them.

## Problem

Rule 5 requires a validated functional specification before code. The
UoR asked on 2026-12-02 to fix the group-2 issues of `TODO.md` directly.
The API contract (`specs/technical/management-api.openapi.yaml`) and the
functional behavior (`FS-ClusterConfigSyncLocalDns`,
`specs/functional/local-dns-entry-management.feature`) do not change;
the fix makes the code follow the command set of `TS-RaftFsm`.

## Options considered

1. **Use the existing per-entry commands.** The handlers commit
   `local_dns.upsert` for a create or an update and `local_dns.delete`
   for a delete, through `Cluster.UpsertLocalDNS` and
   `Cluster.DeleteLocalDNS`. The update and the delete still check that
   the entry exists in the node's config and answer 404 otherwise. No
   new command kind, so no capability gate is needed.
2. **Add new commands gated by a capability** (as `blocklist.content_set`
   is gated by `blocklist-content-v1`). Unnecessary: the existing commands
   already carry one entry, and every release since v0.1.0 applies them.
3. **Make `WithWriteLock` commit only the buckets that changed.** It
   would fix every handler that still uses it, but it needs a diff of the
   whole config at each write and a new command kind, which a node of the
   previous release rejects (`Store.applyTx` returns
   `unknown command kind`), so it needs a capability gate. It is a larger
   change than this issue.

## Decision

Option 1, under the UoR's request of 2026-12-02. The fix is made on
`fix/local-dns-raft-size`.

No retroactive functional scenario is owed: `FS-ClusterConfigSyncLocalDns`
already specifies that a local DNS entry added on any node reaches every
node, and `TS-RaftFsm` already specifies the per-entry commands. The
acceptance tests that measure the entry size and check a mixed-version
cluster reference `FS-ClusterConfigSyncLocalDns`.

## Consequences

* The acceptance module `tests/acceptance` depends on
  `go.etcd.io/bbolt` v1.5.0, the version the daemon already uses, so
  `TestClusterConfigSyncLocalDnsRaftEntrySize` can read the Raft log of
  a stopped node (AGENTS.md Rule 11; approved by the UoR on
  2026-12-03).
* A local DNS create commits 161 bytes, an update 142 bytes and a delete
  63 bytes, with 1 or with 10,000 stored entries. Through the API, a
  create adds 537 bytes to the Raft log with 0 to 49 stored entries and
  539 bytes with 50 to 99, its audit entry included (4,797 and 10,197
  bytes before).
* Two concurrent local DNS writes no longer overwrite each other: before,
  both read the config, and the second `config.import` dropped the
  entry the first one added.
* Rolling upgrade: a node of any release since v0.1.0 applies
  `local_dns.upsert` and `local_dns.delete`, so an upgraded leader and an
  old follower stay in sync. `TestClusterConfigSyncLocalDnsMixedVersions`
  checks a create, an update and a delete from an upgraded leader on a
  v0.4.4 follower. An old leader still commits `config.import`, which the
  new release applies as before.
* Each apply still refreshes the whole cached config (`App.onApply` calls
  `Store.Snapshot`) and rebuilds the DNS handler, so the apply time still
  grows with the number of entries, but no longer the Raft log size.
* An update that runs while another request deletes the same entry may
  store it again: the handler checks that the entry exists, then commits
  an upsert. Before the fix, the second `config.import` decided the
  result in the same way.
* The blocklist, allowlist, settings, block page, config and backup
  handlers still commit the whole config through `WithWriteLock`.
* The exception is for this fix only. It does not lift Rule 5 for any
  other work.

## Related hypotheses

None.

## Affected features

* `apps/skoed/internal/api/handlers/local_dns.go` — create, update and
  delete
* M1 local DNS entries (`specs/functional/local-dns-entry-management.feature`)
  and M2 cluster config sync (`specs/functional/cluster-config-sync.feature`,
  `FS-ClusterConfigSyncLocalDns`)
* `specs/technical/raft-fsm.md` — payload of the `local_dns.*` commands
* `AGENTS.md` Rule 5 — the rule excepted here
