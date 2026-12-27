package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/wymp/squirrel/internal/storage"
)

// A factory reset (task 0018): squirrel's configuration and state go, and the unit starts again in setup mode, as if
// newly installed. The unit's identity (its key, card and Syncthing identity) stays, and so does the data on its
// drives unless the owner also erases it.

// ResetUnit is the transient unit a reset runs in: it stops the manager, which asked for it.
const ResetUnit = "squirrel-factory-reset"

// Helper is squirrel-helper's path on a unit.
const Helper = "/usr/sbin/squirrel-helper"

// ResetServices are stopped before their state goes; the manager starts what the fresh configuration needs.
var ResetServices = []string{
	"squirrel-manager.service", "squirrel-syncthing.service", "squirrel-caddy.service", "squirrel-rest-server.service",
	"squirrel-backup.service", "squirrel-maintenance.service", "squirrel-restore.service", "squirrel-copy.service",
}

// ResetDirs are the directories under /var/lib/squirrel whose contents a reset removes: the manager's configuration
// and secrets, Syncthing's configuration and database, and every service's jobs and state. Not identity (the unit
// key), caddy (its certificates), unit.json (public facts) or rollback.json (which releases failed).
var ResetDirs = []string{
	"manager", "syncthing", "caddy-config", "restic-auth", "backup-job", "backup", "maintenance-job", "maintenance",
	"restore-job", "restore", "copy-job", "copy",
}

// ResetDelay is how long a reset waits before stopping the manager, so the manager's answer to the owner ("The unit
// is resetting") reaches their browser first.
var ResetDelay = 3 * time.Second

// FactoryReset does a reset, in ResetUnit. stateRoot is /var/lib/squirrel.
func FactoryReset(ctx context.Context, run Runner, pool *storage.Pool, stateRoot string, erase bool) error {
	select {
	case <-time.After(ResetDelay):
	case <-ctx.Done():
		return ctx.Err()
	}
	for _, unit := range ResetServices {
		if _, err := run.Run(ctx, Systemctl, "stop", "--", unit); err != nil {
			return fmt.Errorf("stopping %s: %w", unit, err)
		}
	}
	var errs []error
	if erase && pool != nil {
		if err := pool.Erase(ctx); err != nil {
			errs = append(errs, fmt.Errorf("erasing the drives: %w", err))
		}
	}
	for _, d := range ResetDirs {
		if err := emptyDir(filepath.Join(stateRoot, d)); err != nil {
			errs = append(errs, err)
		}
	}
	// The manager starts in setup mode whatever happened, so the owner can see it and try again.
	if _, err := run.Run(context.WithoutCancel(ctx), Systemctl, "start", "--no-block", "--", "squirrel-manager.service"); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// emptyDir removes what's in dir, keeping dir itself (its owner and mode come from tmpfiles).
func emptyDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// startReset runs FactoryReset in ResetUnit, outside the helper's own service, and returns once it's started.
func startReset(ctx context.Context, run Runner, erase bool) error {
	args := []string{"--unit", ResetUnit, "--quiet", "--no-block"}
	// What the helper's own service was given (in tests, loop devices as drives).
	if os.Getenv("SQUIRREL_STORAGE_ALLOW_LOOP") == "1" {
		args = append(args, "--setenv", "SQUIRREL_STORAGE_ALLOW_LOOP=1")
	}
	args = append(args, "--", Helper, "factory-reset")
	if erase {
		args = append(args, "--erase")
	}
	_, err := run.Run(ctx, storage.SystemdRun, args...)
	return err
}
