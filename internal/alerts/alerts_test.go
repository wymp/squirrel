package alerts

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/maintain"
	"github.com/wymp/squirrel/internal/offcopy"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/rollback"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/updates"
	"github.com/wymp/squirrel/internal/usage"
)

func TestCurrent(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Capabilities.SyncHub, doc.Capabilities.BackupTarget = true, true
	doc.Target.Sources = []config.Source{
		{ID: "laptop-aaaaaa", Name: "Laptop", Kind: config.SourceClient},
		{ID: "old-bbbbbb", Name: "Old", Kind: config.SourceClient, Revoked: true},
	}
	job := &backup.Job{
		Sets:         []backup.Set{{ID: "docs", Name: "Docs"}, {ID: "pics", Name: "Pictures"}, {ID: "new", Name: "New"}, {ID: "never", Name: "Never"}},
		Destinations: []backup.JobDest{{ID: "gma", Name: "Grandma's"}, {ID: "home", Name: "Home", DestSettings: config.DestSettings{Skip: []string{"docs"}}}},
	}
	run := func(set string, ago time.Duration, ok bool, refused string) backup.Result {
		r := backup.Result{Set: set, Destination: "gma", Start: now.Add(-ago), End: now.Add(-ago + time.Minute)}
		if ok {
			r.Snapshot = "abc"
		} else if refused != "" {
			r.Refused = refused
		} else {
			r.Err = "unreachable"
		}
		return r
	}
	hist := []backup.Result{
		// Docs failed to Home, and then the owner took it off Home: no alert.
		{Set: "docs", Destination: "home", Start: now.Add(-3 * 24 * time.Hour), End: now.Add(-3 * 24 * time.Hour), Err: "unreachable"},
		run("docs", 50*time.Hour, true, ""), run("docs", 2*time.Hour, false, ""), // failed, and overdue
		run("pics", 3*time.Hour, false, "the set shrank"), run("pics", 26*time.Hour, true, ""), // refused, not overdue yet
		run("new", time.Hour, false, ""),      // failed; never complete, but only an hour old
		run("never", 40*time.Hour, false, ""), // never complete for a day and a half
	}
	s := Sources{
		Config:  func() *config.Document { return doc },
		Job:     func(context.Context) (*backup.Job, error) { return job, nil },
		History: func(int) ([]backup.Result, error) { return hist, nil },
		TargetStatus: func() map[string]target.SourceStatus {
			return map[string]target.SourceStatus{
				"laptop-aaaaaa":     {Snapshots: 4, Last: now.Add(-4 * 24 * time.Hour)},
				config.SelfSourceID: {Err: "connection refused"},
			}
		},
		Maintenance: func() (*maintain.State, error) {
			return &maintain.State{Sources: map[string]*maintain.SourceState{
				"laptop-aaaaaa": {Err: "check (1/12 of the data): pack abc is damaged", Shrunk: []string{"/home/sam"}},
				"old-bbbbbb":    {Err: "a backup was running; the next pass tries again", Waiting: true},
				"gone-cccccc":   {Err: "x"},
			}}, nil
		},
		Results: func() (map[string]reconcile.Result, int) {
			return map[string]reconcile.Result{"caddy": {Err: "validate: bad"}, "alerts": {Err: "ignored"}, "syncthing": {}}, 1
		},
		Updates: func() *updates.Status {
			return &updates.Status{LastCheck: now.Add(-9 * 24 * time.Hour), LastRun: now.Add(-time.Hour), Errors: []string{"Installing the upgrades failed!"},
				RolledBack: &rollback.Event{From: "0.4.0", To: "0.3.0", At: now.Add(-time.Hour), Reason: "failing: caddy"}}
		},
		Storage: func(context.Context) (*storage.Status, error) {
			return &storage.Status{Prepared: true, Problem: "a drive is missing: Expansion HDD (NAAB1)"}, nil
		},
		Usage: func() *usage.Estimate {
			return &usage.Estimate{Time: now, Size: 1000 << 30, Free: 200 << 30, HasRate: true, Rate: 10 << 30, Full: now.Add(20 * 24 * time.Hour)}
		},
		Now: func() time.Time { return now },
	}
	var keys []string
	byKey := map[string]string{}
	for _, a := range s.Current(context.Background()) {
		keys = append(keys, a.Key)
		byKey[a.Key] = a.Title + ": " + a.Message
	}
	sort.Strings(keys)
	want := []string{
		"backup:docs:gma", "backup:never:gma", "backup:new:gma", "backup:pics:gma",
		"maintenance:laptop-aaaaaa", "overdue:docs:gma", "overdue:never:gma",
		"reconciler:caddy", "shrunk:laptop-aaaaaa:/home/sam", "source-error:this-unit", "stale:laptop-aaaaaa", "storage", "storage:space", "updates:failed", "updates:rolledback", "updates:stale",
	}
	if strings.Join(keys, " ") != strings.Join(want, " ") {
		t.Errorf("keys:\n got %v\nwant %v", keys, want)
	}
	for key, want := range map[string]string{
		"backup:pics:gma":     "Backup refused: Pictures to Grandma's: the set shrank. If that's expected",
		"overdue:docs:gma":    "the last complete backup was 2 days ago",
		"overdue:never:gma":   "no complete backup yet",
		"stale:laptop-aaaaaa": "Laptop's last backup here was 4 days ago",
		"storage":             "Data drive offline: A drive is missing: Expansion HDD (NAAB1). Syncthing",
		"updates:stale":       "was 9 days ago",
		"storage:space":       "The data drive will be full soon: At the rate it has grown lately (10.0 GiB a day), the data volume fills in about 20 days, around",
		"updates:failed":      "Updates failed to install: Installing the upgrades failed!",
		"updates:rolledback":  "Squirrel 0.4.0 didn't work on this unit (failing: caddy), so 0.3.0 was put back.",
	} {
		if !strings.Contains(byKey[key], want) {
			t.Errorf("%s: %q", key, byKey[key])
		}
	}
	doc.Capabilities.SyncHub, doc.Capabilities.BackupTarget = false, false
	full := &usage.Estimate{Size: 100, Free: 5}
	s.Results, s.Storage, s.Updates, s.Usage = nil, nil, nil, func() *usage.Estimate { return full }
	if got := s.Current(context.Background()); len(got) != 1 || got[0].Key != "storage:space" || !strings.Contains(got[0].Title, "nearly full") || !strings.Contains(got[0].Message, "95% of the data volume") {
		t.Errorf("nearly full: %+v", got)
	}
	s.Results, s.Storage, s.Updates, s.Usage = nil, nil, nil, nil
	if got := s.Current(context.Background()); len(got) != 0 {
		t.Errorf("neither capability: %+v", got)
	}
}

