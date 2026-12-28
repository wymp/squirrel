package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/firewall"
	"github.com/wymp/squirrel/internal/hostname"
	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/wifi"
)

type fakeRunner struct {
	mu    sync.Mutex
	calls [][]string
	out   string
	err   error
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string{name}, args...))
	return []byte(f.out), f.err
}

type harness struct {
	client *Client
	runner *fakeRunner
	env    *Env
	audit  *bytes.Buffer
	mu     *sync.Mutex
}

func (h *harness) auditLog() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.audit.String()
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *bytes.Buffer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// start serves ops (Ops(env) plus extra) to the given uids on a fresh socket.
func start(t *testing.T, uids []uint32, extra ...Op) *harness {
	t.Helper()
	dir, err := os.MkdirTemp("", "sqh") // short: socket paths are limited to 108 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h := &harness{runner: &fakeRunner{}, audit: &bytes.Buffer{}, mu: &sync.Mutex{}}
	h.env = &Env{Run: h.runner, BootDir: filepath.Join(dir, "boot"), RunDir: filepath.Join(dir, "run")}
	for _, d := range []string{h.env.BootDir, h.env.RunDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	log := slog.New(slog.NewTextHandler(lockedWriter{h.mu, h.audit}, nil))
	srv, err := NewServer(append(Ops(h.env), extra...), uids, log)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "h.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	h.client = &Client{Socket: sock}
	return h
}

func me() []uint32 { return []uint32{uint32(os.Getuid())} }

func call(t *testing.T, h *harness, op string, args, result any) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h.client.Call(ctx, op, args, result)
}

func TestPing(t *testing.T) {
	h := start(t, me())
	var res PingResult
	if err := call(t, h, "ping", nil, &res); err != nil {
		t.Fatal(err)
	}
	if res.Version == "" {
		t.Error("no version")
	}
	if log := h.auditLog(); !strings.Contains(log, "op=ping") || !strings.Contains(log, "msg=done") {
		t.Errorf("audit log missing the call:\n%s", log)
	}
}

func TestPeerNotAllowed(t *testing.T) {
	h := start(t, []uint32{uint32(os.Getuid()) + 1})
	err := call(t, h, "ping", nil, nil)
	if !IsHelperError(err) || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("err = %v, want not allowed", err)
	}
	if !strings.Contains(h.auditLog(), "uid not allowed") {
		t.Errorf("rejection not audited:\n%s", h.auditLog())
	}
}

