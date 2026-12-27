// Package pwreset resets the admin password from the SD card (task 0018), for an owner who has lost both the password
// and the unit card. They put a text file holding a new password on the boot partition, from any computer, and
// restart the unit. There's no token to check: whoever holds the SD card already has full control of the unit.
//
// Two halves, because the manager never touches the boot partition and the helper never touches the manager's
// secrets: at boot, the helper (Take) hashes the password, hands the hash to the manager in Handoff and erases the
// file; the manager (Apply), starting after it, makes the hash the admin password and ends every session.
package pwreset

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/atomicfile"
	"github.com/wymp/squirrel/internal/auth"
)

const (
	// BootFile is what the owner puts on the boot partition: the new password on its first line.
	BootFile = "squirrel-reset-password.txt"
	// ErrorFile replaces it when the password can't be used, saying why.
	ErrorFile = "squirrel-reset-password-error.txt"
	// Handoff is where the helper leaves the hash for the manager.
	Handoff = "/var/lib/squirrel/manager/password-reset.json"
	// Applied records when the manager last applied a reset, for the alert.
	Applied = "/var/lib/squirrel/manager/password-reset-applied.json"
	// AlertFor is how long the dashboard and notifications say the password was reset from the SD card.
	AlertFor = 7 * 24 * time.Hour
)

type handoff struct {
	Hash string    `json:"hash"`
	At   time.Time `json:"at"`
}

// Take looks for BootFile in bootDir. If it's there, it hashes the password, writes the hash to handoffPath owned by
// owner (the manager's user), and erases the file. A password that's too short isn't used: ErrorFile says why. It
// reports whether it found the file.
func Take(bootDir, handoffPath string, owner func() (uid, gid int, err error), now time.Time) (bool, error) {
	path := filepath.Join(bootDir, BootFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	pw := firstLine(data)
	// The file goes whatever happens next: a password shouldn't sit on a partition any computer can read.
	if err := erase(path); err != nil {
		return true, fmt.Errorf("pwreset: erasing %s: %w", path, err)
	}
	_ = os.Remove(filepath.Join(bootDir, ErrorFile))
	if n := len([]rune(pw)); n < auth.MinPasswordLen {
		msg := fmt.Sprintf("The admin password wasn't reset: the password in %s had %d characters, and it needs at "+
			"least %d.\r\nPut the file back with a longer password on its first line, and restart the unit.\r\n",
			BootFile, n, auth.MinPasswordLen)
		if err := os.WriteFile(filepath.Join(bootDir, ErrorFile), []byte(msg), 0o644); err != nil {
			return true, err
		}
		return true, errors.New("pwreset: the password is too short")
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return true, err
	}
	out, err := json.Marshal(handoff{Hash: hash, At: now})
	if err != nil {
		return true, err
	}
	if err := atomicfile.Write(handoffPath, out, 0o600); err != nil {
		return true, err
	}
	if owner != nil {
		uid, gid, err := owner()
		if err != nil {
			return true, err
		}
		if err := os.Chown(handoffPath, uid, gid); err != nil {
			return true, err
		}
	}
	return true, nil
}

// Secrets is where the manager keeps the admin password's hash.
type Secrets interface {
	Set(name, value string) error
}

// Sessions are the admin's login sessions.
type Sessions interface {
	DeleteAll() error
}

// Apply makes a handed-off hash the admin password (under secret), ends every session, and records when, in
// appliedPath. It reports whether there was a reset to apply.
func Apply(handoffPath, appliedPath string, secrets Secrets, secret string, sessions Sessions) (bool, error) {
	data, err := os.ReadFile(handoffPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	var h handoff
	if err := json.Unmarshal(data, &h); err != nil || !strings.HasPrefix(h.Hash, "$argon2id$") {
		_ = os.Remove(handoffPath)
		return true, fmt.Errorf("pwreset: the handoff file isn't valid")
	}
	if err := sessions.DeleteAll(); err != nil {
		return true, err
	}
	if err := secrets.Set(secret, h.Hash); err != nil {
		return true, err
	}
	if err := os.Remove(handoffPath); err != nil {
		return true, err
	}
	applied, _ := json.Marshal(struct {
		At time.Time `json:"at"`
	}{h.At})
	return true, atomicfile.Write(appliedPath, applied, 0o600)
}

// LastApplied is when a reset from the SD card was last applied; zero if never.
func LastApplied(appliedPath string) time.Time {
	data, err := os.ReadFile(appliedPath)
	if err != nil {
		return time.Time{}
	}
	var a struct {
		At time.Time `json:"at"`
	}
	_ = json.Unmarshal(data, &a)
	return a.At
}

func firstLine(data []byte) string {
	s := strings.TrimPrefix(string(data), "\ufeff") // a byte-order mark, from some Windows editors
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// erase overwrites the file before removing it: the boot partition is FAT, with no other way to scrub it.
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
	return os.Remove(path)
}
