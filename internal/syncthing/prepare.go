// Package syncthing runs Syncthing on a hub (task 0029, decision S10).
//
// Syncthing runs as its own user (squirrel-syncthing) from squirrel-syncthing.service. Before each start, Prepare
// (root, from the unit's ExecStartPre) installs the unit's Syncthing identity and, the first time, creates Syncthing's
// configuration with a random GUI password nobody uses, so the GUI is never open without credentials. The manager
// holds the API key and passes it to Syncthing at start (STGUIAPIKEY); its Reconciler then settles the settings
// squirrel owns through Syncthing's REST API. Devices and folders belong to the owner, edited in Syncthing's own GUI.
package syncthing

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/wymp/squirrel/internal/provision"
)

// Paths and names on a unit.
const (
	Binary   = "/usr/libexec/squirrel/syncthing"
	Home     = "/var/lib/squirrel/syncthing"
	User     = "squirrel-syncthing"
	DataRoot = "/srv/squirrel/data"
	SyncDir  = DataRoot + "/sync"
	// GUIAddress keeps the GUI on localhost; Caddy fronts it (S10).
	GUIAddress = "127.0.0.1:8384"
)

// PrepareOptions says where things are; tests use temporary paths and skip the ownership changes.
type PrepareOptions struct {
	Home        string // Syncthing's home (config, keys, database)
	IdentityDir string // the unit's root-only identity directory (provision.StateFile inside)
	DataRoot    string // the data volume; the sync directory is made inside it if it's there
	User        string // the user Syncthing runs as; empty in tests (no ownership changes, generate runs as us)
	Binary      string // Syncthing
}

// Prepare installs the unit's Syncthing identity into Syncthing's home (replacing a different one), creates the
// configuration the first time, and makes the sync directory on the data volume. It's idempotent. It reports whether
// it changed anything.
func Prepare(o PrepareOptions) (bool, error) {
	uid, gid := -1, -1
	var cred *syscall.Credential
	if o.User != "" {
		u, err := user.Lookup(o.User)
		if err != nil {
			return false, fmt.Errorf("syncthing: %w", err)
		}
		uid, _ = strconv.Atoi(u.Uid)
		gid, _ = strconv.Atoi(u.Gid)
		cred = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	}
	if err := ensureDir(o.Home, 0o700, uid, gid); err != nil {
		return false, err
	}

	b, err := provision.Load(filepath.Join(o.IdentityDir, provision.StateFile))
	if err != nil {
		return false, fmt.Errorf("syncthing: the unit's identity: %w", err)
	}
	changed := false
	for name, data := range map[string][]byte{"cert.pem": []byte(b.Syncthing.Cert), "key.pem": []byte(b.Syncthing.Key)} {
		c, err := installFile(filepath.Join(o.Home, name), data, uid, gid)
		if err != nil {
			return false, err
		}
		changed = changed || c
	}

	if _, err := os.Stat(filepath.Join(o.Home, "config.xml")); errors.Is(err, fs.ErrNotExist) {
		if err := generate(o, cred); err != nil {
			return false, err
		}
		changed = true
	} else if err != nil {
		return false, fmt.Errorf("syncthing: %w", err)
	}

	if o.DataRoot != "" {
		if _, err := os.Stat(o.DataRoot); err == nil {
			if err := ensureDir(filepath.Join(o.DataRoot, "sync"), 0o750, uid, gid); err != nil {
				return false, err
			}
		}
	}
	return changed, nil
}

// generate runs `syncthing generate` as Syncthing's user, with a random GUI password on standard input (never on a
// command line). The password is discarded: squirrel uses the API key.
func generate(o PrepareOptions, cred *syscall.Credential) error {
	pw := make([]byte, 24)
	if _, err := rand.Read(pw); err != nil {
		return err
	}
	cmd := exec.Command(o.Binary, "generate", "--home="+o.Home, "--gui-user=squirrel", "--gui-password=-", "--no-port-probing")
	cmd.Stdin = bytes.NewReader([]byte(base64.RawURLEncoding.EncodeToString(pw) + "\n"))
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + o.Home}
	if cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("syncthing generate: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func ensureDir(path string, perm fs.FileMode, uid, gid int) error {
	if err := os.MkdirAll(path, perm); err != nil {
		return fmt.Errorf("syncthing: %w", err)
	}
	if err := os.Chmod(path, perm); err != nil {
		return fmt.Errorf("syncthing: %w", err)
	}
	if uid >= 0 {
		if err := os.Lchown(path, uid, gid); err != nil {
			return fmt.Errorf("syncthing: %w", err)
		}
	}
	return nil
}

// installFile writes data to path (mode 0600, owned by uid:gid) unless it's already there, and reports a change.
func installFile(path string, data []byte, uid, gid int) (bool, error) {
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, data) {
		if uid >= 0 {
			if err := os.Lchown(path, uid, gid); err != nil {
				return false, fmt.Errorf("syncthing: %w", err)
			}
		}
		return false, os.Chmod(path, 0o600)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return false, fmt.Errorf("syncthing: %w", err)
	}
	if uid >= 0 {
		if err := os.Lchown(tmp, uid, gid); err != nil {
			os.Remove(tmp)
			return false, fmt.Errorf("syncthing: %w", err)
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return false, fmt.Errorf("syncthing: %w", err)
	}
	return true, nil
}
