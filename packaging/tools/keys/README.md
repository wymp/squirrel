# Upstream release keys

`scripts/package-tool` accepts an upstream release only if its checksum file carries a valid signature from one of
these primary keys. Replace a file only after checking the new key against the project's own announcement.

| File | Project | Fetched from | Primary key fingerprint |
|---|---|---|---|
| `syncthing.asc` | Syncthing | https://syncthing.net/release-key.gpg | `FBA2E162F2F44657B38F0309E5665F9BD5970C47` |
| `restic.asc` | restic, rest-server | https://restic.net/gpg-key-alex.asc | `7BC3013F8489FADC424A07B9141138DDA3E45D66` |

Caddy is built from source (`../caddy/`); Go's checksum database verifies its modules.
