# 0008 - Define the hardware support matrix and reference builds

**Status:** Not started  
**Phase:** Phase 001 - Foundations and spikes

## Goal
Decide which hardware squirrel supports, and the recommended builds (open question O9).

## Notes
- Support levels for Pi 3 B/B+ (USB 2, slower backups; the author's existing units), Pi 4, Pi 5 and Zero 2 W.
- Drives: one USB-powered 2.5" drive within the Pi's ~1.2 A USB budget; single-supply boards (Geekworm X820 for the
  Pi 3, X825 for the Pi 4, with cases fitting drives up to ~10 mm); SSD vs SMR hard drives; 3.5" drives with their own
  supplies.
- Capacity guidance: about 2.1 GB of drive per GB of files on a hub with a local repository.
- Encryption (S26) costs CPU on a Pi 3 or 4 (no AES instructions; Adiantum) but little on a Pi 5; restic's own
  encryption has the same cost everywhere. Measure with [0023](<../../../Phase 004/tasks/0023/task.md>).
- Pooled drives (S28): second drives need their own supply or a powered hub.
- The author's migration uses new Pis (a Pi 4 for the hub+target) with two existing 2 TB drives, wiped, plus one new
  drive.

## Done when
[`docs/architecture.md#hardware`](<../../../../docs/architecture.md#hardware>) reflects the decision, and the reference builds are listed for [0051 - Reference builds and assembly guide](<../../../Phase 010/tasks/0051/task.md>).
