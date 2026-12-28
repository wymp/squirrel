package helper

import (
	"context"
	"time"

	"github.com/wymp/squirrel/internal/hostname"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/wifi"
)

// Services controls squirrel's systemd services through the helper, for reconcilers.
type Services struct {
	Client *Client
}

// State reports whether unit is running and whether it starts at boot.
func (s Services) State(ctx context.Context, unit string) (active, enabled bool, err error) {
	var st ServiceStatus
	if err := s.Client.Call(ctx, "service.status", ServiceArgs{Unit: unit}, &st); err != nil {
		return false, false, err
	}
	return st.State == "active", st.Enabled, nil
}

// Running reports whether unit is running, which for a oneshot (a backup run, a restore) is "activating" until it
// finishes.
func (s Services) Running(ctx context.Context, unit string) (bool, error) {
	var st ServiceStatus
	if err := s.Client.Call(ctx, "service.status", ServiceArgs{Unit: unit}, &st); err != nil {
		return false, err
	}
	switch st.State {
	case "active", "activating", "deactivating", "reloading", "refreshing":
		return true, nil
	}
	return false, nil
}

// SetEnabled starts and enables unit, or stops and disables it.
func (s Services) SetEnabled(ctx context.Context, unit string, enabled bool) error {
	op := "service.disable"
	if enabled {
		op = "service.enable"
	}
	return s.Client.Call(ctx, op, ServiceArgs{Unit: unit}, nil)
}

// Start starts a service without waiting for it to finish starting.
func (s Services) Start(ctx context.Context, unit string) error {
	return s.Client.Call(ctx, "service.start", ServiceArgs{Unit: unit}, nil)
}

// Reload asks a service to reload its configuration.
func (s Services) Reload(ctx context.Context, unit string) error {
	return s.Client.Call(ctx, "service.reload", ServiceArgs{Unit: unit}, nil)
}

// Restart restarts a running service, or starts it.
func (s Services) Restart(ctx context.Context, unit string) error {
	return s.Client.Call(ctx, "service.restart", ServiceArgs{Unit: unit}, nil)
}

// Storage is the data pool, through the helper, for the dashboard.
type Storage struct {
	Client *Client
}

// Drives lists the attached drives.
func (s Storage) Drives(ctx context.Context) ([]storage.Drive, error) {
	var d []storage.Drive
	err := s.Client.Call(ctx, "storage.list", NoArgs{}, &d)
	return d, err
}

