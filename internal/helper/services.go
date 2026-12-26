package helper

import (
	"context"

	"github.com/wymp/squirrel/internal/storage"
)

// Services controls squirrel's systemd services through the helper, for reconcilers.
type Services struct {
	Client *Client
}

// State reports whether unit is running and whether it starts at boot.
func (s Services) State(ctx context.Context, unit string) (active, enabled bool, err error) {
	var st ServiceStatus
	if err := s.Client.Call(ctx, "service.status", ServiceArgs{Unit: unit}, &st); err != nil {
		return false, false, err
	}
	return st.State == "active", st.Enabled, nil
}

// SetEnabled starts and enables unit, or stops and disables it.
func (s Services) SetEnabled(ctx context.Context, unit string, enabled bool) error {
	op := "service.disable"
	if enabled {
		op = "service.enable"
	}
	return s.Client.Call(ctx, op, ServiceArgs{Unit: unit}, nil)
}

// Start starts a service without waiting for it to finish starting.
func (s Services) Start(ctx context.Context, unit string) error {
	return s.Client.Call(ctx, "service.start", ServiceArgs{Unit: unit}, nil)
}

// Reload asks a service to reload its configuration.
func (s Services) Reload(ctx context.Context, unit string) error {
	return s.Client.Call(ctx, "service.reload", ServiceArgs{Unit: unit}, nil)
}

// Restart restarts a running service, or starts it.
func (s Services) Restart(ctx context.Context, unit string) error {
	return s.Client.Call(ctx, "service.restart", ServiceArgs{Unit: unit}, nil)
}

// Storage is the data pool, through the helper, for the dashboard.
type Storage struct {
	Client *Client
}

// Drives lists the attached drives.
func (s Storage) Drives(ctx context.Context) ([]storage.Drive, error) {
	var d []storage.Drive
	err := s.Client.Call(ctx, "storage.list", NoArgs{}, &d)
	return d, err
}

// Status reports the pool's state.
func (s Storage) Status(ctx context.Context) (*storage.Status, error) {
	var st storage.Status
	if err := s.Client.Call(ctx, "storage.status", NoArgs{}, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// Add erases a drive and adds it to the pool: more space (storage.ModeLinear) or a mirror (storage.ModeMirror).
func (s Storage) Add(ctx context.Context, device, mode, keySuffix string) error {
	return s.Client.Call(ctx, "storage.add", AddArgs{PrepareArgs: PrepareArgs{Device: device, KeySuffix: keySuffix}, Mode: mode}, nil)
}

// Stop takes the volume down (a drive went missing).
func (s Storage) Stop(ctx context.Context) error {
	return s.Client.Call(ctx, "storage.stop", NoArgs{}, nil)
}

// Start brings the volume up again.
func (s Storage) Start(ctx context.Context) error {
	return s.Client.Call(ctx, "storage.start", NoArgs{}, nil)
}

// AllowDegraded lets a mirror carry on with a drive missing.
func (s Storage) AllowDegraded(ctx context.Context) error {
	return s.Client.Call(ctx, "storage.allow-degraded", NoArgs{}, nil)
}

// Prepare erases a drive and makes it the pool, given the unit key's last characters.
func (s Storage) Prepare(ctx context.Context, device, keySuffix string) error {
	return s.Client.Call(ctx, "storage.prepare", PrepareArgs{Device: device, KeySuffix: keySuffix}, nil)
}
