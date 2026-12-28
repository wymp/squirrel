// Package caddy runs Caddy in front of everything (decisions S09, S10; task 0026).
//
// The manager renders a Caddyfile from the configuration document and writes it, 0640, into ConfigFile's directory:
// the manager's, setgid squirrel-caddy, so Caddy's group can read the file and Caddy never sees the rest of the
// manager's state. The Caddyfile holds the secrets it needs (the DuckDNS token, Syncthing's API key) because of that.
// (systemd's LoadCredential= would be tidier, but it silently does nothing in some containers, which owners use too.)
// Caddy's admin API is off; a changed Caddyfile is validated by Caddy, then applied by restarting the service.
//
// Sites:
//   - squirrel-xxxxxxxx.local, with a certificate from Caddy's own CA (the LAN, architecture §5);
//   - the public name, with a Let's Encrypt certificate through DuckDNS's DNS-01 challenge, directly for a DuckDNS
//     name or through a CNAME for an own domain (S09); the dynamic-DNS app keeps the DuckDNS name on the home IP. Or,
//     for an own domain the owner keeps pointed at home themselves, Caddy's default challenges (TLS-ALPN-01 on 443,
//     HTTP-01 on 80), which need the router to forward outside port 443 or 80 to the unit.
//
// Each serves Syncthing's GUI at /syncthing/ behind the dashboard's login (forward_auth, API key injected) on a hub,
// and the dashboard everywhere else.
package caddy

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"text/template"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/wifi"
)

// Paths and addresses on a unit.
const (
	Binary     = "/usr/libexec/squirrel/caddy"
	Storage    = "/var/lib/squirrel/caddy"
	ConfigFile = "/var/lib/squirrel/caddy-config/Caddyfile"
	Manager    = "127.0.0.1:8080"
	Syncthing  = "127.0.0.1:8384"
	Unit       = "squirrel-caddy.service"
	// RestServer is the backup target's rest-server (internal/target).
	RestServer = "127.0.0.1:8085"
)

// Site is what the Caddyfile is rendered from. Every value is checked before it's written into the file.
type Site struct {
	UnitID       string // squirrel-xxxxxxxx: the LAN name is <UnitID>.local
	PublicName   string // "" for LAN only
	DuckDNS      string // the DuckDNS subdomain, required with a public name unless Direct
	DuckDNSToken string
	// Direct gets the public name's certificate by Let's Encrypt connecting to the unit, without DuckDNS.
	Direct          bool
	SyncthingAPIKey string // "" when the unit isn't a sync hub
	// Target serves the backup target's repositories at /restic/ (rest-server authenticates each source).
	Target    bool
	Storage   string // where Caddy keeps certificates and its CA
	HTTPSPort int    // 443 on a unit
	HTTPPort  int    // 80 on a unit (redirects to HTTPS)
	ACMECA    string // "" for Let's Encrypt's production directory
	// SetupNetwork serves the Wi-Fi page over plain HTTP to phones on the setup network (task 0015), whatever they
	// asked for, so their captive-portal sheet opens it.
	SetupNetwork bool
}

// SetupNetworkHeader marks a request from a phone on the setup network. Caddy sets it only for those, and removes it
// from every other request, so the manager can trust it.
const SetupNetworkHeader = "X-Squirrel-Setup-Network"

var (
	unitRE  = regexp.MustCompile(`^squirrel-[0-9a-f]{8}$`)
	hostRE  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	duckRE  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	tokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
	pathRE  = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
	urlRE   = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]+)?/[A-Za-z0-9_./-]*$`)
)

func (s Site) validate() error {
	var errs []error
	if !unitRE.MatchString(s.UnitID) {
		errs = append(errs, fmt.Errorf("unit ID %q", s.UnitID))
	}
	if s.PublicName != "" {
		if !hostRE.MatchString(s.PublicName) {
			errs = append(errs, fmt.Errorf("public name %q", s.PublicName))
		}
		if !s.Direct && !duckRE.MatchString(s.DuckDNS) {
			errs = append(errs, fmt.Errorf("DuckDNS subdomain %q", s.DuckDNS))
		}
		if !s.Direct && !tokenRE.MatchString(s.DuckDNSToken) {
			errs = append(errs, errors.New("the DuckDNS token is missing or malformed"))
		}
	}
	if s.SyncthingAPIKey != "" && !tokenRE.MatchString(s.SyncthingAPIKey) {
		errs = append(errs, errors.New("the Syncthing API key is malformed"))
	}
	if !pathRE.MatchString(s.Storage) {
		errs = append(errs, fmt.Errorf("storage path %q", s.Storage))
	}
	if s.HTTPSPort <= 0 || s.HTTPSPort > 65535 || s.HTTPPort <= 0 || s.HTTPPort > 65535 {
		errs = append(errs, errors.New("ports"))
	}
	if s.ACMECA != "" && !urlRE.MatchString(s.ACMECA) {
		errs = append(errs, fmt.Errorf("ACME directory %q", s.ACMECA))
	}
	if len(errs) > 0 {
		return fmt.Errorf("caddy: invalid site: %w", errors.Join(errs...))
	}
	return nil
}

// Custom reports whether the public name is the owner's own domain (delegated to DuckDNS by CNAME).
func (s Site) Custom() bool { return config.Public{Name: s.PublicName, DuckDNS: s.DuckDNS}.Custom() }

var caddyfile = template.Must(template.New("Caddyfile").Parse(`# Written by squirrel-manager from the unit's configuration. Don't edit: it's rewritten.
{
	admin off
	# The unit's own CA signs its .local certificate; Caddy runs unprivileged and can't touch the system trust store.
	skip_install_trust
	https_port {{.HTTPSPort}}
	http_port {{.HTTPPort}}
	storage file_system {{.Storage}}
{{- if .ACMECA}}
	acme_ca {{.ACMECA}}
{{- end}}
{{- if and .PublicName (not .Direct)}}
	# Keep the DuckDNS name on this network's public address.
	dynamic_dns {
		provider duckdns {{.DuckDNSToken}}
		domains {
			duckdns.org {{.DuckDNS}}
		}
		check_interval 5m
		versions ipv4
	}
{{- end}}
}

