// Package restic runs the bundled restic for squirrel's backups (decision S04, task 0031).
//
// Secrets never appear on a command line, where any user could read them: the repository password goes to restic
// through an inherited pipe (RESTIC_PASSWORD_FILE=/dev/fd/3), and rest-server credentials through the environment
// (RESTIC_REST_USERNAME and RESTIC_REST_PASSWORD), which only the same user and root can read. restic's exit codes are
// mapped to errors the runner can act on, and every call is bounded by its context: restic retries a failing backend
// for minutes (spike 0004), so callers check Reachable first and set a deadline.
package restic

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Binary is restic on a unit (the squirrel-restic package).
const Binary = "/usr/libexec/squirrel/restic"

// Repo is a repository and what it takes to open it.
type Repo struct {
	// Location is a local path or rest:https://host/path/ (without credentials).
	Location string
	Password string
	// RESTUser and RESTPassword are the rest-server account, for rest: locations.
	RESTUser, RESTPassword string
}

// IsREST reports whether the repository is on a rest-server.
func (r Repo) IsREST() bool { return strings.HasPrefix(r.Location, "rest:") }

// Errors restic reports through its exit codes (restic 0.17 and later).
var (
	ErrNotExist      = errors.New("restic: the repository doesn't exist")
	ErrLocked        = errors.New("restic: the repository is locked by another run")
	ErrWrongPassword = errors.New("restic: wrong repository password")
	// ErrIncomplete: the snapshot was made, but some files couldn't be read.
	ErrIncomplete  = errors.New("restic: some files couldn't be read")
	ErrUnreachable = errors.New("restic: the repository can't be reached")
)

// Error is any other failure, with the end of restic's output.
type Error struct {
	Command string
	Code    int
	Output  string
}

func (e *Error) Error() string {
	return fmt.Sprintf("restic %s: exit %d: %s", e.Command, e.Code, e.Output)
}

// Runner runs restic.
type Runner struct {
	Binary   string
	CacheDir string // restic's cache; empty uses restic's default under $HOME
	// Env is added to restic's environment (for example HOME, or TMPDIR).
	Env []string
	// RetryLock, if set, makes restic wait this long for another run's lock instead of failing with ErrLocked: a
	// backup waits for the target's maintenance, and maintenance for a backup (task 0042).
	RetryLock time.Duration
	// NoLock runs without taking the repository's lock: only for reading, and only where no one else can prune
	// (a target, whose sources can only append).
	NoLock bool
}

// NewPassword returns a new random repository password (256 bits).
func NewPassword() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand doesn't fail on Linux
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// run runs `restic <args>` against repo, sending stdout to out (if not nil) and returning the end of stderr in errors.
func (r *Runner) run(ctx context.Context, repo Repo, out io.Writer, args ...string) error {
	return r.runFrom(ctx, repo, nil, out, args...)
}

// runFrom runs restic on repo, with from as the repository it reads from (restic's --from-repo: copy, and init
// --copy-chunker-params). from's password goes through a pipe too, as fd 4.
func (r *Runner) runFrom(ctx context.Context, repo Repo, from *Repo, out io.Writer, args ...string) error {
	if repo.Location == "" || repo.Password == "" {
		return errors.New("restic: repository location and password are required")
	}
	if from != nil && (from.Location == "" || from.Password == "" || from.IsREST()) {
		return errors.New("restic: a local source repository and its password are required")
	}
	// Global options go before the command, so they can't land after a backup's "--".
	full := []string{"--repo", repo.Location}
	if r.CacheDir != "" {
		full = append(full, "--cache-dir", r.CacheDir)
	}
	if r.NoLock {
		full = append(full, "--no-lock")
	} else if r.RetryLock > 0 {
		full = append(full, "--retry-lock", r.RetryLock.String())
	}
	if from != nil {
		full = append(full, "--from-repo", from.Location)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, r.binary(), full...)
	cmd.WaitDelay = 10 * time.Second
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	defer pr.Close()
	cmd.ExtraFiles = []*os.File{pr} // fd 3
	cmd.Env = append(baseEnv(), r.Env...)
	cmd.Env = append(cmd.Env, "RESTIC_PASSWORD_FILE=/dev/fd/3")
	if from != nil {
		fr, fw, err := os.Pipe()
		if err != nil {
			pw.Close()
			return err
		}
		defer fr.Close()
		cmd.ExtraFiles = append(cmd.ExtraFiles, fr) // fd 4
		cmd.Env = append(cmd.Env, "RESTIC_FROM_PASSWORD_FILE=/dev/fd/4")
		_, err = io.WriteString(fw, from.Password+"\n")
		fw.Close()
		if err != nil {
			pw.Close()
			return err
		}
	}
	if repo.IsREST() {
		cmd.Env = append(cmd.Env, "RESTIC_REST_USERNAME="+repo.RESTUser, "RESTIC_REST_PASSWORD="+repo.RESTPassword)
	}
	var stderr tail
	cmd.Stdout = out
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		pw.Close()
		return err
	}
	// The password is a few bytes, well under the pipe's buffer, so this never blocks.
	_, werr := io.WriteString(pw, repo.Password+"\n")
	pw.Close()
	err = cmd.Wait()
	if werr != nil && err == nil {
		return werr
	}
	return classify(ctx, args[0], err, stderr.String())
}

