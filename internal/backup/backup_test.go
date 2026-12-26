package backup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/restic"
)

var pol = restic.DefaultPolicy

func TestPlan(t *testing.T) {
	plan, err := Plan([]Set{
		{ID: "a", Path: "/d", Policy: pol},
		{ID: "b", Path: "/d/photos/", Policy: pol},
		{ID: "c", Path: "/d/photos/inbox", Policy: restic.Policy{Within: "30d"}},
		{ID: "d", Path: "/d/docs", Policy: pol},
		{ID: "e", Path: "/e", Policy: pol},
		{ID: "f", Path: "/d/photosynth", Policy: pol}, // a prefix of "photos" as a string, not a path
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, p := range plan {
		got[p.ID] = p.Excludes
	}
	want := map[string][]string{"a": {"/d/docs", "/d/photos", "/d/photosynth"}, "b": {"/d/photos/inbox"}, "c": nil, "d": nil, "e": nil, "f": nil}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("excludes:\n got %v\nwant %v", got, want)
	}
	for _, bad := range [][]Set{
		{{ID: "a", Path: "/d", Policy: pol}, {ID: "b", Path: "/d/", Policy: pol}},
		{{ID: "a", Path: "d", Policy: pol}},
		{{ID: "a", Path: "/d", Policy: pol}, {ID: "a", Path: "/e", Policy: pol}},
		{{ID: "a,b", Path: "/d", Policy: pol}},
		{{ID: "a", Path: "/d"}},
	} {
		if _, err := Plan(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if p, _ := Plan([]Set{{ID: "root", Path: "/", Policy: pol}, {ID: "x", Path: "/x", Policy: pol}}); !reflect.DeepEqual(p[0].Excludes, []string{"/x"}) {
		t.Errorf("root set: %v", p[0].Excludes)
	}
}

func TestExcludePatterns(t *testing.T) {
	if got := ExcludePatterns([]string{"/d/[2024] *?", `/d/a\b`}); !reflect.DeepEqual(got, []string{`/d/\[2024\] \*\?`, `/d/a\\b`}) {
		t.Errorf("%q", got)
	}
}

func TestGuard(t *testing.T) {
	last := func(files, bytes int64) *restic.Snapshot {
		s := &restic.Snapshot{}
		s.Summary = &struct {
			TotalFilesProcessed int64 `json:"total_files_processed"`
			TotalBytesProcessed int64 `json:"total_bytes_processed"`
		}{files, bytes}
		return s
	}
	g := Guard{}
	for _, tc := range []struct {
		now  Size
		last *restic.Snapshot
		ok   bool
	}{
		{Size{Files: 0}, nil, true},                                  // first snapshot
		{Size{Files: 100, Bytes: 1000}, last(100, 1000), true},       // unchanged
		{Size{Files: 80, Bytes: 800}, last(100, 1000), true},         // 20% smaller
		{Size{Files: 60, Bytes: 1000}, last(100, 1000), false},       // 40% fewer files
		{Size{Files: 95, Bytes: 100}, last(100, 1000), true},         // less data, but too little to count
		{Size{Files: 100, Bytes: 1 << 30}, last(100, 10<<30), false}, // same files, nine tenths of the data gone
		{Size{Files: 3, Bytes: 3}, last(9, 9), true},                 // small sets change freely
		{Size{Files: 0, Bytes: 0}, last(5000, 1<<30), false},         // emptied
	} {
		if err := g.Check(tc.now, tc.last); (err == nil) != tc.ok {
			t.Errorf("%+v vs %+v: %v", tc.now, tc.last, err)
		}
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMeasure(t *testing.T) {
	d := t.TempDir()
	write(t, filepath.Join(d, "a"), "12345")
	write(t, filepath.Join(d, "in", "b"), "1")
	write(t, filepath.Join(d, "x", "c"), "123")
	sz, err := Measure(context.Background(), Planned{Set: Set{Path: d}, Excludes: []string{filepath.Join(d, "x")}})
	if err != nil || sz.Files != 2 || sz.Bytes != 6 {
		t.Errorf("%+v %v", sz, err)
	}
}

func TestHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	if h, err := ReadHistory(path, 10); err != nil || h != nil {
		t.Fatal(h, err)
	}
	for i := 0; i < 30; i++ {
		AppendHistory(path, []Result{{Set: fmt.Sprint(i)}})
	}
	h, err := ReadHistory(path, 5)
	if err != nil || len(h) != 5 || h[0].Set != "25" || h[4].Set != "29" {
		t.Errorf("%+v %v", h, err)
	}
}

// TestReal is 0032's "done when" (every file exactly once per repository, across nested sets) and 0034's (a missing
// marker and a mass deletion refused, with no snapshot). Set SQUIRREL_RESTIC.
func TestReal(t *testing.T) {
	bin := os.Getenv("SQUIRREL_RESTIC")
	if bin == "" {
		t.Skip("set SQUIRREL_RESTIC")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dir := t.TempDir()
	root := filepath.Join(dir, "sync")
	files := []string{
		"Main/.stfolder/x", "Main/notes.txt", "Main/Photos/a.jpg", "Main/Photos/Inbox/new.jpg", "Main/Photos/Inbox/sub/deep.jpg",
		"Main/[2024] *odd/f.txt", "Main/Photosynth/p.txt", "Other/.stfolder/x", "Other/o.txt",
	}
	for _, f := range files {
		write(t, filepath.Join(root, f), f)
	}
	for i := 0; i < 40; i++ {
		write(t, filepath.Join(root, "Main", "bulk", fmt.Sprintf("f%02d", i)), "bulk")
	}
	sets := []Set{
		{ID: "main", Path: filepath.Join(root, "Main"), Marker: ".stfolder", Policy: pol},
		{ID: "photos", Path: filepath.Join(root, "Main/Photos"), Policy: pol},
		{ID: "inbox", Path: filepath.Join(root, "Main/Photos/Inbox"), Policy: restic.Policy{Within: "30d"}},
		{ID: "odd", Path: filepath.Join(root, "Main/[2024] *odd"), Policy: pol},
		{ID: "other", Path: filepath.Join(root, "Other"), Marker: ".stfolder", Policy: pol},
	}
	plan, err := Plan(sets)
	if err != nil {
		t.Fatal(err)
	}
	rr := &restic.Runner{Binary: bin, CacheDir: filepath.Join(dir, "cache")}
	repo := restic.Repo{Location: filepath.Join(dir, "repo"), Password: "pw"}
	repo2 := restic.Repo{Location: filepath.Join(dir, "repo2"), Password: "pw"}
	dests := []Destination{{ID: "t1", Repo: repo}, {ID: "dead", Repo: restic.Repo{Location: "rest:http://127.0.0.1:1/x/", Password: "p"}},
		{ID: "t2", Repo: repo2, Skip: []string{"other"}, LimitUpload: 50000}}
	r := &Runner{Restic: rr, Host: "squirrel-0a1b2c3d", HTTP: &http.Client{Timeout: 2 * time.Second}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	results := r.Run(ctx, plan, dests)
	if len(results) != 3*len(plan)-1 {
		t.Errorf("%d results for %d sets to 3 destinations, one set skipped on one", len(results), len(plan))
	}
	for _, res := range results {
		if res.Destination == "t2" && res.Set == "other" {
			t.Errorf("a skipped set went to the destination: %+v", res)
		}
		if res.Destination == "dead" {
			if res.Err == "" || res.Snapshot != "" {
				t.Errorf("unreachable destination: %+v", res)
			}
			continue
		}
		if !res.OK() {
			t.Fatalf("%+v", res)
		}
	}

	if s2, _ := rr.Snapshots(ctx, repo2); len(s2) != len(plan)-1 {
		t.Errorf("%d snapshots on the second destination, want %d", len(s2), len(plan)-1)
	}

	// Every file exactly once across the sets' snapshots.
	seen := map[string]int{}
	snaps, _ := rr.Snapshots(ctx, repo)
	for _, s := range snaps {
		for _, f := range lsFiles(t, bin, repo, s.ID) {
			seen[strings.TrimPrefix(f, root+"/")]++
		}
	}
	var dupes, missing []string
	all := append([]string{}, files...)
	for i := 0; i < 40; i++ {
		all = append(all, fmt.Sprintf("Main/bulk/f%02d", i))
	}
	for _, f := range all {
		if seen[f] == 0 {
			missing = append(missing, f)
		}
	}
	for f, n := range seen {
		if n > 1 {
			dupes = append(dupes, f)
		}
	}
	sort.Strings(dupes)
	if len(missing) > 0 || len(dupes) > 0 || len(seen) != len(all) {
		t.Errorf("missing %v, twice %v, %d files seen of %d", missing, dupes, len(seen), len(all))
	}

	count := func() int { s, _ := rr.Snapshots(ctx, repo); return len(s) }
	before := count()
	one := dests[:1]
	// A missing marker: refused, no snapshot.
	os.RemoveAll(filepath.Join(root, "Other/.stfolder"))
	res := r.Run(ctx, plan[4:5], one)
	if res[0].Refused == "" || count() != before {
		t.Errorf("missing marker: %+v, %d snapshots (was %d)", res[0], count(), before)
	}
	// A mass deletion: refused, no snapshot; then a person overrides it, once.
	os.RemoveAll(filepath.Join(root, "Main/bulk"))
	res = r.Run(ctx, plan[0:1], one)
	if !strings.Contains(res[0].Refused, "shrank") || count() != before {
		t.Errorf("mass deletion: %+v", res[0])
	}
	r.Override = map[string]bool{"main": true}
	res = r.Run(ctx, plan[0:1], one)
	if !res[0].OK() || !res[0].Override || count() != before+1 {
		t.Errorf("override: %+v", res[0])
	}
}

func lsFiles(t *testing.T, bin string, repo restic.Repo, snap string) []string {
	t.Helper()
	cmd := exec.Command(bin, "--repo", repo.Location, "ls", "--json", snap)
	cmd.Env = append(os.Environ(), "RESTIC_PASSWORD="+repo.Password)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		var n struct {
			Type string `json:"type"`
			Path string `json:"path"`
		}
		if json.Unmarshal(sc.Bytes(), &n) == nil && n.Type == "file" {
			files = append(files, n.Path)
		}
	}
	return files
}
