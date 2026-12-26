package web

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/restic"
)

// A hub's own backups on the Backups page (tasks 0032-0035): targets, sets, the daily time, runs.

// historyRow is a run, with its set's and target's names for display.
type historyRow struct {
	backup.Result
	SetName, DestName string
}

// BackupControl is the backup reconciler, as the dashboard uses it.
type BackupControl interface {
	Job(ctx context.Context) (*backup.Job, error)
	Start(ctx context.Context) error
	Override(setID string)
}

func describePolicy(p restic.Policy) string {
	if p.Within != "" && p.Daily == 0 && p.Weekly == 0 && p.Monthly == 0 && p.Yearly == 0 {
		return "everything from the last " + strings.TrimSuffix(p.Within, "d") + " days"
	}
	var parts []string
	add := func(n int, what string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, what))
		}
	}
	add(p.Daily, "daily")
	add(p.Weekly, "weekly")
	add(p.Monthly, "monthly")
	if p.Yearly < 0 {
		parts = append(parts, "yearly forever")
	} else {
		add(p.Yearly, "yearly")
	}
	if p.Within != "" {
		parts = append(parts, "everything from the last "+strings.TrimSuffix(p.Within, "d")+" days")
	}
	return strings.Join(parts, ", ")
}

// hubData fills the hub's part of the Backups page.
func (s *Server) hubData(ctx context.Context, d *pageData) {
	if s.Backups == nil || !d.Hub {
		return
	}
	job, err := s.Backups.Job(ctx)
	if err != nil {
		d.JobErr = err.Error()
	}
	d.Job = job
	if s.History != nil {
		// Shown by name; a set or target removed since keeps its ID.
		names := map[string]string{}
		if job != nil {
			for _, x := range job.Sets {
				names["set:"+x.ID] = x.Name
			}
		}
		names["dest:"+config.SelfSourceID] = "This unit"
		for _, x := range d.Doc.Backups.Destinations {
			names["dest:"+x.ID] = x.Name
		}
		h, _ := s.History(30)
		for i := len(h) - 1; i >= 0; i-- { // newest first
			row := historyRow{Result: h[i], SetName: h[i].Set, DestName: h[i].Destination}
			if n, ok := names["set:"+row.Set]; ok {
				row.SetName = n
			}
			if n, ok := names["dest:"+row.Destination]; ok {
				row.DestName = n
			}
			d.History = append(d.History, row)
		}
	}
	if s.Pairing != nil {
		d.PairCode, d.PairExpires, _ = s.Pairing.Current()
		d.PairAddress = strings.TrimPrefix(d.Doc.Public.URL(), "https://")
	}
	if s.Tunnel != nil && len(d.Doc.Backups.Relayed) > 0 {
		d.RelayUp = map[string]bool{}
		for _, t := range d.Doc.Backups.Relayed {
			d.RelayUp[t.ID] = s.Tunnel.Connected(t.ID)
		}
	}
	if results, _ := s.Results(); results != nil {
		if res, ok := results["backups"]; ok {
			d.BackupsState = &res
		}
	}
}

// update applies fn to the configuration, and answers with the Backups page (an error) or a redirect to it.
func (s *Server) updateBackups(w http.ResponseWriter, r *http.Request, what string, fn func(*config.Document) error) {
	_, err := s.Config.Update(s.Config.Get().Revision, fn)
	var owner ownerError
	switch {
	case errors.As(err, &owner):
		s.renderBackupsError(w, r, http.StatusBadRequest, owner.msg)
	case err != nil:
		s.Log.Error(what, "err", err)
		s.renderBackupsError(w, r, http.StatusBadRequest, "Couldn't save: "+err.Error())
	default:
		s.Log.Info(what)
		http.Redirect(w, r, "/backups", http.StatusSeeOther)
	}
}

// ownerError is a message for the owner, shown as it is.
type ownerError struct{ msg string }

func (e ownerError) Error() string { return e.msg }

func (s *Server) backupNow(w http.ResponseWriter, r *http.Request) {
	if s.Backups == nil {
		http.NotFound(w, r)
		return
	}
	if err := s.Backups.Start(r.Context()); err != nil {
		s.Log.Error("starting a backup", "err", err)
		s.renderBackupsError(w, r, http.StatusInternalServerError, "Couldn't start the backup. Try again.")
		return
	}
	s.Log.Info("backup started from the dashboard")
	http.Redirect(w, r, "/backups?started=1", http.StatusSeeOther)
}

