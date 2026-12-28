package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/wymp/squirrel/internal/config"
)

// The setup wizard (task 0016): after the first login and the admin password, it walks the owner through what the
// unit is for, its public address (a hub) or its hub (a target), and a summary. Each step writes only the
// configuration document, through the same forms the settings pages use; finishing sets unit.setup_complete.

var setupSteps = map[string]string{
	"":        "Welcome",
	"network": "Network",
	"role":    "What it's for",
	"ssh":     "SSH",
	"drive":   "The drive",
	"public":  "Public address",
	"pair":    "Your hub",
	"done":    "Summary",
}

func (s *Server) setupPage(w http.ResponseWriter, r *http.Request) {
	step := r.URL.Query().Get("step")
	if _, ok := setupSteps[step]; !ok {
		http.NotFound(w, r)
		return
	}
	s.renderSetup(w, r, http.StatusOK, step, "", nil)
}

func (s *Server) renderSetup(w http.ResponseWriter, r *http.Request, status int, step, errMsg string, form *config.Public) {
	doc := s.Config.Get()
	token, _ := s.Secrets.Get(config.DuckDNSTokenSecret)
	d := pageData{
		Title: "Set up · " + setupSteps[step], Nav: "setup", Doc: doc, Public: doc.Public, HasToken: token != "",
		Error: errMsg, Step: step, Next: "/setup?step=done",
	}
	if form != nil {
		d.Public = *form
	}
	switch step {
	case "":
		d.Next = "/setup?step=role"
		if s.WiFi != nil {
			d.Next = "/setup?step=network"
		}
	case "network":
		if s.WiFi == nil {
			http.Redirect(w, r, "/setup?step=role", http.StatusSeeOther)
			return
		}
		d.Network = s.networkData(r.Context(), false)
		d.Network.Next = "/setup?step=role"
		d.Next = "/setup?step=role"
	case "ssh":
		if s.SSH == nil {
			http.Redirect(w, r, "/setup?step=drive", http.StatusSeeOther)
			return
		}
		d.SSH = s.sshData(r.Context())
		d.Next = "/setup?step=drive"
	case "drive":
		s.storageData(r.Context(), &d)
		d.Next = setupAfterDrive(doc)
	case "done":
		if s.Storage != nil {
			s.storageData(r.Context(), &d)
		}
		if s.UnitKey != nil {
			// The card left on the boot partition (a unit that made its own identity) can go as setup finishes.
			on, err := s.UnitKey.CardOnBoot(r.Context())
			d.UnitKey = &unitKeyData{CardOnBoot: on}
			if err != nil {
				d.UnitKey.CardErr = helperMessage(err)
			}
		}
	}
	if results, _ := s.Results(); results != nil {
		if res, ok := results["caddy"]; ok {
			d.Caddy = &res
		}
	}
	s.render(w, r, "setup", status, d)
}

// setupRole sets the capabilities (S01) and goes on to the step they need.
func (s *Server) setupRole(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	rev, err := strconv.ParseInt(r.PostFormValue("revision"), 10, 64)
	role := r.PostFormValue("role")
	if err != nil || (role != "hub" && role != "target" && role != "both") {
		s.renderSetup(w, r, http.StatusBadRequest, "role", "Choose what this unit is for.", nil)
		return
	}
	_, err = s.Config.Update(rev, func(d *config.Document) error {
		d.Capabilities.SyncHub = role != "target"
		d.Capabilities.BackupTarget = role != "hub"
		return nil
	})
	switch {
	case errors.Is(err, config.ErrStale):
		s.renderSetup(w, r, http.StatusConflict, "role", "The settings changed in another window. Here they are now; try again.", nil)
		return
	case err != nil:
		s.Log.Error("setup: capabilities", "err", err)
		s.renderSetup(w, r, http.StatusInternalServerError, "role", "Couldn't save. Try again.", nil)
		return
	}
	s.Log.Info("setup: capabilities", "role", role)
	http.Redirect(w, r, "/setup?step=ssh", http.StatusSeeOther)
}

// setupFinish ends setup mode, removing the unit card from the boot partition first if the owner asked: they confirm
// they have it by typing the unit key's last characters, as on Settings → Unit key.
func (s *Server) setupFinish(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if c := s.Config.Get().Capabilities; !c.SyncHub && !c.BackupTarget {
		s.renderSetup(w, r, http.StatusBadRequest, "role", "Choose what this unit is for first.", nil)
		return
	}
	if s.UnitKey != nil && r.PostFormValue("remove_card") == "yes" {
		suffix := strings.TrimSpace(r.PostFormValue("key_suffix"))
		if suffix == "" {
			s.renderSetup(w, r, http.StatusBadRequest, "done", "Type the last 4 characters of the unit key, from your "+
				"card, to remove the card from the SD card; or untick that box to keep it there for now.", nil)
			return
		}
		if err := s.UnitKey.RemoveCard(r.Context(), suffix); err != nil {
			s.Log.Warn("setup: removing the card from the boot partition", "err", err)
			s.renderSetup(w, r, http.StatusBadRequest, "done", "Setup isn't finished, and the card is still on the SD "+
				"card: "+helperMessage(err)+".", nil)
			return
		}
		s.Log.Info("setup: the unit card was removed from the boot partition")
	}
	_, err := s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
		if !d.Capabilities.SyncHub && !d.Capabilities.BackupTarget {
			return errNoRole
		}
		d.Unit.SetupComplete = true
		return nil
	})
	switch {
	case errors.Is(err, errNoRole):
		s.renderSetup(w, r, http.StatusBadRequest, "role", "Choose what this unit is for first.", nil)
		return
	case err != nil:
		s.Log.Error("setup: finishing", "err", err)
		s.renderSetup(w, r, http.StatusInternalServerError, "done", "Couldn't save. Try again.", nil)
		return
	}
	s.Log.Info("setup complete")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

var errNoRole = errors.New("no capability chosen")

// setupAfterDrive is the step after the drive: a hub's public address, or a target-only unit's hub.
func setupAfterDrive(doc *config.Document) string {
	if doc.Capabilities.SyncHub {
		return "/setup?step=public"
	}
	return "/setup?step=pair"
}

// wizardNext is where a shared form goes after saving when the wizard sent it: only a wizard step, so the field can't
// redirect anywhere else.
func wizardNext(r *http.Request) string {
	next := r.PostFormValue("next")
	if step, ok := strings.CutPrefix(next, "/setup?step="); ok {
		if _, known := setupSteps[step]; known {
			return next
		}
	}
	return ""
}

// wizardStep is the step a shared form's errors go back to.
func wizardStep(r *http.Request) string {
	switch r.URL.Path {
	case "/backups/pair":
		return "pair"
	case "/settings/storage/prepare":
		return "drive"
	}
	return "public"
}
