#!/bin/sh
set -e
if [ -d /run/systemd/system ] && [ "$1" = "remove" ]; then
  systemctl stop squirrel-manager.service squirrel-syncthing.service squirrel-caddy.service squirrel-rest-server.service squirrel-backup.service squirrel-restore.service squirrel-maintenance.service squirrel-copy.service squirrel-copy-drive.service squirrel-firewall.service squirrel-helper.socket squirrel-helper.service squirrel-rollback.timer || true
  systemctl disable squirrel-storage.service squirrel-firstboot.service squirrel-helper.socket squirrel-manager.service squirrel-syncthing.service squirrel-caddy.service squirrel-rest-server.service squirrel-firewall.service squirrel-rollback.timer >/dev/null || true
fi
