#!/bin/sh
set -e
if [ -d /run/systemd/system ] && [ "$1" = "remove" ]; then
  systemctl stop squirrel-manager.service || true
  systemctl disable squirrel-firstboot.service squirrel-manager.service >/dev/null || true
fi
