// Package provision implements a unit's provisioning bundle (decision S25): its unit ID, unit key and Syncthing
// identity, made on any computer by squirrel-provision and written to an SD card's boot partition, then moved into
// root-only storage on the unit's first boot. A unit that boots without a bundle makes its own and leaves its card
// on the boot partition for the owner.
package provision

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/wymp/squirrel/internal/card"
	"github.com/wymp/squirrel/internal/identity"
	"github.com/wymp/squirrel/internal/stidentity"
	"github.com/wymp/squirrel/internal/unitkey"
)

// File names.
const (
	// BundleFile is the bundle's name on the boot partition.
	BundleFile = "squirrel-provision.json"
	// StateFile is the bundle's name in the unit's identity directory (root-only).
	StateFile = "bundle.json"
	// CardFile, CardTextFile (the same card as plain text) and ReadmeFile are left on the boot partition by a unit that
	// made its own bundle.
	CardFile     = "squirrel-card.html"
	CardTextFile = "squirrel-card.txt"
	ReadmeFile   = "squirrel-README.txt"
)

// FormatVersion is the bundle format this code writes.
const FormatVersion = 1

// ErrConflict means the unit is already provisioned and another bundle appeared on its boot partition. Neither is
// touched; a person has to decide.
var ErrConflict = errors.New("unit already provisioned, and a different bundle is on the boot partition")

// Bundle is everything a unit's identity is made from.
type Bundle struct {
	Format    int               `json:"format"`
	UnitID    identity.UnitID   `json:"unit_id"`
	UnitKey   string            `json:"unit_key"`
	Created   time.Time         `json:"created"`
	Syncthing SyncthingIdentity `json:"syncthing"`
}

// SyncthingIdentity is a Syncthing certificate and key, PEM-encoded.
type SyncthingIdentity struct {
	Cert string `json:"cert"`
	Key  string `json:"key"`
}

// Options override generated values, for re-provisioning a replacement unit with an existing card.
type Options struct {
	UnitID  identity.UnitID
	UnitKey *unitkey.Key
}

// New makes a bundle with a fresh unit ID, unit key and Syncthing identity, unless opts supplies the ID or key.
func New(now time.Time, opts Options) (*Bundle, error) {
	id := opts.UnitID
	if id == "" {
		var err error
		if id, err = identity.NewUnitID(); err != nil {
			return nil, err
		}
	}
	var key unitkey.Key
	if opts.UnitKey != nil {
		key = *opts.UnitKey
	} else {
		var err error
		if key, err = unitkey.Generate(); err != nil {
			return nil, err
		}
	}
	st, err := stidentity.Generate(now)
	if err != nil {
		return nil, err
	}
	return &Bundle{
		Format:    FormatVersion,
		UnitID:    id,
		UnitKey:   key.String(),
		Created:   now.UTC().Truncate(time.Second),
		Syncthing: SyncthingIdentity{Cert: string(st.CertPEM), Key: string(st.KeyPEM)},
	}, nil
}

// Key returns the parsed unit key.
func (b *Bundle) Key() (unitkey.Key, error) { return unitkey.Parse(b.UnitKey) }

// SyncthingIdentity returns the bundle's Syncthing identity.
func (b *Bundle) SyncthingIdentity() stidentity.Identity {
	return stidentity.Identity{CertPEM: []byte(b.Syncthing.Cert), KeyPEM: []byte(b.Syncthing.Key)}
}

// Validate checks every field.
func (b *Bundle) Validate() error {
	if b.Format != FormatVersion {
		return fmt.Errorf("bundle format %d not supported (want %d)", b.Format, FormatVersion)
	}
	if _, err := identity.ParseUnitID(string(b.UnitID)); err != nil {
		return err
	}
	if _, err := b.Key(); err != nil {
		return err
	}
	return b.SyncthingIdentity().Validate()
}

