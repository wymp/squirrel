package web

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/metrics"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/updates"
	"github.com/wymp/squirrel/internal/usage"
)

// The overview (task 0028): the owner's view at a glance. The unit's health and space, Syncthing's devices and
// folders, each set's backups to each target, the backups kept here, and updates; then the problems and the
// reconcilers' detail.

type overviewData struct {
	Health    *metrics.Health
	Sync      *syncthing.Summary
	SyncErr   string
	Connected int // devices connected now
	Backups   []backupCell
	Targets   []overviewTarget
	NextRun   time.Time
	Sources   int       // computers and hubs backing up here
	LastHere  time.Time // the newest backup here
	Problems  int
	Fetched   time.Time
}

// backupCell is one set's backups to one target: the newest run, and when the last complete one finished.
type backupCell struct {
	Set, Dest string
	Latest    *backup.Result
	LastOK    time.Time
}

// overviewTarget is a hub's target and its space as it last said (task 0043).
type overviewTarget struct {
	ID, Name string
	Space    *usage.Estimate
}

// OK reports whether the newest run made a complete snapshot.
func (c backupCell) OK() bool { return c.Latest != nil && c.Latest.OK() }

// overviewTimeout bounds what the overview asks Syncthing and the helper, so a stuck service never stalls the page.
const overviewTimeout = 5 * time.Second

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	results, passes := s.Results()
	doc := s.Config.Get()
	d := pageData{Title: "Overview", Nav: "overview", Results: results, Passes: passes, Doc: doc}
	if s.Alerts != nil {
		d.Problems = s.Alerts.Problems()
	}
	ctx, cancel := context.WithTimeout(r.Context(), overviewTimeout)
	defer cancel()
	o := &overviewData{Fetched: timeNow()}
	d.Overview = o
	if s.Health != nil {
		h := s.Health()
		o.Health = &h
	}
	if s.Storage != nil {
		if st, err := s.Storage.Status(ctx); err == nil {
			d.Pool = st
		}
	}
	if s.Usage != nil {
		d.Usage = s.Usage()
	}
	d.UpdateStatus = s.updateStatus()
	if doc.Capabilities.SyncHub {
		s.overviewSync(ctx, o)
		s.overviewBackups(ctx, doc, o)
	}
	if doc.Capabilities.BackupTarget && s.TargetStatus != nil {
		for id, st := range s.TargetStatus() {
			if id == config.SelfSourceID {
				continue
			}
			o.Sources++
			if st.Last.After(o.LastHere) {
				o.LastHere = st.Last
			}
		}
	}
	s.render(w, r, "overview", http.StatusOK, d)
}

func (s *Server) updateStatus() *updates.Status {
	if s.UpdateStatus == nil {
		return nil
	}
	return s.UpdateStatus()
}

func (s *Server) overviewSync(ctx context.Context, o *overviewData) {
	if s.Syncthing == nil {
		return
	}
	sum, err := s.Syncthing().Summary(ctx)
	if err != nil {
		s.Log.Warn("overview: Syncthing", "err", err)
		o.SyncErr = "Syncthing isn't answering."
		return
	}
	o.Sync = sum
	for _, dev := range sum.Devices {
		if dev.Connected {
			o.Connected++
		}
	}
}

func (s *Server) overviewBackups(ctx context.Context, doc *config.Document, o *overviewData) {
	if s.Backups == nil || s.History == nil {
		return
	}
	job, err := s.Backups.Job(ctx)
	if err != nil || job == nil {
		return
	}
	hist, _ := s.History(2000)
	type pair struct{ set, dest string }
	latest, lastOK := map[pair]*backup.Result{}, map[pair]time.Time{}
	for i := range hist {
		r := &hist[i]
		p := pair{r.Set, r.Destination}
		if l := latest[p]; l == nil || r.Start.After(l.Start) {
			latest[p] = r
		}
		if r.OK() && r.End.After(lastOK[p]) {
			lastOK[p] = r.End
		}
	}
	for _, set := range job.Sets {
		for _, dest := range job.Destinations {
			if !dest.Takes(set.ID) {
				continue
			}
			p := pair{set.ID, dest.ID}
			o.Backups = append(o.Backups, backupCell{Set: set.Name, Dest: dest.Name, Latest: latest[p], LastOK: lastOK[p]})
		}
	}
	sort.SliceStable(o.Backups, func(i, j int) bool { return o.Backups[i].Set < o.Backups[j].Set })
	if len(job.Destinations) > 0 {
		o.NextRun = nextRun(doc, timeNow())
	}
	for _, d := range job.Destinations {
		if d.ID == config.SelfSourceID && s.Usage != nil {
			continue // this unit's own space is in its card
		}
		t := overviewTarget{ID: d.ID, Name: d.Name}
		if s.TargetSpace != nil {
			if w, ok := s.TargetSpace(d.ID); ok && w.Status != nil {
				t.Space = w.Status.Space
			}
		}
		o.Targets = append(o.Targets, t)
	}
}

// nextRun is when the daily backup next starts.
func nextRun(doc *config.Document, now time.Time) time.Time {
	at := doc.Backups.Time
	if at == "" {
		at = config.DefaultBackupTime
	}
	t, err := time.ParseInLocation("15:04", at, time.Local)
	if err != nil {
		return time.Time{}
	}
	now = now.Local()
	next := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
