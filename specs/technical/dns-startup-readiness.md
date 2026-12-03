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

Status: draft, awaiting UoR validation.

Functional spec: `specs/functional/dns-startup-readiness.feature`
(validated 2026-12-03). Target release: to be set by the UoR. Open
design choices: § 12. Where an open question has a recommended option,
the sections below describe that option and name the question.

Prerequisites. This spec is written against the code as it will be
once two branches under review are merged, in this order:

* `fix/rebuilddns-race` (HEAD 8187e3d,
  `decisions/20261202-DirectFixRebuildDnsRace.md`). It moves the DNS
  wiring of `main` into `dnsWiring` (`cmd/skoed/dnswiring.go`), with
  `Boot`, `Rebuild` and `Shutdown` holding one mutex. It merges first,
  so § 4 adds to `dnsWiring` and not to the `rebuildDNS` closure of
  origin/master.
* `fix/blocklist-format-and-delete` (HEAD e59b69b,
  `decisions/20261202-DirectFixBlocklistFormatAndDelete.md`). It adds
  `Cluster.CaughtUp` and the index the FSM has applied (`fsm.applied`).
  § 2.3 uses both. If it does not merge first, the implementation of
  this spec brings the same check with it.

TS-DnsOverloadProtection is implemented on origin/master
(`internal/dns/reader.go`, `admission.go`, `refused.go`); § 3 reuses its
refusal path.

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

1. `cluster.New` starts Raft. `raft.NewRaft` restores the node's latest
   snapshot into the bbolt store, synchronously. The log entries after
   that snapshot are applied only once a leader sends the commit index
   (`RestoreCommittedLogs` is off). With `SnapshotThreshold = 64`, a
   snapshot is taken only after 64 new entries, so the restored state
   can miss the last 64 entries the node had applied before it stopped.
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
   From here the node answers every query.

### 1.3 Why each case answers unfiltered

* **Rejoin with no data** (T8). At step 6 the bbolt store is empty: the
  joining node has not received the leader's snapshot yet. The node
  answers with no list, no allowlist and no local DNS entry. When the
  snapshot arrives (`fsm.Restore` → `onApply`), the configuration is
  there but the URL lists have no copy; `blocklistsync` then copies them
  from the leader and the engine is rebuilt (`Cache.OnChange`). Only
  then does the node block.
* **Restart or kill.** The copies on disk are in the engine before
  step 6, so the lists present in the restored snapshot are applied from
  the first answer (T7: blocks at 2.3 s, answers at 2.4 s). The
  configuration, however, is the one of the latest snapshot, until a
  leader sends the commit index (T7: 10.8 s). A blocklist, an allowlist
  entry or a local DNS entry added after that snapshot is missing until
  then (FS-DnsStartupAllRulesApplyFromFirstAnswer).

Nothing in the code today knows whether the node has loaded what it
should answer with. This spec adds that state and refuses queries until
it is reached.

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
arrives, as today (non-goal).

### 2.2 Conditions

The node moves to `ready` when all of these hold at one evaluation
(§ 4.3):

* **R1 — the DNS servers are started.** `dnsWiring.Boot` has returned.
* **R2 — no replicated change is being processed.** Every subscriber
  has finished the last entry or snapshot the FSM applied (§ 2.4).
  Without this, the evaluation could run between the moment the FSM
  applies the leader's snapshot and the moment `App.onApply` rebuilds
  the engine and the handler from it, which is the T8 case.
* **R3 — the configuration is settled** (§ 2.3).
* **R4 — every list that can be loaded is loaded**, or its wait has
  ended (§ 2.5).

The allowlists and the local DNS entries need no condition of their
own: they are part of the replicated configuration, and R2 and R3 make
sure the engine and the handler in use were built from the settled
configuration.

### 2.3 Settled configuration (R3)

Which configuration the node may answer with depends on how it started:

| Start | R3 holds when | Bound |
|---|---|---|
| New single-node cluster (`wantBootstrap`) | at once | — |
| With Raft state on disk (`raftStateExists`: restart, kill, whole-cluster restart) | `Cluster.CaughtUp()` is true, or 20 s have passed since the process started | 20 s (OQ-1) |
| Without Raft state, with a join token (new node, wiped node that rejoins) | `Cluster.CaughtUp()` is true | none |

