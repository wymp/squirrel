package web

import (
	"context"
	"net/http"
	"strings"
)

// The unit key (task 0047, S25): the unit card left on the boot partition, removed once the owner shows they hold it,
// and rotating the key. The manager never sees the key: the helper checks its last characters, and writes a new card
// to the boot partition.

// UnitKeyOps are the helper's unit-key operations (helper.System).
type UnitKeyOps interface {
	CardOnBoot(ctx context.Context) (bool, error)
	RemoveCard(ctx context.Context, keySuffix string) error
	RotateUnitKey(ctx context.Context, keySuffix string) error
}

type unitKeyData struct {
	CardOnBoot bool
	CardErr    string
	Rotated    bool // just now: the new card is on the boot partition
}

func (s *Server) unitKeyPage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	switch {
	case r.URL.Query().Get("removed") != "":
		notice = "The card is no longer on the SD card. Keep yours safe."
	case r.URL.Query().Get("rotated") != "":
		notice = "The unit has a new key, and its drives are locked with it."
	}
	s.renderUnitKey(w, r, http.StatusOK, "", notice, r.URL.Query().Get("rotated") != "")
}

func (s *Server) renderUnitKey(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string, rotated bool) {
	if s.UnitKey == nil {
		http.NotFound(w, r)
		return
	}
	d := pageData{Title: "Unit key", Nav: "settings", Doc: s.Config.Get(), Error: errMsg, Notice: notice}
	uk := &unitKeyData{Rotated: rotated}
	on, err := s.UnitKey.CardOnBoot(r.Context())
	if err != nil {
		uk.CardErr = helperMessage(err)
	}
	uk.CardOnBoot = on
	d.UnitKey = uk
	if s.Storage != nil {
		if st, err := s.Storage.Status(r.Context()); err == nil && st.Prepared {
			d.Pool = st
		}
	}
	s.render(w, r, "unitkey", status, d)
}

func (s *Server) removeCard(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if s.UnitKey == nil {
		http.NotFound(w, r)
		return
	}
	if err := s.UnitKey.RemoveCard(r.Context(), strings.TrimSpace(r.PostFormValue("key_suffix"))); err != nil {
		s.Log.Warn("removing the card from the boot partition", "err", err)
		s.renderUnitKey(w, r, http.StatusBadRequest, "The card is still on the SD card: "+helperMessage(err)+".", "", false)
		return
	}
	s.Log.Info("the unit card was removed from the boot partition")
	http.Redirect(w, r, "/settings/unit-key?removed=1", http.StatusSeeOther)
}

func (s *Server) rotateUnitKey(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if s.UnitKey == nil {
		http.NotFound(w, r)
		return
	}
	if r.PostFormValue("confirm") != "yes" {
		s.renderUnitKey(w, r, http.StatusBadRequest, "The key wasn't changed: confirm that the old card stops working.", "", false)
		return
	}
	if err := s.UnitKey.RotateUnitKey(r.Context(), strings.TrimSpace(r.PostFormValue("key_suffix"))); err != nil {
		s.Log.Warn("rotating the unit key", "err", err)
		if msg := err.Error(); strings.Contains(msg, "the new key works") || strings.Contains(msg, "has its new key") {
			// Past the point of no return: the new key is the unit's, and its card is on the boot partition.
			s.renderUnitKey(w, r, http.StatusInternalServerError, "The unit has its new key (the new card is on the SD "+
				"card), but one step didn't finish: "+helperMessage(err)+". Make a new key again to finish it.", "", true)
			return
		}
		s.renderUnitKey(w, r, http.StatusBadRequest, "The key wasn't changed: "+helperMessage(err)+".", "", false)
		return
	}
	s.Log.Warn("the unit key was rotated; the new card is on the boot partition")
	http.Redirect(w, r, "/settings/unit-key?rotated=1", http.StatusSeeOther)
}
