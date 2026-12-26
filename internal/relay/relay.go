// Package relay runs both ends of relaying a target through a hub (decision S08, task 0041) from the configuration:
// on a hub, which targets' keys the tunnel endpoint accepts (revoking at once a target that's removed); on a target
// with no public address, the outbound tunnel to its hub, kept up and restarted when its settings change.
package relay

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/tunnel"
)

// Reconciler keeps the tunnel's two ends in line with the configuration.
type Reconciler struct {
	Config    func() *config.Document
	Secrets   tunnel.Secrets
	Server    *tunnel.Server // the hub's endpoint
	LocalAddr string         // the target's rest-server
	Log       *slog.Logger

	mu       sync.Mutex
	client   *tunnel.Client
	settings config.TargetRelay
	stop     context.CancelFunc
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "relay" }

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	doc := r.Config()
	var msgs []string
	changed := false

	// The hub's side: exactly the configured targets' keys.
	want := map[string]bool{}
	if doc.Capabilities.SyncHub && r.Server != nil {
		for _, t := range doc.Backups.Relayed {
			k, err := tunnel.ParseKey(t.Key)
			if err != nil {
				return reconcile.Outcome{}, fmt.Errorf("relayed target %s: %w", t.ID, err)
			}
			r.Server.Authorize(t.ID, k)
			want[t.ID] = true
		}
	}
	if r.Server != nil {
		for _, id := range r.Server.Authorized() {
			if !want[id] {
				r.Server.Revoke(id)
				changed = true
			}
		}
		if n := len(want); n > 0 {
			up := 0
			for id := range want {
				if r.Server.Connected(id) {
					up++
				}
			}
			msgs = append(msgs, fmt.Sprintf("relaying %d target%s (%d connected)", n, plural(n), up))
		}
	}

	// The target's side: one tunnel, to the hub in the configuration.
	var desired *config.TargetRelay
	if doc.Capabilities.BackupTarget && doc.Target.Relay != nil {
		desired = doc.Target.Relay
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != nil && (desired == nil || *desired != r.settings) {
		r.stop()
		r.client, r.stop = nil, nil
		changed = true
	}
	if desired != nil && r.client == nil {
		key, err := tunnel.Key(r.Secrets, config.TunnelKeySecret)
		if err != nil {
			return reconcile.Outcome{}, err
		}
		host, err := tunnel.ParseKey(desired.HostKey)
		if err != nil {
			return reconcile.Outcome{}, fmt.Errorf("the hub's host key: %w", err)
		}
		c := &tunnel.Client{
			URL: desired.TunnelURL, Key: key, HostKey: host, LocalAddr: r.LocalAddr, Log: r.Log,
			// The hub's certificate needn't be trusted: its SSH host key, pinned at pairing, authenticates it.
			HTTP: &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}},
		}
		runCtx, cancel := context.WithCancel(context.Background())
		go c.Run(runCtx)
		r.client, r.stop, r.settings = c, cancel, *desired
		changed = true
	}
	if r.client != nil {
		state := "connecting"
		if r.client.Connected() {
			state = "connected"
		}
		msgs = append(msgs, "tunnel to "+r.settings.Hub+": "+state)
	}
	if len(msgs) == 0 {
		msgs = append(msgs, "nothing to relay")
	}
	return reconcile.Outcome{Changed: changed, Message: strings.Join(msgs, "; ")}, nil
}

// TargetConnected reports whether this target's tunnel is up, and to which hub.
func (r *Reconciler) TargetConnected() (hub string, up bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil {
		return "", false
	}
	return r.settings.Hub, r.client.Connected()
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
