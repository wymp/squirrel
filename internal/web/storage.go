package web

import (
	"context"
	"net/http"
	"strings"

	"github.com/wymp/squirrel/internal/storage"
)

// Storage is the data pool, through the root helper (tasks 0020, 0022, 0023).
type Storage interface {
	Drives(ctx context.Context) ([]storage.Drive, error)
	Status(ctx context.Context) (*storage.Status, error)
	Prepare(ctx context.Context, device, keySuffix string) error
}

// storageData fills in the pool's state and the attached drives.
func (s *Server) storageData(ctx context.Context, d *pageData) {
	if s.Storage == nil {
		d.StorageErr = "This unit can't manage drives."
		return
	}
	st, err := s.Storage.Status(ctx)
	if err != nil {
		s.Log.Error("storage status", "err", err)
		d.StorageErr = "Couldn't read the drives' state."
		return
	}
	d.Pool = st
	if !st.Prepared {
		if d.Drives, err = s.Storage.Drives(ctx); err != nil {
			s.Log.Error("listing drives", "err", err)
			d.StorageErr = "Couldn't list the drives."
		}
	}
}

func (s *Server) storagePage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	if r.URL.Query().Get("prepared") != "" {
		notice = "The drive is ready, and holds this unit's data from now on."
	}
	s.renderStorage(w, r, http.StatusOK, "", notice)
}

func (s *Server) renderStorage(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string) {
	if wizardNext(r) != "" {
		s.renderSetup(w, r, status, "drive", errMsg, nil)
		return
	}
	d := pageData{Title: "Storage", Nav: "settings", Doc: s.Config.Get(), Error: errMsg, Notice: notice}
	s.storageData(r.Context(), &d)
	s.render(w, r, "storage", status, d)
}

// prepareDrive erases the chosen drive and makes it the unit's encrypted pool. It takes a while (formatting, and
// moving what's already in the data directory onto the drive), so the page waits.
func (s *Server) prepareDrive(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	device, suffix := r.PostFormValue("device"), strings.TrimSpace(r.PostFormValue("key_suffix"))
	switch {
	case s.Storage == nil:
		s.renderStorage(w, r, http.StatusNotFound, "This unit can't manage drives.", "")
		return
	case device == "":
		s.renderStorage(w, r, http.StatusBadRequest, "Choose a drive.", "")
		return
	case r.PostFormValue("erase") != "yes":
		s.renderStorage(w, r, http.StatusBadRequest, "Confirm that everything on the drive may be erased.", "")
		return
	}
	if err := s.Storage.Prepare(r.Context(), device, suffix); err != nil {
		s.Log.Error("preparing a drive", "device", device, "err", err)
		s.renderStorage(w, r, http.StatusBadRequest, "The drive wasn't prepared: "+helperMessage(err)+".", "")
		return
	}
	s.Log.Info("drive prepared", "device", device)
	if next := wizardNext(r); next != "" {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings/storage?prepared=1", http.StatusSeeOther)
}

// helperMessage is a helper error for people: without the package prefixes.
func helperMessage(err error) string {
	msg := err.Error()
	for _, p := range []string{"helper: ", "storage: "} {
		if i := strings.LastIndex(msg, p); i >= 0 {
			msg = msg[i+len(p):]
		}
	}
	return msg
}
