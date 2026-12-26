package web

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/wymp/squirrel/internal/auth"
)

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if s.loggedIn(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, r, "login", http.StatusOK, pageData{Title: "Log in", FirstRun: !s.hasPassword()})
}

// login checks the admin password, or, before one is set, the setup code from the unit card.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	client := clientIP(r)
	firstRun := !s.hasPassword()
	fail := func(status int, msg string) {
		s.render(w, r, "login", status, pageData{Title: "Log in", FirstRun: firstRun, Error: msg})
	}
	if ok, wait := s.Limiter.Allow(client); !ok {
		w.Header().Set("Retry-After", itoa(int(wait.Seconds())+1))
		s.Log.Warn("login refused: rate limited", "client", client, "retry_in", wait.Round(time.Second))
		fail(http.StatusTooManyRequests, "Too many wrong attempts. Try again in "+wait.Round(time.Second).String()+".")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	secret := r.PostFormValue("secret")
	var ok bool
	if firstRun {
		var err error
		ok, err = s.CheckSetupCode(r.Context(), secret)
		if err != nil {
			s.Log.Error("checking the setup code", "err", err)
			fail(http.StatusInternalServerError, "The unit couldn't check the setup code. Try again in a minute.")
			return
		}
	} else {
		hash, _ := s.Secrets.Get(PasswordSecret)
		var err error
		ok, err = auth.VerifyPassword(hash, secret)
		if err != nil {
			s.Log.Error("checking the password", "err", err)
		}
	}
	if !ok {
		s.Limiter.Failure(client)
		s.Log.Warn("login failed", "client", client, "first_run", firstRun)
		if firstRun {
			fail(http.StatusUnauthorized, "That isn't this unit's setup code.")
		} else {
			fail(http.StatusUnauthorized, "Wrong password.")
		}
		return
	}
	s.Limiter.Success(client)
	token, err := s.Sessions.Create()
	if err != nil {
		s.Log.Error("creating a session", "err", err)
		fail(http.StatusInternalServerError, "Couldn't log you in. Try again.")
		return
	}
	s.setSession(w, token)
	s.Log.Info("login", "client", client, "first_run", firstRun)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil {
		_ = s.Sessions.Delete(c.Value)
	}
	s.clearSession(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	results, passes := s.Results()
	s.render(w, r, "overview", http.StatusOK, pageData{
		Title: "Overview", Nav: "overview", Results: results, Passes: passes, Doc: s.Config.Get(),
	})
}

func (s *Server) syncthingPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "syncthing", http.StatusOK, pageData{Title: "Syncthing", Nav: "syncthing"})
}

func (s *Server) passwordPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "password", http.StatusOK, pageData{Title: "Admin password", Nav: "settings", FirstRun: !s.hasPassword()})
}

// changePassword sets the admin password: the first time after a setup-code login, later with the current one. All
// other sessions end.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	firstRun := !s.hasPassword()
	fail := func(status int, msg string) {
		s.render(w, r, "password", status, pageData{Title: "Admin password", Nav: "settings", FirstRun: firstRun, Error: msg})
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	client := clientIP(r)
	if !firstRun {
		if ok, wait := s.Limiter.Allow(client); !ok {
			fail(http.StatusTooManyRequests, "Too many wrong attempts. Try again in "+wait.Round(time.Second).String()+".")
			return
		}
		hash, _ := s.Secrets.Get(PasswordSecret)
		if ok, _ := auth.VerifyPassword(hash, r.PostFormValue("current")); !ok {
			s.Limiter.Failure(client)
			fail(http.StatusUnauthorized, "The current password is wrong.")
			return
		}
		s.Limiter.Success(client)
	}
	pw, again := r.PostFormValue("password"), r.PostFormValue("again")
	if pw != again {
		fail(http.StatusBadRequest, "The two passwords don't match.")
		return
	}
	if err := auth.CheckPolicy(pw, s.UnitID); err != nil {
		fail(http.StatusBadRequest, "That password won't do: "+err.Error()+".")
		return
	}
	if firstRun {
		// The setup code is the first login; it mustn't become the password.
		if ok, err := s.CheckSetupCode(r.Context(), pw); err == nil && ok {
			fail(http.StatusBadRequest, "Choose a password of your own, not the setup code.")
			return
		}
	}
	hash, err := auth.HashPassword(pw)
	if err == nil {
		err = s.Secrets.Set(PasswordSecret, hash)
	}
	if err != nil {
		s.Log.Error("saving the password", "err", err)
		fail(http.StatusInternalServerError, "Couldn't save the password. Try again.")
		return
	}
	_ = s.Sessions.DeleteAll()
	token, err := s.Sessions.Create()
	if err == nil {
		s.setSession(w, token)
	}
	s.Log.Info("admin password changed", "client", client, "first_run", firstRun)
	s.render(w, r, "password", http.StatusOK, pageData{Title: "Admin password", Nav: "settings",
		Notice: "Password saved. Other devices have been logged out."})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
