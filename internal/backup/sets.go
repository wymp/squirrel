// Package backup is the hub's backups (decisions S04-S07; tasks 0032-0035): backup sets with derived exclusions, the
// guards that refuse suspicious input, and runs of each set to each destination.
package backup

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wymp/squirrel/internal/restic"
)

// Set is a backup set (S05): a named directory with its own retention. Every path belongs to the most specific set
// whose directory contains it, so a set's exclusions are derived from the sets inside it, never kept by hand.
type Set struct {
	ID   string
	Name string
	// Path is an absolute directory.
	Path string
	// Marker, if set, is a file that must exist in Path before it's backed up (Syncthing's .stfolder for a folder
	// set), so a missing drive or folder never looks like an empty one (S07).
	Marker string
	Policy restic.Policy
}

// Tag is the restic tag that marks a set's snapshots.
func (s Set) Tag() string { return "squirrel-set:" + s.ID }

// Planned is a set with what its backup covers: its directory minus the sets nested in it.
type Planned struct {
	Set
	Excludes []string // absolute directories of the sets directly inside this one
}

// Plan checks the sets and derives each one's exclusions. Two sets can't share a directory: the most specific match
// would be ambiguous.
func Plan(sets []Set) ([]Planned, error) {
	byPath := map[string]string{}
	ids := map[string]bool{}
	clean := make([]Set, len(sets))
	for i, s := range sets {
		if s.ID == "" || strings.ContainsAny(s.ID, ", \t\n") {
			return nil, fmt.Errorf("backup: set ID %q", s.ID)
		}
		if ids[s.ID] {
			return nil, fmt.Errorf("backup: set ID %q is used twice", s.ID)
		}
		ids[s.ID] = true
		if !filepath.IsAbs(s.Path) {
			return nil, fmt.Errorf("backup: set %s: %q isn't an absolute path", s.ID, s.Path)
		}
		s.Path = filepath.Clean(s.Path)
		if other, ok := byPath[s.Path]; ok {
			return nil, fmt.Errorf("backup: sets %s and %s are the same directory", other, s.ID)
		}
		byPath[s.Path] = s.ID
		if err := s.Policy.Validate(); err != nil {
			return nil, fmt.Errorf("backup: set %s: %w", s.ID, err)
		}
		clean[i] = s
	}
	out := make([]Planned, len(clean))
	for i, s := range clean {
		out[i] = Planned{Set: s}
		for _, inner := range clean {
			if inner.Path != s.Path && within(inner.Path, s.Path) && parentSet(inner.Path, s.Path, clean) {
				out[i].Excludes = append(out[i].Excludes, inner.Path)
			}
		}
		sort.Strings(out[i].Excludes)
	}
	return out, nil
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator)) || dir == "/"
}

// parentSet reports whether outer is the most specific set containing inner (no set lies between them). Excluding
// only the direct children is enough: their own descendants are inside them.
func parentSet(inner, outer string, sets []Set) bool {
	for _, s := range sets {
		if s.Path != inner && s.Path != outer && within(inner, s.Path) && within(s.Path, outer) {
			return false
		}
	}
	return true
}

// ExcludePatterns turns directories into restic --exclude patterns: anchored at the root, with glob characters
// escaped so a folder named "[2024] *" means only itself.
func ExcludePatterns(dirs []string) []string {
	out := make([]string, len(dirs))
	for i, d := range dirs {
		var b strings.Builder
		for _, r := range d {
			if strings.ContainsRune(`*?[]\`, r) {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		out[i] = b.String()
	}
	return out
}

// ErrNoSets is returned when there's nothing to back up.
var ErrNoSets = errors.New("backup: no backup sets")
