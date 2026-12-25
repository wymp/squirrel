package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/unitkey"
)

func TestWriteThenReprovision(t *testing.T) {
	boot, out := t.TempDir(), t.TempDir()
	record := filepath.Join(out, "units.jsonl")
	var stdout bytes.Buffer
	if err := run([]string{"write", "--boot", boot, "--out", out, "--public-record", record}, nil, &stdout, &stdout); err != nil {
		t.Fatal(err)
	}
	b, err := provision.Load(filepath.Join(boot, provision.BundleFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout.String(), b.UnitKey) {
		t.Error("the unit key must not be printed")
	}
	rec, _ := os.ReadFile(record)
	if !strings.Contains(string(rec), string(b.UnitID)) || strings.Contains(string(rec), b.UnitKey) {
		t.Errorf("public record wrong: %s", rec)
	}
	for _, suffix := range []string{"-card.html", "-card.txt"} {
		if _, err := os.Stat(filepath.Join(out, string(b.UnitID)+suffix)); err != nil {
			t.Error(err)
		}
	}

	// A replacement unit, provisioned from the card.
	boot2 := t.TempDir()
	err = run([]string{"write", "--boot", boot2, "--out", out, "--unit-id", string(b.UnitID), "--unit-key", "-"},
		strings.NewReader(strings.ToLower(b.UnitKey)+"\n"), &stdout, &stdout)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := provision.Load(filepath.Join(boot2, provision.BundleFile))
	if err != nil {
		t.Fatal(err)
	}
	if b2.UnitID != b.UnitID || b2.UnitKey != b.UnitKey {
		t.Error("replacement didn't keep the unit ID and key")
	}
}

func TestDriveKey(t *testing.T) {
	k, _ := unitkey.Generate()
	var out bytes.Buffer
	if err := run([]string{"drive-key"}, strings.NewReader(k.String()+"\n"), &out, &out); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), k.DriveKey()) {
		t.Error("wrong drive key")
	}
	if err := run([]string{"drive-key"}, strings.NewReader("not-a-key\n"), &out, &out); err == nil {
		t.Error("bad key accepted")
	}
}

func TestRejectsKeyOnCommandLine(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"write", "--boot", t.TempDir(), "--unit-id", "squirrel-0a1b2c3d", "--unit-key", "ABCD"}, nil, &out, &out); err == nil {
		t.Error("accepted a unit key on the command line")
	}
}
