Squirrel
=========================================================================================================

**Your own private file cloud, in a box you plug into the wall.**

Squirrel is a small self-hosted appliance (a Raspberry Pi and a drive) that keeps your files in sync across your
computers and phones, and backed up across locations. No subscription, and no third party holding your data.

- A **sync hub** holds a complete copy of your files and syncs them with your computers and phones through
  [Syncthing](https://syncthing.net).
- A **backup target** stores encrypted, append-only, versioned backups: of your hubs, and of any computer running
  restic. One at another location (a relative's house, an office) needs no port forwarding: it connects out to your
  hub.
- **Any unit can be either, or both.** Every unit runs the same software; you choose what it does during setup, from
  your phone, by joining a temporary Wi-Fi network the unit broadcasts. After that you manage everything from its web
  dashboard.

## Status

**Early: 0.1.0 is out, for testing.** It's built and checked in containers; it hasn't run on real Raspberry Pis yet.
There's no ready-made image yet either: install it on Raspberry Pi OS.

## Installing on Raspberry Pi OS

1. Flash **Raspberry Pi OS Lite (64-bit)** with [Raspberry Pi Imager](https://www.raspberrypi.com/software/). In its
   customisation, set your user and turn SSH on. Leave the hostname as `raspberrypi` and squirrel names the unit after
   its ID (`squirrel-xxxxxxxx`); give it your own name and it keeps it, and answers to `squirrel-xxxxxxxx.local` too.
   Either way its dashboard is at `https://squirrel-xxxxxxxx.local`.
2. Boot it on your network, log in over SSH, and update it: `sudo apt update && sudo apt full-upgrade -y && sudo reboot`.
3. Install squirrel:

   ```sh
   curl -fsSL https://wymp.github.io/squirrel/install.sh | sudo sh
   ```

   It prints the unit's **setup code**, and says where its **unit card** is. Keep the card: its unit key unlocks the
   unit's drives.
4. Open `https://squirrel-xxxxxxxx.local` (your browser will warn about the certificate the first time: the unit
   signs its own), log in with the setup code, and follow the setup.

**Wi-Fi without a screen:** a unit that isn't on Wi-Fi broadcasts its own network, named after its ID, a minute
after it starts (during setup, or after setup once it has been offline for 5 minutes). Join it with a phone (the
card's QR code, or the setup code as the password) and a page opens to pick your Wi-Fi network; the unit then leaves
its network to join yours, or brings its network back and says why it couldn't. **Save for later** keeps a network
for a unit you're setting up somewhere else. Settings → Network does the same from the dashboard.

Packages update themselves from then on. Uninstall with `sudo apt purge squirrel squirrel-archive-keyring`.

### Giving units their identity on another computer

A unit makes its own identity on first boot. To make it beforehand instead (for a unit you're giving someone, or a
batch of them), run `squirrel-provision` on any computer against the freshly flashed SD card: it writes the identity
to the boot partition and the unit's card next to you, so the card never has to come off the unit. Each release has it
for Linux, macOS and Windows (`squirrel-provision_<version>_<os>_<arch>`), with a `SHA256SUMS` signed by the same key
as the apt repository; the archive's README.txt has the steps.

| Read | For |
|---|---|
| [RESUME.md](RESUME.md) | **Start here when working on squirrel:** the current milestone, what's next, and open questions |
| [docs/vision.md](docs/vision.md) | What squirrel is for, who it's for, and the setup and everyday flows it must support |
| [docs/architecture.md](docs/architecture.md) | The proposed design: software on each unit, networking, storage, backups, security, updates |
| [docs/decisions.md](docs/decisions.md) | Decisions made so far and why, plus the questions still open |
| [docs/recovery.md](docs/recovery.md) | Opening a unit's data drive on any Linux computer, with the unit key |
| [docs/metrics.md](docs/metrics.md) | The `/metrics` endpoint for your own monitoring, and every metric |
| [plan/](plan/README.md) | The implementation plan: phases and tasks, with a [checklist](plan/task-summary.md) |
| [docs/history/original-notes.md](docs/history/original-notes.md) | The original 2023–24 notes this grew from |

## Development

Squirrel is written in Go (decision S24). With Go installed, or Docker (the scripts fall back to the `golang` image):

```sh
make check        # gofmt, go vet, tests
make build        # bin/squirrel-manager, bin/squirrel-helper, bin/squirrel-provision
make build-arm64  # the same for a Raspberry Pi (linux/arm64)
make deb          # the squirrel Debian package in dist/ (ARCH=arm64 by default, or ARCH=amd64; needs Docker)
```

Releases: a `vX.Y.Z` tag builds the packages and publishes the signed apt repository to GitHub Pages
([.github/workflows/release.yml](.github/workflows/release.yml)). Maintainers: see
[docs/maintainers/apt-signing.md](docs/maintainers/apt-signing.md) for the signing keys.

| Path | What |
|---|---|
| `cmd/squirrel-manager` | The unprivileged service: wizard, dashboard, API, reconcilers (S13) |
| `cmd/squirrel-helper` | The only part that runs as root: a narrow set of privileged operations (S13) |
| `cmd/squirrel-provision` | Gives a unit its identity before first boot and prints its card (S25) |
| `internal/` | Packages shared by the commands |
| `packaging/` | The Debian packages: `squirrel` (binaries, systemd units) and `squirrel-archive-keyring` |
| `scripts/` | `install.sh` (install on an existing Pi OS), `apt-repo`, `apt-key-ceremony`, `apt-key-check`, `go` |

## Origin

Squirrel grew out of a home setup that has run since 2023: a Raspberry Pi acting as the Syncthing hub for a whole
family's files, a second Pi at another house holding a backup copy, and rsync snapshots. A long redesign of that setup
(content-addressed backups, safety rules for drives that go missing, remote media access) produced the decisions
recorded here. Squirrel turns them into something anyone can buy, plug in, and set up from a phone.

## License

Squirrel is licensed under the [GNU Affero General Public License v3.0 or later](LICENSE) (decision S21). The tools
it bundles (Syncthing, restic, rest-server, Caddy, Raspberry Pi OS) keep their own licenses.
