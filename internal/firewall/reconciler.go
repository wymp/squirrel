package firewall

import (
	"context"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/reconcile"
)

// Reconciler keeps squirrel's table matching what the unit is, and loads it again if something flushed it.
type Reconciler struct {
	Config func() *config.Document
	Apply  func(ctx context.Context, hub bool) (loaded bool, err error) // helper.System.ApplyFirewall
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "firewall" }

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	hub := r.Config().Capabilities.SyncHub
	loaded, err := r.Apply(ctx, hub)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	msg := "squirrel's ports only; Syncthing's closed (not a sync hub)"
	if hub {
		msg = "squirrel's ports only; Syncthing's open (a sync hub)"
	}
	return reconcile.Outcome{Changed: loaded, Message: msg}, nil
}
