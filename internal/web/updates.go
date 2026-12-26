package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/updates"
)

// updatesPage shows how automatic updates are going (task 0014) and when the unit restarts for them.
func (s *Server) updatesPage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	switch r.URL.Query().Get("saved") {
	case "1":
		notice = "Saved."
	case "restart":
		notice = "Restarting: the dashboard is back in a minute or two."
	}
	s.renderUpdates(w, r, http.StatusOK, "", notice)
}

func (s *Server) renderUpdates(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string) {
	doc := s.Config.Get()
	d := pageData{Title: "Updates", Nav: "settings", Doc: doc, Error: errMsg, Notice: notice}
	if s.UpdateStatus != nil {
		d.UpdateStatus = s.UpdateStatus()
	}
	_, d.NextRestart = updates.InWindow(doc.Updates.RestartWindow, timeNow())
	s.render(w, r, "updates", status, d)
}

// saveUpdates sets the restart window and whether restarts are automatic.
func (s *Server) saveUpdates(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	rev, err := strconv.ParseInt(r.PostFormValue("revision"), 10, 64)
	window := strings.TrimSpace(r.PostFormValue("window"))
	if err != nil {
		s.renderUpdates(w, r, http.StatusBadRequest, "The form was incomplete. Try again.", "")
		return
	}
	_, err = s.Config.Update(rev, func(d *config.Document) error {
		d.Updates.AutoRestart = r.PostFormValue("auto") == "yes"
		d.Updates.RestartWindow = window
		return nil
	})
	switch {
	case errors.Is(err, config.ErrStale):
		s.renderUpdates(w, r, http.StatusConflict, "The settings changed in another window. Here they are now; try again.", "")
	case err != nil:
		s.renderUpdates(w, r, http.StatusBadRequest, "The restart time is a time of day, like 04:00.", "")
	default:
		s.Log.Info("update settings changed", "auto_restart", r.PostFormValue("auto") == "yes", "window", window)
		http.Redirect(w, r, "/settings/updates?saved=1", http.StatusSeeOther)
	}
}

// restartNow restarts the unit at the owner's request.
func (s *Server) restartNow(w http.ResponseWriter, r *http.Request) {
	if s.Reboot == nil {
		s.renderUpdates(w, r, http.StatusNotFound, "This unit can't restart itself.", "")
		return
	}
	if err := s.Reboot(r.Context(), "the owner restarted it from the dashboard"); err != nil {
		s.Log.Error("restart", "err", err)
		s.renderUpdates(w, r, http.StatusInternalServerError, "Couldn't restart: "+helperMessage(err)+".", "")
		return
	}
	s.Log.Info("restarting at the owner's request")
	http.Redirect(w, r, "/settings/updates?saved=restart", http.StatusSeeOther)
}
