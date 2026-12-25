// Package hostname names a unit after its unit ID on first boot (task 0010), so it's reachable as
// squirrel-xxxxxxxx.local through mDNS (avahi, part of Raspberry Pi OS).
//
// It renames only a system that still has a stock name: an owner who installed squirrel on a Pi they had already
// named keeps their name (decision S22).
package hostname

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// Stock reports whether name is a default that came with the OS rather than one an owner chose.
func Stock(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "raspberrypi", "localhost", "debian", "(none)":
		return true
	}
	return false
}

var validRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// System is the parts of the system Apply touches; tests use a temporary root.
type System struct {
	Root        string                  // "/" on a unit
	Current     func() (string, error)  // os.Hostname
	SetHostname func(name string) error // syscall.Sethostname
}

// Apply sets the hostname to name if the current one is stock: /etc/hostname, the running kernel's name, and Debian's
// "127.0.1.1 <old>" line in /etc/hosts. It reports whether it changed anything.
func Apply(sys System, name string) (bool, error) {
	if !validRE.MatchString(name) {
		return false, fmt.Errorf("hostname: %q isn't a valid hostname", name)
	}
	current, err := sys.Current()
	if err != nil {
		return false, fmt.Errorf("hostname: %w", err)
	}
	file := filepath.Join(sys.Root, "etc/hostname")
	configured, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("hostname: %w", err)
	}
	old := strings.TrimSpace(string(configured))
	if old == name && current == name {
		return false, nil
	}
	if !Stock(old) || !Stock(current) && current != name {
		return false, nil
	}
	if err := writeAtomic(file, []byte(name+"\n"), 0o644); err != nil {
		return false, fmt.Errorf("hostname: %w", err)
	}
	if err := fixHosts(filepath.Join(sys.Root, "etc/hosts"), old, name); err != nil {
		return false, fmt.Errorf("hostname: %w", err)
	}
	if current != name {
		if err := sys.SetHostname(name); err != nil {
			return false, fmt.Errorf("hostname: setting the running hostname: %w", err)
		}
	}
	return true, nil
}

// fixHosts points Debian's 127.0.1.1 line at the new name, or adds one, so the name resolves locally (sudo and
// others look it up). Other lines are left exactly as they are.
func fixHosts(path, old, name string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lines := strings.SplitAfter(string(data), "\n")
	found := false
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "127.0.1.1" {
			continue
		}
		if fields[1] == name || (old != "" && fields[1] == old) || Stock(fields[1]) {
			lines[i] = "127.0.1.1\t" + name + "\n"
			found = true
			break
		}
	}
	out := strings.Join(lines, "")
	if !found {
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += "127.0.1.1\t" + name + "\n"
	}
	if bytes.Equal([]byte(out), data) {
		return nil
	}
	return writeAtomic(path, []byte(out), 0o644)
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil {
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
	err = os.Rename(tmp.Name(), path)
	if errors.Is(err, syscall.EBUSY) {
		// The file is a mount point (containers bind-mount /etc/hostname and /etc/hosts): write it in place.
		return os.WriteFile(path, data, perm)
	}
	return err
}
