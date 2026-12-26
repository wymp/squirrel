package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/card"
	"github.com/wymp/squirrel/internal/syncthing"
)

// Pairing devices with the hub (task 0030), for people who've never used Syncthing: the hub's device ID with a QR
// code for Syncthing's apps, devices that asked to connect (accepted with the folders to share), and folders other
// devices offered (accepted into the sync directory).

type devicesData struct {
	DeviceID string
	QR       template.HTML
	Waiting  []syncthing.PendingDevice
	Offers   []syncthing.PendingFolder
	Folders  []syncthing.Folder
	Err      string
}

func (s *Server) devicesPage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	switch {
	case r.URL.Query().Get("accepted") != "":
		notice = "The device is added. It connects in a moment, and asks on its side to accept the folders shared with it."
	case r.URL.Query().Get("folder") != "":
		notice = "The folder is added: this unit keeps a full copy from now on, and backs it up."
	case r.URL.Query().Get("dismissed") != "":
		notice = "Dismissed. It shows up here again if it asks again."
	}
	s.renderDevices(w, r, http.StatusOK, "", notice)
}

func (s *Server) renderDevices(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string) {
	d := pageData{Title: "Add a device", Nav: "syncthing", Doc: s.Config.Get(), Error: errMsg, Notice: notice}
	pd := &devicesData{}
	d.Pairing = pd
	if s.Syncthing == nil || !s.Config.Get().Capabilities.SyncHub {
		pd.Err = "This unit isn't a sync hub."
		s.render(w, r, "devices", http.StatusNotFound, d)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), overviewTimeout)
	defer cancel()
	c := s.Syncthing()
	var err error
	if pd.DeviceID, err = c.DeviceID(ctx); err != nil {
		s.Log.Warn("pairing: Syncthing", "err", err)
		pd.Err = "Syncthing isn't answering; try again in a minute."
		s.render(w, r, "devices", http.StatusBadGateway, d)
		return
	}
	if pd.QR, err = card.QRSVG(pd.DeviceID); err != nil {
		s.Log.Error("pairing: QR code", "err", err)
	}
	if pd.Waiting, pd.Offers, err = c.Pending(ctx); err != nil {
		s.Log.Warn("pairing: pending", "err", err)
	}
	if pd.Folders, err = c.Folders(ctx); err != nil {
		s.Log.Warn("pairing: folders", "err", err)
	}
	s.render(w, r, "devices", status, d)
}

// pairingForm checks a pairing form: Syncthing must be there, and the device ID well formed.
func (s *Server) pairingForm(w http.ResponseWriter, r *http.Request) (*syncthing.Client, string, bool) {
	if s.Syncthing == nil || !s.Config.Get().Capabilities.SyncHub {
		http.NotFound(w, r)
		return nil, "", false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	device := strings.TrimSpace(r.PostFormValue("device"))
	if !syncthing.ValidDeviceID(device) {
		s.renderDevices(w, r, http.StatusBadRequest, "That isn't a device ID.", "")
		return nil, "", false
	}
	return s.Syncthing(), device, true
}

func (s *Server) pairingFailed(w http.ResponseWriter, r *http.Request, what string, err error) {
	s.Log.Warn("pairing: "+what, "err", err)
	msg := "Syncthing refused it: " + err.Error()
	if errors.Is(err, syncthing.ErrNotPending) {
		msg = "It isn't waiting any more: it was accepted or dismissed meanwhile, or never asked."
	}
	s.renderDevices(w, r, http.StatusBadRequest, msg, "")
}

func (s *Server) acceptDevice(w http.ResponseWriter, r *http.Request) {
	c, device, ok := s.pairingForm(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" || len(name) > 64 || strings.ContainsAny(name, "\x00\r\n") {
		s.renderDevices(w, r, http.StatusBadRequest, "Give the device a name of up to 64 characters.", "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	known, err := c.Folders(ctx)
	if err != nil {
		s.pairingFailed(w, r, "folders", err)
		return
	}
	var share []string
	for _, id := range r.PostForm["folder"] {
		for _, f := range known {
			if f.ID == id {
				share = append(share, id)
			}
		}
	}
	if err := c.AcceptDevice(ctx, device, name, share); err != nil {
		s.pairingFailed(w, r, "accepting a device", err)
		return
	}
	s.Log.Info("device accepted", "device", device, "name", name, "folders", share)
	http.Redirect(w, r, "/devices?accepted=1", http.StatusSeeOther)
}

func (s *Server) dismissDevice(w http.ResponseWriter, r *http.Request) {
	c, device, ok := s.pairingForm(w, r)
	if !ok {
		return
	}
	if err := c.DismissDevice(r.Context(), device); err != nil {
		s.pairingFailed(w, r, "dismissing a device", err)
		return
	}
	http.Redirect(w, r, "/devices?dismissed=1", http.StatusSeeOther)
}

func (s *Server) acceptFolder(w http.ResponseWriter, r *http.Request) {
	c, device, ok := s.pairingForm(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	id := r.PostFormValue("folder")
	_, offers, err := c.Pending(ctx)
	if err != nil {
		s.pairingFailed(w, r, "pending folders", err)
		return
	}
	var offer *syncthing.PendingFolder
	for i := range offers {
		if offers[i].ID == id && offers[i].Device == device {
			offer = &offers[i]
		}
	}
	if offer == nil {
		s.pairingFailed(w, r, "accepting a folder", syncthing.ErrNotPending)
		return
	}
	known, err := c.Folders(ctx)
	if err != nil {
		s.pairingFailed(w, r, "folders", err)
		return
	}
	path := syncthing.FolderPath(syncthing.SyncDir, offer.Label, offer.ID, known)
	if err := c.AcceptFolder(ctx, offer.ID, offer.Label, device, path); err != nil {
		s.pairingFailed(w, r, "accepting a folder", err)
		return
	}
	s.Log.Info("folder accepted", "folder", offer.ID, "device", device, "path", path)
	http.Redirect(w, r, "/devices?folder=1", http.StatusSeeOther)
}

func (s *Server) dismissFolder(w http.ResponseWriter, r *http.Request) {
	c, device, ok := s.pairingForm(w, r)
	if !ok {
		return
	}
	if err := c.DismissFolder(r.Context(), r.PostFormValue("folder"), device); err != nil {
		s.pairingFailed(w, r, "dismissing a folder", err)
		return
	}
	http.Redirect(w, r, "/devices?dismissed=1", http.StatusSeeOther)
}
