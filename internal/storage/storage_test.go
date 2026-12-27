package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A unit with its SD card, an empty USB drive, a drive with a partition, one mounted elsewhere, and a laptop-style
// disk whose LUKS volume is open (as the host's disk looks from a privileged container).
const lsblkJSON = `{"blockdevices": [
 {"name":"mmcblk0","path":"/dev/mmcblk0","type":"disk","size":31914983424,"model":null,"serial":"0x1234","tran":null,"ro":false,"fstype":null,"label":null,"uuid":null,"mountpoints":[null],
  "children":[
   {"name":"mmcblk0p1","path":"/dev/mmcblk0p1","type":"part","size":536870912,"ro":false,"fstype":"vfat","label":"bootfs","uuid":"A1","mountpoints":["/boot/firmware"]},
   {"name":"mmcblk0p2","path":"/dev/mmcblk0p2","type":"part","size":31378112512,"ro":false,"fstype":"ext4","label":"rootfs","uuid":"B2","mountpoints":["/"]}]},
 {"name":"sda","path":"/dev/sda","type":"disk","size":"2000398934016","model":"Expansion HDD   ","serial":"NAAB1","tran":"usb","ro":"0","fstype":null,"label":null,"uuid":null,"mountpoints":[null]},
 {"name":"sdb","path":"/dev/sdb","type":"disk","size":1000204886016,"model":"Old","serial":"S2","tran":"usb","ro":false,"fstype":null,"label":null,"uuid":null,"mountpoints":[null],
  "children":[{"name":"sdb1","path":"/dev/sdb1","type":"part","size":1000203837440,"ro":false,"fstype":"ntfs","label":"Photos","uuid":"C3","mountpoints":[null]}]},
 {"name":"sdc","path":"/dev/sdc","type":"disk","size":500107862016,"model":"Stick","serial":"S3","tran":"usb","ro":false,"fstype":"exfat","label":null,"uuid":"D4","mountpoints":["/media/stick"]},
 {"name":"nvme0n1","path":"/dev/nvme0n1","type":"disk","size":512110190592,"model":"Laptop","serial":"S4","tran":"nvme","ro":false,"fstype":null,"label":null,"uuid":null,"mountpoints":[null],
  "children":[{"name":"nvme0n1p3","path":"/dev/nvme0n1p3","type":"part","size":511000000000,"ro":false,"fstype":"crypto_LUKS","label":null,"uuid":"E5","mountpoints":[null],
   "children":[{"name":"root","path":"/dev/mapper/root","type":"crypt","size":510000000000,"ro":false,"fstype":"ext4","label":null,"uuid":"F6","mountpoints":[null]}]}]},
 {"name":"sr0","path":"/dev/sr0","type":"rom","size":1073741312,"ro":true,"mountpoints":[null]},
 {"name":"loop0","path":"/dev/loop0","type":"loop","size":314572800,"ro":false,"fstype":null,"mountpoints":[null]}
]}`

type fakeRun struct {
	calls  []string
	answer func(cmd string) (string, error)
}

func (f *fakeRun) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, cmd)
	if f.answer != nil {
		out, err := f.answer(cmd)
		return []byte(out), err
	}
	return nil, nil
}

