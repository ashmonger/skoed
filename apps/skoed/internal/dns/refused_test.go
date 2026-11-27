package dns

// TS-DnsOverloadProtection § 3.4 (REFUSED response format) and § 3.3
// (no allocation on the refusal path).
// FSIDs: FS-DnsOverloadRefusesExcess, FS-DnsOverloadMemoryBounded.

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/miekg/dns"
)

func packQuery(t *testing.T, m *dns.Msg) []byte {
	t.Helper()
	b, err := m.Pack()
	if err != nil {
		t.Fatalf("pack query: %v", err)
	}
	return b
}

// refuse runs refuseInPlace on a copy of pkt, checks the response is
// not longer than the query, and decodes it with miekg/dns.
func refuse(t *testing.T, pkt []byte) (*dns.Msg, []byte) {
	t.Helper()
	buf := append([]byte(nil), pkt...)
	n := refuseInPlace(buf)
	if n > len(pkt) || n < 12 {
		t.Fatalf("response length %d for a %d-byte query", n, len(pkt))
	}
	resp := new(dns.Msg)
	if err := resp.Unpack(buf[:n]); err != nil {
		t.Fatalf("unpack response: %v\n% x", err, buf[:n])
	}
	return resp, buf[:n]
}

func checkRefusedHeader(t *testing.T, q, r *dns.Msg) {
	t.Helper()
	if r.Id != q.Id {
		t.Errorf("ID = %d; want %d", r.Id, q.Id)
	}
	if !r.Response {
		t.Error("QR = 0; want 1")
	}
	if r.Opcode != q.Opcode {
		t.Errorf("opcode = %d; want %d", r.Opcode, q.Opcode)
	}
	if r.Authoritative || r.Truncated || r.AuthenticatedData || r.Zero {
		t.Errorf("AA/TC/AD/Z = %v/%v/%v/%v; want all 0", r.Authoritative, r.Truncated, r.AuthenticatedData, r.Zero)
	}
	if r.RecursionDesired != q.RecursionDesired || r.CheckingDisabled != q.CheckingDisabled {
		t.Errorf("RD/CD = %v/%v; want %v/%v", r.RecursionDesired, r.CheckingDisabled, q.RecursionDesired, q.CheckingDisabled)
	}
	if !r.RecursionAvailable {
		t.Error("RA = 0; want 1")
	}
	if r.Rcode != dns.RcodeRefused {
		t.Errorf("RCODE = %s; want REFUSED", dns.RcodeToString[r.Rcode])
	}
	if len(r.Answer) != 0 || len(r.Ns) != 0 {
		t.Errorf("answer/authority = %d/%d records; want none", len(r.Answer), len(r.Ns))
	}
}

func checkQuestionCopied(t *testing.T, q, r *dns.Msg) {
	t.Helper()
	if len(r.Question) != 1 || r.Question[0] != q.Question[0] {
		t.Fatalf("question = %v; want %v", r.Question, q.Question)
	}
}

func checkOPT(t *testing.T, r *dns.Msg, do bool) {
	t.Helper()
	if len(r.Extra) != 1 {
		t.Fatalf("additional section = %d records; want one OPT", len(r.Extra))
	}
	opt, ok := r.Extra[0].(*dns.OPT)
	if !ok {
		t.Fatalf("additional record is %T; want OPT", r.Extra[0])
	}
	if opt.Hdr.Name != "." || opt.UDPSize() != 1232 || opt.Version() != 0 || opt.ExtendedRcode() != 0 {
		t.Errorf("OPT name/size/version/extended RCODE = %q/%d/%d/%d; want ./1232/0/0",
			opt.Hdr.Name, opt.UDPSize(), opt.Version(), opt.ExtendedRcode())
	}
	if opt.Do() != do {
		t.Errorf("DO = %v; want %v", opt.Do(), do)
	}
	if len(opt.Option) != 0 {
		t.Errorf("OPT carries %d options; want none", len(opt.Option))
	}
}

func checkNoOPT(t *testing.T, r *dns.Msg) {
	t.Helper()
	if len(r.Extra) != 0 {
		t.Fatalf("additional section = %v; want empty", r.Extra)
	}
}

func baseQuery() *dns.Msg {
	q := new(dns.Msg)
	q.SetQuestion("tracker.example.com.", dns.TypeAAAA)
	q.Id = 0xbeef
	q.RecursionDesired = true
	q.CheckingDisabled = true
	q.AuthenticatedData = true
	q.Authoritative = true
	return q
}

func TestRefusedPlainQuery(t *testing.T) {
	q := baseQuery()
	r, _ := refuse(t, packQuery(t, q))
	checkRefusedHeader(t, q, r)
	checkQuestionCopied(t, q, r)
	checkNoOPT(t, r)
}

func TestRefusedKeepsOpcodeAndClearRD(t *testing.T) {
	q := baseQuery()
	q.Opcode = dns.OpcodeNotify
	q.RecursionDesired = false
	q.CheckingDisabled = false
	r, _ := refuse(t, packQuery(t, q))
	checkRefusedHeader(t, q, r)
}

func TestRefusedEchoesOPT(t *testing.T) {
	for _, do := range []bool{false, true} {
		q := baseQuery()
		q.SetEdns0(4096, do)
		opt := q.IsEdns0()
		opt.Option = append(opt.Option, &dns.EDNS0_NSID{Code: dns.EDNS0NSID})
		r, _ := refuse(t, packQuery(t, q))
		checkRefusedHeader(t, q, r)
		checkQuestionCopied(t, q, r)
		checkOPT(t, r, do)
	}
}

