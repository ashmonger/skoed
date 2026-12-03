---
x-tsid: TS-DnsStartupReadiness
x-fsid-links:
  - FS-DnsStartupRefusesUntilReady
  - FS-DnsStartupFilteredAfterKill
  - FS-DnsStartupFilteredAfterRejoin
  - FS-DnsStartupAllRulesApplyFromFirstAnswer
  - FS-DnsStartupMissingListDoesNotBlockForever
  - FS-DnsStartupWholeClusterRestart
  - FS-DnsStartupStateVisible
---

# TS-DnsStartupReadiness — refusing DNS queries until a node has loaded its lists

Status: validated by the UoR on 2026-12-03 (revision 5, with the
decisions of § 12).

Functional spec: `specs/functional/dns-startup-readiness.feature`
(validated 2026-12-03). Target release: to be set by the UoR. Design
choices: § 12, each decided by the UoR on 2026-12-03. The sections below
describe the decided option and name the question.

Prerequisites. This spec is written against the code as it will be
once two branches under review are merged, in this order:

* `fix/rebuilddns-race` (HEAD 8187e3d,
  `decisions/20261202-DirectFixRebuildDnsRace.md`). It moves the DNS
  wiring of `main` into `dnsWiring` (`cmd/skoed/dnswiring.go`), with
  `Boot`, `Rebuild` and `Shutdown` holding one mutex. § 4 adds to
  `dnsWiring` and not to the `rebuildDNS` closure of origin/master.
* The blocklist fix, being rebuilt as `fix/blocklist-format-delete`
  (previous version e59b69b, branch `fix/blocklist-format-and-delete`).
  It adds the index the FSM has applied (`fsm.applied`) and
  `Cluster.CaughtUp`, used by `blocklistsync`. This spec uses
  `fsm.applied` (§ 2.4, § 2.5) and does not use `CaughtUp` for
  readiness (§ 1.4). If that branch does not merge first, the
  implementation of this spec brings `fsm.applied` with it.

TS-DnsOverloadProtection is implemented on origin/master
(`internal/dns/reader.go`, `admission.go`, `refused.go`); § 3 reuses its
refusal function, `refuseInPlace`, on every transport.

Raft references are to hashicorp/raft v1.8.0 and raft-boltdb/v2 v2.4.2,
the versions in `apps/skoed/go.mod`. Line numbers of skoed files are on
e59b69b for `internal/cluster` and on 8187e3d for the rest, unless
stated.

## 1. Context

### 1.1 What the report shows

The 5-node run of 2026-11-26 (demos/perf-5node-lxc/REPORT.md):

* T8: a wiped follower that rejoined with a new token answered its
  first DNS query at 1.05 s, had caught up at 2.06 s, and blocked only
  from 4.10 s. In between, it answered the sample blocked name NOERROR.
* T7: a restarted node answers DNS after 2.4 s, blocks after 2.3 s and
  has caught up after 10.8 s.
* Findings 2: nodes answer before their blocklists are loaded after a
  rejoin and after every OOM restart. The report does not show which
  state those nodes answered from.

### 1.2 Startup order today

`runDaemon` (`cmd/skoed/main.go`, with the `dnsWiring` of 8187e3d):

1. `cluster.New` opens the bbolt store (`OpenStore`), then starts Raft.
   `raft.NewRaft` restores the newest snapshot into the FSM,
   synchronously (`restoreSnapshot`, api.go:645-688). skoed's
   `fsm.Restore` replaces the bbolt file, which already holds the state
   the node had applied when it stopped, with the copy in the snapshot
   (`swapDB`, fsm.go). The entries after the snapshot are applied again
   only once a leader sends a commit index (§ 1.4).
   Snapshots are checked every 30 to 60 s (`SnapshotInterval = 30 s` in
   `newRaftNode`, raft.go:155; `randomTimeout` waits between one and two
   intervals, util.go:29-35, snapshot.go:76) and taken when 64 or more
   entries were written since the last one (`SnapshotThreshold = 64`,
   raft.go:154; snapshot.go:120). The restored copy can therefore miss
   any number of entries: all those written in the last 30 to 60 s, and
   the last 63 or fewer of a quiet period. A node that never took a
   snapshot restores nothing, and its bbolt file is current.
2. `blocklistcache.Open` reads the hash of every copy in
   `<data_dir>/blocklists`; `SeedLegacy` writes the copies of legacy
   URL lists.
3. `api.NewApp` builds a first filter engine without the copies
   (`filter.NewProfiled(snap)`) and subscribes `App.onApply` to every
   apply.
4. `App.SetBlocklistContent` rebuilds the engine with the copies on
   disk (`rebuildFilterIfChanged(true)`), synchronously. For 2.8M
   domains this takes seconds.
5. DHCP, the shadow YAML writer, the refresh scheduler, `blocklistsync`
   and the management API start.
6. `dnsWiring.Boot` builds the handler from a fresh snapshot and starts
   the plain UDP/TCP server, the DoH/DoT/DoH3 listeners and DNSCrypt.
   From here the node answers every query. Before this step the DNS
   port is not bound.

### 1.3 Why each case answers unfiltered

* **Rejoin with no data** (T8). At step 6 the bbolt store is empty: the
  joining node has not received the leader's snapshot yet. The node
  answers with no list, no allowlist and no local DNS entry. When the
  snapshot arrives (`fsm.Restore` → `onApply`), the configuration is
  there but the URL lists have no copy; `blocklistsync` then copies them
  from the leader and the engine is rebuilt (`Cache.OnChange`). Only
  then does the node block.
* **Restart or kill.** The copies on disk are in the engine before
  step 6, but the configuration is the one of the restored snapshot
  (step 1) until a leader sends the commit index (T7: 10.8 s). A
  blocklist added after that snapshot is missing: its domains are
  answered NOERROR. An allowlist entry or a local DNS entry added after
  it is missing too (FS-DnsStartupAllRulesApplyFromFirstAnswer).
* **Whole-cluster restart with no leader.** Same as a restart, with no
  end: no node applies the entries after its snapshot until a leader is
  elected and sends a commit index. With a leader elected, the cluster
  still does not recover when its snapshots lack a URL list and the
  list's URL is unreachable. A copy loaded from disk at start has a zero
  `writtenAt`, so the one-minute grace of `Cache.Prune`
  (`internal/blocklistcache/cache.go:345`) does not protect it. The
  first sync pass (`internal/blocklistsync/worker.go:147`) runs on the
  configuration of the restored snapshot, finds no such list in it, and
  deletes the copy. Every node deletes its copy of "ads" that way, the
  leader answers 404 to the copy requests of the followers, and the
  list server answers 503, so no node gets the list back once the
  entries are applied.

### 1.4 Why "caught up" is not a readiness signal

The first draft made a node ready once `Cluster.CaughtUp()` (e59b69b,
raft.go:305-331) was true. The review showed three cases where it is
true before the node holds the cluster's state:

* **A joining node during the snapshot transfer.** Heartbeats carry no
  `LeaderCommitIndex` (replication.go:388-395). `appendEntries` still
  answers success and calls `setLastContact()` (raft.go:1601-1602), and
  the transport runs heartbeats on a fast path that works while an
  `InstallSnapshot` RPC is blocking (`SetHeartbeatHandler`,
  api.go:627-630). On a fresh node, `LastIndex() = 0` and
  `CommitIndex() = 0`, so `commit < LastIndex` is false and
  `CaughtUp` is true at the first heartbeat, with an empty store.
  `installSnapshot` never sets the commit index (raft.go:1837-1976; it
  sets `lastApplied` and `lastSnapshot` only, raft.go:1954-1957).
* **A follower catching up in batches.** Each `AppendEntries` carries at
  most `MaxAppendEntries = 64` entries (config.go:335), and the follower
  sets its commit index to `min(LeaderCommitIndex, lastNewIndex)`
  (raft.go:1558, 1589-1592). After each batch, commit equals the last
  entry the follower has, and `CaughtUp` is true while later batches
  are still on their way.
* **A leader elected after a restart.** The commit index is not
  persisted and starts at 0. A new leader commits only entries at or
  after the first index of its term (`setupLeaderState`,
  raft.go:456-459; commitment.go:100), so until its no-op commits, its
  commit index is 0 or the value it had as a follower. `CaughtUp` skips
  the contact check on a leader, so it is true at once.

The gate opens once and never closes (§ 2.1), so any of these lets the
node answer with a partial configuration, which
FS-DnsStartupFilteredAfterRejoin and FS-DnsStartupWholeClusterRestart
forbid. § 2.4 replaces this with a read index obtained from the leader.

## 2. Readiness state

### 2.1 States

One state per process, kept in memory only:

| State | DNS queries | Reported as |
|---|---|---|
| `starting` | refused (§ 3) | `dns_state: "starting"` |
| `ready` | answered as today | `dns_state: "ready"` |

