// Package reconcile runs idempotent reconcilers (decision S11): each brings one part of the system into line with
// the desired-state configuration, and is always safe to run again. The runner runs them all at start, whenever it
// is triggered (the configuration changed), and on a fixed interval, and keeps each one's latest result.
package reconcile

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Reconciler converges one part of the system. Reconcile must be idempotent: running it twice in a row changes
// nothing the second time.
type Reconciler interface {
	Name() string
	Reconcile(ctx context.Context) (Outcome, error)
}

// Outcome describes what one run did.
type Outcome struct {
	Changed bool   // the run changed the system
	Message string // a short human-readable summary
}

// Result is a reconciler's latest run.
type Result struct {
	Outcome
	Err      string `json:",omitempty"`
	Finished time.Time
	Duration time.Duration
}

// Runner runs reconcilers in order, one pass at a time.
type Runner struct {
	reconcilers []Reconciler
	interval    time.Duration
	trigger     chan struct{}

	mu      sync.Mutex
	results map[string]Result
	passes  int
}

// NewRunner returns a runner for reconcilers, run in the given order, with a periodic pass every interval (zero
// for none).
func NewRunner(interval time.Duration, reconcilers ...Reconciler) *Runner {
	return &Runner{
		reconcilers: reconcilers,
		interval:    interval,
		trigger:     make(chan struct{}, 1),
		results:     map[string]Result{},
	}
}

// Trigger asks for a pass as soon as possible. Triggers during a pass coalesce into one more pass.
func (r *Runner) Trigger() {
	select {
	case r.trigger <- struct{}{}:
	default:
	}
}

// Run makes passes until ctx is done.
func (r *Runner) Run(ctx context.Context) {
	var tick <-chan time.Time
	if r.interval > 0 {
		t := time.NewTicker(r.interval)
		defer t.Stop()
		tick = t.C
	}
	r.Pass(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.trigger:
		case <-tick:
		}
		r.Pass(ctx)
	}
}

// Pass runs every reconciler once, in order. A failing reconciler doesn't stop the others.
func (r *Runner) Pass(ctx context.Context) {
	for _, rec := range r.reconcilers {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		out, err := safeReconcile(ctx, rec)
		res := Result{Outcome: out, Finished: time.Now(), Duration: time.Since(start)}
		if err != nil {
			res.Err = err.Error()
		}
		r.mu.Lock()
		r.results[rec.Name()] = res
		r.mu.Unlock()
	}
	r.mu.Lock()
	r.passes++
	r.mu.Unlock()
}

// Results returns each reconciler's latest result, and the number of completed passes.
func (r *Runner) Results() (map[string]Result, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]Result, len(r.results))
	for k, v := range r.results {
		out[k] = v
	}
	return out, r.passes
}

func safeReconcile(ctx context.Context, rec Reconciler) (out Outcome, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("reconciler %s panicked: %v", rec.Name(), p)
		}
	}()
	return rec.Reconcile(ctx)
}
