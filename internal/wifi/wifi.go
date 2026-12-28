// Package wifi is the unit's Wi-Fi through NetworkManager (task 0015, decision S15): the setup network a phone joins
// to choose the home Wi-Fi, and joining that network. The helper runs it as root; nothing here runs a shell.
//
// Connection profiles are NetworkManager keyfiles that squirrel writes itself (root-only, 0600), so a Wi-Fi password
// never appears on a command line, where any local user could read it. squirrel owns two profiles and nothing else:
// SetupProfile (the setup network) and ClientProfile (the network the owner chose). Profiles the owner made (Raspberry
// Pi Imager's, their own) are left alone.
package wifi

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The setup network's addresses: the unit is SetupAddr on SetupSubnet, NetworkManager's shared (DHCP and DNS) mode.
const (
	SetupAddr   = "10.42.0.1"
	SetupSubnet = "10.42.0.0/24"
)

const (
	Nmcli        = "/usr/bin/nmcli"
	Rfkill       = "/usr/sbin/rfkill"
	Iw           = "/usr/sbin/iw"
	SetupProfile = "squirrel-setup"
	// ClientProfile is the network the owner chose in the dashboard.
	ClientProfile = "squirrel-wifi"
	// ProfilesDir is NetworkManager's keyfile directory.
	ProfilesDir = "/etc/NetworkManager/system-connections"
	// DnsmasqDir holds options for the dnsmasq NetworkManager runs for shared connections.
	DnsmasqDir = "/etc/NetworkManager/dnsmasq-shared.d"
)

// Run runs a program with fixed arguments (helper.Runner's Run).
type Run func(ctx context.Context, name string, args ...string) ([]byte, error)

// System is where NetworkManager's files are; tests use a temporary directory.
type System struct {
	Run         Run
	ProfilesDir string // ProfilesDir
	DnsmasqDir  string // DnsmasqDir
	ScanCache   string // the last scan, kept while the setup network has the radio
}

// Device is one of NetworkManager's devices.
type Device struct {
	Name       string `json:"name"`
	Type       string `json:"type"`  // ethernet, wifi, loopback...
	State      string `json:"state"` // connected, disconnected, unavailable, unmanaged...
	Connection string `json:"connection,omitempty"`
}

// Status is the unit's network as NetworkManager sees it.
type Status struct {
	Devices []Device `json:"devices"`
	// WiFi is the Wi-Fi device's name, "" if the unit has none NetworkManager manages.
	WiFi string `json:"wifi,omitempty"`
	// Client is the Wi-Fi network's profile when the Wi-Fi device is a client ("" otherwise).
	Client string `json:"client,omitempty"`
	// SSID is the network the client is on.
	SSID string `json:"ssid,omitempty"`
	// Ethernet is true while a wired connection is up.
	Ethernet bool `json:"ethernet"`
	// SetupNetwork is true while the setup network is up; Stations counts the devices on it.
	SetupNetwork bool `json:"setup_network"`
	Stations     int  `json:"stations"`
}

// Connected reports whether the unit is on a network other than its own setup network.
func (s Status) Connected() bool { return s.Ethernet || s.Client != "" }

// Network is a Wi-Fi network in range.
type Network struct {
	SSID     string `json:"ssid"`
	Signal   int    `json:"signal"`   // 0-100
	Security string `json:"security"` // as nmcli says it: "WPA2", "WPA1 WPA2", "WPA3", "" for open
	InUse    bool   `json:"in_use,omitempty"`
}

// Strength says the signal in words.
func (n Network) Strength() string {
	switch {
	case n.Signal >= 70:
		return "strong signal"
	case n.Signal >= 40:
		return "good signal"
	}
	return "weak signal"
}

// Open reports whether the network needs no password.
func (n Network) Open() bool { return strings.TrimSpace(n.Security) == "" || n.Security == "--" }

