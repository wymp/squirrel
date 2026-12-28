// Package firewall is squirrel's own nftables table (task 0013). There's no default-deny (the author, 2026-12-27: an
// owner's own services on the Pi must keep working, S22): the table governs squirrel's ports only.
//
// squirrel's localhost-only services (the manager, rest-server, the relay front, Syncthing's GUI, Caddy's admin API) are
// never reachable from outside, even if one were ever set to listen more widely by mistake. Syncthing's sync and
// discovery ports are left alone on every unit (the author, 2026-12-28): squirrel's Syncthing runs only on a hub, and
// an owner's own Syncthing on a target must keep working.
//
// Everything else passes this table untouched. A packet another table drops stays dropped: nftables accepts a packet
// only if every base chain on the hook does.
package firewall

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/wymp/squirrel/internal/atomicfile"
)

const (
	// Table is squirrel's table; nothing else in the ruleset is touched.
	Table = "inet squirrel"
	// RulesFile is the ruleset, kept for squirrel-firewall.service to load at boot.
	RulesFile = "/var/lib/squirrel/firewall.nft"
	// Nft is nft's path on Debian.
	Nft = "/usr/sbin/nft"
)

// LocalPorts are squirrel's services that listen on localhost only.
var LocalPorts = []int{2019, 8080, 8085, 8086, 8384}

// Rules is the ruleset: it replaces squirrel's table in one transaction (creating it first, so deleting
// it can't fail), and leaves every other table alone.
func Rules() string {
	var b strings.Builder
	b.WriteString(`# squirrel's own table (task 0013); squirrel rewrites this file. No default-deny: only squirrel's ports.
table inet squirrel
delete table inet squirrel
table inet squirrel {
	chain input {
		type filter hook input priority filter; policy accept;
		iif "lo" accept
		# Localhost-only services: never from outside.
`)
	ports := make([]string, len(LocalPorts))
	for i, p := range LocalPorts {
		ports[i] = fmt.Sprint(p)
	}
	fmt.Fprintf(&b, "\t\ttcp dport { %s } drop\n", strings.Join(ports, ", "))
	b.WriteString("\t}\n}\n")
	return b.String()
}

// Runner runs a command, returning its combined output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ExecRunner runs commands for real.
func ExecRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// Apply writes the ruleset to path and loads it, if the file changed or the table is missing (an owner's
// `systemctl restart nftables` flushes the whole ruleset). It reports whether it loaded anything.
func Apply(ctx context.Context, run Runner, path string) (bool, error) {
	rules := []byte(Rules())
	old, _ := os.ReadFile(path)
	changed := !bytes.Equal(old, rules)
	if changed {
		if err := atomicfile.Write(path, rules, 0o644); err != nil {
			return false, err
		}
	}
	if !changed {
		if _, err := run(ctx, Nft, "list", "table", "inet", "squirrel"); err == nil {
			return false, nil
		}
	}
	if out, err := run(ctx, Nft, "-f", path); err != nil {
		return false, fmt.Errorf("firewall: nft: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return true, nil
}
