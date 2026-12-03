package log

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/skoed/skoed/internal/cluster"
)

// fakeCommitter records the aggregates it is given. failNext makes the
// next commits fail; duringCommit, when set, runs inside the commit call so
// a test can observe queries while a flush is in progress.
type fakeCommitter struct {
	mu           sync.Mutex
	committed    []cluster.HourAggregate
	calls        int
	failNext     int
	duringCommit func()
}

func (f *fakeCommitter) CommitHourlyAggregate(agg cluster.HourAggregate) error {
	f.mu.Lock()
	f.calls++
	hook := f.duringCommit
	fail := f.failNext > 0
	if fail {
		f.failNext--
	}
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if fail {
		return errors.New("raft busy")
	}
	f.mu.Lock()
	f.committed = append(f.committed, agg)
	f.mu.Unlock()
	return nil
}

func (f *fakeCommitter) IsLeader() bool { return true }

func (f *fakeCommitter) snapshot() (calls int, committed []cluster.HourAggregate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]cluster.HourAggregate(nil), f.committed...)
}

// bucketState returns a copy of the fields of the current bucket that the
// tests check, read under the lock.
func (a *Aggregator) bucketState() (exists bool, hourStart, openedAt time.Time, total int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.bucket == nil {
		return false, time.Time{}, time.Time{}, 0
	}
	return true, a.bucket.hourStart, a.bucket.openedAt, a.bucket.total
}

func sumCounts(ncs []cluster.NameCount) int {
	n := 0
	for _, nc := range ncs {
		n += nc.Count
	}
	return n
}

// observeAndFlushConcurrently runs observers goroutines calling Observe
// perObserver times each, with distinct domains and clients, while one
// goroutine calls tryFlush in a loop, as the flusher does on every tick
// under load. A final stop flush then commits what is left.
func observeAndFlushConcurrently(t *testing.T, a *Aggregator, observers, perObserver int) {
	t.Helper()
	stopFlush := make(chan struct{})
	flushDone := make(chan struct{})
	go func() {
		defer close(flushDone)
		for {
			select {
			case <-stopFlush:
				return
			default:
				a.tryFlush(time.Now(), false)
			}
		}
	}()

	var wg sync.WaitGroup
	for g := 0; g < observers; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perObserver; i++ {
				a.Observe(fmt.Sprintf("10.0.%d.%d", g, i%50), fmt.Sprintf("d%d-%d.example.com", g, i%50), OutcomeForwarded)
			}
		}(g)
	}
	wg.Wait()
	close(stopFlush)
	<-flushDone
	a.tryFlush(time.Now(), true)
}

// The flusher must not read the bucket maps while Observe writes them.
// Before the fix, this test fails under -race (or the runtime aborts with
// "concurrent map iteration and map write").
func TestAggregatorFlushDuringObserveIsRaceFree(t *testing.T) {
	fc := &fakeCommitter{}
	a := NewAggregator(AggregatorConfig{NodeID: "n1", FlushInterval: time.Nanosecond, TopN: 20}, fc)

	observeAndFlushConcurrently(t, a, 8, 2000)

	if calls, _ := fc.snapshot(); calls == 0 {
		t.Fatal("no aggregate was committed")
	}
}

