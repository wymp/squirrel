# Archive signing keys

The public half of each key that signs squirrel's apt repository, one ASCII-armored file per master key, named by
its fingerprint (`<FINGERPRINT>.asc`). `make deb-keyring` merges every file here into the keyring package.

These are written by `scripts/apt-key-ceremony` (see [docs/maintainers/apt-signing.md](../../../docs/maintainers/apt-signing.md)).
Remove a key only one release after its replacement has shipped (decision S27).
