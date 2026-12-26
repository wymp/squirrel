package maintain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wymp/squirrel/internal/atomicfile"
	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/restic"
)

// Paths and units on a unit.
const (
	Unit      = "squirrel-maintenance.service"
	JobFile   = "/var/lib/squirrel/maintenance-job/job.json"
	StateFile = "/var/lib/squirrel/maintenance/state.json"
	Root      = "/srv/squirrel/data/restic"
)

// RunJob runs a job file and saves the state. It's what squirrel-maintenance.service does.
func RunJob(ctx context.Context, r *Runner, jobFile, stateFile string) (*State, error) {
	data, err := os.ReadFile(jobFile)
	if err != nil {
		return nil, err
	}
	var job Job
	if err := json.Unmarshal(data, &job); err != nil {
		return nil, fmt.Errorf("maintenance: the job file: %w", err)
	}
	st, err := ReadState(stateFile)
	if err != nil {
		return nil, err
	}
	r.Run(ctx, job, st)
	return st, WriteState(stateFile, st)
}

// ReadState reads the state file; a missing one is an empty state.
func ReadState(path string) (*State, error) {
	st := &State{Sources: map[string]*SourceState{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("maintenance: the state file: %w", err)
	}
	if st.Sources == nil {
		st.Sources = map[string]*SourceState{}
	}
	return st, nil
}

// WriteState saves the state, 0640 in a directory that's setgid to the manager's group.
func WriteState(path string, st *State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), 0o640)
}

// Services starts the maintenance service (through squirrel-helper).
type Services interface {
	Start(ctx context.Context, unit string) error
}

// Secrets is the manager's secret store.
type Secrets interface {
	Get(name string) (string, bool)
}

// Reconciler keeps the job file current and starts the daily pass.
type Reconciler struct {
	Config    func() *config.Document
	Secrets   Secrets
	Services  Services
	JobFile   string
	StateFile string
	Now       func() time.Time

	mu      sync.Mutex
	started time.Time
	forced  time.Time // a forced pass was asked for then; the job keeps Force until a pass has started since
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "maintenance" }

// Job builds the job the configuration calls for: every source with a repository password, revoked ones too (their
// repositories are kept, and still pruned).
func (r *Reconciler) Job(force bool) *Job {
	job := &Job{Force: force}
	for _, s := range r.Config().Target.Sources {
		pw, ok := r.Secrets.Get(config.SourceRepoSecret(s.ID))
		if !ok || pw == "" {
			continue
		}
		job.Sources = append(job.Sources, JobSource{ID: s.ID, Name: s.Name, Password: pw, Policy: backup.PolicyFor(s.Retention)})
	}
	return job
}

// ClientPolicy is the retention maintenance applies to a client with retention r: its policy, and the floor.
func ClientPolicy(r config.Retention) restic.Policy { return backup.PolicyFor(r).WithFloor(FloorDays) }

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	doc := r.Config()
	if !doc.Capabilities.BackupTarget {
		return reconcile.Outcome{Message: "off (not a backup target)"}, nil
	}
	job := r.Job(r.forcePending())
	changed, err := writeJob(r.JobFile, job)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if len(job.Sources) == 0 {
		return reconcile.Outcome{Changed: changed, Message: "no repositories yet"}, nil
	}
	var did []string
	if changed {
		did = append(did, "job updated")
	}
	if r.due() {
		if err := r.Start(ctx, false); err != nil {
			return reconcile.Outcome{Changed: changed}, err
		}
		did = append(did, "daily pass started")
	}
	msg := fmt.Sprintf("%d repositor%s, daily at %s", len(job.Sources), map[bool]string{true: "y", false: "ies"}[len(job.Sources) == 1], timeOf(doc))
	if len(did) > 0 {
		msg += "; " + strings.Join(did, ", ")
	}
	return reconcile.Outcome{Changed: len(did) > 0, Message: msg}, nil
}

// Start starts a pass now; force runs every repository's retention and check, however recent (the dashboard's
// "Run maintenance now").
func (r *Reconciler) Start(ctx context.Context, force bool) error {
	now := r.now()
	if force {
		r.mu.Lock()
		r.forced = now
		r.mu.Unlock()
	}
	if _, err := writeJob(r.JobFile, r.Job(r.forcePending())); err != nil {
		return err
	}
	if err := r.Services.Start(ctx, Unit); err != nil {
		return err
	}
	r.mu.Lock()
	r.started = now
	r.mu.Unlock()
	return nil
}

// forcePending reports whether a forced pass was asked for and no pass has run since.
func (r *Reconciler) forcePending() bool {
	r.mu.Lock()
	forced := r.forced
	r.mu.Unlock()
	if forced.IsZero() {
		return false
	}
	st, err := ReadState(r.StateFile)
	if err == nil && !st.Run.Before(forced) {
		r.mu.Lock()
		if r.forced.Equal(forced) {
			r.forced = time.Time{}
		}
		r.mu.Unlock()
		return false
	}
	return true
}

// State reads what maintenance last found.
func (r *Reconciler) State() (*State, error) { return ReadState(r.StateFile) }

// due reports whether today's pass hasn't started yet and its time has come.
func (r *Reconciler) due() bool {
	now := r.now()
	h, m := 4, 30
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
	st, err := ReadState(r.StateFile)
	return err != nil || st.Run.Before(at)
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func timeOf(doc *config.Document) string {
	if doc.Target.MaintenanceTime != "" {
		return doc.Target.MaintenanceTime
	}
	return config.DefaultMaintenanceTime
}

// writeJob writes the job file, 0640 in a directory that's setgid to the maintenance service's group, if it changed.
func writeJob(path string, job *Job) (bool, error) {
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return false, err
	}
	return atomicfile.WriteIfChanged(path, append(data, '\n'), 0o640)
}