// GetStatus asks NetworkManager for its devices, and iw for the setup network's stations.
func GetStatus(ctx context.Context, sys System) (Status, error) {
	out, err := sys.Run(ctx, Nmcli, "-t", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device", "status")
	if err != nil {
		return Status{}, fmt.Errorf("wifi: NetworkManager: %w", err)
	}
	var st Status
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := splitTerse(line)
		if len(f) != 4 {
			continue
		}
		d := Device{Name: f[0], Type: f[1], State: f[2], Connection: f[3]}
		st.Devices = append(st.Devices, d)
		up := d.State == "connected"
		switch d.Type {
		case "ethernet":
			st.Ethernet = st.Ethernet || up
		case "wifi":
			if st.WiFi == "" {
				st.WiFi = d.Name
			}
			if d.Name != st.WiFi || !up {
				continue
			}
			if d.Connection == SetupProfile {
				st.SetupNetwork = true
			} else {
				st.Client = d.Connection
			}
		}
	}
	if st.Client != "" {
		if out, err := sys.Run(ctx, Nmcli, "-t", "-g", "802-11-wireless.ssid", "connection", "show", st.Client); err == nil {
			st.SSID = strings.TrimSpace(unescapeTerse(strings.TrimSpace(string(out))))
		}
	}
	if st.SetupNetwork {
		if out, err := sys.Run(ctx, Iw, "dev", st.WiFi, "station", "dump"); err == nil {
			st.Stations = strings.Count(string(out), "Station ")
		}
	}
	return st, nil
}

// Scan lists the networks in range, strongest first. While the setup network has the radio, the Wi-Fi chip can't
// scan, so it returns the list taken just before the setup network came up.
func Scan(ctx context.Context, sys System, st Status) ([]Network, error) {
	if st.WiFi == "" {
		return nil, errors.New("wifi: this unit has no Wi-Fi")
	}
	if st.SetupNetwork {
		return readScan(sys.ScanCache)
	}
	out, err := sys.Run(ctx, Nmcli, "-t", "-f", "IN-USE,SSID,SIGNAL,SECURITY", "device", "wifi", "list", "ifname", st.WiFi, "--rescan", "yes")
	if err != nil {
		return nil, fmt.Errorf("wifi: scanning: %w", err)
	}
	nets := parseScan(out)
	if sys.ScanCache != "" {
		_ = writeScan(sys.ScanCache, nets)
	}
	return nets, nil
}

func parseScan(out []byte) []Network {
	best := map[string]Network{}
	var order []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := splitTerse(line)
		if len(f) != 4 || f[1] == "" {
			continue // hidden networks have no name to show
		}
		sig, _ := strconv.Atoi(f[2])
		n := Network{SSID: f[1], Signal: sig, Security: f[3], InUse: f[0] == "*"}
		if old, ok := best[n.SSID]; !ok {
			order = append(order, n.SSID)
			best[n.SSID] = n
		} else if n.Signal > old.Signal || n.InUse {
			n.InUse = n.InUse || old.InUse
			best[n.SSID] = n
		}
	}
	nets := make([]Network, 0, len(order))
	for _, s := range order {
		nets = append(nets, best[s])
	}
	for i := 1; i < len(nets); i++ { // strongest first, stable
		for j := i; j > 0 && nets[j].Signal > nets[j-1].Signal; j-- {
			nets[j], nets[j-1] = nets[j-1], nets[j]
		}
	}
	return nets
}

