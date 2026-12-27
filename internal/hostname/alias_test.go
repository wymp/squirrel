package hostname

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAliasBlock(t *testing.T) {
	owner := "# the owner's\n192.168.1.5 printer.local\n"
	got := string(AliasBlock([]byte(owner), "squirrel-ab12cd34", "192.168.1.20"))
	want := owner + blockBegin + "\n192.168.1.20 squirrel-ab12cd34.local\n" + blockEnd + "\n"
	if got != want {
		t.Fatalf("added:\n%s", got)
	}
	// A new address replaces the block rather than adding another.
	again := string(AliasBlock([]byte(got), "squirrel-ab12cd34", "10.0.0.7"))
	if strings.Count(again, blockBegin) != 1 || !strings.Contains(again, "10.0.0.7 squirrel-ab12cd34.local") || strings.Contains(again, "192.168.1.20") {
		t.Errorf("replaced:\n%s", again)
	}
	if removed := string(AliasBlock([]byte(again), "squirrel-ab12cd34", "")); removed != owner {
		t.Errorf("removed:\n%q", removed)
	}
	// No final newline on the owner's last line.
	if got := string(AliasBlock([]byte("10.0.0.1 nas.local"), "squirrel-ab12cd34", "10.0.0.7")); !strings.HasPrefix(got, "10.0.0.1 nas.local\n"+blockBegin) {
		t.Errorf("no newline:\n%s", got)
	}
}

func TestPublishAlias(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "avahi")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	host, addr, reloads := "nas", "192.168.1.20", 0
	sys := AliasSystem{
		HostsFile: filepath.Join(dir, "hosts"),
		Hostname:  func() (string, error) { return host, nil },
		Addr:      func() string { return addr },
		Reload:    func() error { reloads++; return nil },
	}
	res, err := PublishAlias(sys, "squirrel-ab12cd34")
	if err != nil || !res.Changed || res.Addr != addr || reloads != 1 {
		t.Fatalf("renamed unit: %+v %v (reloads %d)", res, err, reloads)
	}
	if data, _ := os.ReadFile(sys.HostsFile); !strings.Contains(string(data), "192.168.1.20 squirrel-ab12cd34.local\n") {
		t.Errorf("hosts:\n%s", data)
	}
	// Nothing changed: no rewrite, no reload.
	if res, err := PublishAlias(sys, "squirrel-ab12cd34"); err != nil || res.Changed || reloads != 1 {
		t.Errorf("again: %+v %v (reloads %d)", res, err, reloads)
	}
	// The owner renames it back to the unit ID: avahi publishes that itself, so the alias goes.
	host = "squirrel-ab12cd34"
	if res, err := PublishAlias(sys, "squirrel-ab12cd34"); err != nil || !res.Changed || res.Skipped == "" || reloads != 2 {
		t.Errorf("named after the unit: %+v %v", res, err)
	}
	if data, _ := os.ReadFile(sys.HostsFile); len(data) != 0 {
		t.Errorf("hosts left:\n%s", data)
	}
	// No avahi: nothing to do, and no error.
	sys.HostsFile = filepath.Join(t.TempDir(), "missing", "hosts")
	if res, err := PublishAlias(sys, "squirrel-ab12cd34"); err != nil || res.Changed || res.Skipped != "avahi isn't installed" {
		t.Errorf("no avahi: %+v %v", res, err)
	}
	if _, err := PublishAlias(sys, "bad name"); err == nil {
		t.Error("accepted an invalid name")
	}
}
