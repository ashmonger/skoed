# Technical Specification — Query Log Aggregates + Cluster Fan-Out

**x-tsid: TS-QueryLogAggregates**  
**x-fsid-links: [FS-QueryLogAggregatesPerNodePerHour, FS-QueryLogAggregatesClusterStats, FS-QueryLogAggregatesAvailableDuringLeaderLoss, FS-QueryLogAggregatesFanOutForRawEntries, FS-QueryLogAggregatesFanOutPartialFailure, FS-QueryLogAggregatesRetention]**

---

## 1. Overview

Each node independently accumulates per-hour query counters and top-N domain/client lists in memory. On each flush (every 60 seconds or on the hour boundary in production, configurable in test mode), the node commits the counts since its previous flush as a Raft log entry, and the FSM adds them to the node's row for that hour on every peer. The replicated bbolt bucket `stats` holds all committed aggregates across the cluster for up to `aggregate_retention_days` days.

Two read endpoints surface this data:
- `GET /api/v1/cluster/stats` — merged cluster-wide totals from replicated aggregates.
- `GET /api/v1/cluster/query-log` — fan-out raw query-log entries from all live nodes.

---

## 2. Data Model

### 2.1 NodeHourAggregate (bbolt value, replicated via Raft)

```json
{
  "node_id":    "skoed-1",
  "hour_start": "2026-06-18T10:00:00Z",
  "total":      100,
  "blocked":    30,
  "forwarded":  65,
  "cached":     4,
  "local":      1,
  "top_domains": [
    {"domain": "tracker.example.com", "count": 28}
  ],
  "top_clients": [
    {"client": "192.168.1.10", "count": 42}
  ]
}
```

bbolt bucket: `stats`, one sub-bucket per node id  
Key: `<hour_start_unix>` as 8 big-endian bytes (written `stats/<node_id>/<hour_unix>` below, e.g. `stats/skoed-1/1750244400`)

One row per (node, hour). It holds the sum of every flush the node committed for that hour (§5), plus the internal fields `flush_seq` and `top_n`.

### 2.2 Settings field

`aggregate_retention_days` (int, default `30`) — aggregates older than this are pruned on the next commit via Raft. Exposed in `GET /api/v1/settings` response body and writable via `PATCH /api/v1/settings`.

---

## 3. Flush Behaviour

| Env var | Default | Test override |
|---------|---------|---------------|
| `SKOED_TEST_AGGREGATE_FLUSH_SECONDS` | — | With `SKOED_TEST_MODE=1`, set to `1` to flush every second instead of every 60 seconds |

The flush goroutine runs on every node. A flush is due 60 seconds after the in-memory bucket opens or on the hour boundary, whichever comes first, so a node commits several flushes per hour. On each flush:
1. Detach the current in-memory bucket; the next query opens a new one.
2. Build a `NodeHourAggregate` with the counts of that bucket only, for the hour the bucket opened in, and give it a `flush_seq` (see §5).
3. Submit it as a Raft command (`stats.commit_hour`). The leader applies it; followers forward it to the leader's internal endpoint. Every node's FSM adds it to the stored row of (node, hour) (see §5).
4. After applying, prune entries where `hour_start < now - retention_days`.