`Cluster.CaughtUp()` (e59b69b) is true when the node is the leader, or
has heard from a leader since it started and its FSM has applied every
entry up to the commit index it knows.

**A node with Raft state does not wait for a leader without a bound.**
In a whole-cluster restart with no leader
(FS-DnsStartupWholeClusterRestart) and on a follower that cannot reach
the leader (FS-DnsStartupMissingListDoesNotBlockForever), `CaughtUp`
stays false; after 20 s the node answers from the state restored at
step 1 of § 1.2, with its copies on disk. Entries committed after its
last snapshot are then missing until a leader is reachable; the
functional spec accepts this ("answers from its copies").

**A node with Raft state waits for the leader when one is reachable**,
so that an allowlist entry or a local DNS entry added after its last
snapshot applies from the first answer
(FS-DnsStartupAllRulesApplyFromFirstAnswer). T7 measured 10.8 s from
start to caught up; 20 s is about twice that and leaves 10 s of the
30-second bound of the functional spec. OQ-1 lists the alternative of
restoring the committed log at start, which removes this wait.

**A node without Raft state has nothing to answer with** until the
leader's snapshot is applied, so it waits for `CaughtUp` without a
bound. It cannot join without a leader anyway: `joinExistingCluster`
ends the process with `log.Fatalf` when the join fails.

**Interaction with fix/blocklist-format-and-delete.** That branch also
makes every `blocklistsync` pass wait for `CaughtUp`. Readiness may
depend on `CaughtUp` only through the table above: the 20-second bound
is what keeps FS-DnsStartupWholeClusterRestart from depending on a
leader. A node with every copy on disk needs no pass of
`blocklistsync` to be ready (R4 counts the copies on disk), and
`main` already seeds the legacy copies at start (step 2 of § 1.2).

### 2.4 Processed entries (R2)

`fsm.applied` (e59b69b) is stored before `onApply` runs, so `CaughtUp`
can be true while `App.onApply` is still rebuilding the engine for the
entry. A second index in `fsm`:

```
notified atomic.Uint64
```

* `Apply`: after `onApply` returns, `notified.Store(log.Index)`. When
  `store.Apply` fails, `onApply` is not called; `notified` is stored at
  once.
* `Restore`: after `onApply` returns, `notified.Store` of the snapshot
  index stored in `applied`.

`Cluster.SubscribersCurrent()` reads `notified`, then `applied`, and
returns whether they are equal. Both only grow, so equal values mean
that no apply was in progress at the moment `notified` was read. `App`
is one of the subscribers; its `onApply` rebuilds the engine
(`rebuildFilterIfChanged`) and calls `dnsWiring.Rebuild` before it
returns, so R2 means the engine and the handler in use reflect the
store.

Before `Boot`, `Rebuild` does nothing (8187e3d). `Boot` reads a fresh
snapshot, so its handler reflects every entry applied before it. If an
apply is in progress during `Boot`, R2 is false, and the `Rebuild` that
`onApply` makes after `Boot` returns brings the handler up to date
before R2 becomes true.

### 2.5 Lists (R4)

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

**The 60-second wait.** For each waited list, the readiness check
records the time it first saw it (the first evaluation in which the
list is waited). Once 60 s have passed since then, the list no longer
holds back R4: the node logs it (§ 5.1), and answers without it once the
other conditions hold. The engine keeps the list in
`MissingContent()`; if a copy arrives later (`blocklistsync`), the
engine is rebuilt with it as today.

During the wait, `blocklistsync` copies the list from the leader when
the node is caught up (e59b69b). When neither the leader nor the URL is
reachable (followers never download from the URL; only the leader's
refresh scheduler does), nothing arrives and the wait ends after 60 s
(FS-DnsStartupMissingListDoesNotBlockForever).

### 2.6 Timeline of the scenarios

