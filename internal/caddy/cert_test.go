package caddy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

// serveCert serves a certificate for name valid from notBefore to notAfter, until the test ends.
func serveCert(t *testing.T, name string, notBefore, notAfter time.Time) string {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, Issuer: pkix.Name{CommonName: "Test CA"},
		DNSNames: []string{name}, NotBefore: notBefore, NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { c.(*tls.Conn).Handshake(); c.Close() }(c)
		}
	}()
	return ln.Addr().String()
}

func TestCertCheck(t *testing.T) {
	now := time.Now()
	ctx := context.Background()
	addr := serveCert(t, "hub.example.org", now.Add(-80*24*time.Hour), now.Add(10*24*time.Hour))
	c := &CertCheck{Addr: addr, Now: func() time.Time { return now }}
	if c.State() != nil {
		t.Fatal("a state before any check")
	}
	c.Check(ctx, "hub.example.org")
	st := c.State()
	if st == nil || st.Err != "" || !st.NotAfter.Equal(now.Add(10*24*time.Hour).Truncate(time.Second)) || st.Issuer != "hub.example.org" {
		t.Fatalf("%+v", st)
	}
	// Ten days left of ninety: past the point Caddy renews (thirty), and a sixth (fifteen).
	if !st.Overdue(now) || st.Overdue(now.Add(-6*24*time.Hour)) {
		t.Error("overdue")
	}

	// Another name: no certificate for it, and the failure is remembered from the first time.
	c.Check(ctx, "other.example.org")
	first := c.State()
	if first.Err == "" || !strings.Contains(first.Err, "no certificate for other.example.org") || !first.FailingSince.Equal(now) {
		t.Fatalf("%+v", first)
	}
	now = now.Add(2 * time.Hour)
	c.Check(ctx, "other.example.org")
	if st := c.State(); !st.FailingSince.Equal(first.FailingSince) || !st.Checked.Equal(now) {
		t.Errorf("failing since %v, checked %v", st.FailingSince, st.Checked)
	}
	// Within the hour, no new check; with no public name, nothing.
	now = now.Add(time.Minute)
	c.Check(ctx, "other.example.org")
	if st := c.State(); st.Checked.Equal(now) {
		t.Error("checked again within the hour")
	}
	c.Check(ctx, "")
	if c.State() != nil {
		t.Error("a state without a public name")
	}
	// Caddy not answering.
	c = &CertCheck{Addr: "127.0.0.1:1"}
	c.Check(ctx, "hub.example.org")
	if st := c.State(); st.Err == "" || st.FailingSince.IsZero() {
		t.Errorf("%+v", st)
	}
}
