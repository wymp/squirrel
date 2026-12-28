package helper

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/firewall"
	"github.com/wymp/squirrel/internal/hostname"
	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/sshkeys"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/unitkey"
	"github.com/wymp/squirrel/internal/version"
	"github.com/wymp/squirrel/internal/wifi"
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
	Run          Runner
	BootDir      string // the boot partition, /boot/firmware
	RunDir       string // /run, for reboot-required
	IdentityDir  string // the unit's root-only identity, /var/lib/squirrel/identity
	AptDir       string // apt's periodic stamps, /var/lib/apt/periodic
	UpgradesLog  string // unattended-upgrades' log (root and adm only), /var/log/unattended-upgrades/unattended-upgrades.log
	Storage      *storage.Pool
	Syncthing    syncthing.PrepareOptions // Syncthing's places, for importing an existing Syncthing
	PublicFile   string                   // the unit's public facts, /var/lib/squirrel/unit.json
	Passwd       string                   // /etc/passwd, for the owner's login user (SSH keys); "" for /etc/passwd
	FirewallFile string                   // squirrel's nftables ruleset; "" for firewall.RulesFile
	Alias        *hostname.AliasSystem    // the unit ID's .local alias; nil for the real system
	WiFi         *wifi.System             // NetworkManager's files; nil for the real system
}

// wifiSystem is NetworkManager's places on a unit, unless a test set its own.
func (env *Env) wifiSystem() wifi.System {
	if env.WiFi != nil {
		return *env.WiFi
	}
	return wifi.System{Run: env.Run.Run, ProfilesDir: wifi.ProfilesDir, DnsmasqDir: wifi.DnsmasqDir,
		ScanCache: filepath.Join(or(env.RunDir, "/run"), "squirrel-wifi-scan.json")}
}

