// Command squirrel-provision gives a squirrel unit its identity before its first boot (decision S25), on any
// computer: it writes a provisioning bundle to a freshly flashed SD card's boot partition and produces the unit's
// card. Factories run it in a loop; self-builders run it once.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/card"
	"github.com/wymp/squirrel/internal/identity"
	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/unitkey"
	"github.com/wymp/squirrel/internal/version"
)

const usage = `squirrel-provision gives a squirrel unit its identity before its first boot.

Usage:
  squirrel-provision write --boot DIR [--out DIR] [--public-record FILE] [--force]
        Make a new identity, write it to the SD card's boot partition mounted at DIR, and save the unit's card
        (HTML and text) in --out (default: the current directory).
  squirrel-provision write --boot DIR --unit-id ID --unit-key -
        Re-provision a replacement unit with an existing card: the unit key is read from standard input.
  squirrel-provision card --bundle FILE [--out DIR]
        Render the card for a saved bundle.
  squirrel-provision drive-key > keyfile
        Read a unit key from standard input and write its drive key, for opening the unit's drives on another
        Linux computer: squirrel-provision drive-key | sudo cryptsetup open --key-file=- /dev/sdX squirrel
  squirrel-provision version
`

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "squirrel-provision:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errors.New("no command given")
	}
	switch args[0] {
	case "write":
		return cmdWrite(args[1:], stdin, stdout)
	case "card":
		return cmdCard(args[1:], stdout)
	case "drive-key":
		return cmdDriveKey(args[1:], stdin, stdout, stderr)
	case "version":
		fmt.Fprintln(stdout, version.Version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	default:
		fmt.Fprint(stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func cmdWrite(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("write", flag.ContinueOnError)
	boot := fs.String("boot", "", "the SD card's mounted boot partition")
	out := fs.String("out", ".", "where to save the card")
	unitID := fs.String("unit-id", "", "reuse this unit ID (replacement units)")
	unitKey := fs.String("unit-key", "", `"-" to read an existing unit key from standard input (replacement units)`)
	record := fs.String("public-record", "", "append the unit's public facts (no secrets) to this JSON-lines file")
	force := fs.Bool("force", false, "replace a bundle already on the boot partition")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *boot == "" {
		return errors.New("--boot is required")
	}
	if fi, err := os.Stat(*boot); err != nil || !fi.IsDir() {
		return fmt.Errorf("--boot %s is not a directory", *boot)
	}
	var opts provision.Options
	if *unitID != "" {
		id, err := identity.ParseUnitID(*unitID)
		if err != nil {
			return err
		}
		opts.UnitID = id
	}
	switch *unitKey {
	case "":
	case "-":
		k, err := readUnitKey(stdin)
		if err != nil {
			return err
		}
		opts.UnitKey = &k
	default:
		return errors.New(`--unit-key only accepts "-" (read from standard input), so the key stays out of shell history`)
	}
	if (opts.UnitID == "") != (opts.UnitKey == nil) {
		return errors.New("--unit-id and --unit-key go together")
	}

	b, err := provision.New(time.Now(), opts)
	if err != nil {
		return err
	}
	if err := provision.WriteToBoot(*boot, b, *force); err != nil {
		return err
	}
	paths, err := writeCard(b, *out)
	if err != nil {
		return err
	}
	pub, err := b.Public()
	if err != nil {
		return err
	}
	if *record != "" {
		if err := appendRecord(*record, pub); err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "Provisioned %s\n  Syncthing device ID: %s\n  Bundle: %s\n  Card: %s\n",
		pub.UnitID, pub.SyncthingDeviceID, filepath.Join(*boot, provision.BundleFile), strings.Join(paths, ", "))
	fmt.Fprintln(stdout, "Print the card and keep its unit key safe. Nothing else keeps a copy.")
	return nil
}

func cmdCard(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("card", flag.ContinueOnError)
	bundle := fs.String("bundle", "", "a bundle file")
	out := fs.String("out", ".", "where to save the card")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *bundle == "" {
		return errors.New("--bundle is required")
	}
	b, err := provision.Load(*bundle)
	if err != nil {
		return err
	}
	paths, err := writeCard(b, *out)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, strings.Join(paths, "\n"))
	return nil
}

func cmdDriveKey(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("drive-key", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if f, ok := stdout.(*os.File); ok && isTerminal(f) {
		return errors.New("refusing to print a binary key to the terminal; pipe it to cryptsetup or a file")
	}
	if f, ok := stdin.(*os.File); ok && isTerminal(f) {
		fmt.Fprint(stderr, "Unit key: ")
	}
	k, err := readUnitKey(stdin)
	if err != nil {
		return err
	}
	_, err = stdout.Write(k.DriveKey())
	return err
}

func readUnitKey(r io.Reader) (unitkey.Key, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return unitkey.Key{}, err
	}
	k, err := unitkey.Parse(strings.TrimSpace(line))
	if err != nil {
		return unitkey.Key{}, fmt.Errorf("%w: check it against the card", err)
	}
	return k, nil
}

func writeCard(b *provision.Bundle, dir string) ([]string, error) {
	info, err := b.Card()
	if err != nil {
		return nil, err
	}
	html, err := card.HTML(info)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	htmlPath := filepath.Join(dir, string(b.UnitID)+"-card.html")
	textPath := filepath.Join(dir, string(b.UnitID)+"-card.txt")
	if err := os.WriteFile(htmlPath, html, 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(textPath, []byte(card.Text(info)), 0o600); err != nil {
		return nil, err
	}
	return []string{htmlPath, textPath}, nil
}

func appendRecord(path string, pub provision.Public) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	line, err := json.Marshal(pub)
	if err != nil {
		f.Close()
		return err
	}
	_, werr := f.Write(append(line, '\n'))
	return errors.Join(werr, f.Close())
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
