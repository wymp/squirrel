package wifi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// StartSetup brings the setup network up: the unit's ID as its name, the setup code as its passphrase. It scans first,
// while the radio is still free, so the Wi-Fi page can list the networks in range.
func StartSetup(ctx context.Context, sys System, unitID, setupCode string) error {
	st, err := GetStatus(ctx, sys)
	if err != nil {
		return err
	}
	if st.WiFi == "" {
		return errors.New("wifi: this unit has no Wi-Fi")
	}
	if st.SetupNetwork {
		return nil
	}
	// Raspberry Pi OS keeps Wi-Fi blocked until a country is set; the setup network uses the channels allowed everywhere.
	_, _ = sys.Run(ctx, Rfkill, "unblock", "wlan")
	_, _ = Scan(ctx, sys, st)
	profile, err := SetupKeyfile(unitID, setupCode, st.WiFi)
	if err != nil {
		return err
	}
	if err := writeProfile(sys.ProfilesDir, SetupProfile, profile); err != nil {
		return fmt.Errorf("wifi: the setup network's profile: %w", err)
	}
	if err := os.MkdirAll(sys.DnsmasqDir, 0o755); err != nil {
		return fmt.Errorf("wifi: %w", err)
	}
	if err := os.WriteFile(filepath.Join(sys.DnsmasqDir, SetupProfile+".conf"), SetupDnsmasq(), 0o644); err != nil {
		return fmt.Errorf("wifi: %w", err)
	}
	if _, err := sys.Run(ctx, Nmcli, "connection", "reload"); err != nil {
		return fmt.Errorf("wifi: %w", err)
	}
	if _, err := sys.Run(ctx, Nmcli, "--wait", "30", "connection", "up", SetupProfile); err != nil {
		return fmt.Errorf("wifi: starting the setup network: %w", err)
	}
	return nil
}

// StopSetup takes the setup network down and removes its DNS catch-all. NetworkManager may then connect to a network
// it knows on its own.
func StopSetup(ctx context.Context, sys System) error {
	_ = os.Remove(filepath.Join(sys.DnsmasqDir, SetupProfile+".conf"))
	st, err := GetStatus(ctx, sys)
	if err != nil {
		return err
	}
	if !st.SetupNetwork {
		return nil
	}
	if _, err := sys.Run(ctx, Nmcli, "--wait", "15", "connection", "down", SetupProfile); err != nil {
		return fmt.Errorf("wifi: stopping the setup network: %w", err)
	}
	return nil
}

// JoinResult says how joining went.
type JoinResult struct {
	Joined bool   `json:"joined"`
	Saved  bool   `json:"saved"`            // the profile is kept: the unit joins it when it's in range
	Reason string `json:"reason,omitempty"` // why it didn't join, for the owner
}

// Join makes c the unit's Wi-Fi. With later, it only saves it, for a network that isn't in range (a unit being set up
// before it goes to another home): NetworkManager joins it on its own when it is. Otherwise it leaves the setup
// network, if it's up, and connects now; if that fails, the profile is removed (it would keep trying a wrong password)
// and the setup network comes back, so the owner can try again.
func Join(ctx context.Context, sys System, c Choice, later bool, unitID, setupCode string) (JoinResult, error) {
	st, err := GetStatus(ctx, sys)
	if err != nil {
		return JoinResult{}, err
	}
	if st.WiFi == "" {
		return JoinResult{}, errors.New("wifi: this unit has no Wi-Fi")
	}
	profile, err := ClientKeyfile(c, st.WiFi)
	if err != nil {
		return JoinResult{}, err
	}
	if err := writeProfile(sys.ProfilesDir, ClientProfile, profile); err != nil {
		return JoinResult{}, fmt.Errorf("wifi: the network's profile: %w", err)
	}
	if _, err := sys.Run(ctx, Nmcli, "connection", "reload"); err != nil {
		return JoinResult{}, fmt.Errorf("wifi: %w", err)
	}
	if later {
		return JoinResult{Saved: true}, nil
	}
	wasSetup := st.SetupNetwork
	if wasSetup {
		if err := StopSetup(ctx, sys); err != nil {
			return JoinResult{}, err
		}
	}
	out, err := sys.Run(ctx, Nmcli, "--wait", "60", "connection", "up", ClientProfile)
	if err == nil {
		return JoinResult{Joined: true, Saved: true}, nil
	}
	res := JoinResult{Reason: joinReason(string(out) + " " + err.Error())}
	_ = os.Remove(filepath.Join(sys.ProfilesDir, ClientProfile+".nmconnection"))
	_, _ = sys.Run(ctx, Nmcli, "connection", "reload")
	if wasSetup {
		// The radio has to settle before it can be an access point again.
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
		if err := StartSetup(ctx, sys, unitID, setupCode); err != nil {
			return res, fmt.Errorf("wifi: couldn't join %s (%s), nor bring the setup network back: %w", c.SSID, res.Reason, err)
		}
	}
	return res, nil
}

// joinReason turns NetworkManager's error into something an owner can act on.
func joinReason(msg string) string {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "secrets were required") || strings.Contains(m, "no secrets") || strings.Contains(m, "802.1x supplicant"):
		return "the password was wrong"
	case strings.Contains(m, "no network with ssid") || strings.Contains(m, "not found"):
		return "the network wasn't in range"
	case strings.Contains(m, "ip configuration could not be reserved") || strings.Contains(m, "ip config"):
		return "the network gave the unit no address"
	case strings.Contains(m, "timeout") || strings.Contains(m, "timed out"):
		return "the network didn't answer in time"
	}
	return "the unit couldn't connect"
}

// Forget removes the owner's network from the unit (squirrel's profile only).
func Forget(ctx context.Context, sys System) error {
	err := os.Remove(filepath.Join(sys.ProfilesDir, ClientProfile+".nmconnection"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("wifi: %w", err)
	}
	_, err = sys.Run(ctx, Nmcli, "connection", "reload")
	return err
}

// Saved is the SSID of the network the owner chose, "" if none.
func Saved(sys System) string {
	data, err := os.ReadFile(filepath.Join(sys.ProfilesDir, ClientProfile+".nmconnection"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "ssid="); ok {
			var b []byte
			for _, p := range strings.Split(strings.TrimSuffix(v, ";"), ";") {
				var n int
				if _, err := fmt.Sscanf(p, "%d", &n); err != nil || n < 0 || n > 255 {
					return ""
				}
				b = append(b, byte(n))
			}
			return string(b)
		}
	}
	return ""
}

func readScan(path string) ([]Network, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var nets []Network
	return nets, json.Unmarshal(data, &nets)
}

func writeScan(path string, nets []Network) error {
	data, err := json.Marshal(nets)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
