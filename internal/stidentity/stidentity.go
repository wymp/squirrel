// Package stidentity creates Syncthing device identities (certificate and key) the way Syncthing itself does, and
// computes their device IDs, so a unit's Syncthing device ID is known when it's provisioned and can be printed on
// its card (decision S25).
//
// It mirrors Syncthing v2's generated certificates: Ed25519, self-signed, subject O=Syncthing,
// OU=Automatically Generated, CN=syncthing, valid for 20 years from midnight UTC, a random 64-bit serial, and
// a PKCS #8 key. The device ID is the SHA-256 of the certificate's DER bytes in base32, with a Luhn mod 32 check
// character after every 13 characters, in groups of seven.
package stidentity

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	commonName   = "syncthing"
	lifetimeDays = 20 * 365
	luhnAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
)

// Identity is a Syncthing device certificate and private key, PEM-encoded as Syncthing stores them in cert.pem and
// key.pem.
type Identity struct {
	CertPEM []byte
	KeyPEM  []byte
}

// Generate creates a new identity, valid from midnight UTC of the day containing now.
func Generate(now time.Time) (Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Identity{}, fmt.Errorf("generating key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 63))
	if err != nil {
		return Identity{}, fmt.Errorf("generating serial: %w", err)
	}
	notBefore := now.UTC().Truncate(24 * time.Hour)
	name := pkix.Name{
		Organization:       []string{"Syncthing"},
		OrganizationalUnit: []string{"Automatically Generated"},
		CommonName:         commonName,
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               name,
		Issuer:                name,
		NotBefore:             notBefore,
		NotAfter:              notBefore.AddDate(0, 0, lifetimeDays),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{commonName},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return Identity{}, fmt.Errorf("creating certificate: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return Identity{}, fmt.Errorf("encoding key: %w", err)
	}
	return Identity{
		CertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		KeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
	}, nil
}

// Validate checks that the certificate parses and matches the private key.
func (id Identity) Validate() error {
	cert, err := parseCert(id.CertPEM)
	if err != nil {
		return err
	}
	block, _ := pem.Decode(id.KeyPEM)
	if block == nil {
		return errors.New("syncthing key: no PEM block")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		// Older Syncthing versions wrote EC keys in SEC 1 form; accept them for imported identities.
		ec, ecErr := x509.ParseECPrivateKey(block.Bytes)
		if ecErr != nil {
			return fmt.Errorf("syncthing key: %w", err)
		}
		key = ec
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return errors.New("syncthing key: unsupported key type")
	}
	type equaler interface{ Equal(crypto.PublicKey) bool }
	if pk, ok := signer.Public().(equaler); !ok || !pk.Equal(cert.PublicKey) {
		return errors.New("syncthing key doesn't match its certificate")
	}
	return nil
}

// DeviceID returns the identity's Syncthing device ID, for example
// WXFWNGK-JP3XWCI-IQRAJOB-WQNCKQD-ZJPNLUS-3OA67CC-RKPSITI-2KX6MQ4.
func (id Identity) DeviceID() (string, error) {
	cert, err := parseCert(id.CertPEM)
	if err != nil {
		return "", err
	}
	return DeviceIDFromDER(cert.Raw), nil
}

// DeviceIDFromDER computes the device ID for a certificate's DER bytes.
func DeviceIDFromDER(der []byte) string {
	sum := sha256.Sum256(der)
	s := strings.TrimRight(base32.StdEncoding.EncodeToString(sum[:]), "=") // 52 characters
	var withChecks strings.Builder
	for i := 0; i < 4; i++ {
		chunk := s[i*13 : i*13+13]
		withChecks.WriteString(chunk)
		withChecks.WriteByte(luhn32(chunk))
	}
	full := withChecks.String() // 56 characters
	groups := make([]string, 0, 8)
	for i := 0; i < len(full); i += 7 {
		groups = append(groups, full[i:i+7])
	}
	return strings.Join(groups, "-")
}

// luhn32 is Syncthing's Luhn mod 32 check character. Syncthing starts with factor 1 at the leftmost character;
// that differs from textbook Luhn, and device IDs depend on it.
func luhn32(s string) byte {
	const n = len(luhnAlphabet)
	factor, sum := 1, 0
	for i := 0; i < len(s); i++ {
		addend := factor * strings.IndexByte(luhnAlphabet, s[i])
		if factor == 2 {
			factor = 1
		} else {
			factor = 2
		}
		sum += addend/n + addend%n
	}
	return luhnAlphabet[(n-sum%n)%n]
}

func parseCert(certPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("syncthing certificate: no CERTIFICATE PEM block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("syncthing certificate: %w", err)
	}
	return cert, nil
}
