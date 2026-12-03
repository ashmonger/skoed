---
x-tsid: TS-DnsOverloadProtection
x-fsid-links:
  - FS-DnsOverloadCapacityConfigurable
  - FS-DnsOverloadAnswersUpToCapacity
  - FS-DnsOverloadRefusesExcess
  - FS-DnsOverloadFilteringKept
  - FS-DnsOverloadMemoryBounded
  - FS-DnsOverloadRecoversWhenLoadDrops
  - FS-DnsOverloadNoRefusalBelowCapacity
  - FS-DnsOverloadVisibleToAdministrator
---

# TS-DnsOverloadProtection — DNS capacity and admission on the plain UDP listeners

Validated by the UoR on 2026-11-27.

Functional spec: `specs/functional/dns-overload-protection.feature`
(validated 2026-11-27). Target release: v0.6.0. UoR decisions on the
design choices: § 11.

## 1. Context

In v0.5.1 nothing limits the queries a node accepts. miekg/dns
(v1.1.73) reads each UDP packet in one goroutine per listener and starts
one goroutine per packet (`go srv.serveUDPPacket(...)`), with no limit.
When packets arrive faster than the handler finishes them, goroutines
pile up: 274,239 goroutines and 1.5 GB of RSS after 24 s in the
5-node run of 2026-11-26 (demos/perf-5node-lxc/REPORT.md, Findings 1). v0.5.1 removed
the two serialized steps found there (the device-new hook now uses
`DeviceNewQueue`, the query log is a ring without `copy()`). The AdGuard
Home comparison of 2026-11-27 measured that build on a single node with
1 core, at 512 MB and at 1 GB of memory (results on the perf host in
`/root/perf/results/adguard-compare/`, not in the repo):

| 1 core, v0.5.1 hot-path build | 512 MB | 1 GB |
|---|---|---|
| Maximum throughput at full rate, cached names | 60,672 qps | 43,120 qps |
| Maximum throughput at full rate, cache misses | 14,021 qps | 13,504 qps |
| Maximum throughput at full rate, 70/20/10 mix | 34,451 qps | 26,144 qps |
| Capacity: highest step with < 1 % loss and p99 < 50 ms, 70/20/10 mix | 25,000 qps | 17,500 qps |

The capacity row is the 17,500–25,000 qps of TODO.md; the maximum
throughput rows are the rates reached when sending as fast as possible,
with more loss. In the 1 GB run the container was pinned to host CPU 0,
which probably explains the lower figures (unconfirmed). Above these
rates the node still accepts every packet: excess queries are lost,
never refused, and the backlog is unbounded.

This spec adds a per-node token bucket in front of the plain UDP
listeners. Queries above the DNS capacity receive REFUSED before a
goroutine is started for them.

## 2. Config and storage

### 2.1 Setting

| | |
|---|---|
| Name | `dns.capacity_qps` (JSON and YAML) |
| Go field | `config.DNSConfig.CapacityQPS int` with tags `yaml:"capacity_qps,omitempty" json:"capacity_qps"` (no `omitempty` in JSON, so a stored 0 is returned as 0) |
| Type | integer, queries per second |
| Stored values | `0` (or absent): not set, the node follows the shipped default. `100`–`1000000`: set by the administrator, kept even when equal to the current default. |
| Shipped default | `DefaultDNSCapacityQPS` in `internal/config`: 37,000, measured, see § 9 Default capacity. |
| Effective value | `CapacityQPS` when it is not 0, otherwise `DefaultDNSCapacityQPS` (`DNSConfig.EffectiveCapacityQPS()`); shown as `capacity_qps_effective` (§ 7). |

`Config.Defaults()` does not fill the field: a cluster where the
administrator never set it follows the shipped default, including when a
later release changes the default (decision D-2).

`Config.Validate()` rejects a value that is not 0 and outside
100–1,000,000. The same check runs on `PATCH /api/v1/settings` and on
`POST /api/v1/config/import`. The lower bound keeps a typing error from
making a node refuse almost everything; it is also low enough for the
acceptance tests (§ 10). The upper bound is above anything a node
answers (§ 1).

### 2.2 Storage and replication

