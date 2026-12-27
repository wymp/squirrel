package sshkeys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A throwaway ed25519 public key (ssh-keygen; its private half was deleted), and its fingerprint as ssh-keygen -l
// prints it.
const (
	pub = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOSxTIqgIcaHYb3T+L6h4jS2695YHn9fAXXyYn81N5su owner@laptop"
	fpr = "SHA256:ScQEobS7pdu37jRvX1f+Dt+6pTSdWfwyeH2epHMcJmA"
)

func TestLoginUser(t *testing.T) {
	passwd := filepath.Join(t.TempDir(), "passwd")
	os.WriteFile(passwd, []byte(`root:x:0:0:root:/root:/bin/bash
squirrel:x:998:998::/var/lib/squirrel:/usr/sbin/nologin
nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin
backup:x:1001:1001::/home/backup:/bin/false
owner:x:1000:1000:,,,:/home/owner:/bin/bash
other:x:1002:1002::/home/other:/bin/bash
`), 0o644)
	u, err := LoginUser(passwd)
	if err != nil || u.Name != "owner" || u.Home != "/home/owner" || u.UID != 1000 {
		t.Errorf("%+v %v", u, err)
	}
	os.WriteFile(passwd, []byte("root:x:0:0:root:/root:/bin/bash\n"), 0o644)
	if _, err := LoginUser(passwd); err == nil {
		t.Error("found a login user on a system with none")
	}
}

func TestParse(t *testing.T) {
	k, err := Parse("  " + pub + "  ")
	if err != nil || k.Type != "ssh-ed25519" || k.Comment != "owner@laptop" || k.Fingerprint != fpr {
		t.Fatalf("%+v %v", k, err)
	}
	for in, want := range map[string]string{
		"":               "paste a public key",
		pub + "\n" + pub: "more than one line",
		"-----BEGIN OPENSSH PRIVATE KEY----- abc": "that's a private key",
		"from=\"1.2.3.4\" " + pub:                 "isn't an SSH public key",
		"ssh-ed25519 notbase64!":                  "damaged",
		"ssh-rsa AAAAC3NzaC1lZDI1NTE5AAAAIOSxTIqgIcaHYb3T+L6h4jS2695YHn9fAXXyYn81N5su": "damaged", // type mismatch
	} {
		if _, err := Parse(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
}

func TestAdd(t *testing.T) {
	home := t.TempDir()
	u := &User{Name: "me", Home: home, UID: os.Getuid(), GID: os.Getgid()}
	k, _ := Parse(pub)
	if added, err := Add(u, k); !added || err != nil {
		t.Fatalf("add: %v %v", added, err)
	}
	if added, err := Add(u, k); added || err != nil {
		t.Errorf("added twice: %v %v", added, err)
	}
	fi, err := os.Stat(filepath.Join(home, ".ssh", "authorized_keys"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	if di, _ := os.Stat(filepath.Join(home, ".ssh")); di.Mode().Perm() != 0o700 {
		t.Errorf("~/.ssh is %v", di.Mode().Perm())
	}
	// An existing file without a final newline, and a line with options: kept as they were.
	path := filepath.Join(home, ".ssh", "authorized_keys")
	os.WriteFile(path, []byte(`command="backup" ssh-rsa AAAAB3NzaC1yc2E restricted`), 0o600)
	if added, err := Add(u, k); !added || err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if want := "command=\"backup\" ssh-rsa AAAAB3NzaC1yc2E restricted\n" + pub + "\n"; string(data) != want {
		t.Errorf("file:\n%s", data)
	}
	keys, _ := List(u)
	if len(keys) != 1 || keys[0].Comment != "owner@laptop" {
		t.Errorf("list %+v", keys)
	}
}
