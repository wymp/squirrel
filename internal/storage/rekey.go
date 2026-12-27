package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Rotating the unit key (task 0047) re-keys the drives in three steps, so a failure at any point leaves every drive
// opening with the key the unit then holds:
//
//  1. AddKey: every pool drive gets a key slot for the new key, beside the old one. The pool's drives must all be
//     connected.
//  2. SetKeys: the new key becomes the drive key, and the old one is kept as the previous key, so an offline copy
//     drive (unplugged during the rotation) can be re-keyed the next time it's attached.
//  3. RemoveKey: the old key's slots go from the pool's drives.

// PreviousKeyFile is the drive key before the last rotation, root-only beside KeyFile.
const PreviousKeyFile = "drive.key.previous"

// ErrDrivesMissing is AddKey's error when one of the pool's drives isn't connected.
var ErrDrivesMissing = errors.New("storage: every drive in the pool has to be connected to change the key")

// AddKey adds a key slot for newKey, unlocked by oldKey, to every drive in the pool. Without a pool it does nothing.
func (p *Pool) AddKey(ctx context.Context, oldKey, newKey []byte) error {
	devs, err := p.memberDevices(ctx)
	if err != nil || len(devs) == 0 {
		return err
	}
	return p.withKeyFiles(oldKey, newKey, func(oldFile, newFile string) error {
		for _, dev := range devs {
			if err := p.addSlot(ctx, dev, oldFile, newFile); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetKeys makes newKey the drive key and keeps oldKey as the previous one.
func (p *Pool) SetKeys(newKey, oldKey []byte) error {
	if err := writeFile(filepath.Join(p.StateDir, PreviousKeyFile), oldKey, 0o400); err != nil {
		return err
	}
	return writeFile(filepath.Join(p.StateDir, KeyFile), newKey, 0o400)
}

// RemoveKey removes oldKey's slot from every drive in the pool.
func (p *Pool) RemoveKey(ctx context.Context, oldKey []byte) error {
	devs, err := p.memberDevices(ctx)
	if err != nil || len(devs) == 0 {
		return err
	}
	return p.withKeyFiles(oldKey, nil, func(oldFile, _ string) error {
		var errs []error
		for _, dev := range devs {
			if _, err := p.Run.Run(ctx, Cryptsetup, "luksRemoveKey", "--batch-mode", "--key-file", oldFile, "--", dev); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", dev, err))
			}
		}
		return errors.Join(errs...)
	})
}

// RemovePreviousKey removes the previous key's slots from the pool's drives, if any are left (a rotation that
// stopped short). Best effort: a drive without such a slot is fine as it is.
func (p *Pool) RemovePreviousKey(ctx context.Context) {
	prev, err := os.ReadFile(filepath.Join(p.StateDir, PreviousKeyFile))
	if err != nil {
		return
	}
	if cur, err := os.ReadFile(filepath.Join(p.StateDir, KeyFile)); err == nil && string(cur) == string(prev) {
		return // never remove the key in use
	}
	_ = p.RemoveKey(ctx, prev)
}

// rekeyCopy re-keys an offline copy drive still on the previous key (attached after a rotation): it reports whether
// it did, so AttachCopy can open it with the current key.
func (p *Pool) rekeyCopy(ctx context.Context, dev string) bool {
	prev, err := os.ReadFile(filepath.Join(p.StateDir, PreviousKeyFile))
	if err != nil {
		return false
	}
	cur, err := os.ReadFile(filepath.Join(p.StateDir, KeyFile))
	if err != nil {
		return false
	}
	err = p.withKeyFiles(prev, cur, func(oldFile, newFile string) error {
		if err := p.addSlot(ctx, dev, oldFile, newFile); err != nil {
			return err
		}
		_, err := p.Run.Run(ctx, Cryptsetup, "luksRemoveKey", "--batch-mode", "--key-file", oldFile, "--", dev)
		return err
	})
	return err == nil
}

func (p *Pool) addSlot(ctx context.Context, dev, oldFile, newFile string) error {
	// As at luksFormat: the key is 256 random bits, so PBKDF2 at its minimum (addMember explains).
	_, err := p.Run.Run(ctx, Cryptsetup, "luksAddKey", "--batch-mode", "--pbkdf", "pbkdf2", "--pbkdf-force-iterations", "1000",
		"--key-file", oldFile, "--", dev, newFile)
	if err != nil {
		return fmt.Errorf("%s: %w", dev, err)
	}
	return nil
}

// memberDevices finds every pool drive's device, or ErrDrivesMissing.
func (p *Pool) memberDevices(ctx context.Context) ([]string, error) {
	st, err := p.LoadState()
	if err != nil || st == nil {
		return nil, err
	}
	var devs, missing []string
	for _, m := range st.Drives {
		out, err := p.blkidUUID(ctx, m.UUID)
		dev := strings.TrimSpace(string(out))
		if err != nil || dev == "" {
			missing = append(missing, m.Describe())
			continue
		}
		devs = append(devs, dev)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w (missing: %s)", ErrDrivesMissing, strings.Join(missing, ", "))
	}
	return devs, nil
}

// withKeyFiles writes the keys to root-only files in the state directory for cryptsetup, and removes them after.
func (p *Pool) withKeyFiles(oldKey, newKey []byte, f func(oldFile, newFile string) error) error {
	oldFile := filepath.Join(p.StateDir, "rekey.old")
	newFile := filepath.Join(p.StateDir, "rekey.new")
	defer os.Remove(oldFile)
	defer os.Remove(newFile)
	if err := writeFile(oldFile, oldKey, 0o400); err != nil {
		return err
	}
	if newKey != nil {
		if err := writeFile(newFile, newKey, 0o400); err != nil {
			return err
		}
	}
	return f(oldFile, newFile)
}
