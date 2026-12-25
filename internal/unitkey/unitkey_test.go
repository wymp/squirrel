package unitkey

import (
	"bytes"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
)

// A fixed key for test vectors. If any vector changes, every provisioned unit's derived secrets change with it:
// that must never happen without a new label.
var vectorKey = Key{0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f}

func TestRoundTrip(t *testing.T) {
	for i := 0; i < 200; i++ {
		k, err := Generate()
		if err != nil {
			t.Fatal(err)
		}
		s := k.String()
		if !regexp.MustCompile(`^([0-9A-HJKMNP-TV-Z]{4}-){6}[0-9A-HJKMNP-TV-Z]{4}$`).MatchString(s) {
			t.Fatalf("bad format %q", s)
		}
		got, err := Parse(s)
		if err != nil || got != k {
			t.Fatalf("round trip of %q: got %v, %v", s, got, err)
		}
	}
}

func TestParseIsForgiving(t *testing.T) {
	s := vectorKey.String()
	variants := []string{
		strings.ToLower(s),
		strings.ReplaceAll(s, "-", ""),
		strings.ReplaceAll(s, "-", " "),
		strings.NewReplacer("0", "O", "1", "l").Replace(s),
	}
	for _, v := range variants {
		if got, err := Parse(v); err != nil || got != vectorKey {
			t.Errorf("Parse(%q) = %v, %v", v, got, err)
		}
	}
}

func TestParseRejectsTypos(t *testing.T) {
	s := strings.ReplaceAll(vectorKey.String(), "-", "")
	missed := 0
	for i := range s {
		for _, c := range crockford {
			if byte(c) == s[i] {
				continue
			}
			typo := s[:i] + string(c) + s[i+1:]
			if _, err := Parse(typo); err == nil {
				missed++
			}
		}
	}
	// A 12-bit check misses about 1 in 4096 random substitutions; there are 28*31 = 868 here.
	if missed > 2 {
		t.Errorf("%d single-character typos were accepted", missed)
	}
	for _, bad := range []string{"", "ABC", s + "0", "U" + s[1:]} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) accepted", bad)
		}
	}
}

func TestVectors(t *testing.T) {
	// Cross-checked against an independent HKDF-SHA256 implementation (Python's hmac module).
	want := map[string]string{
		"key":       "000G40R40M30E209185GR38E1YZ4",
		"setup":     "umug-u5xu-49tv",
		"drive":     "64be5f056bfe9443d756f85be85e0315ffffa8edc3d9710b8a85b7bfa5932906",
		"recovery":  "9ec1fa876ecec29759e9d08e438f5aa2",
		"backup":    "f48b9dcc32aef15b754bcf4d5dff3ab69a2e112c9889a3b1164f8638fa0eeb61",
		"suffix(4)": "1YZ4",
	}
	got := map[string]string{
		"key":       strings.ReplaceAll(vectorKey.String(), "-", ""),
		"setup":     vectorKey.SetupCode(),
		"drive":     hex.EncodeToString(vectorKey.DriveKey()),
		"recovery":  hex.EncodeToString(vectorKey.AdminRecoveryToken()),
		"backup":    hex.EncodeToString(vectorKey.ConfigBackupKey()),
		"suffix(4)": vectorKey.Suffix(4),
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %q, want %q", name, got[name], w)
		}
	}
}

func TestDerivedSecretsDiffer(t *testing.T) {
	k, _ := Generate()
	if bytes.Equal(k.DriveKey(), k.ConfigBackupKey()) || bytes.Equal(k.DriveKey()[:16], k.AdminRecoveryToken()) {
		t.Fatal("derived secrets collide")
	}
	if !regexp.MustCompile(`^[2-9a-km-np-z]{4}-[2-9a-km-np-z]{4}-[2-9a-km-np-z]{4}$`).MatchString(k.SetupCode()) {
		t.Fatalf("bad setup code %q", k.SetupCode())
	}
}
