package helper

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/unitkey"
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
	if _, err := os.Stat("/run/udev/control"); err != nil {
		// No udev (a container): device-mapper and LVM make their own device nodes instead of waiting for it.
		cmd.Env = append(cmd.Env, "DM_DISABLE_UDEV=1")
	}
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
	Run         Runner
	BootDir     string // the boot partition, /boot/firmware
	RunDir      string // /run, for reboot-required
	IdentityDir string // the unit's root-only identity, /var/lib/squirrel/identity
	Storage     *storage.Pool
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
		// Start without waiting (a long oneshot, like a backup run); starting a running service does nothing.
		Define("service.start", true, func(ctx context.Context, a *ServiceArgs) (any, error) {
			_, err := env.Run.Run(ctx, Systemctl, "start", "--no-block", "--", a.Unit)
			return nil, err
		}),
		// Reload (for example rest-server rereading its accounts); "reload-or-restart" would hide a unit that can't.
		Define("service.reload", true, func(ctx context.Context, a *ServiceArgs) (any, error) {
			_, err := env.Run.Run(ctx, Systemctl, "reload", "--", a.Unit)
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
		// The setup code is derived from the unit key, which never leaves root (S25): the manager asks whether a code
		// someone typed is right, and gets only yes or no.
		Define("identity.check-setup-code", false, func(_ context.Context, a *SetupCodeArgs) (any, error) {
			b, err := provision.Load(filepath.Join(env.IdentityDir, provision.StateFile))
			if err != nil {
				return nil, err
			}
			k, err := b.Key()
			if err != nil {
				return nil, err
			}
			want := normalizeCode(k.SetupCode())
			got := normalizeCode(a.Code)
			return SetupCodeResult{OK: subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1}, nil
		}),
		// Drives (tasks 0020, 0023): what's attached, the pool's state, and preparing the first drive.
		Define("storage.list", false, func(ctx context.Context, _ *NoArgs) (any, error) {
			return env.Storage.List(ctx)
		}),
		Define("storage.status", false, func(ctx context.Context, _ *NoArgs) (any, error) {
			return env.Storage.Status(ctx)
		}),
		// Erasing a drive needs the unit key's last characters, from the card (S25): proof the owner holds the key the
		// drive will be encrypted with, which also opens it on another computer.
		Define("storage.prepare", true, func(ctx context.Context, a *PrepareArgs) (any, error) {
			b, k, err := checkKeySuffix(env, a.KeySuffix)
			if err != nil {
				return nil, err
			}
			return env.Storage.Prepare(ctx, a.Device, string(b.UnitID), k.DriveKey())
		}),
		// Adding a drive to the pool (task 0058): more space, or a mirror. It erases the drive, so it asks for the
		// key's characters too.
		Define("storage.add", true, func(ctx context.Context, a *AddArgs) (any, error) {
			_, k, err := checkKeySuffix(env, a.KeySuffix)
			if err != nil {
				return nil, err
			}
			return env.Storage.Add(ctx, a.Device, a.Mode, k.DriveKey())
		}),
		// Taking the volume down when a drive goes missing from a running unit, and up again when it's back (0022).
		Define("storage.stop", true, func(ctx context.Context, _ *NoArgs) (any, error) {
			return nil, env.Storage.Stop(ctx)
		}),
		Define("storage.start", true, func(ctx context.Context, _ *NoArgs) (any, error) {
			return nil, env.Storage.Start(ctx)
		}),
		// The owner's go-ahead to run a mirror on one drive while the other is missing (S28).
		Define("storage.allow-degraded", true, func(ctx context.Context, _ *NoArgs) (any, error) {
			return nil, env.Storage.AllowDegraded(ctx)
		}),
	}
}

// KeySuffixLen is how many of the unit key's last characters preparing a drive asks for.
const KeySuffixLen = 4

// ErrWrongKeySuffix is storage.prepare's answer to characters that aren't the end of this unit's key.
var ErrWrongKeySuffix = errors.New("those aren't the last characters of this unit's key")

// PrepareArgs names the drive to erase and add, with the unit key's last characters.
type PrepareArgs struct {
	Device    string `json:"device"`
	KeySuffix string `json:"key_suffix"`
}

// Validate implements Args.
func (a *PrepareArgs) Validate() error {
	if !storage.ValidDevice(a.Device) {
		return fmt.Errorf("%q isn't a drive", a.Device)
	}
	if n := len(normalizeCode(a.KeySuffix)); n != KeySuffixLen {
		return fmt.Errorf("enter the last %d characters of the unit key", KeySuffixLen)
	}
	return nil
}

// Redacted implements Redacter.
func (a *PrepareArgs) Redacted() any {
	return map[string]string{"device": a.Device, "key_suffix": "[redacted]"}
}

// AddArgs names a drive to erase and add to the pool, how, and the unit key's last characters.
type AddArgs struct {
	PrepareArgs
	Mode string `json:"mode"`
}

// Validate implements Args.
func (a *AddArgs) Validate() error {
	if a.Mode != storage.ModeLinear && a.Mode != storage.ModeMirror {
		return errors.New(`mode is "" (more space) or "mirror"`)
	}
	return a.PrepareArgs.Validate()
}

// Redacted implements Redacter.
func (a *AddArgs) Redacted() any {
	return map[string]string{"device": a.Device, "mode": a.Mode, "key_suffix": "[redacted]"}
}

// checkKeySuffix loads the unit's identity and checks the characters someone typed are the end of its key.
func checkKeySuffix(env *Env, suffix string) (*provision.Bundle, unitkey.Key, error) {
	b, err := provision.Load(filepath.Join(env.IdentityDir, provision.StateFile))
	if err != nil {
		return nil, unitkey.Key{}, err
	}
	k, err := b.Key()
	if err != nil {
		return nil, unitkey.Key{}, err
	}
	want := normalizeCode(k.Suffix(KeySuffixLen))
	if subtle.ConstantTimeCompare([]byte(normalizeCode(suffix)), []byte(want)) != 1 {
		return nil, unitkey.Key{}, ErrWrongKeySuffix
	}
	return b, k, nil
}

// SetupCodeArgs is a setup code to check.
type SetupCodeArgs struct {
	Code string `json:"code"`
}

// Validate implements Args.
func (a *SetupCodeArgs) Validate() error {
	if len(a.Code) == 0 || len(a.Code) > 64 {
		return errors.New("a setup code is 12 characters")
	}
	return nil
}

// Redacted implements Redacter: the audit log never holds a code.
func (a *SetupCodeArgs) Redacted() any { return map[string]string{"code": "[redacted]"} }

// SetupCodeResult says whether the code was right.
type SetupCodeResult struct {
	OK bool `json:"ok"`
}

// normalizeCode ignores case, spaces and dashes: people type the card's code in all sorts of ways.
func normalizeCode(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '-' || r == ' ' || r == '\t':
			return -1
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return r
	}, s)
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
