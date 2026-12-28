package syncthing

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Pairing devices from the dashboard (task 0030): devices that asked to connect, and folders other devices offered,
// accepted or dismissed through Syncthing's REST API.

// PendingDevice is a device that tried to connect and isn't known yet.
type PendingDevice struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Address string    `json:"address"`
	Time    time.Time `json:"time"`
}

// PendingFolder is a folder a known device offered.
type PendingFolder struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	Device     string    `json:"device"`
	DeviceName string    `json:"device_name"`
	Time       time.Time `json:"time"`
}

// Name is the folder's label, or its ID.
func (f PendingFolder) Name() string {
	if f.Label != "" {
		return f.Label
	}
	return f.ID
}

var deviceIDRE = regexp.MustCompile(`^[A-Z2-7]{7}(-[A-Z2-7]{7}){7}$`)

// ValidDeviceID reports whether id looks like a Syncthing device ID (eight groups of seven).
func ValidDeviceID(id string) bool { return deviceIDRE.MatchString(id) }

// ErrNotPending: the device or folder isn't waiting any more (accepted or dismissed meanwhile, or never asked).
var ErrNotPending = errors.New("syncthing: that isn't waiting any more")

// Pending lists the devices waiting to connect and the folders offered, newest first.
func (c *Client) Pending(ctx context.Context) ([]PendingDevice, []PendingFolder, error) {
	var devs map[string]struct {
		Name    string    `json:"name"`
		Address string    `json:"address"`
		Time    time.Time `json:"time"`
	}
	if err := c.Get(ctx, "/rest/cluster/pending/devices", &devs); err != nil {
		return nil, nil, err
	}
	var devices []PendingDevice
	for id, d := range devs {
		devices = append(devices, PendingDevice{ID: id, Name: d.Name, Address: d.Address, Time: d.Time})
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].Time.After(devices[j].Time) })
	var fs map[string]struct {
		OfferedBy map[string]struct {
			Label string    `json:"label"`
			Time  time.Time `json:"time"`
		} `json:"offeredBy"`
	}
	if err := c.Get(ctx, "/rest/cluster/pending/folders", &fs); err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	var known []struct {
		ID   string `json:"deviceID"`
		Name string `json:"name"`
	}
	if err := c.Get(ctx, "/rest/config/devices", &known); err == nil {
		for _, d := range known {
			names[d.ID] = d.Name
		}
	}
	var folders []PendingFolder
	for id, f := range fs {
		for dev, o := range f.OfferedBy {
			folders = append(folders, PendingFolder{ID: id, Label: o.Label, Device: dev, DeviceName: names[dev], Time: o.Time})
		}
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].Time.After(folders[j].Time) })
	return devices, folders, nil
}

// AcceptDevice adds a waiting device under name, and shares the given folders with it. Folders it shares are accepted
// on their own, into the sync directory (the default folder path).
func (c *Client) AcceptDevice(ctx context.Context, id, name string, folders []string) error {
	devices, _, err := c.Pending(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(devices, func(d PendingDevice) bool { return d.ID == id }) {
		return ErrNotPending
	}
	// Syncthing parses the object onto its defaults for a new device.
	if err := c.do(ctx, http.MethodPut, "/rest/config/devices/"+url.PathEscape(id), map[string]any{"deviceID": id, "name": name, "autoAcceptFolders": true}, nil); err != nil {
		return err
	}
	for _, f := range folders {
		if err := c.Share(ctx, f, id); err != nil {
			return err
		}
	}
	return nil
}

// Share shares a folder with a known device.
func (c *Client) Share(ctx context.Context, folder, device string) error {
	var cfg struct {
		Devices []map[string]any `json:"devices"`
	}
	path := "/rest/config/folders/" + url.PathEscape(folder)
	if err := c.Get(ctx, path, &cfg); err != nil {
		return err
	}
	for _, d := range cfg.Devices {
		if d["deviceID"] == device {
			return nil
		}
	}
	return c.Patch(ctx, path, map[string]any{"devices": append(cfg.Devices, map[string]any{"deviceID": device})})
}

// DismissDevice forgets a waiting device; it shows up again if it asks again.
func (c *Client) DismissDevice(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/rest/cluster/pending/devices?"+url.Values{"device": {id}}.Encode(), nil, nil)
}

// AcceptFolder adds a folder a device offered, at path, shared with that device. The hub keeps every folder in full
// (S02), so it's an ordinary send-and-receive folder.
func (c *Client) AcceptFolder(ctx context.Context, id, label, device, path string) error {
	_, folders, err := c.Pending(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(folders, func(f PendingFolder) bool { return f.ID == id && f.Device == device }) {
		return ErrNotPending
	}
	return c.do(ctx, http.MethodPut, "/rest/config/folders/"+url.PathEscape(id), map[string]any{
		"id": id, "label": label, "path": path, "devices": []map[string]any{{"deviceID": device}},
	}, nil)
}

// DismissFolder forgets a folder a device offered.
func (c *Client) DismissFolder(ctx context.Context, id, device string) error {
	return c.do(ctx, http.MethodDelete, "/rest/cluster/pending/folders?"+url.Values{"folder": {id}, "device": {device}}.Encode(), nil, nil)
}

// FolderPath is where a new folder named label (or id) goes in syncDir, numbered if a configured folder already has
// that path.
func FolderPath(syncDir, label, id string, taken []Folder) string {
	name := DirName(label, id)
	used := map[string]bool{}
	for _, f := range taken {
		used[strings.TrimSuffix(f.Path, "/")] = true
	}
	p := syncDir + "/" + name
	for n := 2; used[p]; n++ {
		p = syncDir + "/" + name + "-" + strconv.Itoa(n)
	}
	return p
}
