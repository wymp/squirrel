package syncthing_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/syncthing/sttest"
)

const (
	hub    = "AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA"
	phone  = "BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB-BBBBBBB"
	laptop = "CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC-CCCCCCC"
)

func TestPairing(t *testing.T) {
	now := time.Now()
	api := &sttest.API{
		Key: "k", MyID: hub,
		Devices:        []sttest.Device{{ID: hub, Name: "hub"}, {ID: laptop, Name: "Laptop"}},
		Folders:        []sttest.Folder{{ID: "docs", Label: "Docs", Path: "/srv/squirrel/data/sync/Docs", Devices: []sttest.FolderDevice{{ID: hub}}}},
		PendingDevices: map[string]sttest.Waiting{phone: {Name: "Pixel", Address: "192.0.2.5:22000", Time: now}},
		PendingFolders: map[string]map[string]sttest.Offer{"cam": {laptop: {Label: "Camera", Time: now}}},
	}
	srv := api.Start()
	defer srv.Close()
	c := &syncthing.Client{URL: srv.URL, APIKey: "k"}
	ctx := context.Background()
	devs, folders, err := c.Pending(ctx)
	if err != nil || len(devs) != 1 || devs[0].Name != "Pixel" || len(folders) != 1 || folders[0].Name() != "Camera" || folders[0].DeviceName != "Laptop" {
		t.Fatalf("pending: %+v %+v %v", devs, folders, err)
	}
	if err := c.AcceptDevice(ctx, laptop, "Laptop", nil); !errors.Is(err, syncthing.ErrNotPending) {
		t.Errorf("a device that isn't waiting: %v", err)
	}
	if err := c.AcceptDevice(ctx, phone, "Sam's phone", []string{"docs"}); err != nil {
		t.Fatal(err)
	}
	if d := api.Device(phone); d == nil || d.Name != "Sam's phone" || !d.AutoAcceptFolders {
		t.Errorf("device: %+v", d)
	}
	if f := api.Folder("docs"); len(f.Devices) != 2 || f.Devices[1].ID != phone {
		t.Errorf("shared: %+v", f)
	}
	if err := c.Share(ctx, "docs", phone); err != nil || len(api.Folder("docs").Devices) != 2 {
		t.Errorf("sharing twice: %v %+v", err, api.Folder("docs"))
	}
	if err := c.AcceptFolder(ctx, "cam", "Camera", phone, "/x"); !errors.Is(err, syncthing.ErrNotPending) {
		t.Errorf("a folder the device didn't offer: %v", err)
	}
	existing, _ := c.Folders(ctx)
	path := syncthing.FolderPath(syncthing.SyncDir, "Camera", "cam", existing)
	if err := c.AcceptFolder(ctx, "cam", "Camera", laptop, path); err != nil {
		t.Fatal(err)
	}
	if f := api.Folder("cam"); f == nil || f.Path != "/srv/squirrel/data/sync/Camera" || f.Devices[0].ID != laptop {
		t.Errorf("accepted folder: %+v", f)
	}
	if devs, folders, _ := c.Pending(ctx); len(devs) != 0 || len(folders) != 0 {
		t.Errorf("still pending: %+v %+v", devs, folders)
	}
	api.PendingDevices = map[string]sttest.Waiting{phone + "X": {}}
	c.DismissDevice(ctx, phone+"X")
	if devs, _, _ := c.Pending(ctx); len(devs) != 0 {
		t.Errorf("dismissed: %+v", devs)
	}
}

func TestFolderPath(t *testing.T) {
	taken := []syncthing.Folder{{Path: "/s/Camera"}, {Path: "/s/Camera-2/"}}
	if got := syncthing.FolderPath("/s", "Camera", "x", taken); got != "/s/Camera-3" {
		t.Errorf("taken: %s", got)
	}
	if got := syncthing.FolderPath("/s", "../etc", "x", nil); got != "/s/x" {
		t.Errorf("unsafe: %s", got)
	}
	if got := syncthing.FolderPath("/s", "", ".hidden", nil); got != "/s/folder" {
		t.Errorf("nothing usable: %s", got)
	}
	for id, ok := range map[string]bool{hub: true, "AAAAAAA": false, hub + "-AAAAAAA": false, "aaaaaaa-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA": false} {
		if syncthing.ValidDeviceID(id) != ok {
			t.Errorf("%s: %v", id, !ok)
		}
	}
}
