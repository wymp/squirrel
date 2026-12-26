package web

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/maintain"
	"github.com/wymp/squirrel/internal/restic"
	"github.com/wymp/squirrel/internal/target"
)

// The backup target's pages (task 0039): the sources the owner has paired, adding a computer (S18), and revoking.

type sourceRow struct {
	config.Source
	Status target.SourceStatus
	Known  bool                  // the reconciler has checked it
	Maint  *maintain.SourceState // what maintenance last found; nil before its first pass
}

// connection is what a restic client needs: the repository, the account and the repository's password (S18).
type connection struct {
	PublicURL, LANURL string // repository URLs (rest:https://…/restic/<id>/); PublicURL is empty without a public name
	User              string
	RESTPassword      string
	RepoPassword      string
	CAURL             string // the unit's CA certificate, for the LAN URL
	EnvFile           string
	Timer             string
}

func (s *Server) backupsPage(w http.ResponseWriter, r *http.Request) {
	doc := s.Config.Get()
	rows, st := s.targetRows(doc)
	d := pageData{Title: "Backups", Nav: "backups", Doc: doc, Sources: rows, Maint: st, Hub: doc.Capabilities.SyncHub}
	switch {
	case r.URL.Query().Get("started") != "":
		d.Notice = "Backup started. Results show below as each set finishes."
	case r.URL.Query().Get("paired") != "":
		d.Notice = "Paired: the hub backs up here from its next run."
	case r.URL.Query().Get("maintaining") != "":
		d.Notice = "Maintenance started. It can take a while on big repositories; results show below."
	}
	s.hubData(r.Context(), &d)
	s.render(w, r, "backups", http.StatusOK, d)
}

func (s *Server) addSource(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" || len(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		s.renderBackupsError(w, r, http.StatusBadRequest, "Give the computer a name of up to 64 characters.")
		return
	}
	id := config.NewSourceID(name)
	_, err := s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
		if !d.Capabilities.BackupTarget {
			return errNotTarget
		}
		d.Target.Sources = append(d.Target.Sources, config.Source{
			ID: id, Name: name, Kind: config.SourceClient, Created: time.Now().UTC().Truncate(time.Second),
		})
		return target.EnsureSecrets(s.Secrets, id)
	})
	if err != nil {
		if err == errNotTarget {
			s.renderBackupsError(w, r, http.StatusConflict, "This unit isn't a backup target.")
			return
		}
		s.Log.Error("adding a source", "err", err)
		s.renderBackupsError(w, r, http.StatusInternalServerError, "Couldn't add it. Try again.")
		return
	}
	s.Log.Info("source added", "source", id)
	http.Redirect(w, r, "/backups/sources/"+id, http.StatusSeeOther)
}

var errNotTarget = fmt.Errorf("not a backup target")

func (s *Server) renderBackupsError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if wizardNext(r) != "" {
		s.renderSetup(w, r, status, wizardStep(r), msg, nil)
		return
	}
	doc := s.Config.Get()
	rows, st := s.targetRows(doc)
	d := pageData{Title: "Backups", Nav: "backups", Doc: doc, Sources: rows, Maint: st, Error: msg, Hub: doc.Capabilities.SyncHub}
	s.hubData(r.Context(), &d)
	s.render(w, r, "backups", status, d)
}

