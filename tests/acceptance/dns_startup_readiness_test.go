// Acceptance tests for DNS startup readiness.
//
// Functional spec: specs/functional/dns-startup-readiness.feature
// Technical spec:  specs/technical/dns-startup-readiness.md
// (TS-DnsStartupReadiness, § 10 and § 11)
//
// FSIDs covered (one Go test per FSID):
//
//	FS-DnsStartupRefusesUntilReady              → TestDnsStartupRefusesUntilReady
//	FS-DnsStartupFilteredAfterKill              → TestDnsStartupFilteredAfterKill
//	FS-DnsStartupFilteredAfterRejoin            → TestDnsStartupFilteredAfterRejoin
//	FS-DnsStartupAllRulesApplyFromFirstAnswer   → TestDnsStartupAllRulesApplyFromFirstAnswer
//	FS-DnsStartupMissingListDoesNotBlockForever → TestDnsStartupMissingListDoesNotBlockForever
//	FS-DnsStartupWholeClusterRestart            → TestDnsStartupWholeClusterRestart
//	FS-DnsStartupStateVisible                   → TestDnsStartupStateVisible
//
// Background, as the harness sets it up (rdStartCluster and the rd*
// methods):
//   - a 3-node cluster from the cluster harness, with SKOED_TEST_MODE=1 so
//     that the followers copy a URL list within a second (bcdEnv);
//   - forwarding mode to an in-process fake upstream that answers every A
//     query with rdSafeIP (203.0.113.20) and records the names it gets.
//     Forwarding mode also means the trusted subnets do not apply. A name
//     that no rule covers, "tracker.example.com" included, is therefore
//     answered NOERROR: that is how an unfiltered answer shows;
//   - "ads", a URL blocklist with block policy NXDOMAIN served by a local
//     list server, holding "tracker.example.com" and 999 other names, and
//     copied by every node;
//   - the allowlist entry "safe.tracker.example.com" and the local DNS
//     entry "nas.home.arpa" → 192.168.1.10.
//
// Query stream (TS § 11.1): an A query every 50 ms over UDP, sent with the
// load client shared with tools/dnsload (skoed/dnsload/loadgen), with a
// 1-second timeout for "no response". rdCheckSequence checks the outcomes
// from the reference time of each scenario.
//
// FS-DnsStartupFilteredAfterRejoin runs in CI with 100,000 domains in
// "ads" and no CPU or memory limit (decision OQ-10 A). On the bench (2
// cores and 2 GB per node, as T8), run it with
// SKOED_READINESS_REJOIN_DOMAINS=2800000.
//
// FS-DnsStartupWholeClusterRestart runs twice (decision OQ-11 A): the three
// processes killed and started together, and the three killed with only
// one started, so that no leader can be elected. "No node can reach the
// internet" is the list server answering 503; the fake upstream stays
// reachable, so that an unfiltered answer shows as NOERROR.

package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
	"skoed/dnsload/loadgen"
)

const (
	rdTracker = "tracker.example.com"
	rdSafe    = "safe.tracker.example.com"
	rdSafeIP  = "203.0.113.20"
	rdNAS     = "nas.home.arpa"
	rdNASIP   = "192.168.1.10"

	// rdQueryRate is one query every 50 ms, per name.
	rdQueryRate = 20
	// rdQueryTimeout is the time after which a query of the stream has
	// no response (TS § 11.1).
	rdQueryTimeout = time.Second
	// rdReadyBound is the 30-second bound of the feature.
	rdReadyBound = 30 * time.Second
	// rdMissingListBound is the 60-second wait for a list plus the
	// 30-second bound (FS-DnsStartupMissingListDoesNotBlockForever).
	rdMissingListBound = 90 * time.Second
	// rdStateReadAt is when FS-DnsStartupStateVisible reads the status.
	rdStateReadAt = 10 * time.Second
	// rdStateReadyWithin is the bound on the change to "ready" once the
	// node answers NXDOMAIN (FS-DnsStartupStateVisible).
	rdStateReadyWithin = 5 * time.Second
	// rdStartingLine is logged when the plain listeners are bound (TS
	// § 5.1). Once it is logged, every query gets a response (TS § 4.2,
	// decision OQ-3 B); a query sent before it may get none.
	rdStartingLine = "dns: starting"
	// rdAfterNXDOMAIN is how long the stream keeps running once the node
	// answers NXDOMAIN, to check that only NXDOMAIN follows.
	rdAfterNXDOMAIN = 3 * time.Second
	// rdBackgroundDomains is the size of "ads" in the Background.
	rdBackgroundDomains = 1000
	// rdRejoinDomainsCI is the size of "ads" in the rejoin test in CI
	// (decision OQ-10 A).
	rdRejoinDomainsCI = 100_000
	// rdCustomRuleWrites is the number of Raft entries written before the
	// entries a snapshot must not hold (TS § 11.2). It passes the
	// SnapshotThreshold of 64.
	rdCustomRuleWrites = 100
)

// ---------------------------------------------------------------------------
// Background
// ---------------------------------------------------------------------------

// rdUpstream is the fake upstream resolver of the Background. It answers
// every A query with rdSafeIP and counts the names it receives.
type rdUpstream struct {
	addr  string
	mu    sync.Mutex
	names map[string]int
}

func startRdUpstream(t *testing.T) *rdUpstream {
	t.Helper()
	u := &rdUpstream{names: map[string]int{}}
	answer := fakeUpstreamReturnsA(rdSafeIP)
	u.addr = startFakeUpstream(t, func(w dns.ResponseWriter, r *dns.Msg) {
		if len(r.Question) > 0 {
			u.mu.Lock()
			u.names[strings.TrimSuffix(strings.ToLower(r.Question[0].Name), ".")]++
			u.mu.Unlock()
		}
		answer(w, r)
	})
	return u
}

