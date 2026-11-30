package metrics

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newTestMetrics(refused func() uint64) *Metrics {
	return New(Options{
		CacheStats:      func() CacheSnapshot { return CacheSnapshot{} },
		Cluster:         func() ClusterSnapshot { return ClusterSnapshot{} },
		RequireAuth:     func() bool { return false },
		OverloadRefused: refused,
	})
}

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body, err := io.ReadAll(rec.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TS-DnsOverloadProtection § 6.1.
func TestOverloadRefusedCounter(t *testing.T) {
	var n atomic.Uint64
	m := newTestMetrics(n.Load)

	body := scrape(t, m)
	for _, want := range []string{
		"# HELP skoed_dns_overload_refused_total DNS queries refused on the plain UDP listeners because the node was above its DNS capacity or had 4096 queries in flight.\n",
		"# TYPE skoed_dns_overload_refused_total counter\n",
		"\nskoed_dns_overload_refused_total 0\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics lacks %q:\n%s", want, body)
		}
	}

	// The func is read at scrape time, not at construction.
	n.Store(61234)
	if body := scrape(t, m); !strings.Contains(body, "\nskoed_dns_overload_refused_total 61234\n") {
		t.Errorf("after 61234 refusals, /metrics lacks the new value:\n%s", body)
	}
}

func TestOverloadRefusedCounterNilFunc(t *testing.T) {
	body := scrape(t, newTestMetrics(nil))
	if !strings.Contains(body, "\nskoed_dns_overload_refused_total 0\n") {
		t.Errorf("with no OverloadRefused func, /metrics lacks the series at 0:\n%s", body)
	}
}

// logRecorder collects formatted log lines.
type logRecorder struct {
	mu    sync.Mutex
	lines []string
	added chan struct{}
}

func newLogRecorder() *logRecorder { return &logRecorder{added: make(chan struct{}, 16)} }

func (l *logRecorder) logf(format string, args ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
	l.mu.Unlock()
	l.added <- struct{}{}
}

func (l *logRecorder) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// TS-DnsOverloadProtection § 6.2.
func TestOverloadLog(t *testing.T) {
	var refused atomic.Uint64
	refused.Store(5) // refusals before the reporter starts are not reported
	capacity := 2000
	ticks := make(chan time.Time)
	logs := newLogRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		RunOverloadLog(ctx, ticks, refused.Load, func() int { return capacity }, logs.logf)
		close(done)
	}()

	// tick sends one tick and waits until the reporter has handled it:
	// the send on an unbuffered channel returns once the reporter has
	// received it, and the second send once it is back in its select.
	tick := func() {
		ticks <- time.Now()
		ticks <- time.Now()
	}

	// No refusal since the start: no line.
	tick()
	if got := logs.get(); len(got) != 0 {
		t.Fatalf("lines with no refusal: %q", got)
	}

	refused.Add(61234)
	tick()
	<-logs.added
	want := "dns: overloaded: refused 61234 queries in the last 60 s (DNS capacity 2000 queries per second)"
	if got := logs.get(); len(got) != 1 || got[0] != want {
		t.Fatalf("lines = %q, want [%q]", got, want)
	}

	// The counter did not grow: no new line.
	tick()
	if got := logs.get(); len(got) != 1 {
		t.Fatalf("lines after an interval with no refusal: %q", got)
	}

	// Only the growth since the previous tick is reported, with the
	// capacity at that time.
	capacity = 300
	refused.Add(7)
	tick()
	<-logs.added
	want2 := "dns: overloaded: refused 7 queries in the last 60 s (DNS capacity 300 queries per second)"
	if got := logs.get(); len(got) != 2 || got[1] != want2 {
		t.Fatalf("lines = %q, want second line %q", got, want2)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunOverloadLog did not return after cancel")
	}
}

func TestOverloadLogNilFuncs(t *testing.T) {
	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		RunOverloadLog(ctx, ticks, nil, nil, func(string, ...any) { t.Error("unexpected log line") })
		close(done)
	}()
	ticks <- time.Now()
	ticks <- time.Now()
	cancel()
	<-done
}