The setting is cluster-wide, like the other DNS settings
(`dns.mode`, `dns.upstream_timeout_seconds`, `dns.cache`): it is a field
of `config.DNSConfig`, stored in bbolt bucket `config_settings`, key
`dns` (`applySettingsPatch`, `internal/cluster/store.go`). It is written
through `App.WithWriteLock`, which commits the snapshot with one Raft
`ConfigImport` command. It is part of the shadow YAML and of
`GET /api/v1/config/export`. No new Raft command, bucket or key.

### 2.3 Applying a change

Every node applies the committed entry in its FSM, then runs
`App.onApply` → `rebuildDNS` (`cmd/skoed/main.go`) →
`ServerHolder.Rebuild`. `Rebuild` calls `Admission.SetRate(cfg.EffectiveCapacityQPS())`
before it swaps the handler or restarts the listeners. This is the path
every DNS setting already takes, within the 5-second propagation bound
of `cluster-config-sync.feature` (FS-DnsOverloadCapacityConfigurable).

The `Admission` value is created once by `ServerHolder.Start`, with the
rate of the configuration `Start` builds, and kept for the life of the
process. A `Rebuild` before `Start` returns early (`holder.go`, `h.srv ==
nil`), so a change applied during startup reaches the bucket through
the configuration `Start` reads. A rebuild (every Raft apply calls
`rebuildDNS`, including stats and lease writes) or a listener restart
reuses it, so its bucket is never refilled by a rebuild. `SetRate` with
an unchanged rate does nothing.

## 3. Admission

### 3.1 Where

In `internal/dns/server.go`, `Server.Start` sets `DecorateReader` on the
`dns.Server` of each UDP listener (`udp`, `udp6`, and the `udp` fallback
when both address families are off). The decorated reader
(`admissionReader`) wraps miekg/dns's packet read, before miekg/dns
starts a goroutine and before it unpacks the message:

```
ReadUDP(conn, timeout):
  conn.SetReadDeadline(now + timeout)                    // once per call, not per pass
  loop:
    n, session, err := dns.ReadFromSessionUDP(conn, buf) // buf owned by the reader
    if err: return err                                   // miekg/dns handles it as today
    if n < 12: hand the packet to miekg/dns as today (not counted)
    if QR bit set: drop it, continue loop (not counted)
    if admission.inFlight.Load() < 4096 and admission.Allow():
          copy buf[:n] into a new slice, return it to miekg/dns
    else: write REFUSED in place in buf (§ 3.4), dns.WriteToSessionUDP(conn, buf[:m], session),
          admission.refused.Add(1), continue loop
```

The in-flight check comes first, so a query refused by the cap does not
take a token (§ 4, decision D-1).

`buf` is 512 bytes, the size miekg/dns uses today: skoed sets no
`UDPSize`, so miekg/dns reads into `MinMsgSize` (512) buffers, and a
larger query is handled as it is today.

The read deadline is set once per `ReadUDP` call, before the loop, as
the default reader does. Setting it again on each pass would overwrite
the past deadline `ShutdownContext` sets to stop the read loop for as
long as packets keep arriving. Once that deadline has passed, the read
returns an error and the loop ends.

The reader cannot see the server's `lock` and `started` fields. When
`ShutdownContext` sets its past deadline between the `isStarted()`
check of `serveUDP` and the reader's own `SetReadDeadline`, the reader
overwrites it, and the refusal loop goes on until its own deadline:
now + 2 s (`dnsTimeout`, since skoed sets no `ReadTimeout`). So
`Shutdown`, and the listener restart of `Rebuild`, can be delayed by at
most 2 s.

A packet with QR = 1 is dropped in the reader, which is what miekg/dns
does today (`defaultMsgAcceptFunc` returns `MsgIgnore`), without
starting a goroutine for it.

Not counted and not limited: plain DNS over TCP, DoH (HTTP/2 and
HTTP/3), DoT and DNSCrypt. They are separate servers
(`EncryptedServer`, `DNSCryptServer`, and the `tcp`/`tcp6`
`dns.Server`) and the functional spec makes them a non-goal. They do not
consume tokens.

Counted: every UDP packet of at least 12 bytes with QR = 0 received on
the plain DNS port, whatever its opcode, question or client address
(the trusted subnets are checked later, by the recursor, and only in
recursive mode). Packets with QR = 1 are never answered, so skoed cannot
be made to answer responses.

