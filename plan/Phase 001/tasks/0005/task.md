# 0005 - Spike: Syncthing's interface inside the dashboard

**Status:** Done (2026-12-25; [result](RESULT.md))  
**Phase:** Phase 001 - Foundations and spikes

## Goal
Prove S10: Syncthing's GUI served by Caddy at `/syncthing/` on the hub's domain, inside the dashboard, with one login.

## Check
- `sessionCookiePath` set for the subpath, and `insecureAllowFrameLoading` so it renders inside the dashboard.
- Caddy injecting Syncthing's credentials (basic auth or API key) only for requests that passed the dashboard's
  login.
- CSRF behaviour, Host-header checks, and Syncthing's "no GUI password" warnings.

## Done when
A working Caddy and Syncthing configuration recorded in this task's folder, with any security caveats.