The process starts in `starting`. It moves to `ready` once, when the
conditions of § 2.2 hold, and never goes back: a list added, refreshed
or lost while the node runs does not make it refuse queries (non-goal
of the functional spec, "Changing what a running node answers while it
refreshes a list"). A node that joins through the web UI resets its Raft
state in the same process (`Cluster.ResetRaftForJoin`); it stays `ready`
and keeps answering with its standalone state until the leader's state
arrives, as today (non-goal). A node still `starting` when it is reset
becomes `ready` on R1, R2 and R4 alone, since it answers from its
standalone state like a ready one (§ 2.4, "R3 by start mode").

### 2.2 Conditions

The node moves to `ready` when all of these hold at one evaluation
(§ 4.5):

* **R1 — the DNS handler is installed.** `dnsWiring.Boot` has installed
  the handler on every DNS server it starts (§ 4.3).
* **R2 — no replicated change is being processed.** Every subscriber
  has finished the last entry or snapshot the FSM applied (§ 2.5).
  Without this, the evaluation could run between the moment the FSM
  applies the leader's snapshot and the moment `App.onApply` rebuilds
  the engine and the handler from it, which is the T8 case.
* **R3 — the local state is the one to answer with** (§ 2.4).
* **R4 — every list that can be loaded is loaded**, or its wait has
  ended (§ 2.6).

**Order of evaluation.** `check` (§ 4.5) runs on the ticker goroutine,
from `afterBuild` and from `OnFilterRebuilt` while the FSM goroutine
keeps applying entries, so the conditions are read at different
moments. It reads them in this order: R1; then R3, which returns the
value `a` of `fsm.applied` it used (§ 2.4); then R2 against `a`; then
the engine in use, for R4. Reading R2 before R3 would let the gate open
with an engine one command behind: R2 reads `notified` = `applied` =
c-1; the FSM raises `applied` to c, the last command at or below T, and
starts an `onApply` that rebuilds the engine for seconds; R3 then reads
`applied` = c and holds. With R3 first:

* when R3 holds through T, R2 is `notified ≥ a`
  (`Cluster.NotifiedThrough(a)`, § 2.5): every entry up to `a` has gone
  through `onApply`, and (a, T] holds no command, so the engine and the
  handler in use reflect every command up to T, whatever the FSM does
  after `a` was read;
* when R3 holds through the 20-second bound, or at once (bootstrap, or
  the reset flag of § 2.4),
  there is no T, and R2 is `SubscribersCurrent()` (§ 2.5): no apply was
  in progress when `notified` was read.

The engine is read after R2, so it is the engine built for `a` (or for
the entry R2 saw) or for a later entry, never an earlier one.

Every evaluation also records, whatever R1, R2 and R3 are, the lists
that R4 waits for and the time each was first seen (§ 2.6), so the
60-second wait of a list starts when the node first sees it missing,
not when R3 holds.

The allowlists and the local DNS entries need no condition of their
own: they are part of the replicated configuration, and R2 and R3 make
sure the engine and the handler in use were built from the state R3
accepts.

### 2.3 Local state at start (OQ-1)

R3 can let a node answer from its local state when no leader is
reachable (§ 2.4). That state must be the one the node had when it
stopped, not the older copy in its last snapshot (§ 1.2, step 1): the
copy can lack a blocklist added after it, whose domains would then be
answered NOERROR, which FS-DnsStartupWholeClusterRestart forbids, and
can lack "extra", which FS-DnsStartupMissingListDoesNotBlockForever
expects in the configuration.

With the decided option of OQ-1 (B), skoed keeps its bbolt file at
start and records in it which entry it reflects:

* **Applied index in the store.** `Store.Apply(raw []byte, index,
  term uint64)` writes `applied_index` and `applied_term` (8 bytes
  each, big endian) in `bucketMeta`, in the same bbolt transaction as
  the command. When the command fails, its transaction is rolled back
  and a second, separate transaction writes the two keys alone, so the
  entry is not applied again on this node. A command that fails because
  of its payload and the store fails the same way whenever it is
  applied, so not applying it again changes nothing. A command that
  fails because of the environment does not: `applyCertRotation` and
  `applyRotateNodeCert` write certificate files from inside the
  transaction (store.go:1614-1640, 1646-1673), so a disk error can leave
  the CA file new and the leaf old while the transaction is rolled back,
  and the second transaction still moves `applied_index` past the entry.
  That entry is then never applied again on this node, where today a
  restart applies again every entry after the snapshot (§ 9). A crash
  between the two transactions leaves the failed command to be applied
  again at the next start.
* **Skip what the store already holds.** `fsm` keeps the stored index
  in memory (`persisted atomic.Uint64`). `fsm.Apply` of an entry whose
  index is at or below `persisted` does not touch the store and does
  not call `onApply`.
* **Decision at start.** `newRaftNode` reads `applied_index` (I) and
  `applied_term` from the open store, the index (S) and term of the
  newest snapshot from `snaps.List()`, and the log store. One branch
  applies:
  1. No Raft state (`hasRaft` false: new node, wiped Raft directory):
     the keys are deleted and `persisted` is 0, as in
     `ResetRaftForJoin`. The bbolt file can outlive its Raft state:
     the cluster restore of `docs/src/operations/backup-restore.md`
     ("Cluster restore") re-joins nodes that keep their `skoed.db`, and
     a hot backup restores `skoed.db` alone. Keeping I there would skip
     the first I entries of a new Raft history.
  2. Raft state, keys absent (a store written by a previous version):
     the restore stays on, as today.
  3. Raft state, and the history check fails: the restore stays on, as
     today. The check passes when the entry at I is in the log store
     with term `applied_term`, or when I = S and the snapshot's term is
     `applied_term`; otherwise it fails: the store cannot be checked
     (entry I compacted), or it comes from another Raft history and the
     terms differ. The check does not detect every `skoed.db` from
     another Raft history: a new cluster starts at term 1 and a quiet
     cluster stays at a low term, so two histories can have the same
     term at I. The documented procedures do not produce such a file:
     the restore of `docs/src/operations/backup-restore.md` replaces the
     whole data directory, Raft directory included, with a cold backup,
     and a hot backup is a `skoed.db` taken from a node of the node's
     own cluster. OQ-14 asks whether a per-history ID is added.
  4. Raft state, history check passed, I ≥ S: the restore is skipped
     (`cfg.NoSnapshotRestoreOnStart = true`), and `applied`, `notified`
     and `persisted` start at I.
  5. Raft state, history check passed, I < S: the restore is skipped
     when every entry in (I, S] is in the log store and none is a
     `LogCommand`, with `applied`, `notified` and `persisted` at I;
     otherwise it stays on. I < S is normal and harmless: the snapshot
     index is the FSM index of hashicorp/raft, which also counts
     barriers and configuration entries that the skoed FSM never sees
     (hashicorp/raft fsm.go:96-117, 218-220).
  6. No snapshot (S = 0) with Raft state and the history check passed:
     branch 4.
* **What Raft does then.** With the option set,
  `tryRestoreSingleSnapshot` returns true without calling the FSM
  (api.go:692-694, config.go:229-233), and `restoreSnapshot` still sets
  `lastApplied` and the configuration from the snapshot metadata
  (api.go:657-678). Raft therefore sends the entries S+1 and later to
  the FSM again once a leader sends a commit index; those up to I are
  skipped, the others applied.
* **Restore.** `fsm.Restore` (a snapshot installed by the leader, or the
  start-time restore when the option is off) sets `persisted` to the
  `applied_index` of the restored file, or to the snapshot index when
  the file has none (a snapshot taken by an earlier version), and
  `applied` and `notified` to the snapshot index as e59b69b does.
* **Reset for a join.** `ResetRaftForJoin` deletes `applied_index` and
  sets `persisted` to 0 before it creates the new Raft node: the new
  cluster's indexes are unrelated to the old ones.

**Why entries are skipped rather than applied again.** Re-applying the
entries S+1 to I on a store that already reflects I is not idempotent
(`Store.applyTx`, store.go:234-937):

* `CmdAuditAppend` allocates a new `_seq` and writes a second row
  (store.go:939-975).
* `CmdProfilePauseSet` and `CmdPauseHistoryAppend` prepend a second
  history entry (`appendPauseHistory`, store.go:1948-1966).
* `CmdCertRotation` and `CmdRotateNodeCert` write certificate files
  outside the store (`applyCertRotation`, store.go:1614-1640): an older
  certificate is written again before the newer one.
* `CmdBlocklistSetEnabled`, `CmdTokenConsume`, `CmdProfilePauseSet` and
  `CmdProfilePauseClear` fail when their target was deleted or the
  token consumed since; the failure changes nothing.
* The other commands put or delete keys with values from their payload
  (`CmdBlocklistUpsert` keeps the stored content fields,
  `keepStoredContent`). Applied again in order, they end in the same
  state, but each intermediate state is an older configuration: after
  `CmdAllowlistAdd` then `CmdAllowlistRemove` of a domain, the domain is
  allowed again until the remove is applied again. On a node that is
  already answering (R3 reached through the 20-second bound), the
  engine is rebuilt from each of those states (`onApply`).

**Effect on `CaughtUp`** (`blocklistsync`). Its scan runs from the
commit index down to `fsm.applied` and reads each entry from the log
store (e59b69b, raft.go:324-329). Entries up to S are compacted, so
`applied` must start at I; left at 0, the scan reads a compacted entry
and `CaughtUp` stays false.

**Crash between a snapshot install and its restore.** `installSnapshot`
saves the snapshot (S) before the FSM restores it (raft.go:1928-1944).
A node killed in between has I < S with commands in (I, S] that its log
store does not hold (they came in the snapshot), or an empty store, so
the start-time restore stays on (branch 5 or 3) and the node starts from
the snapshot, as today. For a joining node, § 2.4 ("Start mode") also
applies.

**Copies deleted by the first sync pass.** Every branch that keeps the
start-time restore (2, 3, and 5 with commands in (I, S]) starts from a
configuration that can lack a URL list added after the snapshot. The
first sync pass then deletes the copy of that list on disk, as in the
whole-cluster restart of § 1.3: `Cache.Prune` keeps only the lists of
the store, and a copy loaded at start has no `writtenAt` to protect it.
When the list's URL is unreachable and every node did the same, no node
can get the list back. This is an implementation constraint on those
branches, not a new decision: the copies on disk must survive until the
node has applied the entries after its snapshot, for instance with no
prune before R3 holds.

**The snapshot copy.** The state a node starts from after a rejoin, and
`persisted` after a restore, come from the bbolt copy in a snapshot.
That copy is made today without a read transaction while the FSM keeps
applying (§ 9); OQ-12 decides whether this feature fixes it.

### 2.4 Leader read index (R3) (OQ-2)

R3 compares what this node has applied with what the leader had
committed when asked, so a partial state never satisfies it.

**Leader side.** `Cluster.ReadIndex(timeout)` returns an error unless
the node is the leader. It calls `raft.Barrier(timeout)`
(api.go:907-927). A barrier is a log entry (`LogBarrier`): it commits
only once a quorum stores it in the leader's current term, which also
commits every earlier entry and the leader's no-op (commitment.go:100),
and its future completes once the leader's FSM goroutine has processed
every earlier entry (raft.go:1366-1369; hashicorp/raft fsm.go:92-117),
which can include an engine rebuild of several seconds. The `timeout`
of `Barrier` bounds only the enqueue on `applyCh` (api.go:913-927), so
`ReadIndex` waits for `future.Error()` in a goroutine and selects on it
and on its own 2-second timer: on the timer, it returns an error (the
503 below) and the goroutine ends when the future completes. A deposed
leader that does not know it yet cannot commit the barrier; its future
fails when it steps down (after `LeaderLeaseTimeout`, 500 ms by default)
or the timer fires first. After the barrier, `ReadIndex` returns
`CommitIndex()`, which is at least the barrier's index and so at least
every index committed before the call.

Peers reach it with `GET /api/v1/cluster/_internal/read-index`
(authenticated by `X-Cluster-Secret`, as
`/api/v1/cluster/_internal/blocklists/{id}/content`, app.go:1083-1085):

* 200 `{"read_index": <n>}`;
* 401 for a missing or wrong secret;
* 409 when this node is not the leader;
* 503 when the barrier fails or times out.

**Follower side.** `Cluster.FetchReadIndex(ctx)`:

* on the leader itself, `ReadIndex(2 s)`;
* otherwise a GET to `LeaderAPIAddress()` with `PeerHTTPClient()` and
  the cluster secret, as `blocklistsync` does (worker.go:180-196),
  with a 3-second timeout. With no known leader or no cluster secret
  yet, it returns an error without a request.

**Applied through an index.** `Cluster.AppliedThrough(t) (a uint64,
ok bool)` reads `fsm.applied` once, returns it as `a` (§ 2.2, order of
evaluation), and `ok` is true when:

1. `raft.CommitIndex() >= t`. hashicorp/raft sets a follower's commit
   index to `min(LeaderCommitIndex, getLastIndex())` (raft.go:1591),
   not to the last entry of the request. It still means every entry up
   to `t` in this node's log came from the current leader: the leader
   moves `nextIndex` back until the follower accepts a `PrevLogEntry`
   whose term matches (raft.go:1494-1520), and the follower truncates
   its log from the first entry whose term differs (`DeleteRange`,
   raft.go:1525-1546) before it stores the new ones. A request with a
   commit index and no entries has its `PrevLogEntry` at the leader's
   last index, which is at or above that commit index, and heartbeats
   carry no commit index (replication.go:388-395). `t` is committed
   on the leader, so by Leader Completeness the entries up to `t` are
   the cluster's committed entries;
2. `raft.AppliedIndex() >= t` (entries sent to the FSM goroutine);
3. no entry of type `LogCommand` in `(a, t]` (the FSM sees only
   commands; the same scan as e59b69b raft.go:324-329, bounded by `t`
   instead of the commit index).

**Start mode.** `hasRaft` (`raftStateExists`, main.go:139, 993-1002) is
true as soon as `raft-log.bolt` or `raft-stable.bolt` is not empty.
`newRaftNode` creates both (raft.go:106-113) before it binds the Raft
transport (raft.go:139-141) and calls `NewRaft` (raft.go:169), and the
files are not empty once created: bbolt writes its first pages when it
creates a file, and raft-boltdb then adds its buckets
(`raftboltdb.New` and `initialize`, raft-boltdb bolt_store.go:80-104,
107-123). A joining node that stops after that point and before it has
the cluster's state starts again "with Raft state": an OOM kill as in
Findings 2, a service restart, a crash during the snapshot transfer, or
a Raft address still not assigned after the 60 s of `bindwait.Retry`
(bindwait.go:28-31), which makes `cluster.New` fail and `runDaemon` end
with `log.Fatalf` (main.go:172-174). At the next start,
`joinExistingCluster` is not run again (main.go:181), and with `hasRaft`
alone the node would answer after 20 s from an empty or partial store.

The mode is therefore a node-local key, `skoed_start_mode`, in the
Raft stable store (`raft-stable.bolt`, through the `StableStore`
`Get`/`Set` of raft-boltdb). This store is not replicated and not part
of a snapshot, and it is removed with the Raft state by
`ResetRaftForJoin` (cluster.go:256-268) and by a wiped data directory.
`newRaftNode` sets the key before the node can receive an entry or a
snapshot, in this order:

1. open the stable store (before the log store, the reverse of
   raft.go:106-113) and read the key;
2. open the log store and the snapshot store. Opening the log store
   creates its buckets and no entry;
3. when the key is absent, set it:
   * `opts.Bootstrap` (`wantBootstrap`): `established`;
   * `opts.ResetForJoin` (set only by `ResetRaftForJoin`, the web UI
     join): `established` (see "A node that joins through the web UI"
     below);
   * the log store has entries (`LastIndex() > 0`, raft-boltdb
     bolt_store.go:151) or a snapshot exists (`snaps.List()` not empty,
     hashicorp/raft file_snapshot.go:226): `established`. This is a
     node that ran a previous version and took part in a cluster: it
     holds at least the configuration entry of its bootstrap or join,
     or a snapshot that holds it;
   * otherwise: `joining`. This covers a new node, a wiped node, and a
     node stopped after its Raft files were created and before it
     received an entry or a snapshot, on this version or on a previous
     one (§ 7.2).

   A failed write of the key makes `newRaftNode` fail, as a failed
   open of a store does;
4. bind the Raft transport (`bindwait.Retry`, or the TLS stream layer
   created by the caller) and call `NewRaft`.

Entries and snapshots reach the node only after step 4, so a node
stopped at any point either has no entry, no snapshot and the key
`joining` or absent (it starts `joining`), or has the key. A key
present is the mode, whatever the log store holds.

Two windows of this sequence are accepted:

* A bootstrap node stopped between step 3 and `BootstrapCluster`
  (raft.go:186-196), killed or with a Raft bind that fails, restarts
  with `hasRaft` true, so `wantBootstrap` is false (main.go:139-140):
  it never bootstraps, and as an `established` node with no leader it
  answers after 20 s from its empty store. Today it answers at once
  from the same empty store, so this is no worse.
* A node killed in the few milliseconds between the creation of the
  stable store (step 1) and the write of the key (step 3) has no key,
  no entry and no snapshot, so it starts `joining` and refuses without
  a bound, where today it answers. The window is short, and such a
  node's Raft state is already unusable (no bootstrap, no join).

The readiness tracker sets the key to `established`
(`Cluster.MarkEstablished`) when R3 holds through T. The write is a
bbolt transaction with an fsync (`Set`, raft-boltdb
bolt_store.go:260-273), and `check` can run on the FSM goroutine
(§ 4.5), so `check` only records that the write is due and opens the
gate; the tracker goroutine writes the key (§ 4.5). A failed write is
logged. A node reaching R3 through the 20-second bound does not set
it; it is `established` already.

**A node that joins through the web UI.** The join handler calls
`ResetRaftForJoin` before it sends the join request to the leader
(e59b69b `internal/api/handlers/cluster.go:310`, then :315-336).
`ResetRaftForJoin` removes the stable store, the log store and the
snapshot directory (cluster.go:256-268) and calls `newRaftNode`
(cluster.go:294) with `ResetForJoin`, so the key is set to
`established` (step 3). With `joining` instead, a join that the leader
rejects (wrong or consumed token, 403, :329-333) or that cannot reach
the leader (:320-323) would leave the node in no Raft configuration,
with no T to fetch, and at its next start (`hasRaft` true,
`joinExistingCluster` not run, main.go:181) it would refuse without a
bound, where today it answers from its standalone store.

With `established`, the reset node keeps answering from its standalone
state in that process (§ 2.1). After a restart, it waits up to 20 s for
a read index from a reachable leader, then answers from its store:
the standalone state, or the leader's state once its snapshot was
restored (`fsm.Restore` replaces the whole bbolt file) with the entries
applied after it. This is the guarantee of every `established` node.

**R3 by start mode.** The tracker (§ 4.5) asks for T once per second
until one call succeeds, keeps the result as T, and does not ask again.

| Start mode | Cases | R3 holds when | Bound |
|---|---|---|---|
| bootstrap (`wantBootstrap`) | new single-node cluster | at once | — |
| `established` | restart, kill, whole-cluster restart of a node that reached R3 through T once, that bootstrapped its cluster, that was reset for a join from the web UI, or that ran a previous version and has log entries or a snapshot | T is known and `AppliedThrough(T)`, or 20 s have passed since the process started | 20 s |
| `joining` | new node, wiped node that rejoins, and a joining node restarted before it reached R3 through T | T is known and `AppliedThrough(T)` | none (OQ-4) |
| any mode, after `ResetRaftForJoin` in this process | a node still `starting` that is joined from the web UI | at once | — |

`ResetRaftForJoin` sets a flag on `Cluster` (`ResetForJoinDone()`)
before it creates the new Raft node. R3 reads that flag before it reads
T, and holds at once when it is set, as in bootstrap mode; no write of
`established` is due, since the reset already set the key (§ 2.4, step
3). Otherwise a T fetched from the node's old single-node cluster, or a
fetch still in flight, would be compared with the new Raft node, whose
`fsm` starts at `applied` 0: `AppliedThrough(T)` could then hold once
the node has applied T entries of the new cluster, whatever the new
cluster's state. R1, R2 (on the new `fsm`, through
`SubscribersCurrent()`) and R4 still apply.

