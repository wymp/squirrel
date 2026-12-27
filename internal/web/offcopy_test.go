package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/offcopy"
	"github.com/wymp/squirrel/internal/storage"
)

type copyServices struct {
	running bool
	started int
}

func (c *copyServices) Start(context.Context, string) error           { c.started++; return nil }
func (c *copyServices) Running(context.Context, string) (bool, error) { return c.running, nil }

func TestOfflineCopy(t *testing.T) {
	const uuid = "0f0e0d0c-0b0a-4908-8706-050403020100"
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	dir := t.TempDir()
	svc := &copyServices{}
	tt.srv.Copy = &offcopy.Manager{Config: tt.srv.Config.Get, Secrets: tt.secrets, Services: svc,
		JobFile: filepath.Join(dir, "job.json"), StatusFile: filepath.Join(dir, "status.json")}
	tt.srv.Storage = &fakeStorage{drives: []storage.Drive{
		{Path: "/dev/sdb", Model: "Drawer", Size: 4e12, State: storage.DriveCopy, UUID: uuid},
		{Path: "/dev/sdc", Model: "New stick", Size: 1e12, State: storage.DriveEmpty},
		{Path: "/dev/mmcblk0", State: storage.DriveSystem},
	}}
	var prepared []string
	tt.srv.PrepareCopy = func(_ context.Context, device, suffix string) (*storage.Drive, error) {
		if suffix != "ABCD" {
			return nil, errors.New("helper: copy.prepare: those aren't the last characters of this unit's key")
		}
		prepared = append(prepared, device)
		return &storage.Drive{Path: device, State: storage.DriveCopy}, nil
	}
	get := func(path string) (int, string) {
		w := tt.do(req{method: "GET", path: path, cookie: sess})
		return w.Code, w.Body.String()
	}
	if code, _ := get("/backups/copy"); code != http.StatusNotFound {
		t.Errorf("not a target: %d", code)
	}
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.BackupTarget = true
		d.Target.Sources = []config.Source{{ID: "laptop-aaaaaa", Name: "Laptop", Kind: config.SourceClient}}
		return nil
	})
	tt.secrets.Set(config.SourceRepoSecret("laptop-aaaaaa"), "lp")
	code, page := get("/backups/copy")
	for _, want := range []string{"<strong>Drawer</strong>", `name="drive" value="` + uuid + `"`, `value="/dev/sdc"`, "Erase and prepare it"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if code != http.StatusOK || strings.Contains(page, "/dev/mmcblk0") {
		t.Errorf("%d, or offers the system's drive", code)
	}
	if _, b := get("/backups"); !strings.Contains(b, `href="/backups/copy"`) {
		t.Error("the Backups page doesn't link to it")
	}

	// Preparing needs the erase box and the key's characters.
	if w := tt.do(post("/backups/copy/prepare", url.Values{"device": {"/dev/sdc"}, "key_suffix": {"ABCD"}}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("without erase: %d", w.Code)
	}
	if w := tt.do(post("/backups/copy/prepare", url.Values{"device": {"/dev/sdc"}, "key_suffix": {"0000"}, "erase": {"yes"}}, sess)); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "those aren&#39;t the last characters") {
		t.Errorf("wrong characters: %d", w.Code)
	}
	if w := tt.do(post("/backups/copy/prepare", url.Values{"device": {"/dev/sdc"}, "key_suffix": {"ABCD"}, "erase": {"yes"}}, sess)); w.Code != http.StatusSeeOther || len(prepared) != 1 {
		t.Errorf("prepare: %d %v", w.Code, prepared)
	}

	// Copying: the job names the drive and every repository.
	if w := tt.do(post("/backups/copy/start", url.Values{"drive": {"nope"}}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("a bad drive: %d", w.Code)
	}
	if w := tt.do(post("/backups/copy/start", url.Values{"drive": {uuid}}, sess)); w.Code != http.StatusSeeOther || svc.started != 1 {
		t.Fatalf("start: %d %d", w.Code, svc.started)
	}
	job, err := offcopy.ReadJob(filepath.Join(dir, "job.json"))
	if err != nil || job.Drive != uuid || len(job.Sources) != 1 || job.Sources[0].Password != "lp" {
		t.Errorf("job %+v %v", job, err)
	}
	svc.running = true
	if w := tt.do(post("/backups/copy/start", url.Values{"drive": {uuid}}, sess)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "A copy is already running") {
		t.Errorf("while running: %d", w.Code)
	}
	st := offcopy.Status{State: offcopy.Running, Drive: uuid, Started: time.Now().Add(-time.Minute),
		Repos: []offcopy.RepoStatus{{ID: "laptop-aaaaaa", Name: "Laptop"}}}
	writeStatus(t, filepath.Join(dir, "status.json"), st)
	if _, b := get("/backups/copy"); !strings.Contains(b, "Copying now") || !strings.Contains(b, "<td>Laptop</td><td>Waiting</td>") || !strings.Contains(b, "disabled") {
		t.Errorf("running:\n%s", b)
	}
	svc.running = false
	old := time.Now().Add(-40 * 24 * time.Hour)
	st = offcopy.Status{State: offcopy.Done, Drive: uuid, Started: old, Finished: old, LastOK: old, Drives: map[string]time.Time{uuid: old},
		Repos: []offcopy.RepoStatus{{ID: "laptop-aaaaaa", Name: "Laptop", Done: true, Snapshots: 12}}}
	writeStatus(t, filepath.Join(dir, "status.json"), st)
	_, b := get("/backups/copy")
	for _, want := range []string{"12 backups on the drive", "you can unplug it", "time for another", "last copied 40 days ago"} {
		if !strings.Contains(b, want) {
			t.Errorf("done: missing %q", want)
		}
	}
}

func writeStatus(t *testing.T, path string, st offcopy.Status) {
	t.Helper()
	data, _ := json.Marshal(st)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