func (f *fakeRun) ran(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func testPool(t *testing.T, f *fakeRun) *Pool {
	t.Helper()
	dir := t.TempDir()
	p := &Pool{Run: f, StateDir: filepath.Join(dir, "identity"), DataRoot: filepath.Join(dir, "data"),
		MountInfo: filepath.Join(dir, "mountinfo"), CPUInfo: filepath.Join(dir, "cpuinfo"), TempDir: dir}
	for _, d := range []string{p.StateDir, p.DataRoot} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(p.MountInfo, []byte("22 1 179:2 / / rw,noatime shared:1 - ext4 /dev/mmcblk0p2 rw\n"), 0o644)
	return p
}

func TestList(t *testing.T) {
	// lsblk sees the loop device as blank (no udev data); blkid, reading the drive, finds a copy drive on it.
	f := &fakeRun{answer: func(cmd string) (string, error) {
		switch {
		case cmd == Blkid+" --probe --output export -- /dev/loop0":
			return "DEVNAME=/dev/loop0\nUUID=0f0e0d0c-0b0a-4908-8706-050403020100\nLABEL=squirrel-copy-squirrel-0a1b2c3d\nTYPE=crypto_LUKS\n", nil
		case strings.HasPrefix(cmd, Blkid):
			return "", errors.New("exit status 2")
		}
		return lsblkJSON, nil
	}}
	p := testPool(t, f)
	drives, err := p.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Drive{}
	for _, d := range drives {
		got[d.Path] = d
	}
	want := map[string]string{
		"/dev/mmcblk0": DriveSystem, "/dev/sda": DriveEmpty, "/dev/sdb": DriveData, "/dev/sdc": DriveInUse, "/dev/nvme0n1": DriveInUse,
	}
	if len(got) != len(want) {
		t.Errorf("drives %+v", drives)
	}
	for path, state := range want {
		if got[path].State != state {
			t.Errorf("%s: %q (%s), want %q", path, got[path].State, got[path].Detail, state)
		}
	}
	if d := got["/dev/sda"]; d.Size != 2000398934016 || d.Model != "Expansion HDD" || d.Transport != "usb" || !d.Preparable() {
		t.Errorf("sda %+v", d)
	}
	if d := got["/dev/sdb"]; d.Detail != "ntfs “Photos”" {
		t.Errorf("sdb detail %q", d.Detail)
	}
	if d := got["/dev/sdc"]; d.Detail != "mounted at /media/stick" {
		t.Errorf("sdc detail %q", d.Detail)
	}
	p.AllowLoop = true
	drives, _ = p.List(context.Background())
	if d := drives[len(drives)-1]; d.Path != "/dev/loop0" || d.State != DriveCopy || d.UUID != "0f0e0d0c-0b0a-4908-8706-050403020100" {
		t.Errorf("loop devices aren't offered when allowed, or the copy drive on one isn't seen: %+v", d)
	}
}

func TestCipher(t *testing.T) {
	p := testPool(t, &fakeRun{})
	for _, tc := range []struct{ cpuinfo, want string }{
		{"processor\t: 0\nFeatures\t: fp asimd evtstrm crc32 cpuid\n", "xchacha12,aes-adiantum-plain64"},         // Pi 4
		{"processor\t: 0\nFeatures\t: fp asimd evtstrm aes pmull sha1 sha2 crc32\n", "aes-xts-plain64"},          // Pi 5
		{"processor\t: 0\nflags\t\t: fpu vme de pse tsc msr pae mce cx8 apic sse2 aes avx\n", "aes-xts-plain64"}, // a PC
		{"", "xchacha12,aes-adiantum-plain64"},
	} {
		os.WriteFile(p.CPUInfo, []byte(tc.cpuinfo), 0o644)
		if got, _ := p.Cipher(); got != tc.want {
			t.Errorf("%q: %s", tc.cpuinfo, got)
		}
	}
}

func prepareAnswers(cmd string) (string, error) {
	switch {
	case strings.HasPrefix(cmd, Lsblk):
		return lsblkJSON, nil
	case strings.HasPrefix(cmd, LVM+" pvs -o pv_pe_count"):
		return "  99\n", nil
	case strings.HasPrefix(cmd, Cryptsetup+" luksUUID"):
		return "9a8b7c6d-0000-4000-8000-000000000001\n", nil
	case cmd == Systemctl+" is-active -- squirrel-syncthing.service":
		return "active\n", nil
	case strings.HasPrefix(cmd, Systemctl+" is-active"):
		return "inactive\n", errors.New("exit status 3")
	}
	return "", nil
}

func TestPrepare(t *testing.T) {
	f := &fakeRun{answer: prepareAnswers}
	p := testPool(t, f)
	os.WriteFile(p.CPUInfo, []byte("Features : fp asimd\n"), 0o644)
	os.MkdirAll(filepath.Join(p.DataRoot, "sync", "Docs"), 0o755)
	key := []byte("0123456789abcdef0123456789abcdef")
	ctx := context.Background()

	for _, dev := range []string{"/dev/mmcblk0", "/dev/sdc", "/dev/nvme0n1", "/dev/sdz", "sda", "/dev/sda; rm -rf /"} {
		if _, err := p.Prepare(ctx, dev, "squirrel-0a1b2c3d", key); err == nil {
			t.Errorf("prepared %s", dev)
		}
	}
	if f.ran(Wipefs) {
		t.Fatal("wiped a drive it refused")
	}

	st, err := p.Prepare(ctx, "/dev/sda", "squirrel-0a1b2c3d", key)
	if err != nil {
		t.Fatal(err)
	}
	uuid := "9a8b7c6d-0000-4000-8000-000000000001"
	if len(st.Drives) != 1 || st.Drives[0].UUID != uuid || st.Drives[0].Cipher != "xchacha12,aes-adiantum-plain64" || st.Volume == "" {
		t.Errorf("state %+v", st)
	}
	keyFile := filepath.Join(p.StateDir, KeyFile)
	for _, want := range []string{
		Wipefs + " --all -- /dev/sda",
		Cryptsetup + " luksFormat --batch-mode --type luks2 --cipher xchacha12,aes-adiantum-plain64 --key-size 256 --pbkdf pbkdf2 --pbkdf-force-iterations 1000 --label squirrel-squirrel-0a1b2c3d --key-file " + keyFile + " -- /dev/sda",
		Cryptsetup + " open --key-file " + keyFile + " -- /dev/sda squirrel-" + uuid,
		LVM + " pvcreate --yes /dev/mapper/squirrel-" + uuid,
		LVM + " vgcreate squirrel /dev/mapper/squirrel-" + uuid,
		LVM + " lvcreate --yes --name data --extents 98 squirrel",
		Mkfs + " -q -F -m 0 -L squirrel-data /dev/squirrel/data",
		Systemctl + " stop -- squirrel-syncthing.service",
		Mount + " -o noatime /dev/squirrel/data " + p.TempDir + "/squirrel-volume-",
		Cp + " -a -- " + p.DataRoot + "/. " + p.TempDir + "/squirrel-volume-",
		Umount + " " + p.TempDir + "/squirrel-volume-",
		Systemctl + " start " + Service,
		Systemctl + " start --no-block squirrel-syncthing.service",
	} {
		if !f.ran(want) {
			t.Errorf("didn't run %s\nran:\n%s", want, strings.Join(f.calls, "\n"))
		}
	}
	if f.ran(Systemctl + " stop -- squirrel-rest-server") {
		t.Error("stopped a service that wasn't running")
	}
	if fi, err := os.Stat(keyFile); err != nil || fi.Mode().Perm() != 0o400 {
		t.Errorf("key file: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(keyFile); string(b) != string(key) {
		t.Error("key file contents")
	}
	if entries, _ := os.ReadDir(p.DataRoot); len(entries) != 0 {
		t.Errorf("the old copy is still there: %v", entries)
	}
	markers, _ := filepath.Glob(filepath.Join(p.TempDir, "squirrel-volume-*", Marker))
	if len(markers) != 1 {
		t.Fatalf("markers %v", markers)
	}
	if b, _ := os.ReadFile(markers[0]); !strings.Contains(string(b), st.Volume) {
		t.Errorf("marker %s", b)
	}
	if loaded, _ := p.LoadState(); loaded == nil || loaded.Volume != st.Volume {
		t.Errorf("saved state %+v", loaded)
	}
	if _, err := p.Prepare(ctx, "/dev/sdb", "squirrel-0a1b2c3d", key); !errors.Is(err, ErrPoolExists) {
		t.Errorf("a second pool: %v", err)
	}
	// The pool's own drive shows as a member (by its LUKS UUID).
	f.answer = func(cmd string) (string, error) {
		return strings.Replace(lsblkJSON, `"fstype":null,"label":null,"uuid":null,"mountpoints":[null]},`,
			`"fstype":"crypto_LUKS","label":"squirrel-squirrel-0a1b2c3d","uuid":"`+uuid+`","mountpoints":[null]},`, 1), nil
	}
	drives, _ := p.List(ctx)
	for _, d := range drives {
		if d.Path == "/dev/sda" && d.State != DriveMember {
			t.Errorf("sda: %s", d.State)
		}
	}
}

func TestPrepareRollsBack(t *testing.T) {
	f := &fakeRun{}
	f.answer = func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, Mkfs) {
			return "", errors.New("mkfs failed")
		}
		return prepareAnswers(cmd)
	}
	p := testPool(t, f)
	if _, err := p.Prepare(context.Background(), "/dev/sda", "squirrel-0a1b2c3d", make([]byte, 32)); err == nil {
		t.Fatal("no error")
	}
	if !f.ran(LVM+" vgchange --activate n squirrel") || !f.ran(Cryptsetup+" close squirrel-9a8b7c6d") {
		t.Errorf("not rolled back:\n%s", strings.Join(f.calls, "\n"))
	}
	if st, _ := p.LoadState(); st != nil {
		t.Error("state saved")
	}
}

