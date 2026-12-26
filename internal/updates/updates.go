// Package updates restarts the unit when an update needs it, in its window, and reports how automatic updates are
// going (decision S23, task 0014). unattended-upgrades installs the updates (squirrel's apt drop-in); this is the
// manager's side: the restarts unattended-upgrades is told not to do, and the alerts.
package updates

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/rollback"
)

// Window is how long the restart window stays open.
const Window = time.Hour

// MinUptime keeps a unit that still says it needs a restart after one from restarting again and again.
const MinUptime = time.Hour

// Status is what the helper reports, plus when the next restart happens.
type Status struct {
	RebootRequired bool      `json:"reboot_required"`
	Packages       []string  `json:"packages,omitempty"`
	LastCheck      time.Time `json:"last_check,omitzero"`
	LastUpgrade    time.Time `json:"last_upgrade,omitzero"`
	LastRun        time.Time `json:"last_run,omitzero"`
	Errors         []string  `json:"errors,omitempty"`
	Checked        time.Time `json:"checked"`
	// RolledBack is the latest squirrel release put back because it didn't work (task 0014 step 4).
	RolledBack *rollback.Event `json:"rolled_back,omitempty"`
}

// System is the root helper's view, and its restart.
type System interface {
	RebootRequired(ctx context.Context) (required bool, packages []string, err error)
	Updates(ctx context.Context) (lastCheck, lastUpgrade, lastRun time.Time, errs []string, err error)
	Reboot(ctx context.Context, reason string) error
}

// Reconciler checks each pass, and restarts the unit when an update needs it, the window is open, nothing is
// running that a restart would cut short, and the unit has been up a while.
type Reconciler struct {
	Config func() *config.Document
	System System
	// Busy reports work a restart mustn't interrupt (a backup, maintenance), by name; "" when there's none.
	Busy   func(ctx context.Context) string
	Now    func() time.Time
	Uptime func() (time.Duration, error)
	// RolledBack reads the latest rollback (rollback.Latest); nil where there's none.
	RolledBack func() *rollback.Event

	mu     sync.Mutex
	status *Status
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "updates" }

// Status is the latest check with the latest rollback as it stands now, or nil before the first check unless
// there's a rollback to report (the helper may not answer yet just after one, which restarts it).
func (r *Reconciler) Status() *Status {
	r.mu.Lock()
	st := r.status
	r.mu.Unlock()
	if r.RolledBack == nil {
		return st
	}
	rb := r.RolledBack()
	if st == nil {
		if rb == nil {
			return nil
		}
		return &Status{RolledBack: rb}
	}
	cp := *st
	cp.RolledBack = rb
	return &cp
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	now := r.now()
	st := &Status{Checked: now}
	var err error
	if st.RebootRequired, st.Packages, err = r.System.RebootRequired(ctx); err != nil {
		return reconcile.Outcome{}, err
	}
	if st.LastCheck, st.LastUpgrade, st.LastRun, st.Errors, err = r.System.Updates(ctx); err != nil {
		return reconcile.Outcome{}, err
	}
	r.mu.Lock()
	r.status = st
	r.mu.Unlock()

	if !st.RebootRequired {
		return reconcile.Outcome{Message: "no restart needed"}, nil
	}
	u := r.Config().Updates
	why := "an update needs a restart"
	if len(st.Packages) > 0 {
		why += " (" + strings.Join(st.Packages, ", ") + ")"
	}
	if !u.AutoRestart {
		return reconcile.Outcome{Message: why + "; automatic restarts are off"}, nil
	}
	open, next := InWindow(u.RestartWindow, now)
	if !open {
		return reconcile.Outcome{Message: why + "; at " + next.Format("Jan 2 15:04")}, nil
	}
	if r.Busy != nil {
		if b := r.Busy(ctx); b != "" {
			return reconcile.Outcome{Message: why + "; waiting for " + b + " to finish"}, nil
		}
	}
	if r.Uptime != nil {
		if up, err := r.Uptime(); err == nil && up < MinUptime {
			return reconcile.Outcome{Message: why + "; the unit restarted less than an hour ago"}, nil
		}
	}
	if err := r.System.Reboot(ctx, "updates installed overnight need a restart"); err != nil {
		return reconcile.Outcome{}, fmt.Errorf("restarting: %w", err)
	}
	return reconcile.Outcome{Changed: true, Message: "restarting: " + why}, nil
}

// InWindow reports whether the restart window that opens daily at hhmm (local time) is open at now, and when it
// next opens (or opened, if it's open).
func InWindow(hhmm string, now time.Time) (open bool, start time.Time) {
	h, m := 4, 0
	if parts := strings.SplitN(hhmm, ":", 2); len(parts) == 2 {
		if hv, err := strconv.Atoi(parts[0]); err == nil {
			h = hv
		}
		if mv, err := strconv.Atoi(parts[1]); err == nil {
			m = mv
		}
	}
	local := now.Local()
	start = time.Date(local.Year(), local.Month(), local.Day(), h, m, 0, 0, local.Location())
	if local.Before(start) {
		// Yesterday's window may still be open (one that opens just before midnight).
		if y := start.AddDate(0, 0, -1); local.Sub(y) < Window {
			return true, y
		}
		return false, start
	}
	if local.Sub(start) < Window {
		return true, start
	}
	return false, start.AddDate(0, 0, 1)
}

// ProcUptime reads how long the system has been up.
func ProcUptime() (time.Duration, error) {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	f := strings.Fields(string(data))
	if len(f) == 0 {
		return 0, fmt.Errorf("updates: /proc/uptime is empty")
	}
	secs, err := strconv.ParseFloat(f[0], 64)
	return time.Duration(secs * float64(time.Second)), err
}
