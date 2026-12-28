# 0016 - Setup wizard

**Status:** In progress (the wizard's web steps work, the drive included; the network step waits on 0015)  
**Phase:** Phase 003 - Setup mode  
**Depends on:** [0015 - Setup network and captive portal](<../0015/task.md>), [0011 - Configuration document and reconciler framework](<../../../Phase 002/tasks/0011/task.md>)

## Goal
The phone-friendly wizard from the vision's setup flows.

## Steps in the wizard
1. Welcome: show the unit ID.
2. Set the admin password.
3. Choose the capabilities: sync hub, backup target, or both (S01).
4. Network: Wi-Fi scan and choice with password, or Ethernet detected.
5. Drive: prepare a new one or adopt an existing one ([0020 - Prepare a new drive](<../../../Phase 004/tasks/0020/task.md>), [0021 - Adopt an existing drive](<../../../Phase 004/tasks/0021/task.md>)).
6. **Hub:** public hostname (DuckDNS name and token, or own domain with the CNAME instructions). Also show which local
   address and port to forward, so the owner has it later.
7. **Target only:** the owner's hub address and a pairing code ([0040 - Pairing a hub with a target](<../../../Phase 007/tasks/0040/task.md>)), or skip to run without a hub (LAN only).
8. Summary, then apply and restart.

## Done when
Each capability combination can be set up end to end from a phone, writing only to the configuration document.

## Progress (2026-12-26)
- **The wizard** (`internal/web/setup.go`, `templates/setup.html`) at `/setup`, phone-sized, one card per step:
  welcome with the unit's name; what it's for (both, sync hub, backup target: `capabilities`); a hub's public address;
  a target-only unit's hub (pairing, which relays the unit when it has no public address, 0041); a summary, and
  **Finish**, which sets `unit.setup_complete` (refused until a capability is chosen).
- **Reuses the settings forms:** the public-address and pairing forms are shared partials (`templates/forms.html`).
  A hidden `next` field, honored only when it names a wizard step, sends a saved form on to the summary, and its
  errors back to the wizard's step instead of the settings page.
- **Getting there:** setting the admin password the first time goes straight to `/setup`; until setup is finished,
  the overview offers **Set up**. Nothing is forced: the other pages work, and the wizard can be run again later to
  change what the unit is for.
- **Verified:** unit tests (the whole walk for a target-only unit, a hub's public-address step with an error, an
  outside `next` ignored, finishing without a role refused); the pages checked at a phone's width in a browser.
- **The drive step** (with 0020): after choosing what the unit is for, the same form as Settings → Storage: pick a
  drive, confirm erasing it, type the unit key's last characters.
- **Left:** adopting an existing drive (0021), and showing which local address and port to forward.


## Progress (2026-12-27)
- **The card leaves the SD card as setup finishes:** on a unit that made its own identity, the summary says the card
  is on the SD card and offers, ticked, to remove it as setup finishes; the owner confirms with the unit key's last
  characters, as on Settings → Unit key. Wrong or missing characters leave the card and setup unfinished; unticked,
  setup finishes and Settings → Unit key keeps flagging the card.
- **The network step** (with 0015): after the welcome, on a unit with Wi-Fi, the unit's connection (Ethernet,
  Wi-Fi and its network), the networks in range, and a form to join one or save it for later. The setup network's
  own page is the same form, served without a login to phones joined to it.