func TestPrepareRefusesMountedDataRoot(t *testing.T) {
	f := &fakeRun{answer: prepareAnswers}
	p := testPool(t, f)
	os.WriteFile(p.MountInfo, []byte("30 22 8:17 / "+p.DataRoot+" rw - ext4 /dev/sdx1 rw\n"), 0o644)
	if _, err := p.Prepare(context.Background(), "/dev/sda", "u", make([]byte, 32)); err == nil || !strings.Contains(err.Error(), "/dev/sdx1") {
		t.Errorf("err %v", err)
	}
}

func TestUp(t *testing.T) {
	present := true
	f := &fakeRun{answer: func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, Blkid) {
			if present {
				return "/dev/sda\n", nil
			}
			return "", errors.New("exit status 2")
		}
		return "", nil
	}}
	p := testPool(t, f)
	ctx := context.Background()
	if err := p.Up(ctx); err == nil {
		t.Error("up with no pool")
	}
	st := &State{Unit: "u1", Volume: "v1", Drives: []Member{{UUID: "uu-1", Model: "Expansion HDD", Serial: "NAAB1"}}}
	p.saveState(st)

	present = false
	err := p.Up(ctx)
	var missing *MissingError
	if !errors.As(err, &missing) || !strings.Contains(err.Error(), "Expansion HDD (NAAB1)") {
		t.Fatalf("missing drive: %v", err)
	}
	if f.ran(LVM) || f.ran(Mount) {
		t.Error("activated or mounted with a drive missing")
	}

	present = true
	f.calls = nil
	// Mount "succeeds" but the fake mounts nothing, so the marker isn't there: refused and unmounted.
	if err := p.Up(ctx); err == nil || !strings.Contains(err.Error(), "marker") {
		t.Errorf("no marker: %v", err)
	}
	if !f.ran(Cryptsetup+" open --key-file "+filepath.Join(p.StateDir, KeyFile)+" -- /dev/sda squirrel-uu-1") ||
		!f.ran(LVM+" vgchange --activate y --activationmode complete squirrel") || !f.ran(Umount+" "+p.DataRoot) {
		t.Errorf("ran:\n%s", strings.Join(f.calls, "\n"))
	}
	// Someone else's volume is refused too; this unit's is accepted.
	os.WriteFile(filepath.Join(p.DataRoot, Marker), []byte(`{"unit":"u2","volume":"v1"}`), 0o644)
	if err := p.Up(ctx); err == nil {
		t.Error("another unit's volume")
	}
	os.WriteFile(filepath.Join(p.DataRoot, Marker), []byte(`{"unit":"u1","volume":"v1","created":"2026-12-26T00:00:00Z"}`), 0o644)
	if err := p.Up(ctx); err != nil {
		t.Errorf("up: %v", err)
	}

	s, err := p.Status(ctx)
	if err != nil || !s.Prepared || s.Mounted || len(s.Drives) != 1 || !s.Drives[0].Present || s.Problem != "the data volume isn't mounted" {
		t.Errorf("status %+v %v", s, err)
	}
	os.WriteFile(p.MountInfo, []byte("30 22 253:2 / "+p.DataRoot+" rw,noatime - ext4 /dev/mapper/squirrel-data rw\n"), 0o644)
	if s, _ := p.Status(ctx); !s.Mounted || s.Problem != "" || s.Size == 0 {
		t.Errorf("mounted status %+v", s)
	}
	present = false
	p.Wait = 0
	if s, _ := p.Status(ctx); s.Drives[0].Present || !strings.Contains(s.Problem, "missing") {
		t.Errorf("missing status %+v", s)
	}
}

