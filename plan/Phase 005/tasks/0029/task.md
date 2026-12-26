# 0029 - Syncthing on the hub

**Status:** In progress (Syncthing runs, is settled by a reconciler, and opens inside the dashboard with one login; the drive guard waits on 0022)  
**Phase:** Phase 005 - Hub  
**Depends on:** [0005 - Spike: Syncthing's interface inside the dashboard](<../../../Phase 001/tasks/0005/task.md>), [0022 - Mount safety](<../../../Phase 004/tasks/0022/task.md>), [0027 - Dashboard app and admin login](<../0027/task.md>)

## Steps
- Install Syncthing and run it as its own service user.
- Point default folder paths at `/srv/squirrel/data/sync/`, and keep the GUI on localhost only.
- Proxy the GUI at `/syncthing/` inside the dashboard with a single login (outcome of [0005 - Spike: Syncthing's interface inside the dashboard](<../../../Phase 001/tasks/0005/task.md>)).
- Make Syncthing wait for the drive ([0022 - Mount safety](<../../../Phase 004/tasks/0022/task.md>)).
- Generate the Syncthing identity per unit ([0010 - Unit identity on first boot](<../../../Phase 002/tasks/0010/task.md>)), or import an existing one ([0049 - Import an existing Syncthing identity](<../../../Phase 009/tasks/0049/task.md>)).

## Done when
Clicking **Syncthing** in the dashboard opens Syncthing's interface with no second login.

## From spike 0005
Implement the spike's configuration ([result](<../../../Phase 001/tasks/0005/RESULT.md>)): `forward_auth` to the
dashboard, the API key injected by Caddy, the dashboard's CSRF guard, an unused random GUI password, usage
reporting and self-upgrade settled by the reconciler, and a route for the support-bundle link.


## Progress (2026-12-25)
- **Service:** `squirrel-syncthing.service` (in the `squirrel` package, which depends on `squirrel-syncthing`) runs
  Syncthing as `squirrel-syncthing` with its home in `/var/lib/squirrel/syncthing`, the GUI on `127.0.0.1:8384`,
  self-upgrade off (`STNOUPGRADE`), logs to the journal, and a sandbox that can write only its home and the data
  volume.
- **Identity and first configuration:** `ExecStartPre=+squirrel-helper syncthing-prepare` (root) installs the unit's
  Syncthing certificate and key from the identity bundle (replacing a different one, e.g. after an import), runs
  `syncthing generate` as Syncthing's user the first time with a random GUI password on standard input (so the GUI
  is never open without credentials, and the password never appears on a command line), and makes
  `/srv/squirrel/data/sync` if the data volume is there. `generate` makes no default folder.
- **API key:** the manager makes it (`syncthing.api_key` in its secrets) and writes
  `/var/lib/squirrel/manager/syncthing.env` (`STGUIAPIKEY=`), which systemd reads as root. The service requires the
  file, so Syncthing never runs with a key squirrel doesn't know.
- **Reconciler** (`internal/syncthing`, first real one under S11): enables and starts the service when
  `capabilities.sync_hub` is set (through the helper's new `service.enable`/`service.disable`), stops it otherwise;
  restarts it if the key file had to be rewritten; then patches only what differs: self-upgrade off, framing by other
  sites off, a GUI password present, the usage-reporting question answered "no" if unanswered (an owner's answer
  stands), and new folders defaulting to the sync directory (an owner's path inside it stands). Devices and folders
  are the owner's, in Syncthing's GUI.
- **Verified:** unit tests (fake REST API and services; drift and owner choices); a test against a real Syncthing
  v2.2.0 (`SQUIRREL_SYNCTHING=<binary> go test ./internal/syncthing`): settled on the first run, unchanged on the
  second, the unit's device ID, unauthenticated requests refused; and under systemd in a container, and in
  `test/apt-e2e.sh`: turning on `sync_hub` starts Syncthing as its own user with the unit's device ID.
- **In the dashboard (with 0026):** Caddy serves the GUI at `/syncthing/` behind the dashboard's login, with the API
  key injected; the dashboard's Syncthing page frames it. Checked in `test/apt-e2e.sh` and in Chromium: one login,
  the GUI renders.
- **Left:** the drive guard (0022); importing an existing identity (0049); a dashboard switch for the capability
  (setup wizard, 0016).
