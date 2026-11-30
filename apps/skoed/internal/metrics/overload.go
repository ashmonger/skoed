package metrics

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// TS-DnsOverloadProtection § 6: the queries refused on the plain UDP
// listeners for overload, as a counter and as a log line.

var descOverloadRefused = prometheus.NewDesc("skoed_dns_overload_refused_total",
	"DNS queries refused on the plain UDP listeners because the node was above its DNS capacity or had 4096 queries in flight.",
	nil, nil)

// overloadCollector reads the refusal counter at scrape time, since the
// counter is created by the DNS server, after New.
type overloadCollector struct{ refused func() uint64 }

func (c *overloadCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- descOverloadRefused
}

func (c *overloadCollector) Collect(ch chan<- prometheus.Metric) {
	var n uint64
	if c.refused != nil {
		n = c.refused()
	}
	ch <- prometheus.MustNewConstMetric(descOverloadRefused, prometheus.CounterValue, float64(n))
}

// RunOverloadLog logs one line on each tick when the refusal counter grew
// since the previous tick, and nothing otherwise, until ctx is done.
// ticks comes from a 60-second time.Ticker; refused reads the counter and
// capacityQPS the effective DNS capacity. Refusals counted before the
// call are not reported. A nil refused or capacityQPS reads as 0.
func RunOverloadLog(ctx context.Context, ticks <-chan time.Time, refused func() uint64, capacityQPS func() int, logf func(format string, args ...any)) {
	read := func() uint64 {
		if refused == nil {
			return 0
		}
		return refused()
	}
	last := read()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
		cur := read()
		if cur > last {
			capacity := 0
			if capacityQPS != nil {
				capacity = capacityQPS()
			}
			logf("dns: overloaded: refused %d queries in the last 60 s (DNS capacity %d queries per second)", cur-last, capacity)
		}
		last = cur
	}
}
