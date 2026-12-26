package target

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/restic"
)

type fakeServices struct {
	active, enabled bool
	calls           []string
	onReload        func()
}

func (f *fakeServices) State(context.Context, string) (bool, bool, error) {
	return f.active, f.enabled, nil
}
func (f *fakeServices) SetEnabled(_ context.Context, _ string, on bool) error {
	f.active, f.enabled = on, on
	f.calls = append(f.calls, map[bool]string{true: "enable", false: "disable"}[on])
	if f.onReload != nil && on {
		f.onReload()
	}
	return nil
}
func (f *fakeServices) Reload(context.Context, string) error {
	f.calls = append(f.calls, "reload")
	if f.onReload != nil {
		f.onReload()
	}
	return nil
}

type mapSecrets map[string]string

func (m mapSecrets) Get(n string) (string, bool) { v, ok := m[n]; return v, ok }
func (m mapSecrets) Set(n, v string) error       { m[n] = v; return nil }

func TestAccountsFile(t *testing.T) {
	secrets := mapSecrets{}
	r := &Reconciler{Secrets: secrets, AuthFile: filepath.Join(t.TempDir(), "htpasswd"), HashCost: 4}
	srcs := []config.Source{{ID: "laptop-aaaaaa"}, {ID: "hub-bbbbbb"}}
	for _, s := range srcs {
		EnsureSecrets(secrets, s.ID)
	}
	if changed, err := r.writeAccounts(srcs); !changed || err != nil {
		t.Fatal(changed, err)
	}
	first, _ := os.ReadFile(r.AuthFile)
	if lines := strings.Split(strings.TrimSpace(string(first)), "\n"); len(lines) != 2 || !strings.HasPrefix(lines[0], "hub-bbbbbb:$2") {
		t.Fatalf("file:\n%s", first)
	}
	if fi, _ := os.Stat(r.AuthFile); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if changed, _ := r.writeAccounts(srcs); changed {
		t.Error("rewritten with nothing changed")
	}
	// A new password for one source changes only its line.
	secrets.Set(config.SourceRESTSecret("laptop-aaaaaa"), "new")
	if changed, _ := r.writeAccounts(srcs); !changed {
		t.Error("a new password wasn't written")
	}
	second, _ := os.ReadFile(r.AuthFile)
	if strings.Split(string(first), "\n")[0] != strings.Split(string(second), "\n")[0] {
		t.Error("an unchanged account's hash was replaced")
	}
	// No sources: an empty file, so rest-server lets no one in.
	if changed, _ := r.writeAccounts(nil); !changed {
		t.Error("empty")
	}
	if data, _ := os.ReadFile(r.AuthFile); len(data) != 0 {
		t.Errorf("not empty: %q", data)
	}
}

func TestOffStopsIt(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	svc := &fakeServices{active: true, enabled: true}
	r := &Reconciler{Config: func() *config.Document { return doc }, Secrets: mapSecrets{}, Services: svc}
	out, err := r.Reconcile(context.Background())
	if err != nil || !out.Changed || strings.Join(svc.calls, ",") != "disable" {
		t.Fatalf("%+v %v %v", out, err, svc.calls)
	}
	if out, _ := r.Reconcile(context.Background()); out.Changed {
		t.Error("changed again")
	}
}

// TestReal runs the reconciler against the real rest-server and restic: sources added, repositories created through
// rest-server, a revoked source locked out. Set SQUIRREL_RESTIC and SQUIRREL_REST_SERVER.
func TestReal(t *testing.T) {
	bin, rsBin := os.Getenv("SQUIRREL_RESTIC"), os.Getenv("SQUIRREL_REST_SERVER")
	if bin == "" || rsBin == "" {
		t.Skip("set SQUIRREL_RESTIC and SQUIRREL_REST_SERVER")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dir := t.TempDir()
	auth := filepath.Join(dir, "htpasswd")
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	var rs *exec.Cmd
	svc := &fakeServices{}
	svc.onReload = func() {
		if rs == nil {
			rs = exec.Command(rsBin, "--path", filepath.Join(dir, "data"), "--listen", addr, "--append-only", "--private-repos", "--htpasswd-file", auth)
			if err := rs.Start(); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 50; i++ {
				if c, err := net.Dial("tcp", addr); err == nil {
					c.Close()
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
			return
		}
		rs.Process.Signal(syscall.SIGHUP)
	}
	defer func() {
		if rs != nil {
			rs.Process.Kill()
		}
	}()
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Capabilities.BackupTarget = true
	doc.Target.Sources = []config.Source{{ID: "laptop-aaaaaa", Name: "Laptop", Kind: config.SourceClient}, {ID: "hub-bbbbbb", Name: "Hub", Kind: config.SourceHub}}
	secrets := mapSecrets{}
	r := &Reconciler{
		Config: func() *config.Document { return doc }, Secrets: secrets, Services: svc, AuthFile: auth,
		URL: "http://" + addr, HashCost: 4, Restic: &restic.Runner{Binary: bin, CacheDir: filepath.Join(dir, "cache")},
	}
	out, err := r.Reconcile(ctx)
	if err != nil || !strings.Contains(out.Message, "2 new repositories") {
		t.Fatalf("first: %+v %v", out, err)
	}
	if st := r.Status()["laptop-aaaaaa"]; !st.Ready || st.Snapshots != 0 || st.Err != "" {
		t.Errorf("status %+v", st)
	}
	if out, err := r.Reconcile(ctx); err != nil || out.Changed {
		t.Fatalf("second: %+v %v", out, err)
	}

	// The laptop backs up as a plain restic client would.
	data := filepath.Join(dir, "home")
	os.MkdirAll(data, 0o755)
	os.WriteFile(filepath.Join(data, "f"), []byte("x"), 0o644)
	laptop := Repo(secrets, "http://"+addr, "laptop-aaaaaa")
	if _, err := r.Restic.Backup(ctx, laptop, restic.BackupOptions{Paths: []string{data}}); err != nil {
		t.Fatal(err)
	}
	r.Reconcile(ctx)
	if st := r.Status()["laptop-aaaaaa"]; st.Snapshots != 1 || st.Last.IsZero() {
		t.Errorf("after a backup: %+v", st)
	}

	// Revoked: the account is gone at once; the repository stays.
	doc.Target.Sources[0].Revoked = true
	if out, err := r.Reconcile(ctx); err != nil || !strings.Contains(out.Message, "accounts updated") {
		t.Fatalf("revoke: %+v %v", out, err)
	}
	if err := restic.Reachable(ctx, nil, laptop); err == nil {
		t.Error("a revoked source still connects")
	}
	if _, err := os.Stat(filepath.Join(dir, "data", "laptop-aaaaaa", "config")); err != nil {
		t.Errorf("the revoked source's repository: %v", err)
	}
}
