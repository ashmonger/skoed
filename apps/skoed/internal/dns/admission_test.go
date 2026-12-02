package dns

// TS-DnsOverloadProtection § 3.2 (token bucket) and § 4 (in-flight cap).
// FSIDs: FS-DnsOverloadAnswersUpToCapacity, FS-DnsOverloadRefusesExcess,
// FS-DnsOverloadNoRefusalBelowCapacity, FS-DnsOverloadMemoryBounded,
// FS-DnsOverloadVisibleToAdministrator.

import (
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/skoed/skoed/internal/config"
)

const second = int64(time.Second)

// runAtRate offers qps queries per second to b for the given number of
// seconds, starting at start, and returns the number admitted in each
// second.
func runAtRate(b *tokenBucket, start int64, qps, seconds int) []int {
	admitted := make([]int, seconds)
	step := second / int64(qps)
	for i := 0; i < qps*seconds; i++ {
		t := start + int64(i)*step
		if b.allowAt(t) {
			admitted[(t-start)/second]++
		}
	}
	return admitted
}

func TestTokenBucketHalfRefusedAtTwiceCapacity(t *testing.T) {
	b := newTokenBucket(2000)
	admitted := runAtRate(b, 0, 4000, 10)

	if admitted[0] < 3990 {
		t.Errorf("first second: %d admitted; want about 4000 (burst of 2000 plus refill)", admitted[0])
	}
	for s := 2; s < 10; s++ {
		if admitted[s] < 1999 || admitted[s] > 2001 {
			t.Errorf("second %d: %d admitted at 4000 qps with C=2000; want 2000", s, admitted[s])
		}
	}
}

func TestTokenBucketNoRefusalBelowCapacity(t *testing.T) {
	b := newTokenBucket(2000)
	for s, n := range runAtRate(b, 0, 2000, 10) {
		if n != 2000 {
			t.Errorf("second %d: %d admitted at 2000 qps with C=2000; want all 2000", s, n)
		}
	}
}

func TestTokenBucketBurstIsCapacity(t *testing.T) {
	b := newTokenBucket(2000)
	for i := 0; i < 2000; i++ {
		if !b.allowAt(0) {
			t.Fatalf("query %d refused within the burst of 2000", i+1)
		}
	}
	if b.allowAt(0) {
		t.Fatal("query 2001 admitted at the same instant; burst must be C")
	}
}

func TestTokenBucketElapsedCappedAtOneSecond(t *testing.T) {
	const rate = 1000000
	b := newTokenBucket(rate)
	for b.allowAt(0) {
	}
	// Without the cap, elapsed × rate overflows int64.
	far := int64(1) << 62
	if !b.allowAt(far) {
		t.Fatal("refused after a long idle period")
	}
	if want := int64(rate)*second - second; b.level != want {
		t.Fatalf("level after a long idle period = %d; want a full bucket minus one token (%d)", b.level, want)
	}
}

func TestTokenBucketSetRateKeepsLevelAndClamps(t *testing.T) {
	b := newTokenBucket(2000)
	for i := 0; i < 500; i++ {
		b.allowAt(0)
	}
	b.setRateAt(3000, 0)
	if got := b.level / second; got != 1500 {
		t.Fatalf("level after raising the rate = %d tokens; want 1500 (no refill)", got)
	}
	b.setRateAt(1000, 0)
	if got := b.level / second; got != 1000 {
		t.Fatalf("level after lowering the rate = %d tokens; want 1000 (clamped)", got)
	}
	// Refill at the old rate (1000) up to the change, then the new one.
	for b.allowAt(0) {
	}
	b.setRateAt(4000, second/2)
	if got := b.level / second; got != 500 {
		t.Fatalf("level after SetRate at 0.5 s = %d tokens; want 500 (old rate)", got)
	}
	if got := b.rate; got != 4000 {
		t.Fatalf("rate = %d; want 4000", got)
	}
}

func TestTokenBucketLateClockReadNotCreditedTwice(t *testing.T) {
	b := newTokenBucket(1000)
	for b.allowAt(0) {
	}
	ms := second / 1000
	b.allowAt(100 * ms) // +100 tokens, takes one
	b.allowAt(50 * ms)  // clock read before the previous call took the lock
	b.setRateAt(1000, 100*ms)
	if got := b.level / second; got != 98 {
		t.Fatalf("level = %d tokens; want 98 (the 50 ms between the two reads credited once)", got)
	}
}

