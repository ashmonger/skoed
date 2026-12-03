package cluster

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/skoed/skoed/internal/bindwait"
	"github.com/skoed/skoed/internal/config"
	"github.com/skoed/skoed/internal/dhcp"
	"github.com/skoed/skoed/internal/dohresolvers"
	"github.com/hashicorp/raft"
)

// ApplyTimeout is the default deadline for a single Raft apply.
const ApplyTimeout = 5 * time.Second

// Cluster is the top-level orchestrator owning bbolt + Raft + members + tokens
// and exposing typed mutation methods to the rest of the program. All writes
// route through Raft so every node sees the same state.
type Cluster struct {
	node   *NodeYAML
	store  *Store
	raft   *raftNode
	logger raftLoggerFn

	// raftMu guards the c.raft pointer against ResetRaftForJoin for code
	// that runs in the background, such as selfMemberSyncLoop; read it
	// there with currentRaft.
	raftMu sync.RWMutex

	mu          sync.Mutex
	subscribers []func()

	// applyCounter increments after every committed FSM apply. Tests and the
	// shadow YAML writer use it to detect "something changed".
	applyCounter atomic.Uint64

	// raftLog is the writer of the Raft logs (nil hides them), kept so
	// ResetRaftForJoin starts the new Raft node with the same one.
	raftLog io.Writer

	// M5.3 — mTLS material, only populated when MTLSEnabled. mtlsMu guards
	// the PEMs, which ReloadClusterCerts replaces; read them with
	// mtlsMaterial.
	mtlsEnabled  bool
	mtlsMu       sync.RWMutex
	mtlsCA       []byte
	mtlsLeafCert []byte
	mtlsLeafKey  []byte

	// M50 — peer HTTP over the cluster mTLS (peer_http.go).
	peer peerState
}

// MTLSEnabled reports whether this cluster runs with the M5.3 encrypted
// mesh on. Used by internal forwarders to pick HTTPS+client-cert dials.
func (c *Cluster) MTLSEnabled() bool { return c.mtlsEnabled }

// MTLSConfig returns a *tls.Config suitable for both serving and
// dialling cluster-internal HTTPS endpoints. Nil when mTLS is off.
func (c *Cluster) MTLSConfig() *tls.Config {
	if !c.mtlsEnabled {
		return nil
	}
	cfg, _ := BuildClusterTLSConfig(c.mtlsMaterial())
	return cfg
}

// MTLSBundle exposes the raw CA + leaf PEMs. The join handler uses this
// to ship a freshly-signed leaf to a joining node.
func (c *Cluster) MTLSBundle() (caCert, leafCert, leafKey []byte) {
	return c.mtlsMaterial()
}

// mtlsMaterial returns the current CA and leaf PEMs.
func (c *Cluster) mtlsMaterial() (caCert, leafCert, leafKey []byte) {
	c.mtlsMu.RLock()
	defer c.mtlsMu.RUnlock()
	return c.mtlsCA, c.mtlsLeafCert, c.mtlsLeafKey
}

// raftLoggerFn allows the test harness to suppress raft chatter.
type raftLoggerFn func(string, ...any)

// Options control optional knobs at New time. Zero value is fine for prod.
type Options struct {
	// Bootstrap controls the initial Raft state. If true, the node creates a
	// fresh single-node configuration on first boot. Ignored when an existing
	// Raft log is detected.
	Bootstrap bool
	// SuppressRaftLog hides hashicorp/raft's verbose stderr output. Useful in
	// tests; production should leave it enabled.
	SuppressRaftLog bool
	// MTLSEnabled flips on the M5.3 encrypted cluster mesh — Raft transport
	// and internal-API peer dials use mTLS verified against a shared cluster
	// CA. Cluster-wide flip; mixed-mode topologies are not supported.
	MTLSEnabled bool
}

// New opens the bbolt store, starts the Raft node, and returns a ready
// Cluster. Caller must Close to release file locks.
func New(node *NodeYAML, opts Options) (*Cluster, error) {
	storePath := node.DataPath("cluster.bbolt")
	store, err := OpenStore(storePath)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}

	c := &Cluster{node: node, store: store}

	// Decide bootstrap vs rejoin: only bootstrap if no Raft state exists AND
	// the caller asked us to. A node joining an existing cluster passes
	// Bootstrap=false.
	wantBootstrap := opts.Bootstrap && !hasExistingRaftState(node.Node.DataDir)

	f := newFSM(store, func() {
		c.applyCounter.Add(1)
		c.fireSubscribers()
	})

	if !opts.SuppressRaftLog {
		c.raftLog = raftLogger()
	}

	// M5.3 — build the TLS StreamLayer when mTLS is on. The bootstrap
	// node generates the CA (cert+key); joining nodes received the CA
	// cert + their own leaf via /api/v1/cluster/mtls-bootstrap BEFORE
	// reaching here, so they only LOAD from disk (no CA private key on
	// the follower, by design).
	var streamLayer *TLSStreamLayer
	if opts.MTLSEnabled {
		var caCertPEM, caKeyPEM []byte
		var err error
		if wantBootstrap {
			caCertPEM, caKeyPEM, err = GenerateClusterCA(node.Node.DataDir)
		} else {
			caCertPEM, caKeyPEM, err = LoadClusterCA(node.Node.DataDir)
		}
		if err != nil {
			store.Close()
			return nil, fmt.Errorf("cluster CA: %w", err)
		}
		leafCertPEM, leafKeyPEM, err := EnsureNodeLeaf(node.Node.DataDir, node.Node.ID, caCertPEM, caKeyPEM)
		if err != nil {
			store.Close()
			return nil, fmt.Errorf("node leaf: %w", err)
		}
		tlsCfg, err := BuildClusterTLSConfig(caCertPEM, leafCertPEM, leafKeyPEM)
		if err != nil {
			store.Close()
			return nil, fmt.Errorf("tls config: %w", err)
		}
		// Resolve advertise address so peers reach us by the right host:port.
		advAddr, err := net.ResolveTCPAddr("tcp", node.Node.RaftAddress)
		if err != nil {
			store.Close()
			return nil, fmt.Errorf("resolve raft advertise: %w", err)
		}
		streamLayer, err = bindwait.Retry(node.Node.RaftAddress, func() (*TLSStreamLayer, error) {
			return NewTLSStreamLayer(node.Node.RaftAddress, advAddr, tlsCfg)
		})
		if err != nil {
			store.Close()
			return nil, fmt.Errorf("tls stream layer: %w", err)
		}
		c.mtlsCA = caCertPEM
		c.mtlsLeafCert = leafCertPEM
		c.mtlsLeafKey = leafKeyPEM
		c.mtlsEnabled = true
		// Seed this node's cert expiry at startup so CertStatus() can return
		// per-node data before the first explicit cert rotation.
		if expiry, perr := parseCertExpiry(leafCertPEM); perr == nil {
			_ = store.SetNodeCertExpiry(node.Node.ID, expiry)
		}
	}

	rn, err := newRaftNode(raftOptions{
		NodeID:         node.Node.ID,
		BindAddr:       node.Node.RaftAddress,
		AdvertiseAddr:  node.Node.RaftAddress,
		DataDir:        node.Node.DataDir,
		Bootstrap:      wantBootstrap,
		Logger:         c.raftLog,
		TLSStreamLayer: streamLayer,
	}, f)
	if err != nil {
		// newRaftNode has closed streamLayer, through the transport or
		// directly when it failed before creating one.
		store.Close()
		return nil, fmt.Errorf("start raft: %w", err)
	}

	c.raft = rn

	if err := c.initPeer(); err != nil {
		_ = rn.Shutdown()
		store.Close()
		return nil, err
	}
	c.peer.loopDone = make(chan struct{})
	go c.selfMemberSyncLoop()

	// If we bootstrapped, register ourselves in the replicated members bucket
	// once Raft elects us leader (which happens immediately for a single-node).
	if wantBootstrap {
		go c.registerSelfAfterLeader()
	}

	return c, nil
}

