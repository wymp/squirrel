package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/metrics"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/syncthing/sttest"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/updates"
	"github.com/wymp/squirrel/internal/usage"
)

func TestOverview(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	now := time.Now()
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.SyncHub, d.Capabilities.BackupTarget = true, true
		d.Backups.Time = "02:30"
		return nil
	})
	tt.srv.Health = func() metrics.Health {
		return metrics.Health{Uptime: 50 * time.Hour, TempC: 51.4, HasTemp: true, MemTotal: 4 << 30, MemAvailable: 3 << 30, Load: [3]float64{0.1, 0.25, 0.3}, HasLoad: true, CPUs: 4}
	}
	tt.srv.Storage = &fakeStorage{status: storage.Status{Prepared: true, Mounted: true, Size: 2 << 40, Free: 1 << 40}}
	tt.srv.Usage = func() *usage.Estimate {
		return &usage.Estimate{Time: now, HasRate: true, Rate: 1 << 30, Full: now.Add(100 * 24 * time.Hour)}
	}
	tt.srv.UpdateStatus = func() *updates.Status { return &updates.Status{RebootRequired: true} }
	const me, laptop, phone, tablet = "MEMEMEM", "LAPTOPX", "PHONEXX", "TABLETX"
	api := &sttest.API{
		Key: "k", MyID: me,
		Devices:   []sttest.Device{{ID: me, Name: "hub"}, {ID: laptop, Name: "Laptop"}, {ID: phone, Name: "Phone"}, {ID: tablet, Name: "Tablet"}},
		Connected: map[string]bool{laptop: true},
		LastSeen:  map[string]time.Time{phone: now.Add(-3 * time.Hour), tablet: time.Unix(0, 0)},
		Folders: []sttest.Folder{
			{ID: "docs", Label: "Docs", Devices: []sttest.FolderDevice{{ID: me}, {ID: laptop}, {ID: phone}}},
			{ID: "pics", Label: "Pictures", Devices: []sttest.FolderDevice{{ID: me}, {ID: phone}}},
			{ID: "broken", Label: "Broken", Devices: []sttest.FolderDevice{{ID: me}}},
		},
		Status: map[string]map[string]any{
			"docs":   {"state": "idle", "globalBytes": 5 << 20},
			"pics":   {"state": "syncing", "needBytes": 300 << 20},
			"broken": {"state": "idle", "pullErrors": 2},
		},
	}
	srv := api.Start()
	defer srv.Close()
	tt.srv.Syncthing = func() *syncthing.Client { return &syncthing.Client{URL: srv.URL, APIKey: "k"} }
	tt.srv.Backups = &fakeBackups{job: &backup.Job{
		Sets:         []backup.Set{{ID: "docs", Name: "Docs"}, {ID: "pics", Name: "Pictures"}},
		Destinations: []backup.JobDest{{ID: "this-unit", Name: "This unit"}, {ID: "gma", Name: "Grandma's"}},
	}}
	tt.srv.History = func(int) ([]backup.Result, error) {
		return []backup.Result{
			{Set: "docs", Destination: "this-unit", Start: now.Add(-26 * time.Hour), End: now.Add(-25 * time.Hour), Snapshot: "a"},
			{Set: "docs", Destination: "this-unit", Start: now.Add(-2 * time.Hour), End: now.Add(-2 * time.Hour), Err: "unreachable"},
			{Set: "pics", Destination: "gma", Start: now.Add(-5 * time.Hour), End: now.Add(-5 * time.Hour), Snapshot: "b"},
		}, nil
	}
	tt.srv.TargetStatus = func() map[string]target.SourceStatus {
		return map[string]target.SourceStatus{"laptop-a": {Last: now.Add(-10 * time.Minute)}, "server-b": {}, config.SelfSourceID: {Last: now}}
	}
	page := tt.do(req{method: "GET", path: "/", cookie: sess}).Body.String()
	for _, want := range []string{
		"Sync hub and backup target", "an update needs a restart", "<dd>2 days</dd>", "51 °C", "3.0 GiB free of 4.0 GiB", "0.25 over 5 minutes, on 4 cores",
		"1.0 TiB free of 2.0 TiB; full in about 3 months",
		"1 of 3 devices connected", `<span class="ok">Connected</span>`, "Last seen 3 hours ago", "Never connected",
		"Up to date", "Syncing: 300.0 MiB to go", "2 files failing", "2 devices",
		// Every set to every target: the newest run decides OK or not.
		"<td>Docs</td><td>This unit</td>", "25 hours ago", "Failed", "<td>Pictures</td><td>Grandma&#39;s</td>", "5 hours ago", "Not run yet", "None yet",
		"Next run " + nextRun(tt.srv.Config.Get(), now).Format("2 Jan 2006, 15:04"),
		"2 computers and hubs back up here; the newest backup came 10 minutes ago",
		"What the unit is doing",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if t.Failed() {
		t.Log(page)
	}
	// Syncthing not answering doesn't break the page.
	tt.srv.Syncthing = func() *syncthing.Client { return &syncthing.Client{URL: "http://127.0.0.1:1", APIKey: "k"} }
	if page := tt.do(req{method: "GET", path: "/", cookie: sess}).Body.String(); !strings.Contains(page, "Syncthing isn&#39;t answering.") || !strings.Contains(page, "Backups") {
		t.Errorf("Syncthing down:\n%s", page)
	}
}

func TestNextRun(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Backups.Time = "02:30"
	at := time.Date(2026, 12, 26, 1, 0, 0, 0, time.Local)
	if got := nextRun(doc, at); !got.Equal(time.Date(2026, 12, 26, 2, 30, 0, 0, time.Local)) {
		t.Errorf("before: %v", got)
	}
	if got := nextRun(doc, at.Add(2*time.Hour)); !got.Equal(time.Date(2026, 12, 27, 2, 30, 0, 0, time.Local)) {
		t.Errorf("after: %v", got)
	}
}
