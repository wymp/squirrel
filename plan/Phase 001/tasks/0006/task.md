# 0006 - Spike: public HTTPS on any port

**Status:** Done (2026-12-25; [result](RESULT.md)); the CNAME path is verified live in task 0026  
**Phase:** Phase 001 - Foundations and spikes

## Goal
Prove S09: Caddy gets a Let's Encrypt certificate through DNS-01 for a DuckDNS name, and the dashboard works on an
arbitrary external port.

## Check
- The `caddy-dns/duckdns` module: build Caddy with it for arm64.
- **Own domain through CNAME delegation:** `_acme-challenge.<host>` CNAME pointing to the DuckDNS name.
- A dynamic-DNS updater (Caddy's dynamic-DNS module, or our own).
- Certificate renewal, rate limits, and behaviour when DuckDNS is down.

## Done when
A working configuration recorded here, tested with a forwarded non-standard port.