| Scenario | R3 | R4 | Expected `ready` |
|---|---|---|---|
| FS-DnsStartupRefusesUntilReady, FS-DnsStartupFilteredAfterKill (leader reachable, copies on disk) | `CaughtUp`: T7 10.8 s at most | at `Boot` | ≤ 20 s |
| FS-DnsStartupFilteredAfterRejoin (no data, 2.8M domains) | `CaughtUp` after the snapshot | after the copies from the leader and the engine rebuild (T8: 4.10 s) | T8 order of magnitude, < 30 s |
| FS-DnsStartupAllRulesApplyFromFirstAnswer | `CaughtUp` | at `Boot` | ≤ 20 s, with the entries newer than the snapshot |
| FS-DnsStartupMissingListDoesNotBlockForever | 20 s (no leader) | "extra" waited from `Boot`, 60 s | about 60 s after `Boot`, < 90 s |
| FS-DnsStartupWholeClusterRestart | `CaughtUp` once a leader is elected, or 20 s after the start | at `Boot` | at `Boot` or 20 s after the start, whichever is later, < 30 s |
| FS-DnsStartupStateVisible | 20 s | "extra" waited, 60 s | `starting` at 10 s; `ready` at about 60 s |

## 3. Refusing queries while starting

### 3.1 Plain UDP: in the admission reader

`admissionReader.ReadUDP` (`internal/dns/reader.go`) gets one more case,
before admission:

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

