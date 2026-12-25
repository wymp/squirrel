# 0012 - Privileged helper

**Status:** Not started  
**Phase:** Phase 002 - Base image and unit identity  
**Depends on:** [0007 - Manager project skeleton and a Pi 3 memory check](<../../../Phase 001/tasks/0007/task.md>)

## Goal
S13: the manager runs unprivileged; root actions go through a small helper.

## Requirements
A narrow, typed command set (network, mounts, formatting, service control, package updates); argument validation;
an audit log; no arbitrary shell; reachable only from the manager (a Unix socket with peer-credential checks).

## Done when
The manager runs as its own user, and every privileged action in the codebase goes through the helper.
