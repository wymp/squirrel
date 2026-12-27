package web

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/wymp/squirrel/internal/storage"
)

// Storage is the data pool, through the root helper (tasks 0020, 0022, 0023).
type Storage interface {
	Drives(ctx context.Context) ([]storage.Drive, error)
	Status(ctx context.Context) (*storage.Status, error)
	Prepare(ctx context.Context, device, keySuffix string) error
	Add(ctx context.Context, device, mode, keySuffix string) error
	Replace(ctx context.Context, old, device, keySuffix string) error
	AllowDegraded(ctx context.Context) error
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
	if s.Usage != nil {
		d.Usage = s.Usage()
	}
	// Drives to prepare, or to add or replace with once the pool is up.
	if !st.Prepared || st.Mounted {
		if d.Drives, err = s.Storage.Drives(ctx); err != nil {
			s.Log.Error("listing drives", "err", err)
			d.StorageErr = "Couldn't list the drives."
		}
	}
}

func (s *Server) storagePage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	switch {
	case r.URL.Query().Get("prepared") != "":
		notice = "The drive is ready, and holds this unit's data from now on."
	case r.URL.Query().Get("added") == "space":
		notice = "The drive is added: its space is part of the data volume now."
	case r.URL.Query().Get("added") == "mirror":
		notice = "The drive is added: the mirror is copying the data onto it, which takes a while. Until it's done, losing the first drive still loses the data."
	case r.URL.Query().Get("replacing") != "":
		notice = "The new drive is in: the data is copying onto it, and the old drive leaves the pool when that's done. Keep both connected until then."
	case r.URL.Query().Get("replaced") != "":
		notice = "The new drive is in the missing drive's place: the mirror is copying the data onto it, and the missing drive is no longer part of the pool."
	case r.URL.Query().Get("degraded") != "":
		notice = "The mirror carries on with the drive that's left. Put the missing one back, or replace it, soon: one more failure loses the data."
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

// addDrive erases the chosen drive and adds it to the pool: more space, or a mirror (S28, task 0058).
func (s *Server) addDrive(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	device, suffix, mode := r.PostFormValue("device"), strings.TrimSpace(r.PostFormValue("key_suffix")), r.PostFormValue("mode")
	switch {
	case s.Storage == nil:
		s.renderStorage(w, r, http.StatusNotFound, "This unit can't manage drives.", "")
		return
	case device == "":
		s.renderStorage(w, r, http.StatusBadRequest, "Choose a drive.", "")
		return
	case mode != "space" && mode != "mirror":
		s.renderStorage(w, r, http.StatusBadRequest, "Choose more space or a mirror.", "")
		return
	case r.PostFormValue("erase") != "yes":
		s.renderStorage(w, r, http.StatusBadRequest, "Confirm that everything on the drive may be erased.", "")
		return
	}
	lvmMode := storage.ModeLinear
	if mode == "mirror" {
		lvmMode = storage.ModeMirror
	}
	if err := s.Storage.Add(r.Context(), device, lvmMode, suffix); err != nil {
		s.Log.Error("adding a drive", "device", device, "mode", mode, "err", err)
		s.renderStorage(w, r, http.StatusBadRequest, "The drive wasn't added: "+helperMessage(err)+".", "")
		return
	}
	s.Log.Info("drive added", "device", device, "mode", mode)
	http.Redirect(w, r, "/settings/storage?added="+mode, http.StatusSeeOther)
}

// replaceDrive erases the chosen drive and puts it in the place of a pool drive (task 0058).
func (s *Server) replaceDrive(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	old, device, suffix := r.PostFormValue("old"), r.PostFormValue("device"), strings.TrimSpace(r.PostFormValue("key_suffix"))
	switch {
	case s.Storage == nil:
		s.renderStorage(w, r, http.StatusNotFound, "This unit can't manage drives.", "")
		return
	case old == "":
		s.renderStorage(w, r, http.StatusBadRequest, "Choose the drive to replace.", "")
		return
	case device == "":
		s.renderStorage(w, r, http.StatusBadRequest, "Choose the new drive.", "")
		return
	case r.PostFormValue("erase") != "yes":
		s.renderStorage(w, r, http.StatusBadRequest, "Confirm that everything on the new drive may be erased.", "")
		return
	}
	// Whether the old drive is there decides what happens; read it before it changes.
	present := false
	if st, err := s.Storage.Status(r.Context()); err == nil {
		for _, d := range st.Drives {
			if d.UUID == old {
				present = d.Present
			}
		}
	}
	if err := s.Storage.Replace(r.Context(), old, device, suffix); err != nil {
		s.Log.Error("replacing a drive", "old", old, "device", device, "err", err)
		s.renderStorage(w, r, http.StatusBadRequest, "The drive wasn't replaced: "+helperMessage(err)+".", "")
		return
	}
	s.Log.Info("drive replacement started", "old", old, "device", device)
	if present {
		http.Redirect(w, r, "/settings/storage?replacing=1", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings/storage?replaced=1", http.StatusSeeOther)
}

// allowDegraded starts a mirror without its missing drive, once the owner confirms.
func (s *Server) allowDegraded(w http.ResponseWriter, r *http.Request) {
	if s.Storage == nil {
		s.renderStorage(w, r, http.StatusNotFound, "This unit can't manage drives.", "")
		return
	}
	if r.PostFormValue("confirm") != "yes" {
		s.renderStorage(w, r, http.StatusBadRequest, "Confirm that the mirror should carry on with one drive.", "")
		return
	}
	if err := s.Storage.AllowDegraded(r.Context()); err != nil {
		s.Log.Error("degraded mirror", "err", err)
		s.renderStorage(w, r, http.StatusBadRequest, "The mirror didn't start: "+helperMessage(err)+".", "")
		return
	}
	s.Log.Warn("mirror running with a drive missing, as the owner asked")
	http.Redirect(w, r, "/settings/storage?degraded=1", http.StatusSeeOther)
}

// helperMessage is a helper error for people: without the package prefixes.
func helperMessage(err error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, "helper: "); i >= 0 {
		msg = msg[i+len("helper: "):]
	}
	msg = helperOpRE.ReplaceAllString(msg, "") // the helper's "storage.prepare: ", an operation's name
	if i := strings.LastIndex(msg, "storage: "); i >= 0 {
		msg = msg[i+len("storage: "):]
	}
	return msg
}

var helperOpRE = regexp.MustCompile(`^[a-z]+(\.[a-z-]+)+: `)
