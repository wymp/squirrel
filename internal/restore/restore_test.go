package restore

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/restic"
)

type fakeServices struct {
	running bool
	started []string
}

func (f *fakeServices) Start(_ context.Context, unit string) error {
	f.started = append(f.started, unit)
	return nil
}

func (f *fakeServices) Running(context.Context, string) (bool, error) { return f.running, nil }

func TestCleanRel(t *testing.T) {
	for in, want := range map[string]string{"": "/", "/": "/", "/a": "/a", "/a b/c": "/a b/c"} {
		if got, err := CleanRel(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"a", "/a/", "/a/../b", "/./a", "//a", "/a\x00"} {
		if _, err := CleanRel(bad); !errors.Is(err, ErrBadPath) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTarget(t *testing.T) {
	dir := t.TempDir()
	j := &Job{Live: dir, Folder: "Restored 2026-12-20 0230"}
	got, err := j.target()
	if err != nil || got != filepath.Join(dir, "Restored 2026-12-20 0230") {
		t.Fatalf("%q %v", got, err)
	}
	os.Mkdir(got, 0o750)
	if got, _ := j.target(); got != filepath.Join(dir, "Restored 2026-12-20 0230 (2)") {
		t.Errorf("taken: %q", got)
	}
	j.Overwrite = true
	if got, _ := j.target(); got != dir {
		t.Errorf("overwrite: %q", got)
	}
	for _, bad := range []*Job{{Live: "rel", Folder: "x"}, {Live: dir + "/", Folder: "x"}, {Live: dir, Folder: "a/b"}, {Live: dir, Folder: ".."}, {Live: dir}} {
		if _, err := bad.target(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestStatus(t *testing.T) {
	dir := t.TempDir()
	svc := &fakeServices{}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	m := &Manager{Services: svc, JobFile: filepath.Join(dir, "job.json"), StatusFile: filepath.Join(dir, "status.json"), Now: func() time.Time { return now }}
	if st, err := m.Status(context.Background()); st != nil || err != nil {
		t.Fatalf("never restored: %+v %v", st, err)
	}
	// A job waiting for the service.
	job := Job{ID: "j1", SetName: "Docs", RequestedAt: now.Add(-time.Minute), Dest: backup.JobDest{Name: "This unit", RepoPassword: "secret"}}
	data, _ := json.Marshal(job)
	os.WriteFile(m.JobFile, data, 0o640)
	if st, _ := m.Status(context.Background()); st.State != Starting || st.Dest != "This unit" {
		t.Errorf("waiting: %+v", st)
	}
	if busy, _ := m.busy(context.Background()); !busy {
		t.Error("a waiting job isn't busy")
	}
	now = now.Add(5 * time.Minute)
	if st, _ := m.Status(context.Background()); st.State != Failed {
		t.Errorf("never started: %+v", st)
	}
	os.Remove(m.JobFile)
	// What the service reports; a run that stopped without saying so is failed.
	writeStatus(m.StatusFile, &Status{ID: "j1", State: Running})
	if st, _ := m.Status(context.Background()); st.State != Failed || st.Err == "" {
		t.Errorf("stopped: %+v", st)
	}
	svc.running = true
	if st, _ := m.Status(context.Background()); st.State != Running {
		t.Errorf("running: %+v", st)
	}
	if busy, _ := m.busy(context.Background()); !busy {
		t.Error("a running restore isn't busy")
	}
	if b, _ := os.ReadFile(m.StatusFile); strings.Contains(string(b), "secret") {
		t.Error("the status has a secret")
	}
}

// TestReal is task 0037 against the bundled restic: browsing, downloading, and restoring beside and over the live
// files. Set SQUIRREL_RESTIC to it.
func TestReal(t *testing.T) {
	bin := os.Getenv("SQUIRREL_RESTIC")
	if bin == "" {
		t.Skip("set SQUIRREL_RESTIC")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dir := t.TempDir()
	r := &restic.Runner{Binary: bin, CacheDir: filepath.Join(dir, "cache")}
	live := filepath.Join(dir, "sync", "Docs")
	os.MkdirAll(filepath.Join(live, "Trip [2024]", "day 1"), 0o750)
	os.WriteFile(filepath.Join(live, "Trip [2024]", "day 1", "a.txt"), []byte("aaa"), 0o640)
	os.WriteFile(filepath.Join(live, "Trip [2024]", "b.txt"), []byte("bb"), 0o640)
	os.WriteFile(filepath.Join(live, "notes.txt"), []byte("first"), 0o640)
	os.WriteFile(filepath.Join(live, ".stfolder"), nil, 0o640)
	repo := restic.Repo{Location: filepath.Join(dir, "repo"), Password: "pw"}
	if err := r.Init(ctx, repo); err != nil {
		t.Fatal(err)
	}
	set := backup.Set{ID: "folder-docs", Name: "Docs", Path: live}
	if _, err := r.Backup(ctx, repo, restic.BackupOptions{Paths: []string{live}, Tags: []string{set.Tag()}, Host: "hub"}); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "gone")
	os.MkdirAll(other, 0o750)
	if _, err := r.Backup(ctx, repo, restic.BackupOptions{Paths: []string{other}, Tags: []string{"squirrel-set:old"}, Host: "hub"}); err != nil {
		t.Fatal(err)
	}
	dest := backup.JobDest{ID: "this-unit", Name: "This unit", URL: repo.Location, RepoPassword: repo.Password}
	svc := &fakeServices{}
	m := &Manager{
		Job: func(context.Context) (*backup.Job, error) {
			return &backup.Job{Sets: []backup.Set{set}, Destinations: []backup.JobDest{dest}}, nil
		},
		Restic:   &restic.Runner{Binary: bin, CacheDir: filepath.Join(dir, "cache"), NoLock: true},
		Services: svc, JobFile: filepath.Join(dir, "job.json"), StatusFile: filepath.Join(dir, "status.json"),
		Location: time.UTC,
	}
	sets, err := m.Sets(ctx, "this-unit")
	if err != nil || len(sets) != 2 || sets[0].Name != "Docs" || sets[1].Name != "gone" || sets[0].Path != live {
		t.Fatalf("sets: %+v %v", sets, err)
	}
	if _, err := m.Sets(ctx, "nope"); !errors.Is(err, ErrUnknownDest) {
		t.Errorf("unknown target: %v", err)
	}
	f, err := m.Find(ctx, "this-unit", sets[0].Latest().ID)
	if err != nil || f.Set.Name != "Docs" || f.Root() != live {
		t.Fatalf("find: %+v %v", f, err)
	}
	if _, err := m.Find(ctx, "this-unit", strings.Repeat("0", 64)); !errors.Is(err, ErrUnknownSnapshot) {
		t.Errorf("unknown snapshot: %v", err)
	}
	nodes, err := m.List(ctx, f, "/")
	var names []string
	for _, n := range nodes {
		names = append(names, n.Name)
	}
	if err != nil || !reflect.DeepEqual(names, []string{"Trip [2024]", ".stfolder", "notes.txt"}) {
		t.Fatalf("list: %v %v", names, err)
	}
	if nodes, _ := m.List(ctx, f, "/Trip [2024]"); len(nodes) != 2 || !nodes[0].IsDir() || nodes[1].Name != "b.txt" {
		t.Errorf("list a folder: %+v", nodes)
	}
	n, err := m.Stat(ctx, f, "/notes.txt")
	if err != nil || n.Size != 5 || n.IsDir() {
		t.Fatalf("stat: %+v %v", n, err)
	}
	if _, err := m.Stat(ctx, f, "/missing.txt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("stat a missing file: %v", err)
	}
	var buf bytes.Buffer
	if err := m.Download(ctx, f, n, &buf); err != nil || buf.String() != "first" {
		t.Errorf("download a file: %q %v", buf.String(), err)
	}
	n, _ = m.Stat(ctx, f, "/Trip [2024]")
	buf.Reset()
	if err := m.Download(ctx, f, n, &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var inZip []string
	for _, zf := range zr.File {
		inZip = append(inZip, zf.Name)
	}
	if !strings.Contains(strings.Join(inZip, "|"), "day 1/a.txt") {
		t.Errorf("zip: %v", inZip)
	}

	// The folder is deleted and a file changed; the folder comes back beside the live files.
	os.RemoveAll(filepath.Join(live, "Trip [2024]"))
	os.WriteFile(filepath.Join(live, "notes.txt"), []byte("second"), 0o640)
	if err := m.Start(ctx, f, Request{Paths: []string{"/Trip [2024]", "/Trip [2024]"}}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(svc.started, []string{Unit}) {
		t.Errorf("started %v", svc.started)
	}
	if err := m.Start(ctx, f, Request{Paths: []string{"/x"}}); !errors.Is(err, ErrBusy) {
		t.Errorf("a second restore: %v", err)
	}
	if err := RunJob(ctx, r, m.JobFile, m.StatusFile); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.JobFile); !errors.Is(err, os.ErrNotExist) {
		t.Error("the job, with its secrets, is still there")
	}
	folder := m.FolderName(f.Snapshot.Time)
	if b, err := os.ReadFile(filepath.Join(live, folder, "Trip [2024]", "day 1", "a.txt")); err != nil || string(b) != "aaa" {
		t.Errorf("restored beside: %q %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(live, "notes.txt")); string(b) != "second" {
		t.Error("a live file changed")
	}
	st, err := m.Status(ctx)
	if err != nil || st.State != Done || st.Files != 4 || st.Target != filepath.Join(live, folder) || !reflect.DeepEqual(st.Paths, []string{"/Trip [2024]"}) {
		t.Errorf("status: %+v %v", st, err)
	}

	// Over the live files, everything: the changed file goes back, and what's new stays.
	os.WriteFile(filepath.Join(live, "new.txt"), []byte("new"), 0o640)
	if err := m.Start(ctx, f, Request{Paths: []string{"/"}, Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if err := RunJob(ctx, r, m.JobFile, m.StatusFile); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(live, "notes.txt")); string(b) != "first" {
		t.Errorf("overwritten: %q", b)
	}
	if _, err := os.Stat(filepath.Join(live, "Trip [2024]", "b.txt")); err != nil {
		t.Error("the folder isn't back where it was")
	}
	if _, err := os.Stat(filepath.Join(live, "new.txt")); err != nil {
		t.Error("a file added since was deleted")
	}
	if st, _ := m.Status(ctx); st.State != Done || st.Target != live || st.Paths != nil {
		t.Errorf("status: %+v", st)
	}

	// A failure is reported.
	bad := Job{ID: "j", Dest: backup.JobDest{URL: filepath.Join(dir, "nothing"), RepoPassword: "pw"}, Snapshot: f.Snapshot.ID, Root: live, Live: live, Folder: "x"}
	data, _ := json.Marshal(bad)
	os.WriteFile(m.JobFile, data, 0o640)
	if err := RunJob(ctx, r, m.JobFile, m.StatusFile); err == nil {
		t.Error("a restore from nowhere succeeded")
	}
	if st, _ := m.Status(ctx); st.State != Failed || st.Err == "" {
		t.Errorf("failed status: %+v", st)
	}
}