func TestRecoveryKitAlert(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Capabilities.SyncHub = true
	s := Sources{Config: func() *config.Document { return doc }}
	has := func() bool {
		for _, a := range s.Current(context.Background()) {
			if a.Key == "recovery-kit" {
				return true
			}
		}
		return false
	}
	if has() {
		t.Error("a hub without targets needs no kit")
	}
	doc.Backups.Destinations = []config.Destination{{ID: "gma"}}
	if !has() {
		t.Error("no alert for a kit never kept")
	}
	doc.RecoveryKit = config.RecoveryKit{Saved: time.Now(), Destinations: []string{"gma"}}
	if has() {
		t.Error("alert for a kept kit")
	}
	doc.Backups.Destinations = append(doc.Backups.Destinations, config.Destination{ID: "bro"})
	if !has() {
		t.Error("no alert once a target was added after keeping it")
	}
}

func TestTargetSpaceAlert(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Capabilities.SyncHub = true
	doc.Backups.Destinations = []config.Destination{{ID: "gma", Name: "Grandma's"}, {ID: "bro", Name: "Brother's"}, {ID: "new", Name: "New"}, {ID: "old", Name: "Old"}}
	doc.RecoveryKit = config.RecoveryKit{Saved: time.Now(), Destinations: []string{"gma", "bro", "new", "old"}}
	now := time.Now()
	space := map[string]target.Watched{
		"gma": {Status: &target.Status{Space: &usage.Estimate{Size: 100, Free: 5}}},
		"bro": {Status: &target.Status{Space: &usage.Estimate{Time: now, Size: 100, Free: 50, HasRate: true, Rate: 2 << 30, Full: now.Add(10*24*time.Hour + time.Hour)}}},
		"new": {NoStats: true},
		"old": {Status: &target.Status{Space: &usage.Estimate{Size: 100, Free: 50}}},
	}
	s := Sources{Config: func() *config.Document { return doc }, TargetSpace: func(id string) (target.Watched, bool) { w, ok := space[id]; return w, ok }}
	got := map[string]string{}
	for _, a := range s.Current(context.Background()) {
		got[a.Key] = a.Title + ": " + a.Message
	}
	if len(got) != 2 || !strings.Contains(got["target-space:gma"], "nearly full: Grandma's: 95% of its data volume") ||
		!strings.Contains(got["target-space:bro"], "full soon: Brother's: at the rate it has grown lately (2.0 GiB a day), it fills in about 10 days") {
		t.Errorf("%v", got)
	}
}

