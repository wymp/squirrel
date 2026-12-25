# 0017 - Leaving setup mode, with automatic fallback

**Status:** Not started  
**Phase:** Phase 003 - Setup mode  
**Depends on:** [0016 - Setup wizard](<../0016/task.md>)

## Goal
S15: after the wizard, the unit restarts into its role and joins the network. If it can't, it returns to setup mode by
itself and the wizard explains what failed.

## Done when
A wrong Wi-Fi password puts the unit back in setup mode within a few minutes, and the wizard shows the error.
