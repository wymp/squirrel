package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const copyLsblk = `{"blockdevices": [
 {"name":"sda","path":"/dev/sda","type":"disk","size":2000398934016,"model":"Expansion HDD","serial":"NAAB1","tran":"usb","ro":false,"fstype":null,"label":null,"uuid":null,"mountpoints":[null]},
 {"name":"sdd","path":"/dev/sdd","type":"disk","size":4000787030016,"model":"Drawer","serial":"S5","tran":"usb","ro":false,"fstype":"crypto_LUKS","label":"squirrel-copy-squirrel-0a1b2c3d","uuid":"0f0e0d0c-0b0a-4908-8706-050403020100","mountpoints":[null]}
]}`

func TestCopyDrive(t *testing.T) {
	defer func(f func() (int, int, error)) { copyOwner = f }(copyOwner)
	copyOwner = func() (int, int, error) { return os.Getuid(), os.Getgid(), nil }
	const uuid = "0f0e0d0c-0b0a-4908-8706-050403020100"
	f := &fakeRun{answer: func(cmd string) (string, error) {
		switch {
		case strings.HasPrefix(cmd, Lsblk):
			return copyLsblk, nil
		case cmd == Cryptsetup+" luksUUID -- /dev/sda":
			return "11111111-2222-4333-8444-555555555555\n", nil
		case cmd == Blkid+" --cache-file /dev/null --uuid "+uuid:
			return "/dev/sdd\n", nil
		case cmd == Blkid+" --match-tag LABEL --output value -- /dev/sdd":
			return "squirrel-copy-squirrel-0a1b2c3d\n", nil
		}
		return "", nil
	}}
	p := testPool(t, f)
	ctx := context.Background()

	drives, err := p.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d := drives[1]; d.State != DriveCopy || d.UUID != uuid || d.Preparable() {
		t.Errorf("the copy drive: %+v", d)
	}
	if drives[0].UUID != "" {
		t.Error("a drive that isn't a copy drive has a UUID")
	}

	d, err := p.PrepareCopy(ctx, "/dev/sda", "squirrel-0a1b2c3d", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if d.State != DriveCopy || d.UUID != "11111111-2222-4333-8444-555555555555" {
		t.Errorf("prepared %+v", d)
	}
	for _, want := range []string{
		Wipefs + " --all -- /dev/sda",
		Cryptsetup + " luksFormat --batch-mode --type luks2",
		"--label squirrel-copy-squirrel-0a1b2c3d",
		Cryptsetup + " open --key-file " + filepath.Join(p.StateDir, KeyFile) + " -- /dev/sda squirrel-copy",
		Mkfs + " -q -F -m 0 -L squirrel-copy /dev/mapper/squirrel-copy",
		Cryptsetup + " close squirrel-copy",
	} {
		if !strings.Contains(strings.Join(f.calls, "\n"), want) {
			t.Errorf("didn't run %q:\n%s", want, strings.Join(f.calls, "\n"))
		}
	}
	// A copy drive can be prepared again (erased); a member of the pool or the system can't.
	if _, err := p.PrepareCopy(ctx, "/dev/sdd", "squirrel-0a1b2c3d", make([]byte, 32)); err != nil {
		t.Errorf("preparing a copy drive again: %v", err)
	}
	if _, err := p.PrepareCopy(ctx, "/dev/sdx", "squirrel-0a1b2c3d", make([]byte, 32)); err == nil {
		t.Error("prepared a drive that isn't there")
	}

	// Attaching: unlock, and mount in the system's namespace; detaching undoes it.
	f.calls = nil
	if err := p.AttachCopy(ctx, uuid, 0); err != nil {
		t.Fatal(err)
	}
	if !f.ran(Cryptsetup+" open --key-file "+filepath.Join(p.StateDir, KeyFile)+" -- /dev/sdd squirrel-copy") ||
		!f.ran(Nsenter+" --target 1 --mount -- "+Mount+" -o noatime,nosuid,nodev,noexec /dev/mapper/squirrel-copy "+CopyRoot) {
		t.Errorf("attach:\n%s", strings.Join(f.calls, "\n"))
	}
	os.WriteFile(p.MountInfo, []byte("22 1 179:2 / / rw - ext4 /dev/root rw\n90 22 253:3 / "+CopyRoot+" rw,noatime - ext4 /dev/mapper/squirrel-copy rw\n"), 0o644)
	f.calls = nil
	if err := p.AttachCopy(ctx, uuid, 0); err != nil || f.ran(Nsenter) {
		t.Errorf("attached twice: %v\n%s", err, strings.Join(f.calls, "\n"))
	}
	f.calls = nil
	if err := p.DetachCopy(ctx); err != nil || !f.ran(Nsenter+" --target 1 --mount -- "+Umount+" "+CopyRoot) {
		t.Errorf("detach: %v\n%s", err, strings.Join(f.calls, "\n"))
	}
	if err := p.AttachCopy(ctx, "../etc", 0); err == nil {
		t.Error("attached a bad UUID")
	}
	f.answer = func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, Blkid+" --cache-file /dev/null --uuid") {
			return "", errors.New("not found")
		}
		return "", nil
	}
	if err := p.AttachCopy(ctx, uuid, 0); !errors.Is(err, ErrCopyMissing) {
		t.Errorf("a drive that isn't plugged in: %v", err)
	}
}
