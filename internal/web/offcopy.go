package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/offcopy"
	"github.com/wymp/squirrel/internal/storage"
)

// Offline copies (task 0038): a USB drive plugged into a target, prepared once, and copied to now and then.

type copyData struct {
	Status    *offcopy.Status
	Running   bool
	Copies    []storage.Drive // connected copy drives
	Others    []storage.Drive // drives that could become one
	DrivesErr string
	Overdue   bool
	Now       time.Time
}

// LastOn is when a copy to the drive last finished complete.
func (c *copyData) LastOn(uuid string) time.Time {
	if c.Status == nil {
		return time.Time{}
	}
	return c.Status.Drives[uuid]
}

func (s *Server) copyPage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	switch {
	case r.URL.Query().Get("prepared") != "":
		notice = "The drive is ready: start a copy to it below."
	case r.URL.Query().Get("started") != "":
		notice = "Copy started. Leave the drive plugged in until it's done; this page shows how it's going."
	}
	s.renderCopy(w, r, http.StatusOK, "", notice)
}

func (s *Server) renderCopy(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string) {
	doc := s.Config.Get()
	if s.Copy == nil || !doc.Capabilities.BackupTarget {
		http.NotFound(w, r)
		return
	}
	d := pageData{Title: "Offline copy", Nav: "backups", Doc: doc, Error: errMsg, Notice: notice}
	c := &copyData{Now: time.Now()}
	c.Status, _ = s.Copy.Status()
	ctx, cancel := context.WithTimeout(r.Context(), overviewTimeout)
	defer cancel()
	c.Running = s.Copy.Running(ctx)
	c.Overdue = copyOverdue(c.Status, time.Now())
	if s.Storage != nil {
		drives, err := s.Storage.Drives(ctx)
		if err != nil {
			c.DrivesErr = helperMessage(err)
		}
		for _, dr := range drives {
			switch {
			case dr.State == storage.DriveCopy:
				c.Copies = append(c.Copies, dr)
			case dr.Preparable():
				c.Others = append(c.Others, dr)
			}
		}
	}
	d.OffCopy = c
	s.render(w, r, "offcopy", status, d)
}

// copyOverdue: copies have been made, and the last complete one is older than offcopy.RemindDays.
func copyOverdue(st *offcopy.Status, now time.Time) bool {
	return st != nil && !st.LastOK.IsZero() && now.Sub(st.LastOK) > offcopy.RemindDays*24*time.Hour
}

func (s *Server) prepareCopyDrive(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	device, suffix := r.PostFormValue("device"), strings.TrimSpace(r.PostFormValue("key_suffix"))
	switch {
	case s.PrepareCopy == nil:
		http.NotFound(w, r)
		return
	case device == "":
		s.renderCopy(w, r, http.StatusBadRequest, "Choose a drive.", "")
		return
	case r.PostFormValue("erase") != "yes":
		s.renderCopy(w, r, http.StatusBadRequest, "Confirm that everything on the drive may be erased.", "")
		return
	}
	if _, err := s.PrepareCopy(r.Context(), device, suffix); err != nil {
		s.Log.Error("preparing a copy drive", "device", device, "err", err)
		s.renderCopy(w, r, http.StatusBadRequest, "The drive wasn't prepared: "+helperMessage(err)+".", "")
		return
	}
	s.Log.Info("copy drive prepared", "device", device)
	http.Redirect(w, r, "/backups/copy?prepared=1", http.StatusSeeOther)
}

func (s *Server) startCopy(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if s.Copy == nil {
		http.NotFound(w, r)
		return
	}
	drive := r.PostFormValue("drive")
	if !storage.ValidUUID(drive) {
		s.renderCopy(w, r, http.StatusBadRequest, "Choose a copy drive.", "")
		return
	}
	err := s.Copy.Start(r.Context(), drive)
	switch {
	case errors.Is(err, offcopy.ErrBusy), errors.Is(err, offcopy.ErrNothing), errors.Is(err, offcopy.ErrNotTarget):
		s.renderCopy(w, r, http.StatusConflict, strings.ToUpper(err.Error()[:1])+err.Error()[1:]+".", "")
	case err != nil:
		s.Log.Error("starting a copy", "err", err)
		s.renderCopy(w, r, http.StatusInternalServerError, "Couldn't start the copy. Try again.", "")
	default:
		s.Log.Info("offline copy started", "drive", drive)
		http.Redirect(w, r, "/backups/copy?started=1", http.StatusSeeOther)
	}
}
