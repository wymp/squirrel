package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/wifi"
)

type fakeWiFi struct {
	state  wifi.State
	nets   []wifi.Network
	joined []wifi.Choice
	later  []bool
	err    error
}

func (f *fakeWiFi) State() wifi.State                            { return f.state }
func (f *fakeWiFi) Scan(context.Context) ([]wifi.Network, error) { return f.nets, nil }
func (f *fakeWiFi) Forget(context.Context) error                 { f.state.Saved = ""; return nil }
func (f *fakeWiFi) Join(_ context.Context, c wifi.Choice, later bool) (wifi.JoinResult, error) {
	if f.err != nil {
		return wifi.JoinResult{}, f.err
	}
	f.joined, f.later = append(f.joined, c), append(f.later, later)
	if later {
		f.state.Saved = c.SSID
	}
	return wifi.JoinResult{Saved: later}, nil
}

// onSetup is a request from a phone on the setup network, as Caddy passes it on.
func onSetup(method, path, host string, form url.Values) req {
	r := req{method: method, path: path, form: form,
		headers: map[string]string{caddy.SetupNetworkHeader: "1", "X-Forwarded-Host": host}, client: "10.42.0.23"}
	if method == "POST" {
		r.origin = "http://" + host
	}
	return r
}

func TestSetupNetworkPage(t *testing.T) {
	tt := newTester(t)
	f := &fakeWiFi{state: wifi.State{Status: wifi.Status{WiFi: "wlan0", SetupNetwork: true}, SetupNetwork: true},
		nets: []wifi.Network{{SSID: "Home", Signal: 80, Security: "WPA2"}, {SSID: "New", Signal: 30, Security: "WPA3"}}}
	tt.srv.WiFi = f
	tt.h, _ = tt.srv.Handler()

	// The Wi-Fi page, without logging in: joining the setup network took the setup code.
	w := tt.do(onSetup("GET", "/", wifi.SetupAddr, nil))
	b := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(b, "Connect "+unitID+" to your Wi-Fi") || !strings.Contains(b, `value="Home"`) ||
		!strings.Contains(b, "strong signal") || strings.Contains(b, "Log out") {
		t.Fatalf("the Wi-Fi page: %d\n%s", w.Code, b)
	}
	// A phone checking for a captive portal, or asking for anything else, is sent to it.
	for _, r := range []req{onSetup("GET", "/hotspot-detect.html", "captive.apple.com", nil),
		onSetup("GET", "/generate_204", "connectivitycheck.gstatic.com", nil), onSetup("GET", "/settings/reset", wifi.SetupAddr, nil)} {
		if w := tt.do(r); w.Code != http.StatusFound || w.Header().Get("Location") != "http://10.42.0.1/" {
			t.Errorf("%s%s: %d %s", r.headers["X-Forwarded-Host"], r.path, w.Code, w.Header().Get("Location"))
		}
	}
	// Nothing of the dashboard is reachable this way, logged in or not.
	if w := tt.do(onSetup("POST", "/settings/reset", wifi.SetupAddr, url.Values{"confirm": {"yes"}})); w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Errorf("a dashboard POST from the setup network: %d", w.Code)
	}
	// Another site can't post to it.
	r := onSetup("POST", "/join", wifi.SetupAddr, url.Values{"ssid": {"Home"}, "password": {"correct horse"}})
	r.origin = "http://evil.example"
	if w := tt.do(r); w.Code != http.StatusForbidden || len(f.joined) != 0 {
		t.Errorf("cross-site join: %d", w.Code)
	}

	// Choosing a network: the page says what happens next, and the supervisor joins a moment later.
	w = tt.do(onSetup("POST", "/join", wifi.SetupAddr, url.Values{"ssid": {"Home"}, "password": {"correct horse"}}))
	b = w.Body.String()
	if w.Code != http.StatusOK || len(f.joined) != 1 || f.joined[0].SSID != "Home" || f.later[0] ||
		!strings.Contains(b, "Joining Home") || !strings.Contains(b, "https://"+unitID+".local") {
		t.Fatalf("join: %d %+v\n%s", w.Code, f.joined, b)
	}
	// A WPA3-only network is joined as one; a typed name works too.
	tt.do(onSetup("POST", "/join", wifi.SetupAddr, url.Values{"ssid": {"New"}, "password": {"correct horse"}}))
	tt.do(onSetup("POST", "/join", wifi.SetupAddr, url.Values{"ssid": {""}, "other_ssid": {" Hidden "}, "password": {"correct horse"}}))
	if len(f.joined) != 3 || !f.joined[1].WPA3 || f.joined[2].SSID != "Hidden" || f.joined[2].WPA3 {
		t.Errorf("choices: %+v", f.joined)
	}
	// A short password never reaches the helper.
	if w := tt.do(onSetup("POST", "/join", wifi.SetupAddr, url.Values{"ssid": {"Home"}, "password": {"short"}})); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "8 to 63 characters") || len(f.joined) != 3 {
		t.Errorf("short password: %d", w.Code)
	}
	// The last attempt failed: the page says why.
	f.state.Last = &wifi.Outcome{SSID: "Home", Result: wifi.JoinResult{Reason: "the password was wrong"}}
	if b := tt.do(onSetup("GET", "/", wifi.SetupAddr, nil)).Body.String(); !strings.Contains(b, "Couldn't join Home: the password was wrong") {
		t.Errorf("failed join not shown:\n%s", b)
	}

	// The marker counts only from Caddy: from anywhere else it's an ordinary request, which needs a login.
	r = onSetup("GET", "/", wifi.SetupAddr, nil)
	r.headers[caddy.SetupNetworkHeader] = "0"
	if w := tt.do(r); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("without the marker: %d %s", w.Code, w.Header().Get("Location"))
	}
}

