# 0015 - Setup network and captive portal

**Status:** In progress (built; the phone checks wait for hardware, spike 0002)  
**Phase:** Phase 003 - Setup mode  
**Depends on:** [0002 - Spike: setup network and captive portal](<../../../Phase 001/tasks/0002/task.md>), [0010 - Unit identity on first boot](<../../../Phase 002/tasks/0010/task.md>), [0011 - Configuration document and reconciler framework](<../../../Phase 002/tasks/0011/task.md>)

## Goal
Implement the outcome of [0002 - Spike: setup network and captive portal](<../../../Phase 001/tasks/0002/task.md>): in setup mode the unit broadcasts `squirrel-xxxxxxxx` (WPA2, setup code), and
phones that join see the wizard automatically.

## Done when
On an iPhone and an Android phone, joining the network opens the wizard without typing an address.

## Progress (2026-12-27)
- **The setup network** (`internal/wifi`, run by the root helper's `wifi.*` operations): a NetworkManager access point
  whose name is the unit ID and whose WPA2 password is the setup code as printed on the card, at `10.42.0.1/24`
  (`ipv4.method shared`). A dnsmasq drop-in answers every name with `10.42.0.1` and sends DHCP option 114 (the
  captive-portal URL). Profiles are keyfiles written `0600` to `/etc/NetworkManager/system-connections/`
  (`squirrel-setup`, `squirrel-wifi`); a Wi-Fi password never appears on a command line or in the audit log. The
  unit scans before raising the access point, because the radio can't scan while it is one, and keeps that list.
- **Only the Wi-Fi page on it:** while the setup network is up, Caddy adds a plain-HTTP site that sends requests
  from `10.42.0.0/24` to the manager marked with `X-Squirrel-Setup-Network` (stripped from every other request), and
  redirects anyone else to HTTPS. The manager serves those requests only the Wi-Fi page, without a login (joining the
  network took the setup code); phones' captive-portal probes get a redirect to it. Login, the password and the rest
  of the wizard happen over HTTPS on the home network.
- **When it's up** (the manager's `wifi.Supervisor`): during setup, after a minute's grace at boot, whenever Wi-Fi
  isn't connected as a client, even with Ethernet (so a phone can still pick the Wi-Fi network); after setup, only
  once the unit has been offline for 5 minutes (a rescue). With nobody on it for 10 minutes, it steps aside for 90
  seconds so known networks can be retried.
- **Joining:** the page answers first, then the unit joins after 3 seconds. A failed join removes the new profile
  and brings the setup network back, and the page there says what failed (wrong password, network not found).
  **Save for later** keeps a network to join whenever it is in range (setting a unit up at home for another
  house). Settings → Network and the wizard's network step show the state, scan, join and forget.
- **Verified:** unit tests for the keyfiles (SSID bytes, escaping, the password checks), scan parsing, the
  supervisor's timings, the helper operations (the setup code is the password; nothing secret in the audit log), the
  pages and routing, and the Caddyfile with real Caddy; a container with real Caddy confirmed the routing (the
  setup subnet marked, others redirected, a forged header stripped). Real NetworkManager (Debian trixie, in a container) loads the
  keyfiles as meant: the setup network as a WPA2 access point on `10.42.0.1/24`, and client profiles whose SSID and
  password hold quotes, backslashes, `;`, `#` and non-ASCII, WPA3 as `sae`.
- **Left:** spike 0002 on the Pi 3 and Pi 4 (the access point itself, the captive portal on an iPhone and an Android
  phone, joining and the fallback), which is this task's "done when".