Admission does not look at the query name. An admitted query goes
through the unchanged handler, with filtering, local entries and cache
as today, so a blocked name admitted during overload is still blocked
(FS-DnsOverloadFilteringKept).

### 3.2 Token bucket

One bucket per node, shared by the IPv4 and IPv6 listeners. Rate C =
effective `dns.capacity_qps`, burst B = C (one second's worth, decided
2026-11-27).

State, in integer units of 1/10⁹ token so no floating point is used:

```
mu       sync.Mutex
rate     int64   // C, tokens per second
level    int64   // current tokens × 1e9, 0 ≤ level ≤ rate × 1e9
last     int64   // ns since base, at the last refill
base     time.Time  // time.Now() at creation; carries the monotonic clock
```

`Allow()`:

```
now := int64(time.Since(base))        // monotonic, not affected by clock changes
mu.Lock()
elapsed := now - last; last = now
if elapsed > 1e9 { elapsed = 1e9 }    // a full second refills the bucket; also avoids overflow
level = min(level + elapsed × rate, rate × 1e9)
ok := level ≥ 1e9
if ok { level -= 1e9 }
mu.Unlock()
return ok
```

`SetRate(c)`: under `mu`, refill at the old rate up to now, set
`rate = c`, then `level = min(level, c × 1e9)`.

At creation the bucket is full (`level = rate × 1e9`). With
C ≤ 1,000,000, `rate × 1e9` ≤ 10¹⁵ and `elapsed × rate` ≤ 10¹⁵, far
below the int64 limit.

One short lock: `Allow` runs only on the reader goroutines (one per UDP
listener, so at most two contend), holds the lock for a few arithmetic
operations and allocates nothing.

Properties used by the scenarios:

* Over any interval of T seconds, at most C × T + C queries are admitted
  (FS-DnsOverloadCapacityConfigurable: 60 × 2,000 + 2,000 = 122,000).
* A load at a rate r ≤ C never empties a full bucket, so nothing is
  refused (FS-DnsOverloadNoRefusalBelowCapacity).
* At 2 × C from a full bucket, refusals start after 1 second, then C
  queries per second are admitted (FS-DnsOverloadAnswersUpToCapacity).

### 3.3 What a refused query costs and what is recorded

A refused query gets no goroutine, is not unpacked by miekg/dns and does
not reach `Handler.ServeDNS`. So it:

* is not written to the query log, the live query stream or the
  query-log aggregates;
* does not call the device-new hook;
* is not counted in `skoed_dns_queries_total` or
  `skoed_dns_query_duration_seconds`.

Why: the query log append and the per-query work of `ServeDNS` are what
limits the answer rate (§ 1). Recording refused queries there would spend
the CPU the refusal is meant to save, and at 2 × C half of the 10,000
query-log entries would be refusals, hiding the answered queries. The
refused queries are visible through the counter and the log line of § 6.

Cost: one `recvmsg` and one `sendmsg` system call and a few byte
operations on the reader goroutine. The only allocations are those of
miekg/dns and the standard library for every packet: `ReadMsgUDP`
allocates the `*net.UDPAddr`, `ReadFromSessionUDP` the session and its
control-message buffer, and `WriteToSessionUDP` marshals a control
message to set the source address on wildcard listeners
(`correctSource`). That is a few hundred bytes per refused packet, all
garbage at once; nothing is kept after the next read. A write error on
the refusal path is ignored, as miekg/dns does for answers.

### 3.4 REFUSED response format

Built in place in the request buffer, so it is never longer than the
request:

| Part | Value |
|---|---|
| ID | copied from the query |
| QR | 1 |
| Opcode | copied |
| AA, TC, AD | 0 |
| RD, CD | copied |
| RA | 1 (as every other skoed response) |
| Z | 0 |
| RCODE | 5 (REFUSED) |
| QDCOUNT | 1 and the question copied byte for byte, when the query has QDCOUNT = 1 and its name is a sequence of uncompressed labels inside the packet; otherwise 0 and no question |
| ANCOUNT, NSCOUNT | 0 |
| ARCOUNT | 1 when the question was copied and the query carries exactly one OPT record (found by walking the additional section when ANCOUNT = NSCOUNT = 0), else 0 |
| OPT | root name, type 41, UDP payload size 1232, extended RCODE 0, version 0, DO copied from the query, no options |

