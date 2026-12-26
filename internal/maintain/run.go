// Package maintain is a backup target's repository maintenance (decision S04, task 0042): retention, pruning and
// integrity checks, run on the target directly on its drive, since sources can only append.
//
// It's split like a hub's backups: the manager, which never touches the drive, writes a job (each repository with its
// password) and starts squirrel-maintenance.service daily; that service, its own user in rest-server's group (the
// repositories are group-accessible), runs it and writes the state the dashboard shows. rest-server's account, the
// one facing the network, never holds a password.
//
// Retention: a hub tags each snapshot with its set's policy (restic.Policy.Tag), and the newest tagged snapshot of a
// set decides; a restic client's policy is set on the target. Which applies is read from the repository itself (a hub
// may well have been added as a computer, by pasting its settings): one with hub sets in it is a hub's. Every policy also keeps everything from the last
// FloorDays days, so a source that's been taken over can't have its history pruned at once by sending a tiny policy.
// restic's own locks keep a backup and a prune apart: each waits for the other (Runner.RetryLock). Everything else
// reads without a lock, so a pass with nothing to remove never holds up a source's backup.
package maintain

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/restic"
)

// Defaults.
const (
	// FloorDays: nothing younger is ever pruned, whatever a source's policy says.
	FloorDays = 14
	// Interval is how often each repository gets retention and a check.
	Interval = 7 * 24 * time.Hour
	// Subsets: each check reads the next 1/Subsets of the data, so all of it is read every Subsets weeks.
	Subsets = 12
)

// Job is what the service runs: every repository on the target, with its password.
type Job struct {
	Sources []JobSource `json:"sources"`
	// Force runs every repository's retention and check now, however recent the last.
	Force bool `json:"force,omitempty"`
}

// JobSource is one source's repository.
type JobSource struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Password string `json:"password"`
	// Policy is the retention set on the target, for a repository without hub sets (a restic client's).
	Policy restic.Policy `json:"policy"`
}

// State is what maintenance found and did, by source ID; the dashboard reads it.
type State struct {
	Run     time.Time               `json:"run"` // the last pass
	Sources map[string]*SourceState `json:"sources"`
}

// SourceState is one repository's maintenance.
type SourceState struct {
	Size      int64     `json:"size"` // on the drive, bytes
	Snapshots int       `json:"snapshots"`
	Seen      time.Time `json:"seen"` // when Size and Snapshots were measured
	// Maintained is when retention and the check last both succeeded; Attempted, when they were last tried.
	Maintained time.Time `json:"maintained,omitzero"`
	Attempted  time.Time `json:"attempted,omitzero"`
	Removed    int       `json:"removed"` // snapshots retention removed at the last attempt
	Sets       []SetRun  `json:"sets,omitempty"`
	Checked    time.Time `json:"checked,omitzero"` // the last successful check
	Subset     string    `json:"subset,omitempty"` // the data it read, like "3/12"
	NextSubset int       `json:"next_subset,omitempty"`
	// Err is the last attempt's problem; Waiting means another run held the lock and the next pass will retry.
	Err     string `json:"error,omitempty"`
	Waiting bool   `json:"waiting,omitempty"`
	// Shrunk lists sets whose newest snapshot is far smaller than the one before (S07: the target flags it too).
	Shrunk []string `json:"shrunk,omitempty"`
}

// SetRun is the retention applied to one set (or a client's whole repository, Set "").
type SetRun struct {
	Set     string        `json:"set,omitempty"`
	Policy  restic.Policy `json:"policy"`
	Removed int           `json:"removed"`
}

// Runner runs maintenance.
type Runner struct {
	Restic *restic.Runner
	Root   string // the repositories, one directory per source
	Now    func() time.Time
	Log    *slog.Logger
}

