// Acceptance tests for the filtering engine.
//
// FSIDs covered:
//   FS-DomainBlockingNxdomain, FS-DomainBlockingNull, FS-DomainBlockingNodata,
//   FS-DomainBlockingSubdomain, FS-DomainBlockingNotBlocked,
//   FS-DomainBlockingPerBlocklistPolicyOverridesGlobal,
//   FS-BlockPolicyConfigurationGlobalDefault, FS-BlockPolicyConfigurationPerBlocklist,
//   FS-BlockPolicyConfigurationChangeGlobal, FS-BlockPolicyConfigurationPerBlocklistReset,
//   FS-BlocklistAddManual, FS-BlocklistRemove, FS-BlocklistDisable, FS-BlocklistEnable,
//   FS-BlocklistRefresh (skipped: requires network), FS-BlocklistAddFromUrl (skipped: requires network),
//   FS-BlocklistParseHostsFormat, FS-BlocklistParseAskoedFormat, FS-BlocklistStats,
//   FS-BlocklistWildcardEntry,
//   FS-BlocklistParseAskoedFormat and FS-BlocklistRemove on URL lists
//   (TestBlocklistAutoFormatAdblockHeader ← 1-node cluster,
//   TestBlocklistRemoveDeletesCopyOnEveryNode and
//   TestBlocklistRemoveThenRestartDoesNotCopy ← 3-node),
//   FS-AllowlistAddDomain, FS-AllowlistOverridesBlocklist, FS-AllowlistRemoveDomain,
//   FS-AllowlistWildcardEntry, FS-AllowlistDoesNotAffectUnblockedDomains

package acceptance

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// ── Domain blocking ───────────────────────────────────────────────────────

// FS-DomainBlockingNxdomain
func TestDomainBlockingNXDOMAIN(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "")

	r := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeNameError)
}

// FS-DomainBlockingNull
func TestDomainBlockingNULL(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "null")

	r := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeSuccess)
	assertAnswerA(t, r, "0.0.0.0")
}

// FS-DomainBlockingNodata
func TestDomainBlockingNODATA(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "nodata")

	r := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeSuccess)
	assertNoAnswer(t, r)
}

// FS-DomainBlockingSubdomain
// A subdomain query for a domain on the blocklist is blocked.
func TestDomainBlockingSubdomain(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"tracker.example.com"}, "")

	r := dnsQuery(t, n.DNSAddr, "deep.sub.tracker.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeNameError)
}

// FS-DomainBlockingNotBlocked
// A domain not on any blocklist is resolved normally.
func TestDomainNotBlocked(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "")

	r := dnsQuery(t, n.DNSAddr, "safe.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeSuccess)
	assertAnswerA(t, r, "93.184.216.34")
}

// FS-DomainBlockingPerBlocklistPolicyOverridesGlobal
// A per-blocklist policy (NULL) overrides the global default (NXDOMAIN).
func TestPerBlocklistPolicyOverridesGlobal(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "null")

	r := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeSuccess)
	assertAnswerA(t, r, "0.0.0.0")
}

// ── Block policy configuration ────────────────────────────────────────────

// FS-BlockPolicyConfigurationGlobalDefault
func TestBlockPolicyGlobalDefault(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "")

	r := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeNameError)
}

// FS-BlockPolicyConfigurationPerBlocklist
// Setting a per-blocklist policy does not affect other blocklists.
func TestBlockPolicyPerBlocklistIsolation(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads-null", []string{"ads.example.com"}, "null")
	addInlineBlocklist(t, n, "malware-nxdomain", []string{"malware.example.com"}, "")

	// ads list uses NULL
	rAds := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, rAds, dns.RcodeSuccess)
	assertAnswerA(t, rAds, "0.0.0.0")

	// malware list inherits global NXDOMAIN
	rMalware := dnsQuery(t, n.DNSAddr, "malware.example.com", dns.TypeA)
	assertRcode(t, rMalware, dns.RcodeNameError)
}

// FS-BlockPolicyConfigurationChangeGlobal
// Changing the global block policy via PATCH /api/v1/settings takes effect.
func TestBlockPolicyChangeGlobal(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "")

	// Verify NXDOMAIN initially
	r1 := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r1, dns.RcodeNameError)

	// Change to NODATA
	resp := n.apiDo(t, "PATCH", "/api/v1/settings", mustJSON(t, map[string]any{
		"filtering": map[string]string{"block_policy": "nodata"},
	}))
	assertStatus(t, resp, http.StatusOK)

	// Now expect NODATA
	r2 := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r2, dns.RcodeSuccess)
	assertNoAnswer(t, r2)
}

