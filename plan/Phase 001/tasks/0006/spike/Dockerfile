# Spike 0006: Caddy with the DuckDNS DNS provider (DNS-01) and the dynamic-DNS app, for amd64 (to run here) and
# arm64 (a Raspberry Pi).
FROM caddy:2-builder AS builder
RUN xcaddy build \
      --with github.com/caddy-dns/duckdns \
      --with github.com/mholt/caddy-dynamicdns \
      --output /out/caddy-amd64 \
 && GOOS=linux GOARCH=arm64 xcaddy build \
      --with github.com/caddy-dns/duckdns \
      --with github.com/mholt/caddy-dynamicdns \
      --output /out/caddy-arm64

FROM caddy:2
COPY --from=builder /out/caddy-amd64 /usr/bin/caddy
COPY --from=builder /out/caddy-arm64 /opt/caddy-arm64
