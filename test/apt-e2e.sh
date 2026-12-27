#!/usr/bin/env bash
# End-to-end test of installing and updating squirrel from its apt repository (tasks 0067, 0014), in containers:
#
#  1. Builds squirrel 0.1.0, 0.2.0 and a broken 0.3.0 (amd64) and a keyring package from a throwaway signing key.
#  2. Serves a signed repository holding 0.1.0, boots Debian trixie with systemd, installs an extra package and edits
#     a configuration file by hand (the owner's own changes, S22), then runs scripts/install.sh.
#  3. Checks the services, publishes 0.2.0, runs unattended-upgrade, and checks that 0.2.0 is running and the owner's
#     changes survived.
#  4. Publishes the broken 0.3.0, and checks it's rolled back to 0.2.0 and not installed again.
#  5. Re-signs the repository with a stranger's key and checks that apt refuses it.
#
# Usage: test/apt-e2e.sh    (SQUIRREL_E2E_KEEP=1 keeps the containers for a look.) Needs Docker (privileged containers), gpg, apt-ftparchive (apt-utils).
# The drive steps use the host kernel: loop devices, device-mapper volumes (released at the end) and dm-raid, which
# LVM loads from the host's /lib/modules for the mirror.
set -euo pipefail

repo="$(cd "$(dirname "$0")/.." && pwd)"
cd "$repo"
tmp="$(mktemp -d)"
net="squirrel-e2e-$$"
web="$net-web"; unit="$net-unit"
# The test drive's loop device and device-mapper volumes belong to the host's kernel, not the container: release them
# even when keeping the containers.
release_drive() {
  # Every squirrel service first: each has its own mount namespace, which can hold the volume open.
  docker exec "$unit" sh -c 'export DM_DISABLE_UDEV=1
    systemctl stop "squirrel-*" 2>/dev/null
    umount /srv/squirrel/data 2>/dev/null
    lvm vgchange --activate n squirrel >/dev/null 2>&1
    for m in /dev/mapper/squirrel-*; do [ -e "$m" ] && cryptsetup close "${m#/dev/mapper/}"; done
    for f in /root/drive*.img; do for l in $(losetup -j "$f" -O NAME -n 2>/dev/null); do losetup -d "$l"; done; done' >/dev/null 2>&1 || true
}
cleanup() {
  release_drive
  if [ -n "${SQUIRREL_E2E_KEEP:-}" ]; then echo "kept the containers ($unit, $web) and $tmp" >&2; return; fi
  docker rm -f "$web" "$unit" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT
step() { printf '\n== %s\n' "$*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
in_unit() { docker exec "$unit" sh -c "$1"; }
# The output of a command in the unit, or nothing if it fails (so checks read it with <<<, never through a pipe).
out() { in_unit "$1" 2>/dev/null || true; }
pkg_field() { out "dpkg-query -W -f '\${$2}' $1"; } # PACKAGE FIELD

step "throwaway signing key"
export GNUPGHOME="$tmp/gnupg"; mkdir -m 700 "$GNUPGHOME"
gpg --batch --quiet --pinentry-mode loopback --passphrase '' --quick-generate-key "squirrel e2e test" ed25519 cert 1d
fpr="$(gpg --with-colons --list-keys | awk -F: '$1=="fpr"{print $10; exit}')"
gpg --batch --quiet --pinentry-mode loopback --passphrase '' --quick-add-key "$fpr" ed25519 sign 1d
mkdir -p "$tmp/keys"; gpg --armor --export "$fpr" > "$tmp/keys/$fpr.asc"
# apt's verifier (sqv) refuses a signature from the same second as the key's binding signatures, which happens when
# the packages below are already built; let the clock move on.
sleep 2

step "packages"
rm -rf dist
make --no-print-directory deb-keyring KEYS_DIR="$tmp/keys" KEYRING_VERSION=2000.01.01 >/dev/null
mkdir -p "$tmp/v1" "$tmp/v2" "$tmp/v3"
for v in 0.1.0 0.2.0 0.3.0; do
  make --no-print-directory deb ARCH=amd64 DEB_VERSION="$v" VERSION="v$v" >/dev/null
done
scripts/package-tool syncthing amd64 >/dev/null
scripts/package-tool caddy amd64 >/dev/null
scripts/package-tool restic amd64 >/dev/null
scripts/package-tool rest-server amd64 >/dev/null
for v in 1 2; do
  cp dist/squirrel-archive-keyring_*.deb dist/squirrel-syncthing_*_amd64.deb dist/squirrel-caddy_*_amd64.deb dist/squirrel-restic_*_amd64.deb \
    dist/squirrel-rest-server_*_amd64.deb "dist/squirrel_0.$v.0_amd64.deb" "$tmp/v$v/"
done
# 0.3.0 is broken on purpose: its manager exits at once. The repository keeps 0.2.0 beside it, as the real one keeps
# the last few releases, so a rollback can install it again.
rm -rf "$tmp/broken"; dpkg-deb -R dist/squirrel_0.3.0_amd64.deb "$tmp/broken"
printf '#!/bin/sh\nexit 1\n' > "$tmp/broken/usr/bin/squirrel-manager"
dpkg-deb --root-owner-group -b "$tmp/broken" "$tmp/v3/squirrel_0.3.0_amd64.deb" >/dev/null
cp "$tmp/v2/"*.deb "$tmp/v3/"
publish() { # DEBDIR
  SIGNING_KEY="$fpr" scripts/apt-repo "$tmp/site/apt" stable="$1" >/dev/null
  cp dist/keyring/squirrel-archive-keyring.asc "$tmp/site/apt/"
  chmod -R a+rX "$tmp/site"
}
publish "$tmp/v1"

step "containers"
docker build -q -t squirrel-e2e-systemd - >/dev/null <<'EOF'
FROM debian:trixie-slim
RUN apt-get update -qq && apt-get install -y -qq systemd systemd-sysv curl ca-certificates kmod >/dev/null \
 && rm -rf /var/lib/apt/lists/*
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
EOF
docker network create "$net" >/dev/null
docker run -d --name "$web" --network "$net" --network-alias repo -v "$tmp/site:/site:ro" -w /site \
  python:3-slim python -m http.server 80 >/dev/null
docker run -d --name "$unit" --network "$net" --privileged --cgroupns=host \
  -v /sys/fs/cgroup:/sys/fs/cgroup:rw --tmpfs /run --tmpfs /run/lock \
  -v /lib/modules:/lib/modules:ro \
  -v "$repo/scripts/install.sh:/install.sh:ro" squirrel-e2e-systemd >/dev/null
for _ in $(seq 30); do grep -qE 'running|degraded' <<<"$(out 'systemctl is-system-running')" && break; sleep 1; done
# As systemd makes it on a real system (Docker leaves it private): mounts and unmounts reach services' namespaces.
in_unit 'mount --make-rshared /'

step "the owner's own changes"
in_unit 'mkdir -p /boot/firmware && apt-get update -qq && apt-get install -y -qq nano >/dev/null 2>&1' || fail "couldn't install the owner's package"
in_unit 'echo "# the owner was here" >> /etc/nanorc'
# As if avahi were installed (Raspberry Pi OS has it; its daemon isn't here), with a line of the owner's own.
in_unit 'mkdir -p /etc/avahi && echo "192.168.1.5 printer.local" > /etc/avahi/hosts'

step "install"
in_unit 'SQUIRREL_APT_URL=http://repo/apt/ sh /install.sh' > "$tmp/install.log" 2>&1 || { cat "$tmp/install.log"; fail "the installer failed"; }
tail -4 "$tmp/install.log"
grep -qx 0.1.0 <<<"$(pkg_field squirrel Version)" || fail "0.1.0 isn't installed"
for _ in $(seq 20); do in_unit 'curl -fs 127.0.0.1:8080/healthz' >/dev/null 2>&1 && break; sleep 1; done
grep -q '"version":"v0.1.0"' <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" || fail "the manager isn't answering as v0.1.0"
grep -qx "700 root" <<<"$(out 'stat -c "%a %U" /var/lib/squirrel/identity')" || fail "identity directory permissions"
in_unit 'test -s /boot/firmware/squirrel-card.html' || fail "no unit card on the boot partition"
grep -q '"state":"active"' <<<"$(out 'runuser -u squirrel -- squirrel-helper call service.status "{\"unit\":\"squirrel-manager.service\"}"')" \
  || fail "the manager's user can't reach the helper"
grep -q 'permission denied' <<<"$(in_unit 'runuser -u nobody -- squirrel-helper call ping' 2>&1 || true)" \
  || fail "another user reached the helper"
echo "ok: 0.1.0 installed, manager up, unit card written, helper answers only the manager"

step "squirrel's firewall table: its own ports only; the unit's name published beside the owner's"
for _ in $(seq 30); do grep -q 'tcp dport 22000 drop' <<<"$(out 'nft list table inet squirrel')" && break; sleep 1; done
rules="$(out 'nft list table inet squirrel')"
if ! { grep -q 'policy accept' <<<"$rules" && grep -q '8384' <<<"$rules" && grep -q 'tcp dport 22000 drop' <<<"$rules"; }; then
  echo "$rules"; fail "squirrel's table isn't loaded as a target's"
fi
grep -qx enabled <<<"$(out 'systemctl is-enabled squirrel-firewall.service')" || fail "the firewall's boot unit isn't enabled"
in_unit 'nft delete table inet squirrel && systemctl restart squirrel-firewall.service'
grep -q '8384' <<<"$(out 'nft list table inet squirrel')" || fail "the boot unit didn't load squirrel's table"
uid="$(out 'sed -n "s/.*\"unit_id\": \"\([^\"]*\)\".*/\1/p" /var/lib/squirrel/unit.json')"
for _ in $(seq 30); do grep -q " $uid.local\$" <<<"$(out 'cat /etc/avahi/hosts')" && break; sleep 1; done
hosts="$(out 'cat /etc/avahi/hosts')"
if ! { grep -q " $uid.local\$" <<<"$hosts" && grep -qx '192.168.1.5 printer.local' <<<"$hosts"; }; then
  echo "$hosts"; fail "the unit's name isn't published beside the owner's (hostname $(out hostname))"
fi
echo "ok: squirrel's table holds only its own ports and comes back at boot; $uid.local is published, the owner's line kept"

step "becoming a sync hub starts Syncthing with the unit's identity"
in_unit 'mkdir -p /srv/squirrel/data && systemctl stop squirrel-manager &&
  sed -i "s/\"sync_hub\": false/\"sync_hub\": true/" /var/lib/squirrel/manager/config.json &&
  systemctl start squirrel-manager'
for _ in $(seq 30); do grep -q '"Message":"running' <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" && break; sleep 1; done
grep -qx active <<<"$(out 'systemctl is-active squirrel-syncthing')" || fail "Syncthing isn't running"
device="$(out 'sed -n "s/.*\"syncthing_device_id\": \"\([^\"]*\)\".*/\1/p" /var/lib/squirrel/unit.json')"
# shellcheck disable=SC2016 # expands inside the unit
grep -qF "$device" <<<"$(out 'curl -fs -H "X-API-Key: $(sed -n "s/^STGUIAPIKEY=//p" /var/lib/squirrel/manager/syncthing.env)" 127.0.0.1:8384/rest/system/status')" \
  || fail "Syncthing doesn't have the unit's device ID ($device)"
grep -qx 403 <<<"$(out 'curl -s -o /dev/null -w "%{http_code}" 127.0.0.1:8384/rest/config/options')" \
  || fail "Syncthing's API answered without the key"
for _ in $(seq 30); do grep -q '22000' <<<"$(out 'nft list table inet squirrel')" || break; sleep 1; done
grep -q '22000' <<<"$(out 'nft list table inet squirrel')" && fail "a hub's firewall table still closes Syncthing's ports"
echo "ok: Syncthing runs as the hub, with the unit's device ID, and refuses requests without the key; its ports open"

step "Caddy: HTTPS on the LAN name, Syncthing's GUI behind the dashboard's login"
for _ in $(seq 20); do grep -qx active <<<"$(out 'systemctl is-active squirrel-caddy')" && break; sleep 1; done
grep -qx active <<<"$(out 'systemctl is-active squirrel-caddy')" || { out 'journalctl -u squirrel-caddy -n 30'; fail "Caddy isn't running"; }
id="$(out 'sed -n "s/.*\"unit_id\": \"\([^\"]*\)\".*/\1/p" /var/lib/squirrel/unit.json')"
setup_code="$(out 'sed -n "s/^Setup code:[[:space:]]*//p" /boot/firmware/squirrel-card.txt')"
# curl through Caddy, as a browser on the LAN would (the unit's own CA isn't trusted here, hence -k).
via() { out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar -c /tmp/jar -H 'Origin: https://$id.local' -o /dev/null -w '%{http_code} %{redirect_url}' $1"; }
grep -q "^200" <<<"$(via "https://$id.local/login")" || fail "no login page over HTTPS"
grep -q "^308 https://$id.local/login" <<<"$(via "http://$id.local/login --resolve $id.local:80:127.0.0.1")" \
  || fail "HTTP doesn't redirect to HTTPS"
grep -q "^303 https://$id.local/login" <<<"$(via "-H 'Accept: text/html' https://$id.local/syncthing/")" \
  || fail "Syncthing's GUI didn't send a logged-out browser to the login"
grep -q "^401" <<<"$(via "https://$id.local/syncthing/rest/system/status")" || fail "Syncthing's API answered without a login"
grep -q "^404" <<<"$(via "https://$id.local/healthz")" || fail "healthz answered through Caddy"
grep -q "^303" <<<"$(via "-d secret=$setup_code https://$id.local/login")" || fail "the setup code didn't log in"
grep -qE "^(200|303)" <<<"$(via "-d password=correct+horse+battery+staple -d again=correct+horse+battery+staple https://$id.local/settings/password")" \
  || fail "couldn't set the admin password"
grep -q "^200" <<<"$(via "https://$id.local/syncthing/")" || fail "Syncthing's GUI isn't reachable when logged in"
grep -q "^200" <<<"$(via "https://$id.local/syncthing")" || fail "the dashboard's Syncthing page isn't reachable"
grep -qF "$device" <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/syncthing/rest/system/status")" \
  || fail "Syncthing's API isn't reachable through Caddy when logged in"
grep -q "^401" <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -o /dev/null -w '%{http_code}' https://$id.local/syncthing/rest/system/status")" \
  || fail "Syncthing's API answered a request without the session"
echo "ok: $id.local serves the dashboard over HTTPS; Syncthing's GUI and API need the dashboard's login"

step "a backup target: a computer added in the dashboard backs up with plain restic, append-only"
in_unit 'systemctl stop squirrel-manager &&
  sed -i "s/\"backup_target\": false/\"backup_target\": true/" /var/lib/squirrel/manager/config.json &&
  systemctl start squirrel-manager'
# A hub already, so it serves itself (task 0036).
for _ in $(seq 30); do grep -q '"Message":"serving 1 source' <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" && break; sleep 1; done
grep -qx active <<<"$(out 'systemctl is-active squirrel-rest-server')" || { out 'journalctl -u squirrel-rest-server -n 20'; fail "rest-server isn't running"; }
# Caddy restarts to add the /restic/ route; wait until rest-server answers through it (401: it wants an account).
for _ in $(seq 30); do grep -q "^401" <<<"$(via "https://$id.local/restic/")" && break; sleep 1; done
src="$(via "-d name=e2e+laptop https://$id.local/backups/sources" | sed -n 's|^303 .*/backups/sources/||p')"
[ -n "$src" ] || fail "couldn't add a computer"
for _ in $(seq 30); do grep -q '"Message":"serving 2 sources' <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" && break; sleep 1; done
in_unit "grep -q ' $id.local' /etc/hosts || echo '127.0.0.1 $id.local' >> /etc/hosts"
# The page's instructions, as an owner would follow them.
in_unit "mkdir -p /root/.config/squirrel &&
  curl -sfk -o /root/.config/squirrel/$id-ca.crt https://$id.local/squirrel-ca.crt &&
  curl -sfk -b /tmp/jar -o /root/.config/squirrel/squirrel-$src.env 'https://$id.local/backups/sources/$src?download=env'" \
  || fail "couldn't download the CA certificate or the settings"
restic_as_client() { in_unit "set -a; . /root/.config/squirrel/squirrel-$src.env; set +a; /usr/libexec/squirrel/restic $1"; }
for f in /etc/hostname /etc/hostname; do # twice: forget would have one to delete
  # As the page's timer does: wait for the target's maintenance (its first pass may be running) rather than fail.
  restic_as_client "backup --quiet --retry-lock 5m $f" >/dev/null || fail "the computer couldn't back up through Caddy"
done
grep -q '"snapshots_count":2' <<<"$(restic_as_client 'stats --json --mode raw-data' 2>/dev/null)" || fail "the snapshots aren't there"
if restic_as_client 'forget --keep-last 1' >/dev/null 2>&1; then fail "a source deleted a snapshot"; fi
grep -q '"snapshots_count":2' <<<"$(restic_as_client 'stats --json --mode raw-data' 2>/dev/null)" || fail "a snapshot was deleted"
grep -q "Last backup" <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/backups")" || fail "no Backups page"
grep -q "^303" <<<"$(via "-X POST https://$id.local/backups/sources/$src/revoke")" || fail "couldn't revoke"
sleep 3
if restic_as_client 'snapshots' >/dev/null 2>&1; then fail "a revoked computer still connects"; fi
echo "ok: a computer added in the dashboard backs up through Caddy, can't delete snapshots, and is locked out when revoked"

step "the hub's own backups: a Syncthing folder, backed up from the dashboard"
# shellcheck disable=SC2016 # expands inside the unit
in_unit 'curl -fs -X POST -H "X-API-Key: $(sed -n "s/^STGUIAPIKEY=//p" /var/lib/squirrel/manager/syncthing.env)" \
  -d "{\"id\":\"docs-0001\",\"label\":\"Docs\",\"path\":\"/srv/squirrel/data/sync/Docs\"}" 127.0.0.1:8384/rest/config/folders' \
  || fail "couldn't add a Syncthing folder"
for _ in $(seq 20); do in_unit 'test -e /srv/squirrel/data/sync/Docs/.stfolder' && break; sleep 1; done
# shellcheck disable=SC2016 # expands inside the unit
in_unit 'for i in 1 2 3; do echo "doc $i" > /srv/squirrel/data/sync/Docs/doc$i.txt; done
  chown squirrel-syncthing: /srv/squirrel/data/sync/Docs/doc*.txt && chmod 0640 /srv/squirrel/data/sync/Docs/doc*.txt'
# This unit is also a target, so it backs up to itself as a source like any other (task 0036): no setup needed.
hubsrc=this-unit
grep -q "keeps its own backups" <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/backups")" \
  || fail "the hub doesn't back up to itself"
# Its settings, for checking the repository from outside below (as root, from the manager's secrets).
# shellcheck disable=SC2016 # expands inside the unit
in_unit 'sec() { sed -n "s/^ *\"target\.this-unit\.$1\": \"\(.*\)\",\?$/\1/p" /var/lib/squirrel/manager/secrets.json; }
  printf "RESTIC_REPOSITORY=rest:http://127.0.0.1:8085/this-unit/\nRESTIC_REST_USERNAME=this-unit\nRESTIC_REST_PASSWORD=%s\nRESTIC_PASSWORD=%s\n" \
    "$(sec rest_password)" "$(sec repo_password)" > /root/hub.env'
grep -q "^303" <<<"$(via "-X POST https://$id.local/backups/now")" || fail "couldn't start a backup"
for _ in $(seq 60); do grep -q '"snapshot"' <<<"$(out 'cat /var/lib/squirrel/backup/history.jsonl')" && break; sleep 1; done
grep -q '"set":"folder-docs-0001".*"snapshot"' <<<"$(out 'cat /var/lib/squirrel/backup/history.jsonl')" \
  || { out 'journalctl -u squirrel-backup -n 20'; fail "the folder wasn't backed up"; }
grep -q " files, " <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/backups")" || fail "the run isn't on the Backups page"
# Pairing (task 0040): the endpoint a target's manager calls is reachable through Caddy without a login or an Origin
# (410: no code waiting), and a code made in the dashboard shows there.
grep -q "^410" <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -o /dev/null -w '%{http_code}' -d '{\"sealed\":\"x\"}' https://$id.local/api/pair")" \
  || fail "the pairing endpoint isn't reachable for a target"
grep -q "^303" <<<"$(via "-X POST https://$id.local/backups/pairing")" || fail "couldn't make a pairing code"
grep -qE '<code class="code">[A-Z0-9]{4}-' <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/backups")" || fail "no pairing code shown"
echo "ok: the hub backs a Syncthing folder up from the dashboard, as an unprivileged service in Syncthing's group"

step "the target maintains its repositories on the drive: each set's retention, the floor, a check"
# An older set in the hub's repository, inbox-style: two snapshots from over a month ago and one now. The newest's
# policy (30 days) applies, so maintenance removes the two old ones; the Docs set's are all within the 14-day floor.
as_hub() { in_unit "set -a; . /root/hub.env; set +a; /usr/libexec/squirrel/restic $1"; }
# Each with its own data, so the prune has data to drop and an index to rewrite.
for when in "40 days ago" "39 days ago" "now"; do
  in_unit "mkdir -p /root/old && head -c 100000 /dev/urandom > /root/old/data &&
    set -a && . /root/hub.env && set +a && /usr/libexec/squirrel/restic backup --quiet --host $id --tag squirrel-set:old,squirrel-keep:within-30d --time \"\$(date -d '$when' '+%F %T')\" /root/old" >/dev/null \
    || fail "couldn't add the old set's snapshots"
done
grep -q "^303" <<<"$(via "-X POST https://$id.local/backups/maintenance")" || fail "couldn't start maintenance"
for _ in $(seq 60); do grep -q "removed 2 snapshots" <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/backups/sources/$hubsrc")" && break; sleep 1; done
page="$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/backups/sources/$hubsrc")"
if ! grep -q "removed 2 snapshots" <<<"$page" || ! grep -q "1/12 of the data" <<<"$page"; then
  out 'journalctl -u squirrel-maintenance -n 30'; fail "maintenance didn't apply the old set's retention"
fi
[ "$(as_hub 'snapshots --json --tag squirrel-set:old' | grep -o '"id"' | wc -l)" = 1 ] || fail "the old set's snapshots weren't removed"
[ -n "$(out "find /srv/squirrel/data/restic/$hubsrc -user squirrel-maint -type f | head -1")" ] || fail "the prune wrote nothing as squirrel-maint"
# What maintenance wrote stays readable to rest-server: the whole repository checks out through it, and backs up.
as_hub "check --read-data --retry-lock 2m" >/dev/null || fail "the repository doesn't check out through rest-server after maintenance"
as_hub "backup --quiet --host $id --tag squirrel-set:old /root/old" >/dev/null || fail "backing up after maintenance failed"
in_unit 'test -s /var/lib/squirrel/maintenance-job/job.json' || fail "no maintenance job"
if in_unit 'runuser -u squirrel-restic -- cat /var/lib/squirrel/maintenance-job/job.json' >/dev/null 2>&1; then
  fail "rest-server's account can read the repository passwords"
fi
echo "ok: maintenance pruned per the set's own policy as its own user, and rest-server still serves the repository"

step "relaying: a target with no public address pairs with a hub, which reaches it through a tunnel"
# The unit pairs with itself (task 0041): as a target with no public address it offers a tunnel key; as the hub it
# relays it, and backs up through the tunnel (WebSocket through Caddy) to the target's rest-server.
grep -q "^303" <<<"$(via "-X POST https://$id.local/backups/pairing")" || fail "couldn't make a pairing code"
code="$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/backups" | grep -oE '<code class="code">[A-Z0-9-]+' | sed 's/.*>//')"
grep -q "^303" <<<"$(via "--data-urlencode address=$id.local --data-urlencode code=$code https://$id.local/backups/pair")" \
  || { out 'journalctl -u squirrel-manager -n 20'; fail "relay pairing failed"; }
for _ in $(seq 30); do grep -q '<span class="ok">connected' <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/backups")" && break; sleep 1; done
page="$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/backups")"
grep -q "Relayed through $id:" <<<"$page" || fail "the target doesn't show its relay"
grep -q 'relayed through this hub:' <<<"$page" || fail "the hub doesn't show the relayed target"
[ "$(grep -c '<span class="ok">connected' <<<"$page")" = 2 ] || { out 'journalctl -u squirrel-manager -n 20'; fail "the tunnel isn't up"; }
in_unit 'truncate -s0 /var/lib/squirrel/backup/history.jsonl'
grep -q "^303" <<<"$(via "-X POST https://$id.local/backups/now")" || fail "couldn't start a backup"
relayed() { out 'cat /var/lib/squirrel/backup/history.jsonl' | grep '"snapshot"' | grep -vc '"destination":"this-unit"'; }
for _ in $(seq 60); do [ "$(relayed)" -ge 1 ] && break; sleep 1; done
[ "$(relayed)" -ge 1 ] || { out 'cat /var/lib/squirrel/backup/history.jsonl'; out 'journalctl -u squirrel-backup -n 20'; fail "no backup through the relay"; }
echo "ok: a target with no public address is relayed by its hub, and the hub backs up through the tunnel"

