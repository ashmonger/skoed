package cluster

import (
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/hashicorp/raft"
	raftboltdb "github.com/hashicorp/raft-boltdb/v2"
	bolt "go.etcd.io/bbolt"

	"github.com/skoed/skoed/internal/bindwait"
)

// RaftLogPath is the raft-boltdb log store, relative to data_dir. It is
// used by the daemon and by `skoed raft compact`.
const RaftLogPath = "raft/raft-log.bolt"

const (
	raftStablePath   = "raft/raft-stable.bolt"
	raftSnapshotsDir = "raft/snapshots"

	// raftStoreOpenTimeout bounds the wait for the bbolt file lock of the
	// Raft stores, so a daemon started while `skoed raft compact` holds
	// raft-log.bolt fails with an error instead of blocking.
	raftStoreOpenTimeout = 5 * time.Second
	// raftTrailingLogs is the number of log entries kept before the latest
	// snapshot. With the default (10240), the log was never truncated below
	// 10240 entries, some of which carry the whole configuration.
	raftTrailingLogs = 256
)

// raftNode wraps a hashicorp/raft.Raft with the bookkeeping our orchestrator
// needs: the bound transport address, the local node id, and the FSM the log
// is replayed into.
type raftNode struct {
	r           *raft.Raft
	transport   *raft.NetworkTransport
	logStore    *raftboltdb.BoltStore
	stableStore *raftboltdb.BoltStore
	fsm         *fsm
	nodeID      raft.ServerID
	bindAddr    string
}

// raftOptions controls how the Raft library is initialised. Tests can override
// the heartbeat / election timeouts via the test-mode hooks.
type raftOptions struct {
	NodeID        string
	BindAddr      string
	AdvertiseAddr string
	DataDir       string
	// Bootstrap=true means: there is no existing Raft state on disk and no
	// peers configured. We create a fresh single-node configuration.
	Bootstrap bool
	Logger    io.Writer
	// M5.3: optional TLS stream layer. Non-nil ⇒ mTLS-wrapped Raft transport.
	TLSStreamLayer *TLSStreamLayer
}

