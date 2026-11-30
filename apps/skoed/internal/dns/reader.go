package dns

import (
	"errors"
	"net"
	"time"

	"github.com/miekg/dns"
)

// admissionReader reads the plain-DNS UDP packets of one listener before
// miekg/dns starts a goroutine for them. It answers REFUSED in place to
// the queries Admission refuses and hands the others to miekg/dns
// (TS-DnsOverloadProtection § 3.1). One reader exists per listener and
// ReadUDP is only called from that listener's read loop.
type admissionReader struct {
	next dns.Reader
	adm  *Admission
	buf  [dns.MinMsgSize]byte
}

// decorate is the dns.DecorateReader of the UDP listeners.
func (a *Admission) decorate(next dns.Reader) dns.Reader {
	return &admissionReader{next: next, adm: a}
}

func (r *admissionReader) ReadTCP(conn net.Conn, timeout time.Duration) ([]byte, error) {
	return r.next.ReadTCP(conn, timeout)
}

// ReadPacketConn is only used for a listener that is not a *net.UDPConn,
// which skoed does not create; it reads without admission.
func (r *admissionReader) ReadPacketConn(conn net.PacketConn, timeout time.Duration) ([]byte, net.Addr, error) {
	pc, ok := r.next.(dns.PacketConnReader)
	if !ok {
		return nil, nil, errors.New("dns: reader does not support net.PacketConn")
	}
	return pc.ReadPacketConn(conn, timeout)
}

// ReadUDP sets the read deadline once, so a past deadline set by a
// shutdown is not overwritten while refused packets keep arriving, then
// loops until a packet is for miekg/dns or the read fails.
func (r *admissionReader) ReadUDP(conn *net.UDPConn, timeout time.Duration) ([]byte, *dns.SessionUDP, error) {
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	for {
		n, session, err := dns.ReadFromSessionUDP(conn, r.buf[:])
		if err != nil {
			return nil, nil, err
		}
		pkt := r.buf[:n]
		switch {
		case n < dnsHeaderLen:
			// miekg/dns rejects it, as without admission.
		case pkt[2]&0x80 != 0:
			continue // QR=1: never answered
		case !r.adm.admit():
			r.adm.refused.Add(1)
			_, _ = dns.WriteToSessionUDP(conn, pkt[:refuseInPlace(pkt)], session)
			continue
		}
		return append(make([]byte, 0, n), pkt...), session, nil
	}
}