// splitTerse splits one line of nmcli's terse output: fields separated by ':', with '\:' and '\\' escaped.
func splitTerse(line string) []string {
	var fields []string
	var cur strings.Builder
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case c == '\\' && i+1 < len(line):
			i++
			cur.WriteByte(line[i])
		case c == ':':
			fields = append(fields, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	return append(fields, cur.String())
}

// unescapeTerse undoes nmcli's escaping of one value ('\:' and '\\').
func unescapeTerse(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Choice is a network the owner chose.
type Choice struct {
	SSID     string `json:"ssid"`
	Password string `json:"password,omitempty"` // "" for an open network
	// WPA3 uses WPA3 (SAE) only, for a network that offers nothing else.
	WPA3 bool `json:"wpa3,omitempty"`
}

var hexPSK = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// Validate checks a choice the way the Wi-Fi standards do.
func (c Choice) Validate() error {
	if c.SSID == "" || len(c.SSID) > 32 {
		return errors.New("a Wi-Fi network's name is 1 to 32 characters")
	}
	if !utf8.ValidString(c.SSID) || strings.ContainsFunc(c.SSID, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return errors.New("that network name has characters squirrel can't use")
	}
	if c.Password == "" {
		if c.WPA3 {
			return errors.New("a WPA3 network needs its password")
		}
		return nil
	}
	if hexPSK.MatchString(c.Password) && !c.WPA3 {
		return nil
	}
	if len(c.Password) < 8 || len(c.Password) > 63 {
		return errors.New("a Wi-Fi password is 8 to 63 characters")
	}
	for _, r := range c.Password {
		if r < 0x20 || r > 0x7e {
			return errors.New("a Wi-Fi password has only letters, digits, spaces and punctuation")
		}
	}
	return nil
}

// ClientKeyfile is the profile for the owner's network: it connects on its own whenever the network is in range.
func ClientKeyfile(c Choice, wifiDevice string) ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[connection]\nid=%s\nuuid=%s\ntype=wifi\nautoconnect=true\nautoconnect-priority=10\n", ClientProfile, newUUID())
	if wifiDevice != "" {
		fmt.Fprintf(&b, "interface-name=%s\n", wifiDevice)
	}
	fmt.Fprintf(&b, "\n[wifi]\nmode=infrastructure\nssid=%s\n", ssidBytes(c.SSID))
	if c.Password != "" {
		mgmt := "wpa-psk"
		if c.WPA3 {
			mgmt = "sae"
		}
		fmt.Fprintf(&b, "\n[wifi-security]\nkey-mgmt=%s\npsk=%s\n", mgmt, keyfileString(c.Password))
	}
	b.WriteString("\n[ipv4]\nmethod=auto\n\n[ipv6]\nmethod=auto\naddr-gen-mode=stable-privacy\n")
	return []byte(b.String()), nil
}

// SetupKeyfile is the setup network's profile: WPA2 with the setup code, the unit at SetupAddr handing out addresses.
func SetupKeyfile(unitID, setupCode, wifiDevice string) ([]byte, error) {
	if err := (Choice{SSID: unitID, Password: setupCode}).Validate(); err != nil {
		return nil, fmt.Errorf("wifi: the setup network: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[connection]\nid=%s\nuuid=%s\ntype=wifi\nautoconnect=false\n", SetupProfile, newUUID())
	if wifiDevice != "" {
		fmt.Fprintf(&b, "interface-name=%s\n", wifiDevice)
	}
	fmt.Fprintf(&b, "\n[wifi]\nmode=ap\nband=bg\nssid=%s\n", ssidBytes(unitID))
	fmt.Fprintf(&b, "\n[wifi-security]\nkey-mgmt=wpa-psk\nproto=rsn\npairwise=ccmp\ngroup=ccmp\npsk=%s\n", keyfileString(setupCode))
	fmt.Fprintf(&b, "\n[ipv4]\nmethod=shared\naddress1=%s/24\n\n[ipv6]\nmethod=disabled\n", SetupAddr)
	return []byte(b.String()), nil
}

// SetupDnsmasq makes the setup network's DNS answer every name with the unit, so phones open the captive-portal sheet,
// and announces the portal itself to phones that ask (RFC 8910).
func SetupDnsmasq() []byte {
	return []byte("# squirrel's setup network (task 0015): written while it's up, removed after.\n" +
		"address=/#/" + SetupAddr + "\n" +
		"dhcp-option=114,\"http://" + SetupAddr + "/\"\n")
}

// ssidBytes writes an SSID as NetworkManager's byte list, which no name can be mistaken for.
func ssidBytes(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		fmt.Fprintf(&b, "%d;", s[i])
	}
	return b.String()
}

// keyfileString escapes a value for a GKeyFile string: backslashes, and a leading space.
func keyfileString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	if strings.HasPrefix(s, " ") {
		s = `\s` + s[1:]
	}
	return s
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// writeProfile writes a keyfile NetworkManager will load: root's alone, as it insists.
func writeProfile(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, name+".nmconnection")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