func (s *Server) backupOverride(w http.ResponseWriter, r *http.Request) {
	if s.Backups == nil {
		http.NotFound(w, r)
		return
	}
	set := r.PostFormValue("set")
	if set == "" || len(set) > 80 {
		http.Error(w, "which set?", http.StatusBadRequest)
		return
	}
	s.Backups.Override(set)
	s.Log.Warn("shrink guard overridden from the dashboard", "set", set)
	s.backupNow(w, r)
}

func (s *Server) backupTime(w http.ResponseWriter, r *http.Request) {
	t := strings.TrimSpace(r.PostFormValue("time"))
	s.updateBackups(w, r, "backup time changed", func(d *config.Document) error {
		d.Backups.Time = t
		if t == config.DefaultBackupTime {
			d.Backups.Time = ""
		}
		return nil
	})
}

// addDestination takes the settings file a target gives out for a computer (S18): until pairing (task 0040), that's
// how a hub is connected to a target.
func (s *Server) addDestination(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	name := strings.TrimSpace(r.PostFormValue("name"))
	env := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(r.PostFormValue("settings")))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			env[strings.TrimPrefix(k, "export ")] = strings.Trim(v, `"'`)
		}
	}
	repo, user, rest, pw := env["RESTIC_REPOSITORY"], env["RESTIC_REST_USERNAME"], env["RESTIC_REST_PASSWORD"], env["RESTIC_PASSWORD"]
	switch {
	case name == "":
		s.renderBackupsError(w, r, http.StatusBadRequest, "Give the target a name.")
		return
	case repo == "" || user == "" || rest == "" || pw == "":
		s.renderBackupsError(w, r, http.StatusBadRequest, "Paste the whole settings file from the target's “Add a computer” page.")
		return
	case strings.Contains(repo, ".local/") || env["RESTIC_CACERT"] != "":
		s.renderBackupsError(w, r, http.StatusBadRequest, "Use the target's public address: give the target one (Settings → Public address), then add this hub again there.")
		return
	}
	id := config.NewSourceID(name)
	s.updateBackups(w, r, "backup target added", func(d *config.Document) error {
		d.Backups.Destinations = append(d.Backups.Destinations, config.Destination{
			ID: id, Name: name, URL: repo, User: user, Created: time.Now().UTC().Truncate(time.Second),
		})
		if err := d.Validate(); err != nil {
			return ownerError{"That repository address won't do: " + strings.TrimPrefix(err.Error(), "backups: ")}
		}
		if err := s.Secrets.Set(config.DestRESTSecret(id), rest); err != nil {
			return err
		}
		return s.Secrets.Set(config.DestRepoSecret(id), pw)
	})
}

func (s *Server) removeDestination(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.updateBackups(w, r, "backup target removed", func(d *config.Document) error {
		var keep []config.Destination
		for _, x := range d.Backups.Destinations {
			if x.ID != id {
				keep = append(keep, x)
			}
		}
		d.Backups.Destinations = keep
		// Stop relaying a target no destination uses any more; its tunnel key is revoked at once.
		var relayed []config.RelayedTarget
		for _, t := range d.Backups.Relayed {
			for _, x := range keep {
				if x.Relay == t.ID {
					relayed = append(relayed, t)
					break
				}
			}
		}
		d.Backups.Relayed = relayed
		return nil
	})
}

func (s *Server) addPathSet(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PostFormValue("name"))
	path := filepath.Clean(strings.TrimSpace(r.PostFormValue("path")))
	preset := r.PostFormValue("retention")
	if name == "" || !filepath.IsAbs(path) {
		s.renderBackupsError(w, r, http.StatusBadRequest, "A set needs a name and a folder path, like /srv/squirrel/data/sync/Photos/Inbox.")
		return
	}
	if preset != config.RetentionInbox {
		preset = config.RetentionDefault
	}
	id := config.NewSourceID(name)
	s.updateBackups(w, r, "backup set added", func(d *config.Document) error {
		d.Backups.Sets = append(d.Backups.Sets, config.PathSet{ID: id, Name: name, Path: path, Retention: config.Retention{Preset: preset}})
		return nil
	})
}

func (s *Server) removePathSet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.updateBackups(w, r, "backup set removed", func(d *config.Document) error {
		var keep []config.PathSet
		for _, x := range d.Backups.Sets {
			if x.ID != id {
				keep = append(keep, x)
			}
		}
		d.Backups.Sets = keep
		return nil
	})
}