func TestRejectsBadRequests(t *testing.T) {
	h := start(t, me())
	for _, tc := range []struct {
		name, op string
		args     any
		want     string
	}{
		{"unknown op", "shell.exec", map[string]string{"cmd": "id"}, "unknown operation"},
		{"unknown field", "service.restart", map[string]string{"unit": "squirrel-manager.service", "extra": "x"}, "unknown field"},
		{"wrong type", "service.restart", map[string]int{"unit": 3}, "bad arguments"},
		{"not ours", "service.restart", ServiceArgs{Unit: "ssh.service"}, "isn't one of squirrel's services"},
		{"the helper itself", "service.restart", ServiceArgs{Unit: "squirrel-helper.service"}, "isn't one of squirrel's services"},
		{"option injection", "service.restart", ServiceArgs{Unit: "--force"}, "isn't one of squirrel's services"},
		{"path", "service.restart", ServiceArgs{Unit: "squirrel-../../x.service"}, "isn't one of squirrel's services"},
		{"missing", "service.restart", nil, "isn't one of squirrel's services"},
		{"reboot reason", "system.reboot", RebootArgs{Reason: "x\n--force"}, "plain text"},
		{"empty reason", "system.reboot", RebootArgs{}, "plain text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := call(t, h, tc.op, tc.args, nil)
			if !IsHelperError(err) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	if len(h.runner.calls) != 0 {
		t.Errorf("rejected requests ran commands: %v", h.runner.calls)
	}
}

func TestMalformedRequest(t *testing.T) {
	h := start(t, me())
	for _, raw := range []string{"not json\n", `{"op":"ping","bogus":1}` + "\n"} {
		conn, err := net.Dial("unix", h.client.Socket)
		if err != nil {
			t.Fatal(err)
		}
		conn.Write([]byte(raw))
		var resp Response
		if err := json.NewDecoder(conn).Decode(&resp); err != nil {
			t.Fatal(err)
		}
		conn.Close()
		if resp.OK || resp.Error != "malformed request" {
			t.Errorf("%q: got %+v", raw, resp)
		}
	}
}

func TestServiceOps(t *testing.T) {
	h := start(t, me())
	if err := call(t, h, "service.restart", ServiceArgs{Unit: "squirrel-syncthing.service"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := call(t, h, "service.restart", ServiceArgs{Unit: "squirrel-restic-check@home.service"}, nil); err != nil {
		t.Fatal(err)
	}
	h.runner.out = "failed\n"
	h.runner.err = errors.New("exit status 3")
	var st ServiceStatus
	if err := call(t, h, "service.status", ServiceArgs{Unit: "squirrel-caddy.service"}, &st); err != nil {
		t.Fatal(err)
	}
	if st.State != "failed" {
		t.Errorf("state = %q", st.State)
	}
	h.runner.out, h.runner.err = "", nil
	if err := call(t, h, "service.enable", ServiceArgs{Unit: "squirrel-syncthing.service"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := call(t, h, "service.disable", ServiceArgs{Unit: "squirrel-syncthing.service"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := call(t, h, "service.reload", ServiceArgs{Unit: "squirrel-rest-server.service"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := call(t, h, "service.start", ServiceArgs{Unit: "squirrel-backup.service"}, nil); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{Systemctl, "restart", "--", "squirrel-syncthing.service"},
		{Systemctl, "restart", "--", "squirrel-restic-check@home.service"},
		{Systemctl, "is-active", "--", "squirrel-caddy.service"},
		{Systemctl, "is-enabled", "--", "squirrel-caddy.service"},
		{Systemctl, "enable", "--now", "--", "squirrel-syncthing.service"},
		{Systemctl, "disable", "--now", "--", "squirrel-syncthing.service"},
		{Systemctl, "reload", "--", "squirrel-rest-server.service"},
		{Systemctl, "start", "--no-block", "--", "squirrel-backup.service"},
	}
	if !reflect.DeepEqual(h.runner.calls, want) {
		t.Errorf("calls = %q\nwant    %q", h.runner.calls, want)
	}
}

func TestCommandFailureIsReported(t *testing.T) {
	h := start(t, me())
	h.runner.err = errors.New("Job for squirrel-caddy.service failed")
	err := call(t, h, "service.restart", ServiceArgs{Unit: "squirrel-caddy.service"}, nil)
	if !IsHelperError(err) || !strings.Contains(err.Error(), "Job for squirrel-caddy.service failed") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(h.auditLog(), "msg=failed") {
		t.Errorf("failure not audited:\n%s", h.auditLog())
	}
}

func TestReboot(t *testing.T) {
	h := start(t, me())
	var rr RebootRequired
	if err := call(t, h, "system.reboot-required", nil, &rr); err != nil || rr.Required {
		t.Fatalf("got %+v, %v; want not required", rr, err)
	}
	os.WriteFile(filepath.Join(h.env.RunDir, "reboot-required"), []byte("*** System restart required ***\n"), 0o644)
	os.WriteFile(filepath.Join(h.env.RunDir, "reboot-required.pkgs"), []byte("linux-image-rpi-v8\nlibc6\nlibc6\n"), 0o644)
	if err := call(t, h, "system.reboot-required", nil, &rr); err != nil {
		t.Fatal(err)
	}
	if !rr.Required || !reflect.DeepEqual(rr.Packages, []string{"linux-image-rpi-v8", "libc6"}) {
		t.Errorf("got %+v", rr)
	}
	if err := call(t, h, "system.reboot", RebootArgs{Reason: "updates (linux-image-rpi-v8)"}, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{Systemctl, "reboot", "--message=squirrel: updates (linux-image-rpi-v8)"}
	if got := h.runner.calls[len(h.runner.calls)-1]; !reflect.DeepEqual(got, want) {
		t.Errorf("call = %q", got)
	}
}

// withBundle gives the helper a unit identity, and returns its key's last characters and a wrong guess.
func withBundle(t *testing.T, h *harness) (suffix, wrong string) {
	t.Helper()
	h.env.IdentityDir = filepath.Join(filepath.Dir(h.env.BootDir), "identity")
	b, err := provision.New(time.Now(), provision.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := provision.SaveState(h.env.IdentityDir, b); err != nil {
		t.Fatal(err)
	}
	h.env.Storage = storage.NewPool(h.runner, h.env.IdentityDir)
	k, _ := b.Key()
	suffix, wrong = k.Suffix(KeySuffixLen), "0000"
	if suffix == wrong {
		wrong = "1111"
	}
	return suffix, wrong
}

func TestRemoveCardFiles(t *testing.T) {
	h := start(t, me())
	suffix, wrong := withBundle(t, h)
	card := filepath.Join(h.env.BootDir, "squirrel-card.html")
	other := filepath.Join(h.env.BootDir, "config.txt")
	os.WriteFile(card, []byte("<html>key</html>"), 0o600)
	os.WriteFile(other, []byte("arm_64bit=1"), 0o644)
	var st CardStatus
	if err := call(t, h, "boot.card-status", nil, &st); err != nil || !st.OnBoot {
		t.Fatalf("status %+v %v", st, err)
	}
	if err := call(t, h, "boot.remove-card-files", KeySuffixArgs{KeySuffix: wrong}, nil); err == nil {
		t.Fatal("removed the card without the key's characters")
	}
	if err := call(t, h, "boot.remove-card-files", KeySuffixArgs{KeySuffix: suffix}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(card); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("card still there: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("removed an unrelated file: %v", err)
	}
	if err := call(t, h, "boot.card-status", nil, &st); err != nil || st.OnBoot {
		t.Errorf("status after %+v %v", st, err)
	}
}

func TestRotateUnitKey(t *testing.T) {
	h := start(t, me())
	suffix, wrong := withBundle(t, h)
	before, _ := provision.Load(filepath.Join(h.env.IdentityDir, provision.StateFile))
	if err := call(t, h, "identity.rotate", KeySuffixArgs{KeySuffix: wrong}, nil); err == nil {
		t.Fatal("rotated without the key's characters")
	}
	if err := call(t, h, "identity.rotate", KeySuffixArgs{KeySuffix: suffix}, nil); err != nil {
		t.Fatal(err)
	}
	after, err := provision.Load(filepath.Join(h.env.IdentityDir, provision.StateFile))
	if err != nil {
		t.Fatal(err)
	}
	if after.UnitKey == before.UnitKey || after.UnitID != before.UnitID || after.Syncthing != before.Syncthing {
		t.Error("the key didn't change, or the unit ID or Syncthing identity did")
	}
	oldKey, _ := before.Key()
	newKey, _ := after.Key()
	if got, _ := os.ReadFile(filepath.Join(h.env.IdentityDir, storage.KeyFile)); !bytes.Equal(got, newKey.DriveKey()) {
		t.Error("the drive key isn't the new key's")
	}
	if got, _ := os.ReadFile(filepath.Join(h.env.IdentityDir, storage.PreviousKeyFile)); !bytes.Equal(got, oldKey.DriveKey()) {
		t.Error("the old drive key wasn't kept for copy drives")
	}
	text, err := os.ReadFile(filepath.Join(h.env.BootDir, provision.CardTextFile))
	if err != nil || !strings.Contains(string(text), newKey.String()) {
		t.Errorf("the new card isn't on the boot partition: %v", err)
	}
	if readme, _ := os.ReadFile(filepath.Join(h.env.BootDir, provision.ReadmeFile)); !strings.Contains(string(readme), "The old card no longer opens") {
		t.Errorf("readme %q", readme)
	}
	// The old characters no longer prove anything; the new ones do.
	if err := call(t, h, "boot.remove-card-files", KeySuffixArgs{KeySuffix: suffix}, nil); err == nil && suffix != newKey.Suffix(KeySuffixLen) {
		t.Error("the old key's characters still work")
	}
}

type secretArgs struct {
	Name, Key string
}

func (*secretArgs) Validate() error { return nil }
func (a *secretArgs) Redacted() any { return map[string]string{"name": a.Name, "key": "[redacted]"} }

func TestAuditRedactsAndPanicsAreContained(t *testing.T) {
	h := start(t, me(),
		Define("test.secret", false, func(_ context.Context, a *secretArgs) (any, error) { return a.Name, nil }),
		Define("test.panic", false, func(context.Context, *NoArgs) (any, error) { panic("boom") }),
	)
	var name string
	if err := call(t, h, "test.secret", secretArgs{Name: "drive", Key: "hunter2"}, &name); err != nil || name != "drive" {
		t.Fatalf("got %q, %v", name, err)
	}
	if log := h.auditLog(); strings.Contains(log, "hunter2") || !strings.Contains(log, "[redacted]") {
		t.Errorf("secret not redacted:\n%s", log)
	}
	if err := call(t, h, "test.panic", nil, nil); !IsHelperError(err) || !strings.Contains(err.Error(), "internal error") {
		t.Fatalf("err = %v", err)
	}
	if err := call(t, h, "ping", nil, nil); err != nil {
		t.Fatalf("helper down after a panic: %v", err)
	}
}

func TestExclusiveOpsRunOneAtATime(t *testing.T) {
	var mu sync.Mutex
	running, most := 0, 0
	slow := func(context.Context, *NoArgs) (any, error) {
		mu.Lock()
		running++
		most = max(most, running)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		return nil, nil
	}
	h := start(t, me(), Define("test.slow", true, slow))
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := call(t, h, "test.slow", nil, nil); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if most != 1 {
		t.Errorf("%d exclusive operations ran at once", most)
	}
}

func TestNewServerRejectsDuplicates(t *testing.T) {
	op := Define("x", false, func(context.Context, *NoArgs) (any, error) { return nil, nil })
	if _, err := NewServer([]Op{op, op}, nil, slog.Default()); err == nil {
		t.Error("duplicate operation accepted")
	}
}

func TestClientContext(t *testing.T) {
	h := start(t, me(), Define("test.hang", false, func(ctx context.Context, _ *NoArgs) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := h.client.Call(ctx, "test.hang", nil, nil)
	if err == nil || IsHelperError(err) {
		t.Fatalf("err = %v, want a context error", err)
	}
	if err := (&Client{Socket: filepath.Join(t.TempDir(), "none.sock")}).Call(context.Background(), "ping", nil, nil); err == nil {
		t.Error("no error without a helper")
	}
}

func TestExecRunner(t *testing.T) {
	if _, err := (ExecRunner{}).Run(context.Background(), "systemctl", "status"); err == nil {
		t.Error("relative path accepted")
	}
	out, err := (ExecRunner{}).Run(context.Background(), "/bin/sh", "-c", "echo $PATH; echo oops >&2; exit 3")
	if err == nil || !strings.Contains(err.Error(), "oops") {
		t.Errorf("err = %v, want the command's output in the error", err)
	}
	if !strings.HasPrefix(string(out), "/usr/sbin:/usr/bin") {
		t.Errorf("environment not minimal: %q", out)
	}
}

func TestCheckSetupCode(t *testing.T) {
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
	code := k.SetupCode()
	wrong := code[:len(code)-1] + "x"
	if strings.HasSuffix(code, "x") {
		wrong = code[:len(code)-1] + "y"
	}

	for _, tc := range []struct {
		in string
		ok bool
	}{
		{code, true},
		{strings.ToUpper(code), true},
		{strings.ReplaceAll(code, "-", ""), true},
		{" " + strings.ReplaceAll(code, "-", " ") + " ", true},
		{wrong, false},
	} {
		var res SetupCodeResult
		if err := call(t, h, "identity.check-setup-code", SetupCodeArgs{Code: tc.in}, &res); err != nil {
			t.Fatal(err)
		}
		if res.OK != tc.ok {
			t.Errorf("%q: ok = %v", tc.in, res.OK)
		}
	}
	if strings.Contains(h.auditLog(), code) || strings.Contains(h.auditLog(), strings.ReplaceAll(code, "-", "")) {
		t.Error("setup code in the audit log")
	}
}

func TestStoragePrepareNeedsTheKey(t *testing.T) {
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
	h.env.Storage = storage.NewPool(h.runner, h.env.IdentityDir)
	h.runner.out = `{"blockdevices": []}`
	suffix := k.Suffix(KeySuffixLen)
	wrong := "0000"
	if suffix == wrong {
		wrong = "1111"
	}
	for _, tc := range []struct {
		args PrepareArgs
		want string
	}{
		{PrepareArgs{Device: "/dev/sda", KeySuffix: wrong}, "aren't the last characters"},
		{PrepareArgs{Device: "/dev/sda", KeySuffix: "12"}, "last 4 characters"},
		{PrepareArgs{Device: "/dev/../etc", KeySuffix: suffix}, "isn't a drive"},
		// The right characters get as far as the drive listing, which has no such drive.
		{PrepareArgs{Device: "/dev/sda", KeySuffix: strings.ToLower(suffix)}, "no drive at /dev/sda"},
	} {
		if err := call(t, h, "storage.prepare", tc.args, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v", tc.args, err)
		}
	}
	if strings.Contains(h.auditLog(), suffix) {
		t.Error("the key's characters in the audit log")
	}
}

func TestUpdatesStatus(t *testing.T) {
	dir := t.TempDir()
	apt := filepath.Join(dir, "periodic")
	os.MkdirAll(apt, 0o755)
	os.WriteFile(filepath.Join(apt, "update-success-stamp"), nil, 0o644)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(filepath.Join(apt, "update-success-stamp"), old, old)
	log := filepath.Join(dir, "unattended-upgrades.log")
	os.WriteFile(log, []byte(`2026-12-24 06:25:01,100 INFO Starting unattended upgrades script
2026-12-24 06:25:09,200 ERROR an old error
2026-12-25 06:31:02,300 INFO Starting unattended upgrades script
2026-12-25 06:31:03,400 INFO Allowed origins are: origin=Debian
2026-12-25 06:31:40,500 ERROR Installing the upgrades failed!
2026-12-25 06:31:40,600 ERROR error message: installArchives() failed
`), 0o640)
	u := updatesStatus(apt, log)
	if u.LastCheck.IsZero() || time.Since(u.LastCheck) < 47*time.Hour || !u.LastUpgrade.IsZero() {
		t.Errorf("stamps %+v", u)
	}
	if len(u.Errors) != 2 || u.Errors[0] != "Installing the upgrades failed!" || u.LastRun.Local().Format("2006-01-02 15:04") != "2026-12-25 06:31" {
		t.Errorf("last run %+v", u)
	}
	if u := updatesStatus(filepath.Join(dir, "none"), filepath.Join(dir, "none.log")); !u.LastCheck.IsZero() || u.Errors != nil {
		t.Errorf("nothing there: %+v", u)
	}
}

func TestSSHKeys(t *testing.T) {
	h := start(t, me())
	home := t.TempDir()
	h.env.Passwd = filepath.Join(t.TempDir(), "passwd")
	// The login user is the test's own, so chown works unprivileged.
	os.WriteFile(h.env.Passwd, []byte(fmt.Sprintf("root:x:0:0:root:/root:/bin/bash\nowner:x:%d:%d::%s:/bin/bash\n", max(os.Getuid(), 1000), os.Getgid(), home)), 0o644)
	if os.Getuid() < 1000 {
		t.Skip("needs a test user with uid 1000 or more")
	}
	const pub = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOSxTIqgIcaHYb3T+L6h4jS2695YHn9fAXXyYn81N5su owner@laptop"
	if err := call(t, h, "ssh.add-key", SSHKeyArgs{Key: "ssh-ed25519 nope"}, nil); err == nil {
		t.Error("added a damaged key")
	}
	var added SSHKeyAdded
	if err := call(t, h, "ssh.add-key", SSHKeyArgs{Key: pub}, &added); err != nil || !added.Added || added.User != "owner" {
		t.Fatalf("add: %+v %v", added, err)
	}
	var keys SSHKeys
	if err := call(t, h, "ssh.keys", nil, &keys); err != nil || keys.User != "owner" || len(keys.Keys) != 1 || keys.Keys[0].Comment != "owner@laptop" {
		t.Errorf("keys %+v %v", keys, err)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys")); string(data) != pub+"\n" {
		t.Errorf("authorized_keys %q", data)
	}
}

func TestFirewallApply(t *testing.T) {
	h := start(t, me())
	h.env.FirewallFile = filepath.Join(t.TempDir(), "firewall.nft")
	var r FirewallResult
	if err := call(t, h, "firewall.apply", FirewallArgs{Hub: false}, &r); err != nil || !r.Loaded {
		t.Fatalf("apply: %+v %v", r, err)
	}
	if got := h.runner.calls[len(h.runner.calls)-1]; !reflect.DeepEqual(got, []string{firewall.Nft, "-f", h.env.FirewallFile}) {
		t.Errorf("ran %q", got)
	}
	if data, _ := os.ReadFile(h.env.FirewallFile); !strings.Contains(string(data), "udp dport { 21027, 22000 } drop") {
		t.Errorf("rules:\n%s", data)
	}
	// Unchanged and still loaded (nft list succeeds): nothing to do.
	if err := call(t, h, "firewall.apply", FirewallArgs{Hub: false}, &r); err != nil || r.Loaded {
		t.Errorf("again: %+v %v", r, err)
	}
}

func TestMDNSAlias(t *testing.T) {
	h := start(t, me())
	dir := t.TempDir()
	h.env.PublicFile = filepath.Join(dir, "unit.json")
	if err := os.WriteFile(h.env.PublicFile, []byte(`{"unit_id":"squirrel-ab12cd34"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h.env.Alias = &hostname.AliasSystem{
		HostsFile: filepath.Join(dir, "hosts"),
		Hostname:  func() (string, error) { return "nas", nil },
		Addr:      func() string { return "192.168.1.20" },
		Reload:    func() error { return nil },
	}
	var r hostname.AliasResult
	if err := call(t, h, "mdns.alias", NoArgs{}, &r); err != nil || !r.Changed || r.Name != "squirrel-ab12cd34" {
		t.Fatalf("alias: %+v %v", r, err)
	}
	if data, _ := os.ReadFile(h.env.Alias.HostsFile); !strings.Contains(string(data), "192.168.1.20 squirrel-ab12cd34.local") {
		t.Errorf("hosts:\n%s", data)
	}
}

func TestWiFiOps(t *testing.T) {
	h := start(t, me())
	withBundle(t, h)
	dir := t.TempDir()
	devices := "wlan0:wifi:disconnected:\n"
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		a := strings.Join(args, " ")
		switch {
		case strings.Contains(a, "device status"):
			return []byte(devices), nil
		case strings.Contains(a, "connection up "+wifi.SetupProfile):
			devices = "wlan0:wifi:connected:" + wifi.SetupProfile + "\n"
		case strings.Contains(a, "connection up "+wifi.ClientProfile):
			devices = "wlan0:wifi:connected:" + wifi.ClientProfile + "\n"
		}
		return nil, nil
	}
	h.env.WiFi = &wifi.System{Run: run, ProfilesDir: filepath.Join(dir, "profiles"), DnsmasqDir: filepath.Join(dir, "dnsmasq")}
	if err := call(t, h, "wifi.setup-network", SetupNetworkArgs{On: true}, nil); err != nil {
		t.Fatal(err)
	}
	b, _ := provision.Load(filepath.Join(h.env.IdentityDir, provision.StateFile))
	k, _ := b.Key()
	profile, _ := os.ReadFile(filepath.Join(dir, "profiles", wifi.SetupProfile+".nmconnection"))
	if !strings.Contains(string(profile), "psk="+k.SetupCode()+"\n") {
		t.Errorf("the setup network doesn't use the setup code:\n%s", profile)
	}
	var st WiFiStatus
	if err := call(t, h, "wifi.status", NoArgs{}, &st); err != nil || !st.SetupNetwork {
		t.Errorf("status: %+v %v", st, err)
	}
	var r wifi.JoinResult
	if err := call(t, h, "wifi.join", WiFiJoinArgs{Choice: wifi.Choice{SSID: "Home", Password: "correct horse"}}, &r); err != nil || !r.Joined {
		t.Fatalf("join: %+v %v", r, err)
	}
	if err := call(t, h, "wifi.status", NoArgs{}, &st); err != nil || st.Client != wifi.ClientProfile || st.Saved != "Home" {
		t.Errorf("after joining: %+v %v", st, err)
	}
	if log := h.auditLog(); strings.Contains(log, "correct horse") || strings.Contains(log, k.SetupCode()) {
		t.Errorf("a secret is in the audit log:\n%s", log)
	}
	if log := h.auditLog(); strings.Contains(log, "op=wifi.status") || !strings.Contains(log, "op=wifi.join") {
		t.Errorf("the status poll should be quiet, the join audited:\n%s", log)
	}
	if err := call(t, h, "wifi.join", WiFiJoinArgs{Choice: wifi.Choice{SSID: "Home", Password: "short"}}, nil); err == nil {
		t.Error("a 5-character password was accepted")
	}
}
