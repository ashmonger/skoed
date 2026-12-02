package api

import (
	"sync"
	"testing"

	dnsengine "github.com/skoed/skoed/internal/dns"
)

// TestAppDNSCacheConcurrentAccess sets the DNS cache from one goroutine,
// as a rebuild from the FSM apply goroutine does, while another reads it,
// as the cache API handlers do. Run with -race.
func TestAppDNSCacheConcurrentAccess(t *testing.T) {
	a := &App{}
	caches := []*dnsengine.Cache{dnsengine.NewCache(10), nil, dnsengine.NewCache(20)}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			a.SetDNSCache(caches[i%len(caches)])
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			if c := a.GetDNSCache(); c != nil {
				_ = c.Snapshot()
			}
		}
	}()
	wg.Wait()
}