func (r *Runner) binary() string {
	if r.Binary != "" {
		return r.Binary
	}
	return Binary
}

// baseEnv is the environment restic gets: only what it needs, not the caller's (which may hold other secrets).
func baseEnv() []string {
	env := []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	for _, k := range []string{"HOME", "TMPDIR", "XDG_CACHE_HOME", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func classify(ctx context.Context, command string, err error, stderr string) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("restic %s: %w", command, ctx.Err())
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return fmt.Errorf("restic %s: %w", command, err)
	}
	switch exit.ExitCode() {
	case 3:
		return ErrIncomplete
	case 10:
		return ErrNotExist
	case 11:
		return ErrLocked
	case 12:
		return ErrWrongPassword
	}
	return &Error{Command: command, Code: exit.ExitCode(), Output: stderr}
}

// Init creates the repository.
func (r *Runner) Init(ctx context.Context, repo Repo) error {
	return r.run(ctx, repo, nil, "init")
}

// Exists reports whether the repository exists and opens with its password.
// InitCopy creates repo with from's chunker parameters, so copies from it into repo deduplicate (restic init
// --copy-chunker-params).
func (r *Runner) InitCopy(ctx context.Context, repo, from Repo) error {
	return r.runFrom(ctx, repo, &from, io.Discard, "init", "--copy-chunker-params")
}

// Copy copies the snapshots repo doesn't have yet from from; only the data repo lacks is transferred.
func (r *Runner) Copy(ctx context.Context, repo, from Repo) error {
	return r.runFrom(ctx, repo, &from, io.Discard, "copy")
}

