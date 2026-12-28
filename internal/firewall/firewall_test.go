package firewall

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRules(t *testing.T) {
	r := Rules()
	if !strings.Contains(r, "policy accept;") || !strings.Contains(r, "tcp dport { 2019, 8080, 8085, 8086, 8384 } drop") ||
		!strings.HasPrefix(strings.SplitN(r, "\n", 2)[1], "table inet squirrel\ndelete table inet squirrel\n") {
		t.Errorf("rules:\n%s", r)
	}
	// Syncthing's sync and discovery ports are the owner's business on every unit.
	if strings.Contains(r, "22000") || strings.Contains(r, "21027") {
		t.Errorf("Syncthing's ports are touched:\n%s", r)
	}
	// nft checks the syntax, where it's installed.
	if nft, err := exec.LookPath("nft"); err == nil {
		p := filepath.Join(t.TempDir(), "r.nft")
		os.WriteFile(p, []byte(r), 0o644)
		if out, err := exec.Command(nft, "--check", "-f", p).CombinedOutput(); err != nil && !strings.Contains(string(out), "Operation not permitted") {
			t.Errorf("nft --check: %v %s", err, out)
		}
	}
}

func TestApply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "firewall.nft")
	var calls []string
	tableThere := false
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))
		if args[0] == "list" && !tableThere {
			return nil, errors.New("No such file or directory")
		}
		if args[0] == "-f" {
			tableThere = true
		}
		return nil, nil
	}
	ctx := context.Background()
	if loaded, err := Apply(ctx, run, path); !loaded || err != nil {
		t.Fatalf("first: %v %v", loaded, err)
	}
	calls = nil
	if loaded, err := Apply(ctx, run, path); loaded || err != nil || len(calls) != 1 {
		t.Errorf("unchanged: %v %v %v", loaded, err, calls)
	}
	// Flushed by someone else: loaded again.
	tableThere = false
	if loaded, _ := Apply(ctx, run, path); !loaded {
		t.Error("a missing table wasn't loaded again")
	}
	// An older file (from an earlier version): rewritten and loaded.
	os.WriteFile(path, []byte("old"), 0o644)
	calls = nil
	if loaded, _ := Apply(ctx, run, path); !loaded || len(calls) != 1 {
		t.Errorf("a changed file wasn't loaded: %v", calls)
	}
	if data, _ := os.ReadFile(path); string(data) != Rules() {
		t.Error("the file wasn't rewritten")
	}
}
