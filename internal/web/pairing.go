package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/pairing"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/tunnel"
)

// Pairing a hub with a target (task 0040): the hub shows a one-time code; the owner types it and the hub's address
// into the target, which makes the hub an account and repository and sends them over, sealed with the code.

// startPairing makes a new code on the hub.
func (s *Server) startPairing(w http.ResponseWriter, r *http.Request) {
	if s.Pairing == nil || !s.Config.Get().Capabilities.SyncHub {
		http.NotFound(w, r)
		return
	}
	s.Pairing.NewCode()
	s.Log.Info("pairing code made")
	http.Redirect(w, r, "/backups#pairing", http.StatusSeeOther)
}

func (s *Server) cancelPairing(w http.ResponseWriter, r *http.Request) {
	if s.Pairing != nil {
		s.Pairing.Cancel()
	}
	http.Redirect(w, r, "/backups", http.StatusSeeOther)
}

// acceptPairing is the hub's side: the target's offer becomes a destination.
func (s *Server) acceptPairing(o pairing.Offer) (pairing.Accept, error) {
	name := strings.TrimSpace(o.Name)
	if name == "" || len(name) > 64 || strings.ContainsFunc(name, unicode.IsControl) {
		name = o.Target
	}
	id := config.NewSourceID(name)
	acc := pairing.Accept{Hub: s.UnitID, Name: s.UnitID}
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
		if !d.Capabilities.SyncHub {
			return errors.New("this unit isn't a sync hub")
		}
		dest := config.Destination{ID: id, Name: name, URL: o.URL, User: o.User, Created: now}
		if o.TunnelKey != "" {
			// A target with no public address: this hub relays it, and backs up to it through its own relay.
			if s.Tunnel == nil {
				return errors.New("this hub can't relay targets")
			}
			if _, err := tunnel.ParseKey(o.TunnelKey); err != nil {
				return errors.New("the target's tunnel key isn't an SSH public key")
			}
			dest.URL, dest.Relay = "rest:"+config.RelayBase(s.localURL(), o.Target)+o.User+"/", o.Target
			var keep []config.RelayedTarget
			for _, t := range d.Backups.Relayed {
				if t.ID != o.Target {
					keep = append(keep, t)
				}
			}
			d.Backups.Relayed = append(keep, config.RelayedTarget{ID: o.Target, Name: name, Key: o.TunnelKey, Created: now})
			acc.HostKey, acc.PublicURL = tunnel.AuthorizedKey(s.Tunnel.HostKey()), d.Public.URL()
		}
		d.Backups.Destinations = append(d.Backups.Destinations, dest)
		if err := d.Validate(); err != nil {
			return errors.New("the target's repository address won't do: " + strings.TrimPrefix(err.Error(), "backups: "))
		}
		if o.RESTPassword == "" || o.RepoPassword == "" {
			return errors.New("the target sent no credentials")
		}
		if err := s.Secrets.Set(config.DestRESTSecret(id), o.RESTPassword); err != nil {
			return err
		}
		return s.Secrets.Set(config.DestRepoSecret(id), o.RepoPassword)
	})
	if err != nil {
		s.Log.Warn("pairing refused", "target", o.Target, "err", err)
		return pairing.Accept{}, err
	}
	s.Log.Info("paired with a target", "target", o.Target, "destination", id, "relayed", o.TunnelKey != "")
	return acc, nil
}

// localURL is the manager's own address, where the hub's backup service reaches relayed targets.
func (s *Server) localURL() string {
	if s.LocalURL != "" {
		return s.LocalURL
	}
	return "http://127.0.0.1:8080"
}