func newRaftNode(opts raftOptions, f *fsm) (*raftNode, error) {
	// Until the node is returned, every failure stops Raft and closes the
	// transport and the stores, so the bind address and the file locks are
	// released. Once the transport exists, closing it closes
	// opts.TLSStreamLayer; before that, the stream layer is closed directly.
	var (
		r           *raft.Raft
		transport   *raft.NetworkTransport
		logStore    *raftboltdb.BoltStore
		stableStore *raftboltdb.BoltStore
		created     bool
	)
	defer func() {
		if created {
			return
		}
		if r != nil {
			r.Shutdown().Error()
		}
		if transport != nil {
			transport.Close()
		} else if opts.TLSStreamLayer != nil {
			opts.TLSStreamLayer.Close()
		}
		if logStore != nil {
			logStore.Close()
		}
		if stableStore != nil {
			stableStore.Close()
		}
	}()

	if err := os.MkdirAll(filepath.Join(opts.DataDir, "raft"), 0700); err != nil {
		return nil, fmt.Errorf("create raft dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(opts.DataDir, raftSnapshotsDir), 0700); err != nil {
		return nil, fmt.Errorf("create snapshot dir: %w", err)
	}

	var err error
	logStore, err = openRaftStore(filepath.Join(opts.DataDir, RaftLogPath))
	if err != nil {
		return nil, fmt.Errorf("open raft log store: %w", err)
	}
	stableStore, err = openRaftStore(filepath.Join(opts.DataDir, raftStablePath))
	if err != nil {
		return nil, fmt.Errorf("open raft stable store: %w", err)
	}

	snaps, err := raft.NewFileSnapshotStore(filepath.Join(opts.DataDir, raftSnapshotsDir), 3, opts.Logger)
	if err != nil {
		return nil, fmt.Errorf("open snapshot store: %w", err)
	}
	// The log of this Raft node starts over (a reset for a join wipes it):
	// nothing is applied until NewRaft restores a snapshot or the log is
	// applied.
	f.snaps.Store(snaps)
	f.applied.Store(0)

	advertise := opts.AdvertiseAddr
	if advertise == "" {
		advertise = opts.BindAddr
	}
	advAddr, err := net.ResolveTCPAddr("tcp", advertise)
	if err != nil {
		return nil, fmt.Errorf("resolve advertise %q: %w", advertise, err)
	}
	if opts.TLSStreamLayer != nil {
		// M5.3: TLS-wrapped Raft transport.
		transport = raft.NewNetworkTransport(opts.TLSStreamLayer, 3, 10*time.Second, opts.Logger)
	} else {
		// NewTCPTransport returns the error of its bind unwrapped, so a
		// bind on an address not assigned yet is retried.
		transport, err = bindwait.Retry(opts.BindAddr, func() (*raft.NetworkTransport, error) {
			return raft.NewTCPTransport(opts.BindAddr, advAddr, 3, 10*time.Second, opts.Logger)
		})
		if err != nil {
			return nil, fmt.Errorf("raft transport: %w", err)
		}
	}

	cfg := raft.DefaultConfig()
	cfg.LocalID = raft.ServerID(opts.NodeID)
	// Lower the snapshot threshold so restarts replay at most ~64 entries
	// instead of thousands. A snapshot is taken when commitIndex exceeds
	// snapshotIndex by more than SnapshotThreshold. Default is 8192 which
	// means nodes with fewer than 8192 entries never snapshot and must
	// replay the entire log on every restart.
	cfg.SnapshotThreshold = 64
	cfg.SnapshotInterval = 30 * time.Second
	cfg.TrailingLogs = raftTrailingLogs
	if opts.Logger != nil {
		cfg.LogOutput = opts.Logger
	} else {
		cfg.LogOutput = io.Discard
	}
	// Take the test-mode timing overrides into account if present.
	if hb, ok := envDurationSeconds("SKOED_TEST_RAFT_HEARTBEAT_MS"); ok {
		cfg.HeartbeatTimeout = hb
		cfg.ElectionTimeout = 2 * hb
		cfg.LeaderLeaseTimeout = hb
	}

	r, err = raft.NewRaft(cfg, f, logStore, stableStore, snaps, transport)
	if err != nil {
		return nil, fmt.Errorf("create raft: %w", err)
	}
	if opts.TLSStreamLayer != nil {
		// Raft dials only servers of its latest configuration. In
		// hashicorp/raft v1.8.0, GetConfiguration reads that configuration
		// from an atomic value instead of asking the main loop, so calling
		// it from Raft's own replication and election goroutines cannot
		// deadlock, and the leader stores a new configuration before it
		// starts replicating to an added voter. A dial made before this
		// point fails and Raft retries it.
		opts.TLSStreamLayer.SetServerIDResolver(func(address raft.ServerAddress) (raft.ServerID, bool) {
			return serverIDByAddress(r.GetConfiguration().Configuration(), address)
		})
	}

	if opts.Bootstrap {
		fut := r.BootstrapCluster(raft.Configuration{
			Servers: []raft.Server{{
				ID:      cfg.LocalID,
				Address: transport.LocalAddr(),
			}},
		})
		if err := fut.Error(); err != nil {
			return nil, fmt.Errorf("bootstrap single-node cluster: %w", err)
		}
	}

	created = true
	return &raftNode{
		r:           r,
		transport:   transport,
		logStore:    logStore,
		stableStore: stableStore,
		fsm:         f,
		nodeID:      cfg.LocalID,
		bindAddr:    opts.BindAddr,
	}, nil
}

// openRaftStore opens a raft-boltdb store, waiting at most
// raftStoreOpenTimeout for the file lock.
func openRaftStore(path string) (*raftboltdb.BoltStore, error) {
	store, err := raftboltdb.New(raftboltdb.Options{
		Path:        path,
		BoltOptions: &bolt.Options{Timeout: raftStoreOpenTimeout},
	})
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, fmt.Errorf("%s is locked by another process (skoed raft compact?): %w", filepath.Base(path), err)
	}
	return store, err
}

// ApplyCommand encodes the command and submits it to Raft. Returns once the
// log entry has been committed (or after timeout). Must be called on the
// leader; callers should resolve forwarding before calling.
func (n *raftNode) ApplyCommand(kind CommandKind, payload any, timeout time.Duration) error {
	data, err := Encode(kind, payload)
	if err != nil {
		return err
	}
	fut := n.r.Apply(data, timeout)
	if err := fut.Error(); err != nil {
		return fmt.Errorf("raft apply %s: %w", kind, err)
	}
	if rerr, ok := fut.Response().(error); ok && rerr != nil {
		return fmt.Errorf("fsm apply %s: %w", kind, rerr)
	}
	return nil
}

// AddVoter adds a new voting member. Returns once the new server has caught
// up to the leader's commit index.
func (n *raftNode) AddVoter(id, address string, timeout time.Duration) error {
	fut := n.r.AddVoter(raft.ServerID(id), raft.ServerAddress(address), 0, timeout)
	return fut.Error()
}

// RemoveServer removes a member from the configuration.
func (n *raftNode) RemoveServer(id string, timeout time.Duration) error {
	fut := n.r.RemoveServer(raft.ServerID(id), 0, timeout)
	return fut.Error()
}

// LeadershipTransfer triggers a transfer to the named follower. The target's
// server address is looked up in the current Raft configuration so the
// TimeoutNow RPC can be routed to it directly.
func (n *raftNode) LeadershipTransfer(targetID string, timeout time.Duration) error {
	var targetAddr raft.ServerAddress
	for _, s := range n.r.GetConfiguration().Configuration().Servers {
		if s.ID == raft.ServerID(targetID) {
			targetAddr = s.Address
			break
		}
	}
	if targetAddr == "" {
		return fmt.Errorf("node %q is not in the current raft configuration", targetID)
	}
	fut := n.r.LeadershipTransferToServer(raft.ServerID(targetID), targetAddr)
	done := make(chan error, 1)
	go func() { done <- fut.Error() }()
	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		return fmt.Errorf("leadership transfer to %s did not complete in %s", targetID, timeout)
	}
}

