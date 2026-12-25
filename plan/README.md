# Implementation plan

How squirrel gets built, as phases of tasks. The checklist is [task-summary.md](task-summary.md). The design the plan
implements is in [../docs/architecture.md](../docs/architecture.md), and the decisions behind it are in
[../docs/decisions.md](../docs/decisions.md).

## Phases

| Phase | Focus |
|---|---|
| 001 | Foundations and spikes: repository setup; prove the risky parts on real hardware (setup network, image builder, relaying a target through the hub, Syncthing in the dashboard, HTTPS on any port); choose language and hardware |
| 002 | Base system and unit identity: packages and the apt repository, the image, provisioning and the unit card, first-boot identity, configuration document and reconcilers, privileged helper, hardening, automatic updates |
| 003 | Setup mode: setup network and captive portal, wizard, fallback, recovery, setup codes |
| 004 | Storage: encrypted drives pooled with LVM, adopting existing drives, mount safety, adding drives, time-to-full, drive upgrades |
| 005 | Hub: public HTTPS and dynamic DNS, dashboard and login, Syncthing in the dashboard, pairing |
| 006 | Backups: restic, backup sets, retention, safety guards, scheduling, hub+target on one unit, restore, removable and from-any-computer offline copies |
| 007 | Backup targets: the target capability, pairing with hubs, relaying through the hub, maintenance on targets, management, seeding, restic clients as sources |
| 008 | Operations: notifications, configuration backup and unit replacement, recovery kit, updates in the dashboard, metrics endpoint |
| 009 | Migration support: import an existing Syncthing identity; migration guide |
| 010 | Productization: reference builds, factory provisioning, user docs, security review, releases, more DNS providers |
| Backlog | Apps alongside the hub, hubs without port forwarding, more dashboard users, a client helper, targets for more than one owner |

## Milestone: ready for the author's migration

The first real deployment replaces the author's hand-built setup (a Pi 3 Syncthing hub and a Pi 3 off-site mirror)
with three squirrel units on new Pis: a **hub+target** at the author's home, and **targets** at two relatives' houses.
The two existing 2 TB drives are wiped into encrypted pools, plus one new drive; the files (about 340 GB) are copied
back from another full copy, and the targets are filled over the home LAN before they move to their sites. Squirrel
is ready for that once these are done:

- **Phases 001–007**, except 0019 (self-builder paths for the setup code; the author provisions with
  `squirrel-provision`), 0021 (adopting a drive as it is), 0044 (seeding; the targets fill on the LAN), 0061 (restic
  clients; nothing in the migration needs them) and 0063 (offline copy from any computer; the author's removable
  backup plugs into the home hub instead, 0038).
- **0045** Notifications. ntfy is enough at first; the author's monitoring alerts through ntfy.
- **0064** Metrics endpoint: the author's monitoring scrapes it instead of installing agents on the appliances.
- **0047** Recovery kit, so the restic passwords exist outside the hub before the old backups are retired.
- **0049** Import an existing Syncthing identity, so no device needs re-pairing.
- **0050** Migration guide, written during that migration.

Phases 008 (the rest) and 010 can follow.

## Conventions

```
plan/
  README.md            this file
  task-summary.md      one checkbox line per top-level task (subtasks omitted)
  Phase 001/
    tasks/
      0001/
        task.md        the task: goal, steps or notes, done-when
        tasks/         subtasks, same structure, nested as deep as needed
        ...            anything the task needs: spike results, configs, diagrams, logs
```

- **IDs are global and never reused.** A task's ID says nothing about where it sits in the tree.
- **Every `task.md` starts with a status line:** `Not started`, `In progress`, `Blocked`, `Done`, or
  `Cancelled`, plus its phase and dependencies.
- **Finishing a task:** set its status and check its box in `task-summary.md`. Subtasks are tracked inside their
  parent's `task.md`.
- **Spike results** go in the spike task's own folder. Any decision a spike makes is recorded in
  [../docs/decisions.md](../docs/decisions.md): an open question becomes a decision, or a Proposed decision becomes
  Accepted or is replaced.
- **Docs are part of done.** If a task changes how squirrel works, it updates `docs/` in the same change.