Malformed cases, each still answered REFUSED and counted:

* Question that cannot be parsed (compression pointer, label past the
  end of the packet, QDCOUNT ≠ 1): QDCOUNT = 0 and no OPT, since the
  additional section cannot be located.
* More than one OPT record, or an additional section that cannot be
  walked: treated as malformed, REFUSED without OPT.
* EDNS version above 0: REFUSED with the OPT above (version 0), not
  BADVERS, the same as for admitted queries today: skoed sends BADVERS
  nowhere. BADVERS support is out of scope.

No Extended DNS Error option and no cookie. The startup readiness
feature (dns-startup-readiness.feature, pending) decided to send "the
same response"; its technical spec should call the same function.

## 4. Memory bound

FS-DnsOverloadMemoryBounded allows 200 MB of growth over the level with
lists loaded and no DNS load. The bound comes from four points:

1. **Refused queries hold no memory.** They are answered on the reader
   goroutine from a buffer the reader reuses (§ 3.3). Packets the
   reader cannot read in time wait in the kernel socket buffer
   (`net.core.rmem_default`, outside the process) and the kernel drops
   them when it is full; the functional spec allows 2 % of the queries
   sent to get no response.
2. **Admitted queries are at most C per second**, so the goroutines in
   flight are about C × the mean handling time. With the Background (70 %
   cached, 10 % blocked, 20 % cache misses answered upstream within
   10 ms), the mean is about 0.2 × 11 ms + 0.8 × 0.05 ms ≈ 2.3 ms: about
   85 goroutines in flight at C = 37,000, a few hundred with jitter,
   each with an 8–32 KB stack — under 10 MB.
3. **The other per-query structures are bounded**: DNS cache and query
   log at 10,000 entries each (about 10 MB and 3 MB when full), the
   device-new queue at 1,024 IPs and its checked map at 65,536.

4. **At most 4,096 admitted queries are in flight** (decision D-1).
   Without it, point 2 depends on the upstream: with an upstream that
   times out (3 s by default), C × 3 s goroutines wait, e.g. 111,000 at
   C = 37,000, 0.9–3.5 GB. With it, they hold at most
   4,096 × 32 KB = 128 MB of stacks.

The in-flight count is `Admission.inFlight`, an `atomic.Int64`. Today
the UDP and TCP `dns.Server`s share one handler, `s.wrapper`
(`swappableHandler`). The UDP servers get their own handler,
`udpHandler`, which wraps `s.wrapper`: it adds 1 to `inFlight` when
`ServeDNS` starts and subtracts 1 when it returns (`defer`). The TCP
server keeps `s.wrapper` and is not counted. The reader reads
`inFlight` before admitting a packet (§ 3.1); when it is 4,096 or more,
the packet receives REFUSED and is counted in
`skoed_dns_overload_refused_total` like a refusal above the capacity.

Counting in the handler, not in the reader, keeps the count right for
packets that miekg/dns rejects before calling the handler (header
refused by `MsgAcceptFunc`, unpack error). The cost is that packets
handed to miekg/dns whose goroutine has not entered `ServeDNS` yet are
not counted, so the cap can be exceeded by those few; they are still
limited to C per second by the bucket. The cap is fixed, not a setting.
Below capacity with a normal upstream it is never reached (point 2: a
few hundred at most), so it does not cause refusals below capacity
(FS-DnsOverloadNoRefusalBelowCapacity).

**GOMEMLIMIT.** When the `GOMEMLIMIT` environment variable is not set,
`main` sets `debug.SetMemoryLimit` at start to 80 % of the smaller of:

* the smallest numeric `memory.max` (cgroup v2) or
  `memory.limit_in_bytes` (cgroup v1) on the path from the process's
  cgroup (`/proc/self/cgroup`) up to the root of its cgroup namespace
  ("max" is not numeric; cgroup v1 shows "unlimited" as a very large
  number, which the minimum discards);
* `MemTotal` from `/proc/meminfo`.

