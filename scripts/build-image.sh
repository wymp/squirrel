#!/bin/bash
# Builds squirrel's Raspberry Pi image (task 0009, decision S30): the newest Raspberry Pi OS Lite (64-bit), exactly as
# Raspberry Pi publishes it, with `apt install squirrel` done ahead of time and SSH turned on. Nothing else changes:
# the base's first-boot steps (resizing the root filesystem, Raspberry Pi Imager's cloud-init customisation, new SSH
# host keys) run as they would on the stock image, and the unit's identity is made on its own first boot.
#
#   sudo scripts/build-image.sh OUTDIR
#
# Needs root (loop devices and mounts), curl, xz, sfdisk, e2fsck/resize2fs and python3; on a machine that isn't arm64,
# qemu-user-static registered for arm64 (binfmt_misc). CI builds on an arm64 runner.
#
# Environment:
#   SQUIRREL_APT_URL   squirrel's apt repository (default https://wymp.github.io/squirrel/apt/)
#   SQUIRREL_SUITE     stable (default) or testing
#   SQUIRREL_BASE_URL  a particular Raspberry Pi OS Lite image (.img.xz) instead of the newest; with
#                      SQUIRREL_BASE_SHA256, the sha256 of the uncompressed .img
#   SQUIRREL_GROW_MB   how much room to add to the root filesystem for squirrel (default 768)
#   SQUIRREL_DEBS      a directory of squirrel .deb files to install over the repository's (testing a build)
#
# Leaves in OUTDIR: squirrel-<version>-raspios-<date>-arm64.img.xz, its .sha256, and image.json (the facts the release
# and Raspberry Pi Imager's repository list need).
set -euo pipefail

OS_LIST=https://downloads.raspberrypi.com/os_list_imagingutility_v4.json
APT_URL="${SQUIRREL_APT_URL:-https://wymp.github.io/squirrel/apt/}"
SUITE="${SQUIRREL_SUITE:-stable}"
GROW_MB="${SQUIRREL_GROW_MB:-768}"
here="$(cd "$(dirname "$0")" && pwd)"

