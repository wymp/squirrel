// Package restore gets files back from the hub's backups without a command line (task 0037).
//
// The manager, which holds the targets' secrets but can't read or write the folders, browses snapshots and streams
// single files and folders out of them itself. Restoring into the folders is squirrel-restore.service's job: it runs as
// Syncthing's user, so what it writes belongs to Syncthing like everything else in a folder, and syncs to the owner's
// devices. As with backups, the manager hands it a job file; the service deletes the job (with the target's secrets)
// as soon as it has read it, and reports in a status file the manager reads.
package restore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wymp/squirrel/internal/atomicfile"
	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/restic"
)

// Paths and units on a unit.
const (
	Unit       = "squirrel-restore.service"
	JobFile    = "/var/lib/squirrel/restore-job/job.json"
	StatusFile = "/var/lib/squirrel/restore/status.json"
	// FolderPrefix starts the name of the folder a restore that doesn't overwrite anything lands in.
	FolderPrefix = "Restored "
)

// Errors the dashboard shows.
var (
	ErrBusy            = errors.New("a restore is already running")
	ErrUnknownDest     = errors.New("no such backup target")
	ErrUnknownSnapshot = errors.New("no such backup at that target")
	ErrNotFound        = errors.New("that isn't in the backup")
	ErrBadPath         = errors.New("bad path")
)

// Job is one restore, for the service. It holds a target's secrets: the service deletes it once read.
type Job struct {
	ID          string         `json:"id"`
	Dest        backup.JobDest `json:"dest"`
	SetName     string         `json:"set_name"`
	Snapshot    string         `json:"snapshot"`
	SnapshotAt  time.Time      `json:"snapshot_at"`
	Root        string         `json:"root"`            // the set's directory, as it was backed up
	Paths       []string       `json:"paths,omitempty"` // relative to Root, each starting with "/"; none is all of it
	Live        string         `json:"live"`            // the set's directory on this unit now
	Overwrite   bool           `json:"overwrite"`
	Folder      string         `json:"folder,omitempty"` // without Overwrite: the new folder in Live to restore into
	RequestedAt time.Time      `json:"requested_at"`
}

// States of a restore.
const (
	Starting = "starting"
	Running  = "running"
	Done     = "done"
	Failed   = "failed"
)

// Status is the latest restore, as the service reports it.
type Status struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	Dest       string    `json:"dest"` // the target's name
	SetName    string    `json:"set_name"`
	SnapshotAt time.Time `json:"snapshot_at"`
	Paths      []string  `json:"paths,omitempty"`
	Overwrite  bool      `json:"overwrite"`
	// Target is where the files went, on this unit.
	Target  string    `json:"target,omitempty"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end,omitzero"`
	Files   int64     `json:"files,omitempty"` // files and folders, as restic counts them
	Bytes   int64     `json:"bytes,omitempty"`
	Skipped int64     `json:"skipped,omitempty"`
	Err     string    `json:"error,omitempty"`
}

func (j *Job) status(state string) *Status {
	return &Status{ID: j.ID, State: state, Dest: j.Dest.Name, SetName: j.SetName, SnapshotAt: j.SnapshotAt,
		Paths: j.Paths, Overwrite: j.Overwrite, Start: j.RequestedAt}
}

// RunJob is squirrel-restore.service: it restores what the job asks for and reports in the status file.
func RunJob(ctx context.Context, r *restic.Runner, jobFile, statusFile string) error {
	data, err := os.ReadFile(jobFile)
	if err != nil {
		return err
	}
	// The secrets go as soon as they're read; a failed run is started again from the dashboard.
	if err := os.Remove(jobFile); err != nil {
		return err
	}
	var job Job
	if err := json.Unmarshal(data, &job); err != nil {
		return fmt.Errorf("restore: the job file: %w", err)
	}
	st := job.status(Running)
	st.Start = time.Now().UTC()
	fail := func(err error) error {
		st.State, st.Err, st.End = Failed, err.Error(), time.Now().UTC()
		if werr := writeStatus(statusFile, st); werr != nil {
			return errors.Join(err, werr)
		}
		return err
	}
	target, err := job.target()
	if err != nil {
		return fail(err)
	}
	st.Target = target
	if err := writeStatus(statusFile, st); err != nil {
		return err
	}
	if err := os.MkdirAll(target, 0o750); err != nil {
		return fail(err)
	}
	repo := restic.Repo{Location: job.Dest.URL, Password: job.Dest.RepoPassword, RESTUser: job.Dest.User, RESTPassword: job.Dest.RESTPassword}
	sum, err := r.Restore(ctx, repo, restic.RestoreOptions{Snapshot: job.Snapshot, Root: job.Root, Paths: job.Paths, Target: target, Overwrite: job.Overwrite})
	if sum != nil {
		st.Files, st.Bytes, st.Skipped = sum.FilesRestored, sum.BytesRestored, sum.FilesSkipped
	}
	if err != nil {
		return fail(err)
	}
	st.State, st.End = Done, time.Now().UTC()
	return writeStatus(statusFile, st)
}