func (r *Runner) Exists(ctx context.Context, repo Repo) (bool, error) {
	err := r.run(ctx, repo, io.Discard, "cat", "config")
	if errors.Is(err, ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// BackupOptions describe one backup run.
type BackupOptions struct {
	Paths    []string
	Excludes []string // patterns, as restic's --exclude
	Tags     []string
	Host     string // the snapshot's host name; restic's default is the machine's
	// Parent, if set, is the snapshot to compare against; otherwise restic picks the latest with the same paths,
	// host and tags.
	Parent string
	// LimitUpload limits the upload to the repository, in KiB/s; 0 is no limit.
	LimitUpload int
	// Extra arguments, for options squirrel doesn't model (tests, tuning).
	Extra []string
}

// Summary is restic's report at the end of a backup.
type Summary struct {
	SnapshotID          string    `json:"snapshot_id"`
	FilesNew            int64     `json:"files_new"`
	FilesChanged        int64     `json:"files_changed"`
	FilesUnmodified     int64     `json:"files_unmodified"`
	DataAdded           int64     `json:"data_added"`
	DataAddedPacked     int64     `json:"data_added_packed"`
	TotalFilesProcessed int64     `json:"total_files_processed"`
	TotalBytesProcessed int64     `json:"total_bytes_processed"`
	TotalDuration       float64   `json:"total_duration"`
	BackupStart         time.Time `json:"backup_start"`
	BackupEnd           time.Time `json:"backup_end"`
}

// Backup makes a snapshot. A backup that couldn't read some files returns its summary and ErrIncomplete.
func (r *Runner) Backup(ctx context.Context, repo Repo, opts BackupOptions) (*Summary, error) {
	if len(opts.Paths) == 0 {
		return nil, errors.New("restic: nothing to back up")
	}
	args := []string{"backup", "--json", "--quiet"}
	if opts.Host != "" {
		args = append(args, "--host", opts.Host)
	}
	for _, t := range opts.Tags {
		args = append(args, "--tag", t)
	}
	for _, e := range opts.Excludes {
		args = append(args, "--exclude", e)
	}
	if opts.Parent != "" {
		args = append(args, "--parent", opts.Parent)
	}
	if opts.LimitUpload > 0 {
		args = append(args, "--limit-upload", strconv.Itoa(opts.LimitUpload))
	}
	args = append(args, opts.Extra...)
	args = append(args, "--")
	args = append(args, opts.Paths...)
	var out bytes.Buffer
	err := r.run(ctx, repo, &out, args...)
	var sum *Summary
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var msg struct {
			Type string `json:"message_type"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) == nil && msg.Type == "summary" {
			sum = &Summary{}
			if jerr := json.Unmarshal(sc.Bytes(), sum); jerr != nil {
				return nil, fmt.Errorf("restic backup: reading its summary: %w", jerr)
			}
		}
	}
	if err != nil && !errors.Is(err, ErrIncomplete) {
		return nil, err
	}
	if sum == nil {
		return nil, errors.New("restic backup: no summary in its output")
	}
	return sum, err
}

// Snapshot is one snapshot in a repository.
type Snapshot struct {
	ID      string    `json:"id"`
	ShortID string    `json:"short_id"`
	Time    time.Time `json:"time"`
	Host    string    `json:"hostname"`
	Paths   []string  `json:"paths"`
	Tags    []string  `json:"tags"`
	Parent  string    `json:"parent"`
	Summary *struct {
		TotalFilesProcessed int64 `json:"total_files_processed"`
		TotalBytesProcessed int64 `json:"total_bytes_processed"`
	} `json:"summary"`
}

// Snapshots lists snapshots, optionally only those with all of tags.
func (r *Runner) Snapshots(ctx context.Context, repo Repo, tags ...string) ([]Snapshot, error) {
	args := []string{"snapshots", "--json"}
	if len(tags) > 0 {
		args = append(args, "--tag", strings.Join(tags, ","))
	}
	var out bytes.Buffer
	if err := r.run(ctx, repo, &out, args...); err != nil {
		return nil, err
	}
	var snaps []Snapshot
	if err := json.Unmarshal(out.Bytes(), &snaps); err != nil {
		return nil, fmt.Errorf("restic snapshots: %w", err)
	}
	return snaps, nil
}

// Policy is a retention policy (S06): always time windows, never "the last N snapshots", so a burst of bad snapshots
// can't push good history out.
type Policy struct {
	Daily, Weekly, Monthly int
	// Yearly < 0 keeps one snapshot a year forever.
	Yearly int
	// Within keeps every snapshot newer than this duration, in restic's form (for example "30d"); used alone for
	// inbox-style sets.
	Within string
}

// DefaultPolicy is S06's default: 14 daily, 8 weekly, 24 monthly, yearly forever.
var DefaultPolicy = Policy{Daily: 14, Weekly: 8, Monthly: 24, Yearly: -1}

// Validate refuses a policy that keeps nothing.
func (p Policy) Validate() error {
	if p.Daily < 0 || p.Weekly < 0 || p.Monthly < 0 {
		return errors.New("restic: negative retention")
	}
	if p.Within != "" && !withinRE(p.Within) {
		return fmt.Errorf("restic: retention window %q: want a number of days, like 30d", p.Within)
	}
	if p.Daily == 0 && p.Weekly == 0 && p.Monthly == 0 && p.Yearly == 0 && p.Within == "" {
		return errors.New("restic: a retention policy must keep something")
	}
	return nil
}

func withinRE(s string) bool {
	n, ok := strings.CutSuffix(s, "d")
	v, err := strconv.Atoi(n)
	return ok && err == nil && v > 0 && v < 100000
}

func (p Policy) args() []string {
	var a []string
	add := func(flag string, n int) {
		if n > 0 {
			a = append(a, flag, strconv.Itoa(n))
		}
	}
	add("--keep-daily", p.Daily)
	add("--keep-weekly", p.Weekly)
	add("--keep-monthly", p.Monthly)
	if p.Yearly < 0 {
		a = append(a, "--keep-yearly", "unlimited")
	} else {
		add("--keep-yearly", p.Yearly)
	}
	if p.Within != "" {
		a = append(a, "--keep-within", p.Within)
	}
	return a
}

// PolicyTagPrefix starts the tag a hub puts on each snapshot to tell the target the set's retention (task 0042).
const PolicyTagPrefix = "squirrel-keep:"

// Tag is the policy as a snapshot tag, like "squirrel-keep:daily-14.weekly-8.monthly-24.yearly-all": readable in
// `restic snapshots`, and free of commas (restic's tag separator).
func (p Policy) Tag() string {
	var parts []string
	add := func(name string, n int) {
		if n > 0 {
			parts = append(parts, name+"-"+strconv.Itoa(n))
		}
	}
	add("daily", p.Daily)
	add("weekly", p.Weekly)
	add("monthly", p.Monthly)
	if p.Yearly < 0 {
		parts = append(parts, "yearly-all")
	} else {
		add("yearly", p.Yearly)
	}
	if p.Within != "" {
		parts = append(parts, "within-"+p.Within)
	}
	return PolicyTagPrefix + strings.Join(parts, ".")
}

// ParsePolicyTag reads a policy tag. ok is false if tag isn't one; a malformed one is an error.
func ParsePolicyTag(tag string) (p Policy, ok bool, err error) {
	rest, ok := strings.CutPrefix(tag, PolicyTagPrefix)
	if !ok {
		return Policy{}, false, nil
	}
	seen := map[string]bool{}
	for _, part := range strings.Split(rest, ".") {
		name, val, _ := strings.Cut(part, "-")
		if seen[name] {
			return Policy{}, true, fmt.Errorf("restic: policy tag %q repeats %s", tag, name)
		}
		seen[name] = true
		if name == "within" {
			p.Within = val
			continue
		}
		var n int
		if name == "yearly" && val == "all" {
			n = -1
		} else if n, err = strconv.Atoi(val); err != nil || n <= 0 || n > 100000 {
			return Policy{}, true, fmt.Errorf("restic: policy tag %q: bad %s", tag, name)
		}
		switch name {
		case "daily":
			p.Daily = n
		case "weekly":
			p.Weekly = n
		case "monthly":
			p.Monthly = n
		case "yearly":
			p.Yearly = n
		default:
			return Policy{}, true, fmt.Errorf("restic: policy tag %q: unknown %q", tag, name)
		}
	}
	if err := p.Validate(); err != nil {
		return Policy{}, true, fmt.Errorf("restic: policy tag %q: %w", tag, err)
	}
	return p, true, nil
}

// WithFloor returns the policy, also keeping every snapshot from the last days days (if it doesn't already).
func (p Policy) WithFloor(days int) Policy {
	if days <= 0 {
		return p
	}
	if n, ok := strings.CutSuffix(p.Within, "d"); ok {
		if v, err := strconv.Atoi(n); err == nil && v >= days {
			return p
		}
	}
	p.Within = strconv.Itoa(days) + "d"
	return p
}

// Forgotten is what a forget removed and kept.
type Forgotten struct {
	Kept, Removed int
}

// Forget applies a retention policy to the snapshots with all of tags (one backup set), grouped by host and paths,
// and reports how many it removed (or, with dryRun, would remove). It doesn't prune: see Prune. It runs on the target,
// directly on the drive (S04): sources can only append.
func (r *Runner) Forget(ctx context.Context, repo Repo, p Policy, tags []string, dryRun bool) (Forgotten, error) {
	if len(tags) == 0 {
		return Forgotten{}, errors.New("restic forget: a backup set's tags are required, so one set's policy never touches another's snapshots")
	}
	return r.forget(ctx, repo, p, dryRun, "--tag", strings.Join(tags, ","))
}

// ForgetAll applies a retention policy to every snapshot in the repository, grouped by host and paths: a restic
// client's repository, whose policy is set on the target.
func (r *Runner) ForgetAll(ctx context.Context, repo Repo, p Policy, dryRun bool) (Forgotten, error) {
	return r.forget(ctx, repo, p, dryRun)
}

func (r *Runner) forget(ctx context.Context, repo Repo, p Policy, dryRun bool, filter ...string) (Forgotten, error) {
	if err := p.Validate(); err != nil {
		return Forgotten{}, err
	}
	// Grouping by tags too would split a set's history whenever its policy tag changed.
	args := append([]string{"forget", "--json", "--group-by", "host,paths"}, filter...)
	if dryRun {
		args = append(args, "--dry-run")
	}
	args = append(args, p.args()...)
	var out bytes.Buffer
	if err := r.run(ctx, repo, &out, args...); err != nil {
		return Forgotten{}, err
	}
	var groups []struct {
		Keep   []json.RawMessage `json:"keep"`
		Remove []json.RawMessage `json:"remove"`
	}
	var f Forgotten
	if b := bytes.TrimSpace(out.Bytes()); len(b) > 0 && !bytes.Equal(b, []byte("null")) {
		if err := json.Unmarshal(b, &groups); err != nil {
			return Forgotten{}, fmt.Errorf("restic forget: reading its report: %w", err)
		}
	}
	for _, g := range groups {
		f.Kept += len(g.Keep)
		f.Removed += len(g.Remove)
	}
	return f, nil
}

// Prune deletes data no snapshot uses any more. On the drive only (S04).
func (r *Runner) Prune(ctx context.Context, repo Repo) error {
	return r.run(ctx, repo, io.Discard, "prune", "--quiet")
}

// Check verifies the repository's structure and, if subset is set (restic's --read-data-subset, like "1/12" or
// "5%"), reads that part of the data.
func (r *Runner) Check(ctx context.Context, repo Repo, subset string) error {
	args := []string{"check", "--quiet"}
	if subset != "" {
		args = append(args, "--read-data-subset", subset)
	}
	return r.run(ctx, repo, io.Discard, args...)
}

// Stats is a repository's size on disk.
type Stats struct {
	TotalSize         int64 `json:"total_size"`
	TotalUncompressed int64 `json:"total_uncompressed_size"`
	SnapshotsCount    int   `json:"snapshots_count"`
}

// Stats reports the repository's size (raw data, as stored).
func (r *Runner) Stats(ctx context.Context, repo Repo) (*Stats, error) {
	var out bytes.Buffer
	if err := r.run(ctx, repo, &out, "stats", "--json", "--mode", "raw-data"); err != nil {
		return nil, err
	}
	var s Stats
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		return nil, fmt.Errorf("restic stats: %w", err)
	}
	return &s, nil
}

// Reachable checks quickly that a repository's storage answers, before a run that restic would otherwise retry for
// minutes (spike 0004). It returns ErrNotExist for reachable storage without a repository, and ErrUnreachable (wrapped)
// when nothing answers.
func Reachable(ctx context.Context, client *http.Client, repo Repo) error {
	if !repo.IsREST() {
		if _, err := os.Stat(filepath.Join(repo.Location, "config")); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if _, derr := os.Stat(repo.Location); derr != nil && !errors.Is(derr, os.ErrNotExist) {
					return fmt.Errorf("%w: %v", ErrUnreachable, derr)
				}
				return ErrNotExist
			}
			return fmt.Errorf("%w: %v", ErrUnreachable, err)
		}
		return nil
	}
	u, err := url.Parse(strings.TrimPrefix(repo.Location, "rest:"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("restic: bad repository URL %q", repo.Location)
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/config"
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(repo.RESTUser, repo.RESTPassword)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotExist
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("restic: the target refused the account (%s)", resp.Status)
	default:
		return fmt.Errorf("%w: %s", ErrUnreachable, resp.Status)
	}
}

// tail keeps the last few KiB written to it (restic's stderr, for error messages).
type tail struct{ b []byte }

const tailMax = 4096

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > tailMax {
		t.b = t.b[len(t.b)-tailMax:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	lines := strings.Split(strings.TrimSpace(string(t.b)), "\n")
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return strings.Join(lines, " | ")
}
