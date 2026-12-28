package caddy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/wymp/squirrel/internal/atomicfile"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/reconcile"
)

// DuckDNSTokenSecret and SyncthingKeySecret name the secrets the Caddyfile uses.
const (
	DuckDNSTokenSecret = config.DuckDNSTokenSecret
	SyncthingKeySecret = "syncthing.api_key"
)

// Services is how the reconciler controls systemd services (through squirrel-helper, S13).
type Services interface {
	State(ctx context.Context, unit string) (active, enabled bool, err error)
	SetEnabled(ctx context.Context, unit string, enabled bool) error
	Restart(ctx context.Context, unit string) error
}

// Secrets is the manager's secret store.
type Secrets interface {
	Get(name string) (string, bool)
}

// Validator checks a Caddyfile with Caddy itself before it's applied.
type Validator func(ctx context.Context, caddyfile []byte) error

// Reconciler keeps Caddy running with the Caddyfile the configuration calls for. It always runs: Caddy fronts the
// dashboard in every mode.
type Reconciler struct {
	Config   func() *config.Document
	Secrets  Secrets
	Services Services
	File     string // the Caddyfile; written 0640 into a setgid directory, so Caddy's group can read it
	Validate Validator
	// Overrides for tests and staging.
	Storage   string
	HTTPSPort int
	HTTPPort  int
	ACMECA    string
	// Certs watches the public certificate (nil: not watched).
	Certs *CertCheck
	// SetupNetwork reports whether the setup network is up, so its phones get the Wi-Fi page (nil: never).
	SetupNetwork func() bool
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "caddy" }

// Site builds the site description from the configuration and secrets.
func (r *Reconciler) Site() Site {
	doc := r.Config()
	s := Site{
		UnitID:    doc.Unit.ID,
		Storage:   or(r.Storage, Storage),
		HTTPSPort: orInt(r.HTTPSPort, 443),
		HTTPPort:  orInt(r.HTTPPort, 80),
		ACMECA:    r.ACMECA,
	}
	if doc.Public.Name != "" {
		s.PublicName = doc.Public.Name
		s.Direct = doc.Public.Direct
		if !s.Direct {
			s.DuckDNS = doc.Public.DuckDNS
			s.DuckDNSToken, _ = r.Secrets.Get(DuckDNSTokenSecret)
		}
	}
	if doc.Capabilities.SyncHub {
		s.SyncthingAPIKey, _ = r.Secrets.Get(SyncthingKeySecret)
	}
	s.Target = doc.Capabilities.BackupTarget
	s.SetupNetwork = r.SetupNetwork != nil && r.SetupNetwork()
	return s
}

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	site := r.Site()
	if site.PublicName != "" && !site.Direct && site.DuckDNSToken == "" {
		// Serve the LAN while the owner finishes entering the token, rather than nothing.
		site.PublicName = ""
	}
	data, err := Render(site)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	current, err := os.ReadFile(r.File)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return reconcile.Outcome{}, err
	}
	changed := !bytes.Equal(current, data)
	if changed {
		if r.Validate != nil {
			if err := r.Validate(ctx, data); err != nil {
				return reconcile.Outcome{}, fmt.Errorf("the new Caddyfile is invalid, keeping the old one: %w", err)
			}
		}
		if err := atomicfile.Write(r.File, data, 0o640); err != nil {
			return reconcile.Outcome{}, err
		}
	}

	active, enabled, err := r.Services.State(ctx, Unit)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	var did []string
	if changed {
		did = append(did, "configuration updated")
	}
	switch {
	case !active || !enabled:
		if err := r.Services.SetEnabled(ctx, Unit, true); err != nil {
			return reconcile.Outcome{Changed: changed}, err
		}
		did = append(did, "started")
	case changed:
		if err := r.Services.Restart(ctx, Unit); err != nil {
			return reconcile.Outcome{Changed: true}, err
		}
		did = append(did, "restarted")
	}
	msg := "serving " + site.UnitID + ".local"
	if site.PublicName != "" {
		msg += " and " + site.PublicName
	} else if r.Config().Public.Name != "" {
		msg += " (the public name waits for its DuckDNS token)"
	}
	if len(did) > 0 {
		msg += "; " + strings.Join(did, ", ")
	}
	if r.Certs != nil {
		if r.Certs.Addr == "" {
			r.Certs.Addr = fmt.Sprintf("127.0.0.1:%d", site.HTTPSPort)
		}
		r.Certs.Check(ctx, site.PublicName)
	}
	return reconcile.Outcome{Changed: len(did) > 0, Message: msg}, nil
}

// ExecValidator validates with `caddy validate`, using a scratch storage directory so validation never touches the
// real certificates (and needs no access to them).
func ExecValidator(binary string) Validator {
	return func(ctx context.Context, caddyfile []byte) error {
		dir, err := os.MkdirTemp("", "squirrel-caddy-validate-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		scratch := bytes.Replace(caddyfile, []byte("storage file_system "), []byte("storage file_system "+dir+"/storage #"), 1)
		file := filepath.Join(dir, "Caddyfile")
		if err := os.WriteFile(file, scratch, 0o600); err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, binary, "validate", "--adapter", "caddyfile", "--config", file)
		cmd.Env = []string{"HOME=" + dir, "XDG_DATA_HOME=" + dir, "XDG_CONFIG_HOME=" + dir}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, lastLines(string(out), 3))
		}
		return nil
	}
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func orInt(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}