On Proxmox LXC the limit is set on `lxc/<vmid>`, above the namespace
root `lxc/<vmid>/ns` where `memory.max` reads `max`, so the cgroup walk
finds nothing; lxcfs makes `/proc/meminfo` show the container's limit
instead. On a host or VM without a limit, `MemTotal` is the memory of
the machine. Each source is an upper bound of the memory the process
can use, so the result can only be too high, never too low. The value
and its source (`cgroup` or `meminfo`) are logged once at start, on the
same line as `runtime.GOMAXPROCS(0)`. The other 20 % is left for memory the Go runtime
does not manage (bbolt's mmap, Raft log files in the page cache). This
does not create the 200 MB bound (points 1–4 do); it makes the garbage
collector run harder before the cgroup kills the process if something
else grows. When the operator sets `GOMEMLIMIT`, it is used as is.

`GOMAXPROCS` is left to the Go runtime, which reads the cgroup CPU limit
since Go 1.25 (go.mod: Go 1.27).

## 5. Recovery

**Refusals stop within 5 seconds of the drop.** When the arrival rate
falls to 25 % of C, the bucket gains 0.75 × C tokens per second, so the
last refusal comes at most about 1/C second after the load drops below
C. No backlog is left to drain: admitted queries were at
most C per second (§ 4), and the kernel socket buffer holds a few
hundred packets, read in milliseconds. The 5 seconds of
FS-DnsOverloadRecoversWhenLoadDrops are a margin for the measurement.

**Memory within 50 MB of the level before the load, within 5 minutes.**
The memory that stays in use after the load is the DNS cache and query
log, about 13 MB when full (§ 4). The rest is free heap and stack
memory, which the Go runtime's background scavenger returns to the
system once a garbage collection has lowered the heap goal; with no
load, the runtime forces a collection at least every 2 minutes. We rely
on the scavenger and do not call `debug.FreeOSMemory`.

In Findings 1 the node still held 458 MB 120 s after the load stopped,
with 33 goroutines left. That memory is probably mostly the heap and
stack spans freed by the 300,000 goroutines and not yet returned by the
scavenger (the runtime also keeps the descriptors of exited goroutines
for reuse, a smaller share). Once refused queries get no goroutine and
admitted ones are limited to C per second, the number of goroutines
does not grow with the overload, so there is little to return.

If the bench run (§ 9) shows the memory above the 50 MB bound after
5 minutes, the fallback is one `debug.FreeOSMemory()` call 60 s after
the last refusal, at most once per 5 minutes.

## 6. Visibility

### 6.1 Metric

| Series | Type | Labels |
|---|---|---|
| `skoed_dns_overload_refused_total` | counter | — |

Help: "DNS queries refused on the plain UDP listeners because the node
was above its DNS capacity or had 4096 queries in flight." It counts
only refusals for overload (above the capacity, § 3.2, or at the
in-flight cap, § 4), not those for clients outside the trusted subnets
or (later) during startup.
`metrics.New` runs before `ServerHolder.Start` creates the `Admission`,
so the collector gets a func in `metrics.Options`
(`OverloadRefused func() uint64`, like `CacheStats`) and calls it at
scrape time; the func reads the `Admission` atomic counter, or returns 0
before `Start`. The counter keeps counting across rebuilds. The counter
is incremented when the refusal is decided, before the send, so its
increase is at least the number of REFUSED responses clients receive,
and exceeds it only by responses lost on the way back
(FS-DnsOverloadVisibleToAdministrator). Listed in prometheus-metrics.md.

### 6.2 Log line

A goroutine, started in `main` right after `ServerHolder.Start`, reads
the counter every 60 s (`time.Ticker`). When it increased since the
previous tick, it logs one line with the standard logger (stderr, the
journal under systemd):

```
dns: overloaded: refused 61234 queries in the last 60 s (DNS capacity 2000 queries per second)
```

At most one line per 60-second interval, and none while nothing is
refused. During a 1-minute overload starting at t0, one tick falls
between t0 + 1 s (when refusals start) and t0 + 61 s, so the line is in
the log 70 s after t0.

## 7. API

No new operation. The setting is a property of the existing DNS settings
(`components/schemas/Settings` and `SettingsPatch` in
management-api.openapi.yaml, with `x-tsid: TS-DnsOverloadProtection`):

* `GET /api/v1/settings` returns, under `dns`:
  * `capacity_qps`: the stored value, 0 when the cluster follows the
    shipped default;
  * `capacity_qps_effective` (read-only): the capacity the nodes apply,
    never 0;
  * `capacity_qps_default` (read-only): the shipped default.

  Scope `read`, as today. Returning the stored value keeps a GET → PATCH
  round trip (e.g. a settings form that sends back what it read) from
  turning "follows the default" into a value pinned to today's default.
  "The DNS settings show the default DNS capacity"
  (FS-DnsOverloadCapacityConfigurable) is `capacity_qps_effective`
  equal to `capacity_qps_default`.
* `PATCH /api/v1/settings` with `{"dns": {"capacity_qps": 2000}}` sets
  it; `0` clears it so the shipped default applies. Scope `write`, as
  today. Forwarded to the leader like every write.
* Validation: a value that is not an integer gives 400 `invalid JSON: …`
  (existing decoder); a value that is not 0 and outside 100–1,000,000
  gives 400 with `{"error": "dns.capacity_qps must be 0 (default) or
  between 100 and 1000000"}`. Nothing is committed on a 400.
* The PATCH response carries the same three fields as the GET response.
* `GetSettings` serializes `config.DNSConfig` directly today
  (`settingsResponse.DNS`, `internal/api/handlers/settings.go`). Both
  responses now use `dnsSettingsResp`, which embeds `config.DNSConfig`
  and adds `capacity_qps_effective` and `capacity_qps_default`.

### 7.1 Web UI (decision D-4)

The DNS settings page gets a number field "DNS capacity (queries per
second)", next to the other DNS settings:

