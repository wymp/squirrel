squirrel-provision
==================

Gives a squirrel unit its identity before its first boot, and makes the unit's card. Run it on any computer, against
the boot partition of a freshly flashed SD card. Nothing is kept on this computer except the card it writes: print
it, keep it safe, and delete the file if you don't want a copy here. https://github.com/wymp/squirrel

Usage
-----
1. Write the squirrel image (or Raspberry Pi OS) to the SD card, and leave the card in this computer. Its boot
   partition shows up as a drive called "bootfs":
     Linux:   /media/<you>/bootfs (or wherever your system mounts it)
     macOS:   /Volumes/bootfs
     Windows: a drive letter, such as E:\
2. Run, with that location:
     squirrel-provision write --boot /Volumes/bootfs --out cards
   On Windows: squirrel-provision.exe write --boot E:\ --out cards
3. Print the card from the --out directory (<unit ID>-card.html). The unit key inside it unlocks the
   unit's drives: whoever has the card can read them.
4. Eject the SD card and put it in the unit. Don't boot it before it reaches its owner, if it's for someone else.

Making many units (a factory): run step 2 for each card, adding --public-record units.jsonl to keep each unit's
public facts (unit ID, Syncthing device ID, date; never a key) for support.

Other commands: "squirrel-provision help".

Checking the download
---------------------
SHA256SUMS lists every archive's checksum, and SHA256SUMS.asc is its signature by squirrel's release key, the same
key that signs the apt repository:
  curl -fsSLO https://wymp.github.io/squirrel/apt/squirrel-archive-keyring.asc
  gpg --import squirrel-archive-keyring.asc
  gpg --verify SHA256SUMS.asc SHA256SUMS
  sha256sum --ignore-missing -c SHA256SUMS
Compare the key's fingerprint with the one in the repository's packaging/keyring/keys/.

macOS may refuse to open a program downloaded with a browser; allow it with
  xattr -d com.apple.quarantine squirrel-provision
