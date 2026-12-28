package syncthing

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/reconcile"
)

// Unit is Syncthing's systemd service.
const Unit = "squirrel-syncthing.service"

// APIKeySecret names the API key in the manager's secrets.
const APIKeySecret = "syncthing.api_key"

// Services is how the reconciler controls systemd services (through squirrel-helper, S13).
type Services interface {
	State(ctx context.Context, unit string) (active, enabled bool, err error)
	SetEnabled(ctx context.Context, unit string, enabled bool) error
	Restart(ctx context.Context, unit string) error
}

// Secrets is the manager's secret store.
type Secrets interface {
	Get(name string) (string, bool)
	Set(name, value string) error
}

// Reconciler runs Syncthing when the unit is a sync hub, and keeps the settings squirrel owns:
//   - the API key (squirrel's, passed at start) and a GUI password, so nothing on the unit uses the GUI without one;
//   - no self-upgrade (apt updates Syncthing, S23), and no framing by other sites (S10);
//   - the usage-reporting question answered "no" unless the owner has answered it;
//   - new folders on the data volume by default;
//   - folders shared by a device the owner added accepted without asking (the author, 2026-12-28), into the sync
//     directory, where backups find them. Unknown devices still wait for the owner: the device ID is on the card.
//
// Everything else, devices and folders included, is the owner's, through the dashboard or Syncthing's GUI; an owner
// can turn auto-accepting off for one device there.
type Reconciler struct {
	Config   func() *config.Document
	Secrets  Secrets
	Services Services
	EnvFile  string // read by systemd as root for the service: STGUIAPIKEY=...
	URL      string // Syncthing's GUI address, http://127.0.0.1:8384
	SyncDir  string
	// StartTimeout bounds the wait for Syncthing to answer after starting.
	StartTimeout time.Duration
	newClient    func(apiKey string) *Client
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "syncthing" }

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	var changes []string
	active, enabled, err := r.Services.State(ctx, Unit)
	if err != nil {
		return reconcile.Outcome{}, err
	}

	if !r.Config().Capabilities.SyncHub {
		if active || enabled {
			if err := r.Services.SetEnabled(ctx, Unit, false); err != nil {
				return reconcile.Outcome{}, err
			}
			return reconcile.Outcome{Changed: true, Message: "stopped (not a sync hub)"}, nil
		}
		return reconcile.Outcome{Message: "off (not a sync hub)"}, nil
	}

	key, keyChanged, err := r.apiKey()
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if keyChanged {
		changes = append(changes, "API key written")
	}
	if !active || !enabled {
		if err := r.Services.SetEnabled(ctx, Unit, true); err != nil {
			return reconcile.Outcome{}, err
		}
		changes = append(changes, "started")
	} else if keyChanged {
		if err := r.Services.Restart(ctx, Unit); err != nil {
			return reconcile.Outcome{}, err
		}
		changes = append(changes, "restarted")
	}

	c := r.client(key)
	if err := r.waitHealthy(ctx, c); err != nil {
		return reconcile.Outcome{Changed: len(changes) > 0, Message: strings.Join(changes, "; ")}, err
	}
	settled, err := r.settle(ctx, c)
	changes = append(changes, settled...)
	out := reconcile.Outcome{Changed: len(changes) > 0, Message: "running"}
	if len(changes) > 0 {
		out.Message = "running; " + strings.Join(changes, "; ")
	}
	return out, err
}

func (r *Reconciler) client(key string) *Client {
	if r.newClient != nil {
		return r.newClient(key)
	}
	return &Client{URL: r.URL, APIKey: key}
}

// apiKey makes the API key the first time, and keeps the service's environment file in step with it.
func (r *Reconciler) apiKey() (string, bool, error) {
	key, ok := r.Secrets.Get(APIKeySecret)
	if !ok || key == "" {
		b := make([]byte, 24)
		if _, err := rand.Read(b); err != nil {
			return "", false, err
		}
		key = base64.RawURLEncoding.EncodeToString(b)
		if err := r.Secrets.Set(APIKeySecret, key); err != nil {
			return "", false, err
		}
	}
	want := []byte("STGUIAPIKEY=" + key + "\n")
	if cur, err := os.ReadFile(r.EnvFile); err == nil && bytes.Equal(cur, want) {
		return key, false, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(r.EnvFile), ".syncthing.env-*")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(want); err != nil {
		tmp.Close()
		return "", false, err
	}
	if err := tmp.Close(); err != nil {
		return "", false, err
	}
	if err := os.Rename(tmp.Name(), r.EnvFile); err != nil {
		return "", false, err
	}
	return key, true, nil
}