// Close stops the self member sync loop and waits for it to exit, then shuts
// down Raft and the bbolt store.
func (c *Cluster) Close() error {
	c.stopPeer()
	if c.raft != nil {
		_ = c.raft.Shutdown()
	}
	return c.store.Close()
}

// ResetRaftForJoin shuts down the current Raft node, removes all on-disk Raft
// state (log store, stable store, snapshots), and restarts Raft with
// Bootstrap=false so the node can join an existing cluster from a clean slate.
//
// This is a destructive operation: the node's own Raft history is wiped.
// Call this BEFORE calling the leader's join API so the fresh Raft is ready
// to receive AppendEntries when the leader's AddVoter completes.
func (c *Cluster) ResetRaftForJoin() error {
	if err := c.raft.Shutdown(); err != nil {
		return fmt.Errorf("shutdown raft: %w", err)
	}
	dataDir := c.node.Node.DataDir

	// Remove the Raft bolt stores.
	for _, rel := range []string{RaftLogPath, raftStablePath} {
		p := filepath.Join(dataDir, rel)
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", rel, err)
		}
	}
	// Remove the snapshot directory so the new Raft starts without any
	// prior snapshot that could confuse cluster membership.
	snapDir := filepath.Join(dataDir, raftSnapshotsDir)
	if err := os.RemoveAll(snapDir); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove snapshots: %w", err)
	}

	// Rebuild a fresh Raft node with Bootstrap=false.
	f := newFSM(c.store, func() {
		c.applyCounter.Add(1)
		c.fireSubscribers()
	})
	// On an mTLS cluster, the new node needs its own TLS stream layer: the
	// old one was closed with the old transport in Shutdown. Its config is
	// built from the files on disk, which hold the cluster CA and leaf
	// received from the leader when the node joins from the web UI.
	var streamLayer *TLSStreamLayer
	if c.mtlsEnabled {
		tlsCfg, err := loadClusterTLSConfig(dataDir, c.node.Node.ID)
		if err != nil {
			return fmt.Errorf("raft tls config: %w", err)
		}
		advAddr, err := net.ResolveTCPAddr("tcp", c.node.Node.RaftAddress)
		if err != nil {
			return fmt.Errorf("resolve raft advertise: %w", err)
		}
		streamLayer, err = listenRaftTLS(c.node.Node.RaftAddress, advAddr, tlsCfg)
		if err != nil {
			return fmt.Errorf("tls stream layer: %w", err)
		}
	}
	rn, err := newRaftNode(raftOptions{
		NodeID:         c.node.Node.ID,
		BindAddr:       c.node.Node.RaftAddress,
		AdvertiseAddr:  c.node.Node.RaftAddress,
		DataDir:        dataDir,
		Bootstrap:      false,
		Logger:         c.raftLog,
		TLSStreamLayer: streamLayer,
	}, f)
	if err != nil {
		// newRaftNode has closed streamLayer.
		return fmt.Errorf("restart raft: %w", err)
	}
	c.raftMu.Lock()
	c.raft = rn
	c.raftMu.Unlock()
	return nil
}

// loadClusterTLSConfig builds the cluster TLS config from the CA and the
// node leaf on disk. The CA key may be absent: the leaf must then exist.
func loadClusterTLSConfig(dataDir, nodeID string) (*tls.Config, error) {
	caCertPEM, caKeyPEM, err := LoadClusterCA(dataDir)
	if err != nil {
		return nil, err
	}
	leafCertPEM, leafKeyPEM, err := EnsureNodeLeaf(dataDir, nodeID, caCertPEM, caKeyPEM)
	if err != nil {
		return nil, err
	}
	return BuildClusterTLSConfig(caCertPEM, leafCertPEM, leafKeyPEM)
}

