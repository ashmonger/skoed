package main

import (
	"github.com/skoed/skoed/internal/api"
	dnsengine "github.com/skoed/skoed/internal/dns"
)

// overloadRefused returns the queries the plain UDP listeners refused for
// overload since start (TS-DnsOverloadProtection § 6.1), 0 before Start.
//
// TODO(integration): dnsServer.OverloadRefused — replace the body with
// `return dnsServer.OverloadRefused()` once the admission branch is merged.
func overloadRefused(dnsServer *dnsengine.ServerHolder) uint64 {
	_ = dnsServer
	return 0
}

// overloadCapacityQPS returns the effective DNS capacity for the overload
// log line (TS-DnsOverloadProtection § 6.2).
//
// TODO(integration): cfg.DNS.EffectiveCapacityQPS — replace the body with
// `return app.GetCfg().DNS.EffectiveCapacityQPS()` once the capacity
// setting branch is merged.
func overloadCapacityQPS(app *api.App) int {
	_ = app
	return 10000
}
