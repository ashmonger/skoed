package main

import (
	"github.com/skoed/skoed/internal/api"
	dnsengine "github.com/skoed/skoed/internal/dns"
)

// overloadRefused returns the queries the plain UDP listeners refused for
// overload since start (TS-DnsOverloadProtection § 6.1), 0 before Start.
func overloadRefused(dnsServer *dnsengine.ServerHolder) uint64 {
	return dnsServer.OverloadRefused()
}

// overloadCapacityQPS returns the effective DNS capacity for the overload
// log line (TS-DnsOverloadProtection § 6.2).
func overloadCapacityQPS(app *api.App) int {
	return app.GetCfg().DNS.EffectiveCapacityQPS()
}
