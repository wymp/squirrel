// Package storage manages a unit's data pool (decisions S26 and S28, tasks 0020, 0022 and 0023): every drive is
// LUKS2-encrypted with a key derived from the unit key, and is an LVM physical volume in the unit's volume group,
// whose one logical volume holds the ext4 filesystem mounted at /srv/squirrel/data.
//
// It runs as root, in squirrel-helper: listing drives, preparing the first one, and bringing the pool up at boot
// (squirrel-storage.service, which the services that use the volume require). Commands run by absolute path with fixed
// arguments, never through a shell.
package storage

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Runner runs a program with fixed arguments (helper.Runner).
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// Names and paths.
const (
	VG         = "squirrel"
	LV         = "data"
	DataRoot   = "/srv/squirrel/data"
	Marker     = ".squirrel-volume"
	StateFile  = "storage.json" // in the identity directory, root-only
	KeyFile    = "drive.key"    // the derived drive key, raw, root-only (S26: unattended unlock)
	Service    = "squirrel-storage.service"
	labelStart = "squirrel-"

	Lsblk      = "/usr/bin/lsblk"
	Blkid      = "/usr/sbin/blkid"
	Wipefs     = "/usr/sbin/wipefs"
	Cryptsetup = "/usr/sbin/cryptsetup"
	LVM        = "/usr/sbin/lvm"
	Mkfs       = "/usr/sbin/mkfs.ext4"
	Mount      = "/usr/bin/mount"
	Umount     = "/usr/bin/umount"
	Cp         = "/usr/bin/cp"
	Nsenter    = "/usr/bin/nsenter"
	Resize2fs  = "/usr/sbin/resize2fs"
	Systemctl  = "/usr/bin/systemctl"
)

// Services that use the data volume, stopped while it's prepared and started again after.
var Services = []string{"squirrel-syncthing.service", "squirrel-rest-server.service", "squirrel-backup.service", "squirrel-maintenance.service"}

// Pool is the unit's storage, and where its state lives. Tests point the paths at temporary directories.
type Pool struct {
	Run       Runner
	StateDir  string // /var/lib/squirrel/identity
	DataRoot  string // /srv/squirrel/data
	MountInfo string // the system's mounts: /proc/1/mountinfo, since the helper has a mount namespace of its own
	// SystemRoot is the system's view of the filesystem, for reading the mounted volume from the helper's own
	// namespace: /proc/1/root ("" in tests).
	SystemRoot string
	CPUInfo    string        // /proc/cpuinfo
	TempDir    string        // where a new volume is mounted while existing data is copied onto it ("" = os.TempDir)
	AllowLoop  bool          // offer loop devices (tests in containers)
	Wait       time.Duration // how long Up waits for drives to appear (USB drives enumerate slowly)
}

// NewPool returns the pool at the standard paths.
func NewPool(run Runner, stateDir string) *Pool {
	return &Pool{Run: run, StateDir: stateDir, DataRoot: DataRoot, MountInfo: "/proc/1/mountinfo", SystemRoot: "/proc/1/root", CPUInfo: "/proc/cpuinfo", Wait: 90 * time.Second}
}

// State is the pool's record: which drives are in it.
type State struct {
	Unit    string    `json:"unit"`
	Volume  string    `json:"volume"`
	Created time.Time `json:"created"`
	Drives  []Member  `json:"drives"`
	// Mode is ModeLinear (the drives' space added up) or ModeMirror (RAID1: one drive can fail), S28.
	Mode string `json:"mode,omitempty"`
	// Degraded: the owner agreed to run a mirror with a drive missing, until it's back (S28).
	Degraded bool `json:"degraded,omitempty"`
	// Replacing is a drive replacement under way.
	Replacing *Replacement `json:"replacing,omitempty"`
}

// Pool modes.
const (
	ModeLinear = ""
	ModeMirror = "mirror"
)

// Member is a drive in the pool, known by its LUKS header's UUID.
type Member struct {
	UUID   string    `json:"uuid"`
	Model  string    `json:"model,omitempty"`
	Serial string    `json:"serial,omitempty"`
	Size   int64     `json:"size"`
	Cipher string    `json:"cipher"`
	Added  time.Time `json:"added"`
}

// MapperName is the unlocked drive's device-mapper name.
func (m Member) MapperName() string { return labelStart + m.UUID }

// Drive states in a listing.
const (
	DriveEmpty  = "empty"  // nothing on it
	DriveData   = "data"   // partitions or a filesystem: preparing it erases them
	DriveInUse  = "in-use" // mounted or open: not offered
	DriveSystem = "system" // the SD card or whatever holds the system
	DriveMember = "member" // already in this unit's pool
)

