package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wymp/squirrel/internal/atomicfile"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/restic"
)

// The manager and the backup service (task 0035): the manager, which can't read the folders, writes a job file
// describing every set and destination; squirrel-backup.service, which can read them (as a member of Syncthing's
// group) but holds no other state, runs it and appends the results to the history the manager shows.

// Paths and units on a unit.
const (
	Unit        = "squirrel-backup.service"
	JobFile     = "/var/lib/squirrel/backup-job/job.json"
	HistoryFile = "/var/lib/squirrel/backup/history.jsonl"
	// SelfURL is the unit's own rest-server repository for its own backups (task 0036).
	SelfURL = "http://127.0.0.1:8085/" + config.SelfSourceID + "/"
	// FolderMarker is Syncthing's folder marker, a folder set's marker (S05, S07).
	FolderMarker = ".stfolder"
)

// Job is everything a run needs, including the destinations' secrets; it's readable only by the backup service's
// group.
type Job struct {
	Host         string    `json:"host"`
	Sets         []Set     `json:"sets"`
	Destinations []JobDest `json:"destinations"`
	Guard        Guard     `json:"guard"`
	// Override lists sets whose shrink guard is overridden on the next run (a person checked).
	Override []string `json:"override,omitempty"`
}

// JobDest is a destination with its secrets.
type JobDest struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	URL          string `json:"url"`
	User         string `json:"user"`
	RESTPassword string `json:"rest_password"`
	RepoPassword string `json:"repo_password"`
	config.DestSettings
}

// Destinations returns the job's destinations for the runner.
func (j Job) destinations() []Destination {
	out := make([]Destination, len(j.Destinations))
	for i, d := range j.Destinations {
		out[i] = Destination{ID: d.ID, Name: d.Name, Repo: restic.Repo{Location: d.URL, Password: d.RepoPassword, RESTUser: d.User, RESTPassword: d.RESTPassword},
			Skip: d.Skip, LimitUpload: d.UploadKiB}
	}
	return out
}

// RunJob runs a job file and appends the results to the history. It's what squirrel-backup.service does.
func RunJob(ctx context.Context, r *Runner, jobFile, history string) ([]Result, error) {
	data, err := os.ReadFile(jobFile)
	if err != nil {
		return nil, err
	}
	var job Job
	if err := json.Unmarshal(data, &job); err != nil {
		return nil, fmt.Errorf("backup: the job file: %w", err)
	}
	if len(job.Sets) == 0 || len(job.Destinations) == 0 {
		return nil, nil
	}
	plan, err := Plan(job.Sets)
	if err != nil {
		return nil, err
	}
	r.Host, r.Guard = job.Host, job.Guard
	r.Override = map[string]bool{}
	for _, id := range job.Override {
		r.Override[id] = true
	}
	results := r.Run(ctx, plan, job.destinations())
	if err := AppendHistory(history, results); err != nil {
		return results, err
	}
	return results, nil
}

// PolicyFor turns a configured retention into restic's.
func PolicyFor(r config.Retention) restic.Policy {
	switch r.Preset {
	case config.RetentionInbox:
		return restic.Policy{Within: "30d"}
	case config.RetentionCustom:
		p := restic.Policy{Daily: r.Daily, Weekly: r.Weekly, Monthly: r.Monthly, Yearly: r.Yearly}
		if r.WithinDays > 0 {
			p.Within = fmt.Sprintf("%dd", r.WithinDays)
		}
		return p
	}
	return restic.DefaultPolicy
}

// Folder is a Syncthing folder: a folder set by default (S05).
type Folder struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

// FolderLister lists Syncthing's folders.
type FolderLister interface {
	Folders(ctx context.Context) ([]Folder, error)
}

// Services starts the backup service (through squirrel-helper).
type Services interface {
	Start(ctx context.Context, unit string) error
}

// Secrets is the manager's secret store.
type Secrets interface {
	Get(name string) (string, bool)
}

// Reconciler keeps the job file current and starts the daily run.
type Reconciler struct {
	Config   func() *config.Document
	Secrets  Secrets
	Folders  FolderLister
	Services Services
	JobFile  string
	History  string
	Now      func() time.Time

	mu        sync.Mutex
	started   time.Time       // when this manager last started a run
	overrides map[string]bool // shrink-guard overrides for the next run
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "backups" }

// Override allows the next run of a set past the shrink guard (a person checked; the run records it).
func (r *Reconciler) Override(setID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.overrides == nil {
		r.overrides = map[string]bool{}
	}
	r.overrides[setID] = true
}