// FS-BlockPolicyConfigurationPerBlocklistReset
// Removing a per-blocklist policy causes it to inherit the global default.
func TestBlockPolicyPerBlocklistReset(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "null")

	// Verify NULL initially
	r1 := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertAnswerA(t, r1, "0.0.0.0")

	// Reset per-blocklist policy to inherit global
	resp := n.apiDo(t, "PATCH", "/api/v1/blocklists/ads", mustJSON(t, map[string]any{
		"block_policy": "",
	}))
	assertStatus(t, resp, http.StatusOK)

	// Now inherits NXDOMAIN
	r2 := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r2, dns.RcodeNameError)
}

// ── Blocklist management ──────────────────────────────────────────────────

// FS-BlocklistAddManual
func TestBlocklistAddManual(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})

	resp := n.apiDo(t, "POST", "/api/v1/blocklists", mustJSON(t, map[string]any{
		"id":     "custom",
		"name":   "Custom",
		"source": map[string]string{"type": "inline"},
		"domains": []string{"malware.example.com"},
	}))
	assertStatus(t, resp, http.StatusCreated)

	r := dnsQuery(t, n.DNSAddr, "malware.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeNameError)
}

// FS-BlocklistRemove
func TestBlocklistRemove(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "")

	// Confirm blocked
	r1 := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r1, dns.RcodeNameError)

	// Delete the blocklist
	resp := n.apiDo(t, "DELETE", "/api/v1/blocklists/ads", "")
	assertStatus(t, resp, http.StatusNoContent)

	// Now resolved normally
	r2 := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r2, dns.RcodeSuccess)
	assertAnswerA(t, r2, "93.184.216.34")
}

// FS-BlocklistDisable
func TestBlocklistDisable(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "")

	resp := n.apiDo(t, "PATCH", "/api/v1/blocklists/ads", mustJSON(t, map[string]any{
		"enabled": false,
	}))
	assertStatus(t, resp, http.StatusOK)

	r := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeSuccess)
	assertAnswerA(t, r, "93.184.216.34")
}

// FS-BlocklistEnable
func TestBlocklistEnable(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"ads.example.com"}, "")

	// Disable first
	n.apiDo(t, "PATCH", "/api/v1/blocklists/ads", mustJSON(t, map[string]any{"enabled": false}))

	// Re-enable
	resp := n.apiDo(t, "PATCH", "/api/v1/blocklists/ads", mustJSON(t, map[string]any{"enabled": true}))
	assertStatus(t, resp, http.StatusOK)

	r := dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeNameError)
}

// FS-BlocklistParseHostsFormat
// A blocklist in hosts file format is parsed correctly (IPs are ignored, domains extracted).
func TestBlocklistParseHostsFormat(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})

	// Hosts file format: "0.0.0.0 domain" — the IPs should not be treated as blocked domains
	resp := n.apiDo(t, "POST", "/api/v1/blocklists", mustJSON(t, map[string]any{
		"id":   "hosts-format",
		"name": "Hosts",
		"source": map[string]string{
			"type":   "inline",
			"format": "hosts",
		},
		"domains": []string{
			"0.0.0.0 ads.example.com",
			"127.0.0.1 tracker.example.org",
		},
	}))
	assertStatus(t, resp, http.StatusCreated)

	// Domains are blocked
	assertRcode(t, dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA), dns.RcodeNameError)
	assertRcode(t, dnsQuery(t, n.DNSAddr, "tracker.example.org", dns.TypeA), dns.RcodeNameError)

	// The IPs themselves are not blocked
	r := dnsQuery(t, n.DNSAddr, "0.0.0.0", dns.TypeA)
	if r.Rcode == dns.RcodeNameError {
		t.Fatal("the IP address 0.0.0.0 should not be treated as a blocked domain")
	}
}