// Drive is a disk attached to the unit.
type Drive struct {
	Path      string `json:"path"`
	Model     string `json:"model,omitempty"`
	Serial    string `json:"serial,omitempty"`
	Transport string `json:"transport,omitempty"`
	Size      int64  `json:"size"`
	State     string `json:"state"`
	Detail    string `json:"detail,omitempty"`
	// UUID is a copy drive's LUKS UUID, how a copy finds it again.
	UUID string `json:"uuid,omitempty"`
}

// Preparable reports whether the drive may be erased and added.
func (d Drive) Preparable() bool { return d.State == DriveEmpty || d.State == DriveData }

// LoadState reads the pool's record; a unit with no pool has none (nil, nil).
func (p *Pool) LoadState() (*State, error) {
	data, err := os.ReadFile(filepath.Join(p.StateDir, StateFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("storage: %s: %w", StateFile, err)
	}
	return &s, nil
}

func (p *Pool) saveState(s *State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(p.StateDir, StateFile), append(data, '\n'), 0o600)
}

func writeFile(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path))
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
	return os.Rename(tmp.Name(), path)
}

// lsblk's JSON, which has printed booleans and sizes both as JSON values and as strings across versions.
type blockDev struct {
	Name        string     `json:"name"`
	Path        string     `json:"path"`
	Type        string     `json:"type"`
	Size        flexInt    `json:"size"`
	Model       *string    `json:"model"`
	Serial      *string    `json:"serial"`
	Tran        *string    `json:"tran"`
	RO          flexBool   `json:"ro"`
	FSType      *string    `json:"fstype"`
	Label       *string    `json:"label"`
	UUID        *string    `json:"uuid"`
	Mountpoints []*string  `json:"mountpoints"`
	Children    []blockDev `json:"children"`
}

type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(data), `"`)
	*b = s == "true" || s == "1"
	return nil
}

type flexInt int64

func (n *flexInt) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(data), `"`)
	if s == "null" || s == "" {
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	*n = flexInt(v)
	return err
}