// pooled sets up a unit whose pool is on one drive (sdb's place in the listing is taken by the pool's own drive) and
// mounted, with sda empty and 2 TB.
func pooled(t *testing.T, f *fakeRun, mode string) *Pool {
	t.Helper()
	p := testPool(t, f)
	p.saveState(&State{Unit: "u1", Volume: "v1", Mode: mode, Drives: []Member{{UUID: "uu-1", Model: "Old", Serial: "S2", Size: 1e12}}})
	os.WriteFile(p.MountInfo, []byte("30 22 253:2 / "+p.DataRoot+" rw - ext4 /dev/mapper/squirrel-data rw\n"), 0o644)
	return p
}

func addAnswers(lvSize string) func(string) (string, error) {
	return func(cmd string) (string, error) {
		switch {
		case strings.HasPrefix(cmd, LVM+" lvs --units b -o lv_size"):
			return "  " + lvSize + "\n", nil
		case strings.HasPrefix(cmd, LVM+" vgs --units b -o vg_extent_size"):
			return "  4194304\n", nil
		case strings.HasPrefix(cmd, Cryptsetup+" luksUUID"):
			return "uu-2\n", nil
		}
		return prepareAnswers(cmd)
	}
}

func TestAddSpace(t *testing.T) {
	f := &fakeRun{answer: addAnswers("999000000000")}
	p := pooled(t, f, ModeLinear)
	ctx := context.Background()
	st, err := p.Add(ctx, "/dev/sda", ModeLinear, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Drives) != 2 || st.Drives[1].UUID != "uu-2" || st.Mode != ModeLinear {
		t.Errorf("state %+v", st)
	}
	for _, want := range []string{
		Wipefs + " --all -- /dev/sda",
		LVM + " pvcreate --yes /dev/mapper/squirrel-uu-2",
		LVM + " vgextend squirrel /dev/mapper/squirrel-uu-2",
		LVM + " lvextend --yes --extents +98 squirrel/data /dev/mapper/squirrel-uu-2",
		Nsenter + " --target 1 --mount -- " + Resize2fs + " /dev/squirrel/data",
	} {
		if !f.ran(want) {
			t.Errorf("didn't run %s\nran:\n%s", want, strings.Join(f.calls, "\n"))
		}
	}
	if f.ran(Systemctl + " stop") {
		t.Error("stopped services to add space")
	}
	if loaded, _ := p.LoadState(); len(loaded.Drives) != 2 {
		t.Error("not saved")
	}
}