// target is where the job's files go: the live directory when overwriting, otherwise a new folder in it, numbered if
// one by that name is already there.
func (j *Job) target() (string, error) {
	if !filepath.IsAbs(j.Live) || filepath.Clean(j.Live) != j.Live {
		return "", fmt.Errorf("restore: %q isn't a clean absolute path", j.Live)
	}
	if j.Overwrite {
		return j.Live, nil
	}
	if j.Folder == "" || strings.ContainsAny(j.Folder, "/\x00") || j.Folder == "." || j.Folder == ".." {
		return "", fmt.Errorf("restore: folder name %q", j.Folder)
	}
	for n := 1; n < 1000; n++ {
		name := j.Folder
		if n > 1 {
			name = fmt.Sprintf("%s (%d)", j.Folder, n)
		}
		p := filepath.Join(j.Live, name)
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			return p, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", errors.New("restore: too many restored folders by that name")
}

func writeStatus(path string, st *Status) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), 0o640)
}

// Services runs the restore service (through squirrel-helper).
type Services interface {
	Start(ctx context.Context, unit string) error
	Running(ctx context.Context, unit string) (bool, error)
}

// Manager is the dashboard's side: browsing, downloads, and starting restores.
type Manager struct {
	// Job is the backup job: the destinations, with their secrets, and the sets as configured now.
	Job func(ctx context.Context) (*backup.Job, error)
	// Restic reads repositories; it should take no locks (NoLock), so browsing never waits for, or leaves anything
	// on, a target.
	Restic     *restic.Runner
	Services   Services
	JobFile    string
	StatusFile string
	// Location is the time zone a restored folder's name is in; default the system's.
	Location *time.Location
	Now      func() time.Time

	mu    sync.Mutex
	snaps map[string]cachedSnaps
}

type cachedSnaps struct {
	at    time.Time
	snaps []restic.Snapshot
}

// snapshotsTTL is how long a target's snapshot list is reused while the owner browses.
const snapshotsTTL = 2 * time.Minute

// Destination is a target to restore from.
type Destination struct {
	ID, Name string
}

// Set is a backup set found at a target, with its snapshots, newest first.
type Set struct {
	ID        string
	Name      string
	Path      string // as last backed up
	Snapshots []restic.Snapshot
}

// Latest is the set's newest snapshot.
func (s Set) Latest() restic.Snapshot { return s.Snapshots[0] }

// Destinations lists the targets backups go to.
func (m *Manager) Destinations(ctx context.Context) ([]Destination, error) {
	job, err := m.Job(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Destination, len(job.Destinations))
	for i, d := range job.Destinations {
		out[i] = Destination{ID: d.ID, Name: d.Name}
	}
	return out, nil
}

func (m *Manager) dest(ctx context.Context, id string) (*backup.Job, backup.JobDest, error) {
	job, err := m.Job(ctx)
	if err != nil {
		return nil, backup.JobDest{}, err
	}
	for _, d := range job.Destinations {
		if d.ID == id {
			return job, d, nil
		}
	}
	return nil, backup.JobDest{}, ErrUnknownDest
}