// Run maintains every repository in the job, updating st.
func (r *Runner) Run(ctx context.Context, job Job, st *State) {
	if st.Sources == nil {
		st.Sources = map[string]*SourceState{}
	}
	st.Run = r.now()
	for _, s := range job.Sources {
		ss := st.Sources[s.ID]
		if ss == nil {
			ss = &SourceState{}
			st.Sources[s.ID] = ss
		}
		r.source(ctx, s, ss, job.Force)
	}
	// Sources no longer on the target (deleted) drop out.
	keep := map[string]bool{}
	for _, s := range job.Sources {
		keep[s.ID] = true
	}
	for id := range st.Sources {
		if !keep[id] {
			delete(st.Sources, id)
		}
	}
}

func (r *Runner) source(ctx context.Context, s JobSource, ss *SourceState, force bool) {
	now := r.now()
	dir := filepath.Join(r.Root, s.ID)
	repo := restic.Repo{Location: dir, Password: s.Password}
	if err := restic.Reachable(ctx, nil, repo); err != nil {
		if errors.Is(err, restic.ErrNotExist) {
			err = errors.New("no repository yet")
		}
		ss.Err = err.Error()
		return
	}
	ss.Size, ss.Seen = dirSize(dir), now
	// Reading takes no lock: sources only append, and this is the only thing that prunes. A source's backup is never
	// held up by a pass that has nothing to remove.
	noLock := *r.Restic
	noLock.NoLock = true
	snaps, err := noLock.Snapshots(ctx, repo)
	if err != nil {
		ss.Err = r.problem(ss, err)
		return
	}
	ss.Snapshots = len(snaps)
	ss.Shrunk = shrunk(snaps)
	if len(snaps) == 0 {
		ss.Err = ""
		return // nothing to keep, prune or check yet
	}
	// Due: a week since the last success, give or take a pass's timing; or the last attempt failed.
	if !force && !ss.Maintained.IsZero() && now.Sub(ss.Maintained) < Interval-12*time.Hour && ss.Err == "" {
		return
	}
	ss.Attempted, ss.Err, ss.Waiting = now, "", false
	log := r.log().With("source", s.ID)

	// What retention would remove, without a lock; only then the real thing, which locks the repository.
	sets, removed, err := r.retention(ctx, &noLock, s, repo, snaps, true)
	if err == nil && removed > 0 {
		sets, removed, err = r.retention(ctx, r.Restic, s, repo, snaps, false)
	}
	ss.Sets, ss.Removed = sets, removed
	if err != nil {
		ss.Err = r.problem(ss, fmt.Errorf("retention: %w", err))
		log.Warn("retention failed", "error", err)
		return
	}
	if removed > 0 {
		if err := r.Restic.Prune(ctx, repo); err != nil {
			ss.Err = r.problem(ss, fmt.Errorf("pruning: %w", err))
			log.Warn("prune failed", "error", err)
			return
		}
		ss.Size = dirSize(dir)
		if after, err := r.Restic.Snapshots(ctx, repo); err == nil {
			ss.Snapshots = len(after)
		}
	}
	n := ss.NextSubset
	if n < 1 || n > Subsets {
		n = 1
	}
	subset := fmt.Sprintf("%d/%d", n, Subsets)
	// Without a lock first; a problem is confirmed with the lock (a backup writing as it ran can look like one).
	err = noLock.Check(ctx, repo, subset)
	if err != nil {
		err = r.Restic.Check(ctx, repo, subset)
	}
	if err != nil {
		ss.Err = r.problem(ss, fmt.Errorf("check (%s of the data): %w", subset, err))
		log.Warn("check failed", "subset", subset, "error", err)
		return
	}
	ss.Checked, ss.Subset, ss.NextSubset = r.now(), subset, n%Subsets+1
	ss.Maintained = now
	log.Info("maintained", "removed", removed, "checked", subset)
}