// Every observation ends up in exactly one committed aggregate, including
// the ones recorded while a commit is in progress.
func TestAggregatorConcurrentFlushLosesNoObservation(t *testing.T) {
	const observers, perObserver = 8, 2000
	fc := &fakeCommitter{}
	// TopN above the number of distinct names, so the per-name counts of
	// the committed aggregates add up to the totals.
	a := NewAggregator(AggregatorConfig{NodeID: "n1", FlushInterval: time.Nanosecond, TopN: observers * 50}, fc)

	observeAndFlushConcurrently(t, a, observers, perObserver)

	_, committed := fc.snapshot()
	var total, forwarded, domains, clients int
	for _, agg := range committed {
		total += agg.Total
		forwarded += agg.Forwarded
		domains += sumCounts(agg.TopDomains)
		clients += sumCounts(agg.TopClients)
	}
	_, _, _, remaining := a.bucketState()
	want := observers * perObserver
	if total+remaining != want {
		t.Errorf("committed total %d + remaining %d = %d, want %d (%d commits)", total, remaining, total+remaining, want, len(committed))
	}
	if remaining != 0 {
		t.Errorf("%d observations left in the bucket after the stop flush", remaining)
	}
	if forwarded != total || domains != total || clients != total {
		t.Errorf("forwarded=%d domains=%d clients=%d, want each = total %d", forwarded, domains, clients, total)
	}
}

// An observation recorded while a successful commit is in progress is kept
// for the next flush instead of being discarded with the committed bucket.
func TestAggregatorObservationDuringSuccessfulCommitIsKept(t *testing.T) {
	fc := &fakeCommitter{}
	a := NewAggregator(AggregatorConfig{NodeID: "n1", FlushInterval: time.Minute, TopN: 20}, fc)

	a.Observe("10.0.0.1", "a.example.com", OutcomeForwarded)
	a.Observe("10.0.0.1", "a.example.com", OutcomeForwarded)
	_, hourStart, openedAt, _ := a.bucketState()

	fc.duringCommit = func() { a.Observe("10.0.0.2", "b.example.com", OutcomeBlocked) }
	a.tryFlush(openedAt.Add(time.Minute), false)
	fc.duringCommit = nil

	_, committed := fc.snapshot()
	if len(committed) != 1 || committed[0].Total != 2 || committed[0].HourStart != hourStart.Unix() {
		t.Fatalf("first commit = %+v, want one aggregate with total 2 for hour %d", committed, hourStart.Unix())
	}
	exists, _, _, total := a.bucketState()
	if !exists || total != 1 {
		t.Fatalf("bucket after commit: exists=%v total=%d, want the observation made during the commit", exists, total)
	}

	a.tryFlush(time.Now(), true)
	_, committed = fc.snapshot()
	if len(committed) != 2 || committed[1].Total != 1 || committed[1].Blocked != 1 {
		t.Fatalf("second commit = %+v, want total 1, blocked 1", committed[1:])
	}
}

