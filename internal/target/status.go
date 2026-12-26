package target

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/usage"
)

// A target's status for the hubs that back up to it (task 0043): its space and the 0024 estimate, so a hub can show
// how full each of its targets is and warn before one fills. It's at <repository URL>.squirrel-status, with the
// repository's own rest-server account, so it works wherever the repository does: through Caddy for a target with a
// public address, and through the hub's tunnel for a relayed one.

// StatusPath follows a repository's URL.
const StatusPath = ".squirrel-status"

// FrontListen is where the front a relayed target's tunnel reaches listens: the status, and rest-server for the rest.
const FrontListen = "127.0.0.1:8086"

// Status is what a target tells a source about itself.
type Status struct {
	Unit  string          `json:"unit"`
	Space *usage.Estimate `json:"space,omitempty"`
}

// StatusHandler answers GET …/{account}/.squirrel-status for a source that gives its account's rest-server password.
func StatusHandler(cfg func() *config.Document, secrets Secrets, space func() *usage.Estimate) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		account := r.PathValue("account")
		user, pw, ok := r.BasicAuth()
		doc := cfg()
		if !ok || user != account || !doc.Capabilities.BackupTarget || !activeSource(doc, account) {
			unauthorized(w)
			return
		}
		want, ok := secrets.Get(config.SourceRESTSecret(account))
		if !ok || want == "" || subtle.ConstantTimeCompare([]byte(pw), []byte(want)) != 1 {
			unauthorized(w)
			return
		}
		st := Status{Unit: doc.Unit.ID}
		if space != nil {
			st.Space = space()
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(st)
	})
}

func activeSource(doc *config.Document, id string) bool {
	for _, s := range doc.Target.Sources {
		if s.ID == id {
			return !s.Revoked
		}
	}
	return false
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="squirrel"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// Front is what a relayed target's tunnel reaches: the status, and everything else passed to rest-server. (A target
// with a public address has Caddy route the same way.)
func Front(status http.Handler, restServer string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /{account}/"+StatusPath, status)
	mux.Handle("/", &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(&url.URL{Scheme: "http", Host: restServer})
			pr.Out.Host = pr.In.Host
		},
		FlushInterval: -1,
	})
	return mux
}

// FetchStatus asks a target about itself, with a repository's URL (rest:https://…/restic/<account>/) and account.
func FetchStatus(ctx context.Context, client *http.Client, repoURL, user, password string) (*Status, error) {
	u := strings.TrimPrefix(repoURL, "rest:")
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://127.0.0.1:") {
		return nil, fmt.Errorf("target status: %q isn't a rest-server URL", repoURL)
	}
	if !strings.HasSuffix(u, "/") {
		u += "/"
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+StatusPath, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(user, password)
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("target status: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusBadRequest, http.StatusMethodNotAllowed:
		return nil, ErrNoStatus
	default:
		return nil, fmt.Errorf("target status: %s", resp.Status)
	}
	var st Status
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st); err != nil {
		return nil, fmt.Errorf("target status: %w", err)
	}
	return &st, nil
}

// ErrNoStatus: the target doesn't tell its status (another rest-server, or squirrel from before it did).
var ErrNoStatus = errors.New("the target doesn't report its space")
