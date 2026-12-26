package web

import (
	"errors"
	"io"
	"net/http"

	"github.com/wymp/squirrel/internal/syncthing"
)

// syncthingImportPage offers to make an existing Syncthing's identity, devices and folders this unit's (task 0049).
func (s *Server) syncthingImportPage(w http.ResponseWriter, r *http.Request) {
	s.renderSyncthingImport(w, r, http.StatusOK, "", nil)
}

func (s *Server) renderSyncthingImport(w http.ResponseWriter, r *http.Request, status int, errMsg string, res *syncthing.ImportResult) {
	d := pageData{Title: "Syncthing", Nav: "settings", Doc: s.Config.Get(), Error: errMsg, Imported: res}
	if res != nil {
		d.Notice = "Imported: this unit is now that Syncthing. Its devices connect to it as before."
	}
	s.render(w, r, "stimport", status, d)
}

// importSyncthing takes the old Syncthing's cert.pem, key.pem and config.xml.
func (s *Server) importSyncthing(w http.ResponseWriter, r *http.Request) {
	if s.SyncthingImport == nil || !s.Config.Get().Capabilities.SyncHub {
		s.renderSyncthingImport(w, r, http.StatusNotFound, "This unit isn't a sync hub.", nil)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		s.renderSyncthingImport(w, r, http.StatusBadRequest, "Those files are too big for a Syncthing's configuration.", nil)
		return
	}
	if r.PostFormValue("confirm") != "yes" {
		s.renderSyncthingImport(w, r, http.StatusBadRequest, "Confirm that this unit's Syncthing identity, devices and folders may be replaced.", nil)
		return
	}
	files := map[string]string{}
	for _, name := range []string{"cert", "key", "config"} {
		f, _, err := r.FormFile(name)
		if err != nil {
			s.renderSyncthingImport(w, r, http.StatusBadRequest, "Choose all three files: cert.pem, key.pem and config.xml.", nil)
			return
		}
		data, err := io.ReadAll(io.LimitReader(f, 200<<10))
		f.Close()
		if err != nil {
			s.renderSyncthingImport(w, r, http.StatusBadRequest, "Couldn't read the files.", nil)
			return
		}
		files[name] = string(data)
	}
	res, err := s.SyncthingImport(r.Context(), files["cert"], files["key"], files["config"])
	if err != nil {
		s.Log.Error("importing a Syncthing", "err", err)
		msg := helperMessage(err)
		if errors.Is(err, syncthing.ErrNotSameDevice) {
			msg = "that configuration doesn't list the certificate's device; are all three files from the same Syncthing?"
		}
		s.renderSyncthingImport(w, r, http.StatusBadRequest, "Nothing was imported: "+msg+".", nil)
		return
	}
	s.Log.Info("imported a Syncthing", "device", res.DeviceID, "devices", res.Devices, "folders", len(res.Folders))
	s.renderSyncthingImport(w, r, http.StatusOK, "", res)
}
