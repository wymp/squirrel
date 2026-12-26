// Package target runs the backup-target capability (decisions S04, S17, S18, S20; task 0039): rest-server, append-only
// with private repositories, one account and one repository per source the owner has paired.
//
// The manager owns the accounts: it writes rest-server's htpasswd file (in a directory that's setgid squirrel-restic,
// so rest-server can read it) and reloads rest-server when it changes. It creates each source's repository through
// rest-server itself, with the source's own account, so the files on the drive belong to rest-server's user and the
// manager needs no access to the drive. The target keeps each repository's password (S04) for maintenance and
// restores.
package target

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/restic"
)

// Paths and addresses on a unit.
const (
	Unit     = "squirrel-rest-server.service"
	Listen   = "127.0.0.1:8085"
	AuthFile = "/var/lib/squirrel/restic-auth/htpasswd"
)

// Services is how the reconciler controls systemd services (through squirrel-helper, S13).
type Services interface {
	State(ctx context.Context, unit string) (active, enabled bool, err error)
	SetEnabled(ctx context.Context, unit string, enabled bool) error
	Reload(ctx context.Context, unit string) error
}

// Secrets is the manager's secret store.
type Secrets interface {
	Get(name string) (string, bool)
	Set(name, value string) error
}

// Repo returns how the manager opens a source's repository: through the local rest-server, with the source's account.
func Repo(secrets Secrets, base, id string) restic.Repo {
	rest, _ := secrets.Get(config.SourceRESTSecret(id))
	pw, _ := secrets.Get(config.SourceRepoSecret(id))
	return restic.Repo{Location: "rest:" + strings.TrimSuffix(base, "/") + "/" + id + "/", Password: pw, RESTUser: id, RESTPassword: rest}
}

// EnsureSecrets gives a source its rest-server and repository passwords if it hasn't got them yet.
func EnsureSecrets(secrets Secrets, id string) error {
	for _, name := range []string{config.SourceRESTSecret(id), config.SourceRepoSecret(id)} {
		if v, ok := secrets.Get(name); ok && v != "" {
			continue
		}
		if err := secrets.Set(name, restic.NewPassword()); err != nil {
			return err
		}
	}
	return nil
}

// SourceStatus is what the dashboard shows for a source.
type SourceStatus struct {
	Ready     bool // its repository exists
	Snapshots int
	Last      time.Time // the newest snapshot
	Err       string
	Checked   time.Time
}

// Reconciler keeps rest-server running with the configured sources' accounts and repositories.
type Reconciler struct {
	Config   func() *config.Document
	Secrets  Secrets
	Services Services
	Restic   *restic.Runner
	AuthFile string // default AuthFile
	URL      string // rest-server, default "http://" + Listen
	// HashCost is bcrypt's cost (default bcrypt.DefaultCost; tests lower it).
	HashCost int

	mu     sync.Mutex
	status map[string]SourceStatus
}

// Name implements reconcile.Reconciler.
func (r *Reconciler) Name() string { return "target" }

// Status returns the latest status of each source, by ID.
func (r *Reconciler) Status() map[string]SourceStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]SourceStatus, len(r.status))
	for k, v := range r.status {
		out[k] = v
	}
	return out
}

