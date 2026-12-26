package web

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/usage"
)

// A target's page on the hub (task 0043): which sets go there, its upload limit, and each set's last backup there.

type hubTarget struct {
	ID, Name string
	URL      string // empty for this unit
	Relay    bool
	Up       bool // a relayed target's tunnel is connected
	Self     bool
	Sets     []targetSet
	// UploadMbit is the upload limit in Mbit/s, as the owner typed it; empty is none.
	UploadMbit string
	// Space is the target's space as it last said (this unit's own for Self); Watched has the asking.
	Space   *usage.Estimate
	Watched *target.Watched
}

type targetSet struct {
	ID, Name, Path string
	Takes          bool
	Latest         *backup.Result
	LastOK         time.Time
}

// targetDest finds a hub's target by ID: a destination, or this unit's own copy.
func targetDest(doc *config.Document, id string) (config.Destination, bool) {
	if id == config.SelfSourceID && doc.HasSelfSource() {
		return config.Destination{ID: id, Name: "This unit", DestSettings: doc.Backups.Self}, true
	}
	for _, d := range doc.Backups.Destinations {
		if d.ID == id {
			return d, true
		}
	}
	return config.Destination{}, false
}

func (s *Server) hubTargetPage(w http.ResponseWriter, r *http.Request) {
	doc := s.Config.Get()
	dest, ok := targetDest(doc, r.PathValue("id"))
	if !doc.Capabilities.SyncHub || s.Backups == nil || !ok {
		http.NotFound(w, r)
		return
	}
	d := pageData{Title: dest.Name, Nav: "backups", Doc: doc}
	if r.URL.Query().Get("saved") != "" {
		d.Notice = "Saved: it applies from the next run."
	}
	t, err := s.hubTarget(r, doc, dest)
	if err != nil {
		d.Error = err.Error()
	}
	d.HubTarget = t
	s.render(w, r, "hubtarget", http.StatusOK, d)
}

func (s *Server) hubTarget(r *http.Request, doc *config.Document, dest config.Destination) (*hubTarget, error) {
	t := &hubTarget{ID: dest.ID, Name: dest.Name, URL: dest.URL, Relay: dest.Relay != "", Self: dest.ID == config.SelfSourceID}
	if t.Relay && s.Tunnel != nil {
		t.Up = s.Tunnel.Connected(dest.Relay)
	}
	if dest.UploadKiB > 0 {
		t.UploadMbit = strconv.FormatFloat(math.Round(float64(dest.UploadKiB)*1024*8/1e5)/10, 'f', -1, 64)
	}
	if t.Self && s.Usage != nil {
		t.Space = s.Usage()
	} else if s.TargetSpace != nil {
		if w, ok := s.TargetSpace(dest.ID); ok {
			t.Watched = &w
			if w.Status != nil {
				t.Space = w.Status.Space
			}
		}
	}
	job, err := s.Backups.Job(r.Context())
	if err != nil || job == nil {
		return t, fmt.Errorf("couldn't list the sets: %v", err)
	}
	latest, lastOK := map[string]*backup.Result{}, map[string]time.Time{}
	if s.History != nil {
		hist, _ := s.History(2000)
		for i := range hist {
			h := &hist[i]
			if h.Destination != dest.ID {
				continue
			}
			if l := latest[h.Set]; l == nil || h.Start.After(l.Start) {
				latest[h.Set] = h
			}
			if h.OK() && h.End.After(lastOK[h.Set]) {
				lastOK[h.Set] = h.End
			}
		}
	}
	for _, set := range job.Sets {
		t.Sets = append(t.Sets, targetSet{ID: set.ID, Name: set.Name, Path: set.Path, Takes: dest.Takes(set.ID), Latest: latest[set.ID], LastOK: lastOK[set.ID]})
	}
	return t, nil
}

// mbitToKiB turns an upload limit the owner typed, in Mbit/s, into restic's KiB/s; empty or 0 is no limit.
func mbitToKiB(v string) (int, error) {
	v = strings.TrimSpace(strings.ReplaceAll(v, ",", "."))
	if v == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, ownerError{"The upload limit is a number of Mbit/s, like 10 or 2.5, or empty for none."}
	}
	kib := int(math.Round(f * 1e6 / 8 / 1024))
	if f > 0 && kib < 1 {
		kib = 1
	}
	if kib > config.MaxUploadKiB {
		return 0, ownerError{"That upload limit is more than any connection: leave it empty for none."}
	}
	return kib, nil
}

func (s *Server) saveHubTarget(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	kib, err := mbitToKiB(r.PostFormValue("upload"))
	shown, checked := r.PostForm["shown"], r.PostForm["set"]
	_, uerr := s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
		if err != nil {
			return err
		}
		if !d.Capabilities.SyncHub {
			return ownerError{"This unit isn't a sync hub."}
		}
		var settings *config.DestSettings
		if id == config.SelfSourceID && d.HasSelfSource() {
			settings = &d.Backups.Self
		}
		for i := range d.Backups.Destinations {
			if d.Backups.Destinations[i].ID == id {
				settings = &d.Backups.Destinations[i].DestSettings
			}
		}
		if settings == nil {
			return ownerError{"That target isn't there any more."}
		}
		// The sets on the page are as the owner left them. A set they didn't see (added since) keeps going to every
		// target, and one skipped that wasn't on the page stays skipped.
		var skip []string
		for _, x := range settings.Skip {
			if !slices.Contains(shown, x) {
				skip = append(skip, x)
			}
		}
		for _, x := range shown {
			if !slices.Contains(checked, x) && !slices.Contains(skip, x) {
				skip = append(skip, x)
			}
		}
		settings.Skip = skip
		if id != config.SelfSourceID {
			settings.UploadKiB = kib
		}
		return nil
	})
	var owner ownerError
	switch {
	case uerr == nil:
		s.Log.Info("backup target settings saved", "target", id)
		http.Redirect(w, r, "/backups/targets/"+id+"?saved=1", http.StatusSeeOther)
	case !errors.As(uerr, &owner):
		s.Log.Error("saving a target's settings", "err", uerr)
		owner.msg = "Couldn't save: " + uerr.Error()
		fallthrough
	default:
		doc := s.Config.Get()
		dest, ok := targetDest(doc, id)
		if !ok {
			s.renderBackupsError(w, r, http.StatusBadRequest, owner.msg)
			return
		}
		d := pageData{Title: dest.Name, Nav: "backups", Doc: doc, Error: owner.msg}
		d.HubTarget, _ = s.hubTarget(r, doc, dest)
		s.render(w, r, "hubtarget", http.StatusBadRequest, d)
	}
}
