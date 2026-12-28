// Package config holds a unit's desired state (decision S11): one versioned, schema-checked document that the
// wizard and dashboard edit and the reconcilers apply. Secrets live in a separate store (see secrets.go), so the
// document itself can be backed up to the owner's other units and shown in diagnostics.
//
// Writes are atomic (a temporary file, fsync, rename), every write bumps the document's revision, and an update
// based on a stale revision is refused, so two editors can't silently overwrite each other.
package config

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"

	"github.com/wymp/squirrel/internal/atomicfile"
)

// SchemaVersion is the document schema this code reads and writes. Older documents are migrated on load.
const SchemaVersion = 1

// Document is a unit's whole desired configuration. Fields are added by the tasks that need them.
type Document struct {
	Schema   int       `json:"schema"`
	Revision int64     `json:"revision"`
	Updated  time.Time `json:"updated"`

	Unit         Unit         `json:"unit"`
	Capabilities Capabilities `json:"capabilities"`
	Network      Network      `json:"network"`
	Public       Public       `json:"public"`
	Target       Target       `json:"target"`
	Backups      Backups      `json:"backups"`
	Updates      Updates      `json:"updates"`
	Notify       Notify       `json:"notify,omitzero"`
	RecoveryKit  RecoveryKit  `json:"recovery_kit,omitzero"`
}

// RecoveryKit records the owner saying they've kept the recovery kit (task 0047), and which destinations it had: a
// destination added since makes it out of date.
type RecoveryKit struct {
	Saved        time.Time `json:"saved,omitzero"`
	Destinations []string  `json:"destinations,omitempty"`
}

// Current reports whether the saved kit covers every destination there is now.
func (k RecoveryKit) Current(d *Document) bool {
	if k.Saved.IsZero() {
		return false
	}
	for _, dest := range d.Backups.Destinations {
		if !slices.Contains(k.Destinations, dest.ID) {
			return false
		}
	}
	return true
}

// Notify is where problems are sent (S14, task 0045); empty fields are channels not in use. Secrets:
// NtfyTokenSecret (optional) and EmailPasswordSecret.
type Notify struct {
	// Ntfy is an ntfy topic URL, like https://ntfy.sh/some-long-random-topic.
	Ntfy string `json:"ntfy,omitempty"`
	// Webhook gets a JSON POST per alert (a Home Assistant webhook trigger, for example).
	Webhook string `json:"webhook,omitempty"`
	Email   Email  `json:"email,omitzero"`
}

// Email is an SMTP server and the addresses to use; empty Host means no email.
type Email struct {
	Host string `json:"host,omitempty"`
	Port int    `json:"port,omitempty"` // 587 (STARTTLS) by default, 465 for TLS from the start
	User string `json:"user,omitempty"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// Notification secrets.
const (
	NtfyTokenSecret     = "notify.ntfy_token"
	EmailPasswordSecret = "notify.email_password"
)

var (
	notifyURL = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~%/+=-]*)?$`)
	emailAddr = regexp.MustCompile(`^[^\s@<>"]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$`)
)

// Check validates the notification settings, with errors an owner can act on.
func (n Notify) Check() error {
	for _, u := range []struct{ name, url string }{{"the ntfy topic", n.Ntfy}, {"the webhook", n.Webhook}} {
		if u.url != "" && !notifyURL.MatchString(u.url) {
			return fmt.Errorf("%s isn't a web address like https://example.org/path", u.name)
		}
	}
	e := n.Email
	if e.Host == "" {
		return nil
	}
	switch {
	case !hostname.MatchString(e.Host):
		return fmt.Errorf("the mail server %q isn't a host name", e.Host)
	case e.Port < 0 || e.Port > 65535:
		return fmt.Errorf("the mail server's port %d isn't a port", e.Port)
	case !emailAddr.MatchString(e.From) || !emailAddr.MatchString(e.To):
		return errors.New("email needs a From and a To address, like squirrel@example.org")
	case strings.ContainsAny(e.User, "\r\n"):
		return errors.New("the mail user name has a line break")
	}
	return nil
}

