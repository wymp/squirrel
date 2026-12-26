// Package usage keeps a history of how full the data volume is, and estimates when it fills (task 0024).
package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
	"time"

	"github.com/wymp/squirrel/internal/atomicfile"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/storage"
)

// Sample is the volume's space at one time.
type Sample struct {
	Time time.Time `json:"t"`
	Used int64     `json:"used"`
	Size int64     `json:"size"`
}

// Defaults for the history and the estimate.
const (
	Interval = 6 * time.Hour        // between samples
	Keep     = 120 * 24 * time.Hour // how long samples are kept
	Window   = 30 * 24 * time.Hour  // the growth rate is fitted over this much history
	// MinSpan and MinSamples are the least history a rate is fitted from.
	MinSpan    = 3 * 24 * time.Hour
	MinSamples = 4
	// LocalBackupFactor is the space a GB of files takes on a unit that also keeps its own backups: the files, plus
	// their repository with some history (task 0024).
	LocalBackupFactor = 2.1
	// Horizon: a volume filling later than this isn't given a date.
	Horizon = 10 * 365 * 24 * time.Hour
)

// History is the samples, in a file in the manager's state.
type History struct {
	Path string

	mu      sync.Mutex
	loaded  bool
	samples []Sample
}

func (h *History) load() error {
	if h.loaded {
		return nil
	}
	data, err := os.ReadFile(h.Path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &h.samples); err != nil {
			return fmt.Errorf("usage: %s: %w", h.Path, err)
		}
	}
	h.loaded = true
	return nil
}

// Record adds a sample if the last one is at least Interval old, dropping samples older than Keep.
func (h *History) Record(s Sample) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.load(); err != nil {
		return false, err
	}
	if n := len(h.samples); n > 0 && s.Time.Sub(h.samples[n-1].Time) < Interval && s.Time.After(h.samples[n-1].Time) {
		return false, nil
	}
	kept := h.samples[:0]
	for _, old := range h.samples {
		if s.Time.Sub(old.Time) < Keep && old.Time.Before(s.Time) {
			kept = append(kept, old)
		}
	}
	h.samples = append(kept, s)
	data, err := json.Marshal(h.samples)
	if err != nil {
		return false, err
	}
	return true, atomicfile.Write(h.Path, append(data, '\n'), 0o600)
}

// Samples returns a copy of the history, oldest first.
func (h *History) Samples() ([]Sample, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.load(); err != nil {
		return nil, err
	}
	return append([]Sample(nil), h.samples...), nil
}

// Estimate is how full the volume is and where it's heading.
type Estimate struct {
	Time       time.Time
	Size, Used int64
	Free       int64 // what's left for data (the filesystem's available space)
	// HasRate: there's enough history for Rate, the growth in bytes a day (negative when shrinking), fitted over the
	// history since Since.
	HasRate bool
	Rate    float64
	Since   time.Time
	// Full is roughly when the volume fills at that rate; zero if it isn't filling, or not within Horizon.
	Full time.Time
	// Factor is the space a byte of new files takes (LocalBackupFactor where the unit backs itself up), and
	// RoomForFiles how many more bytes of files fit.
	Factor       float64
	RoomForFiles int64
}

// Percent is how full the volume is.
func (e *Estimate) Percent() float64 {
	if e.Size <= 0 {
		return 0
	}
	return 100 * float64(e.Size-e.Free) / float64(e.Size)
}

// PerDay is Rate in whole bytes.
func (e *Estimate) PerDay() int64 { return int64(e.Rate) }

// DaysLeft is how many days until Full (rounded down), if it's set.
func (e *Estimate) DaysLeft() int {
	if e.Full.IsZero() {
		return 0
	}
	return int(e.Full.Sub(e.Time).Hours() / 24)
}

