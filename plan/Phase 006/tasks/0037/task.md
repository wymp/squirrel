# 0037 - Restore

**Status:** Done (2026-12-26)  
**Phase:** Phase 006 - Backups  
**Depends on:** [0035 - Backup scheduler and runner](<../0035/task.md>)

## Goal
Owners can get files back without a command line.

## Steps
Browse snapshots by set, date and path; restore files or folders to a restore folder (inside a Syncthing folder if
the owner wants it synced back); download single files. Writing over live files needs an explicit choice.

## Done when
A deleted folder is restored from the hub's own target and from an off-site target through the dashboard.

## Progress (2026-12-26)
- **restic** (`internal/restic/restore.go`): `Ls` (one directory of a snapshot, without the directory itself), `Dump`
  (a file, or a folder as a zip), `Restore` (`snapshot:root` with escaped `--include`s, `--overwrite always|never`,
  restic's JSON summary), and `EscapePattern`, shared with backups' exclusions.
- **The manager's side** (`internal/restore`, `Manager`): targets from the backup job; each target's sets come from
  its snapshots (by set tag, or path for snapshots made by hand), named as configured where they still are, with
  their snapshots newest first. The snapshot list is cached for two minutes while the owner browses. Paths are
  relative to the set's directory and checked (`CleanRel`). Browsing and downloads run restic with `--no-lock`. `Start`
  writes a job (one target's secrets, the snapshot, the paths, the set's live directory, and either overwrite or the
  new folder's name, `Restored YYYY-MM-DD HHMM` in local time with no colons, for Windows devices) and starts the
  service. It refuses while one is waiting or running. `Status` reports a waiting job as starting (failed if the
  service never picks it up), and a "running" status whose service has stopped as failed.
- **The service** (`squirrel-restore.service`, `squirrel-manager restore`): runs as `squirrel-syncthing`, writing only
  to the data volume and its own state. It deletes the job as soon as it has read it, numbers the new folder if the
  name is taken, waits up to an hour for a target's maintenance lock, and writes `status.json` (no secrets) for the
  manager's group. The job directory is `2770 squirrel:squirrel-syncthing`, so the service can delete the job. The
  manager's sandbox gained that directory.
- **Dashboard** (`/backups/restore`, linked from the hub's backup card as "Get files back"):
  - It walks from target to set to date to folder, with breadcrumbs.
  - Each file and folder has a checkbox and a download link (a folder as a zip).
  - Restoring goes either into the new folder (the default) or "where they were, replacing the files there now",
    which needs a separate yes. "Restore all of this folder" covers the current folder.
  - The latest restore's state is shown at the top.
  - A failed download aborts the connection, so the browser shows it failed rather than saving a short file.
- **Updates:** a running restore holds off an update's restart. Found while doing this: the busy check asked whether
  the backup and maintenance services were "active", but a running oneshot is "activating". It now uses
  `helper.Services.Running`, which counts both.
- **Tests:** `internal/restore` (paths, the new folder's name, status states, and against the real restic with
  `SQUIRREL_RESTIC`: browsing, downloads, restoring beside and over, the job deleted, a failure reported) and web
  `TestRestore` (with a stand-in restic: the pages, downloads, the yes for overwriting, busy, status). Checked by hand
  that restic restores as an unprivileged user, with the files ending up that user's.
- **e2e** ("getting files back"): a folder (with a glob character in its name) is backed up to both targets and
  deleted. It's restored from the hub's own target into a new folder, checking content and owner and that the job is
  gone. Then from the relayed target over the live files, which is refused without the yes. A file is downloaded too.
  Passed on 2026-12-26: the "done when", from the hub's own target and from an off-site (relayed) one.

### Left
- A target's own dashboard browsing its sources' repositories (the recovery kit and plain restic cover it for now).