// Public is how a hub is reached from the internet (S09). Empty Name means LAN only. The DuckDNS token is a secret
// ("public.duckdns_token").
//
// Let's Encrypt checks the name one of two ways: through DuckDNS (DNS-01, the default: any outside port works, and
// DuckDNS follows the home address), or directly (Direct: it connects to the unit through the owner's router on
// outside port 443 or 80, and the owner keeps their own domain pointed at home with their own dynamic DNS).
type Public struct {
	// Name is the public hostname: a DuckDNS name (home.duckdns.org) or the owner's own (files.example.com).
	Name string `json:"name,omitempty"`
	// Direct has Let's Encrypt check Name by connecting to the unit (HTTP-01 or TLS-ALPN-01) instead of through
	// DuckDNS. DuckDNS is then empty.
	Direct bool `json:"direct,omitempty"`
	// DuckDNS is the DuckDNS subdomain (without .duckdns.org) that follows the home IP address and answers the
	// certificate challenge. For an own domain, the owner points _acme-challenge.<name> at it with a CNAME.
	DuckDNS string `json:"duckdns,omitempty"`
	// Port is the outside port the owner's router forwards to the unit's 443; 0 means 443.
	Port int `json:"port,omitempty"`
}

// URL returns the public address, like https://files.example.com:8443, or "" for LAN only.
func (p Public) URL() string {
	if p.Name == "" {
		return ""
	}
	if p.Port == 0 || p.Port == 443 {
		return "https://" + p.Name
	}
	return fmt.Sprintf("https://%s:%d", p.Name, p.Port)
}

// DuckDNSTokenSecret names the DuckDNS token in the manager's secrets.
const DuckDNSTokenSecret = "public.duckdns_token"

// ValidDuckDNSToken reports whether s looks like a DuckDNS token (a UUID, lower case).
func ValidDuckDNSToken(s string) bool { return duckToken.MatchString(s) }

// Custom reports whether the public name is the owner's own domain rather than the DuckDNS name.
func (p Public) Custom() bool { return p.Name != "" && p.Name != p.DuckDNSName() }

// Check explains, in the owner's terms, what's wrong with p. The zero Public (LAN only) is fine.
func (p Public) Check() error {
	if p.Name == "" && p.DuckDNS == "" && !p.Direct {
		if p.Port != 0 {
			return errors.New("an outside port needs a public name")
		}
		return nil
	}
	if p.Port < 0 || p.Port > 65535 {
		return fmt.Errorf("port %d: the outside port is a number from 1 to 65535", p.Port)
	}
	if p.Direct {
		switch {
		case p.Name == "":
			return errors.New("enter your domain")
		case !hostname.MatchString(p.Name):
			return fmt.Errorf("%q isn't a domain name like files.example.com", p.Name)
		case p.DuckDNS != "":
			return errors.New("a name Let's Encrypt checks directly doesn't use DuckDNS")
		}
		return nil
	}
	if !duckSub.MatchString(p.DuckDNS) {
		return errors.New("the DuckDNS name is the part before .duckdns.org: lower-case letters, digits and dashes")
	}
	if !hostname.MatchString(p.Name) {
		return fmt.Errorf("%q isn't a domain name like files.example.com", p.Name)
	}
	if strings.HasSuffix(p.Name, ".duckdns.org") && p.Name != p.DuckDNSName() {
		return fmt.Errorf("%s is a different DuckDNS name than %s", p.Name, p.DuckDNSName())
	}
	return nil
}

// DuckDNSName returns the full DuckDNS name, or "" if there's none.
func (p Public) DuckDNSName() string {
	if p.DuckDNS == "" {
		return ""
	}
	return p.DuckDNS + ".duckdns.org"
}

// Unit is the unit's identity as the configuration sees it (the secrets are in the identity bundle).
type Unit struct {
	ID string `json:"id"`
	// SetupComplete is false until the wizard finishes; the unit stays in setup mode until then.
	SetupComplete bool `json:"setup_complete"`
}

// Capabilities are what the unit does (S01). A configured unit has at least one.
type Capabilities struct {
	SyncHub      bool `json:"sync_hub"`
	BackupTarget bool `json:"backup_target"`
}

// Target is the backup-target capability's state: the sources its owner has paired (S17, S18, S20). Each source has
// a rest-server account and one repository, restic/<id>/ on the drive. Its secrets: SourceRESTSecret (the account's
// password) and SourceRepoSecret (the repository's; the target holds it to prune, check and restore, S04).
type Target struct {
	Sources []Source `json:"sources,omitempty"`
	// Relay is set when this target has no public address and is reached through a hub's tunnel (S08, task 0041).
	Relay *TargetRelay `json:"relay,omitempty"`
	// MaintenanceTime is when the daily maintenance pass starts (HH:MM, the unit's time zone); empty means 04:30.
	// Each repository gets retention and a check about once a week (task 0042).
	MaintenanceTime string `json:"maintenance_time,omitempty"`
}

