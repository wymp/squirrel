package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Offline copy drives (task 0038): a USB drive the owner plugs in now and then, for a copy of the target's
// repositories that's unplugged the rest of the time (S04). It's encrypted like the pool's drives (S26), with the same
// drive key, so the unit card opens it on any Linux computer; restic's own encryption protects each repository on it
// as well. It's no part of the pool: it's unlocked and mounted only while a copy runs (squirrel-copy.service), so it can
// be unplugged whenever no copy is running.

// Names and paths for the copy drive.
const (
	CopyLabelPrefix = "squirrel-copy-" // the LUKS label: squirrel-copy-<unit ID>
	CopyMapper      = "squirrel-copy"
	CopyFSLabel     = "squirrel-copy"
	CopyRoot        = "/srv/squirrel/copy" // where it's mounted while a copy runs
	CopyRepos       = "restic"             // the repositories' directory on it
	// CopyUser owns the repositories on it: maintenance's user, which runs the copies.
	CopyUser = "squirrel-maint"
)

// DriveCopy is a drive prepared as an offline copy drive.
const DriveCopy = "copy"

// PrepareCopy erases the drive at path and makes it an offline copy drive for this unit: LUKS2 with the drive key,
// ext4, and a repositories directory owned by CopyUser. It's left closed.
func (p *Pool) PrepareCopy(ctx context.Context, path, unitID string, key []byte) (*Drive, error) {
	if !ValidDevice(path) {
		return nil, fmt.Errorf("storage: %q isn't a drive", path)
	}
	drives, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	var drive *Drive
	for i := range drives {
		if drives[i].Path == path {
			drive = &drives[i]
		}
	}
	switch {
	case drive == nil:
		return nil, fmt.Errorf("storage: no drive at %s", path)
	case !drive.Preparable() && drive.State != DriveCopy:
		return nil, fmt.Errorf("storage: %s can't be used: %s", path, strings.TrimSpace(drive.State+" "+drive.Detail))
	}
	if _, err := os.Stat("/dev/mapper/" + CopyMapper); err == nil {
		return nil, errors.New("storage: a copy drive is open (a copy is running)")
	}
	keyFile := filepath.Join(p.StateDir, KeyFile)
	if err := writeFile(keyFile, key, 0o400); err != nil {
		return nil, err
	}
	run := func(name string, args ...string) (string, error) {
		out, err := p.Run.Run(ctx, name, args...)
		return strings.TrimSpace(string(out)), err
	}
	cipher, bits := p.Cipher()
	if _, err := run(Wipefs, "--all", "--", path); err != nil {
		return nil, err
	}
	if _, err := run(Cryptsetup, "luksFormat", "--batch-mode", "--type", "luks2", "--cipher", cipher, "--key-size", strconv.Itoa(bits),
		"--pbkdf", "pbkdf2", "--pbkdf-force-iterations", "1000", "--label", CopyLabelPrefix+unitID, "--key-file", keyFile, "--", path); err != nil {
		return nil, err
	}
	if _, err := run(Cryptsetup, "open", "--key-file", keyFile, "--", path, CopyMapper); err != nil {
		return nil, err
	}
	defer func() { _, _ = p.Run.Run(context.WithoutCancel(ctx), Cryptsetup, "close", CopyMapper) }()
	dev := "/dev/mapper/" + CopyMapper
	if _, err := run(Mkfs, "-q", "-F", "-m", "0", "-L", CopyFSLabel, dev); err != nil {
		return nil, err
	}
	// Mounted privately (the helper has its own mount namespace) just to make the repositories' directory.
	tmp, err := os.MkdirTemp(p.TempDir, "squirrel-copy-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	if _, err := run(Mount, "-o", "noatime,nosuid,nodev,noexec", dev, tmp); err != nil {
		return nil, err
	}
	err = makeReposDir(filepath.Join(tmp, CopyRepos))
	if _, uerr := run(Umount, tmp); err == nil {
		err = uerr
	}
	if err != nil {
		return nil, err
	}
	uuid, err := run(Cryptsetup, "luksUUID", "--", path)
	if err != nil {
		return nil, err
	}
	drive.State, drive.Detail, drive.UUID = DriveCopy, "", uuid
	return drive, nil
}

