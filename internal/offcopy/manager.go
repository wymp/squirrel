package offcopy

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/wymp/squirrel/internal/atomicfile"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/storage"
)

// Services starts the copy service and tells whether it's running (through squirrel-helper).
type Services interface {
	Start(ctx context.Context, unit string) error
	Running(ctx context.Context, unit string) (bool, error)
}

// Secrets is the manager's secret store.
type Secrets interface {
	Get(name string) (string, bool)
}

// Manager starts copies from the dashboard and reports on them.
type Manager struct {
	Config     func() *config.Document
	Secrets    Secrets
	Services   Services
	JobFile    string // default JobFile
	StatusFile string // default StatusFile
}

// Errors for the owner.
var (
	ErrBusy      = errors.New("a copy is already running")
	ErrNotTarget = errors.New("this unit keeps no backups to copy: it isn't a backup target")
	ErrNothing   = errors.New("there's nothing to copy yet")
)

// Job is the copy to the drive with this LUKS UUID: every repository the target keeps, revoked sources' too.
func (m *Manager) Job(drive string) (*Job, error) {
	doc := m.Config()
	if !doc.Capabilities.BackupTarget {
		return nil, ErrNotTarget
	}
	job := &Job{Drive: drive}
	for _, s := range doc.KeptSources() {
		if pw, ok := m.Secrets.Get(config.SourceRepoSecret(s.ID)); ok && pw != "" {
			job.Sources = append(job.Sources, JobSource{ID: s.ID, Name: s.Name, Password: pw})
		}
	}
	if len(job.Sources) == 0 {
		return nil, ErrNothing
	}
	return job, nil
}

// Start starts a copy to the drive with this LUKS UUID.
func (m *Manager) Start(ctx context.Context, drive string) error {
	if !storage.ValidUUID(drive) {
		return errors.New("offcopy: not a drive's UUID")
	}
	if m.Running(ctx) {
		return ErrBusy
	}
	job, err := m.Job(drive)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.Write(or(m.JobFile, JobFile), data, 0o640); err != nil {
		return err
	}
	return m.Services.Start(ctx, Unit)
}

// Running reports whether a copy is running (an error counts as running: don't start another blind).
func (m *Manager) Running(ctx context.Context) bool {
	// The drive opens first (up to half a minute, if it was just plugged in), while the copy waits for it.
	for _, unit := range []string{DriveUnit, Unit} {
		if running, err := m.Services.Running(ctx, unit); err != nil || running {
			return true
		}
	}
	return false
}

// Status is the latest copy's; nil if there's never been one.
func (m *Manager) Status() (*Status, error) { return ReadStatus(or(m.StatusFile, StatusFile)) }