* It shows `capacity_qps` when it is not 0. When it is 0, the field is
  empty and its placeholder shows `capacity_qps_default`, with the hint
  "Default: <capacity_qps_default>".
* Saving sends `capacity_qps` with the field value, or 0 when the field
  is empty, so a form saved without touching the field keeps following
  the default.
* A 400 from the PATCH is shown next to the field, as for the other DNS
  settings.

## 8. Failure modes and non-goals

* **Above what the reader can refuse.** One reader goroutine per
  listener refuses at the rate of one core's system calls (on the order
  of 100,000 packets per second). Above that, packets are dropped by the
  kernel without a response. Memory stays bounded (§ 4); the functional
  spec only covers 2 × C.
* **Unprotected listeners.** TCP, DoH, DoT and DNSCrypt are not limited
  (non-goal). A flood on them can still slow the node, and their queries
  are not counted against C.
* **Capacity set too high.** If the administrator sets C above what the
  node answers, admitted queries wait for CPU (at most 4,096 in flight,
  § 4, then REFUSED), and the CPU left for Raft heartbeats shrinks, so a
  leader can lose its leadership. The default is measured with the
  leader under 2 × C (FS-DnsOverloadMemoryBounded, "no leader election")
  so this does not happen on 2 cores / 2 GB at the default; above it,
  the administrator takes that risk.
* **Rolling upgrade.** A v0.5.1 node does not know `capacity_qps`:
  * every `WithWriteLock` write committed by a v0.5.1 node (16 call
    sites re-import the full snapshot; `importM1Config`,
    `internal/cluster/store.go`, rewrites the `dns` key) drops the
    field, which puts the cluster back on the default;
  * a v0.5.1 follower that applies a `ConfigImport` from a v0.6.0 node
    drops the field from its own bbolt, so after the upgrade the nodes
    can briefly differ until the next write.

  Setting the capacity again once every node runs v0.6.0 is therefore
  required, and the release note says so. Until then the affected nodes
  apply the shipped default: a cluster on smaller nodes that set a
  lower capacity goes back to the shipped default until it sets the
  capacity again.
* **No per-client fairness, no priority, no forwarding of the excess to
  another node, no change to the answer rate itself** (non-goals). A
  client that sends most of the queries takes most of the capacity.
* **Clients with one configured server** see REFUSED as a failure; the
  documentation tells administrators to give clients at least two nodes
  (decided 2026-11-27).

## 9. Default capacity

### 9.1 Result