func TestNetworkSettings(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	if w := tt.do(req{method: "GET", path: "/settings/network", cookie: sess}); w.Code != http.StatusNotFound {
		t.Errorf("without Wi-Fi: %d", w.Code)
	}
	f := &fakeWiFi{state: wifi.State{Status: wifi.Status{WiFi: "wlan0", Ethernet: true}}, nets: []wifi.Network{{SSID: "Home", Signal: 50, Security: "WPA2"}}}
	tt.srv.WiFi = f
	b := tt.do(req{method: "GET", path: "/settings/network", cookie: sess}).Body.String()
	if !strings.Contains(b, "Connected by cable") || !strings.Contains(b, `action="/settings/network/join"`) {
		t.Fatalf("page:\n%s", b)
	}
	// Dad's network, for later.
	w := tt.do(post("/settings/network/join", url.Values{"ssid": {""}, "other_ssid": {"Dad's"}, "password": {"his password"}, "later": {"yes"}}, sess))
	if w.Code != http.StatusSeeOther || len(f.later) != 1 || !f.later[0] || f.joined[0].SSID != "Dad's" {
		t.Fatalf("later: %d %+v", w.Code, f.joined)
	}
	b = tt.do(req{method: "GET", path: "/settings/network?saved=1", cookie: sess}).Body.String()
	if !strings.Contains(b, "It joins <strong>Dad&#39;s</strong> when that's in range") || !strings.Contains(b, "Forget Dad&#39;s") {
		t.Errorf("saved network not shown:\n%s", b)
	}
	if w := tt.do(post("/settings/network/forget", url.Values{}, sess)); w.Code != http.StatusSeeOther || f.state.Saved != "" {
		t.Errorf("forget: %d", w.Code)
	}
	f.err = errors.New("helper: wifi.join: wifi: NetworkManager: exit status 1")
	if w := tt.do(post("/settings/network/join", url.Values{"ssid": {"Home"}, "password": {"correct horse"}}, sess)); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "Not saved: wifi: NetworkManager") {
		t.Errorf("helper error: %d\n%s", w.Code, w.Body.String())
	}
}

func TestWizardNetworkStep(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	if b := tt.do(req{method: "GET", path: "/setup", cookie: sess}).Body.String(); !strings.Contains(b, `href="/setup?step=role"`) {
		t.Errorf("without Wi-Fi, the welcome goes to the role:\n%s", b)
	}
	f := &fakeWiFi{state: wifi.State{Status: wifi.Status{WiFi: "wlan0", Ethernet: true}}}
	tt.srv.WiFi = f
	if b := tt.do(req{method: "GET", path: "/setup", cookie: sess}).Body.String(); !strings.Contains(b, `href="/setup?step=network"`) {
		t.Errorf("the welcome skips the network:\n%s", b)
	}
	b := tt.do(req{method: "GET", path: "/setup?step=network", cookie: sess}).Body.String()
	if !strings.Contains(b, "Connected by cable") || !strings.Contains(b, `href="/setup?step=role"`) || !strings.Contains(b, `name="next" value="/setup?step=role"`) {
		t.Fatalf("network step:\n%s", b)
	}
	w := tt.do(post("/settings/network/join", url.Values{"ssid": {""}, "other_ssid": {"Dad's"}, "password": {"his password"},
		"later": {"yes"}, "next": {"/setup?step=role"}}, sess))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup?step=role" {
		t.Errorf("later, from the wizard: %d %s", w.Code, w.Header().Get("Location"))
	}
}
