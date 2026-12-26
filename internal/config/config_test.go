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
	} {
		d := Default("squirrel-0a1b2c3d")
		d.Public = tc.p
		if err := d.Validate(); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc.p, err)
		}
	}
}
