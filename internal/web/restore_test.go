package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/restic"
	"github.com/wymp/squirrel/internal/restore"
)

type fakeRestoreServices struct{ running bool }

func (f *fakeRestoreServices) Start(context.Context, string) error           { return nil }
func (f *fakeRestoreServices) Running(context.Context, string) (bool, error) { return f.running, nil }

// fakeRestic answers snapshots, ls and dump for one snapshot of a Docs folder.
const fakeRestic = `#!/bin/sh
cat /dev/fd/3 >/dev/null
while [ "$1" != snapshots ] && [ "$1" != ls ] && [ "$1" != dump ]; do shift; done
root=/srv/squirrel/data/sync/Docs
case "$1" in
snapshots)
  echo '[{"id":"SNAP","short_id":"aaaaaaaa","time":"2026-12-20T02:30:00Z","hostname":"hub","paths":["'$root'"],"tags":["squirrel-set:folder-docs"],"summary":{"total_files_processed":3,"total_bytes_processed":12}}]' ;;
ls)
  dir="$5"
  echo '{"message_type":"snapshot"}'
  echo '{"message_type":"node","name":"x","type":"dir","path":"'"$dir"'"}'
  if [ "$dir" = "$root" ]; then
    echo '{"message_type":"node","name":"notes.txt","type":"file","path":"'$root'/notes.txt","size":5,"mtime":"2026-12-19T10:00:00Z"}'
    echo '{"message_type":"node","name":"Trip <1>","type":"dir","path":"'$root'/Trip <1>","mtime":"2026-12-19T10:00:00Z"}'
  elif [ "$dir" = "$root/Trip <1>" ]; then
    echo '{"message_type":"node","name":"a.txt","type":"file","path":"'$root'/Trip <1>/a.txt","size":3}'
  fi ;;
dump)
  shift
  [ "$1" = --archive ] && { printf 'zip:'; shift 2; }
  printf 'content of %s' "$3" ;;
esac
`

