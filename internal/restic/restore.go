package restic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// Getting files back (task 0037): listing a snapshot's directories, streaming a file or a folder out of one, and
// restoring part of one to a directory.

// Node is a file or directory in a snapshot.
type Node struct {
	Name  string    `json:"name"`
	Type  string    `json:"type"` // file, dir, symlink, ...
	Path  string    `json:"path"` // absolute, as it was backed up
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
}

// IsDir reports whether the node is a directory.
func (n Node) IsDir() bool { return n.Type == "dir" }

var snapshotIDRE = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// ValidSnapshotID reports whether id is a snapshot ID or a unique prefix of one (at least restic's 8 characters).
func ValidSnapshotID(id string) bool { return snapshotIDRE.MatchString(id) }

func checkSnapshot(id string) error {
	if !ValidSnapshotID(id) {
		return fmt.Errorf("restic: snapshot ID %q", id)
	}
	return nil
}

func checkPath(p string) error {
	if !strings.HasPrefix(p, "/") || strings.ContainsRune(p, 0) {
		return fmt.Errorf("restic: path %q isn't absolute", p)
	}
	return nil
}

// Ls lists a directory in a snapshot: its direct contents, without the directory itself.
func (r *Runner) Ls(ctx context.Context, repo Repo, snapshot, dir string) ([]Node, error) {
	if err := checkSnapshot(snapshot); err != nil {
		return nil, err
	}
	if err := checkPath(dir); err != nil {
		return nil, err
	}
	dir = strings.TrimSuffix(dir, "/")
	if dir == "" {
		dir = "/"
	}
	var out bytes.Buffer
	if err := r.run(ctx, repo, &out, "ls", "--json", "--", snapshot, dir); err != nil {
		return nil, err
	}
	var nodes []Node
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var msg struct {
			Type string `json:"message_type"`
			Node
		}
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			return nil, fmt.Errorf("restic ls: %w", err)
		}
		// restic lists the directory itself too; only what's inside it counts.
		if msg.Type == "node" && msg.Path != dir {
			nodes = append(nodes, msg.Node)
		}
	}
	return nodes, sc.Err()
}

// Dump writes a file from a snapshot to w, or, for a directory, a zip archive of it.
func (r *Runner) Dump(ctx context.Context, repo Repo, snapshot, path string, zip bool, w io.Writer) error {
	if err := checkSnapshot(snapshot); err != nil {
		return err
	}
	if err := checkPath(path); err != nil {
		return err
	}
	args := []string{"dump"}
	if zip {
		args = append(args, "--archive", "zip")
	}
	return r.run(ctx, repo, w, append(args, "--", snapshot, path)...)
}

// RestoreOptions describe a restore.
type RestoreOptions struct {
	Snapshot string
	// Root is the directory in the snapshot to restore from; Paths, relative to it (each starting with "/"), are what
	// to restore, all of it if none.
	Root  string
	Paths []string
	// Target is the directory the paths land in, as they were under Root.
	Target string
	// Overwrite writes over files already in Target; otherwise they're left alone.
	Overwrite bool
}

// RestoreSummary is restic's report at the end of a restore.
type RestoreSummary struct {
	TotalFiles    int64 `json:"total_files"`
	FilesRestored int64 `json:"files_restored"`
	FilesSkipped  int64 `json:"files_skipped"`
	TotalBytes    int64 `json:"total_bytes"`
	BytesRestored int64 `json:"bytes_restored"`
}

// Restore restores part of a snapshot to a directory.
func (r *Runner) Restore(ctx context.Context, repo Repo, o RestoreOptions) (*RestoreSummary, error) {
	if err := checkSnapshot(o.Snapshot); err != nil {
		return nil, err
	}
	if err := checkPath(o.Root); err != nil {
		return nil, err
	}
	if err := checkPath(o.Target); err != nil {
		return nil, errors.New("restic restore: the target must be an absolute path")
	}
	overwrite := "never"
	if o.Overwrite {
		overwrite = "always"
	}
	args := []string{"restore", "--json", "--target", o.Target, "--overwrite", overwrite}
	for _, p := range o.Paths {
		if err := checkPath(p); err != nil {
			return nil, err
		}
		args = append(args, "--include", EscapePattern(p))
	}
	args = append(args, "--", o.Snapshot+":"+o.Root)
	var out bytes.Buffer
	err := r.run(ctx, repo, &out, args...)
	var sum *RestoreSummary
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var msg struct {
			Type string `json:"message_type"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) == nil && msg.Type == "summary" {
			sum = &RestoreSummary{}
			if jerr := json.Unmarshal(sc.Bytes(), sum); jerr != nil {
				return nil, fmt.Errorf("restic restore: reading its summary: %w", jerr)
			}
		}
	}
	if err != nil {
		return sum, err
	}
	if sum == nil {
		return nil, errors.New("restic restore: no summary in its output")
	}
	return sum, nil
}

// EscapePattern escapes a path for restic's --include and --exclude, so a folder named "[2024] *" means only itself.
func EscapePattern(p string) string {
	var b strings.Builder
	for _, r := range p {
		if strings.ContainsRune(`*?[]\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
