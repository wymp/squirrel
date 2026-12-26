# 0040 - Pairing a hub with a target

**Status:** In progress (pairing works, relayed targets included; unpairing from the hub side is left)  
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

## Progress (2026-12-26)
- **Protocol** (`internal/pairing`): the hub makes a one-time code (16 characters from a base32 alphabet without
  look-alike letters, 80 bits, 15 minutes, one use, dead after 5 wrong attempts). The owner types the hub's address and
  the code into the target. The target makes the hub a source (account, repository password) and sends an offer to
  `POST /api/pair` on the hub, **sealed with a key derived from the code** (HKDF-SHA256, AES-256-GCM, a separate key
  per direction). The code never crosses the network, so whoever relays the exchange can't read the credentials or
  forge either side, and the hub's certificate needn't be trusted (it may be a `.local` one). The hub adds the
  destination and answers, sealed; the target keeps the source only if the hub took it.
- **Retention** travels with each snapshot (0042), so pairing sends none.
- **Dashboard:** on the hub, Backups → Targets → **Pair a target** shows the code and the hub's address (pasting a
  target's settings stays as an alternative, and works with any rest-server); on the target, **Pair with a hub**.
  The endpoint needs no login (the code authenticates it) and is the one exception to the cross-site check, since it
  uses no cookies.
- **The target needs a public address** for now (the hub must reach it): a `.local` target needs mDNS resolution, which
  squirrel's statically built binaries and restic don't do; relaying (0041) is the answer for targets behind NAT.
- **Verified:** unit tests (codes, sealing, single use, expiry, wrong guesses; both sides through the real handlers
  in one test); `test/apt-e2e.sh`: the endpoint answers through Caddy without a login, and a code shows on the page.
- **Relayed targets** (2026-12-26, with 0041): a target with no public address sends a tunnel key instead of a URL,
  and the hub answers with its host key and public address; the hub then reaches it through the tunnel.
- **Left:** unpairing from the hub side telling
  the target (today: remove on the hub, revoke on the target).
