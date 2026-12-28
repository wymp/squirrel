// Package helper is the boundary between the unprivileged manager and root (decision S13).
//
// squirrel-helper serves a Unix socket that only root and the manager's user may use (checked with the peer's
// credentials, not just file permissions). Each connection carries one request, a JSON object naming an operation and
// its arguments, and gets one response. Operations are a fixed, typed set: arguments are decoded strictly (unknown
// fields are errors), validated, and executed without a shell. Every request is written to the audit log.
package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wymp/squirrel/internal/sshkeys"
	"github.com/wymp/squirrel/internal/wifi"
	"net"
	"time"
)

// DefaultSocket is where squirrel-helper.socket listens.
const DefaultSocket = "/run/squirrel/helper.sock"

// maxRequest bounds a request's size; the largest is an imported Syncthing configuration (syncthing.import).
const maxRequest = 256 << 10

// Request is one call to the helper.
type Request struct {
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Response is the helper's answer. Exactly one of Result and Error is meaningful.
type Response struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Error is an operation's failure as reported by the helper.
type Error struct {
	Op  string
	Msg string
}

func (e *Error) Error() string { return fmt.Sprintf("helper: %s: %s", e.Op, e.Msg) }

// Client calls the helper. The zero value uses DefaultSocket.
type Client struct {
	Socket string
}

// Call runs op with args (marshaled to JSON; nil for none) and decodes the result into result (nil to ignore it).
// The context bounds the whole call, including the operation itself.
func (c *Client) Call(ctx context.Context, op string, args, result any) error {
	socket := c.Socket
	if socket == "" {
		socket = DefaultSocket
	}
	req := Request{Op: op}
	if args != nil {
		raw, err := json.Marshal(args)
		if err != nil {
			return fmt.Errorf("helper: %s: encoding arguments: %w", op, err)
		}
		req.Args = raw
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("helper: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	sendErr := json.NewEncoder(conn).Encode(req)
	// A server that refuses the caller answers and hangs up without reading, so sending can fail with its answer
	// already waiting: read it either way.
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		switch {
		case ctx.Err() != nil:
			return fmt.Errorf("helper: %s: %w", op, ctx.Err())
		case sendErr != nil:
			return fmt.Errorf("helper: %s: sending: %w", op, sendErr)
		}
		return fmt.Errorf("helper: %s: reading the response: %w", op, err)
	}
	if !resp.OK {
		return &Error{Op: op, Msg: resp.Error}
	}
	if result != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, result); err != nil {
			return fmt.Errorf("helper: %s: decoding the result: %w", op, err)
		}
	}
	return nil
}

// IsHelperError reports whether err is a failure reported by the helper (as opposed to not reaching it).
func IsHelperError(err error) bool {
	var e *Error
	return errors.As(err, &e)
}

// KeySuffixArgs prove the owner holds the unit card: the unit key's last characters.
type KeySuffixArgs struct {
	KeySuffix string `json:"key_suffix"`
}

// Validate implements argsPtr.
func (a *KeySuffixArgs) Validate() error {
	if n := len(normalizeCode(a.KeySuffix)); n != KeySuffixLen {
		return fmt.Errorf("enter the last %d characters of the unit key", KeySuffixLen)
	}
	return nil
}

// FirewallArgs is what the unit is, for its firewall table.
type FirewallArgs struct {
	Hub bool `json:"hub"`
}

// Validate implements argsPtr.
func (*FirewallArgs) Validate() error { return nil }

// FirewallResult is firewall.apply's answer: whether the table was (re)loaded.
type FirewallResult struct {
	Loaded bool `json:"loaded"`
}

// WiFiStatus is wifi.status's answer: NetworkManager's view, and the network the owner chose ("" if none).
type WiFiStatus struct {
	wifi.Status
	Saved string `json:"saved,omitempty"`
}

// WiFiNetworks is wifi.scan's answer, strongest first.
type WiFiNetworks struct {
	Networks []wifi.Network `json:"networks"`
}

// SetupNetworkArgs turns the setup network on or off.
type SetupNetworkArgs struct {
	On bool `json:"on"`
}

// Validate implements argsPtr.
func (*SetupNetworkArgs) Validate() error { return nil }

// WiFiJoinArgs is the network the owner chose: joined now, or saved for when it's in range (Later).
type WiFiJoinArgs struct {
	wifi.Choice
	Later bool `json:"later,omitempty"`
}

// Validate implements argsPtr.
func (a *WiFiJoinArgs) Validate() error { return a.Choice.Validate() }

// Redacted implements Redacter: the audit log never holds a Wi-Fi password.
func (a *WiFiJoinArgs) Redacted() any {
	return map[string]any{"ssid": a.SSID, "password": "[redacted]", "wpa3": a.WPA3, "later": a.Later}
}

// SSHKeys is ssh.keys's answer: the owner's login user, whether sshd runs, and the keys it accepts.
type SSHKeys struct {
	User   string        `json:"user"`
	Active bool          `json:"active"`
	Keys   []sshkeys.Key `json:"keys"`
}

// SSHKeyArgs is a public key to add, one line as pasted.
type SSHKeyArgs struct {
	Key string `json:"key"`
}

// Validate implements argsPtr.
func (a *SSHKeyArgs) Validate() error {
	_, err := sshkeys.Parse(a.Key)
	return err
}

// SSHKeyAdded is ssh.add-key's answer.
type SSHKeyAdded struct {
	Added bool   `json:"added"` // false: it was there already
	User  string `json:"user"`
}

// CardStatus is boot.card-status's answer.
type CardStatus struct {
	OnBoot bool `json:"on_boot"`
}

// ResetArgs ask for a factory reset: the unit key's last characters, and whether the drives are erased too.
type ResetArgs struct {
	KeySuffix string `json:"key_suffix"`
	Erase     bool   `json:"erase"`
}

// Validate implements argsPtr.
func (a *ResetArgs) Validate() error {
	if n := len(normalizeCode(a.KeySuffix)); n != KeySuffixLen {
		return fmt.Errorf("enter the last %d characters of the unit key", KeySuffixLen)
	}
	return nil
}

// Redacted implements Redacter.
func (a *ResetArgs) Redacted() any {
	return map[string]any{"erase": a.Erase, "key_suffix": "[redacted]"}
}
