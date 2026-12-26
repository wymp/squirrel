package caddy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Watching the public certificate (task 0026): Caddy renews it on its own, through DuckDNS, so the one way it goes
// wrong unseen is a renewal that keeps failing (a changed DuckDNS token, an own domain's CNAMEs removed) until the
// certificate expires and every device stops trusting the hub. The manager asks its own Caddy for the certificate it
// serves for the public name, and the alerts warn well before it runs out.

// CertState is what the public certificate looked like at the last check.
type CertState struct {
	Name      string
	NotBefore time.Time
	NotAfter  time.Time
	Issuer    string
	// Err is why there's no certificate for the name (none yet, or Caddy not answering); FailingSince is when the
	// checks started failing.
	Err          string
	FailingSince time.Time
	Checked      time.Time
}

// Overdue reports whether a certificate is past the point Caddy should have renewed it by: less than a sixth of its
// lifetime left. Caddy renews with a third left, as Let's Encrypt advises, so this is days of failed renewals,
// whatever the certificates' lifetime.
func (c *CertState) Overdue(now time.Time) bool {
	if c == nil || c.NotAfter.IsZero() {
		return false
	}
	return c.NotAfter.Sub(now) < c.NotAfter.Sub(c.NotBefore)/6
}

// CertCheck asks Caddy for the certificate it serves for a name.
type CertCheck struct {
	Addr  string        // Caddy's HTTPS address; default 127.0.0.1:443
	Every time.Duration // default an hour
	Now   func() time.Time

	mu    sync.Mutex
	state *CertState
}

// Check checks the certificate for name, at most every Every unless the name changed; an empty name forgets it.
func (c *CertCheck) Check(ctx context.Context, name string) {
	now := c.now()
	c.mu.Lock()
	prev := c.state
	c.mu.Unlock()
	every := c.Every
	if every == 0 {
		every = time.Hour
	}
	switch {
	case name == "":
		c.set(nil)
		return
	case prev != nil && prev.Name == name && now.Sub(prev.Checked) < every:
		return
	}
	st := &CertState{Name: name, Checked: now}
	leaf, err := c.fetch(ctx, name)
	if err == nil {
		st.NotBefore, st.NotAfter, st.Issuer = leaf.NotBefore, leaf.NotAfter, leaf.Issuer.CommonName
	} else {
		st.Err = err.Error()
		st.FailingSince = now
		if prev != nil && prev.Name == name && !prev.FailingSince.IsZero() {
			st.FailingSince = prev.FailingSince
		}
	}
	c.set(st)
}

// State returns the last check's result; nil without a public name.
func (c *CertCheck) State() *CertState {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == nil {
		return nil
	}
	st := *c.state
	return &st
}

func (c *CertCheck) set(st *CertState) {
	c.mu.Lock()
	c.state = st
	c.mu.Unlock()
}

func (c *CertCheck) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// fetch returns the certificate Caddy serves for name. It's read, not trusted: the point is its dates, and a unit
// may use a staging CA.
func (c *CertCheck) fetch(ctx context.Context, name string) (*x509.Certificate, error) {
	addr := c.Addr
	if addr == "" {
		addr = "127.0.0.1:443"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	d := tls.Dialer{NetDialer: &net.Dialer{}, Config: &tls.Config{ServerName: name, InsecureSkipVerify: true}} // #nosec G402 -- dates only
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("asking Caddy for the certificate: %w", err)
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return nil, errors.New("no certificate from Caddy")
	}
	if err := certs[0].VerifyHostname(name); err != nil {
		return nil, fmt.Errorf("no certificate for %s yet", name)
	}
	return certs[0], nil
}
