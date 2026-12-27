// Package alerts works out the unit's current problems from what it already records (task 0045) and hands them to
// the notification tracker: backups that failed, were refused or are overdue; sources that stopped backing up to this
// target; maintenance problems and shrunk backups; and reconcilers that keep failing (a certificate, Syncthing).
package alerts

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/maintain"
	"github.com/wymp/squirrel/internal/notify"
	"github.com/wymp/squirrel/internal/offcopy"
	"github.com/wymp/squirrel/internal/pwreset"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/updates"
	"github.com/wymp/squirrel/internal/usage"
)

// Thresholds.
const (
	// Overdue: no complete backup of a set to a target for this long (a daily schedule, with a day's slack).
	Overdue = 36 * time.Hour
	// Stale: a source with backups here hasn't sent one for this long.
	Stale = 3 * 24 * time.Hour
	// Grace for conditions that come and go: a reconciler failing, the target failing to reach a repository.
	Grace = time.Hour
	// CertFailing is how long the public name can go without a certificate before it's a problem: getting the first
	// one takes seconds, and DNS changes an hour or two.
	CertFailing = 24 * time.Hour
	// FullPercent and FullDays: the data volume is nearly full, or fills within this many days.
	FullPercent = 90
	FullDays    = 30
	// UpdatesStale: no successful check for updates for this long.
	UpdatesStale = 7 * 24 * time.Hour
)

// Sources is where the problems come from; any may be nil on a unit without that part.
type Sources struct {
	Config       func() *config.Document
	Job          func(ctx context.Context) (*backup.Job, error)
	History      func(n int) ([]backup.Result, error)
	TargetStatus func() map[string]target.SourceStatus
	Maintenance  func() (*maintain.State, error)
	Results      func() (map[string]reconcile.Result, int)
	Storage      func(ctx context.Context) (*storage.Status, error)
	Updates      func() *updates.Status
	Usage        func() *usage.Estimate
	// TargetSpace is what each of a hub's targets last said about its space.
	TargetSpace func(id string) (target.Watched, bool)
	// Certificate is the public HTTPS certificate as last checked; nil without a public name.
	Certificate func() *caddy.CertState
	// Copy is the latest offline copy's status (task 0038).
	Copy func() (*offcopy.Status, error)
	// CardOnBoot reports whether the unit card (with the unit key) is still on the boot partition (task 0047).
	CardOnBoot func(ctx context.Context) (bool, error)
	// PasswordReset is when the admin password was last reset from the SD card (task 0018); zero if never.
	PasswordReset func() time.Time
	Now           func() time.Time
}

