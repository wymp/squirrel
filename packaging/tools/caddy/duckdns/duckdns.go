// Package duckdns registers DuckDNS as a Caddy DNS provider (module dns.providers.duckdns), for DNS-01 certificates
// (decision S09). It's squirrel's own adapter over github.com/libdns/duckdns (MIT), written because the usual adapter,
// github.com/caddy-dns/duckdns, carries no license and so can't be redistributed in a binary.
//
// Caddyfile:
//
//	duckdns [<api_token>] {
//	    api_token       <api_token>
//	    override_domain <duckdns_domain>
//	    resolver        <host:port>
//	}
package duckdns

import (
	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/libdns/duckdns"
)

// Provider is the libdns DuckDNS provider as a Caddy module.
type Provider struct{ *duckdns.Provider }

func init() { caddy.RegisterModule(Provider{}) }

// CaddyModule implements caddy.Module.
func (Provider) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "dns.providers.duckdns",
		New: func() caddy.Module { return &Provider{new(duckdns.Provider)} },
	}
}

// Provision implements caddy.Provisioner: it expands placeholders such as {env.DUCKDNS_TOKEN}.
func (p *Provider) Provision(caddy.Context) error {
	r := caddy.NewReplacer()
	p.APIToken = r.ReplaceAll(p.APIToken, "")
	p.OverrideDomain = r.ReplaceAll(p.OverrideDomain, "")
	p.Resolver = r.ReplaceAll(p.Resolver, "")
	return nil
}

// UnmarshalCaddyfile implements caddyfile.Unmarshaler.
func (p *Provider) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	for d.Next() {
		if d.NextArg() {
			p.APIToken = d.Val()
		}
		if d.NextArg() {
			return d.ArgErr()
		}
		for depth := d.Nesting(); d.NextBlock(depth); {
			var field *string
			switch d.Val() {
			case "api_token":
				field = &p.APIToken
			case "override_domain":
				field = &p.OverrideDomain
			case "resolver":
				field = &p.Resolver
			default:
				return d.Errf("unknown duckdns option %q", d.Val())
			}
			if *field != "" {
				return d.Errf("%s is set twice", d.Val())
			}
			if !d.AllArgs(field) {
				return d.ArgErr()
			}
		}
	}
	if p.APIToken == "" {
		return d.Err("duckdns needs an API token")
	}
	return nil
}

var (
	_ caddy.Provisioner     = (*Provider)(nil)
	_ caddyfile.Unmarshaler = (*Provider)(nil)
)
