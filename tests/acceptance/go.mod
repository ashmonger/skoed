module skoed/acceptance

go 1.27.4

require (
	github.com/ameshkov/dnscrypt/v2 v2.4.0
	github.com/ameshkov/dnsstamps v1.0.3
	github.com/gorilla/websocket v1.5.3
	github.com/miekg/dns v1.1.73
	github.com/quic-go/quic-go v0.66.0
	go.etcd.io/bbolt v1.5.0
	gopkg.in/yaml.v3 v3.0.1
	skoed/dnsload v0.0.0
)

require (
	github.com/AdguardTeam/golibs v0.35.20 // indirect
	github.com/quic-go/qpack v0.6.0 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/exp v0.0.0-20261124000051-d6646c509b6d // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace skoed/dnsload => ../../tools/dnsload