// count returns the number of queries for name the upstream received.
func (u *rdUpstream) count(name string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.names[name]
}

// rdCluster is the cluster of the Background.
type rdCluster struct {
	*Cluster
	upstream *rdUpstream
	// ads serves the content of the "ads" list.
	ads *ListServer
}

// rdStartCluster starts the 3-node cluster of the Background in
// forwarding mode to the fake upstream, and the list server of "ads" with
// adsDomains names, the last one "tracker.example.com". It creates no
// list, no allowlist entry and no local DNS entry: rdBackground does, and
// the tests that need them after a Raft snapshot create them later.
func rdStartCluster(t *testing.T, adsDomains int) *rdCluster {
	t.Helper()
	u := startRdUpstream(t)
	ls := startListServer(t, append(genDomains(adsDomains-1, "rd"), rdTracker))
	c := startClusterWithEnv(t, 3, bcdEnv)
	resp := c.Leader(t).apiDo(t, "PATCH", "/api/v1/settings", mustJSON(t, map[string]any{
		"dns": map[string]any{
			"mode":               "forwarding",
			"upstream_resolvers": []string{u.addr},
		},
	}))
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()
	c.WaitConverged(t)
	return &rdCluster{Cluster: c, upstream: u, ads: ls}
}

// rdBackground starts the cluster of the Background with every rule in
// place on every node.
func rdBackground(t *testing.T, adsDomains int) *rdCluster {
	t.Helper()
	b := rdStartCluster(t, adsDomains)
	b.createURLList(t, "ads", b.ads.URL)
	b.addAllowlist(t)
	b.addLocalDNS(t)
	b.WaitConverged(t)
	b.checkRules(t, b.nodes...)
	return b
}

// createURLList creates the URL blocklist id with block policy NXDOMAIN
// and waits until every running node holds the leader's copy.
func (b *rdCluster) createURLList(t *testing.T, id, url string) {
	t.Helper()
	resp := b.Leader(t).apiDo(t, "POST", "/api/v1/blocklists", mustJSON(t, map[string]any{
		"id":           id,
		"name":         id,
		"enabled":      true,
		"block_policy": "nxdomain",
		"source":       map[string]any{"type": "url", "url": url, "format": "domainlist"},
	}))
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create URL blocklist %q: status %d: %s", id, resp.StatusCode, body)
	}
	bcdWaitAllCurrent(t, b.Cluster, id, 60*time.Second)
}

// addAllowlist adds "safe.tracker.example.com" to the global allowlist.
func (b *rdCluster) addAllowlist(t *testing.T) {
	t.Helper()
	resp := b.Leader(t).apiDo(t, "POST", "/api/v1/allowlist", mustJSON(t, map[string]string{"domain": rdSafe}))
	assertStatus(t, resp, http.StatusCreated)
	resp.Body.Close()
}

// addLocalDNS adds the local DNS entry "nas.home.arpa" → 192.168.1.10.
func (b *rdCluster) addLocalDNS(t *testing.T) {
	t.Helper()
	resp := b.Leader(t).apiDo(t, "POST", "/api/v1/local-dns", mustJSON(t, map[string]any{
		"hostname": rdNAS,
		"type":     "A",
		"value":    rdNASIP,
		"ttl":      300,
	}))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("create local DNS entry %s: status %d: %s", rdNAS, resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
}

// checkRules waits until each of nodes blocks "tracker.example.com",
// answers "safe.tracker.example.com" through the upstream and answers
// "nas.home.arpa" from its local DNS entry.
func (b *rdCluster) checkRules(t *testing.T, nodes ...*ClusterNode) {
	t.Helper()
	for _, n := range nodes {
		waitFor(t, 30*time.Second, func() bool {
			return rdRcode(n.DNSAddr, rdTracker) == dns.RcodeNameError &&
				rdHasA(n.DNSAddr, rdSafe, rdSafeIP) && rdHasA(n.DNSAddr, rdNAS, rdNASIP)
		}, "node %s does not block %s, answer %s with %s and %s with %s",
			n.NodeID, rdTracker, rdSafe, rdSafeIP, rdNAS, rdNASIP)
	}
}

// rdQuery sends one A query for name to addr. It returns nil on no
// response.
func rdQuery(addr, name string) *dns.Msg {
	c := &dns.Client{Net: "udp", Timeout: 500 * time.Millisecond}
	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), dns.TypeA)
	r, _, err := c.Exchange(m, addr)
	if err != nil {
		return nil
	}
	return r
}

// rdRcode returns the RCODE of an A query for name, or -1 on no response.
func rdRcode(addr, name string) int {
	if r := rdQuery(addr, name); r != nil {
		return r.Rcode
	}
	return -1
}

// rdHasA reports whether an A query for name gets NOERROR with an A
// record ip.
func rdHasA(addr, name, ip string) bool {
	r := rdQuery(addr, name)
	if r == nil || r.Rcode != dns.RcodeSuccess {
		return false
	}
	for _, rr := range r.Answer {
		if a, ok := rr.(*dns.A); ok && a.A.String() == ip {
			return true
		}
	}
	return false
}

