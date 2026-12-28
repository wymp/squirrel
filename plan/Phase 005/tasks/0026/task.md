# 0026 - Public HTTPS and dynamic DNS

**Status:** In progress (Caddy fronts the dashboard on the LAN name and the public name, verified live, set from the dashboard; renewal alerts are left)  
**Phase:** Phase 005 - Hub  
**Depends on:** [0006 - Spike: public HTTPS on any port](<../../../Phase 001/tasks/0006/task.md>), [0011 - Configuration document and reconciler framework](<../../../Phase 002/tasks/0011/task.md>)

## Goal
Implement S09 from [0006 - Spike: public HTTPS on any port](<../../../Phase 001/tasks/0006/task.md>): a trusted certificate for the hub's public name on any forwarded port, and a name that
follows the home IP.

## Done when
A new hub set up with a DuckDNS name, and another with an own domain through CNAME delegation, are both reachable over
HTTPS on non-standard external ports, and renewals work.

## From spike 0006
Use the spike's findings ([result](<../../../Phase 001/tasks/0006/RESULT.md>)): Caddy's `dynamic_dns` app, alerts on
failing renewals, the LAN address beside the public one, the CT-log note in the owner docs, and a live test of the
own-domain CNAME path.

## Progress (2026-12-25)
- **Configuration:** a `public` section in the configuration document: `name` (the public host name) and `duckdns`
  (the DuckDNS subdomain); a `*.duckdns.org` name must be that subdomain. The token is the manager's secret
  `public.duckdns_token`.
- **`internal/caddy`:** renders the Caddyfile: admin API off; the unit's `.local` name with a certificate from
  Caddy's own CA (`skip_install_trust`, since Caddy can't touch the system trust store); the public name with a
  Let's Encrypt certificate through DuckDNS's DNS-01, with `dns_challenge_override_domain` for an own domain; the
  `dynamic_dns` app for the DuckDNS name; on a hub, Syncthing's GUI at `/syncthing/*` behind `forward_auth`, plus its
  support-bundle route; everything else to the dashboard. Every value is checked against a strict pattern, so
  nothing can be injected into the file.
- **Reconciler:** runs after Syncthing's (it needs the API key); validates a changed Caddyfile with
  `caddy validate` against scratch storage, writes it atomically, then starts or restarts `squirrel-caddy.service`. A
  public name without its token yet serves the LAN name only, and says why in the dashboard.
- **Service:** `squirrel-caddy.service` runs `/usr/libexec/squirrel/caddy` as `squirrel-caddy`, with only
  `CAP_NET_BIND_SERVICE`, writing only `/var/lib/squirrel/caddy` (certificates). The Caddyfile is in
  `/var/lib/squirrel/caddy-config/` (owned by the manager, setgid `squirrel-caddy`, file 0640). systemd's
  `LoadCredential=` was the first choice but silently does nothing in some containers.
- **Tool packages** now restart their service after an upgrade if it's running (`squirrel-syncthing`,
  `squirrel-caddy`, `squirrel-rest-server`), and upgrading `squirrel` restarts Caddy and Syncthing if they run.
- **Verified:** unit tests (each kind of site, injection refused, the reconciler's validate/write/restart and
  idempotence, an invalid result never applied); every rendered variant validated by the real Caddy
  (`SQUIRREL_CADDY=<binary> go test ./internal/caddy`); `test/apt-e2e.sh`: HTTPS on `squirrel-xxxxxxxx.local`, HTTP
  redirected, a logged-out browser sent to the login, Syncthing's API refused without a session, the setup-code login
  and password through Caddy, then Syncthing's GUI and API open; and in Chromium: the dashboard's Syncthing page
  framing Syncthing's GUI with one login.
- **Live test (2026-12-25):** the packaged Caddy with a Caddyfile from `Render`, against Let's Encrypt's staging CA,
  behind a home router forwarding external port 8443:
  - a DuckDNS name: the dynamic-DNS app set the address, a certificate came in seconds, and the site answered on
    `https://<name>.duckdns.org:8443`;
  - an own domain, with `<host>` and `_acme-challenge.<host>` both CNAMEs to the DuckDNS name: a certificate through
    `dns_challenge_override_domain`, and the site answered on port 8443.
  Renewal wasn't observed (it's weeks away); it takes the same DNS-01 path, and Caddy fetched the CA's renewal info.
- **Dashboard:** Settings → Public address: the DuckDNS name, its token (stored as a secret, never shown again;
  empty keeps the saved one) and, optionally, an own domain, with the two CNAMEs it needs spelled out; the port
  forward; the note that certificate names are public in Certificate Transparency logs; and Caddy's current state.
  Input is normalised (case, a pasted `.duckdns.org`, a trailing dot) and checked with owner-facing messages
  (`config.Public.Check`, shared with the document's validation). "Turn off" returns to LAN only and forgets the
  token.
- **The unit's CA certificate** for the `.local` name: Caddy serves it at `/squirrel-ca.crt` (with 0039, whose
  restic clients need it), and the outside port is part of the public address, so the addresses squirrel gives out
  include it.
- **Renewals watched** (`internal/caddy/cert.go`): each Caddy pass, at most hourly, the manager asks its own Caddy
  for the certificate it serves for the public name and keeps its dates. An `https:certificate` alert fires once
  less than a sixth of its lifetime is left (Caddy renews with a third left, so that's days of failed renewals,
  whatever the lifetime), or when the name has had no certificate for a day. Settings → Public address shows the
  issuer and expiry; `squirrel_https_certificate_expiry_timestamp_seconds` is the metric.
- **Left:**
  - the CT-log note in the owner docs when they exist (it's in the
    dashboard now); the setup wizard (0016) offers the same form;

## Progress (2026-12-28)
- **An own domain without DuckDNS** (the author): Settings → Public address (and the wizard's step) offers "how Let's
  Encrypt checks the name is yours": through DuckDNS, as before, or **directly**. Directly, the configuration holds
  `public.direct` with the domain and the outside port, no DuckDNS name, and the DuckDNS token is forgotten. Caddy
  serves the name with its default challenges and no dynamic DNS. The page says what to forward: outside 443, or
  outside 80 to the unit's 80 as well.
- **Verified:** unit tests (the configuration's checks, the Caddyfile, the reconciler needing no token, the form);
  `caddy validate` on the rendered file; and a real issuance: Caddy with squirrel's rendered Caddyfile obtained a
  certificate from Pebble (Let's Encrypt's test CA) over HTTP-01, with the setup network's plain-HTTP site in the
  same file.