// pairWithHub is the target's side: make the hub a source, send it over, and keep it only if the hub took it.
func (s *Server) pairWithHub(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	doc := s.Config.Get()
	address, code := strings.TrimSpace(r.PostFormValue("address")), r.PostFormValue("code")
	switch {
	case !doc.Capabilities.BackupTarget:
		s.renderBackupsError(w, r, http.StatusConflict, "This unit isn't a backup target.")
		return
	case address == "":
		s.renderBackupsError(w, r, http.StatusBadRequest, "Enter the hub's address.")
		return
	}
	if _, err := pairing.Normalize(code); err != nil {
		s.renderBackupsError(w, r, http.StatusBadRequest, "That code isn't right: it's 16 letters and digits, like ABCD-EFGH-JKMN-PQRS.")
		return
	}
	id := config.NewSourceID("hub")
	_, err := s.Config.Update(doc.Revision, func(d *config.Document) error {
		d.Target.Sources = append(d.Target.Sources, config.Source{ID: id, Name: "Hub (pairing)", Kind: config.SourceHub, Created: time.Now().UTC().Truncate(time.Second)})
		return target.EnsureSecrets(s.Secrets, id)
	})
	if err != nil {
		s.Log.Error("pairing: adding the source", "err", err)
		s.renderBackupsError(w, r, http.StatusInternalServerError, "Couldn't start pairing. Try again.")
		return
	}
	rest, _ := s.Secrets.Get(config.SourceRESTSecret(id))
	repo, _ := s.Secrets.Get(config.SourceRepoSecret(id))
	offer := pairing.Offer{Target: s.UnitID, Name: s.UnitID, User: id, RESTPassword: rest, RepoPassword: repo}
	relayed := doc.Public.URL() == ""
	if relayed {
		// No public address: ask the hub to relay this unit through a tunnel this unit keeps open (task 0041).
		key, err := tunnel.Key(s.Secrets, config.TunnelKeySecret)
		if err != nil {
			s.Log.Error("pairing: the tunnel key", "err", err)
			s.renderBackupsError(w, r, http.StatusInternalServerError, "Couldn't start pairing. Try again.")
			return
		}
		offer.TunnelKey = tunnel.AuthorizedKey(key.PublicKey())
	} else {
		offer.URL = "rest:" + doc.Public.URL() + "/restic/" + id + "/"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	acc, err := pairing.Pair(ctx, s.PairClient, address, code, offer)
	var relay *config.TargetRelay
	if err == nil && relayed {
		tunnelURL, terr := pairing.TunnelURL(address)
		relay = &config.TargetRelay{Hub: acc.Hub, TunnelURL: tunnelURL, HostKey: acc.HostKey, PublicURL: acc.PublicURL}
		switch {
		case terr != nil:
			err = terr
		case acc.HostKey == "":
			err = errors.New("pairing: the hub didn't agree to relay this unit (is it up to date?)")
		}
	}
	if err != nil {
		s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
			var keep []config.Source
			for _, x := range d.Target.Sources {
				if x.ID != id {
					keep = append(keep, x)
				}
			}
			d.Target.Sources = keep
			return nil
		})
		s.Log.Warn("pairing failed", "hub", address, "err", err)
		s.renderBackupsError(w, r, http.StatusBadGateway, "Pairing didn't work: "+strings.TrimPrefix(err.Error(), "pairing: ")+".")
		return
	}
	name := strings.TrimSpace(acc.Name)
	if name == "" || len(name) > 64 || strings.ContainsFunc(name, unicode.IsControl) {
		name = "Hub"
	}
	if _, err := s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
		if src := d.Target.Source(id); src != nil {
			src.Name = name
		}
		if relay != nil {
			d.Target.Relay = relay // one hub relays this unit; pairing with another moves it there
		}
		return nil
	}); err != nil {
		s.Log.Error("pairing: saving", "err", err)
		s.renderBackupsError(w, r, http.StatusInternalServerError, "Paired, but couldn't save the hub's settings: "+err.Error())
		return
	}
	s.Log.Info("paired with a hub", "hub", acc.Hub, "source", id)
	if next := wizardNext(r); next != "" {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/backups?paired="+id, http.StatusSeeOther)
}
