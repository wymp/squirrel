package hostname

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/wymp/squirrel/internal/reconcile"
)

// AvahiHosts is avahi's static host names file. avahi publishes each "address name" line over mDNS, beside the
// system's own hostname.
const AvahiHosts = "/etc/avahi/hosts"

const (
	blockBegin = "# squirrel: begin (managed by squirrel; the unit's own .local name, task 0010)"
	blockEnd   = "# squirrel: end"
)

// AliasBlock returns avahi's hosts file with squirrel's block publishing name.local at addr, or without the block if
// addr is "". The owner's own lines are left exactly as they are.
func AliasBlock(data []byte, name, addr string) []byte {
	var out []string
	in := false
	for _, line := range strings.SplitAfter(string(data), "\n") {
		switch strings.TrimSpace(line) {
		case blockBegin:
			in = true
			continue
		case blockEnd:
			if in {
				in = false
				continue
			}
		}
		if !in && line != "" {
			out = append(out, line)
		}
	}
	s := strings.Join(out, "")
	if addr != "" {
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		s += blockBegin + "\n" + addr + " " + name + ".local\n" + blockEnd + "\n"
	}
	return []byte(s)
}

// AliasSystem is what PublishAlias reads and touches; tests replace each part.
type AliasSystem struct {
	HostsFile string                 // AvahiHosts
	Hostname  func() (string, error) // os.Hostname
	Addr      func() string          // PreferredAddr
	Reload    func() error           // avahi re-reads its hosts file
}

// AliasResult says what PublishAlias did.
type AliasResult struct {
	Name    string `json:"name"`              // the unit ID
	Addr    string `json:"addr,omitempty"`    // the address the alias answers with; "" when there's no alias
	Changed bool   `json:"changed"`           // the hosts file changed and avahi reloaded it
	Skipped string `json:"skipped,omitempty"` // why there's no alias, if there isn't
}

// PublishAlias keeps name.local answering when the owner kept their own hostname (decision S22), so the unit is
// always reachable by the name on its card. avahi already publishes the hostname itself, so a unit named name needs
// no alias; and a system without avahi has nothing to publish with.
func PublishAlias(sys AliasSystem, name string) (AliasResult, error) {
	res := AliasResult{Name: name}
	if !validRE.MatchString(name) {
		return res, fmt.Errorf("hostname: %q isn't a valid hostname", name)
	}
	if _, err := os.Stat(filepath.Dir(sys.HostsFile)); errors.Is(err, os.ErrNotExist) {
		res.Skipped = "avahi isn't installed"
		return res, nil
	}
	current, err := sys.Hostname()
	if err != nil {
		return res, fmt.Errorf("hostname: %w", err)
	}
	if strings.EqualFold(current, name) {
		res.Skipped = "the hostname is the unit ID already"
	} else if res.Addr = sys.Addr(); res.Addr == "" {
		res.Skipped = "the unit has no network address yet"
	}
	data, err := os.ReadFile(sys.HostsFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, fmt.Errorf("hostname: %w", err)
	}
	want := AliasBlock(data, name, res.Addr)
	if bytes.Equal(want, data) {
		return res, nil
	}
	if err := writeAtomic(sys.HostsFile, want, 0o644); err != nil {
		return res, fmt.Errorf("hostname: %w", err)
	}
	res.Changed = true
	if err := sys.Reload(); err != nil {
		return res, fmt.Errorf("hostname: reloading avahi: %w", err)
	}
	return res, nil
}

// PreferredAddr is the IPv4 address the unit reaches its network from: the one on its default route, found by
// connecting a UDP socket (which sends nothing). Without a route it's the first private or global IPv4 address, and
// "" if there's none.
func PreferredAddr() string {
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		defer c.Close()
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok && !a.IP.IsUnspecified() {
			return a.IP.String()
		}
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip := n.IP.To4(); ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				return ip.String()
			}
		}
	}
	return ""
}

// AliasReconciler keeps the alias current: the address can change with DHCP, and the owner can rename the unit.
type AliasReconciler struct {
	Publish func(ctx context.Context) (AliasResult, error) // helper.System.PublishAlias
}

// Name implements reconcile.Reconciler.
func (r *AliasReconciler) Name() string { return "mdns" }

// Reconcile implements reconcile.Reconciler.
func (r *AliasReconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	res, err := r.Publish(ctx)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	msg := fmt.Sprintf("%s.local answers at %s", res.Name, res.Addr)
	if res.Skipped != "" {
		msg = "no alias: " + res.Skipped
	}
	return reconcile.Outcome{Changed: res.Changed, Message: msg}, nil
}