func TestTokenBucketAllowUsesClock(t *testing.T) {
	b := newTokenBucket(100)
	n := 0
	for b.allow() {
		n++
	}
	if n < 100 || n > 110 {
		t.Fatalf("%d admitted in a tight loop at 100 qps; want the burst of 100", n)
	}
	time.Sleep(50 * time.Millisecond)
	if !b.allow() {
		t.Fatal("query refused 50 ms after the burst at 100 qps")
	}
}

func TestAdmissionInFlightCapRefusesWithoutToken(t *testing.T) {
	a := NewAdmission(1000)
	a.inFlight.Store(maxInFlight)
	before := a.bucket.level
	if a.admit() {
		t.Fatal("admitted with 4096 queries in flight")
	}
	if a.bucket.level != before {
		t.Fatal("a query refused at the in-flight cap took a token")
	}
	a.inFlight.Store(maxInFlight - 1)
	if !a.admit() {
		t.Fatal("refused with 4095 queries in flight and tokens left")
	}
}

func TestUDPHandlerCountsInFlight(t *testing.T) {
	a := NewAdmission(1000)
	entered, release := make(chan struct{}), make(chan struct{})
	h := &udpHandler{adm: a, next: dns.HandlerFunc(func(dns.ResponseWriter, *dns.Msg) {
		entered <- struct{}{}
		<-release
	})}
	done := make(chan struct{})
	go func() {
		h.ServeDNS(nil, new(dns.Msg))
		close(done)
	}()
	<-entered
	if got := a.inFlight.Load(); got != 1 {
		t.Fatalf("in flight during ServeDNS = %d; want 1", got)
	}
	close(release)
	<-done
	if got := a.inFlight.Load(); got != 0 {
		t.Fatalf("in flight after ServeDNS = %d; want 0", got)
	}
}

func TestServerHolderOverloadRefusedBeforeStart(t *testing.T) {
	var h ServerHolder
	if got := h.OverloadRefused(); got != 0 {
		t.Fatalf("OverloadRefused before Start = %d; want 0", got)
	}
}

func TestServerHolderOverloadRefusedConcurrent(t *testing.T) {
	var h ServerHolder
	defer h.Shutdown()
	cfg := dnsCfg(freePort(t))
	cfg.CapacityQPS = 100

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = h.OverloadRefused()
			}
		}
	}()
	if _, err := h.Start(boot(cfg, nil)); err != nil {
		t.Fatalf("start: %v", err)
	}
	h.adm.Load().refused.Add(3)
	if got := h.OverloadRefused(); got != 3 {
		t.Fatalf("OverloadRefused = %d; want 3", got)
	}
	close(stop)
	wg.Wait()
}

func TestServerHolderRebuildKeepsAdmission(t *testing.T) {
	var h ServerHolder
	defer h.Shutdown()
	cfg := dnsCfg(freePort(t))
	cfg.CapacityQPS = 100
	if _, err := h.Start(boot(cfg, nil)); err != nil {
		t.Fatalf("start: %v", err)
	}
	adm := h.adm.Load()
	if adm.bucket.rate != 100 {
		t.Fatalf("rate after Start = %d; want 100", adm.bucket.rate)
	}
	for adm.bucket.allow() {
	}

	cfg.CapacityQPS = 0
	if err := h.Rebuild(cfg, nil); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	cfg.Listen.Port = freePort(t)
	if err := h.Rebuild(cfg, nil); err != nil {
		t.Fatalf("rebuild with a new port: %v", err)
	}
	if h.adm.Load() != adm {
		t.Fatal("rebuild replaced the Admission")
	}
	if adm.bucket.rate != config.DefaultDNSCapacityQPS {
		t.Fatalf("rate after a rebuild with capacity 0 = %d; want the default %d", adm.bucket.rate, config.DefaultDNSCapacityQPS)
	}
	if lvl := adm.bucket.level / second; lvl > 100 {
		t.Fatalf("level after rebuild = %d tokens; a rebuild must not refill the bucket", lvl)
	}
	if h.srv.adm != adm {
		t.Fatal("restarted server does not use the holder's Admission")
	}
}