step "getting files back: a deleted folder, from the hub's own target and from the relayed one"
# A folder in the Syncthing folder, backed up to both targets (task 0037).
in_unit 'mkdir -p "/srv/squirrel/data/sync/Docs/Trip [1]/day 1" && echo one > "/srv/squirrel/data/sync/Docs/Trip [1]/day 1/a.txt" &&
  echo two > "/srv/squirrel/data/sync/Docs/Trip [1]/b.txt" && chown -R squirrel-syncthing: "/srv/squirrel/data/sync/Docs/Trip [1]" &&
  chmod -R u=rwX,g=rX,o= "/srv/squirrel/data/sync/Docs/Trip [1]"'
in_unit 'truncate -s0 /var/lib/squirrel/backup/history.jsonl'
grep -q "^303" <<<"$(via "-X POST https://$id.local/backups/now")" || fail "couldn't start a backup"
docs_runs() { out 'cat /var/lib/squirrel/backup/history.jsonl' | grep '"set":"folder-docs-0001"' | grep -c '"snapshot"'; }
for _ in $(seq 90); do [ "$(docs_runs)" -ge 2 ] && break; sleep 1; done
[ "$(docs_runs)" -ge 2 ] || { out 'cat /var/lib/squirrel/backup/history.jsonl'; fail "the folder wasn't backed up to both targets"; }
in_unit 'rm -rf "/srv/squirrel/data/sync/Docs/Trip [1]"'
page() { out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar 'https://$id.local$1'"; }
grep -q "Which target?" <<<"$(page /backups/restore)" || fail "no choice of targets to restore from"
relayed_dest="$(page /backups/restore | grep -oE 'restore\?dest=[a-z0-9-]+' | sed 's/.*=//' | grep -vx this-unit | head -1)"
[ -n "$relayed_dest" ] || fail "the relayed target isn't offered"
latest() { page "/backups/restore?dest=$1" | grep -oE "dest=$1&amp;snap=[0-9a-f]{64}" | head -1 | sed 's/.*snap=//'; }
restored() { # TEXT WHAT: wait for the restore whose status has TEXT to finish
  for _ in $(seq 60); do
    p="$(page /backups/restore)"
    grep -q "<h2>Restored</h2>" <<<"$p" && grep -q "$1" <<<"$p" && return 0
    sleep 1
  done
  page /backups/restore; out 'journalctl -u squirrel-restore -n 20'; fail "the restore didn't finish: $2"
}
# From the hub's own target, into a new folder beside the live files.
snap="$(latest this-unit)"
[ -n "$snap" ] || { page /backups/restore?dest=this-unit; fail "no backups listed at the hub's own target"; }
grep -q "Trip \[1\]/" <<<"$(page "/backups/restore?dest=this-unit&snap=$snap")" || fail "the folder isn't in the backup's listing"
grep -q "^200" <<<"$(via "'https://$id.local/backups/restore/download?dest=this-unit&snap=$snap&path=/doc1.txt'")" || fail "couldn't download a file"
grep -qx "doc 1" <<<"$(page "/backups/restore/download?dest=this-unit&snap=$snap&path=/doc1.txt")" || fail "the downloaded file is wrong"
grep -q "^303 https://$id.local/backups/restore?started=1" <<<"$(via "--data-urlencode dest=this-unit --data-urlencode snap=$snap \
  --data-urlencode at=/ --data-urlencode 'path=/Trip [1]' --data-urlencode mode=beside https://$id.local/backups/restore")" \
  || fail "couldn't start a restore"
restored "into <strong>Docs/Restored " "from the hub's own target"
grep -qx one <<<"$(out 'cat /srv/squirrel/data/sync/Docs/Restored\ */Trip\ \[1\]/day\ 1/a.txt')" || fail "the folder wasn't restored beside the live files"
grep -qx squirrel-syncthing <<<"$(out 'stat -c %U /srv/squirrel/data/sync/Docs/Restored\ */Trip\ \[1\]/b.txt')" || fail "restored files don't belong to Syncthing"
in_unit 'test ! -e /var/lib/squirrel/restore-job/job.json' || fail "the restore job (with a target's secrets) is still there"
# From the relayed target, where it was: writing over the live files needs the owner's yes.
snap="$(latest "$relayed_dest")"
[ -n "$snap" ] || fail "no backups listed at the relayed target"
form="--data-urlencode dest=$relayed_dest --data-urlencode snap=$snap --data-urlencode at=/ --data-urlencode 'path=/Trip [1]' --data-urlencode mode=over"
grep -q "^400" <<<"$(via "$form https://$id.local/backups/restore")" || fail "a restore over the live files ran without a yes"
grep -q "^303" <<<"$(via "$form --data-urlencode confirm=yes https://$id.local/backups/restore")" || fail "couldn't restore over the live files"
restored "over the files in Docs" "from the relayed target"
grep -qx one <<<"$(out 'cat "/srv/squirrel/data/sync/Docs/Trip [1]/day 1/a.txt"')" || fail "the folder isn't back where it was"
in_unit 'rm -rf /srv/squirrel/data/sync/Docs/Restored\ *'
echo "ok: a deleted folder comes back from the hub's own target and the relayed one, through the dashboard, as Syncthing's"

step "the overview, and a target's settings"
# The overview (task 0028), with real data: the unit's health, Syncthing's folder, and its backups.
ov="$(page /)"
grep -q "<dt>Up</dt>" <<<"$ov" || { echo "$ov"; fail "the overview doesn't show the unit's health"; }
grep -q "<td>Docs</td>" <<<"$ov" || { echo "$ov"; fail "the overview doesn't show Syncthing's folder"; }
grep -q "<td>Docs</td><td>This unit</td>" <<<"$ov" || { echo "$ov"; fail "the overview doesn't show the folder's backups"; }
[ "$(grep -c '<td>Docs</td><td>' <<<"$ov")" = 2 ] || fail "the overview doesn't show Docs to both targets"
grep -q "Next run " <<<"$ov" || fail "the overview doesn't show the next backup"

# A target's page (task 0043): Docs taken off the relayed target leaves the overview, and put back.
tp="$(page "/backups/targets/$relayed_dest")"
grep -q 'name="set" value="folder-docs-0001" checked' <<<"$tp" || { echo "$tp"; fail "the relayed target's page doesn't list Docs"; }
grep -q "^303 .*saved=1" <<<"$(via "-d shown=folder-docs-0001 -d upload=50 https://$id.local/backups/targets/$relayed_dest")" || fail "couldn't take Docs off the relayed target"
grep -q '"skip":\["folder-docs-0001"\],"upload_kib":6104' <<<"$(out 'cat /var/lib/squirrel/manager/config.json' | tr -d ' \n')" \
  || fail "Docs isn't skipped, or the upload limit isn't set, in the configuration"
[ "$(page / | grep -c '<td>Docs</td><td>')" = 1 ] || fail "the overview still shows Docs to the relayed target"
grep -q "^303" <<<"$(via "-d shown=folder-docs-0001 -d set=folder-docs-0001 https://$id.local/backups/targets/$relayed_dest")" || fail "couldn't put Docs back"
# The relayed target tells the hub about its space through the tunnel (no pool yet here, so nothing measured).
for _ in $(seq 30); do grep -qE "% used|It hasn't measured its space yet" <<<"$(page "/backups/targets/$relayed_dest")" && break; sleep 1; done
grep -qE "% used|It hasn't measured its space yet" <<<"$(page "/backups/targets/$relayed_dest")" \
  || { page "/backups/targets/$relayed_dest" | sed -n '/<h2>Space/,/section/p'; fail "the relayed target doesn't tell the hub its space"; }
echo "ok: the overview shows the unit's health, Syncthing's folder and its backups; a target takes the sets the owner chooses and tells the hub its space"

step "a drive: encrypted, pooled, holding what was there, and never mistaken for an empty folder when it's missing"
# A loop device stands in for a USB drive (task 0020); the helper offers loop devices only with this drop-in. The
# container's /dev has only the loop devices the host had when it started: make the next one's node if it's missing.
attach() {
  out "truncate -s $2 /root/$1.img && n=\$(losetup -f | cut -d' ' -f1) && { [ -e \$n ] || mknod \$n b 7 \${n#/dev/loop}; } && losetup --show \$n /root/$1.img"
}
in_unit 'mkdir -p /etc/systemd/system/squirrel-helper.service.d &&
  printf "[Service]\nEnvironment=SQUIRREL_STORAGE_ALLOW_LOOP=1\n" > /etc/systemd/system/squirrel-helper.service.d/test.conf &&
  systemctl daemon-reload && systemctl restart squirrel-helper.service'
dev="$(attach drive1 400M)"
[ -n "$dev" ] || fail "no loop device"
storage_page() { out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/settings/storage"; }
grep -q "value=\"$dev\"" <<<"$(storage_page)" || { storage_page; fail "the drive isn't offered in the dashboard"; }
# Erasing it needs the unit key's last characters, from the card.
grep -q "^400" <<<"$(via "--data-urlencode device=$dev -d erase=yes -d key_suffix=0000 https://$id.local/settings/storage/prepare")" \
  || fail "prepared a drive without the unit key"
suffix="$(out "sed -n 's/.*\"unit_key\": *\"[A-Z0-9-]*-\([A-Z0-9]\{4\}\)\".*/\1/p' /var/lib/squirrel/identity/bundle.json")"
grep -q "^303" <<<"$(via "--max-time 600 --data-urlencode device=$dev -d erase=yes -d key_suffix=$suffix https://$id.local/settings/storage/prepare")" \
  || { out 'journalctl -u squirrel-helper -u squirrel-storage -u squirrel-manager -n 30'; fail "preparing the drive failed"; }
grep -q "The data.*volume is mounted" <<<"$(storage_page | tr '\n' ' ')" || { storage_page | sed -n "/<main/,/<\/main>/p"; out "squirrel-helper call storage.status"; fail "the Storage page doesn't show the volume"; }
[ "$(out 'cryptsetup luksDump '"$dev"' | sed -n "s/^Version:[[:space:]]*//p"')" = 2 ] || fail "the drive isn't LUKS2"
[ "$(out 'findmnt -n -o SOURCE /srv/squirrel/data')" = /dev/mapper/squirrel-data ] || fail "the volume isn't mounted"
in_unit 'test -s /srv/squirrel/data/.squirrel-volume && test -s /srv/squirrel/data/sync/Docs/doc1.txt && test -s /srv/squirrel/data/restic/this-unit/config' \
  || fail "what was in the data directory didn't move onto the drive"
for _ in $(seq 30); do [ "$(out 'systemctl is-active squirrel-syncthing squirrel-rest-server' | sort -u)" = active ] && break; sleep 1; done
[ "$(out 'systemctl is-active squirrel-syncthing squirrel-rest-server' | sort -u)" = active ] || fail "the services didn't come back"
as_hub "check --retry-lock 2m" >/dev/null || fail "the hub's repository doesn't check out on the drive"
# Pull the drive: the volume stays offline, the services that use it stop, and nothing writes to the SD card.
# shellcheck disable=SC2016 # expands inside the unit
in_unit 'systemctl stop squirrel-storage squirrel-syncthing squirrel-rest-server && umount /srv/squirrel/data && export DM_DISABLE_UDEV=1 &&
  lvm vgchange --activate n squirrel >/dev/null && cryptsetup close "$(ls /dev/mapper | grep "^squirrel-[0-9a-f]")" && losetup -d '"$dev"
if in_unit 'timeout 200 systemctl start squirrel-syncthing' >/dev/null 2>&1; then fail "Syncthing started with its drive missing"; fi
grep -q "drive missing" <<<"$(out 'journalctl -u squirrel-storage -n 5')" || fail "the storage service didn't say the drive is missing"
# shellcheck disable=SC2016 # expands inside the unit
in_unit 'test -z "$(ls -A /srv/squirrel/data)"' || fail "something wrote to the SD card with the drive missing"
# Plug it back in: it unlocks with the key on the SD card, and everything starts again.
[ -n "$(attach drive1 400M)" ] || fail "couldn't plug the drive back in"
in_unit 'systemctl start squirrel-syncthing squirrel-rest-server' || fail "the drive didn't come back"
in_unit 'test -s /srv/squirrel/data/sync/Docs/doc1.txt' || fail "the data isn't back"
echo "ok: a drive becomes the encrypted pool with what was there, and a missing drive keeps the services off"

step "more drives: space online, a mirror, half a mirror only when the owner says so, and replacing drives"
lvsize() { out 'DM_DISABLE_UDEV=1 lvm lvs --noheadings --nosuffix --units m -o lv_size squirrel/data' | tr -d ' ' | cut -d. -f1; }
fssize() { out 'df -m --output=size /srv/squirrel/data | tail -1' | tr -d ' '; }
before="$(fssize)"
dev2="$(attach drive2 400M)"
[ -n "$dev2" ] || fail "no second loop device"
grep -q "^303" <<<"$(via "--max-time 600 --data-urlencode device=$dev2 -d mode=space -d erase=yes -d key_suffix=$suffix https://$id.local/settings/storage/add")" \
  || { out 'journalctl -u squirrel-helper -n 20'; fail "adding space failed"; }
[ "$(fssize)" -gt $((before + 300)) ] || fail "the filesystem didn't grow ($before MB, now $(fssize) MB)"
[ "$(out 'systemctl is-active squirrel-syncthing')" = active ] || fail "adding space stopped Syncthing"
# Replace the second drive with a bigger one: its data moves over (pvmove under systemd), it leaves, and the volume
# takes the extra space.
uuid2="$(out "cryptsetup luksUUID $dev2")"
dev2b="$(attach drive2b 500M)"
[ -n "$uuid2" ] && [ -n "$dev2b" ] || fail "no drive to replace with"
before="$(fssize)"
grep -q "^303" <<<"$(via "--max-time 600 --data-urlencode old=$uuid2 --data-urlencode device=$dev2b -d erase=yes -d key_suffix=$suffix https://$id.local/settings/storage/replace")" \
  || { out 'journalctl -u squirrel-helper -n 20'; fail "replacing a drive failed"; }
replaced() { ! grep -q "being replaced" <<<"$(storage_page)"; }
for _ in $(seq 180); do replaced && break; sleep 1; done
replaced || { out 'journalctl -u squirrel-drive-move -n 20'; out 'journalctl -u squirrel-manager -n 20'; fail "the replacement didn't finish"; }
in_unit "! cryptsetup status squirrel-$uuid2 >/dev/null" || fail "the old drive is still open"
[ "$(fssize)" -gt $((before + 50)) ] || fail "the filesystem didn't take the new drive's extra space ($before MB, now $(fssize) MB)"
in_unit 'test -s /srv/squirrel/data/sync/Docs/doc1.txt' || fail "the data didn't survive the move"
in_unit "losetup -d $dev2"
dev3="$(attach drive3 1G)"
[ -n "$dev3" ] || fail "no third loop device"
grep -q "^303" <<<"$(via "--max-time 600 --data-urlencode device=$dev3 -d mode=mirror -d erase=yes -d key_suffix=$suffix https://$id.local/settings/storage/add")" \
  || { out 'journalctl -u squirrel-helper -n 20'; fail "adding a mirror failed"; }
for _ in $(seq 120); do grep -q "either drive can fail" <<<"$(storage_page | tr '\n' ' ')" && break; sleep 1; done
grep -q "either drive can fail" <<<"$(storage_page | tr '\n' ' ')" || { storage_page | sed -n '/<main/,/<\/main>/p'; fail "the mirror didn't sync"; }
[ "$(out 'DM_DISABLE_UDEV=1 lvm lvs --noheadings -o segtype squirrel/data' | tr -d ' ')" = raid1 ] || fail "the volume isn't a mirror"
# Pull the mirror's new half: nothing starts until the owner agrees to carry on with the first half.
in_unit "systemctl stop 'squirrel-*' && umount /srv/squirrel/data && export DM_DISABLE_UDEV=1 && lvm vgchange --activate n squirrel >/dev/null &&
  for m in /dev/mapper/squirrel-*-*; do cryptsetup status \$m | grep -q 'device: *$dev3\$' && cryptsetup close \${m##*/}; done
  losetup -d $dev3 && systemctl start squirrel-helper.socket squirrel-manager squirrel-caddy" || fail "couldn't pull the drive"
if in_unit 'timeout 200 systemctl start squirrel-syncthing' >/dev/null 2>&1; then fail "Syncthing started with half the mirror missing"; fi
for _ in $(seq 30); do grep -q "Start without it" <<<"$(storage_page)" && break; sleep 1; done
grep -q "^303" <<<"$(via "-d confirm=yes https://$id.local/settings/storage/degraded")" || fail "the mirror didn't start on one drive"
for _ in $(seq 30); do [ "$(out 'systemctl is-active squirrel-syncthing')" = active ] && break; sleep 1; done
in_unit 'test -s /srv/squirrel/data/sync/Docs/doc1.txt' || fail "the data isn't there on one drive"
grep -q "running on one drive" <<<"$(storage_page)" || fail "the Storage page doesn't say the mirror is on one drive"
# Replace the missing half: the mirror rebuilds on a new drive, and the missing one leaves the pool.
missing="$(out 'cat /var/lib/squirrel/identity/storage.json' | tr -d ' \n' | grep -o '"uuid":"[^"]*"' | cut -d'"' -f4 |
  while read -r u; do in_unit "blkid --uuid $u" >/dev/null 2>&1 || echo "$u"; done)"
[ -n "$missing" ] || fail "no missing drive in the pool's state"
dev4="$(attach drive4 1G)"
grep -q "^303" <<<"$(via "--max-time 600 --data-urlencode old=$missing --data-urlencode device=$dev4 -d erase=yes -d key_suffix=$suffix https://$id.local/settings/storage/replace")" \
  || { out 'journalctl -u squirrel-helper -n 20'; fail "replacing the missing half failed"; }
for _ in $(seq 120); do grep -q "either drive can fail" <<<"$(storage_page | tr '\n' ' ')" && break; sleep 1; done
grep -q "either drive can fail" <<<"$(storage_page | tr '\n' ' ')" || { storage_page | sed -n '/<main/,/<\/main>/p'; fail "the mirror didn't rebuild"; }
grep -q "$missing" <<<"$(out 'cat /var/lib/squirrel/identity/storage.json')" && fail "the missing drive is still in the pool"
# Replace the first half while it's there: a third copy, then the old drive (and the one its copy spanned) leave.
uuid1="$(out "cryptsetup luksUUID $dev")"
dev5="$(attach drive5 1G)"
grep -q "^303" <<<"$(via "--max-time 600 --data-urlencode old=$uuid1 --data-urlencode device=$dev5 -d erase=yes -d key_suffix=$suffix https://$id.local/settings/storage/replace")" \
  || { out 'journalctl -u squirrel-helper -n 20'; fail "replacing a mirror half failed"; }
for _ in $(seq 180); do replaced && break; sleep 1; done
replaced || { out 'journalctl -u squirrel-manager -n 20'; fail "the mirror replacement didn't finish"; }
[ "$(out 'DM_DISABLE_UDEV=1 lvm pvs --noheadings -o pv_name' | grep -c squirrel)" = 2 ] || { out 'DM_DISABLE_UDEV=1 lvm pvs'; fail "the mirror isn't on two drives"; }
in_unit "! cryptsetup status squirrel-$uuid1 >/dev/null" || fail "the old half is still open"
in_unit 'test -s /srv/squirrel/data/sync/Docs/doc1.txt' || fail "the data didn't survive the replacement"
echo "ok: drives add space online or a mirror, are replaced online, and half a mirror runs only with the owner's go-ahead"

step "an offline copy: every repository onto a drive that's locked again when it's done"
copy_page() { page /backups/copy; }
copy_state() { out 'cat /var/lib/squirrel/copy/status.json' | tr -d ' \n' | grep -o '"state":"[a-z]*"' | cut -d'"' -f4; }
devc="$(attach drivecopy 300M)"
[ -n "$devc" ] || fail "no loop device for the copy drive"
grep -q "value=\"$devc\"" <<<"$(copy_page)" || { copy_page | sed -n '/<main/,/<\/main>/p'; fail "the drive isn't offered for copies"; }
grep -q "^303" <<<"$(via "--max-time 300 --data-urlencode device=$devc -d erase=yes -d key_suffix=$suffix https://$id.local/backups/copy/prepare")" \
  || { out 'journalctl -u squirrel-helper -n 20'; fail "preparing the copy drive failed"; }
in_unit "! test -e /dev/mapper/squirrel-copy" || fail "the copy drive was left open after preparing it"
uuidc="$(copy_page | grep -o 'name="drive" value="[^"]*"' | head -1 | cut -d'"' -f4)" || true
[ "$uuidc" = "$(out "cryptsetup luksUUID $devc")" ] || fail "the prepared drive isn't offered to copy to"
copied() { # N: start a copy and wait for it to finish
  grep -q "^303" <<<"$(via "-d drive=$uuidc https://$id.local/backups/copy/start")" || fail "couldn't start copy $1"
  for _ in $(seq 120); do grep -qE 'active|activating|deactivating' <<<"$(out 'systemctl is-active squirrel-copy-drive squirrel-copy' | grep -v inactive)" || break; sleep 1; done
  [ "$(copy_state)" = "done" ] || { out 'cat /var/lib/squirrel/copy/status.json'; out 'journalctl -u squirrel-copy-drive -u squirrel-copy -n 30'; fail "copy $1 didn't finish"; }
  in_unit "! test -e /dev/mapper/squirrel-copy && ! findmnt /srv/squirrel/copy >/dev/null" || fail "the copy drive wasn't locked after copy $1"
}
copied 1
grep -q "you can unplug it" <<<"$(copy_page)" || fail "the page doesn't say the drive can be unplugged"
copied 2
# Unplugged: the copy says so, rather than nothing.
in_unit "losetup -d $devc"
grep -q "^303" <<<"$(via "-d drive=$uuidc https://$id.local/backups/copy/start")" || fail "couldn't start a copy with the drive unplugged"
for _ in $(seq 60); do [ "$(copy_state)" = failed ] && break; sleep 1; done
grep -q "plug it in and copy again" <<<"$(copy_page)" || { out 'journalctl -u squirrel-copy-drive -u squirrel-copy -n 20'; fail "a copy with the drive unplugged didn't say so"; }
devc="$(attach drivecopy 300M)"
[ -n "$devc" ] || fail "couldn't plug the copy drive back in"
copied 3
# The copy opens with the unit's key and holds the hub's own repository, readable with its usual password.
# shellcheck disable=SC2016 # expands inside the unit
n="$(out 'squirrel-helper copy-attach >/dev/null && set -a && . /root/hub.env && set +a &&
  /usr/libexec/squirrel/restic -r /srv/squirrel/copy/restic/this-unit snapshots --json --no-lock; squirrel-helper copy-detach >/dev/null' | grep -o '"short_id"' | wc -l)"
[ "$n" -gt 0 ] && [ "$n" = "$(as_hub 'snapshots --json --no-lock' | grep -o '"short_id"' | wc -l)" ] || fail "the copy doesn't hold the hub's snapshots ($n)"
in_unit "! test -e /dev/mapper/squirrel-copy" || fail "the copy drive was left open after reading it"
in_unit "losetup -d $devc"
echo "ok: an offline copy holds every repository, and the drive is locked when it's done"

step "a new unit key: the drives re-keyed, the new card on the SD card, the old card opening nothing"
uk_page() { page /settings/unit-key; }
unit_key() { out "sed -n 's/.*\"unit_key\": *\"\([A-Z0-9-]*\)\".*/\1/p' /var/lib/squirrel/identity/bundle.json"; }
grep -q "Your card is still on the SD card" <<<"$(uk_page)" || { uk_page | sed -n '/<main/,/<\/main>/p'; fail "the page doesn't say the card is on the SD card"; }
old_key="$(unit_key)"
rotated="$(via "--max-time 300 -d key_suffix=$suffix -d confirm=yes https://$id.local/settings/unit-key/rotate")"
grep -q "^303 .*/settings/unit-key?rotated=1$" <<<"$rotated" \
  || { echo "$rotated"; out 'journalctl -u squirrel-helper -n 20'; fail "rotating the unit key failed"; }
new_key="$(unit_key)"
[ -n "$new_key" ] && [ "$new_key" != "$old_key" ] || fail "the unit key didn't change"
in_unit "grep -q '$new_key' /boot/firmware/squirrel-card.txt" || fail "the new card isn't on the boot partition"
grep -q "Your new card is on the SD card" <<<"$(page '/settings/unit-key?rotated=1')" || fail "the page doesn't point to the new card"
# Every pool drive opens with the new key, and not with the old one.
# shellcheck disable=SC2016 # expands inside the unit
members="$(out 'for u in $(sed -n "s/.*\"uuid\": \"\([^\"]*\)\".*/\1/p" /var/lib/squirrel/identity/storage.json); do blkid --uuid "$u"; done')"
[ -n "$members" ] || fail "no pool drives found"
for d in $members; do
  in_unit "cryptsetup open --test-passphrase --key-file /var/lib/squirrel/identity/drive.key $d" || fail "$d doesn't open with the new key"
  if in_unit "cryptsetup open --test-passphrase --key-file /var/lib/squirrel/identity/drive.key.previous $d" 2>/dev/null; then fail "$d still opens with the old key"; fi
done
in_unit 'test -s /srv/squirrel/data/sync/Docs/doc1.txt' || fail "the data isn't there after the rotation"
# The offline copy drive, unplugged during the rotation, takes the new key when it's next attached.
devc="$(attach drivecopy 300M)"
[ -n "$devc" ] || fail "couldn't plug the copy drive in"
in_unit 'squirrel-helper copy-attach && squirrel-helper copy-detach' >/dev/null || fail "the copy drive didn't open after the rotation"
in_unit "cryptsetup open --test-passphrase --key-file /var/lib/squirrel/identity/drive.key $devc" || fail "the copy drive wasn't re-keyed"
if in_unit "cryptsetup open --test-passphrase --key-file /var/lib/squirrel/identity/drive.key.previous $devc" 2>/dev/null; then fail "the copy drive still opens with the old key"; fi
in_unit "losetup -d $devc"
# The new card's characters remove it from the SD card; from here on the tests use the new card.
suffix="${new_key: -4}"
setup_code="$(out 'sed -n "s/^Setup code:[[:space:]]*//p" /boot/firmware/squirrel-card.txt')"
grep -q "^303" <<<"$(via "-d key_suffix=$suffix https://$id.local/settings/unit-key/card")" || fail "couldn't remove the new card from the SD card"
in_unit 'test ! -e /boot/firmware/squirrel-card.html && test ! -e /boot/firmware/squirrel-card.txt' || fail "the card is still on the boot partition"
echo "ok: a new unit key re-keys the drives (an offline copy drive when it's next attached) and leaves its card on the SD card until the owner has it"

step "SSH: a key added in the dashboard logs the owner's user in"
# The owner's login user, as Raspberry Pi Imager makes it.
in_unit 'id owner >/dev/null 2>&1 || useradd --create-home --uid 1000 --shell /bin/bash owner' || fail "couldn't make the owner's user"
pub="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOSxTIqgIcaHYb3T+L6h4jS2695YHn9fAXXyYn81N5su owner@laptop"
grep -q "^303" <<<"$(via "--data-urlencode 'key=$pub' https://$id.local/settings/ssh/keys")" \
  || { out 'journalctl -u squirrel-helper -n 20'; fail "couldn't add an SSH key"; }
[ "$(out 'cat /home/owner/.ssh/authorized_keys')" = "$pub" ] || fail "the key isn't in the owner's authorized_keys"
[ "$(out 'stat -c "%U %a" /home/owner/.ssh /home/owner/.ssh/authorized_keys' | tr '\n' ' ')" = "owner 700 owner 600 " ] || fail "the owner's ~/.ssh has the wrong owner or mode"
grep -q "owner@laptop" <<<"$(page /settings/ssh)" || fail "the SSH page doesn't list the key"
echo "ok: a key added in the dashboard goes into the owner's authorized_keys, theirs alone"

step "notifications: a webhook set up in the dashboard gets the test message"
# A webhook receiver next to the repository (the python image has what it takes).
docker exec -d "$web" python -c '
import http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        open("/tmp/hook.log", "ab").write(body + b"\n")
        self.send_response(200); self.end_headers()
http.server.HTTPServer(("", 8081), H).serve_forever()'
sleep 1
rev="$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/settings/notifications" | sed -n 's/.*name="revision" value="\([0-9]*\)".*/\1/p')"
grep -q "^303" <<<"$(via "--data-urlencode revision=$rev --data-urlencode webhook=http://repo:8081/hook https://$id.local/settings/notifications")" \
  || fail "couldn't save the notification settings"
grep -q "webhook: sent" <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar -c /tmp/jar -H 'Origin: https://$id.local' -X POST https://$id.local/settings/notifications/test")" \
  || fail "the test notification wasn't sent"
grep -q '"key":"test".*"unit":"'"$id"'"' <<<"$(docker exec "$web" cat /tmp/hook.log)" || fail "the webhook didn't get the test message"
echo "ok: notifications reach a webhook set up in the dashboard"

step "an existing Syncthing brought over: its identity, devices and folders"
in_unit '/usr/libexec/squirrel/syncthing generate --home=/root/oldhub --no-port-probing' > "$tmp/gen.log" 2>&1 || { cat "$tmp/gen.log"; fail "couldn't make the old hub"; }
oldid="$(grep -o '[A-Z0-9]\{7\}\(-[A-Z0-9]\{7\}\)\{7\}' "$tmp/gen.log" | head -1)"
[ -n "$oldid" ] || { cat "$tmp/gen.log"; fail "no device ID for the old hub"; }
in_unit "sed -i 's|</configuration>|<folder id=\"old-docs\" label=\"Old docs\" path=\"/mnt/disk/Archive\" type=\"sendreceive\"><device id=\"$oldid\"></device></folder></configuration>|' /root/oldhub/config.xml"
code="$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar -H 'Origin: https://$id.local' -o /tmp/import.html -w '%{http_code}' \
  -F confirm=yes -F cert=@/root/oldhub/cert.pem -F key=@/root/oldhub/key.pem -F config=@/root/oldhub/config.xml https://$id.local/settings/syncthing")"
if [ "$code" != 200 ] || ! grep -q "$oldid" <<<"$(out 'cat /tmp/import.html')"; then out 'cat /tmp/import.html'; fail "the import failed ($code)"; fi
grep -q "$oldid" <<<"$(out 'cat /var/lib/squirrel/unit.json')" || fail "the unit's public facts keep the old device ID"
in_unit 'test -d /srv/squirrel/data/sync/Archive/.stfolder' || fail "the folder wasn't made on the data volume"
# shellcheck disable=SC2016 # expanded in the container
stid() { out 'set -a; . /var/lib/squirrel/manager/syncthing.env; curl -fs -H "X-API-Key: $STGUIAPIKEY" 127.0.0.1:8384/rest/system/status' | grep -o '"myID": *"[^"]*"'; }
for _ in $(seq 60); do grep -q "$oldid" <<<"$(stid)" && break; sleep 1; done
grep -q "$oldid" <<<"$(stid)" || { stid; fail "Syncthing isn't running as the old hub"; }
echo "ok: Syncthing runs as the old hub, with its folder on the data volume"

step "metrics for the owner's monitoring"
grep -q "^303" <<<"$(via "-d action=new https://$id.local/settings/metrics")" || fail "couldn't turn metrics on"
token="$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/settings/notifications" | grep -o '<code class="token">[^<]*' | cut -d'>' -f2)"
[ -n "$token" ] || fail "no metrics token on the page"
scrape() { out "curl -sk --resolve $id.local:443:127.0.0.1 $1 https://$id.local/metrics"; }
metrics="$(scrape "-H 'Authorization: Bearer $token'")"
for want in '^squirrel_info{version="v0.1.0",unit="'"$id"'",hub="true"' '^squirrel_storage_mounted 1$' '^squirrel_storage_drive_present{' \
  '^squirrel_system_memory_bytes{kind="total"}' '^squirrel_reconcile_passes_total [1-9]'; do
  grep -q "$want" <<<"$metrics" || { echo "$metrics"; fail "the metrics lack $want"; }
done
[ "$(scrape "-o /dev/null -w '%{http_code}'")" = 401 ] || fail "metrics answered without the token"
echo "ok: metrics reach a scraper with the token, through Caddy, and no one else"

step "unattended update to 0.2.0"
publish "$tmp/v2"
in_unit 'apt-get update -qq && unattended-upgrade -v' > "$tmp/uu.log" 2>&1 || { cat "$tmp/uu.log"; fail "unattended-upgrade failed"; }
grep -q "origin=squirrel" "$tmp/uu.log" || { cat "$tmp/uu.log"; fail "squirrel's origin isn't allowed"; }
grep -qx 0.2.0 <<<"$(pkg_field squirrel Version)" || { cat "$tmp/uu.log"; fail "0.2.0 wasn't installed"; }
for _ in $(seq 20); do grep -q v0.2.0 <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" && break; sleep 1; done
grep -q '"version":"v0.2.0"' <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" || fail "the manager didn't restart as v0.2.0"
grep -q "the owner was here" <<<"$(out 'tail -1 /etc/nanorc')" || fail "the owner's edit was lost"
grep -q "install ok installed" <<<"$(pkg_field nano Status)" || fail "the owner's package was removed"
echo "ok: 0.2.0 installed unattended and running; the owner's package and edit survived"

step "a restart an update needs"
in_unit 'echo linux-image-test > /run/reboot-required.pkgs && touch /run/reboot-required'
rev="$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/settings/updates" | sed -n 's/.*name="revision" value="\([0-9]*\)".*/\1/p')"
# Saving with automatic restarts off reconciles at once, and keeps the container up.
grep -q "^303" <<<"$(via "--data-urlencode revision=$rev -d window=03:30 https://$id.local/settings/updates")" \
  || fail "couldn't save the update settings"
