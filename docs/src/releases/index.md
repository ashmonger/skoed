# Releases & test reports

Real-environment test reports are published for each milestone that includes
a Proxmox cluster validation run.

| Release | Feature | Test report |
|---------|---------|-------------|
| v0.6.0 | DNS overload protection, default config starts | [Demo note](https://github.com/ashmonger/skoed/blob/master/demos/dns-overload-protection/DEMO_NOTE.md) |
| v0.5.3 | Hotfix: a package upgrade disables the service | — |
| v0.5.2 | Hotfix: stats aggregator crash under DNS load | — |
| v0.5.1 | DNS hot path, mTLS across hosts, startup address wait | [Performance report](https://github.com/ashmonger/skoed/blob/master/demos/perf-5node-lxc/REPORT.md) |
| [v0.5.0](https://github.com/ashmonger/skoed/releases/tag/v0.5.0) | M50 — Blocklist content distributed by the leader, bounded Raft log, peer HTTP over mTLS | [Demo note](https://github.com/ashmonger/skoed/blob/master/demos/m50/DEMO_NOTE.md) |
| — (pending) | M15 — Test suite cleanup + keepalived VIP | [Test report](m15-test-report.html) |
| [v0.1.2](https://github.com/ashmonger/skoed/releases/tag/v0.1.2) | M14 — Block dynamic-lease clients | [Test report](m14-test-report.html) |
| [v0.1.1](https://github.com/ashmonger/skoed/releases/tag/v0.1.1) | M13 — Filtering pause | — |
| [v0.1.0](https://github.com/ashmonger/skoed/releases/tag/v0.1.0) | M11 — Distribution & packaging | — |

## v0.6.0 — DNS overload protection

- **DNS overload protection**: each node answers at most
  `dns.capacity_qps` queries per second on its plain UDP listeners and
  sends an immediate REFUSED response to the queries above it, instead
  of letting them wait for CPU and memory. Clients get an answer or a
  fast refusal and can retry on another server, and the node keeps
  answering at its capacity. The setting is cluster-wide and applies to
  each node; set it on the DNS settings page of the web UI ("DNS
  capacity (queries per second)") or with `PATCH /api/v1/settings`. See
  [DNS capacity](../configuration/dns.md#dns-capacity).
- **Default capacity, 37,000 qps**: measured on a node with 2 CPU cores
  and 2 GB of memory, leader included, at twice that rate for 15
  minutes: 37,005 answers per second, 98.1–98.2 % of the queries
  answered or refused, p99 of the answers 12.5–12.8 ms, no restart and
  no leader election. While `dns.capacity_qps` is 0 the cluster follows
  the shipped default. Set a lower value on smaller nodes.
- **In-flight cap**: a node also refuses a query when 4,096 admitted
  queries are already in flight, e.g. while the upstream resolvers time
  out, which bounds the memory those queries hold.
- **Visibility**: the `skoed_dns_overload_refused_total` counter counts
  the queries refused for overload, and the node logs at most one line
  per minute while it refuses queries:
  `dns: overloaded: refused N queries in the last 60 s (DNS capacity C
  queries per second)`.
- **Memory limit**: when `GOMEMLIMIT` is not set, skoed sets the Go
  memory limit at start to 80 % of the memory available to it (the
  cgroup limit or `MemTotal`, whichever is lower) and logs it with
  GOMAXPROCS.
- **The packaged default config starts**: with `ipv4: true` and
  `ipv6: true`, as in the `/etc/skoed/config.yaml` the package
  installs, the daemon exited at start with `listen tcp 0.0.0.0:53:
  bind: address already in use`. Each address family now has its own
  sockets. On a host booted with `ipv6.disable=1`, a node with both
  families enabled logs one line and listens on IPv4 only.
- **Behavior change**: a node with `ipv4: true, ipv6: false` no longer
  answers on IPv6. Its IPv4 listener was a dual-stack socket on `[::]`,
  so it also answered IPv6 clients.
- **Includes v0.5.3**: a package upgrade keeps the service enabled. The
  upgrade from 0.5.2 or earlier still disables it; run
  `sudo systemctl enable --now skoed` right after it (see v0.5.3 below).
- **What to do**: TCP, DoH, DoT and DNSCrypt are not limited. A client
  with a single DNS server sees a REFUSED response as a failure: give
  each client at least two nodes. In a cluster with a capacity set,
  set it again once every node runs v0.6.0: a write committed by a node
  on 0.5.3 or earlier drops the setting, and the cluster goes back to
  the shipped default.

## v0.5.3 — Hotfix: a package upgrade disables the service

- **Service disabled after a package upgrade, fixed**: upgrading the
  `.deb` (`dpkg -i` or `apt install`) disabled the `skoed` service and
  did not start it again. The node ran again only if it was started by
  hand; after the next reboot, skoed stayed stopped and the node
  answered no DNS queries. The package now stops and disables the
  service only when it is removed. An upgrade keeps the service enabled
  or disabled as it was, and restarts an enabled one on the new binary.
- **Who is affected**: every node installed from the `.deb` on 0.5.2 or
  an earlier version. Earlier upgrades left its service disabled, and
  the upgrade to 0.5.3 stops and disables it too, because dpkg first
  runs the old package's removal script. A first install is unchanged:
  the service is enabled by the operator
  (`systemctl enable --now skoed`).
- **What to do**: upgrade to 0.5.3, then right away run
  `sudo systemctl enable --now skoed` on each node and check that
  `systemctl is-enabled skoed` prints `enabled`. In a cluster, do it on
  each node right after its upgrade, before waiting for it to rejoin.
  Later upgrades keep the service enabled.

## v0.5.2 — Hotfix: stats aggregator crash under DNS load

- **Daemon crash under DNS load, fixed**: under sustained DNS load, the
  daemon could exit with `fatal error: concurrent map iteration and map
  write`, which stopped DNS, DHCP and the API on that node. The hourly
  stats aggregator built its top domains and top clients from the current
  hour's counters without holding their lock, while every DNS query kept
  updating them. It now detaches the counters under the lock before
  building the aggregate, and keeps them, with the queries counted since,
  for the next attempt if the commit fails.
- **Query counts**: queries counted while an aggregate was being committed
  were dropped from the hourly stats; they are now kept for the next one.
- Every node running v0.5.1 or earlier has this defect (it is present
  since v0.1.0) and should be upgraded.

## v0.5.1 — DNS hot path, mTLS across hosts, startup address wait

- **DNS memory growth under load, fixed**: in the 5-node LXC run, each
  query waited for the query-log mutex and a bbolt write transaction, so
  goroutines piled up: 274,239 goroutines and 1.5–1.9 GB of RSS at +24 s
  at 10,000 qps (`demos/perf-5node-lxc/results/diag/timeline.txt`); the two changes below
  remove both waits. Measured afterwards on a single node with 1 core
  (512 MB and 1 GB): 17,500–25,000 qps on the 70/20/10 mix with RSS at most
  262 MB and no OOM kill (results on the perf host, not in the repo) ([performance report](https://github.com/ashmonger/skoed/blob/master/demos/perf-5node-lxc/REPORT.md))
- **Query log**: the query log is a ring buffer; `QueryLog.Append` takes
  about 90–100 µs → 38 ns per call (`BenchmarkAppendFull`, 10,000 entries)
- **New-device tracking**: a query from a known client no longer opens a
  bbolt write transaction, and no longer starts a goroutine; `device.new`
  events go through a bounded queue, and dropped events are counted in
  `skoed_device_new_dropped_total`
- **Query stream**: a live query-stream client that disconnects can no
  longer crash the daemon (send on closed channel)
- **mTLS across hosts**: the Raft dial verifies the peer by its node ID
  (`ServerName`), `ResetRaftForJoin` keeps Raft TLS, certificates are
  reloaded on join, and a web-UI join installs the leader's mTLS bundle;
  validated with three Proxmox containers on separate LAN addresses
  ([demo note](https://github.com/ashmonger/skoed/blob/master/demos/mtls-cross-host/DEMO_NOTE.md))
- **Startup**: when a configured listen address is not assigned yet
  ("cannot assign requested address"), skoed waits up to 60 s instead of
  exiting, logging when it starts waiting and when the address appears
- **Roadmap**: M40, M48 and M49 removed

[→ 5-node LXC performance report](https://github.com/ashmonger/skoed/blob/master/demos/perf-5node-lxc/REPORT.md)

## v0.5.0 — M50: Blocklist content distributed by the leader

Validated on a 3-node Proxmox cluster, rolling upgrade from v0.3.2:

- **Blocklist content**: the leader downloads URL blocklists into a local
  cache and followers copy them from the leader; Raft carries only the list
  definition and version. Shadow `config.yaml` 2.85 MB → about 3 KB, RSS
  per node 140–168 MB → about 54 MB with an 81,684-domain list
- **Bounded Raft log**: `TrailingLogs` is 256, and `skoed raft compact`
  shrinks an oversized `raft-log.bolt` offline (4 MB → 1 MB)
- **Peer HTTP over mTLS**: with `mtls.enabled`, peer HTTP calls use the
  cluster CA and node certificates. Known limitation: mTLS did not work
  between real hosts (Raft failed certificate verification on the peer's
  IP address); fixed in v0.5.1
- **Go 1.27.4** and updated Go modules

[→ Demo note](https://github.com/ashmonger/skoed/blob/master/demos/m50/DEMO_NOTE.md)

## M15 — Test suite cleanup + keepalived VIP

409/409 acceptance tests pass. Real-environment keepalived VIP deployment and failover
test on a 3-node Proxmox LXC cluster (CT301/302/303, Raft quorum):

- **Alt-Svc header**: DoH/HTTP2 responses now include `Alt-Svc: h3=":port"; ma=86400`; browsers auto-upgrade to HTTP/3
- **Test timing**: 19 previously flaking tests (6 `TestAutoRefresh*` + 13 `TestDohResolverDb*`) now pass reliably with `SKOED_TEST_MODE=1`
- **keepalived VIP failover**: VIP `10.0.0.10` fails over in <14 s; health check passes throughout
- **5 provisioning bugs fixed**: Raft snapshot replication, Basic Auth removal, wrong health field, missing curl, wrong api_address

[→ Full test report](m15-test-report.html)

## M14 — Block dynamic-lease clients

10/10 acceptance tests pass. Real-environment validation on a 3-node Proxmox LXC
cluster (CT301/302/303, Raft quorum, dnsmasq DHCP on CT301):

- **DNS filtering**: 15/15 tests pass with `SKOED_TEST_MODE=1` + EDNS0 option 65500
- **DNS load (forwarding)**: 14,583 QPS peak, 0% loss
- **DNS load (recursive)**: 5,998 QPS peak, 0.10% loss
- **API load**: 391 req/s, p95 1.94 ms, 0% errors (k6 20 VUs × 20s)

[→ Full test report](m14-test-report.html)
