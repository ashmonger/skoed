package dns

// TS-DnsOverloadProtection § 3.1 (admission reader) and § 4 (UDP-only
// in-flight count).
// FSIDs: FS-DnsOverloadAnswersUpToCapacity, FS-DnsOverloadRefusesExcess,
// FS-DnsOverloadMemoryBounded, FS-DnsOverloadVisibleToAdministrator.

import (
	"bytes"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// udpPair returns a server socket and a client socket connected to it,
// both on loopback.
func udpPair(t *testing.T) (*net.UDPConn, *net.UDPConn) {
	t.Helper()
	srv, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	cli, err := net.DialUDP("udp", nil, srv.LocalAddr().(*net.UDPAddr))
	if err != nil {
		srv.Close()
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { cli.Close(); srv.Close() })
	return srv, cli
}

type readResult struct {
	msg []byte
	err error
}

// readAsync calls ReadUDP in a goroutine.
func readAsync(r dns.Reader, conn *net.UDPConn, timeout time.Duration) <-chan readResult {
	ch := make(chan readResult, 1)
	go func() {
		m, _, err := r.ReadUDP(conn, timeout)
		ch <- readResult{m, err}
	}()
	return ch
}

func waitRead(t *testing.T, ch <-chan readResult) readResult {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-time.After(5 * time.Second):
		t.Fatal("ReadUDP did not return")
		return readResult{}
	}
}

func query(t *testing.T, id uint16) []byte {
	t.Helper()
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	q.Id = id
	return packQuery(t, q)
}

// expectReply reads one packet from cli, or fails after one second.
func expectReply(t *testing.T, cli *net.UDPConn) *dns.Msg {
	t.Helper()
	_ = cli.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 512)
	n, err := cli.Read(buf)
	if err != nil {
		t.Fatalf("no reply: %v", err)
	}
	m := new(dns.Msg)
	if err := m.Unpack(buf[:n]); err != nil {
		t.Fatalf("unpack reply: %v", err)
	}
	return m
}

func expectNoReply(t *testing.T, cli *net.UDPConn) {
	t.Helper()
	_ = cli.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	buf := make([]byte, 512)
	if n, err := cli.Read(buf); err == nil {
		t.Fatalf("unexpected reply: % x", buf[:n])
	}
}

func TestAdmissionReaderPassesAdmittedQuery(t *testing.T) {
	srv, cli := udpPair(t)
	a := NewAdmission(10)
	r := a.decorate(nil).(*admissionReader)

	q := query(t, 1)
	ch := readAsync(r, srv, 5*time.Second)
	if _, err := cli.Write(q); err != nil {
		t.Fatal(err)
	}
	res := waitRead(t, ch)
	if res.err != nil {
		t.Fatalf("ReadUDP: %v", res.err)
	}
	if !bytes.Equal(res.msg, q) {
		t.Fatalf("ReadUDP returned % x; want the query % x", res.msg, q)
	}
	if &res.msg[0] == &r.buf[0] {
		t.Fatal("admitted packet returned in the reader's own buffer")
	}
	if a.Refused() != 0 {
		t.Fatalf("refused = %d; want 0", a.Refused())
	}
	expectNoReply(t, cli)
}

func TestAdmissionReaderRefusesInPlace(t *testing.T) {
	srv, cli := udpPair(t)
	a := NewAdmission(10)
	a.inFlight.Store(maxInFlight)
	r := a.decorate(nil)

	ch := readAsync(r, srv, 5*time.Second)
	if _, err := cli.Write(query(t, 7)); err != nil {
		t.Fatal(err)
	}
	reply := expectReply(t, cli)
	if reply.Id != 7 || reply.Rcode != dns.RcodeRefused || len(reply.Question) != 1 {
		t.Fatalf("reply = %v; want REFUSED for ID 7 with its question", reply)
	}
	select {
	case res := <-ch:
		t.Fatalf("ReadUDP returned a refused query: %v", res)
	default:
	}
	if a.Refused() != 1 {
		t.Fatalf("refused = %d; want 1", a.Refused())
	}

	// The loop goes on and hands the next admitted query to miekg/dns.
	a.inFlight.Store(0)
	q := query(t, 8)
	if _, err := cli.Write(q); err != nil {
		t.Fatal(err)
	}
	res := waitRead(t, ch)
	if res.err != nil || !bytes.Equal(res.msg, q) {
		t.Fatalf("ReadUDP = % x, %v; want the second query", res.msg, res.err)
	}
}

