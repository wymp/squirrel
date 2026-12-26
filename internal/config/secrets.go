package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"sync"
)

// Secrets is a small key-value store for secrets the manager needs (a Wi-Fi password, a DuckDNS token, Syncthing's
// API key), kept apart from the document so the document can be backed up and shown freely. Root-only secrets (the
// unit key and what derives from it) aren't here: they stay with the helper (S13, S25).
//
// Names are dotted, lowercase: "network.wifi_password".
type Secrets struct {
	path string
	mu   sync.Mutex
	m    map[string]string
}

var secretName = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)*$`)

// OpenSecrets loads the secrets file at path (mode 0600), creating an empty store if it doesn't exist.
func OpenSecrets(path string) (*Secrets, error) {
	s := &Secrets{path: path, m: map[string]string{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s.m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Get returns a secret and whether it's set.
func (s *Secrets) Get(name string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[name]
	return v, ok
}

// Set stores a secret; an empty value deletes it.
func (s *Secrets) Set(name, value string) error {
	if !secretName.MatchString(name) {
		return fmt.Errorf("invalid secret name %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]string, len(s.m)+1)
	for k, v := range s.m {
		next[k] = v
	}
	if value == "" {
		delete(next, name)
	} else {
		next[name] = value
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(s.path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	s.m = next
	return nil
}

// Names lists the stored secrets' names (never their values), for diagnostics.
func (s *Secrets) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.m))
	for k := range s.m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
