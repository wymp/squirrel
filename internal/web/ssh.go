package web

import (
	"context"
	"net/http"

	"github.com/wymp/squirrel/internal/sshkeys"
)

// SSH (task 0013): it's on by default (the author, 2026-12-27), and setup makes adding a key easy. The page and the
// wizard's step add a public key for the owner's login user, through the helper.

// SSHState is the owner's login user, whether sshd runs, and the keys it accepts.
type SSHState struct {
	User   string
	Active bool
	Keys   []sshkeys.Key
}

// SSHOps are the helper's SSH operations.
type SSHOps interface {
	SSHKeys(ctx context.Context) (SSHState, error)
	AddSSHKey(ctx context.Context, key string) (added bool, user string, err error)
}

type sshData struct {
	SSHState
	Err string
}

func (s *Server) sshData(ctx context.Context) *sshData {
	st, err := s.SSH.SSHKeys(ctx)
	d := &sshData{SSHState: st}
	if err != nil {
		d.Err = helperMessage(err)
	}
	return d
}

func (s *Server) sshPage(w http.ResponseWriter, r *http.Request) {
	if s.SSH == nil {
		http.NotFound(w, r)
		return
	}
	notice := ""
	if r.URL.Query().Get("added") != "" {
		notice = "Key added: log in with it over SSH."
	}
	s.renderSSH(w, r, http.StatusOK, "", notice)
}

func (s *Server) renderSSH(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string) {
	d := pageData{Title: "SSH", Nav: "settings", Doc: s.Config.Get(), Error: errMsg, Notice: notice, SSH: s.sshData(r.Context())}
	s.render(w, r, "ssh", status, d)
}

// addSSHKey adds a key from the SSH page, or from the setup wizard's step (next=setup), which goes on to the drive.
func (s *Server) addSSHKey(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	if s.SSH == nil {
		http.NotFound(w, r)
		return
	}
	wizard := r.PostFormValue("next") == "setup"
	fail := func(status int, msg string) {
		if wizard {
			s.renderSetup(w, r, status, "ssh", msg, nil)
			return
		}
		s.renderSSH(w, r, status, msg, "")
	}
	added, user, err := s.SSH.AddSSHKey(r.Context(), r.PostFormValue("key"))
	if err != nil {
		s.Log.Warn("adding an SSH key", "err", err)
		fail(http.StatusBadRequest, "The key wasn't added: "+helperMessage(err)+".")
		return
	}
	s.Log.Info("SSH key added", "user", user, "new", added)
	if wizard {
		http.Redirect(w, r, "/setup?step=drive", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings/ssh?added=1", http.StatusSeeOther)
}