// setupNetworkIdentity is the setup network's name and passphrase: the unit ID and its setup code (S25).
func setupNetworkIdentity(env *Env) (unitID, code string, err error) {
	b, err := provision.Load(filepath.Join(env.IdentityDir, provision.StateFile))
	if err != nil {
		return "", "", err
	}
	k, err := b.Key()
	if err != nil {
		return "", "", err
	}
	return string(b.UnitID), k.SetupCode(), nil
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
		// How automatic updates are going (task 0014): the last package-list update and unattended-upgrades run that
		// succeeded, and the last run's errors, from a log only root and adm can read.
		Define("system.updates", false, func(context.Context, *NoArgs) (any, error) {
			return updatesStatus(env.AptDir, env.UpgradesLog), nil
		}),
		Define("system.reboot", true, func(ctx context.Context, a *RebootArgs) (any, error) {
			_, err := env.Run.Run(ctx, Systemctl, "reboot", "--message=squirrel: "+a.Reason)
			return nil, err
		}),
		// A factory reset (task 0018), proved with the unit key's last characters like erasing a drive: it runs in a
		// transient unit, since it stops the manager that asked for it.
		Define("system.factory-reset", true, func(ctx context.Context, a *ResetArgs) (any, error) {
			if _, _, err := checkKeySuffix(env, a.KeySuffix); err != nil {
				return nil, err
			}
			return nil, startReset(ctx, env.Run, a.Erase)
		}),
		// The unit card on the boot partition (a self-made identity, or a rotated key): whether it's there, and removing
		// it once the owner proves they hold it with the key's last characters.
		// squirrel's firewall table (task 0013): the manager says what the unit is; the table follows.
		// The unit ID's .local name when the owner kept their own hostname (task 0010).
		Define("mdns.alias", false, func(ctx context.Context, _ *NoArgs) (any, error) {
			data, err := os.ReadFile(env.PublicFile)
			if err != nil {
				return nil, fmt.Errorf("the unit's identity: %w", err)
			}
			var pub provision.Public
			if err := json.Unmarshal(data, &pub); err != nil {
				return nil, fmt.Errorf("the unit's identity: %w", err)
			}
			sys := env.Alias
			if sys == nil {
				sys = &hostname.AliasSystem{
					HostsFile: hostname.AvahiHosts,
					Hostname:  os.Hostname,
					Addr:      hostname.PreferredAddr,
					Reload: func() error {
						// avahi's directory can outlive the daemon (removed, not purged): no daemon, nothing to reload.
						out, err := env.Run.Run(ctx, Systemctl, "try-reload-or-restart", "avahi-daemon.service")
						if err != nil && strings.Contains(string(out), "not found") {
							return nil
						}
						return err
					},
				}
			}
			return hostname.PublishAlias(*sys, string(pub.UnitID))
		}),
		// Wi-Fi (task 0015, S15): the unit's network, the setup network a phone joins to choose the home Wi-Fi, and
		// joining it. The setup code stays here: the manager asks for the setup network, not for its passphrase.
		Define("wifi.status", false, func(ctx context.Context, _ *NoArgs) (any, error) {
			if env.WiFi == nil {
				if _, err := os.Stat(wifi.Nmcli); err != nil {
					return WiFiStatus{}, nil // no NetworkManager: no Wi-Fi squirrel can manage
				}
			}
			sys := env.wifiSystem()
			st, err := wifi.GetStatus(ctx, sys)
			return WiFiStatus{Status: st, Saved: wifi.Saved(sys)}, err
		}).Quietly(), // the manager checks every 10 seconds
		Define("wifi.scan", false, func(ctx context.Context, _ *NoArgs) (any, error) {
			sys := env.wifiSystem()
			st, err := wifi.GetStatus(ctx, sys)
			if err != nil {
				return nil, err
			}
			nets, err := wifi.Scan(ctx, sys, st)
			return WiFiNetworks{Networks: nets}, err
		}),
		Define("wifi.setup-network", true, func(ctx context.Context, a *SetupNetworkArgs) (any, error) {
			if !a.On {
				return nil, wifi.StopSetup(ctx, env.wifiSystem())
			}
			id, code, err := setupNetworkIdentity(env)
			if err != nil {
				return nil, err
			}
			return nil, wifi.StartSetup(ctx, env.wifiSystem(), id, code)
		}),
		Define("wifi.join", true, func(ctx context.Context, a *WiFiJoinArgs) (any, error) {
			id, code, err := setupNetworkIdentity(env)
			if err != nil {
				return nil, err
			}
			return wifi.Join(ctx, env.wifiSystem(), a.Choice, a.Later, id, code)
		}),
		Define("wifi.forget", true, func(ctx context.Context, _ *NoArgs) (any, error) {
			return nil, wifi.Forget(ctx, env.wifiSystem())
		}),
		Define("firewall.apply", true, func(ctx context.Context, a *FirewallArgs) (any, error) {
			loaded, err := firewall.Apply(ctx, env.Run.Run, or(env.FirewallFile, firewall.RulesFile), firewall.Mode{Hub: a.Hub})
			return FirewallResult{Loaded: loaded}, err
		}),
		// The owner's SSH keys (task 0013): SSH is on by default, and setup makes adding a key easy.
		Define("ssh.keys", false, func(ctx context.Context, _ *NoArgs) (any, error) {
			u, err := sshkeys.LoginUser(or(env.Passwd, "/etc/passwd"))
			if err != nil {
				return nil, err
			}
			keys, err := sshkeys.List(u)
			if err != nil {
				return nil, err
			}
			active, _ := env.Run.Run(ctx, Systemctl, "is-active", "--", "ssh.service")
			return SSHKeys{User: u.Name, Active: strings.TrimSpace(string(active)) == "active", Keys: keys}, nil
		}),
		Define("ssh.add-key", true, func(_ context.Context, a *SSHKeyArgs) (any, error) {
			u, err := sshkeys.LoginUser(or(env.Passwd, "/etc/passwd"))
			if err != nil {
				return nil, err
			}
			k, _ := sshkeys.Parse(a.Key) // checked in Validate
			added, err := sshkeys.Add(u, k)
			return SSHKeyAdded{Added: added, User: u.Name}, err
		}),
		Define("boot.card-status", false, func(context.Context, *NoArgs) (any, error) {
			return CardStatus{OnBoot: provision.OwnerFilesPresent(env.BootDir)}, nil
		}),
		Define("boot.remove-card-files", true, func(_ context.Context, a *KeySuffixArgs) (any, error) {
			if _, _, err := checkKeySuffix(env, a.KeySuffix); err != nil {
				return nil, err
			}
			return nil, provision.RemoveOwnerFiles(env.BootDir)
		}),
		// Rotating the unit key (task 0047, S25), proved with the current key's last characters. The new key never
		// leaves root: its card goes to the boot partition, as on first boot.
		Define("identity.rotate", true, func(ctx context.Context, a *KeySuffixArgs) (any, error) {
			b, k, err := checkKeySuffix(env, a.KeySuffix)
			if err != nil {
				return nil, err
			}
			return nil, rotateUnitKey(ctx, env, b, k)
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
		// An offline copy drive (task 0038), encrypted with the same key: erasing it asks for the key's characters too.
		Define("copy.prepare", true, func(ctx context.Context, a *PrepareArgs) (any, error) {
			b, k, err := checkKeySuffix(env, a.KeySuffix)
			if err != nil {
				return nil, err
			}
			return env.Storage.PrepareCopy(ctx, a.Device, string(b.UnitID), k.DriveKey())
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
		// Replacing a pool drive, and moving a replacement along once the data is off the old one (0058).
		Define("storage.replace", true, func(ctx context.Context, a *ReplaceArgs) (any, error) {
			_, k, err := checkKeySuffix(env, a.KeySuffix)
			if err != nil {
				return nil, err
			}
			return env.Storage.Replace(ctx, a.Old, a.Device, k.DriveKey())
		}),
		Define("storage.continue", true, func(ctx context.Context, _ *NoArgs) (any, error) {
			done, err := env.Storage.Continue(ctx)
			return map[string]bool{"done": done}, err
		}),
		// Making an existing Syncthing's identity, devices and folders this unit's (0049). Syncthing stops meanwhile.
		Define("syncthing.import", true, func(ctx context.Context, a *ImportArgs) (any, error) {
			const unit = "squirrel-syncthing.service"
			out, _ := env.Run.Run(ctx, Systemctl, "is-active", "--", unit)
			if strings.TrimSpace(string(out)) == "active" {
				if _, err := env.Run.Run(ctx, Systemctl, "stop", "--", unit); err != nil {
					return nil, err
				}
				defer env.Run.Run(context.WithoutCancel(ctx), Systemctl, "start", "--no-block", "--", unit) //nolint:errcheck
			}
			return syncthing.Import(env.Syncthing, []byte(a.Cert), []byte(a.Key), []byte(a.Config), env.PublicFile)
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

// ReplaceArgs names the pool drive to replace (its LUKS UUID) and the drive to erase in its place.
type ReplaceArgs struct {
	PrepareArgs
	Old string `json:"old"`
}

var memberUUID = regexp.MustCompile(`^[0-9A-Za-z-]{1,64}$`)

// Validate implements Args.
func (a *ReplaceArgs) Validate() error {
	if !memberUUID.MatchString(a.Old) {
		return errors.New("old is a pool drive's UUID")
	}
	return a.PrepareArgs.Validate()
}

// Redacted implements Redacter.
func (a *ReplaceArgs) Redacted() any {
	return map[string]string{"device": a.Device, "old": a.Old, "key_suffix": "[redacted]"}
}

// ImportArgs is an existing Syncthing's certificate, key and configuration (cert.pem, key.pem, config.xml).
type ImportArgs struct {
	Cert   string `json:"cert"`
	Key    string `json:"key"`
	Config string `json:"config"`
}

// Validate implements Args. The request limit bounds the sizes; Import checks the contents.
func (a *ImportArgs) Validate() error {
	switch {
	case !strings.Contains(a.Cert, "-----BEGIN CERTIFICATE-----"):
		return errors.New("cert is Syncthing's cert.pem")
	case !strings.Contains(a.Key, "PRIVATE KEY-----"):
		return errors.New("key is Syncthing's key.pem")
	case !strings.Contains(a.Config, "<configuration"):
		return errors.New("config is Syncthing's config.xml")
	}
	return nil
}

// Redacted implements Redacter.
func (a *ImportArgs) Redacted() any {
	return map[string]any{"cert": len(a.Cert), "key": "[redacted]", "config": len(a.Config)}
}

// checkKeySuffix loads the unit's identity and checks the characters someone typed are the end of its key.
// rotateUnitKey gives the unit a new unit key, in an order that leaves the drives opening with the key the unit holds
// whatever fails: the new key's slots on the drives, the new card on the boot partition, the new bundle, the new drive
// key (keeping the old one for offline copy drives), then the old key's slots removed.
func rotateUnitKey(ctx context.Context, env *Env, b *provision.Bundle, old unitkey.Key) error {
	nk, err := unitkey.Generate()
	if err != nil {
		return err
	}
	// A rotation that stopped short last time may have left the key before it on the drives: finish removing it.
	env.Storage.RemovePreviousKey(ctx)
	if err := env.Storage.AddKey(ctx, old.DriveKey(), nk.DriveKey()); err != nil {
		return err
	}
	undo := func() { _ = env.Storage.RemoveKey(ctx, nk.DriveKey()) }
	nb := *b
	nb.UnitKey = nk.String()
	if err := provision.WriteRotatedCard(env.BootDir, &nb); err != nil {
		undo()
		return fmt.Errorf("writing the new card: %w", err)
	}
	if err := provision.SaveState(env.IdentityDir, &nb); err != nil {
		_ = provision.RemoveOwnerFiles(env.BootDir)
		undo()
		return err
	}
	if err := env.Storage.SetKeys(nk.DriveKey(), old.DriveKey()); err != nil {
		return fmt.Errorf("the unit has its new key, but the drive key wasn't saved: %w", err)
	}
	if err := env.Storage.RemoveKey(ctx, old.DriveKey()); err != nil {
		return fmt.Errorf("the new key works, but the drives still open with the old one too: %w", err)
	}
	return nil
}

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

// Updates is system.updates' answer.
type Updates struct {
	LastCheck   time.Time `json:"last_check,omitzero"`   // the package lists last updated successfully
	LastUpgrade time.Time `json:"last_upgrade,omitzero"` // unattended-upgrades last ran
	LastRun     time.Time `json:"last_run,omitzero"`     // the last run in its log
	Errors      []string  `json:"errors,omitempty"`      // that run's errors
}

func updatesStatus(aptDir, logPath string) Updates {
	var u Updates
	mtime := func(name string) time.Time {
		if fi, err := os.Stat(filepath.Join(aptDir, name)); err == nil {
			return fi.ModTime().UTC()
		}
		return time.Time{}
	}
	u.LastCheck = mtime("update-success-stamp")
	u.LastUpgrade = mtime("unattended-upgrades-stamp")
	data, err := os.ReadFile(logPath)
	if err != nil {
		return u
	}
	// The last run starts with this line; its errors are the ERROR lines after it.
	lines := strings.Split(string(data), "\n")
	start := -1
	for i, l := range lines {
		if strings.Contains(l, "Starting unattended upgrades script") {
			start = i
		}
	}
	if start < 0 {
		return u
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.SplitN(lines[start], ",", 2)[0], time.Local); err == nil {
		u.LastRun = t.UTC()
	}
	for _, l := range lines[start:] {
		if _, msg, ok := strings.Cut(l, " ERROR "); ok && len(u.Errors) < 5 {
			if len(msg) > 300 {
				msg = msg[:300] + "..."
			}
			u.Errors = append(u.Errors, strings.TrimSpace(msg))
		}
	}
	return u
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

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
