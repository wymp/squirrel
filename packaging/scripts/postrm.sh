#!/bin/sh
set -e
# Purging removes squirrel's configuration and the unit's identity. It never touches data drives.
if [ "$1" = "purge" ]; then
  rm -rf /var/lib/squirrel/manager /var/lib/squirrel/syncthing /var/lib/squirrel/caddy /var/lib/squirrel/caddy-config /var/lib/squirrel/restic-auth /var/lib/squirrel/backup-job /var/lib/squirrel/backup /var/lib/squirrel/maintenance-job /var/lib/squirrel/maintenance /var/lib/squirrel/copy-job /var/lib/squirrel/copy /var/lib/squirrel/unit.json
  # The identity holds the unit key; keep a copy unless the owner deletes it, so a purge can't strand encrypted drives.
  if [ -d /var/lib/squirrel/identity ]; then
    echo "squirrel: kept /var/lib/squirrel/identity (the unit key unlocks this unit's drives); delete it by hand if you mean to" >&2
  fi
fi
