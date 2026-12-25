# 0044 - Seed a target from an existing copy

**Status:** Not started  
**Phase:** Phase 007 - Backup targets  
**Depends on:** [0041 - Relaying a target through the hub](<../0041/task.md>)

## Goal
When a target's drive already holds a copy of a source's data (for example an old off-site mirror), back that copy up
into the source's repository on the target first. Because restic stores content once, the source's first backup then
sends mostly metadata.

Not needed when a target can be filled on the same LAN as its source before it's moved to its site.

## Steps
A wizard or dashboard option to seed a source's repository from a folder on the target's drive; afterwards, forget
the seed snapshot; then optionally delete the old copy, but only after the source's first backup has been verified.

## Done when
On a test pair, the first remote backup after seeding transfers a small fraction of the data.
