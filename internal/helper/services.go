package helper

import (
	"context"
	"time"

	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/syncthing"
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

// Running reports whether unit is running, which for a oneshot (a backup run, a restore) is "activating" until it
// finishes.
func (s Services) Running(ctx context.Context, unit string) (bool, error) {
	var st ServiceStatus
	if err := s.Client.Call(ctx, "service.status", ServiceArgs{Unit: unit}, &st); err != nil {
		return false, err
	}
	switch st.State {
	case "active", "activating", "deactivating", "reloading", "refreshing":
		return true, nil
	}
	return false, nil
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

// Replace erases a drive and puts it in the place of the pool drive old.
func (s Storage) Replace(ctx context.Context, old, device, keySuffix string) error {
	return s.Client.Call(ctx, "storage.replace", ReplaceArgs{PrepareArgs: PrepareArgs{Device: device, KeySuffix: keySuffix}, Old: old}, nil)
}

// Continue moves a drive replacement along.
func (s Storage) Continue(ctx context.Context) (bool, error) {
	var out struct {
		Done bool `json:"done"`
	}
	err := s.Client.Call(ctx, "storage.continue", NoArgs{}, &out)
	return out.Done, err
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

// PrepareCopy erases a drive and makes it an offline copy drive (task 0038).
func (s Storage) PrepareCopy(ctx context.Context, device, keySuffix string) (*storage.Drive, error) {
	var d storage.Drive
	if err := s.Client.Call(ctx, "copy.prepare", PrepareArgs{Device: device, KeySuffix: keySuffix}, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// System is the helper's view of updates and restarts, for the manager (task 0014).
type System struct {
	Client *Client
}

// RebootRequired reports whether an update needs a restart, and which packages.
func (s System) RebootRequired(ctx context.Context) (bool, []string, error) {
	var r RebootRequired
	err := s.Client.Call(ctx, "system.reboot-required", NoArgs{}, &r)
	return r.Required, r.Packages, err
}

// Updates reports how automatic updates are going.
func (s System) Updates(ctx context.Context) (lastCheck, lastUpgrade, lastRun time.Time, errs []string, err error) {
	var u Updates
	err = s.Client.Call(ctx, "system.updates", NoArgs{}, &u)
	return u.LastCheck, u.LastUpgrade, u.LastRun, u.Errors, err
}

// ImportSyncthing makes an existing Syncthing's identity, devices and folders this unit's.
func (s System) ImportSyncthing(ctx context.Context, cert, key, config string) (*syncthing.ImportResult, error) {
	var res syncthing.ImportResult
	if err := s.Client.Call(ctx, "syncthing.import", ImportArgs{Cert: cert, Key: key, Config: config}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Reboot restarts the unit, saying why.
func (s System) Reboot(ctx context.Context, reason string) error {
	return s.Client.Call(ctx, "system.reboot", RebootArgs{Reason: reason}, nil)
}

// FactoryReset resets the unit to setup mode, erasing its drives too if erase is set (task 0018). It returns once the
// reset has started; the manager is stopped and started again in it.
func (s System) FactoryReset(ctx context.Context, keySuffix string, erase bool) error {
	return s.Client.Call(ctx, "system.factory-reset", ResetArgs{KeySuffix: keySuffix, Erase: erase}, nil)
}
