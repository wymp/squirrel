package provision

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/unitkey"
)

var now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

func newBundle(t *testing.T) *Bundle {
	t.Helper()
	b, err := New(now, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBundleRoundTrip(t *testing.T) {
	b := newBundle(t)
	data, err := b.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Unmarshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *b {
		t.Fatalf("round trip changed the bundle")
	}
	if _, err := Unmarshal([]byte(`{"format":1,"unit_id":"squirrel-0a1b2c3d","unit_key":"bad"}`)); err == nil {
		t.Fatal("invalid bundle accepted")
	}
}

func TestNewWithOptions(t *testing.T) {
	key, _ := unitkey.Generate()
	b, err := New(now, Options{UnitID: "squirrel-0a1b2c3d", UnitKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	if b.UnitID != "squirrel-0a1b2c3d" || b.UnitKey != key.String() {
		t.Fatalf("options ignored: %+v", b)
	}
}

func TestFirstBootImportsAndErases(t *testing.T) {
	boot, state := t.TempDir(), filepath.Join(t.TempDir(), "identity")
	b := newBundle(t)
	if err := WriteToBoot(boot, b, false); err != nil {
		t.Fatal(err)
	}
	if err := WriteToBoot(boot, b, false); err == nil {
		t.Fatal("overwrote an existing bundle without force")
	}
	got, src, err := FirstBoot(boot, state, now)
	if err != nil || src != SourceImported || got.UnitKey != b.UnitKey {
		t.Fatalf("FirstBoot: %v %v %v", got, src, err)
	}
	if _, err := os.Stat(filepath.Join(boot, BundleFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("bundle left on the boot partition")
	}
	fi, err := os.Stat(state)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("state dir: %v %v", fi, err)
	}
	// Second boot: nothing changes.
	again, src, err := FirstBoot(boot, state, now)
	if err != nil || src != SourceExisting || again.UnitKey != b.UnitKey {
		t.Fatalf("second boot: %v %v", src, err)
	}
}

func TestFirstBootGeneratesAndLeavesCard(t *testing.T) {
	boot, state := t.TempDir(), t.TempDir()
	b, src, err := FirstBoot(boot, state, now)
	if err != nil || src != SourceGenerated {
		t.Fatalf("%v %v", src, err)
	}
	for _, f := range []string{CardFile, SetupCodeFile, ReadmeFile} {
		if _, err := os.Stat(filepath.Join(boot, f)); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
	if err := RemoveOwnerFiles(boot); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(boot); len(entries) != 0 {
		t.Errorf("owner files left: %v", entries)
	}
	if loaded, err := Load(filepath.Join(state, StateFile)); err != nil || loaded.UnitKey != b.UnitKey {
		t.Fatalf("state: %v", err)
	}
}

func TestFirstBootConflict(t *testing.T) {
	boot, state := t.TempDir(), t.TempDir()
	if _, _, err := FirstBoot(boot, state, now); err != nil {
		t.Fatal(err)
	}
	if err := WriteToBoot(boot, newBundle(t), false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FirstBoot(boot, state, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(boot, BundleFile)); err != nil {
		t.Fatal("conflicting bundle must be left for a person to decide")
	}
}

func TestPublicHasNoSecrets(t *testing.T) {
	b := newBundle(t)
	pub, err := b.Public()
	if err != nil {
		t.Fatal(err)
	}
	if pub.UnitID != b.UnitID || len(pub.SyncthingDeviceID) != 63 {
		t.Fatalf("%+v", pub)
	}
}
