// Command squirrel-helper is the only part of squirrel that runs as root (decision S13): a small, audited set of
// privileged operations, never arbitrary shell. This skeleton has its first operation, first-boot identity (plan
// tasks 0010 and 0066); the service the manager talks to comes with task 0012.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/version"
)

const usage = `squirrel-helper performs squirrel's privileged operations.

Usage:
  squirrel-helper firstboot [--boot /boot/firmware] [--state /var/lib/squirrel/identity] [--public /var/lib/squirrel/unit.json]
        Give the unit its identity: import the provisioning bundle from the boot partition, or make one and leave
        the unit's card there; publish the unit's public facts for the manager. Safe to run on every boot.
  squirrel-helper version
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "squirrel-helper:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("no command given")
	}
	switch args[0] {
	case "firstboot":
		fs := flag.NewFlagSet("firstboot", flag.ContinueOnError)
		boot := fs.String("boot", "/boot/firmware", "the boot partition")
		state := fs.String("state", "/var/lib/squirrel/identity", "the root-only identity directory")
		public := fs.String("public", "/var/lib/squirrel/unit.json", "where to publish the unit's public facts for the manager")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		b, src, err := provision.FirstBoot(*boot, *state, time.Now())
		if err != nil {
			return err
		}
		pub, err := b.Public()
		if err != nil {
			return err
		}
		data, err := json.MarshalIndent(pub, "", "  ")
		if err != nil {
			return err
		}
		// World-readable on purpose: the unprivileged manager reads it, and it holds no secrets. The service runs
		// with UMask=0077, so the mode must be set explicitly.
		if err := provision.WriteFileAtomic(*public, append(data, '\n'), 0o644); err != nil {
			return err
		}
		fmt.Printf("unit %s: identity %s\n", b.UnitID, src)
		return nil
	case "version":
		fmt.Println(version.Version)
		return nil
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}
