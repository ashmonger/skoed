package api

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/hashicorp/raft"
	raftboltdb "github.com/hashicorp/raft-boltdb/v2"

	"github.com/skoed/skoed/internal/api/handlers"
	"github.com/skoed/skoed/internal/cluster"
	"github.com/skoed/skoed/internal/config"
)

// TS-RaftFsm "Command set": a local DNS create, update or delete commits
// one `local_dns.upsert` or `local_dns.delete` command, whose size does
// not depend on the number of stored entries (FS-ClusterConfigSyncLocalDns,
// decisions/20261203-DirectFixLocalDnsRaftEntrySize.md).

// maxLocalDNSWriteBytes bounds the Raft log data of one local DNS write.
const maxLocalDNSWriteBytes = 2048

func TestLocalDNSWriteRaftEntrySizeDoesNotGrow(t *testing.T) {
	for _, existing := range []int{1, 10000} {
		t.Run(fmt.Sprintf("%d existing entries", existing), func(t *testing.T) {
			a, dataDir, closeApp := leaderTestApp(t)
			seedLocalDNS(t, a, existing)

			router := chi.NewRouter()
			h := handlers.New(a)
			router.Post("/api/v1/local-dns", h.CreateLocalDNSEntry)
			router.Put("/api/v1/local-dns/{id}", h.UpdateLocalDNSEntry)
			router.Delete("/api/v1/local-dns/{id}", h.DeleteLocalDNSEntry)

			type write struct {
				name, method, path, body string
				status                   int
				from, to                 uint64
			}
			writes := []*write{
				{name: "create", method: http.MethodPost, path: "/api/v1/local-dns",
					body: `{"hostname":"new.home","type":"A","value":"192.168.1.60","ttl":300}`, status: http.StatusCreated},
				{name: "update", method: http.MethodPut, path: "/api/v1/local-dns/seed-00000",
					body: `{"hostname":"seed-0.home","type":"A","value":"192.168.1.61","ttl":300}`, status: http.StatusOK},
				{name: "delete", method: http.MethodDelete, path: "/api/v1/local-dns/seed-00000", status: http.StatusNoContent},
			}
			for _, w := range writes {
				w.from = lastRaftIndex(t, a.cluster)
				req := httptest.NewRequest(w.method, w.path, strings.NewReader(w.body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != w.status {
					t.Fatalf("%s: status %d, want %d; body %s", w.name, rec.Code, w.status, rec.Body)
				}
				w.to = lastRaftIndex(t, a.cluster)
			}

			if got := len(a.GetCfg().LocalDNS.Entries); got != existing {
				t.Errorf("%d entries after create+update+delete, want %d", got, existing)
			}

			// raft-log.bolt is locked while Raft runs, so it is read once
			// the cluster is closed.
			closeApp()
			logs, err := raftboltdb.NewBoltStore(filepath.Join(dataDir, cluster.RaftLogPath))
			if err != nil {
				t.Fatalf("open raft log: %v", err)
			}
			defer logs.Close()
			for _, w := range writes {
				size := commandBytes(t, logs, w.from, w.to)
				t.Logf("%s with %d existing entries: %d bytes in Raft log entries %d..%d", w.name, existing, size, w.from+1, w.to)
				if size == 0 {
					t.Errorf("%s: no command committed", w.name)
				}
				if size > maxLocalDNSWriteBytes {
					t.Errorf("%s: %d bytes of Raft commands, want at most %d", w.name, size, maxLocalDNSWriteBytes)
				}
			}
		})
	}
}

// leaderTestApp returns an App on a single-node cluster that is the
// leader, its data directory, and a function that closes the cluster.
func leaderTestApp(t *testing.T) (*App, string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	raftAddr := ln.Addr().String()
	ln.Close()
	dataDir := t.TempDir()
	node := &cluster.NodeYAML{Node: cluster.NodeSection{
		ID:          "node-1",
		RaftAddress: raftAddr,
		APIAddress:  "127.0.0.1:0",
		DataDir:     dataDir,
	}}
	c, err := cluster.New(node, cluster.Options{Bootstrap: true, SuppressRaftLog: true})
	if err != nil {
		t.Fatalf("cluster.New: %v", err)
	}
	var once sync.Once
	closeApp := func() { once.Do(func() { c.Close() }) }
	t.Cleanup(closeApp)
	deadline := time.Now().Add(10 * time.Second)
	for !c.IsLeader() {
		if time.Now().After(deadline) {
			t.Fatal("single-node cluster did not become leader")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return NewApp(c, nil, nil, nil), dataDir, closeApp
}

// seedLocalDNS stores n local DNS entries, seed-00000 first, in one commit.
func seedLocalDNS(t *testing.T, a *App, n int) {
	t.Helper()
	err := a.WithWriteLock(func(cfg *config.Config) error {
		for i := 0; i < n; i++ {
			cfg.LocalDNS.Entries = append(cfg.LocalDNS.Entries, config.LocalDNSEntry{
				ID:       fmt.Sprintf("seed-%05d", i),
				Hostname: fmt.Sprintf("seed-%d.home", i),
				Type:     "A",
				Value:    fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255),
				TTL:      300,
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed %d local DNS entries: %v", n, err)
	}
}

func lastRaftIndex(t *testing.T, c *cluster.Cluster) uint64 {
	t.Helper()
	idx, err := c.RaftIndexes()
	if err != nil {
		t.Fatalf("raft indexes: %v", err)
	}
	return idx.Last
}

// commandBytes returns the data size of the command entries in (from, to].
func commandBytes(t *testing.T, logs *raftboltdb.BoltStore, from, to uint64) int {
	t.Helper()
	total := 0
	for i := from + 1; i <= to; i++ {
		var l raft.Log
		if err := logs.GetLog(i, &l); err != nil {
			t.Fatalf("raft log entry %d: %v", i, err)
		}
		if l.Type == raft.LogCommand {
			total += len(l.Data)
		}
	}
	return total
}