// listenRaftTLS creates the TLS stream layer on bindAddr. Shutdown closes
// the old listener before returning, so the address is normally free; a
// short, bounded retry on EADDRINUSE covers a slow release.
func listenRaftTLS(bindAddr string, advertise net.Addr, cfg *tls.Config) (*TLSStreamLayer, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		sl, err := NewTLSStreamLayer(bindAddr, advertise, cfg)
		if err == nil || !errors.Is(err, syscall.EADDRINUSE) || time.Now().After(deadline) {
			return sl, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// currentRaft returns the Raft node, read under raftMu.
func (c *Cluster) currentRaft() *raftNode {
	c.raftMu.RLock()
	defer c.raftMu.RUnlock()
	return c.raft
}

// Subscribe registers fn to be called after every committed FSM apply on this
// node (whether the apply originated locally or via replication). Used by the
// filter engine rebuild and the shadow YAML writer.
func (c *Cluster) Subscribe(fn func()) {
	c.mu.Lock()
	c.subscribers = append(c.subscribers, fn)
	c.mu.Unlock()
}

func (c *Cluster) fireSubscribers() {
	c.mu.Lock()
	subs := make([]func(), len(c.subscribers))
	copy(subs, c.subscribers)
	c.mu.Unlock()
	for _, s := range subs {
		s()
	}
}

// ApplyCount returns the number of FSM applies committed on this node since
// process start. Used by the shadow YAML writer to debounce-by-counter.
func (c *Cluster) ApplyCount() uint64 { return c.applyCounter.Load() }

// Store exposes the underlying typed store. Callers should prefer the typed
// methods on Cluster; Store is for read paths and the export/handlers code
// that needs to enumerate buckets directly.
func (c *Cluster) Store() *Store { return c.store }

// Node returns the node's local config.
func (c *Cluster) Node() *NodeYAML { return c.node }

// Raft returns the underlying raftNode. Used by the cluster status handler
// and the membership operations.
func (c *Cluster) Raft() *raftNode { return c.raft }

// IsLeader reports whether this node is the current Raft leader.
func (c *Cluster) IsLeader() bool { return c.raft.IsLeader() }

// LeadershipCh returns the underlying Raft leadership-change channel.
// It fires true when this node becomes leader, false when it loses leadership.
func (c *Cluster) LeadershipCh() <-chan bool { return c.raft.LeaderCh() }

// NodeID returns this node's configured identifier.
func (c *Cluster) NodeID() string { return c.node.Node.ID }

// CommitIndex returns the latest log index applied by this node's FSM.
func (c *Cluster) CommitIndex() uint64 { return c.raft.CommitIndex() }

// CaughtUp reports whether this node is the leader or has heard from one
// since it started, knows its whole log to be committed, and has applied
// it. Until then, a restarted node holds the state of its last Raft
// snapshot, which can still have entries that were deleted since.
func (c *Cluster) CaughtUp() bool { return c.currentRaft().CaughtUp() }

// LeaderAPIAddress returns the base URL peers use to reach the current
// leader, or "" if no leader is yet known. Looks up the leader's NodeID from
// Raft and resolves its address from the replicated members bucket (see
// memberURL). With mTLS enabled, it is always the leader's peer API listener
// over HTTPS, never plain HTTP: "https://<peer_api_address>", or
// "https://<raft host>:<raft port + 1>" when the leader has recorded none
// (send requests to it with PeerHTTPClient). With mTLS disabled, it is the
// leader's main API, e.g. "http://192.168.1.10:8080".
func (c *Cluster) LeaderAPIAddress() string {
	return c.leaderURL(c.currentRaft())
}

// leaderURL is LeaderAPIAddress, with the leader read from rn.
func (c *Cluster) leaderURL(rn *raftNode) string {
	raftAddr, id := rn.Leader()
	if id == "" {
		return ""
	}
	m, err := c.store.MemberByID(string(id))
	if err != nil || m == nil {
		return ""
	}
	raftHost, _, _ := net.SplitHostPort(string(raftAddr))
	return c.memberURL(*m, raftHost)
}

// LeaderMainAPIAddress returns the main API base URL of the current leader
// (the operator-facing listener, never the peer listener), or "" if no
// leader is yet known. Used in responses that tell a client where the
// leader is.
func (c *Cluster) LeaderMainAPIAddress() string {
	raftAddr, id := c.currentRaft().Leader()
	if id == "" {
		return ""
	}
	m, err := c.store.MemberByID(string(id))
	if err != nil || m == nil {
		return ""
	}
	raftHost, _, _ := net.SplitHostPort(string(raftAddr))
	return apiBaseURL(m.APIAddress, raftHost)
}

// LeaderID returns the current leader's NodeID, or "" if unknown.
func (c *Cluster) LeaderID() string {
	_, id := c.raft.Leader()
	return string(id)
}

// WaitForLeader blocks until any node has been elected leader or timeout.
func (c *Cluster) WaitForLeader(timeout time.Duration) error {
	return c.raft.WaitForLeader(timeout)
}

// ============================================================================
// Typed mutation methods. Each encodes a Command and applies it via Raft.
// Followers MUST forward to the leader first (see middleware/forward.go) —
// these methods assume they're being called on the leader.
// ============================================================================

// ErrNotLeader is returned when a mutation is attempted on a non-leader.
// The forwarding middleware uses this to redirect; callers that hit this
// directly should surface a 503 with LeaderRedirect.
var ErrNotLeader = errors.New("not the raft leader")

func (c *Cluster) requireLeader() error {
	if !c.raft.IsLeader() {
		return ErrNotLeader
	}
	return nil
}

// applyAsLeader is the common path for every typed mutation method: require
// leadership, then Raft-apply the encoded command. A zero timeout falls back
// to ApplyTimeout; callers with unusually large payloads (e.g. ConfigImport)
// can override.
func (c *Cluster) applyAsLeader(kind CommandKind, payload any, timeout time.Duration) error {
	if err := c.requireLeader(); err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = ApplyTimeout
	}
	return c.raft.ApplyCommand(kind, payload, timeout)
}

// UpsertBlocklist commits the full blocklist (create or replace).
func (c *Cluster) UpsertBlocklist(bl config.Blocklist) error {
	return c.applyAsLeader(CmdBlocklistUpsert, BlocklistUpsertPayload{Blocklist: bl}, 0)
}

// DeleteBlocklist removes a blocklist by id.
func (c *Cluster) DeleteBlocklist(id string) error {
	return c.applyAsLeader(CmdBlocklistDelete, BlocklistDeletePayload{ID: id}, 0)
}

// SetBlocklistEnabled toggles the enabled flag on an existing blocklist.
func (c *Cluster) SetBlocklistEnabled(id string, enabled bool) error {
	return c.applyAsLeader(CmdBlocklistSetEnabled, BlocklistSetEnabledPayload{ID: id, Enabled: enabled}, 0)
}

// AddAllowlistEntry adds a plain domain to the allowlist (backward compat).
func (c *Cluster) AddAllowlistEntry(domain string) error {
	return c.applyAsLeader(CmdAllowlistAdd, AllowlistAddPayload{Domain: domain}, 0)
}

// AddAllowlistEntryRich adds a domain with optional expiry, note, and schedule.
func (c *Cluster) AddAllowlistEntryRich(p AllowlistAddPayload) error {
	return c.applyAsLeader(CmdAllowlistAdd, p, 0)
}

// RemoveAllowlistEntry removes a domain from the allowlist.
func (c *Cluster) RemoveAllowlistEntry(domain string) error {
	return c.applyAsLeader(CmdAllowlistRemove, AllowlistRemovePayload{Domain: domain}, 0)
}

// UpsertSharedAllowlist creates or replaces a shared allowlist.
func (c *Cluster) UpsertSharedAllowlist(sal config.SharedAllowlist) error {
	return c.applyAsLeader(CmdSharedAllowlistUpsert, SharedAllowlistUpsertPayload{List: sal}, 0)
}

// DeleteSharedAllowlist removes a shared allowlist by ID.
func (c *Cluster) DeleteSharedAllowlist(id string) error {
	return c.applyAsLeader(CmdSharedAllowlistDelete, SharedAllowlistDeletePayload{ID: id}, 0)
}

// UpsertLocalDNS commits a local DNS entry.
func (c *Cluster) UpsertLocalDNS(entry config.LocalDNSEntry) error {
	return c.applyAsLeader(CmdLocalDNSUpsert, LocalDNSUpsertPayload{Entry: entry}, 0)
}

// DeleteLocalDNS removes a local DNS entry by id.
func (c *Cluster) DeleteLocalDNS(id string) error {
	return c.applyAsLeader(CmdLocalDNSDelete, LocalDNSDeletePayload{ID: id}, 0)
}

// PatchSettings applies a partial settings update.
func (c *Cluster) PatchSettings(p SettingsPatchPayload) error {
	return c.applyAsLeader(CmdSettingsPatch, p, 0)
}

// SetCredentials writes admin credentials (username + bcrypt hash).
func (c *Cluster) SetCredentials(username, passwordHash string) error {
	return c.applyAsLeader(CmdAuthSetCredentials,
		AuthSetCredentialsPayload{Username: username, PasswordHash: passwordHash}, 0)
}

// ImportFromM1 replays a full M1 config snapshot into bbolt as a single
// atomic FSM command. Used only by the migration path; the larger payload
// warrants a longer apply timeout than the default.
func (c *Cluster) ImportFromM1(snapshot config.Config) error {
	return c.applyAsLeader(CmdConfigImport, ConfigImportPayload{Snapshot: snapshot}, 10*time.Second)
}

// AppendAuditEntry commits one audit row through Raft. NodeID is filled
// in here so every replicated entry carries the leader's id at apply
// time. Called only on the leader; the API audit middleware uses
// LeaderForward to ensure that.
func (c *Cluster) AppendAuditEntry(p AuditAppendPayload) error {
	if p.NodeID == "" {
		p.NodeID = c.node.Node.ID
	}
	return c.applyAsLeader(CmdAuditAppend, p, 0)
}

// CommitHourlyAggregate writes a hourly aggregate to the replicated stats
// bucket. Called by the aggregator goroutine on every node — each node owns
// its own per-hour key under stats/{node_id}/{hour_unix}.
//
// On the leader, the aggregate is applied directly via Raft. On followers,
// the call is forwarded over HTTP to the leader's internal aggregates
// endpoint, authenticated with the replicated cluster secret. This keeps
// every node's stats visible cluster-wide without giving followers raw
// admin credentials.
func (c *Cluster) CommitHourlyAggregate(agg HourAggregate) error {
	if c.raft.IsLeader() {
		return c.applyAggregateLocal(agg)
	}
	return c.forwardAggregate(agg)
}

// applyAggregateLocal commits the aggregate via Raft. Caller must have
// established that this node is the leader (or be the internal endpoint
// handler that already validated the cluster secret and confirmed
// leadership at handler entry).
func (c *Cluster) applyAggregateLocal(agg HourAggregate) error {
	return c.raft.ApplyCommand(CmdStatsCommitHour, StatsCommitHourPayload{
		NodeID:    agg.NodeID,
		HourUnix:  agg.HourStart,
		Aggregate: agg,
	}, ApplyTimeout)
}

// ApplyForwardedAggregate is the entry point used by the internal HTTP
// endpoint after it has validated the cluster secret. It refuses if this
// node is no longer the leader so a stale forward doesn't accidentally
// apply on a former-leader.
func (c *Cluster) ApplyForwardedAggregate(agg HourAggregate) error {
	if err := c.requireLeader(); err != nil {
		return err
	}
	return c.applyAggregateLocal(agg)
}

// forwardAggregate POSTs the aggregate to the current leader's internal
// endpoint, signed with the cluster secret. Returns errors so the
// aggregator's retry loop can back off on transient failures.
func (c *Cluster) forwardAggregate(agg HourAggregate) error {
	leaderURL := c.LeaderAPIAddress()
	if leaderURL == "" {
		return fmt.Errorf("no leader currently elected")
	}
	secret, err := c.store.ClusterSecret()
	if err != nil {
		return fmt.Errorf("read cluster secret: %w", err)
	}
	if secret == "" {
		return fmt.Errorf("cluster secret not yet initialised")
	}

	body, err := json.Marshal(agg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, leaderURL+"/api/v1/cluster/_internal/aggregates", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cluster-Secret", secret)

	resp, err := c.PeerHTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("post aggregate to leader: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("leader rejected aggregate (status %d): %s", resp.StatusCode, string(b))
	}
	return nil
}

// ClusterSecret returns the replicated cluster-wide secret, or "" if not yet set.
func (c *Cluster) ClusterSecret() string {
	s, _ := c.store.ClusterSecret()
	return s
}

// ValidateClusterSecret returns true if the supplied secret matches the
// replicated cluster secret. Used by the internal endpoint handler to
// authenticate peer-to-peer requests without exposing admin credentials.
func (c *Cluster) ValidateClusterSecret(s string) bool {
	if s == "" {
		return false
	}
	stored, err := c.store.ClusterSecret()
	if err != nil || stored == "" {
		return false
	}
	// Constant-time compare avoids leaking the secret length to timing.
	if len(stored) != len(s) {
		return false
	}
	var diff byte
	for i := 0; i < len(s); i++ {
		diff |= s[i] ^ stored[i]
	}
	return diff == 0
}

// EnsureClusterSecret generates and replicates a fresh cluster secret if
// the meta bucket doesn't already contain one. Idempotent. Called from
// main.go after bootstrap so the secret is available before the aggregator
// starts forwarding.
func (c *Cluster) EnsureClusterSecret() error {
	if !c.raft.IsLeader() {
		// Followers wait for the leader's Raft entry to replicate; no-op.
		return nil
	}
	existing, err := c.store.ClusterSecret()
	if err != nil {
		return err
	}
	if existing != "" {
		return nil
	}
	secret, err := GenerateToken() // 32-byte hex; reused for convenience
	if err != nil {
		return err
	}
	return c.raft.ApplyCommand(CmdClusterSecretSet, ClusterSecretSetPayload{Secret: secret}, ApplyTimeout)
}

// PruneAggregatesBefore deletes hourly aggregates older than the given unix
// timestamp.
func (c *Cluster) PruneAggregatesBefore(beforeUnix int64) error {
	return c.applyAsLeader(CmdStatsPrune, StatsPrunePayload{BeforeUnix: beforeUnix}, 0)
}

// ─── M3 typed mutation methods ──────────────────────────────────────────

// UpsertProfile creates or replaces a profile.
func (c *Cluster) UpsertProfile(p config.Profile) error {
	return c.applyAsLeader(CmdProfileUpsert, ProfileUpsertPayload{Profile: p}, 0)
}

// DeleteProfile removes a profile by id. Cannot delete "default".
func (c *Cluster) DeleteProfile(id string) error {
	return c.applyAsLeader(CmdProfileDelete, ProfileDeletePayload{ID: id}, 0)
}

// UpsertSchedule creates or replaces a schedule.
func (c *Cluster) UpsertSchedule(s config.Schedule) error {
	return c.applyAsLeader(CmdScheduleUpsert, ScheduleUpsertPayload{Schedule: s}, 0)
}

// DeleteSchedule removes a schedule by id; cascades to its bindings.
func (c *Cluster) DeleteSchedule(id string) error {
	return c.applyAsLeader(CmdScheduleDelete, ScheduleDeletePayload{ID: id}, 0)
}

// UpsertScheduleBinding attaches one schedule to a (profile, blocklist) pair.
func (c *Cluster) UpsertScheduleBinding(b config.ScheduleBinding) error {
	return c.applyAsLeader(CmdScheduleBindingPut, ScheduleBindingPutPayload{Binding: b}, 0)
}

// DeleteScheduleBinding detaches a schedule from a (profile, blocklist) pair.
func (c *Cluster) DeleteScheduleBinding(scheduleID, profileID, blocklistID string) error {
	return c.applyAsLeader(CmdScheduleBindingDel, ScheduleBindingDelPayload{
		ScheduleID:  scheduleID,
		ProfileID:   profileID,
		BlocklistID: blocklistID,
	}, 0)
}

// UpsertCategoryOverride records an operator's URL/format override for a
// named built-in category.
func (c *Cluster) UpsertCategoryOverride(o config.CategoryOverride) error {
	return c.applyAsLeader(CmdCategoryOverridePut, CategoryOverridePutPayload{Override: o}, 0)
}

// UpsertDohResolverSnapshot replicates a fresh DoH/DoT resolver
// snapshot through Raft. Only the leader calls this — the
// dohresolvers.Scheduler ensures that — but for defensive symmetry
// applyAsLeader still gates on IsLeader().
func (c *Cluster) UpsertDohResolverSnapshot(snap dohresolvers.Snapshot) error {
	p := DohResolverSnapshotReplacePayload{
		SnapshotID:           snap.SnapshotID,
		SourceURL:            snap.SourceURL,
		FetchedAt:            snap.FetchedAt,
		LastRefreshAttemptAt: snap.LastRefreshAttemptAt,
		LastRefreshSuccessAt: snap.LastRefreshSuccessAt,
		LastRefreshError:     snap.LastRefreshError,
		Resolvers:            make([]DohResolverEntryPayload, len(snap.Resolvers)),
	}
	for i, e := range snap.Resolvers {
		p.Resolvers[i] = DohResolverEntryPayload{
			ID:        e.ID,
			Name:      e.Name,
			IPv4:      e.IPv4,
			IPv6:      e.IPv6,
			SourceURL: e.SourceURL,
		}
	}
	return c.applyAsLeader(CmdDohResolverSnapshotReplace, p, 10*time.Second)
}

// RecordDohResolverRefreshFailure replicates only the failure-only
// metadata (last_refresh_attempt_at + last_refresh_error). The snapshot
// blob itself is left intact so the cluster keeps serving the prior
// good list (FS-DohResolverDbUpstreamFailureKeepsLastGoodSnapshot).
func (c *Cluster) RecordDohResolverRefreshFailure(attemptedAt time.Time, reason string) error {
	return c.applyAsLeader(CmdDohResolverRefreshFailure, DohResolverRefreshFailurePayload{
		AttemptedAt: attemptedAt.UTC().Format(time.RFC3339),
		Error:       reason,
	}, 0)
}

// CurrentDohSnapshot is the typed read-path used by the scheduler and
// the API handlers. Returns (nil, nil) when no snapshot exists yet.
func (c *Cluster) CurrentDohSnapshot() (*dohresolvers.Snapshot, error) {
	return c.store.DohResolverSnapshot()
}

// ReplicateLeases commits the leader's most recent canonical lease set
// through Raft. Coalesced upstream — the manager only calls this when
// the incoming snapshot differs from the previously-applied one.
func (c *Cluster) ReplicateLeases(p LeasesReplacePayload) error {
	if p.LeaderNodeID == "" {
		p.LeaderNodeID = c.node.Node.ID
	}
	return c.applyAsLeader(CmdLeasesReplace, p, 10*time.Second)
}

// ReplicateAnomaly commits a single anti-spoof anomaly through Raft.
func (c *Cluster) ReplicateAnomaly(a dhcp.Anomaly) error {
	return c.applyAsLeader(CmdAnomalyAppend, AnomalyAppendPayload{Anomaly: a}, 0)
}

// AcknowledgeAnomaly flips acknowledged_at on the named anomaly through
// Raft.
func (c *Cluster) AcknowledgeAnomaly(id string, at time.Time) error {
	return c.applyAsLeader(CmdAnomalyAcknowledge, AnomalyAckPayload{
		ID:               id,
		AcknowledgedUnix: at.Unix(),
	}, 0)
}

// SweepAnomalies drops anomalies older than the cutoff through Raft.
func (c *Cluster) SweepAnomalies(beforeUnix int64) error {
	return c.applyAsLeader(CmdAnomalySweep, AnomalySweepPayload{BeforeUnix: beforeUnix}, 0)
}

// CurrentLeaseSnapshot is a convenience accessor for handlers.
func (c *Cluster) CurrentLeaseSnapshot() (*LeasesReplacePayload, error) {
	return c.store.LeaseSnapshot()
}

// CurrentLeaseAnomalies is a convenience accessor for handlers.
func (c *Cluster) CurrentLeaseAnomalies() ([]dhcp.Anomaly, error) {
	return c.store.LeaseAnomalies()
}

// EnsureDefaultProfile creates the reserved "default" profile if missing.
// Idempotent. Called from main.go on bootstrap so a fresh cluster always
// has a fallback profile for unassigned clients.
func (c *Cluster) EnsureDefaultProfile() error {
	if !c.raft.IsLeader() {
		return nil
	}
	snap, err := c.store.Snapshot()
	if err != nil {
		return err
	}
	for _, p := range snap.Profiles {
		if p.ID == "default" {
			return nil
		}
	}
	return c.UpsertProfile(config.Profile{
		ID:   "default",
		Name: "Default",
	})
}

// EnsureDohCategoryOnDefaultProfile creates the cat:doh blocklist (seeded
// from the bundled DoH-resolver list) and ensures the default profile's
// blocklists include it. Idempotent.
//
// We avoid importing internal/filter/categories here (cluster ↔ filter is
// the wrong direction). The bundled DoH domain list is passed in by main.go
// from the categories package — keeps the dependency arrow pointing the
// right way.
func (c *Cluster) EnsureDohCategoryOnDefaultProfile(bundledDoH []string) error {
	if !c.raft.IsLeader() {
		return nil
	}
	snap, err := c.store.Snapshot()
	if err != nil {
		return err
	}
	const dohID = "cat:doh"

	// Find or create the blocklist.
	var existing *config.Blocklist
	for i := range snap.Filtering.Blocklists {
		if snap.Filtering.Blocklists[i].ID == dohID {
			existing = &snap.Filtering.Blocklists[i]
			break
		}
	}
	if existing == nil {
		bl := config.Blocklist{
			ID:      dohID,
			Name:    "DoH/DoT resolvers (bundled)",
			Enabled: true,
			Source:  config.BlocklistSource{Type: "inline", Format: "domainlist"},
			Domains: bundledDoH,
			Managed: true,
		}
		if err := c.UpsertBlocklist(bl); err != nil {
			return err
		}
	}

	// Attach to default profile.
	for _, p := range snap.Profiles {
		if p.ID != "default" {
			continue
		}
		for _, b := range p.Blocklists {
			if b == dohID {
				return nil // already attached
			}
		}
		p.Blocklists = append(p.Blocklists, dohID)
		return c.UpsertProfile(p)
	}
	// Default profile not present yet (EnsureDefaultProfile not yet run).
	return nil
}

// ============================================================================
// Token issuance & enrollment. Tokens are stored hashed in the replicated
// tokens bucket so any node can validate one regardless of which node issued
// it. The plaintext token is returned to the caller exactly once.
// ============================================================================

// TokenIssueResult is the response to a CreateJoinToken call.
type TokenIssueResult struct {
	Token         string
	ExpiresAt     time.Time
	LeaderAddress string
}

// CreateJoinToken generates a fresh single-use join token and commits its
// hash via Raft. Returns the plaintext token (shown to caller once) plus
// metadata. TTL respects SKOED_TEST_TOKEN_TTL_SECONDS when SKOED_TEST_MODE=1.
func (c *Cluster) CreateJoinToken(issuedBy string) (*TokenIssueResult, error) {
	if err := c.requireLeader(); err != nil {
		return nil, err
	}
	plaintext, err := GenerateToken()
	if err != nil {
		return nil, err
	}
	ttl := resolveTokenTTL()
	expiresAt := time.Now().Add(ttl)
	hash := HashToken(plaintext)
	if err := c.raft.ApplyCommand(CmdTokenCreate, TokenCreatePayload{
		TokenHash:   hash,
		ExpiresUnix: expiresAt.Unix(),
		CreatedBy:   issuedBy,
	}, ApplyTimeout); err != nil {
		return nil, err
	}
	raftHost, _, _ := net.SplitHostPort(c.node.Node.RaftAddress)
	return &TokenIssueResult{
		Token:         plaintext,
		ExpiresAt:     expiresAt,
		LeaderAddress: apiBaseURL(c.node.Node.APIAddress, raftHost),
	}, nil
}

// JoinResult describes a successful enrollment.
type JoinResult struct {
	ClusterID         string
	CommitIndexAtJoin uint64
}

// MintLeafForJoin validates a join token (without consuming it) and
// returns a freshly-signed leaf cert + the cluster CA. Used by joining
// nodes in mTLS mode BEFORE they bring up their own Raft, so they can
// then handshake with the cluster mesh. The full join (which consumes
// the token and runs AddVoter) happens via EnrollNode afterwards.
//
// Returns ErrNotLeader when called on a follower, JoinError when the
// token is invalid/expired/already-consumed, or a generic error.
func (c *Cluster) MintLeafForJoin(token, nodeID string) (caCert, leafCert, leafKey []byte, err error) {
	if err := c.requireLeader(); err != nil {
		return nil, nil, nil, err
	}
	if !c.mtlsEnabled {
		return nil, nil, nil, fmt.Errorf("cluster is not running mTLS")
	}
	hash := HashToken(token)
	ti, terr := c.store.Token(hash)
	if terr != nil {
		return nil, nil, nil, terr
	}
	if ti == nil {
		return nil, nil, nil, &JoinError{Reason: "invalid token"}
	}
	if ti.ConsumedUnix != 0 {
		return nil, nil, nil, &JoinError{Reason: "token already consumed"}
	}
	if time.Now().Unix() > ti.ExpiresUnix {
		return nil, nil, nil, &JoinError{Reason: "token expired"}
	}
	caKeyPEM, rerr := os.ReadFile(MtlsPaths(c.node.Node.DataDir).CAKeyFile)
	if rerr != nil {
		return nil, nil, nil, fmt.Errorf("read CA key: %w", rerr)
	}
	caCertPEM, _, _ := c.mtlsMaterial()
	cert, key, ierr := IssueLeafCert(caCertPEM, caKeyPEM, nodeID, nil)
	if ierr != nil {
		return nil, nil, nil, fmt.Errorf("mint leaf for %s: %w", nodeID, ierr)
	}
	// Seed the new node's cert expiry on the leader so CertStatus() can report
	// all enrolled nodes before the first explicit cert rotation.
	if expiry, perr := parseCertExpiry(cert); perr == nil {
		_ = c.store.SetNodeCertExpiry(nodeID, expiry)
	}
	return caCertPEM, cert, key, nil
}

// EnrollNode is called on the leader by a joining node's HTTP request.
// Validates the token, consumes it via Raft, then issues AddVoter. Returns
// when the new node has caught up (or after timeout). On token failure
// returns the typed JoinError so the handler can map to 403.
//
// peerAPIAddress and capabilities are the joining node's own member record
// values (LocalMemberUpdate); a previous version sends neither.
func (c *Cluster) EnrollNode(token, nodeID, raftAddress, apiAddress, peerAPIAddress string, capabilities []string) (*JoinResult, error) {
	if err := c.requireLeader(); err != nil {
		return nil, err
	}
	hash := HashToken(token)
	ti, err := c.store.Token(hash)
	if err != nil {
		return nil, err
	}
	if ti == nil {
		return nil, &JoinError{Reason: "invalid token"}
	}
	if ti.ConsumedUnix != 0 {
		return nil, &JoinError{Reason: "token already consumed"}
	}
	if time.Now().Unix() > ti.ExpiresUnix {
		return nil, &JoinError{Reason: "token expired"}
	}

	// Consume the token first so a concurrent join sees it gone.
	if err := c.raft.ApplyCommand(CmdTokenConsume, TokenConsumePayload{
		TokenHash:  hash,
		ConsumedAt: time.Now().Unix(),
	}, ApplyTimeout); err != nil {
		return nil, err
	}

	// Add the new server to Raft configuration.
	if err := c.raft.AddVoter(nodeID, raftAddress, 10*time.Second); err != nil {
		return nil, fmt.Errorf("add voter: %w", err)
	}

	// Record the member in the replicated members bucket so any node can map
	// node_id → api_address.
	if err := c.raft.ApplyCommand(CmdMemberUpsert, MemberUpsertPayload{
		NodeID:         nodeID,
		RaftAddress:    raftAddress,
		APIAddress:     apiAddress,
		JoinedUnix:     time.Now().Unix(),
		PeerAPIAddress: peerAPIAddress,
		Capabilities:   capabilities,
	}, ApplyTimeout); err != nil {
		return nil, err
	}

	// M5.3 — when mTLS is on, the joining node has already received its
	// leaf via MintLeafForJoin (separate pre-Raft endpoint). The /join
	// call only consumes the token + runs AddVoter; the leaf is NOT
	// re-issued here.
	return &JoinResult{
		ClusterID:         "",
		CommitIndexAtJoin: c.raft.CommitIndex(),
	}, nil
}

// JoinError signals a token validation failure that the handler should map
// to HTTP 403 with the reason in the body.
type JoinError struct{ Reason string }

func (e *JoinError) Error() string { return e.Reason }

// RemoveMember removes a node from the Raft configuration and the replicated
// members bucket.
func (c *Cluster) RemoveMember(nodeID string) error {
	if err := c.requireLeader(); err != nil {
		return err
	}
	if nodeID == c.node.Node.ID {
		return fmt.Errorf("cannot remove the current leader; transfer leadership first")
	}
	if err := c.raft.RemoveServer(nodeID, 10*time.Second); err != nil {
		return fmt.Errorf("raft remove server: %w", err)
	}
	return c.raft.ApplyCommand(CmdMemberRemove, MemberRemovePayload{NodeID: nodeID}, ApplyTimeout)
}

// TransferLeadership requests a Raft leadership transfer.
func (c *Cluster) TransferLeadership(targetNodeID string) error {
	if err := c.requireLeader(); err != nil {
		return err
	}
	return c.raft.LeadershipTransfer(targetNodeID, 10*time.Second)
}

// registerSelfAfterLeader records this node in the members bucket once it's
// the leader. Runs as a single goroutine spawned at bootstrap.
func (c *Cluster) registerSelfAfterLeader() {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if c.raft.IsLeader() {
			// Best-effort; if it fails we'll retry on next leader transition.
			u := c.selfMemberUpdate()
			_ = c.raft.ApplyCommand(CmdMemberUpsert, MemberUpsertPayload{
				NodeID:         c.node.Node.ID,
				RaftAddress:    c.node.Node.RaftAddress,
				APIAddress:     c.node.Node.APIAddress,
				JoinedUnix:     time.Now().Unix(),
				PeerAPIAddress: u.PeerAPIAddress,
				Capabilities:   u.Capabilities,
			}, ApplyTimeout)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ============================================================================
// Helpers
// ============================================================================

// resolveTokenTTL respects SKOED_TEST_TOKEN_TTL_SECONDS only when
// SKOED_TEST_MODE=1; otherwise returns DefaultTokenTTL.
func resolveTokenTTL() time.Duration {
	if os.Getenv("SKOED_TEST_MODE") != "1" {
		return DefaultTokenTTL
	}
	v := os.Getenv("SKOED_TEST_TOKEN_TTL_SECONDS")
	if v == "" {
		return DefaultTokenTTL
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return DefaultTokenTTL
	}
	return time.Duration(n) * time.Second
}

// apiBaseURL turns a "host:port" listen address into a reachable HTTP base
// URL. When the listen address is bound to 0.0.0.0 or ::, the first non-empty
// fallbackHost is used instead; if none is provided it falls back to 127.0.0.1
// (useful for single-node / loopback testing).
func apiBaseURL(listenAddr string, fallbackHost ...string) string {
	return baseURL("http", listenAddr, fallbackHost...)
}

// baseURL is apiBaseURL with the given scheme ("http" or "https").
func baseURL(scheme, listenAddr string, fallbackHost ...string) string {
	host := listenAddr
	port := ""
	for i := len(listenAddr) - 1; i >= 0; i-- {
		if listenAddr[i] == ':' {
			host = listenAddr[:i]
			port = listenAddr[i+1:]
			break
		}
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
		for _, fb := range fallbackHost {
			if fb != "" {
				host = fb
				break
			}
		}
	}
	if port == "" {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}

// MembersFromRaftConfig returns the node IDs currently in the Raft
// configuration, regardless of whether they've registered themselves in the
// members bucket yet. Used by the cluster status handler so newly-added
// nodes appear in the listing even before their first CmdMemberUpsert.
func (c *Cluster) MembersFromRaftConfig() []raft.Server {
	return c.raft.Configuration().Servers
}

// MemberAPIURL resolves the base URL peers use to reach a member (see
// memberURL): with mTLS enabled, its peer API listener over HTTPS (send
// requests to it with PeerHTTPClient), never plain HTTP; with mTLS
// disabled, its main API over plain HTTP. When the stored address is bound
// to 0.0.0.0 (the common case for single-interface nodes), the host part of
// raft_address is used as fallback, because the Raft address always carries
// the actual inter-node IP.
func (c *Cluster) MemberAPIURL(m Member) string {
	raftHost, _, _ := net.SplitHostPort(m.RaftAddress)
	return c.memberURL(m, raftHost)
}

// ─── M13: Filtering pause (TS-FilterPause) ───────────────────────────────────

// SetGlobalPause replicates a global filtering pause deadline through Raft.
// profileIDs restricts the pause to specific profiles; nil/empty means all profiles.
func (c *Cluster) SetGlobalPause(resumesAt time.Time, reason string, profileIDs []string) error {
	return c.applyAsLeader(CmdGlobalPauseSet, GlobalPauseSetPayload{ResumesAt: resumesAt, Reason: reason, ProfileIDs: profileIDs}, 0)
}

// ClearGlobalPause removes the global filtering pause through Raft.
func (c *Cluster) ClearGlobalPause() error {
	return c.applyAsLeader(CmdGlobalPauseClear, struct{}{}, 0)
}

// SetProfilePause replicates a per-profile filtering pause deadline through Raft.
// clientIPs (M35) restricts the pause to specific IPs within the profile; nil/empty means all clients.
func (c *Cluster) SetProfilePause(profileID string, resumesAt time.Time, reason string, clientIPs []string) error {
	return c.applyAsLeader(CmdProfilePauseSet, ProfilePauseSetPayload{
		ProfileID: profileID,
		StartedAt: time.Now().UTC(),
		ResumesAt: resumesAt,
		Reason:    reason,
		ClientIPs: clientIPs,
	}, 0)
}

// ClearProfilePause removes the per-profile filtering pause through Raft.
func (c *Cluster) ClearProfilePause(profileID string) error {
	return c.applyAsLeader(CmdProfilePauseClear, ProfilePauseClearPayload{
		ProfileID: profileID,
		EndedAt:   time.Now().UTC(),
	}, 0)
}

// GetPauseHistory returns the pause history for a profile (up to 50 entries).
func (c *Cluster) GetPauseHistory(profileID string) ([]config.PauseHistoryEntry, error) {
	return c.store.GetPauseHistory(profileID)
}

// GetNewDynamicClients returns all undismissed new-dynamic client entries.
func (c *Cluster) GetNewDynamicClients() ([]NewDynamicClientEntry, error) {
	return c.store.GetNewDynamicClients()
}

// TrackNewDynamicClient records an IP in the new-dynamic-client alert list (local, not Raft).
func (c *Cluster) TrackNewDynamicClient(clientIP string, firstSeen time.Time) {
	if err := c.store.TrackNewDynamicClient(clientIP, firstSeen); err != nil {
		// best-effort — don't log noise on every query
		_ = err
	}
}

// DismissNewDynamicClient dismisses an IP from the new-dynamic alert list via
// Raft. The dismissal is a replicated tombstone (not a delete) so that local
// per-node tracking cannot resurrect the entry on the next DNS query.
func (c *Cluster) DismissNewDynamicClient(clientIP string) error {
	return c.applyAsLeader(CmdNewDynamicClientDismiss, NewDynamicClientDismissPayload{ClientIP: clientIP, DismissedAt: time.Now().UTC()}, 0)
}

// GetGlobalPause reads the current global pause state from bbolt (local read, no Raft).
func (c *Cluster) GetGlobalPause() *config.PauseState {
	snap, err := c.store.Snapshot()
	if err != nil {
		return nil
	}
	return snap.Filtering.GlobalPause
}

// GetProfilePause reads the current pause state for a named profile from bbolt.
func (c *Cluster) GetProfilePause(id string) *config.PauseState {
	snap, err := c.store.Snapshot()
	if err != nil {
		return nil
	}
	for _, p := range snap.Profiles {
		if p.ID == id {
			return p.Pause
		}
	}
	return nil
}

// ─── M20: mTLS certificate rotation (TS-ClusterSecurityHardening) ─────────────

// CertsStatus is the response shape for GET /api/v1/cluster/certs/status.
type CertsStatus struct {
	CAExpiresAt time.Time        `json:"ca_expires_at"`
	Nodes       []NodeCertStatus `json:"nodes"`
}

// NodeCertStatus describes the cert expiry for a single cluster node.
type NodeCertStatus struct {
	NodeID          string    `json:"node_id"`
	CertExpiresAt   time.Time `json:"cert_expires_at"`
	RotationPending bool      `json:"rotation_pending"`
}

// SetCertCache wires the CertCache into the Cluster so RotateCerts can
// hot-reload the local leaf cert after a rotation Raft apply.
// Also records this node's initial cert expiry in bbolt so the leader
// can aggregate all nodes' expiry via CertStatus().
func (c *Cluster) SetCertCache(cc *CertCache) {
	c.store.SetCertCache(cc, c.node.Node.ID)
	// Populate initial expiry so CertStatus() works before the first rotation.
	if expiry, err := cc.LeafExpiry(); err == nil {
		_ = c.store.SetNodeCertExpiry(c.node.Node.ID, expiry)
	}
}

// CertStatus returns the current certificate expiry from the cert cache and
// the per-node expiry store. Returns a zero CertsStatus when mTLS is disabled.
func (c *Cluster) CertStatus() CertsStatus {
	if !c.mtlsEnabled {
		return CertsStatus{}
	}

	caCertPEM, leafCertPEM, _ := c.mtlsMaterial()
	var caExpiry time.Time
	if cc := c.store.certCache; cc != nil {
		if t, err := cc.CAExpiry(); err == nil {
			caExpiry = t
		}
	} else if t, err := parseCertExpiry(caCertPEM); err == nil {
		caExpiry = t
	}

	// Build per-node entries from the shared bbolt bucket so the leader
	// can report all members, not just itself.
	nodeExpiry := c.store.GetAllNodeCertExpiry()
	var nodes []NodeCertStatus
	for id, expiry := range nodeExpiry {
		nodes = append(nodes, NodeCertStatus{
			NodeID:        id,
			CertExpiresAt: expiry,
		})
	}

	// If no per-node data stored yet, fall back to local cert only.
	if len(nodes) == 0 {
		var leafExpiry time.Time
		if cc := c.store.certCache; cc != nil {
			leafExpiry, _ = cc.LeafExpiry()
		} else {
			leafExpiry, _ = parseCertExpiry(leafCertPEM)
		}
		nodes = []NodeCertStatus{{NodeID: c.node.Node.ID, CertExpiresAt: leafExpiry}}
	}

	return CertsStatus{
		CAExpiresAt: caExpiry,
		Nodes:       nodes,
	}
}

// RotateCerts generates a new CA + per-node leaf certs and distributes them
// cluster-wide via a Raft CmdCertRotation command. Must be called on the
// leader. Returns ErrNotLeader when called on a follower.
func (c *Cluster) RotateCerts(ctx context.Context) error {
	if err := c.requireLeader(); err != nil {
		return err
	}
	if !c.mtlsEnabled {
		return fmt.Errorf("mTLS is not enabled on this cluster")
	}

	// Read the current CA private key (leader always has it) to confirm it exists.
	caKeyPEM, err := os.ReadFile(MtlsPaths(c.node.Node.DataDir).CAKeyFile)
	if err != nil {
		return fmt.Errorf("read CA key: %w", err)
	}
	_ = caKeyPEM // used to verify the key is readable before generating a new CA

	// Generate a fresh CA.
	newCACertPEM, newCAKeyPEM, err := generateFreshCA()
	if err != nil {
		return fmt.Errorf("generate new CA: %w", err)
	}

	// Save new CA key to disk on the leader so future leaf issuances use it.
	p := MtlsPaths(c.node.Node.DataDir)
	if err := os.WriteFile(p.CACertFile, newCACertPEM, 0644); err != nil {
		return fmt.Errorf("write new CA cert: %w", err)
	}
	if err := os.WriteFile(p.CAKeyFile, newCAKeyPEM, 0600); err != nil {
		return fmt.Errorf("write new CA key: %w", err)
	}

	// Enumerate all known members and issue a new leaf for each.
	members, err := c.store.Members()
	if err != nil {
		return fmt.Errorf("list members: %w", err)
	}

	// Always include ourselves in case we haven't registered yet.
	selfIncluded := false
	for _, m := range members {
		if m.NodeID == c.node.Node.ID {
			selfIncluded = true
			break
		}
	}
	if !selfIncluded {
		members = append(members, Member{NodeID: c.node.Node.ID})
	}

	nodeCerts := make(map[string]NodeCerts, len(members))
	for _, m := range members {
		cert, key, err := IssueLeafCert(newCACertPEM, newCAKeyPEM, m.NodeID, nil)
		if err != nil {
			return fmt.Errorf("issue leaf for %s: %w", m.NodeID, err)
		}
		nodeCerts[m.NodeID] = NodeCerts{CertPEM: cert, KeyPEM: key}
	}

	payload := CertRotationPayload{
		CACertPEM: newCACertPEM,
		Nodes:     nodeCerts,
	}
	return c.applyAsLeader(CmdCertRotation, payload, 15*time.Second)
}

// ─── M34: TLS auto-renewal config + per-node cert rotation ───────────────────

// GetTLSRenewConfig returns the cluster-wide TLS auto-renewal settings.
func (c *Cluster) GetTLSRenewConfig() (config.TLSRenewConfig, error) {
	return c.store.GetTLSRenewConfig()
}

// SetTLSRenewConfig persists TLS auto-renewal settings cluster-wide via Raft.
func (c *Cluster) SetTLSRenewConfig(cfg config.TLSRenewConfig) error {
	return c.applyAsLeader(CmdTLSRenewConfigSet, TLSRenewConfigSetPayload{Config: cfg}, 10*time.Second)
}

// RotateNodeCert rotates the leaf cert for a single named node without
// replacing the cluster CA. Must be called on the leader.
func (c *Cluster) RotateNodeCert(ctx context.Context, nodeID string) error {
	if err := c.requireLeader(); err != nil {
		return err
	}
	if !c.mtlsEnabled {
		return fmt.Errorf("mTLS is not enabled on this cluster")
	}

	// Validate the node is a known member.
	members, err := c.store.Members()
	if err != nil {
		return fmt.Errorf("list members: %w", err)
	}
	found := false
	for _, m := range members {
		if m.NodeID == nodeID {
			found = true
			break
		}
	}
	if !found && nodeID != c.node.Node.ID {
		return ErrNodeNotFound
	}

	caKeyPEM, err := os.ReadFile(MtlsPaths(c.node.Node.DataDir).CAKeyFile)
	if err != nil {
		return fmt.Errorf("read CA key: %w", err)
	}
	caCertPEM, _, _ := c.mtlsMaterial()
	certPEM, keyPEM, err := IssueLeafCert(caCertPEM, caKeyPEM, nodeID, nil)
	if err != nil {
		return fmt.Errorf("issue leaf cert: %w", err)
	}

	payload := RotateNodeCertPayload{
		CACertPEM: caCertPEM,
		NodeID:    nodeID,
		CertPEM:   certPEM,
		KeyPEM:    keyPEM,
	}
	return c.applyAsLeader(CmdRotateNodeCert, payload, 10*time.Second)
}

// ErrNodeNotFound is returned when a per-node operation targets an unknown node ID.
var ErrNodeNotFound = fmt.Errorf("node not found")

// generateFreshCA creates a new ECDSA P-256 CA cert+key without any
// idempotency check (rotation always produces a new CA).
func generateFreshCA() (caCertPEM, caKeyPEM []byte, err error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate CA key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, fmt.Errorf("serial: %w", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "skoed cluster CA", Organization: []string{"skoed"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
	}
	der, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, fmt.Errorf("self-sign CA: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(caKey)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal CA key: %w", err)
	}
	caCertPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	caKeyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return caCertPEM, caKeyPEM, nil
}

// ─── M22: webhook management ─────────────────────────────────────────────────

// UpdateWebhooks replaces the full webhook endpoint list via Raft.
func (c *Cluster) UpdateWebhooks(endpoints []config.WebhookEndpoint) error {
	return c.applyAsLeader(CmdWebhooksUpdate, WebhooksUpdatePayload{Webhooks: endpoints}, 0)
}

// WebhookEndpoints returns the current replicated webhook endpoint list.
func (c *Cluster) WebhookEndpoints() ([]config.WebhookEndpoint, error) {
	return c.store.WebhookEndpoints()
}

// ─── M23.5 — built-in DHCP server ────────────────────────────────────────────

// SetDhcpServerSettings replicates a full settings update (enable flag + pool
// config) via Raft. StaticAssignments in the payload are ignored; use
// UpsertDhcpStaticAssignment / DeleteDhcpStaticAssignment for those.
func (c *Cluster) SetDhcpServerSettings(s config.DHCPServerConfig) error {
	s.StaticAssignments = nil // managed separately
	return c.applyAsLeader(CmdDhcpServerSettingsSet, DhcpServerSettingsSetPayload{Settings: s}, 0)
}

// GetDhcpServerSettings returns the current DHCP server settings from bbolt,
// including static assignments so callers get the full picture in one call.
func (c *Cluster) GetDhcpServerSettings() (config.DHCPServerConfig, error) {
	cfg, err := c.store.DhcpServerSettings()
	if err != nil {
		return cfg, err
	}
	statics, err := c.store.DhcpStaticAssignments()
	if err != nil {
		return cfg, err
	}
	cfg.StaticAssignments = statics
	return cfg, nil
}

// UpsertDhcpStaticAssignment adds or replaces a single static MAC→IP entry.
func (c *Cluster) UpsertDhcpStaticAssignment(a config.DHCPStaticAssignment) error {
	return c.applyAsLeader(CmdDhcpStaticAssignmentUpsert, DhcpStaticAssignmentUpsertPayload{Assignment: a}, 0)
}

// DeleteDhcpStaticAssignment removes the static entry for the given MAC address.
func (c *Cluster) DeleteDhcpStaticAssignment(mac string) error {
	return c.applyAsLeader(CmdDhcpStaticAssignmentDelete, DhcpStaticAssignmentDeletePayload{MAC: mac}, 0)
}

// GetDhcpStaticAssignments returns all static MAC→IP assignments from bbolt.
func (c *Cluster) GetDhcpStaticAssignments() ([]config.DHCPStaticAssignment, error) {
	return c.store.DhcpStaticAssignments()
}

// ─── M30 — DHCPv4 dynamic lease persistence ──────────────────────────────────

// PersistDhcpLease replicates one DHCPv4 dynamic lease via Raft.
func (c *Cluster) PersistDhcpLease(ip, mac, hostname string, expiresAt int64) error {
	return c.applyAsLeader(CmdDhcpServerLeasesUpsert, DhcpServerLeaseUpsertPayload{
		IP: ip, MAC: mac, Hostname: hostname, ExpiresAt: expiresAt,
	}, 0)
}

// DeleteDhcpLease removes one DHCPv4 dynamic lease via Raft.
func (c *Cluster) DeleteDhcpLease(ip string) error {
	return c.applyAsLeader(CmdDhcpServerLeaseDelete, DhcpServerLeaseDeletePayload{IP: ip}, 0)
}

// GetDhcpLeases returns all non-expired persisted DHCPv4 dynamic leases.
func (c *Cluster) GetDhcpLeases() ([]DhcpServerLeaseUpsertPayload, error) {
	return c.store.DhcpServerLeases()
}

// ─── M30 — DHCPv6 server ─────────────────────────────────────────────────────

// SetDhcp6ServerSettings replicates DHCPv6 settings via Raft.
func (c *Cluster) SetDhcp6ServerSettings(s config.DHCPv6ServerConfig) error {
	s.StaticAssignments = nil // managed separately
	return c.applyAsLeader(CmdDhcp6ServerSettingsSet, Dhcp6ServerSettingsSetPayload{Settings: s}, 0)
}

// GetDhcp6ServerSettings returns the current DHCPv6 settings from bbolt.
func (c *Cluster) GetDhcp6ServerSettings() (config.DHCPv6ServerConfig, error) {
	cfg, err := c.store.Dhcp6ServerSettings()
	if err != nil {
		return cfg, err
	}
	statics, err := c.store.Dhcp6StaticAssignments()
	if err != nil {
		return cfg, err
	}
	cfg.StaticAssignments = statics
	return cfg, nil
}

// UpsertDhcp6StaticAssignment adds or replaces a DHCPv6 static DUID→address entry.
func (c *Cluster) UpsertDhcp6StaticAssignment(a config.Dhcp6StaticAssignment) error {
	return c.applyAsLeader(CmdDhcp6StaticAssignmentUpsert, Dhcp6StaticAssignmentUpsertPayload{Assignment: a}, 0)
}

// DeleteDhcp6StaticAssignment removes the DHCPv6 static entry for the given DUID.
func (c *Cluster) DeleteDhcp6StaticAssignment(duid string) error {
	return c.applyAsLeader(CmdDhcp6StaticAssignmentDelete, Dhcp6StaticAssignmentDeletePayload{DUID: duid}, 0)
}

// GetDhcp6StaticAssignments returns all static DUID→address assignments.
func (c *Cluster) GetDhcp6StaticAssignments() ([]config.Dhcp6StaticAssignment, error) {
	return c.store.Dhcp6StaticAssignments()
}

// PersistDhcp6Lease replicates one DHCPv6 dynamic lease via Raft.
func (c *Cluster) PersistDhcp6Lease(address, duid, hostname, profileID string, expiresAt int64) error {
	return c.applyAsLeader(CmdDhcp6ServerLeasesUpsert, Dhcp6ServerLeaseUpsertPayload{
		Address: address, DUID: duid, Hostname: hostname, ProfileID: profileID, ExpiresAt: expiresAt,
	}, 0)
}

// DeleteDhcp6Lease removes one DHCPv6 dynamic lease via Raft.
func (c *Cluster) DeleteDhcp6Lease(address string) error {
	return c.applyAsLeader(CmdDhcp6ServerLeaseDelete, Dhcp6ServerLeaseDeletePayload{Address: address}, 0)
}

// GetDhcp6Leases returns all non-expired persisted DHCPv6 dynamic leases.
func (c *Cluster) GetDhcp6Leases() ([]Dhcp6ServerLeaseUpsertPayload, error) {
	return c.store.Dhcp6ServerLeases()
}

// ─── M30.5 — custom filtering rules ──────────────────────────────────────────

// SetCustomRules replaces the cluster-wide custom filtering rules text via Raft.
func (c *Cluster) SetCustomRules(rules string) error {
	return c.applyAsLeader(CmdCustomRulesSet, CustomRulesSetPayload{Rules: rules}, 0)
}

// ─── M31 — scheduled backup (node-local) ─────────────────────────────────────

// GetBackupConfig returns the node-local backup scheduler configuration.
func (c *Cluster) GetBackupConfig() (config.BackupConfig, error) {
	return c.store.BackupConfig()
}

// SetBackupConfig persists the node-local backup scheduler configuration.
// Not replicated via Raft — each node manages its own backup schedule.
func (c *Cluster) SetBackupConfig(cfg config.BackupConfig) error {
	return c.store.SetBackupConfig(cfg)
}

// ─── M35.5 — named device registry ───────────────────────────────────────────

// UpsertDevice creates or replaces a device by ID via Raft.
func (c *Cluster) UpsertDevice(d config.Device) error {
	return c.applyAsLeader(CmdDeviceUpsert, DeviceUpsertPayload{Device: d}, 0)
}

// DeleteDevice removes a device by ID via Raft.
func (c *Cluster) DeleteDevice(id string) error {
	return c.applyAsLeader(CmdDeviceDelete, DeviceDeletePayload{ID: id}, 0)
}
