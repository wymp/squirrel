package rollback

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeSystem struct {
	version    string
	health     Health
	installed  []string
	installErr error
	// seen is the recorded rollback at the moment of installing, from stateFile.
	stateFile string
	seen      *Event
}

func (f *fakeSystem) Installed(context.Context) (string, error) { return f.version, nil }
func (f *fakeSystem) Health(context.Context) Health             { return f.health }
func (f *fakeSystem) Install(_ context.Context, v string) error {
	if f.installErr != nil {
		return f.installErr
	}
	if st, err := Load(f.stateFile); err == nil {
		f.seen = st.RolledBack
	}
	f.installed = append(f.installed, v)
	f.version = v
	return nil
}

func checker(t *testing.T, sys *fakeSystem, now *time.Time) *Checker {
	dir := t.TempDir()
	return &Checker{System: sys, StateFile: filepath.Join(dir, "rollback.json"), PinFile: filepath.Join(dir, "prefs", "squirrel-rollback"),
		Grace: Grace, Settle: Settle, Now: func() time.Time { return *now }}
}

func check(t *testing.T, c *Checker, want string) {
	t.Helper()
	msg, err := c.Check(context.Background())
	if err != nil || !strings.Contains(msg, want) {
		t.Fatalf("got %q, %v; want %q", msg, err, want)
	}
}

func TestRollback(t *testing.T) {
	now := time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC)
	// A drive is missing under 0.2.0: the storage reconciler fails, which isn't the new version's fault.
	sys := &fakeSystem{version: "0.2.0", health: Health{Passes: 3, Failing: []string{"storage"}}}
	c := checker(t, sys, &now)
	sys.stateFile = c.StateFile
	check(t, c, "0.2.0 is the baseline")
	check(t, c, "0.2.0 is the last good version")

	// 0.3.0 works: watched until it has run Settle, then it's the last good version.
	sys.version = "0.3.0"
	check(t, c, "looks healthy")
	now = now.Add(Settle)
	check(t, c, "0.3.0 works")
	if st, _ := Load(c.StateFile); st.LastGood != "0.3.0" || st.Candidate != "" {
		t.Errorf("state %+v", st)
	}

	// 0.4.0 breaks the manager: nothing happens within the grace period, then it's rolled back and pinned.
	sys.version, sys.health = "0.4.0", Health{Err: errors.New("connection refused")}
	check(t, c, "isn't healthy yet")
	now = now.Add(Grace - time.Second)
	check(t, c, "1s left")
	now = now.Add(time.Second)
	check(t, c, "rolled back to 0.3.0")
	if len(sys.installed) != 1 || sys.installed[0] != "0.3.0" {
		t.Errorf("installed %v", sys.installed)
	}
	if sys.seen == nil || sys.seen.From != "0.4.0" {
		t.Errorf("the rollback wasn't recorded before reinstalling: %+v", sys.seen)
	}
	pins, _ := os.ReadFile(c.PinFile)
	if !strings.Contains(string(pins), "Package: squirrel\nPin: version 0.4.0\nPin-Priority: -1\n") {
		t.Errorf("pins:\n%s", pins)
	}
	st, _ := Load(c.StateFile)
	if st.RolledBack == nil || st.RolledBack.From != "0.4.0" || st.RolledBack.To != "0.3.0" || !strings.Contains(st.RolledBack.Reason, "connection refused") {
		t.Errorf("event %+v", st.RolledBack)
	}
	sys.health = Health{Passes: 1, Failing: []string{"storage"}}
	check(t, c, "0.3.0 is the last good version")

	// 0.5.0 makes a reconciler fail that didn't before: rolled back too, and both bad versions stay pinned.
	sys.version, sys.health = "0.5.0", Health{Passes: 9, Failing: []string{"caddy", "storage"}}
	check(t, c, "failing: caddy")
	now = now.Add(Grace)
	check(t, c, "rolled back to 0.3.0")
	pins, _ = os.ReadFile(c.PinFile)
	if !strings.Contains(string(pins), "version 0.4.0") || !strings.Contains(string(pins), "version 0.5.0") {
		t.Errorf("pins:\n%s", pins)
	}
}

func TestRollbackEdges(t *testing.T) {
	now := time.Date(2026, 12, 27, 4, 0, 0, 0, time.UTC)
	// No baseline from a version that isn't healthy.
	sys := &fakeSystem{version: "0.2.0", health: Health{Err: errors.New("down")}}
	c := checker(t, sys, &now)
	check(t, c, "no baseline")
	if st, _ := Load(c.StateFile); st.LastGood != "" {
		t.Errorf("baseline from a broken version: %+v", st)
	}
	// A manager that hasn't finished a pass isn't healthy.
	sys.health = Health{}
	check(t, c, "0.2.0 is the baseline")
	sys.version = "0.3.0"
	check(t, c, "hasn't finished a pass")
	// Reinstalling fails (apt busy, offline): reported, and tried again next time.
	sys.installErr = errors.New("could not get lock")
	now = now.Add(Grace)
	if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "reinstalling 0.2.0 failed") {
		t.Errorf("install failure: %v", err)
	}
	if st, _ := Load(c.StateFile); st.RolledBack != nil {
		t.Errorf("a failed rollback is recorded: %+v", st.RolledBack)
	}
	sys.installErr = nil
	check(t, c, "rolled back to 0.2.0")
	// Only the latest few bad versions stay pinned.
	st, _ := Load(c.StateFile)
	st.Pinned = []string{"a", "b", "c", "d", "e"}
	c.save(st)
	sys.version, sys.health = "0.9.0", Health{Err: errors.New("down")}
	check(t, c, "isn't healthy yet")
	now = now.Add(Grace)
	check(t, c, "rolled back")
	if st, _ := Load(c.StateFile); strings.Join(st.Pinned, " ") != "b c d e 0.9.0" {
		t.Errorf("pinned %v", st.Pinned)
	}
}

type fakeRun map[string]string

func (f fakeRun) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := strings.Join(append([]string{name}, args...), " ")
	for prefix, out := range f {
		if strings.HasPrefix(cmd, prefix) {
			return []byte(out), nil
		}
	}
	return nil, errors.New("unexpected " + cmd)
}

func TestUnitHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"status":"ok","passes":4,"reconcilers":{"storage":{"Err":"a drive is missing"},"caddy":{"Message":"ok","Err":""},"alerts":{"Err":"x"}}}`))
	}))
	defer srv.Close()
	u := &Unit{Run: fakeRun{"/usr/bin/systemctl is-active": "active\n", "/usr/bin/dpkg-query": "0.3.0"}, HealthURL: srv.URL, Client: srv.Client()}
	h := u.Health(context.Background())
	if h.Err != nil || h.Passes != 4 || strings.Join(h.Failing, " ") != "alerts storage" {
		t.Errorf("health %+v", h)
	}
	if v, err := u.Installed(context.Background()); v != "0.3.0" || err != nil {
		t.Errorf("installed %q %v", v, err)
	}
	u.Run = fakeRun{"/usr/bin/systemctl is-active": "failed\n"}
	if h := u.Health(context.Background()); h.Err == nil || !strings.Contains(h.Err.Error(), "failed") {
		t.Errorf("manager down: %+v", h)
	}
}
