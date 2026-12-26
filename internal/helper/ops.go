package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/version"
)

// Runner runs a program with fixed arguments: never a shell. Tests replace it.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (output []byte, err error)
}

// ExecRunner runs programs by absolute path with a minimal environment.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if !strings.HasPrefix(name, "/") {
		return nil, fmt.Errorf("refusing to run %q: not an absolute path", name)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 2000 {
			msg = msg[:2000] + "..."
		}
		return out, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
	}
	return out, nil
}

// Env is what operations act on; tests point it at temporary directories and a fake runner.
type Env struct {
	Run     Runner
	BootDir string // the boot partition, /boot/firmware
	RunDir  string // /run, for reboot-required
}

// Systemctl is systemctl's path on Debian.
const Systemctl = "/usr/bin/systemctl"

// Ops returns every operation the helper performs. Each task that needs root adds its operations here.
func Ops(env *Env) []Op {
	return []Op{
		Define("ping", false, func(context.Context, *NoArgs) (any, error) {
			return PingResult{Version: version.Version}, nil
		}),
		Define("service.status", false, func(ctx context.Context, a *ServiceArgs) (any, error) {
			// is-active and is-enabled exit non-zero for anything but yes; the state is still printed.
			active, _ := env.Run.Run(ctx, Systemctl, "is-active", "--", a.Unit)
			enabled, _ := env.Run.Run(ctx, Systemctl, "is-enabled", "--", a.Unit)
			return ServiceStatus{
				Unit:    a.Unit,
				State:   strings.TrimSpace(string(active)),
				Enabled: strings.TrimSpace(string(enabled)) == "enabled",
			}, nil
		}),
		Define("service.enable", true, func(ctx context.Context, a *ServiceArgs) (any, error) {
			_, err := env.Run.Run(ctx, Systemctl, "enable", "--now", "--", a.Unit)
			return nil, err
		}),
		Define("service.disable", true, func(ctx context.Context, a *ServiceArgs) (any, error) {
			_, err := env.Run.Run(ctx, Systemctl, "disable", "--now", "--", a.Unit)
			return nil, err
		}),
		Define("service.restart", true, func(ctx context.Context, a *ServiceArgs) (any, error) {
			_, err := env.Run.Run(ctx, Systemctl, "restart", "--", a.Unit)
			return nil, err
		}),
		Define("system.reboot-required", false, func(context.Context, *NoArgs) (any, error) {
			return rebootRequired(env.RunDir)
		}),
		Define("system.reboot", true, func(ctx context.Context, a *RebootArgs) (any, error) {
			_, err := env.Run.Run(ctx, Systemctl, "reboot", "--message=squirrel: "+a.Reason)
			return nil, err
		}),
		Define("boot.remove-card-files", true, func(context.Context, *NoArgs) (any, error) {
			return nil, provision.RemoveOwnerFiles(env.BootDir)
		}),
	}
}

// PingResult is ping's answer.
type PingResult struct {
	Version string `json:"version"`
}

// ServiceArgs names one of squirrel's own systemd services.
type ServiceArgs struct {
	Unit string `json:"unit"`
}

// squirrel's services: the squirrel- prefix is this project's namespace (its packages own every such unit). The
// helper itself is excluded: restarting it would cut off the request that asked.
var serviceRE = regexp.MustCompile(`^squirrel-[a-z0-9][a-z0-9-]{0,40}(@[a-zA-Z0-9_.-]{1,64})?\.service$`)

// Validate implements Args.
func (a *ServiceArgs) Validate() error {
	if !serviceRE.MatchString(a.Unit) || strings.HasPrefix(a.Unit, "squirrel-helper") {
		return fmt.Errorf("%q isn't one of squirrel's services", a.Unit)
	}
	return nil
}

// ServiceStatus is service.status's answer: systemd's ActiveState ("active", "failed", "inactive", ...), and whether
// the unit starts at boot.
type ServiceStatus struct {
	Unit    string `json:"unit"`
	State   string `json:"state"`
	Enabled bool   `json:"enabled"`
}

// RebootArgs says why the unit is restarting; it's shown to anyone logged in and recorded in the journal.
type RebootArgs struct {
	Reason string `json:"reason"`
}

var reasonRE = regexp.MustCompile(`^[\pL\pN .,:;()'/_-]{1,200}$`)

// Validate implements Args.
func (a *RebootArgs) Validate() error {
	if !reasonRE.MatchString(a.Reason) {
		return errors.New("reason must be 1-200 characters of plain text")
	}
	return nil
}

// RebootRequired is system.reboot-required's answer, from Debian's /run/reboot-required files.
type RebootRequired struct {
	Required bool     `json:"required"`
	Packages []string `json:"packages,omitempty"`
}

func rebootRequired(runDir string) (RebootRequired, error) {
	if _, err := os.Stat(runDir + "/reboot-required"); errors.Is(err, os.ErrNotExist) {
		return RebootRequired{}, nil
	} else if err != nil {
		return RebootRequired{}, err
	}
	r := RebootRequired{Required: true}
	data, err := os.ReadFile(runDir + "/reboot-required.pkgs")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return r, err
	}
	seen := map[string]bool{}
	for _, p := range strings.Fields(string(data)) {
		if !seen[p] {
			seen[p] = true
			r.Packages = append(r.Packages, p)
		}
	}
	return r, nil
}
