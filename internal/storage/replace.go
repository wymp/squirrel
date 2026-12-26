package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Replacement is a drive replacement under way (task 0058): the new drive is in the pool, and the old one leaves
// once the data is off it. The storage reconciler moves it along (Pool.Continue).
type Replacement struct {
	Old     string    `json:"old"` // the leaving member's UUID
	New     string    `json:"new"`
	Started time.Time `json:"started"`
}

// MoveUnit is the transient systemd unit that moves a linear pool's data off a drive: it takes hours on a big drive,
// longer than any helper call, and systemd keeps it going after the call returns.
const (
	MoveUnit   = "squirrel-drive-move"
	SystemdRun = "/usr/bin/systemd-run"
)

// Errors from Replace.
var (
	ErrReplacing       = errors.New("storage: a drive is already being replaced; wait until it's done")
	ErrUnknownMember   = errors.New("storage: that drive isn't in the pool")
	ErrLost            = errors.New("storage: that drive is gone, and without a mirror its data went with it; start a new pool on a new drive and restore from a backup")
	ErrReplaceTooSmall = errors.New("storage: the new drive is too small to hold what's on the old one")
)

// Replace erases the drive at path and puts it in the place of the pool member old (S28):
//   - half of a mirror that's missing: the mirror rebuilds its copy on the new drive (in the background), and the
//     missing drive leaves the pool at once;
//   - half of a mirror that's there: the new drive becomes a third copy, and the old one leaves once that's in step,
//     so the mirror never runs on one copy;
//   - a drive of a linear pool: its data moves onto the new drive (MoveUnit), and it leaves when that's done.
//
// A missing drive of a linear pool can't be replaced: its data is gone (ErrLost).
func (p *Pool) Replace(ctx context.Context, old, path string, key []byte) (*State, error) {
	if !ValidDevice(path) {
		return nil, fmt.Errorf("storage: %q isn't a drive", path)
	}
	st, err := p.LoadState()
	switch {
	case err != nil:
		return nil, err
	case st == nil:
		return nil, ErrNoPool
	case st.Replacing != nil:
		return nil, ErrReplacing
	}
	if m, err := p.mounted(); err != nil {
		return nil, err
	} else if m == "" {
		return nil, ErrNotMounted
	}
	i := slices.IndexFunc(st.Drives, func(m Member) bool { return m.UUID == old })
	if i < 0 {
		return nil, ErrUnknownMember
	}
	leaving := st.Drives[i]
	_, ferr := p.findDrive(ctx, old, time.Time{})
	present := ferr == nil
	if !present && st.Mode != ModeMirror {
		return nil, ErrLost
	}
	drive, err := p.preparable(ctx, path)
	if err != nil {
		return nil, err
	}

	lv, oldPV := VG+"/"+LV, "/dev/mapper/"+leaving.MapperName()
	extent, err := p.lvmNumber(ctx, "vgs", "--units", "b", "-o", "vg_extent_size", VG)
	if err != nil {
		return nil, err
	}
	var need int64
	if st.Mode == ModeMirror {
		// A whole copy, its metadata extent, and the reserve.
		size, err := p.lvmNumber(ctx, "lvs", "--units", "b", "-o", "lv_size", lv)
		if err != nil {
			return nil, err
		}
		need = size + 2*extent
	} else {
		// What's on the old drive, and the reserve.
		used, err := p.lvmNumber(ctx, "pvs", "-o", "pv_pe_alloc_count", oldPV)
		if err != nil {
			return nil, err
		}
		need = (used + 1) * extent
	}
	if drive.Size < need+luksOverhead+lvmOverhead {
		return nil, ErrReplaceTooSmall
	}

	m, rollback, err := p.addMember(ctx, drive, st.Unit, key, func(mapper string) error {
		if _, err := p.lvm(ctx, "vgextend", VG, mapper); err != nil {
			return err
		}
		switch {
		case !present:
			if _, err := p.lvm(ctx, "lvconvert", "--yes", "--repair", lv, mapper); err != nil {
				return err
			}
			_, err := p.lvm(ctx, "vgreduce", "--removemissing", VG)
			return err
		case st.Mode == ModeMirror:
			_, err := p.lvm(ctx, "lvconvert", "--yes", "--type", "raid1", "--mirrors", "2", lv, mapper)
			return err
		default:
			return p.startMove(ctx, oldPV, mapper)
		}
	})
	if err != nil {
		return nil, err
	}
	st.Drives = append(st.Drives, m)
	if present {
		st.Replacing = &Replacement{Old: old, New: m.UUID, Started: time.Now().UTC().Truncate(time.Second)}
	} else {
		st.Drives = slices.Delete(st.Drives, i, i+1)
		st.Degraded = false
	}
	if err := p.saveState(st); err != nil {
		rollback()
		return nil, err
	}
	return st, nil
}