// Public is what may be recorded outside the unit (for example a factory's support record): no secrets.
type Public struct {
	UnitID            identity.UnitID `json:"unit_id"`
	SyncthingDeviceID string          `json:"syncthing_device_id"`
	Created           time.Time       `json:"created"`
}

// Public returns the bundle's non-secret facts.
func (b *Bundle) Public() (Public, error) {
	dev, err := b.SyncthingIdentity().DeviceID()
	if err != nil {
		return Public{}, err
	}
	return Public{UnitID: b.UnitID, SyncthingDeviceID: dev, Created: b.Created}, nil
}

// Card returns what the unit's card shows.
func (b *Bundle) Card() (card.Info, error) {
	key, err := b.Key()
	if err != nil {
		return card.Info{}, err
	}
	pub, err := b.Public()
	if err != nil {
		return card.Info{}, err
	}
	return card.Info{
		UnitID:            string(b.UnitID),
		SetupCode:         key.SetupCode(),
		SyncthingDeviceID: pub.SyncthingDeviceID,
		UnitKey:           key.String(),
		Created:           b.Created,
	}, nil
}

// Marshal encodes the bundle.
func (b *Bundle) Marshal() ([]byte, error) {
	out, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// Unmarshal decodes and validates a bundle.
func Unmarshal(data []byte) (*Bundle, error) {
	var b Bundle
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("reading bundle: %w", err)
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	return &b, nil
}

// Load reads and validates a bundle file.
func Load(path string) (*Bundle, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Unmarshal(data)
}

// WriteToBoot writes the bundle to a boot partition mounted at bootDir. It refuses to replace an existing bundle
// unless force is set.
func WriteToBoot(bootDir string, b *Bundle, force bool) error {
	if err := b.Validate(); err != nil {
		return err
	}
	path := filepath.Join(bootDir, BundleFile)
	if _, err := os.Stat(path); err == nil && !force {
		return fmt.Errorf("%s already exists (use force to replace it)", path)
	}
	data, err := b.Marshal()
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o600)
}

// Source says where FirstBoot's bundle came from.
type Source string

// Sources.
const (
	SourceExisting  Source = "existing"  // already provisioned
	SourceImported  Source = "imported"  // moved from the boot partition
	SourceGenerated Source = "generated" // made on the unit; card left on the boot partition
)

// FirstBoot gives the unit its identity. stateDir is the root-only identity directory (for example
// /var/lib/squirrel/identity). It is safe to run on every boot.
func FirstBoot(bootDir, stateDir string, now time.Time) (*Bundle, Source, error) {
	statePath := filepath.Join(stateDir, StateFile)
	bootPath := filepath.Join(bootDir, BundleFile)
	bootExists := fileExists(bootPath)

	if fileExists(statePath) {
		b, err := Load(statePath)
		if err != nil {
			return nil, "", fmt.Errorf("loading the unit's bundle: %w", err)
		}
		if bootExists {
			incoming, err := Load(bootPath)
			if err == nil && incoming.UnitKey == b.UnitKey && incoming.UnitID == b.UnitID &&
				incoming.Syncthing == b.Syncthing {
				// A leftover copy of the same bundle (for example an interrupted erase): finish erasing it.
				return b, SourceExisting, erase(bootPath)
			}
			return nil, "", ErrConflict
		}
		return b, SourceExisting, nil
	}

	if bootExists {
		b, err := Load(bootPath)
		if err != nil {
			return nil, "", fmt.Errorf("reading %s: %w", bootPath, err)
		}
		if err := saveState(stateDir, b); err != nil {
			return nil, "", err
		}
		if err := erase(bootPath); err != nil {
			return nil, "", fmt.Errorf("erasing %s: %w", bootPath, err)
		}
		return b, SourceImported, nil
	}

	b, err := New(now, Options{})
	if err != nil {
		return nil, "", err
	}
	if err := saveState(stateDir, b); err != nil {
		return nil, "", err
	}
	if err := writeOwnerFiles(bootDir, b); err != nil {
		return nil, "", err
	}
	return b, SourceGenerated, nil
}

