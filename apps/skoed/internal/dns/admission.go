package dns

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
)

// maxInFlight is the number of admitted UDP queries in the handler above
// which new queries receive REFUSED (TS-DnsOverloadProtection § 4, D-1).
const maxInFlight = 4096

// nanoToken is one token in the bucket's integer units.
const nanoToken = int64(time.Second)

// tokenBucket admits up to rate queries per second with a burst of rate,
// in integer units of 1/1e9 token (TS-DnsOverloadProtection § 3.2).
type tokenBucket struct {
	mu    sync.Mutex
	rate  int64     // tokens per second
	level int64     // tokens × 1e9, 0 ≤ level ≤ rate × 1e9
	last  int64     // ns since base at the last refill
	base  time.Time // carries the monotonic clock
}

// newTokenBucket returns a full bucket.
func newTokenBucket(rate int) *tokenBucket {
	return &tokenBucket{rate: int64(rate), level: int64(rate) * nanoToken, base: time.Now()}
}

func (b *tokenBucket) now() int64 { return int64(time.Since(b.base)) }

func (b *tokenBucket) allow() bool { return b.allowAt(b.now()) }

func (b *tokenBucket) setRate(rate int) { b.setRateAt(rate, b.now()) }

// allowAt takes one token at time now (ns since base) if there is one.
func (b *tokenBucket) allowAt(now int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refill(now)
	if b.level < nanoToken {
		return false
	}
	b.level -= nanoToken
	return true
}

// setRateAt refills at the old rate up to now, then sets the new rate
// and clamps the level to the new burst.
func (b *tokenBucket) setRateAt(rate int, now int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refill(now)
	b.rate = int64(rate)
	b.level = min(b.level, b.rate*nanoToken)
}

// refill adds the tokens earned since the last refill. Elapsed time is
// capped at one second, which refills the bucket and keeps elapsed ×
// rate within int64. A caller that read the clock before another one
// took the lock can pass a now earlier than last; last never moves
// backwards, so that time is not credited twice. Callers hold mu.
func (b *tokenBucket) refill(now int64) {
	now = max(now, b.last)
	elapsed := min(now-b.last, nanoToken)
	b.last = now
	if elapsed > 0 {
		b.level = min(b.level+elapsed*b.rate, b.rate*nanoToken)
	}
}

// Admission decides which plain-DNS UDP queries a node handles and which
// it refuses for overload. One Admission lives for the whole process and
// is shared by the IPv4 and IPv6 UDP listeners.
type Admission struct {
	bucket   *tokenBucket
	inFlight atomic.Int64  // admitted UDP queries inside the handler
	refused  atomic.Uint64 // queries refused for overload since start
}

// NewAdmission returns an Admission with a full bucket at rate queries
// per second.
func NewAdmission(rate int) *Admission {
	return &Admission{bucket: newTokenBucket(rate)}
}

// SetRate changes the capacity without refilling the bucket.
func (a *Admission) SetRate(rate int) { a.bucket.setRate(rate) }

// Refused returns the number of queries refused for overload since start.
func (a *Admission) Refused() uint64 { return a.refused.Load() }

// admit reports whether a query may be handed to the handler. The
// in-flight cap is checked first, so a query refused at the cap does not
// take a token.
func (a *Admission) admit() bool {
	return a.inFlight.Load() < maxInFlight && a.bucket.allow()
}

// udpHandler counts the admitted UDP queries in flight around next.
// Only the UDP listeners use it; TCP keeps the shared handler.
type udpHandler struct {
	next dns.Handler
	adm  *Admission
}

func (h *udpHandler) ServeDNS(w dns.ResponseWriter, r *dns.Msg) {
	h.adm.inFlight.Add(1)
	defer h.adm.inFlight.Add(-1)
	h.next.ServeDNS(w, r)
}
