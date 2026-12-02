package dns

import (
	"bytes"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/skoed/skoed/internal/config"
)

// requireIPv6Loopback skips the test when the host cannot bind ::1.
func requireIPv6Loopback(t *testing.T) {
	t.Helper()
	c, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback not available: %v", err)
	}
	c.Close()
}

// logBindV6Only records the host's net.ipv6.bindv6only, which changes how
// a wildcard IPv6 socket that does not set IPV6_V6ONLY itself behaves.
func logBindV6Only(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile("/proc/sys/net/ipv6/bindv6only")
	if err != nil {
		t.Logf("net.ipv6.bindv6only: unknown (%v)", err)
		return
	}
	t.Logf("net.ipv6.bindv6only = %s", strings.TrimSpace(string(b)))
}

// freeDualStackPort returns a port that is free over TCP on both
// families at call time.
func freeDualStackPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// answerAll is a handler that answers every query with NOERROR.
var answerAll = dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(r)
	_ = w.WriteMsg(m)
})

// startAnswering starts a holder with cfg and makes it answer every
// query.
func startAnswering(t *testing.T, h *ServerHolder, cfg config.DNSConfig) error {
	t.Helper()
	if _, err := h.Start(boot(cfg, nil)); err != nil {
		return err
	}
	h.mu.Lock()
	h.srv.wrapper.swap(answerAll)
	h.mu.Unlock()
	return nil
}

// exchange sends one query over network to host:port.
func exchange(network, host string, port int) (*dns.Msg, error) {
	c := &dns.Client{Net: network, Timeout: 2 * time.Second}
	m := new(dns.Msg)
	m.SetQuestion("example.com.", dns.TypeA)
	r, _, err := c.Exchange(m, net.JoinHostPort(host, strconv.Itoa(port)))
	return r, err
}

// The shipped config enables both families. Binding the IPv4 wildcard
// with the "udp"/"tcp" networks made Go open a dual-stack IPv6 socket on
// [::], which then collided with the IPv6 listener:
//
//	listen tcp 0.0.0.0:53: bind: address already in use
func TestServerStartsWithBothFamilies(t *testing.T) {
	requireIPv6Loopback(t)
	logBindV6Only(t)

	var h ServerHolder
	defer h.Shutdown()
	cfg := config.DNSConfig{Listen: config.ListenConfig{Port: freeDualStackPort(t), IPv4: true, IPv6: true}}
	if err := startAnswering(t, &h, cfg); err != nil {
		t.Fatalf("start with ipv4 and ipv6: %v", err)
	}

	for _, host := range []string{"127.0.0.1", "::1"} {
		for _, network := range []string{"udp", "tcp"} {
			r, err := exchange(network, host, cfg.Listen.Port)
			if err != nil {
				t.Fatalf("%s query to %s: %v", network, host, err)
			}
			if r.Rcode != dns.RcodeSuccess {
				t.Fatalf("%s query to %s: %s", network, host, dns.RcodeToString[r.Rcode])
			}
		}
	}
}

// A family that is not enabled is not served.
func TestServerListensOnEnabledFamiliesOnly(t *testing.T) {
	requireIPv6Loopback(t)

	for _, tc := range []struct {
		name       string
		ipv4, ipv6 bool
		served     string
		notServed  string
	}{
		{name: "ipv4 only", ipv4: true, served: "127.0.0.1", notServed: "::1"},
		{name: "ipv6 only", ipv6: true, served: "::1", notServed: "127.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h ServerHolder
			defer h.Shutdown()
			cfg := config.DNSConfig{Listen: config.ListenConfig{Port: freeDualStackPort(t), IPv4: tc.ipv4, IPv6: tc.ipv6}}
			if err := startAnswering(t, &h, cfg); err != nil {
				t.Fatalf("start: %v", err)
			}
			if _, err := exchange("tcp", tc.served, cfg.Listen.Port); err != nil {
				t.Fatalf("query to %s: %v", tc.served, err)
			}
			if _, err := exchange("tcp", tc.notServed, cfg.Listen.Port); err == nil {
				t.Fatalf("query to %s answered; that family is not enabled", tc.notServed)
			}
		})
	}
}