// TargetRelay is the hub a target keeps its tunnel to. The target's own key is TunnelKeySecret.
type TargetRelay struct {
	Hub       string `json:"hub"`        // the hub's unit ID
	TunnelURL string `json:"tunnel_url"` // wss://<hub>/tunnel/
	HostKey   string `json:"host_key"`   // the hub's SSH host key, pinned at pairing (authorized-keys format)
	// PublicURL is the hub's public address, where restic clients anywhere reach this target; empty if the hub has
	// none (then only the hub itself backs up through it).
	PublicURL string `json:"public_url,omitempty"`
}

// RelayedTarget is a target this hub relays: its tunnel key, from pairing.
type RelayedTarget struct {
	ID      string    `json:"id"` // the target's unit ID
	Name    string    `json:"name"`
	Key     string    `json:"key"` // the target's SSH public key (authorized-keys format)
	Created time.Time `json:"created"`
}

// Tunnel secrets: the hub's host key and a target's own key (ed25519 seeds).
const (
	TunnelHostKeySecret = "tunnel.host_key"
	TunnelKeySecret     = "tunnel.key"
)

// RelayBase is the start of a relayed target's repository URLs on a hub: <hub URL>/targets/<target ID>/restic/.
func RelayBase(hubURL, targetID string) string {
	return strings.TrimSuffix(hubURL, "/") + "/targets/" + targetID + "/restic/"
}

// DefaultMaintenanceTime is when maintenance starts if the owner hasn't chosen: after a hub's default backup time.
const DefaultMaintenanceTime = "04:30"

// Source is a computer or hub that backs up to this target.
type Source struct {
	// ID is the rest-server account and the repository's directory name.
	ID string `json:"id"`
	// Name is the owner's label for it.
	Name string `json:"name"`
	// Kind is SourceClient (any computer running restic, S18) or SourceHub.
	Kind    string    `json:"kind"`
	Created time.Time `json:"created"`
	// Revoked sources can no longer connect; their repositories are kept until the owner deletes them.
	Revoked bool `json:"revoked,omitempty"`
	// PasswordChanged is when the owner last gave its account a new rest-server password (task 0047).
	PasswordChanged time.Time `json:"password_changed,omitzero"`
	// Retention is a client's policy, set on the target (a hub's sets carry their own in their snapshots).
	Retention Retention `json:"retention,omitzero"`
}

// Source kinds.
const (
	SourceClient = "client"
	SourceHub    = "hub"
)

// SourceRESTSecret and SourceRepoSecret name a source's secrets.
func SourceRESTSecret(id string) string { return "target." + id + ".rest_password" }
func SourceRepoSecret(id string) string { return "target." + id + ".repo_password" }

// Source returns the source with id, or nil.
func (t Target) Source(id string) *Source {
	for i := range t.Sources {
		if t.Sources[i].ID == id {
			return &t.Sources[i]
		}
	}
	return nil
}

// Active returns the sources that aren't revoked.
func (t Target) Active() []Source {
	var out []Source
	for _, s := range t.Sources {
		if !s.Revoked {
			out = append(out, s)
		}
	}
	return out
}

// SelfSourceID is the source a unit that's both a hub and a target backs itself up as (task 0036): never configured,
// it exists while both capabilities are on.
const SelfSourceID = "this-unit"

// selfSource is the unit's own source on its own target.
var selfSource = Source{ID: SelfSourceID, Name: "This unit", Kind: SourceHub}

// HasSelfSource reports whether the unit backs itself up to its own target: it's both a hub and a target.
func (d *Document) HasSelfSource() bool { return d.Capabilities.SyncHub && d.Capabilities.BackupTarget }

// ServedSources are the sources rest-server serves: the active ones, and the unit itself if it's also a hub.
func (d *Document) ServedSources() []Source {
	out := d.Target.Active()
	if d.HasSelfSource() {
		out = append([]Source{selfSource}, out...)
	}
	return out
}