| Date | Commit | Bench | C (qps) | Scenarios |
|---|---|---|---|---|
| 2026-12-02 | 9104427 (`skoed v0.5.2-34-g9104427`) | § 9.2 on ns3081405.ip-147-135-254.eu, with the deviation below | 37,000 | the three 2 × C scenarios pass for 15 minutes at 74,000 qps |

`DefaultDNSCapacityQPS` = **37,000**: the C confirmed by the procedure
of § 9.2. Raw results: `/root/perf/results/capacity-20261202/` on the
perf host.

Screening, 2 minutes at 2 × C:

| C (qps) | Result | Answered or REFUSED |
|---|---|---|
| 28,000 | pass | — |
| 39,000 | fail | 96.478 % |
| 33,000 | pass | — |
| 36,000 | pass | — |
| 37,000 | pass | 98.262 % |
| 38,000 | fail | 97.484 % |

Confirmation at C = 37,000, 15 minutes at 74,000 qps:

| | Follower run (FS-DnsOverloadAnswersUpToCapacity, FS-DnsOverloadRefusesExcess) | Leader run (FS-DnsOverloadMemoryBounded) |
|---|---|---|
| Answered, mean | 37,005/s (lowest minute 36,999.6/s) | 37,004/s |
| Answered or REFUSED | 98.194 % | 98.085 % |
| p99 of answers | 12.54 ms | 12.80 ms |
| p99.9 of all responses | 19.45 ms | 19.97 ms |
| Restart, election | none (term 19 → 19) | none (term 20 → 20) |
| Memory | peak about +125 MB above the first idle level of the day (85 MB) | RSS 171.9 → 176.3 MB over the run, peak about +91 MB above 85 MB |
| Refusals | `skoed_dns_overload_refused_total` increase = REFUSED received (32,060,738); 15 `dns: overloaded` log lines | — |

Cache hit ratio: 77.7 % (at least 65 % required).

The binding criterion is the 98 % bound on answered or REFUSED queries.
The lost queries are dropped at the node's UDP receive buffer (the
`RcvbufErrors` counter matches them), with the node at about 1.3 of its
2 cores.

Deviation (D-5): the load generator and Knot share physical cores 2–3
with n1 and n3, including the leader in the follower runs; n1 and n3
run with GOMAXPROCS 4 under a 2-CPU quota; host processes may run on
CPUs 4–5; the "ads" list is synthetic (99,999 names plus
`tracker.example.com`). Node under test: cpuset 0-1, GOMAXPROCS 2.

### 9.2 Procedure

Bench: the Proxmox host of demos/perf-5node-lxc (Xeon E3-1230 v6, 4
cores / 8 threads).

* 3 skoed nodes in unprivileged Debian 13 LXC containers, each with 2
  CPU cores, 2048 MB of memory and no swap, running the v0.6.0
  candidate. The node under test gets 2 logical CPUs, one thread on
  each of 2 physical cores, with the sibling threads of those cores
  left idle (GOMAXPROCS 2). The CPU ids are taken from `lscpu -e` at
  bench time and set with a raw `lxc.cgroup2.cpuset.cpus` line; Proxmox
  `cores: 2` alone only limits the CPU count and lets the threads
  move, so the container config is checked for both. The load
  generator and Knot are pinned to the other 2 physical cores, and the
  two other skoed nodes run on the same cores as Knot. Each result
  records the node's `cpuset.cpus.effective` and the GOMAXPROCS skoed
  logs at start.
* Upstream: Knot answering the `perf.test` wildcard zone (p99 1.6 ms in
  the 2026-11-26 run, within the 10 ms of the Background).
* skoed config: forwarding to the upstream, cache and query log at
  10,000 entries, list "ads" (100,000 domains including
  `tracker.example.com`, block policy NXDOMAIN).
* Query mix over UDP at an even rate: 70 % from a set of 1,000 names
  queried once before the run so they are in the cache, 20 % unique
  names under `perf.test` (cache misses), 10 % names drawn from "ads".
  The run is valid when `skoed_dns_cache_hits_total` /
  (hits + misses) over the run is at least 65 %.
