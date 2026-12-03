package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	dnscrypt "github.com/ameshkov/dnscrypt/v2"
	"github.com/skoed/skoed/internal/api"
	apiSSE "github.com/skoed/skoed/internal/api/sse"
	"github.com/skoed/skoed/internal/auth"
	"github.com/skoed/skoed/internal/blocklistcache"
	"github.com/skoed/skoed/internal/blocklistsync"
	"github.com/skoed/skoed/internal/blockpage"
	"github.com/skoed/skoed/internal/cli"
	"github.com/skoed/skoed/internal/cluster"
	"github.com/skoed/skoed/internal/config"
	"github.com/skoed/skoed/internal/dhcp"
	dnsengine "github.com/skoed/skoed/internal/dns"
	"github.com/skoed/skoed/internal/dohresolvers"
	"github.com/skoed/skoed/internal/filter"
	filterCats "github.com/skoed/skoed/internal/filter/categories"
	dlog "github.com/skoed/skoed/internal/log"
	"github.com/skoed/skoed/internal/memlimit"
	"github.com/skoed/skoed/internal/metrics"
	"github.com/skoed/skoed/internal/refresh"
	"github.com/skoed/skoed/internal/upgrade"
	"github.com/skoed/skoed/internal/webhook"
)

// Build metadata. Override at link time with:
//   go build -ldflags "-X main.version=v1.2.3 -X main.commit=$(git rev-parse --short HEAD)"
var (
	version = "dev"
	commit  = "unknown"
)

// buildDNSHandler constructs the DNS query pipeline for the current config.
// The filter engine getter is wired through App so handler rebuilds after
// Raft applies pick up the fresh filter.
//
// M4.7: cache is now provided by the caller and persists across rebuilds
// — config edits (blocklist add, profile rename, etc.) used to wipe the
// whole cache as a side effect of constructing a fresh handler-and-cache
// pair. Hot domains had to be re-fetched after any change.
//
// M5.1: when m is non-nil, every query exit observes outcome+duration
// via m.ObserveQuery so /metrics counters reflect live traffic.
func buildDNSHandler(cfg *config.Config, getEng func() *filter.Engine, queryLog *dlog.QueryLog, dhcpMgr *dhcp.Manager, cache *dnsengine.Cache, m *metrics.Metrics, onDeviceNew func(string), getBlockPageIP func() string, getBlockPageV6 func() string) *dnsengine.Handler {
	localRes := dnsengine.NewLocalResolver(cfg.LocalDNS.Entries)

	var fwd *dnsengine.Forwarder
	var rec *dnsengine.Recursor
	if cfg.DNS.Mode == "recursive" {
		rec = dnsengine.NewRecursor(cfg.DNS.TrustedSubnets)
	} else {
		fwd = dnsengine.NewForwarder(cfg.DNS)
	}

	var dhcpLookup func(ip string) (string, string, string, bool)
	if dhcpMgr != nil {
		dhcpLookup = func(ip string) (string, string, string, bool) {
			if l, ok := dhcpMgr.LookupByIP(ip); ok {
				return l.Hostname, l.MAC, l.ClientID, true
			}
			return "", "", "", false
		}
	}

	var observe func(string, time.Duration)
	var observeUpstream func(string, time.Duration)
	if m != nil {
		observe = m.ObserveQuery
		observeUpstream = m.ObserveUpstreamQuery
	}

	return dnsengine.NewHandler(dnsengine.HandlerConfig{
		DNSCfg:               cfg.DNS,
		FilterEngine:         getEng,
		LocalResolver:        localRes,
		Forwarder:            fwd,
		Recursor:             rec,
		Cache:                cache,
		QueryLog:             queryLog,
		DhcpLookup:           dhcpLookup,
		ObserveQuery:         observe,
		ObserveUpstreamQuery: observeUpstream,
		OnDeviceNew:          onDeviceNew,
		BlockPageIP:          getBlockPageIP,
		BlockPageV6:          getBlockPageV6,
	})
}

