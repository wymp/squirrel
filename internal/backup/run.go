package backup

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/wymp/squirrel/internal/restic"
)

// Guard errors (S07, invariant 3): a refused run makes no snapshot and always alerts.
var (
	ErrMarkerMissing = errors.New("backup: the set's marker is missing (is the drive or folder there?)")
	ErrShrunk        = errors.New("backup: the set shrank suddenly since its last snapshot")
)

// Guard refuses suspicious input.
type Guard struct {
	// ShrinkFraction is how much smaller (in files or bytes) than its last snapshot a set may be; default 0.3.
	ShrinkFraction float64
	// MinFiles and MinBytes are the smallest drops that count, so small sets can change freely; defaults 10 files
	// and 100 MiB.
	MinFiles int64
	MinBytes int64
}

// Size is how big a set is now.
type Size struct {
	Files, Bytes int64
	Unreadable   int // directories that couldn't be read
}

// Measure counts a set's regular files and their size, skipping the sets nested in it.
func Measure(ctx context.Context, p Planned) (Size, error) {
	skip := map[string]bool{}
	for _, e := range p.Excludes {
		skip[e] = true
	}
	var sz Size
	err := filepath.WalkDir(p.Path, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == p.Path {
				return err
			}
			sz.Unreadable++
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() && skip[path] {
			return fs.SkipDir
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				sz.Files++
				sz.Bytes += info.Size()
			}
		}
		return nil
	})
	return sz, err
}

// Check compares a set's size now with its last snapshot.
func (g Guard) Check(now Size, last *restic.Snapshot) error {
	if last == nil || last.Summary == nil {
		return nil
	}
	frac := g.ShrinkFraction
	if frac <= 0 {
		frac = 0.3
	}
	minFiles := g.MinFiles
	if minFiles <= 0 {
		minFiles = 10
	}
	minBytes := g.MinBytes
	if minBytes <= 0 {
		minBytes = 100 << 20
	}
	was := last.Summary
	if was.TotalFilesProcessed-now.Files >= minFiles && float64(now.Files) < float64(was.TotalFilesProcessed)*(1-frac) {
		return fmt.Errorf("%w: %d files, down from %d", ErrShrunk, now.Files, was.TotalFilesProcessed)
	}
	// Files emptied or truncated where they are keep their count; their size gives them away.
	if was.TotalBytesProcessed-now.Bytes >= minBytes && float64(now.Bytes) < float64(was.TotalBytesProcessed)*(1-frac) {
		return fmt.Errorf("%w: %s, down from %s", ErrShrunk, human(now.Bytes), human(was.TotalBytesProcessed))
	}
	return nil
}

// Destination is a repository a hub backs up to: one per target (S20).
type Destination struct {
	ID, Name string
	Repo     restic.Repo
	// Skip lists the sets that don't go to this destination.
	Skip []string
	// LimitUpload is the upload limit, in KiB/s; 0 is none.
	LimitUpload int
}