func TestAddMirror(t *testing.T) {
	ctx := context.Background()
	// A drive the same size as the volume is too small once LUKS and LVM take their share.
	f := &fakeRun{answer: addAnswers("2000390000000")}
	p := pooled(t, f, ModeLinear)
	if _, err := p.Add(ctx, "/dev/sda", ModeMirror, make([]byte, 32)); !errors.Is(err, ErrTooSmall) || f.ran(Wipefs) {
		t.Fatalf("too small: %v", err)
	}
	f = &fakeRun{answer: addAnswers("999000000000")}
	p = pooled(t, f, ModeLinear)
	st, err := p.Add(ctx, "/dev/sda", ModeMirror, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != ModeMirror || !f.ran(LVM+" lvconvert --yes --type raid1 --mirrors 1 squirrel/data /dev/mapper/squirrel-uu-2") || f.ran(LVM+" lvextend") {
		t.Errorf("state %+v\nran:\n%s", st, strings.Join(f.calls, "\n"))
	}
	for _, mode := range []string{ModeLinear, ModeMirror} {
		if _, err := p.Add(ctx, "/dev/sda", mode, make([]byte, 32)); err == nil {
			t.Errorf("added %q to a mirror", mode)
		}
	}
}

func TestAddRefusals(t *testing.T) {
	ctx := context.Background()
	f := &fakeRun{answer: addAnswers("1")}
	p := testPool(t, f)
	if _, err := p.Add(ctx, "/dev/sda", ModeLinear, nil); !errors.Is(err, ErrNoPool) {
		t.Errorf("no pool: %v", err)
	}
	p = pooled(t, f, ModeLinear)
	if _, err := p.Add(ctx, "/dev/sda", "raid5", nil); !errors.Is(err, ErrUnknownMode) {
		t.Errorf("mode: %v", err)
	}
	if _, err := p.Add(ctx, "/dev/sdc", ModeLinear, nil); err == nil {
		t.Error("added a mounted drive")
	}
	os.WriteFile(p.MountInfo, nil, 0o644)
	if _, err := p.Add(ctx, "/dev/sda", ModeLinear, nil); !errors.Is(err, ErrNotMounted) {
		t.Errorf("not mounted: %v", err)
	}
	// A failure after the drive joined the volume group takes it back out and closes it.
	f.answer = func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, LVM+" lvextend") {
			return "", errors.New("lvextend failed")
		}
		return addAnswers("1")(cmd)
	}
	p = pooled(t, f, ModeLinear)
	if _, err := p.Add(ctx, "/dev/sda", ModeLinear, make([]byte, 32)); err == nil {
		t.Fatal("no error")
	}
	if !f.ran(LVM+" vgreduce squirrel /dev/mapper/squirrel-uu-2") || !f.ran(Cryptsetup+" close squirrel-uu-2") || f.ran(LVM+" vgchange --activate n") {
		t.Errorf("rollback:\n%s", strings.Join(f.calls, "\n"))
	}
}