The REFUSED response is the one of TS-DnsOverloadProtection § 3.4, built
by the same function, `refuseInPlace`, as that spec asks ("its
technical spec should call the same function"). The query is not
unpacked, no goroutine is started for it, and it costs what an overload
refusal costs (TS-DnsOverloadProtection § 3.3).

The reader reads the gate through a pointer set when the `Server` is
created, so a listener restart by `ServerHolder.Rebuild` keeps it.

### 3.2 TCP, DoH, DoT, DoH3 and DNSCrypt: in a handler wrapper

The functional spec covers every DNS query the node answers. These
transports have no reader hook that sees the packet before miekg/dns or
the HTTP server unpacks it, so the refusal is made in front of the
handler:

```
type gatedHandler struct { next dns.Handler; gate *Readiness }

func (h *gatedHandler) ServeDNS(w dns.ResponseWriter, r *dns.Msg) {
    if !h.gate.Ready() {
        h.gate.refused.Add(1)
        _ = w.WriteMsg(refusedMsg(r))
        return
    }
    h.next.ServeDNS(w, r)
}
```

* Plain TCP: `Server.Start` gives the `tcp4`/`tcp6` servers
  `&gatedHandler{next: s.wrapper, gate}`; the UDP servers keep
  `udpHandler` (§ 3.1 already refused).
* DoH, DoT, DoH3 and DNSCrypt: `dnsWiring` passes
  `gate.Wrap(handler)` to `start`, to `startDNSCrypt` and to every
  `UpdateHandler` call (§ 4.2). The `dnsListener` interface already
  takes a `dns.Handler`.

`refusedMsg(r)` returns a `*dns.Msg` with the fields of
TS-DnsOverloadProtection § 3.4: `SetRcode(r, RcodeRefused)` (ID,
opcode, RD, CD and the question copied), RA = 1, AA = TC = AD = 0, and
an OPT (UDP size 1232, version 0, DO copied, no options) when the query
has one. A unit test packs it and compares it with the bytes
`refuseInPlace` produces for the same query. Over DoH the response is
HTTP 200 with that message, as for any other DNS answer.

### 3.3 What a refused query records

As for an overload refusal: not in the query log, the live query
stream, the hourly aggregates or `skoed_dns_queries_total`, and no
new-device hook. The count is in the readiness log line (§ 5.1) and,
if the UoR chooses so, in a counter (OQ-3).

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
func (g *Readiness) Wrap(h dns.Handler) dns.Handler
```

Created by `main` before `dnsWiring.Boot` and passed to
`ServerHolder.Start` (new argument, stored like the `Admission`, and
passed to `New` and to every rebuilt `Server`).

### 4.2 `dnsWiring` (`cmd/skoed/dnswiring.go`, after 8187e3d)

* New field `gate *dnsengine.Readiness`. `Boot` passes
  `w.gate.Wrap(handler)` to `start` (DoH/DoT/DoH3) and to
  `startDNSCrypt`; `Rebuild` passes it to `UpdateHandler` and to the
  deferred `startDNSCrypt`. The handler parameter of `start` and
  `startDNSCrypt` changes from `*dnsengine.Handler` to `dns.Handler`;
  `NewEncryptedServer` and `NewDNSCryptServer` already take a
  `dns.Handler`. The plain server gets the unwrapped handler, since
  `ServerHolder` applies the gate itself (§ 3).
* New field `afterBuild func()`, called at the end of `Boot` and of
  `Rebuild`, after the plain server got the new handler, with `mu`
  held. It is `readiness.check` (§ 4.3), which takes none of the
  wiring's locks.

### 4.3 The readiness check (`cmd/skoed/readiness.go`)

A `readinessTracker` built in `main` right after `cluster.New`:

```
type readinessTracker struct {
    start       time.Time            // process start
    mode        startMode            // bootstrap | withRaftState | joining
    caughtUp    func() bool          // Cluster.CaughtUp
    current     func() bool          // Cluster.SubscribersCurrent
    booted      atomic.Bool          // set at the end of dnsWiring.Boot
    engine      func() *filter.Engine // App.GetFilterEng
    gate        *dnsengine.Readiness
    mu          sync.Mutex           // guards firstSeen and the log state
    firstSeen   map[string]time.Time // waited list → first evaluation that saw it
    logf        func(string, ...any)
}
func (t *readinessTracker) check()
func (t *readinessTracker) State() string   // "starting" | "ready"
```

`check` returns at once when the gate is already ready. Otherwise it
evaluates R1–R4 (§ 2.2), and on success calls `gate.SetReady()` and
logs (§ 5.1). It is called:

* at the end of `dnsWiring.Boot` and `Rebuild` (`afterBuild`);
* after the engine is rebuilt because a copy changed: `App` gets
  `OnFilterRebuilt(func())`, called at the end of
  `rebuildFilterIfChanged` when it built a new engine;
* every second by a ticker goroutine started before `Boot` and stopped
  once the node is ready, for the 20-second and 60-second bounds and for
  `CaughtUp` turning true on a heartbeat with no new entry.

The engine is read with `App.GetFilterEng`, under R2, so it is the
engine built for the configuration in the store.

## 5. Visibility

### 5.1 Log lines

Standard logger, as the other `dns:` lines:

```
dns: starting: refusing DNS queries until the lists are loaded
dns: no leader reached 20 s after start, answering from the local state
dns: blocklist "extra" not loaded after 60 s, answering without it
dns: ready: answering DNS queries 12.4 s after start (5 blocklists loaded, 1 not loaded: extra; 248 queries refused while starting)
```

The first line is logged by `Boot` once the listeners are bound. The
second is logged once, when R3 holds through the bound and not through
`CaughtUp`. The third is logged once per list whose wait ends. The last
is the "node logs when it starts answering" of the UoR decision of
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
nodes exactly when it matters. The status read on the follower changes
from `starting` to `ready` at the moment the gate opens, within the
5 seconds of the scenario.

`/health`, `/api/v1/cluster/health` and the management API stay as
they are: their readiness is a non-goal of the functional spec.

### 5.3 Blocklists listed by the node (OQ-4)

FS-DnsStartupMissingListDoesNotBlockForever requires the blocklists
listed by the follower to show "extra" as not loaded. With the
recommended option of OQ-4, no API change: `GET /api/v1/blocklists` on
that follower already returns `content_status: "missing"` and an empty
`local_content_sha256` for a URL list with a content version that the
node holds no copy of (`toBlocklistResponse`,
`internal/api/handlers/blocklists.go`). "Not loaded" in the scenario is
that value. The engine and `content_status` read the same cache, and
the engine is rebuilt synchronously when a copy is installed, so the two
agree except during that rebuild.

### 5.4 Web UI (OQ-5)

With the recommended option, the Cluster page and the cluster table of
the Dashboard (`web/src/views/Cluster.vue`, `Dashboard.vue`) show a
"starting" badge next to the sync state of a node whose `dns_state` is
`starting`, and nothing for `ready` or an absent value.
`web/src/api/types.ts` gets `dns_state?: 'starting' | 'ready'`.

## 6. API changes

Made in `specs/technical/management-api.openapi.yaml` with this draft:

* `components/schemas/ClusterNode`: optional `dns_state`, enum
  `[starting, ready]`, read-only, `x-tsid: TS-DnsStartupReadiness`,
  linked to FS-DnsStartupStateVisible and
  FS-DnsStartupMissingListDoesNotBlockForever.

`GET /api/v1/cluster/self` is an internal peer endpoint and is not in
the OpenAPI file; its response gets the same field.

No change to the blocklist schema with the recommended option of OQ-4.
With option B of OQ-4, `Blocklist` gets a read-only boolean `loaded`.

## 7. Interactions

### 7.1 Overload protection

* Order in the UDP reader: runt packet, QR = 1, not ready, then
  admission (§ 3.1). Startup refusals take no token and are not
  overload refusals.
* The overload log goroutine (`metrics.RunOverloadLog`) is unchanged; it
  logs nothing while the node is starting, since the overload counter
  does not move.
* TS-DnsOverloadProtection § 3.1 says the refusal loop can delay a
  listener shutdown by at most 2 s; the same holds for startup
  refusals, which use the same loop.

### 7.2 Rolling upgrade and mixed versions

Nothing is replicated: the state, the timers and the waited lists are
in the memory of each process. Upgrading in any order is safe.

* An upgraded node refuses while it starts after the upgrade; a node
  still on the previous version answers at once after a restart, as
  today.
* The status read on an upgraded node shows `dns_state` for itself and
  for upgraded peers, and no `dns_state` for peers on the previous
  version. A node on the previous version ignores the field in the
  `cluster/self` answer of an upgraded peer (Go's JSON decoder ignores
  unknown fields).
* The rolling upgrade (`specs/technical/rolling-upgrade.md`) waits for a
  peer's health and for the cluster status to show it as a healthy
  member, not for its DNS state. With an upgraded node refusing for up
  to 20 s after its restart, two nodes can refuse at the same time if
  the next node is restarted within that time. OQ-6 asks whether the
  rolling upgrade should also wait for `dns_state: "ready"`.

### 7.3 The node resolving names through itself

A host whose `/etc/resolv.conf` points to its own skoed resolves
through it, and gets REFUSED while skoed starts. Raft and the peer API
use the addresses of the members bucket and of the node's config, so
the cluster does not depend on it. A leader address given as a host
name in a join token, or a blocklist URL fetched by a leader during its
own start, fail during that window when the host has no other
nameserver. This is documented, not changed.

## 8. Cost on the query path

* UDP: one `atomic.Bool` load per packet in the reader, before
  admission. No lock, no allocation.
* TCP, DoH, DoT, DoH3, DNSCrypt: one `atomic.Bool` load per query in
  `gatedHandler`. UDP queries do not go through it.
* After `ready`, nothing else runs per query; the ticker of § 4.3 stops.
* While starting: one `atomic.Uint64` add per refused query.

The readiness check itself runs at most once per apply, per engine
rebuild and per second while starting. It reads two atomics, the
engine's `MissingContent()` slice and the clock.

## 9. Failure modes and limitations

* **No leader within 20 s on a restart while one exists but is slow to
  reach the node.** The node answers from its restored snapshot, which
  can miss the last entries (§ 2.3). The functional spec's
  FS-DnsStartupAllRulesApplyFromFirstAnswer then fails for an entry
  added after the snapshot. T7 measured 10.8 s to catch up. OQ-1
  option B removes this case.
* **A list deleted after the last snapshot**, on a node with no leader:
  the restored configuration still has the list, its copy was removed
  when the deletion was applied (e59b69b), so the node waits 60 s for it.
  This needs a deletion within the last 64 entries and a restart with
  no leader; the node then answers 60 s after `Boot`, inside the 90 s
  of FS-DnsStartupMissingListDoesNotBlockForever but outside the 30 s
  of FS-DnsStartupWholeClusterRestart. OQ-1 option B removes this case
  too.
* **A joining node whose join is slow** refuses until the leader's
  snapshot is applied, without a bound (§ 2.3). If the join fails, the
  process exits as today.
* **No response before the listeners are bound.** From the process
  start to `Boot` (engine built from the copies, API started), the DNS
  port is not bound and queries get no response (ICMP port unreachable
  for UDP, connection refused for TCP). The functional spec allows no
  response while the process is down; OQ-2 asks whether the listeners
  should be bound earlier to send REFUSED in that window too.
* **A list lost while running** (copy deleted from disk, failed
  refresh) is not a readiness matter (non-goal).
* **Refusing is not forwarding**: clients with a single configured
  server see failures while the node starts (the documentation already
  tells administrators to give clients at least two nodes,
  TS-DnsOverloadProtection § 8).

## 10. Test hooks

None. The acceptance tests stop, kill and start the skoed process
through the existing cluster harness (`KillNode`, `startProcess`,
`RestartNode`), read `dns_state` from `GET /api/v1/cluster/status` on
the node under test, read `content_status` from `GET /api/v1/blocklists`,
and read the log lines from the node's standard log, as existing tests
do. No `SKOED_TEST_MODE` behavior is added; the 20-second and 60-second
bounds are the same in tests.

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
  `(no response | REFUSED)* NXDOMAIN*`, with "no response" allowed only
  before the first response (OQ-2);
* no outcome is NOERROR;
* the first NXDOMAIN is within 30 s of the start (or of the join).

### 11.2 Per scenario

| FSID | Setup | Measurement |
|---|---|---|
| FS-DnsStartupRefusesUntilReady | Background; stream to a follower; SIGTERM, wait for the exit, start the process | § 11.1 from the exit |
| FS-DnsStartupFilteredAfterKill | as above with `KillNode` then `startProcess` (the harness plays the service manager) | § 11.1 from the kill |
| FS-DnsStartupFilteredAfterRejoin | a follower is stopped and its data dir wiped, then started on the same address with a new join token in its config, as in T8; list size per OQ-7 | § 11.1 from the start; first NXDOMAIN within 30 s of the join |
| FS-DnsStartupAllRulesApplyFromFirstAnswer | allowlist entry and local DNS entry added right before the restart (so they are newer than the follower's last snapshot); a fake upstream answers `safe.tracker.example.com` with 203.0.113.20 and records the names it receives | first non-REFUSED answers carry 203.0.113.20 and 192.168.1.10; the fake upstream never sees `nas.home.arpa` |
| FS-DnsStartupMissingListDoesNotBlockForever | "extra" created while every node is up; the follower is stopped, its `blocklists/extra.list` removed, the two other nodes stopped, the list server answers 503; the follower is started alone | ready within 90 s; NXDOMAIN for `tracker.example.com`; `content_status: "missing"` for "extra"; `dns_state: "ready"` for the follower's entry |
| FS-DnsStartupWholeClusterRestart | list server answers 503; streams to each node; the 3 processes killed and started together (OQ-8) | § 11.1 on each node; NXDOMAIN within 30 s on each |
| FS-DnsStartupStateVisible | setup of FS-DnsStartupMissingListDoesNotBlockForever, with the stream | at 10 s after the start: `dns_state: "starting"` on the follower's entry and REFUSED on the stream; once the stream gets NXDOMAIN, `dns_state: "ready"` within 5 s; the "dns: ready" line is in the log |

The test of FS-DnsStartupMissingListDoesNotBlockForever removes the
copy from the data dir instead of cutting the follower's access to the
leader with iptables: the other nodes are stopped anyway ("the leader
is not reachable"), so the test needs no root, and the follower still
has "extra" in its configuration.

Existing tests that wait for "any DNS answer" after a restart
(`bcdWaitDNSAnswer` in `blocklist_content_distribution_test.go`, used by
`TestBlocklistContentSurvivesRestartOffline`) must wait for an answer
other than REFUSED: with this feature, their first answer is REFUSED.
They are updated in the test phase of this feature.

### 11.3 CI and bench

* CI (GitHub Actions `acceptance` job, not root): every FSID. The
  60-second wait makes FS-DnsStartupMissingListDoesNotBlockForever and
  FS-DnsStartupStateVisible take about 70 s each; with `t.Parallel()`
  as the other cluster tests, the job grows by about 2 minutes.
* Bench (Proxmox LXC host of demos/perf-5node-lxc, as in T8): with the
  recommended option of OQ-7, FS-DnsStartupFilteredAfterRejoin is run
  there with 2 CPU cores and 2 GB per node and 2.8M domains, and kept
  as the demo evidence; CI runs it with 100,000 domains and no CPU or
  memory limit.

## 12. Open questions (for the UoR)

**OQ-1 — Which state does a restarted node answer from when no leader
reaches it?**
At start, hashicorp/raft restores the latest snapshot and applies the
later entries only once a leader sends the commit index (§ 1.2).
* A. Wait for `CaughtUp` at most 20 s, then answer from the restored
  snapshot with the copies on disk (§ 2.3). No Raft change. A restart
  refuses until caught up (T7: 10.8 s); the cases of § 9 remain.
* B. Restore the committed log at start: hashicorp/raft v1.8.0 has
  `Config.RestoreCommittedLogs`, which needs a log store that records
  the commit index (whether raft-boltdb v2.4.2 does is to be checked;
  otherwise a wrapper that stores it in the stable store). The node
  then starts with the state it had when it stopped and R3 holds at
  once for a node with Raft state. A Raft change with its own decision
  record and tests.
* C. A now, B as a separate TODO item.

Recommendation: C.

**OQ-2 — Should the DNS listeners be bound before the lists are
loaded?**
* A. No: they are bound at `Boot` as today; queries sent before get no
  response, like queries sent while the process is down (§ 9).
* B. Yes: the plain UDP/TCP listeners are bound right after the config
  is read, with only the refusal path, and `Boot` installs the handler.
  Clients move to their next server at once instead of after their
  timeout, but `ServerHolder` and the start order change.

Recommendation: A.

**OQ-3 — How are the queries refused while starting counted?**
* A. A separate counter, `skoed_dns_startup_refused_total`, read from
  `Readiness.Refused()` at scrape time, as the overload counter.
* B. No metric: the count is in the "dns: ready" log line (§ 5.1), and
  the state is in the cluster status. The functional spec asks for no
  metric.
* C. The overload counter. Rejected in advance by
  TS-DnsOverloadProtection § 6.1, which excludes startup refusals.

Recommendation: B.

**OQ-4 — How do the blocklists listed by a node show a list that is
not loaded?**
* A. The existing `content_status: "missing"` (§ 5.3). No API change;
  it covers the URL lists with a content version, the only ones that
  can be missing on one node.
* B. A new read-only `loaded` boolean on every blocklist, from the
  engine in use (`MissingContent()`): true for inline lists, false for
  disabled lists and for URL lists with no content.

Recommendation: A.

**OQ-5 — Does the web UI show the DNS state?**
* A. API only.
* B. A "starting" badge on the Cluster page and in the cluster table of
  the Dashboard (§ 5.4).

Recommendation: B.

**OQ-6 — Should the rolling upgrade wait for an upgraded node to be
ready before upgrading the next one?**
* A. No change in this feature (§ 7.2). Two nodes can refuse at the
  same time during a rolling upgrade, for up to 20 s.
* B. Yes: after the existing waits, wait up to 60 s for `dns_state:
  "ready"` when the peer reports it. A behavior change of the rolling
  upgrade, which needs its own scenario in `rolling-upgrade.feature`.

Recommendation: A, with B added to `TODO.md` as a separate item.

**OQ-7 — Where does FS-DnsStartupFilteredAfterRejoin run with
2.8M domains on 2 cores and 2 GB?**
* A. Bench on the Proxmox LXC host, as T8, kept as the demo evidence;
  CI runs the same test with 100,000 domains and no limits.
* B. CI with 2.8M domains: three nodes holding the list in the 7 GB
  of a GitHub runner, without the CPU and memory limits of the
  scenario.
* C. Bench only.

Recommendation: A.

**OQ-8 — How does the CI test of FS-DnsStartupWholeClusterRestart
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
