package loadgen

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Phase is one step of a run: Rate queries per second for Duration.
// Settle is the part at the start of the phase left out of its summary.
type Phase struct {
	Rate     float64
	Duration time.Duration
	Settle   time.Duration
}

// ParsePhases parses "rate:duration[:settle],..." such as
// "40000:60s,5000:120s:5s". A phase without a settle time gets settle.
func ParsePhases(s string, settle time.Duration) ([]Phase, error) {
	if s == "" {
		return nil, fmt.Errorf("no phase")
	}
	var phases []Phase
	for part := range strings.SplitSeq(s, ",") {
		fields := strings.Split(part, ":")
		if len(fields) < 2 || len(fields) > 3 {
			return nil, fmt.Errorf("phase %q: want rate:duration[:settle]", part)
		}
		rate, err := strconv.ParseFloat(fields[0], 64)
		if err != nil || rate < 0 || math.IsInf(rate, 0) || math.IsNaN(rate) {
			return nil, fmt.Errorf("phase %q: bad rate", part)
		}
		dur, err := time.ParseDuration(fields[1])
		if err != nil || dur <= 0 {
			return nil, fmt.Errorf("phase %q: bad duration", part)
		}
		p := Phase{Rate: rate, Duration: dur, Settle: settle}
		if len(fields) == 3 {
			if p.Settle, err = time.ParseDuration(fields[2]); err != nil || p.Settle < 0 {
				return nil, fmt.Errorf("phase %q: bad settle time", part)
			}
		}
		if err := validatePhase(p); err != nil {
			return nil, fmt.Errorf("phase %q: %w", part, err)
		}
		phases = append(phases, p)
	}
	return phases, nil
}

// ValidatePhases checks that there is at least one phase and that each
// has a rate that is a finite number not below 0, a positive duration
// and a settle time from 0 to below the duration.
func ValidatePhases(phases []Phase) error {
	if len(phases) == 0 {
		return fmt.Errorf("no phase")
	}
	for i, p := range phases {
		if err := validatePhase(p); err != nil {
			return fmt.Errorf("phase %d: %w", i+1, err)
		}
	}
	return nil
}

func validatePhase(p Phase) error {
	switch {
	case p.Rate < 0 || math.IsInf(p.Rate, 0) || math.IsNaN(p.Rate):
		return fmt.Errorf("bad rate %v", p.Rate)
	case p.Duration <= 0:
		return fmt.Errorf("duration %v is not positive", p.Duration)
	case p.Settle < 0 || p.Settle >= p.Duration:
		return fmt.Errorf("settle time %v is not from 0 to below the duration %v", p.Settle, p.Duration)
	}
	return nil
}

// Schedule gives the send time of every query of a run. Query k of a
// phase is sent k / rate after the phase starts, so queries are evenly
// spaced and the run sends floor(rate × duration) queries per phase.
// With jitter, query k is sent at a random time within its slot
// [k / rate, (k + 1) / rate) instead.
type Schedule struct {
	phases []Phase
	jitter bool
	seed   uint64
	starts []time.Duration // start of each phase
	firsts []int64         // number of the first query of each phase
	counts []int64         // number of queries of each phase
	total  int64
	end    time.Duration
}

// NewSchedule builds the schedule of phases run one after the other.
func NewSchedule(phases []Phase) *Schedule {
	s := &Schedule{phases: phases}
	for _, p := range phases {
		count := int64(math.Floor(p.Rate*p.Duration.Seconds() + 1e-9))
		s.starts = append(s.starts, s.end)
		s.firsts = append(s.firsts, s.total)
		s.counts = append(s.counts, count)
		s.total += count
		s.end += p.Duration
	}
	return s
}

// NewJitteredSchedule is NewSchedule with each query sent at a random
// time within its slot. The time of query n depends only on seed and n,
// so the same seed gives the same send times.
func NewJitteredSchedule(phases []Phase, seed uint64) *Schedule {
	s := NewSchedule(phases)
	s.jitter, s.seed = true, seed
	return s
}

// Total is the number of queries of the run.
func (s *Schedule) Total() int64 { return s.total }

// Duration is the length of the run.
func (s *Schedule) Duration() time.Duration { return s.end }

// PhaseStart is the time phase i starts, from the start of the run.
func (s *Schedule) PhaseStart(i int) time.Duration { return s.starts[i] }

// PeakRate is the highest rate of the run.
func (s *Schedule) PeakRate() float64 {
	var peak float64
	for _, p := range s.phases {
		peak = max(peak, p.Rate)
	}
	return peak
}

// At is the send time of query n, from the start of the run.
func (s *Schedule) At(n int64) time.Duration {
	i := len(s.phases) - 1
	for i > 0 && n < s.firsts[i] {
		i--
	}
	k := n - s.firsts[i]
	at := s.starts[i] + s.slotStart(i, k)
	if s.jitter {
		// The slots of a phase end at or before the phase ends, so the
		// send times stay in order.
		if width := s.slotStart(i, k+1) - s.slotStart(i, k); width > 0 {
			at += time.Duration(splitmix64(s.seed^uint64(n)) % uint64(width))
		}
	}
	return at
}

// slotStart is the start of the slot of query k of phase i, from the
// start of the phase.
func (s *Schedule) slotStart(i int, k int64) time.Duration {
	return time.Duration(math.Ceil(float64(k) * 1e9 / s.phases[i].Rate))
}

// splitmix64 is the output function of the SplitMix64 generator: it
// maps x to a well-mixed 64-bit value.
func splitmix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return x ^ x>>31
}

// Due is the number of queries whose send time is at or before t.
func (s *Schedule) Due(t time.Duration) int64 {
	if t < 0 {
		return 0
	}
	if t >= s.end {
		return s.total
	}
	i := len(s.phases) - 1
	for i > 0 && t < s.starts[i] {
		i--
	}
	if s.counts[i] == 0 {
		return s.firsts[i]
	}
	// Estimate, then correct the float rounding against At.
	k := int64(math.Floor((t - s.starts[i]).Seconds() * s.phases[i].Rate))
	k = min(max(k, 0), s.counts[i]-1)
	for k+1 < s.counts[i] && s.At(s.firsts[i]+k+1) <= t {
		k++
	}
	for k >= 0 && s.At(s.firsts[i]+k) > t {
		k--
	}
	return s.firsts[i] + k + 1
}

// idsPerSocket is the number of DNS IDs; each worker has its own socket
// and gives its queries consecutive IDs.
const idsPerSocket = 65536

// DefaultWorkers is the number of sockets needed so that each reuses a
// DNS ID no sooner than twice the timeout after its last use, and at
// least 4.
func DefaultWorkers(peakRate float64, timeout time.Duration) int {
	need := math.Ceil(peakRate * timeout.Seconds() * 2 / idsPerSocket)
	return max(4, int(need))
}
