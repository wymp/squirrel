package maintain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/restic"
)

func snap(t time.Time, tags ...string) restic.Snapshot {
	return restic.Snapshot{Time: t, Host: "hub", Paths: []string{"/p"}, Tags: tags}
}

func TestPolicies(t *testing.T) {
	now := time.Now()
	got := Policies([]restic.Snapshot{
		snap(now.Add(-3*time.Hour), "squirrel-set:a", "squirrel-keep:daily-3"),
		snap(now.Add(-1*time.Hour), "squirrel-set:a", "squirrel-keep:daily-5"), // newest decides
		snap(now, "squirrel-set:a"),                             // untagged: older ones decide
		snap(now, "squirrel-set:b", "squirrel-keep:nonsense-1"), // malformed: ignored
		snap(now, "squirrel-set:c", "squirrel-keep:within-30d"),
		snap(now, "laptop"), // not a hub set: no retention
	})
	want := []SetPolicy{
		{Tag: "squirrel-set:a", Policy: restic.Policy{Daily: 5}},
		{Tag: "squirrel-set:b", Policy: restic.DefaultPolicy},
		{Tag: "squirrel-set:c", Policy: restic.Policy{Within: "30d"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

type fakeServices struct {
	mu      sync.Mutex
	started []string
}

func (f *fakeServices) Start(_ context.Context, unit string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, unit)
	return nil
}

type secrets map[string]string

func (s secrets) Get(n string) (string, bool) { v, ok := s[n]; return v, ok }

func TestReconciler(t *testing.T) {
	dir := t.TempDir()
	doc := &config.Document{Capabilities: config.Capabilities{BackupTarget: true}}
	doc.Target.Sources = []config.Source{
		{ID: "laptop-aaaaaa", Name: "Laptop", Kind: config.SourceClient, Retention: config.Retention{Preset: config.RetentionInbox}},
		{ID: "hub-bbbbbb", Name: "Hub", Kind: config.SourceHub, Revoked: true},
		{ID: "new-cccccc", Name: "No password yet", Kind: config.SourceClient},
	}
	sec := secrets{config.SourceRepoSecret("laptop-aaaaaa"): "pw1", config.SourceRepoSecret("hub-bbbbbb"): "pw2"}
	now := time.Date(2026, 12, 25, 3, 0, 0, 0, time.Local)
	svc := &fakeServices{}
	r := &Reconciler{Config: func() *config.Document { return doc }, Secrets: sec, Services: svc,
		JobFile: filepath.Join(dir, "job.json"), StateFile: filepath.Join(dir, "state.json"), Now: func() time.Time { return now }}

	out, err := r.Reconcile(context.Background())
	if err != nil || !out.Changed || len(svc.started) != 0 {
		t.Fatalf("before the time: %+v %v %v", out, err, svc.started)
	}
	job := r.Job(false)
	if len(job.Sources) != 2 || job.Sources[0].Policy != (restic.Policy{Within: "30d"}) || job.Sources[1].Policy != restic.DefaultPolicy {
		t.Fatalf("job: %+v", job)
	}
	// At the time: one pass, not repeated by this manager or (after a restart) when the state shows one ran.
	now = now.Add(2 * time.Hour)
	if out, err := r.Reconcile(context.Background()); err != nil || len(svc.started) != 1 {
		t.Fatalf("at the time: %+v %v %v", out, err, svc.started)
	}
	r.Reconcile(context.Background())
	if len(svc.started) != 1 {
		t.Fatalf("started twice: %v", svc.started)
	}
	WriteState(r.StateFile, &State{Run: now})
	r2 := &Reconciler{Config: r.Config, Secrets: sec, Services: svc, JobFile: r.JobFile, StateFile: r.StateFile, Now: r.Now}
	r2.Reconcile(context.Background())
	if len(svc.started) != 1 {
		t.Fatalf("started again after a restart: %v", svc.started)
	}

	// A forced pass keeps Force in the job until a pass has run since.
	now = now.Add(time.Minute)
	if err := r.Start(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	r.Reconcile(context.Background())
	if data, _ := os.ReadFile(r.JobFile); !strings.Contains(string(data), `"force": true`) {
		t.Fatalf("force dropped before a pass ran:\n%s", data)
	}
	WriteState(r.StateFile, &State{Run: now.Add(time.Second)})
	r.Reconcile(context.Background())
	if data, _ := os.ReadFile(r.JobFile); strings.Contains(string(data), `"force"`) {
		t.Fatalf("force kept after a pass:\n%s", data)
	}

	doc.Capabilities.BackupTarget = false
	if out, _ := r.Reconcile(context.Background()); out.Changed {
		t.Errorf("off: %+v", out)
	}
}

// TestReal runs maintenance on simulated history with the real restic (task 0033's "done when", with 0042): each
// set's own policy, the floor, a client's policy from the target, untagged snapshots left alone, the check's rotation,
// and the weekly schedule. Set SQUIRREL_RESTIC to the bundled binary.
func TestReal(t *testing.T) {
	bin := os.Getenv("SQUIRREL_RESTIC")
	if bin == "" {
		t.Skip("set SQUIRREL_RESTIC")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dir := t.TempDir()
	rr := &restic.Runner{Binary: bin, CacheDir: filepath.Join(dir, "cache")}
	root := filepath.Join(dir, "repos")
	data := filepath.Join(dir, "data")
	os.MkdirAll(data, 0o755)
	os.WriteFile(filepath.Join(data, "a.txt"), []byte("hello"), 0o644)

	now := time.Now()
	hub := restic.Repo{Location: filepath.Join(root, "hub-aaaaaa"), Password: "hub-pw"}
	client := restic.Repo{Location: filepath.Join(root, "laptop-bbbbbb"), Password: "client-pw"}
	for _, repo := range []restic.Repo{hub, client} {
		if err := rr.Init(ctx, repo); err != nil {
			t.Fatal(err)
		}
	}
	backupAt := func(repo restic.Repo, path string, daysAgo int, tags ...string) {
		t.Helper()
		at := now.Add(-time.Duration(daysAgo)*24*time.Hour - time.Hour)
		if _, err := rr.Backup(ctx, repo, restic.BackupOptions{Paths: []string{path}, Tags: tags, Host: "hub",
			Extra: []string{"--time", at.Format("2006-01-02 15:04:05")}}); err != nil {
			t.Fatal(err)
		}
	}
	// Set a: 20 days of daily snapshots; the newest says "3 daily", so only the 14-day floor keeps more.
	for d := 19; d >= 1; d-- {
		backupAt(hub, data, d, "squirrel-set:a", "squirrel-keep:daily-30")
	}
	backupAt(hub, data, 0, "squirrel-set:a", "squirrel-keep:daily-3")
	// Set b, an inbox: everything within 30 days stays.
	inbox := filepath.Join(dir, "inbox")
	os.MkdirAll(inbox, 0o755)
	for d := 4; d >= 0; d-- {
		backupAt(hub, inbox, d, "squirrel-set:b", restic.Policy{Within: "30d"}.Tag())
	}
	// Set c shrank: 20 files, then 1.
	shrink := filepath.Join(dir, "shrink")
	os.MkdirAll(shrink, 0o755)
	for i := 0; i < 20; i++ {
		os.WriteFile(filepath.Join(shrink, fmt.Sprint(i)), []byte("x"), 0o644)
	}
	backupAt(hub, shrink, 1, "squirrel-set:c")
	for i := 1; i < 20; i++ {
		os.Remove(filepath.Join(shrink, fmt.Sprint(i)))
	}
	backupAt(hub, shrink, 0, "squirrel-set:c")
	// Not a hub set (someone's own restic run): no retention touches it.
	backupAt(hub, inbox, 100, "manual")
	// The client: 20 days, kept per the target's policy for it (2 daily, so the floor decides).
	for d := 19; d >= 0; d-- {
		backupAt(client, data, d)
	}

	job := Job{Sources: []JobSource{
		// A hub's repository: its sets' own policies apply, not the one set on the target (it may have been added as a
		// computer).
		{ID: "hub-aaaaaa", Name: "Hub", Password: hub.Password, Policy: restic.Policy{Daily: 1}},
		{ID: "laptop-bbbbbb", Name: "Laptop", Password: client.Password, Policy: restic.Policy{Daily: 2}},
		{ID: "gone-cccccc", Name: "Never backed up", Password: "x", Policy: restic.DefaultPolicy},
	}}
	clock := now
	r := &Runner{Restic: rr, Root: root, Now: func() time.Time { return clock }}
	st := &State{Sources: map[string]*SourceState{"deleted-dddddd": {}}}
	r.Run(ctx, job, st)

	h := st.Sources["hub-aaaaaa"]
	if h.Err != "" || h.Maintained.IsZero() || h.Subset != "1/12" || h.NextSubset != 2 || h.Size == 0 {
		t.Fatalf("hub: %+v", h)
	}
	// a: 14 within the floor, 6 removed; b and c: nothing removed; the manual snapshot stays.
	if h.Removed != 6 || h.Snapshots != 14+5+2+1 {
		t.Errorf("hub: removed %d, %d left; sets %+v", h.Removed, h.Snapshots, h.Sets)
	}
	if want := []string{"c"}; !reflect.DeepEqual(h.Shrunk, want) {
		t.Errorf("shrunk: %v", h.Shrunk)
	}
	if left, _ := rr.Snapshots(ctx, hub, "manual"); len(left) != 1 {
		t.Errorf("the untagged snapshot: %d", len(left))
	}
	c := st.Sources["laptop-bbbbbb"]
	if c.Err != "" || c.Removed != 6 || c.Snapshots != 14 || len(c.Sets) != 1 || c.Sets[0].Policy != (restic.Policy{Daily: 2, Within: "14d"}) {
		t.Errorf("client: %+v", c)
	}
	if g := st.Sources["gone-cccccc"]; g.Err != "no repository yet" {
		t.Errorf("missing repository: %+v", g)
	}
	if _, ok := st.Sources["deleted-dddddd"]; ok {
		t.Error("a deleted source's state stayed")
	}

	// A day later: not due, nothing attempted; a week later: the next subset; forced: at once.
	attempted := h.Attempted
	clock = now.Add(24 * time.Hour)
	r.Run(ctx, job, st)
	if h := st.Sources["hub-aaaaaa"]; !h.Attempted.Equal(attempted) {
		t.Errorf("maintained again after a day")
	}
	clock = now.Add(7 * 24 * time.Hour)
	r.Run(ctx, job, st)
	if h := st.Sources["hub-aaaaaa"]; h.Subset != "2/12" || h.Err != "" {
		t.Errorf("a week later: %+v", h)
	}
	job.Force = true
	r.Run(ctx, job, st)
	if h := st.Sources["hub-aaaaaa"]; h.Subset != "3/12" {
		t.Errorf("forced: %+v", h)
	}

	// A source backing up while a pass runs (it holds restic's shared lock): a pass with nothing to remove reads and
	// checks without a lock and isn't held up; one that must remove waits, then reports that it will retry.
	backup := exec.CommandContext(ctx, bin, "-r", client.Location, "--no-cache", "backup", "--stdin", "--stdin-filename", "slow")
	backup.Env = append(os.Environ(), "RESTIC_PASSWORD="+client.Password)
	stdin, _ := backup.StdinPipe()
	if err := backup.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if locks, _ := os.ReadDir(filepath.Join(client.Location, "locks")); len(locks) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	r.Run(ctx, job, st)
	if c := st.Sources["laptop-bbbbbb"]; c.Err != "" || c.Subset != "4/12" {
		t.Errorf("a pass with nothing to remove, during a backup: %+v", c)
	}
	backupAt(client, data, 30) // now there's something to remove; the lock it needs is busy
	rr.RetryLock = time.Second
	r.Run(ctx, job, st)
	if c := st.Sources["laptop-bbbbbb"]; !c.Waiting || !strings.Contains(c.Err, "the next pass tries again") || c.Subset != "4/12" {
		t.Errorf("a pass that must remove, during a backup: %+v", c)
	}
	stdin.Close()
	backup.Wait()       // an empty stdin makes restic exit 3 (incomplete); only its lock mattered
	r.Run(ctx, job, st) // a failed attempt retries at the next pass
	if c := st.Sources["laptop-bbbbbb"]; c.Err != "" || c.Waiting || c.Removed != 1 || c.Subset != "5/12" {
		t.Errorf("the next pass: %+v", c)
	}

	// State round-trips through its file.
	path := filepath.Join(dir, "state.json")
	if err := WriteState(path, st); err != nil {
		t.Fatal(err)
	}
	back, err := ReadState(path)
	if err != nil || back.Sources["laptop-bbbbbb"].Subset != "5/12" {
		t.Errorf("state file: %+v %v", back, err)
	}
}
