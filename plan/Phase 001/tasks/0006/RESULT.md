# Spike 0006 result: public HTTPS on any port (2026-12-25)

**Verdict: S09 works.** Caddy gets a browser-trusted Let's Encrypt certificate for a DuckDNS name through the DNS-01
challenge and serves it on a non-standard forwarded port (8443). Tested on a dev laptop behind a home router, with
external port 8443 forwarded to it. The configuration is in [`spike/`](spike/).

## What was tested

| Check | Result |
|---|---|
| Build Caddy with `caddy-dns/duckdns` (and `mholt/caddy-dynamicdns`) via `xcaddy`, amd64 and **arm64** | Caddy v2.11.9; both build in about a minute; the arm64 binary is 48 MB unstripped |
| DNS-01 issuance through DuckDNS, Let's Encrypt staging | Certificate in about **8 seconds** (challenge solved in ~4 s) |
| Production certificate on port 8443 | Trusted by the system store (`ssl_verify_result` 0), 90-day validity |
| Reaching the public name from outside through the forwarded port | Works (via the router's hairpin NAT, which loops the request out to the public address and back) |
| Dynamic DNS: `caddy-dynamicdns` with the same DuckDNS token | Updated the A record at start-up, rechecks every `check_interval` |
| DuckDNS unreachable during issuance (its API host blocked) | Clear errors, retries with exponential backoff (60 s, 120 s, …); dynamic-DNS update errors too |
| Own domain through CNAME delegation (`dns_challenge_override_domain`) | Configuration validates ([`Caddyfile.own-domain`](spike/Caddyfile.own-domain)); **not tested live**, which needs a domain whose DNS we control |
| Memory | About 16 MB resident, idle with one certificate |

## Findings for the implementation (task 0026)

- **Use Caddy's `dynamic_dns` app** (`mholt/caddy-dynamicdns`) for the address updates instead of writing our own:
  same token, IPv4 and IPv6, one fewer moving part. By default it learns the public address from public "what's my
  IP" services; that's inherent to any updater.
- **Ship our own Caddy build** with both modules (as S23 already plans), stripped (`-ldflags "-s -w"`).
- **Renewal survives DuckDNS outages:** Caddy renews when a third of the lifetime remains (about 30 days for 90-day
  certificates) and keeps serving the current certificate while it retries, so only an outage of weeks matters.
  Squirrel should alert when renewal keeps failing and when a certificate is within 14 days of expiry (0045).
- **One challenge at a time per DuckDNS name:** DuckDNS holds a single TXT record per name, so squirrel should never
  issue several certificates for one DuckDNS name in parallel (no wildcards plus the bare name). One host name per
  unit is fine.
- **Rate limits are per name:** `duckdns.org` is on the Public Suffix List, so Let's Encrypt counts each DuckDNS
  subdomain as its own registered domain.
- **Hostnames become public:** every issued certificate is published in Certificate Transparency logs. The owner
  docs should say so: a DuckDNS name isn't a secret.
- **Don't rely on hairpin NAT:** it worked on this router, but many don't support it. The dashboard should always
  show the LAN address (`squirrel-xxxxxxxx.local`) beside the public one.
- **Own domain:** Caddy's `dns_challenge_override_domain` points the challenge at the DuckDNS name; the owner adds
  `_acme-challenge.<host>` CNAME `<name>.duckdns.org`. Verify live in 0026 with a real domain.

## Reproducing

`spike/run.sh staging|production`, with `DUCKDNS_NAME` and `DUCKDNS_TOKEN` in an env file outside the repository
(default `~/.config/squirrel-spikes/duckdns.env`), after `docker build -t squirrel-spike-caddy spike/`.