for _ in $(seq 20); do
  page="$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/settings/updates")"
  grep -q "needs a restart (linux-image-test)" <<<"$page" && break; sleep 1
done
grep -q "needs a restart (linux-image-test)" <<<"$page" || { echo "$page"; fail "the restart isn't shown"; }
grep -q "Automatic restarts are off" <<<"$page" || fail "automatic restarts are still on"
! grep -q "failed:" <<<"$page" || { echo "$page"; fail "the unattended run is shown as failed"; }
in_unit 'rm /run/reboot-required /run/reboot-required.pkgs'
echo "ok: the dashboard shows the restart an update needs"

step "a broken release is rolled back"
# 0.3.0's manager exits at once. After its grace period (none here), the checker reinstalls 0.2.0 and pins 0.3.0.
in_unit 'systemctl stop squirrel-rollback.timer && rm -f /var/lib/squirrel/rollback.json'
grep -q "0.2.0 is the baseline" <<<"$(out 'squirrel-helper rollback-check')" || { out 'squirrel-helper rollback-check'; fail "no baseline"; }
publish "$tmp/v3"
in_unit 'apt-get update -qq && unattended-upgrade' > "$tmp/uu3.log" 2>&1 || { cat "$tmp/uu3.log"; fail "unattended-upgrade failed"; }
grep -qx 0.3.0 <<<"$(pkg_field squirrel Version)" || { cat "$tmp/uu3.log"; fail "0.3.0 wasn't installed"; }
sleep 3
in_unit 'squirrel-helper rollback-check --grace 0' > "$tmp/rollback.log" 2>&1 || { cat "$tmp/rollback.log"; fail "the rollback failed"; }
grep -q "rolled back to 0.2.0" "$tmp/rollback.log" || { cat "$tmp/rollback.log"; fail "nothing was rolled back"; }
grep -qx 0.2.0 <<<"$(pkg_field squirrel Version)" || fail "0.2.0 isn't installed again"
for _ in $(seq 20); do grep -q v0.2.0 <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" && break; sleep 1; done
grep -q '"version":"v0.2.0"' <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" || fail "the manager isn't running as v0.2.0"
in_unit 'unattended-upgrade' > "$tmp/uu4.log" 2>&1 || true
grep -qx 0.2.0 <<<"$(pkg_field squirrel Version)" || fail "unattended-upgrade installed the bad release again"
for _ in $(seq 20); do
  page="$(out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar https://$id.local/settings/updates")"
  grep -q "0.3.0 didn't work on this unit" <<<"$page" && break; sleep 1
