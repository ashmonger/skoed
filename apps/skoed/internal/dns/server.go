package dns

import (
	"fmt"
	"log"
	"net"
	"strings"
	"sync"

	"github.com/skoed/skoed/internal/config"
	"github.com/miekg/dns"
)

// swappableHandler wraps a Handler and allows it to be atomically replaced
// without restarting the underlying DNS listeners.
type swappableHandler struct {
	mu      sync.RWMutex
	current dns.Handler
}

func (s *swappableHandler) ServeDNS(w dns.ResponseWriter, r *dns.Msg) {
	s.mu.RLock()
	h := s.current
	s.mu.RUnlock()
	h.ServeDNS(w, r)
}

func (s *swappableHandler) swap(h dns.Handler) {
	s.mu.Lock()
	s.current = h
	s.mu.Unlock()
}

// Server manages the UDP and TCP DNS listeners.
type Server struct {
	cfg     config.DNSConfig
	wrapper *swappableHandler
	adm     *Admission // nil: the UDP listeners admit every query
	servers []*dns.Server
	// probeIPv6 returns an error when no IPv6 socket can be created on
	// the host.
	probeIPv6 func() error
}

// New creates a Server but does not start any listeners. When adm is not
// nil, the UDP listeners admit queries through it.
func New(cfg config.DNSConfig, handler *Handler, adm *Admission) *Server {
	return &Server{
		cfg:       cfg,
		wrapper:   &swappableHandler{current: handler},
		adm:       adm,
		probeIPv6: probeIPv6Socket,
	}
}

// probeIPv6Socket creates and closes an IPv6 UDP socket. It fails on a
// host booted with ipv6.disable=1.
func probeIPv6Socket() error {
	c, err := net.ListenPacket("udp6", "[::]:0")
	if err != nil {
		return err
	}
	return c.Close()
}

// UpdateHandler replaces the DNS query handler without restarting listeners.
// Safe to call while the server is running.
func (s *Server) UpdateHandler(h *Handler) {
	s.wrapper.swap(h)
}

// ListenCfgChanged reports whether the listen configuration in newCfg differs
// from the current server's configuration (port or address-family flags).
func (s *Server) ListenCfgChanged(newCfg config.DNSConfig) bool {
	return newCfg.Listen.Port != s.cfg.Listen.Port ||
		newCfg.Listen.IPv4 != s.cfg.Listen.IPv4 ||
		newCfg.Listen.IPv6 != s.cfg.Listen.IPv6
}

// Start begins listening on all enabled address families and protocols.
// It blocks until all listeners are ready, then returns. Call Shutdown to stop.
//
// Each family has its own sockets. On a wildcard IPv4 address, the "udp"
// and "tcp" networks make Go open a dual-stack IPv6 socket on [::], which
// collides with the IPv6 listener, so IPv4 uses "udp4" and "tcp4". Go
// sets IPV6_V6ONLY on "udp6" and "tcp6" sockets, so the IPv6 listener
// binds whatever the host's net.ipv6.bindv6only is.
//
// With both families enabled on a host where IPv6 is not available, the
// server listens on IPv4 only and logs it once.
func (s *Server) Start() error {
	ipv4, ipv6 := s.cfg.Listen.IPv4, s.cfg.Listen.IPv6
	if !ipv4 && !ipv6 {
		ipv4, ipv6 = true, true
	}
	if ipv4 && ipv6 {
		if err := s.probeIPv6(); err != nil {
			log.Printf("dns: IPv6 is not available on this host, listening on IPv4 only: %v", err)
			ipv6 = false
		}
	}

	type spec struct {
		net  string
		addr string
	}

	var specs []spec
	if ipv4 {
		v4addr := fmt.Sprintf("0.0.0.0:%d", s.cfg.Listen.Port)
		specs = append(specs,
			spec{"udp4", v4addr},
			spec{"tcp4", v4addr},
		)
	}
	if ipv6 {
		v6addr := fmt.Sprintf("[::]:%d", s.cfg.Listen.Port)
		specs = append(specs,
			spec{"udp6", v6addr},
			spec{"tcp6", v6addr},
		)
	}

	ready := make(chan struct{}, len(specs))
	errCh := make(chan error, len(specs))

	var mu sync.Mutex
	started := make([]*dns.Server, 0, len(specs))

	for _, sp := range specs {
		srv := &dns.Server{
			Addr:    sp.addr,
			Net:     sp.net,
			Handler: s.wrapper,
			NotifyStartedFunc: func() {
				ready <- struct{}{}
			},
		}
		if s.adm != nil && strings.HasPrefix(sp.net, "udp") {
			srv.Handler = &udpHandler{next: s.wrapper, adm: s.adm}
			srv.DecorateReader = s.adm.decorate
		}

		mu.Lock()
		started = append(started, srv)
		mu.Unlock()

		go func(srv *dns.Server) {
			if err := srv.ListenAndServe(); err != nil {
				errCh <- err
			}
		}(srv)
	}

	readyCount := 0
	for readyCount < len(specs) {
		select {
		case err := <-errCh:
			mu.Lock()
			for _, srv := range started {
				_ = srv.Shutdown()
			}
			mu.Unlock()
			return err
		case <-ready:
			readyCount++
		}
	}

	mu.Lock()
	s.servers = started
	mu.Unlock()

	return nil
}

// Shutdown gracefully stops all listeners.
func (s *Server) Shutdown() {
	for _, srv := range s.servers {
		_ = srv.Shutdown()
	}
}