// KeptSources are all the sources with a repository here, revoked ones included, and the unit itself.
// ValidSourceID reports whether id is a source's ID (its rest-server account and repository directory).
func ValidSourceID(id string) bool { return sourceID.MatchString(id) }

func (d *Document) KeptSources() []Source {
	out := append([]Source(nil), d.Target.Sources...)
	if d.HasSelfSource() {
		out = append([]Source{selfSource}, out...)
	}
	return out
}

// TargetSource finds a kept source by ID, the unit itself included; nil if there's none.
func (d *Document) TargetSource(id string) *Source {
	for _, s := range d.KeptSources() {
		if s.ID == id {
			return &s
		}
	}
	return nil
}

// NewSourceID makes an ID from the owner's label and a random suffix: readable in logs and on the drive, and never
// reused.
func NewSourceID(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r == '\'' || r == '’':
			// "Sam's laptop" is sams-laptop, not sam-s-laptop.
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 20 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "source"
	}
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		panic(err)
	}
	return fmt.Sprintf("%s-%x", slug, suffix)
}

// authorizedKey reports whether s is one SSH public key in authorized-keys format.
func authorizedKey(s string) bool {
	k, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(s))
	return err == nil && k != nil && len(strings.TrimSpace(string(rest))) == 0 && !strings.ContainsAny(s, "\n\r")
}

func (t Target) check() error {
	if r := t.Relay; r != nil {
		switch {
		case !sourceID.MatchString(r.Hub):
			return fmt.Errorf("relay: hub %q", r.Hub)
		case !strings.HasPrefix(r.TunnelURL, "wss://") || !notifyURL.MatchString("https://"+strings.TrimPrefix(r.TunnelURL, "wss://")):
			return fmt.Errorf("relay: tunnel address %q", r.TunnelURL)
		case !authorizedKey(r.HostKey):
			return errors.New("relay: the hub's host key isn't an SSH public key")
		case r.PublicURL != "" && !notifyURL.MatchString(r.PublicURL):
			return fmt.Errorf("relay: public address %q", r.PublicURL)
		}
	}
	if t.MaintenanceTime != "" && !hhmm.MatchString(t.MaintenanceTime) {
		return fmt.Errorf("maintenance time %q: want HH:MM", t.MaintenanceTime)
	}
	seen := map[string]bool{}
	for _, s := range t.Sources {
		switch {
		case !sourceID.MatchString(s.ID):
			return fmt.Errorf("source ID %q", s.ID)
		case seen[s.ID] || s.ID == SelfSourceID:
			return fmt.Errorf("source ID %q is used twice", s.ID)
		case s.Kind != SourceClient && s.Kind != SourceHub:
			return fmt.Errorf("source %s: kind %q", s.ID, s.Kind)
		case strings.TrimSpace(s.Name) == "" || len(s.Name) > 64 || strings.ContainsFunc(s.Name, unicode.IsControl):
			return fmt.Errorf("source %s: a name of 1 to 64 characters", s.ID)
		}
		if err := s.Retention.check(); err != nil {
			return fmt.Errorf("source %s: %w", s.ID, err)
		}
		seen[s.ID] = true
	}
	return nil
}

// Backups is a hub's own backups (S04-S07): where they go, which sets there are beyond one per Syncthing folder, and
// when they run.
type Backups struct {
	// Time is when the daily run starts, HH:MM in the unit's time zone; empty means 02:30.
	Time string `json:"time,omitempty"`
	// Destinations are the repositories the hub backs up to, one per target. Their secrets: DestRESTSecret and
	// DestRepoSecret.
	Destinations []Destination `json:"destinations,omitempty"`
	// Sets are path sets inside folders, with their own retention (S05).
	Sets []PathSet `json:"sets,omitempty"`
	// Relayed are the targets this hub relays through its tunnel endpoint (S08, task 0041).
	Relayed []RelayedTarget `json:"relayed,omitempty"`
	// Folders holds settings for the folder sets, by Syncthing folder ID; a folder without an entry uses the default
	// retention.
	Folders map[string]FolderBackup `json:"folders,omitempty"`
	// Self is the settings for this unit's own copy, when it's also a target.
	Self DestSettings `json:"self,omitzero"`
}