done
grep -q "0.3.0 didn't work on this unit" <<<"$page" || { echo "$page"; fail "the rollback isn't shown"; }
echo "ok: a release whose manager doesn't start is replaced by the last good one, and isn't installed again"

step "a lost card and a forgotten password: a new password left on the boot partition"
in_unit "printf 'a new password from the card\r\n' > /boot/firmware/squirrel-reset-password.txt"
# What a restart does: the helper's boot step, then the manager.
in_unit 'systemctl restart squirrel-firstboot && systemctl restart squirrel-manager' || fail "couldn't restart the unit's services"
for _ in $(seq 30); do grep -q '"version"' <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" && break; sleep 1; done
in_unit 'test ! -e /boot/firmware/squirrel-reset-password.txt' || fail "the password file is still on the boot partition"
in_unit 'test ! -e /var/lib/squirrel/manager/password-reset.json' || fail "the manager didn't take the new password"
grep -q "^200" <<<"$(via "https://$id.local/backups")" && fail "a session survived the reset"
grep -q "^303" <<<"$(via "-d secret=a+new+password+from+the+card https://$id.local/login")" \
  || { out 'journalctl -u squirrel-firstboot -u squirrel-manager -n 20'; fail "the password from the boot partition doesn't log in"; }
echo "ok: a password left on the boot partition becomes the admin password, ends every session, and is erased"

