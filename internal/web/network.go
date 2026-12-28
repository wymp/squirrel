package web

import (
	"context"
	"io/fs"
	"net"
	"net/http"
	"strings"

	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/wifi"
)

// The unit's network (task 0015, S15): the setup network's Wi-Fi page, Settings → Network, and the wizard's network
// step. They share one form: pick a network in range (or type one), its password, and join it now or when it's in
// range.
//
// The setup network's page is the only thing a phone on the setup network reaches over plain HTTP (Caddy marks those
// requests): joining that network took the setup code, so the page needs no login, and it changes nothing but the
// Wi-Fi. Logging in and the rest of setup happen over HTTPS once the unit is on the owner's network.

// WiFiOps is the manager's Wi-Fi: the supervisor that runs the setup network and joins networks, and the helper's scan.
type WiFiOps interface {
	State() wifi.State
	Join(ctx context.Context, c wifi.Choice, later bool) (wifi.JoinResult, error)
	Scan(ctx context.Context) ([]wifi.Network, error)
	Forget(ctx context.Context) error
}

type networkData struct {
	wifi.State
	Networks []wifi.Network
	ScanErr  string
	// OnSetupNetwork: the page is shown to a phone on the setup network.
	OnSetupNetwork bool
	Action         string // where the form posts
	Next           string // the wizard's next step, when the wizard shows the form
	SetupAddr      string
}

func (s *Server) networkData(ctx context.Context, onSetup bool) *networkData {
	d := &networkData{State: s.WiFi.State(), OnSetupNetwork: onSetup, Action: "/settings/network/join", SetupAddr: wifi.SetupAddr}
	if onSetup {
		d.Action = "/join"
	}
	if d.Status.WiFi != "" {
		nets, err := s.WiFi.Scan(ctx)
		if err != nil {
			d.ScanErr = helperMessage(err)
		}
		d.Networks = nets
	}
	return d
}

// fromSetupNetwork reports whether Caddy marked r as coming from a phone on the setup network.
func fromSetupNetwork(r *http.Request) bool {
	return fromLoopback(r) && r.Header.Get(caddy.SetupNetworkHeader) == "1"
}

// setupNetworkHandler serves phones on the setup network: the Wi-Fi page at the unit's address, whatever they asked
// for, so their captive-portal sheet shows it.
func (s *Server) setupNetworkHandler(static fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		s.renderSetupNetwork(w, r, http.StatusOK, "", "")
	})
	mux.HandleFunc("POST /join", s.joinWiFi)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := requestHost(r)
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if s.WiFi == nil || host != wifi.SetupAddr || (r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/static/") && r.URL.Path != "/") {
			// A phone checking for a captive portal (captive.apple.com, connectivitycheck.gstatic.com...), or a page
			// it remembered: send it to the Wi-Fi page.
			http.Redirect(w, r, "http://"+wifi.SetupAddr+"/", http.StatusFound)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) renderSetupNetwork(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string) {
	d := pageData{Title: "Wi-Fi", Error: errMsg, Notice: notice, Network: s.networkData(r.Context(), true)}
	s.render(w, r, "network", status, d)
}

func (s *Server) networkPage(w http.ResponseWriter, r *http.Request) {
	if s.WiFi == nil {
		http.NotFound(w, r)
		return
	}
	notice := ""
	switch {
	case r.URL.Query().Get("saved") != "":
		notice = "Saved: the unit joins it whenever it's in range."
	case r.URL.Query().Get("forgot") != "":
		notice = "The unit has forgotten that network."
	}
	s.renderNetwork(w, r, http.StatusOK, "", notice)
}

func (s *Server) renderNetwork(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string) {
	d := pageData{Title: "Network", Nav: "settings", Doc: s.Config.Get(), Error: errMsg, Notice: notice,
		Network: s.networkData(r.Context(), false)}
	s.render(w, r, "network", status, d)
}

// choice reads the form: a network from the list, or one typed in; WPA3-only when the scan says so.
func (s *Server) choice(r *http.Request, nets []wifi.Network) wifi.Choice {
	ssid := r.PostFormValue("ssid")
	if ssid == "" {
		ssid = strings.TrimSpace(r.PostFormValue("other_ssid"))
	}
	c := wifi.Choice{SSID: ssid, Password: r.PostFormValue("password")}
	for _, n := range nets {
		if n.SSID == ssid {
			sec := " " + n.Security + " "
			c.WPA3 = strings.Contains(sec, "WPA3") && !strings.Contains(sec, "WPA2") && !strings.Contains(sec, "WPA1")
		}
	}
	return c
}

// joinWiFi takes the form from the setup network's page, Settings → Network, or the wizard (next=setup).
func (s *Server) joinWiFi(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if s.WiFi == nil {
		http.NotFound(w, r)
		return
	}
	onSetup := fromSetupNetwork(r)
	fail := func(msg string) {
		switch {
		case onSetup:
			s.renderSetupNetwork(w, r, http.StatusBadRequest, msg, "")
		case wizardNext(r) != "":
			s.renderSetup(w, r, http.StatusBadRequest, "network", msg, nil)
		default:
			s.renderNetwork(w, r, http.StatusBadRequest, msg, "")
		}
	}
	nets, _ := s.WiFi.Scan(r.Context())
	c := s.choice(r, nets)
	later := r.PostFormValue("later") == "yes"
	if err := c.Validate(); err != nil {
		fail("Not joined: " + err.Error() + ".")
		return
	}
	if _, err := s.WiFi.Join(r.Context(), c, later); err != nil {
		s.Log.Warn("Wi-Fi", "ssid", c.SSID, "later", later, "err", err)
		fail("Not saved: " + helperMessage(err) + ".")
		return
	}
	s.Log.Info("Wi-Fi chosen", "ssid", c.SSID, "later", later, "from_setup_network", onSetup)
	switch {
	case later && wizardNext(r) != "":
		http.Redirect(w, r, wizardNext(r), http.StatusSeeOther)
	case later && onSetup:
		s.renderSetupNetwork(w, r, http.StatusOK, "", "Saved: the unit joins "+c.SSID+" whenever it's in range.")
	case later:
		http.Redirect(w, r, "/settings/network?saved=1", http.StatusSeeOther)
	default:
		// Joining now: the unit may leave the network this page came over, so this is the last word it gets.
		d := pageData{Title: "Joining " + c.SSID, Nav: "settings", Doc: s.Config.Get(), Network: s.networkData(r.Context(), onSetup)}
		d.Network.Joining = c.SSID
		if onSetup {
			d.Nav = ""
		}
		s.render(w, r, "network", http.StatusOK, d)
	}
}

func (s *Server) forgetWiFi(w http.ResponseWriter, r *http.Request) {
	if s.WiFi == nil {
		http.NotFound(w, r)
		return
	}
	if err := s.WiFi.Forget(r.Context()); err != nil {
		s.renderNetwork(w, r, http.StatusInternalServerError, "Not forgotten: "+helperMessage(err)+".", "")
		return
	}
	http.Redirect(w, r, "/settings/network?forgot=1", http.StatusSeeOther)
}
