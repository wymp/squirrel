package target

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// Watcher is the hub's side: it asks each target the hub backs up to about its space, every Interval, and keeps the
// answers for the dashboard and the alerts.
type Watcher struct {
	// Dests lists the targets to ask (the backup job's destinations, without this unit's own).
	Dests    func(ctx context.Context) ([]Dest, error)
	HTTP     *http.Client
	Interval time.Duration // default 30 minutes
	Log      *slog.Logger

	mu      sync.Mutex
	states  map[string]Watched
	trigger chan struct{}
}

// Dest is a target to ask, by its repository and account.
type Dest struct {
	ID, URL, User, Password string
}

// Watched is the latest answer from a target.
type Watched struct {
	Status  *Status
	Err     string
	NoStats bool // the target doesn't report its space
	Checked time.Time
}

// Run checks the targets now, then every Interval and whenever Trigger is called, until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	every := w.Interval
	if every == 0 {
		every = 30 * time.Minute
	}
	for {
		w.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		case <-w.triggered():
			// Several changes at once (a pairing writes the configuration more than once) make one check.
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}
}

// Trigger asks for a check soon: the configuration changed, so there may be a new target.
func (w *Watcher) Trigger() {
	select {
	case w.triggered() <- struct{}{}:
	default:
	}
}

func (w *Watcher) triggered() chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.trigger == nil {
		w.trigger = make(chan struct{}, 1)
	}
	return w.trigger
}

// Check asks every target once.
func (w *Watcher) Check(ctx context.Context) {
	dests, err := w.Dests(ctx)
	if err != nil {
		if w.Log != nil {
			w.Log.Warn("target status: listing the targets", "err", err)
		}
		return
	}
	next := map[string]Watched{}
	for _, d := range dests {
		st, err := FetchStatus(ctx, w.HTTP, d.URL, d.User, d.Password)
		got := Watched{Status: st, Checked: time.Now()}
		switch {
		case errors.Is(err, ErrNoStatus):
			got.NoStats = true
		case err != nil:
			got.Err = err.Error()
			// Keep the last answer while the target can't be reached; the backups' own alerts say it's unreachable.
			w.mu.Lock()
			got.Status = w.states[d.ID].Status
			w.mu.Unlock()
		}
		next[d.ID] = got
	}
	w.mu.Lock()
	w.states = next
	w.mu.Unlock()
}

// Get returns the latest answer from a target.
func (w *Watcher) Get(id string) (Watched, bool) {
	if w == nil {
		return Watched{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	s, ok := w.states[id]
	return s, ok
}
