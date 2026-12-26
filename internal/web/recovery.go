package web

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/config"
)

// The recovery kit (task 0047): what, with the unit card, gets the owner's data back without this unit. The unit
// card holds the unit key and setup code (the manager never sees the key); the kit adds every repository this hub
// backs up to, with its passwords and the restic commands, ready to print.

// KitRepo is one repository in the kit.
type KitRepo struct {
	Name         string
	URL          string // restic's repository, without credentials
	User         string
	RESTPassword string
	RepoPassword string
	Env          string // the repository with credentials, for RESTIC_REPOSITORY
	Local        bool   // reachable only on the target's own network (a relayed target)
}

func (s *Server) recoveryPage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	if r.URL.Query().Get("saved") != "" {
		notice = "Noted. If you add a backup target, the kit changes, and this page will ask again."
	}
	doc := s.Config.Get()
	d := pageData{Title: "Recovery kit", Nav: "settings", Doc: doc, Notice: notice, Now: time.Now(), KitCurrent: doc.RecoveryKit.Current(doc)}
	for _, dest := range doc.Backups.Destinations {
		rest, _ := s.Secrets.Get(config.DestRESTSecret(dest.ID))
		repo, _ := s.Secrets.Get(config.DestRepoSecret(dest.ID))
		k := KitRepo{Name: dest.Name, URL: dest.URL, User: dest.User, RESTPassword: rest, RepoPassword: repo}
		if dest.Relay != "" {
			// Through this hub's tunnel only; from elsewhere, the target answers on its own network.
			k.URL, k.Local = "rest:https://"+dest.Relay+".local/restic/"+dest.User+"/", true
		}
		k.Env = withCredentials(k.URL, dest.User, rest)
		d.Kit = append(d.Kit, k)
	}
	s.render(w, r, "recovery", http.StatusOK, d)
}

// withCredentials puts the account into a rest: repository URL.
func withCredentials(repo, user, password string) string {
	u, err := url.Parse(strings.TrimPrefix(repo, "rest:"))
	if err != nil || user == "" {
		return repo
	}
	u.User = url.UserPassword(user, password)
	return "rest:" + u.String()
}

// recoverySaved records that the owner has kept the kit as it is now.
func (s *Server) recoverySaved(w http.ResponseWriter, r *http.Request) {
	_, err := s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
		d.RecoveryKit.Saved = time.Now().UTC().Truncate(time.Second)
		d.RecoveryKit.Destinations = nil
		for _, dest := range d.Backups.Destinations {
			d.RecoveryKit.Destinations = append(d.RecoveryKit.Destinations, dest.ID)
		}
		return nil
	})
	if err != nil {
		s.Log.Error("saving the recovery kit's state", "err", err)
		http.Error(w, "Couldn't save that. Try again.", http.StatusInternalServerError)
		return
	}
	s.Log.Info("recovery kit kept")
	http.Redirect(w, r, "/settings/recovery?saved=1", http.StatusSeeOther)
}
