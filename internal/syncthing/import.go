package syncthing

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/stidentity"
)

// Importing an existing Syncthing (task 0049): a hub that already runs Syncthing becomes a squirrel hub without any
// device re-pairing. Its certificate and key become the unit's Syncthing identity, and its devices and folders go
// into the configuration squirrel generated, with each folder moved under the data volume's sync directory. The rest
// of the old configuration (GUI, options) is squirrel's to set, and the reconciler keeps it.

// ImportedFolder is a folder from the old configuration and where it lives now.
type ImportedFolder struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

// ErrNotSameDevice is MergeConfig's answer to a configuration from another Syncthing than the certificate's.
var ErrNotSameDevice = errors.New("syncthing: that configuration doesn't list the certificate's device; are both from the same Syncthing?")

// element is one XML element, kept as it is apart from its attributes.
type element struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Inner   []byte     `xml:",innerxml"`
}

func (e *element) attr(name string) string {
	for _, a := range e.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (e *element) setAttr(name, value string) {
	for i, a := range e.Attrs {
		if a.Name.Local == name {
			e.Attrs[i].Value = value
			return
		}
	}
	e.Attrs = append(e.Attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
}

type configuration struct {
	XMLName  xml.Name   `xml:"configuration"`
	Attrs    []xml.Attr `xml:",any,attr"`
	Children []element  `xml:",any"`
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9 ._-]+`)

// DirName is a folder's directory name in the sync directory: name made safe (letters, digits, spaces, dots, dashes
// and underscores; not hidden), or else id made safe, or else "folder".
func DirName(name, id string) string {
	for _, n := range []string{name, id} {
		n = strings.TrimSpace(unsafeName.ReplaceAllString(n, "-"))
		if n != "" && n != "/" && !strings.HasPrefix(n, ".") {
			return n
		}
	}
	return "folder"
}

// MergeConfig returns current (squirrel's config.xml) with its devices and folders replaced by old's, each folder's
// path moved to syncDir/<the old directory's name>. deviceID is the imported certificate's device ID, which old must
// list (it's the hub itself).
func MergeConfig(current, old []byte, syncDir, deviceID string) ([]byte, []ImportedFolder, error) {
	var cur, prev configuration
	if err := xml.Unmarshal(current, &cur); err != nil {
		return nil, nil, fmt.Errorf("syncthing: this unit's configuration: %w", err)
	}
	if err := xml.Unmarshal(old, &prev); err != nil {
		return nil, nil, fmt.Errorf("syncthing: that isn't a Syncthing configuration (config.xml): %w", err)
	}
	var devices, folders []element
	own := false
	for _, c := range prev.Children {
		switch c.XMLName.Local {
		case "device":
			own = own || c.attr("id") == deviceID
			devices = append(devices, c)
		case "folder":
			folders = append(folders, c)
		}
	}
	if !own {
		return nil, nil, ErrNotSameDevice
	}

	used := map[string]bool{}
	var moved []ImportedFolder
	for i := range folders {
		f := &folders[i]
		oldPath := f.attr("path")
		name := DirName(path.Base(strings.ReplaceAll(oldPath, `\`, "/")), f.attr("id"))
		unique := name
		for n := 2; used[unique]; n++ {
			unique = fmt.Sprintf("%s-%d", name, n)
		}
		used[unique] = true
		newPath := path.Join(syncDir, unique)
		f.setAttr("path", newPath)
		moved = append(moved, ImportedFolder{ID: f.attr("id"), Label: f.attr("label"), Old: oldPath, New: newPath})
	}

	// Squirrel's own devices and folders (itself, and the default folder) give way to the old ones, which go where
	// the first of squirrel's were, or at the start.
	var out []element
	inserted := false
	for _, c := range cur.Children {
		if c.XMLName.Local == "device" || c.XMLName.Local == "folder" {
			if !inserted {
				out = append(append(out, folders...), devices...)
				inserted = true
			}
			continue
		}
		out = append(out, c)
	}
	if !inserted {
		out = append(append(folders, devices...), out...)
	}
	cur.Children = out
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "    ")
	if err := enc.Encode(cur); err != nil {
		return nil, nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), moved, nil
}

// ImportResult is what an import did.
type ImportResult struct {
	DeviceID string           `json:"device_id"`
	Devices  int              `json:"devices"`
	Folders  []ImportedFolder `json:"folders"`
}

// Import makes an existing Syncthing's identity and configuration this unit's (task 0049): its certificate and key
// replace the unit's Syncthing identity (in the bundle, so it survives Prepare and goes into configuration backups),
// its devices and folders replace squirrel's (MergeConfig), each folder's directory is made on the data volume with
// Syncthing's marker, and Syncthing's database is removed so it indexes the folders afresh under the new identity.
// publicFile is the unit's public facts, rewritten with the new device ID. Syncthing must be stopped.
func Import(o PrepareOptions, certPEM, keyPEM, oldConfig []byte, publicFile string) (*ImportResult, error) {
	id := stidentity.Identity{CertPEM: certPEM, KeyPEM: keyPEM}
	if err := id.Validate(); err != nil {
		return nil, fmt.Errorf("syncthing: that certificate and key: %w", err)
	}
	dev, err := id.DeviceID()
	if err != nil {
		return nil, err
	}
	if o.DataRoot == "" {
		return nil, errors.New("syncthing: no data volume to put the folders on")
	}
	if _, err := os.Stat(o.DataRoot); err != nil {
		return nil, fmt.Errorf("syncthing: the data volume: %w", err)
	}
	// Squirrel's configuration first, if Syncthing hasn't run yet.
	if _, err := Prepare(o); err != nil {
		return nil, err
	}
	cur, err := os.ReadFile(filepath.Join(o.Home, "config.xml"))
	if err != nil {
		return nil, fmt.Errorf("syncthing: %w", err)
	}
	merged, folders, err := MergeConfig(cur, oldConfig, filepath.Join(o.DataRoot, "sync"), dev)
	if err != nil {
		return nil, err
	}
	devices := countDevices(merged)

	uid, gid := -1, -1
	if o.User != "" {
		u, err := user.Lookup(o.User)
		if err != nil {
			return nil, fmt.Errorf("syncthing: %w", err)
		}
		uid, _ = strconv.Atoi(u.Uid)
		gid, _ = strconv.Atoi(u.Gid)
	}
	for _, f := range folders {
		if err := ensureDir(f.New, 0o750, uid, gid); err != nil {
			return nil, err
		}
		if err := ensureDir(filepath.Join(f.New, ".stfolder"), 0o750, uid, gid); err != nil {
			return nil, err
		}
	}

	b, err := provision.Load(filepath.Join(o.IdentityDir, provision.StateFile))
	if err != nil {
		return nil, fmt.Errorf("syncthing: the unit's identity: %w", err)
	}
	b.Syncthing = provision.SyncthingIdentity{Cert: string(certPEM), Key: string(keyPEM)}
	if err := provision.SaveState(o.IdentityDir, b); err != nil {
		return nil, err
	}
	for name, data := range map[string][]byte{"cert.pem": certPEM, "key.pem": keyPEM, "config.xml": merged} {
		if _, err := installFile(filepath.Join(o.Home, name), data, uid, gid); err != nil {
			return nil, err
		}
	}
	dbs, _ := filepath.Glob(filepath.Join(o.Home, "index-*"))
	for _, db := range dbs {
		if err := os.RemoveAll(db); err != nil {
			return nil, fmt.Errorf("syncthing: %w", err)
		}
	}
	if publicFile != "" {
		pub, err := b.Public()
		if err != nil {
			return nil, err
		}
		data, err := json.MarshalIndent(pub, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := provision.WriteFileAtomic(publicFile, append(data, '\n'), 0o644); err != nil {
			return nil, err
		}
	}
	return &ImportResult{DeviceID: dev, Devices: devices, Folders: folders}, nil
}

// countDevices counts a configuration's devices (not the <device> elements inside folders, which share them).
func countDevices(config []byte) int {
	var cfg configuration
	if xml.Unmarshal(config, &cfg) != nil {
		return 0
	}
	n := 0
	for _, c := range cfg.Children {
		if c.XMLName.Local == "device" {
			n++
		}
	}
	return n
}
