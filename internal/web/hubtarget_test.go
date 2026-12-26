package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/usage"
)

func TestHubTarget(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	dest := config.Destination{ID: "home-aaaaaa", Name: "Grandma's", URL: "rest:https://t.example/restic/hub-bbbbbb/", User: "hub-bbbbbb"}
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.SyncHub = true
		d.Backups.Destinations = []config.Destination{dest}
		return nil
	})
	tt.srv.Backups = &fakeBackups{job: &backup.Job{Sets: []backup.Set{
		{ID: "folder-abcd", Name: "Main", Path: "/srv/squirrel/data/sync/Main"},
		{ID: "folder-film", Name: "Films", Path: "/srv/squirrel/data/sync/Films"},
	}, Destinations: []backup.JobDest{{ID: dest.ID, Name: dest.Name}}}}
	day := time.Now().Add(-26 * time.Hour)
	tt.srv.History = func(int) ([]backup.Result, error) {
		return []backup.Result{
			{Set: "folder-abcd", Destination: dest.ID, Start: day, End: day, Snapshot: "s1"},
			{Set: "folder-abcd", Destination: dest.ID, Start: time.Now(), End: time.Now(), Err: "connection refused"},
			{Set: "folder-abcd", Destination: "other", Start: time.Now(), End: time.Now(), Snapshot: "s2"},
		}, nil
	}
	get := func(path string) *httpResult {
		w := tt.do(req{method: "GET", path: path, cookie: sess})
		return &httpResult{w.Code, w.Body.String()}
	}
	if r := get("/backups/targets/nope-aaaaaa"); r.code != http.StatusNotFound {
		t.Errorf("an unknown target: %d", r.code)
	}
	if r := get("/backups/targets/" + config.SelfSourceID); r.code != http.StatusNotFound {
		t.Errorf("this unit, not a target: %d", r.code)
	}
	if r := get("/backups/targets/" + dest.ID); !strings.Contains(r.body, "Not known yet") {
		t.Error("no space, and no watcher: not said")
	}
	watched := map[string]target.Watched{dest.ID: {Status: &target.Status{Space: &usage.Estimate{Size: 1000, Free: 80, HasRate: true, Rate: 1}}}}
	tt.srv.TargetSpace = func(id string) (target.Watched, bool) { w, ok := watched[id]; return w, ok }
	r := get("/backups/targets/" + dest.ID)
	for _, want := range []string{"<h1>Grandma&#39;s</h1>", `<p class="bad">92% used, 80 B free; not growing.</p>`, `value="folder-abcd" checked`, `value="folder-film" checked`,
		"last complete 26 hours ago · latest failed", "no complete backup here yet", `name="upload"`, "Remove Grandma"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if t.Failed() {
		t.Log(r.body)
	}
	if ov := get("/").body; !strings.Contains(ov, `<a href="/backups/targets/home-aaaaaa">Grandma&#39;s</a></td><td>92% used`) {
		t.Errorf("the overview doesn't show the target's space:\n%s", ov)
	}
	watched[dest.ID] = target.Watched{NoStats: true}
	if r := get("/backups/targets/" + dest.ID); !strings.Contains(r.body, "doesn't report its space") {
		t.Error("a target without a status: not said")
	}
	if !strings.Contains(get("/backups").body, `href="/backups/targets/home-aaaaaa"`) {
		t.Error("the Backups page doesn't link to the target")
	}

	// Films off, 10 Mbit/s; a set added since the page was shown keeps going there.
	form := url.Values{"shown": {"folder-abcd", "folder-film"}, "set": {"folder-abcd"}, "upload": {"10"}}
	w := tt.do(post("/backups/targets/"+dest.ID, form, sess))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/backups/targets/home-aaaaaa?saved=1" {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	got := tt.srv.Config.Get().Backups.Destinations[0]
	if !slices.Equal(got.Skip, []string{"folder-film"}) || got.UploadKiB != 1221 || !got.Takes("folder-new") {
		t.Errorf("saved %+v", got.DestSettings)
	}
	r = get("/backups/targets/" + dest.ID + "?saved=1")
	if !strings.Contains(r.body, `value="folder-film">`) || !strings.Contains(r.body, `value="10"`) || !strings.Contains(r.body, "applies from the next run") {
		t.Errorf("after saving:\n%s", r.body)
	}
	if b := get("/backups").body; !strings.Contains(b, "1 set not sent") || !strings.Contains(b, "upload limited") {
		t.Error("the Backups page doesn't show the target's settings")
	}
	// A skipped set that isn't on the page (gone from Syncthing for now) stays skipped; no limit.
	tt.do(post("/backups/targets/"+dest.ID, url.Values{"shown": {"folder-abcd"}, "set": {"folder-abcd"}, "upload": {""}}, sess))
	if got := tt.srv.Config.Get().Backups.Destinations[0]; !slices.Equal(got.Skip, []string{"folder-film"}) || got.UploadKiB != 0 {
		t.Errorf("saved %+v", got.DestSettings)
	}
	for _, bad := range []string{"fast", "-1", "99999999"} {
		w := tt.do(post("/backups/targets/"+dest.ID, url.Values{"upload": {bad}}, sess))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "upload limit") {
			t.Errorf("upload %q: %d", bad, w.Code)
		}
	}
	if w := tt.do(post("/backups/targets/gone-aaaaaa", url.Values{}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("a target that's gone: %d", w.Code)
	}

	// This unit's own copy, when it's also a target: sets only, no upload limit.
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error { d.Capabilities.BackupTarget = true; return nil })
	if !tt.srv.Config.Get().HasSelfSource() {
		t.Skip("no self source in this configuration")
	}
	r = get("/backups/targets/" + config.SelfSourceID)
	if r.code != http.StatusOK || strings.Contains(r.body, `name="upload"`) || strings.Contains(r.body, "Remove This unit") {
		t.Errorf("this unit: %d\n%s", r.code, r.body)
	}
	tt.do(post("/backups/targets/"+config.SelfSourceID, url.Values{"shown": {"folder-abcd", "folder-film"}, "set": {"folder-abcd"}, "upload": {"5"}}, sess))
	if self := tt.srv.Config.Get().Backups.Self; !slices.Equal(self.Skip, []string{"folder-film"}) || self.UploadKiB != 0 {
		t.Errorf("this unit's settings: %+v", self)
	}
}

type httpResult struct {
	code int
	body string
}

func TestMbitToKiB(t *testing.T) {
	for in, want := range map[string]int{"": 0, "0": 0, "10": 1221, "2,5": 305, " 1.5 ": 183, "0.0001": 1} {
		if got, err := mbitToKiB(in); err != nil || got != want {
			t.Errorf("%q: %d %v, want %d", in, got, err, want)
		}
	}
}