// sendUDP sends count queries over conn in batches and returns how many
// were answered and how many were refused.
func sendUDP(t *testing.T, conn net.Conn, count int) (answered, refused int) {
	t.Helper()
	const batch = 20
	buf := make([]byte, 512)
	for i := 0; i < count; i += batch {
		for k := i; k < i+batch; k++ {
			if _, err := conn.Write(query(t, uint16(k))); err != nil {
				t.Fatal(err)
			}
		}
		for answered+refused < i+batch {
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, err := conn.Read(buf)
			if err != nil {
				t.Fatalf("after %d queries sent: %d answered, %d refused, then %v", i+batch, answered, refused, err)
			}
			m := new(dns.Msg)
			if err := m.Unpack(buf[:n]); err != nil {
				t.Fatalf("unpack: %v", err)
			}
			switch m.Rcode {
			case dns.RcodeSuccess:
				answered++
			case dns.RcodeRefused:
				refused++
			}
		}
	}
	return answered, refused
}

// The IPv4 and IPv6 UDP listeners take their queries from the same
// per-node bucket (TS-DnsOverloadProtection § 3.1).
func TestServerAdmissionSharedByBothFamilies(t *testing.T) {
	requireIPv6Loopback(t)

	var h ServerHolder
	defer h.Shutdown()
	const capacity = 100
	cfg := config.DNSConfig{
		Listen:      config.ListenConfig{Port: freeDualStackPort(t), IPv4: true, IPv6: true},
		CapacityQPS: capacity,
	}
	start := time.Now() // before the bucket is created full
	if err := startAnswering(t, &h, cfg); err != nil {
		t.Fatalf("start: %v", err)
	}

	port := strconv.Itoa(cfg.Listen.Port)
	v4, err := net.Dial("udp4", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		t.Fatal(err)
	}
	defer v4.Close()
	v6, err := net.Dial("udp6", net.JoinHostPort("::1", port))
	if err != nil {
		t.Fatal(err)
	}
	defer v6.Close()

	const perFamily = 150
	answered4, refused4 := sendUDP(t, v4, perFamily)
	answered6, refused6 := sendUDP(t, v6, perFamily)

	answered := answered4 + answered6
	maxAdmitted := capacity + int(time.Since(start).Seconds()*capacity) + 1
	if maxAdmitted >= 2*perFamily-capacity {
		t.Fatalf("the run took too long (up to %d admissible of %d sent); it does not test a shared bucket",
			maxAdmitted, 2*perFamily)
	}
	if answered < capacity || answered > maxAdmitted || refused6 == 0 {
		t.Fatalf("IPv4: %d answered, %d refused; IPv6: %d answered, %d refused; want %d to %d answered in all, and IPv6 refused once IPv4 used the bucket",
			answered4, refused4, answered6, refused6, capacity, maxAdmitted)
	}
	if got := h.OverloadRefused(); got < uint64(refused4+refused6) {
		t.Fatalf("OverloadRefused = %d; want at least the %d REFUSED received", got, refused4+refused6)
	}
}

// On a host booted with ipv6.disable=1, no IPv6 socket can be created.
// With both families enabled, the server then starts on IPv4 and logs
// one line.
func TestServerStartsOnIPv4WhenIPv6Unavailable(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	cfg := config.DNSConfig{Listen: config.ListenConfig{Port: freeDualStackPort(t), IPv4: true, IPv6: true}}
	srv := New(cfg, nil, nil)
	srv.wrapper.swap(answerAll)
	srv.probeIPv6 = func() error {
		return &net.OpError{Op: "listen", Net: "udp6", Err: os.NewSyscallError("socket", syscall.EAFNOSUPPORT)}
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Shutdown()

	if _, err := exchange("udp", "127.0.0.1", cfg.Listen.Port); err != nil {
		t.Fatalf("query to 127.0.0.1: %v", err)
	}
	if got := strings.Count(logs.String(), "\n"); got != 1 || !strings.Contains(logs.String(), "IPv6") {
		t.Fatalf("log = %q; want one line about IPv6", logs.String())
	}
}
