package cluster

import (
	"encoding/binary"
	"encoding/json"
	"sort"

	bolt "go.etcd.io/bbolt"
)

// DefaultAggregateTopN is the number of entries the aggregator keeps in the
// top domain and client lists of an hourly aggregate. The FSM uses it for
// aggregates that do not carry their TopN (sent by older nodes).
const DefaultAggregateTopN = 20

// applyStatsCommitHour adds one flush of a node's aggregator to the stored
// row of (node, hour), so the row holds the whole hour. A flush whose
// FlushSeq is not above the row's is skipped: it was already applied, and
// is either a retried commit or a replay of the Raft log.
func applyStatsCommitHour(tx *bolt.Tx, p StatsCommitHourPayload) error {
	nodeBucket, err := tx.Bucket(bucketStats).CreateBucketIfNotExists([]byte(p.NodeID))
	if err != nil {
		return err
	}
	key := make([]byte, 8)
	binary.BigEndian.PutUint64(key, uint64(p.HourUnix))

	row := p.Aggregate
	if v := nodeBucket.Get(key); v != nil {
		var stored HourAggregate
		if err := json.Unmarshal(v, &stored); err != nil {
			return err
		}
		var applied bool
		row, applied = mergeHourAggregate(stored, p.Aggregate)
		if !applied {
			return nil
		}
	}
	v, err := json.Marshal(row)
	if err != nil {
		return err
	}
	return nodeBucket.Put(key, v)
}

// LastFlushSeq returns the highest FlushSeq of nodeID's rows in this
// replica, or 0 if it has none. The aggregator starts its FlushSeq above
// it, so a clock that went back across a restart does not make the FSM
// skip new flushes.
func (s *Store) LastFlushSeq(nodeID string) (int64, error) {
	var last int64
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketStats).Bucket([]byte(nodeID))
		if b == nil {
			return nil
		}
		return b.ForEach(func(_, v []byte) error {
			var agg HourAggregate
			if err := json.Unmarshal(v, &agg); err != nil {
				return err
			}
			if agg.FlushSeq > last {
				last = agg.FlushSeq
			}
			return nil
		})
	})
	return last, err
}

// mergeHourAggregate returns the stored row with the flush in added to it,
// and false if in was already applied to the row. A flush without a
// FlushSeq (from an older node) is always added.
func mergeHourAggregate(stored, in HourAggregate) (HourAggregate, bool) {
	if in.FlushSeq != 0 && in.FlushSeq <= stored.FlushSeq {
		return stored, false
	}
	n := in.TopN
	if n <= 0 {
		n = stored.TopN
	}
	if n <= 0 {
		n = DefaultAggregateTopN
	}
	out := stored
	out.Total += in.Total
	out.Blocked += in.Blocked
	out.Forwarded += in.Forwarded
	out.Cached += in.Cached
	out.Local += in.Local
	out.TopDomains = mergeTopN(stored.TopDomains, in.TopDomains, n)
	out.TopClients = mergeTopN(stored.TopClients, in.TopClients, n)
	out.TopN = n
	if in.FlushSeq > out.FlushSeq {
		out.FlushSeq = in.FlushSeq
	}
	return out, true
}

// mergeTopN sums the counts of a and b per name and returns the n highest,
// sorted by count descending then name ascending, the order the aggregator
// uses. The counts of a name that was cut from one of the lists are
// missing from its sum, so the result is approximate.
func mergeTopN(a, b []NameCount, n int) []NameCount {
	counts := make(map[string]int, len(a)+len(b))
	for _, nc := range a {
		counts[nc.Name] += nc.Count
	}
	for _, nc := range b {
		counts[nc.Name] += nc.Count
	}
	out := make([]NameCount, 0, len(counts))
	for name, count := range counts {
		out = append(out, NameCount{Name: name, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}