(squirrel) {
	# Only the setup network's site may say a request came from it.
	request_header -{{.SetupHeader}}
{{- if .SyncthingAPIKey}}
	# Syncthing's GUI behind the dashboard's login; Caddy adds the API key (S10). /syncthing itself is the dashboard's
	# page that frames it.
	handle_path /syncthing/* {
		forward_auth {{.Manager}} {
			uri /auth/check
		}
		reverse_proxy {{.Syncthing}} {
			header_up Host localhost:8384
			header_up X-API-Key {{.SyncthingAPIKey}}
		}
	}
	# The GUI's support-bundle link is an absolute path.
	handle /rest/debug/support {
		forward_auth {{.Manager}} {
			uri /auth/check
		}
		reverse_proxy {{.Syncthing}} {
			header_up Host localhost:8384
			header_up X-API-Key {{.SyncthingAPIKey}}
		}
	}
{{- end}}
{{- if .Target}}
	# The target's space, for the hubs that back up here (the manager checks the account, task 0043).
	handle /restic/*/.squirrel-status {
		reverse_proxy {{.Manager}}
	}
	# The backup target's repositories: rest-server checks each source's account and keeps it to its own (S20).
	handle_path /restic/* {
		reverse_proxy {{.RestServer}}
	}
{{- end}}
	# The unit's own CA certificate, for computers that reach it by its .local name (restic's --cacert, browsers).
	handle /squirrel-ca.crt {
		root * {{.Storage}}/pki/authorities/local
		rewrite * /root.crt
		header Content-Type application/pkix-cert
		file_server
	}
	handle {
		reverse_proxy {{.Manager}}
	}
}

# The LAN name, with a certificate from the unit's own CA.
{{.UnitID}}.local {
	tls internal
	import squirrel
}
{{- if .SetupNetwork}}

# The setup network (task 0015): a phone that joined it gets the Wi-Fi page, over plain HTTP, whatever it asked for, so
# its captive-portal sheet opens it. Nobody else reaches the manager this way.
http:// {
	@setup remote_ip {{.SetupSubnet}}
	handle @setup {
		reverse_proxy {{.Manager}} {
			header_up {{.SetupHeader}} 1
		}
	}
	handle {
		request_header -{{.SetupHeader}}
		redir https://{host}{uri} 308
	}
}
{{- end}}
{{- if and .PublicName .Direct}}

# The public name, with a Let's Encrypt certificate it checks by connecting here (outside port 443 or 80 forwarded).
{{.PublicName}} {
	import squirrel
}
{{- else if .PublicName}}

# The public name, with a Let's Encrypt certificate through DuckDNS (DNS-01, so any external port works).
{{.PublicName}} {
	tls {
		dns duckdns {{.DuckDNSToken}}
{{- if .Custom}}
		dns_challenge_override_domain {{.DuckDNS}}.duckdns.org
{{- end}}
		resolvers 1.1.1.1 8.8.8.8
	}
	import squirrel
}
{{- end}}
`))

// Render returns the Caddyfile for s.
func Render(s Site) ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	data := struct {
		Site
		Manager, Syncthing, RestServer string
		SetupHeader, SetupSubnet       string
	}{s, Manager, Syncthing, RestServer, SetupNetworkHeader, wifi.SetupSubnet}
	if err := caddyfile.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