// FS-BlocklistParseAskoedFormat
// A blocklist in AdBlock/ABP format is parsed correctly (comment lines ignored).
func TestBlocklistParseAskoedFormat(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})

	resp := n.apiDo(t, "POST", "/api/v1/blocklists", mustJSON(t, map[string]any{
		"id":   "askoed-format",
		"name": "AdBlock",
		"source": map[string]string{
			"type":   "inline",
			"format": "askoed",
		},
		"domains": []string{
			"||ads.example.com^",
			"! this is a comment",
			"||tracker.example.org^",
		},
	}))
	assertStatus(t, resp, http.StatusCreated)

	assertRcode(t, dnsQuery(t, n.DNSAddr, "ads.example.com", dns.TypeA), dns.RcodeNameError)
	assertRcode(t, dnsQuery(t, n.DNSAddr, "tracker.example.org", dns.TypeA), dns.RcodeNameError)
}

// FS-BlocklistStats
// The blocklist list endpoint returns domain count and metadata.
func TestBlocklistStats(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
	})
	addInlineBlocklist(t, n, "ads", []string{"a.example.com", "b.example.com", "c.example.com"}, "")

	resp := n.apiDo(t, "GET", "/api/v1/blocklists", "")
	assertStatus(t, resp, http.StatusOK)

	var lists []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&lists); err != nil {
		t.Fatalf("decode blocklists: %v", err)
	}
	resp.Body.Close()

	var found map[string]any
	for _, l := range lists {
		if l["id"] == "ads" {
			found = l
			break
		}
	}
	if found == nil {
		t.Fatal("blocklist 'ads' not found in list response")
	}
	count, ok := found["domain_count"].(float64)
	if !ok || int(count) != 3 {
		t.Fatalf("expected domain_count=3, got %v", found["domain_count"])
	}
}

// FS-BlocklistWildcardEntry
// A wildcard entry *.example.com blocks the apex and all subdomains.
func TestBlocklistWildcardEntry(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "custom", []string{"*.ads.example.com"}, "")

	for _, domain := range []string{
		"ads.example.com",
		"sub.ads.example.com",
		"deep.sub.ads.example.com",
	} {
		t.Run(domain, func(t *testing.T) {
			r := dnsQuery(t, n.DNSAddr, domain, dns.TypeA)
			assertRcode(t, r, dns.RcodeNameError)
		})
	}

	// A sibling domain must not be blocked
	r := dnsQuery(t, n.DNSAddr, "other.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeSuccess)
}

// ── Allowlist management ──────────────────────────────────────────────────

// FS-AllowlistAddDomain / FS-AllowlistOverridesBlocklist
func TestAllowlistOverridesBlocklist(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"allowed-but-blocked.example.com"}, "")

	// Verify it's initially blocked
	assertRcode(t, dnsQuery(t, n.DNSAddr, "allowed-but-blocked.example.com", dns.TypeA), dns.RcodeNameError)

	// Add to allowlist
	resp := n.apiDo(t, "POST", "/api/v1/allowlist", mustJSON(t, map[string]string{
		"domain": "allowed-but-blocked.example.com",
	}))
	assertStatus(t, resp, http.StatusCreated)

	// Now resolves normally
	r := dnsQuery(t, n.DNSAddr, "allowed-but-blocked.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeSuccess)
	assertAnswerA(t, r, "93.184.216.34")
}

// FS-AllowlistRemoveDomain
func TestAllowlistRemove(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"allowed-but-blocked.example.com"}, "")

	n.apiDo(t, "POST", "/api/v1/allowlist", mustJSON(t, map[string]string{
		"domain": "allowed-but-blocked.example.com",
	}))

	// Remove from allowlist
	resp := n.apiDo(t, "DELETE", fmt.Sprintf("/api/v1/allowlist/%s", "allowed-but-blocked.example.com"), "")
	assertStatus(t, resp, http.StatusNoContent)

	// Domain is blocked again
	r := dnsQuery(t, n.DNSAddr, "allowed-but-blocked.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeNameError)
}

// FS-AllowlistWildcardEntry
// A wildcard allowlist entry *.example.com overrides blocklist for apex and all subdomains.
func TestAllowlistWildcardEntry(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
		BlockPolicy:       "nxdomain",
	})
	addInlineBlocklist(t, n, "ads", []string{"*.safe.example.com"}, "")

	// Add wildcard to allowlist
	resp := n.apiDo(t, "POST", "/api/v1/allowlist", mustJSON(t, map[string]string{
		"domain": "*.safe.example.com",
	}))
	assertStatus(t, resp, http.StatusCreated)

	for _, domain := range []string{
		"safe.example.com",
		"sub.safe.example.com",
		"deep.sub.safe.example.com",
	} {
		t.Run(domain, func(t *testing.T) {
			r := dnsQuery(t, n.DNSAddr, domain, dns.TypeA)
			assertRcode(t, r, dns.RcodeSuccess)
			assertAnswerA(t, r, "93.184.216.34")
		})
	}
}

