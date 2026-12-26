#!/bin/sh
set -e
if [ -d /run/systemd/system ] && [ "$1" = "remove" ]; then
  systemctl stop squirrel-manager.service squirrel-syncthing.service squirrel-helper.socket squirrel-helper.service || true
  systemctl disable squirrel-firstboot.service squirrel-helper.socket squirrel-manager.service squirrel-syncthing.service >/dev/null || true
fi
