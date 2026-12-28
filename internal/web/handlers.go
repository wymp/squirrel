package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/auth"
	"github.com/wymp/squirrel/internal/config"
)

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if s.loggedIn(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	reset := r.URL.Query().Get("reset") != "" && s.hasPassword()
	s.render(w, r, "login", http.StatusOK, pageData{Title: "Log in", FirstRun: !s.hasPassword(), Reset: reset})
}

// resetPassword forgets the admin password once the setup code from the unit card is given (tasks 0018, 0047): every
// session ends, the one who reset it is logged in, and they choose a new password as on the first run.
func (s *Server) resetPassword(w http.ResponseWriter, r *http.Request) {
	client := clientIP(r)
	fail := func(status int, msg string) {
		s.render(w, r, "login", status, pageData{Title: "Log in", Reset: true, Error: msg})
	}
	if ok, wait := s.Limiter.Allow(client); !ok {
		w.Header().Set("Retry-After", itoa(int(wait.Seconds())+1))
		s.Log.Warn("password reset refused: rate limited", "client", client, "retry_in", wait.Round(time.Second))
		fail(http.StatusTooManyRequests, "Too many wrong attempts. Try again in "+wait.Round(time.Second).String()+".")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	ok, err := s.CheckSetupCode(r.Context(), r.PostFormValue("secret"))
	if err != nil {
		s.Log.Error("checking the setup code", "err", err)
		fail(http.StatusInternalServerError, "The unit couldn't check the setup code. Try again in a minute.")
		return
	}
	if !ok {
		s.Limiter.Failure(client)
		s.Log.Warn("password reset failed", "client", client)
		fail(http.StatusUnauthorized, "That isn't this unit's setup code.")
		return
	}
	s.Limiter.Success(client)
	if err := s.Sessions.DeleteAll(); err != nil {
		s.Log.Error("ending sessions", "err", err)
		fail(http.StatusInternalServerError, "Couldn't reset the password. Try again.")
		return
	}
	if err := s.Secrets.Set(PasswordSecret, ""); err != nil {
		s.Log.Error("forgetting the password", "err", err)
		fail(http.StatusInternalServerError, "Couldn't reset the password. Try again.")
		return
	}
	token, err := s.Sessions.Create()
	if err != nil {
		s.Log.Error("creating a session", "err", err)
		fail(http.StatusInternalServerError, "The password was reset; log in with the setup code.")
		return
	}
	s.setSession(w, token)
	s.Log.Warn("admin password reset with the setup code", "client", client)
	http.Redirect(w, r, "/settings/password", http.StatusSeeOther)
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
	if firstRun && !s.Config.Get().Unit.SetupComplete {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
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

// publicPage shows the public address (S09, task 0026): a DuckDNS name, optionally the owner's own domain, or an own
// domain Let's Encrypt checks directly; and the state of Caddy's reconciler.
func (s *Server) publicPage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	if r.URL.Query().Get("saved") == "on" {
		notice = "Saved. Getting the certificate takes a minute or two; the state below updates when it's done."
	} else if r.URL.Query().Get("saved") == "off" {
		notice = "Turned off: the unit is reachable on your home network only."
	}
	s.renderPublic(w, r, http.StatusOK, "", notice, nil)
}

func (s *Server) renderPublic(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string, form *config.Public) {
	if wizardNext(r) != "" {
		s.renderSetup(w, r, status, wizardStep(r), errMsg, form)
		return
	}
	doc := s.Config.Get()
	token, _ := s.Secrets.Get(config.DuckDNSTokenSecret)
	d := pageData{
		Title: "Public address", Nav: "settings", Doc: doc, Public: doc.Public, HasToken: token != "",
		Error: errMsg, Notice: notice,
	}
	if form != nil {
		d.Public = *form
	}
	if results, _ := s.Results(); results != nil {
		if res, ok := results["caddy"]; ok {
			d.Caddy = &res
		}
	}
	if s.Certificate != nil {
		if c := s.Certificate(); c != nil && c.Name == doc.Public.Name {
			d.Cert, d.Now = c, time.Now()
		}
	}
	s.render(w, r, "public", status, d)
}

// savePublic sets or removes the public address. The token is stored first, inside the configuration update, so the
// reconcilers that the update triggers see both.
func (s *Server) savePublic(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	rev, err := strconv.ParseInt(r.PostFormValue("revision"), 10, 64)
	if err != nil {
		s.renderPublic(w, r, http.StatusBadRequest, "The form was incomplete. Try again.", "", nil)
		return
	}
	clean := func(v string) string { return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(v)), ".") }
	var form config.Public
	saved := "off"
	if r.PostFormValue("action") == "remove" {
		_, err = s.Config.Update(rev, func(d *config.Document) error {
			d.Public = config.Public{}
			return s.Secrets.Set(config.DuckDNSTokenSecret, "")
		})
	} else {
		direct := r.PostFormValue("proof") == "direct"
		duck := strings.TrimSuffix(clean(r.PostFormValue("duckdns")), ".duckdns.org")
		form = config.Public{Name: clean(r.PostFormValue("name")), DuckDNS: duck, Direct: direct}
		if direct {
			form.DuckDNS = "" // what the DuckDNS fields still hold doesn't apply
		}
		if v := strings.TrimSpace(r.PostFormValue("port")); v != "" {
			if form.Port, err = strconv.Atoi(v); err != nil || form.Port < 1 || form.Port > 65535 {
				s.renderPublic(w, r, http.StatusBadRequest, "The outside port is a number from 1 to 65535.", "", &form)
				return
			}
		}
		token := clean(r.PostFormValue("token"))
		existing, _ := s.Secrets.Get(config.DuckDNSTokenSecret)
		if form.Name == "" && duck != "" && !direct {
			form.Name = form.DuckDNSName()
		}
		switch {
		case direct:
			token, err = "", form.Check()
		case duck == "":
			err = errors.New("enter your DuckDNS name")
		case token == "" && existing == "":
			err = errors.New("enter your DuckDNS token: it's at the top of duckdns.org once you've logged in")
		case token != "" && !config.ValidDuckDNSToken(token):
			err = errors.New("that isn't a DuckDNS token: it's 36 characters, like 0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b")
		default:
			err = form.Check()
		}
		if err != nil {
			s.renderPublic(w, r, http.StatusBadRequest, capitalize(err.Error())+".", "", &form)
			return
		}
		_, err = s.Config.Update(rev, func(d *config.Document) error {
			d.Public = form
			if direct && existing != "" {
				return s.Secrets.Set(config.DuckDNSTokenSecret, "") // no longer used: don't keep it
			}
			if token != "" {
				return s.Secrets.Set(config.DuckDNSTokenSecret, token)
			}
			return nil
		})
		saved = "on"
	}
	switch {
	case errors.Is(err, config.ErrStale):
		s.renderPublic(w, r, http.StatusConflict, "The settings changed in another window. Here they are now; try again.", "", nil)
	case err != nil:
		s.Log.Error("saving the public address", "err", err)
		s.renderPublic(w, r, http.StatusInternalServerError, "Couldn't save. Try again.", "", &form)
	default:
		s.Log.Info("public address changed", "name", form.Name)
		if next := wizardNext(r); next != "" {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/settings/public?saved="+saved, http.StatusSeeOther)
	}
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
