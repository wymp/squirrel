package notify

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fake struct {
	name string
	got  []Alert
	err  error
}

func (f *fake) Name() string { return f.name }
func (f *fake) Send(_ context.Context, _ string, a Alert) error {
	if f.err != nil {
		return f.err
	}
	f.got = append(f.got, a)
	return nil
}

func TestTracker(t *testing.T) {
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	ch := &fake{name: "fake"}
	var channels []Channel
	tr := &Tracker{Path: filepath.Join(t.TempDir(), "alerts.json"), Unit: "squirrel-0a1b2c3d",
		Channels: func() []Channel { return channels }, Now: func() time.Time { return now }}
	ctx := context.Background()
	disk := Alert{Key: "backup:a:b", Title: "Backup failed", Message: "Docs to Grandma's: refused"}
	flappy := Alert{Key: "reconciler:caddy", Title: "Caddy", Message: "x", Grace: time.Hour}

	// No channel yet: problems are tracked, not sent; once there's a channel, they go.
	if got, err := tr.Update(ctx, []Alert{disk}); err != nil || len(got) != 1 || !got[0].Sent.IsZero() {
		t.Fatalf("%+v %v", got, err)
	}
	channels = []Channel{ch}
	tr.Update(ctx, []Alert{disk, flappy})
	if len(ch.got) != 1 || ch.got[0].Key != disk.Key {
		t.Fatalf("sent %+v", ch.got)
	}
	// Not again on the next pass; the flappy one after its grace; a day later, a reminder.
	now = now.Add(5 * time.Minute)
	tr.Update(ctx, []Alert{disk, flappy})
	if len(ch.got) != 1 {
		t.Fatalf("repeated: %+v", ch.got)
	}
	now = now.Add(time.Hour)
	tr.Update(ctx, []Alert{disk, flappy})
	if len(ch.got) != 2 || ch.got[1].Key != flappy.Key {
		t.Fatalf("grace: %+v", ch.got)
	}
	now = now.Add(Remind)
	tr.Update(ctx, []Alert{disk, flappy})
	if len(ch.got) != 4 {
		t.Fatalf("reminders: %+v", ch.got)
	}
	// It clears: one "resolved"; a flappy problem that cleared within its grace says nothing.
	short := Alert{Key: "short", Title: "Short", Grace: time.Hour}
	tr.Update(ctx, []Alert{flappy, short})
	got, _ := tr.Update(ctx, []Alert{flappy})
	if len(ch.got) != 5 || !ch.got[4].Resolved || ch.got[4].Key != disk.Key || len(got) != 1 {
		t.Fatalf("resolved: %+v, now %+v", ch.got, got)
	}
	// A delivery that fails is tried again; so is a "resolved".
	ch.err = errors.New("offline")
	tr.Update(ctx, nil)
	ch.err = nil
	tr.Update(ctx, nil)
	if last := ch.got[len(ch.got)-1]; !last.Resolved || last.Key != flappy.Key {
		t.Fatalf("resolved retried: %+v", ch.got)
	}
	// State survives a restart.
	tr.Update(ctx, []Alert{disk})
	tr2 := &Tracker{Path: tr.Path, Channels: tr.Channels, Now: tr.Now}
	n := len(ch.got)
	tr2.Update(ctx, []Alert{disk})
	if len(ch.got) != n || len(tr2.Problems()) != 1 {
		t.Errorf("a restart repeated a problem: %+v", ch.got[n:])
	}
}

func TestNtfyAndWebhook(t *testing.T) {
	var reqs []*http.Request
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		reqs, bodies = append(reqs, r), append(bodies, string(b))
	}))
	defer srv.Close()
	a := Alert{Key: "k", Title: "Backup failed", Message: "details", Time: time.Unix(0, 0).UTC()}
	if err := (Ntfy{URL: srv.URL + "/topic", Token: "tk"}).Send(context.Background(), "squirrel-0a1b2c3d", a); err != nil {
		t.Fatal(err)
	}
	r := reqs[0]
	if r.URL.Path != "/topic" || r.Header.Get("Title") != "squirrel-0a1b2c3d: Backup failed" || r.Header.Get("Authorization") != "Bearer tk" || bodies[0] != "details" || r.Header.Get("Priority") != "high" {
		t.Errorf("ntfy: %v %q", r.Header, bodies[0])
	}
	a.Resolved = true
	if err := (Webhook{URL: srv.URL + "/hook"}).Send(context.Background(), "squirrel-0a1b2c3d", a); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal([]byte(bodies[1]), &m)
	if m["status"] != "resolved" || m["key"] != "k" || m["unit"] != "squirrel-0a1b2c3d" {
		t.Errorf("webhook: %s", bodies[1])
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "nope", http.StatusForbidden) }))
	defer bad.Close()
	if err := (Webhook{URL: bad.URL}).Send(context.Background(), "u", a); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("a refused webhook: %v", err)
	}
}

// fakeSMTP is just enough of an SMTP server to receive one message (no TLS, no login).
func fakeSMTP(t *testing.T) (int, chan string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	out := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		say := func(s string) { io.WriteString(c, s+"\r\n") }
		say("220 fake")
		var data strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"):
				say("250 fake")
			case strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "RCPT"):
				data.WriteString(strings.TrimSpace(line) + "\n")
				say("250 ok")
			case cmd == "DATA":
				say("354 go")
				for {
					l, _ := r.ReadString('\n')
					if l == ".\r\n" {
						break
					}
					data.WriteString(l)
				}
				say("250 ok")
			case cmd == "QUIT":
				say("221 bye")
				out <- data.String()
				return
			default:
				say("250 ok")
			}
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, out
}

func TestEmail(t *testing.T) {
	port, got := fakeSMTP(t)
	e := Email{Host: "127.0.0.1", Port: port, From: "squirrel@example.org", To: "owner@example.org"}
	a := Alert{Title: "Backup failed\r\nBcc: someone", Message: "line 1\nline 2", Time: time.Now()}
	if err := e.Send(context.Background(), "squirrel-0a1b2c3d", a); err != nil {
		t.Fatal(err)
	}
	msg := <-got
	for _, want := range []string{"MAIL FROM:<squirrel@example.org>", "RCPT TO:<owner@example.org>", "Subject: [squirrel-0a1b2c3d] Backup failed  Bcc: someone\r\n", "line 1\r\nline 2"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
}
