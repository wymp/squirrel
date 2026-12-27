package restic

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestPolicyTag(t *testing.T) {
	for _, p := range []Policy{DefaultPolicy, {Within: "30d"}, {Daily: 7, Yearly: 3, Within: "2d"}} {
		got, ok, err := ParsePolicyTag(p.Tag())
		if !ok || err != nil || got != p {
			t.Errorf("%+v: %s gave %+v %v %v", p, p.Tag(), got, ok, err)
		}
		if strings.ContainsAny(p.Tag(), ", ") {
			t.Errorf("%s has a separator", p.Tag())
		}
	}
	if DefaultPolicy.Tag() != "squirrel-keep:daily-14.weekly-8.monthly-24.yearly-all" {
		t.Errorf("default: %s", DefaultPolicy.Tag())
	}
	if _, ok, err := ParsePolicyTag("squirrel-set:docs"); ok || err != nil {
		t.Errorf("a set tag: %v %v", ok, err)
	}
	for _, bad := range []string{"squirrel-keep:", "squirrel-keep:daily-0", "squirrel-keep:daily-x", "squirrel-keep:last-3", "squirrel-keep:daily-1.daily-2", "squirrel-keep:within-3", "squirrel-keep:yearly-all.yearly-1"} {
		if _, ok, err := ParsePolicyTag(bad); !ok || err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if got := (Policy{Daily: 1}).WithFloor(14); got != (Policy{Daily: 1, Within: "14d"}) {
		t.Errorf("floor: %+v", got)
	}
	if got := (Policy{Within: "30d"}).WithFloor(14); got != (Policy{Within: "30d"}) {
		t.Errorf("floor over a longer window: %+v", got)
	}
}

func TestPolicy(t *testing.T) {
	if got := DefaultPolicy.args(); !reflect.DeepEqual(got, []string{"--keep-daily", "14", "--keep-weekly", "8", "--keep-monthly", "24", "--keep-yearly", "unlimited"}) {
		t.Errorf("default: %v", got)
	}
	if got := (Policy{Within: "30d"}).args(); !reflect.DeepEqual(got, []string{"--keep-within", "30d"}) {
		t.Errorf("inbox: %v", got)
	}
	for _, p := range []Policy{{}, {Daily: -1}, {Within: "30"}, {Within: "1y"}, {Within: "-3d"}} {
		if p.Validate() == nil {
			t.Errorf("%+v accepted", p)
		}
	}
}

// fake writes a stand-in for restic that records its arguments, environment and password, and exits with code.
func fake(t *testing.T, code int, stdout string) (*Runner, string) {
	t.Helper()
	dir := t.TempDir()
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" > %[1]s/args
env > %[1]s/env
cat /dev/fd/3 > %[1]s/password
printf '%%s' '%[2]s'
echo "Fatal: something went wrong" >&2
exit %[3]d
`, dir, stdout, code)
	bin := filepath.Join(dir, "restic")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Runner{Binary: bin, CacheDir: "/cache"}, dir
}

func TestSecretsStayOffTheCommandLine(t *testing.T) {
	r, dir := fake(t, 0, `{"message_type":"summary","snapshot_id":"abc","files_new":2}`+"\n")
	t.Setenv("SOME_OTHER_SECRET", "hunter2")
	repo := Repo{Location: "rest:https://target.example/src1/", Password: "repo-pw", RESTUser: "src1", RESTPassword: "rest-pw"}
	sum, err := r.Backup(context.Background(), repo, BackupOptions{Paths: []string{"/srv/a", "-weird"}, Tags: []string{"set:docs"}, Host: "hub"})
	if err != nil || sum.SnapshotID != "abc" || sum.FilesNew != 2 {
		t.Fatalf("%+v %v", sum, err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	env, _ := os.ReadFile(filepath.Join(dir, "env"))
	pw, _ := os.ReadFile(filepath.Join(dir, "password"))
	if strings.Contains(string(args), "pw") {
		t.Errorf("a secret is on the command line: %s", args)
	}
	if want := "--repo\nrest:https://target.example/src1/\n--cache-dir\n/cache\nbackup\n"; !strings.HasPrefix(string(args), want) {
		t.Errorf("args:\n%s", args)
	}
	if !strings.HasSuffix(string(args), "--\n/srv/a\n-weird\n") {
		t.Errorf("paths aren't after --:\n%s", args)
	}
	if string(pw) != "repo-pw\n" {
		t.Errorf("password %q", pw)
	}
	for _, want := range []string{"RESTIC_REST_USERNAME=src1", "RESTIC_REST_PASSWORD=rest-pw", "RESTIC_PASSWORD_FILE=/dev/fd/3"} {
		if !strings.Contains(string(env), want) {
			t.Errorf("env lacks %s", want)
		}
	}
	if strings.Contains(string(env), "hunter2") {
		t.Error("the caller's environment leaked to restic")
	}
}

func TestExitCodes(t *testing.T) {
	repo := Repo{Location: "/r", Password: "p"}
	for code, want := range map[int]error{10: ErrNotExist, 11: ErrLocked, 12: ErrWrongPassword} {
		r, _ := fake(t, code, "")
		if err := r.Check(context.Background(), repo, ""); !errors.Is(err, want) {
			t.Errorf("exit %d: %v", code, err)
		}
	}
	r, _ := fake(t, 1, "")
	var e *Error
	if err := r.Init(context.Background(), repo); !errors.As(err, &e) || e.Code != 1 || !strings.Contains(e.Output, "something went wrong") {
		t.Errorf("exit 1: %v", err)
	}
	r, _ = fake(t, 10, "")
	if ok, err := r.Exists(context.Background(), repo); ok || err != nil {
		t.Errorf("exists on a missing repo: %v %v", ok, err)
	}
	r, _ = fake(t, 3, `{"message_type":"summary","snapshot_id":"abc"}`)
	if sum, err := r.Backup(context.Background(), repo, BackupOptions{Paths: []string{"/a"}}); !errors.Is(err, ErrIncomplete) || sum == nil {
		t.Errorf("incomplete: %v %v", sum, err)
	}
	if _, err := r.Forget(context.Background(), repo, DefaultPolicy, nil, false); err == nil {
		t.Error("forget without a set's tags ran")
	}
}

// TestReal is task 0031's "done when": a repository on the unit's own drive and one on a rest-server, both passing
// restic check. Set SQUIRREL_RESTIC and SQUIRREL_REST_SERVER to the bundled binaries.
func TestReal(t *testing.T) {
	bin, rsBin := os.Getenv("SQUIRREL_RESTIC"), os.Getenv("SQUIRREL_REST_SERVER")
	if bin == "" || rsBin == "" {
		t.Skip("set SQUIRREL_RESTIC and SQUIRREL_REST_SERVER")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dir := t.TempDir()
	r := &Runner{Binary: bin, CacheDir: filepath.Join(dir, "cache")}
	data := filepath.Join(dir, "data")
	os.MkdirAll(filepath.Join(data, "docs"), 0o755)
	os.WriteFile(filepath.Join(data, "docs", "a.txt"), []byte("hello"), 0o644)

	// rest-server, append-only with private repositories, as on a target.
	rsDir := filepath.Join(dir, "rs")
	os.MkdirAll(rsDir, 0o700)
	hash, _ := bcrypt.GenerateFromPassword([]byte("rest-pw"), bcrypt.MinCost)
	os.WriteFile(filepath.Join(rsDir, ".htpasswd"), []byte("hub1:"+string(hash)+"\nlaptop:"+string(hash)+"\n"), 0o600)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	rs := exec.Command(rsBin, "--path", rsDir, "--listen", addr, "--append-only", "--private-repos")
	if err := rs.Start(); err != nil {
		t.Fatal(err)
	}
	defer rs.Process.Kill()
	for i := 0; i < 50; i++ {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	local := Repo{Location: filepath.Join(dir, "local-repo"), Password: NewPassword()}
	remote := Repo{Location: "rest:http://" + addr + "/hub1/", Password: NewPassword(), RESTUser: "hub1", RESTPassword: "rest-pw"}
	for _, repo := range []Repo{local, remote} {
		if err := Reachable(ctx, nil, repo); !errors.Is(err, ErrNotExist) {
			t.Fatalf("%s before init: %v", repo.Location, err)
		}
		if ok, err := r.Exists(ctx, repo); ok || err != nil {
			t.Fatalf("%s exists before init: %v %v", repo.Location, ok, err)
		}
		if err := r.Init(ctx, repo); err != nil {
			t.Fatal(err)
		}
		if err := Reachable(ctx, nil, repo); err != nil {
			t.Fatalf("%s after init: %v", repo.Location, err)
		}
		sum, err := r.Backup(ctx, repo, BackupOptions{Paths: []string{filepath.Join(data, "docs")}, Tags: []string{"set:docs"}, Host: "hub"})
		if err != nil || sum.SnapshotID == "" || sum.FilesNew != 1 {
			t.Fatalf("%s backup: %+v %v", repo.Location, sum, err)
		}
		snaps, err := r.Snapshots(ctx, repo, "set:docs")
		if err != nil || len(snaps) != 1 || snaps[0].Host != "hub" {
			t.Fatalf("%s snapshots: %+v %v", repo.Location, snaps, err)
		}
		if err := r.Check(ctx, repo, "100%"); err != nil {
			t.Fatalf("%s check: %v", repo.Location, err)
		}
		if st, err := r.Stats(ctx, repo); err != nil || st.SnapshotsCount != 1 || st.TotalSize == 0 {
			t.Fatalf("%s stats: %+v %v", repo.Location, st, err)
		}
		bad := repo
		bad.Password = "wrong"
		if _, err := r.Snapshots(ctx, bad); !errors.Is(err, ErrWrongPassword) {
			t.Errorf("%s wrong password: %v", repo.Location, err)
		}
	}
	// On the drive, retention runs; through rest-server, a source can't delete anything.
	if f, err := r.Forget(ctx, local, Policy{Within: "1d"}, []string{"set:docs"}, true); err != nil || f != (Forgotten{Kept: 1}) {
		t.Errorf("forget --dry-run on the drive: %+v %v", f, err)
	}
	if f, err := r.Forget(ctx, local, Policy{Within: "1d"}, []string{"set:docs"}, false); err != nil || f != (Forgotten{Kept: 1}) {
		t.Errorf("forget on the drive: %+v %v", f, err)
	}
	if err := r.Prune(ctx, local); err != nil {
		t.Errorf("prune on the drive: %v", err)
	}
	// A second snapshot on the same day: keeping one a day must delete the first, which append-only refuses.
	os.WriteFile(filepath.Join(data, "docs", "b.txt"), []byte("more"), 0o644)
	if _, err := r.Backup(ctx, remote, BackupOptions{Paths: []string{filepath.Join(data, "docs")}, Tags: []string{"set:docs"}, Host: "hub"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Forget(ctx, remote, Policy{Daily: 1}, []string{"set:docs"}, false); err == nil {
		t.Error("forget through an append-only rest-server succeeded")
	}
	if snaps, _ := r.Snapshots(ctx, remote); len(snaps) != 2 {
		t.Errorf("a source deleted a snapshot: %d left", len(snaps))
	}
	// Another source's account can't reach this repository.
	other := remote
	other.RESTUser = "laptop"
	if err := Reachable(ctx, nil, other); err == nil || errors.Is(err, ErrUnreachable) {
		t.Errorf("another account: %v", err)
	}
	// Nothing listening: unreachable, quickly.
	gone := Repo{Location: "rest:http://127.0.0.1:1/x/", Password: "p", RESTUser: "x", RESTPassword: "y"}
	if err := Reachable(ctx, &http.Client{Timeout: 2 * time.Second}, gone); !errors.Is(err, ErrUnreachable) {
		t.Errorf("nothing listening: %v", err)
	}
}

// TestCopyReal copies a repository to another, as an offline copy does (task 0038): the copy has the same chunker
// parameters, so a second copy transfers only what's new, and the copy opens on its own. Set SQUIRREL_RESTIC.
func TestCopyReal(t *testing.T) {
	bin := os.Getenv("SQUIRREL_RESTIC")
	if bin == "" {
		t.Skip("set SQUIRREL_RESTIC")
	}
	ctx := context.Background()
	dir := t.TempDir()
	r := &Runner{Binary: bin, CacheDir: filepath.Join(dir, "cache")}
	src := Repo{Location: filepath.Join(dir, "src"), Password: "src-pw"}
	dst := Repo{Location: filepath.Join(dir, "usb", "src"), Password: "src-pw"}
	data := filepath.Join(dir, "data")
	os.MkdirAll(data, 0o755)
	big := make([]byte, 4<<20)
	for i := range big {
		big[i] = byte(i * 7 % 251)
	}
	os.WriteFile(filepath.Join(data, "big"), big, 0o644)
	if err := r.Init(ctx, src); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Backup(ctx, src, BackupOptions{Paths: []string{data}, Host: "hub"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Copy(ctx, dst, src); !errors.Is(err, ErrNotExist) {
		t.Errorf("copying to a repository that isn't there: %v", err)
	}
	if err := r.InitCopy(ctx, dst, src); err != nil {
		t.Fatal(err)
	}
	if err := r.Copy(ctx, dst, src); err != nil {
		t.Fatal(err)
	}
	size := func() int64 {
		var n int64
		filepath.Walk(filepath.Join(dst.Location, "data"), func(_ string, fi os.FileInfo, _ error) error {
			if fi != nil && !fi.IsDir() {
				n += fi.Size()
			}
			return nil
		})
		return n
	}
	first := size()
	// A small change to the big file: the second copy adds a little, not the whole file again.
	big[100] ^= 0xff
	os.WriteFile(filepath.Join(data, "big"), big, 0o644)
	if _, err := r.Backup(ctx, src, BackupOptions{Paths: []string{data}, Host: "hub"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Copy(ctx, dst, src); err != nil {
		t.Fatal(err)
	}
	if grew := size() - first; grew <= 0 || grew > 2<<20 {
		t.Errorf("the second copy added %d bytes for a one-byte change to a 4 MiB file", grew)
	}
	snaps, err := r.Snapshots(ctx, dst)
	if err != nil || len(snaps) != 2 {
		t.Fatalf("%d snapshots on the copy, %v", len(snaps), err)
	}
	if err := r.Check(ctx, dst, ""); err != nil {
		t.Errorf("the copy doesn't check out on its own: %v", err)
	}
	if err := r.Copy(ctx, dst, Repo{Location: src.Location, Password: "wrong"}); err == nil {
		t.Error("copied with the wrong source password")
	}
}
