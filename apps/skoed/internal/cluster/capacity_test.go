package cluster

import (
	"encoding/json"
	"testing"

	"github.com/skoed/skoed/internal/config"
)

// TS-DnsOverloadProtection § 2.2: dns.capacity_qps is stored with the
// other DNS settings (bucket config_settings, key dns) and committed with
// one ConfigImport command. FS-DnsOverloadCapacityConfigurable.
func TestConfigImportKeepsCapacityQPS(t *testing.T) {
	s := openTestStore(t)
	for _, qps := range []int{2000, 0} {
		var c config.Config
		c.Defaults()
		c.DNS.CapacityQPS = qps
		payload, err := json.Marshal(ConfigImportPayload{Snapshot: c})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(Command{Kind: CmdConfigImport, V: 1, Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Apply(raw); err != nil {
			t.Fatalf("apply ConfigImport: %v", err)
		}
		snap, err := s.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if snap.DNS.CapacityQPS != qps {
			t.Errorf("after ConfigImport with capacity_qps %d, snapshot has %d", qps, snap.DNS.CapacityQPS)
		}
	}
}