// A failed commit is retried after the backoff with the same aggregate:
// same counters, same hour (even when the retry happens after the hour
// boundary) and same FlushSeq, so the FSM can tell whether it already
// applied it. Queries observed during and after the failed commit are not
// added to it: they are committed after it, in an aggregate with a higher
// FlushSeq.
func TestAggregatorFailedCommitIsRetriedUnchanged(t *testing.T) {
	fc := &fakeCommitter{failNext: 1}
	a := NewAggregator(AggregatorConfig{NodeID: "n1", FlushInterval: time.Minute, TopN: 20}, fc)

	for i := 0; i < 3; i++ {
		a.Observe("10.0.0.1", "a.example.com", OutcomeForwarded)
	}
	_, hourStart, openedAt, _ := a.bucketState()

	// The commit fails, and one query is observed while it runs.
	fc.duringCommit = func() { a.Observe("10.0.0.2", "b.example.com", OutcomeBlocked) }
	failedAt := openedAt.Add(time.Minute)
	a.tryFlush(failedAt, false)
	fc.duringCommit = nil

	a.Observe("10.0.0.1", "a.example.com", OutcomeCached)

	// No retry before the backoff.
	a.tryFlush(failedAt.Add(retryBackoff-time.Second), false)
	if calls, _ := fc.snapshot(); calls != 1 {
		t.Fatalf("commit calls = %d before the backoff, want 1", calls)
	}

	// The retry happens in the next hour.
	retryAt := hourStart.Add(time.Hour).Add(retryBackoff)
	a.tryFlush(retryAt, false)

	calls, committed := fc.snapshot()
	if calls != 3 || len(committed) != 2 {
		t.Fatalf("commit calls = %d, committed %d aggregates, want 3 calls (failed, retry, next) and 2 aggregates", calls, len(committed))
	}
	retried, next := committed[0], committed[1]
	if retried.HourStart != hourStart.Unix() {
		t.Errorf("retried HourStart = %d, want %d", retried.HourStart, hourStart.Unix())
	}
	if retried.Total != 3 || retried.Forwarded != 3 || retried.Blocked != 0 || retried.Cached != 0 {
		t.Errorf("retried counters = total %d forwarded %d blocked %d cached %d, want 3/3/0/0", retried.Total, retried.Forwarded, retried.Blocked, retried.Cached)
	}
	wantDomains := []cluster.NameCount{{Name: "a.example.com", Count: 3}}
	if fmt.Sprint(retried.TopDomains) != fmt.Sprint(wantDomains) {
		t.Errorf("retried TopDomains = %v, want %v", retried.TopDomains, wantDomains)
	}
	if retried.FlushSeq == 0 {
		t.Error("retried FlushSeq is 0, want a sequence")
	}
	if next.Total != 2 || next.Blocked != 1 || next.Cached != 1 {
		t.Errorf("next counters = total %d blocked %d cached %d, want 2/1/1", next.Total, next.Blocked, next.Cached)
	}
	if next.FlushSeq <= retried.FlushSeq {
		t.Errorf("next FlushSeq %d <= retried FlushSeq %d", next.FlushSeq, retried.FlushSeq)
	}
	if next.TopN != 20 || retried.TopN != 20 {
		t.Errorf("TopN = %d and %d, want 20", retried.TopN, next.TopN)
	}
	if exists, _, _, _ := a.bucketState(); exists {
		t.Error("bucket still present after the successful retry")
	}
	a.mu.Lock()
	retry := a.nextRetryAfter
	a.mu.Unlock()
	if !retry.IsZero() {
		t.Errorf("nextRetryAfter = %v after a successful commit, want zero", retry)
	}
}

// A failed final flush on stop keeps the counters, and the next flush
// commits them for the same hour.
func TestAggregatorFailedStopFlushKeepsCounters(t *testing.T) {
	fc := &fakeCommitter{failNext: 1}
	a := NewAggregator(AggregatorConfig{NodeID: "n1", FlushInterval: time.Minute, TopN: 20}, fc)
	a.Observe("10.0.0.1", "a.example.com", OutcomeLocal)
	_, hourStart, _, _ := a.bucketState()

	a.tryFlush(time.Now(), true)
	a.tryFlush(time.Now(), true)

	_, committed := fc.snapshot()
	if len(committed) != 1 || committed[0].Total != 1 || committed[0].Local != 1 || committed[0].HourStart != hourStart.Unix() {
		t.Fatalf("committed = %+v, want one aggregate with total 1, local 1 for hour %d", committed, hourStart.Unix())
	}
}

// storeCommitter applies each aggregate to a real cluster store, as the
// Raft FSM does on every node. failBefore makes the next commits fail
// without applying them (no leader, Raft busy); failAfter makes the next
// commits fail after applying them, as when the Raft apply or the forward
// to the leader times out on the caller's side but the entry is committed.
type storeCommitter struct {
	store      *cluster.Store
	failBefore int
	failAfter  int
}

func (s *storeCommitter) CommitHourlyAggregate(agg cluster.HourAggregate) error {
	if s.failBefore > 0 {
		s.failBefore--
		return errors.New("no leader currently elected")
	}
	raw, err := cluster.Encode(cluster.CmdStatsCommitHour, cluster.StatsCommitHourPayload{
		NodeID:    agg.NodeID,
		HourUnix:  agg.HourStart,
		Aggregate: agg,
	})
	if err != nil {
		return err
	}
	if err := s.store.Apply(raw); err != nil {
		return err
	}
	if s.failAfter > 0 {
		s.failAfter--
		return errors.New("timed out enqueuing operation")
	}
	return nil
}