step "a factory reset: back to setup mode with the data kept, then with it erased"
# The unit is a hub and a target with a pool, folders, sources and backups (task 0018).
reset_page() { out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar -H 'Origin: https://$id.local' $1 https://$id.local/settings/reset"; }
grep -q "Nothing was reset" <<<"$(reset_page "-d key_suffix=0000 -d confirm=yes")" || fail "a reset went ahead with the wrong key characters"
grep -q "The unit is resetting" <<<"$(reset_page "-d key_suffix=$suffix -d confirm=yes")" || fail "couldn't start a factory reset"
reset_done() { # wait for the reset unit to finish and the manager to answer
  for _ in $(seq 90); do
    if ! grep -qE '^(active|activating)$' <<<"$(out 'systemctl is-active squirrel-factory-reset')" &&
      grep -q '"version"' <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')"; then return 0; fi
    sleep 1
  done
  out 'journalctl -u squirrel-factory-reset -n 30'; fail "the factory reset didn't finish"
}
reset_done
in_unit 'grep -q "\"sync_hub\": false" /var/lib/squirrel/manager/config.json' || fail "the configuration wasn't reset"
in_unit '! grep -q admin.password_hash /var/lib/squirrel/manager/secrets.json 2>/dev/null' || fail "the admin password survived"
for _ in $(seq 30); do grep -q "Setup code" <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 https://$id.local/login")" && break; sleep 1; done
grep -q "Setup code" <<<"$(out "curl -sk --resolve $id.local:443:127.0.0.1 https://$id.local/login")" || fail "the login doesn't ask for the setup code"
grep -qx "doc 1" <<<"$(out 'cat /srv/squirrel/data/sync/Docs/doc1.txt')" || fail "the data wasn't kept"
in_unit 'test -s /var/lib/squirrel/identity/bundle.json && test -s /var/lib/squirrel/identity/storage.json' || fail "the identity or the pool went"
if grep -qx active <<<"$(out 'systemctl is-active squirrel-syncthing')"; then fail "Syncthing still runs after the reset"; fi
# Set up again with the setup code, then reset and erase the drives.
in_unit 'rm -f /tmp/jar'
grep -q "^303" <<<"$(via "-d secret=$setup_code https://$id.local/login")" || fail "the setup code didn't log in after the reset"
grep -qE "^(200|303)" <<<"$(via "-d password=correct+horse+battery+staple -d again=correct+horse+battery+staple https://$id.local/settings/password")" \
  || fail "couldn't set the admin password after the reset"
# shellcheck disable=SC2016 # expands inside the unit
members="$(out 'for u in $(sed -n "s/.*\"uuid\": \"\([^\"]*\)\".*/\1/p" /var/lib/squirrel/identity/storage.json); do blkid --uuid "$u"; done')"
[ -n "$members" ] || fail "no pool drives found"
grep -q "Nothing was reset" <<<"$(reset_page "-d key_suffix=$suffix -d confirm=yes -d data=erase")" || fail "erasing went ahead without its own yes"
grep -q "The unit is resetting" <<<"$(reset_page "-d key_suffix=$suffix -d confirm=yes -d data=erase -d erase=yes")" || fail "couldn't start a reset that erases"
reset_done
in_unit 'test ! -e /var/lib/squirrel/identity/storage.json' || fail "the pool's record survived erasing"
for d in $members; do
  if in_unit "cryptsetup isLuks $d"; then fail "$d still has its encryption header"; fi
done
if in_unit 'ls /dev/mapper | grep -q squirrel'; then fail "a pool volume is still open"; fi
echo "ok: a factory reset returns the unit to setup mode, keeping its identity and data, or erasing the drives when asked"

step "a repository signed by a stranger"
export GNUPGHOME="$tmp/stranger"; mkdir -m 700 "$GNUPGHOME"
gpg --batch --quiet --pinentry-mode loopback --passphrase '' --quick-generate-key "stranger" ed25519 sign 1d
SIGNING_KEY=stranger scripts/apt-repo "$tmp/site/apt" stable="$tmp/v2" >/dev/null; chmod -R a+rX "$tmp/site"
in_unit 'apt-get update 2>&1' > "$tmp/stranger.log" || true
grep -qiE "signature|NO_PUBKEY|Missing key" "$tmp/stranger.log" || { cat "$tmp/stranger.log"; fail "apt accepted a stranger's signature"; }
echo "ok: refused"

printf '\nPASS\n'
