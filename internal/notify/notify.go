// Package notify tells the owner about problems without their watching the dashboard (decision S14, task 0045): by
// push notification (ntfy), webhook (which also covers Home Assistant) and email.
//
// Problems are derived, not raised: each pass, the manager works out the current set of problems, each with a stable
// key, and the Tracker compares it with what it has already said. A new problem is sent once (after its grace period,
// for conditions that come and go), repeated daily while it lasts, and followed by a "resolved" message when it
// clears. A message that couldn't be delivered is tried again on the next pass.
package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/smtp"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wymp/squirrel/internal/atomicfile"
)

// Alert is a problem, or the news that one has cleared.
type Alert struct {
	Key     string `json:"key"` // stable: the same problem keeps its key, so it can update in place
	Title   string `json:"title"`
	Message string `json:"message"`
	// Resolved: the problem with this key has cleared.
	Resolved bool      `json:"resolved,omitempty"`
	Time     time.Time `json:"time"`
	// Grace is how long the problem must last before it's sent (for conditions that come and go).
	Grace time.Duration `json:"-"`
}

// Channel delivers alerts.
type Channel interface {
	Name() string
	Send(ctx context.Context, unit string, a Alert) error
}

var defaultClient = &http.Client{Timeout: 20 * time.Second}

func post(ctx context.Context, client *http.Client, url string, body []byte, headers map[string]string) error {
	if client == nil {
		client = defaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// Ntfy posts to an ntfy topic (https://ntfy.sh/<topic> or a self-hosted server).
type Ntfy struct {
	URL    string
	Token  string // optional access token
	Client *http.Client
}

func (n Ntfy) Name() string { return "ntfy" }

func (n Ntfy) Send(ctx context.Context, unit string, a Alert) error {
	h := map[string]string{"Title": unit + ": " + a.Title, "Tags": "warning", "Priority": "high"}
	if a.Resolved {
		h["Tags"], h["Priority"] = "white_check_mark", "default"
	}
	if n.Token != "" {
		h["Authorization"] = "Bearer " + n.Token
	}
	return post(ctx, n.Client, n.URL, []byte(a.Message), h)
}

// Webhook posts JSON: {"unit", "key", "status" ("problem" or "resolved"), "title", "message", "time"}. A Home
// Assistant webhook trigger takes it as it is.
type Webhook struct {
	URL    string
	Client *http.Client
}

func (w Webhook) Name() string { return "webhook" }

func (w Webhook) Send(ctx context.Context, unit string, a Alert) error {
	status := "problem"
	if a.Resolved {
		status = "resolved"
	}
	body, _ := json.Marshal(map[string]any{"unit": unit, "key": a.Key, "status": status, "title": a.Title, "message": a.Message, "time": a.Time})
	return post(ctx, w.Client, w.URL, body, map[string]string{"Content-Type": "application/json"})
}

// Email sends through an SMTP server: port 465 with TLS from the start, any other with STARTTLS (required before
// logging in, unless the server is this machine).
type Email struct {
	Host           string
	Port           int
	User, Password string
	From, To       string
	// TLSConfig is for tests; nil verifies the server's certificate.
	TLSConfig *tls.Config
}

func (e Email) Name() string { return "email" }

func (e Email) Send(ctx context.Context, unit string, a Alert) error {
	subject := "[" + unit + "] " + a.Title
	if a.Resolved {
		subject = "[" + unit + "] Resolved: " + a.Title
	}
	msg := "From: " + e.From + "\r\nTo: " + e.To + "\r\nSubject: " + headerSafe(subject) +
		"\r\nDate: " + a.Time.Format(time.RFC1123Z) + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
		strings.ReplaceAll(a.Message, "\n", "\r\n") + "\r\n"
	addr := net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
	tlsConf := e.TLSConfig
	if tlsConf == nil {
		tlsConf = &tls.Config{ServerName: e.Host}
	}
	d := net.Dialer{Timeout: 20 * time.Second}
	var conn net.Conn
	var err error
	if e.Port == 465 {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, tlsConf)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	} else {
		conn.SetDeadline(time.Now().Add(time.Minute))
	}
	c, err := smtp.NewClient(conn, e.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if e.Port != 465 {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConf); err != nil {
				return err
			}
		}
	}
	if e.User != "" {
		// PlainAuth refuses to send the password without TLS, except to localhost.
		if err := c.Auth(smtp.PlainAuth("", e.User, e.Password, e.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(e.From); err != nil {
		return err
	}
	if err := c.Rcpt(e.To); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func headerSafe(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }

// Remind is how often a lasting problem is sent again.
const Remind = 24 * time.Hour

// Tracker remembers what has been said about each problem.
type Tracker struct {
	Path     string // its state, so a restart doesn't repeat everything
	Unit     string
	Channels func() []Channel
	Now      func() time.Time
	Log      *slog.Logger

	mu sync.Mutex
}

// Known is a problem the tracker has seen.
type Known struct {
	Alert Alert     `json:"alert"`
	First time.Time `json:"first"`           // when it was first seen
	Sent  time.Time `json:"sent,omitzero"`   // when it was last delivered
	Error string    `json:"error,omitempty"` // the last delivery's failure
}

type state struct {
	Problems map[string]*Known `json:"problems"`
	// Unsent "resolved" messages, kept until they're delivered.
	Resolved []Alert `json:"resolved,omitempty"`
}

// Update takes the current problems, sends what's due, and returns the problems as they now stand.
func (t *Tracker) Update(ctx context.Context, current []Alert) ([]Known, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, err := t.read()
	if err != nil {
		return nil, err
	}
	now := t.now()
	var channels []Channel
	if t.Channels != nil {
		channels = t.Channels()
	}
	seen := map[string]bool{}
	for _, a := range current {
		seen[a.Key] = true
		k := st.Problems[a.Key]
		if k == nil {
			k = &Known{First: now}
			st.Problems[a.Key] = k
		}
		k.Alert = a
		if k.Alert.Time.IsZero() {
			k.Alert.Time = now
		}
		due := now.Sub(k.First) >= a.Grace && (k.Sent.IsZero() || now.Sub(k.Sent) >= Remind)
		if due && len(channels) > 0 {
			if err := t.send(ctx, channels, k.Alert); err != nil {
				k.Error = err.Error()
			} else {
				k.Sent, k.Error = now, ""
			}
		}
	}
	for key, k := range st.Problems {
		if seen[key] {
			continue
		}
		delete(st.Problems, key)
		if !k.Sent.IsZero() { // only clear what was said
			r := k.Alert
			r.Resolved, r.Time = true, now
			st.Resolved = append(st.Resolved, r)
		}
	}
	var unsent []Alert
	for _, r := range st.Resolved {
		if len(channels) == 0 {
			continue // nowhere to say it: drop it
		}
		if err := t.send(ctx, channels, r); err != nil && now.Sub(r.Time) < 7*24*time.Hour {
			unsent = append(unsent, r)
		}
	}
	st.Resolved = unsent
	if err := t.write(st); err != nil {
		return nil, err
	}
	return sorted(st), nil
}

// Problems returns the current problems, as last updated.
func (t *Tracker) Problems() []Known {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, err := t.read()
	if err != nil {
		return nil
	}
	return sorted(st)
}

// Test sends a test message on every channel and reports each one's result.
func (t *Tracker) Test(ctx context.Context) map[string]error {
	out := map[string]error{}
	if t.Channels == nil {
		return out
	}
	a := Alert{Key: "test", Title: "Test notification", Message: "Notifications from this squirrel unit work.", Resolved: true, Time: t.now()}
	for _, c := range t.Channels() {
		out[c.Name()] = c.Send(ctx, t.Unit, a)
	}
	return out
}

// send delivers a on every channel; it succeeds if any channel took it (the failures are logged).
func (t *Tracker) send(ctx context.Context, channels []Channel, a Alert) error {
	var errs []error
	for _, c := range channels {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := c.Send(cctx, t.Unit, a)
		cancel()
		if err != nil {
			t.log().Warn("notification not delivered", "channel", c.Name(), "key", a.Key, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", c.Name(), err))
		}
	}
	if len(errs) == len(channels) {
		return errors.Join(errs...)
	}
	return nil
}

func sorted(st *state) []Known {
	out := make([]Known, 0, len(st.Problems))
	for _, k := range st.Problems {
		out = append(out, *k)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].First.Before(out[j].First) || (out[i].First.Equal(out[j].First) && out[i].Alert.Key < out[j].Alert.Key)
	})
	return out
}

func (t *Tracker) read() (*state, error) {
	st := &state{Problems: map[string]*Known{}}
	data, err := os.ReadFile(t.Path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("notify: %s: %w", t.Path, err)
	}
	if st.Problems == nil {
		st.Problems = map[string]*Known{}
	}
	return st, nil
}

func (t *Tracker) write(st *state) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	_, err = atomicfile.WriteIfChanged(t.Path, append(data, '\n'), 0o600)
	return err
}

func (t *Tracker) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *Tracker) log() *slog.Logger {
	if t.Log != nil {
		return t.Log
	}
	return slog.Default()
}
