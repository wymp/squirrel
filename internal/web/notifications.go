package web

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/notify"
)

// Settings → Notifications (task 0045): where problems are sent, a test, and the problems as they stand.

// Alerts is the notification tracker, as the dashboard uses it.
type Alerts interface {
	Problems() []notify.Known
	Test(ctx context.Context) map[string]error
}

type testResult struct {
	Channel string
	Err     string
}

func (s *Server) notificationsPage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	switch {
	case r.URL.Query().Get("saved") != "":
		notice = "Saved."
	case r.URL.Query().Get("metrics") == "on":
		notice = "Metrics are on, with a new token; an old one no longer works."
	case r.URL.Query().Get("metrics") == "off":
		notice = "Metrics are off."
	}
	s.renderNotifications(w, r, http.StatusOK, "", notice, nil, nil)
}

func (s *Server) renderNotifications(w http.ResponseWriter, r *http.Request, status int, errMsg, notice string, form *config.Notify, tests []testResult) {
	doc := s.Config.Get()
	d := pageData{Title: "Notifications", Nav: "settings", Doc: doc, Notify: doc.Notify, Error: errMsg, Notice: notice, Tests: tests}
	if form != nil {
		d.Notify = *form
	}
	_, d.HasNtfyToken = s.secretSet(config.NtfyTokenSecret)
	_, d.HasEmailPassword = s.secretSet(config.EmailPasswordSecret)
	d.MetricsToken, _ = s.secretSet(MetricsTokenSecret)
	d.MetricsURL = "https://" + r.Host + "/metrics"
	if s.Alerts != nil {
		d.Problems = s.Alerts.Problems()
	}
	s.render(w, r, "notifications", status, d)
}

func (s *Server) secretSet(name string) (string, bool) {
	v, _ := s.Secrets.Get(name)
	return v, v != ""
}

func (s *Server) saveNotifications(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	rev, err := strconv.ParseInt(r.PostFormValue("revision"), 10, 64)
	if err != nil {
		s.renderNotifications(w, r, http.StatusBadRequest, "The form was incomplete. Try again.", "", nil, nil)
		return
	}
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	form := config.Notify{
		Ntfy: v("ntfy"), Webhook: v("webhook"),
		Email: config.Email{Host: strings.ToLower(strings.TrimSuffix(v("smtp_host"), ".")), User: v("smtp_user"), From: v("from"), To: v("to")},
	}
	if p := v("smtp_port"); p != "" {
		if form.Email.Port, err = strconv.Atoi(p); err != nil {
			s.renderNotifications(w, r, http.StatusBadRequest, "The mail server's port is a number, like 587.", "", &form, nil)
			return
		}
	}
	if err := form.Check(); err != nil {
		s.renderNotifications(w, r, http.StatusBadRequest, "Check the settings: "+err.Error()+".", "", &form, nil)
		return
	}
	_, err = s.Config.Update(rev, func(d *config.Document) error {
		d.Notify = form
		// A secret field left empty keeps the saved one; a channel turned off forgets it.
		if t := r.PostFormValue("ntfy_token"); t != "" || form.Ntfy == "" {
			if err := s.Secrets.Set(config.NtfyTokenSecret, strings.TrimSpace(t)); err != nil {
				return err
			}
		}
		if p := r.PostFormValue("smtp_password"); p != "" || form.Email.Host == "" {
			if err := s.Secrets.Set(config.EmailPasswordSecret, p); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.Log.Error("saving notifications", "err", err)
		s.renderNotifications(w, r, http.StatusConflict, "Couldn't save (it may have changed meanwhile). Try again.", "", &form, nil)
		return
	}
	s.Log.Info("notification settings changed")
	http.Redirect(w, r, "/settings/notifications?saved=1", http.StatusSeeOther)
}

func (s *Server) testNotifications(w http.ResponseWriter, r *http.Request) {
	if s.Alerts == nil {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	res := s.Alerts.Test(ctx)
	if len(res) == 0 {
		s.renderNotifications(w, r, http.StatusOK, "Set up a channel first.", "", nil, nil)
		return
	}
	var tests []testResult
	for ch, err := range res {
		t := testResult{Channel: ch}
		if err != nil {
			t.Err = err.Error()
		}
		tests = append(tests, t)
	}
	sort.Slice(tests, func(i, j int) bool { return tests[i].Channel < tests[j].Channel })
	s.renderNotifications(w, r, http.StatusOK, "", "", nil, tests)
}