// Job builds the job the configuration calls for.
func (r *Reconciler) Job(ctx context.Context) (*Job, error) {
	doc := r.Config()
	b := doc.Backups
	job := &Job{Host: doc.Unit.ID}
	if r.Folders != nil {
		folders, err := r.Folders.Folders(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing Syncthing's folders: %w", err)
		}
		for _, f := range folders {
			fb := b.Folders[f.ID]
			if fb.Skip {
				continue
			}
			name := f.Label
			if name == "" {
				name = f.ID
			}
			job.Sets = append(job.Sets, Set{ID: "folder-" + f.ID, Name: name, Path: filepath.Clean(f.Path), Marker: FolderMarker, Policy: PolicyFor(fb.Retention)})
		}
	}
	for _, s := range b.Sets {
		job.Sets = append(job.Sets, Set{ID: s.ID, Name: s.Name, Path: filepath.Clean(s.Path), Policy: PolicyFor(s.Retention)})
	}
	// A unit that's also a target backs up to itself, locally, as a source like any other (task 0036). The target
	// reconciler, which runs first, gives it its secrets.
	if doc.HasSelfSource() {
		rest, _ := r.Secrets.Get(config.SourceRESTSecret(config.SelfSourceID))
		repo, _ := r.Secrets.Get(config.SourceRepoSecret(config.SelfSourceID))
		if rest != "" && repo != "" {
			job.Destinations = append(job.Destinations, JobDest{ID: config.SelfSourceID, Name: "This unit",
				URL: "rest:" + SelfURL, User: config.SelfSourceID, RESTPassword: rest, RepoPassword: repo,
				DestSettings: config.DestSettings{Skip: b.Self.Skip}})
		}
	}
	for _, d := range b.Destinations {
		rest, _ := r.Secrets.Get(config.DestRESTSecret(d.ID))
		repo, _ := r.Secrets.Get(config.DestRepoSecret(d.ID))
		job.Destinations = append(job.Destinations, JobDest{ID: d.ID, Name: d.Name, URL: d.URL, User: d.User, RESTPassword: rest, RepoPassword: repo, DestSettings: d.DestSettings})
	}
	r.mu.Lock()
	for id := range r.overrides {
		job.Override = append(job.Override, id)
	}
	r.mu.Unlock()
	sort.Strings(job.Override)
	if _, err := Plan(job.Sets); err != nil {
		return nil, err
	}
	return job, nil
}

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	doc := r.Config()
	if !doc.Capabilities.SyncHub {
		return reconcile.Outcome{Message: "off (not a sync hub)"}, nil
	}
	job, err := r.Job(ctx)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	changed, err := writeJob(r.JobFile, job)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if len(job.Destinations) == 0 {
		return reconcile.Outcome{Changed: changed, Message: "no backup target yet"}, nil
	}
	var did []string
	if changed {
		did = append(did, "job updated")
	}
	if r.due() {
		if err := r.Start(ctx); err != nil {
			return reconcile.Outcome{Changed: changed}, err
		}
		did = append(did, "daily run started")
	}
	msg := fmt.Sprintf("%d set%s to %d target%s, daily at %s", len(job.Sets), plural(len(job.Sets)), len(job.Destinations), plural(len(job.Destinations)), timeOf(doc))
	if len(did) > 0 {
		msg += "; " + strings.Join(did, ", ")
	}
	return reconcile.Outcome{Changed: len(did) > 0, Message: msg}, nil
}

// Start starts a run now (the dashboard's "Back up now", or the schedule). Overrides go with it.
func (r *Reconciler) Start(ctx context.Context) error {
	if job, err := r.Job(ctx); err == nil {
		if _, err := writeJob(r.JobFile, job); err != nil {
			return err
		}
	}
	if err := r.Services.Start(ctx, Unit); err != nil {
		return err
	}
	r.mu.Lock()
	r.started = r.now()
	r.overrides = nil
	r.mu.Unlock()
	return nil
}

// due reports whether today's run hasn't started yet and its time has come: started neither by this manager nor, as
// the history shows, before a restart.
func (r *Reconciler) due() bool {
	now := r.now()
	h, m := 2, 30
	fmt.Sscanf(timeOf(r.Config()), "%d:%d", &h, &m)
	at := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if now.Before(at) {
		return false
	}
	r.mu.Lock()
	started := r.started
	r.mu.Unlock()
	if !started.Before(at) {
		return false
	}
	hist, _ := ReadHistory(r.History, 1)
	return len(hist) == 0 || hist[len(hist)-1].Start.Before(at)
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func timeOf(doc *config.Document) string {
	if doc.Backups.Time != "" {
		return doc.Backups.Time
	}
	return config.DefaultBackupTime
}

// writeJob writes the job file, 0640 in a directory that's setgid to the backup service's group, if it changed.
func writeJob(path string, job *Job) (bool, error) {
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return false, err
	}
	return atomicfile.WriteIfChanged(path, append(data, '\n'), 0o640)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
