# 0027 - Dashboard app and admin login

**Status:** Not started  
**Phase:** Phase 005 - Hub  
**Depends on:** [0026 - Public HTTPS and dynamic DNS](<../0026/task.md>), [0012 - Privileged helper](<../../../Phase 002/tasks/0012/task.md>)

## Goal
The authenticated dashboard served through Caddy (S03, architecture §10).

## Requirements
Admin login with a strong password policy; secure sessions; CSRF protection; rate limiting and lockout; works on the
LAN (`squirrel-xxxxxxxx.local`) and on the public name.

## Done when
The dashboard shell with navigation is live behind the login, and lockout works.
