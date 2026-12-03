# Direct fix for the blocklist auto format and the removal of URL lists

## Context

Two blocklist issues are listed in `TODO.md`:

* "OISD in auto format loads 11 junk entries: `detectFormat` decides on
  the `[Adblock Plus]` header line, sees a space, picks hosts".
* "a deleted URL list's file stays on disk; after a restart
  `blocklistsync` logs `leader answered 404` for it".

The chain for the format, in `apps/skoed/internal/filter/engine.go`:

1. OISD (https://big.oisd.nl) starts with an `[Adblock Plus]` header,
   then "!" comments, then "||domain^" rules.
2. `detectFormat` skipped blank lines and "#" or "!" comments, and
   decided on the next line, the header. It holds a space, so the list
   was parsed as hosts.
3. `ParseHosts` took the second field of the header and of each comment
   ("plus]", "title:", "version:", ...) as a domain, and skipped every
   rule, which has a single field.

The chain for the removal, in `apps/skoed/internal/blocklistsync` and
`apps/skoed/internal/blocklistcache`:

1. Only the `blocklistsync` worker removed the copy of a deleted list,
   through `Cache.Prune` on its next pass. `Prune` keeps a copy written
   in the last minute (`pruneGrace`), because the create handler writes
   the file of a new list before it commits the list. A list deleted
   soon after it was created or refreshed kept its file for up to a
   minute on every node, and for good on a node stopped within that
   minute.
2. At start, hashicorp/raft restores the node's last snapshot into the
   bbolt store and applies the log only once it learns the commit index
   (`RestoreCommittedLogs` is off). Until then, a snapshot taken before
   the deletion still has the list.
3. The worker's first pass runs as soon as it starts: it sees the list,
   finds no copy, and asks the leader, which no longer has the list and
   answers 404. The failure is also counted in
   `skoed_blocklist_content_fetch_failures_total`.

## Problem

Rule 5 requires a validated functional specification before code. The
UoR asked on 2026-12-02 to fix these two issues (the second group of
bugs in `TODO.md`) directly. The behavior they break is already
specified: `FS-BlocklistAddFromUrl` and `FS-BlocklistParseAskoedFormat`
for the format, `FS-BlocklistRemove` for the removal
(`specs/functional/blocklist-management.feature`). The fix makes the
code meet them.

## Options considered

For the format:

1. **Skip a line between square brackets in `detectFormat`.** The
   decision is made on the first rule, as for comments. Hosts files and
   plain lists have no such line. A UTF-8 byte order mark before the
   first line is dropped first, since it hides a header or a "#"
   comment from these checks.
2. **Return the Adblock format when the first line starts with
   `[Adblock`.** Covers OISD, but not a header with another name, and
   still decides on a header line.

For the removal:

1. **Remove the copy in the Raft apply of the deletion, and run the
   worker only once the node is caught up.** The store reports the IDs
   a `blocklist.delete` or `config.import` removed (the API deletes a
   list through `config.import`), and the cache deletes those copies
   whenever they were written: a list that existed and is gone is not
   one about to be committed, so the grace does not apply. The worker
   waits for `Cluster.CaughtUp` (see "The caught-up check" below).
2. **Drop `pruneGrace` for lists the worker saw in an earlier pass.**
   Stays in the worker, but depends on its debounce and tick, and does
   not cover the stale state at start.
3. **Treat a 404 from the leader as "list gone" and log nothing.**
   Hides the line but keeps the request, and still prunes and copies
   from a stale state.

## Decision

Option 1 for both, approved directly by the UoR on 2026-12-02. The fix
is made on `fix/blocklist-format-delete`.

No retroactive functional scenario is owed: the scenarios above already
state the behavior, and the new acceptance tests reference them
(`TestBlocklistAutoFormatAdblockHeader`,
`TestBlocklistRemoveDeletesCopyOnEveryNode`,
`TestBlocklistRemoveThenRestartDoesNotCopy` in
`tests/acceptance/filtering_test.go`).

### The caught-up check

`raftNode.CaughtUp` (`apps/skoed/internal/cluster/raft.go`) is true
when:

* the node's log is not empty (`LastIndex` > 0) and its commit index
  has reached its last entry;
* on a follower, the node has heard from a leader since it started
  (`LastContact` is set);
* `AppliedIndex` has reached the commit index, and no command between
  the index the FSM last applied and the commit index is left in the
  Raft log.

Details of hashicorp/raft v1.8.0 that shape it:

* A heartbeat sets `LastContact` but carries no commit index. A
  restarted follower learns that its entries are committed only from
  the next append request, hence the commit-versus-last-entry check.
* On a restarted node elected leader, the commit index stays 0 until
  the no-op entry of its own term is committed. Without the same
  commit check on the leader, a just-elected leader reported caught up
  on its restored snapshot, and its pass could prune the copy of a list
  added after that snapshot. The leader is now held to the same check
  as a follower.
* `AppliedIndex` counts the entries sent to the FSM goroutine, not
  those it has applied. The FSM records the index of the last command
  it applied, or of the snapshot it restored
  (`apps/skoed/internal/cluster/fsm.go`). The FSM sees only commands,
  so the no-op and configuration entries after that index are skipped
  by reading their type from the log store.
* hashicorp/raft exposes neither the commit index of the leader nor
  that of the last append request it received, so `CaughtUp` compares
  the commit index with the node's own log. Checking it against the
  leader would need a round trip to the leader, which this fix does not
  add. The startup-readiness feature designs its own leader-commit
  check and does not rely on `CaughtUp`.

## Consequences

* An Adblock list with a header loads its rules only, with or without a
  byte order mark.
* Deleting a URL list removes its file on every node when the deletion
  is applied, and a restarted node no longer asks the leader for a list
  deleted since its last snapshot.
* A node that never hears from a leader no longer copies, prunes or
  seeds copies of legacy lists in the worker. Its filtering is not
  affected: the engine reads the copies already on disk, and `main`
  seeds legacy copies at start.
* A follower whose log is behind the deletion (stopped before it) can
  still ask for the list once: its first commit index from the leader
  is capped at its own last entry. The next entries remove the list.
* Since `CaughtUp` checks the node's own log, not the leader's, it can
  be true on a node that has only part of the log:
  * a follower catching up in batches (64 entries per append request
    at most) has its commit index set to the last entry of each batch,
    so between two batches it is caught up on a partial configuration;
  * a node that installs a snapshot from the leader has a commit index
    of 0 until the next append request, so it is not caught up then,
    but the same batch case follows.

  A pass in that window can prune the copy of a list that the next
  batches add again, and ask the leader for a list that they delete
  (one "leader answered 404" line). The node then copies the pruned
  list again from the leader. No domain is blocked that the
  configuration does not block: the engine reads a copy only for a list
  in the replicated state.
* Under a constant stream of writes, the node's log can be ahead of its
  commit index at the moment of a pass, on the leader as on a follower;
  the pass is then skipped and the next one (1 s in test mode, 10 s in
  production, or after the next apply) tries again.
* If the log store cannot return an entry between the FSM's index and
  the commit index (`GetLog` fails, e.g. the entry was compacted into a
  snapshot), `CaughtUp` stays false until the FSM applies the next
  command. This needs a snapshot taken after non-command entries the
  FSM never saw, with no command since; we expect it to be rare.
* `Restore` sets the FSM's index from the newest snapshot of the store.
  At start, hashicorp/raft falls back to an older snapshot when the
  newest cannot be restored; the index is then too high, and the
  commands between the two snapshots are not checked. The node has lost
  those commands either way, since the log before the newest snapshot
  is compacted.
* A snapshot `Restore` (a leader installing a snapshot on a follower
  that is too far behind) does not go through `Store.Apply`, so it does
  not report removed lists. The copies of lists absent from the
  snapshot are removed by `Prune` on a later pass, after the one-minute
  grace from when they were written.
* The deletion now builds the filter engine twice: once for the apply,
  and once because `Cache.Remove` notifies the cache listeners.
* A download in flight when the deletion is applied (a follower's copy
  from the leader, or the leader's refresh) can write the file again
  after `Cache.Remove`. That copy is removed by a later `Prune`, after
  the one-minute grace.
* The exception is for this fix only. It does not lift Rule 5 for any
  other work.

## Related hypotheses

None.

## Affected features

* `apps/skoed/internal/filter/engine.go` — `detectFormat`
* `apps/skoed/internal/cluster/store.go` — `Store.Apply`,
  `OnBlocklistsRemoved`
* `apps/skoed/internal/cluster/raft.go`, `cluster.go`, `fsm.go` —
  `CaughtUp` and the index applied by the FSM
* `apps/skoed/internal/blocklistcache/cache.go` — `Cache.Remove`
* `apps/skoed/internal/blocklistsync/worker.go` — `New`, `pass`
* Blocklist management (`specs/functional/blocklist-management.feature`)
  and M50 blocklist content distribution
  (`specs/functional/blocklist-content-distribution.feature`)
* `AGENTS.md` Rule 5 — the rule excepted here
