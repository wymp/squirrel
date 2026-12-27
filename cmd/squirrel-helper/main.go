// Command squirrel-helper is the only part of squirrel that runs as root (decision S13): a small, audited set of
// privileged operations, never arbitrary shell. `serve` answers the manager on a Unix socket (internal/helper, task
// 0012); `firstboot` gives the unit its identity before anything else starts (tasks 0010 and 0066).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/wymp/squirrel/internal/helper"
	"github.com/wymp/squirrel/internal/hostname"
	"github.com/wymp/squirrel/internal/offcopy"
	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/pwreset"
	"github.com/wymp/squirrel/internal/rollback"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/version"
)

const usage = `squirrel-helper performs squirrel's privileged operations.

Usage:
  squirrel-helper firstboot [--boot /boot/firmware] [--state /var/lib/squirrel/identity] [--public /var/lib/squirrel/unit.json] [--hostname=false]
        Give the unit its identity: import the provisioning bundle from the boot partition, or make one and leave
        the unit's card there; publish the unit's public facts for the manager; name the system after the unit if
        it still has a stock name (raspberrypi). Safe to run on every boot.
  squirrel-helper serve [--socket /run/squirrel/helper.sock] [--manager-user squirrel] [--boot /boot/firmware]
        Answer the manager's requests. Uses the socket systemd passes (squirrel-helper.socket) if there is one.
        Only root and the manager's user may connect; every request goes to the audit log (the journal).
  squirrel-helper syncthing-prepare
        Before Syncthing starts (squirrel-syncthing.service): install the unit's Syncthing identity, create its
        configuration the first time, and make the sync directory on the data volume.
  squirrel-helper storage-up
        Bring the data pool online (squirrel-storage.service): unlock its drives with the key on the SD card, activate
        the volume group only if every drive is there, check the volume's marker, and mount it at /srv/squirrel/data.
  squirrel-helper copy-attach [--job /var/lib/squirrel/copy-job/job.json]
  squirrel-helper copy-detach
        Unlock and mount the offline copy drive the job names at /srv/squirrel/copy, and unmount and lock it again
        (squirrel-copy-drive.service, around a copy, task 0038).
  squirrel-helper rollback-check [--grace 15m] [--settle 5m]
        Check that the installed squirrel release works (squirrel-rollback.timer): the manager answers and no
        reconciler newly fails. One that still doesn't after the grace period is replaced by the last good release,
        and pinned so it isn't installed again.
  squirrel-helper factory-reset [--erase]
        Reset the unit to setup mode (run by the system.factory-reset operation, in a transient unit): stop squirrel's
        services, remove their configuration and state, and start the manager again. The unit's identity and the data
        on its drives stay; --erase destroys the drives' encryption headers and wipes them too.
  squirrel-helper call OP [ARGS-JSON]
        Send one request to the running helper and print the result (for maintainers and tests).
  squirrel-helper version
`

const identityDir = "/var/lib/squirrel/identity"

// syncthingOptions are Syncthing's places on a unit.
var syncthingOptions = syncthing.PrepareOptions{
	Home:        syncthing.Home,
	IdentityDir: identityDir,
	DataRoot:    syncthing.DataRoot,
	User:        syncthing.User,
	Binary:      syncthing.Binary,
}

