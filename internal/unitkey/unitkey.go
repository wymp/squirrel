// Package unitkey implements a unit's root secret (decision S25): a random 128-bit key from which the unit's other
// secrets are derived with HKDF-SHA256, one versioned label each.
//
// The key is written for people as 28 Crockford base32 characters in seven groups of four
// (XXXX-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX): 128 bits of key followed by a 12-bit check taken from SHA-256 of the key,
// so a mistyped key is rejected instead of silently deriving the wrong secrets.
package unitkey

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
)

// Size is the key length in bytes.
const Size = 16

const (
	crockford   = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	encodedLen  = 28 // 140 bits: 128 key bits + 12 check bits
	checkBits   = 12
	groupLen    = 4
	hkdfSalt    = "squirrel-unit-key"
	setupAlpha  = "23456789abcdefghijkmnpqrstuvwxyz" // 32 symbols: no 0, 1, l or o
	setupLen    = 12
	setupGroups = 4
)

// Labels for derived secrets. Changing one changes every unit's derived secret, so a new derivation gets a new
// label (for example "v2") rather than an edited one.
const (
	labelSetupCode     = "squirrel/v1/setup-code"
	labelDriveKey      = "squirrel/v1/drive-key"
	labelAdminRecovery = "squirrel/v1/admin-recovery"
	labelConfigBackup  = "squirrel/v1/config-backup"
)

// ErrInvalid is returned for a key that doesn't parse or whose check characters don't match.
var ErrInvalid = errors.New("invalid unit key")

// Key is a unit's root secret.
type Key [Size]byte

// Generate returns a new random key.
func Generate() (Key, error) {
	var k Key
	if _, err := rand.Read(k[:]); err != nil {
		return Key{}, fmt.Errorf("generating unit key: %w", err)
	}
	return k, nil
}

// String returns the key in its printed form, XXXX-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX.
func (k Key) String() string {
	// Build a 140-bit big-endian value: key (128 bits) << 12 | check (12 bits), in 5-bit symbols.
	bits := make([]byte, 0, encodedLen*5)
	for _, b := range k {
		for i := 7; i >= 0; i-- {
			bits = append(bits, (b>>i)&1)
		}
	}
	c := check(k)
	for i := checkBits - 1; i >= 0; i-- {
		bits = append(bits, byte(c>>i)&1)
	}
	var sb strings.Builder
	for i := 0; i < encodedLen; i++ {
		if i > 0 && i%groupLen == 0 {
			sb.WriteByte('-')
		}
		var v byte
		for _, bit := range bits[i*5 : i*5+5] {
			v = v<<1 | bit
		}
		sb.WriteByte(crockford[v])
	}
	return sb.String()
}

// Parse reads a key in its printed form. It ignores case, spaces and dashes, and accepts the usual Crockford
// substitutions (O for 0; I and L for 1).
func Parse(s string) (Key, error) {
	var syms []byte
	for _, r := range strings.ToUpper(s) {
		switch r {
		case '-', ' ', '\t':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		i := strings.IndexRune(crockford, r)
		if i < 0 {
			return Key{}, ErrInvalid
		}
		syms = append(syms, byte(i))
	}
	if len(syms) != encodedLen {
		return Key{}, ErrInvalid
	}
	bits := make([]byte, 0, encodedLen*5)
	for _, v := range syms {
		for i := 4; i >= 0; i-- {
			bits = append(bits, (v>>i)&1)
		}
	}
	var k Key
	for i := range k {
		for _, bit := range bits[i*8 : i*8+8] {
			k[i] = k[i]<<1 | bit
		}
	}
	var c uint16
	for _, bit := range bits[Size*8:] {
		c = c<<1 | uint16(bit)
	}
	if subtle.ConstantTimeEq(int32(c), int32(check(k))) != 1 {
		return Key{}, ErrInvalid
	}
	return k, nil
}

// Suffix returns the key's last n printed characters (ignoring dashes), which the setup wizard asks for to confirm
// the owner holds the card.
func (k Key) Suffix(n int) string {
	s := strings.ReplaceAll(k.String(), "-", "")
	if n > len(s) {
		n = len(s)
	}
	return s[len(s)-n:]
}

// SetupCode is the setup network's WPA2 passphrase and the setup wizard's first login: 12 characters from an
// unambiguous lowercase alphabet in three dash-separated groups (60 bits). The dashes are part of the passphrase.
func (k Key) SetupCode() string {
	b := k.derive(labelSetupCode, 8)
	var v uint64
	for _, x := range b {
		v = v<<8 | uint64(x)
	}
	var sb strings.Builder
	for i := 0; i < setupLen; i++ {
		if i > 0 && i%setupGroups == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(setupAlpha[(v>>(59-5*i))&31])
	}
	return sb.String()
}

// DriveKey is the 32-byte LUKS key for the unit's data drives (S26).
func (k Key) DriveKey() []byte { return k.derive(labelDriveKey, 32) }

// AdminRecoveryToken authenticates a physical-access admin password reset (O6).
func (k Key) AdminRecoveryToken() []byte { return k.derive(labelAdminRecovery, 16) }

// ConfigBackupKey encrypts the unit's configuration backup on the owner's other units.
func (k Key) ConfigBackupKey() []byte { return k.derive(labelConfigBackup, 32) }

func (k Key) derive(label string, n int) []byte {
	out, err := hkdf.Key(sha256.New, k[:], []byte(hkdfSalt), label, n)
	if err != nil {
		// Only possible for absurd lengths, which callers never request.
		panic(fmt.Sprintf("unitkey: hkdf: %v", err))
	}
	return out
}

func check(k Key) uint16 {
	sum := sha256.Sum256(k[:])
	return (uint16(sum[0])<<8 | uint16(sum[1])) >> (16 - checkBits)
}
