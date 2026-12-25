# 0021 - Adopt an existing drive

**Status:** Not started  
**Phase:** Phase 004 - Storage  
**Depends on:** [0020 - Prepare a new drive](<../0020/task.md>)

## Goal
Use a drive that already has data on it without formatting it (migrations; architecture §12). Nothing is converted
in place (S26, S28).

## Steps
Detect the filesystem and contents; mount it as it is, unencrypted and outside the pool; write the volume marker; let
the owner say where the existing Syncthing folders are; show a standing warning that the drive is unencrypted, with
the way out (add a new drive and move the data into the pool, [0025 - Replace or upgrade a drive, and move adopted data into the pool](<../0025/task.md>)). Optionally reclaim root-reserved
blocks (`tune2fs -m 0`).

## Done when
A drive with existing folders is adopted with no data changed except the new marker file.