// Current returns the problems as they stand.
func (s Sources) Current(ctx context.Context) []notify.Alert {
	doc := s.Config()
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	var out []notify.Alert
	add := func(a notify.Alert) { out = append(out, a) }

	// A hub's backups: each set to each target, by its newest run.
	if doc.Capabilities.SyncHub && s.Job != nil && s.History != nil {
		if job, err := s.Job(ctx); err == nil && job != nil && len(job.Destinations) > 0 {
			hist, _ := s.History(2000)
			type pair struct{ set, dest string }
			latest, lastOK, first, any := map[pair]backup.Result{}, map[pair]time.Time{}, map[pair]time.Time{}, map[pair]bool{}
			for _, r := range hist {
				p := pair{r.Set, r.Destination}
				any[p] = true
				if first[p].IsZero() || r.Start.Before(first[p]) {
					first[p] = r.Start
				}
				if r.Start.After(latest[p].Start) || latest[p].Start.IsZero() {
					latest[p] = r
				}
				if r.OK() && r.End.After(lastOK[p]) {
					lastOK[p] = r.End
				}
			}
			for _, set := range job.Sets {
				for _, d := range job.Destinations {
					p := pair{set.ID, d.ID}
					if !any[p] || !d.Takes(set.ID) {
						continue // never run yet, or not sent there
					}
					where := fmt.Sprintf("%s to %s", set.Name, d.Name)
					if r := latest[p]; !r.OK() {
						title, why := "Backup failed", r.Err
						switch {
						case r.Refused != "":
							title, why = "Backup refused", r.Refused+". If that's expected, use “I've checked: back up anyway” on the Backups page."
						case r.Incomplete:
							title, why = "Backup incomplete", "some files couldn't be read"
						}
						add(notify.Alert{Key: "backup:" + set.ID + ":" + d.ID, Title: title, Message: where + ": " + why})
					}
					since := lastOK[p]
					if since.IsZero() {
						since = first[p] // never complete: overdue a day and a half after the first try
					}
					if last := lastOK[p]; now.Sub(since) > Overdue {
						msg := where + ": no complete backup yet."
						if !last.IsZero() {
							msg = fmt.Sprintf("%s: the last complete backup was %s ago.", where, ago(now.Sub(last)))
						}
						add(notify.Alert{Key: "overdue:" + set.ID + ":" + d.ID, Title: "Backups overdue", Message: msg})
					}
				}
			}
		}
	}

	// A target's sources.
	if doc.Capabilities.BackupTarget {
		names := map[string]string{}
		for _, src := range doc.KeptSources() {
			names[src.ID] = src.Name
		}
		if s.TargetStatus != nil {
			status := s.TargetStatus()
			for _, src := range doc.ServedSources() {
				st, ok := status[src.ID]
				switch {
				case !ok:
				case st.Err != "":
					add(notify.Alert{Key: "source-error:" + src.ID, Title: "A repository can't be reached", Message: src.Name + ": " + st.Err, Grace: Grace})
				case st.Snapshots > 0 && now.Sub(st.Last) > Stale:
					add(notify.Alert{Key: "stale:" + src.ID, Title: "A source stopped backing up",
						Message: fmt.Sprintf("%s's last backup here was %s ago.", src.Name, ago(now.Sub(st.Last)))})
				}
			}
		}
		if s.Maintenance != nil {
			if st, err := s.Maintenance(); err == nil && st != nil {
				ids := make([]string, 0, len(st.Sources))
				for id := range st.Sources {
					ids = append(ids, id)
				}
				sort.Strings(ids)
				for _, id := range ids {
					ss, name := st.Sources[id], names[id]
					if name == "" {
						continue // no longer a source here
					}
					if ss.Err != "" && !ss.Waiting && ss.Err != "no repository yet" {
						add(notify.Alert{Key: "maintenance:" + id, Title: "Maintenance found a problem", Message: name + ": " + ss.Err})
					}
					for _, set := range ss.Shrunk {
						add(notify.Alert{Key: "shrunk:" + id + ":" + set, Title: "A backup shrank",
							Message: fmt.Sprintf("%s: the newest backup of %s is far smaller than the one before. If files weren't deleted on purpose, check it.", name, set)})
					}
				}
			}
		}
	}

	// The data pool: a drive missing, or the volume not mounted (S07, task 0022). A minute's grace covers a restart.
	if s.Storage != nil {
		if st, err := s.Storage(ctx); err == nil && st.Prepared && st.Problem != "" {
			if st.Mounted {
				add(notify.Alert{Key: "storage", Title: "A data drive is missing", Message: capitalize(st.Problem) +
					". Put it back or replace it soon: one more failure loses the data.", Grace: time.Minute})
			} else {
				add(notify.Alert{Key: "storage", Title: "Data drive offline", Message: capitalize(st.Problem) +
					". Syncthing, backups and the backup target are stopped until it's back.", Grace: time.Minute})
			}
		}
	}

	// Space (task 0024): nearly full, or filling within a month at the recent rate.
	if s.Usage != nil {
		if e := s.Usage(); e != nil {
			switch {
			case e.Percent() >= FullPercent:
				add(notify.Alert{Key: "storage:space", Title: "The data drive is nearly full", Message: fmt.Sprintf(
					"%.0f%% of the data volume is used; %s is left. Add a drive for space, or delete what isn't needed.",
					e.Percent(), usage.Human(e.Free)), Grace: Grace})
			case !e.Full.IsZero() && e.DaysLeft() < FullDays:
				add(notify.Alert{Key: "storage:space", Title: "The data drive will be full soon", Message: fmt.Sprintf(
					"At the rate it has grown lately (%s a day), the data volume fills in about %s, around %s. Add a drive for space soon.",
					usage.Human(int64(e.Rate)), usage.Days(e.DaysLeft()), e.Full.Local().Format("2 January")), Grace: Grace})
			}
		}
	}

	// A hub's targets filling up (task 0043), by what each last said.
	if doc.Capabilities.SyncHub && s.TargetSpace != nil {
		for _, d := range doc.Backups.Destinations {
			w, ok := s.TargetSpace(d.ID)
			if !ok || w.Status == nil || w.Status.Space == nil {
				continue
			}
			e := w.Status.Space
			switch {
			case e.Percent() >= FullPercent:
				add(notify.Alert{Key: "target-space:" + d.ID, Title: "A backup target is nearly full", Message: fmt.Sprintf(
					"%s: %.0f%% of its data volume is used; %s is left. Add a drive to it, or take sets off it (Backups → %s).",
					d.Name, e.Percent(), usage.Human(e.Free), d.Name), Grace: Grace})
			case !e.Full.IsZero() && e.DaysLeft() < FullDays:
				add(notify.Alert{Key: "target-space:" + d.ID, Title: "A backup target will be full soon", Message: fmt.Sprintf(
					"%s: at the rate it has grown lately (%s a day), it fills in about %s, around %s. Add a drive to it soon.",
					d.Name, usage.Human(int64(e.Rate)), usage.Days(e.DaysLeft()), e.Full.Local().Format("2 January")), Grace: Grace})
			}
		}
	}

	// The public HTTPS certificate (task 0026): renewals failing, or never got one.
	if s.Certificate != nil {
		if c := s.Certificate(); c != nil {
			check := "Check the DuckDNS token, and for your own domain its two CNAMEs (Settings → Public address)."
			switch {
			case c.Overdue(now):
				add(notify.Alert{Key: "https:certificate", Title: "The HTTPS certificate isn't renewing", Message: fmt.Sprintf(
					"The certificate for %s runs out on %s, and renewing it keeps failing. When it runs out, browsers and devices stop trusting the unit. %s",
					c.Name, c.NotAfter.Local().Format("2 January"), check)})
			case c.Err != "" && !c.FailingSince.IsZero() && now.Sub(c.FailingSince) > CertFailing:
				add(notify.Alert{Key: "https:certificate", Title: "No HTTPS certificate", Message: fmt.Sprintf(
					"The unit hasn't had a certificate for %s for %s (%s). %s", c.Name, ago(now.Sub(c.FailingSince)), c.Err, check)})
			}
		}
	}

	// Offline copies (task 0038): once the owner makes them, a reminder when the last complete one gets old, and the
	// last one failing.
	if s.CardOnBoot != nil {
		if on, err := s.CardOnBoot(ctx); err == nil && on {
			add(notify.Alert{Key: "card-on-boot", Title: "Your unit card is still on the SD card", Message: "Anyone who " +
				"reads the SD card can read your drives with it. Once you've printed or saved the card, remove it from " +
				"the SD card (Settings → Unit key)."})
		}
	}
	if s.PasswordReset != nil {
		if at := s.PasswordReset(); !at.IsZero() && now.Sub(at) < pwreset.AlertFor {
			add(notify.Alert{Key: "password-reset", Title: "The admin password was reset from the SD card", Message: fmt.Sprintf(
				"On %s, someone put a new password on the unit's SD card and restarted it. If that wasn't you, someone "+
					"has had the SD card in their hands: change the password, and check the unit.", at.Local().Format("2 Jan 2006, 15:04"))})
		}
	}
	if doc.Capabilities.BackupTarget && s.Copy != nil {
		if st, _ := s.Copy(); st != nil {
			switch {
			case st.State == offcopy.Failed:
				add(notify.Alert{Key: "copy", Title: "The offline copy didn't finish", Message: fmt.Sprintf(
					"%s. Plug the copy drive in again and copy to it (Backups → Offline copy).", sentence(st.Err))})
			case !st.LastOK.IsZero() && now.Sub(st.LastOK) > offcopy.RemindDays*24*time.Hour:
				add(notify.Alert{Key: "copy", Title: "Time for an offline copy", Message: fmt.Sprintf(
					"The last offline copy was %s ago. Plug the copy drive in and copy to it (Backups → Offline copy).", ago(now.Sub(st.LastOK)))})
			}
		}
	}

	// Automatic updates (task 0014): not checked for a week, or the last run failed.
	if s.Updates != nil {
		if u := s.Updates(); u != nil {
			if !u.LastCheck.IsZero() && now.Sub(u.LastCheck) > UpdatesStale {
				add(notify.Alert{Key: "updates:stale", Title: "Updates aren't being checked", Message: fmt.Sprintf(
					"The last successful check for updates was %s ago. Check the unit's internet connection.", ago(now.Sub(u.LastCheck)))})
			}
			if rb := u.RolledBack; rb != nil && now.Sub(rb.At) < UpdatesStale {
				add(notify.Alert{Key: "updates:rolledback", Title: "An update was rolled back", Message: fmt.Sprintf(
					"Squirrel %s didn't work on this unit (%s), so %s was put back. A later release installs as usual.", rb.From, rb.Reason, rb.To)})
			}
			if len(u.Errors) > 0 && now.Sub(u.LastRun) < UpdatesStale {
				add(notify.Alert{Key: "updates:failed", Title: "Updates failed to install", Message: strings.Join(u.Errors, " ")})
			}
		}
	}

	// The recovery kit (task 0047): a hub whose backups can't be restored without it, until the owner has kept it.
	if doc.Capabilities.SyncHub && len(doc.Backups.Destinations) > 0 && !doc.RecoveryKit.Current(doc) {
		add(notify.Alert{Key: "recovery-kit", Title: "Keep your recovery kit", Grace: Grace, Message: "Print or save the " +
			"recovery kit (Settings → Recovery kit) and keep it with the unit card: without it, your backups can't be " +
			"restored if this unit is lost."})
	}

	// Reconcilers that keep failing.
	if s.Results != nil {
		results, _ := s.Results()
		names := make([]string, 0, len(results))
		for n := range results {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if r := results[n]; r.Err != "" && n != "alerts" {
				add(notify.Alert{Key: "reconciler:" + n, Title: titleFor(n), Message: r.Err, Grace: Grace})
			}
		}
	}
	return out
}

