package offcopy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/restic"
	"github.com/wymp/squirrel/internal/storage"
)

const drive = "0f0e0d0c-0b0a-4908-8706-050403020100"

func TestRunJobReal(t *testing.T) {
	bin := os.Getenv("SQUIRREL_RESTIC")
	if bin == "" {
		t.Skip("set SQUIRREL_RESTIC")
	}
	ctx := context.Background()
	dir := t.TempDir()
	rr := &restic.Runner{Binary: bin, CacheDir: filepath.Join(dir, "cache")}
	repos, dest := filepath.Join(dir, "restic"), filepath.Join(dir, "usb")
	data := filepath.Join(dir, "data")
	os.MkdirAll(data, 0o755)
	os.WriteFile(filepath.Join(data, "f"), []byte("hello"), 0o644)
	hub := restic.Repo{Location: filepath.Join(repos, "this-unit"), Password: "hub-pw"}
	if err := rr.Init(ctx, hub); err != nil {
		t.Fatal(err)
	}
	if _, err := rr.Backup(ctx, hub, restic.BackupOptions{Paths: []string{data}, Host: "hub"}); err != nil {
		t.Fatal(err)
	}
	job := Job{Drive: drive, Sources: []JobSource{{ID: "this-unit", Name: "This unit", Password: "hub-pw"}, {ID: "laptop-aaaaaa", Name: "Laptop", Password: "x"}}}
	jobFile, statusFile := filepath.Join(dir, "job.json"), filepath.Join(dir, "status.json")
	writeJSON(t, jobFile, job)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	r := &Runner{Restic: rr, Repos: repos, Dest: dest, Now: func() time.Time { return now }}

	// The laptop hasn't backed up yet: the copy fails for it alone.
	st, err := RunJob(ctx, r, jobFile, statusFile)
	if err == nil || st.State != Failed || !st.Repos[0].Done || st.Repos[0].Snapshots != 1 || !strings.Contains(st.Repos[1].Err, "nothing backed up") || !st.LastOK.IsZero() {
		t.Fatalf("%v %+v", err, st)
	}
	// Without it, done; a second copy adds the new snapshot.
	job.Sources = job.Sources[:1]
	writeJSON(t, jobFile, job)
	if st, err := RunJob(ctx, r, jobFile, statusFile); err != nil || st.State != Done || !st.LastOK.Equal(now) || !st.Drives[drive].Equal(now) {
		t.Fatalf("%v %+v", err, st)
	}
	if _, err := rr.Backup(ctx, hub, restic.BackupOptions{Paths: []string{data}, Host: "hub"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	st, err = RunJob(ctx, r, jobFile, statusFile)
	if err != nil || st.Repos[0].Snapshots != 2 {
		t.Fatalf("%v %+v", err, st)
	}
	// The copy opens on its own with the repository's password.
	if snaps, err := rr.Snapshots(ctx, restic.Repo{Location: filepath.Join(dest, "this-unit"), Password: "hub-pw"}); err != nil || len(snaps) != 2 {
		t.Errorf("%d snapshots on the copy, %v", len(snaps), err)
	}
	if got, _ := ReadStatus(statusFile); got == nil || got.State != Done || !got.LastOK.Equal(now) {
		t.Errorf("status file: %+v", got)
	}
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, _ := json.Marshal(v)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

type fakeServices struct {
	running bool
	started []string
}

func (f *fakeServices) Start(_ context.Context, unit string) error {
	f.started = append(f.started, unit)
	return nil
}
func (f *fakeServices) Running(context.Context, string) (bool, error) { return f.running, nil }

type secrets map[string]string

func (s secrets) Get(n string) (string, bool) { v, ok := s[n]; return v, ok }

func TestManager(t *testing.T) {
	dir := t.TempDir()
	doc := config.Default("squirrel-0a1b2c3d")
	svc := &fakeServices{}
	m := &Manager{Config: func() *config.Document { return doc }, Secrets: secrets{config.SourceRepoSecret("laptop-aaaaaa"): "lp", config.SourceRepoSecret("old-bbbbbb"): "op"},
		Services: svc, JobFile: filepath.Join(dir, "job.json"), StatusFile: filepath.Join(dir, "status.json")}
	ctx := context.Background()
	if err := m.Start(ctx, drive); err != ErrNotTarget {
		t.Errorf("not a target: %v", err)
	}
	doc.Capabilities.BackupTarget = true
	if err := m.Start(ctx, drive); err != ErrNothing {
		t.Errorf("no sources: %v", err)
	}
	doc.Target.Sources = []config.Source{{ID: "laptop-aaaaaa", Name: "Laptop", Kind: config.SourceClient}, {ID: "old-bbbbbb", Name: "Old", Kind: config.SourceClient, Revoked: true}}
	if err := m.Start(ctx, "../x"); err == nil {
		t.Error("started with a bad drive")
	}
	if err := m.Start(ctx, drive); err != nil || len(svc.started) != 1 || svc.started[0] != Unit {
		t.Fatalf("%v %v", err, svc.started)
	}
	job, err := ReadJob(m.JobFile)
	if err != nil || job.Drive != drive || len(job.Sources) != 2 || job.Sources[1].Password != "op" {
		t.Errorf("job %+v %v", job, err)
	}
	if fi, _ := os.Stat(m.JobFile); fi.Mode().Perm() != 0o640 {
		t.Errorf("job file mode %v", fi.Mode().Perm())
	}
	svc.running = true
	if err := m.Start(ctx, drive); err != ErrBusy {
		t.Errorf("while running: %v", err)
	}
	if st, err := m.Status(); st != nil || err != nil {
		t.Errorf("status before any copy: %+v %v", st, err)
	}
}

func TestAttachFailed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	ok := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := writeStatus(path, &Status{State: Done, LastOK: ok, Drives: map[string]time.Time{"u1": ok}}); err != nil {
		t.Fatal(err)
	}
	if err := AttachFailed(path, "u1", storage.ErrCopyMissing, ok.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStatus(path)
	if err != nil || st.State != Failed || !st.LastOK.Equal(ok) || !st.Drives["u1"].Equal(ok) ||
		st.Err != "the copy drive wasn't plugged in; plug it in and copy again" {
		t.Errorf("%+v %v", st, err)
	}
}
