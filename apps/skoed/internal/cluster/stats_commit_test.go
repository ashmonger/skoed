package cluster

// Unit tests for the stats.commit_hour FSM command
// (FS-QueryLogAggregatesPerNodePerHour, TS-QueryLogAggregates): each flush
// of a node's aggregator is added to the stored (node, hour) row, a flush
// already applied is skipped, and the row survives a snapshot round trip.

import (
	"bytes"
	"fmt"
	"io"
	"testing"
)

const testHour = int64(1796292000) // 2026-12-03T10:00:00Z

func commitHour(t *testing.T, s *Store, agg HourAggregate) {
	t.Helper()
	raw, err := Encode(CmdStatsCommitHour, StatsCommitHourPayload{
		NodeID:    agg.NodeID,
		HourUnix:  agg.HourStart,
		Aggregate: agg,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(raw); err != nil {
		t.Fatalf("apply stats.commit_hour: %v", err)
	}
}

// storedHour returns the row of (node, hour), failing if there is not
// exactly one.
func storedHour(t *testing.T, s *Store, node string, hour int64) HourAggregate {
	t.Helper()
	var found []HourAggregate
	if err := s.AggregatesIter(func(agg HourAggregate) error {
		if agg.NodeID == node && agg.HourStart == hour {
			found = append(found, agg)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 {
		t.Fatalf("%d rows for (%s, %d), want 1", len(found), node, hour)
	}
	return found[0]
}

func flush(seq int64, total, blocked, forwarded, cached, local int, domains, clients []NameCount) HourAggregate {
	return HourAggregate{
		NodeID:     "node-1",
		HourStart:  testHour,
		Total:      total,
		Blocked:    blocked,
		Forwarded:  forwarded,
		Cached:     cached,
		Local:      local,
		TopDomains: domains,
		TopClients: clients,
		FlushSeq:   seq,
		TopN:       20,
	}
}

func assertCounters(t *testing.T, got HourAggregate, total, blocked, forwarded, cached, local int) {
	t.Helper()
	if got.Total != total || got.Blocked != blocked || got.Forwarded != forwarded || got.Cached != cached || got.Local != local {
		t.Errorf("counters = total %d blocked %d forwarded %d cached %d local %d, want %d/%d/%d/%d/%d",
			got.Total, got.Blocked, got.Forwarded, got.Cached, got.Local, total, blocked, forwarded, cached, local)
	}
}

func assertNameCounts(t *testing.T, what string, got, want []NameCount) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// Two flushes of the same node in the same hour are added together, so the
// row holds the whole hour and not only the last flush.
func TestStatsCommitHourSumsFlushes(t *testing.T) {
	s := openTestStore(t)
	commitHour(t, s, flush(1, 10, 3, 6, 1, 0,
		[]NameCount{{"a.example.com", 7}, {"b.example.com", 3}},
		[]NameCount{{"10.0.0.1", 10}}))
	commitHour(t, s, flush(2, 5, 1, 2, 1, 1,
		[]NameCount{{"b.example.com", 4}, {"c.example.com", 1}},
		[]NameCount{{"10.0.0.2", 3}, {"10.0.0.1", 2}}))

	got := storedHour(t, s, "node-1", testHour)
	assertCounters(t, got, 15, 4, 8, 2, 1)
	// a and b tie at 7, and a comes first on the name.
	assertNameCounts(t, "TopDomains", got.TopDomains,
		[]NameCount{{"a.example.com", 7}, {"b.example.com", 7}, {"c.example.com", 1}})
	assertNameCounts(t, "TopClients", got.TopClients,
		[]NameCount{{"10.0.0.1", 12}, {"10.0.0.2", 3}})
	if got.FlushSeq != 2 {
		t.Errorf("FlushSeq = %d, want 2 (the last flush applied)", got.FlushSeq)
	}
}

// A flush whose commit is retried after it was already applied (e.g. the
// Raft apply timed out on the caller's side but the entry was committed)
// is applied once. A flush older than the last one applied is skipped too,
// which also covers a replay of the Raft log on top of the stored rows.
func TestStatsCommitHourSkipsAppliedFlush(t *testing.T) {
	s := openTestStore(t)
	first := flush(100, 10, 3, 7, 0, 0, []NameCount{{"a.example.com", 10}}, []NameCount{{"10.0.0.1", 10}})
	second := flush(200, 4, 0, 4, 0, 0, []NameCount{{"a.example.com", 4}}, []NameCount{{"10.0.0.1", 4}})

	commitHour(t, s, first)
	commitHour(t, s, first)
	commitHour(t, s, second)
	commitHour(t, s, first)
	commitHour(t, s, second)

	got := storedHour(t, s, "node-1", testHour)
	assertCounters(t, got, 14, 3, 11, 0, 0)
	assertNameCounts(t, "TopDomains", got.TopDomains, []NameCount{{"a.example.com", 14}})
	assertNameCounts(t, "TopClients", got.TopClients, []NameCount{{"10.0.0.1", 14}})
	if got.FlushSeq != 200 {
		t.Errorf("FlushSeq = %d, want 200", got.FlushSeq)
	}
}

// The merged top lists are the per-name sums of both lists, sorted by count
// descending then name ascending, cut to TopN entries.
func TestStatsCommitHourMergesTopN(t *testing.T) {
	s := openTestStore(t)
	first := flush(1, 12, 0, 12, 0, 0,
		[]NameCount{{"a.example.com", 5}, {"b.example.com", 4}, {"c.example.com", 3}},
		[]NameCount{{"10.0.0.1", 6}, {"10.0.0.2", 6}})
	first.TopN = 3
	second := flush(2, 9, 0, 9, 0, 0,
		[]NameCount{{"d.example.com", 6}, {"c.example.com", 2}, {"e.example.com", 1}},
		[]NameCount{{"10.0.0.3", 9}})
	second.TopN = 3
	commitHour(t, s, first)
	commitHour(t, s, second)

	got := storedHour(t, s, "node-1", testHour)
	assertCounters(t, got, 21, 0, 21, 0, 0)
	// c: 3+2=5 ties with a: 5, and wins on the name; b (4) drops out.
	assertNameCounts(t, "TopDomains", got.TopDomains,
		[]NameCount{{"d.example.com", 6}, {"a.example.com", 5}, {"c.example.com", 5}})
	assertNameCounts(t, "TopClients", got.TopClients,
		[]NameCount{{"10.0.0.3", 9}, {"10.0.0.1", 6}, {"10.0.0.2", 6}})
}

// A flush without a sequence, sent by a node running an older version
// during a rolling upgrade, is added to the row like any other flush: older
// aggregators also commit only the counts since their previous flush.
func TestStatsCommitHourMergesFlushWithoutSequence(t *testing.T) {
	s := openTestStore(t)
	legacy := flush(0, 3, 1, 2, 0, 0, []NameCount{{"a.example.com", 3}}, []NameCount{{"10.0.0.1", 3}})
	legacy.TopN = 0
	commitHour(t, s, legacy)
	commitHour(t, s, legacy)
	commitHour(t, s, flush(5, 2, 0, 2, 0, 0, []NameCount{{"a.example.com", 2}}, []NameCount{{"10.0.0.1", 2}}))

	got := storedHour(t, s, "node-1", testHour)
	assertCounters(t, got, 8, 2, 6, 0, 0)
	assertNameCounts(t, "TopDomains", got.TopDomains, []NameCount{{"a.example.com", 8}})
}

// Rows of different hours and different nodes are kept apart.
func TestStatsCommitHourKeepsHoursAndNodesApart(t *testing.T) {
	s := openTestStore(t)
	commitHour(t, s, flush(1, 5, 0, 5, 0, 0, nil, nil))
	next := flush(2, 7, 0, 7, 0, 0, nil, nil)
	next.HourStart = testHour + 3600
	commitHour(t, s, next)
	other := flush(1, 11, 0, 11, 0, 0, nil, nil)
	other.NodeID = "node-2"
	commitHour(t, s, other)

	assertCounters(t, storedHour(t, s, "node-1", testHour), 5, 0, 5, 0, 0)
	assertCounters(t, storedHour(t, s, "node-1", testHour+3600), 7, 0, 7, 0, 0)
	assertCounters(t, storedHour(t, s, "node-2", testHour), 11, 0, 11, 0, 0)
}

type bufferSink struct {
	bytes.Buffer
}

func (b *bufferSink) ID() string    { return "test" }
func (b *bufferSink) Cancel() error { return nil }
func (b *bufferSink) Close() error  { return nil }

// A snapshot taken by one node and restored on another keeps the merged row
// and the last applied sequence, so the restored node still skips a flush
// that was already applied and adds the next one.
func TestStatsCommitHourSnapshotRoundTrip(t *testing.T) {
	src := openTestStore(t)
	first := flush(10, 4, 1, 3, 0, 0, []NameCount{{"a.example.com", 4}}, []NameCount{{"10.0.0.1", 4}})
	second := flush(20, 6, 2, 4, 0, 0, []NameCount{{"b.example.com", 6}}, []NameCount{{"10.0.0.2", 6}})
	commitHour(t, src, first)
	commitHour(t, src, second)

	snap, err := newFSM(src, nil).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	var sink bufferSink
	if err := snap.Persist(&sink); err != nil {
		t.Fatal(err)
	}

	dst := openTestStore(t)
	if err := newFSM(dst, nil).Restore(io.NopCloser(&sink.Buffer)); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got := storedHour(t, dst, "node-1", testHour)
	want := storedHour(t, src, "node-1", testHour)
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Fatalf("restored row = %+v, want %+v", got, want)
	}

	commitHour(t, dst, second)
	commitHour(t, dst, flush(30, 1, 0, 1, 0, 0, []NameCount{{"a.example.com", 1}}, []NameCount{{"10.0.0.1", 1}}))
	got = storedHour(t, dst, "node-1", testHour)
	assertCounters(t, got, 11, 3, 8, 0, 0)
	assertNameCounts(t, "TopDomains", got.TopDomains, []NameCount{{"b.example.com", 6}, {"a.example.com", 5}})
	if got.FlushSeq != 30 {
		t.Errorf("FlushSeq = %d, want 30", got.FlushSeq)
	}
}

// LastFlushSeq returns the highest FlushSeq of the node's rows, over all
// hours, and ignores the other nodes' rows.
func TestStoreLastFlushSeq(t *testing.T) {
	s := openTestStore(t)
	if got, err := s.LastFlushSeq("node-1"); err != nil || got != 0 {
		t.Fatalf("LastFlushSeq on an empty store = %d, %v, want 0, nil", got, err)
	}
	commitHour(t, s, flush(300, 1, 0, 1, 0, 0, nil, nil))
	earlier := flush(200, 1, 0, 1, 0, 0, nil, nil)
	earlier.HourStart = testHour - 3600
	commitHour(t, s, earlier)
	other := flush(900, 1, 0, 1, 0, 0, nil, nil)
	other.NodeID = "node-2"
	commitHour(t, s, other)

	if got, err := s.LastFlushSeq("node-1"); err != nil || got != 300 {
		t.Fatalf("LastFlushSeq(node-1) = %d, %v, want 300, nil", got, err)
	}
}
