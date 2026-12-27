package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRekey(t *testing.T) {
	present := map[string]string{"uu-1": "/dev/sda", "uu-2": "/dev/sdb"}
	f := &fakeRun{answer: func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, Blkid+" --cache-file /dev/null --uuid ") {
			if dev, ok := present[strings.TrimPrefix(cmd, Blkid+" --cache-file /dev/null --uuid ")]; ok {
				return dev + "\n", nil
			}
			return "", errors.New("exit status 2")
		}
		return "", nil
	}}
	p := testPool(t, f)
	ctx := context.Background()
	oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)

	// No pool: nothing to re-key, but the keys still change (for copy drives).
	if err := p.AddKey(ctx, oldKey, newKey); err != nil || len(f.calls) != 0 {
		t.Fatalf("no pool: %v %v", err, f.calls)
	}
	p.saveState(&State{Unit: "u1", Drives: []Member{{UUID: "uu-1"}, {UUID: "uu-2", Model: "Expansion HDD"}}})

	// A drive missing: nothing changes.
	delete(present, "uu-2")
	if err := p.AddKey(ctx, oldKey, newKey); !errors.Is(err, ErrDrivesMissing) || !strings.Contains(err.Error(), "Expansion HDD") || f.ran(Cryptsetup) {
		t.Fatalf("missing drive: %v", err)
	}
	present["uu-2"] = "/dev/sdb"

	if err := p.AddKey(ctx, oldKey, newKey); err != nil {
		t.Fatal(err)
	}
	for _, dev := range []string{"/dev/sda", "/dev/sdb"} {
		want := Cryptsetup + " luksAddKey --batch-mode --pbkdf pbkdf2 --pbkdf-force-iterations 1000 --key-file " +
			filepath.Join(p.StateDir, "rekey.old") + " -- " + dev + " " + filepath.Join(p.StateDir, "rekey.new")
		if !f.ran(want) {
			t.Errorf("no key slot added to %s:\n%s", dev, strings.Join(f.calls, "\n"))
		}
	}
	if _, err := os.Stat(filepath.Join(p.StateDir, "rekey.new")); !os.IsNotExist(err) {
		t.Error("a key file was left behind")
	}
	if err := p.SetKeys(newKey, oldKey); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(p.StateDir, KeyFile)); !bytes.Equal(got, newKey) {
		t.Error("the drive key isn't the new one")
	}
	if got, _ := os.ReadFile(filepath.Join(p.StateDir, PreviousKeyFile)); !bytes.Equal(got, oldKey) {
		t.Error("the previous key wasn't kept")
	}
	f.calls = nil
	if err := p.RemoveKey(ctx, oldKey); err != nil {
		t.Fatal(err)
	}
	if !f.ran(Cryptsetup + " luksRemoveKey --batch-mode --key-file " + filepath.Join(p.StateDir, "rekey.old") + " -- /dev/sdb") {
		t.Errorf("the old key stayed:\n%s", strings.Join(f.calls, "\n"))
	}
}

// A copy drive made before the rotation opens with the previous key, and is re-keyed on the way.
func TestCopyDriveAfterRotation(t *testing.T) {
	const uuid = "0f0e0d0c-0b0a-4908-8706-050403020100"
	rekeyed := false
	f := &fakeRun{answer: func(cmd string) (string, error) {
		switch {
		case cmd == Blkid+" --cache-file /dev/null --uuid "+uuid:
			return "/dev/sdd\n", nil
		case strings.HasPrefix(cmd, Blkid+" --match-tag LABEL"):
			return "squirrel-copy-squirrel-0a1b2c3d\n", nil
		case strings.HasPrefix(cmd, Cryptsetup+" open") && !rekeyed:
			return "", errors.New("No key available with this passphrase.")
		case strings.HasPrefix(cmd, Cryptsetup+" luksRemoveKey"):
			rekeyed = true
		}
		return "", nil
	}}
	p := testPool(t, f)
	if err := p.SetKeys(bytes.Repeat([]byte{2}, 32), bytes.Repeat([]byte{1}, 32)); err != nil {
		t.Fatal(err)
	}
	// The mount fails in a test (nsenter): what matters is that the drive was re-keyed and opened.
	_ = p.AttachCopy(context.Background(), uuid, 0)
	if !rekeyed || !f.ran(Cryptsetup+" luksAddKey --batch-mode --pbkdf pbkdf2 --pbkdf-force-iterations 1000 --key-file "+filepath.Join(p.StateDir, "rekey.old")+" -- /dev/sdd "+filepath.Join(p.StateDir, "rekey.new")) {
		t.Errorf("not re-keyed:\n%s", strings.Join(f.calls, "\n"))
	}
	opens := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, Cryptsetup+" open") {
			opens++
		}
	}
	if opens != 2 {
		t.Errorf("opened %d times, want a failed try and one with the current key", opens)
	}
}
