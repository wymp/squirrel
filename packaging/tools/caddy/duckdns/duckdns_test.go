package duckdns

import (
	"testing"

	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/libdns/duckdns"
)

func TestUnmarshalCaddyfile(t *testing.T) {
	for _, tc := range []struct {
		in                      string
		token, override, solver string
		wantErr                 bool
	}{
		{in: `duckdns tok`, token: "tok"},
		{in: "duckdns {\n api_token tok\n override_domain me.duckdns.org\n resolver 1.1.1.1:53\n}", token: "tok", override: "me.duckdns.org", solver: "1.1.1.1:53"},
		{in: "duckdns {env.DUCKDNS_TOKEN}", token: "{env.DUCKDNS_TOKEN}"},
		{in: `duckdns`, wantErr: true},
		{in: `duckdns a b`, wantErr: true},
		{in: "duckdns tok {\n api_token again\n}", wantErr: true},
		{in: "duckdns tok {\n bogus x\n}", wantErr: true},
		{in: "duckdns tok {\n resolver\n}", wantErr: true},
	} {
		p := &Provider{new(duckdns.Provider)}
		err := p.UnmarshalCaddyfile(caddyfile.NewTestDispenser(tc.in))
		if (err != nil) != tc.wantErr {
			t.Errorf("%q: err = %v, want error %v", tc.in, err, tc.wantErr)
			continue
		}
		if err == nil && (p.APIToken != tc.token || p.OverrideDomain != tc.override || p.Resolver != tc.solver) {
			t.Errorf("%q: got %q %q %q", tc.in, p.APIToken, p.OverrideDomain, p.Resolver)
		}
	}
}
