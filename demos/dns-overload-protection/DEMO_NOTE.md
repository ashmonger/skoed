# DNS overload protection demo note (v0.6.0)

Branch `skoed-release-060`, built on master 9104427 (the feature, merged
as PR #6) with the DNS bind fix and the v0.5.3 package fix. Awaiting UoR
validation.

Specs: `specs/functional/dns-overload-protection.feature` (8 FSIDs),
`specs/technical/dns-overload-protection.md` (TS-DnsOverloadProtection),
`dns.capacity_qps` in `management-api.openapi.yaml`,
`skoed_dns_overload_refused_total` in `prometheus-metrics.md`.

## Environment

Bench of TS-DnsOverloadProtection § 9.2 on the perf host
ns3081405.ip-147-135-254.eu (Xeon E3-1230 v6, 4 cores / 8 threads):
3 skoed nodes in unprivileged Debian 13 LXC containers, 2 CPUs, 2048 MB
of memory, no swap, running commit 9104427 (`skoed v0.5.2-34-g9104427`).
Upstream: Knot with the `perf.test` wildcard zone. Load generator:
`tools/dnsload`, 70 % cached names, 20 % cache misses, 10 % names from
"ads". Raw results: `/root/perf/results/capacity-20261202/` on the perf
host.

## Implemented scope, as observed

* `dns.capacity_qps`, cluster-wide, 0 = the shipped default, 100 to
  1,000,000 otherwise; shown with its effective and default values by
  `GET /api/v1/settings` and set on the DNS settings page of the web UI.
* Admission on the plain UDP listeners: a token bucket at C per second
  with a burst of one second, and a fixed cap of 4,096 admitted queries
  in flight; queries above either get an immediate REFUSED.
* `skoed_dns_overload_refused_total` and the `dns: overloaded` log line,
  at most once per minute.
* `GOMEMLIMIT` set at start to 80 % of the cgroup limit or `MemTotal`
  when the operator did not set it.
* Default capacity measured on 2 cores: **37,000 qps**
  (`DefaultDNSCapacityQPS`).

Screening, 2 minutes at 2 × C (2026-12-02):

| C (qps) | Result | Answered or REFUSED |
|---|---|---|
| 28,000 | pass | — |
| 39,000 | fail | 96.478 % |
| 33,000 | pass | — |
| 36,000 | pass | — |
| 37,000 | pass | 98.262 % |
| 38,000 | fail | 97.484 % |

Confirmation at C = 37,000, 15 minutes at 74,000 qps:

| | Follower run | Leader run |
|---|---|---|
| FSIDs | FS-DnsOverloadAnswersUpToCapacity, FS-DnsOverloadRefusesExcess | FS-DnsOverloadMemoryBounded |
| Answered, mean | 37,005/s (lowest minute 36,999.6/s; bound 33,300) | 37,004/s |
| Answered or REFUSED | 98.194 % (bound 98 %) | 98.085 % |
| p99 of answers | 12.54 ms (bound 50 ms) | 12.80 ms |
| p99.9 of all responses | 19.45 ms (bound 1 s) | 19.97 ms |
| Restart, election | none (term 19 → 19) | none (term 20 → 20) |
| Memory | peak about +125 MB over the first idle level of the day (85 MB) | RSS 171.9 → 176.3 MB; peak about +91 MB over 85 MB (bound 200 MB) |

* Overload counter increase = REFUSED responses received (32,060,738)
  in the follower run, with 15 `dns: overloaded` lines.
* Cache hit ratio 77.7 % (at least 65 % required).
* The binding criterion is the 98 % bound on answered or REFUSED
  queries. The lost queries are drops at the node's UDP receive buffer
  (`RcvbufErrors` matches them), with the node at about 1.3 of its 2
  cores.

All 8 FSIDs are covered at C = 200 by
`tests/acceptance/dns_overload_protection_test.go`, run by the CI job
`acceptance-overload` with the 15- and 5-minute runs cut to 1 minute
(TS § 10, D-3). On this branch at bbde423, on test CT 101:

```
--- PASS: TestDnsOverloadCapacityConfigurable (62.39s)
--- PASS: TestDnsOverloadAnswersUpToCapacity (62.17s)
--- PASS: TestDnsOverloadRefusesExcess (62.17s)
--- PASS: TestDnsOverloadFilteringKept (16.27s)
--- PASS: TestDnsOverloadMemoryBounded (66.17s)
--- PASS: TestDnsOverloadRecoversWhenLoadDrops (126.26s)
--- PASS: TestDnsOverloadNoRefusalBelowCapacity (61.98s)
--- PASS: TestDnsOverloadVisibleToAdministrator (72.77s)
    dns_overload_protection_test.go:834: skoed_dns_overload_refused_total: 0 → 11899, increase 11899; REFUSED received 11899
```

## Not implemented

* TCP, DoH, DoT and DNSCrypt are not limited, and their queries are not
  counted against C (non-goal).
* No per-client fairness, no priority between queries, no forwarding of
  the excess to another node (non-goals).
* FS-DnsOverloadFilteringKept, FS-DnsOverloadRecoversWhenLoadDrops,
  FS-DnsOverloadNoRefusalBelowCapacity and
  FS-DnsOverloadCapacityConfigurable were not run on the bench at the
  default C, only at C = 200 in the acceptance tests.

## Limitations

* **Bench deviation (D-5).** The load generator and Knot share
  physical cores 2–3 with n1 and n3, including the leader in the
  follower runs; n1 and n3 run with GOMAXPROCS 4 under a 2-CPU quota;
  host processes may run on CPUs 4–5; the "ads" list is synthetic
  (99,999 names plus `tracker.example.com`). The node under test had
  cpuset 0-1 and GOMAXPROCS 2.
* **Measured before the DNS bind fix.** The bench ran 9104427, where
  the IPv4 UDP listener was a dual-stack socket on [::]; v0.6.0 has
  its own socket on 0.0.0.0 (4b7e101). Both families share one
  admission per node, so the capacity should not change, but it was
  not measured again.
* **Thin margin.** At 37,000 the confirmation runs passed the 98 %
  bound by 0.085–0.194 points, and 38,000 failed the screening at
  97.484 %. A busier host or a different mix can put a node at the
  default just below the bound; the other criteria have a wide margin.
* **IPv4-only fallback.** The DNS bind fix makes a node with both
  families enabled listen on IPv4 only when the host has no IPv6. The
  retroactive scenario `FS-DualStackDnsIPv4OnlyWhenIPv6Unavailable` is
  owed (TODO.md).
* **Rolling upgrade.** A write committed by a node on 0.5.3 or earlier
  drops `dns.capacity_qps`, so a cluster that set it must set it again
  once every node runs v0.6.0 (the release notes say so).
