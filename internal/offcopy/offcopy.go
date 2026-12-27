// Package offcopy makes offline copies (task 0038, S04): the owner plugs a USB drive into a backup target and copies
// every repository on it to the drive, which then goes back in a drawer. Each repository on the drive is created with
// its source's chunker parameters, so later copies transfer only what's new (restic copy), and each opens on its own
// with restic and its password from the recovery kit. The drive is encrypted like the pool's (S26) and unlocked only
// while a copy runs (storage.AttachCopy, from squirrel-copy-drive.service).
package offcopy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/wymp/squirrel/internal/atomicfile"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/restic"
	"github.com/wymp/squirrel/internal/storage"
)

// Paths and units on a unit.
const (
	Unit       = "squirrel-copy.service"
	DriveUnit  = "squirrel-copy-drive.service" // opens the drive before Unit runs, and locks it after
	JobFile    = "/var/lib/squirrel/copy-job/job.json"
	StatusFile = "/var/lib/squirrel/copy/status.json"
	// Repos are the target's repositories; Dest where they go on the mounted copy drive.
	Repos = "/srv/squirrel/data/restic"
	Dest  = storage.CopyRoot + "/" + storage.CopyRepos
	// RemindDays is how old the last copy gets before the owner is reminded to make another.
	RemindDays = 30
)

// Job is a copy to run: the drive, and every repository with its password. It's readable only by the copy service's
// group.
type Job struct {
	Drive   string      `json:"drive"` // the copy drive's LUKS UUID
	Sources []JobSource `json:"sources"`
}

// JobSource is one repository to copy.
type JobSource struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

// Copy states.
const (
	Running = "running"
	Done    = "done"
	Failed  = "failed"
)

// Status is the latest copy, for the dashboard: what it's doing or did, per repository.
type Status struct {
	State    string       `json:"state"`
	Drive    string       `json:"drive"`
	Started  time.Time    `json:"started"`
	Finished time.Time    `json:"finished,omitzero"`
	Repos    []RepoStatus `json:"repos"`
	Err      string       `json:"error,omitempty"`
	// LastOK is when a copy last finished with every repository copied, on any drive, and Drives each drive's.
	LastOK time.Time            `json:"last_ok,omitzero"`
	Drives map[string]time.Time `json:"drives,omitempty"`
}

// RepoStatus is one repository's copy.
type RepoStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Done      bool   `json:"done,omitempty"`
	Snapshots int    `json:"snapshots,omitempty"` // on the drive, after the copy
	Err       string `json:"error,omitempty"`
}

// ReadJob reads a job file.
func ReadJob(path string) (*Job, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var job Job
	if err := json.Unmarshal(data, &job); err != nil {
		return nil, fmt.Errorf("offcopy: the job file: %w", err)
	}
	if !storage.ValidUUID(job.Drive) {
		return nil, fmt.Errorf("offcopy: the job's drive %q", job.Drive)
	}
	return &job, nil
}

// ReadStatus reads the status file; nil if there's never been a copy.
func ReadStatus(path string) (*Status, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st Status
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("offcopy: the status file: %w", err)
	}
	return &st, nil
}

func writeStatus(path string, st *Status) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, data, 0o640)
}

// AttachFailed records a copy that never started because its drive couldn't be opened, so the page and the alerts
// say so. squirrel-helper copy-attach calls it (as root, in the status directory squirrel-maint owns: the file is
// replaced by rename, so the next copy can still write it).
func AttachFailed(statusFile, drive string, cause error, now time.Time) error {
	st := &Status{State: Failed, Drive: drive, Started: now, Finished: now,
		Err: "the copy drive couldn't be opened (" + cause.Error() + ")"}
	if errors.Is(cause, storage.ErrCopyMissing) {
		st.Err = "the copy drive wasn't plugged in; plug it in and copy again"
	}
	if prev, _ := ReadStatus(statusFile); prev != nil {
		st.LastOK, st.Drives = prev.LastOK, prev.Drives
	}
	return writeStatus(statusFile, st)
}

// Runner copies repositories from Repos to Dest.
type Runner struct {
	Restic *restic.Runner
	Repos  string // default Repos
	Dest   string // default Dest
	Log    *slog.Logger
	Now    func() time.Time
}

// RunJob runs a job file, keeping the status file up to date. It's what squirrel-copy.service does, with the drive
// already mounted. It returns an error if any repository wasn't copied.
func RunJob(ctx context.Context, r *Runner, jobFile, statusFile string) (*Status, error) {
	job, err := ReadJob(jobFile)
	if err != nil {
		return nil, err
	}
	prev, _ := ReadStatus(statusFile)
	st := &Status{State: Running, Drive: job.Drive, Started: r.now()}
	if prev != nil {
		st.LastOK, st.Drives = prev.LastOK, prev.Drives
	}
	for _, s := range job.Sources {
		st.Repos = append(st.Repos, RepoStatus{ID: s.ID, Name: s.Name})
	}
	if err := writeStatus(statusFile, st); err != nil {
		return nil, err
	}
	failed := 0
	for i, s := range job.Sources {
		rs := &st.Repos[i]
		n, err := r.one(ctx, s)
		if err != nil {
			rs.Err = err.Error()
			failed++
			r.log().Error("copy failed", "source", s.ID, "err", err)
		} else {
			rs.Done, rs.Snapshots = true, n
			r.log().Info("copied", "source", s.ID, "snapshots", n)
		}
		if err := writeStatus(statusFile, st); err != nil {
			return st, err
		}
	}
	st.Finished = r.now()
	st.State = Done
	if failed > 0 {
		st.State = Failed
		st.Err = fmt.Sprintf("%d of %d repositories weren't copied", failed, len(job.Sources))
		if len(job.Sources) == 1 {
			st.Err = "the repository wasn't copied"
		}
	} else {
		st.LastOK = st.Finished
		if st.Drives == nil {
			st.Drives = map[string]time.Time{}
		}
		st.Drives[job.Drive] = st.Finished
	}
	if err := writeStatus(statusFile, st); err != nil {
		return st, err
	}
	if failed > 0 {
		return st, errors.New(st.Err)
	}
	return st, nil
}

// one copies a repository, creating it on the drive the first time with the source's chunker parameters.
func (r *Runner) one(ctx context.Context, s JobSource) (int, error) {
	if !config.ValidSourceID(s.ID) {
		return 0, fmt.Errorf("source ID %q", s.ID)
	}
	src := restic.Repo{Location: filepath.Join(or(r.Repos, Repos), s.ID), Password: s.Password}
	dst := restic.Repo{Location: filepath.Join(or(r.Dest, Dest), s.ID), Password: s.Password}
	if _, err := os.Stat(filepath.Join(src.Location, "config")); err != nil {
		return 0, errors.New("no repository here yet (nothing backed up)")
	}
	if _, err := os.Stat(filepath.Join(dst.Location, "config")); errors.Is(err, os.ErrNotExist) {
		if err := r.Restic.InitCopy(ctx, dst, src); err != nil {
			return 0, err
		}
	}
	if err := r.Restic.Copy(ctx, dst, src); err != nil {
		return 0, err
	}
	snaps, err := r.Restic.Snapshots(ctx, dst)
	return len(snaps), err
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now().UTC()
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.New(slog.NewTextHandler(os.Stderr, nil))
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