func (s *storeCommitter) IsLeader() bool { return true }

func (s *storeCommitter) storedTotal(t *testing.T, node string) int {
	t.Helper()
	total := 0
	if err := s.store.AggregatesIter(func(agg cluster.HourAggregate) error {
		if agg.NodeID == node {
			total += agg.Total
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return total
}

// FS-QueryLogAggregatesPerNodePerHour: after several flushes in the hour,
// a commit that failed before being applied and one that failed after
// being applied, the stored hour holds every observed query once.
func TestAggregatorStoredHourEqualsTrueTotalAfterFailedCommits(t *testing.T) {
	s, err := cluster.OpenStore(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	sc := &storeCommitter{store: s}
	a := NewAggregator(AggregatorConfig{NodeID: "n1", FlushInterval: time.Minute, TopN: 20}, sc)

	observed := 0
	observe := func(n int) {
		for i := 0; i < n; i++ {
			a.Observe("10.0.0.1", "a.example.com", OutcomeForwarded)
			observed++
		}
	}
	// flushAt returns a time at which the current bucket is due and any
	// retry backoff has elapsed.
	flushAt := func() time.Time {
		_, _, openedAt, _ := a.bucketState()
		a.mu.Lock()
		retry := a.nextRetryAfter
		a.mu.Unlock()
		at := openedAt.Add(time.Minute)
		if retry.After(at) {
			at = retry
		}
		return at
	}

	// Plain flushes within the hour.
	observe(5)
	a.tryFlush(flushAt(), false)
	observe(7)
	a.tryFlush(flushAt(), false)

	// Applied, but reported as failed; then retried.
	observe(4)
	sc.failAfter = 1
	at := flushAt()
	a.tryFlush(at, false)
	observe(2)
	a.tryFlush(at.Add(retryBackoff), false)

	// Not applied, then retried.
	observe(3)
	sc.failBefore = 1
	at = flushAt()
	a.tryFlush(at, false)
	observe(1)
	a.tryFlush(at.Add(retryBackoff), false)
	a.tryFlush(time.Now(), true)

	if got := sc.storedTotal(t, "n1"); got != observed {
		t.Fatalf("stored total = %d, want %d (every observed query once)", got, observed)
	}
}

// A node restarts with its clock behind the FlushSeq stored in its row for
// the current hour (e.g. an NTP step back). Seeded with the stored
// sequence, the new aggregator's flushes are still added to the row.
func TestAggregatorSeededFlushSeqSurvivesClockStepBack(t *testing.T) {
	s, err := cluster.OpenStore(filepath.Join(t.TempDir(), "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	sc := &storeCommitter{store: s}

	// Before the restart: one flush with the clock an hour ahead.
	before := NewAggregator(AggregatorConfig{NodeID: "n1", FlushInterval: time.Minute, TopN: 20}, sc)
	for i := 0; i < 3; i++ {
		before.Observe("10.0.0.1", "a.example.com", OutcomeForwarded)
	}
	_, _, openedAt, _ := before.bucketState()
	before.tryFlush(openedAt.Add(time.Hour), false)

	last, err := s.LastFlushSeq("n1")
	if err != nil || last == 0 {
		t.Fatalf("LastFlushSeq = %d, %v, want the stored sequence", last, err)
	}

	// After the restart, the clock is back to the real time.
	after := NewAggregator(AggregatorConfig{NodeID: "n1", FlushInterval: time.Minute, TopN: 20, LastFlushSeq: last}, sc)
	for i := 0; i < 2; i++ {
		after.Observe("10.0.0.1", "a.example.com", OutcomeForwarded)
	}
	after.tryFlush(time.Now(), true)

	if got := sc.storedTotal(t, "n1"); got != 5 {
		t.Fatalf("stored total = %d, want 5 (the flush after the restart is added)", got)
	}
}
