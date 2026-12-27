#!/bin/sh
set -e
# Removing squirrel takes its .local alias out of avahi's hosts file (task 0010): the owner's lines stay.
if [ "$1" = "remove" ] || [ "$1" = "purge" ]; then
  if [ -f /etc/avahi/hosts ] && grep -q '^# squirrel: begin' /etc/avahi/hosts; then
    sed -i '/^# squirrel: begin/,/^# squirrel: end/d' /etc/avahi/hosts
    systemctl try-reload-or-restart avahi-daemon.service >/dev/null 2>&1 || true
  fi
fi
# Purging removes squirrel's configuration and the unit's identity. It never touches data drives.
if [ "$1" = "purge" ]; then
  rm -rf /var/lib/squirrel/manager /var/lib/squirrel/syncthing /var/lib/squirrel/caddy /var/lib/squirrel/caddy-config /var/lib/squirrel/restic-auth /var/lib/squirrel/backup-job /var/lib/squirrel/backup /var/lib/squirrel/maintenance-job /var/lib/squirrel/maintenance /var/lib/squirrel/copy-job /var/lib/squirrel/copy /var/lib/squirrel/unit.json /var/lib/squirrel/firewall.nft
  # The identity holds the unit key; keep a copy unless the owner deletes it, so a purge can't strand encrypted drives.
  if [ -d /var/lib/squirrel/identity ]; then
    echo "squirrel: kept /var/lib/squirrel/identity (the unit key unlocks this unit's drives); delete it by hand if you mean to" >&2
  fi
fi
