package tunnel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func signer(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// setup starts a hub with a tunnel endpoint and a target-side service, and returns them plus a client for the target.
func setup(t *testing.T) (*Server, *httptest.Server, *Client) {
	t.Helper()
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); ok && (u != "hub-aaaaaa" || p != "pw" || r.Header.Get("Cookie") != "") {
			http.Error(w, "credentials or cookies mangled", http.StatusTeapot)
			return
		}
		io.WriteString(w, "rest-server says hi: "+r.URL.Path)
	}))
	t.Cleanup(service.Close)
	hostKey := signer(t)
	srv := NewServer(hostKey, nil)
	hub := httptest.NewServer(srv)
	t.Cleanup(hub.Close)
	client := &Client{
		URL:       "ws" + strings.TrimPrefix(hub.URL, "http") + "/tunnel/",
		Key:       signer(t),
		HostKey:   hostKey.PublicKey(),
		LocalAddr: strings.TrimPrefix(service.URL, "http://"),
		MaxDelay:  200 * time.Millisecond,
	}
	return srv, hub, client
}

func run(t *testing.T, c *Client) context.CancelFunc {
	ctx, cancel := context.WithCancel(context.Background())
	go c.Run(ctx)
	t.Cleanup(cancel)
	return cancel
}

func waitAddr(t *testing.T, s *Server, id string, want bool) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		addr := s.Addr(id)
		if (addr != "") == want {
			return addr
		}
		if time.Now().After(deadline) {
			t.Fatalf("target %s connected=%v never happened", id, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func get(t *testing.T, addr, path string) (string, error) {
	t.Helper()
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func TestRelay(t *testing.T) {
	srv, _, client := setup(t)
	srv.Authorize("t1", client.Key.PublicKey())
	run(t, client)
	addr := waitAddr(t, srv, "t1", true)
	for i := 0; i < 20; i++ { // many requests, each its own channel
		body, err := get(t, addr, "/repo/config")
		if err != nil || body != "rest-server says hi: /repo/config" {
			t.Fatalf("relay: %q %v", body, err)
		}
	}
}

func TestFailsClosedWithNoKeys(t *testing.T) {
	srv, _, client := setup(t)
	run(t, client)
	time.Sleep(500 * time.Millisecond)
	if srv.Addr("t1") != "" || len(srv.sessions) != 0 {
		t.Fatal("a target connected to a hub with no authorized keys")
	}
}

func TestRejectsUnknownKey(t *testing.T) {
	srv, _, client := setup(t)
	srv.Authorize("t1", signer(t).PublicKey()) // some other target's key
	run(t, client)
	time.Sleep(500 * time.Millisecond)
	srv.mu.Lock()
	n := len(srv.sessions)
	srv.mu.Unlock()
	if n != 0 {
		t.Fatal("unknown key accepted")
	}
}

func TestTargetRefusesWrongHostKey(t *testing.T) {
	srv, _, client := setup(t)
	srv.Authorize("t1", client.Key.PublicKey())
	client.HostKey = signer(t).PublicKey() // pinned to a different hub
	run(t, client)
	time.Sleep(500 * time.Millisecond)
	if srv.Addr("t1") != "" {
		t.Fatal("target connected to a hub whose host key it didn't pin")
	}
}

func TestRevokeIsImmediate(t *testing.T) {
	srv, _, client := setup(t)
	srv.Authorize("t1", client.Key.PublicKey())
	run(t, client)
	addr := waitAddr(t, srv, "t1", true)
	srv.Revoke("t1")
	if srv.Addr("t1") != "" {
		t.Fatal("session still registered after revoke")
	}
	if _, err := get(t, addr, "/"); err == nil {
		t.Fatal("listener still answering after revoke")
	}
	time.Sleep(800 * time.Millisecond) // the client keeps retrying; it must stay out
	if srv.Addr("t1") != "" {
		t.Fatal("revoked target reconnected")
	}
}

func TestReconnects(t *testing.T) {
	srv, _, client := setup(t)
	srv.Authorize("t1", client.Key.PublicKey())
	run(t, client)
	old := waitAddr(t, srv, "t1", true)
	srv.mu.Lock()
	srv.sessions["t1"].conn.Close() // the network drops
	srv.mu.Unlock()
	var addr string
	deadline := time.Now().Add(5 * time.Second)
	for addr = srv.Addr("t1"); addr == "" || addr == old; addr = srv.Addr("t1") {
		if time.Now().After(deadline) {
			t.Fatal("no reconnect")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if body, err := get(t, addr, "/again"); err != nil || !strings.HasSuffix(body, "/again") {
		t.Fatalf("after reconnect: %q %v", body, err)
	}
}

// The hub's relay handler: /targets/<id>/restic/<path> reaches <path> on the target's service, straight through the
// SSH session (no listener), with the client's credentials and without its cookies.
func TestRelayHandler(t *testing.T) {
	srv, _, client := setup(t)
	relay := httptest.NewServer(srv.RelayHandler())
	defer relay.Close()
	do := func(method, path string) (int, string) {
		req, _ := http.NewRequest(method, relay.URL+path, strings.NewReader("data"))
		req.SetBasicAuth("hub-aaaaaa", "pw")
		req.Header.Set("Cookie", "squirrel_session=secret")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := do("GET", "/targets/t1/restic/repo/config"); code != http.StatusBadGateway {
		t.Errorf("not connected: %d", code)
	}
	if code, _ := do("GET", "/targets/t1/other/x"); code != http.StatusNotFound {
		t.Errorf("outside restic/: %d", code)
	}
	srv.Authorize("t1", client.Key.PublicKey())
	run(t, client)
	waitAddr(t, srv, "t1", true)
	if !client.Connected() || !srv.Connected("t1") {
		t.Error("not reported connected")
	}
	code, body := do("POST", "/targets/t1/restic/repo/data/abc")
	if code != http.StatusOK || body != "rest-server says hi: /repo/data/abc" {
		t.Errorf("relayed: %d %q", code, body)
	}
}