// Reconcile implements reconcile.Reconciler.
func (r *Reconciler) Reconcile(ctx context.Context) (reconcile.Outcome, error) {
	doc := r.Config()
	active, enabled, err := r.Services.State(ctx, Unit)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if !doc.Capabilities.BackupTarget {
		r.setStatus(nil)
		if active || enabled {
			if err := r.Services.SetEnabled(ctx, Unit, false); err != nil {
				return reconcile.Outcome{}, err
			}
			return reconcile.Outcome{Changed: true, Message: "off (not a backup target); stopped"}, nil
		}
		return reconcile.Outcome{Message: "off (not a backup target)"}, nil
	}

	sources := doc.Target.Active()
	for _, s := range sources {
		if err := EnsureSecrets(r.Secrets, s.ID); err != nil {
			return reconcile.Outcome{}, err
		}
	}
	changed, err := r.writeAccounts(sources)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	var did []string
	switch {
	case !active || !enabled:
		if err := r.Services.SetEnabled(ctx, Unit, true); err != nil {
			return reconcile.Outcome{}, err
		}
		did = append(did, "started")
	case changed:
		if err := r.Services.Reload(ctx, Unit); err != nil {
			return reconcile.Outcome{}, err
		}
		did = append(did, "accounts updated")
	}
	if len(did) > 0 && changed {
		// rest-server rereads its accounts on start or reload; give it a moment before using a new one.
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return reconcile.Outcome{}, ctx.Err()
		}
	}

	// Each source's repository, and what the dashboard shows about it.
	status := map[string]SourceStatus{}
	var created, failing int
	for _, s := range sources {
		st := r.check(ctx, s.ID, &created)
		if st.Err != "" {
			failing++
		}
		status[s.ID] = st
	}
	r.setStatus(status)
	if created > 0 {
		did = append(did, fmt.Sprintf("%d new repositor%s", created, plural(created, "y", "ies")))
	}
	msg := fmt.Sprintf("serving %d source%s", len(sources), plural(len(sources), "", "s"))
	if len(did) > 0 {
		msg += "; " + strings.Join(did, ", ")
	}
	if failing > 0 {
		return reconcile.Outcome{Changed: len(did) > 0, Message: msg}, fmt.Errorf("%d source%s with a problem (see Backups)", failing, plural(failing, "", "s"))
	}
	return reconcile.Outcome{Changed: len(did) > 0, Message: msg}, nil
}

func (r *Reconciler) check(ctx context.Context, id string, created *int) SourceStatus {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	st := SourceStatus{Checked: time.Now()}
	repo := Repo(r.Secrets, r.url(), id)
	err := restic.Reachable(ctx, nil, repo)
	if errors.Is(err, restic.ErrNotExist) {
		if err = r.Restic.Init(ctx, repo); err == nil {
			*created++
		}
	}
	if err != nil {
		st.Err = err.Error()
		return st
	}
	st.Ready = true
	snaps, err := r.Restic.Snapshots(ctx, repo)
	if err != nil {
		st.Err = err.Error()
		return st
	}
	st.Snapshots = len(snaps)
	for _, s := range snaps {
		if s.Time.After(st.Last) {
			st.Last = s.Time
		}
	}
	return st
}

func (r *Reconciler) setStatus(s map[string]SourceStatus) {
	r.mu.Lock()
	r.status = s
	r.mu.Unlock()
}

func (r *Reconciler) url() string {
	if r.URL != "" {
		return r.URL
	}
	return "http://" + Listen
}

func (r *Reconciler) authFile() string {
	if r.AuthFile != "" {
		return r.AuthFile
	}
	return AuthFile
}

// writeAccounts writes the htpasswd file for sources, keeping each existing hash that still matches its password (a
// new bcrypt hash differs every time, so rewriting them all would change the file on every pass). It reports whether
// the file changed.
func (r *Reconciler) writeAccounts(sources []config.Source) (bool, error) {
	path := r.authFile()
	current, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	old := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(current))
	for sc.Scan() {
		if user, hash, ok := strings.Cut(sc.Text(), ":"); ok {
			old[user] = hash
		}
	}
	cost := r.HashCost
	if cost == 0 {
		cost = bcrypt.DefaultCost
	}
	ids := make([]string, 0, len(sources))
	for _, s := range sources {
		ids = append(ids, s.ID)
	}
	sort.Strings(ids)
	var b bytes.Buffer
	for _, id := range ids {
		pw, _ := r.Secrets.Get(config.SourceRESTSecret(id))
		hash := old[id]
		if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) != nil {
			h, err := bcrypt.GenerateFromPassword([]byte(pw), cost)
			if err != nil {
				return false, err
			}
			hash = string(h)
		}
		fmt.Fprintf(&b, "%s:%s\n", id, hash)
	}
	if current != nil && bytes.Equal(current, b.Bytes()) {
		return false, nil
	}
	return true, writeAtomic(path, b.Bytes())
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".htpasswd-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	// 0640 in a setgid directory: rest-server's group reads it.
	if err := tmp.Chmod(0o640); err != nil {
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
	return os.Rename(tmp.Name(), path)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
