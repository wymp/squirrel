package helper

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/provision"
)

func TestFactoryReset(t *testing.T) {
	defer func(d time.Duration) { ResetDelay = d }(ResetDelay)
	ResetDelay = 0
	root := t.TempDir()
	for _, f := range []string{"manager/config.json", "manager/secrets.json", "syncthing/config.xml", "syncthing/index-v0.14.0.db/x",
		"backup/history.jsonl", "restore/status.json", "identity/bundle.json", "caddy/certificates/x", "unit.json", "rollback.json"} {
		os.MkdirAll(filepath.Join(root, filepath.Dir(f)), 0o750)
		os.WriteFile(filepath.Join(root, f), []byte("x"), 0o600)
	}
	run := &fakeRunner{}
	if err := FactoryReset(context.Background(), run, nil, root, true); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"manager/config.json", "manager/secrets.json", "syncthing/config.xml", "syncthing/index-v0.14.0.db", "backup/history.jsonl", "restore/status.json"} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is still there", gone)
		}
	}
	for _, kept := range []string{"manager", "syncthing", "identity/bundle.json", "caddy/certificates/x", "unit.json", "rollback.json"} {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Errorf("%s went", kept)
		}
	}
	if len(run.calls) != len(ResetServices)+1 {
		t.Fatalf("calls: %v", run.calls)
	}
	if !reflect.DeepEqual(run.calls[0], []string{Systemctl, "stop", "--", "squirrel-manager.service"}) {
		t.Errorf("the manager isn't stopped first: %v", run.calls[0])
	}
	if last := run.calls[len(run.calls)-1]; !reflect.DeepEqual(last, []string{Systemctl, "start", "--no-block", "--", "squirrel-manager.service"}) {
		t.Errorf("the manager isn't started at the end: %v", last)
	}
}

func TestFactoryResetOp(t *testing.T) {
	h := start(t, me())
	h.env.IdentityDir = filepath.Join(filepath.Dir(h.env.BootDir), "identity")
	b, err := provision.New(time.Now(), provision.Options{})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := b.Marshal()
	os.MkdirAll(h.env.IdentityDir, 0o700)
	os.WriteFile(filepath.Join(h.env.IdentityDir, provision.StateFile), data, 0o600)
	k, _ := b.Key()
	suffix := k.Suffix(KeySuffixLen)
	wrong := "0000"
	if suffix == wrong {
		wrong = "1111"
	}
	for _, a := range []ResetArgs{{KeySuffix: wrong}, {KeySuffix: "12"}} {
		if err := call(t, h, "system.factory-reset", a, nil); err == nil {
			t.Errorf("%+v accepted", a)
		}
	}
	if len(h.runner.calls) != 0 {
		t.Fatalf("ran: %v", h.runner.calls)
	}
	if err := call(t, h, "system.factory-reset", ResetArgs{KeySuffix: suffix, Erase: true}, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"/usr/bin/systemd-run", "--unit", ResetUnit, "--quiet", "--no-block", "--", Helper, "factory-reset", "--erase"}
	if len(h.runner.calls) != 1 || !reflect.DeepEqual(h.runner.calls[0], want) {
		t.Errorf("calls: %v", h.runner.calls)
	}
	if strings.Contains(h.auditLog(), suffix) {
		t.Error("the key's characters in the audit log")
	}
}