// pool is the unit's storage. SQUIRREL_STORAGE_ALLOW_LOOP=1 (a drop-in, in tests) offers loop devices as drives.
func pool() *storage.Pool {
	p := storage.NewPool(helper.ExecRunner{}, identityDir)
	p.AllowLoop = os.Getenv("SQUIRREL_STORAGE_ALLOW_LOOP") == "1"
	return p
}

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
		rename := fs.Bool("hostname", true, "name the system after the unit ID, if it still has a stock name")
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
		if *rename {
			changed, err := hostname.Apply(hostname.System{
				Root:        "/",
				Current:     os.Hostname,
				SetHostname: func(n string) error { return syscall.Sethostname([]byte(n)) },
			}, string(b.UnitID))
			if err != nil {
				// The identity matters more than the name: report it, and carry on.
				fmt.Fprintf(os.Stderr, "squirrel-helper: warning: %v\n", err)
			}
			if changed {
				// avahi reads the hostname when it starts: restart it so the new .local name answers now, not after a
				// reboot. try-restart does nothing if avahi isn't running.
				if out, err := exec.Command("systemctl", "try-restart", "avahi-daemon.service").CombinedOutput(); err != nil {
					fmt.Fprintf(os.Stderr, "squirrel-helper: warning: restarting avahi: %v %s\n", err, out)
				}
				fmt.Printf("unit %s: hostname set; reachable as %s.local\n", b.UnitID, b.UnitID)
			}
		}
		// A new admin password left on the boot partition by an owner who lost the password and the card (task 0018).
		// A problem with it mustn't stop the unit starting: report it, and carry on.
		found, err := pwreset.Take(*boot, pwreset.Handoff, func() (int, int, error) { return lookupUser("squirrel") }, time.Now())
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "squirrel-helper: warning: the password reset file: %v\n", err)
		case found:
			fmt.Println("unit: the admin password will be reset from the boot partition's file; the file is erased")
		}
		return nil
	case "serve":
		return serve(args[1:])
	case "syncthing-prepare":
		changed, err := syncthing.Prepare(syncthingOptions)
		if err == nil && changed {
			fmt.Println("syncthing: prepared")
		}
		return err
	case "storage-up":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if err := pool().Up(ctx); err != nil {
			return err
		}
		fmt.Println("storage: the data volume is mounted at", storage.DataRoot)
		return nil
	case "copy-attach":
		fs := flag.NewFlagSet("copy-attach", flag.ContinueOnError)
		jobFile := fs.String("job", offcopy.JobFile, "the copy's job file")
		statusFile := fs.String("status", offcopy.StatusFile, "the copy's status file")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		job, err := offcopy.ReadJob(*jobFile)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if err := pool().AttachCopy(ctx, job.Drive, 30*time.Second); err != nil {
			if ctx.Err() == nil { // not stopped: the drive is missing or won't open
				if werr := offcopy.AttachFailed(*statusFile, job.Drive, err, time.Now()); werr != nil {
					fmt.Fprintln(os.Stderr, "copy:", werr)
				}
			}
			return err
		}
		fmt.Println("copy: the copy drive is mounted at", storage.CopyRoot)
		return nil
	case "copy-detach":
		if err := pool().DetachCopy(context.Background()); err != nil {
			return err
		}
		fmt.Println("copy: the copy drive is locked and can be unplugged")
		return nil
	case "rollback-check":
		// Run by squirrel-rollback.timer (task 0014): roll a new squirrel release back if it doesn't work.
		fs := flag.NewFlagSet("rollback-check", flag.ContinueOnError)
		grace := fs.Duration("grace", rollback.Grace, "how long a new version has to become healthy")
		settle := fs.Duration("settle", rollback.Settle, "how long a new version must run before it counts as good")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		c := rollback.New(rollback.NewUnit(helper.ExecRunner{}))
		c.Grace, c.Settle = *grace, *settle
		msg, err := c.Check(context.Background())
		if msg != "" {
			fmt.Println("rollback:", msg)
		}
		return err
	case "factory-reset":
		fs := flag.NewFlagSet("factory-reset", flag.ContinueOnError)
		erase := fs.Bool("erase", false, "erase the drives too")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := helper.FactoryReset(context.Background(), helper.ExecRunner{}, pool(), filepath.Dir(identityDir), *erase); err != nil {
			return err
		}
		fmt.Println("factory reset: done; the unit is in setup mode")
		return nil
	case "call":
		if len(args) < 2 || len(args) > 3 {
			return errors.New("usage: squirrel-helper call OP [ARGS-JSON]")
		}
		var callArgs any
		if len(args) == 3 {
			callArgs = json.RawMessage(args[2])
		}
		var result json.RawMessage
		if err := (&helper.Client{}).Call(context.Background(), args[1], callArgs, &result); err != nil {
			return err
		}
		if len(result) > 0 && string(result) != "null" {
			fmt.Println(string(result))
		}
		return nil
	case "version":
		fmt.Println(version.Version)
		return nil
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	socket := fs.String("socket", helper.DefaultSocket, "the socket to listen on when systemd doesn't pass one")
	managerUser := fs.String("manager-user", "squirrel", "the user the manager runs as")
	boot := fs.String("boot", "/boot/firmware", "the boot partition")
	if err := fs.Parse(args); err != nil {
		return err
	}
	audit := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("component", "audit")

	allowed := []uint32{0}
	u, err := user.Lookup(*managerUser)
	if err != nil {
		return fmt.Errorf("the manager's user: %w", err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return fmt.Errorf("the manager's user: uid %q: %w", u.Uid, err)
	}
	allowed = append(allowed, uint32(uid))

	l, err := helper.SystemdListener()
	if err != nil {
		return err
	}
	if l == nil {
		if l, err = listen(*socket, u); err != nil {
			return err
		}
	}
	env := &helper.Env{Run: helper.ExecRunner{}, BootDir: *boot, RunDir: "/run", IdentityDir: identityDir, Storage: pool(),
		AptDir: "/var/lib/apt/periodic", UpgradesLog: "/var/log/unattended-upgrades/unattended-upgrades.log",
		Syncthing: syncthingOptions, PublicFile: "/var/lib/squirrel/unit.json"}
	srv, err := helper.NewServer(helper.Ops(env), allowed, audit)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	audit.Info("serving", "version", version.Version, "manager_uid", uid)
	return srv.Serve(ctx, l)
}

// listen makes the socket by hand (without systemd): owned by root, group of the manager's user, mode 0660.
func listen(path string, manager *user.User) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.Atoi(manager.Gid)
	if err == nil {
		err = os.Chown(path, 0, gid)
	}
	if err == nil {
		err = os.Chmod(path, 0o660)
	}
	if err != nil {
		l.Close()
		return nil, fmt.Errorf("securing %s: %w", path, err)
	}
	return l, nil
}

// lookupUser is a system user's uid and gid.
func lookupUser(name string) (int, int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return 0, 0, err
	}
	gid, err := strconv.Atoi(u.Gid)
	return uid, gid, err
}