// DestSettings are what the owner chooses per target (task 0043).
type DestSettings struct {
	// Skip lists the sets not sent to this target, by set ID ("folder-" and the Syncthing folder ID, or a path set's
	// ID). New sets go to every target.
	Skip []string `json:"skip,omitempty"`
	// UploadKiB limits the upload to this target, in KiB/s; 0 is no limit.
	UploadKiB int `json:"upload_kib,omitempty"`
}

// Takes reports whether a set goes to the target.
func (d DestSettings) Takes(setID string) bool { return !slices.Contains(d.Skip, setID) }

// MaxUploadKiB bounds a target's upload limit (about 1 GB/s, past any home connection).
const MaxUploadKiB = 1 << 20

func (d DestSettings) check() error {
	if d.UploadKiB < 0 || d.UploadKiB > MaxUploadKiB {
		return fmt.Errorf("upload limit %d KiB/s", d.UploadKiB)
	}
	for _, id := range d.Skip {
		if id == "" || len(id) > 300 || strings.ContainsFunc(id, unicode.IsControl) {
			return fmt.Errorf("skipped set %q", id)
		}
	}
	return nil
}

// Destination is a repository on a backup target.
type Destination struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// URL is the repository, rest:https://host[:port]/restic/<account>/ (plain http only to this unit itself).
	URL     string    `json:"url"`
	User    string    `json:"user"`
	Created time.Time `json:"created"`
	// Relay is the target's unit ID when it's reached through this hub's tunnel.
	Relay string `json:"relay,omitempty"`
	DestSettings
}

// DestRESTSecret and DestRepoSecret name a destination's secrets.
func DestRESTSecret(id string) string { return "backups." + id + ".rest_password" }
func DestRepoSecret(id string) string { return "backups." + id + ".repo_password" }

// PathSet is a backup set inside a folder.
type PathSet struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Path      string    `json:"path"` // absolute
	Retention Retention `json:"retention"`
}

// FolderBackup is a folder set's settings.
type FolderBackup struct {
	Retention Retention `json:"retention"`
	// Skip leaves the folder out of backups (its path sets still run).
	Skip bool `json:"skip,omitempty"`
}

// Retention is a set's policy (S06): a preset or custom time windows, never "the last N".
type Retention struct {
	// Preset is RetentionDefault (14 daily, 8 weekly, 24 monthly, yearly forever), RetentionInbox (everything
	// within 30 days) or RetentionCustom.
	Preset                 string `json:"preset,omitempty"`
	Daily, Weekly, Monthly int    `json:",omitempty"`
	// Yearly < 0 keeps one a year forever.
	Yearly     int `json:",omitempty"`
	WithinDays int `json:",omitempty"`
}

// Retention presets.
const (
	RetentionDefault = "default"
	RetentionInbox   = "inbox"
	RetentionCustom  = "custom"
)

// DefaultBackupTime is when the daily run starts if the owner hasn't chosen.
const DefaultBackupTime = "02:30"

