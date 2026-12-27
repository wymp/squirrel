package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// replaceAnswers answers for a pool whose drives in present are connected; more overrides by command prefix.
func replaceAnswers(present map[string]bool, more map[string]string) func(string) (string, error) {
	return func(cmd string) (string, error) {
		for prefix, out := range more {
			if strings.HasPrefix(cmd, prefix) {
				return out, nil
			}
		}
		if strings.HasPrefix(cmd, Blkid+" --cache-file /dev/null --uuid ") {
			uuid := strings.TrimPrefix(cmd, Blkid+" --cache-file /dev/null --uuid ")
			if present[uuid] {
				return "/dev/" + uuid + "\n", nil
			}
			return "", errors.New("exit status 2")
		}
		return addAnswers("999000000000")(cmd)
	}
}

func (f *fakeRun) ranContaining(parts ...string) bool {
	for _, c := range f.calls {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(c, p)
		}
		if all {
			return true
		}
	}
	return false
}

const (
	oldPV = "/dev/mapper/squirrel-uu-1"
	newPV = "/dev/mapper/squirrel-uu-2"
)

func TestReplaceLinear(t *testing.T) {
	ctx := context.Background()
	present := map[string]bool{"uu-1": true}
	more := map[string]string{LVM + " pvs -o pv_pe_alloc_count " + oldPV: "  1000\n"}
	f := &fakeRun{answer: replaceAnswers(present, more)}
	p := pooled(t, f, ModeLinear)
	st, err := p.Replace(ctx, "uu-1", "/dev/sda", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Drives) != 2 || st.Replacing == nil || st.Replacing.Old != "uu-1" || st.Replacing.New != "uu-2" {
		t.Errorf("state %+v", st)
	}
	if !f.ran(LVM+" vgextend squirrel "+newPV) || !f.ranContaining(SystemdRun+" --unit "+MoveUnit, "-- "+LVM+" pvmove "+oldPV+" "+newPV) {
		t.Errorf("ran:\n%s", strings.Join(f.calls, "\n"))
	}
	if _, err := p.Replace(ctx, "uu-1", "/dev/sdb", make([]byte, 32)); !errors.Is(err, ErrReplacing) {
		t.Errorf("a second replacement: %v", err)
	}

	// While pvmove runs, nothing happens.
	more[Systemctl+" is-active -- "+MoveUnit] = "active\n"
	f.calls = nil
	if done, err := p.Continue(ctx); done || err != nil || f.ran(LVM+" vgreduce") {
		t.Errorf("while moving: %v %v", done, err)
	}
	// Interrupted by a restart: picked up again.
	more[Systemctl+" is-active -- "+MoveUnit] = "inactive\n"
	more[LVM+" lvs -a --noheadings -o lv_name squirrel"] = "  data\n  [pvmove0]\n"
	f.calls = nil
	if done, err := p.Continue(ctx); done || err != nil || !f.ranContaining(SystemdRun, LVM+" pvmove") || f.ranContaining(LVM+" pvmove "+oldPV) {
		t.Errorf("resume: %v %v\n%s", done, err, strings.Join(f.calls, "\n"))
	}
	// Done: the old drive leaves, and the new one's spare space goes to the volume.
	more[LVM+" pvs -o pv_pe_alloc_count "+oldPV] = "  0\n"
	more[LVM+" pvs -o pv_pe_alloc_count "+newPV] = "  50\n"
	f.calls = nil
	if done, err := p.Continue(ctx); !done || err != nil {
		t.Fatalf("finish: %v %v", done, err)
	}
	for _, want := range []string{
		LVM + " vgreduce squirrel " + oldPV,
		LVM + " pvremove --yes " + oldPV,
		Cryptsetup + " close squirrel-uu-1",
		LVM + " lvextend --yes --extents +48 squirrel/data " + newPV,
		Nsenter + " --target 1 --mount -- " + Resize2fs + " /dev/squirrel/data",
	} {
		if !f.ran(want) {
			t.Errorf("didn't run %s\nran:\n%s", want, strings.Join(f.calls, "\n"))
		}
	}
	if st, _ := p.LoadState(); len(st.Drives) != 1 || st.Drives[0].UUID != "uu-2" || st.Replacing != nil {
		t.Errorf("after: %+v", st)
	}
	if done, err := p.Continue(ctx); !done || err != nil {
		t.Errorf("nothing left: %v %v", done, err)
	}
}