die() { echo "build-image: $*" >&2; exit 1; }
[ $# -eq 1 ] || die "usage: $0 OUTDIR"
[ "$(id -u)" -eq 0 ] || die "run as root"
out="$(mkdir -p "$1" && cd "$1" && pwd)"
work="$(mktemp -d)"
root="$work/root"
loop=""

cleanup() {
  set +e
  for m in boot/firmware dev/pts dev proc sys run; do
    mountpoint -q "$root/$m" && umount -l "$root/$m"
  done
  mountpoint -q "$root" && umount -l "$root"
  [ -n "$loop" ] && losetup -d "$loop"
  rm -rf "$work"
}
trap cleanup EXIT

# The base: the newest Raspberry Pi OS Lite (64-bit) from Imager's own list, unless one is given.
if [ -n "${SQUIRREL_BASE_URL:-}" ]; then
  base_url="$SQUIRREL_BASE_URL"
  base_sha="${SQUIRREL_BASE_SHA256:?SQUIRREL_BASE_SHA256 is needed with SQUIRREL_BASE_URL}"
  base_entry='{}'
else
  curl -fsSL "$OS_LIST" -o "$work/os_list.json" || die "couldn't fetch Raspberry Pi Imager's OS list"
  base_entry="$(python3 -I "$here/image-entry.py" base "$work/os_list.json")" || die "no Raspberry Pi OS Lite (64-bit) in Imager's list"
  base_url="$(python3 -I -c 'import json,sys; print(json.load(sys.stdin)["url"])' <<<"$base_entry")"
  base_sha="$(python3 -I -c 'import json,sys; print(json.load(sys.stdin)["extract_sha256"])' <<<"$base_entry")"
fi
base_name="$(basename "$base_url" .img.xz)"   # 2026-12-24-raspios-trixie-arm64-lite
base_date="${base_name:0:10}"
[[ "$base_date" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || die "can't read the release date from $base_url"

echo "== base: $base_name"
curl -fL --retry 3 -o "$work/base.img.xz" "$base_url" || die "couldn't download $base_url"
xz -dc "$work/base.img.xz" > "$work/image.img"
rm "$work/base.img.xz"
echo "$base_sha  $work/image.img" | sha256sum -c --quiet - || die "the base image doesn't match its published checksum"

echo "== room for squirrel: +${GROW_MB} MB on the root partition"
truncate -s "+${GROW_MB}M" "$work/image.img"
echo ", +" | sfdisk --quiet --no-reread -N 2 "$work/image.img"
loop="$(losetup --find --show --partscan "$work/image.img")"
for _ in $(seq 10); do [ -b "${loop}p2" ] && break; sleep 1; done
[ -b "${loop}p2" ] || die "the image's partitions didn't appear"
e2fsck -fy "${loop}p2" >/dev/null || [ $? -le 1 ] || die "the root filesystem has errors"
resize2fs -p "${loop}p2" >/dev/null

mkdir -p "$root"
mount "${loop}p2" "$root"
mount "${loop}p1" "$root/boot/firmware"
mount --bind /dev "$root/dev"
mount --bind /dev/pts "$root/dev/pts"
mount -t proc proc "$root/proc"
mount -t sysfs sys "$root/sys"
mount -t tmpfs tmpfs "$root/run"

# Name resolution inside, put back afterwards exactly as it was (on Raspberry Pi OS it's a link NetworkManager owns).
resolv_saved=""
if [ -e "$root/etc/resolv.conf" ] || [ -L "$root/etc/resolv.conf" ]; then
  mv "$root/etc/resolv.conf" "$work/resolv.conf.saved"
  resolv_saved=1
fi
cp -L /etc/resolv.conf "$root/etc/resolv.conf"
# Nothing starts during the build: the image's services start on its own first boot.
printf '#!/bin/sh\nexit 101\n' > "$root/usr/sbin/policy-rc.d"
chmod 0755 "$root/usr/sbin/policy-rc.d"
keys_before="$(cd "$root/etc/ssh" && ls ssh_host_* 2>/dev/null || true)"

echo "== installing squirrel from $APT_URL ($SUITE)"
cp "$here/install.sh" "$root/tmp/squirrel-install.sh"
chroot "$root" env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin LANG=C.UTF-8 DEBIAN_FRONTEND=noninteractive \
  SQUIRREL_APT_URL="$APT_URL" SQUIRREL_SUITE="$SUITE" sh /tmp/squirrel-install.sh
if [ -n "${SQUIRREL_DEBS:-}" ]; then
  mkdir -p "$root/tmp/squirrel-debs"
  cp "$SQUIRREL_DEBS"/*.deb "$root/tmp/squirrel-debs/"
  chroot "$root" sh -c 'DEBIAN_FRONTEND=noninteractive apt-get install -y -qq /tmp/squirrel-debs/*.deb'
  rm -rf "$root/tmp/squirrel-debs"
fi
# shellcheck disable=SC2016 # dpkg-query's format, not the shell's
version="$(chroot "$root" dpkg-query -W -f '${Version}' squirrel)"
echo "== squirrel $version installed"

# SSH on (the author, 2026-12-27). Raspberry Pi OS makes the host keys on first boot; squirrel's first boot does too.
chroot "$root" systemctl enable ssh.service >/dev/null 2>&1 || chroot "$root" systemctl enable ssh >/dev/null

# Checks: what must be true of every unit made from this image.
[ -z "$(ls "$root/var/lib/squirrel/identity" 2>/dev/null)" ] || die "the image holds a unit identity; every unit would share it"
[ ! -e "$root/var/lib/squirrel/unit.json" ] || die "the image holds a unit's public facts"
[ ! -e "$root/boot/firmware/squirrel-card.txt" ] || die "the image holds a unit card"
for u in squirrel-firstboot.service squirrel-helper.socket squirrel-manager.service squirrel-storage.service \
  squirrel-firewall.service squirrel-rollback.timer ssh.service; do
  [ "$(chroot "$root" systemctl is-enabled "$u" 2>/dev/null)" = enabled ] || die "$u isn't enabled in the image"
done
keys_after="$(cd "$root/etc/ssh" && ls ssh_host_* 2>/dev/null || true)"
if [ "$keys_after" != "$keys_before" ]; then
  # Something made host keys during the build: every unit would share them. Remove them; first boot makes new ones.
  (cd "$root/etc/ssh" && comm -13 <(echo "$keys_before") <(echo "$keys_after") | xargs -r rm -f)
fi

echo "== tidying"
chroot "$root" apt-get clean
rm -f "$root/usr/sbin/policy-rc.d" "$root/tmp/squirrel-install.sh"
rm -rf "$root/var/lib/apt/lists/"*
rm -f "$root/etc/resolv.conf"
[ -n "$resolv_saved" ] && mv "$work/resolv.conf.saved" "$root/etc/resolv.conf"
# Free blocks read as zeros, so the image compresses as well as the stock one.
fstrim "$root" 2>/dev/null || true
for m in boot/firmware dev/pts dev proc sys run; do umount "$root/$m"; done
umount "$root"
e2fsck -fy "${loop}p2" >/dev/null || [ $? -le 1 ] || die "the root filesystem has errors after the build"
losetup -d "$loop"
loop=""

name="squirrel-${version//\~/-}-raspios-${base_date}-arm64"
echo "== compressing $name.img.xz"
extract_size="$(stat -c %s "$work/image.img")"
extract_sha="$(sha256sum "$work/image.img" | cut -d' ' -f1)"
xz -T0 -6 -c "$work/image.img" > "$out/$name.img.xz"
(cd "$out" && sha256sum "$name.img.xz" > "$name.img.xz.sha256")
python3 -I "$here/image-entry.py" facts "$name" "$version" "$base_name" "$base_date" "$extract_size" "$extract_sha" \
  "$(stat -c %s "$out/$name.img.xz")" "$(cut -d' ' -f1 "$out/$name.img.xz.sha256")" <<<"$base_entry" > "$out/image.json"
echo "== done: $out/$name.img.xz"
