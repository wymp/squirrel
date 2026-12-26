#!/usr/bin/env bash
# End-to-end test of installing and updating squirrel from its apt repository (tasks 0067, 0014), in containers:
#
#  1. Builds squirrel 0.1.0 and 0.2.0 (amd64) and a keyring package from a throwaway signing key.
#  2. Serves a signed repository holding 0.1.0, boots Debian trixie with systemd, installs an extra package and edits
#     a configuration file by hand (the owner's own changes, S22), then runs scripts/install.sh.
#  3. Checks the services, publishes 0.2.0, runs unattended-upgrade, and checks that 0.2.0 is running and the owner's
#     changes survived.
#  4. Re-signs the repository with a stranger's key and checks that apt refuses it.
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
mkdir -p "$tmp/v1" "$tmp/v2"
for v in 0.1.0 0.2.0; do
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
echo "ok: Syncthing runs as the hub, with the unit's device ID, and refuses requests without the key"

step "Caddy: HTTPS on the LAN name, Syncthing's GUI behind the dashboard's login"
for _ in $(seq 20); do grep -qx active <<<"$(out 'systemctl is-active squirrel-caddy')" && break; sleep 1; done
grep -qx active <<<"$(out 'systemctl is-active squirrel-caddy')" || { out 'journalctl -u squirrel-caddy -n 30'; fail "Caddy isn't running"; }
id="$(out 'sed -n "s/.*\"unit_id\": \"\([^\"]*\)\".*/\1/p" /var/lib/squirrel/unit.json')"
code="$(out 'sed -n "s/^Setup code:[[:space:]]*//p" /boot/firmware/squirrel-card.txt')"
# curl through Caddy, as a browser on the LAN would (the unit's own CA isn't trusted here, hence -k).
via() { out "curl -sk --resolve $id.local:443:127.0.0.1 -b /tmp/jar -c /tmp/jar -H 'Origin: https://$id.local' -o /dev/null -w '%{http_code} %{redirect_url}' $1"; }
grep -q "^200" <<<"$(via "https://$id.local/login")" || fail "no login page over HTTPS"
grep -q "^308 https://$id.local/login" <<<"$(via "http://$id.local/login --resolve $id.local:80:127.0.0.1")" \
  || fail "HTTP doesn't redirect to HTTPS"
grep -q "^303 https://$id.local/login" <<<"$(via "-H 'Accept: text/html' https://$id.local/syncthing/")" \
  || fail "Syncthing's GUI didn't send a logged-out browser to the login"
grep -q "^401" <<<"$(via "https://$id.local/syncthing/rest/system/status")" || fail "Syncthing's API answered without a login"
grep -q "^404" <<<"$(via "https://$id.local/healthz")" || fail "healthz answered through Caddy"
grep -q "^303" <<<"$(via "-d secret=$code https://$id.local/login")" || fail "the setup code didn't log in"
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
as_hub "check --read-data" >/dev/null || fail "the repository doesn't check out through rest-server after maintenance"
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

step "a drive: encrypted, pooled, holding what was there, and never mistaken for an empty folder when it's missing"
# A loop device stands in for a USB drive (task 0020); the helper offers loop devices only with this drop-in. The
# container's /dev has only the loop devices the host had when it started: make the next one's node if it's missing.
attach() {
  out "truncate -s $2 /root/$1.img && n=\$(losetup -f) && { [ -e \$n ] || mknod \$n b 7 \${n#/dev/loop}; } && losetup --show \$n /root/$1.img"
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
as_hub "check" >/dev/null || fail "the hub's repository doesn't check out on the drive"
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

step "more drives: one adds space online, another makes a mirror, and half a mirror runs only when the owner says so"
lvsize() { out 'DM_DISABLE_UDEV=1 lvm lvs --noheadings --nosuffix --units m -o lv_size squirrel/data' | tr -d ' ' | cut -d. -f1; }
fssize() { out 'df -m --output=size /srv/squirrel/data | tail -1' | tr -d ' '; }
before="$(fssize)"
dev2="$(attach drive2 400M)"
[ -n "$dev2" ] || fail "no second loop device"
grep -q "^303" <<<"$(via "--max-time 600 --data-urlencode device=$dev2 -d mode=space -d erase=yes -d key_suffix=$suffix https://$id.local/settings/storage/add")" \
  || { out 'journalctl -u squirrel-helper -n 20'; fail "adding space failed"; }
[ "$(fssize)" -gt $((before + 300)) ] || fail "the filesystem didn't grow ($before MB, now $(fssize) MB)"
[ "$(out 'systemctl is-active squirrel-syncthing')" = active ] || fail "adding space stopped Syncthing"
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
echo "ok: drives add space online or a mirror, and half a mirror runs only with the owner's go-ahead"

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

step "a repository signed by a stranger"
export GNUPGHOME="$tmp/stranger"; mkdir -m 700 "$GNUPGHOME"
gpg --batch --quiet --pinentry-mode loopback --passphrase '' --quick-generate-key "stranger" ed25519 sign 1d
SIGNING_KEY=stranger scripts/apt-repo "$tmp/site/apt" stable="$tmp/v2" >/dev/null; chmod -R a+rX "$tmp/site"
in_unit 'apt-get update 2>&1' > "$tmp/stranger.log" || true
grep -qiE "signature|NO_PUBKEY|Missing key" "$tmp/stranger.log" || { cat "$tmp/stranger.log"; fail "apt accepted a stranger's signature"; }
echo "ok: refused"

printf '\nPASS\n'