func TestReplaceRefusals(t *testing.T) {
	ctx := context.Background()
	present := map[string]bool{}
	more := map[string]string{LVM + " pvs -o pv_pe_alloc_count " + oldPV: "  1000000\n"}
	f := &fakeRun{answer: replaceAnswers(present, more)}
	p := pooled(t, f, ModeLinear)
	if _, err := p.Replace(ctx, "uu-1", "/dev/sda", nil); !errors.Is(err, ErrLost) {
		t.Errorf("a linear pool's missing drive: %v", err)
	}
	present["uu-1"] = true
	if _, err := p.Replace(ctx, "uu-9", "/dev/sda", nil); !errors.Is(err, ErrUnknownMember) {
		t.Errorf("not a member: %v", err)
	}
	// 1,000,000 extents of 4 MiB don't fit on 2 TB.
	if _, err := p.Replace(ctx, "uu-1", "/dev/sda", nil); !errors.Is(err, ErrReplaceTooSmall) || f.ran(Wipefs) {
		t.Errorf("too small: %v", err)
	}
	if _, err := p.Replace(ctx, "uu-1", "/dev/sdc", nil); err == nil {
		t.Error("replaced with a mounted drive")
	}
}

func TestReplaceMirror(t *testing.T) {
	ctx := context.Background()
	// The missing half: rebuilt on the new drive at once, and the missing drive leaves.
	present := map[string]bool{"uu-0": true}
	// With a drive missing, LVM warns before each answer.
	more := map[string]string{LVM + " vgs --units b -o vg_extent_size": "  WARNING: Couldn't find device with uuid 3eiSF3.\n  4194304\n"}
	f := &fakeRun{answer: replaceAnswers(present, more)}
	p := pooled(t, f, ModeMirror)
	st, _ := p.LoadState()
	st.Drives = append(st.Drives, Member{UUID: "uu-0"})
	st.Degraded = true
	p.saveState(st)
	st, err := p.Replace(ctx, "uu-1", "/dev/sda", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if !f.ran(LVM+" lvconvert --yes --repair squirrel/data "+newPV) || !f.ran(LVM+" vgreduce --removemissing squirrel") {
		t.Errorf("ran:\n%s", strings.Join(f.calls, "\n"))
	}
	if len(st.Drives) != 2 || st.Drives[0].UUID != "uu-0" || st.Drives[1].UUID != "uu-2" || st.Degraded || st.Replacing != nil {
		t.Errorf("state %+v", st)
	}

	// A half that's there: a third copy first, and the old one goes once it's in step.
	present = map[string]bool{"uu-0": true, "uu-1": true}
	f = &fakeRun{answer: replaceAnswers(present, more)}
	p = pooled(t, f, ModeMirror)
	st, _ = p.LoadState()
	st.Drives = append(st.Drives, Member{UUID: "uu-0"})
	p.saveState(st)
	if st, err = p.Replace(ctx, "uu-1", "/dev/sda", make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	if !f.ran(LVM+" lvconvert --yes --type raid1 --mirrors 2 squirrel/data "+newPV) || st.Replacing == nil || len(st.Drives) != 3 {
		t.Errorf("state %+v\nran:\n%s", st, strings.Join(f.calls, "\n"))
	}
	more[LVM+" lvs -o copy_percent squirrel/data"] = "  57.10\n"
	if done, err := p.Continue(ctx); done || err != nil || f.ran(LVM+" lvconvert --yes --mirrors 1") {
		t.Errorf("syncing: %v %v", done, err)
	}
	more[LVM+" lvs -o copy_percent squirrel/data"] = "  100.00\n"
	if done, err := p.Continue(ctx); !done || err != nil {
		t.Fatalf("synced: %v %v", done, err)
	}
	if !f.ran(LVM+" lvconvert --yes --mirrors 1 squirrel/data "+oldPV) || !f.ran(LVM+" vgreduce squirrel "+oldPV) || f.ran(LVM+" lvextend") {
		t.Errorf("ran:\n%s", strings.Join(f.calls, "\n"))
	}
	if st, _ := p.LoadState(); len(st.Drives) != 2 || st.Replacing != nil || st.Mode != ModeMirror {
		t.Errorf("after: %+v", st)
	}

	// A copy across two drives: the other one, emptied, leaves with the old one.
	f = &fakeRun{answer: replaceAnswers(map[string]bool{"uu-0": true, "uu-1": true, "uu-5": true}, more)}
	p = pooled(t, f, ModeMirror)
	st, _ = p.LoadState()
	st.Drives = append(st.Drives, Member{UUID: "uu-5"}, Member{UUID: "uu-0"})
	p.saveState(st)
	if _, err := p.Replace(ctx, "uu-1", "/dev/sda", make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	more[LVM+" pvs -o pv_pe_alloc_count /dev/mapper/squirrel-uu-5"] = "  0\n"
	more[LVM+" pvs -o pv_pe_alloc_count /dev/mapper/squirrel-uu-0"] = "  200\n"
	if done, err := p.Continue(ctx); !done || err != nil {
		t.Fatalf("synced: %v %v", done, err)
	}
	if st, _ := p.LoadState(); len(st.Drives) != 2 || st.Drives[0].UUID != "uu-0" || st.Drives[1].UUID != "uu-2" ||
		!f.ran(LVM+" vgreduce squirrel /dev/mapper/squirrel-uu-5") || !f.ran(Cryptsetup+" close squirrel-uu-5") {
		t.Errorf("after: %+v\nran:\n%s", st, strings.Join(f.calls, "\n"))
	}
}
