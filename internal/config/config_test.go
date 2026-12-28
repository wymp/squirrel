package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "squirrel", "config.json")
	s, err := Open(path, Default("squirrel-0a1b2c3d"))
	if err != nil {
		t.Fatal(err)
	}
	return s, path
}

func TestCreateUpdateReload(t *testing.T) {
	s, path := open(t)
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("config file: %v %v", fi, err)
	}
	var notified []int64
	s.Subscribe(func(d *Document) { notified = append(notified, d.Revision) })

	d := s.Get()
	got, err := s.Update(d.Revision, func(d *Document) error {
		d.Capabilities.SyncHub = true
		d.Unit.SetupComplete = true
		return nil
	})
	if err != nil || got.Revision != 1 {
		t.Fatalf("update: %v %v", got, err)
	}
	if len(notified) != 1 || notified[0] != 1 {
		t.Fatalf("subscribers: %v", notified)
	}
	reopened, err := Open(path, Default("ignored"))
	if err != nil {
		t.Fatal(err)
	}
	if r := reopened.Get(); !r.Capabilities.SyncHub || r.Revision != 1 || r.Unit.ID != "squirrel-0a1b2c3d" {
		t.Fatalf("reloaded: %+v", r)
	}
}

func TestStaleUpdateRefused(t *testing.T) {
	s, _ := open(t)
	base := s.Get().Revision
	if _, err := s.Update(base, func(d *Document) error { d.Network.WiFiSSID = "a"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(base, func(d *Document) error { d.Network.WiFiSSID = "b"; return nil }); !errors.Is(err, ErrStale) {
		t.Fatalf("want ErrStale, got %v", err)
	}
	if s.Get().Network.WiFiSSID != "a" {
		t.Fatal("stale update applied")
	}
}

func TestInvalidUpdateLeavesDocumentAlone(t *testing.T) {
	s, path := open(t)
	before, _ := os.ReadFile(path)
	_, err := s.Update(0, func(d *Document) error {
		d.Unit.SetupComplete = true // with no capability: invalid
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "capability") {
		t.Fatalf("want a capability error, got %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || s.Get().Revision != 0 {
		t.Fatal("invalid update changed the document")
	}
	// The callback's own error also aborts.
	if _, err := s.Update(0, func(*Document) error { return errors.New("no") }); err == nil {
		t.Fatal("callback error ignored")
	}
}

func TestGetReturnsACopy(t *testing.T) {
	s, _ := open(t)
	d := s.Get()
	d.Unit.ID = "changed"
	if s.Get().Unit.ID == "changed" {
		t.Fatal("Get exposed internal state")
	}
}

func TestMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	// A hypothetical schema 0 is unsupported...
	os.WriteFile(path, []byte(`{"schema":0}`), 0o600)
	if _, err := Open(path, Default("x")); err == nil {
		t.Fatal("schema 0 accepted")
	}
	// ...and so is a document from a newer squirrel.
	os.WriteFile(path, []byte(`{"schema":99}`), 0o600)
	if _, err := Open(path, Default("x")); err == nil || !strings.Contains(err.Error(), "99") {
		t.Fatalf("newer schema: %v", err)
	}

	// A migration from schema 1 to 2, exercised against a pretend SchemaVersion of 2.
	migrations[1] = func(raw map[string]any) error {
		raw["unit"].(map[string]any)["id"] = "migrated-" + raw["unit"].(map[string]any)["id"].(string)
		return nil
	}
	defer delete(migrations, 1)
	raw := map[string]any{"schema": 1, "unit": map[string]any{"id": "u"}}
	for v := 1; v < 2; v++ {
		if err := migrations[v](raw); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(raw)
	if !strings.Contains(string(b), "migrated-u") {
		t.Fatalf("migration didn't apply: %s", b)
	}
}

func TestSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.json")
	s, err := OpenSecrets(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set("network.wifi_password", "hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("Bad Name", "x"); err == nil {
		t.Fatal("bad name accepted")
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("secrets mode %v", fi.Mode())
	}
	again, err := OpenSecrets(path)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := again.Get("network.wifi_password"); !ok || v != "hunter2" {
		t.Fatal("secret not persisted")
	}
	if names := again.Names(); len(names) != 1 || names[0] != "network.wifi_password" {
		t.Fatalf("names: %v", names)
	}
	if err := again.Set("network.wifi_password", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := again.Get("network.wifi_password"); ok {
		t.Fatal("empty value didn't delete")
	}
}

func TestPublicValidation(t *testing.T) {
	for _, tc := range []struct {
		p  Public
		ok bool
	}{
		{Public{}, true},
		{Public{Name: "home.duckdns.org", DuckDNS: "home"}, true},
		{Public{Name: "files.example.com", DuckDNS: "home"}, true},
		{Public{Name: "other.duckdns.org", DuckDNS: "home"}, false},
		{Public{Name: "files.example.com"}, false},
		{Public{DuckDNS: "home"}, false},
		{Public{Name: "Files.Example.com", DuckDNS: "home"}, false},
		{Public{Name: "files.example.com\n}", DuckDNS: "home"}, false},
		{Public{Name: "files.example.com", DuckDNS: "home.duckdns.org"}, false},
		// Checked directly: an own domain, no DuckDNS.
		{Public{Name: "files.example.com", Direct: true}, true},
		{Public{Name: "files.example.com", Direct: true, Port: 8443}, true},
		{Public{Direct: true}, false},
		{Public{Name: "files.example.com", DuckDNS: "home", Direct: true}, false},
		{Public{Name: "files.example.com\n}", Direct: true}, false},
	} {
		d := Default("squirrel-0a1b2c3d")
		d.Public = tc.p
		if err := d.Validate(); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc.p, err)
		}
	}
}

func TestTargetSources(t *testing.T) {
	id := NewSourceID("Kael's ThinkPad (work)!")
	if !sourceID.MatchString(id) || !strings.HasPrefix(id, "kaels-thinkpad-work-") {
		t.Errorf("id %q", id)
	}
	if id2 := NewSourceID("  "); !strings.HasPrefix(id2, "source-") || id2 == NewSourceID("  ") {
		t.Errorf("blank name id %q", id2)
	}
	if id3 := NewSourceID(strings.Repeat("x", 100)); !sourceID.MatchString(id3) {
		t.Errorf("long name id %q", id3)
	}
	ok := Source{ID: "laptop-0a1b2c", Name: "Laptop", Kind: SourceClient}
	for _, tc := range []struct {
		sources []Source
		ok      bool
	}{
		{nil, true},
		{[]Source{ok}, true},
		{[]Source{ok, ok}, false},
		{[]Source{{ID: "Laptop", Name: "x", Kind: SourceClient}}, false},
		{[]Source{{ID: "../etc", Name: "x", Kind: SourceClient}}, false},
		{[]Source{{ID: "laptop-1", Name: "x", Kind: "nas"}}, false},
		{[]Source{{ID: "laptop-1", Name: "", Kind: SourceHub}}, false},
		{[]Source{{ID: "laptop-1", Name: "a\nb", Kind: SourceHub}}, false},
	} {
		d := Default("squirrel-0a1b2c3d")
		d.Target.Sources = tc.sources
		if err := d.Validate(); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc.sources, err)
		}
	}
	tg := Target{Sources: []Source{ok, {ID: "old-000000", Name: "Old", Kind: SourceClient, Revoked: true}}}
	if len(tg.Active()) != 1 || tg.Source("old-000000") == nil || tg.Source("nope") != nil {
		t.Error("Active/Source")
	}
	// A hub and target serves itself too (task 0036); the ID is reserved.
	d := Default("squirrel-0a1b2c3d")
	d.Target = tg
	if len(d.ServedSources()) != 1 || len(d.KeptSources()) != 2 || d.TargetSource(SelfSourceID) != nil {
		t.Error("a target alone has no self source")
	}
	d.Capabilities.SyncHub, d.Capabilities.BackupTarget = true, true
	if s := d.ServedSources(); len(s) != 2 || s[0].ID != SelfSourceID || s[0].Kind != SourceHub || len(d.KeptSources()) != 3 || d.TargetSource(SelfSourceID) == nil {
		t.Errorf("hub and target: %+v", s)
	}
	d.Target.Sources = append(d.Target.Sources, Source{ID: SelfSourceID, Name: "x", Kind: SourceClient})
	if d.Validate() == nil {
		t.Error("a configured source took the reserved ID")
	}
}

func TestPublicURL(t *testing.T) {
	for p, want := range map[Public]string{
		{}: "", {Name: "h.duckdns.org", DuckDNS: "h"}: "https://h.duckdns.org",
		{Name: "h.duckdns.org", DuckDNS: "h", Port: 443}:  "https://h.duckdns.org",
		{Name: "h.duckdns.org", DuckDNS: "h", Port: 8443}: "https://h.duckdns.org:8443",
	} {
		if got := p.URL(); got != want {
			t.Errorf("%+v: %q", p, got)
		}
	}
	if (Public{Port: 8443}).Check() == nil || (Public{Name: "h.duckdns.org", DuckDNS: "h", Port: 70000}).Check() == nil {
		t.Error("bad ports accepted")
	}
}

func TestSourceSecretNamesAreStorable(t *testing.T) {
	s, err := OpenSecrets(filepath.Join(t.TempDir(), "secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	id := NewSourceID("Sam's laptop")
	for _, n := range []string{SourceRESTSecret(id), SourceRepoSecret(id), DuckDNSTokenSecret} {
		if err := s.Set(n, "x"); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}

func TestBackupsValidation(t *testing.T) {
	dest := Destination{ID: "home-target-aaaaaa", Name: "Home", URL: "rest:https://t.example:8443/restic/hub-bbbbbb/", User: "hub-bbbbbb"}
	for _, tc := range []struct {
		b  Backups
		ok bool
	}{
		{Backups{}, true},
		{Backups{Time: "03:15", Destinations: []Destination{dest}}, true},
		{Backups{Time: "3am"}, false},
		{Backups{Destinations: []Destination{dest, dest}}, false},
		{Backups{Destinations: []Destination{withSettings(dest, DestSettings{Skip: []string{"folder-abcd-1234", "inbox-cccccc"}, UploadKiB: 1221})}}, true},
		{Backups{Destinations: []Destination{withSettings(dest, DestSettings{UploadKiB: -1})}}, false},
		{Backups{Destinations: []Destination{withSettings(dest, DestSettings{UploadKiB: MaxUploadKiB + 1})}}, false},
		{Backups{Destinations: []Destination{withSettings(dest, DestSettings{Skip: []string{""}})}}, false},
		{Backups{Destinations: []Destination{withSettings(dest, DestSettings{Skip: []string{"a\nb"}})}}, false},
		{Backups{Self: DestSettings{Skip: []string{"folder-x"}}}, true},
		{Backups{Self: DestSettings{UploadKiB: -5}}, false},
		{Backups{Destinations: []Destination{{ID: "x-aaaaaa", Name: "x", URL: "rest:http://t.example/restic/u/", User: "hub-bbbbbb"}}}, false},
		{Backups{Destinations: []Destination{{ID: "x-aaaaaa", Name: "x", URL: "rest:http://127.0.0.1:8085/hub-bbbbbb/", User: "hub-bbbbbb"}}}, true},
		{Backups{Destinations: []Destination{{ID: "x-aaaaaa", Name: "x", URL: "rest:https://u:p@t.example/restic/u/", User: "hub-bbbbbb"}}}, false},
		{Backups{Sets: []PathSet{{ID: "inbox-cccccc", Name: "Inbox", Path: "/srv/squirrel/data/sync/Photos/Inbox", Retention: Retention{Preset: RetentionInbox}}}}, true},
		{Backups{Sets: []PathSet{{ID: "inbox-cccccc", Name: "Inbox", Path: "relative"}}}, false},
		{Backups{Sets: []PathSet{{ID: "inbox-cccccc", Name: "Inbox", Path: "/a/../etc"}}}, false},
		{Backups{Sets: []PathSet{{ID: "inbox-cccccc", Name: "Inbox", Path: "/a", Retention: Retention{Preset: RetentionCustom}}}}, false},
		{Backups{Folders: map[string]FolderBackup{"abcd-1234": {Retention: Retention{Preset: "forever"}}}}, false},
	} {
		d := Default("squirrel-0a1b2c3d")
		d.Backups = tc.b
		if err := d.Validate(); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc.b, err)
		}
	}
}

func withSettings(d Destination, s DestSettings) Destination { d.DestSettings = s; return d }
