# Merge each stats flush into the stored hour

## Context

While fixing the aggregator crash on 2026-11-27
(`decisions/20261127-DirectFixAggregatorMapRace.md`), we found that the
stored hourly stats hold only the last minute of each hour. The chain:

1. The aggregator (`apps/skoed/internal/log/aggregates.go`) flushes its
   in-memory bucket 60 seconds after the bucket opens (`FlushInterval`)
   or at the hour boundary, whichever comes first. Each flush detaches the
   bucket, so it carries only the counts since the previous flush, keyed
   by the hour the bucket opened in.
2. `CommitHourlyAggregate` sends it as a `stats.commit_hour` Raft command
   (`CmdStatsCommitHour`) for (node, hour).
3. The FSM (`applyTx` in `apps/skoed/internal/cluster/store.go`) does a
   `Put` of the aggregate on `stats/<node_id>/<hour_unix>`, which replaces
   the row written by the previous flush of the same hour.
4. A node that serves queries all hour commits about 60 flushes for it,
   and the row keeps the last one. `GET /api/v1/cluster/stats` sums the
   rows, so it reports the queries of the last minute or so of each hour
   instead of the whole hour.

`FS-QueryLogAggregatesPerNodePerHour` says a node that handled 100
queries in the hour, 30 of them blocked, commits an aggregate with
total=100 and blocked=30, so the stored row breaks that scenario. The
code has this shape since the aggregator was added in c89e008 (M2,
2026-06-01).

The retry path adds a second issue once the row is a sum. When a commit
fails, the aggregator adds the counts observed since then to the failed
bucket and commits the result 30 seconds later. A commit can fail on the
node's side and still be applied: the Raft apply times out
(`ApplyTimeout`) after the entry was appended, or the 3-second forward
from a follower to the leader times out after the leader applied it. The
retry then carries counts that are already in the row.

## Problem

The stored hour must hold the whole hour (FS-QueryLogAggregatesPerNodePerHour)
without counting a flush twice, without much more Raft traffic, and with
the same result on every node.

## Options considered

1. **Merge on commit.** The FSM adds each flush's counts to the stored
   hour: total, blocked, forwarded, cached and local, and the per-domain
   and per-client counts, then keeps the top N. Same row count and Raft
   traffic as today. Totals are exact; the top-N lists are approximate,
   since a domain or client that was cut from the top N of one flush, or
   of the row, loses that count.
2. **Flush once per hour.** One commit per node per hour holding the
   whole hour, so the `Put` is right. But a restart or a crash loses the
   counts since the last hour boundary, up to an hour, and a node shows no
   stats for the current hour until it ends.
3. **One row per flush.** Each flush gets its own row and the read API
   sums them. Exact, including the top-N lists of each flush, but 60
   times the rows, and the read and the retention prune scan 60 times
   more data.

## Decision

Option 1, "Merge on commit", decided by the UoR on 2026-12-03
(`QUESTIONS_AND_ANSWERS.md`). The fix is made on `fix/stats-hour-merge-2`.

* The merge is done in FSM apply (`applyStatsCommitHour`,
  `apps/skoed/internal/cluster/stats_commit.go`), so every node computes
  the same row from the same Raft log.
* Each flush carries a `flush_seq`: the flush time in nanoseconds, raised
  above the previous `flush_seq` if needed, so it increases with every
  flush of the node. The row stores the `flush_seq` of the last flush
  added to it, and the FSM skips a flush whose `flush_seq` is not above
  it. This also makes the command safe to replay on top of the stored
  rows. At start, the aggregator takes the highest `flush_seq` of the
  node's rows in its local replica as the previous one, so a clock that
  went back across a restart does not make the FSM skip new flushes.
* On commit failure, the aggregator keeps the failed aggregate unchanged
  and resends it after 30 seconds with the same `flush_seq`, before any
  newer counts. Queries observed in the meantime go into the next bucket,
  which gets a higher `flush_seq`. The failed aggregate is no longer
  merged with the newer counts: with its own `flush_seq`, the FSM would
  skip the newer counts along with it if the failed commit was applied
  after all; with a new `flush_seq`, it would count the failed counts
  twice. This replaces the restore path of the 2026-11-27 fix.
* Each flush also carries `top_n`, so the FSM cuts the merged lists to
  the size the aggregator uses (20 by default, unchanged).
* The hour boundary is unchanged: a flush belongs to the hour its bucket
  opened in, and the aggregator flushes at the boundary, so a flush
  includes at most the tick (1 second) after the boundary. A bucket that
  opens while a failed aggregate waits for its retry gets its own hour,
  but it is flushed only after the retry succeeds, and `Observe` never
  starts a new bucket on its own. So while the commits fail (e.g. no
  leader for several minutes), every count goes to the hour the bucket
  opened in, however long that lasts, as before the fix.

## Consequences

* The stored hour holds the sum of every flush of the hour; the totals of
  `GET /api/v1/cluster/stats` are exact again.
* The top-N lists of a row are approximate. The read API already merges
  per-node top lists, so the cluster-wide lists were approximate before.
* Raft traffic and row count do not change; each row has two more small
  fields (`flush_seq`, `top_n`), which are not in the read API.
* A snapshot is a copy of the bbolt file, so it carries `flush_seq`; a
  restored node still skips a flush that was already applied.
* `snapshot.Persist` (`apps/skoed/internal/cluster/fsm.go`) copies the
  live bbolt file while Raft keeps applying entries — the comment above
  it, which says the file is stable during `Persist`, is wrong. So a
  snapshot can hold entries after its index, and they are applied again
  when the log is replayed on top of it. This issue predates the fix and
  is not fixed here. `flush_seq` makes such a second apply of
  `stats.commit_hour` a no-op, except for entries without `flush_seq`,
  written by older nodes during a rolling upgrade, which are then
  counted twice.
* `flush_seq` comes from the wall clock, but the seed from the local
  replica keeps it above the stored rows across a restart. A clock that
  goes back while the node runs is handled by raising the sequence above
  the previous one. The seed is read from the local replica, so a row
  committed by the leader but not yet replicated to the node when it
  starts is not taken into account.
* Rolling upgrade: an aggregate without `flush_seq` (from an older node)
  is added without the check, which is right since older aggregators
  also send only the counts since their previous flush, except for a
  commit that was applied but reported as failed. The FSM of an older
  node still replaces the row on each commit, so while the cluster mixes
  versions, the rows of the hours being written differ between upgraded
  and older nodes. They stay different after the upgrade until they leave
  the retention window (`aggregate_retention_days`, 30 by default) or a
  snapshot is installed on the node. Upgrading every node within the same
  hour limits it to that hour.

## Related hypotheses

None.

## Affected features

* `apps/skoed/internal/cluster/stats_commit.go` — `applyStatsCommitHour`
  and the merge of the counters and top-N lists
* `apps/skoed/internal/cluster/commands.go` — `HourAggregate.FlushSeq`
  and `HourAggregate.TopN`
* `apps/skoed/internal/log/aggregates.go` — `tryFlush`, the resend of a
  failed aggregate, `nextFlushSeq`, `AggregatorConfig.LastFlushSeq`
* `apps/skoed/cmd/skoed/main.go` — the aggregator is seeded with
  `Store.LastFlushSeq`
* `decisions/20261127-DirectFixAggregatorMapRace.md` — its restore path
  on commit failure is replaced
* M19 query log aggregates (`specs/functional/query-log-aggregates.feature`,
  `FS-QueryLogAggregatesPerNodePerHour`; `specs/technical/query-log-aggregates.md`)