// startMove runs pvmove under systemd: with args (the old and new physical volumes) to start a move, without to pick
// up one that was interrupted.
func (p *Pool) startMove(ctx context.Context, args ...string) error {
	run := []string{"--unit", MoveUnit, "--quiet"}
	if _, err := os.Stat("/run/udev/control"); err != nil {
		run = append(run, "--setenv", "DM_DISABLE_UDEV=1") // as the helper's own commands get it
	}
	_, err := p.Run.Run(ctx, SystemdRun, append(append(run, "--", LVM, "pvmove"), args...)...)
	return err
}

// Continue moves a replacement along, once the data is off the old drive: the old drive leaves the pool and is
// closed, and the space a bigger new drive adds goes to the volume. It reports whether no replacement is left.
func (p *Pool) Continue(ctx context.Context) (done bool, err error) {
	st, err := p.LoadState()
	if err != nil || st == nil || st.Replacing == nil {
		return true, err
	}
	r := st.Replacing
	i := slices.IndexFunc(st.Drives, func(m Member) bool { return m.UUID == r.Old })
	if i < 0 {
		st.Replacing = nil
		return true, p.saveState(st)
	}
	leaving := st.Drives[i]
	lv, oldPV, newPV := VG+"/"+LV, "/dev/mapper/"+leaving.MapperName(), "/dev/mapper/"+labelStart+r.New
	if st.Mode == ModeMirror {
		synced, err := p.lvmNumber(ctx, "lvs", "-o", "copy_percent", lv)
		if err != nil || synced < 100 {
			return false, err
		}
		if _, err := p.lvm(ctx, "lvconvert", "--yes", "--mirrors", "1", lv, oldPV); err != nil {
			return false, err
		}
	} else {
		out, _ := p.Run.Run(ctx, Systemctl, "is-active", "--", MoveUnit)
		switch strings.TrimSpace(string(out)) {
		case "active", "activating":
			return false, nil
		case "failed":
			_, _ = p.Run.Run(ctx, Systemctl, "reset-failed", "--", MoveUnit)
			return false, fmt.Errorf("storage: moving the data off %s failed (journalctl -u %s); trying again", leaving.Describe(), MoveUnit)
		}
		used, err := p.lvmNumber(ctx, "pvs", "-o", "pv_pe_alloc_count", oldPV)
		if err != nil {
			return false, err
		}
		if used > 0 {
			// Interrupted, by a restart: pick it up again, or start again if it never got going.
			lvs, _ := p.lvm(ctx, "lvs", "-a", "--noheadings", "-o", "lv_name", VG)
			if strings.Contains(lvs, "pvmove") {
				return false, p.startMove(ctx)
			}
			return false, p.startMove(ctx, oldPV, newPV)
		}
	}

	gone := []Member{leaving}
	if st.Mode == ModeMirror {
		// A copy that spanned the old drive and another (space added before the mirror) leaves that other drive
		// empty: it goes too.
		for _, m := range st.Drives {
			if m.UUID == leaving.UUID || m.UUID == r.New {
				continue
			}
			if used, err := p.lvmNumber(ctx, "pvs", "-o", "pv_pe_alloc_count", "/dev/mapper/"+m.MapperName()); err == nil && used == 0 {
				gone = append(gone, m)
			}
		}
	}
	for _, m := range gone {
		pv := "/dev/mapper/" + m.MapperName()
		if _, err := p.lvm(ctx, "vgreduce", VG, pv); err != nil {
			return false, err
		}
		_, _ = p.lvm(ctx, "pvremove", "--yes", pv)
		_, _ = p.Run.Run(ctx, Cryptsetup, "close", m.MapperName())
		st.Drives = slices.DeleteFunc(st.Drives, func(d Member) bool { return d.UUID == m.UUID })
	}
	st.Replacing = nil
	if err := p.saveState(st); err != nil {
		return false, err
	}
	if st.Mode == ModeMirror {
		return true, nil
	}
	// A bigger new drive: the rest of it goes to the volume, keeping the reserve extent.
	total, err := p.extents(ctx, newPV)
	if err != nil {
		return true, err
	}
	used, err := p.lvmNumber(ctx, "pvs", "-o", "pv_pe_alloc_count", newPV)
	if err != nil {
		return true, err
	}
	if spare := int64(total) - used - 1; spare > 0 {
		if _, err := p.lvm(ctx, "lvextend", "--yes", "--extents", "+"+strconv.FormatInt(spare, 10), lv, newPV); err != nil {
			return true, err
		}
		if _, err := p.Run.Run(ctx, Nsenter, "--target", "1", "--mount", "--", Resize2fs, "/dev/"+lv); err != nil {
			return true, fmt.Errorf("storage: the drive was replaced, but growing the filesystem failed: %w", err)
		}
	}
	return true, nil
}