func TestCertificateAlert(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	now := time.Now()
	var cert *caddy.CertState
	s := Sources{Config: func() *config.Document { return doc }, Certificate: func() *caddy.CertState { return cert }}
	alert := func() string {
		for _, a := range s.Current(context.Background()) {
			if a.Key == "https:certificate" {
				return a.Title + ": " + a.Message
			}
		}
		return ""
	}
	day := 24 * time.Hour
	for _, c := range []struct {
		cert *caddy.CertState
		want string
	}{
		{nil, ""},
		{&caddy.CertState{Name: "hub.example.org", NotBefore: now.Add(-60 * day), NotAfter: now.Add(30 * day)}, ""},
		{&caddy.CertState{Name: "hub.example.org", NotBefore: now.Add(-80 * day), NotAfter: now.Add(10 * day)}, "isn't renewing: The certificate for hub.example.org runs out on"},
		{&caddy.CertState{Name: "hub.example.org", Err: "no certificate for hub.example.org yet", FailingSince: now.Add(-2 * time.Hour)}, ""},
		{&caddy.CertState{Name: "hub.example.org", Err: "no certificate for hub.example.org yet", FailingSince: now.Add(-50 * time.Hour)}, "No HTTPS certificate: The unit hasn't had a certificate for hub.example.org for 2 days"},
	} {
		cert = c.cert
		if got := alert(); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c.cert, got)
		}
	}
}

func TestCopyAlert(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Capabilities.BackupTarget = true
	var st *offcopy.Status
	s := Sources{Config: func() *config.Document { return doc }, Copy: func() (*offcopy.Status, error) { return st, nil }}
	alert := func() string {
		for _, a := range s.Current(context.Background()) {
			if a.Key == "copy" {
				return a.Title + ": " + a.Message
			}
		}
		return ""
	}
	now := time.Now()
	for _, c := range []struct {
		st   *offcopy.Status
		want string
	}{
		{nil, ""},
		{&offcopy.Status{State: offcopy.Done, LastOK: now.Add(-10 * 24 * time.Hour)}, ""},
		{&offcopy.Status{State: offcopy.Running, LastOK: now.Add(-40 * 24 * time.Hour)}, "Time for an offline copy: The last offline copy was 40 days ago"},
		{&offcopy.Status{State: offcopy.Failed, Err: "1 of 2 repositories weren't copied"}, "didn't finish: 1 of 2 repositories weren't copied."},
	} {
		st = c.st
		if got := alert(); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c.st, got)
		}
	}
	doc.Capabilities.BackupTarget = false
	if alert() != "" {
		t.Error("an alert on a unit that isn't a target")
	}
}

func TestPasswordResetAlert(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	now := time.Now()
	var at time.Time
	s := Sources{Config: func() *config.Document { return doc }, PasswordReset: func() time.Time { return at }}
	has := func() bool {
		for _, a := range s.Current(context.Background()) {
			if a.Key == "password-reset" {
				return strings.Contains(a.Message, "someone put a new password on the unit's SD card")
			}
		}
		return false
	}
	for _, c := range []struct {
		at   time.Time
		want bool
	}{{time.Time{}, false}, {now.Add(-time.Hour), true}, {now.Add(-8 * 24 * time.Hour), false}} {
		at = c.at
		if has() != c.want {
			t.Errorf("reset at %v: alert %v", c.at, !c.want)
		}
	}
}
