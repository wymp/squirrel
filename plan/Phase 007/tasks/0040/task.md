# 0040 - Pairing a hub with a target

**Status:** Not started  
**Phase:** Phase 007 - Backup targets  
**Depends on:** [0039 - Backup-target capability](<../0039/task.md>), [0027 - Dashboard app and admin login](<../../../Phase 005/tasks/0027/task.md>)

## Goal
A safe, simple pairing flow between a hub and a target of the same owner (architecture §9).

## Steps
- **Add backup target** on the hub creates a one-time code that expires.
- The target's wizard or dashboard sends the code to the hub's address.
- They exchange tunnel credentials (if the target needs relaying) and the hub's rest-server account.
- The hub creates its repository on the target and sends its password and each set's retention (S04).
- Unpair and revoke from either side.

## Done when
Pairing works end to end, codes can't be reused, and a revoked hub can no longer write to the target.
