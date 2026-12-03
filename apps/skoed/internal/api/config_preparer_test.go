package api

import (
	"testing"

	"github.com/skoed/skoed/internal/config"
)

// TestAppConfigPreparerAppliesToCurrentConfig checks that the preparer is
// applied to the stored configuration, so `GetCfg` returns the node-local
// listen settings and the defaults.
func TestAppConfigPreparerAppliesToCurrentConfig(t *testing.T) {
	a := &App{cfg: &config.Config{}}
	a.SetConfigPreparer(func(cfg *config.Config) *config.Config {
		out := cfg.WithDefaults()
		out.DNS.Listen.Port = 5353
		return out
	})
	got := a.GetCfg()
	if got.DNS.Listen.Port != 5353 || got.QueryLog.MaxEntries == 0 {
		t.Fatalf("GetCfg: listen port %d, query log max entries %d; want 5353 and the default",
			got.DNS.Listen.Port, got.QueryLog.MaxEntries)
	}
}
