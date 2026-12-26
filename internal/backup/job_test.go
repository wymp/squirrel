package backup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/restic"
)

type folders []Folder

func (f folders) Folders(context.Context) ([]Folder, error) { return f, nil }

type starts struct{ n int }

func (s *starts) Start(context.Context, string) error { s.n++; return nil }

type secrets map[string]string

func (m secrets) Get(n string) (string, bool) { v, ok := m[n]; return v, ok }

func TestReconcilerJobAndSchedule(t *testing.T) {
	dir := t.TempDir()
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Capabilities.SyncHub = true
	now := time.Date(2026, 12, 25, 1, 0, 0, 0, time.Local)
	svc := &starts{}
	r := &Reconciler{
		Config: func() *config.Document { return doc }, Secrets: secrets{config.DestRESTSecret("home-aaaaaa"): "rp", config.DestRepoSecret("home-aaaaaa"): "pp"},
		Folders:  folders{{ID: "abcd-1234", Label: "Main", Path: "/srv/squirrel/data/sync/Main/"}, {ID: "skip-0000", Path: "/srv/squirrel/data/sync/Skip"}},
		Services: svc, JobFile: filepath.Join(dir, "job.json"), History: filepath.Join(dir, "history.jsonl"),
		Now: func() time.Time { return now },
	}
	ctx := context.Background()
	if out, err := r.Reconcile(ctx); err != nil || out.Message != "no backup target yet" {
		t.Fatalf("%+v %v", out, err)
	}
	doc.Backups = config.Backups{
		Destinations: []config.Destination{{ID: "home-aaaaaa", Name: "Home", URL: "rest:https://t.example/restic/hub-bbbbbb/", User: "hub-bbbbbb",
			DestSettings: config.DestSettings{Skip: []string{"inbox-cccccc"}, UploadKiB: 1221}}},
		Sets:    []config.PathSet{{ID: "inbox-cccccc", Name: "Inbox", Path: "/srv/squirrel/data/sync/Main/Inbox", Retention: config.Retention{Preset: config.RetentionInbox}}},
		Folders: map[string]config.FolderBackup{"skip-0000": {Skip: true}},
	}
	out, err := r.Reconcile(ctx)
	if err != nil || !out.Changed || svc.n != 0 {
		t.Fatalf("before 02:30: %+v %v %d", out, err, svc.n)
	}
	var job Job
	data, _ := os.ReadFile(r.JobFile)
	json.Unmarshal(data, &job)
	if len(job.Sets) != 2 || job.Sets[0].ID != "folder-abcd-1234" || job.Sets[0].Marker != FolderMarker || job.Sets[0].Path != "/srv/squirrel/data/sync/Main" ||
		job.Sets[1].Policy != (restic.Policy{Within: "30d"}) || job.Destinations[0].RepoPassword != "pp" || job.Host != "squirrel-0a1b2c3d" ||
		job.Destinations[0].Takes("inbox-cccccc") || !job.Destinations[0].Takes(job.Sets[0].ID) || job.destinations()[0].LimitUpload != 1221 {
		t.Fatalf("job %+v", job)
	}
	if fi, _ := os.Stat(r.JobFile); fi.Mode().Perm() != 0o640 {
		t.Errorf("job file mode %v", fi.Mode().Perm())
	}
	if out, _ := r.Reconcile(ctx); out.Changed {
		t.Error("job rewritten with nothing changed")
	}

	// 02:30 comes: one run, not one per pass.
	now = time.Date(2026, 12, 25, 2, 35, 0, 0, time.Local)
	r.Reconcile(ctx)
	r.Reconcile(ctx)
	if svc.n != 1 {
		t.Fatalf("runs started: %d", svc.n)
	}
	// After a manager restart, the history shows today's run happened.
	AppendHistory(r.History, []Result{{Set: "x", Start: now.Add(-time.Minute)}})
	r2 := &Reconciler{Config: r.Config, Secrets: r.Secrets, Folders: r.Folders, Services: svc, JobFile: r.JobFile, History: r.History, Now: r.Now}
	r2.Reconcile(ctx)
	if svc.n != 1 {
		t.Errorf("ran again after a restart: %d", svc.n)
	}
	// The next day it runs again.
	now = now.Add(24 * time.Hour)
	r.Reconcile(ctx)
	if svc.n != 2 {
		t.Errorf("next day: %d", svc.n)
	}
	// An override goes into the next run's job, once.
	r.Override("folder-abcd-1234")
	r.Start(ctx)
	data, _ = os.ReadFile(r.JobFile)
	json.Unmarshal(data, &job)
	if len(job.Override) != 1 {
		t.Errorf("override not in the job: %+v", job.Override)
	}
	if j, _ := r.Job(ctx); len(j.Override) != 0 {
		t.Error("override kept after the run started")
	}
	// Overlapping sets are refused.
	doc.Backups.Sets = append(doc.Backups.Sets, config.PathSet{ID: "dup-dddddd", Name: "Dup", Path: "/srv/squirrel/data/sync/Main"})
	if _, err := r.Reconcile(ctx); err == nil {
		t.Error("a set on a folder's own directory was accepted")
	}
}

// A hub that's also a target backs up to itself, once the target side has given it its secrets (task 0036).
func TestSelfDestination(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Capabilities.SyncHub, doc.Capabilities.BackupTarget = true, true
	sec := secrets{}
	r := &Reconciler{Config: func() *config.Document { return doc }, Secrets: sec}
	if job, err := r.Job(context.Background()); err != nil || len(job.Destinations) != 0 {
		t.Fatalf("before its secrets: %+v %v", job, err)
	}
	sec[config.SourceRESTSecret(config.SelfSourceID)], sec[config.SourceRepoSecret(config.SelfSourceID)] = "r", "p"
	job, err := r.Job(context.Background())
	if err != nil || len(job.Destinations) != 1 || job.Destinations[0].URL != "rest:http://127.0.0.1:8085/this-unit/" || job.Destinations[0].User != "this-unit" || job.Destinations[0].RepoPassword != "p" {
		t.Fatalf("%+v %v", job, err)
	}
	doc.Capabilities.BackupTarget = false
	if job, _ := r.Job(context.Background()); len(job.Destinations) != 0 {
		t.Errorf("not a target any more: %+v", job.Destinations)
	}
}
