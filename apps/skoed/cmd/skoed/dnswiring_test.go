package main

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mdns "github.com/miekg/dns"
	"github.com/skoed/skoed/internal/cluster"
	"github.com/skoed/skoed/internal/config"
	dnsengine "github.com/skoed/skoed/internal/dns"
)

// fakeListener records the handlers a DoH/DoT or DNSCrypt server gets.
type fakeListener struct {
	mu       sync.Mutex
	handlers []mdns.Handler
	stopped  bool
}

func (f *fakeListener) UpdateHandler(h mdns.Handler) {
	f.mu.Lock()
	f.handlers = append(f.handlers, h)
	f.mu.Unlock()
}

func (f *fakeListener) Shutdown() {
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
}

func (f *fakeListener) last() mdns.Handler {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.handlers) == 0 {
		return nil
	}
	return f.handlers[len(f.handlers)-1]
}

// wiringRecorder builds a dnsWiring whose dependencies record what they
// are called with. The startup configuration has the cache enabled.
type wiringRecorder struct {
	mu            sync.Mutex
	built         []*dnsengine.Handler
	plain         []*dnsengine.Handler
	dnscryptStart []*dnsengine.Handler
	dnscrypt      *fakeListener
	booting       atomic.Bool
}

func newWiringRecorder() (*dnsWiring, *wiringRecorder) {
	r := &wiringRecorder{dnscrypt: &fakeListener{}}
	w := &dnsWiring{
		snapshot: func() (*config.Config, error) {
			cfg := &config.Config{}
			cfg.DNS.Cache.Enabled = true
			cfg.DNS.Cache.MaxEntries = 100
			return cfg, nil
		},
		prepare: func(cfg *config.Config) *config.Config { return cfg },
		build: func(*config.Config, *dnsengine.Cache) *dnsengine.Handler {
			h := &dnsengine.Handler{}
			r.mu.Lock()
			r.built = append(r.built, h)
			r.mu.Unlock()
			return h
		},
		rebuildPlain: func(_ config.DNSConfig, h *dnsengine.Handler) error {
			r.mu.Lock()
			r.plain = append(r.plain, h)
			r.mu.Unlock()
			return nil
		},
		startDNSCrypt: func(h *dnsengine.Handler) (dnsListener, error) {
			r.mu.Lock()
			r.dnscryptStart = append(r.dnscryptStart, h)
			r.mu.Unlock()
			return r.dnscrypt, nil
		},
	}
	w.initCache(&config.Config{DNS: config.DNSConfig{Cache: config.CacheConfig{Enabled: true, MaxEntries: 100}}})
	return w, r
}

func (r *wiringRecorder) counts() (built, plain, dnscrypt int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.built), len(r.plain), len(r.dnscryptStart)
}

// TestDNSWiringRebuildRacesWithReaders runs rebuilds from two goroutines,
// as the FSM apply goroutine and an API handler do, while other
// goroutines read the cache (metrics scrape, cache API) and main boots
// and shuts down the servers. Run with -race.
func TestDNSWiringRebuildRacesWithReaders(t *testing.T) {
	w, _ := newWiringRecorder()
	var apiCache atomic.Pointer[dnsengine.Cache]
	w.setCache = func(c *dnsengine.Cache) { apiCache.Store(c) }

	const rounds = 200
	var wg sync.WaitGroup
	rebuild := func(offset int) {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			cfg := &config.Config{}
			// Toggle the cache and change its size so the cache
			// pointer is replaced on most rebuilds.
			cfg.DNS.Cache.Enabled = (i+offset)%3 != 0
			cfg.DNS.Cache.MaxEntries = 100 + (i+offset)%5
			_ = w.Rebuild(cfg)
		}
	}
	wg.Add(4)
	go rebuild(0) // FSM apply goroutine
	go rebuild(1) // API handler (RebuildDNSFromCfg)
	go func() {   // metrics scrape and cache API
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			if c := w.Cache(); c != nil {
				_ = c.Snapshot()
			}
		}
	}()
	go func() { // main
		defer wg.Done()
		if err := w.Boot(func(*config.Config, *dnsengine.Handler) (dnsListener, error) {
			return &fakeListener{}, nil
		}); err != nil {
			t.Errorf("boot: %v", err)
		}
	}()
	wg.Wait()
	w.Shutdown()
}

