package storage

import (
	"context"
	"fmt"

	"github.com/wymp/squirrel/internal/reconcile"
)

// Control is the pool, through the helper, for the manager's reconciler.
type Control interface {
	Status(ctx context.Context) (*Status, error)
	Stop(ctx context.Context) error
	Start(ctx context.Context) error
	Continue(ctx context.Context) (done bool, err error)
}

// Reconciler watches the pool each pass (task 0022). A drive gone from a linear pool takes the volume down at once,
// stopping the services that use it, rather than leaving them to fail on their next write; a mirror carries on by
// itself, and the alert says so. When every drive is back, it brings the volume up again, and the other reconcilers
// start their services.
type Reconciler struct {
	Pool Control
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "storage" }

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	st, err := r.Pool.Status(ctx)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if !st.Prepared {
		return reconcile.Outcome{Message: "no data drive yet"}, nil
	}
	var missing []string
	for _, d := range st.Drives {
		if !d.Present {
			missing = append(missing, d.Describe())
		}
	}
	switch {
	case st.Mounted && len(missing) > 0 && st.Mode != ModeMirror:
		if err := r.Pool.Stop(ctx); err != nil {
			return reconcile.Outcome{Changed: true}, fmt.Errorf("a drive went missing (%s), and taking the volume down failed: %w", missing[0], err)
		}
		return reconcile.Outcome{Changed: true, Message: fmt.Sprintf("a drive went missing (%s): the volume is down until it's back", missing[0])}, nil
	case !st.Mounted && len(missing) == 0:
		if err := r.Pool.Start(ctx); err != nil {
			return reconcile.Outcome{}, fmt.Errorf("every drive is there, but the volume didn't come up: %w", err)
		}
		return reconcile.Outcome{Changed: true, Message: "every drive is back: the volume is up"}, nil
	case st.Mounted && len(missing) > 0:
		return reconcile.Outcome{Message: fmt.Sprintf("the mirror is running without %s", missing[0])}, nil
	case !st.Mounted:
		return reconcile.Outcome{Message: fmt.Sprintf("the volume is down: %s is missing", missing[0])}, nil
	}
	if st.Replacing != nil {
		done, err := r.Pool.Continue(ctx)
		switch {
		case err != nil:
			return reconcile.Outcome{}, fmt.Errorf("replacing a drive: %w", err)
		case done:
			return reconcile.Outcome{Changed: true, Message: "the old drive has left the pool"}, nil
		}
		return reconcile.Outcome{Message: "replacing a drive: copying the data onto the new one"}, nil
	}
	n := len(st.Drives)
	return reconcile.Outcome{Message: fmt.Sprintf("the volume is up on %d drive%s", n, plural(n))}, nil
}
