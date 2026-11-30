package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/skoed/skoed/internal/cluster"
	"github.com/skoed/skoed/internal/config"
)

// TS-DnsOverloadProtection § 7: GET and PATCH /api/v1/settings carry
// dns.capacity_qps (stored), capacity_qps_effective and
// capacity_qps_default. FS-DnsOverloadCapacityConfigurable.

// fakeSettingsApp implements the part of AppState the settings handlers
// use; any other method panics on the nil embedded interface.
type fakeSettingsApp struct {
	AppState
	cfg      config.Config
	commits  int
	rebuilds int
}

func (f *fakeSettingsApp) GetCfg() *config.Config { return &f.cfg }

func (f *fakeSettingsApp) WithWriteLock(fn func(*config.Config) error) error {
	c := f.cfg
	if err := fn(&c); err != nil {
		return err
	}
	f.cfg = c
	f.commits++
	return nil
}

func (f *fakeSettingsApp) SaveConfig() error            { return nil }
func (f *fakeSettingsApp) RebuildDNSFromCfg() error     { f.rebuilds++; return nil }
func (f *fakeSettingsApp) GetCluster() *cluster.Cluster { return nil }
func (f *fakeSettingsApp) GetTLSRenewConfig() (config.TLSRenewConfig, error) {
	return config.TLSRenewConfig{}, errors.New("no cluster")
}

func newFakeSettingsApp(qps int) *fakeSettingsApp {
	f := &fakeSettingsApp{}
	f.cfg.Defaults()
	f.cfg.DNS.CapacityQPS = qps
	return f
}

// dnsCapacityFields decodes the three capacity fields of a settings
// response; a nil pointer means the field is absent.
type dnsCapacityFields struct {
	CapacityQPS          *int `json:"capacity_qps"`
	CapacityQPSEffective *int `json:"capacity_qps_effective"`
	CapacityQPSDefault   *int `json:"capacity_qps_default"`
}

func decodeCapacity(t *testing.T, body []byte) dnsCapacityFields {
	t.Helper()
	var resp struct {
		DNS dnsCapacityFields `json:"dns"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return resp.DNS
}

func checkCapacity(t *testing.T, what string, got dnsCapacityFields, stored, effective int) {
	t.Helper()
	eq := func(p *int, want int) bool { return p != nil && *p == want }
	if !eq(got.CapacityQPS, stored) || !eq(got.CapacityQPSEffective, effective) ||
		!eq(got.CapacityQPSDefault, config.DefaultDNSCapacityQPS) {
		f := func(p *int) any {
			if p == nil {
				return "absent"
			}
			return *p
		}
		t.Errorf("%s: capacity_qps %v, capacity_qps_effective %v, capacity_qps_default %v; want %d, %d, %d",
			what, f(got.CapacityQPS), f(got.CapacityQPSEffective), f(got.CapacityQPSDefault),
			stored, effective, config.DefaultDNSCapacityQPS)
	}
}

func getSettings(t *testing.T, f *fakeSettingsApp) []byte {
	t.Helper()
	rec := httptest.NewRecorder()
	New(f).GetSettings(rec, httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status %d: %s", rec.Code, rec.Body)
	}
	return rec.Body.Bytes()
}

func patchSettings(f *fakeSettingsApp, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	New(f).UpdateSettings(rec, req)
	return rec
}

func TestGetSettingsCapacityDefault(t *testing.T) {
	f := newFakeSettingsApp(0)
	checkCapacity(t, "GET with capacity_qps 0", decodeCapacity(t, getSettings(t, f)),
		0, config.DefaultDNSCapacityQPS)
}

func TestGetSettingsCapacitySet(t *testing.T) {
	f := newFakeSettingsApp(2000)
	checkCapacity(t, "GET with capacity_qps 2000", decodeCapacity(t, getSettings(t, f)), 2000, 2000)
}

func TestPatchSettingsCapacity(t *testing.T) {
	f := newFakeSettingsApp(0)

	rec := patchSettings(f, `{"dns":{"capacity_qps":2000}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH 2000: status %d: %s", rec.Code, rec.Body)
	}
	checkCapacity(t, "PATCH 2000 response", decodeCapacity(t, rec.Body.Bytes()), 2000, 2000)
	if f.cfg.DNS.CapacityQPS != 2000 {
		t.Errorf("PATCH 2000: stored capacity_qps %d", f.cfg.DNS.CapacityQPS)
	}
	if f.rebuilds != 1 {
		t.Errorf("PATCH 2000: %d DNS rebuilds, want 1", f.rebuilds)
	}
	checkCapacity(t, "GET after PATCH 2000", decodeCapacity(t, getSettings(t, f)), 2000, 2000)

	rec = patchSettings(f, `{"dns":{"capacity_qps":0}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH 0: status %d: %s", rec.Code, rec.Body)
	}
	checkCapacity(t, "PATCH 0 response", decodeCapacity(t, rec.Body.Bytes()), 0, config.DefaultDNSCapacityQPS)
	if f.cfg.DNS.CapacityQPS != 0 {
		t.Errorf("PATCH 0: stored capacity_qps %d", f.cfg.DNS.CapacityQPS)
	}
}

func TestPatchSettingsWithoutCapacityKeepsIt(t *testing.T) {
	f := newFakeSettingsApp(2000)
	rec := patchSettings(f, `{"dns":{"upstream_timeout_seconds":5}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH: status %d: %s", rec.Code, rec.Body)
	}
	if f.cfg.DNS.CapacityQPS != 2000 {
		t.Errorf("PATCH without capacity_qps: stored capacity_qps %d, want 2000", f.cfg.DNS.CapacityQPS)
	}
}

func TestPatchSettingsCapacityInvalid(t *testing.T) {
	const want = "dns.capacity_qps must be 0 (default) or between 100 and 1000000"
	for _, body := range []string{
		`{"dns":{"capacity_qps":1}}`,
		`{"dns":{"capacity_qps":99}}`,
		`{"dns":{"capacity_qps":-5}}`,
		`{"dns":{"capacity_qps":1000001}}`,
	} {
		f := newFakeSettingsApp(2000)
		rec := patchSettings(f, body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", body, rec.Code)
			continue
		}
		var e struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Error != want {
			t.Errorf("%s: body %s, want error %q", body, rec.Body, want)
		}
		if f.commits != 0 || f.cfg.DNS.CapacityQPS != 2000 {
			t.Errorf("%s: %d commits, stored capacity_qps %d; want nothing committed", body, f.commits, f.cfg.DNS.CapacityQPS)
		}
	}

	f := newFakeSettingsApp(2000)
	rec := patchSettings(f, `{"dns":{"capacity_qps":"2000"}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid JSON") {
		t.Errorf("capacity_qps as a string: status %d: %s; want 400 invalid JSON", rec.Code, rec.Body)
	}
}