// Result is one set's run to one destination.
type Result struct {
	Set         string    `json:"set"`
	Destination string    `json:"destination"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	Snapshot    string    `json:"snapshot,omitempty"`
	Files       int64     `json:"files,omitempty"`
	Bytes       int64     `json:"bytes,omitempty"`
	Added       int64     `json:"added,omitempty"` // new data stored, after deduplication and compression
	// Refused is the guard's reason; no snapshot was made.
	Refused string `json:"refused,omitempty"`
	Err     string `json:"error,omitempty"`
	// Incomplete: the snapshot was made, but some files couldn't be read.
	Incomplete bool `json:"incomplete,omitempty"`
	// Override: the shrink guard was overridden for this run.
	Override bool `json:"override,omitempty"`
}

// OK reports whether the run made a complete snapshot.
func (r Result) OK() bool { return r.Snapshot != "" && r.Err == "" && r.Refused == "" && !r.Incomplete }

// Runner runs sets to destinations.
type Runner struct {
	Restic *restic.Runner
	// Host is the snapshots' host name: the unit ID.
	Host  string
	Guard Guard
	// Timeout bounds each set's run to each destination (spike 0004); default 12 hours.
	Timeout time.Duration
	HTTP    *http.Client
	// Override lists sets whose shrink guard is overridden this time (a person checked; logged).
	Override map[string]bool
	Log      *slog.Logger
}

// Run backs up each set to each destination, independently: one failing never stops the others.
func (r *Runner) Run(ctx context.Context, sets []Planned, dests []Destination) []Result {
	log := r.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	var results []Result
	for _, set := range sets {
		var size Size
		var setErr error
		if set.Marker != "" {
			if _, err := os.Stat(filepath.Join(set.Path, set.Marker)); err != nil {
				setErr = ErrMarkerMissing
			}
		}
		if setErr == nil {
			size, setErr = Measure(ctx, set)
		}
		for _, dest := range dests {
			if slices.Contains(dest.Skip, set.ID) {
				continue
			}
			res := Result{Set: set.ID, Destination: dest.ID, Start: time.Now().UTC()}
			if setErr != nil {
				if errors.Is(setErr, ErrMarkerMissing) {
					res.Refused = setErr.Error()
				} else {
					res.Err = setErr.Error()
				}
			} else {
				r.one(ctx, set, size, dest, &res)
			}
			res.End = time.Now().UTC()
			switch {
			case res.Refused != "":
				log.Warn("backup refused", "set", set.ID, "destination", dest.ID, "reason", res.Refused)
			case res.Err != "":
				log.Error("backup failed", "set", set.ID, "destination", dest.ID, "err", res.Err)
			default:
				log.Info("backup done", "set", set.ID, "destination", dest.ID, "snapshot", res.Snapshot,
					"files", res.Files, "added", res.Added, "incomplete", res.Incomplete, "override", res.Override)
			}
			results = append(results, res)
		}
	}
	return results
}

func (r *Runner) one(ctx context.Context, set Planned, size Size, dest Destination, res *Result) {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = 12 * time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	quick, qcancel := context.WithTimeout(ctx, 30*time.Second)
	err := restic.Reachable(quick, r.HTTP, dest.Repo)
	qcancel()
	if errors.Is(err, restic.ErrNotExist) {
		err = r.Restic.Init(ctx, dest.Repo)
	}
	if err != nil {
		res.Err = err.Error()
		return
	}
	snaps, err := r.Restic.Snapshots(ctx, dest.Repo, set.Tag())
	if err != nil {
		res.Err = err.Error()
		return
	}
	var last *restic.Snapshot
	for i := range snaps {
		if snaps[i].Host == r.Host && (last == nil || snaps[i].Time.After(last.Time)) {
			last = &snaps[i]
		}
	}
	if err := r.Guard.Check(size, last); err != nil {
		if !r.Override[set.ID] {
			res.Refused = err.Error()
			return
		}
		res.Override = true
	}
	// The set's retention travels with each snapshot; the target applies the newest one (task 0042).
	tags := []string{set.Tag()}
	if set.Policy.Validate() == nil {
		tags = append(tags, set.Policy.Tag())
	}
	sum, err := r.Restic.Backup(ctx, dest.Repo, restic.BackupOptions{
		Paths: []string{set.Path}, Excludes: ExcludePatterns(set.Excludes), Tags: tags, Host: r.Host,
		LimitUpload: dest.LimitUpload,
	})
	if sum != nil {
		res.Snapshot, res.Files, res.Bytes, res.Added = sum.SnapshotID, sum.TotalFilesProcessed, sum.TotalBytesProcessed, sum.DataAddedPacked
	}
	switch {
	case errors.Is(err, restic.ErrIncomplete):
		res.Incomplete = true
	case err != nil:
		res.Err = err.Error()
	}
}

// AppendHistory adds results to a history file (JSON lines).
func AppendHistory(path string, results []Result) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, r := range results {
		if err := enc.Encode(r); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}

// ReadHistory returns the last n results, oldest first. A missing file is an empty history.
func ReadHistory(path string, n int) ([]Result, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var all []Result
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r Result
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			all = append(all, r)
			if len(all) > 2*n && n > 0 {
				all = all[len(all)-n:]
			}
		}
	}
	if n > 0 && len(all) > n {
		all = all[len(all)-n:]
	}
	return all, sc.Err()
}

func human(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