// FS-AllowlistDoesNotAffectUnblockedDomains
func TestAllowlistDoesNotAffectUnblockedDomains(t *testing.T) {
	t.Parallel()
	upstream := startFakeUpstream(t, fakeUpstreamReturnsA("93.184.216.34"))
	n := startNode(t, NodeConfig{
		Mode:              "forwarding",
		UpstreamResolvers: []string{upstream},
	})

	n.apiDo(t, "POST", "/api/v1/allowlist", mustJSON(t, map[string]string{
		"domain": "safe.example.com",
	}))

	r := dnsQuery(t, n.DNSAddr, "safe.example.com", dns.TypeA)
	assertRcode(t, r, dns.RcodeSuccess)
	assertAnswerA(t, r, "93.184.216.34")
}

// ── URL blocklists: auto format and removal ──────────────────────────────

// oisdHead is the start of https://big.oisd.nl, a list in Adblock Plus
// format: an "[Adblock Plus]" header, "!" comments, then "||domain^" rules.
var oisdHead = []string{
	"[Adblock Plus]",
	"! Version: 202612020101",
	"! Title: oisd big",
	"! Description: Block Ads, (Mobile) App Ads, Tracking, CryptoJacking, Homograph attacks, Malware, Phishing, Scam",
	"! Syntax: AdBlock",
	"! Entries: 3",
	"! Last modified: 2026-12-02T01:01:01+0000",
	"! Expires: 1 hours",
	"! Homepage: https://oisd.nl",
	"",
	"||ads.oisd-sample.test^",
	"||tracker.oisd-sample.test^",
	"||" + bcdTracker + "^",
}

// @fsid:FS-BlocklistAddFromUrl
// @fsid:FS-BlocklistParseAskoedFormat
// A URL list in Adblock Plus format downloaded in the "auto" format loads
// its rules and nothing from its header or comment lines.
func TestBlocklistAutoFormatAdblockHeader(t *testing.T) {
	t.Parallel()
	ls := startListServer(t, oisdHead)
	c := startClusterWithEnv(t, 1, bcdEnv)
	n := c.Leader(t)

	resp := n.apiDo(t, http.MethodPost, "/api/v1/blocklists", mustJSON(t, map[string]any{
		"id":           "oisd",
		"name":         "OISD sample",
		"enabled":      true,
		"block_policy": "null",
		"source":       map[string]string{"type": "url", "url": ls.URL, "format": "auto"},
	}))
	if body := readBody(t, resp); resp.StatusCode != http.StatusCreated {
		t.Fatalf("create URL blocklist: status %d, body %s", resp.StatusCode, body)
	}

	waitFor(t, 30*time.Second, func() bool {
		v, ok := getBlocklist(t, n, "oisd")
		return ok && v.ContentSHA256 != ""
	}, "list %q not downloaded", "oisd")
	if v, _ := getBlocklist(t, n, "oisd"); v.DomainCount != 3 {
		t.Errorf("domain_count %d, want 3 (the three rules, no header or comment line)", v.DomainCount)
	}
	if !isBlocked(t, n, bcdTracker) {
		t.Errorf("%s is not blocked", bcdTracker)
	}
}

// blRemoveCopyGone reports whether n holds no file for list id.
func blRemoveCopyGone(t *testing.T, n *ClusterNode, id string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(n.DataDir, "blocklists", id+".list"))
	return os.IsNotExist(err)
}

// blRemoveAllCopiesGone waits until no node of c holds a file for list id.
func blRemoveAllCopiesGone(t *testing.T, c *Cluster, id string, within time.Duration) {
	t.Helper()
	waitFor(t, within, func() bool {
		for _, n := range c.nodes {
			if !blRemoveCopyGone(t, n, id) {
				return false
			}
		}
		return true
	}, "the file of %q is still on disk on a node", id)
}

// @fsid:FS-BlocklistRemove
// Removing a URL list removes its downloaded copy on every node at once.
func TestBlocklistRemoveDeletesCopyOnEveryNode(t *testing.T) {
	t.Parallel()
	c, ls := bcdBackground(t)
	leader := c.Leader(t)
	bcdCreate(t, leader, ls.URL, 0)
	bcdWaitAllCurrent(t, c, bcdListID, 30*time.Second)

	resp := leader.apiDo(t, http.MethodDelete, "/api/v1/blocklists/"+bcdListID, "")
	assertStatus(t, resp, http.StatusNoContent)
	resp.Body.Close()

	blRemoveAllCopiesGone(t, c, bcdListID, 10*time.Second)
}