// Calculate estimates from the history and the volume now: a least-squares line through the used space over the
// last Window, once it spans MinSpan with MinSamples.
func Calculate(history []Sample, now Sample, free int64, factor float64) *Estimate {
	if factor <= 0 {
		factor = 1
	}
	e := &Estimate{Time: now.Time, Size: now.Size, Used: now.Used, Free: free, Factor: factor, RoomForFiles: int64(float64(free) / factor)}
	var pts []Sample
	for _, s := range history {
		if now.Time.Sub(s.Time) <= Window && s.Time.Before(now.Time) {
			pts = append(pts, s)
		}
	}
	pts = append(pts, now)
	if len(pts) < MinSamples || now.Time.Sub(pts[0].Time) < MinSpan {
		return e
	}
	// Days since the first point, so the numbers stay small.
	var sx, sy, sxx, sxy float64
	t0 := pts[0].Time
	for _, p := range pts {
		x := p.Time.Sub(t0).Hours() / 24
		y := float64(p.Used)
		sx, sy, sxx, sxy = sx+x, sy+y, sxx+x*x, sxy+x*y
	}
	n := float64(len(pts))
	den := n*sxx - sx*sx
	if den == 0 {
		return e
	}
	e.HasRate, e.Rate, e.Since = true, (n*sxy-sx*sy)/den, t0
	// Under a megabyte a day is noise, not filling.
	if e.Rate > 1<<20 {
		days := float64(free) / e.Rate
		if d := time.Duration(days * 24 * float64(time.Hour)); days < Horizon.Hours()/24 && !math.IsInf(days, 0) {
			e.Full = now.Time.Add(d)
		}
	}
	return e
}

// Reconciler samples the data volume and keeps the latest estimate.
type Reconciler struct {
	Storage func(ctx context.Context) (*storage.Status, error)
	History *History
	// LocalBackups reports whether the unit keeps its own backups on its volume (a hub that's also a target).
	LocalBackups func() bool
	Now          func() time.Time

	mu     sync.Mutex
	latest *Estimate
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "usage" }

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	st, err := r.Storage(ctx)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if !st.Mounted || st.Size <= 0 {
		r.set(nil)
		return reconcile.Outcome{Message: "no data volume mounted"}, nil
	}
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	// Used counts what the filesystem reserves for root as used, so used plus free is the size.
	s := Sample{Time: now.UTC(), Used: st.Size - st.Free, Size: st.Size}
	hist, err := r.History.Samples()
	if err != nil {
		return reconcile.Outcome{}, err
	}
	factor := 1.0
	if r.LocalBackups != nil && r.LocalBackups() {
		factor = LocalBackupFactor
	}
	e := Calculate(hist, s, st.Free, factor)
	r.set(e)
	recorded, err := r.History.Record(s)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	return reconcile.Outcome{Changed: recorded, Message: e.Summary()}, nil
}

func (r *Reconciler) set(e *Estimate) {
	r.mu.Lock()
	r.latest = e
	r.mu.Unlock()
}

// Latest is the last estimate; nil without a data volume.
func (r *Reconciler) Latest() *Estimate {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.latest
}

// Summary is the estimate in a line.
func (e *Estimate) Summary() string {
	msg := fmt.Sprintf("%.0f%% used, %s free", e.Percent(), Human(e.Free))
	switch {
	case !e.HasRate:
		msg += "; a few days' history gives an estimate"
	case !e.Full.IsZero():
		msg += fmt.Sprintf("; full in about %s at %s a day", Days(e.DaysLeft()), Human(int64(e.Rate)))
	case e.Rate > 1<<20:
		msg += fmt.Sprintf("; growing %s a day, not full for years", Human(int64(e.Rate)))
	default:
		msg += "; not growing"
	}
	return msg
}

// Days says a number of days roughly: "12 days", "5 weeks", "7 months", "3 years".
func Days(d int) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case d < 21:
		return plural(d, "day")
	case d < 90:
		return plural(d/7, "week")
	case d < 730:
		return plural(d/30, "month")
	}
	return plural(d/365, "year")
}

// Human is a size in binary units.
func Human(b int64) string {
	if b < 0 {
		return "-" + Human(-b)
	}
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
