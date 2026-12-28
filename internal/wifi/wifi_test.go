package wifi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fakeNM answers nmcli and iw like NetworkManager would, from its state.
type fakeNM struct {
	devices  string // nmcli device status, terse
	scan     string
	ssid     string
	stations int
	upErr    map[string]error // connection up failures, by profile
	upOut    map[string]string
	calls    [][]string
}

func (f *fakeNM) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	a := strings.Join(args, " ")
	switch {
	case name == Iw:
		return []byte(strings.Repeat("Station 00:11:22:33:44:55 (on wlan0)\n", f.stations)), nil
	case name == Rfkill:
		return nil, nil
	case strings.Contains(a, "device status"):
		return []byte(f.devices), nil
	case strings.Contains(a, "device wifi list"):
		return []byte(f.scan), nil
	case strings.Contains(a, "802-11-wireless.ssid"):
		return []byte(f.ssid + "\n"), nil
	case strings.Contains(a, "connection up"):
		p := args[len(args)-1]
		if err := f.upErr[p]; err != nil {
			return []byte(f.upOut[p]), err
		}
		if p == SetupProfile {
			f.devices = "wlan0:wifi:connected:" + SetupProfile + "\neth0:ethernet:unavailable:\n"
		} else {
			f.devices = "wlan0:wifi:connected:" + p + "\neth0:ethernet:unavailable:\n"
		}
	case strings.Contains(a, "connection down"):
		f.devices = "wlan0:wifi:disconnected:\neth0:ethernet:unavailable:\n"
	}
	return nil, nil
}

func newSys(t *testing.T, f *fakeNM) System {
	dir := t.TempDir()
	return System{Run: f.run, ProfilesDir: filepath.Join(dir, "profiles"), DnsmasqDir: filepath.Join(dir, "dnsmasq"),
		ScanCache: filepath.Join(dir, "run", "scan.json")}
}

