#!/bin/bash
# Boots a built image's root filesystem in a container (task 0009) and checks what its first boot must do: make the
# unit's own identity and card, start the manager and the helper, load squirrel's firewall table, and turn SSH on.
# It can't check the parts that need a Raspberry Pi (resizing, Imager's settings, the setup network); 0067 does.
#
#   test/image-smoke.sh squirrel-<version>-raspios-<date>-arm64.img.xz
#
# SQUIRREL_SMOKE_KEEP=1 keeps the container (and its image) to look at.
# Needs root-equivalent Docker (privileged containers and loop devices) and, off arm64, qemu registered for arm64.
set -euo pipefail

img="$(realpath "${1:?usage: $0 IMAGE.img.xz}")"
name="squirrel-image-smoke-$$"
tag="squirrel-image-smoke:$$"
work="$(mktemp -d)"

cleanup() {
  set +e
  if [ -n "${SQUIRREL_SMOKE_KEEP:-}" ]; then
    echo "kept the container $name"
  else
    docker rm -f "$name" >/dev/null 2>&1
    docker rmi "$tag" >/dev/null 2>&1
  fi
  docker run --rm --privileged -v /dev:/dev -v "$work:/work" debian:trixie sh -c \
    'umount /work/root/boot/firmware /work/root 2>/dev/null; [ -s /work/loop ] && losetup -d "$(cat /work/loop)"; rm -rf /work/*' >/dev/null 2>&1
  rm -rf "$work"
}
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
in_unit() { docker exec "$name" sh -c "$1"; }
out() { in_unit "$1" 2>/dev/null || true; }

echo "== unpacking"
xz -dc "$img" > "$work/image.img"
# The image's two partitions, mounted where the OS expects them, packed into a container image.
docker run --rm --privileged -v /dev:/dev -v "$work:/work" debian:trixie sh -ec '
  loop="$(losetup --find --show --partscan /work/image.img)"; echo "$loop" > /work/loop
  for _ in $(seq 10); do [ -b "${loop}p2" ] && break; sleep 1; done
  mkdir -p /work/root && mount -o ro "${loop}p2" /work/root && mount -o ro "${loop}p1" /work/root/boot/firmware
  tar -C /work/root --numeric-owner -cf /work/rootfs.tar .
  umount /work/root/boot/firmware /work/root; losetup -d "$loop"; rm /work/loop'
docker import --platform linux/arm64 "$work/rootfs.tar" "$tag" >/dev/null
rm -f "$work/rootfs.tar" "$work/image.img"

echo "== first boot"
[ -z "$(docker images -q "$tag")" ] && fail "couldn't import the image"
docker create --name "$name" --platform linux/arm64 --privileged --cgroupns=host \
  -v /sys/fs/cgroup:/sys/fs/cgroup:rw --tmpfs /run --tmpfs /run/lock "$tag" /sbin/init >/dev/null
# The image mounts its partitions by PARTUUID, which a container hasn't got: without this it stops in emergency mode.
: > "$work/fstab"
docker cp "$work/fstab" "$name:/etc/fstab"
docker start "$name" >/dev/null
# Not "the system is running": Raspberry Pi OS's own first-boot steps (the first-user wizard, cloud-init) can hold it
# at "starting" in a container. squirrel's services don't wait for them.
for _ in $(seq 150); do grep -q version <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" && break; sleep 2; done

grep -qx active <<<"$(out 'systemctl is-active squirrel-firstboot.service')" || { out 'journalctl -u squirrel-firstboot -n 30 --no-pager'; fail "first boot didn't run"; }
in_unit 'test -s /var/lib/squirrel/identity/bundle.json' || fail "no unit identity"
in_unit 'test -s /boot/firmware/squirrel-card.txt' || fail "no unit card on the boot partition"
id="$(out 'sed -n "s/.*\"unit_id\": \"\([^\"]*\)\".*/\1/p" /var/lib/squirrel/unit.json')"
[ -n "$id" ] || fail "no unit ID"
grep -q '"version"' <<<"$(out 'curl -fs 127.0.0.1:8080/healthz')" || { out 'journalctl -u squirrel-manager -n 30 --no-pager'; fail "the manager isn't answering"; }
grep -q '"state":"active"' <<<"$(out 'runuser -u squirrel -- squirrel-helper call service.status "{\"unit\":\"squirrel-manager.service\"}"')" \
  || fail "the manager's user can't reach the helper"
for _ in $(seq 30); do grep -q 8384 <<<"$(out 'nft list table inet squirrel')" && break; sleep 2; done
grep -q 8384 <<<"$(out 'nft list table inet squirrel')" || fail "squirrel's firewall table isn't loaded"
grep -qx enabled <<<"$(out 'systemctl is-enabled ssh.service')" || fail "SSH isn't on"
echo "ok: $id made its own identity and card on first boot; the manager, helper and firewall table are up; SSH is on"
echo PASS