// rdWaitRcode polls addr every 100 ms until an A query for name gets the
// given RCODE or the deadline passes, and returns when it got it (zero
// when it did not). It never fails the test.
func rdWaitRcode(addr, name string, rcode int, deadline time.Time) time.Time {
	for time.Now().Before(deadline) {
		if rdRcode(addr, name) == rcode {
			return time.Now()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return time.Time{}
}

// rdWaitAnswered polls addr every 100 ms until an A query for name gets a
// response other than REFUSED or the deadline passes. It never fails the
// test.
func rdWaitAnswered(addr, name string, deadline time.Time) {
	for time.Now().Before(deadline) {
		if r := rdQuery(addr, name); r != nil && r.Rcode != dns.RcodeRefused {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ---------------------------------------------------------------------------
// Query stream (TS § 11.1)
// ---------------------------------------------------------------------------

// rdOutcome is what happened to one query of a stream.
type rdOutcome struct {
	Name     string
	Sent     time.Time
	Response bool // false: no response within rdQueryTimeout, or the send failed
	Rcode    int
	Addrs    []net.IP
}

// label is the outcome as the checks name it: an RCODE or "no response".
func (o rdOutcome) label() string {
	if !o.Response {
		return "no response"
	}
	return dns.RcodeToString[o.Rcode]
}

// hasA reports whether the response holds an A record ip.
func (o rdOutcome) hasA(ip string) bool {
	for _, a := range o.Addrs {
		if a.String() == ip {
			return true
		}
	}
	return false
}

// rdStream sends an A query for each of its names every 50 ms to one
// server until stop is called.
type rdStream struct {
	names  []string
	start  time.Time
	cancel context.CancelFunc
	done   chan struct{}
	res    *loadgen.Result
	err    error
}

// rdStartStream starts a stream of A queries to server: the names in turn,
// each one every 50 ms.
func rdStartStream(t *testing.T, server string, names ...string) *rdStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := &rdStream{names: names, start: time.Now(), cancel: cancel, done: make(chan struct{})}
	source := loadgen.SourceFunc(func(n int64) (string, loadgen.Kind) {
		return names[n%int64(len(names))], loadgen.KindCached
	})
	go func() {
		defer close(s.done)
		s.res, s.err = loadgen.Run(ctx, loadgen.Config{
			Server: server,
			// Longer than any test: stop ends the stream.
			Phases:  []loadgen.Phase{{Rate: float64(rdQueryRate * len(names)), Duration: 15 * time.Minute}},
			Timeout: rdQueryTimeout,
			Source:  source,
			Start:   s.start,
			Records: true,
		}, nil)
	}()
	t.Cleanup(func() {
		cancel()
		<-s.done
	})
	return s
}

// stop ends the stream and returns the outcome of every query sent, in
// send order. It waits for the queries in flight to get theirs.
func (s *rdStream) stop(t *testing.T) []rdOutcome {
	t.Helper()
	s.cancel()
	<-s.done
	if s.err != nil {
		t.Fatalf("query stream: %v", s.err)
	}
	out := make([]rdOutcome, 0, len(s.res.Queries))
	for _, q := range s.res.Queries {
		o := rdOutcome{Name: s.names[q.N%int64(len(s.names))], Sent: s.start.Add(q.Sent)}
		if q.Outcome != loadgen.OutcomeLost && q.Outcome != loadgen.OutcomeSendError {
			o.Response, o.Rcode, o.Addrs = true, q.Rcode, q.Addrs
		}
		out = append(out, o)
	}
	return out
}

// rdSince returns the outcomes of the queries for name sent at or after
// from. An empty name keeps every name.
func rdSince(outs []rdOutcome, name string, from time.Time) []rdOutcome {
	var r []rdOutcome
	for _, o := range outs {
		if !o.Sent.Before(from) && (name == "" || o.Name == name) {
			r = append(r, o)
		}
	}
	return r
}

// rdSeconds formats d as seconds with two decimals.
func rdSeconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 2, 64) + " s"
}

// rdLogTimeline logs the outcomes of outs as runs of the same outcome,
// with send times relative to the start of the process.
func rdLogTimeline(t *testing.T, node string, outs []rdOutcome, start time.Time) {
	t.Helper()
	var b strings.Builder
	for i := 0; i < len(outs); {
		j := i
		for j+1 < len(outs) && outs[j+1].Name == outs[i].Name && outs[j+1].label() == outs[i].label() {
			j++
		}
		fmt.Fprintf(&b, "  %9s to %9s  %-26s %-12s x%d\n",
			rdSeconds(outs[i].Sent.Sub(start)), rdSeconds(outs[j].Sent.Sub(start)),
			outs[i].Name, outs[i].label(), j-i+1)
		i = j + 1
	}
	t.Logf("node %s, queries by send time from the start of the process:\n%s", node, b.String())
}

// rdSequence is what rdCheckSequence checks.
type rdSequence struct {
	node string
	// from is the reference time of the scenario (exit, kill or start);
	// queries sent before it are not checked.
	from time.Time
	// start is the start of the process, for the messages.
	start time.Time
	// noResponseUntil is the latest send time of a query that may get no
	// response before the first NXDOMAIN; zero allows no response at any
	// time before it.
	noResponseUntil time.Time
	// nxBase and nxBaseName give the time and name of the moment the first
	// NXDOMAIN must come within rdReadyBound of.
	nxBase     time.Time
	nxBaseName string
}

// rdCheckSequence checks the outcomes of the queries sent from s.from
// (TS § 11.1): zero or more queries with no response or REFUSED, then only
// NXDOMAIN; no NOERROR at all; the first NXDOMAIN within rdReadyBound of
// s.nxBase. It reports the first violation of each kind with t.Errorf and
// returns the send time of the first NXDOMAIN (zero if none).
func rdCheckSequence(t *testing.T, outs []rdOutcome, s rdSequence) time.Time {
	t.Helper()
	at := func(o rdOutcome) string {
		return fmt.Sprintf("query sent %s after the start of the process (%s after the reference time)",
			rdSeconds(o.Sent.Sub(s.start)), rdSeconds(o.Sent.Sub(s.from)))
	}
	var firstNX time.Time
	var noerror, beforeNX, afterNX bool
	for _, o := range rdSince(outs, "", s.from) {
		if o.Response && o.Rcode == dns.RcodeSuccess {
			if !noerror {
				t.Errorf("node %s: %s for %s received NOERROR %v; want no NOERROR", s.node, at(o), o.Name, o.Addrs)
				noerror = true
			}
			continue
		}
		if !firstNX.IsZero() {
			if (!o.Response || o.Rcode != dns.RcodeNameError) && !afterNX {
				t.Errorf("node %s: %s for %s received %s after a first NXDOMAIN at %s; want only NXDOMAIN after it",
					s.node, at(o), o.Name, o.label(), rdSeconds(firstNX.Sub(s.start)))
				afterNX = true
			}
			continue
		}
		switch {
		case o.Response && o.Rcode == dns.RcodeNameError:
			firstNX = o.Sent
		case o.Response && o.Rcode == dns.RcodeRefused:
		case !o.Response && (s.noResponseUntil.IsZero() || !o.Sent.After(s.noResponseUntil)):
		default:
			if !beforeNX {
				what := "the process was running"
				if s.noResponseUntil.IsZero() {
					what = "only no response or REFUSED may come before NXDOMAIN"
				}
				t.Errorf("node %s: %s for %s received %s before any NXDOMAIN; want REFUSED (%s)",
					s.node, at(o), o.Name, o.label(), what)
				beforeNX = true
			}
		}
	}
	switch {
	case firstNX.IsZero():
		t.Errorf("node %s: no query received NXDOMAIN; want NXDOMAIN within %s of %s", s.node, rdReadyBound, s.nxBaseName)
	case firstNX.Sub(s.nxBase) > rdReadyBound:
		t.Errorf("node %s: first NXDOMAIN for a query sent %s after %s; want within %s",
			s.node, rdSeconds(firstNX.Sub(s.nxBase)), s.nxBaseName, rdReadyBound)
	}
	return firstNX
}

// rdFirstAnswer returns the first outcome for name, sent at or after
// from, that is a response other than REFUSED.
func rdFirstAnswer(outs []rdOutcome, name string, from time.Time) (rdOutcome, bool) {
	for _, o := range rdSince(outs, name, from) {
		if o.Response && o.Rcode != dns.RcodeRefused {
			return o, true
		}
	}
	return rdOutcome{}, false
}

// ---------------------------------------------------------------------------
// Process output and Raft snapshots
// ---------------------------------------------------------------------------

// rdOutputWatch polls the output of a node's current process for a text
// and records when it first appears. The output keeps only the last 40
// lines, so it is polled every 20 ms.
type rdOutputWatch struct {
	mu   sync.Mutex
	seen time.Time
	stop chan struct{}
	done chan struct{}
}

// rdWatchOutput starts watching the output of n's current process (the
// one startProcess last started) for text.
func rdWatchOutput(t *testing.T, n *ClusterNode, text string) *rdOutputWatch {
	t.Helper()
	w := &rdOutputWatch{stop: make(chan struct{}), done: make(chan struct{})}
	out := n.Node.output
	go func() {
		defer close(w.done)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			if strings.Contains(out.String(), text) {
				w.mu.Lock()
				w.seen = time.Now()
				w.mu.Unlock()
				return
			}
			select {
			case <-w.stop:
				return
			case <-tick.C:
			}
		}
	}()
	t.Cleanup(func() { w.end() })
	return w
}

// end stops the watch and returns when the text was first seen (zero if
// never).
func (w *rdOutputWatch) end() time.Time {
	select {
	case <-w.stop:
	default:
		close(w.stop)
	}
	<-w.done
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seen
}

// rdCheckStartingLine fails the test unless n logged rdStartingLine;
// seen is when the line was first seen (zero if never). It is called
// after rdCheckSequence, so that the checks on the answers come first:
// without the line, rdCheckSequence allows no response at any time before
// the first NXDOMAIN.
func rdCheckStartingLine(t *testing.T, n *ClusterNode, seen, start time.Time) {
	t.Helper()
	if seen.IsZero() {
		t.Errorf("node %s did not log %q; the queries sent after its plain listeners were bound cannot be told apart", n.NodeID, rdStartingLine)
		return
	}
	t.Logf("node %s logged %q %s after the start of the process", n.NodeID, rdStartingLine, rdSeconds(seen.Sub(start)))
}

// rdSnapshotIndexOnDisk returns the highest index of the complete Raft
// snapshots in n's data directory, from their meta.json files (0 when
// there is none). hashicorp/raft keeps them under
// raft/snapshots/snapshots/<name>/; raft/snapshots/<name>/ is read too.
func rdSnapshotIndexOnDisk(t *testing.T, n *ClusterNode) int {
	t.Helper()
	var metas []string
	for _, pattern := range []string{
		filepath.Join(n.DataDir, "raft", "snapshots", "*", "meta.json"),
		filepath.Join(n.DataDir, "raft", "snapshots", "snapshots", "*", "meta.json"),
	} {
		m, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatalf("list Raft snapshots of %s: %v", n.NodeID, err)
		}
		metas = append(metas, m...)
	}
	highest := 0
	for _, m := range metas {
		if strings.HasSuffix(filepath.Dir(m), ".tmp") {
			continue
		}
		data, err := os.ReadFile(m)
		if err != nil {
			t.Fatalf("read %s: %v", m, err)
		}
		var meta struct {
			Index int `json:"Index"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			t.Fatalf("decode %s: %v", m, err)
		}
		highest = max(highest, meta.Index)
	}
	return highest
}

// rdWaitSnapshot waits until n reports a Raft snapshot index above 0.
func rdWaitSnapshot(t *testing.T, n *ClusterNode) {
	t.Helper()
	waitFor(t, snapshotWait, func() bool {
		idx, ok := raftIndexes(t, n)
		return ok && idx.Snapshot > 0
	}, "node %s has taken no Raft snapshot", n.NodeID)
}

// rdLastIndex returns the last Raft log index n reports.
func rdLastIndex(t *testing.T, n *ClusterNode) int {
	t.Helper()
	idx, ok := raftIndexes(t, n)
	if !ok {
		t.Fatalf("node %s: raft indexes missing from GET /api/v1/cluster/status", n.NodeID)
	}
	return idx.Last
}

// rdCheckSnapshotBefore fails the test unless snapshot, the snapshot index
// of n read from where, is above 0 and at or below mark, the last index of
// n before the entries a restored snapshot must not hold: the outcome then
// does not depend on when Raft took its snapshots (TS § 11.2).
func rdCheckSnapshotBefore(t *testing.T, n *ClusterNode, snapshot, mark int, where string) {
	t.Helper()
	if snapshot <= 0 || snapshot > mark {
		t.Fatalf("node %s: snapshot index %d (%s), want above 0 and at or below %d, the last index before the entries the test adds after the snapshot; the run does not test the scenario",
			n.NodeID, snapshot, where, mark)
	}
	t.Logf("node %s: snapshot index %d (%s), last index before the entries %d", n.NodeID, snapshot, where, mark)
}

// rdCheckSnapshotFromAPI reads the snapshot index of n through the API and
// checks it with rdCheckSnapshotBefore.
func rdCheckSnapshotFromAPI(t *testing.T, n *ClusterNode, mark int) {
	t.Helper()
	idx, ok := raftIndexes(t, n)
	if !ok {
		t.Fatalf("node %s: raft indexes missing from GET /api/v1/cluster/status", n.NodeID)
	}
	rdCheckSnapshotBefore(t, n, idx.Snapshot, mark, "GET /api/v1/cluster/status")
}

// rulesAfterSnapshot adds the rules of the Background ("ads", the
// allowlist entry and the local DNS entry) after each of nodes has taken
// a Raft snapshot (TS § 11.2): rdCustomRuleWrites custom-rule writes, a
// wait for a snapshot index above 0 on each of nodes, then the rules.
// Once every node applies them, it checks through the API that each
// snapshot index is still at or below the last index read before the
// rules, and returns that index for each of nodes.
func (b *rdCluster) rulesAfterSnapshot(t *testing.T, nodes ...*ClusterNode) map[*ClusterNode]int {
	t.Helper()
	commitCustomRuleWrites(t, b.Leader(t), rdCustomRuleWrites, "readiness")
	b.WaitConverged(t)
	for _, n := range nodes {
		rdWaitSnapshot(t, n)
	}
	marks := map[*ClusterNode]int{}
	for _, n := range nodes {
		marks[n] = rdLastIndex(t, n)
	}
	b.createURLList(t, "ads", b.ads.URL)
	b.addAllowlist(t)
	b.addLocalDNS(t)
	b.WaitConverged(t)
	b.checkRules(t, b.nodes...)
	for _, n := range nodes {
		rdCheckSnapshotFromAPI(t, n, marks[n])
	}
	return marks
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

// rdRestartFollower is the body of FS-DnsStartupRefusesUntilReady and
// FS-DnsStartupFilteredAfterKill: a stream to a follower, the follower
// stopped (or killed, when kill is set) and started again, then the
// sequence of § 11.1 checked from the exit (or the kill).
//
// The rules of the Background are added after the follower has taken a
// Raft snapshot, as in FS-DnsStartupAllRulesApplyFromFirstAnswer, so a
// snapshot restored at start lacks "ads": this is the restart after a
// kill of Findings 2 in demos/perf-5node-lxc/REPORT.md. Without it, the
// follower's store holds every rule at start and the run does not
// exercise the case the feature fixes.
func rdRestartFollower(t *testing.T, kill bool) {
	b := rdStartCluster(t, rdBackgroundDomains)
	f := b.Followers(t)[0]
	i := bcdIndex(t, b.Cluster, f)
	mark := b.rulesAfterSnapshot(t, f)[f]

	s := rdStartStream(t, f.DNSAddr, rdTracker)
	time.Sleep(time.Second)
	var from time.Time
	if kill {
		b.KillNode(t, i)
		from = time.Now()
	} else {
		from = b.StopNode(t, i)
	}
	rdCheckSnapshotBefore(t, f, rdSnapshotIndexOnDisk(t, f), mark, "raft snapshots meta.json")
	start := time.Now()
	b.startProcess(t, f)
	startingLine := rdWatchOutput(t, f, rdStartingLine)

	if nx := rdWaitRcode(f.DNSAddr, rdTracker, dns.RcodeNameError, start.Add(rdReadyBound)); !nx.IsZero() {
		time.Sleep(rdAfterNXDOMAIN)
	}
	outs := s.stop(t)
	checkStillRunning(t, f)
	bound := startingLine.end()
	rdLogTimeline(t, f.NodeID, rdSince(outs, "", from), start)
	ref := "exit"
	if kill {
		ref = "kill"
	}
	t.Logf("reference time (%s): %s before the start of the process", ref, rdSeconds(start.Sub(from)))
	rdCheckSequence(t, outs, rdSequence{
		node:            f.NodeID,
		from:            from,
		start:           start,
		noResponseUntil: bound,
		nxBase:          start,
		nxBaseName:      "the start",
	})
	rdCheckStartingLine(t, f, bound, start)
}

// @fsid:FS-DnsStartupRefusesUntilReady
//
// The rules of the Background are added after the follower's Raft
// snapshot (rdRestartFollower). A query for "tracker.example.com" goes to
// the follower every 50 ms. The follower is stopped with SIGTERM and
// started again. From its exit, the
// outcomes are queries with no response (only for queries sent before the
// follower logs "dns: starting"), then REFUSED, then only NXDOMAIN; no
// NOERROR; the first NXDOMAIN within 30 s of the start.
func TestDnsStartupRefusesUntilReady(t *testing.T) {
	t.Parallel()
	rdRestartFollower(t, false)
}

// @fsid:FS-DnsStartupFilteredAfterKill
//
// As FS-DnsStartupRefusesUntilReady, with SIGKILL instead of SIGTERM; the
// harness plays the service manager and starts the process again. The
// outcomes are checked from the kill.
func TestDnsStartupFilteredAfterKill(t *testing.T) {
	t.Parallel()
	rdRestartFollower(t, true)
}

// rdRejoinDomains is the size of "ads" in the rejoin test:
// SKOED_READINESS_REJOIN_DOMAINS on the bench, rdRejoinDomainsCI otherwise.
func rdRejoinDomains(t *testing.T) int {
	t.Helper()
	v := os.Getenv("SKOED_READINESS_REJOIN_DOMAINS")
	if v == "" {
		return rdRejoinDomainsCI
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		t.Fatalf("SKOED_READINESS_REJOIN_DOMAINS=%q: want a positive number of domains", v)
	}
	return n
}

// @fsid:FS-DnsStartupFilteredAfterRejoin
//
// "ads" holds 100,000 domains in CI (2,800,000 on the bench). A query for
// "tracker.example.com" goes to a follower every 50 ms; the follower is
// stopped, its data directory wiped, and it is started with a new join
// token (RejoinWiped). From the start of the process, the outcomes are no
// response or REFUSED, then only NXDOMAIN; no NOERROR; the first NXDOMAIN
// within 30 s of the join. The join is when the node logs "enrolled into
// cluster via"; if that line is not seen, the start of the process is
// used, which is earlier.
func TestDnsStartupFilteredAfterRejoin(t *testing.T) {
	t.Parallel()
	domains := rdRejoinDomains(t)
	t.Logf(`"ads" holds %d domains`, domains)
	b := rdBackground(t, domains)
	f := b.Followers(t)[0]
	i := bcdIndex(t, b.Cluster, f)

	s := rdStartStream(t, f.DNSAddr, rdTracker)
	start := b.RejoinWiped(t, i)
	joinWatch := rdWatchOutput(t, f, "enrolled into cluster via")

	if nx := rdWaitRcode(f.DNSAddr, rdTracker, dns.RcodeNameError, start.Add(2*rdReadyBound)); !nx.IsZero() {
		time.Sleep(rdAfterNXDOMAIN)
	}
	outs := s.stop(t)
	checkStillRunning(t, f)
	joined := joinWatch.end()
	base, baseName := joined, "the join"
	if joined.IsZero() {
		t.Logf("node %s: the join line was not seen in its output; the 30 s are counted from the start of the process", f.NodeID)
		base, baseName = start, "the start"
	} else {
		t.Logf("node %s: joined %s after the start of the process", f.NodeID, rdSeconds(joined.Sub(start)))
	}
	rdLogTimeline(t, f.NodeID, rdSince(outs, "", start), start)
	rdCheckSequence(t, outs, rdSequence{
		node:       f.NodeID,
		from:       start,
		start:      start,
		nxBase:     base,
		nxBaseName: baseName,
	})
}

// @fsid:FS-DnsStartupAllRulesApplyFromFirstAnswer
//
// The follower takes a Raft snapshot (after 100 custom-rule writes), then
// the allowlist entry and the local DNS entry are added, so that a
// snapshot restored at start lacks them. The snapshot index is checked
// above 0 and below the index of both entries before the stop (API) and
// after it (meta.json). Queries for "safe.tracker.example.com" and
// "nas.home.arpa" go to the follower every 50 ms each; it is stopped and
// started again. From its exit, the first response other than REFUSED for
// each name holds its address (203.0.113.20, 192.168.1.10), within 30 s of
// the start, and the upstream receives no query for "nas.home.arpa" after
// the stop.
func TestDnsStartupAllRulesApplyFromFirstAnswer(t *testing.T) {
	t.Parallel()
	b := rdStartCluster(t, rdBackgroundDomains)
	b.createURLList(t, "ads", b.ads.URL)
	f := b.Followers(t)[0]
	i := bcdIndex(t, b.Cluster, f)

	commitCustomRuleWrites(t, b.Leader(t), rdCustomRuleWrites, "readiness")
	b.WaitConverged(t)
	rdWaitSnapshot(t, f)
	mark := rdLastIndex(t, f)
	// Without the allowlist entry, "ads" blocks the name, so the entry
	// shows in the answer.
	waitFor(t, 30*time.Second, func() bool {
		return rdRcode(f.DNSAddr, rdSafe) == dns.RcodeNameError
	}, "node %s does not block %s before it is allowlisted", f.NodeID, rdSafe)

	b.addAllowlist(t)
	b.addLocalDNS(t)
	b.WaitConverged(t)
	b.checkRules(t, f)
	rdCheckSnapshotFromAPI(t, f, mark)

	s := rdStartStream(t, f.DNSAddr, rdSafe, rdNAS)
	time.Sleep(time.Second)
	// checkRules sent "nas.home.arpa" before the stop; only the queries
	// after it count.
	nasBefore := b.upstream.count(rdNAS)
	from := b.StopNode(t, i)
	rdCheckSnapshotBefore(t, f, rdSnapshotIndexOnDisk(t, f), mark, "raft snapshots meta.json")
	start := time.Now()
	b.startProcess(t, f)

	deadline := start.Add(rdReadyBound)
	rdWaitAnswered(f.DNSAddr, rdSafe, deadline)
	rdWaitAnswered(f.DNSAddr, rdNAS, deadline)
	time.Sleep(time.Second)
	outs := s.stop(t)
	checkStillRunning(t, f)
	rdLogTimeline(t, f.NodeID, rdSince(outs, "", from), start)

	for _, want := range []struct{ name, ip string }{{rdSafe, rdSafeIP}, {rdNAS, rdNASIP}} {
		o, ok := rdFirstAnswer(outs, want.name, from)
		switch {
		case !ok:
			t.Errorf("node %s: no query for %s received a response other than REFUSED after the restart", f.NodeID, want.name)
		case !o.hasA(want.ip):
			t.Errorf("node %s: the first response other than REFUSED for %s (query sent %s after the start) is %s with A records %v; want an A record %s",
				f.NodeID, want.name, rdSeconds(o.Sent.Sub(start)), o.label(), o.Addrs, want.ip)
		case o.Sent.Sub(start) > rdReadyBound:
			t.Errorf("node %s: the first response other than REFUSED for %s answers a query sent %s after the start; want within %s",
				f.NodeID, want.name, rdSeconds(o.Sent.Sub(start)), rdReadyBound)
		}
	}
	if n := b.upstream.count(rdNAS) - nasBefore; n > 0 {
		t.Errorf("the upstream resolver received %d queries for %s after the stop; want none", n, rdNAS)
	}
}

// rdMissingExtra sets up FS-DnsStartupMissingListDoesNotBlockForever and
// FS-DnsStartupStateVisible: the Background, plus a URL list "extra" that
// every node copies; then a follower is stopped, its copy of "extra"
// removed, the two other nodes stopped and both list servers made to
// answer 503. It returns the cluster and the follower, which is not
// running.
func rdMissingExtra(t *testing.T) (*rdCluster, *ClusterNode) {
	t.Helper()
	b := rdBackground(t, rdBackgroundDomains)
	extra := startListServer(t, []string{"extra-only.example.com"})
	b.createURLList(t, "extra", extra.URL)

	f := b.Followers(t)[0]
	b.StopNode(t, bcdIndex(t, b.Cluster, f))
	copyPath := filepath.Join(f.DataDir, "blocklists", "extra.list")
	if _, err := os.Stat(copyPath); err != nil {
		entries, _ := os.ReadDir(filepath.Dir(copyPath))
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("node %s: no copy of \"extra\" at %s (%v); files there: %v", f.NodeID, copyPath, err, names)
	}
	if err := os.Remove(copyPath); err != nil {
		t.Fatalf("remove %s: %v", copyPath, err)
	}
	for i, n := range b.nodes {
		if n != f {
			b.StopNode(t, i)
		}
	}
	extra.SetStatus(http.StatusServiceUnavailable)
	b.ads.SetStatus(http.StatusServiceUnavailable)
	return b, f
}

// @fsid:FS-DnsStartupMissingListDoesNotBlockForever
//
// A follower holds no copy of "extra", and neither the URL of "extra" nor
// any other node is reachable. The follower is started alone. Within 90 s
// of the start it answers queries, "tracker.example.com" gets NXDOMAIN,
// its "extra" shows content_status "missing", and its own entry in the
// cluster status shows dns_state "ready".
func TestDnsStartupMissingListDoesNotBlockForever(t *testing.T) {
	t.Parallel()
	b, f := rdMissingExtra(t)

	start := time.Now()
	b.startProcess(t, f)
	r := waitDNSAnswered(t, f.DNSAddr, rdTracker, rdMissingListBound)
	t.Logf("node %s answered %s %s after the start", f.NodeID, rdTracker, rdSeconds(time.Since(start)))
	if r.Rcode != dns.RcodeNameError {
		t.Errorf("node %s answered %s with %s; want NXDOMAIN", f.NodeID, rdTracker, dns.RcodeToString[r.Rcode])
	}

	f.Node.sessionToken = loginWithRetry(t, f.Node, defaultUsername, defaultPassword)
	if v, ok := getBlocklist(t, f, "extra"); !ok {
		t.Errorf("node %s does not list the blocklist \"extra\"", f.NodeID)
	} else if v.ContentStatus != "missing" {
		t.Errorf("node %s lists \"extra\" with content_status %q; want \"missing\"", f.NodeID, v.ContentStatus)
	}
	state, present, err := dnsStateOf(f)
	switch {
	case err != nil:
		t.Errorf("node %s: %v", f.NodeID, err)
	case !present:
		t.Errorf("node %s: its entry in the cluster status has no dns_state; want \"ready\"", f.NodeID)
	case state != "ready":
		t.Errorf("node %s: its entry in the cluster status has dns_state %q; want \"ready\"", f.NodeID, state)
	}
}

// @fsid:FS-DnsStartupWholeClusterRestart
//
// Two runs (decision OQ-11 A), each on its own cluster: "leader elected",
// the three nodes killed and started together; "no quorum", the three
// killed and one follower started alone. Before the kill, every node takes
// a Raft snapshot (after 100 custom-rule writes), then "ads", the
// allowlist entry and the local DNS entry are added, and the list server
// answers 503. Each snapshot index is checked above 0 and below those
// entries before the kill (API) and after it (meta.json). A query for
// "tracker.example.com" goes to each started node every 50 ms. On each,
// from the kill: no NOERROR, the sequence of § 11.1, and NXDOMAIN within
// 30 s of its start.
func TestDnsStartupWholeClusterRestart(t *testing.T) {
	t.Parallel()
	t.Run("leader elected", func(t *testing.T) {
		t.Parallel()
		rdWholeClusterRestart(t, true)
	})
	t.Run("no quorum", func(t *testing.T) {
		t.Parallel()
		rdWholeClusterRestart(t, false)
	})
}

func rdWholeClusterRestart(t *testing.T, startAll bool) {
	b := rdStartCluster(t, rdBackgroundDomains)
	marks := b.rulesAfterSnapshot(t, b.nodes...)
	b.ads.SetStatus(http.StatusServiceUnavailable)

	started := b.nodes
	if !startAll {
		started = b.Followers(t)[:1]
	}
	streams := map[*ClusterNode]*rdStream{}
	for _, n := range started {
		streams[n] = rdStartStream(t, n.DNSAddr, rdTracker)
	}
	time.Sleep(time.Second)
	killed := map[*ClusterNode]time.Time{}
	for i, n := range b.nodes {
		b.KillNode(t, i)
		killed[n] = time.Now()
	}
	for _, n := range b.nodes {
		rdCheckSnapshotBefore(t, n, rdSnapshotIndexOnDisk(t, n), marks[n], "raft snapshots meta.json")
	}
	starts := map[*ClusterNode]time.Time{}
	startingLines := map[*ClusterNode]*rdOutputWatch{}
	for _, n := range started {
		starts[n] = time.Now()
		b.startProcess(t, n)
		startingLines[n] = rdWatchOutput(t, n, rdStartingLine)
	}

	for _, n := range started {
		rdWaitRcode(n.DNSAddr, rdTracker, dns.RcodeNameError, starts[n].Add(rdReadyBound))
	}
	time.Sleep(rdAfterNXDOMAIN)
	for _, n := range started {
		outs := streams[n].stop(t)
		checkStillRunning(t, n)
		bound := startingLines[n].end()
		rdLogTimeline(t, n.NodeID, rdSince(outs, "", killed[n]), starts[n])
		rdCheckSequence(t, outs, rdSequence{
			node:            n.NodeID,
			from:            killed[n],
			start:           starts[n],
			noResponseUntil: bound,
			nxBase:          starts[n],
			nxBaseName:      "its start",
		})
		rdCheckStartingLine(t, n, bound, starts[n])
	}
}

// @fsid:FS-DnsStartupStateVisible
//
// The setup of FS-DnsStartupMissingListDoesNotBlockForever, with a query
// for "tracker.example.com" to the follower every 50 ms. 10 s after the
// start, the follower's own entry in its cluster status shows dns_state
// "starting", and the queries sent within 500 ms of that read get REFUSED.
// Once the follower answers NXDOMAIN, its entry shows "ready" within 5 s,
// and it has logged "dns: ready".
func TestDnsStartupStateVisible(t *testing.T) {
	t.Parallel()
	b, f := rdMissingExtra(t)

	s := rdStartStream(t, f.DNSAddr, rdTracker)
	start := time.Now()
	b.startProcess(t, f)
	readyLine := rdWatchOutput(t, f, "dns: ready")
	// The API is not bound yet right after the start: tryLogin returns ""
	// on a refused connection. The session of the previous process is gone.
	f.Node.sessionToken = ""
	for f.Node.sessionToken == "" && time.Until(start.Add(rdStateReadAt)) > 0 {
		if f.Node.sessionToken = tryLogin(f.Node, defaultUsername, defaultPassword); f.Node.sessionToken == "" {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if f.Node.sessionToken == "" {
		t.Fatalf("node %s: could not log in within %s of the start", f.NodeID, rdStateReadAt)
	}

	if d := time.Until(start.Add(rdStateReadAt)); d > 0 {
		time.Sleep(d)
	} else {
		t.Fatalf("node %s: login took until %s after the start, past the read at %s", f.NodeID, rdSeconds(-d+rdStateReadAt), rdStateReadAt)
	}
	readAt := time.Now()
	state, present, err := dnsStateOf(f)
	switch {
	case err != nil:
		t.Errorf("node %s, %s after the start: %v", f.NodeID, rdSeconds(readAt.Sub(start)), err)
	case !present:
		t.Errorf("node %s, %s after the start: its entry in the cluster status has no dns_state; want \"starting\"",
			f.NodeID, rdSeconds(readAt.Sub(start)))
	case state != "starting":
		t.Errorf("node %s, %s after the start: its entry in the cluster status has dns_state %q; want \"starting\"",
			f.NodeID, rdSeconds(readAt.Sub(start)), state)
	}

	nxAt := rdWaitRcode(f.DNSAddr, rdTracker, dns.RcodeNameError, start.Add(rdMissingListBound))
	if nxAt.IsZero() {
		t.Errorf("node %s did not answer %s with NXDOMAIN within %s of the start", f.NodeID, rdTracker, rdMissingListBound)
	} else {
		t.Logf("node %s answered %s with NXDOMAIN %s after the start", f.NodeID, rdTracker, rdSeconds(nxAt.Sub(start)))
		var last string
		ready := false
		for deadline := nxAt.Add(rdStateReadyWithin); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			state, present, err := dnsStateOf(f)
			switch {
			case err != nil:
				last = err.Error()
			case !present:
				last = "no dns_state"
			default:
				last = strconv.Quote(state)
			}
			if err == nil && present && state == "ready" {
				ready = true
				break
			}
		}
		if !ready {
			t.Errorf("node %s: %s after it answered NXDOMAIN, its entry in the cluster status has %s; want dns_state \"ready\"",
				f.NodeID, rdStateReadyWithin, last)
		}
	}

	outs := s.stop(t)
	checkStillRunning(t, f)
	rdLogTimeline(t, f.NodeID, rdSince(outs, "", start), start)
	var atRead []rdOutcome
	for _, o := range rdSince(outs, rdTracker, readAt.Add(-500*time.Millisecond)) {
		if o.Sent.After(readAt.Add(500 * time.Millisecond)) {
			break
		}
		atRead = append(atRead, o)
	}
	if len(atRead) == 0 {
		t.Errorf("node %s: no query of the stream was sent within 500 ms of the status read", f.NodeID)
	}
	for _, o := range atRead {
		if !o.Response || o.Rcode != dns.RcodeRefused {
			t.Errorf("node %s: the query sent %s after the start, at the time of the status read, received %s; want REFUSED",
				f.NodeID, rdSeconds(o.Sent.Sub(start)), o.label())
			break
		}
	}
	if readyLine.end().IsZero() {
		t.Errorf("node %s did not log \"dns: ready\"", f.NodeID)
	}
}