func titleFor(reconciler string) string {
	switch reconciler {
	case "caddy":
		return "The web front door (HTTPS) has a problem"
	case "syncthing":
		return "Syncthing has a problem"
	case "target":
		return "The backup target has a problem"
	case "backups":
		return "Backups have a problem"
	case "maintenance":
		return "Maintenance has a problem"
	}
	return strings.ToUpper(reconciler[:1]) + reconciler[1:] + " has a problem"
}

func ago(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
	return d.Round(time.Minute).String()
}

// Channels builds the configured channels.
func Channels(doc *config.Document, secrets interface{ Get(string) (string, bool) }) []notify.Channel {
	var out []notify.Channel
	n := doc.Notify
	if n.Ntfy != "" {
		tok, _ := secrets.Get(config.NtfyTokenSecret)
		out = append(out, notify.Ntfy{URL: n.Ntfy, Token: tok})
	}
	if n.Webhook != "" {
		out = append(out, notify.Webhook{URL: n.Webhook})
	}
	if e := n.Email; e.Host != "" {
		pw, _ := secrets.Get(config.EmailPasswordSecret)
		port := e.Port
		if port == 0 {
			port = 587
		}
		out = append(out, notify.Email{Host: e.Host, Port: port, User: e.User, Password: pw, From: e.From, To: e.To})
	}
	return out
}

// Reconciler sends the current problems through the tracker, each pass.
type Reconciler struct {
	Sources
	Tracker *notify.Tracker
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "alerts" }

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	known, err := r.Tracker.Update(ctx, r.Current(ctx))
	if err != nil {
		return reconcile.Outcome{}, err
	}
	channels := 0
	if r.Tracker.Channels != nil {
		channels = len(r.Tracker.Channels())
	}
	msg := fmt.Sprintf("%d problem%s", len(known), map[bool]string{true: "", false: "s"}[len(known) == 1])
	if channels == 0 {
		msg += "; no notification channel set up"
	}
	return reconcile.Outcome{Message: msg}, nil
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// sentence capitalizes s's first letter, for a message that starts a sentence.
func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