// RemoveOwnerFiles deletes the card files a self-provisioned unit left on its boot partition, once the
// owner has confirmed they hold the card.
func RemoveOwnerFiles(bootDir string) error {
	for _, name := range []string{CardFile, CardTextFile, ReadmeFile} {
		if err := erase(filepath.Join(bootDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func writeOwnerFiles(bootDir string, b *Bundle) error { return writeCard(bootDir, b, readme) }

// WriteRotatedCard leaves a unit's new card on its boot partition after its unit key was rotated (task 0047, S25),
// with a note saying so. RemoveOwnerFiles removes it once the owner has confirmed they hold it.
func WriteRotatedCard(bootDir string, b *Bundle) error { return writeCard(bootDir, b, rotatedReadme) }

// OwnerFilesPresent reports whether the card is on the boot partition.
func OwnerFilesPresent(bootDir string) bool {
	return fileExists(filepath.Join(bootDir, CardFile)) || fileExists(filepath.Join(bootDir, CardTextFile))
}

func writeCard(bootDir string, b *Bundle, note func(card.Info) string) error {
	info, err := b.Card()
	if err != nil {
		return err
	}
	html, err := card.HTML(info)
	if err != nil {
		return err
	}
	files := map[string][]byte{
		CardFile:     html,
		CardTextFile: []byte(card.Text(info)),
		ReadmeFile:   []byte(note(info)),
	}
	for name, data := range files {
		if err := writeFileAtomic(filepath.Join(bootDir, name), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func readme(info card.Info) string {
	return fmt.Sprintf(`Squirrel unit %s
==========================

This unit made its own identity on first boot. Two files here belong to you:

  %s   Your unit card. Print it, or save it somewhere safe.
  %s   The same details as plain text.

The card's unit key unlocks this unit's drives and restores the unit if it ever has to be replaced.
Anyone holding it can read your drives, so keep it safe.

To set the unit up, join the Wi-Fi network %q with the setup code on the card.
Once you have the card, remove these files on the dashboard's Unit key page (Settings): anyone who reads
this SD card can read your drives until then.
`, info.UnitID, CardFile, CardTextFile, info.UnitID)
}

func rotatedReadme(info card.Info) string {
	return fmt.Sprintf(`Squirrel unit %s: a new unit card
==========================

The unit key was changed from the dashboard (Settings, Unit key). Two files here belong to you:

  %s   Your new unit card. Print it, or save it somewhere safe.
  %s   The same details as plain text.

The old card no longer opens this unit's drives, and its setup code no longer works: destroy it.
Anyone holding the new card's unit key can read your drives, so keep it safe.

Confirm you have it on the dashboard's Unit key page, which deletes these files.
`, info.UnitID, CardFile, CardTextFile)
}

// SaveState replaces the unit's bundle in its identity directory (an imported Syncthing identity, task 0049).
func SaveState(stateDir string, b *Bundle) error { return saveState(stateDir, b) }

func saveState(stateDir string, b *Bundle) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(stateDir, 0o700); err != nil {
		return err
	}
	data, err := b.Marshal()
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(stateDir, StateFile), data, 0o600)
}

// erase overwrites a file with zeros before removing it. On flash media this is best effort (wear levelling may
// keep old blocks), which is acceptable because the same secret lives on the same SD card's root filesystem.
func erase(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, werr := f.Write(make([]byte, fi.Size()))
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// WriteFileAtomic replaces path with data, readable per perm regardless of the process umask. Readers never see a
// partial file.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomic(path, data, perm)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil && !errors.Is(err, fs.ErrPermission) {
		// FAT boot partitions can't store permissions; that's expected there.
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	// Some filesystems (and platforms) can't fsync a directory; the data itself is already synced.
	_ = d.Sync()
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
