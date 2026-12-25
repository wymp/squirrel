// Package identity implements unit IDs (decision S12): "squirrel-" plus 8 random lowercase hex characters, used as
// the hostname, the setup network's name and the unit's identifier everywhere.
package identity

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
)

// Prefix starts every unit ID.
const Prefix = "squirrel-"

var unitIDPattern = regexp.MustCompile(`^squirrel-[0-9a-f]{8}$`)

// UnitID identifies a unit.
type UnitID string

// NewUnitID returns a random unit ID.
func NewUnitID() (UnitID, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generating unit ID: %w", err)
	}
	return UnitID(Prefix + hex.EncodeToString(b[:])), nil
}

// ParseUnitID validates a unit ID.
func ParseUnitID(s string) (UnitID, error) {
	if !unitIDPattern.MatchString(s) {
		return "", fmt.Errorf("invalid unit ID %q: want %s followed by 8 lowercase hex characters", s, Prefix)
	}
	return UnitID(s), nil
}

func (u UnitID) String() string { return string(u) }
