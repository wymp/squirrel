// Package tunnel relays a backup target that can't accept inbound connections through one of its owner's hubs
// (decisions S08, O3): the target dials out to the hub over SSH over WebSocket, through the hub's existing HTTPS
// port, and the hub gives each connected target a local listener that Caddy exposes at /targets/<target ID>/.
//
// Security properties:
//   - Fail closed: the hub accepts only target keys it has been given; with none, nobody connects.
//   - Revocation is immediate: revoking a target closes its session and its listener.
//   - The target pins the hub's host key, learned at pairing.
//
// Each connection to a target's listener becomes one SSH channel of type "squirrel-relay", which the target
// connects to its local service (rest-server).
package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

const (
	channelType      = "squirrel-relay"
	keepaliveRequest = "keepalive@squirrel"
	// KeepaliveInterval is how often each side checks the other is still there.
	KeepaliveInterval = 25 * time.Second
)

// Server is the hub's side.
type Server struct {
	hostKey ssh.Signer
	log     *slog.Logger
	// listen makes a target's local listener; by default a loopback TCP port.
	listen func(targetID string) (net.Listener, error)

	mu       sync.Mutex
	keys     map[string]string // authorized key (wire format) -> target ID
	sessions map[string]*session
}

type session struct {
	conn     *ssh.ServerConn
	listener net.Listener
}

// NewServer returns a hub-side server with the given host key and no authorized targets.
func NewServer(hostKey ssh.Signer, log *slog.Logger) *Server {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Server{
		hostKey:  hostKey,
		log:      log,
		listen:   func(string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") },
		keys:     map[string]string{},
		sessions: map[string]*session{},
	}
}

// Authorize lets the target with this public key connect.
func (s *Server) Authorize(targetID string, key ssh.PublicKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[string(key.Marshal())] = targetID
}

// Revoke removes a target's keys and closes its session and listener at once.
func (s *Server) Revoke(targetID string) {
	s.mu.Lock()
	for k, id := range s.keys {
		if id == targetID {
			delete(s.keys, k)
		}
	}
	sess := s.sessions[targetID]
	delete(s.sessions, targetID)
	s.mu.Unlock()
	if sess != nil {
		sess.listener.Close()
		sess.conn.Close()
		s.log.Info("target revoked; session closed", "target", targetID)
	}
}

// Addr returns the address of a connected target's local listener, or "" if it isn't connected.
func (s *Server) Addr(targetID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess := s.sessions[targetID]; sess != nil {
		return sess.listener.Addr().String()
	}
	return ""
}

// ServeHTTP accepts a target's WebSocket connection and serves its tunnel until it ends.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(-1)
	conn := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
	defer conn.Close()

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.mu.Lock()
			id, ok := s.keys[string(key.Marshal())]
			s.mu.Unlock()
			if !ok {
				return nil, errors.New("unknown target key")
			}
			return &ssh.Permissions{Extensions: map[string]string{"target": id}}, nil
		},
	}
	cfg.AddHostKey(s.hostKey)
	sconn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		s.log.Warn("tunnel handshake refused", "remote", r.RemoteAddr, "err", err)
		return
	}
	defer sconn.Close()
	targetID := sconn.Permissions.Extensions["target"]
	go ssh.DiscardRequests(reqs)
	go rejectChannels(chans)

	ln, err := s.listen(targetID)
	if err != nil {
		s.log.Error("listener for target", "target", targetID, "err", err)
		return
	}
	s.mu.Lock()
	if old := s.sessions[targetID]; old != nil { // a reconnect replaces the stale session
		old.listener.Close()
		old.conn.Close()
	}
	s.sessions[targetID] = &session{conn: sconn, listener: ln}
	s.mu.Unlock()
	s.log.Info("target connected", "target", targetID, "listener", ln.Addr().String())

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.relay(sconn, c)
		}
	}()
	go keepalive(sconn, func() { sconn.Close() })
	_ = sconn.Wait()

	s.mu.Lock()
	if cur := s.sessions[targetID]; cur != nil && cur.conn == sconn {
		delete(s.sessions, targetID)
	}
	s.mu.Unlock()
	ln.Close()
	s.log.Info("target disconnected", "target", targetID)
}

