package pwreset

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/auth"
)

type secrets map[string]string

func (s secrets) Set(k, v string) error { s[k] = v; return nil }

type sessions struct{ deleted int }

func (s *sessions) DeleteAll() error { s.deleted++; return nil }

func TestReset(t *testing.T) {
	boot, state := t.TempDir(), t.TempDir()
	handoff, applied := filepath.Join(state, "reset.json"), filepath.Join(state, "applied.json")
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

	// No file: nothing happens.
	if found, err := Take(boot, handoff, nil, now); found || err != nil {
		t.Fatalf("no file: %v %v", found, err)
	}
	sec, ses := secrets{}, &sessions{}
	if did, err := Apply(handoff, applied, sec, "pw", ses); did || err != nil || ses.deleted != 0 {
		t.Fatalf("nothing to apply: %v %v", did, err)
	}

	// Too short: not used, the file goes, and the error file says why.
	write(t, filepath.Join(boot, BootFile), "short\n")
	if found, err := Take(boot, handoff, nil, now); !found || err == nil {
		t.Fatalf("short: %v %v", found, err)
	}
	if _, err := os.Stat(filepath.Join(boot, BootFile)); !os.IsNotExist(err) {
		t.Error("the short password's file is still there")
	}
	if msg, _ := os.ReadFile(filepath.Join(boot, ErrorFile)); !strings.Contains(string(msg), "had 5 characters") {
		t.Errorf("error file %q", msg)
	}
	if _, err := os.Stat(handoff); !os.IsNotExist(err) {
		t.Error("a short password was handed off")
	}

	// A good one, written on Windows (a byte-order mark, CRLF, a second line): the first line is the password.
	const pw = "correct horse battery"
	write(t, filepath.Join(boot, BootFile), "\ufeff  "+pw+"  \r\nanything else\r\n")
	if found, err := Take(boot, handoff, nil, now); !found || err != nil {
		t.Fatalf("take: %v %v", found, err)
	}
	if _, err := os.Stat(filepath.Join(boot, BootFile)); !os.IsNotExist(err) {
		t.Error("the password's file is still on the boot partition")
	}
	if _, err := os.Stat(filepath.Join(boot, ErrorFile)); !os.IsNotExist(err) {
		t.Error("the old error file is still there")
	}
	if fi, err := os.Stat(handoff); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("handoff %v %v", fi, err)
	}
	if did, err := Apply(handoff, applied, sec, "pw", ses); !did || err != nil {
		t.Fatalf("apply: %v %v", did, err)
	}
	if ok, _ := auth.VerifyPassword(sec["pw"], pw); !ok || ses.deleted != 1 {
		t.Errorf("the new password doesn't work (%v), or sessions weren't ended (%d)", ok, ses.deleted)
	}
	if _, err := os.Stat(handoff); !os.IsNotExist(err) {
		t.Error("the handoff is still there")
	}
	if !LastApplied(applied).Equal(now) {
		t.Errorf("applied at %v", LastApplied(applied))
	}
	// Applied once only.
	if did, _ := Apply(handoff, applied, sec, "pw", ses); did || ses.deleted != 1 {
		t.Error("applied twice")
	}
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}
