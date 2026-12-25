// Command caddy is Caddy with the plugins squirrel needs (decision S09): DNS-01 certificates through DuckDNS (our own
// adapter, ./duckdns), and dynamic DNS updates. Packaged as squirrel-caddy; versions are pinned in go.mod.
package main

import (
	caddycmd "github.com/caddyserver/caddy/v2/cmd"

	_ "github.com/caddyserver/caddy/v2/modules/standard"
	_ "github.com/mholt/caddy-dynamicdns"

	_ "github.com/wymp/squirrel/packaging/tools/caddy/duckdns"
)

func main() {
	caddycmd.Main()
}