// State returns Raft's view of this node's current role.
func (n *raftNode) State() raft.RaftState { return n.r.State() }

// Leader returns the current leader's address as known to this node (empty
// string when no leader is yet elected).
func (n *raftNode) Leader() (raft.ServerAddress, raft.ServerID) {
	return n.r.LeaderWithID()
}

// CurrentTerm returns this node's view of the latest Raft term.
func (n *raftNode) CurrentTerm() uint64 {
	stats := n.r.Stats()
	if v, ok := stats["term"]; ok {
		var t uint64
		if _, err := fmt.Sscanf(v, "%d", &t); err == nil {
			return t
		}
	}
	return 0
}

// CommitIndex returns the last log index applied to the FSM. Using AppliedIndex
// (rather than LastIndex) ensures the dedup logic in BackupScheduler only fires
// on actual config mutations, not on Raft heartbeat/no-op log entries.
func (n *raftNode) CommitIndex() uint64 { return n.r.AppliedIndex() }

// CaughtUp reports whether this node is the leader or has heard from a
// leader since it started, knows every entry of its own log to be
// committed, and its FSM has applied every command up to that point.
// hashicorp/raft restores the last snapshot at start and applies the log
// only once it learns the commit index.
func (n *raftNode) CaughtUp() bool {
	commit, last := n.r.CommitIndex(), n.r.LastIndex()
	// A node with an empty log (a node joining for the first time) has
	// received nothing from a leader yet. A restarted node learns that its
	// entries are committed only once its commit index reaches its last
	// entry: on a follower, a heartbeat sets LastContact but carries no
	// commit index; on a just-elected leader, the commit index stays 0
	// until the no-op entry of its own term is committed.
	if last == 0 || commit < last {
		return false
	}
	if n.r.State() != raft.Leader && n.r.LastContact().IsZero() {
		return false
	}
	if n.r.AppliedIndex() < commit {
		return false
	}
	// AppliedIndex counts the entries sent to the FSM goroutine. The FSM
	// sees only commands, so look for a command it has not applied yet.
	for i := commit; i > n.fsm.applied.Load(); i-- {
		var l raft.Log
		if err := n.logStore.GetLog(i, &l); err != nil || l.Type == raft.LogCommand {
			return false
		}
	}
	return true
}

// Configuration returns the current Raft configuration (the cluster's voter list).
func (n *raftNode) Configuration() raft.Configuration {
	return n.r.GetConfiguration().Configuration()
}

// Stats returns the raw Raft stats map for diagnostics.
func (n *raftNode) Stats() map[string]string { return n.r.Stats() }

// Shutdown closes Raft cleanly.
func (n *raftNode) Shutdown() error {
	if err := n.r.Shutdown().Error(); err != nil {
		return err
	}
	// Release the bbolt file locks, so the stores can be opened again in
	// this process or by `skoed raft compact`.
	return errors.Join(n.transport.Close(), n.logStore.Close(), n.stableStore.Close())
}

// WaitForLeader polls until LeaderWithID returns a non-empty address or the
// timeout elapses.
func (n *raftNode) WaitForLeader(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		addr, _ := n.r.LeaderWithID()
		if addr != "" {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("no leader elected within %s", timeout)
}

// IsLeader reports whether this node is currently the leader.
func (n *raftNode) IsLeader() bool { return n.r.State() == raft.Leader }

// LeaderCh returns the Raft leadership-change channel.
func (n *raftNode) LeaderCh() <-chan bool { return n.r.LeaderCh() }

// hasExistingRaftState returns true when the on-disk Raft log/stable stores
// already contain data, meaning the binary should NOT bootstrap a fresh
// single-node cluster on this start.
func hasExistingRaftState(dataDir string) bool {
	for _, p := range []string{RaftLogPath, raftStablePath} {
		if fi, err := os.Stat(filepath.Join(dataDir, p)); err == nil && fi.Size() > 0 {
			return true
		}
	}
	return false
}

// raftLogger returns a writer suitable for the Raft library. We funnel its
// log lines through the standard log package so they show up alongside the
// rest of skoed's output.
func raftLogger() io.Writer { return raftLogWriter{} }

type raftLogWriter struct{}

func (raftLogWriter) Write(p []byte) (int, error) {
	stdlog.Print("raft: ", string(p))
	return len(p), nil
}

// envDurationSeconds reads an int from env and returns it as a duration (in
// milliseconds). Used by tests via SKOED_TEST_RAFT_HEARTBEAT_MS.
func envDurationSeconds(key string) (time.Duration, bool) {
	v := os.Getenv(key)
	if v == "" {
		return 0, false
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil || n <= 0 {
		return 0, false
	}
	return time.Duration(n) * time.Millisecond, true
}
