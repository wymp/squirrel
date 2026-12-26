package rollback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Runner runs a program by absolute path (the helper's ExecRunner).
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// Unit is the real system: dpkg, the manager's /healthz, and apt.
type Unit struct {
	Run       Runner
	HealthURL string // http://127.0.0.1:8080/healthz
	Client    *http.Client
}

// NewUnit returns the system at its standard places.
func NewUnit(run Runner) *Unit {
	return &Unit{Run: run, HealthURL: "http://127.0.0.1:8080/healthz", Client: &http.Client{Timeout: 20 * time.Second}}
}

// Installed implements System.
func (u *Unit) Installed(ctx context.Context) (string, error) {
	out, err := u.Run.Run(ctx, "/usr/bin/dpkg-query", "--show", "--showformat=${Version}", Package)
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", errors.New("rollback: squirrel isn't installed")
	}
	return v, nil
}

// Health implements System.
func (u *Unit) Health(ctx context.Context) Health {
	if out, _ := u.Run.Run(ctx, "/usr/bin/systemctl", "is-active", "squirrel-manager.service"); strings.TrimSpace(string(out)) != "active" {
		return Health{Err: fmt.Errorf("squirrel-manager.service is %s", strings.TrimSpace(string(out)))}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.HealthURL, nil)
	if err != nil {
		return Health{Err: err}
	}
	resp, err := u.Client.Do(req)
	if err != nil {
		return Health{Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Health{Err: fmt.Errorf("/healthz answered %s", resp.Status)}
	}
	var body struct {
		Passes      int `json:"passes"`
		Reconcilers map[string]struct {
			Err string `json:"Err"`
		} `json:"reconcilers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return Health{Err: fmt.Errorf("/healthz: %w", err)}
	}
	h := Health{Passes: body.Passes}
	for name, r := range body.Reconcilers {
		if r.Err != "" {
			h.Failing = append(h.Failing, name)
		}
	}
	sort.Strings(h.Failing)
	return h
}

// Install implements System: exactly this version, downgrading, keeping the owner's changed configuration files.
// If apt doesn't know the version (its lists are old), it updates them and tries again.
func (u *Unit) Install(ctx context.Context, version string) error {
	install := func() error {
		_, err := u.Run.Run(ctx, "/usr/bin/env", "DEBIAN_FRONTEND=noninteractive", "/usr/bin/apt-get", "install", "--yes", "--allow-downgrades",
			"-o", "DPkg::Lock::Timeout=600", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold",
			Package+"="+version)
		return err
	}
	if err := install(); err == nil {
		return nil
	}
	if _, err := u.Run.Run(ctx, "/usr/bin/apt-get", "update", "-o", "DPkg::Lock::Timeout=600"); err != nil {
		return err
	}
	return install()
}
