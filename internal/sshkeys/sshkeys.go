// Package sshkeys adds the owner's SSH public keys to their login user's authorized_keys (task 0013): SSH is on by
// default (the author, 2026-12-27), and setup makes adding a key easy. squirrel doesn't otherwise touch sshd (S22).
package sshkeys

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// User is the account the owner logs in as: the one Raspberry Pi Imager or first boot made.
type User struct {
	Name     string `json:"name"`
	Home     string `json:"home"`
	UID, GID int    `json:"-"`
}

// LoginUser finds the owner's login user in passwd (/etc/passwd): the lowest uid from 1000 up with a login shell.
func LoginUser(passwd string) (*User, error) {
	data, err := os.ReadFile(passwd)
	if err != nil {
		return nil, err
	}
	var best *User
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Split(line, ":")
		if len(f) != 7 {
			continue
		}
		uid, err1 := strconv.Atoi(f[2])
		gid, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil || uid < 1000 || uid >= 60000 || strings.HasSuffix(f[6], "nologin") ||
			strings.HasSuffix(f[6], "/false") || f[5] == "" {
			continue
		}
		if best == nil || uid < best.UID {
			best = &User{Name: f[0], Home: f[5], UID: uid, GID: gid}
		}
	}
	if best == nil {
		return nil, errors.New("sshkeys: this system has no login user to add keys for")
	}
	return best, nil
}

// Key is one public key: its type, comment and SHA256 fingerprint (as ssh-keygen -l shows it).
type Key struct {
	Type        string `json:"type"`
	Comment     string `json:"comment,omitempty"`
	Fingerprint string `json:"fingerprint"`
	blob        []byte
}

var keyTypes = map[string]bool{
	"ssh-ed25519": true, "ssh-rsa": true, "ecdsa-sha2-nistp256": true, "ecdsa-sha2-nistp384": true,
	"ecdsa-sha2-nistp521": true, "sk-ssh-ed25519@openssh.com": true, "sk-ecdsa-sha2-nistp256@openssh.com": true,
}

// Parse checks one public key line as an owner would paste it ("ssh-ed25519 AAAA… me@laptop"). Options (from="…",
// command="…") aren't accepted: this is for adding a key, not for restricting one.
func Parse(line string) (*Key, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, errors.New("paste a public key")
	}
	if len(line) > 16384 || strings.ContainsAny(line, "\r\n\x00") {
		return nil, errors.New("that's more than one line: paste one public key")
	}
	f := strings.Fields(line)
	if len(f) < 2 || !keyTypes[f[0]] {
		if strings.Contains(line, "PRIVATE KEY") {
			return nil, errors.New("that's a private key: paste the public one (the .pub file), and keep the private key to yourself")
		}
		return nil, errors.New("that isn't an SSH public key: it starts with ssh-ed25519, ssh-rsa or ecdsa-…")
	}
	blob, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil || len(blob) < 4 {
		return nil, errors.New("that key is damaged: copy it again, all on one line")
	}
	n := binary.BigEndian.Uint32(blob)
	if int(n) > len(blob)-4 || string(blob[4:4+n]) != f[0] {
		return nil, errors.New("that key is damaged: copy it again, all on one line")
	}
	sum := sha256.Sum256(blob)
	return &Key{Type: f[0], Comment: strings.Join(f[2:], " "), blob: blob,
		Fingerprint: "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])}, nil
}

func (k *Key) line() string {
	s := k.Type + " " + base64.StdEncoding.EncodeToString(k.blob)
	if k.Comment != "" {
		s += " " + k.Comment
	}
	return s
}

func authorizedKeys(u *User) string { return filepath.Join(u.Home, ".ssh", "authorized_keys") }

// List reads the user's authorized keys. Lines it doesn't understand (options, other formats) are skipped, not
// changed.
func List(u *User) ([]Key, error) {
	data, err := os.ReadFile(authorizedKeys(u))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []Key
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 64*1024)
	for sc.Scan() {
		if k, err := Parse(sc.Text()); err == nil {
			keys = append(keys, *k)
		}
	}
	return keys, nil
}

// Add appends key to the user's authorized_keys unless it's there already, creating ~/.ssh (0700) and the file
// (0600) owned by the user. It reports whether it added it.
func Add(u *User, key *Key) (bool, error) {
	existing, err := List(u)
	if err != nil {
		return false, err
	}
	for _, k := range existing {
		if k.Fingerprint == key.Fingerprint {
			return false, nil
		}
	}
	dir := filepath.Dir(authorizedKeys(u))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	if err := os.Lchown(dir, u.UID, u.GID); err != nil {
		return false, err
	}
	path := authorizedKeys(u)
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("sshkeys: %s is a link; not following it", path)
	}
	prefix := ""
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		prefix = "\n"
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return false, err
	}
	_, werr := f.WriteString(prefix + key.line() + "\n")
	cerr := f.Close()
	if err := errors.Join(werr, cerr); err != nil {
		return false, err
	}
	return true, os.Lchown(path, u.UID, u.GID)
}
