package web

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/maintain"
	"github.com/wymp/squirrel/internal/target"
)

// A backup target's maintenance on the Backups page (task 0042): sizes, retention, checks, and a client's policy.

// MaintenanceControl is the maintenance reconciler, as the dashboard uses it.
type MaintenanceControl interface {
	Start(ctx context.Context, force bool) error
	State() (*maintain.State, error)
}

// targetRows lists the target's sources with what the target reconciler and maintenance last found.
func (s *Server) targetRows(doc *config.Document) ([]sourceRow, *maintain.State) {
	status := map[string]target.SourceStatus{}
	if s.TargetStatus != nil {
		status = s.TargetStatus()
	}
	var st *maintain.State
	if s.Maintenance != nil {
		st, _ = s.Maintenance.State()
	}
	var rows []sourceRow
	for _, src := range doc.Target.Sources {
		row := sourceRow{Source: src}
		row.Status, row.Known = status[src.ID]
		if st != nil {
			row.Maint = st.Sources[src.ID]
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool { return !rows[i].Revoked && rows[j].Revoked })
	return rows, st
}

func (s *Server) maintenanceNow(w http.ResponseWriter, r *http.Request) {
	if s.Maintenance == nil || !s.Config.Get().Capabilities.BackupTarget {
		http.NotFound(w, r)
		return
	}
	if err := s.Maintenance.Start(r.Context(), true); err != nil {
		s.Log.Error("starting maintenance", "err", err)
		s.renderBackupsError(w, r, http.StatusInternalServerError, "Couldn't start maintenance. Try again.")
		return
	}
	s.Log.Info("maintenance started from the dashboard")
	http.Redirect(w, r, "/backups?maintaining=1", http.StatusSeeOther)
}

func (s *Server) maintenanceTime(w http.ResponseWriter, r *http.Request) {
	t := strings.TrimSpace(r.PostFormValue("time"))
	s.updateBackups(w, r, "maintenance time changed", func(d *config.Document) error {
		d.Target.MaintenanceTime = t
		if t == config.DefaultMaintenanceTime {
			d.Target.MaintenanceTime = ""
		}
		return nil
	})
}

// sourceRetention sets the retention for a source's snapshots that aren't a hub set's (a hub's sets carry their own).
func (s *Server) sourceRetention(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	preset := r.PostFormValue("retention")
	if preset != config.RetentionInbox {
		preset = config.RetentionDefault
	}
	_, err := s.Config.Update(s.Config.Get().Revision, func(d *config.Document) error {
		src := d.Target.Source(id)
		if src == nil {
			return errNoSource
		}
		src.Retention = config.Retention{Preset: preset}
		if preset == config.RetentionDefault {
			src.Retention = config.Retention{}
		}
		return nil
	})
	switch {
	case err == errNoSource:
		http.NotFound(w, r)
	case err != nil:
		s.Log.Error("setting a source's retention", "err", err)
		http.Error(w, "Couldn't save. Try again.", http.StatusInternalServerError)
	default:
		s.Log.Info("source retention changed", "source", id, "preset", preset)
		http.Redirect(w, r, "/backups/sources/"+id+"?saved=1", http.StatusSeeOther)
	}
}
