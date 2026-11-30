package cluster

import (
	"strings"
	"testing"

	"github.com/skoed/skoed/internal/config"
	"gopkg.in/yaml.v3"
)

// TS-DnsOverloadProtection § 2.2: dns.capacity_qps is part of the shadow
// config.yaml when set, and absent while it is 0.
// FS-DnsOverloadCapacityConfigurable.
func TestShadowDNSCapacityQPS(t *testing.T) {
	for _, tc := range []struct {
		qps  int
		want string
	}{
		{2000, "capacity_qps: 2000"},
		{0, ""},
	} {
		b, err := yaml.Marshal(newShadowDNSConfig(config.DNSConfig{Mode: "recursive", CapacityQPS: tc.qps}))
		if err != nil {
			t.Fatal(err)
		}
		has := strings.Contains(string(b), "capacity_qps")
		if tc.want != "" && !strings.Contains(string(b), tc.want) {
			t.Errorf("shadow dns with capacity_qps %d lacks %q:\n%s", tc.qps, tc.want, b)
		}
		if tc.want == "" && has {
			t.Errorf("shadow dns with capacity_qps 0 contains the key:\n%s", b)
		}
	}
}