func TestAdmissionReaderDropsResponses(t *testing.T) {
	srv, cli := udpPair(t)
	a := NewAdmission(10)
	a.inFlight.Store(maxInFlight) // a QR=1 packet must not get REFUSED either
	r := a.decorate(nil)

	ch := readAsync(r, srv, 5*time.Second)
	resp := query(t, 9)
	resp[2] |= 0x80
	if _, err := cli.Write(resp); err != nil {
		t.Fatal(err)
	}
	expectNoReply(t, cli)
	if a.Refused() != 0 {
		t.Fatalf("refused = %d after a QR=1 packet; want 0", a.Refused())
	}

	a.inFlight.Store(0)
	q := query(t, 10)
	if _, err := cli.Write(q); err != nil {
		t.Fatal(err)
	}
	if res := waitRead(t, ch); !bytes.Equal(res.msg, q) {
		t.Fatalf("ReadUDP = % x, %v; want the query after the dropped response", res.msg, res.err)
	}
}

func TestAdmissionReaderHandsShortPacketsToMiekg(t *testing.T) {
	srv, cli := udpPair(t)
	a := NewAdmission(10)
	a.inFlight.Store(maxInFlight)
	r := a.decorate(nil)

	ch := readAsync(r, srv, 5*time.Second)
	short := []byte{1, 2, 3, 4, 5}
	if _, err := cli.Write(short); err != nil {
		t.Fatal(err)
	}
	if res := waitRead(t, ch); res.err != nil || !bytes.Equal(res.msg, short) {
		t.Fatalf("ReadUDP = % x, %v; want the short packet", res.msg, res.err)
	}
	if a.Refused() != 0 {
		t.Fatalf("refused = %d after a short packet; want 0", a.Refused())
	}
	expectNoReply(t, cli)
}

// A shutdown sets a past read deadline; the refusal loop must not
// overwrite it while packets keep arriving.
func TestAdmissionReaderStopsOnPastDeadlineUnderFlood(t *testing.T) {
	srv, cli := udpPair(t)
	a := NewAdmission(10)
	a.inFlight.Store(maxInFlight)
	r := a.decorate(nil)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		q := query(t, 11)
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = cli.Write(q)
			}
		}
	}()
	defer func() { close(stop); wg.Wait() }()

	ch := readAsync(r, srv, 30*time.Second)
	deadline := time.Now().Add(5 * time.Second)
	for a.Refused() < 100 {
		if time.Now().After(deadline) {
			t.Fatalf("only %d refused under the flood", a.Refused())
		}
		time.Sleep(time.Millisecond)
	}
	_ = srv.SetReadDeadline(time.Unix(1, 0))
	select {
	case res := <-ch:
		if res.err == nil {
			t.Fatal("ReadUDP returned a packet; want the deadline error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadUDP still running 2 s after a past deadline was set")
	}
}

func TestServerRefusesUDPAboveCapacityNotTCP(t *testing.T) {
	var h ServerHolder
	defer h.Shutdown()
	cfg := dnsCfg(freePort(t))
	const capacity = 100
	cfg.CapacityQPS = capacity
	start := time.Now() // before the bucket is created full
	if _, err := h.Start(boot(cfg, nil)); err != nil {
		t.Fatalf("start: %v", err)
	}
	h.mu.Lock()
	h.srv.wrapper.swap(dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		_ = w.WriteMsg(m)
	}))
	h.mu.Unlock()

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.Listen.Port))
	conn, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const sent, batch = 300, 20

	// Send in batches and wait for each batch's replies, so neither
	// socket buffer overflows; the elapsed time is in the bound below.
	var answered, refused int
	buf := make([]byte, 512)
	for i := 0; i < sent; i += batch {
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
	// The bucket starts full (C tokens) and earns C per second from Start
	// until the server has read the last query, which is before its reply
	// was read here.
	maxAdmitted := capacity + int(time.Since(start).Seconds()*capacity) + 1
	if maxAdmitted >= sent {
		t.Fatalf("the run took too long (up to %d admissible of %d sent; %d answered, %d refused); it does not test admission",
			maxAdmitted, sent, answered, refused)
	}
	if answered < capacity || answered > maxAdmitted || refused == 0 {
		t.Fatalf("UDP: %d answered, %d refused of %d at C=%d; want %d to %d answered and the rest refused",
			answered, refused, sent, capacity, capacity, maxAdmitted)
	}
	if got := h.OverloadRefused(); got < uint64(refused) {
		t.Fatalf("OverloadRefused = %d; want at least the %d REFUSED received", got, refused)
	}

	c := &dns.Client{Net: "tcp", Timeout: 2 * time.Second}
	for i := 0; i < 150; i++ {
		m := new(dns.Msg)
		m.SetQuestion("example.com.", dns.TypeA)
		r, _, err := c.Exchange(m, addr)
		if err != nil {
			t.Fatalf("TCP query %d: %v", i, err)
		}
		if r.Rcode != dns.RcodeSuccess {
			t.Fatalf("TCP query %d: %s; TCP is not admitted", i, dns.RcodeToString[r.Rcode])
		}
	}
}