func TestRefusedEDNSVersion1AnswersVersion0(t *testing.T) {
	q := baseQuery()
	q.SetEdns0(1232, true)
	q.IsEdns0().SetVersion(1)
	r, _ := refuse(t, packQuery(t, q))
	checkRefusedHeader(t, q, r)
	checkQuestionCopied(t, q, r)
	checkOPT(t, r, true)
}

func TestRefusedTwoOPTRecordsHasNoOPT(t *testing.T) {
	q := baseQuery()
	q.SetEdns0(1232, true)
	pkt := packQuery(t, q)
	optRR := pkt[len(pkt)-11:]
	pkt = append(pkt, optRR...)
	binary.BigEndian.PutUint16(pkt[10:], 2)
	r, _ := refuse(t, pkt)
	checkRefusedHeader(t, q, r)
	checkQuestionCopied(t, q, r)
	checkNoOPT(t, r)
}

func TestRefusedUnwalkableAdditionalHasNoOPT(t *testing.T) {
	q := baseQuery()
	q.SetEdns0(1232, true)
	pkt := packQuery(t, q)
	pkt = pkt[:len(pkt)-3] // cut inside the OPT record
	r, _ := refuse(t, pkt)
	checkRefusedHeader(t, q, r)
	checkQuestionCopied(t, q, r)
	checkNoOPT(t, r)
}

func TestRefusedOPTIgnoredWithAnswerRecords(t *testing.T) {
	q := baseQuery()
	q.Answer = append(q.Answer, &dns.A{Hdr: dns.RR_Header{Name: "a.", Rrtype: dns.TypeA, Class: dns.ClassINET}, A: []byte{192, 0, 2, 1}})
	q.SetEdns0(1232, true)
	r, _ := refuse(t, packQuery(t, q))
	checkRefusedHeader(t, q, r)
	checkQuestionCopied(t, q, r)
	checkNoOPT(t, r)
}

func TestRefusedOPTAfterCompressedName(t *testing.T) {
	// A non-OPT additional record whose name is a compression pointer
	// is walked over, and the OPT after it is still found.
	q := baseQuery()
	q.Extra = append(q.Extra, &dns.A{Hdr: dns.RR_Header{Name: "tracker.example.com.", Rrtype: dns.TypeA, Class: dns.ClassINET}, A: []byte{192, 0, 2, 1}})
	q.SetEdns0(1232, false)
	q.Compress = true
	pkt := packQuery(t, q)
	r, _ := refuse(t, pkt)
	checkRefusedHeader(t, q, r)
	checkQuestionCopied(t, q, r)
	checkOPT(t, r, false)
}

func TestRefusedMalformedQuestion(t *testing.T) {
	q := baseQuery()
	q.SetEdns0(1232, true)
	valid := packQuery(t, q)

	truncated := valid[:12+5] // ends inside the first label
	shortTail := valid[:12+len("\x07tracker\x07example\x03com\x00")+2]

	compressed := append([]byte(nil), valid[:12]...)
	compressed = append(compressed, 0xc0, 0x0c, 0, 1, 0, 1)

	twoQuestions := append([]byte(nil), valid...)
	binary.BigEndian.PutUint16(twoQuestions[4:], 2)

	noQuestion := append([]byte(nil), valid[:12]...)
	binary.BigEndian.PutUint16(noQuestion[4:], 0)
	binary.BigEndian.PutUint16(noQuestion[10:], 0)

	for name, pkt := range map[string][]byte{
		"label past the end":     truncated,
		"type and class cut":     shortTail,
		"compression pointer":    compressed,
		"QDCOUNT 2":              twoQuestions,
		"header only, QDCOUNT 0": noQuestion,
	} {
		t.Run(name, func(t *testing.T) {
			buf := append([]byte(nil), pkt...)
			n := refuseInPlace(buf)
			if n != 12 {
				t.Fatalf("response length = %d; want a 12-byte header", n)
			}
			r := new(dns.Msg)
			if err := r.Unpack(buf[:n]); err != nil {
				t.Fatalf("unpack: %v", err)
			}
			checkRefusedHeader(t, q, r)
			if len(r.Question) != 0 || len(r.Extra) != 0 {
				t.Fatalf("question/additional = %v/%v; want none", r.Question, r.Extra)
			}
		})
	}
}

func TestRefusedQuestionCopiedByteForByte(t *testing.T) {
	q := baseQuery()
	q.Question[0].Name = "TrAcKeR.Example.COM."
	pkt := packQuery(t, q)
	_, resp := refuse(t, pkt)
	if !bytes.Equal(resp[12:], pkt[12:len(resp)]) {
		t.Fatalf("question bytes differ:\n% x\n% x", resp[12:], pkt[12:len(resp)])
	}
}

func TestRefusalPathAllocatesNothing(t *testing.T) {
	q := baseQuery()
	q.SetEdns0(4096, true)
	tmpl := packQuery(t, q)
	buf := make([]byte, 512)
	a := NewAdmission(100)
	for a.admit() {
	}
	allocs := testing.AllocsPerRun(1000, func() {
		copy(buf, tmpl)
		a.admit()
		refuseInPlace(buf[:len(tmpl)])
	})
	if allocs != 0 {
		t.Fatalf("refusal path allocates %.1f times per query; want 0", allocs)
	}
}