func TestStatus(t *testing.T) {
	f := &fakeNM{devices: "eth0:ethernet:connected:Wired connection 1\nwlan0:wifi:connected:preconfigured\n" +
		"p2p-dev-wlan0:wifi-p2p:disconnected:\nlo:loopback:connected (externally):lo\n", ssid: `My\:Home`}
	st, err := GetStatus(context.Background(), newSys(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if !st.Ethernet || st.WiFi != "wlan0" || st.Client != "preconfigured" || st.SSID != "My:Home" || st.SetupNetwork || !st.Connected() {
		t.Errorf("status: %+v", st)
	}
	f.devices = "wlan0:wifi:connected:" + SetupProfile + "\neth0:ethernet:unavailable:\n"
	f.stations = 2
	st, _ = GetStatus(context.Background(), newSys(t, f))
	if !st.SetupNetwork || st.Client != "" || st.Stations != 2 || st.Connected() {
		t.Errorf("setup network: %+v", st)
	}
	f.devices = "eth0:ethernet:connected:Wired connection 1\n"
	if st, _ := GetStatus(context.Background(), newSys(t, f)); st.WiFi != "" || !st.Connected() {
		t.Errorf("no Wi-Fi: %+v", st)
	}
}

func TestParseScan(t *testing.T) {
	out := " :Neighbour:40:WPA2\n*:Home:70:WPA2\n :Home:85:WPA2\n ::90:WPA2\n :Caf\\:e:55:\n :New:60:WPA3\n"
	got := parseScan([]byte(out))
	want := []Network{
		{SSID: "Home", Signal: 85, Security: "WPA2", InUse: true},
		{SSID: "New", Signal: 60, Security: "WPA3"},
		{SSID: "Caf:e", Signal: 55, Security: ""},
		{SSID: "Neighbour", Signal: 40, Security: "WPA2"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("scan:\n got %+v\nwant %+v", got, want)
	}
	if !got[2].Open() || got[0].Open() {
		t.Error("open networks")
	}
}

func TestValidate(t *testing.T) {
	ok := []Choice{{SSID: "Home", Password: "correct horse"}, {SSID: "Café", Password: ""},
		{SSID: "Home", Password: strings.Repeat("ab", 32)}, {SSID: "Home", Password: "12345678", WPA3: true}}
	for _, c := range ok {
		if err := c.Validate(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	bad := []Choice{{SSID: ""}, {SSID: strings.Repeat("x", 33)}, {SSID: "a\nb"}, {SSID: "Home", Password: "short"},
		{SSID: "Home", Password: strings.Repeat("x", 64)}, {SSID: "Home", Password: "naïve password"},
		{SSID: "Home", WPA3: true}}
	for _, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
}

func TestKeyfiles(t *testing.T) {
	k, err := ClientKeyfile(Choice{SSID: "Hi;", Password: ` back\slash`}, "wlan0")
	if err != nil {
		t.Fatal(err)
	}
	s := string(k)
	for _, want := range []string{"id=squirrel-wifi\n", "autoconnect=true\n", "interface-name=wlan0\n", "ssid=72;105;59;\n",
		"key-mgmt=wpa-psk\n", `psk=\sback\\slash` + "\n", "[ipv4]\nmethod=auto\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("client keyfile lacks %q:\n%s", want, s)
		}
	}
	if k, _ := ClientKeyfile(Choice{SSID: "Open"}, ""); strings.Contains(string(k), "wifi-security") {
		t.Errorf("open network has security:\n%s", k)
	}
	if k, _ := ClientKeyfile(Choice{SSID: "New", Password: "12345678", WPA3: true}, ""); !strings.Contains(string(k), "key-mgmt=sae\n") {
		t.Errorf("WPA3:\n%s", k)
	}
	k, err = SetupKeyfile("squirrel-0f4e522b", "n8cy-igq2-gwc5", "wlan0")
	if err != nil {
		t.Fatal(err)
	}
	s = string(k)
	for _, want := range []string{"autoconnect=false\n", "mode=ap\n", "psk=n8cy-igq2-gwc5\n", "proto=rsn\n",
		"method=shared\naddress1=10.42.0.1/24\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("setup keyfile lacks %q:\n%s", want, s)
		}
	}
}

func TestSetupNetwork(t *testing.T) {
	f := &fakeNM{devices: "wlan0:wifi:disconnected:\neth0:ethernet:unavailable:\n", scan: "*:Home:70:WPA2\n"}
	sys := newSys(t, f)
	ctx := context.Background()
	if err := StartSetup(ctx, sys, "squirrel-0f4e522b", "n8cy-igq2-gwc5"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(sys.ProfilesDir, SetupProfile+".nmconnection"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("profile: %v %v", info, err)
	}
	if data, _ := os.ReadFile(filepath.Join(sys.DnsmasqDir, SetupProfile+".conf")); !strings.Contains(string(data), "address=/#/10.42.0.1") {
		t.Errorf("dnsmasq: %s", data)
	}
	st, _ := GetStatus(ctx, sys)
	if !st.SetupNetwork {
		t.Fatal("the setup network isn't up")
	}
	// The radio is busy: the scan comes from before.
	f.scan = ""
	if nets, err := Scan(ctx, sys, st); err != nil || len(nets) != 1 || nets[0].SSID != "Home" {
		t.Errorf("cached scan: %+v %v", nets, err)
	}
	if err := StopSetup(ctx, sys); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sys.DnsmasqDir, SetupProfile+".conf")); !os.IsNotExist(err) {
		t.Error("the DNS catch-all is still there")
	}
}

func TestJoin(t *testing.T) {
	ctx := context.Background()
	f := &fakeNM{devices: "wlan0:wifi:disconnected:\n"}
	sys := newSys(t, f)
	if err := StartSetup(ctx, sys, "squirrel-0f4e522b", "n8cy-igq2-gwc5"); err != nil {
		t.Fatal(err)
	}
	res, err := Join(ctx, sys, Choice{SSID: "Home", Password: "correct horse"}, false, "squirrel-0f4e522b", "n8cy-igq2-gwc5")
	if err != nil || !res.Joined {
		t.Fatalf("join: %+v %v", res, err)
	}
	if st, _ := GetStatus(ctx, sys); st.SetupNetwork || st.Client != ClientProfile {
		t.Errorf("after joining: %+v", st)
	}
	if Saved(sys) != "Home" {
		t.Errorf("saved: %q", Saved(sys))
	}
	for _, c := range f.calls {
		if strings.Contains(strings.Join(c, " "), "correct horse") {
			t.Errorf("the password was on a command line: %q", c)
		}
	}

	// A wrong password: the profile goes, and the setup network comes back.
	f.devices = "wlan0:wifi:disconnected:\n"
	if err := StartSetup(ctx, sys, "squirrel-0f4e522b", "n8cy-igq2-gwc5"); err != nil {
		t.Fatal(err)
	}
	f.upErr = map[string]error{ClientProfile: errors.New("exit status 4")}
	f.upOut = map[string]string{ClientProfile: "Error: Connection activation failed: Secrets were required, but not provided."}
	res, err = Join(ctx, sys, Choice{SSID: "Home", Password: "wrong horse"}, false, "squirrel-0f4e522b", "n8cy-igq2-gwc5")
	if err != nil || res.Joined || res.Saved || res.Reason != "the password was wrong" {
		t.Fatalf("wrong password: %+v %v", res, err)
	}
	if st, _ := GetStatus(ctx, sys); !st.SetupNetwork {
		t.Error("the setup network didn't come back")
	}
	if Saved(sys) != "" {
		t.Error("the failed network was kept")
	}

	// For later: saved, nothing else touched.
	f.upErr = nil
	n := len(f.calls)
	res, err = Join(ctx, sys, Choice{SSID: "Dad's", Password: "his password"}, true, "squirrel-0f4e522b", "n8cy-igq2-gwc5")
	if err != nil || res.Joined || !res.Saved || Saved(sys) != "Dad's" {
		t.Fatalf("later: %+v %v", res, err)
	}
	for _, c := range f.calls[n:] {
		if strings.Contains(strings.Join(c, " "), "connection up") || strings.Contains(strings.Join(c, " "), "connection down") {
			t.Errorf("saving for later changed the connection: %q", c)
		}
	}
	if err := Forget(ctx, sys); err != nil || Saved(sys) != "" {
		t.Errorf("forget: %v", err)
	}
}

func TestJoinReason(t *testing.T) {
	for msg, want := range map[string]string{
		"Error: Connection activation failed: Secrets were required, but not provided": "the password was wrong",
		"Error: No network with SSID 'Home' found.":                                    "the network wasn't in range",
		"Error: Connection activation failed: IP configuration could not be reserved":  "the network gave the unit no address",
		"Error: Timeout expired (60 seconds)":                                          "the network didn't answer in time",
		"something else":                                                               "the unit couldn't connect",
	} {
		if got := joinReason(msg); got != want {
			t.Errorf("%q: %q", msg, got)
		}
	}
}
