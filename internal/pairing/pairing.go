// Package pairing connects a backup target to its owner's hub (task 0040): the hub shows a one-time code, the owner
// types it into the target with the hub's address, and the target sends the hub the account and repository it will
// back up to.
//
// The code is the only secret the two share, so everything is sealed with a key derived from it (AES-256-GCM, the key
// from HKDF-SHA256): the code itself never crosses the network, and whoever relays the exchange (a router, a proxy, a
// hub address that's only reachable without a trusted certificate) can neither read the target's credentials nor
// forge either side's message. A code has 80 random bits, works once, expires, and dies after a few wrong attempts.
package pairing

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/hkdf"
)

// Path is the hub's pairing endpoint.
const Path = "/api/pair"

// Defaults.
const (
	TTL         = 15 * time.Minute
	MaxFailures = 5
)

// Offer is what a target sends: the repository the hub will back up to, and its secrets.
type Offer struct {
	Target       string `json:"target"` // the target's unit ID
	Name         string `json:"name"`   // what the hub calls it
	URL          string `json:"url"`    // rest:https://…/restic/<account>/
	User         string `json:"user"`
	RESTPassword string `json:"rest_password"`
	RepoPassword string `json:"repo_password"`
	// TunnelKey, from a target with no public address, asks the hub to relay it (task 0041): the target's SSH public
	// key for the tunnel. URL is then empty; the hub knows where it relays.
	TunnelKey string `json:"tunnel_key,omitempty"`
}

// Accept is the hub's answer.
type Accept struct {
	Hub  string `json:"hub"`  // the hub's unit ID
	Name string `json:"name"` // what the target calls it
	// For a relayed target: the hub's SSH host key (to pin) and its public address (where clients reach the target).
	HostKey   string `json:"host_key,omitempty"`
	PublicURL string `json:"public_url,omitempty"`
}

// Errors.
var (
	ErrNoCode   = errors.New("pairing: no pairing code is waiting on the hub (make one, or it expired)")
	ErrWrong    = errors.New("pairing: the code doesn't match the hub's")
	ErrBadCode  = errors.New("pairing: a code is 16 letters and digits, like ABCD-EFGH-JKMN-PQRS")
	errTooLarge = errors.New("pairing: message too large")
)

// Codes use Crockford-style base32 without the letters people misread.
var enc = base32.NewEncoding("ABCDEFGHJKMNPQRSTVWXYZ0123456789").WithPadding(base32.NoPadding)

// NewCode returns a new random code, 16 characters (80 bits), shown in groups of four.
func NewCode() string {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	s := enc.EncodeToString(b)
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

// Normalize reads a code as an owner might type it: any case, with or without dashes or spaces; the letters people
// confuse with digits are read as those digits.
func Normalize(code string) (string, error) {
	r := strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1", "U", "V")
	s := r.Replace(strings.ToUpper(strings.TrimSpace(code)))
	if len(s) != 16 {
		return "", ErrBadCode
	}
	if _, err := enc.DecodeString(s); err != nil {
		return "", ErrBadCode
	}
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16], nil
}

func aead(code, purpose string) (cipher.AEAD, error) {
	key := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.New(sha256.New, []byte(code), nil, []byte("squirrel pairing v1 "+purpose)), key); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// seal encrypts v for purpose ("offer" or "accept": each direction has its own key, so one can't be replayed as the
// other).
func seal(code, purpose string, v any) (string, error) {
	g, err := aead(code, purpose)
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(g.Seal(nonce, nonce, plain, nil)), nil
}

func open(code, purpose, sealed string, v any) error {
	g, err := aead(code, purpose)
	if err != nil {
		return err
	}
	data, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(data) < g.NonceSize() {
		return ErrWrong
	}
	plain, err := g.Open(nil, data[:g.NonceSize()], data[g.NonceSize():], nil)
	if err != nil {
		return ErrWrong
	}
	return json.Unmarshal(plain, v)
}

type envelope struct {
	Sealed string `json:"sealed"`
}

// Hub holds the hub's current code.
type Hub struct {
	Now func() time.Time

	mu       sync.Mutex
	code     string
	expires  time.Time
	failures int
}