func str(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

var systemMounts = map[string]bool{"/": true, "/boot": true, "/boot/firmware": true, "[SWAP]": true}

// List returns the attached disks and what each holds.
func (p *Pool) List(ctx context.Context) ([]Drive, error) {
	out, err := p.Run.Run(ctx, Lsblk, "--json", "--bytes", "--tree", "--output", "NAME,PATH,TYPE,SIZE,MODEL,SERIAL,TRAN,RO,FSTYPE,LABEL,UUID,MOUNTPOINTS")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Devices []blockDev `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("storage: lsblk: %w", err)
	}
	st, err := p.LoadState()
	if err != nil {
		return nil, err
	}
	members := map[string]bool{}
	if st != nil {
		for _, m := range st.Drives {
			members[m.UUID] = true
		}
	}
	var drives []Drive
	for _, d := range doc.Devices {
		if bool(d.RO) || d.Size <= 0 || !(d.Type == "disk" || (p.AllowLoop && d.Type == "loop")) {
			continue
		}
		drive := Drive{Path: d.Path, Model: str(d.Model), Serial: str(d.Serial), Transport: str(d.Tran), Size: int64(d.Size)}
		if str(d.FSType) == "" && len(d.Children) == 0 {
			p.probe(ctx, &d)
		}
		drive.State, drive.Detail = classify(d, members)
		if drive.State == DriveCopy {
			drive.UUID = str(d.UUID)
		}
		drives = append(drives, drive)
	}
	return drives, nil
}

// probe fills in what's on a drive lsblk sees as blank: lsblk reads udev's database, which has nothing for a drive
// formatted moments ago, or where udev doesn't run (a container). blkid reads the drive itself.
func (p *Pool) probe(ctx context.Context, d *blockDev) {
	out, err := p.Run.Run(ctx, Blkid, "--probe", "--output", "export", "--", d.Path)
	if err != nil {
		return // exit 2: nothing on it
	}
	for _, line := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || v == "" {
			continue
		}
		switch k {
		case "TYPE":
			d.FSType = &v
		case "LABEL":
			d.Label = &v
		case "UUID":
			d.UUID = &v
		}
	}
}

func classify(d blockDev, members map[string]bool) (state, detail string) {
	if str(d.FSType) == "crypto_LUKS" && members[str(d.UUID)] {
		return DriveMember, ""
	}
	if str(d.FSType) == "crypto_LUKS" && strings.HasPrefix(str(d.Label), CopyLabelPrefix) && len(d.Children) == 0 {
		return DriveCopy, "an offline copy drive"
	}
	var mounts []string
	stacked := false
	var walk func(b blockDev, top bool)
	walk = func(b blockDev, top bool) {
		for _, m := range b.Mountpoints {
			if m != nil && *m != "" {
				mounts = append(mounts, *m)
			}
		}
		if !top && b.Type != "part" {
			stacked = true // an open LUKS device, an LVM volume, a RAID member: something's using it
		}
		for _, c := range b.Children {
			walk(c, false)
		}
	}
	walk(d, true)
	for _, m := range mounts {
		if systemMounts[m] {
			return DriveSystem, "holds the system"
		}
	}
	if len(mounts) > 0 {
		return DriveInUse, "mounted at " + strings.Join(mounts, ", ")
	}
	if stacked {
		return DriveInUse, "in use by another volume"
	}
	var what []string
	describe := func(b blockDev) {
		if fs := str(b.FSType); fs != "" {
			if l := str(b.Label); l != "" {
				fs += " “" + l + "”"
			}
			what = append(what, fs)
		}
	}
	describe(d)
	for _, c := range d.Children {
		describe(c)
	}
	if len(what) > 0 {
		return DriveData, strings.Join(what, ", ")
	}
	if len(d.Children) > 0 {
		return DriveData, fmt.Sprintf("%d partition%s", len(d.Children), plural(len(d.Children)))
	}
	return DriveEmpty, ""
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Cipher is the LUKS cipher and key size for this board (S26): AES-XTS where the CPU has AES instructions (a Pi 5,
// most PCs), Adiantum where it doesn't (a Pi 3 or 4), which is several times faster there.
func (p *Pool) Cipher() (cipher string, keyBits int) {
	if data, err := os.ReadFile(p.CPUInfo); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(data))
		for sc.Scan() {
			name, value, ok := strings.Cut(sc.Text(), ":")
			name = strings.TrimSpace(name)
			if ok && (name == "flags" || name == "Features") && hasWord(value, "aes") {
				return "aes-xts-plain64", 512
			}
		}
	}
	return "xchacha12,aes-adiantum-plain64", 256
}

func hasWord(s, w string) bool {
	for _, f := range strings.Fields(s) {
		if f == w {
			return true
		}
	}
	return false
}

var devicePath = regexp.MustCompile(`^/dev/[a-z][a-z0-9]{1,31}$`)

// luksUUID is a LUKS header's UUID.
var luksUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidUUID reports whether s is a LUKS header's UUID.
func ValidUUID(s string) bool { return luksUUID.MatchString(s) }

// ValidDevice reports whether path looks like a whole-disk device name (checked again against the listing).
func ValidDevice(path string) bool { return devicePath.MatchString(path) }

// ErrPoolExists is returned when preparing a first drive on a unit that already has a pool.
var ErrPoolExists = errors.New("storage: this unit already has a data pool")

// Prepare erases the drive at path and makes it the unit's pool: LUKS2 with the drive key, an LVM physical volume in
// a new volume group, one logical volume, ext4 without reserved blocks, and the volume marker. Whatever was already in
// the data directory (folders and repositories made before there was a drive) is moved onto it. Then the pool comes
// up through squirrel-storage.service, and the services that use it start again.
func (p *Pool) Prepare(ctx context.Context, path, unitID string, key []byte) (st *State, err error) {
	if !ValidDevice(path) {
		return nil, fmt.Errorf("storage: %q isn't a drive", path)
	}
	if st, err := p.LoadState(); err != nil {
		return nil, err
	} else if st != nil {
		return nil, ErrPoolExists
	}
	if mounted, err := p.mounted(); err != nil {
		return nil, err
	} else if mounted != "" {
		return nil, fmt.Errorf("storage: %s already has %s mounted on it", p.DataRoot, mounted)
	}
	drive, err := p.preparable(ctx, path)
	if err != nil {
		return nil, err
	}
	m, rollback, err := p.addMember(ctx, drive, unitID, key, func(mapper string) error {
		if _, err := p.lvm(ctx, "vgcreate", VG, mapper); err != nil {
			return err
		}
		n, err := p.extents(ctx, mapper)
		if err != nil {
			return err
		}
		// One extent short of the whole drive: a mirror added later needs it, beside the data, for RAID metadata.
		_, err = p.lvm(ctx, "lvcreate", "--yes", "--name", LV, "--extents", strconv.Itoa(n-1), VG)
		return err
	})
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			rollback()
		}
	}()
	lvPath := "/dev/" + VG + "/" + LV
	run := func(name string, args ...string) (string, error) {
		out, err := p.Run.Run(ctx, name, args...)
		return strings.TrimSpace(string(out)), err
	}
	if _, err := run(Mkfs, "-q", "-F", "-m", "0", "-L", "squirrel-data", lvPath); err != nil {
		return nil, err
	}
	vol := make([]byte, 8)
	if _, err := rand.Read(vol); err != nil {
		return nil, err
	}
	st = &State{Unit: unitID, Volume: hex.EncodeToString(vol), Created: m.Added, Drives: []Member{m}}

	// Mount it privately (the helper has its own mount namespace), write the marker, and move what's in the data
	// directory onto it with the services that use it stopped.
	stopped, err := p.stopServices(ctx)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(p.TempDir, "squirrel-volume-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	if _, err := run(Mount, "-o", "noatime", lvPath, tmp); err != nil {
		return nil, err
	}
	err = p.fill(ctx, tmp, st)
	if _, uerr := run(Umount, tmp); err == nil {
		err = uerr
	}
	if err != nil {
		return nil, err
	}
	if err := p.saveState(st); err != nil {
		return nil, err
	}
	committed = true
	if err := clearDir(p.DataRoot); err != nil {
		return nil, fmt.Errorf("storage: the data was copied onto the drive, but clearing the old copy failed: %w", err)
	}
	// systemd mounts it, in the system's namespace, and the services that need it follow.
	if _, err := run(Systemctl, "start", Service); err != nil {
		return nil, err
	}
	for _, s := range stopped {
		if _, err := run(Systemctl, "start", "--no-block", s); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// preparable finds the drive at path in the listing, and checks it may be erased.
func (p *Pool) preparable(ctx context.Context, path string) (*Drive, error) {
	drives, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range drives {
		if drives[i].Path != path {
			continue
		}
		if !drives[i].Preparable() {
			return nil, fmt.Errorf("storage: %s can't be used: %s", path, strings.TrimSpace(drives[i].State+" "+drives[i].Detail))
		}
		return &drives[i], nil
	}
	return nil, fmt.Errorf("storage: no drive at %s", path)
}

// addMember erases the drive, encrypts it with the drive key, opens it and makes it an LVM physical volume, then
// calls join with its device to put it in the volume group. The rollback it returns undoes all of that (best effort),
// leaving the drive closed so it can be prepared again.
func (p *Pool) addMember(ctx context.Context, drive *Drive, unitID string, key []byte, join func(mapper string) error) (m Member, rollback func(), err error) {
	keyFile := filepath.Join(p.StateDir, KeyFile)
	if err := writeFile(keyFile, key, 0o400); err != nil {
		return m, nil, err
	}
	cipher, bits := p.Cipher()
	run := func(name string, args ...string) (string, error) {
		out, err := p.Run.Run(ctx, name, args...)
		return strings.TrimSpace(string(out)), err
	}
	if _, err := run(Wipefs, "--all", "--", drive.Path); err != nil {
		return m, nil, err
	}
	// The key is 256 random bits, so a slow key-derivation function adds nothing: PBKDF2 at its minimum keeps
	// unlocking quick, and within a Pi 3's memory (argon2's default wants up to 1 GiB).
	if _, err := run(Cryptsetup, "luksFormat", "--batch-mode", "--type", "luks2", "--cipher", cipher, "--key-size", strconv.Itoa(bits),
		"--pbkdf", "pbkdf2", "--pbkdf-force-iterations", "1000", "--label", labelStart+unitID, "--key-file", keyFile, "--", drive.Path); err != nil {
		return m, nil, err
	}
	uuid, err := run(Cryptsetup, "luksUUID", "--", drive.Path)
	if err != nil {
		return m, nil, err
	}
	m = Member{UUID: uuid, Model: drive.Model, Serial: drive.Serial, Size: drive.Size, Cipher: cipher, Added: time.Now().UTC().Truncate(time.Second)}
	mapper := "/dev/mapper/" + m.MapperName()
	joined := false
	rollback = func() {
		bg := context.WithoutCancel(ctx)
		if joined {
			_, _ = p.Run.Run(bg, LVM, "vgreduce", VG, mapper)
		}
		if st, _ := p.LoadState(); st == nil {
			_, _ = p.Run.Run(bg, LVM, "vgchange", "--activate", "n", VG) // a new pool: nothing else uses it
		}
		_, _ = p.Run.Run(bg, Cryptsetup, "close", m.MapperName())
	}
	if _, err := run(Cryptsetup, "open", "--key-file", keyFile, "--", drive.Path, m.MapperName()); err != nil {
		return m, nil, err
	}
	if _, err := p.lvm(ctx, "pvcreate", "--yes", mapper); err != nil {
		rollback()
		return m, nil, err
	}
	joined = true
	if err := join(mapper); err != nil {
		rollback()
		return m, nil, err
	}
	return m, rollback, nil
}

func (p *Pool) lvm(ctx context.Context, args ...string) (string, error) {
	out, err := p.Run.Run(ctx, LVM, args...)
	return strings.TrimSpace(string(out)), err
}

// lvmNumber runs an LVM report for one number.
func (p *Pool) lvmNumber(ctx context.Context, args ...string) (int64, error) {
	out, err := p.lvm(ctx, append(args, "--noheadings", "--nosuffix")...)
	if err != nil {
		return 0, err
	}
	// The number is the last line; warnings (a missing drive's, say) come before it.
	if i := strings.LastIndexByte(out, '\n'); i >= 0 {
		out = out[i+1:]
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(out), 64)
	if err != nil {
		return 0, fmt.Errorf("storage: lvm %s: %q isn't a number", args[0], out)
	}
	return int64(v), nil
}

// extents is a physical volume's size in extents.
func (p *Pool) extents(ctx context.Context, pv string) (int, error) {
	n, err := p.lvmNumber(ctx, "pvs", "-o", "pv_pe_count", pv)
	if n < 2 && err == nil {
		err = fmt.Errorf("storage: %s is too small", pv)
	}
	return int(n), err
}

// Errors from Add.
var (
	ErrNoPool      = errors.New("storage: this unit has no data pool yet")
	ErrNotMounted  = errors.New("storage: the data volume isn't up; add drives once it is")
	ErrMirrorSpace = errors.New("storage: a mirror grows by replacing both drives with bigger ones, not by adding one")
	ErrMirrored    = errors.New("storage: the pool is already a mirror")
	ErrTooSmall    = errors.New("storage: a mirror needs a drive at least as big as the data volume")
	ErrUnknownMode = errors.New("storage: choose more space or a mirror")
	ErrNotDegraded = errors.New("storage: no mirror drive is missing")
	luksOverhead   = int64(16 << 20) // LUKS2's header
	lvmOverhead    = int64(1 << 20)  // the physical volume's metadata
)

// Add erases the drive at path and adds it to the pool (S28): ModeLinear adds its space to the volume, online;
// ModeMirror turns the volume into a RAID1 mirror with a copy on the new drive, which syncs in the background.
func (p *Pool) Add(ctx context.Context, path, mode string, key []byte) (*State, error) {
	if !ValidDevice(path) {
		return nil, fmt.Errorf("storage: %q isn't a drive", path)
	}
	if mode != ModeLinear && mode != ModeMirror {
		return nil, ErrUnknownMode
	}
	st, err := p.LoadState()
	switch {
	case err != nil:
		return nil, err
	case st == nil:
		return nil, ErrNoPool
	case st.Mode == ModeMirror && mode == ModeLinear:
		return nil, ErrMirrorSpace
	case st.Mode == ModeMirror:
		return nil, ErrMirrored
	}
	if m, err := p.mounted(); err != nil {
		return nil, err
	} else if m == "" {
		return nil, ErrNotMounted
	}
	drive, err := p.preparable(ctx, path)
	if err != nil {
		return nil, err
	}
	lv := VG + "/" + LV
	if mode == ModeMirror {
		size, err := p.lvmNumber(ctx, "lvs", "--units", "b", "-o", "lv_size", lv)
		if err != nil {
			return nil, err
		}
		extent, err := p.lvmNumber(ctx, "vgs", "--units", "b", "-o", "vg_extent_size", VG)
		if err != nil {
			return nil, err
		}
		if drive.Size < size+2*extent+luksOverhead+lvmOverhead {
			return nil, ErrTooSmall
		}
	}
	m, rollback, err := p.addMember(ctx, drive, st.Unit, key, func(mapper string) error {
		if _, err := p.lvm(ctx, "vgextend", VG, mapper); err != nil {
			return err
		}
		if mode == ModeMirror {
			// The copy goes on the new drive; its metadata takes one extent there and one beside the data.
			_, err := p.lvm(ctx, "lvconvert", "--yes", "--type", "raid1", "--mirrors", "1", lv, mapper)
			return err
		}
		n, err := p.extents(ctx, mapper)
		if err != nil {
			return err
		}
		// On the new drive only, keeping one extent there in reserve, like the first.
		_, err = p.lvm(ctx, "lvextend", "--yes", "--extents", "+"+strconv.Itoa(n-1), lv, mapper)
		return err
	})
	if err != nil {
		return nil, err
	}
	if mode == ModeLinear {
		// Grow the filesystem online. It's mounted in the system's namespace, not the helper's: resize2fs must look
		// from there, or it would take it for unmounted.
		if _, err := p.Run.Run(ctx, Nsenter, "--target", "1", "--mount", "--", Resize2fs, "/dev/"+lv); err != nil {
			// The volume group has the drive and the volume has grown; only the filesystem hasn't. Keep the drive:
			// taking it back out would mean shrinking the volume.
			st.Drives = append(st.Drives, m)
			if serr := p.saveState(st); serr != nil {
				return nil, serr
			}
			return st, fmt.Errorf("storage: the drive was added, but growing the filesystem failed: %w", err)
		}
	}
	st.Drives = append(st.Drives, m)
	if mode == ModeMirror {
		st.Mode = ModeMirror
	}
	if err := p.saveState(st); err != nil {
		rollback()
		return nil, err
	}
	return st, nil
}

// AllowDegraded lets a mirror with a drive missing come up on the drive that's left (S28: only when the owner says
// so), then brings it up and starts the services again. It lasts until every drive is back.
func (p *Pool) AllowDegraded(ctx context.Context) error {
	st, err := p.LoadState()
	if err != nil {
		return err
	}
	if st == nil || st.Mode != ModeMirror {
		return ErrNotDegraded
	}
	missing := 0
	for _, m := range st.Drives {
		if _, err := p.findDrive(ctx, m.UUID, time.Time{}); err != nil {
			missing++
		}
	}
	if missing == 0 {
		return ErrNotDegraded
	}
	if missing == len(st.Drives) {
		return errors.New("storage: every drive of the mirror is missing")
	}
	st.Degraded = true
	if err := p.saveState(st); err != nil {
		return err
	}
	if _, err := p.Run.Run(ctx, Systemctl, "restart", Service); err != nil {
		return err
	}
	for _, s := range Services {
		if _, err := p.Run.Run(ctx, Systemctl, "start", "--no-block", s); err != nil {
			return err
		}
	}
	return nil
}

// Stop takes the volume down after a drive went missing from a running unit (S07, task 0022): stopping
// squirrel-storage.service stops the services that use it, then the volume is unmounted (in the system's namespace),
// the volume group deactivated and the drives closed, so they open afresh when they're back. Best effort: it reports
// the first failure but carries on.
func (p *Pool) Stop(ctx context.Context) error {
	st, err := p.LoadState()
	if err != nil || st == nil {
		return err
	}
	var first error
	try := func(name string, args ...string) {
		if _, err := p.Run.Run(ctx, name, args...); err != nil && first == nil {
			first = err
		}
	}
	try(Systemctl, "stop", Service)
	if m, _ := p.mounted(); m != "" {
		try(Nsenter, "--target", "1", "--mount", "--", Umount, p.DataRoot)
	}
	try(LVM, "vgchange", "--activate", "n", VG)
	for _, m := range st.Drives {
		if _, err := os.Stat("/dev/mapper/" + m.MapperName()); err == nil {
			try(Cryptsetup, "close", m.MapperName())
		}
	}
	return first
}

// Erase destroys the pool, for a factory reset that erases the data (task 0018): the volume comes down, each drive's
// encryption header is destroyed, which makes what's on it unreadable at once, and the drive is wiped; then the pool's
// record goes. A drive that isn't connected can't be erased: it reports which, and its data stays readable with the
// unit key.
func (p *Pool) Erase(ctx context.Context) error {
	st, err := p.LoadState()
	if err != nil || st == nil {
		return err
	}
	if err := p.Stop(ctx); err != nil {
		return fmt.Errorf("storage: taking the volume down: %w", err)
	}
	var missing []string
	for _, m := range st.Drives {
		dev, err := p.findDrive(ctx, m.UUID, time.Time{})
		if err != nil {
			missing = append(missing, m.Describe())
			continue
		}
		if _, err := p.Run.Run(ctx, Cryptsetup, "erase", "--batch-mode", dev); err != nil {
			return err
		}
		if _, err := p.Run.Run(ctx, Wipefs, "--all", "--", dev); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(p.StateDir, StateFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("storage: not connected, so not erased: %s", strings.Join(missing, ", "))
	}
	return nil
}

// Start brings the volume up again (squirrel-storage.service), once its drives are back.
func (p *Pool) Start(ctx context.Context) error {
	_, err := p.Run.Run(ctx, Systemctl, "start", Service)
	return err
}

func (p *Pool) fill(ctx context.Context, root string, st *State) error {
	marker, err := json.MarshalIndent(struct {
		Unit    string    `json:"unit"`
		Volume  string    `json:"volume"`
		Created time.Time `json:"created"`
	}{st.Unit, st.Volume, st.Created}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, Marker), append(marker, '\n'), 0o644); err != nil {
		return err
	}
	entries, err := os.ReadDir(p.DataRoot)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(p.DataRoot, 0o755)
	}
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	// cp -a keeps owners, modes, times, hard links, ACLs and extended attributes.
	_, err = p.Run.Run(ctx, Cp, "-a", "--", p.DataRoot+"/.", root+"/")
	return err
}

func clearDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (p *Pool) stopServices(ctx context.Context) ([]string, error) {
	var stopped []string
	for _, s := range Services {
		out, _ := p.Run.Run(ctx, Systemctl, "is-active", "--", s)
		if strings.TrimSpace(string(out)) != "active" {
			continue
		}
		if _, err := p.Run.Run(ctx, Systemctl, "stop", "--", s); err != nil {
			return nil, err
		}
		stopped = append(stopped, s)
	}
	return stopped, nil
}

// mounted returns what's mounted at the data directory, or "".
func (p *Pool) mounted() (string, error) {
	data, err := os.ReadFile(p.MountInfo)
	if err != nil {
		return "", err
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		// id parent major:minor root mountpoint options [optional...] - fstype source superoptions
		f := strings.Fields(sc.Text())
		if len(f) < 5 || unescapeMount(f[4]) != p.DataRoot {
			continue
		}
		for i, x := range f {
			if x == "-" && i+2 < len(f) {
				return unescapeMount(f[i+2]), nil
			}
		}
		return "a volume", nil
	}
	return "", sc.Err()
}

func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// MissingError lists pool drives that aren't attached.
type MissingError struct {
	Drives []Member
	Mirror bool // the rest of a mirror could carry on, if the owner agrees
}

func (e *MissingError) Error() string {
	var names []string
	for _, m := range e.Drives {
		names = append(names, m.Describe())
	}
	msg := "storage: drive missing: " + strings.Join(names, ", ") + " (the data volume stays offline until it's back"
	if e.Mirror {
		msg += ", or until you let the mirror carry on without it, in the dashboard"
	}
	return msg + ")"
}

// Describe names a drive for people.
func (m Member) Describe() string {
	switch {
	case m.Model != "" && m.Serial != "":
		return m.Model + " (" + m.Serial + ")"
	case m.Model != "":
		return m.Model
	}
	return m.UUID
}

// Up brings the pool online (squirrel-storage.service, at boot): it unlocks every drive, activates the volume group
// only if all of them are there (never degraded on its own, S07, S28), checks the volume marker, and mounts the
// volume. It's idempotent.
func (p *Pool) Up(ctx context.Context) error {
	st, err := p.LoadState()
	if err != nil {
		return err
	}
	if st == nil {
		return errors.New("storage: this unit has no data pool")
	}
	keyFile := filepath.Join(p.StateDir, KeyFile)
	deadline := time.Now().Add(p.Wait)
	var missing []Member
	for _, m := range st.Drives {
		dev, err := p.findDrive(ctx, m.UUID, deadline)
		if err != nil {
			missing = append(missing, m)
			continue
		}
		if _, err := os.Stat("/dev/mapper/" + m.MapperName()); err == nil {
			continue // already unlocked
		}
		if _, err := p.Run.Run(ctx, Cryptsetup, "open", "--key-file", keyFile, "--", dev, m.MapperName()); err != nil {
			return err
		}
	}
	mode := "complete"
	switch {
	case len(missing) > 0 && st.Mode == ModeMirror && st.Degraded && len(missing) < len(st.Drives):
		mode = "degraded" // the owner agreed
	case len(missing) > 0:
		return &MissingError{Drives: missing, Mirror: st.Mode == ModeMirror}
	}
	if _, err := p.Run.Run(ctx, LVM, "vgchange", "--activate", "y", "--activationmode", mode, VG); err != nil {
		return err
	}
	if len(missing) == 0 && st.Degraded {
		// Every drive is back: the mirror catches the returned one up, and the permission ends.
		if _, err := p.lvm(ctx, "lvchange", "--refresh", VG+"/"+LV); err != nil {
			return err
		}
		st.Degraded = false
		if err := p.saveState(st); err != nil {
			return err
		}
	}
	if m, err := p.mounted(); err != nil {
		return err
	} else if m != "" {
		return p.checkMarker(st)
	}
	if err := os.MkdirAll(p.DataRoot, 0o755); err != nil {
		return err
	}
	if _, err := p.Run.Run(ctx, Mount, "-o", "noatime", "/dev/"+VG+"/"+LV, p.DataRoot); err != nil {
		return err
	}
	if err := p.checkMarker(st); err != nil {
		_, _ = p.Run.Run(ctx, Umount, p.DataRoot)
		return err
	}
	return nil
}

// blkidUUID finds the device holding a LUKS UUID by reading the drives, not blkid's cache: the cache can name a
// device that's since gone, or become another drive (one USB drive pulled, another plugged in under its name).
func (p *Pool) blkidUUID(ctx context.Context, uuid string) ([]byte, error) {
	return p.Run.Run(ctx, Blkid, "--cache-file", "/dev/null", "--uuid", uuid)
}

func (p *Pool) findDrive(ctx context.Context, uuid string, deadline time.Time) (string, error) {
	for {
		out, err := p.blkidUUID(ctx, uuid)
		if dev := strings.TrimSpace(string(out)); err == nil && dev != "" {
			return dev, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("storage: no drive with UUID %s", uuid)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (p *Pool) checkMarker(st *State) error {
	data, err := os.ReadFile(p.SystemRoot + filepath.Join(p.DataRoot, Marker))
	if err != nil {
		return fmt.Errorf("storage: the data volume has no marker: %w", err)
	}
	var m struct{ Unit, Volume string }
	if err := json.Unmarshal(data, &m); err != nil || m.Unit != st.Unit || m.Volume != st.Volume {
		return fmt.Errorf("storage: the mounted volume isn't this unit's (marker %s/%s, want %s/%s)", m.Unit, m.Volume, st.Unit, st.Volume)
	}
	return nil
}

// Status is the pool's state for the dashboard.
type Status struct {
	Prepared bool           `json:"prepared"`
	Mounted  bool           `json:"mounted"`
	Volume   string         `json:"volume,omitempty"`
	Drives   []MemberStatus `json:"drives,omitempty"`
	Size     int64          `json:"size,omitempty"`
	Free     int64          `json:"free,omitempty"`
	Problem  string         `json:"problem,omitempty"`
	Mode     string         `json:"mode,omitempty"`
	Degraded bool           `json:"degraded,omitempty"`
	// Synced is how much of a mirror's copy is up to date, in percent (100 when it's whole).
	Synced float64 `json:"synced,omitempty"`
	// Replacing is a drive replacement under way, and Moved how much of a linear pool's data is off the old drive,
	// in percent.
	Replacing *Replacement `json:"replacing,omitempty"`
	Moved     float64      `json:"moved,omitempty"`
}

// Leaving reports whether the member is the drive being replaced.
func (s *Status) Leaving(uuid string) bool { return s.Replacing != nil && s.Replacing.Old == uuid }

// CanDegrade reports whether the owner may start a mirror without its missing drive.
func (s *Status) CanDegrade() bool {
	if s.Mode != ModeMirror || s.Degraded {
		return false
	}
	missing := 0
	for _, d := range s.Drives {
		if !d.Present {
			missing++
		}
	}
	return missing > 0 && missing < len(s.Drives)
}

// MemberStatus is one pool drive's state.
type MemberStatus struct {
	Member
	Present bool   `json:"present"`
	Device  string `json:"device,omitempty"`
}

// Status reports the pool's drives, whether its volume is mounted, and its space.
func (p *Pool) Status(ctx context.Context) (*Status, error) {
	st, err := p.LoadState()
	if err != nil || st == nil {
		return &Status{}, err
	}
	s := &Status{Prepared: true, Volume: st.Volume, Mode: st.Mode, Degraded: st.Degraded, Replacing: st.Replacing}
	missing := ""
	for _, m := range st.Drives {
		ms := MemberStatus{Member: m}
		if dev, err := p.findDrive(ctx, m.UUID, time.Time{}); err == nil {
			ms.Present, ms.Device = true, dev
		} else {
			missing = m.Describe()
			s.Problem = "a drive is missing: " + missing
		}
		s.Drives = append(s.Drives, ms)
	}
	if mounted, err := p.mounted(); err == nil && mounted != "" {
		if s.Problem != "" && st.Degraded {
			s.Problem = "the mirror is running on one drive, without " + missing
		}
		if err := p.checkMarker(st); err != nil {
			s.Problem = err.Error()
		} else {
			s.Mounted = true
			if st.Mode == ModeMirror {
				if v, err := p.lvmNumber(ctx, "lvs", "-o", "copy_percent", VG+"/"+LV); err == nil {
					s.Synced = float64(v)
				}
			} else if st.Replacing != nil {
				if v, err := p.lvmNumber(ctx, "lvs", "-a", "-o", "copy_percent", "--select", "lv_name=~^pvmove", VG); err == nil {
					s.Moved = float64(v)
				}
			}
			var fs syscall.Statfs_t
			if syscall.Statfs(p.SystemRoot+p.DataRoot, &fs) == nil {
				s.Size, s.Free = int64(fs.Blocks)*int64(fs.Bsize), int64(fs.Bavail)*int64(fs.Bsize)
			}
		}
	} else if s.Problem == "" {
		s.Problem = "the data volume isn't mounted"
	}
	return s, nil
}