func (b Backups) check() error {
	if b.Time != "" && !hhmm.MatchString(b.Time) {
		return fmt.Errorf("time %q: want HH:MM", b.Time)
	}
	if err := b.Self.check(); err != nil {
		return fmt.Errorf("this unit's copy: %w", err)
	}
	ids := map[string]bool{}
	for _, d := range b.Destinations {
		switch {
		case !sourceID.MatchString(d.ID) || ids[d.ID]:
			return fmt.Errorf("destination ID %q", d.ID)
		case !destURL.MatchString(d.URL):
			return fmt.Errorf("destination %s: %q isn't a rest-server repository URL", d.ID, d.URL)
		case strings.HasPrefix(d.URL, "rest:http://") && !strings.HasPrefix(d.URL, "rest:http://127.0.0.1:"):
			return fmt.Errorf("destination %s: only HTTPS, except to this unit itself", d.ID)
		case !sourceID.MatchString(d.User):
			return fmt.Errorf("destination %s: account %q", d.ID, d.User)
		case strings.TrimSpace(d.Name) == "" || len(d.Name) > 64 || strings.ContainsFunc(d.Name, unicode.IsControl):
			return fmt.Errorf("destination %s: a name of 1 to 64 characters", d.ID)
		}
		if err := d.DestSettings.check(); err != nil {
			return fmt.Errorf("destination %s: %w", d.ID, err)
		}
		ids[d.ID] = true
	}
	relayed := map[string]bool{}
	for _, r := range b.Relayed {
		switch {
		case !sourceID.MatchString(r.ID) || relayed[r.ID]:
			return fmt.Errorf("relayed target %q", r.ID)
		case !authorizedKey(r.Key):
			return fmt.Errorf("relayed target %s: its key isn't an SSH public key", r.ID)
		case strings.TrimSpace(r.Name) == "" || len(r.Name) > 64 || strings.ContainsFunc(r.Name, unicode.IsControl):
			return fmt.Errorf("relayed target %s: a name of 1 to 64 characters", r.ID)
		}
		relayed[r.ID] = true
	}
	for _, d := range b.Destinations {
		if d.Relay != "" && !relayed[d.Relay] {
			return fmt.Errorf("destination %s: relayed through %q, which isn't a relayed target", d.ID, d.Relay)
		}
	}
	for _, s := range b.Sets {
		switch {
		case !sourceID.MatchString(s.ID) || ids[s.ID]:
			return fmt.Errorf("set ID %q", s.ID)
		case !strings.HasPrefix(s.Path, "/") || strings.Contains(s.Path, "/../") || strings.HasSuffix(s.Path, "/.."):
			return fmt.Errorf("set %s: %q isn't an absolute path", s.ID, s.Path)
		case strings.TrimSpace(s.Name) == "" || len(s.Name) > 64 || strings.ContainsFunc(s.Name, unicode.IsControl):
			return fmt.Errorf("set %s: a name of 1 to 64 characters", s.ID)
		}
		if err := s.Retention.check(); err != nil {
			return fmt.Errorf("set %s: %w", s.ID, err)
		}
		ids[s.ID] = true
	}
	for id, f := range b.Folders {
		if err := f.Retention.check(); err != nil {
			return fmt.Errorf("folder %s: %w", id, err)
		}
	}
	return nil
}

func (r Retention) check() error {
	switch r.Preset {
	case "", RetentionDefault, RetentionInbox:
		return nil
	case RetentionCustom:
		if r.Daily < 0 || r.Weekly < 0 || r.Monthly < 0 || r.WithinDays < 0 {
			return errors.New("negative retention")
		}
		if r.Daily == 0 && r.Weekly == 0 && r.Monthly == 0 && r.Yearly == 0 && r.WithinDays == 0 {
			return errors.New("a custom retention must keep something")
		}
		return nil
	}
	return fmt.Errorf("retention preset %q", r.Preset)
}

// Network is how the unit joins the owner's network.
type Network struct {
	// WiFiSSID is empty for Ethernet only. The Wi-Fi password is a secret ("network.wifi_password").
	WiFiSSID string `json:"wifi_ssid,omitempty"`
}

// Updates are the automatic-update settings (S23).
type Updates struct {
	// AutoRestart restarts the unit in the maintenance window when an update needs it.
	AutoRestart bool `json:"auto_restart"`
	// RestartWindow is the local time the window opens, "HH:MM".
	RestartWindow string `json:"restart_window"`
}

// Default returns the document for a unit that hasn't been set up yet.
func Default(unitID string) *Document {
	return &Document{
		Schema:  SchemaVersion,
		Unit:    Unit{ID: unitID},
		Updates: Updates{AutoRestart: true, RestartWindow: "04:00"},
	}
}

var (
	hhmm     = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	hostname = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	duckSub  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// A source's rest-server account and directory name.
	sourceID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)
	// A backup destination: a rest-server repository URL without credentials.
	destURL = regexp.MustCompile(`^rest:https?://[a-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._-]+)*/$`)
	// DuckDNS tokens are UUIDs.
	duckToken = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Validate checks the document's invariants.
func (d *Document) Validate() error {
	var errs []error
	if d.Schema != SchemaVersion {
		errs = append(errs, fmt.Errorf("schema %d, want %d", d.Schema, SchemaVersion))
	}
	if d.Unit.ID == "" {
		errs = append(errs, errors.New("unit.id is required"))
	}
	if d.Unit.SetupComplete && !d.Capabilities.SyncHub && !d.Capabilities.BackupTarget {
		errs = append(errs, errors.New("a set-up unit needs at least one capability (sync hub or backup target)"))
	}
	if err := d.Public.Check(); err != nil {
		errs = append(errs, fmt.Errorf("public: %w", err))
	}
	if err := d.Target.check(); err != nil {
		errs = append(errs, fmt.Errorf("target: %w", err))
	}
	if err := d.Backups.check(); err != nil {
		errs = append(errs, fmt.Errorf("backups: %w", err))
	}
	if err := d.Notify.Check(); err != nil {
		errs = append(errs, fmt.Errorf("notify: %w", err))
	}
	if !hhmm.MatchString(d.Updates.RestartWindow) {
		errs = append(errs, fmt.Errorf("updates.restart_window %q: want HH:MM", d.Updates.RestartWindow))
	}
	return errors.Join(errs...)
}