// copyOwner is CopyUser's user and group IDs (tests use their own).
var copyOwner = func() (uid, gid int, err error) {
	u, err := user.Lookup(CopyUser)
	if err != nil {
		return 0, 0, fmt.Errorf("storage: the copy user: %w", err)
	}
	uid, _ = strconv.Atoi(u.Uid)
	gid, _ = strconv.Atoi(u.Gid)
	return uid, gid, nil
}

// makeReposDir makes the copy drive's repositories directory, CopyUser's alone.
func makeReposDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	uid, gid, err := copyOwner()
	if err != nil {
		return err
	}
	if err := os.Chown(dir, uid, gid); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// ErrCopyMissing is AttachCopy's error when the copy drive isn't plugged in.
var ErrCopyMissing = errors.New("storage: the copy drive isn't plugged in")

// AttachCopy unlocks the copy drive with this LUKS UUID and mounts it at CopyRoot in the system's mount namespace,
// for a copy to run (squirrel-copy-drive.service, which squirrel-copy.service requires). It waits a little for the drive, which may have just been
// plugged in.
func (p *Pool) AttachCopy(ctx context.Context, uuid string, wait time.Duration) error {
	if !luksUUID.MatchString(uuid) {
		return fmt.Errorf("storage: %q isn't a drive's UUID", uuid)
	}
	dev, err := p.findDrive(ctx, uuid, time.Now().Add(wait))
	if err != nil {
		if ctx.Err() == nil {
			err = ErrCopyMissing
		}
		return err
	}
	label, err := p.Run.Run(ctx, Blkid, "--match-tag", "LABEL", "--output", "value", "--", dev)
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(label)), CopyLabelPrefix) {
		return fmt.Errorf("storage: %s isn't an offline copy drive", dev)
	}
	run := func(name string, args ...string) error {
		_, err := p.Run.Run(ctx, name, args...)
		return err
	}
	if _, err := os.Stat("/dev/mapper/" + CopyMapper); err != nil {
		open := func() error {
			return run(Cryptsetup, "open", "--key-file", filepath.Join(p.StateDir, KeyFile), "--", dev, CopyMapper)
		}
		if err := open(); err != nil {
			// Made before the unit key was last rotated (task 0047): re-key it, then open it with the current key.
			if !p.rekeyCopy(ctx, dev) {
				return err
			}
			if err := open(); err != nil {
				return err
			}
		}
	}
	if mounted, _ := p.copyMounted(); mounted {
		return nil
	}
	if err := run(Nsenter, "--target", "1", "--mount", "--", Mount, "-o", "noatime,nosuid,nodev,noexec", "/dev/mapper/"+CopyMapper, CopyRoot); err != nil {
		_ = run(Cryptsetup, "close", CopyMapper)
		return err
	}
	return nil
}

// DetachCopy unmounts and locks the copy drive, so it can be unplugged (when squirrel-copy-drive.service stops).
// Doing it twice is harmless.
func (p *Pool) DetachCopy(ctx context.Context) error {
	var errs []error
	if mounted, err := p.copyMounted(); err != nil {
		errs = append(errs, err)
	} else if mounted {
		if _, err := p.Run.Run(ctx, Nsenter, "--target", "1", "--mount", "--", Umount, CopyRoot); err != nil {
			errs = append(errs, err)
		}
	}
	if _, err := os.Stat("/dev/mapper/" + CopyMapper); err == nil {
		if _, err := p.Run.Run(ctx, Cryptsetup, "close", CopyMapper); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// copyMounted reports whether CopyRoot has something mounted on it in the system's namespace.
func (p *Pool) copyMounted() (bool, error) {
	data, err := os.ReadFile(p.MountInfo)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) > 4 && unescapeMount(f[4]) == CopyRoot {
			return true, nil
		}
	}
	return false, nil
}
