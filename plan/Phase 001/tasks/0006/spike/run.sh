#!/usr/bin/env bash
# Runs spike 0006. Usage: run.sh [staging|production]. Reads DUCKDNS_NAME and DUCKDNS_TOKEN from an env file kept
# outside the repository (default ~/.config/squirrel-spikes/duckdns.env). Never prints the token.
set -euo pipefail
env_file="${DUCKDNS_ENV:-$HOME/.config/squirrel-spikes/duckdns.env}"
name="$(grep '^DUCKDNS_NAME=' "$env_file" | cut -d= -f2- | tr -d '"'"'"' ')"
sub="${name%.duckdns.org}"
case "${1:-staging}" in
  staging)    ca=https://acme-staging-v02.api.letsencrypt.org/directory; vol=sq0006-staging ;;
  production) ca=https://acme-v02.api.letsencrypt.org/directory; vol=sq0006-production ;;
  *) echo "usage: $0 [staging|production]" >&2; exit 2 ;;
esac
here="$(cd "$(dirname "$0")" && pwd)"
docker rm -f sq0006 >/dev/null 2>&1 || true
docker run -d --name sq0006 --env-file "$env_file" -e DUCKDNS_SUB="$sub" -e ACME_CA="$ca" \
  -v "$here/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$vol:/data" -p 8443:8443 squirrel-spike-caddy >/dev/null
echo "started sq0006 ($1) for $sub.duckdns.org:8443"