// @fsid:FS-BlocklistRemove
// A node restarted after a URL list was removed does not ask the leader for
// it: its state restored from a Raft snapshot taken before the removal
// still has the list until the node has applied the log. The restarted
// nodes still copy a list added after the restart.
func TestBlocklistRemoveThenRestartDoesNotCopy(t *testing.T) {
	t.Parallel()
	c, ls := bcdBackground(t)
	leader := c.Leader(t)
	bcdCreate(t, leader, ls.URL, 0)
	bcdWaitAllCurrent(t, c, bcdListID, 30*time.Second)

	// Take a Raft snapshot holding the list on every node: hashicorp/raft
	// snapshots once more than 64 entries are applied since the last one.
	marks := map[string]int{}
	for _, n := range c.nodes {
		idx, ok := raftIndexes(t, n)
		if !ok {
			t.Fatalf("cluster status of %s does not expose raft indexes", n.NodeID)
		}
		marks[n.NodeID] = idx.Last
	}
	for i := 0; i < 80; i++ {
		addInlineBlocklist(t, leader.Node, fmt.Sprintf("filler-%02d", i), []string{fmt.Sprintf("filler-%02d.example.test", i)}, "")
	}
	for _, n := range c.nodes {
		waitFor(t, bcdSnapshotWait, func() bool {
			idx, ok := raftIndexes(t, n)
			return ok && idx.Snapshot > marks[n.NodeID]
		}, "no Raft snapshot after index %d on %s", marks[n.NodeID], n.NodeID)
	}

	resp := leader.apiDo(t, http.MethodDelete, "/api/v1/blocklists/"+bcdListID, "")
	assertStatus(t, resp, http.StatusNoContent)
	resp.Body.Close()
	// Before the fix, a copy written in the last minute was kept for up to
	// a minute: wait it out, so the restart below starts with no copy.
	blRemoveAllCopiesGone(t, c, bcdListID, 90*time.Second)

	for i := range c.nodes {
		c.KillNode(t, i)
	}
	for i := range c.nodes {
		c.RestartNode(t, i)
	}
	c.WaitConverged(t)
	time.Sleep(3 * time.Second) // a few 1 s sync passes

	// The fetch failure metric is only exported for lists that exist, so
	// the attempts are read from the log ("no leader" before an election,
	// "leader answered 404" after).
	for _, n := range c.nodes {
		if lines := n.Node.output.WatchedLines(`blocklistsync: copy "` + bcdListID + `"`); len(lines) > 0 {
			t.Errorf("%s tried to copy the removed list %q after the restart:\n  %s", n.NodeID, bcdListID, strings.Join(lines, "\n  "))
		}
		if !blRemoveCopyGone(t, n, bcdListID) {
			t.Errorf("the file of %q is on disk on %s after the restart", bcdListID, n.NodeID)
		}
	}

	// The restarted nodes still copy a list added after the restart: the
	// sync passes are not held back for good.
	const lateID = "late"
	resp = createURLBlocklist(t, c.Leader(t), lateID, ls.URL, 0)
	if body := readBody(t, resp); resp.StatusCode != http.StatusCreated {
		t.Fatalf("create URL blocklist %q: status %d, body %s", lateID, resp.StatusCode, body)
	}
	bcdWaitAllCurrent(t, c, lateID, 30*time.Second)
}

// ── Helpers ───────────────────────────────────────────────────────────────

// addInlineBlocklist adds an inline blocklist via the API and fails the test on error.
// Pass blockPolicy="" to inherit the global default.
func addInlineBlocklist(t *testing.T, n *Node, id string, domains []string, blockPolicy string) {
	t.Helper()
	body := map[string]any{
		"id":     id,
		"name":   id,
		"source": map[string]string{"type": "inline"},
		"domains": domains,
	}
	if blockPolicy != "" {
		body["block_policy"] = blockPolicy
	}
	resp := n.apiDo(t, "POST", "/api/v1/blocklists", mustJSON(t, body))
	assertStatus(t, resp, http.StatusCreated)
	resp.Body.Close()
}