// sourcePage shows how to connect a computer. It shows secrets, so it's never cached.
func (s *Server) sourcePage(w http.ResponseWriter, r *http.Request) {
	doc := s.Config.Get()
	src := doc.TargetSource(r.PathValue("id"))
	if src == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	self := src.ID == config.SelfSourceID
	conn := s.connection(doc, src)
	if r.URL.Query().Get("download") == "env" && !src.Revoked && !self {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="squirrel-%s.env"`, src.ID))
		fmt.Fprint(w, conn.EnvFile)
		return
	}
	d := pageData{Title: src.Name, Nav: "backups", Doc: doc, Source: src, Conn: conn, Self: self}
	rows, _ := s.targetRows(doc)
	for i := range rows {
		if rows[i].ID == src.ID {
			d.Row = &rows[i]
		}
	}
	if d.Row != nil && d.Row.Maint != nil {
		d.SetPolicies = d.Row.Maint.Sets
	}
	// A repository with hub sets in it follows their policies; otherwise the one set here applies.
	if !self && (len(d.SetPolicies) == 0 || d.SetPolicies[0].Set == "") {
		d.SetPolicies = nil
		p := maintain.ClientPolicy(src.Retention)
		d.ClientPolicy = &p
	}
	if r.URL.Query().Get("saved") != "" {
		d.Notice = "Saved. The next maintenance applies it."
	}
	if r.URL.Query().Get("password") != "" {
		d.Notice = "It has a new password: the old settings stop working. Put the new settings on the computer."
	}
	s.render(w, r, "source", http.StatusOK, d)
}

func (s *Server) connection(doc *config.Document, src *config.Source) *connection {
	rest, _ := s.Secrets.Get(config.SourceRESTSecret(src.ID))
	repo, _ := s.Secrets.Get(config.SourceRepoSecret(src.ID))
	lan := "https://" + s.UnitID + ".local"
	c := &connection{
		LANURL: "rest:" + lan + "/restic/" + src.ID + "/", User: src.ID, RESTPassword: rest, RepoPassword: repo,
		CAURL: lan + "/squirrel-ca.crt",
	}
	if u := doc.Public.URL(); u != "" {
		c.PublicURL = "rest:" + u + "/restic/" + src.ID + "/"
	} else if rl := doc.Target.Relay; rl != nil && rl.PublicURL != "" {
		// Away from home, through the hub that relays this unit.
		c.PublicURL = "rest:" + config.RelayBase(rl.PublicURL, s.UnitID) + src.ID + "/"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# restic settings for %q, backing up to %s (squirrel).\n", src.Name, s.UnitID)
	b.WriteString("# Keep this file private: with it, anyone can read your backups.\n")
	if c.PublicURL != "" {
		fmt.Fprintf(&b, "RESTIC_REPOSITORY=%s\n", c.PublicURL)
		fmt.Fprintf(&b, "# At home without the public name, use the unit's own name and its CA certificate instead:\n")
		fmt.Fprintf(&b, "#RESTIC_REPOSITORY=%s\n#RESTIC_CACERT=$HOME/.config/squirrel/%s-ca.crt\n", c.LANURL, s.UnitID)
	} else {
		fmt.Fprintf(&b, "RESTIC_REPOSITORY=%s\n", c.LANURL)
		fmt.Fprintf(&b, "# The unit's own CA certificate, from %s\n", c.CAURL)
		fmt.Fprintf(&b, "RESTIC_CACERT=$HOME/.config/squirrel/%s-ca.crt\n", s.UnitID)
	}
	fmt.Fprintf(&b, "RESTIC_REST_USERNAME=%s\nRESTIC_REST_PASSWORD=%s\nRESTIC_PASSWORD=%s\n", c.User, rest, repo)
	c.EnvFile = b.String()
	c.Timer = fmt.Sprintf(`# ~/.config/systemd/user/squirrel-backup.service
[Unit]
Description=Back up to %[1]s
[Service]
Type=oneshot
EnvironmentFile=%%h/.config/squirrel/squirrel-%[2]s.env
# --retry-lock (restic 0.16 or later): wait while the target prunes, rather than fail.
ExecStart=/usr/bin/restic backup --retry-lock 2h --exclude-caches --one-file-system %%h

# ~/.config/systemd/user/squirrel-backup.timer
[Unit]
Description=Back up to %[1]s every day
[Timer]
OnCalendar=daily
Persistent=true
RandomizedDelaySec=1h
[Install]
WantedBy=timers.target

# Then: systemctl --user enable --now squirrel-backup.timer
`, s.UnitID, src.ID)
	return c
}

func (s *Server) revokeSource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
		src := d.Target.Source(id)
		if src == nil {
			return errNoSource
		}
		src.Revoked = true
		return nil
	})
	switch {
	case err == errNoSource:
		http.NotFound(w, r)
	case err != nil:
		s.Log.Error("revoking a source", "err", err)
		s.renderBackupsError(w, r, http.StatusInternalServerError, "Couldn't revoke it. Try again.")
	default:
		s.Log.Info("source revoked", "source", id)
		http.Redirect(w, r, "/backups", http.StatusSeeOther)
	}
}

// newSourcePassword gives a computer's account a new rest-server password (task 0047): for settings that leaked, say
// with a lost laptop. The old settings stop working at the reconciler's next pass, which the change starts; the
// repository password stays, so the backups stay readable with the kit.
func (s *Server) newSourcePassword(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, err := s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
		src := d.Target.Source(id)
		if src == nil || src.Revoked || src.Kind != config.SourceClient || !d.Capabilities.BackupTarget {
			return errNoSource
		}
		src.PasswordChanged = time.Now().UTC().Truncate(time.Second)
		return s.Secrets.Set(config.SourceRESTSecret(id), restic.NewPassword())
	})
	switch {
	case err == errNoSource:
		http.NotFound(w, r)
	case err != nil:
		s.Log.Error("a source's new password", "err", err)
		s.renderBackupsError(w, r, http.StatusInternalServerError, "Couldn't change it. Try again.")
	default:
		s.Log.Info("source password changed", "source", id)
		http.Redirect(w, r, "/backups/sources/"+id+"?password=1", http.StatusSeeOther)
	}
}

var errNoSource = fmt.Errorf("no such source")

func humanSize(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
