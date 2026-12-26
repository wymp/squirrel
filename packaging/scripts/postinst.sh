#!/bin/sh
set -e
# Create the squirrel user and state directories.
if command -v systemd-sysusers >/dev/null 2>&1; then
  systemd-sysusers /usr/lib/sysusers.d/squirrel.conf
elif ! getent passwd squirrel >/dev/null; then
  useradd --system --user-group --home-dir /var/lib/squirrel/manager --no-create-home --shell /usr/sbin/nologin squirrel
fi
if ! command -v systemd-sysusers >/dev/null 2>&1 && ! getent passwd squirrel-syncthing >/dev/null; then
  useradd --system --user-group --home-dir /var/lib/squirrel/syncthing --no-create-home --shell /usr/sbin/nologin squirrel-syncthing
fi
if command -v systemd-tmpfiles >/dev/null 2>&1; then
  systemd-tmpfiles --create /usr/lib/tmpfiles.d/squirrel.conf
else
  install -d -m 0700 -o squirrel-syncthing -g squirrel-syncthing /var/lib/squirrel/syncthing
  install -d -m 0755 -o root -g root /var/lib/squirrel
  install -d -m 0700 -o root -g root /var/lib/squirrel/identity
  install -d -m 0700 -o squirrel -g squirrel /var/lib/squirrel/manager
fi
if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
  systemctl enable squirrel-firstboot.service squirrel-helper.socket squirrel-manager.service >/dev/null
  # On upgrades, restart the manager so the new version runs (first boot is a one-shot; it runs once per boot).
  if [ "$1" = "configure" ] && [ -n "$2" ]; then
    systemctl try-restart squirrel-helper.service squirrel-manager.service || true
  else
    systemctl start squirrel-firstboot.service squirrel-helper.socket squirrel-manager.service || true
  fi
fi
