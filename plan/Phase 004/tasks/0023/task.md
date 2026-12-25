# 0023 - Drive encryption

**Status:** Not started  
**Phase:** Phase 004 - Storage  
**Depends on:** [0020 - Prepare a new drive](<../0020/task.md>), [0066 - Unit key, provisioning tool and unit card](<../../../Phase 002/tasks/0066/task.md>)

## Goal
Implement S26 (which resolved O4): every drive squirrel prepares is LUKS2-encrypted with a key derived from the unit
key.

## Steps
- **Cipher per board:** benchmark Adiantum and AES-XTS on a Pi 3, 4 and 5, with restic running on top; expected:
  Adiantum on Pi 3/4, AES-XTS on Pi 5. Record the results here.
- **Unattended unlock:** the derived key on the SD card (root-only), unlocked at boot before the volume group
  activates.
- **Board binding:** investigate keeping the key in a Pi 4 or 5's one-time-programmable memory, so an SD card and
  drive taken without the board don't unlock.
- **Recovery:** open a drive on any Linux computer with the unit key (a small tool or documented commands).
- **Rotation:** re-key every drive when the unit key rotates ([0047 - Passwords, secrets and the recovery kit](<../../../Phase 008/tasks/0047/task.md>)).

## Done when
Encrypted drives unlock unattended at boot, open on another computer with the unit card, and the benchmark is
recorded.