// main wires cobra over the legacy daemon entry point. Subcommands
// (version, health, status, top, token, blocklist test) all funnel
// through internal/cli; `skoed --config /etc/skoed/config.yaml` with
// no subcommand falls through to runDaemon so the existing systemd
// unit keeps working.
func main() {
	cli.SetBuildInfo(version, commit)
	if err := cli.Execute(func(cfgPath string) error {
		runDaemon(cfgPath)
		return nil
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// runDaemon is the existing main() body, hoisted under a name so cli
// can call it on `skoed` / `skoed daemon`. Startup errors still
// log.Fatalf — they're fatal regardless of how we got here.
func runDaemon(cfgPath string) {
	// TS-DnsOverloadProtection § 4: without an operator GOMEMLIMIT, the
	// limit is 80 % of the cgroup memory limit or of MemTotal.
	memLimit := memlimit.Configure("/", os.Getenv, debug.SetMemoryLimit)
	log.Printf("runtime: GOMAXPROCS %d, GOMEMLIMIT %s", runtime.GOMAXPROCS(0), memLimit)

	node, m1Snapshot, err := cluster.LoadConfig(cfgPath)
	if err != nil {
		log.Fatalf("load config.yaml: %v", err)
	}
	if m1Snapshot != nil {
		log.Printf("detected cluster seed in config.yaml; will migrate after bootstrap")
	}

	// Decide bootstrap mode.
	hasRaft := raftStateExists(node)
	wantBootstrap := !hasRaft && node.Bootstrap.Token == ""
	suppressRaft := os.Getenv("SKOED_TEST_MODE") == "1"
	mtlsEnabled := node.Node.Cluster.MTLS.Enabled
	// M50 — with mTLS on, peers reach this node only on its peer API
	// listener, so refuse to start without an address for it.
	if mtlsEnabled && node.Node.PeerAPIAddress() == "" {
		log.Fatalf("node.cluster.peer_api_address is unset and cannot be derived from raft_address %q (raft port + 1); set it explicitly", node.Node.RaftAddress)
	}
	// Peers verify this node with its ID as TLS ServerName, which
	// "localhost" or an IP literal cannot pin: every leaf carries
	// localhost, 127.0.0.1 and ::1 as SANs. Join refuses such an ID; this
	// covers the bootstrap node, which never joins.
	if mtlsEnabled && cluster.UnpinnableNodeID(node.Node.ID) {
		log.Fatalf("node.id %q cannot be used with mTLS enabled: peers could not verify it (use a name, not \"localhost\" or an IP address)", node.Node.ID)
	}

	// M5.3 — when joining with mTLS enabled, fetch the cluster CA + a
	// freshly-signed leaf cert from the leader BEFORE cluster.New so the
	// TLS-wrapped Raft transport can bind. This does NOT consume the
	// token — the regular join (below, async) consumes it and runs
	// AddVoter once our Raft is up and reachable.
	if !hasRaft && node.Bootstrap.Token != "" && mtlsEnabled {
		if err := mtlsBootstrapFromLeader(node); err != nil {
			log.Fatalf("mtls bootstrap: %v", err)
		}
	}

	c, err := cluster.New(node, cluster.Options{
		Bootstrap:       wantBootstrap,
		SuppressRaftLog: suppressRaft,
		MTLSEnabled:     mtlsEnabled,
	})
	if err != nil {
		log.Fatalf("start cluster: %v", err)
	}
	defer c.Close()

	// Self-enrol path: kick the join in a background goroutine so HTTP
	// comes up to answer health probes while we wait for the leader to
	// AddVoter us. Runs in mTLS mode too — by the time the leader does
	// AddVoter, our Raft is already listening on TLS.
	if !hasRaft && node.Bootstrap.Token != "" {
		go func() {
			if err := joinExistingCluster(node); err != nil {
				log.Fatalf("join cluster: %v", err)
			}
		}()
	}

	// Wait for leader; for single-node bootstrap this is near-instant.
	if wantBootstrap {
		if err := c.WaitForLeader(15 * time.Second); err != nil {
			log.Fatalf("wait for leader: %v", err)
		}
		if m1Snapshot != nil {
			if err := c.ImportFromM1(*m1Snapshot); err != nil {
				log.Printf("M1 migration failed: %v", err)
			} else {
				log.Printf("M1 config migrated into bbolt")
			}
		}
		// Generate the cluster-wide secret on the bootstrap node. Joining
		// nodes pick it up automatically via Raft replication.
		if err := c.EnsureClusterSecret(); err != nil {
			log.Printf("ensure cluster secret: %v", err)
		}
		// M3: the reserved default profile + bundled DoH category seed.
		// Idempotent — re-runs every bootstrap but only mutates state once.
		if err := c.EnsureDefaultProfile(); err != nil {
			log.Printf("ensure default profile: %v", err)
		}
		if err := c.EnsureDohCategoryOnDefaultProfile(filterCats.Catalog["doh"].Bundled); err != nil {
			log.Printf("ensure DoH category: %v", err)
		}
	}

	// Prime services from the current snapshot. Fill any zero-valued knobs
	// (query log capacity, cache size, etc.) with M1 defaults so a fresh
	// cluster has the same behaviour as a fresh M1 node. Then merge the
	// node-local listen settings into the DNS config so the engine binds
	// to the right port.
	snap, err := c.Store().Snapshot()
	if err != nil {
		log.Fatalf("snapshot: %v", err)
	}
	snap.Defaults()
	mergeNodeLocal(snap, node)

	// ── M50 — node-local copy of URL blocklist content ──────────────────
	// (TS-BlocklistContentDistribution §2.2, §6). Downloads identify the
	// node to list hosts. The copies of URL lists written by a previous
	// version (domains still replicated) are written now, so the leader
	// can record their version without downloading and followers already
	// hold the same file. blSync is started with the refresh scheduler.
	filter.SetUserAgent(version, node.Node.ID)
	blCache, err := blocklistcache.Open(node.Node.DataDir)
	if err != nil {
		log.Fatalf("open blocklist cache: %v", err)
	}
	blCache.SeedLegacy(snap, false)
	var blSync *blocklistsync.Worker
	// ── end M50 ─────────────────────────────────────────────────────────

	authStore := auth.NewStore(snap.Auth)
	queryLog := dlog.New(snap.QueryLog.MaxEntries)

	var app *api.App
	// The plain DNS server is started once, by main, after startup. A
	// rebuildDNS call before that (Raft replay on a joining node) is
	// ignored: the start builds its handler from a fresh snapshot.
	var dnsServer dnsengine.ServerHolder
	var encryptedSrv *dnsengine.EncryptedServer  // populated below; closure captures by name
	var dnscryptSrv  *dnsengine.DNSCryptServer  // M8: populated below if DNSCryptPort > 0
	var dhcpMgr *dhcp.Manager                   // populated below; closure captures by name
	// M4.7: long-lived DNS cache. Survives every Raft apply (config
	// edits used to wipe the whole cache as a side effect of
	// constructing a fresh handler-and-cache pair). Allocated once
	// before rebuildDNS is called.
	var dnsCache *dnsengine.Cache
	if snap.DNS.Cache.Enabled {
		dnsCache = dnsengine.NewCache(snap.DNS.Cache.MaxEntries)
	}

	// M5.4 — blocklist refresh scheduler. Started on every node; only the
	// leader does work each tick. Declared up here so the metrics
	// constructor can read its failure counter map.
	var refreshSched *refresh.Scheduler

	// M6 — DoH/DoT resolver IP snapshot scheduler. Same pattern: started
	// on every node; only the current leader actually fetches per tick.
	// Declared up here so the metrics collector can read its counters.
	var dohSched *dohresolvers.Scheduler

	// M22 — webhook push-alert dispatcher. Declared early so rebuildDNS
	// and the refresh scheduler can reference it via closures.
	var webhookDisp *webhook.Dispatcher
	// OnDeviceNew hook of every DNS handler; nil until webhookDisp starts.
	var onDeviceNew func(string)

	// M5.1 — Prometheus exporter. Built before the App so we can pass it
	// into NewApp / buildDNSHandler. Reads cache/cluster/dhcp state via
	// callbacks because all three pointers may be reallocated after
	// boot (cache on max_entries change, dhcp manager on enable/disable).
	prom := metrics.New(metrics.Options{
		Build: metrics.BuildInfo{Version: version, Commit: commit},
		CacheStats: func() metrics.CacheSnapshot {
			if dnsCache == nil {
				return metrics.CacheSnapshot{Enabled: false}
			}
			s := dnsCache.Snapshot()
			return metrics.CacheSnapshot{
				Size: s.Size, MaxEntries: s.MaxEntries,
				Hits: s.Hits, Misses: s.Misses, Evictions: s.Evictions,
				Enabled: true,
			}
		},
		Cluster: func() metrics.ClusterSnapshot {
			servers := c.MembersFromRaftConfig()
			return metrics.ClusterSnapshot{
				IsLeader:         c.IsLeader(),
				RaftTerm:         c.Raft().CurrentTerm(),
				CommitIndex:      c.Raft().CommitIndex(),
				Members:          len(servers),
				ReachableMembers: len(servers), // best-effort; full probe lives in /cluster/health
			}
		},
		Dhcp: func() *metrics.DhcpSnapshot {
			if dhcpMgr == nil {
				return nil
			}
			last := dhcpMgr.LastPollAt()
			var age float64
			if !last.IsZero() {
				age = time.Since(last).Seconds()
			}
			originCounts := map[string]int{}
			for o, n := range dhcpMgr.OriginCounts() {
				originCounts[string(o)] = n
			}
			return &metrics.DhcpSnapshot{
				Source:          dhcpMgr.Source(),
				Leases:          len(dhcpMgr.Snapshot()),
				OriginCounts:    originCounts,
				AnomaliesOpen:   countOpenAnomalies(dhcpMgr.Anomalies()),
				LastPollAgeSecs: age,
				PollErrorsTotal: dhcpMgr.PollErrorsTotal(),
			}
		},
		Blocklists: func() []metrics.BlocklistSnapshot {
			snap, err := c.Store().Snapshot()
			if err != nil {
				return nil
			}
			var failures, fetchFailures map[string]uint64
			if refreshSched != nil {
				failures = refreshSched.PerBlocklistFailures()
			}
			if blSync != nil {
				fetchFailures = blSync.FetchFailures()
			}
			out := make([]metrics.BlocklistSnapshot, 0, len(snap.Filtering.Blocklists))
			for _, bl := range snap.Filtering.Blocklists {
				var last time.Time
				if bl.LastRefreshAt != "" {
					if t, err := time.Parse(time.RFC3339, bl.LastRefreshAt); err == nil {
						last = t
					}
				}
				out = append(out, metrics.BlocklistSnapshot{
					ID:            bl.ID,
					LastRefreshAt: last,
					Failures:      failures[bl.ID],
					// M50 — node-local copy of URL list content.
					URLContent:           bl.Source.Type == "url",
					ContentCurrent:       bl.Content != nil && blCache.Has(bl.ID, bl.Content.SHA256),
					ContentFetchFailures: fetchFailures[bl.ID],
				})
			}
			return out
		},
		DohResolvers: func() metrics.DohResolverSnapshotInfo {
			var info metrics.DohResolverSnapshotInfo
			if dohSched != nil {
				s, f := dohSched.Counters()
				info.Successes = s
				info.Failures = f
			}
			snap, err := c.CurrentDohSnapshot()
			if err == nil && snap != nil {
				info.ResolverCount = len(snap.Resolvers)
				if t, perr := time.Parse(time.RFC3339, snap.LastRefreshSuccessAt); perr == nil {
					info.LastRefreshUnix = t.Unix()
				}
			}
			return info
		},
		// TS-DnsOverloadProtection § 6.1: read at scrape time, since the
		// counter is created by dnsServer.Start below.
		OverloadRefused: func() uint64 { return overloadRefused(&dnsServer) },
		RequireAuth:     func() bool { return node.Node.API.Metrics.RequireAuth },
		AuthOK:          func(r *http.Request) bool { return app != nil && app.CheckBasicAuth(r) },
	})

	rebuildDNS := func(newCfg *config.Config) error {
		newCfg.Defaults()
		mergeNodeLocal(newCfg, node)
		// M4.7: rebuild the cache only when caching toggles on/off or
		// max_entries changes. Otherwise reuse the existing pointer so
		// hot entries survive config edits.
		if newCfg.DNS.Cache.Enabled {
			if dnsCache == nil || dnsCache.Snapshot().MaxEntries != newCfg.DNS.Cache.MaxEntries {
				dnsCache = dnsengine.NewCache(newCfg.DNS.Cache.MaxEntries)
			}
		} else {
			dnsCache = nil
		}
		if app != nil {
			app.SetDNSCache(dnsCache)
		}
		newHandler := buildDNSHandler(newCfg, app.GetFilterEng, queryLog, dhcpMgr, dnsCache, prom, onDeviceNew, app.GetBlockPageIP, app.GetBlockPageV6)
		// M4: DoH and DoT must see the same fresh handler the plain UDP/TCP
		// server is about to get — otherwise local-DNS / blocklist / SafeSearch
		// changes via the API only take effect on UDP, and DoH keeps serving
		// the boot-time handler until the process restarts.
		if encryptedSrv != nil {
			encryptedSrv.UpdateHandler(newHandler)
		}
		if dnscryptSrv != nil {
			dnscryptSrv.UpdateHandler(newHandler)
		} else if node.Node.DNS.Listen.DNSCryptPort > 0 {
			// Keys may have just landed via Raft — try to start the server now.
			if keys, kerr := c.GetDNSCryptKeys(); kerr == nil && keys != nil {
				srv, serr := dnsengine.NewDNSCryptServer(newHandler, node.Node.DNS.Listen.DNSCryptPort, keys.Config)
				if serr == nil {
					if serr = srv.Start(); serr == nil {
						dnscryptSrv = srv
						log.Printf("DNSCrypt server started on :%d (keys just replicated)", node.Node.DNS.Listen.DNSCryptPort)
					}
				}
				if serr != nil {
					log.Printf("DNSCrypt: deferred start failed: %v", serr)
				}
			}
		}
		return dnsServer.Rebuild(newCfg.DNS, newHandler)
	}

	app = api.NewApp(c, authStore, queryLog, rebuildDNS)
	app.SetBlocklistContent(blCache) // M50: before DNS starts serving
	app.SetBuildInfo(version, commit)
	app.SetDNSCache(dnsCache)
	app.SetMetrics(prom)
	app.SetMetricsRequireAuth(node.Node.API.Metrics.RequireAuth)

	// M31 — backup scheduler. Started on every node; reads backup config from
	// node-local bbolt. The scheduler is wired before the API server starts so
	// the /trigger endpoint is available immediately.
	backupSched := config.NewBackupScheduler(c.Store(), app.GetCfg, node.Node.DataDir)
	backupSched.Start()
	defer backupSched.Stop()
	app.SetBackupScheduler(backupSched)
	// M5.9.5 — public landing page + URL tester. Default ON; operator
	// flips node.api.public_landing.enabled=false to revert to the
	// admin-only posture (no unauthenticated surface beyond /health
	// and /metrics).
	app.SetPublicLandingEnabled(node.Node.API.PublicLanding.PublicLandingEnabled())

	// M3.6 — read-only DHCP integration. Node-local; each node polls its
	// own configured connector. Operators typically point every node at
	// the same central DHCP source for consistent cluster behavior.
	if node.Node.DHCP.Enabled {
		conn, err := dhcp.New(dhcp.Config{
			Kind:           node.Node.DHCP.Kind,
			URL:            node.Node.DHCP.URL,
			FilePath:       node.Node.DHCP.FilePath,
			Username:       node.Node.DHCP.Username,
			Password:       node.Node.DHCP.Password,
			RefreshSeconds: node.Node.DHCP.RefreshSeconds,
			ConfigPath:     node.Node.DHCP.ConfigPath,
			FilePathV6:     node.Node.DHCP.FilePathV6,
		})
		if err != nil {
			log.Fatalf("init DHCP connector: %v", err)
		}
		refresh := time.Duration(node.Node.DHCP.RefreshSeconds) * time.Second
		if refresh <= 0 {
			refresh = 60 * time.Second
		}
		dhcpMgr = dhcp.NewManager(conn, refresh)
		dhcpMgr.Start()
		defer dhcpMgr.Shutdown()
		app.SetDhcpManager(dhcpMgr)
		log.Printf("DHCP integration enabled (kind=%s refresh=%s)", node.Node.DHCP.Kind, refresh)
	}

	// M23.5 — built-in DHCP server (leader-owned).
	var dhcpSrv *dhcp.Server
	{
		dhcpCfg, err := c.GetDhcpServerSettings()
		if err != nil {
			log.Printf("read dhcp server settings: %v", err)
		}
		dnsListenAddr := fmt.Sprintf("127.0.0.1:%d", snap.DNS.Listen.Port)
		dhcpSrv = dhcp.NewServer(dhcpCfg, dnsListenAddr)
		if prom != nil {
			dhcpSrv.SetLeaseMetricsObserver(prom.ObserveDhcpLeaseDuration)
		}
		dhcpSrv.SetLeaseCallbacks(
			func(ip, mac, hostname string, expiresAt int64) {
				if err := c.PersistDhcpLease(ip, mac, hostname, expiresAt); err != nil {
					log.Printf("[dhcp] persist lease %s: %v", ip, err)
				}
			},
			func(ip string) {
				if err := c.DeleteDhcpLease(ip); err != nil {
					log.Printf("[dhcp] delete lease %s: %v", ip, err)
				}
			},
		)
		app.SetDhcpServer(dhcpSrv)
		if dhcpCfg.Enabled && c.IsLeader() {
			if persisted, err := c.GetDhcpLeases(); err == nil {
				l4 := make([]dhcp.Lease4, 0, len(persisted))
				for _, p := range persisted {
					l4 = append(l4, dhcp.Lease4{IP: p.IP, MAC: p.MAC, Hostname: p.Hostname, ExpiresAt: time.Unix(p.ExpiresAt, 0)})
				}
				dhcpSrv.LoadLeases(l4)
			}
			dhcpSrv.Start()
		}
		defer dhcpSrv.Stop()
	}

	// M30 — built-in DHCPv6 server (leader-owned).
	var dhcpSrv6 *dhcp.Server6
	{
		dhcp6Cfg, err := c.GetDhcp6ServerSettings()
		if err != nil {
			log.Printf("read dhcp6 server settings: %v", err)
		}
		dns6Addr := fmt.Sprintf("127.0.0.1:%d", snap.DNS.Listen.Port)
		dhcpSrv6 = dhcp.NewServer6(dhcp6Cfg, dns6Addr)
		dhcpSrv6.SetLeaseCallbacks(
			func(address, duid, hostname, profileID string, expiresAt int64) {
				if err := c.PersistDhcp6Lease(address, duid, hostname, profileID, expiresAt); err != nil {
					log.Printf("[dhcp6] persist lease %s: %v", address, err)
				}
			},
			func(address string) {
				if err := c.DeleteDhcp6Lease(address); err != nil {
					log.Printf("[dhcp6] delete lease %s: %v", address, err)
				}
			},
		)
		app.SetDhcpServer6(dhcpSrv6)
		if dhcp6Cfg.Enabled && c.IsLeader() {
			if persisted6, err := c.GetDhcp6Leases(); err == nil {
				l6 := dhcpV6LeasesFromPayloads(persisted6)
				dhcpSrv6.LoadLeases(l6)
			}
			dhcpSrv6.Start()
		}
		defer dhcpSrv6.Stop()
	}

	// Single goroutine watches leadership changes for BOTH DHCP servers.
	// One consumer per LeadershipCh — splitting across two goroutines would
	// have them race and one server miss the notification.
	go func() {
		for range c.LeadershipCh() {
			// DHCPv4
			cfg, _ := c.GetDhcpServerSettings()
			dhcpSrv.UpdateConfig(cfg)
			if cfg.Enabled && c.IsLeader() {
				if persisted, err := c.GetDhcpLeases(); err == nil {
					l4 := make([]dhcp.Lease4, 0, len(persisted))
					for _, p := range persisted {
						l4 = append(l4, dhcp.Lease4{IP: p.IP, MAC: p.MAC, Hostname: p.Hostname, ExpiresAt: time.Unix(p.ExpiresAt, 0)})
					}
					dhcpSrv.LoadLeases(l4)
				}
				dhcpSrv.Start()
			} else {
				dhcpSrv.Stop()
			}
			// DHCPv6
			cfg6, _ := c.GetDhcp6ServerSettings()
			dhcpSrv6.UpdateConfig(cfg6)
			if cfg6.Enabled && c.IsLeader() {
				if persisted6, err := c.GetDhcp6Leases(); err == nil {
					dhcpSrv6.LoadLeases(dhcpV6LeasesFromPayloads(persisted6))
				}
				dhcpSrv6.Start()
			} else {
				dhcpSrv6.Stop()
			}
		}
	}()

	// Shadow YAML writer mirrors bbolt to <data_dir>/config.yaml.
	shadow := cluster.NewShadowWriter(c, time.Second)
	shadow.Start()
	defer shadow.Stop()

	// Hourly query-log aggregator. Each query the DNS engine processes is
	// reflected here via the QueryLog's Append hook — for M2 we tee in the
	// handler. Simplest: have the aggregator pull from queryLog via Observe
	// calls wired from the DNS handler. The aggregator is started even on
	// non-leaders; it silently no-ops the commit until leadership arrives.
	lastFlushSeq, err := c.Store().LastFlushSeq(node.Node.ID)
	if err != nil {
		log.Printf("aggregator: read the last flush sequence: %v", err)
	}
	agg := dlog.NewAggregator(dlog.AggregatorConfig{
		NodeID:       node.Node.ID,
		LastFlushSeq: lastFlushSeq,
	}, c)
	agg.Start()
	defer agg.Stop()

	// Tee DNS-engine query events into the aggregator. We do this by
	// wrapping the queryLog's Append. For minimal blast radius in M2, the
	// aggregator observes by hooking into the same path the DNS handler
	// already calls.
	queryLog.SetObserver(func(e dlog.Entry) {
		agg.Observe(e.Client, e.Domain, e.Outcome)
	})

	// M5.4 — start the blocklist refresh scheduler. Started on every node;
	// only the current Raft leader actually fetches per tick. Test mode
	// drops the tick interval to 1 s so acceptance tests don't wait.
	refreshTick := 10 * time.Second
	if os.Getenv("SKOED_TEST_MODE") == "1" {
		refreshTick = time.Second
	}
	refreshSched = refresh.New(c, refresh.Options{Tick: refreshTick, Cache: blCache})
	refreshSched.Start()
	defer refreshSched.Stop()

	// ── M50 — followers copy URL list content from the leader ───────────
	// (TS-BlocklistContentDistribution §4, §5.2). The blocklist handlers
	// download through the scheduler on the leader; the sync worker runs
	// on every node with the scheduler's tick.
	app.SetBlocklistRefresher(refreshSched)
	blSync = blocklistsync.New(c, blCache, refreshTick)
	blSync.Start()
	defer blSync.Stop()
	// ── end M50 ─────────────────────────────────────────────────────────

	// M6 — start the curated DoH/DoT resolver snapshot scheduler.
	// Started on every node; only the current leader actually fetches
	// per tick. The first tick fires immediately so a fresh cluster
	// gets the bundled seed Raft-replicated within a few seconds of
	// the leader being elected (FS-DohResolverDbScheduledDailyRefresh).
	dohSched = dohresolvers.New(c, dohresolvers.Options{
		Tick:           refreshTick, // 10s prod, 1s test mode
		RefreshInterval: 24 * time.Hour,
		RequestTimeout: 20 * time.Second,
		StaleAfter:     7 * 24 * time.Hour,
	})
	dohSched.Start()
	defer dohSched.Stop()
	app.SetDohResolverScheduler(dohSched)
	app.SetDohResolverStaleAfter(7 * 24 * time.Hour)

	// M5.6 — release-feed checker. Defaults to polling GitHub releases for
	// "ashmonger/skoed". Override with SKOED_UPGRADE_FEED_URL (custom feed)
	// or SKOED_UPGRADE_GITHUB_REPO (different repo). Set either to "-" to
	// disable upgrade checks entirely.
	feedURL := os.Getenv("SKOED_UPGRADE_FEED_URL")
	githubRepo := os.Getenv("SKOED_UPGRADE_GITHUB_REPO")
	if githubRepo == "" && feedURL == "" {
		githubRepo = "ashmonger/skoed"
	}
	if feedURL == "-" {
		feedURL = ""
		githubRepo = ""
	}
	if githubRepo == "-" {
		githubRepo = ""
	}
	upgradePoll := 6 * time.Hour
	if os.Getenv("SKOED_TEST_MODE") == "1" {
		upgradePoll = 500 * time.Millisecond
	}
	upgradeChk := upgrade.New(upgrade.Options{
		CurrentVersion: version,
		FeedURL:        feedURL,
		GithubRepo:     githubRepo,
		PollInterval:   upgradePoll,
	})
	upgradeChk.Start()
	defer upgradeChk.Stop()
	app.SetUpgradeChecker(upgradeChk)

	// M22 — webhook push-alert dispatcher. Uses app.GetWebhooks() so the
	// live endpoint list is always current without needing a restart.
	webhookDisp = webhook.New(func() []config.WebhookEndpoint {
		return app.GetWebhooks()
	})

	// M22.5 — SSE broadcaster: events flow to webhook workers AND SSE clients.
	sseBroadcaster := apiSSE.NewBroadcaster()
	app.SetSSEBroadcaster(sseBroadcaster)
	webhookDisp.SetSSESink(sseBroadcaster.Publish)

	app.SetWebhookDispatcher(webhookDisp)
	webhookDisp.Start()
	defer webhookDisp.Stop()
	// Stopped before webhookDisp (defers run in reverse order), so the
	// worker never fires an event on a stopped dispatcher.
	deviceNewQueue := deviceNewHook(webhookDisp, c, prom)
	defer deviceNewQueue.Stop()
	onDeviceNew = deviceNewQueue.Notify

	// M35: pause-expiry watcher — fires filter.pause_expired when a profile
	// pause reaches its deadline. Runs only on the leader to avoid duplicate events.
	pauseWatcherCtx, pauseWatcherCancel := context.WithCancel(context.Background())
	defer pauseWatcherCancel()
	go runPauseExpiryWatcher(pauseWatcherCtx, c, webhookDisp)

	// Wire the blocklist download-failure hook so the scheduler fires the
	// blocklist.download_failed event through the dispatcher.
	refreshSched.OnDownloadFailed = func(id, name, errStr string) {
		webhookDisp.Fire(webhook.EventBlocklistDownFailed, map[string]string{
			"blocklist_id":   id,
			"blocklist_name": name,
			"error":          errStr,
		})
	}

	// M4.6 — optional HTTPS for the management API. When disabled (the
	// default), behaviour is identical to M1-M3: plain HTTP on api_address.
	apiTLSOpts := api.TLSOptions{Enabled: node.Node.API.TLS.Enabled}
	if apiTLSOpts.Enabled {
		apiTLSOpts.Mode = node.Node.API.TLS.Mode
		if apiTLSOpts.Mode == "" {
			apiTLSOpts.Mode = "single_port"
		}
		apiTLSOpts.HTTPSAddress = node.Node.API.TLS.HTTPSAddress
		apiTLSOpts.HSTS = node.Node.API.TLS.HSTS
		// Reuse the same cert skoed uses for DoH/DoT. EnsureSelfSignedCert
		// generates one on first boot if neither cert_file nor ACME is set.
		certFile, keyFile, err := dnsengine.EnsureSelfSignedCert(
			node.Node.DataDir,
			node.Node.DNS.TLS.CertFile,
			node.Node.DNS.TLS.KeyFile,
			node.Node.ID,
		)
		if err != nil {
			log.Fatalf("prepare API TLS cert: %v", err)
		}
		apiTLSOpts.CertFile = certFile
		apiTLSOpts.KeyFile = keyFile
	}
	apiSrv := api.NewServerWithTLS(app, apiTLSOpts)
	if err := apiSrv.Start(); err != nil {
		log.Fatalf("start api server: %v", err)
	}
	if apiTLSOpts.Enabled {
		log.Printf("management API listening on %s (HTTPS mode=%s hsts=%v)",
			node.Node.APIAddress, apiTLSOpts.Mode, apiTLSOpts.HSTS)
		if apiTLSOpts.Mode == "dual_port" && apiTLSOpts.HTTPSAddress != "" {
			log.Printf("management API HTTPS listening on %s", apiTLSOpts.HTTPSAddress)
		}
	} else {
		log.Printf("management API listening on %s", node.Node.APIAddress)
	}

	// ── M50: peer API listener (TS-EncryptedClusterMesh, "Internal API") ──
	// With mTLS on, peers reach this node's API router on a second listener
	// that requires a client certificate signed by the cluster CA; the main
	// listener then refuses the cluster secret.
	var peerSrv *api.PeerServer
	if c.MTLSEnabled() {
		peerTLS, err := c.PeerServerTLSConfig()
		if err != nil {
			log.Fatalf("peer API TLS config: %v", err)
		}
		peerSrv, err = api.StartPeerServer(app, c.PeerAPIAddress(), peerTLS)
		if err != nil {
			log.Fatalf("start peer API server: %v", err)
		}
		log.Printf("peer API listening on %s (cluster mTLS)", peerSrv.Addr())
	}
	// ── end M50 peer API listener ──

	// The boot handler is built here, from a fresh snapshot, once app,
	// dhcpMgr and webhookDisp are assigned. A handler built by an earlier
	// rebuildDNS could hold a nil app or dhcpMgr.
	dnsCfg, err := dnsServer.Start(func() (config.DNSConfig, *dnsengine.Handler, error) {
		bootSnap, err := c.Store().Snapshot()
		if err != nil {
			return config.DNSConfig{}, nil, err
		}
		bootSnap.Defaults()
		mergeNodeLocal(bootSnap, node)
		handler := buildDNSHandler(bootSnap, app.GetFilterEng, queryLog, dhcpMgr, dnsCache, prom, onDeviceNew, app.GetBlockPageIP, app.GetBlockPageV6)
		return bootSnap.DNS, handler, nil
	})
	if err != nil {
		log.Fatalf("start dns server: %v", err)
	}
	log.Printf("DNS server listening on :%d (mode=%s)", dnsCfg.Listen.Port, dnsCfg.Mode)

	// TS-DnsOverloadProtection § 6.2: one log line per minute while the
	// node refuses queries for overload.
	overloadCtx, stopOverloadLog := context.WithCancel(context.Background())
	defer stopOverloadLog()
	overloadTicker := time.NewTicker(60 * time.Second)
	defer overloadTicker.Stop()
	go metrics.RunOverloadLog(overloadCtx, overloadTicker.C,
		func() uint64 { return overloadRefused(&dnsServer) },
		func() int { return overloadCapacityQPS(app) },
		log.Printf)

	// M26 — block page HTTP server. Started when block_policy="redirect".
	bpCfg := snap.Filtering.BlockPage
	bpSrv := blockpage.New(blockpage.Config{
		Title:        bpCfg.Title,
		Message:      bpCfg.Message,
		ContactEmail: bpCfg.ContactEmail,
	})
	app.SetBlockPageServer(bpSrv)
	if snap.Filtering.BlockPolicy == "redirect" {
		bpPort := bpCfg.Port
		if bpPort == 0 {
			bpPort = 8053
		}
		addr := fmt.Sprintf(":%d", bpPort)
		if err := bpSrv.Start(addr); err != nil {
			log.Printf("block page server: %v", err)
		} else {
			log.Printf("block page server listening on %s", addr)
		}
	}
	defer bpSrv.Stop()

	// M4/M8: encrypted DNS listeners (DoH/DoT/DoH3). All share a single TLS cert.
	// A port at 0 disables that transport; all at 0 skips EncryptedServer.
	var acmeMgr *dnsengine.AcmeManager
	if snap.DNS.Listen.DoHPort > 0 || snap.DNS.Listen.DoTPort > 0 || node.Node.DNS.Listen.DoH3Port > 0 {
		// Always materialise the self-signed cert: it's the ACME fallback
		// AND it's what serves DoH during the first-boot window before
		// autocert finishes issuing.
		certFile, keyFile, err := dnsengine.EnsureSelfSignedCert(
			node.Node.DataDir,
			node.Node.DNS.TLS.CertFile,
			node.Node.DNS.TLS.KeyFile,
			node.Node.ID,
		)
		if err != nil {
			log.Fatalf("prepare TLS cert: %v", err)
		}

		// ACME wrapper — when enabled, autocert manages the live cert.
		// Start the HTTP-01 challenge listener BEFORE the DoH/DoT
		// listeners so the very first cert request (lazy on handshake)
		// can complete the challenge.
		if acme := node.Node.DNS.TLS.Acme; acme != nil && acme.Enabled {
			acmeMgr, err = dnsengine.NewAcmeManager(dnsengine.AcmeConfig{
				Enabled:           true,
				Email:             acme.Email,
				Domains:           acme.Domains,
				DirectoryURL:      acme.DirectoryURL,
				HTTPChallengePort: acme.HTTPChallengePort,
				CacheDir:          filepath.Join(node.Node.DataDir, "tls", "acme-cache"),
				FallbackCertFile:  certFile,
				FallbackKeyFile:   keyFile,
			})
			if err != nil {
				log.Fatalf("init ACME: %v", err)
			}
			if err := acmeMgr.Start(); err != nil {
				log.Fatalf("start ACME HTTP-01 listener: %v", err)
			}
			log.Printf("ACME enabled (directory=%s domains=%v http=%s)",
				acmeDirectoryLabel(acme.DirectoryURL), acme.Domains, acmeMgr.Addr())
		}

		encryptedSrv, err = dnsengine.NewEncryptedServer(
			buildDNSHandler(snap, app.GetFilterEng, queryLog, dhcpMgr, dnsCache, prom, onDeviceNew, app.GetBlockPageIP, app.GetBlockPageV6),
			snap.DNS.Listen.DoHPort,
			snap.DNS.Listen.DoTPort,
			node.Node.DNS.Listen.DoH3Port,
			certFile, keyFile,
			acmeMgr,
		)
		if err != nil {
			log.Fatalf("build encrypted DNS server: %v", err)
		}
		if err := encryptedSrv.Start(); err != nil {
			log.Fatalf("start encrypted DNS server: %v", err)
		}
		certLabel := certFile
		if acmeMgr != nil {
			certLabel = "ACME-managed"
		}
		if snap.DNS.Listen.DoHPort > 0 {
			log.Printf("DoH server listening on :%d (cert=%s)", snap.DNS.Listen.DoHPort, certLabel)
		}
		if snap.DNS.Listen.DoTPort > 0 {
			log.Printf("DoT server listening on :%d (cert=%s)", snap.DNS.Listen.DoTPort, certLabel)
		}
		if node.Node.DNS.Listen.DoH3Port > 0 {
			log.Printf("DoH3 (HTTP/3) server listening on :%d (cert=%s)", node.Node.DNS.Listen.DoH3Port, certLabel)
		}
	}

	// M8: DNSCrypt v2 listener. Requires a keypair already replicated in Raft.
	// If no keypair exists yet the leader will generate one on its next rotation
	// tick; the server starts once the keys land via rebuildDNS.
	// Guard: rebuildDNS may have already started the server during Raft state
	// machine replay that ran before this startup path (e.g. a joining follower
	// receiving keys via replication before reaching this point). Skip startup
	// to avoid binding the same port twice.
	if node.Node.DNS.Listen.DNSCryptPort > 0 {
		if dnscryptSrv == nil {
			if keys, kerr := c.GetDNSCryptKeys(); kerr == nil && keys != nil {
				dnscryptSrv, err = dnsengine.NewDNSCryptServer(
					buildDNSHandler(snap, app.GetFilterEng, queryLog, dhcpMgr, dnsCache, prom, onDeviceNew, app.GetBlockPageIP, app.GetBlockPageV6),
					node.Node.DNS.Listen.DNSCryptPort,
					keys.Config,
				)
				if err != nil {
					log.Fatalf("build DNSCrypt server: %v", err)
				}
				if err := dnscryptSrv.Start(); err != nil {
					log.Fatalf("start DNSCrypt server: %v", err)
				}
				log.Printf("DNSCrypt server listening on :%d", node.Node.DNS.Listen.DNSCryptPort)
			} else {
				log.Printf("DNSCrypt: no keypair yet — server will start after leader generates keys")
			}
		}

		// M8: Leader-only key rotation ticker. Generates the initial keypair
		// (first boot) and rotates it when it approaches expiry.
		certTTL := time.Duration(node.Node.DNS.DNSCrypt.CertTTLHours) * time.Hour
		if certTTL <= 0 {
			certTTL = 24 * 365 * time.Hour // default 1 year (matches ameshkov/dnscrypt default)
		}
		go runDNSCryptKeyRotation(c, certTTL)
	}

	log.Printf("skoed M2 node %q ready (raft=%s)", node.Node.ID, node.Node.RaftAddress)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("shutting down…")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := apiSrv.Shutdown(ctx); err != nil {
		log.Printf("api shutdown: %v", err)
	}
	if peerSrv != nil {
		if err := peerSrv.Shutdown(ctx); err != nil {
			log.Printf("peer api shutdown: %v", err)
		}
	}
	dnsServer.Shutdown()
	if encryptedSrv != nil {
		encryptedSrv.Shutdown()
	}
	if dnscryptSrv != nil {
		dnscryptSrv.Shutdown()
	}
	if acmeMgr != nil {
		acmeMgr.Shutdown()
	}
	log.Println("done")
}

// acmeDirectoryLabel returns the directory URL or "Let's Encrypt (production)"
// when empty — just for the startup log line.
func acmeDirectoryLabel(url string) string {
	if url == "" {
		return "Let's Encrypt (production)"
	}
	return url
}

// countOpenAnomalies returns the number of unacknowledged anomalies in
// the slice. Used by the M5.1 dhcp_anomalies_open gauge.
func countOpenAnomalies(anomalies []dhcp.Anomaly) int {
	n := 0
	for _, a := range anomalies {
		if a.AcknowledgedAt == nil {
			n++
		}
	}
	return n
}

// mtlsBootstrapFromLeader POSTs the join token to the leader's pre-Raft
// mTLS bootstrap endpoint and writes the returned CA + leaf to disk.
// Runs synchronously BEFORE cluster.New so the TLS-wrapped Raft
// transport has its keypair on disk at bind time.
//
// The leader validates the token but does NOT consume it; the regular
// /api/v1/cluster/join call (kicked off post-cluster.New) consumes the
// token and runs AddVoter once our Raft is up.
func mtlsBootstrapFromLeader(node *cluster.NodeYAML) error {
	b, err := cluster.FetchMTLSBundle(node.Bootstrap.LeaderAddress, node.Bootstrap.Token, node.Node.ID)
	if err != nil {
		return err
	}
	if err := cluster.InstallMTLSBundle(node.Node.DataDir, b); err != nil {
		return err
	}
	log.Printf("mTLS bundle from %s persisted under %s", node.Bootstrap.LeaderAddress, cluster.MtlsDir(node.Node.DataDir))
	return nil
}

// mergeNodeLocal overlays the node-local DNS listen settings onto a
// cluster-replicated config snapshot. The cluster never replicates listen
// ports because they're host-specific.
func mergeNodeLocal(cfg *config.Config, node *cluster.NodeYAML) {
	cfg.DNS.Listen = config.ListenConfig{
		Port:    node.Node.DNS.Listen.Port,
		IPv4:    node.Node.DNS.Listen.IPv4,
		IPv6:    node.Node.DNS.Listen.IPv6,
		DoHPort: node.Node.DNS.Listen.DoHPort,
		DoTPort: node.Node.DNS.Listen.DoTPort,
	}
}

// fileExists is a tiny helper used by the M1-migration and bootstrap probes.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// raftStateExists returns true when this node has already participated in a
// Raft cluster (so the binary should NOT bootstrap a new one).
func raftStateExists(node *cluster.NodeYAML) bool {
	for _, p := range []string{cluster.RaftLogPath, "raft/raft-stable.bolt"} {
		if fi, err := os.Stat(node.DataPath(p)); err == nil && fi.Size() > 0 {
			return true
		}
	}
	return false
}

// joinExistingCluster runs the self-enrolment flow on a fresh node with a
// bootstrap token. It posts to <leader>/api/v1/cluster/join with our identity
// and the token. The leader validates the token via Raft, then AddVoter's us.
// Once Raft replication completes the FSM will catch up and the node serves
// traffic.
//
// We retry briefly to tolerate the leader not being immediately reachable
// when the joining node boots faster than the leader.
func joinExistingCluster(node *cluster.NodeYAML) error {
	self := cluster.LocalMemberUpdate(node)
	body, err := json.Marshal(map[string]any{
		"token":            node.Bootstrap.Token,
		"node_id":          node.Node.ID,
		"raft_address":     node.Node.RaftAddress,
		"api_address":      node.Node.APIAddress,
		"peer_api_address": self.PeerAPIAddress,
		"capabilities":     self.Capabilities,
	})
	if err != nil {
		return err
	}

	url := node.Bootstrap.LeaderAddress + "/api/v1/cluster/join"
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			time.Sleep(500 * time.Millisecond)
			continue
		}
		buf, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			log.Printf("enrolled into cluster via %s (response: %s)", node.Bootstrap.LeaderAddress, string(buf))
			return nil
		}
		// 403 / 4xx → token rejected; abort.
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return fmt.Errorf("join rejected (status %d): %s", resp.StatusCode, string(buf))
		}
		// 5xx → retry; leader might be re-electing.
		lastErr = fmt.Errorf("join status %d: %s", resp.StatusCode, string(buf))
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("join cluster: %w", lastErr)
}