// TestDNSWiringIgnoresRebuildBeforeBoot checks that a rebuild applied
// before main finished wiring (Raft replay on a joining node) neither
// builds a handler nor starts DNSCrypt: Boot does both, with a handler
// built from a fresh snapshot.
func TestDNSWiringIgnoresRebuildBeforeBoot(t *testing.T) {
	w, r := newWiringRecorder()

	if err := w.Rebuild(&config.Config{}); err != nil {
		t.Fatalf("rebuild before boot: %v", err)
	}
	if built, plain, dc := r.counts(); built != 0 || plain != 0 || dc != 0 {
		t.Fatalf("rebuild before boot: %d handlers built, %d plain rebuilds, %d DNSCrypt starts; want none", built, plain, dc)
	}

	enc := &fakeListener{}
	var bootHandler *dnsengine.Handler
	if err := w.Boot(func(_ *config.Config, h *dnsengine.Handler) (dnsListener, error) {
		bootHandler = h
		return enc, nil
	}); err != nil {
		t.Fatalf("boot: %v", err)
	}
	built, _, dc := r.counts()
	if built != 1 || dc != 1 {
		t.Fatalf("boot: %d handlers built, %d DNSCrypt starts; want 1 and 1", built, dc)
	}
	if r.dnscryptStart[0] != bootHandler {
		t.Fatalf("DNSCrypt started with a handler other than the boot handler")
	}
	if w.Cache() == nil {
		t.Fatalf("cache is nil after boot with caching enabled")
	}

	// After boot, a rebuild reaches every server with one new handler.
	if err := w.Rebuild(&config.Config{}); err != nil {
		t.Fatalf("rebuild after boot: %v", err)
	}
	built, plain, dc := r.counts()
	if built != 2 || plain != 1 || dc != 1 {
		t.Fatalf("rebuild after boot: %d handlers built, %d plain rebuilds, %d DNSCrypt starts; want 2, 1, 1", built, plain, dc)
	}
	h := r.built[1]
	if enc.last() != mdns.Handler(h) || r.dnscrypt.last() != mdns.Handler(h) || r.plain[0] != h {
		t.Fatalf("rebuild after boot: the servers did not all get the new handler")
	}
}

