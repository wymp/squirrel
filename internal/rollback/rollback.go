// Package rollback puts the previous squirrel release back when a new one doesn't work (task 0014 step 4).
//
// unattended-upgrades installs squirrel's updates unattended (S23); this checks, every few minutes, that the version
// it installed runs: the manager answers, and no reconciler fails that wasn't failing under the last good version.
// A new version that's still unhealthy after Grace is rolled back: the last good version is installed again, and the
// bad one pinned so unattended-upgrades doesn't install it again; a later release installs as usual. The owner is
// told (the record is in the state file, which the helper reports to the manager).
package rollback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Paths and timings.
const (
	StateFile = "/var/lib/squirrel/rollback.json"
	PinFile   = "/etc/apt/preferences.d/squirrel-rollback"
	Package   = "squirrel"
	// Grace is how long a new version has to become healthy: a restart, the first reconcile passes, a slow Pi 3.
	Grace = 15 * time.Minute
	// Settle is how long a new version must have run before it counts as good.
	Settle = 5 * time.Minute
	// KeepPins is how many bad versions stay pinned.
	KeepPins = 5
)

// State is the checker's record.
type State struct {
	// LastGood is the last version that ran healthily, and Failing the reconcilers that were failing under it
	// anyway (a drive missing, the network down), which don't count against a new version.
	LastGood string   `json:"last_good"`
	Failing  []string `json:"failing,omitempty"`
	// Candidate is a newly installed version being watched, since CandidateSince.
	Candidate      string    `json:"candidate,omitempty"`
	CandidateSince time.Time `json:"candidate_since,omitzero"`
	// Pinned are versions rolled back, newest last, kept from being installed again.
	Pinned []string `json:"pinned,omitempty"`
	// RolledBack is the latest rollback.
	RolledBack *Event `json:"rolled_back,omitempty"`
}

// Event is a rollback, for the owner.
type Event struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// Health is what the manager reports: whether it answered, and the reconcilers failing.
type Health struct {
	Err     error    // the manager isn't running or didn't answer
	Failing []string // reconcilers whose last pass failed
	Passes  int      // reconcile passes so far
}

// System is what the checker needs from the unit.
type System interface {
	Installed(ctx context.Context) (string, error)
	Health(ctx context.Context) Health
	// Install installs exactly this version of the package, downgrading.
	Install(ctx context.Context, version string) error
}

// Checker checks the installed version, and rolls it back when it doesn't work.
type Checker struct {
	System    System
	StateFile string
	PinFile   string
	Grace     time.Duration
	Settle    time.Duration
	Now       func() time.Time
}

// New returns a checker at the standard paths and timings.
func New(sys System) *Checker {
	return &Checker{System: sys, StateFile: StateFile, PinFile: PinFile, Grace: Grace, Settle: Settle, Now: time.Now}
}

// Load reads a state file; none yet is an empty state.
func Load(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &State{}, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("rollback: %s: %w", path, err)
	}
	return &st, nil
}

// Latest is the latest rollback recorded in the standard state file, or nil, for the manager (which can read it).
func Latest() *Event {
	st, err := Load(StateFile)
	if err != nil {
		return nil
	}
	return st.RolledBack
}

func (c *Checker) save(st *State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	// World-readable: nothing secret, and the manager shows it.
	return writeAtomic(c.StateFile, append(data, '\n'), 0o644)
}

// Check runs one check, and says what it found or did.
func (c *Checker) Check(ctx context.Context) (string, error) {
	st, err := Load(c.StateFile)
	if err != nil {
		return "", err
	}
	v, err := c.System.Installed(ctx)
	if err != nil {
		return "", err
	}
	now := c.Now()
	h := c.System.Health(ctx)

	switch {
	case st.LastGood == "":
		// The first check: whatever runs now is the baseline.
		if h.Err != nil {
			return fmt.Sprintf("%s isn't healthy yet (%v); no baseline", v, h.Err), nil
		}
		st.LastGood, st.Failing = v, h.Failing
		return fmt.Sprintf("%s is the baseline", v), c.save(st)
	case v == st.LastGood:
		if st.Candidate != "" || (h.Err == nil && !slices.Equal(st.Failing, h.Failing)) {
			st.Candidate, st.CandidateSince = "", time.Time{}
			if h.Err == nil {
				st.Failing = h.Failing
			}
			return fmt.Sprintf("%s is the last good version", v), c.save(st)
		}
		return fmt.Sprintf("%s is the last good version", v), nil
	}

	if st.Candidate != v {
		st.Candidate, st.CandidateSince = v, now
		if err := c.save(st); err != nil {
			return "", err
		}
	}
	age := now.Sub(st.CandidateSince)
	problem := c.problem(st, h)
	switch {
	case problem == "" && age >= c.Settle:
		st.LastGood, st.Failing, st.Candidate, st.CandidateSince = v, h.Failing, "", time.Time{}
		return fmt.Sprintf("%s works: it's the last good version now", v), c.save(st)
	case problem == "":
		return fmt.Sprintf("%s looks healthy; watching it until it's run %s", v, c.Settle), nil
	case age < c.Grace:
		return fmt.Sprintf("%s isn't healthy yet (%s); %s left before rolling back", v, problem, (c.Grace - age).Round(time.Second)), nil
	}

	// Roll back: pin the bad version first, so nothing installs it again meanwhile.
	if !slices.Contains(st.Pinned, v) {
		st.Pinned = append(st.Pinned, v)
		if len(st.Pinned) > KeepPins {
			st.Pinned = st.Pinned[len(st.Pinned)-KeepPins:]
		}
	}
	if err := c.writePins(st.Pinned); err != nil {
		return "", err
	}
	// Recorded before reinstalling: the reinstall restarts the manager, which reads the record as it starts.
	previous := st.RolledBack
	st.RolledBack = &Event{From: v, To: st.LastGood, At: now.UTC().Truncate(time.Second), Reason: problem}
	if err := c.save(st); err != nil {
		return "", err
	}
	if err := c.System.Install(ctx, st.LastGood); err != nil {
		st.RolledBack = previous
		_ = c.save(st)
		return "", fmt.Errorf("rollback: %s doesn't work (%s), and reinstalling %s failed: %w", v, problem, st.LastGood, err)
	}
	st.Candidate, st.CandidateSince = "", time.Time{}
	return fmt.Sprintf("%s didn't work (%s): rolled back to %s", v, problem, st.LastGood), c.save(st)
}

// problem is what's wrong with the new version, or "".
func (c *Checker) problem(st *State, h Health) string {
	if h.Err != nil {
		return "the manager isn't answering: " + h.Err.Error()
	}
	if h.Passes == 0 {
		return "the manager hasn't finished a pass"
	}
	var fresh []string
	for _, f := range h.Failing {
		if !slices.Contains(st.Failing, f) {
			fresh = append(fresh, f)
		}
	}
	if len(fresh) > 0 {
		return "failing: " + strings.Join(fresh, ", ")
	}
	return ""
}

// writePins keeps the bad versions from being installed again (apt_preferences(5): a negative priority).
func (c *Checker) writePins(versions []string) error {
	var b strings.Builder
	b.WriteString("# Written by squirrel: versions that were rolled back after they didn't work (task 0014).\n")
	for _, v := range versions {
		fmt.Fprintf(&b, "\nPackage: %s\nPin: version %s\nPin-Priority: -1\n", Package, v)
	}
	return writeAtomic(c.PinFile, []byte(b.String()), 0o644)
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
