package updates

import (
	"context"
	"github.com/wymp/squirrel/internal/rollback"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/config"
)

type fakeSystem struct {
	required bool
	reboots  []string
}

func (f *fakeSystem) RebootRequired(context.Context) (bool, []string, error) {
	return f.required, []string{"linux-image-rpi-v8"}, nil
}
func (f *fakeSystem) Updates(context.Context) (time.Time, time.Time, time.Time, []string, error) {
	return time.Time{}, time.Time{}, time.Time{}, nil, nil
}
func (f *fakeSystem) Reboot(_ context.Context, reason string) error {
	f.reboots = append(f.reboots, reason)
	return nil
}

func TestInWindow(t *testing.T) {
	day := func(h, m int) time.Time { return time.Date(2026, 12, 26, h, m, 0, 0, time.Local) }
	for _, tc := range []struct {
		window string
		now    time.Time
		open   bool
		start  time.Time
	}{
		{"04:00", day(3, 59), false, day(4, 0)},
		{"04:00", day(4, 0), true, day(4, 0)},
		{"04:00", day(4, 59), true, day(4, 0)},
		{"04:00", day(5, 0), false, day(4, 0).AddDate(0, 0, 1)},
		{"23:30", day(0, 15), true, day(23, 30).AddDate(0, 0, -1)}, // still open after midnight
		{"23:30", day(0, 45), false, day(23, 30)},
	} {
		open, start := InWindow(tc.window, tc.now)
		if open != tc.open || !start.Equal(tc.start) {
			t.Errorf("%s at %s: %v %s, want %v %s", tc.window, tc.now.Format("15:04"), open, start, tc.open, tc.start)
		}
	}
}

func TestReconcile(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	now := time.Date(2026, 12, 26, 4, 10, 0, 0, time.Local)
	busy, uptime := "", 5*time.Hour
	sys := &fakeSystem{}
	r := &Reconciler{
		Config: func() *config.Document { return doc },
		System: sys,
		Busy:   func(context.Context) string { return busy },
		Now:    func() time.Time { return now },
		Uptime: func() (time.Duration, error) { return uptime, nil },
	}
	ctx := context.Background()
	if o, _ := r.Reconcile(ctx); o.Changed || o.Message != "no restart needed" || r.Status() == nil {
		t.Errorf("nothing needed: %+v", o)
	}
	sys.required = true
	busy = "a backup"
	if o, _ := r.Reconcile(ctx); o.Changed || !strings.Contains(o.Message, "waiting for a backup") {
		t.Errorf("busy: %+v", o)
	}
	busy, uptime = "", 20*time.Minute
	if o, _ := r.Reconcile(ctx); o.Changed || !strings.Contains(o.Message, "less than an hour ago") {
		t.Errorf("just restarted: %+v", o)
	}
	uptime = 5 * time.Hour
	doc.Updates.AutoRestart = false
	if o, _ := r.Reconcile(ctx); o.Changed || !strings.Contains(o.Message, "automatic restarts are off") {
		t.Errorf("off: %+v", o)
	}
	doc.Updates.AutoRestart = true
	now = now.Add(2 * time.Hour)
	if o, _ := r.Reconcile(ctx); o.Changed || !strings.Contains(o.Message, "at Dec 27 04:00") {
		t.Errorf("outside the window: %+v", o)
	}
	if len(sys.reboots) != 0 {
		t.Fatalf("restarted: %v", sys.reboots)
	}
	now = now.Add(-2 * time.Hour)
	if o, _ := r.Reconcile(ctx); !o.Changed || len(sys.reboots) != 1 || !strings.Contains(o.Message, "linux-image-rpi-v8") {
		t.Errorf("restart: %+v %v", o, sys.reboots)
	}
}

func TestStatusReportsRollback(t *testing.T) {
	var rb *rollback.Event
	r := &Reconciler{RolledBack: func() *rollback.Event { return rb }}
	if r.Status() != nil {
		t.Error("a status before any check")
	}
	// Just after a rollback the helper is restarting, so there's no check yet; the rollback is reported anyway.
	rb = &rollback.Event{From: "0.3.0", To: "0.2.0"}
	if st := r.Status(); st == nil || st.RolledBack == nil || st.RolledBack.From != "0.3.0" {
		t.Errorf("status %+v", st)
	}
}