// retention applies each set's policy (or, with dryRun, works out what it would do) and reports what it removed.
func (r *Runner) retention(ctx context.Context, rr *restic.Runner, s JobSource, repo restic.Repo, snaps []restic.Snapshot, dryRun bool) ([]SetRun, int, error) {
	sets := Policies(snaps)
	if len(sets) == 0 {
		p := s.Policy
		if p.Validate() != nil {
			p = restic.DefaultPolicy
		}
		p = p.WithFloor(FloorDays)
		f, err := rr.ForgetAll(ctx, repo, p, dryRun)
		return []SetRun{{Policy: p, Removed: f.Removed}}, f.Removed, err
	}
	var runs []SetRun
	total := 0
	for _, set := range sets {
		p := set.Policy.WithFloor(FloorDays)
		f, err := rr.Forget(ctx, repo, p, []string{set.Tag}, dryRun)
		runs = append(runs, SetRun{Set: strings.TrimPrefix(set.Tag, setTagPrefix), Policy: p, Removed: f.Removed})
		total += f.Removed
		if err != nil {
			return runs, total, err
		}
	}
	return runs, total, nil
}

const setTagPrefix = "squirrel-set:"

// SetPolicy is a hub set's retention, as its snapshots say.
type SetPolicy struct {
	Tag    string // squirrel-set:<id>
	Policy restic.Policy
}

// Policies finds each hub set in snaps and its policy: the newest snapshot with a valid policy tag decides, and a set
// that never sent one gets the default. Snapshots without a set tag aren't a hub's and get no retention.
func Policies(snaps []restic.Snapshot) []SetPolicy {
	sorted := append([]restic.Snapshot(nil), snaps...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time.After(sorted[j].Time) })
	policy := map[string]*restic.Policy{}
	var order []string
	for _, snap := range sorted {
		var set string
		var p *restic.Policy
		for _, t := range snap.Tags {
			if strings.HasPrefix(t, setTagPrefix) {
				set = t
			} else if pol, ok, err := restic.ParsePolicyTag(t); ok && err == nil {
				p = &pol
			}
		}
		if set == "" {
			continue
		}
		cur, seen := policy[set]
		if !seen {
			order = append(order, set)
		}
		if cur == nil {
			policy[set] = p
		}
	}
	sort.Strings(order)
	out := make([]SetPolicy, 0, len(order))
	for _, set := range order {
		p := restic.DefaultPolicy
		if policy[set] != nil {
			p = *policy[set]
		}
		out = append(out, SetPolicy{Tag: set, Policy: p})
	}
	return out
}

// shrunk lists the sets (or "" for untagged snapshots) whose newest snapshot, per host and paths, is far smaller than
// the one before, by the hub's own guard.
func shrunk(snaps []restic.Snapshot) []string {
	type key struct{ host, paths, set string }
	newest := map[key][2]*restic.Snapshot{}
	for i := range snaps {
		s := &snaps[i]
		k := key{host: s.Host, paths: strings.Join(s.Paths, "\x00")}
		for _, t := range s.Tags {
			if strings.HasPrefix(t, setTagPrefix) {
				k.set = strings.TrimPrefix(t, setTagPrefix)
			}
		}
		pair := newest[k]
		switch {
		case pair[0] == nil || s.Time.After(pair[0].Time):
			pair[1], pair[0] = pair[0], s
		case pair[1] == nil || s.Time.After(pair[1].Time):
			pair[1] = s
		}
		newest[k] = pair
	}
	seen := map[string]bool{}
	var out []string
	for k, pair := range newest {
		now, prev := pair[0], pair[1]
		if prev == nil || now.Summary == nil {
			continue
		}
		size := backup.Size{Files: now.Summary.TotalFilesProcessed, Bytes: now.Summary.TotalBytesProcessed}
		name := k.set
		if name == "" {
			name = strings.Join(now.Paths, ", ")
		}
		if (backup.Guard{}).Check(size, prev) != nil && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// problem describes err for the dashboard, noting a lock held by a backup (the next pass retries).
func (r *Runner) problem(ss *SourceState, err error) string {
	if errors.Is(err, restic.ErrLocked) {
		ss.Waiting = true
		return "a backup was running; the next pass tries again"
	}
	return err.Error()
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// dirSize is the size of the files under dir.
func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}