**A joining node restarted before it has joined.** `runDaemon` starts
`joinExistingCluster` only when `hasRaft` is false (main.go:181), so a
restarted joining node does not send its join request again. This is
the behavior today, and the marker does not change it:

* if the leader had already added it (`AddVoter` returned), the leader
  keeps replicating to it, it receives the snapshot and the entries,
  reaches T and becomes ready;
* if the leader had not added it (killed before or during the join
  request), it is not in the Raft configuration and no leader contacts
  it. Today it then answers from an empty store forever; with the
  marker, it refuses forever and logs every 60 s (§ 5.1). OQ-13 decides
  whether the join is retried.

**How each case of § 1.4 is closed.**

* Joining node during the snapshot transfer: the cluster secret is in
  the replicated state, so no T can be fetched before the snapshot is
  restored; and T, once fetched, is above the snapshot index (the
  barrier is a later entry), so `AppliedThrough(T)` needs the entries
  after the snapshot and a commit index from the leader.
* Batches: T is fixed when fetched; `CommitIndex() >= T` holds only
  once the batch holding T is stored and a later `AppendEntries`
  carries a commit index of at least T. The leader sends one at least
  every `CommitTimeout` (50 ms, config.go:334; replication.go:169).
* Leader after a restart: `ReadIndex` returns only after the barrier
  commits in the leader's term, which needs a quorum; until then the
  node stays `starting`, or answers after the 20-second bound.

**An `established` node does not wait for a leader without a bound.**
In a whole-cluster restart with no leader
(FS-DnsStartupWholeClusterRestart) and on a follower that cannot reach
the leader (FS-DnsStartupMissingListDoesNotBlockForever), no T is
fetched; after 20 s the node answers from its local state, which with
§ 2.3 is the state it had applied when it stopped. Entries that were
committed but not applied on this node before it stopped, or committed
while it was down, are missing until a leader is reachable (§ 9).

**An `established` node waits for the leader when one is reachable**,
so that entries committed while it was down apply from the first answer.
Fetching T takes one peer API round trip and one barrier once the node
knows the leader (first `AppendEntries` after the start); 20 s leaves
time for an election when the stopped node was the leader, and 10 s of
the 30-second bound of the functional spec.

**A `joining` node may have nothing, or a partial state, to answer
with** until it has applied T, so it waits for R3 without a bound. If its
join request fails, `joinExistingCluster` ends the process with
`log.Fatalf`, as today (main.go:181-187). The case of a node admitted by
the leader that then loses it is OQ-4.

**Cost.** One barrier entry in the Raft log per starting node (plus one
per failed attempt that reached the leader). It is not given to the
skoed FSM (fsm.go:135-139 of hashicorp/raft) and counts toward the
snapshot threshold like any entry.

**Interaction with the blocklist fix.** `blocklistsync` keeps using
`CaughtUp` (e59b69b) for its own pass; this spec does not change it.
A node with every copy on disk needs no pass of `blocklistsync` to be
ready (R4 counts the copies on disk), and `main` already seeds the
legacy copies at start (step 2 of § 1.2).

### 2.5 Processed entries (R2)

`fsm.applied` (e59b69b) is stored before `onApply` runs, so the FSM can
report an entry as applied while `App.onApply` is still rebuilding the
engine for it. A second index in `fsm`:

```
notified atomic.Uint64
```

* `Apply`: `applied` is raised to `log.Index` before `onApply`, and
  `notified` after `onApply` returns. When `store.Apply` fails or the
  entry is skipped (§ 2.3), `onApply` is not called and both are raised
  at once. "Raised" means stored only when larger (a compare-and-swap
  loop): when the start-time restore is skipped, both start at I and
  Raft sends the skipped entries S+1 to I again, which must not lower
  them.
* `Restore`: `applied` is set to the snapshot index before `onApply`
  (as e59b69b), and `notified` to the same value after `onApply`
  returns. A restore installs a snapshot past the node's own log, so
  the values do not go down.
* `newRaftNode` stores the same value in `applied` and `notified`: 0
  before `NewRaft` (as e59b69b does for `applied`, raft.go:119-123), or
  I when the start-time restore is skipped (§ 2.3). A Raft reset for a
  join creates a new `fsm` and a new Raft node (`ResetRaftForJoin`,
  cluster.go:250-300), so both start again together.

`Cluster.SubscribersCurrent()` reads `notified`, then `applied`, of the
current Raft node's `fsm`, and returns whether they are equal. For one
`fsm`, both only grow, and `applied` is never below `notified`;
equal values mean that no apply was in progress when `notified` was
read. `Cluster.NotifiedThrough(a)` returns whether `notified ≥ a`, for
the `a` that `AppliedThrough` returned (§ 2.2, order of evaluation).
`App` is one of the subscribers; its `onApply` rebuilds the engine
(`rebuildFilterIfChanged`) and calls `dnsWiring.Rebuild` before it
returns (app.go:587-615), so R2 means the engine and the handler in use
reflect the store up to the index R2 checked.

The readiness check runs after `notified.Store` (§ 4.5), through a hook
of `fsm` (`afterNotify func()`). A check made inside `App.onApply` would
always see R2 false, since `notified` is stored after `onApply`
returns.