func (r *Reconciler) waitHealthy(ctx context.Context, c *Client) error {
	timeout := r.StartTimeout
	if timeout == 0 {
		timeout = time.Minute
	}
	deadline := time.Now().Add(timeout)
	for {
		if c.Healthy(ctx) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("syncthing isn't answering at %s", c.URL)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

type options struct {
	URAccepted           int `json:"urAccepted"`
	AutoUpgradeIntervalH int `json:"autoUpgradeIntervalH"`
}

type gui struct {
	User                      string `json:"user"`
	Password                  string `json:"password"`
	InsecureAllowFrameLoading bool   `json:"insecureAllowFrameLoading"`
}

type deviceDefaults struct {
	AutoAcceptFolders bool `json:"autoAcceptFolders"`
}

type folderDefaults struct {
	Path        string `json:"path"`
	IgnorePerms bool   `json:"ignorePerms"`
}

// settle patches only the fields that differ from what squirrel wants, so a settled Syncthing sees no writes.
func (r *Reconciler) settle(ctx context.Context, c *Client) ([]string, error) {
	var changes []string

	var o options
	if err := c.Get(ctx, "/rest/config/options", &o); err != nil {
		return changes, err
	}
	patch := map[string]any{}
	if o.AutoUpgradeIntervalH != 0 {
		patch["autoUpgradeIntervalH"] = 0
	}
	if o.URAccepted == 0 { // unanswered; an owner's yes (>0) or no (-1) stands
		patch["urAccepted"] = -1
	}
	if len(patch) > 0 {
		if err := c.Patch(ctx, "/rest/config/options", patch); err != nil {
			return changes, err
		}
		changes = append(changes, "options settled")
	}

	var g gui
	if err := c.Get(ctx, "/rest/config/gui", &g); err != nil {
		return changes, err
	}
	patch = map[string]any{}
	if g.InsecureAllowFrameLoading {
		patch["insecureAllowFrameLoading"] = false
	}
	if g.User == "" || g.Password == "" {
		b := make([]byte, 24)
		if _, err := rand.Read(b); err != nil {
			return changes, err
		}
		patch["user"] = "squirrel"
		patch["password"] = base64.RawURLEncoding.EncodeToString(b) // Syncthing stores a bcrypt hash
	}
	if len(patch) > 0 {
		if err := c.Patch(ctx, "/rest/config/gui", patch); err != nil {
			return changes, err
		}
		changes = append(changes, "GUI settled")
	}

	var d folderDefaults
	if err := c.Get(ctx, "/rest/config/defaults/folder", &d); err != nil {
		return changes, err
	}
	if d.Path != r.SyncDir && !strings.HasPrefix(d.Path, r.SyncDir+"/") {
		if err := c.Patch(ctx, "/rest/config/defaults/folder", map[string]any{"path": r.SyncDir}); err != nil {
			return changes, err
		}
		changes = append(changes, "new folders default to "+r.SyncDir)
	}
	// New folders ignore other devices' permission bits, so files on the hub get Syncthing's own mode (0640 with its
	// umask) and stay readable by its group, which the backup service is in (task 0035). A phone's 0600 file would
	// otherwise be skipped by backups.
	if !d.IgnorePerms {
		if err := c.Patch(ctx, "/rest/config/defaults/folder", map[string]any{"ignorePerms": true}); err != nil {
			return changes, err
		}
		changes = append(changes, "new folders keep files readable for backups")
	}

	// A device the owner adds, here or in Syncthing's GUI, starts from these defaults.
	var dd deviceDefaults
	if err := c.Get(ctx, "/rest/config/defaults/device", &dd); err != nil {
		return changes, err
	}
	if !dd.AutoAcceptFolders {
		if err := c.Patch(ctx, "/rest/config/defaults/device", map[string]any{"autoAcceptFolders": true}); err != nil {
			return changes, err
		}
		changes = append(changes, "folders from added devices are accepted on their own")
	}
	return changes, nil
}
