package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
)

// MetricsTokenSecret names the bearer token /metrics wants (S19, task 0064); none means metrics are off.
const MetricsTokenSecret = "metrics.token"

// MetricsWriter writes the unit's metrics in Prometheus' text format (metrics.Sources.Write).
type MetricsWriter func(ctx context.Context, w io.Writer) error

// metrics serves /metrics to a scraper with the token. It's refused (404) while metrics are off.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	token, _ := s.Secrets.Get(MetricsTokenSecret)
	if s.Metrics == nil || token == "" {
		http.NotFound(w, r)
		return
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(token)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="squirrel metrics"`)
		http.Error(w, "a bearer token is needed", http.StatusUnauthorized)
		return
	}
	var buf bytes.Buffer
	if err := s.Metrics(r.Context(), &buf); err != nil {
		s.Log.Error("metrics", "err", err)
		http.Error(w, "the metrics couldn't be collected", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

// metricsToken turns metrics on with a new token, or off.
func (s *Server) metricsToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	switch r.PostFormValue("action") {
	case "new":
		b := make([]byte, 24)
		if _, err := rand.Read(b); err != nil {
			s.renderNotifications(w, r, http.StatusInternalServerError, "Couldn't make a token.", "", nil, nil)
			return
		}
		if err := s.Secrets.Set(MetricsTokenSecret, base64.RawURLEncoding.EncodeToString(b)); err != nil {
			s.renderNotifications(w, r, http.StatusInternalServerError, "Couldn't save the token.", "", nil, nil)
			return
		}
		s.Log.Info("metrics token made")
		http.Redirect(w, r, "/settings/notifications?metrics=on#metrics", http.StatusSeeOther)
	case "off":
		if err := s.Secrets.Set(MetricsTokenSecret, ""); err != nil {
			s.renderNotifications(w, r, http.StatusInternalServerError, "Couldn't turn metrics off.", "", nil, nil)
			return
		}
		s.Log.Info("metrics turned off")
		http.Redirect(w, r, "/settings/notifications?metrics=off#metrics", http.StatusSeeOther)
	default:
		s.renderNotifications(w, r, http.StatusBadRequest, "The form was incomplete. Try again.", "", nil, nil)
	}
}
