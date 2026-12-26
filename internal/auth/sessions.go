package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Session lifetimes: a session ends after IdleTimeout without use, and after MaxAge regardless.
const (
	IdleTimeout = 24 * time.Hour
	MaxAge      = 14 * 24 * time.Hour
	// touchEvery limits how often a session's last use is written to disk.
	touchEvery = time.Minute
)

type session struct {
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"last_seen"`
}

// Sessions are the admin's logins. Only a hash of each token is stored, so the file can't be used to log in. They
// survive restarts (updates restart the manager).
type Sessions struct {
	path string
	now  func() time.Time

	mu sync.Mutex
	m  map[string]session // by hex SHA-256 of the token
}

// OpenSessions loads the sessions stored at path (created on first write).
func OpenSessions(path string) (*Sessions, error) {
	s := &Sessions{path: path, now: time.Now, m: map[string]session{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	if err := json.Unmarshal(data, &s.m); err != nil {
		return nil, fmt.Errorf("auth: %s: %w", path, err)
	}
	return s, nil
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// Create starts a session and returns its token, for the cookie.
func (s *Sessions) Create() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.expireLocked(now)
	s.m[hashToken(token)] = session{Created: now, LastSeen: now}
	return token, s.saveLocked()
}

// Valid reports whether token is a live session, and records its use.
func (s *Sessions) Valid(token string) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	k := hashToken(token)
	sess, ok := s.m[k]
	if !ok {
		return false
	}
	if now.Sub(sess.LastSeen) > IdleTimeout || now.Sub(sess.Created) > MaxAge {
		delete(s.m, k)
		_ = s.saveLocked()
		return false
	}
	if now.Sub(sess.LastSeen) > touchEvery {
		sess.LastSeen = now
		s.m[k] = sess
		_ = s.saveLocked()
	}
	return true
}

// Delete ends one session.
func (s *Sessions) Delete(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, hashToken(token))
	return s.saveLocked()
}

// DeleteAll ends every session (after a password change, or a recovery).
func (s *Sessions) DeleteAll() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m = map[string]session{}
	return s.saveLocked()
}

// Count returns the number of live sessions.
func (s *Sessions) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireLocked(s.now())
	return len(s.m)
}

func (s *Sessions) expireLocked(now time.Time) {
	for k, sess := range s.m {
		if now.Sub(sess.LastSeen) > IdleTimeout || now.Sub(sess.Created) > MaxAge {
			delete(s.m, k)
		}
	}
}

func (s *Sessions) saveLocked() error {
	data, err := json.Marshal(s.m)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".sessions-*")
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}