// runDNSCryptKeyRotation is a leader-only goroutine that generates the initial
// DNSCrypt keypair on first boot and rotates it when it is within 10% of its
// TTL from expiry. All nodes converge via Raft — only the leader writes.
//
// The first check runs immediately (with a short retry loop until this node is
// elected leader) so fresh single-node deployments get a keypair without
// waiting the full hour for the first tick.
func runDNSCryptKeyRotation(c *cluster.Cluster, certTTL time.Duration) {
	// Initial fast-path: wait up to 30s for leadership, then generate if missing.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if c.IsLeader() {
			dnscryptRotateOnce(c, certTTL)
			break
		}
		time.Sleep(500 * time.Millisecond)
	}

	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		if !c.IsLeader() {
			continue
		}
		dnscryptRotateOnce(c, certTTL)
	}
}

// dnscryptRotateOnce generates a new DNSCrypt keypair if none exists or if
// the existing one is within 10% of its TTL from expiry.
func dnscryptRotateOnce(c *cluster.Cluster, certTTL time.Duration) {
	keys, err := c.GetDNSCryptKeys()
	if err != nil {
		log.Printf("DNSCrypt rotation: read keys: %v", err)
		return
	}
	now := time.Now()
	needsNew := keys == nil ||
		now.After(keys.ExpiresAt.Add(-certTTL/10)) // rotate in last 10% of TTL
	if !needsNew {
		return
	}
	rc, genErr := dnscrypt.GenerateResolverConfig(
		"2.dnscrypt-cert."+c.Node().Node.ID, nil,
	)
	if genErr != nil {
		log.Printf("DNSCrypt rotation: generate config: %v", genErr)
		return
	}
	rc.CertificateTTL = certTTL
	cfgJSON, mErr := json.Marshal(rc)
	if mErr != nil {
		log.Printf("DNSCrypt rotation: marshal config: %v", mErr)
		return
	}
	newKeys := cluster.DNSCryptKeys{
		Config:    string(cfgJSON),
		CreatedAt: now,
		ExpiresAt: now.Add(certTTL),
	}
	if sErr := c.SetDNSCryptKeys(newKeys); sErr != nil {
		log.Printf("DNSCrypt rotation: replicate keys: %v", sErr)
		return
	}
	log.Printf("DNSCrypt keypair rotated (expires %s)", newKeys.ExpiresAt.Format(time.RFC3339))
}

