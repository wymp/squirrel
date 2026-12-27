#!/bin/sh
set -e
# Create the squirrel user and state directories.
if command -v systemd-sysusers >/dev/null 2>&1; then
  systemd-sysusers /usr/lib/sysusers.d/squirrel.conf
elif ! getent passwd squirrel >/dev/null; then
  useradd --system --user-group --home-dir /var/lib/squirrel/manager --no-create-home --shell /usr/sbin/nologin squirrel
fi
if ! command -v systemd-sysusers >/dev/null 2>&1; then
  for pair in syncthing:syncthing caddy:caddy restic:restic-auth backup:backup maint:maintenance; do # user:home
    u="squirrel-${pair%%:*}"
    getent passwd "$u" >/dev/null ||
      useradd --system --user-group --home-dir "/var/lib/squirrel/${pair#*:}" --no-create-home --shell /usr/sbin/nologin "$u"
  done
fi
if command -v systemd-tmpfiles >/dev/null 2>&1; then
  systemd-tmpfiles --create /usr/lib/tmpfiles.d/squirrel.conf
else
  install -d -m 0700 -o squirrel-syncthing -g squirrel-syncthing /var/lib/squirrel/syncthing
  install -d -m 0755 -o root -g root /var/lib/squirrel
  install -d -m 0700 -o root -g root /var/lib/squirrel/identity
  install -d -m 0700 -o squirrel -g squirrel /var/lib/squirrel/manager
  install -d -m 0700 -o squirrel-caddy -g squirrel-caddy /var/lib/squirrel/caddy
  install -d -m 2750 -o squirrel -g squirrel-caddy /var/lib/squirrel/caddy-config
  install -d -m 2750 -o squirrel -g squirrel-restic /var/lib/squirrel/restic-auth
  install -d -m 2750 -o squirrel -g squirrel-backup /var/lib/squirrel/backup-job
  install -d -m 2750 -o squirrel-backup -g squirrel /var/lib/squirrel/backup
  install -d -m 2750 -o squirrel -g squirrel-maint /var/lib/squirrel/maintenance-job
  install -d -m 2750 -o squirrel-maint -g squirrel /var/lib/squirrel/maintenance
  install -d -m 2750 -o squirrel -g squirrel-maint /var/lib/squirrel/copy-job
  install -d -m 2750 -o squirrel-maint -g squirrel /var/lib/squirrel/copy
  install -d -m 0755 -o root -g root /srv/squirrel/copy
fi
if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
fi
# Enabled even when systemd isn't running (an image built in a chroot, task 0009): the units start on first boot.
if command -v systemctl >/dev/null 2>&1; then
  systemctl enable squirrel-firstboot.service squirrel-helper.socket squirrel-manager.service squirrel-storage.service squirrel-firewall.service squirrel-rollback.timer >/dev/null
fi
if [ -d /run/systemd/system ]; then
  # On upgrades, restart what's running so the new version and unit files take effect (first boot is a one-shot; it
  # runs once per boot). The manager turns Syncthing and Caddy on and off; this only restarts them if they're running.
  if [ "$1" = "configure" ] && [ -n "$2" ]; then
    systemctl try-restart squirrel-helper.service squirrel-manager.service squirrel-caddy.service squirrel-syncthing.service squirrel-rest-server.service || true
    systemctl start squirrel-rollback.timer || true
  else
    systemctl start squirrel-firstboot.service squirrel-helper.socket squirrel-manager.service squirrel-rollback.timer || true
  fi
fi
