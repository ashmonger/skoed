package config

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TS-DnsOverloadProtection § 2.1: dns.capacity_qps is 0 (follow the
// shipped default) or 100–1,000,000. FS-DnsOverloadCapacityConfigurable.

const capacityErr = "dns.capacity_qps must be 0 (default) or between 100 and 1000000"

func validConfig() Config {
	var c Config
	c.Defaults()
	return c
}

func TestValidateCapacityQPS(t *testing.T) {
	for _, tc := range []struct {
		qps int
		ok  bool
	}{
		{0, true},
		{100, true},
		{2000, true},
		{1000000, true},
		{1, false},
		{99, false},
		{-1, false},
		{1000001, false},
	} {
		err := ValidateCapacityQPS(tc.qps)
		if tc.ok && err != nil {
			t.Errorf("ValidateCapacityQPS(%d) = %v, want nil", tc.qps, err)
		}
		if !tc.ok && (err == nil || err.Error() != capacityErr) {
			t.Errorf("ValidateCapacityQPS(%d) = %v, want %q", tc.qps, err, capacityErr)
		}

		c := validConfig()
		c.DNS.CapacityQPS = tc.qps
		err = c.Validate()
		if tc.ok && err != nil {
			t.Errorf("Validate with capacity_qps %d = %v, want nil", tc.qps, err)
		}
		if !tc.ok && (err == nil || err.Error() != capacityErr) {
			t.Errorf("Validate with capacity_qps %d = %v, want %q", tc.qps, err, capacityErr)
		}
	}
}

func TestDefaultsKeepCapacityQPSUnset(t *testing.T) {
	c := validConfig()
	if c.DNS.CapacityQPS != 0 {
		t.Errorf("Defaults set capacity_qps to %d, want 0", c.DNS.CapacityQPS)
	}
}

func TestEffectiveCapacityQPS(t *testing.T) {
	if got := (DNSConfig{}).EffectiveCapacityQPS(); got != DefaultDNSCapacityQPS {
		t.Errorf("EffectiveCapacityQPS with 0 = %d, want %d", got, DefaultDNSCapacityQPS)
	}
	if got := (DNSConfig{CapacityQPS: 2000}).EffectiveCapacityQPS(); got != 2000 {
		t.Errorf("EffectiveCapacityQPS with 2000 = %d, want 2000", got)
	}
	if DefaultDNSCapacityQPS < 100 || DefaultDNSCapacityQPS > 1000000 {
		t.Errorf("DefaultDNSCapacityQPS = %d, outside 100–1000000", DefaultDNSCapacityQPS)
	}
}

func TestCapacityQPSJSONAlwaysPresent(t *testing.T) {
	for _, qps := range []int{0, 2000} {
		b, err := json.Marshal(DNSConfig{CapacityQPS: qps})
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		v, ok := m["capacity_qps"]
		if !ok || v != float64(qps) {
			t.Errorf("JSON of capacity_qps %d: %s; want \"capacity_qps\":%d", qps, b, qps)
		}
	}
}

func TestCapacityQPSYAMLOmittedWhenUnset(t *testing.T) {
	b, err := yaml.Marshal(DNSConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "capacity_qps") {
		t.Errorf("YAML of capacity_qps 0 contains the key:\n%s", b)
	}

	// The shadow config.yaml is the YAML of the whole Config.
	c := validConfig()
	c.DNS.CapacityQPS = 2000
	b, err = yaml.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "capacity_qps: 2000") {
		t.Errorf("YAML of capacity_qps 2000 lacks \"capacity_qps: 2000\":\n%s", b)
	}
	var back Config
	if err := yaml.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.DNS.CapacityQPS != 2000 {
		t.Errorf("YAML round trip: capacity_qps %d, want 2000", back.DNS.CapacityQPS)
	}
}

func TestCapacityQPSExportImportRoundTrip(t *testing.T) {
	c := validConfig()
	c.DNS.CapacityQPS = 2000
	var buf bytes.Buffer
	if err := Export(&c, &buf); err != nil {
		t.Fatal(err)
	}
	got, err := Import(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if got.DNS.CapacityQPS != 2000 {
		t.Errorf("export → import: capacity_qps %d, want 2000", got.DNS.CapacityQPS)
	}
}

func TestImportRejectsInvalidCapacityQPS(t *testing.T) {
	c := validConfig()
	c.DNS.CapacityQPS = 50
	var buf bytes.Buffer
	if err := Export(&c, &buf); err != nil {
		t.Fatal(err)
	}
	_, err := Import(&buf)
	if err == nil || !strings.Contains(err.Error(), capacityErr) {
		t.Errorf("import with capacity_qps 50: %v, want an error containing %q", err, capacityErr)
	}
}