Before `Boot`, `Rebuild` does nothing (8187e3d). `Boot` reads a fresh
snapshot, so its handler reflects every entry applied before it. If an
apply is in progress during `Boot`, R2 is false, and the `Rebuild` that
`onApply` makes after `Boot` returns brings the handler up to date
before R2 becomes true.

### 2.6 Lists (R4)

What "loaded" means for each kind:

| Kind | Source | Loaded when |
|---|---|---|
| Inline blocklist (`source.type: inline`) | replicated configuration (`bl.Domains`) | R3 holds (it is in the engine built from the configuration) |
| URL blocklist written by a version before M50 (no `content`) | replicated configuration (`bl.Domains`) | as inline |
| URL blocklist with a content version (`content.sha256` set) | this node's copy, `<data_dir>/blocklists/<id>.list` | the engine in use holds the domains of a copy of the list, of any version |
| URL blocklist never downloaded (`source.type: url`, no `content`, no `domains`) | none on any node | never; not waited for |
| Global, per-profile and shared allowlists, custom rules, categories, schedules | replicated configuration | R3 holds |
| Local DNS entries | replicated configuration (handler's `LocalResolver`) | R3 holds |

Disabled lists are ignored.

**An older copy counts as loaded.** `filter.ContentSource.Domains`
ignores the version and returns the copy the node holds, as on a
running node whose copy is out of date
(FS-BlocklistContentFollowerCannotReachLeader,
FS-BlocklistContentSurvivesRestartOffline). Waiting for the current
version would make a node with no leader refuse for 60 s after every
refresh it missed.

**A URL list with no content version is not waited for**: no node
holds content for it (its first download has not succeeded on the
leader), so the running nodes do not block with it either.

**The waited lists** are the enabled URL lists with a content version
for which the engine in use holds no copy. The engine records them when
it is built: `blocklistDomains` already learns from
`ContentSource.Domains` whether a copy exists (`ok`). A new method
`Engine.MissingContent() []string` returns those IDs, sorted.

**The 60-second wait.** At every evaluation, whatever R1, R2 and R3
are, the readiness check reads `MissingContent()` of the engine in use
and records the time it first saw each ID (`firstSeen`). Once 60 s have
passed since then, the list no longer holds back R4: the node logs it
(§ 5.1), and answers without it once the other conditions hold. The
engine keeps the list in `MissingContent()`; if a copy arrives later
(`blocklistsync`), the engine is rebuilt with it as today.

During the wait, `blocklistsync` copies the list from the leader when
the node is caught up (e59b69b). When neither the leader nor the URL is
reachable (followers never download from the URL; only the leader's
refresh scheduler does), nothing arrives and the wait ends after 60 s
(FS-DnsStartupMissingListDoesNotBlockForever).

### 2.7 Timeline of the scenarios

| Scenario | R3 | R4 | Expected `ready` |
|---|---|---|---|
| FS-DnsStartupRefusesUntilReady, FS-DnsStartupFilteredAfterKill (leader reachable, copies on disk) | T from the leader, then applied | at `Boot` | a few seconds after `Boot`, ≤ 20 s |
| FS-DnsStartupFilteredAfterRejoin (no data, 2.8M domains) | T after the snapshot is restored, then applied | after the copies from the leader and the engine rebuild (T8: 4.10 s) | T8 order of magnitude, < 30 s |
| FS-DnsStartupAllRulesApplyFromFirstAnswer | the entries are in the local state (§ 2.3); T from the leader | at `Boot` | as the first row, with the entries newer than the snapshot |
| FS-DnsStartupMissingListDoesNotBlockForever | 20 s (no leader) | "extra" seen missing at `Boot`, waited 60 s | about 60 s after `Boot`, < 90 s |
| FS-DnsStartupWholeClusterRestart | T once a leader is elected and its barrier commits, or 20 s after the start | at `Boot` | at `Boot` or 20 s after the start, whichever is later, < 30 s |
| FS-DnsStartupStateVisible | 20 s | "extra" seen missing at `Boot`, waited 60 s | `starting` at 10 s; `ready` at about 60 s after `Boot` |

## 3. Refusing queries while starting

Every transport sends the REFUSED response of TS-DnsOverloadProtection
§ 3.4, built by `refuseInPlace` (`internal/dns/refused.go`), so the
format is the same byte for byte, malformed cases included (QDCOUNT ≠ 1
or an unparsable question: QDCOUNT = 0 and no OPT; more than one OPT or
an additional section that cannot be walked: no OPT).

### 3.1 Plain UDP: in the admission reader

`admissionReader.ReadUDP` (`internal/dns/reader.go:44-64`) gets one more
case, before admission:

```
switch {
case n < dnsHeaderLen:        // miekg/dns rejects it, as today
case QR bit set:              continue  // never answered, as today
case !r.gate.Ready():         r.gate.refused.Add(1)
                              write REFUSED in place (refuseInPlace), continue
case !r.adm.admit():          overload refusal, as today
}
```

The readiness check comes before `admit()`, so a query refused while
starting takes no token from the bucket and is not counted in
`skoed_dns_overload_refused_total` (TS-DnsOverloadProtection § 6.1
already excludes these refusals). The bucket is full when the node
becomes `ready`. The in-flight cap plays no part while starting: no
UDP query reaches the handler.

The query is not unpacked, no goroutine is started for it, and it costs
what an overload refusal costs (TS-DnsOverloadProtection § 3.3).

The reader reads the gate through a pointer set when the `Server` is
created, so a listener restart by `ServerHolder.Rebuild` keeps it.

### 3.2 Plain TCP: in the TCP reader

miekg/dns calls the `DecorateReader` of a server for TCP connections as
well, one reader per connection (miekg/dns v1.1.73 server.go:561-590).
`Server.Start` sets it today only on the UDP servers
(`internal/dns/server.go:139-142`). The TCP servers get
`gate.decorateTCP`, a reader whose `ReadTCP`:

1. reads the message with the next reader (which allocates it, so
   nothing is shared between connections). `readTCP` returns a message
   of the length given by the 2-byte prefix, from 0 to 65535 bytes
   (server.go:686-708);
2. when the gate is ready, returns it, as today;
3. when the message is shorter than the 12-byte header or has QR = 1,
   returns it, as the UDP reader does (§ 3.1, reader.go:52-56):
   miekg/dns drops a message whose header it cannot read without a
   response (`serveDNS`, server.go:628-634), and its default
   `MsgAcceptFunc` ignores responses. `refuseInPlace` reads the header
   bytes (`pkt[2]`, `pkt[3]`, `pkt[4:12]`, refused.go:25-27), so a
   shorter message would panic, and `serveTCPConn` has no `recover`
   (server.go:561-603): one TCP packet would end a starting node;
4. otherwise counts the refusal, writes the 2-byte length and
   `msg[:refuseInPlace(msg)]` to the connection, and returns an error,
   so miekg/dns stops reading and closes the connection
   (server.go:587-590). miekg/dns v1.1.73 logs nothing when `ReadTCP`
   returns an error.

Closing after one REFUSED bounds the work per connection while
starting; a client that sends several queries on one connection reopens
it, and the next query is refused or answered. The write happens on the
connection's own goroutine, before miekg/dns writes anything else on
it.

### 3.3 DoH, DoT, DoH3 and DNSCrypt: in a handler wrapper

These transports have no reader that sees the packet before the HTTP or
TLS server unpacks it, so the refusal is made in front of the handler:

```
type gatedHandler struct { next dns.Handler; gate *Readiness }

func (h *gatedHandler) ServeDNS(w dns.ResponseWriter, r *dns.Msg) {
    if h.gate.Ready() {
        h.next.ServeDNS(w, r)
        return
    }
    if r.Response {
        return // QR=1: never answered, as on UDP and TCP
    }
    h.gate.refused.Add(1)
    buf, err := r.Pack()
    if err != nil {
        return // no response, as for a query the handler cannot read
    }
    _, _ = w.Write(buf[:refuseInPlace(buf)])
}
```

The query is packed again and goes through the same function as on
UDP and TCP, instead of `SetRcode`/`SetReply`, which copy `Question[0]`
whatever QDCOUNT is and keep every OPT record. The question of a packed
message is never compressed (it is the first name), so the only
malformed case that can differ from UDP is a question name with a
compression pointer that miekg/dns managed to unpack; it is answered
with the question copied. Every ResponseWriter of these transports
implements `Write` (`encrypted.go:298`, `:459`, `dnscrypt.go:133`).
Over DoH the response is HTTP 200 with that message, as for any other
DNS answer.

### 3.4 Byte-comparison test

A unit test in `internal/dns` sends each of these queries through the
UDP reader, the TCP reader and `gatedHandler` (with a recording
ResponseWriter) while the gate is not ready, and compares the three
responses byte for byte with the bytes TS-DnsOverloadProtection § 3.4
specifies:

* one question, no OPT; one question, one OPT with DO set; one OPT with
  options; EDNS version 1;
* QDCOUNT = 0; QDCOUNT = 2;
* two OPT records; an answer record in the query (ANCOUNT = 1);
* QR = 1: no response on the three paths, and nothing counted;
* runts of 0, 1, 2, 3, 4 and 11 bytes: no response, no panic, nothing
  counted, on the UDP and TCP readers (for TCP, the 2-byte length
  prefix announces the runt's length). `gatedHandler` never receives a
  runt, since the transport cannot unpack it into a `dns.Msg`; the test
  checks that the DoH and DoT servers drop it before the handler.

### 3.5 What a refused query records

As for an overload refusal: not in the query log, the live query
stream, the hourly aggregates or `skoed_dns_queries_total`, and no
new-device hook. The count is in the readiness log line (§ 5.1) and,
if the UoR chooses so, in a counter (OQ-6).

## 4. Wiring

### 4.1 `Readiness` (`internal/dns/readiness.go`)

```
type Readiness struct {
    ready   atomic.Bool
    refused atomic.Uint64   // queries refused while starting, all transports
}
func (g *Readiness) Ready() bool
func (g *Readiness) SetReady()          // false → true once; later calls do nothing
func (g *Readiness) Refused() uint64
func (g *Readiness) Wrap(h dns.Handler) dns.Handler   // gatedHandler
```

Created by `main` right after the node configuration is read, and
passed to `ServerHolder` (stored like the `Admission`, and passed to
`New` and to every rebuilt `Server`).

### 4.2 Plain listeners bound before the start (OQ-3)

With the decided option of OQ-3 (B), `main` binds the plain UDP/TCP
listeners right after reading the node configuration, before
`cluster.New`:

* `ServerHolder.Listen(listen config.ListenConfig, gate *Readiness)`
  starts the plain servers on the node-local listen settings (they are
  not replicated, `mergeNodeLocal`), with a placeholder handler that is
  never called: while the gate is not ready, both readers refuse every
  query (§ 3.1, § 3.2).
* `ServerHolder.Start`, called by `Boot` as today, then finds the
  servers bound: it sets the admission rate from the replicated
  configuration and installs the handler (`UpdateHandler`), or restarts
  the listeners if the replicated part of the DNS configuration changes
  them, as `Rebuild` does.
* A bind failure in `Listen` ends the process with `log.Fatalf`, as a
  failure of `Start` does today.

The DoH, DoT, DoH3 and DNSCrypt listeners are still started by `Boot`:
they need the certificates and the keys from the replicated state.
Before `Boot` they are not bound (§ 9).

### 4.3 `dnsWiring` (`cmd/skoed/dnswiring.go`, after 8187e3d)

* New field `gate *dnsengine.Readiness`.
* `Boot` builds `handler` as today and `gated := w.gate.Wrap(handler)`.
  The `start` callback gets both: `start(cfg, handler, gated)`. In
  `main` (main.go:738-750), `dnsServer.Start` gets `handler` (the plain
  readers apply the gate), and `startEncryptedDNS` gets `gated`.
  `startDNSCrypt` gets `gated`. The handler parameter of
  `startEncryptedDNS` and `startDNSCrypt` changes from
  `*dnsengine.Handler` to `dns.Handler`; `NewEncryptedServer` and
  `NewDNSCryptServer` already take a `dns.Handler`.
* `Rebuild` passes `handler` to `rebuildPlain`, and `gated` to
  `encrypted.UpdateHandler`, `dnscrypt.UpdateHandler` and the deferred
  `startDNSCrypt`.
* New fields `booted *atomic.Bool` (the tracker's R1) and
  `afterBuild func()`. At the end of `Boot`, `booted` is set, then
  `afterBuild` is called; `Rebuild` calls `afterBuild` at its end. Both
  run with `mu` held; `afterBuild` is `readinessTracker.check` (§ 4.5),
  which takes none of the wiring's locks.

### 4.4 `internal/cluster`

* `Store.Apply(raw, index, term)` writes `applied_index` and
  `applied_term` (§ 2.3); `Store.AppliedIndex() (index, term uint64,
  ok bool)` reads them; `Store.ClearAppliedIndex()` deletes them.
* `fsm`: `persisted`, `notified`, `afterNotify` (§ 2.3, § 2.5).
* `newRaftNode`: the start-time decision of § 2.3, and the
  `skoed_start_mode` key set before the transport is bound (§ 2.4,
  steps 1 to 4).
* `ResetRaftForJoin`, and `cluster.New` without Raft state:
  `ClearAppliedIndex` before the new Raft node.
* `Cluster.StartMode()` and `Cluster.MarkEstablished()`: the
  `skoed_start_mode` key of the stable store (§ 2.4).
  `raftOptions.ResetForJoin`, set by `ResetRaftForJoin` only.
  `Cluster.ResetForJoinDone() bool`: an atomic flag that
  `ResetRaftForJoin` sets before it creates the new Raft node, read by
  R3 (§ 2.4).
* `Cluster.ReadIndex`, `Cluster.FetchReadIndex`,
  `Cluster.AppliedThrough`, `Cluster.NotifiedThrough`,
  `Cluster.SubscribersCurrent`, `Cluster.OnApplyDone(fn func())` (sets
  `afterNotify` on the current and on any later `fsm`).
* `internal/api`: the handler of
  `GET /api/v1/cluster/_internal/read-index` (§ 2.4, § 6).

### 4.5 The readiness check (`cmd/skoed/readiness.go`)

A `readinessTracker` built in `main` right after `cluster.New`:

```
type readinessTracker struct {
    start          time.Time            // process start
    mode           startMode            // bootstrap | established | joining (Cluster.StartMode)
    fetchReadIndex func(context.Context) (uint64, error) // Cluster.FetchReadIndex
    appliedThrough func(uint64) (uint64, bool) // Cluster.AppliedThrough
    notifiedThrough func(uint64) bool   // Cluster.NotifiedThrough
    current        func() bool          // Cluster.SubscribersCurrent
    markEstablished func() error        // Cluster.MarkEstablished
    markDue        chan struct{}        // write of established due; buffered, 1
    booted         atomic.Bool          // R1, set by dnsWiring.Boot
    engine         func() *filter.Engine // App.GetFilterEng
    gate           *dnsengine.Readiness
    readIndex      atomic.Uint64        // T; 0 until fetched
    mu             sync.Mutex           // guards firstSeen and the log state
    firstSeen      map[string]time.Time // waited list → first evaluation that saw it
    logf           func(string, ...any)
}
func (t *readinessTracker) check()
func (t *readinessTracker) run(ctx context.Context) // ticker goroutine
func (t *readinessTracker) State() string   // "starting" | "ready"
```

`check` returns at once when the gate is already ready. Otherwise it
updates `firstSeen` from the engine in use (when there is one), then
evaluates the conditions in the order of § 2.2: R1; R3, which gives
`a`; R2 against `a` (`notifiedThrough(a)` when R3 holds through T,
`current()` otherwise); then it reads the engine in use again and
evaluates R4 on it. On success, when R3 held through T, it first
sends to `markDue` without waiting (a full channel means the write is
already due), then calls `gate.SetReady()` and logs (§ 5.1). Sending
before `SetReady` means that once `run` sees the gate ready, the
request is already in the channel. Once the gate is open, `check`
returns at once and does not send to `markDue` again. When R3 held
through the reset flag, nothing is sent. `check` never blocks and never
writes to disk: it is called from the FSM goroutine. It is called:

* after `notified.Store`, through `Cluster.OnApplyDone` (§ 2.5);
* at the end of `dnsWiring.Boot` and `Rebuild` (`afterBuild`, after
  `booted` is set);
* after the engine is rebuilt outside an apply because a copy changed:
  `App` gets `OnFilterRebuilt(func())`, called at the end of
  `rebuildFilterIfChanged` when it built a new engine. When that
  rebuild runs inside `onApply`, R2 is false at that moment and the
  check after `notified.Store` decides;
* every second by `run`, started before `Boot`. While T is 0 and the
  mode is not bootstrap, and no fetch is running, `run` starts one in
  its own goroutine (`fetchReadIndex`, 3-second timeout), which stores
  the result in `readIndex` and calls `check`. `run` itself
  never waits for the fetch: it calls `check` on every tick, so the
  20-second and 60-second bounds are evaluated on time even when the
  leader's barrier is slow.

`run` also receives from `markDue` and calls `markEstablished()`
there, on the tracker goroutine and not on the FSM goroutine (a failed
write is logged). Once it sees the gate ready, it receives from
`markDue` once more without waiting, so a request sent by a `check`
that opened the gate between two ticks is not lost, then it stops.

The engine is read with `App.GetFilterEng` after R2 holds, so it is
the engine built for the configuration in the store up to the index R2
checked, or a later one.

## 5. Visibility

### 5.1 Log lines

Standard logger, as the other `dns:` lines:

```
dns: starting: refusing DNS queries until the lists are loaded
dns: no read index from the leader 20 s after start, answering from the local state (applied index 1834)
dns: blocklist "extra" not loaded after 60 s, answering without it
dns: joining: read index from the leader not reached for 60 s, still refusing DNS queries
dns: ready: answering DNS queries 12.4 s after start (5 blocklists loaded, 1 not loaded: extra; 248 queries refused while starting)
```

The first line is logged when the plain listeners are bound (§ 4.2).
The second is logged once, when R3 holds through the bound and not
through T. The third is logged once per list whose wait ends. The
fourth is logged every 60 s while a `joining` node has not reached T
(OQ-4, OQ-13). The
last is the "node logs when it starts answering" of the UoR decision of
2026-11-27 (FS-DnsStartupStateVisible). The time is measured from
`readinessTracker.start`.

### 5.2 Cluster status

`GET /api/v1/cluster/status` gets `dns_state` on each node entry
(`ClusterNode` in management-api.openapi.yaml, `x-tsid:
TS-DnsStartupReadiness`):

* For the answering node's own entry, `readinessTracker.State()`. This is
  what FS-DnsStartupStateVisible reads ("the cluster status read on that
  follower shows it"), and it does not depend on any peer.
* For a peer, the `dns_state` of its `GET /api/v1/cluster/self` answer,
  which the status handler already calls for every peer
  (`probeAllPeers`, 800 ms timeout). `clusterSelfResp` gets the same
  field. An unreachable peer, or one running a version without the
  field, has no `dns_state` (omitted).

The state is not written through Raft: a write needs a leader, which a
starting node may not have, and the state would be stale on the other
nodes when it matters. The status read on the follower changes from
`starting` to `ready` at the moment the gate opens, within the 5 seconds
of the scenario.

`/health`, `/api/v1/cluster/health` and the management API stay as
they are: their readiness is a non-goal of the functional spec.

### 5.3 Blocklists listed by the node (OQ-7)

FS-DnsStartupMissingListDoesNotBlockForever requires the blocklists
listed by the follower to show "extra" as not loaded. With the
decided option of OQ-7 (A), no API change: `GET /api/v1/blocklists` on
that follower already returns `content_status: "missing"` and an empty
`local_content_sha256` for a URL list with a content version that the
node holds no copy of (`toBlocklistResponse`,
`internal/api/handlers/blocklists.go`). "Not loaded" in the scenario is
that value. The engine and `content_status` read the same cache, and
the engine is rebuilt synchronously when a copy is installed, so the two
agree except during that rebuild.

### 5.4 Web UI (OQ-8)

With the decided option of OQ-8 (B), the Cluster page and the cluster
table of the Dashboard (`web/src/views/Cluster.vue`, `Dashboard.vue`)
show a "starting" badge next to the sync state of a node whose `dns_state` is
`starting`, and nothing for `ready` or an absent value.
`web/src/api/types.ts` gets `dns_state?: 'starting' | 'ready'`.

## 6. API changes

Made in `specs/technical/management-api.openapi.yaml` with this draft:

* `components/schemas/ClusterNode`: optional `dns_state`, enum
  `[starting, ready]`, read-only, `x-tsid: TS-DnsStartupReadiness`,
  linked to FS-DnsStartupStateVisible and
  FS-DnsStartupMissingListDoesNotBlockForever.
* `GET /api/v1/cluster/_internal/read-index`: node-to-node, not for
  operator use, `security: clusterSecret`, responses of § 2.4, `x-tsid:
  TS-DnsStartupReadiness`, linked to FS-DnsStartupFilteredAfterRejoin,
  FS-DnsStartupFilteredAfterKill, FS-DnsStartupRefusesUntilReady and
  FS-DnsStartupWholeClusterRestart.

`GET /api/v1/cluster/self` is not in the OpenAPI file; its response gets
the same `dns_state` field.

No change to the blocklist schema with the decided option of OQ-7 (A).
With option B of OQ-7, `Blocklist` gets a read-only boolean `loaded`.

## 7. Interactions

### 7.1 Overload protection

* Order in the UDP reader: runt packet, QR = 1, not ready, then
  admission (§ 3.1). Startup refusals take no token and are not
  overload refusals.
* Plain TCP gets a reader decorator for the gate only; admission stays
  UDP-only, as TS-DnsOverloadProtection specifies.
* The overload log goroutine (`metrics.RunOverloadLog`) is unchanged; it
  logs nothing while the node is starting, since the overload counter
  does not move.
* TS-DnsOverloadProtection § 3.1 says the refusal loop can delay a
  listener shutdown by at most 2 s; the same holds for startup
  refusals, which use the same loop.

### 7.2 Rolling upgrade and mixed versions

The readiness state, the timers and the waited lists are in the memory
of each process. The read-index endpoint and `applied_index` are the
only new shared parts.

* An upgraded node refuses while it starts after the upgrade; a node
  still on the previous version answers at once after a restart, as
  today.
* An upgraded node whose leader runs the previous version gets 404 from
  the read-index endpoint, so it has no T: an `established` node
  answers after the 20-second bound; a joining node refuses until the leader
  runs this version (OQ-4 applies). Joining a node during a rolling
  upgrade is not expected.
* `applied_index`: the first start after the upgrade finds no key, so
  it restores the snapshot as today; the key is written from the first
  apply on. `skoed_start_mode`: the first start after the upgrade finds
  no key, so the node is `established` when its log store has entries
  or a snapshot exists, and `joining` otherwise (§ 2.4, step 3). A node
  that was joining under the previous version when it was stopped for
  the upgrade is `joining` if it had received no entry and no snapshot
  yet, and `established` if it had received some: it then answers after
  the 20-second bound from what it has, which can be a partial store
  when no leader gives it T. Joining a node during a rolling upgrade is
  not expected. A downgraded node ignores the key and restores its
  snapshot as today. A snapshot taken by an upgraded node carries the key; a
  node of the previous version that restores it ignores it.
* The status read on an upgraded node shows `dns_state` for itself and
  for upgraded peers, and no `dns_state` for peers on the previous
  version. A node on the previous version ignores the field in the
  `cluster/self` answer of an upgraded peer (Go's JSON decoder ignores
  unknown fields).
* The rolling upgrade (`specs/technical/rolling-upgrade.md`) waits for a
  peer's health and for the cluster status to show it as a healthy
  member, not for its DNS state. With an upgraded node refusing for up
  to 20 s after its restart, two nodes can refuse at the same time if
  the next node is restarted within that time (OQ-9).

### 7.3 The node resolving names through itself (OQ-5)

A host whose `/etc/resolv.conf` lists only its own skoed gets REFUSED
while skoed starts (and no answer before the listeners are bound).
Raft and the peer API use the addresses of the members bucket and of
the node's config, so a running cluster does not depend on it. A
joining node does: it dials the leader address of its join payload,
which is the leader's `api_address` (`LeaderMainAPIAddress`,
`internal/api/handlers/cluster.go:190`). When that address holds a host
name, the lookup fails while the node refuses, and
`joinExistingCluster` gives up after 30 s and ends the process with
`log.Fatalf` (main.go:1027-1057, 181-187); the service manager restarts
it and the same happens again. Today the join succeeds once `Boot` has
started the server, which forwards the lookup upstream.

With OQ-5 A (decided), the requests of the join resolve the leader's
host name through skoed's upstream resolvers when the system resolver
fails.

**Where.** Every request a joining node sends to the leader address of
its join payload goes through one HTTP client built by
`cluster.JoinHTTPClient(timeout, upstreams)`:

* `cluster.FetchMTLSBundle` (e59b69b mtls_bundle.go:52-92, 5-second
  request timeout, mtls_bundle.go:42), called by
  `mtlsBootstrapFromLeader` before `cluster.New` (main.go:162,
  951-961) and by the web UI join (`NodeJoinCluster`,
  `internal/api/handlers/cluster.go:284`);
* the join request of `joinExistingCluster` (main.go:1027-1036, 5-second
  timeout);
* the join request of the web UI join (`http.Post`,
  `internal/api/handlers/cluster.go:315`), which today has no timeout
  and gets 5 seconds, as the other two.

No other request of the join dials a host name from the join payload.

**Lookup.** The client's `DialContext` splits the address into host
and port. An IP literal is dialed as it is, with no lookup. A host name
is looked up first with the system resolver (`net.DefaultResolver`,
2-second timeout); when that fails or returns no address, it is looked
up through the upstreams, in order, with a `net.Resolver` whose `Dial`
connects to the upstream (`PreferGo: true`, 2 seconds per upstream).
The first answer with addresses wins, and the dial tries its addresses
in order. The whole sequence is bounded by the context of the request
(5 seconds); the retry loops of the three callers stay as they are.
Trying the system resolver first keeps names that only it knows
(`/etc/hosts`, a LAN DNS server other than skoed) working as today.

**Which upstreams.** The plain entries (`host:port` with an IP
literal host) of `dns.upstream_resolvers` in the configuration the
node has at that moment, else the forwarding defaults of
`config.Defaults` (config.go:489-490: 9.9.9.9, 149.112.112.112,
193.110.81.0, 185.253.5.0, port 53):

* web UI join: the replicated configuration of the standalone node
  (`App.GetCfg`);
* join from the configuration file: the `dns.upstream_resolvers` of
  the cluster section of `config.yaml` (`m1Snapshot`, main.go:130),
  when it sets any; a new node has no replicated configuration yet.

`tls://` and `https://` entries, and entries given as host names, are
skipped: they would need a lookup or a TLS client of their own.

**TLS.** Only the dial address changes. The URL keeps the host name,
so `http.Transport` still sends it as SNI and verifies the leader's
certificate against it, as today.

**Logs.** When the upstreams answer, one line:

```
cluster join: resolved leader.example.com through upstream 9.9.9.9:53 (system resolver: lookup leader.example.com: server misbehaving)
```

When both fail, the dial error returned to the caller (and logged by
it, as today) is:

```
cluster join: cannot resolve leader host name "leader.example.com": system resolver: <error>; upstreams [9.9.9.9:53 ...]: <error>; give the leader address as an IP address or configure another nameserver
```

**Limits.** A name known only to the cluster's own local DNS entries,
or to a private zone that the upstreams do not serve, is still not
resolved; the log line says what to do. The Raft and peer API
addresses of the members bucket are not covered (remaining point R-1,
§ 12).

## 8. Cost on the query path

* UDP: one `atomic.Bool` load per packet in the reader, before
  admission. No lock, no allocation.
* Plain TCP: one `atomic.Bool` load per message in the TCP reader.
* DoH, DoT, DoH3, DNSCrypt: one `atomic.Bool` load per query in
  `gatedHandler`.
* After `ready`, nothing else runs per query; the ticker of § 4.5 stops.
* While starting: one `atomic.Uint64` add per refused query; on the
  encrypted transports, one `Pack` per refused query.
* Per apply: one more bbolt `Put` of 8 bytes in the transaction the
  command already opens (§ 2.3).

The readiness check itself runs at most once per apply, per engine
rebuild and per second while starting. It reads four atomics, the
engine's `MissingContent()` slice, the clock and, while T is known and
not reached, the log entries between `fsm.applied` and T.

## 9. Failure modes and limitations

* **The leader is reachable over Raft but not over the peer API**
  (firewall, wrong `peer_api_address`). An `established` node answers
  after 20 s from its local state; a `joining` node refuses (OQ-4). The
  peer API is already needed for list copies (`blocklistsync`).
* **No leader within 20 s on a restart.** The node answers from the
  state it had applied when it stopped (§ 2.3). Entries committed while
  it was down, or committed but not applied on it before it stopped, are
  missing until a leader is reachable; Raft then applies them and the
  engine is rebuilt (`onApply`), as on any running node. The functional
  spec's whole-cluster restart has no such entries.
* **A list deleted while the node was down**, with no leader at the
  restart: the local state still has the list, its copy is still on
  disk (the deletion was not applied), so the node blocks with it until
  a leader is reachable. No wait.
* **A joining node admitted by the leader that loses it** before it has
  applied T refuses until a leader is reachable again (OQ-4).
* **A joining node stopped before it reached T** (OOM kill, service
  restart, crash during the snapshot transfer, or a Raft address still
  not assigned after the 60 s of `bindwait.Retry`, which ends the
  process with `log.Fatalf`). It has Raft files on disk, but
  `newRaftNode` set `skoed_start_mode` to `joining` before it bound the
  transport, or the key is absent with no entry and no snapshot, so the
  node starts `joining` and waits for T without a bound instead of
  answering from an empty or partial store after 20 s (§ 2.4). If the
  leader had added it, it catches up and becomes ready; if not, it is
  not in the Raft configuration and refuses until an administrator acts
  (OQ-13). A failed write of `established` leaves a ready node
  `joining` at its next start: it then needs a leader once more.
* **A node joining through the web UI** is `established` from its
  Raft reset on (§ 2.4), whether the leader accepts the join or not.
  After a restart, it waits up to 20 s for a reachable leader, then
  answers from its store: the standalone state when the join failed,
  or the leader's restored snapshot with the entries applied after it.
  When the join succeeded but the node restarts before the snapshot
  arrives and no leader is reachable within 20 s, it answers from its
  standalone state, as an `established` node with no leader.
* **A bootstrap node stopped before `BootstrapCluster`**, and **a node
  killed between the creation of its stable store and the write of the
  key**: accepted windows, described in § 2.4.
* **A node joining during a rolling upgrade** that already received
  some entries under the previous version starts `established` and can
  answer after 20 s from a partial store (§ 7.2). Joining a node during
  a rolling upgrade is not expected.
* **A command that failed on a disk error is not applied again** on
  that node (§ 2.3): `applied_index` moves past it. For
  `CmdCertRotation` and `CmdRotateNodeCert`, which write certificate
  files during the apply, the files can be left half written (CA file
  new, leaf old) until the next rotation. Today a restart applies again
  every entry after the snapshot, which can write them again.
* **A `skoed.db` from another Raft history** with the same term at its
  applied index passes the history check of § 2.3, and the node skips
  the first entries of its own history. The documented backup and
  restore procedures do not produce such a file (OQ-14).
* **A crash between a snapshot install and its restore**: the node
  starts from the snapshot, as today (§ 2.3), and R3 then needs the
  leader, or the 20-second bound for an `established` node.
* **The bbolt copy in a snapshot** (OQ-12). `fsm.Snapshot` returns at
  once and `snapshot.Persist` copies the live bbolt file with `os.Open`
  and `io.Copy`, with no read transaction, in the snapshot goroutine,
  while the FSM keeps applying (hashicorp/raft snapshot.go:70-72, 191;
  skoed fsm.go:53-55, 121-137 on e59b69b; the comment that `Persist`
  runs while Raft holds the FSM lock is wrong). The copy can mix pages
  written before and after a transaction. This design relies on the
  copy more than today: a rejoining node starts from it, and
  `fsm.Restore` trusts its `applied_index` to skip entries.
* **Encrypted transports before `Boot`.** DoH, DoT, DoH3 and DNSCrypt
  are bound by `Boot` (§ 4.2): their clients get no response
  (connection refused) from the process start to `Boot`, then REFUSED
  until ready. For these transports this departs from
  FS-DnsStartupRefusesUntilReady, which allows no response only while
  the process is down (OQ-3).
* **A list lost while running** (copy deleted from disk, failed
  refresh) is not a readiness matter (non-goal).
* **Refusing is not forwarding**: clients with a single configured
  server see failures while the node starts (the documentation already
  tells administrators to give clients at least two nodes,
  TS-DnsOverloadProtection § 8).

## 10. Test hooks and harness helpers

No product test hook: no `SKOED_TEST_MODE` behavior is added, and the
20-second and 60-second bounds are the same in tests.

Harness helpers added to `tests/acceptance/cluster_harness_test.go`
(test code only):

* `StopNode(t, i)`: sends SIGTERM and waits for the process to exit,
  returning the exit time. `KillNode` sends SIGKILL
  (cluster_harness_test.go:930-952) and is kept for
  FS-DnsStartupFilteredAfterKill.
* `RejoinWiped(t, i)`: stops node `i`, removes its data directory,
  creates a join token on the leader, writes it in the node's
  configuration, and starts the process on the same addresses, as in
  T8. Returns the start time.
* `waitDNSAnswered(t, addr, name, within)`: waits until a query gets a
  response other than REFUSED (and other than no response).
* Raft indexes are read with the existing `raftIndexes`
  (raft_log_bounds_test.go:139-170, from `GET /api/v1/cluster/status`).

## 11. Acceptance tests

One file, `tests/acceptance/dns_startup_readiness_test.go`, one test per
FSID, on 3-node clusters of the existing harness.

### 11.1 Query stream

A goroutine sends an A query every 50 ms to the node under test over
UDP, with the `skoed/dnsload/loadgen` client the overload tests share,
and records for each query its send time and its outcome: an RCODE, or
"no response" after a 1-second timeout. A test reads the outcomes in
send order and checks:

* the sequence from the reference time (process exit for a stop, kill
  for a kill, start of the process for a rejoin) is
  `(no response)* REFUSED* NXDOMAIN*`. With OQ-3 B, "no response" is
  allowed only for a query sent while the process is down or before it
  logs "dns: starting" (§ 5.1), which the test watches for in the
  process output;
* no outcome is NOERROR;
* the first NXDOMAIN is within 30 s of the start (or of the join).

### 11.2 Per scenario

| FSID | Setup | Measurement |
|---|---|---|
| FS-DnsStartupRefusesUntilReady | Background, with its rules ("ads", the allowlist entry and the local DNS entry) added after the follower's Raft snapshot: 100 custom-rule writes (`commitCustomRuleWrites`), a wait until the follower has a snapshot index above 0, then the rules; the snapshot index is checked above 0 and below the index of the rules before the stop (Raft indexes) and after it (`meta.json`), as for FS-DnsStartupAllRulesApplyFromFirstAnswer. The restarted follower therefore restores a snapshot without them, which is the "Restart or kill" case of § 1.3; with the rules in the snapshot, the follower would hold them at start and the test would not exercise that case. Stream to the follower; `StopNode`, then start the process | § 11.1 from the exit; a query sent before the follower logs "dns: starting" (§ 5.1) may get no response, and the test fails if the line is never logged |
| FS-DnsStartupFilteredAfterKill | as above, rules after the follower's Raft snapshot included, with `KillNode` then `startProcess` (the harness plays the service manager) | § 11.1 from the kill, as above |
| FS-DnsStartupFilteredAfterRejoin | `RejoinWiped` on a follower, as in T8; list size per OQ-10 | § 11.1 from the start; first NXDOMAIN within 30 s of the join |
| FS-DnsStartupAllRulesApplyFromFirstAnswer | allowlist entry and local DNS entry added, the follower converged on them; before the two entries, 100 custom-rule writes (`commitCustomRuleWrites`) and a wait until the follower has a snapshot index above 0; after the two entries and before the stop, the test reads the follower's Raft indexes and fails unless the snapshot index is above 0 and below the index of both entries; after the stop, it reads the snapshot index again from `raft/snapshots/*/meta.json` in the follower's data dir and applies the same check; a fake upstream answers `safe.tracker.example.com` with 203.0.113.20 and records the names it receives; `StopNode`, start | first non-REFUSED answers carry 203.0.113.20 and 192.168.1.10; the fake upstream receives no query for `nas.home.arpa` after the stop (the count is read just before `StopNode`, since the convergence checks query it before) |
| FS-DnsStartupMissingListDoesNotBlockForever | "extra" created while every node is up, the follower converged on it; the follower is stopped, its `blocklists/extra.list` removed, the two other nodes stopped, the list server answers 503; the follower is started alone | ready within 90 s; NXDOMAIN for `tracker.example.com`; `content_status: "missing"` for "extra"; `dns_state: "ready"` for the follower's entry |
| FS-DnsStartupWholeClusterRestart | list server answers 503; 100 custom-rule writes and a wait until every node has a snapshot index above 0, then "ads" is created; each node's snapshot index is checked above 0 and below the index of "ads" before the kill (Raft indexes) and after it (`meta.json`), as above; streams to each node; runs of OQ-11 | § 11.1 on each node; NXDOMAIN within 30 s on each |
| FS-DnsStartupStateVisible | setup of FS-DnsStartupMissingListDoesNotBlockForever, with the stream | at 10 s after the start: `dns_state: "starting"` on the follower's entry and REFUSED on the stream; once the stream gets NXDOMAIN, `dns_state: "ready"` within 5 s; the "dns: ready" line is in the log |

The snapshot checks make the outcome independent of snapshot timing:
without a snapshot (index 0), nothing is restored at start even today,
and a snapshot taken after the entries (before the stop, or between the
read through the API and the stop, which the second read from
`meta.json` catches) would let the test pass with the restore of § 1.2 still
on. The wait for a first snapshot takes 30 to 60 s
(`SnapshotInterval`), which these two tests add to their run time.

The test of FS-DnsStartupMissingListDoesNotBlockForever removes the
copy from the data dir instead of cutting the follower's access to the
leader with iptables: the other nodes are stopped anyway ("the leader
is not reachable"), so the test needs no root, and the follower still
has "extra" in its configuration.

Unit tests in `internal/cluster`, with `raft.NewInmemTransport`:

* `AppliedThrough` stays false on a joining node while a snapshot is
  being installed and heartbeats arrive, after each batch but the last
  of a catch-up, and on a new leader before its barrier commits;
* `fsm.Apply` skips entries at or below `applied_index` and calls no
  subscriber for them, and `applied` and `notified` do not go down when
  Raft sends the skipped entries again;
* the start-time decision of § 2.3, one case per branch: no Raft state
  with the keys present (keys cleared), keys absent, history check
  failed (a `skoed.db` from another Raft history with a different term
  at I), I ≥ S, I < S with
  only barriers and configuration entries in (I, S], I < S with a
  command in (I, S], no snapshot; `ResetRaftForJoin` clears the keys;
* a failed command advances `applied_index` in its own transaction;
* `skoed_start_mode`, set by `newRaftNode`: a new node starts
  `joining`; a bootstrap node starts `established`; a node with no key
  and log entries, and one with no key and a snapshot only (previous
  version), start `established`; a node with no key, Raft files, no
  entry and no snapshot starts `joining`; the key is in the stable
  store before the transport is bound (checked with a bind that fails:
  an address already in use, so `bindwait.Retry` returns at once);
  after that failed `newRaftNode`, a second `newRaftNode` on the same
  directory starts `joining`, not `established` (the bind-failure then
  restart case); a joining node stopped after `cluster.New` and before
  it reached T starts again `joining` (no 20-second bound);
* `MarkEstablished` is called on the tracker goroutine, not from
  `check`, when R3 holds through T, and not when R3 holds through the
  bound; a `check` called from a blocked FSM-goroutine stand-in returns
  while the write is in progress; a `check` that opens the gate right
  before `run` sees it ready still gets its write (`markDue` is sent
  before `SetReady` and drained once after);
* web UI join, rejected: a standalone node with a store holding a
  blocklist entry is reset with `ResetRaftForJoin` and the leader
  answers 403; the key is `established`; the node is stopped and
  started again on the same data directory with no reachable leader;
  it starts `established`, opens the gate at most 20 s after the start,
  and its engine holds the blocklist of the standalone store;
* web UI join while starting: an `established` node still `starting`,
  with T already fetched from its single-node cluster, is reset with
  `ResetRaftForJoin`; R3 holds at once through the reset flag, the gate
  opens once R4 holds (and R1 and R2 on the new `fsm`), and
  `markEstablished` is not called;
* order of evaluation: with a stubbed `fsm`, the test raises `applied`
  from c-1 to c (c the last command at or below T) between the moment
  R2 would read `notified` and the moment R3 reads `applied`, with an
  `onApply` for c that has not returned; `check` does not open the
  gate, and opens it once `notified` reaches c;
* `ReadIndex` returns an error after 2 s when the FSM goroutine is busy
  (a blocking `onApply`), and the tracker evaluates the 20-second bound
  during that wait;
* the byte comparison of § 3.4 (in `internal/dns`);
* the join client of § 7.3 (in `internal/cluster`), with the system
  resolver and the upstream lookup injected as fakes and an
  `httptest` TLS server whose certificate is for `leader.test`: an IP
  literal is dialed with no lookup; a name the system resolver answers
  is not sent to the upstreams; when the system resolver fails, the
  fake upstream's address is dialed, the request carries
  `Host: leader.test`, and the TLS handshake verifies `leader.test`
  (a certificate for another name fails); the upstreams are tried in
  order, and `tls://`, `https://` and host-name entries are skipped;
  with no plain entry, the list is the defaults of `config.Defaults`;
  when both fail, the error names the host, both errors and the hint,
  within the 5-second timeout.

**Existing tests to update** (test phase of this feature). With this
feature the first answer after a start is REFUSED, and REFUSED is
neither NXDOMAIN nor a resolution:

* `bcdWaitDNSAnswer` (blocklist_content_distribution_test.go:578-590,
  used by `TestBlocklistContentSurvivesRestartOffline`) accepts any
  response; it must wait for a response other than REFUSED.
* `TestFilterPauseGlobalSurvivesRestart`
  (filtering_pause_test.go:375-389) calls `assertNotBlocked` once right
  after `RestartNode`; `assertNotBlocked` only rejects NXDOMAIN
  (filtering_pause_test.go:235-243), so it passes on REFUSED without
  testing the pause. It must call `waitDNSAnswered` first.
  `pollUntilNotBlocked` (filtering_pause_test.go:266-277) also returns
  on REFUSED.
* Every DNS assertion made right after `RestartNode`, `AddNode*` or
  `startProcess` waits for a response other than REFUSED first. The
  callers today are in 14 files (`grep -n
  'RestartNode(t\|AddNode(t\|AddNodeWithToken(t' tests/acceptance`);
  the ones above are those with a DNS assertion found so far, and the
  test phase reviews the others.

### 11.3 CI and bench

* CI (GitHub Actions `acceptance` job, not root): every FSID. The
  60-second wait makes FS-DnsStartupMissingListDoesNotBlockForever and
  FS-DnsStartupStateVisible take about 70 s each; with `t.Parallel()`
  as the other cluster tests, the job grows by about 2 minutes.
* Bench (Proxmox LXC host of demos/perf-5node-lxc, as in T8): with the
  decided option of OQ-10 (A), FS-DnsStartupFilteredAfterRejoin is run
  there with 2 CPU cores and 2 GB per node and 2.8M domains, and kept
  as the demo evidence; CI runs it with 100,000 domains and no CPU or
  memory limit.

## 12. Open questions, decided by the UoR on 2026-12-03

**OQ-1 — Which local state does a restarted node start from?**
At start, hashicorp/raft restores the newest snapshot, which replaces
the node's bbolt file with an older copy (§ 1.2); the later entries are
applied only once a leader sends a commit index.
* A. Keep the restore. With no leader, the node answers after 20 s from
  the snapshot, which can lack any number of entries: a blocklist added
  after it is answered NOERROR, which contradicts
  FS-DnsStartupWholeClusterRestart, and "extra" can be absent, which
  contradicts FS-DnsStartupMissingListDoesNotBlockForever.
* B. Skip the restore (`Config.NoSnapshotRestoreOnStart`) when the
  bbolt file records an applied index at or above the snapshot's, and
  skip the entries it already holds when Raft sends them again (§ 2.3).
  The node starts with the state it had when it stopped. A change of
  the FSM and of `newRaftNode`, covered by the unit tests of § 11.2.
* C. Skip the restore without recording an index, and apply the entries
  after the snapshot again. Not idempotent: duplicate audit rows and
  pause history entries, older certificate files written again, and a
  running node rebuilt through older configurations (§ 2.3).

Not an option: `Config.RestoreCommittedLogs` (config.go:241-254). It
needs a log store that implements `CommitTrackingLogStore`; raft-boltdb
v2.4.2 has no `StageCommitIndex` or `GetCommitIndex`, so `NewRaft` fails
with `ErrIncompatibleLogStore` (api.go:731-735). A wrapper that keeps
the commit index in the stable store breaks the interface contract,
which requires the staged index to be written atomically with the next
`StoreLogs` (log.go:194-206). Even with such a store, it only applies
from the node's last snapshot through the stored commit index: the
entries are queued on `fsmMutateCh` (api.go:560; raft.go:1306) before
`runFSM` is started (api.go:637), so they are not applied when `NewRaft`
returns.

Recommendation: B.

Decided (UoR, 2026-12-03): B.

**OQ-2 — Which signal tells a node it has the cluster's state (R3)?**
* A. A read index from the leader: the leader commits a barrier and
  returns its commit index over the peer API; the node waits until it
  has applied every command up to that index (§ 2.4). One Raft entry
  per starting node.
* B. The leader confirms its leadership (`VerifyLeader`) and returns its
  last log index, without a log entry. That index can include entries
  that are not committed yet, so the node waits for the next commit
  past it, which in an idle cluster comes only with the next write or
  election.
* C. The leader's commit index without a barrier, from the existing
  `commit_index` of `cluster/self`. Wrong right after an election
  (§ 1.4, third case), and `cluster/self` needs admin authentication.

Recommendation: A.

Decided (UoR, 2026-12-03): A.

**OQ-3 — When are the plain DNS listeners bound?**
* A. At `Boot`, as today. From the process start to `Boot` (Raft start,
  engine build: seconds for 2.8M domains) the process is up and queries
  get no response. This contradicts FS-DnsStartupRefusesUntilReady,
  which allows no response only while the process is down.
* B. Right after the node configuration is read, with only the refusal
  path; `Boot` installs the handler (§ 4.2). The plain transports
  refuse from then on. The encrypted ones are still bound by `Boot`, so
  DoH, DoT, DoH3 and DNSCrypt clients get no response from the process
  start to `Boot`: for those transports, B also departs from
  FS-DnsStartupRefusesUntilReady (§ 9). Binding them early would need
  their certificates and keys before the replicated state is read.

Recommendation: B.

Decided (UoR, 2026-12-03): B.

**OQ-4 — What does a joining node do when it loses the leader after
being admitted?**
The leader has added it (`AddVoter`), and it has no T or has not
applied it yet.
* A. Keep refusing until a leader is reachable; log every 60 s (§ 5.1);
  the status shows `starting`.
* B. After 60 s, answer from what it has once a snapshot is restored.
  The state can be partial, so blocked names can be answered NOERROR,
  which FS-DnsStartupFilteredAfterRejoin forbids.
* C. End the process after 60 s; the service manager restarts it with
  Raft state, and it answers after the 20-second bound from what it
  had applied, which can be partial as in B.

Recommendation: A.

Decided (UoR, 2026-12-03): A.

**OQ-5 — How does a joining node reach a leader given as a host name
when the host resolves names only through this node?** (§ 7.3)
* A. `joinExistingCluster` and `mtlsBootstrapFromLeader` resolve the
  leader's host name through the default upstream resolvers of skoed
  (`config.Defaults`) when the system resolver fails. Needs those
  resolvers to be reachable.
* B. While joining, answer queries whose source is a loopback address.
  Clients on the node's host then get unfiltered answers, which
  FS-DnsStartupFilteredAfterRejoin forbids, and the harness clients use
  loopback addresses.
* C. Document that a node joining through itself needs another
  nameserver or a leader address given as an IP address (the default:
  the leader's `api_address`), and log the lookup error of the join
  with that hint.

Recommendation: C.

Decided (UoR, 2026-12-03): A. Specified in § 7.3: the plain entries of
the configured `dns.upstream_resolvers`, else the defaults of
`config.Defaults`. The points this decision leaves open are R-1 to R-3
below.

**OQ-6 — How are the queries refused while starting counted?**
* A. A separate counter, `skoed_dns_startup_refused_total`, read from
  `Readiness.Refused()` at scrape time, as the overload counter.
* B. No metric: the count is in the "dns: ready" log line (§ 5.1), and
  the state is in the cluster status. The functional spec asks for no
  metric.
* C. The overload counter. Rejected in advance by
  TS-DnsOverloadProtection § 6.1, which excludes startup refusals.

Recommendation: B.

Decided (UoR, 2026-12-03): B.

**OQ-7 — How do the blocklists listed by a node show a list that is
not loaded?**
* A. The existing `content_status: "missing"` (§ 5.3). No API change;
  it covers the URL lists with a content version, the only ones that
  can be missing on one node.
* B. A new read-only `loaded` boolean on every blocklist, from the
  engine in use (`MissingContent()`): true for inline lists, false for
  disabled lists and for URL lists with no content.

Recommendation: A.

Decided (UoR, 2026-12-03): A.

**OQ-8 — Does the web UI show the DNS state?**
* A. API only.
* B. A "starting" badge on the Cluster page and in the cluster table of
  the Dashboard (§ 5.4).

Recommendation: B.

Decided (UoR, 2026-12-03): B.

**OQ-9 — Should the rolling upgrade wait for an upgraded node to be
ready before upgrading the next one?**
* A. No change in this feature (§ 7.2). Two nodes can refuse at the
  same time during a rolling upgrade, for up to 20 s.
* B. Yes: after the existing waits, wait up to 60 s for `dns_state:
  "ready"` when the peer reports it. A behavior change of the rolling
  upgrade, which needs its own scenario in `rolling-upgrade.feature`.

Recommendation: A, with B added to `TODO.md` as a separate item.

Decided (UoR, 2026-12-03): A, with B added to `TODO.md` as a separate item.

**OQ-10 — Where does FS-DnsStartupFilteredAfterRejoin run with
2.8M domains on 2 cores and 2 GB?**
* A. Bench on the Proxmox LXC host, as T8, kept as the demo evidence;
  CI runs the same test with 100,000 domains and no limits.
* B. CI with 2.8M domains: three nodes holding the list in the 7 GB
  of a GitHub runner, without the CPU and memory limits of the
  scenario.
* C. Bench only.

Recommendation: A.

Decided (UoR, 2026-12-03): A.

**OQ-11 — How does the CI test of FS-DnsStartupWholeClusterRestart
cover "whether or not a leader has been elected"?**
* A. Two runs: the three processes killed and started together (a
  leader is elected), and the three killed with only one started (no
  quorum, so no leader). No root needed.
* B. The three started together with their Raft ports cut from each
  other by iptables (one uid per node), so no leader is elected while
  all three run. Needs root, so it runs in `run-in-docker.sh` and is
  skipped in GitHub CI, as the other iptables tests.
* C. Only the run with a leader.

Recommendation: A.

Decided (UoR, 2026-12-03): A.

**OQ-12 — Is the bbolt copy in a snapshot made consistent in this
feature?** (§ 9)
`snapshot.Persist` copies the live bbolt file with no read transaction
while the FSM keeps applying. A rejoining node starts from that copy,
and `fsm.Restore` trusts its `applied_index` (§ 2.3).
* A. Fix it in this feature: `fsm.Snapshot`, which runs on the FSM
  goroutine, opens a bbolt read transaction; `Persist` writes the copy
  with `tx.WriteTo` and `Release` ends the transaction. The copy is then
  the state at the snapshot index, with the matching `applied_index`.
  Trade-off: a read transaction open during the copy blocks bbolt from
  growing its memory map, so a write that needs the file to grow waits
  for the copy to end (the store holds the configuration, not the list
  contents, so the copy is small).
* B. A separate fix, merged before this feature, with its own decision
  record and test.
* C. Leave it as an existing issue.

Recommendation: A, as the first slice of the implementation, since the
skip logic of § 2.3 depends on it.

Decided (UoR, 2026-12-03): A, as the first slice of the implementation.

**OQ-13 — Does a joining node restarted before it was added to the
cluster retry its join?** (§ 2.4, § 9)
`runDaemon` sends the join request only when no Raft file exists
(main.go:181), so a node stopped between `cluster.New` and a successful
`AddVoter` never asks again, today as with this spec. With this spec it
refuses and logs every 60 s instead of answering from an empty store.
This concerns the join from the configuration file
(`bootstrap.token`, `joinExistingCluster`) only: a node joining through
the web UI is `established` from its Raft reset on (§ 2.4) and answers
after 20 s.
* A. No retry: document that such a node must be wiped and given a new
  join token, and name it in the log line.
* B. Retry the join at start while `skoed_start_mode` is `joining` and
  a token is configured. The token may already be consumed (the leader
  marks it before `AddVoter`), so the leader's join endpoint would also
  need to accept a node that is already a member with the same ID and
  address, and a rejected join must not end the process
  (`log.Fatalf`, main.go:181-187) or the service manager restarts it in
  a loop.

Recommendation: A in this feature, with B added to `TODO.md` as a
separate item.

Decided (UoR, 2026-12-03): A, with B added to `TODO.md` as a separate item.

**OQ-14 — Does the store record which Raft history it belongs to?**
(§ 2.3, § 9)
The history check compares the term of the entry at `applied_index`
with `applied_term`. Two histories can have the same term at that
index (a new cluster starts at term 1, a quiet cluster stays at a low
term), so a `skoed.db` from another history placed under an existing
Raft directory can pass it, and the node then skips the first entries
of its own history.
* A. No ID: document in `docs/src/operations/backup-restore.md` that a
  `skoed.db` is restored only with the Raft directory it was taken
  with (cold backup), or on a node that then joins with a new token
  (no Raft state, § 2.3 branch 1). The documented procedures already
  do one or the other.
* B. A random history ID, written in the stable store when a node
  bootstraps a cluster or joins one, replicated to the store by a
  command, and compared with the store's copy at start. A new command
  and a change to the join and bootstrap paths.

Recommendation: A.

Decided (UoR, 2026-12-03): A.

### Remaining points after the decisions

These follow from OQ-5 A and were not part of the questions. § 7.3
describes the option marked "in the spec". The UoR confirmed all three
as written on 2026-12-03.

**R-1 — Peer addresses given as host names.** A joining node fetches
T from `LeaderAPIAddress()`, the leader's `peer_api_address` from the
members bucket (§ 2.4), and `blocklistsync` copies lists from the same
address. When that address holds a host name and the host resolves
names only through this node, both fail while the node refuses, and a
`joining` node never becomes ready. In the spec: not covered (§ 7.3
covers the leader address of the join payload only), and the
documentation says peer addresses are given as IP addresses. Other
option: use the dialer of § 7.3 in `PeerHTTPClient` while the node is
`starting`. Confirmed (UoR, 2026-12-03): as in the spec.

**R-2 — Fallback or replacement.** The UoR's statement of the
decision says the upstreams are used "instead of the system resolver";
the text of option A says "when the system resolver fails". In the
spec: the fallback, so that names known only to `/etc/hosts` or to a
LAN DNS server other than skoed still resolve as today. Other option:
the upstreams only. Confirmed (UoR, 2026-12-03): as in the spec.

**R-3 — Public resolvers on a node in recursive mode.** With no plain
entry in `dns.upstream_resolvers` (the default `recursive` mode has
none), the leader's host name is sent to the public resolvers of
`config.Defaults`. In the spec: accepted, and the log line names the
resolver that answered. Other option: resolve the name from the root
servers with skoed's own recursive resolver. Confirmed (UoR,
2026-12-03): as in the spec.
