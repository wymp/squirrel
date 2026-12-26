# 0027 - Dashboard app and admin login

**Status:** Done  
**Phase:** Phase 005 - Hub  
**Depends on:** [0026 - Public HTTPS and dynamic DNS](<../0026/task.md>), [0012 - Privileged helper](<../../../Phase 002/tasks/0012/task.md>)

## Goal
The authenticated dashboard served through Caddy (S03, architecture §10).

## Requirements
Admin login with a strong password policy; secure sessions; CSRF protection; rate limiting and lockout; works on the
LAN (`squirrel-xxxxxxxx.local`) and on the public name.

## Done when
The dashboard shell with navigation is live behind the login, and lockout works.

## Progress (2026-12-25)
- **`internal/auth`:** the admin password as an argon2id hash (OWASP's minimum: 19 MiB, 2 passes; about a second on a
  Pi 3) in the manager's secrets; a length-based policy (12-256 characters, not the unit's name, not one repeated
  character; NIST SP 800-63B); sessions that survive restarts, stored only as token hashes, ending after 24 hours
  idle or 14 days; a limiter: after 5 wrong attempts a client waits 1 minute, doubling to an hour, and more than 50
  failures an hour from anyone locks the login for 15 minutes.
- **`internal/web`** (S29: server-rendered, no JavaScript build): login, logout, overview (the unit, its capabilities,
  each reconciler's state), the Syncthing page (an iframe of `/syncthing/`), and the admin password page.
  - **First login is the setup code** from the card, checked by the helper (`identity.check-setup-code`; the manager
    never sees the unit key, and the audit log never holds the code). It works only until a password is set, and
    every page then leads to choosing one (it mustn't be the setup code).
  - **Cookies** are `HttpOnly`, `Secure`, `SameSite=Strict`. **CSRF:** every state-changing request must be
    same-origin (`Sec-Fetch-Site`, else a matching `Origin`), and `/auth/check` applies the same to Syncthing's API
    through `X-Forwarded-Method`. A strict Content-Security-Policy, `frame-ancestors 'self'`, `nosniff`.
  - **`/auth/check`** for Caddy's `forward_auth` (S10): 200 for a logged-in admin with a password, 401 otherwise.
  - **Client addresses** come from Caddy's `X-Forwarded-For`, trusted only from a loopback peer. `/healthz` answers
    only local requests that didn't come through Caddy.
  - Changing the password ends every other session.
- **Verified:** unit tests (first run, lockout per client and not for others, cross-site refusals including
  look-alike origins, headers, password changes); under systemd with the real helper: the setup code from the card
  logs in, the password is set, the dashboard and the auth check open.
- **Through Caddy (2026-12-25, with 0026):** the dashboard on `https://squirrel-xxxxxxxx.local`, checked in
  `test/apt-e2e.sh` and in Chromium. A logged-out browser opening a page behind `/auth/check` is sent to the login
  (303); other requests get a 401. The public name is 0026's live test.