// TestDNSWiringRebuildWaitsForBoot checks that a rebuild that arrives
// while main is starting the servers waits until they are started, then
// applies its configuration.
func TestDNSWiringRebuildWaitsForBoot(t *testing.T) {
	w, r := newWiringRecorder()

	inStart := make(chan struct{})
	release := make(chan struct{})
	bootDone := make(chan error, 1)
	go func() {
		bootDone <- w.Boot(func(*config.Config, *dnsengine.Handler) (dnsListener, error) {
			r.booting.Store(true)
			close(inStart)
			<-release
			r.booting.Store(false)
			return nil, nil
		})
	}()
	<-inStart

	rebuildDone := make(chan error, 1)
	var builtDuringBoot atomic.Bool
	w.build = func(*config.Config, *dnsengine.Cache) *dnsengine.Handler {
		if r.booting.Load() {
			builtDuringBoot.Store(true)
		}
		return &dnsengine.Handler{}
	}
	go func() { rebuildDone <- w.Rebuild(&config.Config{}) }()

	select {
	case <-rebuildDone:
		t.Fatalf("rebuild returned while main was starting the servers")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-bootDone; err != nil {
		t.Fatalf("boot: %v", err)
	}
	if err := <-rebuildDone; err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if builtDuringBoot.Load() {
		t.Fatalf("rebuild built a handler while main was starting the servers")
	}
	if _, plain, _ := r.counts(); plain != 1 {
		t.Fatalf("rebuild after boot: %d plain rebuilds; want 1", plain)
	}
}

// TestDNSWiringBootError checks that Boot returns the start error.
func TestDNSWiringBootError(t *testing.T) {
	w, _ := newWiringRecorder()
	want := errors.New("bind: address already in use")
	err := w.Boot(func(*config.Config, *dnsengine.Handler) (dnsListener, error) {
		return nil, want
	})
	if !errors.Is(err, want) {
		t.Fatalf("boot error = %v; want %v", err, want)
	}
}

// TestDNSWiringShutdownStopsEveryServer checks that Shutdown stops the
// plain server with the others, and that a rebuild after it neither
// builds a handler nor reaches the plain server, so it cannot start a
// new plain server.
func TestDNSWiringShutdownStopsEveryServer(t *testing.T) {
	w, r := newWiringRecorder()
	var plainStops atomic.Int32
	w.shutdownPlain = func() { plainStops.Add(1) }
	enc := &fakeListener{}
	if err := w.Boot(func(*config.Config, *dnsengine.Handler) (dnsListener, error) {
		return enc, nil
	}); err != nil {
		t.Fatalf("boot: %v", err)
	}

	w.Shutdown()
	if n := plainStops.Load(); n != 1 {
		t.Fatalf("plain server stopped %d times; want 1", n)
	}
	if !enc.stopped || !r.dnscrypt.stopped {
		t.Fatalf("DoH/DoT stopped %v, DNSCrypt stopped %v; want both", enc.stopped, r.dnscrypt.stopped)
	}
	builtBefore, _, _ := r.counts()
	if err := w.Rebuild(&config.Config{}); err != nil {
		t.Fatalf("rebuild after shutdown: %v", err)
	}
	if built, plain, _ := r.counts(); built != builtBefore || plain != 0 {
		t.Fatalf("rebuild after shutdown: %d handlers built, %d plain rebuilds; want none", built-builtBefore, plain)
	}
}

// TestDNSWiringRebuildLeavesConfigUnchanged runs rebuilds with the
// configuration that `App.onApply` also stores as the current one, while
// another goroutine reads it, as the API handlers do through `GetCfg`.
// The rebuild must fill the defaults and the node-local settings in a
// copy. Run with -race.
func TestDNSWiringRebuildLeavesConfigUnchanged(t *testing.T) {
	w, _ := newWiringRecorder()
	node := &cluster.NodeYAML{}
	node.Node.DNS.Listen.Port = 5353
	node.Node.DNS.Listen.IPv4 = true
	w.prepare = prepareDNSConfig(node)
	if err := w.Boot(func(*config.Config, *dnsengine.Handler) (dnsListener, error) {
		return nil, nil
	}); err != nil {
		t.Fatalf("boot: %v", err)
	}

	shared := &config.Config{}
	shared.DNS.Mode = "forwarding"
	shared.DNS.UpstreamResolvers = []string{"9.9.9.9"}
	shared.LocalDNS.Entries = []config.LocalDNSEntry{{Hostname: "nas.lan", Type: "A", Value: "192.168.1.10"}}

	const rounds = 200
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // FSM apply goroutine
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			_ = w.Rebuild(shared)
		}
	}()
	go func() { // API handlers
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			_ = shared.DNS.Listen.Port
			_ = shared.DNS.UpstreamResolvers[0]
			_ = shared.LocalDNS.Entries[0].TTL
			_ = shared.DNS.Cache.MaxEntries
		}
	}()
	wg.Wait()

	if shared.DNS.Listen.Port != 0 || shared.DNS.Cache.MaxEntries != 0 ||
		shared.DNS.UpstreamResolvers[0] != "9.9.9.9" || shared.LocalDNS.Entries[0].TTL != 0 {
		t.Fatalf("rebuild changed the applied configuration: listen port %d, cache max entries %d, upstream %q, local entry TTL %d",
			shared.DNS.Listen.Port, shared.DNS.Cache.MaxEntries, shared.DNS.UpstreamResolvers[0], shared.LocalDNS.Entries[0].TTL)
	}
}
