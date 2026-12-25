#!/bin/sh
# Installs squirrel on an existing Raspberry Pi OS (or Debian 13+) system (decision S22, task 0067).
#
#   curl -fsSL https://wymp.github.io/squirrel/install.sh | sudo sh
#
# It adds squirrel's signing keys and apt source, installs the `squirrel` package, and prints the unit's setup code.
# Nothing else on the system is changed; uninstall with `sudo apt purge squirrel squirrel-archive-keyring`.
#
# The keys come from the same HTTPS site as this script, so trusting one means trusting the other. To check them
# independently, compare the fingerprints this prints with the ones in the repository's packaging/keyring/keys/.
#
# Environment (for testing): SQUIRREL_APT_URL (default https://wymp.github.io/squirrel/apt/), SQUIRREL_SUITE (stable).
set -eu

APT_URL="${SQUIRREL_APT_URL:-https://wymp.github.io/squirrel/apt/}"
SUITE="${SQUIRREL_SUITE:-stable}"
KEYRING=/usr/share/keyrings/squirrel-archive-keyring.asc
SOURCES=/etc/apt/sources.list.d/squirrel.sources

die() { echo "squirrel install: $*" >&2; exit 1; }

[ "$(id -u)" -eq 0 ] || die "run as root (pipe to 'sudo sh')"
[ -r /etc/os-release ] || die "can't identify this system (no /etc/os-release)"
# shellcheck source=/dev/null
. /etc/os-release
case "${ID:-}:${ID_LIKE:-}" in
  debian:*|raspbian:*|*:*debian*) ;;
  *) die "squirrel needs Raspberry Pi OS or Debian; this is ${PRETTY_NAME:-unknown}" ;;
esac
[ "${VERSION_ID:-0}" -ge 13 ] 2>/dev/null || die "squirrel needs Debian 13 (trixie) or newer; this is ${PRETTY_NAME:-unknown}"
arch="$(dpkg --print-architecture)"
case "$arch" in
  arm64|amd64) ;;
  *) die "squirrel has packages for arm64 and amd64; this system is $arch (use the 64-bit Raspberry Pi OS)" ;;
esac
command -v curl >/dev/null || { apt-get update -qq && apt-get install -y -qq curl ca-certificates; }

echo "Adding squirrel's signing keys..."
tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
curl -fsSL "${APT_URL%/}/squirrel-archive-keyring.asc" -o "$tmp" || die "couldn't download the keys from $APT_URL"
grep -q 'BEGIN PGP PUBLIC KEY BLOCK' "$tmp" || die "the keys at $APT_URL don't look like an OpenPGP keyring"
install -m 0644 "$tmp" "$KEYRING"
if command -v gpg >/dev/null; then
  gpg --show-keys --with-colons "$KEYRING" 2>/dev/null | awk -F: '$1=="fpr"{print "  key " $10}' | head -1
fi

# The same entry the squirrel-archive-keyring package ships, so installing that package takes it over cleanly.
cat > "$SOURCES" <<EOF
# Squirrel's packages: https://github.com/wymp/squirrel
# Change Suites to "testing" to get new versions about a week before everyone else.
Types: deb
URIs: $APT_URL
Suites: $SUITE
Components: main
Signed-By: $KEYRING
EOF
chmod 0644 "$SOURCES"

echo "Installing squirrel..."
apt-get update -qq || die "apt-get update failed; check the messages above"
apt-cache policy squirrel 2>/dev/null | grep -q 'Candidate: [0-9]' || die "squirrel isn't available from $APT_URL ($SUITE)"
DEBIAN_FRONTEND=noninteractive apt-get install -y -qq \
  -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold squirrel

echo
echo "Squirrel is installed."
for d in /boot/firmware /boot; do
  if [ -r "$d/squirrel-card.txt" ]; then
    code="$(sed -n 's/^Setup code:[[:space:]]*//p' "$d/squirrel-card.txt")"
    [ -n "$code" ] && echo "Setup code: $code"
    echo "Your unit card (Wi-Fi QR code, device ID and unit key) is $d/squirrel-card.html."
    echo "Copy it somewhere safe: the unit key unlocks this unit's drives."
    break
  fi
done
