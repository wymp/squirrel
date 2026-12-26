package syncthing

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Client talks to Syncthing's REST API with the API key.
type Client struct {
	URL    string // e.g. http://127.0.0.1:8384
	APIKey string
	HTTP   *http.Client
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.URL, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("syncthing: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("syncthing: %s %s: %s: %s", method, path, resp.Status, bytes.TrimSpace(msg))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// Healthy reports whether Syncthing answers.
func (c *Client) Healthy(ctx context.Context) bool {
	var h struct{ Status string }
	return c.do(ctx, http.MethodGet, "/rest/noauth/health", nil, &h) == nil && h.Status == "OK"
}

// Get reads a configuration section, e.g. "/rest/config/options", into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

// Patch changes only the given fields of a configuration section.
func (c *Client) Patch(ctx context.Context, path string, fields map[string]any) error {
	return c.do(ctx, http.MethodPatch, path, fields, nil)
}

// DeviceID returns the running instance's device ID.
func (c *Client) DeviceID(ctx context.Context) (string, error) {
	var st struct {
		MyID string `json:"myID"`
	}
	if err := c.do(ctx, http.MethodGet, "/rest/system/status", nil, &st); err != nil {
		return "", err
	}
	return st.MyID, nil
}

// Folder is a configured folder.
type Folder struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

// Folders lists the configured folders.
func (c *Client) Folders(ctx context.Context) ([]Folder, error) {
	var f []Folder
	err := c.Get(ctx, "/rest/config/folders", &f)
	return f, err
}

// Summary is Syncthing's state at a glance, for the dashboard (task 0028).
type Summary struct {
	DeviceID string
	Devices  []DeviceState // the other devices, by name
	Folders  []FolderState // by label
}

// DeviceState is another device and whether it's connected.
type DeviceState struct {
	ID, Name          string
	Connected, Paused bool
	LastSeen          time.Time // zero if never
}

// FolderState is a folder and how in step this unit is with it.
type FolderState struct {
	ID, Label, Path        string
	Paused                 bool
	State                  string // idle, scanning, syncing, error, ...
	GlobalFiles, NeedFiles int64
	GlobalBytes, NeedBytes int64
	Errors                 int
	Devices                int // the other devices it's shared with
}

// Name is the folder's label, or its ID.
func (f FolderState) Name() string {
	if f.Label != "" {
		return f.Label
	}
	return f.ID
}

// Summary reads the devices, their connections, the folders and each folder's state.
func (c *Client) Summary(ctx context.Context) (*Summary, error) {
	s := &Summary{}
	var err error
	if s.DeviceID, err = c.DeviceID(ctx); err != nil {
		return nil, err
	}
	var devices []struct {
		ID     string `json:"deviceID"`
		Name   string `json:"name"`
		Paused bool   `json:"paused"`
	}
	if err := c.Get(ctx, "/rest/config/devices", &devices); err != nil {
		return nil, err
	}
	var conns struct {
		Connections map[string]struct {
			Connected bool `json:"connected"`
		} `json:"connections"`
	}
	if err := c.Get(ctx, "/rest/system/connections", &conns); err != nil {
		return nil, err
	}
	var stats map[string]struct {
		LastSeen time.Time `json:"lastSeen"`
	}
	_ = c.Get(ctx, "/rest/stats/device", &stats) // only for "last seen"
	for _, d := range devices {
		if d.ID == s.DeviceID {
			continue
		}
		ds := DeviceState{ID: d.ID, Name: d.Name, Paused: d.Paused, Connected: conns.Connections[d.ID].Connected}
		if ds.Name == "" {
			ds.Name = d.ID[:min(7, len(d.ID))]
		}
		// Syncthing reports a device never seen as seen at the epoch.
		if t := stats[d.ID].LastSeen; t.Year() > 1970 {
			ds.LastSeen = t
		}
		s.Devices = append(s.Devices, ds)
	}
	sort.Slice(s.Devices, func(i, j int) bool { return strings.ToLower(s.Devices[i].Name) < strings.ToLower(s.Devices[j].Name) })
	var folders []struct {
		ID      string `json:"id"`
		Label   string `json:"label"`
		Path    string `json:"path"`
		Paused  bool   `json:"paused"`
		Devices []struct {
			ID string `json:"deviceID"`
		} `json:"devices"`
	}
	if err := c.Get(ctx, "/rest/config/folders", &folders); err != nil {
		return nil, err
	}
	for _, f := range folders {
		fs := FolderState{ID: f.ID, Label: f.Label, Path: f.Path, Paused: f.Paused}
		for _, d := range f.Devices {
			if d.ID != s.DeviceID {
				fs.Devices++
			}
		}
		var st struct {
			State       string `json:"state"`
			GlobalFiles int64  `json:"globalFiles"`
			GlobalBytes int64  `json:"globalBytes"`
			NeedFiles   int64  `json:"needFiles"`
			NeedBytes   int64  `json:"needBytes"`
			Errors      int    `json:"errors"`
			PullErrors  int    `json:"pullErrors"`
		}
		if err := c.Get(ctx, "/rest/db/status?folder="+url.QueryEscape(f.ID), &st); err == nil {
			fs.State, fs.GlobalFiles, fs.GlobalBytes, fs.NeedFiles, fs.NeedBytes = st.State, st.GlobalFiles, st.GlobalBytes, st.NeedFiles, st.NeedBytes
			fs.Errors = st.Errors + st.PullErrors
		} else {
			fs.State = "unknown"
		}
		s.Folders = append(s.Folders, fs)
	}
	sort.Slice(s.Folders, func(i, j int) bool {
		return strings.ToLower(s.Folders[i].Name()) < strings.ToLower(s.Folders[j].Name())
	})
	return s, nil
}
