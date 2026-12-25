package hostname

import (
	"os"
	"path/filepath"
	"testing"
)

type fakeSys struct {
	root    string
	running string
	sets    []string
}

func newSys(t *testing.T, running, etcHostname, hosts string) *fakeSys {
	t.Helper()
	f := &fakeSys{root: t.TempDir(), running: running}
	os.MkdirAll(filepath.Join(f.root, "etc"), 0o755)
	if etcHostname != "" {
		os.WriteFile(filepath.Join(f.root, "etc/hostname"), []byte(etcHostname), 0o644)
	}
	if hosts != "" {
		os.WriteFile(filepath.Join(f.root, "etc/hosts"), []byte(hosts), 0o644)
	}
	return f
}

func (f *fakeSys) sys() System {
	return System{
		Root:        f.root,
		Current:     func() (string, error) { return f.running, nil },
		SetHostname: func(n string) error { f.sets = append(f.sets, n); f.running = n; return nil },
	}
}

func (f *fakeSys) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const piHosts = "127.0.0.1\tlocalhost\n::1\t\tlocalhost ip6-localhost ip6-loopback\nff02::1\t\tip6-allnodes\n\n127.0.1.1\traspberrypi\n"

func TestRenamesStockPi(t *testing.T) {
	f := newSys(t, "raspberrypi", "raspberrypi\n", piHosts)
	changed, err := Apply(f.sys(), "squirrel-0a1b2c3d")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got := f.read(t, "etc/hostname"); got != "squirrel-0a1b2c3d\n" {
		t.Errorf("/etc/hostname = %q", got)
	}
	want := "127.0.0.1\tlocalhost\n::1\t\tlocalhost ip6-localhost ip6-loopback\nff02::1\t\tip6-allnodes\n\n127.0.1.1\tsquirrel-0a1b2c3d\n"
	if got := f.read(t, "etc/hosts"); got != want {
		t.Errorf("/etc/hosts =\n%q\nwant\n%q", got, want)
	}
	if len(f.sets) != 1 || f.sets[0] != "squirrel-0a1b2c3d" {
		t.Errorf("sethostname calls: %v", f.sets)
	}
	// Idempotent: the next boot changes nothing.
	if changed, err := Apply(f.sys(), "squirrel-0a1b2c3d"); err != nil || changed {
		t.Errorf("second run: changed=%v err=%v", changed, err)
	}
}

func TestKeepsOwnersName(t *testing.T) {
	hosts := "127.0.0.1 localhost\n127.0.1.1 garage-pi\n"
	f := newSys(t, "garage-pi", "garage-pi\n", hosts)
	if changed, err := Apply(f.sys(), "squirrel-0a1b2c3d"); err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if f.read(t, "etc/hostname") != "garage-pi\n" || f.read(t, "etc/hosts") != hosts || len(f.sets) != 0 {
		t.Error("touched an owner-chosen name")
	}
}

func TestKeepsNameSetOnlyInRunningKernel(t *testing.T) {
	// /etc/hostname is stock but the running name isn't (set by DHCP or by hand): leave it.
	f := newSys(t, "workbench", "raspberrypi\n", piHosts)
	if changed, _ := Apply(f.sys(), "squirrel-0a1b2c3d"); changed {
		t.Error("renamed a system with a chosen running name")
	}
}

func TestAddsHostsLineAndKeepsOthers(t *testing.T) {
	hosts := "127.0.0.1 localhost\n192.168.1.5 nas # mine"
	f := newSys(t, "localhost", "", hosts)
	if changed, err := Apply(f.sys(), "squirrel-0a1b2c3d"); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got, want := f.read(t, "etc/hosts"), hosts+"\n127.0.1.1\tsquirrel-0a1b2c3d\n"; got != want {
		t.Errorf("/etc/hosts = %q, want %q", got, want)
	}
}

func TestRejectsBadNames(t *testing.T) {
	f := newSys(t, "raspberrypi", "raspberrypi\n", piHosts)
	for _, n := range []string{"", "Squirrel", "-x", "x-", "a b", "a.b", "squirrel_1"} {
		if _, err := Apply(f.sys(), n); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
}