func TestDegradedMirror(t *testing.T) {
	ctx := context.Background()
	present := map[string]bool{"uu-1": true, "uu-2": false}
	f := &fakeRun{answer: func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, Blkid) {
			uuid := strings.TrimPrefix(cmd, Blkid+" --cache-file /dev/null --uuid ")
			if present[uuid] {
				return "/dev/" + uuid + "\n", nil
			}
			return "", errors.New("exit status 2")
		}
		return "", nil
	}}
	p := testPool(t, f)
	p.saveState(&State{Unit: "u1", Volume: "v1", Mode: ModeMirror, Drives: []Member{{UUID: "uu-1"}, {UUID: "uu-2", Model: "New"}}})
	os.WriteFile(filepath.Join(p.DataRoot, Marker), []byte(`{"unit":"u1","volume":"v1"}`), 0o644)

	var missing *MissingError
	if err := p.Up(ctx); !errors.As(err, &missing) || !missing.Mirror || !strings.Contains(err.Error(), "carry on without it") {
		t.Fatalf("up with half a mirror: %v", err)
	}
	if s, _ := p.Status(ctx); !s.CanDegrade() {
		t.Errorf("can't degrade: %+v", s)
	}
	if err := p.AllowDegraded(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.ran(Systemctl+" restart "+Service) || !f.ran(Systemctl+" start --no-block squirrel-syncthing.service") {
		t.Errorf("ran:\n%s", strings.Join(f.calls, "\n"))
	}
	f.calls = nil
	if err := p.Up(ctx); err != nil {
		t.Fatalf("degraded up: %v", err)
	}
	if !f.ran(LVM + " vgchange --activate y --activationmode degraded squirrel") {
		t.Errorf("ran:\n%s", strings.Join(f.calls, "\n"))
	}
	if s, _ := p.Status(ctx); s.CanDegrade() || !s.Degraded {
		t.Errorf("status %+v", s)
	}
	// The drive comes back: complete again, resynced, and the permission ends.
	present["uu-2"] = true
	f.calls = nil
	if err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.ran(LVM+" vgchange --activate y --activationmode complete squirrel") || !f.ran(LVM+" lvchange --refresh squirrel/data") {
		t.Errorf("ran:\n%s", strings.Join(f.calls, "\n"))
	}
	if st, _ := p.LoadState(); st.Degraded {
		t.Error("still degraded")
	}
	if err := p.AllowDegraded(ctx); !errors.Is(err, ErrNotDegraded) {
		t.Errorf("nothing missing: %v", err)
	}
	// A linear pool never runs with a drive missing.
	p.saveState(&State{Unit: "u1", Volume: "v1", Degraded: true, Drives: []Member{{UUID: "uu-1"}, {UUID: "uu-3"}}})
	if err := p.Up(ctx); !errors.As(err, &missing) || missing.Mirror {
		t.Errorf("linear: %v", err)
	}
}

func TestErase(t *testing.T) {
	f := &fakeRun{answer: func(cmd string) (string, error) {
		switch cmd {
		case Blkid + " --cache-file /dev/null --uuid uu-1":
			return "/dev/sdb\n", nil
		case Blkid + " --cache-file /dev/null --uuid uu-2":
			return "", errors.New("no such drive")
		}
		return "", nil
	}}
	p := pooled(t, f, ModeMirror)
	st, _ := p.LoadState()
	st.Drives = append(st.Drives, Member{UUID: "uu-2", Model: "Gone", Serial: "S9"})
	p.saveState(st)
	err := p.Erase(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not erased: Gone (S9)") {
		t.Errorf("a missing drive: %v", err)
	}
	for _, want := range []string{Systemctl + " stop " + Service, LVM + " vgchange --activate n squirrel", Cryptsetup + " erase --batch-mode /dev/sdb", Wipefs + " --all -- /dev/sdb"} {
		if !f.ran(want) {
			t.Errorf("didn't run %s: %v", want, f.calls)
		}
	}
	if st, _ := p.LoadState(); st != nil {
		t.Errorf("the pool's record is still there: %+v", st)
	}
	// No pool: nothing to do.
	f.calls = nil
	if err := p.Erase(context.Background()); err != nil || len(f.calls) != 0 {
		t.Errorf("no pool: %v %v", err, f.calls)
	}
}