If the commit fails, the node keeps the aggregate unchanged, with the same `flush_seq`, and resends it 30 seconds later, before committing any newer counts. Queries observed in the meantime go into the next bucket and the next flush. The resent aggregate is never merged with newer counts: if the failed commit was applied after all (e.g. the Raft apply or the forward to the leader timed out on the node's side), the FSM skips the resent one, and newer counts in it would be lost; with a new `flush_seq`, the failed counts would be counted twice.

The aggregator starts its `flush_seq` above the highest `flush_seq` of the node's rows in its local replica, so a clock that went back across a restart does not make the FSM skip the new flushes. The bucket and a failed aggregate are kept in memory only: counts not committed when the process exits are lost.

---

## 4. API Endpoints

### GET /api/v1/cluster/stats

Returns merged cluster-wide statistics from the replicated bbolt store. Served locally from any node (no forwarding, no fan-out).

**Query params:**
- `range` — `1h` (default) | `24h` | `7d` — how far back to sum aggregates.

**Response 200:**
```json
{
  "window_from": "2026-06-17T10:00:00Z",
  "window_to":   "2026-06-18T10:00:00Z",
  "cluster_totals": {
    "total":     1250,
    "blocked":   312,
    "forwarded": 890,
    "cached":    40,
    "local":     8
  },
  "per_node": [
    {
      "node_id":    "skoed-1",
      "hour_start": "2026-06-18T10:00:00Z",
      "total":      450,
      "blocked":    110,
      "forwarded":  320,
      "cached":     15,
      "local":      5
    }
  ]
}
```

Route: registered outside `WriteForwardMiddleware` (read-only, served by any node).

### GET /api/v1/cluster/query-log

Fans out `GET /api/v1/query-log` to every known cluster member in parallel, merges results sorted by timestamp descending. Each entry is tagged with `node_id`.

**Query params:**
- `limit` — max entries to return (default `100`, max `1000`).
- `timeout_ms` — per-node timeout in milliseconds (default `2000`).

**Response 200:**
```json
{
  "entries": [
    {
      "node_id":   "skoed-1",
      "timestamp": "2026-06-18T10:32:01Z",
      "client":    "192.168.1.10",
      "domain":    "tracker.example.com",
      "type":      "A",
      "outcome":   "blocked"
    }
  ],
  "total":   42,
  "per_node": [
    {"node_id": "skoed-1", "status": "ok",      "entry_count": 30},
    {"node_id": "skoed-2", "status": "ok",      "entry_count": 12},
    {"node_id": "skoed-3", "status": "timeout", "entry_count": 0, "error": "deadline exceeded"}
  ]
}
```

Partial failure: unreachable nodes appear in `per_node` with `status: "timeout"` or `status: "error"`. The response still returns `200` with the entries from reachable nodes.

---

## 5. Raft Command

Command `stats.commit_hour` (`CmdStatsCommitHour`). Payload: `node_id`, `hour_unix` and the `NodeHourAggregate` of one flush, which carries two fields that are not in the read API:

- `flush_seq` (int64) — identifies the flush. It is the flush time in nanoseconds, raised above the node's previous `flush_seq` if needed, so it increases with every flush of the node; a resent aggregate keeps it.
- `top_n` (int) — the number of entries the node keeps in `top_domains` and `top_clients` (default 20).

Applied by `applyStatsCommitHour` (`internal/cluster/stats_commit.go`) on the row `stats/<node_id>/<hour_unix>`:

- No row yet: the aggregate is stored as is.
- `flush_seq` not above the row's `flush_seq`: the flush was already applied (a resent commit, or a replay of the Raft log on top of the stored rows), and the row is left unchanged.
- Otherwise: `total`, `blocked`, `forwarded`, `cached` and `local` are added to the row's; `top_domains` and `top_clients` are summed per name, sorted by count descending then name ascending, and cut to `top_n` entries; the row's `flush_seq` becomes the aggregate's.

The merge runs in the FSM, so every node computes the same row from the same log. Totals are exact. Top lists are approximate: a name that is cut from the top N of one flush, or of the row, loses that count.

The row keeps `flush_seq` and `top_n`, so a snapshot (a copy of the bbolt file) carries them and a restored node still skips a flush it already applied.

An aggregate without `flush_seq` (sent by a node older than this behavior) is added to the row without the check. Older aggregators also send only the counts since their previous flush, so the sum is right except when their commit was applied but reported as failed, in which case the resent counts are counted twice. While older nodes are in the cluster, their own FSM still replaces the row on each commit, so during a rolling upgrade the rows of the hours being written differ between upgraded and older nodes until those rows leave the retention window or a snapshot is installed on the node.

---

## 6. In-memory Accumulator

`internal/log/aggregator.go` — `Aggregator` struct:
- `Add(outcome string, domain, client string)` — called by the query log on every DNS query.
- `Flush() NodeHourAggregate` — snapshots and resets counters; called by the flush goroutine.
- Top-N tracking: min-heap of size 10 for domains and clients.
- `SKOED_TEST_AGGREGATE_FLUSH_SECONDS` env var: if set, the flush goroutine uses this interval (seconds) instead of the hour boundary.

The `Aggregator` is wired into the DNS query handler via the existing `QueryLog` path.

---

## 7. Non-goals

- Sub-hour granularity for cluster-wide stats (per-node raw logs cover that).
- Streaming push of new aggregates (polling only via `GET /api/v1/cluster/stats`).
- Per-profile aggregates (whole-cluster view only).
- Persistent aggregate storage beyond `aggregate_retention_days` days.
