package web

import (
	"net/http"
	"strings"
)

// A factory reset (task 0018): back to setup mode, keeping the unit's identity and, unless the owner says otherwise,
// the data on its drives. Proved with the unit key's last characters from the card, like erasing a drive.

func (s *Server) resetPage(w http.ResponseWriter, r *http.Request) {
	s.renderReset(w, r, http.StatusOK, "", false)
}

func (s *Server) renderReset(w http.ResponseWriter, r *http.Request, status int, errMsg string, started bool) {
	d := pageData{Title: "Reset", Nav: "settings", Doc: s.Config.Get(), Error: errMsg, ResetStarted: started}
	if s.Storage != nil {
		if st, err := s.Storage.Status(r.Context()); err == nil && st.Prepared {
			d.Pool = st
		}
	}
	s.render(w, r, "reset", status, d)
}

func (s *Server) factoryReset(w http.ResponseWriter, r *http.Request) {
	if s.FactoryReset == nil {
		s.renderReset(w, r, http.StatusNotFound, "This unit can't be reset from here.", false)
		return
	}
	if r.PostFormValue("confirm") != "yes" {
		s.renderReset(w, r, http.StatusBadRequest, "Nothing was reset: confirm that this unit's settings may be removed.", false)
		return
	}
	erase := r.PostFormValue("data") == "erase"
	if erase && r.PostFormValue("erase") != "yes" {
		s.renderReset(w, r, http.StatusBadRequest, "Nothing was reset: confirm that the data on the drives may be erased.", false)
		return
	}
	if err := s.FactoryReset(r.Context(), strings.TrimSpace(r.PostFormValue("key_suffix")), erase); err != nil {
		s.Log.Warn("factory reset", "err", err)
		s.renderReset(w, r, http.StatusBadRequest, "Nothing was reset: "+helperMessage(err)+".", false)
		return
	}
	s.Log.Warn("factory reset started", "erase", erase)
	s.renderReset(w, r, http.StatusOK, "", true)
}
