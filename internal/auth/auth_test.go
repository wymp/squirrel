package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("hash %q", h)
	}
	if ok, err := VerifyPassword(h, "correct horse battery staple"); err != nil || !ok {
		t.Errorf("right password: %v %v", ok, err)
	}
	if ok, _ := VerifyPassword(h, "correct horse battery stapl"); ok {
		t.Error("wrong password accepted")
	}
	h2, _ := HashPassword("correct horse battery staple")
	if h == h2 {
		t.Error("no salt")
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=1,t=1,p=1$AA$AA", "$argon2id$v=19$m=99999999,t=2,p=1$AA$AA"} {
		if _, err := VerifyPassword(bad, "x"); err == nil {
			t.Errorf("%q accepted as a hash", bad)
		}
	}
}

func TestPolicy(t *testing.T) {
	for _, tc := range []struct {
		pw string
		ok bool
	}{
		{"short", false},
		{"aaaaaaaaaaaaaaaa", false},
		{"my squirrel-0a1b2c3d pw", false},
		{"umug-u5xu-49tv is my code", false},
		{"UMUG-U5XU-49TV is my code", false},
		{"walnut ceiling ferry", true},
		{"ééééééééééé1", true},
		{strings.Repeat("ab", 129), false},
	} {
		err := CheckPolicy(tc.pw, "squirrel-0a1b2c3d", "umug-u5xu-49tv")
		if (err == nil) != tc.ok {
			t.Errorf("%q: err = %v", tc.pw, err)
		}
	}
}

func TestSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	s, err := OpenSessions(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	tok, err := s.Create()
	if err != nil {
		t.Fatal(err)
	}
	if !s.Valid(tok) || s.Valid("nope") || s.Valid("") {
		t.Fatal("validity")
	}

	// Survives a restart; the file holds no usable token.
	s2, err := OpenSessions(path)
	if err != nil {
		t.Fatal(err)
	}
	s2.now = s.now
	if !s2.Valid(tok) {
		t.Error("lost on reload")
	}
	if data, _ := filepathRead(path); strings.Contains(data, tok) {
		t.Error("token stored in the clear")
	}

	// Idle timeout, kept alive by use, up to the maximum age.
	for range 20 {
		now = now.Add(20 * time.Hour)
		if now.Sub(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) > MaxAge {
			break
		}
		if !s2.Valid(tok) {
			t.Fatalf("expired at %v while in use", now)
		}
	}
	now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Add(MaxAge + time.Hour)
	if s2.Valid(tok) {
		t.Error("outlived the maximum age")
	}
	tok2, _ := s2.Create()
	now = now.Add(IdleTimeout + time.Minute)
	if s2.Valid(tok2) {
		t.Error("outlived the idle timeout")
	}

	tok3, _ := s2.Create()
	tok4, _ := s2.Create()
	s2.Delete(tok3)
	if s2.Valid(tok3) || !s2.Valid(tok4) {
		t.Error("delete")
	}
	s2.DeleteAll()
	if s2.Valid(tok4) || s2.Count() != 0 {
		t.Error("delete all")
	}
}

func filepathRead(p string) (string, error) {
	b, err := readFile(p)
	return string(b), err
}

func TestLimiter(t *testing.T) {
	l := NewLimiter()
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	for i := range 5 {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("attempt %d refused", i+1)
		}
		l.Failure("a")
	}
	ok, wait := l.Allow("a")
	if ok || wait != time.Minute {
		t.Fatalf("after 5 failures: %v %v", ok, wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Error("another client was slowed down")
	}
	now = now.Add(time.Minute)
	l.Failure("a")
	if _, wait := l.Allow("a"); wait != 2*time.Minute {
		t.Errorf("second delay %v", wait)
	}
	for range 20 {
		l.Failure("a")
	}
	if _, wait := l.Allow("a"); wait != time.Hour {
		t.Errorf("delay not capped: %v", wait)
	}
	l.Success("a")
	if ok, _ := l.Allow("a"); !ok {
		t.Error("success didn't clear")
	}

	// Many clients, a few guesses each: the global lockout.
	g := NewLimiter()
	g.now = l.now
	for i := range 51 {
		g.Failure(string(rune('A' + i)))
	}
	if ok, wait := g.Allow("fresh"); ok || wait != 15*time.Minute {
		t.Errorf("global lockout: %v %v", ok, wait)
	}
	now = now.Add(16 * time.Minute)
	if ok, _ := g.Allow("fresh"); !ok {
		t.Error("global lockout didn't end")
	}
}

var readFile = os.ReadFile