func TestRestore(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	dir := t.TempDir()
	bin := filepath.Join(dir, "restic")
	snap := strings.Repeat("ab", 32)
	os.WriteFile(bin, []byte(strings.ReplaceAll(fakeRestic, "SNAP", snap)), 0o755)
	svc := &fakeRestoreServices{}
	m := &restore.Manager{
		Job: func(context.Context) (*backup.Job, error) {
			return &backup.Job{
				Sets:         []backup.Set{{ID: "folder-docs", Name: "Docs", Path: "/srv/squirrel/data/sync/Docs"}},
				Destinations: []backup.JobDest{{ID: "this-unit", Name: "This unit", URL: "/r", RepoPassword: "pw"}},
			}, nil
		},
		Restic: &restic.Runner{Binary: bin, NoLock: true}, Services: svc,
		JobFile: filepath.Join(dir, "job.json"), StatusFile: filepath.Join(dir, "status.json"), Location: time.UTC,
	}
	tt.srv.Restore = m
	get := func(path string) (int, string, http.Header) {
		w := tt.do(req{method: "GET", path: path, cookie: sess})
		return w.Code, w.Body.String(), w.Header()
	}
	if code, _, _ := get("/backups/restore"); code != http.StatusNotFound {
		t.Errorf("not a hub: %d", code)
	}
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.SyncHub = true
		d.Backups.Destinations = []config.Destination{{ID: "gma", Name: "Grandma's", URL: "rest:https://gma.example.org/restic/hub/", User: "hub"}}
		return nil
	})
	if code, _, _ := tt.do(req{method: "GET", path: "/backups/restore"}).Code, "", http.Header(nil); code != http.StatusSeeOther {
		t.Errorf("without logging in: %d", code)
	}

	// The only target is chosen; its sets, then a set's dates, then a date's files.
	when := time.Date(2026, 12, 20, 2, 30, 0, 0, time.UTC).Local().Format("2 Jan 2006, 15:04")
	code, page, _ := get("/backups/restore")
	for _, want := range []string{"Backups at This unit", "Docs", when, "/backups/restore?dest=this-unit&amp;snap=" + snap, "1 date"} {
		if !strings.Contains(page, want) {
			t.Errorf("sets page lacks %q", want)
		}
	}
	if code != http.StatusOK || t.Failed() {
		t.Fatalf("%d\n%s", code, page)
	}
	if _, page, _ = get("/backups/restore?dest=this-unit&set=folder-docs"); !strings.Contains(page, "Backed up from <code>/srv/squirrel/data/sync/Docs</code>") {
		t.Errorf("set page:\n%s", page)
	}
	code, page, _ = get("/backups/restore?dest=this-unit&snap=" + snap)
	for _, want := range []string{
		"Docs, as it was " + when, "notes.txt", "5 B", "Trip &lt;1&gt;/",
		// Folders first.
		`value="/Trip &lt;1&gt;"`, "Restored 2026-12-20 0230", "Download (zip)",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("files page lacks %q", want)
		}
	}
	if strings.Index(page, "Trip &lt;1&gt;/") > strings.Index(page, "notes.txt") {
		t.Error("files before folders")
	}
	if code != http.StatusOK || t.Failed() {
		t.Fatalf("%d\n%s", code, page)
	}
	if _, page, _ = get("/backups/restore?dest=this-unit&snap=" + snap + "&path=" + url.QueryEscape("/Trip <1>")); !strings.Contains(page, "a.txt") || !strings.Contains(page, ">Trip &lt;1&gt;</a>") {
		t.Errorf("a folder:\n%s", page)
	}
	for _, bad := range []string{"&path=" + url.QueryEscape("/../etc"), "&path=etc"} {
		if code, _, _ := get("/backups/restore?dest=this-unit&snap=" + snap + bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, _, _ := get("/backups/restore?dest=this-unit&snap=" + strings.Repeat("cd", 32)); code != http.StatusNotFound {
		t.Errorf("unknown snapshot: %d", code)
	}
	if code, _, _ := get("/backups/restore?dest=nope"); code != http.StatusNotFound {
		t.Errorf("unknown target: %d", code)
	}

	// Downloads: a file as itself, a folder as a zip.
	code, body, h := get("/backups/restore/download?dest=this-unit&snap=" + snap + "&path=/notes.txt")
	if code != http.StatusOK || body != "content of /srv/squirrel/data/sync/Docs/notes.txt" || h.Get("Content-Disposition") != "attachment; filename=notes.txt" || h.Get("Content-Length") != "5" {
		t.Errorf("file download: %d %q %v", code, body, h)
	}
	code, body, h = get("/backups/restore/download?dest=this-unit&snap=" + snap + "&path=" + url.QueryEscape("/Trip <1>"))
	if code != http.StatusOK || body != "zip:content of /srv/squirrel/data/sync/Docs/Trip <1>" || h.Get("Content-Type") != "application/zip" || !strings.Contains(h.Get("Content-Disposition"), `filename="Trip <1>.zip"`) {
		t.Errorf("folder download: %d %q %v", code, body, h)
	}
	if code, _, _ := get("/backups/restore/download?dest=this-unit&snap=" + snap + "&path=/missing"); code != http.StatusNotFound {
		t.Errorf("missing download: %d", code)
	}

	// Restoring: something must be chosen, and writing over the live files needs a yes.
	form := url.Values{"dest": {"this-unit"}, "snap": {snap}, "at": {"/"}}
	if w := tt.do(post("/backups/restore", form, sess)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Choose the files") {
		t.Errorf("nothing chosen: %d", w.Code)
	}
	over := url.Values{"dest": {"this-unit"}, "snap": {snap}, "at": {"/"}, "all": {"1"}, "mode": {"over"}}
	if w := tt.do(post("/backups/restore", over, sess)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "confirm") {
		t.Errorf("over without a yes: %d", w.Code)
	}
	if _, err := os.Stat(m.JobFile); err == nil {
		t.Fatal("a job was written")
	}
	form["path"] = []string{"/Trip <1>", "/notes.txt"}
	if w := tt.do(post("/backups/restore", form, sess)); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/backups/restore?started=1" {
		t.Fatalf("restore: %d %s", w.Code, w.Body.String())
	}
	var job restore.Job
	data, _ := os.ReadFile(m.JobFile)
	if err := json.Unmarshal(data, &job); err != nil || job.Overwrite || job.Folder != "Restored 2026-12-20 0230" || strings.Join(job.Paths, "|") != "/Trip <1>|/notes.txt" || job.Live != "/srv/squirrel/data/sync/Docs" {
		t.Errorf("job: %+v %v", job, err)
	}
	if _, page, _ = get("/backups/restore?started=1"); !strings.Contains(page, "Restoring…") || !strings.Contains(page, "The restore has started") {
		t.Errorf("starting:\n%s", page)
	}
	if w := tt.do(post("/backups/restore", form, sess)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "already running") {
		t.Errorf("a second restore: %d", w.Code)
	}
	os.Remove(m.JobFile)
	over["confirm"] = []string{"yes"}
	if w := tt.do(post("/backups/restore", over, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("over: %d %s", w.Code, w.Body.String())
	}
	data, _ = os.ReadFile(m.JobFile)
	job = restore.Job{}
	if err := json.Unmarshal(data, &job); err != nil || !job.Overwrite || job.Paths != nil || job.Folder != "" {
		t.Errorf("job over: %+v %v", job, err)
	}
	os.Remove(m.JobFile)

	// What the service reports.
	st := restore.Status{State: restore.Done, Dest: "This unit", SetName: "Docs", SnapshotAt: time.Date(2026, 12, 20, 2, 30, 0, 0, time.UTC),
		Paths: []string{"/Trip <1>"}, Target: "/srv/squirrel/data/sync/Docs/Restored 2026-12-20 0230", Files: 2, Bytes: 3, End: time.Now()}
	data, _ = json.Marshal(st)
	os.WriteFile(m.StatusFile, data, 0o640)
	if _, page, _ = get("/backups/restore"); !strings.Contains(page, "<h2>Restored</h2>") || !strings.Contains(page, "Docs/Restored 2026-12-20 0230") || !strings.Contains(page, "2 files and folders") {
		t.Errorf("done:\n%s", page)
	}
	if _, page, _ = get("/backups"); !strings.Contains(page, `href="/backups/restore"`) {
		t.Error("the Backups page doesn't link to restoring")
	}
}