func (s *Server) relay(sconn *ssh.ServerConn, c net.Conn) {
	defer c.Close()
	ch, reqs, err := sconn.OpenChannel(channelType, nil)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	pipe(c, ch)
}

// Client is the target's side.
type Client struct {
	URL       string        // the hub's tunnel endpoint, wss://<hub>/tunnel/
	Key       ssh.Signer    // the target's key, made at pairing
	HostKey   ssh.PublicKey // the hub's host key, pinned at pairing
	LocalAddr string        // the service to expose (rest-server), e.g. 127.0.0.1:8000
	HTTP      *http.Client  // for the WebSocket dial (TLS settings); nil for the default
	MaxDelay  time.Duration // the reconnect back-off cap; 0 for 30 s
	Log       *slog.Logger
}

// Run keeps the tunnel up until ctx is done, reconnecting with capped exponential back-off.
func (c *Client) Run(ctx context.Context) error {
	log := c.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	maxDelay := c.MaxDelay
	if maxDelay == 0 {
		maxDelay = 30 * time.Second
	}
	delay := time.Second
	for {
		start := time.Now()
		err := c.once(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(start) > time.Minute {
			delay = time.Second // it was up for a while; start backing off afresh
		}
		log.Warn("tunnel down; reconnecting", "err", err, "in", delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, maxDelay)
	}
}

func (c *Client) once(ctx context.Context) error {
	dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	ws, _, err := websocket.Dial(dialCtx, c.URL, &websocket.DialOptions{HTTPClient: c.HTTP})
	cancel()
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	ws.SetReadLimit(-1)
	conn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	defer conn.Close()
	cfg := &ssh.ClientConfig{
		User:            "target",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(c.Key)},
		HostKeyCallback: ssh.FixedHostKey(c.HostKey),
		Timeout:         30 * time.Second,
	}
	sconn, chans, reqs, err := ssh.NewClientConn(conn, "hub", cfg)
	if err != nil {
		return fmt.Errorf("handshake: %w", err)
	}
	defer sconn.Close()
	go ssh.DiscardRequests(reqs)
	go keepalive(sconn, func() { sconn.Close() })
	go func() {
		<-ctx.Done()
		sconn.Close()
	}()
	for nc := range chans {
		if nc.ChannelType() != channelType {
			_ = nc.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		go func() {
			local, err := net.DialTimeout("tcp", c.LocalAddr, 10*time.Second)
			if err != nil {
				_ = nc.Reject(ssh.ConnectionFailed, "local service unavailable")
				return
			}
			ch, reqs, err := nc.Accept()
			if err != nil {
				local.Close()
				return
			}
			go ssh.DiscardRequests(reqs)
			pipe(local, ch)
			local.Close()
		}()
	}
	return errors.New("connection closed")
}

// keepalive closes the connection when the other side stops answering.
func keepalive(conn ssh.Conn, closeFn func()) {
	t := time.NewTicker(KeepaliveInterval)
	defer t.Stop()
	for range t.C {
		done := make(chan error, 1)
		go func() {
			_, _, err := conn.SendRequest(keepaliveRequest, true, nil)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				closeFn()
				return
			}
		case <-time.After(2 * KeepaliveInterval):
			closeFn()
			return
		}
	}
}

func rejectChannels(chans <-chan ssh.NewChannel) {
	for nc := range chans {
		_ = nc.Reject(ssh.Prohibited, "targets don't open channels")
	}
}

// pipe copies both ways until either side finishes.
func pipe(a net.Conn, b ssh.Channel) {
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(b, a); _ = b.CloseWrite(); done <- struct{}{} }()
	go func() { _, _ = io.Copy(a, b); done <- struct{}{} }()
	<-done
	<-done
	b.Close()
}
