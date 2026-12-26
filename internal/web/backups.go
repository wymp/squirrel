package web

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/target"
)

// The backup target's pages (task 0039): the sources the owner has paired, adding a computer (S18), and revoking.

type sourceRow struct {
	config.Source
	Status target.SourceStatus
	Known  bool // the reconciler has checked it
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
	status := map[string]target.SourceStatus{}
	if s.TargetStatus != nil {
		status = s.TargetStatus()
	}
	var rows []sourceRow
	for _, src := range doc.Target.Sources {
		st, ok := status[src.ID]
		rows = append(rows, sourceRow{Source: src, Status: st, Known: ok})
	}
	sort.SliceStable(rows, func(i, j int) bool { return !rows[i].Revoked && rows[j].Revoked })
	d := pageData{Title: "Backups", Nav: "backups", Doc: doc, Sources: rows, Hub: doc.Capabilities.SyncHub}
	if r.URL.Query().Get("started") != "" {
		d.Notice = "Backup started. Results show below as each set finishes."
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
	doc := s.Config.Get()
	var rows []sourceRow
	for _, src := range doc.Target.Sources {
		rows = append(rows, sourceRow{Source: src})
	}
	d := pageData{Title: "Backups", Nav: "backups", Doc: doc, Sources: rows, Error: msg, Hub: doc.Capabilities.SyncHub}
	s.hubData(r.Context(), &d)
	s.render(w, r, "backups", status, d)
}

// sourcePage shows how to connect a computer. It shows secrets, so it's never cached.
func (s *Server) sourcePage(w http.ResponseWriter, r *http.Request) {
	doc := s.Config.Get()
	src := doc.Target.Source(r.PathValue("id"))
	if src == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	conn := s.connection(doc, src)
	if r.URL.Query().Get("download") == "env" && !src.Revoked {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="squirrel-%s.env"`, src.ID))
		fmt.Fprint(w, conn.EnvFile)
		return
	}
	s.render(w, r, "source", http.StatusOK, pageData{Title: src.Name, Nav: "backups", Doc: doc, Source: src, Conn: conn})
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
ExecStart=/usr/bin/restic backup --exclude-caches --one-file-system %%h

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
