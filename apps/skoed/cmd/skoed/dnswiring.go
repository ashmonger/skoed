package main

import (
	"fmt"
	"log"

	mdns "github.com/miekg/dns"
	"github.com/skoed/skoed/internal/config"
	dnsengine "github.com/skoed/skoed/internal/dns"
)

// dnsListener is a DoH/DoT/DoH3 or DNSCrypt server whose handler is
// swapped on every rebuild.
type dnsListener interface {
	UpdateHandler(mdns.Handler)
	Shutdown()
}

// dnsWiring builds the DNS handler and hands it to the node's DNS
// servers: once at boot, then after every replicated change (Rebuild is
// called from the FSM apply goroutine and from API handlers).
type dnsWiring struct {
	// snapshot returns a fresh copy of the replicated configuration.
	snapshot func() (*config.Config, error)
	// prepare fills the defaults and the node-local settings of a
	// configuration before it is used.
	prepare func(*config.Config)
	// build returns a DNS handler for the configuration and cache.
	build func(*config.Config, *dnsengine.Cache) *dnsengine.Handler
	// setCache publishes the current cache to the API.
	setCache func(*dnsengine.Cache)
	// rebuildPlain applies a configuration and handler to the plain
	// UDP/TCP server.
	rebuildPlain func(config.DNSConfig, *dnsengine.Handler) error
	// startDNSCrypt starts the DNSCrypt server with the handler. It
	// returns nil, nil when no keypair is replicated yet. It is nil when
	// the node has no DNSCrypt port.
	startDNSCrypt func(*dnsengine.Handler) (dnsListener, error)

	cache     *dnsengine.Cache
	encrypted dnsListener
	dnscrypt  dnsListener
}

// Cache returns the current DNS cache, or nil when caching is disabled.
func (w *dnsWiring) Cache() *dnsengine.Cache { return w.cache }

// initCache creates the cache from the startup configuration, before the
// API can serve it.
func (w *dnsWiring) initCache(cfg *config.Config) {
	w.syncCache(cfg)
}

// syncCache keeps the cache across rebuilds and replaces it only when
// caching is turned on or off or max_entries changes, so hot entries
// survive config edits (M4.7).
func (w *dnsWiring) syncCache(cfg *config.Config) *dnsengine.Cache {
	c := w.cache
	if cfg.DNS.Cache.Enabled {
		if c == nil || c.Snapshot().MaxEntries != cfg.DNS.Cache.MaxEntries {
			c = dnsengine.NewCache(cfg.DNS.Cache.MaxEntries)
		}
	} else {
		c = nil
	}
	w.cache = c
	if w.setCache != nil {
		w.setCache(c)
	}
	return c
}

// Boot builds the boot handler from a fresh snapshot and calls start with
// it, which starts the plain server and the DoH/DoT/DoH3 listeners and
// returns the latter (nil when they are disabled). The DNSCrypt server is
// then started if a keypair exists.
func (w *dnsWiring) Boot(start func(*config.Config, *dnsengine.Handler) (dnsListener, error)) error {
	cfg, err := w.snapshot()
	if err != nil {
		return fmt.Errorf("snapshot for the boot dns handler: %w", err)
	}
	w.prepare(cfg)
	handler := w.build(cfg, w.syncCache(cfg))
	enc, err := start(cfg, handler)
	if err != nil {
		return err
	}
	w.encrypted = enc
	// A rebuild during the Raft replay may have started it already.
	if w.dnscrypt == nil && w.startDNSCrypt != nil {
		dc, err := w.startDNSCrypt(handler)
		if err != nil {
			return fmt.Errorf("start DNSCrypt server: %w", err)
		}
		if dc == nil {
			log.Printf("DNSCrypt: no keypair yet — server will start after leader generates keys")
		}
		w.dnscrypt = dc
	}
	return nil
}

// Rebuild applies a replicated configuration to every DNS server.
func (w *dnsWiring) Rebuild(cfg *config.Config) error {
	w.prepare(cfg)
	handler := w.build(cfg, w.syncCache(cfg))
	// M4: DoH and DoT must see the same fresh handler as the plain
	// UDP/TCP server, or API changes only take effect on UDP.
	if w.encrypted != nil {
		w.encrypted.UpdateHandler(handler)
	}
	if w.dnscrypt != nil {
		w.dnscrypt.UpdateHandler(handler)
	} else if w.startDNSCrypt != nil {
		// Keys may have just landed via Raft — try to start the server now.
		dc, err := w.startDNSCrypt(handler)
		if err != nil {
			log.Printf("DNSCrypt: deferred start failed: %v", err)
		} else if dc != nil {
			w.dnscrypt = dc
		}
	}
	return w.rebuildPlain(cfg.DNS, handler)
}

// Shutdown stops the DoH/DoT/DoH3 and DNSCrypt servers.
func (w *dnsWiring) Shutdown() {
	if w.encrypted != nil {
		w.encrypted.Shutdown()
	}
	if w.dnscrypt != nil {
		w.dnscrypt.Shutdown()
	}
}