// NewCode replaces the current code with a new one, valid for TTL.
func (h *Hub) NewCode() (string, time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.code, h.expires, h.failures = NewCode(), h.now().Add(TTL), 0
	return h.code, h.expires
}

// Current returns the waiting code, if any.
func (h *Hub) Current() (string, time.Time, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.code == "" || !h.now().Before(h.expires) {
		return "", time.Time{}, false
	}
	return h.code, h.expires, true
}

// Cancel forgets the current code.
func (h *Hub) Cancel() {
	h.mu.Lock()
	h.code = ""
	h.mu.Unlock()
}

// Accept opens a target's sealed offer with the current code and, if apply takes it, uses up the code and returns the
// sealed answer. Wrong attempts count against the code.
func (h *Hub) Accept(sealed string, apply func(Offer) (Accept, error)) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.code == "" || !h.now().Before(h.expires) {
		return "", ErrNoCode
	}
	var offer Offer
	if err := open(h.code, "offer", sealed, &offer); err != nil {
		h.failures++
		if h.failures >= MaxFailures {
			h.code = ""
		}
		return "", ErrWrong
	}
	acc, err := apply(offer)
	if err != nil {
		return "", err
	}
	reply, err := seal(h.code, "accept", acc)
	if err != nil {
		return "", err
	}
	h.code = ""
	return reply, nil
}

// Handler is the hub's endpoint: POST Path with {"sealed": …}.
func (h *Hub) Handler(apply func(Offer) (Accept, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var env envelope
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&env); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		reply, err := h.Accept(env.Sealed, apply)
		switch {
		case errors.Is(err, ErrNoCode):
			http.Error(w, err.Error(), http.StatusGone)
		case errors.Is(err, ErrWrong):
			http.Error(w, err.Error(), http.StatusForbidden)
		case err != nil:
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		default:
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(envelope{Sealed: reply})
		}
	})
}

func (h *Hub) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// HubURL turns the address an owner typed (a name, name:port, an IP, or a URL) into the hub's pairing URL.
func HubURL(address string) (string, error) {
	a := strings.TrimSpace(address)
	if !strings.Contains(a, "://") {
		a = "https://" + a
	}
	u, err := url.Parse(a)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return "", fmt.Errorf("pairing: %q isn't a hub address (like home.duckdns.org or home.duckdns.org:8443)", address)
	}
	u.Path, u.RawQuery, u.Fragment = Path, "", ""
	return u.String(), nil
}

// TunnelURL is the hub's tunnel endpoint at the address an owner typed.
func TunnelURL(address string) (string, error) {
	u, err := HubURL(address)
	if err != nil {
		return "", err
	}
	u = strings.TrimSuffix(u, Path) + "/tunnel/"
	if rest, ok := strings.CutPrefix(u, "https://"); ok {
		return "wss://" + rest, nil
	}
	return "ws://" + strings.TrimPrefix(u, "http://"), nil
}

// Pair sends a target's offer to the hub at address and returns the hub's answer. The hub's certificate isn't
// checked: the exchange is sealed with the code, which is what authenticates both sides.
func Pair(ctx context.Context, client *http.Client, address, code string, offer Offer) (*Accept, error) {
	code, err := Normalize(code)
	if err != nil {
		return nil, err
	}
	target, err := HubURL(address)
	if err != nil {
		return nil, err
	}
	sealed, err := seal(code, "offer", offer)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(envelope{Sealed: sealed})
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("pairing: couldn't reach the hub: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16385))
	if err != nil {
		return nil, err
	}
	if len(data) > 16384 {
		return nil, errTooLarge
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusGone:
		return nil, ErrNoCode
	case http.StatusForbidden:
		return nil, ErrWrong
	case http.StatusNotFound:
		return nil, errors.New("pairing: that address isn't a squirrel hub")
	default:
		return nil, fmt.Errorf("pairing: the hub said: %s", strings.TrimSpace(string(data)))
	}
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, errors.New("pairing: the hub's answer isn't readable")
	}
	var acc Accept
	if err := open(code, "accept", env.Sealed, &acc); err != nil {
		return nil, errors.New("pairing: the hub's answer isn't sealed with this code")
	}
	return &acc, nil
}