// clone deep-copies a document (it holds only values, so JSON round-tripping is enough and stays correct as fields
// are added).
func (d *Document) clone() *Document {
	b, err := json.Marshal(d)
	if err != nil {
		panic(err)
	}
	var c Document
	if err := json.Unmarshal(b, &c); err != nil {
		panic(err)
	}
	return &c
}

// ErrStale means an update was based on an older revision than the stored one.
var ErrStale = errors.New("configuration changed since it was read")

// Store is the document on disk, with change notification.
type Store struct {
	path string

	mu   sync.Mutex
	doc  *Document
	subs []func(*Document)
}

// Open loads the document at path, migrating it if it's older, or creates it from def if it doesn't exist.
func Open(path string, def *Document) (*Store, error) {
	s := &Store{path: path}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := def.Validate(); err != nil {
			return nil, fmt.Errorf("default configuration: %w", err)
		}
		s.doc = def.clone()
		s.doc.Updated = time.Now().UTC()
		if err := s.write(s.doc); err != nil {
			return nil, err
		}
		return s, nil
	case err != nil:
		return nil, err
	}
	doc, migrated, err := decode(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.doc = doc
	if migrated {
		// Keep the pre-migration file, then save the migrated document.
		if err := os.WriteFile(path+fmt.Sprintf(".schema%d.bak", schemaOf(data)), data, 0o600); err != nil {
			return nil, err
		}
		if err := s.write(doc); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Get returns a copy of the current document.
func (s *Store) Get() *Document {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.doc.clone()
}

// Update applies fn to a copy of the document whose revision must still be baseRevision, validates the result, and
// saves it. Subscribers are told after the write.
func (s *Store) Update(baseRevision int64, fn func(*Document) error) (*Document, error) {
	s.mu.Lock()
	if baseRevision != s.doc.Revision {
		s.mu.Unlock()
		return nil, ErrStale
	}
	next := s.doc.clone()
	if err := fn(next); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	next.Schema = SchemaVersion
	next.Revision = s.doc.Revision + 1
	next.Updated = time.Now().UTC()
	if err := next.Validate(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if err := s.write(next); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.doc = next
	subs := append([]func(*Document){}, s.subs...)
	s.mu.Unlock()
	for _, f := range subs {
		f(next.clone())
	}
	return next.clone(), nil
}

// Subscribe registers fn to be called after every successful update (for example to trigger the reconcilers).
func (s *Store) Subscribe(fn func(*Document)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs = append(s.subs, fn)
}

func (s *Store) write(d *Document) error {
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path, append(data, '\n'), 0o600)
}

// migrations[n] upgrades a document from schema n to n+1, working on its raw JSON so old field shapes can be read.
var migrations = map[int]func(map[string]any) error{}

func schemaOf(data []byte) int {
	var probe struct {
		Schema int `json:"schema"`
	}
	_ = json.Unmarshal(data, &probe)
	return probe.Schema
}

func decode(data []byte) (*Document, bool, error) {
	from := schemaOf(data)
	if from < 1 || from > SchemaVersion {
		return nil, false, fmt.Errorf("unsupported configuration schema %d (this version reads up to %d)", from, SchemaVersion)
	}
	migrated := false
	if from < SchemaVersion {
		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, false, err
		}
		for v := from; v < SchemaVersion; v++ {
			m, ok := migrations[v]
			if !ok {
				return nil, false, fmt.Errorf("no migration from schema %d", v)
			}
			if err := m(raw); err != nil {
				return nil, false, fmt.Errorf("migrating from schema %d: %w", v, err)
			}
			raw["schema"] = v + 1
		}
		var err error
		if data, err = json.Marshal(raw); err != nil {
			return nil, false, err
		}
		migrated = true
	}
	var d Document
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return nil, false, err
	}
	if err := d.Validate(); err != nil {
		return nil, false, err
	}
	return &d, migrated, nil
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path, data, perm)
}
