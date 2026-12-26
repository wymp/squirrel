package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/syncthing/sttest"
)

func TestDevices(t *testing.T) {
	const (
		hub    = "AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA"
		phone  = "BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB"
		laptop = "CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC"
	)
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	api := &sttest.API{
		Key: "k", MyID: hub,
		Devices:        []sttest.Device{{ID: hub, Name: "hub"}, {ID: laptop, Name: "Laptop"}},
		Folders:        []sttest.Folder{{ID: "docs", Label: "Docs", Path: syncthing.SyncDir + "/Docs", Devices: []sttest.FolderDevice{{ID: hub}}}},
		PendingDevices: map[string]sttest.Waiting{phone: {Name: "Pixel <7>", Address: "192.0.2.5:22000", Time: time.Now().Add(-time.Minute)}},
		PendingFolders: map[string]map[string]sttest.Offer{"cam-1": {laptop: {Label: "Camera", Time: time.Now()}}},
	}
	srv := api.Start()
	defer srv.Close()
	tt.srv.Syncthing = func() *syncthing.Client { return &syncthing.Client{URL: srv.URL, APIKey: "k"} }
	if w := tt.do(req{method: "GET", path: "/devices", cookie: sess}); w.Code != http.StatusNotFound {
		t.Errorf("not a hub: %d", w.Code)
	}
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error { d.Capabilities.SyncHub = true; return nil })
	page := tt.do(req{method: "GET", path: "/devices", cookie: sess}).Body.String()
	for _, want := range []string{
		`<code class="device">` + hub, `<svg class="qr"`, "Pixel &lt;7&gt;</strong> asked to connect 1 minute ago from 192.0.2.5:22000",
		`name="folder" value="docs"`, "<strong>Camera</strong>, from Laptop", "keeps every folder in full",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	if t.Failed() {
		t.Log(page)
	}
	for _, tc := range []struct {
		path string
		form url.Values
		want string
	}{
		{"/devices/accept", url.Values{"device": {"nonsense"}, "name": {"x"}}, "That isn&#39;t a device ID"},
		{"/devices/accept", url.Values{"device": {phone}, "name": {""}}, "Give the device a name"},
		{"/devices/accept", url.Values{"device": {laptop}, "name": {"Laptop"}}, "It isn&#39;t waiting any more"},
		{"/devices/folders/accept", url.Values{"device": {phone}, "folder": {"cam-1"}}, "It isn&#39;t waiting any more"},
	} {
		if w := tt.do(post(tc.path, tc.form, sess)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s %v: %d", tc.path, tc.form, w.Code)
		}
	}
	// Accepting the phone with the Docs folder, and a folder the made-up "secret" isn't shared.
	w := tt.do(post("/devices/accept", url.Values{"device": {phone}, "name": {"Sam's phone"}, "folder": {"docs", "secret"}}, sess))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices?accepted=1" {
		t.Fatalf("accept: %d %s", w.Code, w.Body.String())
	}
	if d := api.Device(phone); d == nil || d.Name != "Sam's phone" {
		t.Errorf("device: %+v", d)
	}
	if f := api.Folder("docs"); len(f.Devices) != 2 {
		t.Errorf("not shared: %+v", f)
	}
	// The laptop's Camera folder kept here, in the sync directory.
	if w := tt.do(post("/devices/folders/accept", url.Values{"device": {laptop}, "folder": {"cam-1"}}, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("accept a folder: %d %s", w.Code, w.Body.String())
	}
	if f := api.Folder("cam-1"); f == nil || f.Path != syncthing.SyncDir+"/Camera" || f.Label != "Camera" || f.Devices[0].ID != laptop {
		t.Errorf("folder: %+v", f)
	}
	page = tt.do(req{method: "GET", path: "/devices?folder=1", cookie: sess}).Body.String()
	if !strings.Contains(page, "No device is waiting") || strings.Contains(page, "Folders offered") || !strings.Contains(page, "The folder is added") {
		t.Errorf("after:\n%s", page)
	}
	api.PendingDevices = map[string]sttest.Waiting{phone: {}}
	if w := tt.do(post("/devices/dismiss", url.Values{"device": {phone}}, sess)); w.Code != http.StatusSeeOther || len(api.PendingDevices) != 0 {
		t.Errorf("dismiss: %d", w.Code)
	}
	if page := tt.do(req{method: "GET", path: "/syncthing", cookie: sess}).Body.String(); !strings.Contains(page, `href="/devices"`) || !strings.Contains(page, `class="wide"`) {
		t.Error("the Syncthing page doesn't link to adding a device")
	}
	if page := tt.do(req{method: "GET", path: "/devices", cookie: sess}).Body.String(); strings.Contains(page, `class="wide"`) {
		t.Error("the devices page is full width")
	}
}
