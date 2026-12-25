# 0029 - Syncthing on the hub

**Status:** Not started  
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