func repoOf(d backup.JobDest) restic.Repo {
	return restic.Repo{Location: d.URL, Password: d.RepoPassword, RESTUser: d.User, RESTPassword: d.RESTPassword}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// snapshots lists a target's snapshots, reusing a recent list unless fresh is set.
func (m *Manager) snapshots(ctx context.Context, d backup.JobDest, fresh bool) ([]restic.Snapshot, error) {
	m.mu.Lock()
	c, ok := m.snaps[d.ID]
	m.mu.Unlock()
	if ok && !fresh && m.now().Sub(c.at) < snapshotsTTL {
		return c.snaps, nil
	}
	snaps, err := m.Restic.Snapshots(ctx, repoOf(d))
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.snaps == nil {
		m.snaps = map[string]cachedSnaps{}
	}
	m.snaps[d.ID] = cachedSnaps{at: m.now(), snaps: snaps}
	m.mu.Unlock()
	return snaps, nil
}

// setID is the set a snapshot belongs to: its set tag, or, for one without (made by hand), its path.
func setID(s restic.Snapshot) string {
	for _, t := range s.Tags {
		if id, ok := strings.CutPrefix(t, "squirrel-set:"); ok {
			return id
		}
	}
	return "path:" + s.Paths[0]
}

// Sets lists the backup sets at a target, with their snapshots: everything in the repository, including sets no
// longer configured (a folder removed from Syncthing, say), named as configured where they still are.
func (m *Manager) Sets(ctx context.Context, destID string) ([]Set, error) {
	job, d, err := m.dest(ctx, destID)
	if err != nil {
		return nil, err
	}
	snaps, err := m.snapshots(ctx, d, true)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, s := range job.Sets {
		names[s.ID] = s.Name
	}
	byID := map[string]*Set{}
	var order []string
	for _, s := range snaps {
		if len(s.Paths) != 1 {
			continue
		}
		id := setID(s)
		set, ok := byID[id]
		if !ok {
			set = &Set{ID: id}
			byID[id] = set
			order = append(order, id)
		}
		set.Snapshots = append(set.Snapshots, s)
	}
	out := make([]Set, 0, len(order))
	for _, id := range order {
		set := byID[id]
		sort.Slice(set.Snapshots, func(i, j int) bool { return set.Snapshots[i].Time.After(set.Snapshots[j].Time) })
		set.Path = set.Snapshots[0].Paths[0]
		set.Name = names[id]
		if set.Name == "" {
			set.Name = path.Base(set.Path)
		}
		out = append(out, *set)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// Found is a snapshot found at a target, with its set.
type Found struct {
	Snapshot restic.Snapshot
	Set      Set
	dest     backup.JobDest
	job      *backup.Job
}

// Root is the set's directory in the snapshot.
func (f *Found) Root() string { return f.Snapshot.Paths[0] }

// Find looks a snapshot up at a target.
func (m *Manager) Find(ctx context.Context, destID, snapshot string) (*Found, error) {
	if !restic.ValidSnapshotID(snapshot) {
		return nil, ErrUnknownSnapshot
	}
	job, d, err := m.dest(ctx, destID)
	if err != nil {
		return nil, err
	}
	for _, fresh := range []bool{false, true} {
		snaps, err := m.snapshots(ctx, d, fresh)
		if err != nil {
			return nil, err
		}
		for _, s := range snaps {
			if s.ID == snapshot && len(s.Paths) == 1 {
				f := &Found{Snapshot: s, dest: d, job: job}
				f.Set = Set{ID: setID(s), Path: s.Paths[0], Name: path.Base(s.Paths[0])}
				for _, js := range job.Sets {
					if js.ID == f.Set.ID {
						f.Set.Name = js.Name
					}
				}
				return f, nil
			}
		}
	}
	return nil, ErrUnknownSnapshot
}

// CleanRel checks a path relative to a set's directory: "/" for all of it, otherwise "/a/b", with no "." or ".."
// parts, nothing doubled and no trailing slash.
func CleanRel(rel string) (string, error) {
	if rel == "" {
		return "/", nil
	}
	if !strings.HasPrefix(rel, "/") || path.Clean(rel) != rel || strings.ContainsRune(rel, 0) {
		return "", ErrBadPath
	}
	return rel, nil
}

func (f *Found) abs(rel string) string {
	if rel == "/" {
		return f.Root()
	}
	return f.Root() + rel
}

// List lists a directory in a snapshot, relative to its set's directory: folders first, then by name.
func (m *Manager) List(ctx context.Context, f *Found, rel string) ([]restic.Node, error) {
	rel, err := CleanRel(rel)
	if err != nil {
		return nil, err
	}
	nodes, err := m.Restic.Ls(ctx, repoOf(f.dest), f.Snapshot.ID, f.abs(rel))
	if err != nil {
		return nil, err
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].IsDir() != nodes[j].IsDir() {
			return nodes[i].IsDir()
		}
		return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
	})
	return nodes, nil
}

// Stat finds one file or folder in a snapshot.
func (m *Manager) Stat(ctx context.Context, f *Found, rel string) (restic.Node, error) {
	rel, err := CleanRel(rel)
	if err != nil {
		return restic.Node{}, err
	}
	if rel == "/" {
		return restic.Node{Name: path.Base(f.Root()), Type: "dir", Path: f.Root()}, nil
	}
	nodes, err := m.Restic.Ls(ctx, repoOf(f.dest), f.Snapshot.ID, f.abs(path.Dir(rel)))
	if err != nil {
		return restic.Node{}, err
	}
	for _, n := range nodes {
		if n.Path == f.abs(rel) {
			return n, nil
		}
	}
	return restic.Node{}, ErrNotFound
}

// Download writes a file from a snapshot to w, or a zip archive of a folder.
func (m *Manager) Download(ctx context.Context, f *Found, n restic.Node, w io.Writer) error {
	return m.Restic.Dump(ctx, repoOf(f.dest), f.Snapshot.ID, n.Path, n.IsDir(), w)
}

// Request is a restore the owner asked for.
type Request struct {
	Paths     []string // relative to the set's directory; none (or "/") is all of it
	Overwrite bool
}

// FolderName is the folder a restore of a snapshot taken at t lands in, unless it overwrites.
func (m *Manager) FolderName(t time.Time) string {
	loc := m.Location
	if loc == nil {
		loc = time.Local
	}
	// No colons: devices on Windows sync this folder too.
	return FolderPrefix + t.In(loc).Format("2006-01-02 1504")
}

// Start starts a restore.
func (m *Manager) Start(ctx context.Context, f *Found, req Request) error {
	if running, err := m.busy(ctx); err != nil {
		return err
	} else if running {
		return ErrBusy
	}
	paths := []string{}
	seen := map[string]bool{}
	for _, p := range req.Paths {
		p, err := CleanRel(p)
		if err != nil {
			return err
		}
		if p == "/" {
			paths = nil
			break
		}
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	// The set's directory now, if it's still configured (a folder can move); otherwise where it was backed up from.
	live := f.Root()
	for _, s := range f.job.Sets {
		if s.ID == f.Set.ID {
			live = s.Path
		}
	}
	now := m.now().UTC()
	job := &Job{
		ID: now.Format("20060102T150405Z"), Dest: f.dest, SetName: f.Set.Name, Snapshot: f.Snapshot.ID,
		SnapshotAt: f.Snapshot.Time, Root: f.Root(), Paths: paths, Live: filepath.Clean(live),
		Overwrite: req.Overwrite, RequestedAt: now,
	}
	if !req.Overwrite {
		job.Folder = m.FolderName(f.Snapshot.Time)
	}
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.Write(m.JobFile, append(data, '\n'), 0o640); err != nil {
		return err
	}
	if err := m.Services.Start(ctx, Unit); err != nil {
		os.Remove(m.JobFile)
		return err
	}
	return nil
}

// busy reports whether a restore is waiting to start or running.
func (m *Manager) busy(ctx context.Context) (bool, error) {
	if _, err := os.Stat(m.JobFile); err == nil {
		return true, nil
	}
	return m.Services.Running(ctx, Unit)
}

// startTimeout is how long a job may wait for the service before it's reported as not started.
const startTimeout = 2 * time.Minute

// Status is the latest restore: one waiting to start, or what the service last reported. Nil if there's never
// been one.
func (m *Manager) Status(ctx context.Context) (*Status, error) {
	if data, err := os.ReadFile(m.JobFile); err == nil {
		var job Job
		if err := json.Unmarshal(data, &job); err != nil {
			return nil, err
		}
		st := job.status(Starting)
		if m.now().Sub(job.RequestedAt) > startTimeout {
			if running, err := m.Services.Running(ctx, Unit); err == nil && !running {
				st.State, st.Err = Failed, "the restore service didn't start"
			}
		}
		return st, nil
	}
	data, err := os.ReadFile(m.StatusFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st Status
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	if st.State == Running {
		if running, err := m.Services.Running(ctx, Unit); err == nil && !running {
			st.State, st.Err = Failed, "the restore stopped before it finished"
		}
	}
	return &st, nil
}
