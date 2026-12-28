package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// Args is an operation's arguments. Validate rejects anything the operation shouldn't act on.
type Args interface {
	Validate() error
}

// NoArgs is for operations that take none.
type NoArgs struct{}

// Validate implements Args.
func (*NoArgs) Validate() error { return nil }

// Redacter is implemented by arguments that carry secrets: the audit log records Redacted() instead.
type Redacter interface {
	Redacted() any
}

// Op is one operation the helper performs.
type Op struct {
	Name string
	// Exclusive operations run one at a time (anything that changes the system); others run concurrently.
	Exclusive bool
	// Quiet operations are read-only polls: a success is audited at debug level, so it isn't kept; a failure still is.
	Quiet bool
	run   func(ctx context.Context, raw json.RawMessage) (args any, result any, err error)
}

type argsPtr[T any] interface {
	*T
	Args
}

// Quietly marks a read-only operation polled often enough that auditing each success would flood the log.
func (o Op) Quietly() Op {
	o.Quiet = true
	return o
}

// Define makes an operation whose arguments decode strictly into T and are validated before fn runs.
func Define[T any, P argsPtr[T]](name string, exclusive bool, fn func(ctx context.Context, args P) (any, error)) Op {
	return Op{
		Name:      name,
		Exclusive: exclusive,
		run: func(ctx context.Context, raw json.RawMessage) (any, any, error) {
			p := P(new(T))
			if len(bytes.TrimSpace(raw)) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				dec := json.NewDecoder(bytes.NewReader(raw))
				dec.DisallowUnknownFields()
				if err := dec.Decode(p); err != nil {
					return nil, nil, fmt.Errorf("bad arguments: %w", err)
				}
				if dec.More() {
					return nil, nil, errors.New("bad arguments: trailing data")
				}
			}
			if err := p.Validate(); err != nil {
				return p, nil, fmt.Errorf("invalid arguments: %w", err)
			}
			res, err := fn(ctx, p)
			return p, res, err
		},
	}
}

// Server answers requests on a listener.
type Server struct {
	ops     map[string]Op
	allowed map[uint32]bool
	audit   *slog.Logger
	timeout time.Duration

	exclusive sync.Mutex
	wg        sync.WaitGroup
}

// NewServer serves ops to peers whose uid is in allowedUIDs. Each request is logged to audit.
func NewServer(ops []Op, allowedUIDs []uint32, audit *slog.Logger) (*Server, error) {
	s := &Server{ops: map[string]Op{}, allowed: map[uint32]bool{}, audit: audit, timeout: 30 * time.Minute}
	for _, op := range ops {
		if op.Name == "" || op.run == nil {
			return nil, fmt.Errorf("helper: operation %q is incomplete", op.Name)
		}
		if _, dup := s.ops[op.Name]; dup {
			return nil, fmt.Errorf("helper: operation %q defined twice", op.Name)
		}
		s.ops[op.Name] = op
	}
	for _, uid := range allowedUIDs {
		s.allowed[uid] = true
	}
	return s, nil
}

// Serve accepts connections until ctx ends or the listener fails, then waits for running operations to finish.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	defer s.wg.Wait()
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		uc, ok := conn.(*net.UnixConn)
		if !ok {
			conn.Close()
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handle(ctx, uc)
		}()
	}
}

func (s *Server) handle(ctx context.Context, conn *net.UnixConn) {
	defer conn.Close()
	cred, err := peerCred(conn)
	if err != nil {
		s.audit.Warn("rejected", "reason", "no peer credentials", "err", err)
		return
	}
	peer := func(kv ...any) []any { return append([]any{"uid", cred.Uid, "pid", cred.Pid}, kv...) }
	if !s.allowed[cred.Uid] {
		s.audit.Warn("rejected", peer("reason", "uid not allowed")...)
		writeResponse(conn, Response{Error: "not allowed"})
		return
	}

	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var req Request
	dec := json.NewDecoder(io.LimitReader(conn, maxRequest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		s.audit.Warn("rejected", peer("reason", "malformed request", "err", err)...)
		writeResponse(conn, Response{Error: "malformed request"})
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	op, ok := s.ops[req.Op]
	if !ok {
		s.audit.Warn("rejected", peer("op", req.Op, "reason", "unknown operation")...)
		writeResponse(conn, Response{Error: fmt.Sprintf("unknown operation %q", req.Op)})
		return
	}

	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if op.Exclusive {
		s.exclusive.Lock()
		defer s.exclusive.Unlock()
	}
	start := time.Now()
	args, result, err := s.run(ctx, op, req.Args)
	attrs := peer("op", op.Name, "args", auditArgs(args), "duration", time.Since(start).Round(time.Millisecond).String())
	if err != nil {
		s.audit.Error("failed", append(attrs, "err", err.Error())...)
		writeResponse(conn, Response{Error: err.Error()})
		return
	}
	raw, err := json.Marshal(result)
	if err != nil {
		s.audit.Error("failed", append(attrs, "err", "encoding result: "+err.Error())...)
		writeResponse(conn, Response{Error: "internal error encoding the result"})
		return
	}
	if op.Quiet {
		s.audit.Debug("done", attrs...)
	} else {
		s.audit.Info("done", attrs...)
	}
	writeResponse(conn, Response{OK: true, Result: raw})
}

// run executes op, turning a panic into an error so one bad operation can't take the helper down.
func (s *Server) run(ctx context.Context, op Op, raw json.RawMessage) (args, result any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("internal error: %v", r)
		}
	}()
	return op.run(ctx, raw)
}

func auditArgs(args any) any {
	if args == nil {
		return nil
	}
	if r, ok := args.(Redacter); ok {
		args = r.Redacted()
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return fmt.Sprintf("%T", args)
	}
	return string(raw)
}

func writeResponse(conn net.Conn, resp Response) {
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = json.NewEncoder(conn).Encode(resp)
}

func peerCred(conn *net.UnixConn) (*syscall.Ucred, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	return cred, credErr
}

// SystemdListener returns the socket systemd passed this process (socket activation), or nil if there is none.
func SystemdListener() (net.Listener, error) {
	if pid, err := strconv.Atoi(os.Getenv("LISTEN_PID")); err != nil || pid != os.Getpid() {
		return nil, nil
	}
	n, err := strconv.Atoi(os.Getenv("LISTEN_FDS"))
	if err != nil || n < 1 {
		return nil, nil
	}
	if n > 1 {
		return nil, fmt.Errorf("helper: systemd passed %d sockets; expected one", n)
	}
	os.Unsetenv("LISTEN_PID")
	os.Unsetenv("LISTEN_FDS")
	os.Unsetenv("LISTEN_FDNAMES")
	const fd = 3 // SD_LISTEN_FDS_START
	syscall.CloseOnExec(fd)
	f := os.NewFile(fd, "systemd-socket")
	defer f.Close()
	l, err := net.FileListener(f)
	if err != nil {
		return nil, fmt.Errorf("helper: the systemd socket: %w", err)
	}
	if _, ok := l.(*net.UnixListener); !ok {
		l.Close()
		return nil, errors.New("helper: the systemd socket isn't a Unix socket")
	}
	return l, nil
}
