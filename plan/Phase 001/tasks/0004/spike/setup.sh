#!/usr/bin/env bash
# Prepares credentials and test data for spike 0004, then starts the stack.
set -euo pipefail
cd "$(dirname "$0")"
docker compose down -v >/dev/null 2>&1 || true
rm -rf auth ca && mkdir -p auth ca data
rnd() { head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24; }
T1_PASS=$(rnd); HUB_PASS=$(rnd); LAPTOP_PASS=$(rnd)
# Tunnel credential for target t1, allowed only its own reverse listener.
printf '{ "t1:%s": ["^R:0.0.0.0:9001$"] }\n' "$T1_PASS" > auth/users.json
# The hub's chisel server key; the target pins its fingerprint.
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD/auth:/auth" jpillora/chisel:latest server --keygen /auth/server.key >/dev/null 2>&1
FP=$(timeout 5 docker run --rm -v "$PWD/auth:/auth:ro" jpillora/chisel:latest server --keyfile /auth/server.key --port 18999 2>&1 | grep -o 'Fingerprint [^ ]*' | awk '{print $2}' || true)
[ -n "$FP" ] || { echo "no fingerprint" >&2; exit 1; }
# rest-server accounts: the hub (a source) and a laptop (a restic client).
{ docker run --rm httpd:alpine htpasswd -nbB hub "$HUB_PASS"; docker run --rm httpd:alpine htpasswd -nbB laptop "$LAPTOP_PASS"; } | grep . > auth/htpasswd
chmod 644 auth/*
[ -f data/random.bin ] || head -c 300M /dev/urandom > data/random.bin
cat > .env <<ENV
CHISEL_FP=$FP
T1_AUTH=t1:$T1_PASS
HUB_PASS=$HUB_PASS
LAPTOP_PASS=$LAPTOP_PASS
ENV
# Start the hub first so Caddy creates its local CA; the target and clients trust it.
docker compose up -d hub-caddy chisel-server target-rest >/dev/null 2>&1
for i in $(seq 30); do docker compose exec -T hub-caddy test -f /data/caddy/pki/authorities/local/root.crt && break; sleep 1; done
docker compose exec -T hub-caddy wget -q -O /dev/null --no-check-certificate https://hub.test/ 2>/dev/null || true
sleep 2
docker compose exec -T hub-caddy cat /data/caddy/pki/authorities/local/root.crt > ca/root.crt
docker compose up -d >/dev/null 2>&1
echo "started; fingerprint $FP"