// deviceNewHook returns the queue behind HandlerConfig.OnDeviceNew. Its
// worker forwards each queued client IP to the dispatcher's deduplication
// path and persists it to the new-dynamic-client alert list (M35), off the
// DNS path and one IP at a time. IPs dropped because the queue is full are
// counted in skoed_device_new_dropped_total. disp must not be nil.
func deviceNewHook(disp *webhook.Dispatcher, clu *cluster.Cluster, m *metrics.Metrics) *dnsengine.DeviceNewQueue {
	return dnsengine.NewDeviceNewQueue(func(clientIP string) {
		disp.NotifyDeviceNew(clientIP)
		if clu != nil {
			clu.TrackNewDynamicClient(clientIP, time.Now())
		}
	}, m.ObserveDeviceNewDropped)
}

// runPauseExpiryWatcher polls all profiles every 5 seconds and fires a
// filter.pause_expired webhook when a per-profile pause deadline passes.
// Runs until ctx is cancelled (on shutdown). A panic in one tick is recovered
// and logged so it can never crash the DNS/DHCP-serving process; only the
// leader fires events, to avoid one event per node.
func runPauseExpiryWatcher(ctx context.Context, clu *cluster.Cluster, disp *webhook.Dispatcher) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("pause-expiry watcher panicked (recovered): %v", r)
		}
	}()

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	// Track which profiles we already fired an expiry event for, to avoid
	// re-firing until the pause is set again.
	fired := make(map[string]time.Time)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if !clu.IsLeader() {
			continue // only the leader fires, to avoid duplicate events per node
		}
		snap, err := clu.Store().Snapshot()
		if err != nil {
			continue
		}
		now := time.Now()
		for _, p := range snap.Profiles {
			if p.Pause == nil || p.Pause.ResumesAt.IsZero() {
				delete(fired, p.ID)
				continue
			}
			if now.After(p.Pause.ResumesAt) {
				if t, ok := fired[p.ID]; ok && t.Equal(p.Pause.ResumesAt) {
					continue // already fired for this exact pause
				}
				fired[p.ID] = p.Pause.ResumesAt
				disp.Fire(webhook.EventFilterPauseExpired, map[string]any{
					"profile_id": p.ID,
					"expired_at": p.Pause.ResumesAt,
				})
			}
		}
	}
}

// dhcpV6LeasesFromPayloads converts Raft-persisted DHCPv6 lease payloads to
// the in-memory Lease6 slice used by Server6.LoadLeases.
func dhcpV6LeasesFromPayloads(payloads []cluster.Dhcp6ServerLeaseUpsertPayload) []dhcp.Lease6 {
	out := make([]dhcp.Lease6, 0, len(payloads))
	for _, p := range payloads {
		out = append(out, dhcp.Lease6{
			Address:   p.Address,
			DUID:      p.DUID,
			Hostname:  p.Hostname,
			ProfileID: p.ProfileID,
			ExpiresAt: time.Unix(p.ExpiresAt, 0),
		})
	}
	return out
}
