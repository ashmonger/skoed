package dns

import "encoding/binary"

const (
	dnsHeaderLen = 12
	optRRLen     = 11 // root name, type, class, TTL, RDLENGTH 0
	typeOPT      = 41
	refusedUDP   = 1232 // UDP payload size advertised in the OPT of a REFUSED
)

// refuseInPlace turns the query in pkt (at least 12 bytes, QR = 0) into a
// REFUSED response in the same buffer and returns its length, which is
// never more than len(pkt). The format is TS-DnsOverloadProtection § 3.4:
// header flags from the query, the question when it can be parsed, and an
// OPT (version 0, DO copied, no options) when the query has exactly one.
func refuseInPlace(pkt []byte) int {
	qEnd := questionEnd(pkt)
	do, hasOPT := false, false
	if qEnd > 0 {
		do, hasOPT = singleOPT(pkt, qEnd)
	}

	// QR=1, opcode and RD copied, AA=TC=0; RA=1, Z=AD=0, CD copied, RCODE 5.
	pkt[2] = 0x80 | pkt[2]&0x79
	pkt[3] = 0x80 | pkt[3]&0x10 | 5
	clear(pkt[4:dnsHeaderLen])
	if qEnd == 0 {
		return dnsHeaderLen
	}
	binary.BigEndian.PutUint16(pkt[4:], 1)
	if !hasOPT {
		return qEnd
	}
	// The query's OPT is at least optRRLen bytes after the question, so
	// this fits.
	binary.BigEndian.PutUint16(pkt[10:], 1)
	opt := pkt[qEnd : qEnd+optRRLen]
	clear(opt)
	binary.BigEndian.PutUint16(opt[1:], typeOPT)
	binary.BigEndian.PutUint16(opt[3:], refusedUDP)
	if do {
		opt[7] = 0x80
	}
	return qEnd + optRRLen
}

// questionEnd returns the offset just after the single question of pkt,
// or 0 when QDCOUNT is not 1 or the name is not a sequence of
// uncompressed labels followed by type and class inside the packet.
func questionEnd(pkt []byte) int {
	if binary.BigEndian.Uint16(pkt[4:]) != 1 {
		return 0
	}
	off := dnsHeaderLen
	for {
		if off >= len(pkt) {
			return 0
		}
		l := int(pkt[off])
		if l == 0 {
			off++
			break
		}
		if l&0xC0 != 0 {
			return 0
		}
		off += 1 + l
	}
	if off+4 > len(pkt) {
		return 0
	}
	return off + 4
}

// singleOPT walks the additional section that starts at off and reports
// the DO bit of its OPT record when there is exactly one. It reports no
// OPT when ANCOUNT or NSCOUNT is not 0, when the section cannot be
// walked, or when it has more than one OPT.
func singleOPT(pkt []byte, off int) (do, ok bool) {
	if binary.BigEndian.Uint16(pkt[6:]) != 0 || binary.BigEndian.Uint16(pkt[8:]) != 0 {
		return false, false
	}
	found := 0
	for range binary.BigEndian.Uint16(pkt[10:]) {
		off = skipName(pkt, off)
		if off < 0 || off+10 > len(pkt) {
			return false, false
		}
		rrType := binary.BigEndian.Uint16(pkt[off:])
		ttlFlags := pkt[off+6] // high byte of the EDNS flags in an OPT
		rdEnd := off + 10 + int(binary.BigEndian.Uint16(pkt[off+8:]))
		if rdEnd > len(pkt) {
			return false, false
		}
		if rrType == typeOPT {
			found++
			do = ttlFlags&0x80 != 0
		}
		off = rdEnd
	}
	return do, found == 1
}

// skipName returns the offset after the name at off, which may end with
// a compression pointer, or -1 when it does not fit in pkt.
func skipName(pkt []byte, off int) int {
	for off < len(pkt) {
		l := int(pkt[off])
		switch {
		case l == 0:
			return off + 1
		case l&0xC0 == 0xC0:
			if off+2 > len(pkt) {
				return -1
			}
			return off + 2
		case l&0xC0 != 0:
			return -1
		}
		off += 1 + l
	}
	return -1
}
