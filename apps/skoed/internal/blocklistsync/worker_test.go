package blocklistsync

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/skoed/skoed/internal/blocklistcache"
	"github.com/skoed/skoed/internal/cluster"
	"github.com/skoed/skoed/internal/config"
)

// newFollower starts a node that has never heard from a leader, as a node
// that was just restarted: its replicated state is whatever its store
// holds, and it is not the leader.
func newFollower(t *testing.T) (*cluster.Cluster, string) {
	t.Helper()
	return newNode(t, false)
}

// newLeader starts a single-node cluster and waits until it is the leader.
func newLeader(t *testing.T) (*cluster.Cluster, string) {
	t.Helper()
	c, dataDir := newNode(t, true)
	deadline := time.Now().Add(10 * time.Second)
	for !c.IsLeader() {
		if time.Now().After(deadline) {
			t.Fatal("single-node cluster not leader after 10s")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return c, dataDir
}

func newNode(t *testing.T, bootstrap bool) (*cluster.Cluster, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	raftAddr := ln.Addr().String()
	ln.Close()
	dataDir := t.TempDir()
	node := &cluster.NodeYAML{Node: cluster.NodeSection{
		ID:          "node-2",
		RaftAddress: raftAddr,
		APIAddress:  "127.0.0.1:0",
		DataDir:     dataDir,
	}}
	c, err := cluster.New(node, cluster.Options{SuppressRaftLog: true, Bootstrap: bootstrap})
	if err != nil {
		t.Fatalf("cluster.New: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c, dataDir
}

// apply writes cmd to the store as the FSM does when Raft applies it.
func apply(t *testing.T, c *cluster.Cluster, kind cluster.CommandKind, payload any) {
	t.Helper()
	raw, err := cluster.Encode(kind, payload)
	if err != nil {
		t.Fatalf("encode %s: %v", kind, err)
	}
	if err := c.Store().Apply(raw); err != nil {
		t.Fatalf("apply %s: %v", kind, err)
	}
}

// urlList returns the URL list id at version sha.
func urlList(id, sha string) config.Blocklist {
	return config.Blocklist{
		ID:      id,
		Name:    id,
		Enabled: true,
		Source:  config.BlocklistSource{Type: "url", URL: "https://lists.example/" + id, Format: "auto"},
		Content: &config.BlocklistContent{SHA256: sha, DomainCount: 1},
	}
}

// writeCopy writes a copy of list id holding one domain and returns its
// version.
func writeCopy(t *testing.T, cache *blocklistcache.Cache, id string) string {
	t.Helper()
	e, err := cache.Write(id, []string{id + ".example"})
	if err != nil {
		t.Fatalf("write copy of %q: %v", id, err)
	}
	return e.SHA256
}

func copyPath(cache *blocklistcache.Cache, id string) string {
	return filepath.Join(cache.Dir(), id+".list")
}

func requireNoCopy(t *testing.T, cache *blocklistcache.Cache, id string) {
	t.Helper()
	if _, ok := cache.Get(id); ok {
		t.Errorf("cache still holds a copy of %q", id)
	}
	if _, err := os.Stat(copyPath(cache, id)); !os.IsNotExist(err) {
		t.Errorf("file of %q still on disk (stat: %v)", id, err)
	}
}

// TestDeleteRemovesCopy covers FS-BlocklistRemove on every node: when the
// deletion of a URL list is applied, the node's copy is removed, even one
// written seconds before.
func TestDeleteRemovesCopy(t *testing.T) {
	c, dataDir := newFollower(t)
	cache, err := blocklistcache.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	New(c, cache, 0)

	sha := writeCopy(t, cache, "ads")
	apply(t, c, cluster.CmdBlocklistUpsert, cluster.BlocklistUpsertPayload{Blocklist: urlList("ads", sha)})
	apply(t, c, cluster.CmdBlocklistDelete, cluster.BlocklistDeletePayload{ID: "ads"})

	requireNoCopy(t, cache, "ads")
}

// TestImportWithoutListRemovesCopy covers FS-BlocklistRemove through the API
// path: DELETE /api/v1/blocklists/{id} commits the configuration without
// the list (config.import).
func TestImportWithoutListRemovesCopy(t *testing.T) {
	c, dataDir := newFollower(t)
	cache, err := blocklistcache.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	New(c, cache, 0)

	adsSHA := writeCopy(t, cache, "ads")
	keptSHA := writeCopy(t, cache, "kept")
	var cfg config.Config
	cfg.Filtering.Blocklists = []config.Blocklist{urlList("ads", adsSHA), urlList("kept", keptSHA)}
	apply(t, c, cluster.CmdConfigImport, cluster.ConfigImportPayload{Snapshot: cfg})
	cfg.Filtering.Blocklists = []config.Blocklist{urlList("kept", keptSHA)}
	apply(t, c, cluster.CmdConfigImport, cluster.ConfigImportPayload{Snapshot: cfg})

	requireNoCopy(t, cache, "ads")
	if !cache.Has("kept", keptSHA) {
		t.Errorf("copy of the remaining list %q was removed", "kept")
	}
}

// TestStartupStaleStateDoesNotCopy covers a restarted follower: until it has
// heard from the leader, its replicated state can still hold a list that
// was deleted, so it must not ask the leader for it.
func TestStartupStaleStateDoesNotCopy(t *testing.T) {
	c, dataDir := newFollower(t)
	apply(t, c, cluster.CmdBlocklistUpsert, cluster.BlocklistUpsertPayload{
		Blocklist: urlList("ads", "0000000000000000000000000000000000000000000000000000000000000001"),
	})
	cache, err := blocklistcache.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	w := New(c, cache, 0)

	w.pass(context.Background())

	if n := w.FetchFailures()["ads"]; n != 0 {
		t.Errorf("follower that never heard from the leader tried to copy %q (%d failure(s))", "ads", n)
	}
}

// TestStartupOrphanCopyRemoved covers a node that starts with the file of a
// list its replicated state no longer has: once the node is caught up, the
// file is removed.
func TestStartupOrphanCopyRemoved(t *testing.T) {
	c, dataDir := newLeader(t)
	before, err := blocklistcache.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	writeCopy(t, before, "ads")

	// A new process opens the cache directory left by the previous one.
	cache, err := blocklistcache.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	w := New(c, cache, 0)
	deadline := time.Now().Add(10 * time.Second)
	for {
		w.pass(context.Background())
		if _, ok := cache.Get("ads"); !ok || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	requireNoCopy(t, cache, "ads")
}
