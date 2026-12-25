# Spike 0005 result: Syncthing's interface inside the dashboard (2026-12-25)

**Verdict: S10 works, more simply than proposed.** Caddy serves Syncthing v2.2.0's GUI at `/syncthing/` on the
dashboard's own origin, behind the dashboard's login, with one login for the owner. Tested in containers with a
stand-in dashboard and a headless Chromium. The configuration is in [`spike/`](spike/); a screenshot of the GUI
inside the dashboard is [`spike/screenshot.png`](spike/screenshot.png).

## How it works

1. Caddy's `forward_auth` asks the dashboard (`/auth/check`) about every `/syncthing/` request: 401 without a
   dashboard session, 403 for a cross-site state-changing request.
2. Caddy strips the `/syncthing` prefix, sets `Host: localhost:8384`, and injects Syncthing's **API key**
   (`X-API-Key`, replacing any the client sent). The key never reaches the browser in a header.
3. Syncthing keeps a GUI user and a random password that nobody uses, and listens on localhost only, so other
   software on the unit (S22) can't use its API without credentials.

## Results

| Check | Result |
|---|---|
| `/syncthing/` without a dashboard session | 401 |
| GUI and REST API after logging in to the dashboard | 200; the GUI's assets use relative paths, so the subpath works |
| Syncthing directly, without credentials | 403 |
| Cross-site POST carrying the dashboard cookie | 403 (the dashboard checks `Sec-Fetch-Site`/`Origin` for unsafe methods) |
| Same-origin POST, including one made from inside the frame | 200 |
| Headless Chromium: log in, GUI renders in the dashboard's iframe | Yes; the only failed requests were 501s from `rest/system/upgrade` (self-upgrade disabled, as squirrel will have it) |
| Framing **without** `insecureAllowFrameLoading` | Works: Syncthing sends `X-Frame-Options: SAMEORIGIN`, and Caddy makes the dashboard and Syncthing one origin |
| Session and CSRF cookies from Syncthing | None: requests carrying the API key need neither |

## Changes to S10

- **Inject the API key, not basic-auth credentials.** API-key requests skip Syncthing's own login and CSRF checks,
  so no Syncthing cookies are involved and `sessionCookiePath` doesn't matter.
- **Don't set `insecureAllowFrameLoading`.** Same-origin framing already works, and leaving it off keeps Syncthing's
  protection against being framed by other sites.

## Security caveats

- **CSRF protection moves to the dashboard.** Syncthing doesn't check CSRF for API-key requests, so the dashboard's
  session cookie must be `SameSite=Strict`, and its auth check must refuse unsafe methods unless the request is
  same-origin (`Sec-Fetch-Site: same-origin`, or a matching `Origin`). Both are in the spike and tested.
- **A dashboard session is full Syncthing admin.** Intended (one admin, S03). The GUI's settings page shows the API
  key to that admin.
- **Keep the API key out of reach:** in squirrel's configuration, readable by root and Caddy only; rotate it with
  Syncthing's.
- **The support-bundle link** in Syncthing's GUI is an absolute path (`/rest/debug/support`), so under `/syncthing/` it
  misses. Squirrel can route that one path to Syncthing for logged-in users, or offer support bundles itself.
- **First-run prompts:** squirrel's Syncthing reconciler should answer the usage-reporting question (off unless the
  owner opts in) and turn off Syncthing's self-upgrade (apt updates it, S23), so the GUI doesn't prompt.

## Reproducing

`spike/run.sh` (set `FRAME=false` to leave framing at Syncthing's default), then `docker run --rm --network
spike_default -v "$PWD/spike:/t" mcr.microsoft.com/playwright/python:v1.66.1-noble bash -c 'pip install -q
--break-system-packages playwright==1.66.1; python3 /t/browser_test.py'`.
