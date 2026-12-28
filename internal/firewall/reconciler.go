package firewall

import (
	"context"

	"github.com/wymp/squirrel/internal/reconcile"
)

// Reconciler keeps squirrel's table loaded, and loads it again if something flushed it.
type Reconciler struct {
	Apply func(ctx context.Context) (loaded bool, err error) // helper.System.ApplyFirewall
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "firewall" }

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	loaded, err := r.Apply(ctx)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	return reconcile.Outcome{Changed: loaded, Message: "squirrel's localhost-only ports closed from outside"}, nil
}
