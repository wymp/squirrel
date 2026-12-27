# Signing squirrel's apt repository

Decision S27: an OpenPGP **master key**, kept offline by a maintainer, certifies a **signing subkey** that CI uses to
sign the repository's indexes. Units trust the master key (through the `squirrel-archive-keyring` package), so a new
subkey needs no change on any unit; only the master key's own replacement does.

`scripts/apt-key-ceremony` does every step below. It needs GnuPG 2.2 or newer. Each run also writes a short
`README.txt` into the key directory, with the fingerprints and when and how to use the key, for whoever opens it a year
later.

## Where the keys live

| What | Where |
|---|---|
| Master key (secret) | The key directory: removable media, kept offline. Make a second copy and store it apart. |
| Revocation certificate | `KEYDIR/openpgp-revocs.d/<FINGERPRINT>.rev`. Print it and store it apart from the key. |
| Signing subkey (secret) | The key directory, and the repository's Actions secret `APT_SIGNING_KEY` |
| Subkey passphrase | The maintainer's password manager, and the secret `APT_SIGNING_PASSPHRASE` |
| Public key | `packaging/keyring/keys/<FINGERPRINT>.asc`, committed, shipped in `squirrel-archive-keyring` |

## First time: create the keys

On a trusted machine, with the removable media mounted (here at `/media/usb`):

```sh
scripts/apt-key-ceremony /media/usb/squirrel-keys init
```

gpg asks for a passphrase. The script then writes:

- the public key to `packaging/keyring/keys/`. Commit it.
- the CI material to `/media/usb/squirrel-keys/ci/`. Follow the `README.txt` there to set the three Actions secrets
  (`APT_SIGNING_KEY`, `APT_SIGNING_PASSPHRASE`, `APT_SIGNING_SUBKEY`), then delete that `ci/` directory.

Copy the key directory to the second medium, print the revocation certificate, and unmount.

Then enable GitHub Pages for the repository with "GitHub Actions" as the source (Settings > Pages), or:

```sh
gh api -X POST repos/wymp/squirrel/pages -f build_type=workflow
```

The next tag `vX.Y.Z` builds the packages, publishes the release, and deploys the repository to
`https://wymp.github.io/squirrel/apt/`.

## Every year: renew the subkey

The subkey expires a year after it's made or renewed. The weekly "Signing keys" workflow fails 60 days before, which
emails the maintainers. Then:

```sh
scripts/apt-key-ceremony /media/usb/squirrel-keys renew
```

Commit the updated public key, update the `APT_SIGNING_KEY` secret from `ci/` as before, and cut a release so units
get the new expiry through the keyring package. Do this well before the old expiry: a unit that hasn't received the
renewed key by then stops accepting updates.

## If the subkey leaks: rotate it

```sh
scripts/apt-key-ceremony /media/usb/squirrel-keys rotate
```

This adds a new subkey and writes CI material for it; update the secrets as for `init`. To stop trusting the leaked
subkey, revoke it, then re-export and release:

```sh
gpg --homedir /media/usb/squirrel-keys --edit-key <MASTER FINGERPRINT>   # then: key N, revkey, save
scripts/apt-key-ceremony /media/usb/squirrel-keys publish
```

Commit the updated public key and cut a release.

## Replacing the master key

Add the new master key's public file to `packaging/keyring/keys/` and release, so units trust both. Sign with the new
key's subkey only after that release has been out for a full update cycle (S23: at least a week). Then remove the old
key's file and release again (S27: a new key ships one release before the old one is retired).

## Checking

```sh
scripts/apt-key-ceremony /media/usb/squirrel-keys status   # the keys and their expiry
scripts/apt-key-check 60                                    # what CI checks
```
