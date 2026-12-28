// Package sttest is a stand-in for Syncthing's REST API, for tests of what squirrel asks of it: devices, folders,
// connections, folder status, and the devices and folders waiting to be accepted.
package sttest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Device and Folder are as Syncthing's configuration has them (the fields squirrel uses).
type Device struct {
	ID     string `json:"deviceID"`
	Name   string `json:"name"`
	Paused bool   `json:"paused"`
	// AutoAcceptFolders accepts the folders this device shares without asking.
	AutoAcceptFolders bool `json:"autoAcceptFolders"`
}

type FolderDevice struct {
	ID string `json:"deviceID"`
}

type Folder struct {
	ID      string         `json:"id"`
	Label   string         `json:"label"`
	Path    string         `json:"path"`
	Paused  bool           `json:"paused"`
	Devices []FolderDevice `json:"devices"`
}

// Offer is a folder a device offered.
type Offer struct {
	Label string    `json:"label"`
	Time  time.Time `json:"time"`
}

// Waiting is a device that asked to connect.
type Waiting struct {
	Name    string    `json:"name"`
	Address string    `json:"address"`
	Time    time.Time `json:"time"`
}

// API is the stand-in's state; change it between requests to set a scene.
type API struct {
	Key       string
	MyID      string
	Devices   []Device
	Folders   []Folder
	Connected map[string]bool
	LastSeen  map[string]time.Time
	Status    map[string]map[string]any // folder ID: db/status
	// PendingDevices by device ID; PendingFolders by folder ID, then offering device.
	PendingDevices map[string]Waiting
	PendingFolders map[string]map[string]Offer

	mu  sync.Mutex
	srv *httptest.Server
}

// Start serves the API; the caller closes it.
func (a *API) Start() *httptest.Server {
	a.srv = httptest.NewServer(http.HandlerFunc(a.serve))
	return a.srv
}

func (a *API) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-API-Key") != a.Key {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	reply := func(v any) { json.NewEncoder(w).Encode(v) }
	read := func(v any) bool {
		if err := json.NewDecoder(r.Body).Decode(v); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return false
		}
		return true
	}
	p := r.URL.Path
	switch {
	case p == "/rest/noauth/health":
		reply(map[string]string{"status": "OK"})
	case p == "/rest/system/status":
		reply(map[string]string{"myID": a.MyID})
	case p == "/rest/config/devices" && r.Method == http.MethodGet:
		reply(a.Devices)
	case strings.HasPrefix(p, "/rest/config/devices/") && r.Method == http.MethodPut:
		var d Device
		if read(&d) {
			a.Devices = append(a.Devices, d)
			delete(a.PendingDevices, d.ID)
		}
	case p == "/rest/system/connections":
		conns := map[string]map[string]bool{}
		for id, c := range a.Connected {
			conns[id] = map[string]bool{"connected": c}
		}
		reply(map[string]any{"connections": conns})
	case p == "/rest/stats/device":
		stats := map[string]map[string]time.Time{}
		for id, t := range a.LastSeen {
			stats[id] = map[string]time.Time{"lastSeen": t}
		}
		reply(stats)
	case p == "/rest/config/folders" && r.Method == http.MethodGet:
		reply(a.Folders)
	case strings.HasPrefix(p, "/rest/config/folders/"):
		id := strings.TrimPrefix(p, "/rest/config/folders/")
		i := -1
		for j := range a.Folders {
			if a.Folders[j].ID == id {
				i = j
			}
		}
		switch r.Method {
		case http.MethodGet:
			if i < 0 {
				http.Error(w, "no such folder", http.StatusNotFound)
				return
			}
			reply(a.Folders[i])
		case http.MethodPatch:
			if i < 0 {
				http.Error(w, "no such folder", http.StatusNotFound)
				return
			}
			var f struct {
				Devices []FolderDevice `json:"devices"`
			}
			if read(&f) && f.Devices != nil {
				a.Folders[i].Devices = f.Devices
			}
		case http.MethodPut:
			var f Folder
			if read(&f) {
				if i >= 0 {
					a.Folders[i] = f
				} else {
					a.Folders = append(a.Folders, f)
				}
				for dev := range a.PendingFolders[id] {
					for _, d := range f.Devices {
						if d.ID == dev {
							delete(a.PendingFolders[id], dev)
						}
					}
				}
			}
		}
	case p == "/rest/db/status":
		st, ok := a.Status[r.URL.Query().Get("folder")]
		if !ok {
			st = map[string]any{"state": "idle"}
		}
		reply(st)
	case p == "/rest/cluster/pending/devices" && r.Method == http.MethodGet:
		reply(a.PendingDevices)
	case p == "/rest/cluster/pending/devices" && r.Method == http.MethodDelete:
		delete(a.PendingDevices, r.URL.Query().Get("device"))
	case p == "/rest/cluster/pending/folders" && r.Method == http.MethodGet:
		out := map[string]any{}
		for id, offers := range a.PendingFolders {
			if len(offers) > 0 {
				out[id] = map[string]any{"offeredBy": offers}
			}
		}
		reply(out)
	case p == "/rest/cluster/pending/folders" && r.Method == http.MethodDelete:
		delete(a.PendingFolders[r.URL.Query().Get("folder")], r.URL.Query().Get("device"))
	default:
		http.Error(w, "not in the stand-in: "+r.Method+" "+p, http.StatusNotFound)
	}
}

// Folder returns a folder by ID, or nil.
func (a *API) Folder(id string) *Folder {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.Folders {
		if a.Folders[i].ID == id {
			f := a.Folders[i]
			return &f
		}
	}
	return nil
}

// Device returns a configured device by ID, or nil.
func (a *API) Device(id string) *Device {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.Devices {
		if a.Devices[i].ID == id {
			d := a.Devices[i]
			return &d
		}
	}
	return nil
}