// Status reports the pool's state.
func (s Storage) Status(ctx context.Context) (*storage.Status, error) {
	var st storage.Status
	if err := s.Client.Call(ctx, "storage.status", NoArgs{}, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// Add erases a drive and adds it to the pool: more space (storage.ModeLinear) or a mirror (storage.ModeMirror).
func (s Storage) Add(ctx context.Context, device, mode, keySuffix string) error {
	return s.Client.Call(ctx, "storage.add", AddArgs{PrepareArgs: PrepareArgs{Device: device, KeySuffix: keySuffix}, Mode: mode}, nil)
}

// Replace erases a drive and puts it in the place of the pool drive old.
func (s Storage) Replace(ctx context.Context, old, device, keySuffix string) error {
	return s.Client.Call(ctx, "storage.replace", ReplaceArgs{PrepareArgs: PrepareArgs{Device: device, KeySuffix: keySuffix}, Old: old}, nil)
}

// Continue moves a drive replacement along.
func (s Storage) Continue(ctx context.Context) (bool, error) {
	var out struct {
		Done bool `json:"done"`
	}
	err := s.Client.Call(ctx, "storage.continue", NoArgs{}, &out)
	return out.Done, err
}

// Stop takes the volume down (a drive went missing).
func (s Storage) Stop(ctx context.Context) error {
	return s.Client.Call(ctx, "storage.stop", NoArgs{}, nil)
}

// Start brings the volume up again.
func (s Storage) Start(ctx context.Context) error {
	return s.Client.Call(ctx, "storage.start", NoArgs{}, nil)
}

// AllowDegraded lets a mirror carry on with a drive missing.
func (s Storage) AllowDegraded(ctx context.Context) error {
	return s.Client.Call(ctx, "storage.allow-degraded", NoArgs{}, nil)
}

// Prepare erases a drive and makes it the pool, given the unit key's last characters.
func (s Storage) Prepare(ctx context.Context, device, keySuffix string) error {
	return s.Client.Call(ctx, "storage.prepare", PrepareArgs{Device: device, KeySuffix: keySuffix}, nil)
}

// PrepareCopy erases a drive and makes it an offline copy drive (task 0038).
func (s Storage) PrepareCopy(ctx context.Context, device, keySuffix string) (*storage.Drive, error) {
	var d storage.Drive
	if err := s.Client.Call(ctx, "copy.prepare", PrepareArgs{Device: device, KeySuffix: keySuffix}, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// System is the helper's view of updates and restarts, for the manager (task 0014).
type System struct {
	Client *Client
}

// RebootRequired reports whether an update needs a restart, and which packages.
func (s System) RebootRequired(ctx context.Context) (bool, []string, error) {
	var r RebootRequired
	err := s.Client.Call(ctx, "system.reboot-required", NoArgs{}, &r)
	return r.Required, r.Packages, err
}

// Updates reports how automatic updates are going.
func (s System) Updates(ctx context.Context) (lastCheck, lastUpgrade, lastRun time.Time, errs []string, err error) {
	var u Updates
	err = s.Client.Call(ctx, "system.updates", NoArgs{}, &u)
	return u.LastCheck, u.LastUpgrade, u.LastRun, u.Errors, err
}

// ImportSyncthing makes an existing Syncthing's identity, devices and folders this unit's.
func (s System) ImportSyncthing(ctx context.Context, cert, key, config string) (*syncthing.ImportResult, error) {
	var res syncthing.ImportResult
	if err := s.Client.Call(ctx, "syncthing.import", ImportArgs{Cert: cert, Key: key, Config: config}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Reboot restarts the unit, saying why.
func (s System) Reboot(ctx context.Context, reason string) error {
	return s.Client.Call(ctx, "system.reboot", RebootArgs{Reason: reason}, nil)
}

// FactoryReset resets the unit to setup mode, erasing its drives too if erase is set (task 0018). It returns once the
// reset has started; the manager is stopped and started again in it.
func (s System) FactoryReset(ctx context.Context, keySuffix string, erase bool) error {
	return s.Client.Call(ctx, "system.factory-reset", ResetArgs{KeySuffix: keySuffix, Erase: erase}, nil)
}

// ApplyFirewall makes squirrel's firewall table match what the unit is (task 0013); loaded says it changed.
func (s System) ApplyFirewall(ctx context.Context, hub bool) (loaded bool, err error) {
	var r FirewallResult
	err = s.Client.Call(ctx, "firewall.apply", FirewallArgs{Hub: hub}, &r)
	return r.Loaded, err
}

// PublishAlias keeps the unit ID's .local name answering on a unit the owner named themselves (task 0010).
func (s System) PublishAlias(ctx context.Context) (hostname.AliasResult, error) {
	var r hostname.AliasResult
	err := s.Client.Call(ctx, "mdns.alias", NoArgs{}, &r)
	return r, err
}

// WiFiStatus is the unit's network, as NetworkManager sees it (task 0015).
func (s System) WiFiStatus(ctx context.Context) (WiFiStatus, error) {
	var st WiFiStatus
	err := s.Client.Call(ctx, "wifi.status", NoArgs{}, &st)
	return st, err
}

// WiFiScan lists the Wi-Fi networks in range (from before the setup network came up, while it's up).
func (s System) WiFiScan(ctx context.Context) ([]wifi.Network, error) {
	var n WiFiNetworks
	err := s.Client.Call(ctx, "wifi.scan", NoArgs{}, &n)
	return n.Networks, err
}

// SetupNetwork turns the setup network on or off.
func (s System) SetupNetwork(ctx context.Context, on bool) error {
	return s.Client.Call(ctx, "wifi.setup-network", SetupNetworkArgs{On: on}, nil)
}

// JoinWiFi makes c the unit's Wi-Fi, now or when it's in range (later). It takes up to about two minutes.
func (s System) JoinWiFi(ctx context.Context, c wifi.Choice, later bool) (wifi.JoinResult, error) {
	var r wifi.JoinResult
	err := s.Client.Call(ctx, "wifi.join", WiFiJoinArgs{Choice: c, Later: later}, &r)
	return r, err
}

// ForgetWiFi removes the network the owner chose.
func (s System) ForgetWiFi(ctx context.Context) error {
	return s.Client.Call(ctx, "wifi.forget", NoArgs{}, nil)
}

// SSHKeys lists the owner's SSH keys, their login user, and whether sshd runs (task 0013).
func (s System) SSHKeys(ctx context.Context) (SSHKeys, error) {
	var k SSHKeys
	err := s.Client.Call(ctx, "ssh.keys", NoArgs{}, &k)
	return k, err
}

// AddSSHKey adds a public key for the owner's login user; added is false if it was there already.
func (s System) AddSSHKey(ctx context.Context, key string) (added bool, user string, err error) {
	var r SSHKeyAdded
	err = s.Client.Call(ctx, "ssh.add-key", SSHKeyArgs{Key: key}, &r)
	return r.Added, r.User, err
}

// CardOnBoot reports whether the unit card is on the boot partition (task 0047).
func (s System) CardOnBoot(ctx context.Context) (bool, error) {
	var st CardStatus
	err := s.Client.Call(ctx, "boot.card-status", NoArgs{}, &st)
	return st.OnBoot, err
}

// RemoveCard deletes the unit card from the boot partition, once the owner gives the key's last characters.
func (s System) RemoveCard(ctx context.Context, keySuffix string) error {
	return s.Client.Call(ctx, "boot.remove-card-files", KeySuffixArgs{KeySuffix: keySuffix}, nil)
}

// RotateUnitKey gives the unit a new unit key, re-keys its drives and leaves the new card on the boot partition.
func (s System) RotateUnitKey(ctx context.Context, keySuffix string) error {
	return s.Client.Call(ctx, "identity.rotate", KeySuffixArgs{KeySuffix: keySuffix}, nil)
}