* Load generator: a standalone Go binary, `tools/dnsload`, sharing its
  client code with the acceptance test, that sends at an even rate and
  records for every query the RCODE and the latency, then reports per
  second the answered, REFUSED and lost counts, p99 of the answers and
  p99.9 of all responses. dnsperf is not used: its `-O
  latency-histogram` covers all responses together, and the functional
  spec bounds the latency of answers apart from that of refusals.
  Timeout 5 s; a query with no response within 5 s is lost.

**Deviation from the Background.** The functional spec's Background says
the load generator runs on a host that does not share CPU with the
nodes. On this 4-core host that holds for the node under test only: the
load generator and Knot share cores with the two other nodes, including
the leader in the follower scenarios, whose Raft heartbeats can be
slowed. The UoR accepted this bench with the deviation recorded
(decision D-5): every result recorded in § 9.1 states it.

Scenarios at a candidate C, each at 2 × C:
FS-DnsOverloadAnswersUpToCapacity and FS-DnsOverloadRefusesExcess on a
follower, FS-DnsOverloadMemoryBounded on the leader, with the pass
criteria of the functional spec.

Search: binary search on C between 5,000 and 50,000 qps with a
resolution of 1,000 qps, each step running the three scenarios for
2 minutes instead of 15. The highest passing C is then confirmed with
the three scenarios at their full 15 minutes; if a confirmation fails, C
is lowered by 1,000 and confirmed again. The confirmed C is recorded in
§ 9.1 with the date, commit and per-scenario results, and becomes
`DefaultDNSCapacityQPS`.

## 10. Test hooks

None. The acceptance tests set a low capacity through the real API
(`PATCH /api/v1/settings` with `dns.capacity_qps`, minimum 100), read
`skoed_dns_overload_refused_total` from `/metrics` and the log line from
the node's standard log as existing tests do. No `SKOED_TEST_MODE`
behavior is added.

Durations in CI (decision D-3): the acceptance test covers all eight
FSIDs at C = 200 on a 3-node cluster. The 15-minute runs
(FS-DnsOverloadAnswersUpToCapacity, FS-DnsOverloadRefusesExcess,
FS-DnsOverloadMemoryBounded, FS-DnsOverloadNoRefusalBelowCapacity) and
the 5-minute phases of FS-DnsOverloadRecoversWhenLoadDrops are cut to
1 minute; the 1-minute and 10-second runs keep their durations. Every
other criterion of the functional spec is unchanged, including the
first second excluded at 2 × C and the 5-second window after the drop.
The window in which the memory must be back within 50 MB after the drop
is also 1 minute in CI (UoR, 2026-11-27).
The full-length runs at the default C are the bench runs of § 9.2,
kept as the demo evidence.

## 11. Decisions (UoR, 2026-11-27)

The UoR chose the recommended option for each open question of the
draft (QUESTIONS_AND_ANSWERS.md).

* **D-1 — Cap on admitted queries in flight: fixed cap of 4,096**
  (option B of 3). Above it the reader sends REFUSED and counts it in
  `skoed_dns_overload_refused_total`; the count is kept by a UDP-only
  handler (§ 4). Rejected: no cap (the memory bound would hold only
  with the Background's 10 ms upstream), a cap as a second setting.
* **D-2 — A cluster that never set the capacity follows the shipped
  default when a release changes it** (option A of 2). A stored 0 means
  "follow the default"; the GET shows the stored, effective and default
  values (§ 2.1, § 7). Rejected: writing the default into the cluster
  settings at bootstrap or upgrade.
* **D-3 — CI durations** (option B of 3): all eight FSIDs at C = 200,
  with the 15-minute and 5-minute runs cut to 1 minute; the full-length
  runs at the default C are the bench runs, kept as the demo evidence
  (§ 10). Rejected: the full durations in CI (about 72 minutes), bench
  runs only.
* **D-4 — Web UI** (option B of 2): a "DNS capacity (queries per
  second)" field on the DNS settings page (§ 7.1). Rejected: API only.
* **D-5 — Bench** (option A of 3): the perf host, with the node under
  test pinned to 2 physical cores, the load generator and Knot on the
  other 2 with the other two nodes, and the deviation from the
  Background recorded with each result (§ 9.2). Rejected: a second
  physical host for the load generator (none available), a single-node
  bench without Raft.
