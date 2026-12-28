package web

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/wymp/squirrel/internal/auth"
	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/maintain"
	"github.com/wymp/squirrel/internal/notify"
	"github.com/wymp/squirrel/internal/pairing"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/relay"
	"github.com/wymp/squirrel/internal/restic"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/tunnel"
	"github.com/wymp/squirrel/internal/updates"
	"github.com/wymp/squirrel/internal/usage"
)

const (
	unitID    = "squirrel-0a1b2c3d"
	setupCode = "umug-u5xu-49tv"
	goodPw    = "walnut ceiling ferry"
)

type mapSecrets map[string]string

func (m mapSecrets) Get(n string) (string, bool) { v, ok := m[n]; return v, ok }
func (m mapSecrets) Set(n, v string) error {
	if v == "" {
		delete(m, n)
	} else {
		m[n] = v
	}
	return nil
}

type tester struct {
	t       *testing.T
	h       http.Handler
	srv     *Server
	secrets mapSecrets
}

func newTester(t *testing.T) *tester {
	t.Helper()
	dir := t.TempDir()
	store, err := config.Open(filepath.Join(dir, "config.json"), config.Default(unitID))
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := auth.OpenSessions(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	secrets := mapSecrets{}
	s := &Server{
		UnitID: unitID, Config: store, Secrets: secrets, Sessions: sessions, Limiter: auth.NewLimiter(),
		CheckSetupCode: func(_ context.Context, code string) (bool, error) {
			return strings.EqualFold(strings.ReplaceAll(strings.TrimSpace(code), " ", ""), setupCode), nil
		},
		Results: func() (map[string]reconcile.Result, int) {
			return map[string]reconcile.Result{"syncthing": {Outcome: reconcile.Outcome{Message: "off (not a sync hub)"}}}, 1
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	return &tester{t: t, h: h, srv: s, secrets: secrets}
}

type req struct {
	method, path string
	form         url.Values
	cookie       string
	client       string // the browser's address, as Caddy reports it
	site         string // Sec-Fetch-Site; "" sends none
	origin       string
	headers      map[string]string
	raw          string // a body other than a form (its Content-Type in headers)
}

func (tt *tester) do(r req) *httptest.ResponseRecorder {
	tt.t.Helper()
	var body io.Reader
	if r.form != nil {
		body = strings.NewReader(r.form.Encode())
	} else if r.raw != "" {
		body = strings.NewReader(r.raw)
	}
	hr := httptest.NewRequest(r.method, "https://"+unitID+".local"+r.path, body)
	hr.RemoteAddr = "127.0.0.1:40000" // Caddy
	if r.client == "" {
		r.client = "192.168.1.20"
	}
	hr.Header.Set("X-Forwarded-For", r.client)
	if r.form != nil {
		hr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if r.site != "" {
		hr.Header.Set("Sec-Fetch-Site", r.site)
	}
	if r.origin != "" {
		hr.Header.Set("Origin", r.origin)
	}
	if r.cookie != "" {
		hr.AddCookie(&http.Cookie{Name: CookieName, Value: r.cookie})
	}
	for k, v := range r.headers {
		hr.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	tt.h.ServeHTTP(w, hr)
	return w
}

func sessionOf(w *httptest.ResponseRecorder) string {
	for _, c := range w.Result().Cookies() {
		if c.Name == CookieName {
			return c.Value
		}
	}
	return ""
}

func post(path string, form url.Values, cookie string) req {
	return req{method: "POST", path: path, form: form, cookie: cookie, site: "same-origin"}
}

func TestFirstRunAndLogin(t *testing.T) {
	tt := newTester(t)

	if w := tt.do(req{method: "GET", path: "/"}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("GET / without a session: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := tt.do(req{method: "GET", path: "/login"}); !strings.Contains(w.Body.String(), "Setup code") {
		t.Error("first run doesn't ask for the setup code")
	}
	if w := tt.do(post("/login", url.Values{"secret": {"wrong-code-xx"}}, "")); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong setup code: %d", w.Code)
	}
	w := tt.do(post("/login", url.Values{"secret": {strings.ToUpper(setupCode)}}, ""))
	sess := sessionOf(w)
	if w.Code != http.StatusSeeOther || sess == "" {
		t.Fatalf("setup code login: %d", w.Code)
	}
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie flags: %+v", c)
	}

	// Until a password is chosen, everything leads to the password page, and Syncthing stays closed.
	if w := tt.do(req{method: "GET", path: "/", cookie: sess}); w.Header().Get("Location") != "/settings/password" {
		t.Fatalf("first run didn't ask for a password: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := tt.do(req{method: "GET", path: "/auth/check", cookie: sess}); w.Code != http.StatusUnauthorized {
		t.Errorf("auth check before a password: %d", w.Code)
	}

	for _, tc := range []struct{ pw, again, want string }{
		{"short", "short", "at least 12"},
		{goodPw, goodPw + "x", "passwords don"},
		{"my " + unitID + " box", "my " + unitID + " box", "name or setup code"},
	} {
		w := tt.do(post("/settings/password", url.Values{"password": {tc.pw}, "again": {tc.again}}, sess))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%q: %d", tc.pw, w.Code)
		}
	}
	if w := tt.do(post("/settings/password", url.Values{"password": {setupCode + "  "}, "again": {setupCode + "  "}}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("the setup code as the password: %d", w.Code)
	}
	w = tt.do(post("/settings/password", url.Values{"password": {goodPw}, "again": {goodPw}}, sess))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup" {
		t.Fatalf("set password: %d %s, want the setup wizard next", w.Code, w.Header().Get("Location"))
	}
	sess2 := sessionOf(w)
	if hash := tt.secrets[PasswordSecret]; !strings.HasPrefix(hash, "$argon2id$") {
		t.Errorf("stored %q", hash)
	}
	if w := tt.do(req{method: "GET", path: "/", cookie: sess}); w.Code != http.StatusSeeOther {
		t.Error("the setup-code session survived the password change")
	}
	if w := tt.do(req{method: "GET", path: "/", cookie: sess2}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "off (not a sync hub)") {
		t.Errorf("overview: %d", w.Code)
	}

	// The setup code no longer logs in; the password does.
	if w := tt.do(post("/login", url.Values{"secret": {setupCode}}, "")); w.Code != http.StatusUnauthorized {
		t.Errorf("setup code after a password was set: %d", w.Code)
	}
	w = tt.do(post("/login", url.Values{"secret": {goodPw}}, ""))
	if w.Code != http.StatusSeeOther || sessionOf(w) == "" {
		t.Fatalf("password login: %d", w.Code)
	}
	sess3 := sessionOf(w)
	if w := tt.do(req{method: "GET", path: "/auth/check", cookie: sess3}); w.Code != http.StatusOK {
		t.Errorf("auth check: %d", w.Code)
	}

	// Logging out ends the session.
	tt.do(post("/logout", nil, sess3))
	if w := tt.do(req{method: "GET", path: "/auth/check", cookie: sess3}); w.Code != http.StatusUnauthorized {
		t.Errorf("auth check after logout: %d", w.Code)
	}
}

func TestLockout(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	for i := range 5 {
		if w := tt.do(post("/login", url.Values{"secret": {"nope"}}, "")); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i+1, w.Code)
		}
	}
	w := tt.do(post("/login", url.Values{"secret": {goodPw}}, ""))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || sessionOf(w) != "" {
		t.Fatalf("locked out client got in or wasn't told to wait: %d", w.Code)
	}
	// Another address isn't affected.
	if w := tt.do(req{method: "POST", path: "/login", form: url.Values{"secret": {goodPw}}, site: "same-origin", client: "192.168.1.30"}); w.Code != http.StatusSeeOther {
		t.Errorf("other client: %d", w.Code)
	}
}

func TestCrossSiteRequestsRefused(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	form := url.Values{"secret": {goodPw}}
	for _, r := range []req{
		{method: "POST", path: "/login", form: form},                                                  // no headers at all
		{method: "POST", path: "/login", form: form, site: "cross-site"},                              //
		{method: "POST", path: "/login", form: form, site: "same-site"},                               // another host on the same domain
		{method: "POST", path: "/login", form: form, origin: "https://evil.example"},                  //
		{method: "POST", path: "/login", form: form, origin: "https://" + unitID + ".local.evil.net"}, //
	} {
		if w := tt.do(r); w.Code != http.StatusForbidden {
			t.Errorf("%+v: %d", r, w.Code)
		}
	}
	if w := tt.do(req{method: "POST", path: "/login", form: form, origin: "https://" + unitID + ".local"}); w.Code != http.StatusSeeOther {
		t.Errorf("same origin (Origin header only): %d", w.Code)
	}

	// Syncthing's API through Caddy: a cross-site state change carrying the admin's cookie is refused.
	sess := sessionOf(tt.do(post("/login", form, "")))
	check := func(method, site string) int {
		return tt.do(req{method: "GET", path: "/auth/check", cookie: sess, site: site,
			headers: map[string]string{"X-Forwarded-Method": method}}).Code
	}
	if c := check("POST", "cross-site"); c != http.StatusForbidden {
		t.Errorf("cross-site POST to Syncthing: %d", c)
	}
	if c := check("POST", "same-origin"); c != http.StatusOK {
		t.Errorf("same-origin POST to Syncthing: %d", c)
	}
	if c := check("GET", "cross-site"); c != http.StatusOK {
		t.Errorf("GET (the iframe's navigation) refused: %d", c)
	}

	// Logged out: a browser opening Syncthing's page goes to the login; the GUI's own requests get a 401.
	w := tt.do(req{method: "GET", path: "/auth/check", headers: map[string]string{"X-Forwarded-Method": "GET", "Accept": "text/html,*/*"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Errorf("logged-out page: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := tt.do(req{method: "GET", path: "/auth/check", headers: map[string]string{"X-Forwarded-Method": "GET", "Accept": "application/json"}}); w.Code != http.StatusUnauthorized {
		t.Errorf("logged-out API request: %d", w.Code)
	}
}

func TestHeadersAndHealthz(t *testing.T) {
	tt := newTester(t)
	w := tt.do(req{method: "GET", path: "/login"})
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
		if w.Header().Get(h) == "" {
			t.Errorf("missing %s", h)
		}
	}
	if w := tt.do(req{method: "GET", path: "/healthz"}); w.Code != http.StatusNotFound {
		t.Errorf("healthz through Caddy: %d", w.Code)
	}
	hr := httptest.NewRequest("GET", "http://127.0.0.1:8080/healthz", nil)
	hr.RemoteAddr = "127.0.0.1:50000"
	rec := httptest.NewRecorder()
	tt.h.ServeHTTP(rec, hr)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), unitID) {
		t.Errorf("local healthz: %d %s", rec.Code, rec.Body.String())
	}
	if w := tt.do(req{method: "GET", path: "/static/style.css"}); w.Code != http.StatusOK {
		t.Errorf("stylesheet: %d", w.Code)
	}
}

func TestChangePasswordNeedsCurrent(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	other := sessionOf(tt.do(req{method: "POST", path: "/login", form: url.Values{"secret": {goodPw}}, site: "same-origin", client: "10.0.0.9"}))
	newPw := "otter lantern harbor"
	if w := tt.do(post("/settings/password", url.Values{"current": {"wrong"}, "password": {newPw}, "again": {newPw}}, sess)); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong current password: %d", w.Code)
	}
	w := tt.do(post("/settings/password", url.Values{"current": {goodPw}, "password": {newPw}, "again": {newPw}}, sess))
	if w.Code != http.StatusOK {
		t.Fatalf("change: %d %s", w.Code, w.Body.String())
	}
	if c := tt.do(req{method: "GET", path: "/", cookie: other}).Code; c != http.StatusSeeOther {
		t.Error("another device stayed logged in")
	}
	if c := tt.do(req{method: "GET", path: "/", cookie: sessionOf(w)}).Code; c != http.StatusOK {
		t.Error("this device was logged out")
	}
}

func mustHash(t *testing.T, pw string) string {
	t.Helper()
	h, err := auth.HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestPublicAddress(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	const token = "0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b"
	save := func(v url.Values) *httptest.ResponseRecorder {
		v.Set("revision", strconv.FormatInt(tt.srv.Config.Get().Revision, 10))
		return tt.do(post("/settings/public", v, sess))
	}

	if w := tt.do(req{method: "GET", path: "/settings/public", cookie: sess}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Certificate Transparency") {
		t.Fatalf("page: %d", w.Code)
	}
	for _, tc := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"duckdns": {"home"}}, "enter your DuckDNS token"},
		{url.Values{"duckdns": {"home"}, "token": {"nope"}}, "isn&#39;t a DuckDNS token"},
		{url.Values{"token": {token}}, "Enter your DuckDNS name"},
		{url.Values{"duckdns": {"home"}, "token": {token}, "name": {"other.duckdns.org"}}, "different DuckDNS name"},
		{url.Values{"duckdns": {"home"}, "token": {token}, "name": {"files.example.com\n}"}}, "isn&#39;t a domain name"},
	} {
		w := save(tc.form)
		if w.Code != http.StatusBadRequest || !strings.Contains(strings.ToLower(w.Body.String()), strings.ToLower(tc.want)) {
			t.Errorf("%v: %d, want %q", tc.form, w.Code, tc.want)
		}
	}
	if _, ok := tt.secrets[config.DuckDNSTokenSecret]; ok || tt.srv.Config.Get().Public.Name != "" {
		t.Fatal("an invalid form changed something")
	}

	// A DuckDNS name, typed loosely.
	w := save(url.Values{"duckdns": {" Home.DuckDNS.org "}, "token": {strings.ToUpper(token)}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if p := tt.srv.Config.Get().Public; p != (config.Public{Name: "home.duckdns.org", DuckDNS: "home"}) || tt.secrets[config.DuckDNSTokenSecret] != token {
		t.Fatalf("saved %+v %q", p, tt.secrets[config.DuckDNSTokenSecret])
	}
	// An own domain later, keeping the saved token.
	if w := save(url.Values{"duckdns": {"home"}, "name": {"Files.Example.com."}}); w.Code != http.StatusSeeOther {
		t.Fatalf("own domain: %d", w.Code)
	}
	if p := tt.srv.Config.Get().Public; p.Name != "files.example.com" || tt.secrets[config.DuckDNSTokenSecret] != token {
		t.Fatalf("own domain saved %+v", p)
	}
	if w := tt.do(req{method: "GET", path: "/settings/public", cookie: sess}); !strings.Contains(w.Body.String(), `value="files.example.com"`) ||
		strings.Contains(w.Body.String(), token) {
		t.Error("the page doesn't show the domain, or shows the token")
	}
	// The certificate Caddy serves for it (task 0026); one for an older name isn't shown.
	cert := &caddy.CertState{Name: "files.example.com", Issuer: "R11", NotBefore: time.Now().Add(-80 * 24 * time.Hour), NotAfter: time.Now().Add(10 * 24 * time.Hour)}
	tt.srv.Certificate = func() *caddy.CertState { return cert }
	if b := tt.do(req{method: "GET", path: "/settings/public", cookie: sess}).Body.String(); !strings.Contains(b, `<p class="state bad">Certificate: from R11, good until`) {
		t.Error("the page doesn't show the certificate running out")
	}
	cert = &caddy.CertState{Name: "home.duckdns.org", Issuer: "R11"}
	if b := tt.do(req{method: "GET", path: "/settings/public", cookie: sess}).Body.String(); strings.Contains(b, "Certificate:") {
		t.Error("the page shows another name's certificate")
	}
	// The same domain checked directly: no DuckDNS, and the token isn't kept.
	if w := save(url.Values{"proof": {"direct"}, "duckdns": {"home"}}); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Enter your domain") {
		t.Errorf("direct without a domain: %d", w.Code)
	}
	if w := save(url.Values{"proof": {"direct"}, "duckdns": {"home"}, "name": {"files.example.com"}, "port": {"8443"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("direct: %d %s", w.Code, w.Body.String())
	}
	if p := tt.srv.Config.Get().Public; p != (config.Public{Name: "files.example.com", Direct: true, Port: 8443}) {
		t.Errorf("direct saved %+v", p)
	}
	if _, ok := tt.secrets[config.DuckDNSTokenSecret]; ok {
		t.Error("the DuckDNS token was kept for a name checked directly")
	}
	if b := tt.do(req{method: "GET", path: "/settings/public", cookie: sess}).Body.String(); !strings.Contains(b, `value="direct" checked`) ||
		!strings.Contains(b, `value="files.example.com"`) {
		t.Error("the page doesn't show the direct choice")
	}
	// Back to DuckDNS: the token is needed again.
	if w := save(url.Values{"proof": {"duckdns"}, "duckdns": {"home"}, "name": {"files.example.com"}}); w.Code != http.StatusBadRequest {
		t.Errorf("DuckDNS again without a token: %d", w.Code)
	}
	// A stale form.
	if w := tt.do(post("/settings/public", url.Values{"revision": {"0"}, "duckdns": {"home"}, "token": {token}}, sess)); w.Code != http.StatusConflict {
		t.Errorf("stale: %d", w.Code)
	}
	// Turning it off forgets the token.
	if w := save(url.Values{"action": {"remove"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("remove: %d", w.Code)
	}
	if _, ok := tt.secrets[config.DuckDNSTokenSecret]; ok || tt.srv.Config.Get().Public != (config.Public{}) {
		t.Error("remove left something")
	}
	// Cross-site posts are refused like every other.
	if w := tt.do(req{method: "POST", path: "/settings/public", cookie: sess, site: "cross-site", form: url.Values{"action": {"remove"}}}); w.Code != http.StatusForbidden {
		t.Errorf("cross-site: %d", w.Code)
	}
}

func TestBackupSources(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))

	if w := tt.do(post("/backups/sources", url.Values{"name": {"Sam's laptop"}}, sess)); w.Code != http.StatusConflict {
		t.Fatalf("not a target: %d", w.Code)
	}
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.BackupTarget = true
		return nil
	})
	if w := tt.do(req{method: "GET", path: "/", cookie: sess}); !strings.Contains(w.Body.String(), `href="/backups"`) {
		t.Error("no Backups link on a target")
	}
	if w := tt.do(post("/backups/sources", url.Values{"name": {"a\nb"}}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("bad name: %d", w.Code)
	}
	w := tt.do(post("/backups/sources", url.Values{"name": {"Sam's laptop"}}, sess))
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/backups/sources/sams-laptop-") {
		t.Fatalf("add: %d %s", w.Code, loc)
	}
	id := strings.TrimPrefix(loc, "/backups/sources/")
	src := tt.srv.Config.Get().Target.Source(id)
	rest, repo := tt.secrets[config.SourceRESTSecret(id)], tt.secrets[config.SourceRepoSecret(id)]
	if src == nil || src.Kind != config.SourceClient || len(rest) < 40 || len(repo) < 40 || rest == repo {
		t.Fatalf("source %+v, secrets %d %d", src, len(rest), len(repo))
	}

	page := tt.do(req{method: "GET", path: loc, cookie: sess})
	body := page.Body.String()
	if page.Header().Get("Cache-Control") != "no-store" {
		t.Error("the connection page may be cached")
	}
	for _, want := range []string{"RESTIC_REPOSITORY=rest:https://" + unitID + ".local/restic/" + id + "/", "RESTIC_REST_USERNAME=" + id, rest, repo, "RESTIC_CACERT=", "squirrel-backup.timer"} {
		if !strings.Contains(body, want) {
			t.Errorf("connection page lacks %q", want)
		}
	}
	// With a public name, the public URL comes first, with its port.
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Public = config.Public{Name: "home.duckdns.org", DuckDNS: "home", Port: 8443}
		return nil
	})
	env := tt.do(req{method: "GET", path: loc + "?download=env", cookie: sess})
	if !strings.Contains(env.Header().Get("Content-Disposition"), "attachment") ||
		!strings.Contains(env.Body.String(), "\nRESTIC_REPOSITORY=rest:https://home.duckdns.org:8443/restic/"+id+"/\n") ||
		!strings.Contains(env.Body.String(), "#RESTIC_REPOSITORY=rest:https://"+unitID+".local/") {
		t.Errorf("env file:\n%s", env.Body.String())
	}
	if w := tt.do(req{method: "GET", path: "/backups/sources/nope-000000", cookie: sess}); w.Code != http.StatusNotFound {
		t.Errorf("unknown source: %d", w.Code)
	}
	if w := tt.do(req{method: "GET", path: loc}); w.Code != http.StatusSeeOther {
		t.Errorf("logged out: %d", w.Code)
	}

	tt.srv.TargetStatus = func() map[string]target.SourceStatus {
		return map[string]target.SourceStatus{id: {Ready: true, Snapshots: 3, Last: time.Now().Add(-time.Hour)}}
	}
	if w := tt.do(req{method: "GET", path: "/backups", cookie: sess}); !strings.Contains(w.Body.String(), "Sam&#39;s laptop") || !strings.Contains(w.Body.String(), "1h0m0s ago") {
		t.Errorf("list:\n%s", w.Body.String())
	}
	// Maintenance: what it found, a client's retention, and running it now.
	fm := &fakeMaintenance{state: &maintain.State{Run: time.Now().Add(-2 * time.Hour), Sources: map[string]*maintain.SourceState{
		id: {Size: 3 << 30, Snapshots: 3, Checked: time.Now().Add(-time.Hour), Subset: "4/12", Removed: 2, Attempted: time.Now(), Shrunk: []string{"/home/sam"}},
	}}}
	tt.srv.Maintenance = fm
	list := tt.do(req{method: "GET", path: "/backups", cookie: sess}).Body.String()
	for _, want := range []string{"3.0 GiB", "Checked 1h0m0s ago", "far smaller", "<code>/home/sam</code>", "Run maintenance now"} {
		if !strings.Contains(list, want) {
			t.Errorf("list lacks %q", want)
		}
	}
	if page := tt.do(req{method: "GET", path: loc, cookie: sess}).Body.String(); !strings.Contains(page, "4/12 of the data") || !strings.Contains(page, "removed 2 snapshots") ||
		!strings.Contains(page, "14 daily, 8 weekly, 24 monthly, yearly forever, everything from the last 14 days") {
		t.Errorf("source page:\n%s", page)
	}
	if w := tt.do(post("/backups/sources/"+id+"/retention", url.Values{"retention": {"inbox"}}, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("retention: %d", w.Code)
	}
	if got := tt.srv.Config.Get().Target.Source(id).Retention; got.Preset != config.RetentionInbox {
		t.Errorf("retention: %+v", got)
	}
	if page := tt.do(req{method: "GET", path: loc, cookie: sess}).Body.String(); !strings.Contains(page, "Applied by this unit: everything from the last 30 days.") {
		t.Errorf("inbox policy not shown")
	}
	if w := tt.do(post("/backups/maintenance", url.Values{}, sess)); w.Code != http.StatusSeeOther || fm.forced != 1 {
		t.Errorf("run now: %d, forced %d", w.Code, fm.forced)
	}
	if w := tt.do(post("/backups/maintenance/time", url.Values{"time": {"05:15"}}, sess)); w.Code != http.StatusSeeOther || tt.srv.Config.Get().Target.MaintenanceTime != "05:15" {
		t.Errorf("time: %d %q", w.Code, tt.srv.Config.Get().Target.MaintenanceTime)
	}
	if w := tt.do(post("/backups/maintenance/time", url.Values{"time": {"25:00"}}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("bad time: %d", w.Code)
	}

	// A new password for the account (task 0047): the settings change, the repository password doesn't.
	if w := tt.do(post("/backups/sources/"+id+"/password", url.Values{}, sess)); w.Code != http.StatusSeeOther || w.Header().Get("Location") != loc+"?password=1" {
		t.Fatalf("new password: %d %s", w.Code, w.Header().Get("Location"))
	}
	newRest := tt.secrets[config.SourceRESTSecret(id)]
	if len(newRest) < 40 || newRest == rest || tt.secrets[config.SourceRepoSecret(id)] != repo || tt.srv.Config.Get().Target.Source(id).PasswordChanged.IsZero() {
		t.Errorf("new password: %d chars, changed %v", len(newRest), newRest != rest)
	}
	if env := tt.do(req{method: "GET", path: loc + "?download=env", cookie: sess}).Body.String(); !strings.Contains(env, newRest) || strings.Contains(env, rest) || !strings.Contains(env, repo) {
		t.Error("the settings don't have the new password")
	}
	if page := tt.do(req{method: "GET", path: loc + "?password=1", cookie: sess}).Body.String(); !strings.Contains(page, "It has a new password") || !strings.Contains(page, "Last changed") {
		t.Error("the page doesn't say the password changed")
	}
	if w := tt.do(post("/backups/sources/"+config.SelfSourceID+"/password", url.Values{}, sess)); w.Code != http.StatusNotFound {
		t.Errorf("this unit's own account: %d", w.Code)
	}
	rest = newRest

	if w := tt.do(post("/backups/sources/"+id+"/revoke", url.Values{}, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("revoke: %d", w.Code)
	}
	if !tt.srv.Config.Get().Target.Source(id).Revoked {
		t.Error("not revoked")
	}
	if w := tt.do(req{method: "GET", path: loc + "?download=env", cookie: sess}); strings.Contains(w.Body.String(), rest) {
		t.Error("a revoked source's settings are still offered")
	}
}

type fakeMaintenance struct {
	state  *maintain.State
	forced int
}

func (f *fakeMaintenance) Start(_ context.Context, force bool) error {
	if force {
		f.forced++
	}
	return nil
}
func (f *fakeMaintenance) State() (*maintain.State, error) { return f.state, nil }

type fakeBackups struct {
	starts    int
	overrides []string
	job       *backup.Job
}

func (f *fakeBackups) Job(context.Context) (*backup.Job, error) { return f.job, nil }
func (f *fakeBackups) Start(context.Context) error              { f.starts++; return nil }
func (f *fakeBackups) Override(id string)                       { f.overrides = append(f.overrides, id) }

func TestHubBackups(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error { d.Capabilities.SyncHub = true; return nil })
	fb := &fakeBackups{job: &backup.Job{Sets: []backup.Set{
		{ID: "folder-abcd", Name: "Main", Path: "/srv/squirrel/data/sync/Main", Marker: ".stfolder", Policy: restic.DefaultPolicy},
		{ID: "inbox-cccccc", Name: "Inbox", Path: "/srv/squirrel/data/sync/Main/Inbox", Policy: restic.Policy{Within: "30d"}},
	}}}
	tt.srv.Backups = fb
	tt.srv.History = func(int) ([]backup.Result, error) {
		return []backup.Result{
			{Set: "folder-abcd", Destination: "home", Start: time.Now(), Snapshot: "s1", Files: 12, Added: 2048},
			{Set: "inbox-cccccc", Destination: "home", Start: time.Now(), Refused: "backup: the set shrank suddenly since its last snapshot: 3 files, down from 400"},
		}, nil
	}
	body := tt.do(req{method: "GET", path: "/backups", cookie: sess}).Body.String()
	for _, want := range []string{"No backup target yet", "14 daily, 8 weekly, 24 monthly, yearly forever", "everything from the last 30 days",
		"12 files, 2.0 KiB new", "back up anyway", `href="/backups"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}

	settings := "# restic settings\nRESTIC_REPOSITORY=rest:https://grandma.example:8443/restic/hub-bbbbbb/\nRESTIC_REST_USERNAME=hub-bbbbbb\nRESTIC_REST_PASSWORD=restpw\nRESTIC_PASSWORD=repopw\n"
	for _, bad := range []url.Values{
		{"name": {"Grandma's"}, "settings": {"RESTIC_REPOSITORY=rest:https://x.example/restic/u/"}},
		{"name": {""}, "settings": {settings}},
		{"name": {"LAN"}, "settings": {strings.Replace(settings, "grandma.example:8443", unitID+".local", 1)}},
		{"name": {"Plain"}, "settings": {strings.Replace(settings, "https://", "http://", 1)}},
	} {
		if w := tt.do(post("/backups/destinations", bad, sess)); w.Code != http.StatusBadRequest {
			t.Errorf("%v: %d", bad["name"], w.Code)
		}
	}
	if w := tt.do(post("/backups/destinations", url.Values{"name": {"Grandma's"}, "settings": {settings}}, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("add target: %d %s", w.Code, w.Body.String())
	}
	dests := tt.srv.Config.Get().Backups.Destinations
	if len(dests) != 1 || dests[0].User != "hub-bbbbbb" || tt.secrets[config.DestRepoSecret(dests[0].ID)] != "repopw" || tt.secrets[config.DestRESTSecret(dests[0].ID)] != "restpw" {
		t.Fatalf("destination %+v", dests)
	}
	if w := tt.do(post("/backups/now", url.Values{}, sess)); w.Code != http.StatusSeeOther || fb.starts != 1 {
		t.Errorf("back up now: %d %d", w.Code, fb.starts)
	}
	if w := tt.do(post("/backups/override", url.Values{"set": {"inbox-cccccc"}}, sess)); w.Code != http.StatusSeeOther || fb.starts != 2 || len(fb.overrides) != 1 {
		t.Errorf("override: %d %d %v", w.Code, fb.starts, fb.overrides)
	}
	if w := tt.do(post("/backups/time", url.Values{"time": {"04:15"}}, sess)); w.Code != http.StatusSeeOther || tt.srv.Config.Get().Backups.Time != "04:15" {
		t.Errorf("time: %d", w.Code)
	}
	if w := tt.do(post("/backups/time", url.Values{"time": {"4pm"}}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("bad time: %d", w.Code)
	}
	if w := tt.do(post("/backups/sets", url.Values{"name": {"Camera inbox"}, "path": {"/srv/squirrel/data/sync/Main/Camera/"}, "retention": {"inbox"}}, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("add set: %d", w.Code)
	}
	sets := tt.srv.Config.Get().Backups.Sets
	if len(sets) != 1 || sets[0].Path != "/srv/squirrel/data/sync/Main/Camera" || sets[0].Retention.Preset != config.RetentionInbox {
		t.Fatalf("sets %+v", sets)
	}
	if w := tt.do(post("/backups/sets/"+sets[0].ID+"/remove", url.Values{}, sess)); w.Code != http.StatusSeeOther || len(tt.srv.Config.Get().Backups.Sets) != 0 {
		t.Errorf("remove set: %d", w.Code)
	}
	if w := tt.do(post("/backups/destinations/"+dests[0].ID+"/remove", url.Values{}, sess)); w.Code != http.StatusSeeOther || len(tt.srv.Config.Get().Backups.Destinations) != 0 {
		t.Errorf("remove target: %d", w.Code)
	}
}

func TestSelfSource(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.SyncHub, d.Capabilities.BackupTarget = true, true
		return nil
	})
	tt.srv.Backups = &fakeBackups{job: &backup.Job{}}
	list := tt.do(req{method: "GET", path: "/backups", cookie: sess}).Body.String()
	for _, want := range []string{"keeps its own backups on its drive", `href="/backups/sources/this-unit"`, "Back up now"} {
		if !strings.Contains(list, want) {
			t.Errorf("list lacks %q", want)
		}
	}
	if strings.Contains(list, "/backups/sources/this-unit/revoke") {
		t.Error("the unit's own source can be revoked")
	}
	page := tt.do(req{method: "GET", path: "/backups/sources/this-unit", cookie: sess})
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "own backups") || strings.Contains(page.Body.String(), "RESTIC_REPOSITORY") || strings.Contains(page.Body.String(), `name="retention"`) {
		t.Errorf("self page %d:\n%s", page.Code, page.Body.String())
	}
	if w := tt.do(req{method: "GET", path: "/backups/sources/this-unit?download=env", cookie: sess}); strings.Contains(w.Body.String(), "RESTIC_PASSWORD") {
		t.Error("the unit's own settings are offered")
	}
}

// Pairing end to end: the hub makes a code, the target sends its offer through the hub's real handler, and the hub
// ends up with a destination and the target with a source (task 0040).
func TestPairing(t *testing.T) {
	hub := newTester(t)
	hub.srv.Pairing = &pairing.Hub{}
	hub.h, _ = hub.srv.Handler()
	hub.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	hubSess := sessionOf(hub.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	hub.srv.Config.Update(hub.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.SyncHub = true
		return nil
	})
	hub.srv.Backups = &fakeBackups{job: &backup.Job{}}
	srv := httptest.NewTLSServer(hub.h)
	defer srv.Close()

	tg := newTester(t)
	tg.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	tgSess := sessionOf(tg.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	tg.srv.Config.Update(tg.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.BackupTarget = true
		return nil
	})
	pair := func(code string) *httptest.ResponseRecorder {
		return tg.do(post("/backups/pair", url.Values{"address": {srv.URL}, "code": {code}}, tgSess))
	}
	if w := pair(pairing.NewCode()); w.Code != http.StatusBadGateway || len(tg.srv.Config.Get().Target.Sources) != 0 {
		t.Fatalf("without a public address, to a hub that can't relay: %d", w.Code)
	}
	tg.srv.Config.Update(tg.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Public = config.Public{Name: "grandma.duckdns.org", DuckDNS: "grandma"}
		return nil
	})
	if w := pair(pairing.NewCode()); w.Code != http.StatusBadGateway || len(tg.srv.Config.Get().Target.Sources) != 0 {
		t.Fatalf("no code on the hub: %d, sources %v", w.Code, tg.srv.Config.Get().Target.Sources)
	}

	if w := hub.do(post("/backups/pairing", url.Values{}, hubSess)); w.Code != http.StatusSeeOther {
		t.Fatalf("make a code: %d", w.Code)
	}
	code, _, _ := hub.srv.Pairing.Current()
	if page := hub.do(req{method: "GET", path: "/backups", cookie: hubSess}).Body.String(); !strings.Contains(page, code) {
		t.Fatal("the code isn't shown")
	}
	if w := pair(code); w.Code != http.StatusSeeOther {
		t.Fatalf("pair: %d\n%s", w.Code, w.Body.String())
	}
	srcs := tg.srv.Config.Get().Target.Sources
	dests := hub.srv.Config.Get().Backups.Destinations
	if len(srcs) != 1 || srcs[0].Kind != config.SourceHub || srcs[0].Name != unitID || len(dests) != 1 {
		t.Fatalf("sources %+v, destinations %+v", srcs, dests)
	}
	d, s := dests[0], srcs[0]
	if d.URL != "rest:https://grandma.duckdns.org/restic/"+s.ID+"/" || d.User != s.ID ||
		hub.secrets[config.DestRepoSecret(d.ID)] != tg.secrets[config.SourceRepoSecret(s.ID)] ||
		hub.secrets[config.DestRESTSecret(d.ID)] != tg.secrets[config.SourceRESTSecret(s.ID)] {
		t.Errorf("destination %+v for source %+v", d, s)
	}
	if w := pair(code); w.Code != http.StatusBadGateway || len(tg.srv.Config.Get().Target.Sources) != 1 {
		t.Errorf("a code worked twice: %d", w.Code)
	}
	// The endpoint needs no login and isn't a browser's: no Origin header, no cookie.
	r := httptest.NewRequest("POST", pairing.Path, strings.NewReader(`{"sealed":"x"}`))
	w := httptest.NewRecorder()
	hub.h.ServeHTTP(w, r)
	if w.Code != http.StatusGone {
		t.Errorf("the endpoint without a code: %d", w.Code)
	}
}

// TestRelayPairing pairs a target with no public address, which the hub then relays (task 0041): the target's
// tunnel comes up, and the hub's relay reaches the target's rest-server through it.
func TestRelayPairing(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	hub := newTester(t)
	hub.srv.Pairing = &pairing.Hub{}
	hostKey, err := tunnel.Key(hub.secrets, config.TunnelHostKeySecret)
	if err != nil {
		t.Fatal(err)
	}
	hub.srv.Tunnel = tunnel.NewServer(hostKey, quiet)
	hub.srv.LocalURL = "http://127.0.0.1:8080"
	hub.h, _ = hub.srv.Handler()
	hub.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	hubSess := sessionOf(hub.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	hub.srv.Config.Update(hub.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.SyncHub = true
		d.Public = config.Public{Name: "home.duckdns.org", DuckDNS: "home"}
		return nil
	})
	hub.srv.Backups = &fakeBackups{job: &backup.Job{}}
	srv := httptest.NewTLSServer(hub.h)
	defer srv.Close()
	hubRelays := &relay.Reconciler{Config: hub.srv.Config.Get, Secrets: hub.secrets, Server: hub.srv.Tunnel, Log: quiet}

	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "rest-server: "+r.URL.Path)
	}))
	defer rest.Close()
	tg := newTester(t)
	tg.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	tgSess := sessionOf(tg.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	tg.srv.Config.Update(tg.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.BackupTarget = true
		return nil
	})
	tgRelay := &relay.Reconciler{Config: tg.srv.Config.Get, Secrets: tg.secrets, LocalAddr: strings.TrimPrefix(rest.URL, "http://"), Log: quiet}
	tg.srv.RelayStatus = tgRelay.TargetConnected

	hub.do(post("/backups/pairing", url.Values{}, hubSess))
	code, _, _ := hub.srv.Pairing.Current()
	if w := tg.do(post("/backups/pair", url.Values{"address": {srv.URL}, "code": {code}}, tgSess)); w.Code != http.StatusSeeOther {
		t.Fatalf("pair: %d\n%s", w.Code, w.Body.String())
	}
	hubDoc, tgDoc := hub.srv.Config.Get(), tg.srv.Config.Get()
	if len(hubDoc.Backups.Destinations) != 1 || len(hubDoc.Backups.Relayed) != 1 || tgDoc.Target.Relay == nil {
		t.Fatalf("destinations %+v, relayed %+v, relay %+v", hubDoc.Backups.Destinations, hubDoc.Backups.Relayed, tgDoc.Target.Relay)
	}
	d, s, rl := hubDoc.Backups.Destinations[0], tgDoc.Target.Sources[0], tgDoc.Target.Relay
	if d.Relay != unitID || d.URL != "rest:http://127.0.0.1:8080/targets/"+unitID+"/restic/"+s.ID+"/" {
		t.Errorf("destination %+v", d)
	}
	wantTunnel, _ := pairing.TunnelURL(srv.URL)
	if rl.TunnelURL != wantTunnel || rl.HostKey != tunnel.AuthorizedKey(hostKey.PublicKey()) || rl.PublicURL != hubDoc.Public.URL() {
		t.Errorf("relay %+v", rl)
	}
	// The target's own computers back up through the hub when away.
	if c := tg.srv.connection(tgDoc, &tgDoc.Target.Sources[0]); c.PublicURL != "rest:"+hubDoc.Public.URL()+"/targets/"+unitID+"/restic/"+s.ID+"/" {
		t.Errorf("a computer's public URL: %q", c.PublicURL)
	}

	ctx := context.Background()
	if _, err := hubRelays.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := tgRelay.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !hub.srv.Tunnel.Connected(unitID) {
		if time.Now().After(deadline) {
			t.Fatal("the tunnel never came up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The relay needs no login, and passes a POST without an Origin header (restic isn't a browser).
	w := httptest.NewRecorder()
	hub.h.ServeHTTP(w, httptest.NewRequest("POST", "/targets/"+unitID+"/restic/"+s.ID+"/locks/x", strings.NewReader("{}")))
	if w.Code != http.StatusOK || w.Body.String() != "rest-server: /"+s.ID+"/locks/x" {
		t.Errorf("through the relay: %d %q", w.Code, w.Body.String())
	}
	if page := hub.do(req{method: "GET", path: "/backups", cookie: hubSess}).Body.String(); !strings.Contains(page, `<span class="ok">connected</span>`) {
		t.Errorf("the hub's page doesn't show the tunnel up")
	}
	for deadline = time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, up := tgRelay.TargetConnected(); up {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the target never saw its tunnel up")
		}
	}
	if page := tg.do(req{method: "GET", path: "/backups", cookie: tgSess}).Body.String(); !strings.Contains(page, "Relayed through "+unitID+":\n  <span class=\"ok\">connected") {
		t.Errorf("the target's page doesn't show the tunnel up:\n%s", page)
	}

	// Removing the target revokes its key: the tunnel drops at once.
	hub.do(post("/backups/destinations/"+d.ID+"/remove", url.Values{}, hubSess))
	if n := len(hub.srv.Config.Get().Backups.Relayed); n != 0 {
		t.Fatalf("still relaying %d", n)
	}
	hubRelays.Reconcile(ctx)
	if hub.srv.Tunnel.Connected(unitID) {
		t.Error("still connected after removal")
	}
	tg.srv.Config.Update(tg.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Target.Relay = nil
		return nil
	})
	if o, _ := tgRelay.Reconcile(ctx); !o.Changed {
		t.Error("the target's tunnel wasn't stopped")
	}
}

// TestSetupWizard walks the wizard for a target-only unit, and a hub's public-address step with an error.
func TestSetupWizard(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	get := func(path string) string { return tt.do(req{method: "GET", path: path, cookie: sess}).Body.String() }
	if !strings.Contains(get("/"), `href="/setup"`) {
		t.Error("the overview doesn't offer setup")
	}
	if !strings.Contains(get("/setup"), unitID) {
		t.Error("the welcome doesn't show the unit's name")
	}
	if w := tt.do(req{method: "GET", path: "/setup?step=nope", cookie: sess}); w.Code != http.StatusNotFound {
		t.Errorf("an unknown step: %d", w.Code)
	}
	// Finishing before choosing a role goes back to the choice.
	if w := tt.do(post("/setup/finish", url.Values{}, sess)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `name="role"`) {
		t.Errorf("finish with no role: %d", w.Code)
	}
	rev := func() string { return strconv.FormatInt(tt.srv.Config.Get().Revision, 10) }
	w := tt.do(post("/setup/role", url.Values{"revision": {rev()}, "role": {"target"}}, sess))
	if caps := tt.srv.Config.Get().Capabilities; w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup?step=ssh" || caps.SyncHub || !caps.BackupTarget {
		t.Fatalf("role: %d %s %+v", w.Code, w.Header().Get("Location"), caps)
	}
	// Without the helper's SSH operations, the SSH step goes straight on to the drive.
	if w := tt.do(req{method: "GET", path: "/setup?step=ssh", cookie: sess}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/setup?step=drive" {
		t.Errorf("ssh step without the helper: %d %s", w.Code, w.Header().Get("Location"))
	}
	// Without the helper's storage, the drive step says so and goes on to the target's hub.
	if page := get("/setup?step=drive"); !strings.Contains(page, "manage drives") || !strings.Contains(page, `href="/setup?step=pair"`) {
		t.Errorf("the drive step:\n%s", page)
	}
	page := get("/setup?step=pair")
	if !strings.Contains(page, `name="next" value="/setup?step=done"`) || !strings.Contains(page, "nothing needs forwarding") {
		t.Errorf("the pairing step:\n%s", page)
	}
	// A pairing error stays in the wizard.
	w = tt.do(post("/backups/pair", url.Values{"address": {""}, "code": {"x"}, "next": {"/setup?step=done"}}, sess))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Setting up") {
		t.Errorf("a pairing error: %d", w.Code)
	}
	if !strings.Contains(get("/setup?step=done"), "backup target") {
		t.Error("the summary")
	}
	if w := tt.do(post("/setup/finish", url.Values{}, sess)); w.Code != http.StatusSeeOther || !tt.srv.Config.Get().Unit.SetupComplete {
		t.Fatalf("finish: %d", w.Code)
	}
	if strings.Contains(get("/"), "Finish setting up") {
		t.Error("the overview still offers setup")
	}

	// A hub: the public step's errors stay in the wizard, and saving goes on to the summary; next can't leave it.
	w = tt.do(post("/setup/role", url.Values{"revision": {rev()}, "role": {"both"}}, sess))
	if w.Header().Get("Location") != "/setup?step=ssh" || !strings.Contains(get("/setup?step=drive"), `href="/setup?step=public"`) {
		t.Fatalf("role both: %s", w.Header().Get("Location"))
	}
	w = tt.do(post("/settings/public", url.Values{"revision": {rev()}, "duckdns": {"home"}, "next": {"/setup?step=done"}}, sess))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Setting up") || !strings.Contains(w.Body.String(), "DuckDNS token") {
		t.Errorf("a public-address error: %d", w.Code)
	}
	form := url.Values{"revision": {rev()}, "duckdns": {"home"}, "token": {"0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b"}, "next": {"https://evil.example/"}}
	if w := tt.do(post("/settings/public", form, sess)); w.Header().Get("Location") != "/settings/public?saved=on" {
		t.Errorf("an outside next: %s", w.Header().Get("Location"))
	}
	form.Set("revision", rev())
	form.Set("next", "/setup?step=done")
	if w := tt.do(post("/settings/public", form, sess)); w.Header().Get("Location") != "/setup?step=done" {
		t.Errorf("saving in the wizard: %s", w.Header().Get("Location"))
	}
}

type fakeStorage struct {
	status   storage.Status
	drives   []storage.Drive
	prepared []string
	err      error
}

func (f *fakeStorage) Drives(context.Context) ([]storage.Drive, error) { return f.drives, nil }
func (f *fakeStorage) Status(context.Context) (*storage.Status, error) { s := f.status; return &s, nil }
func (f *fakeStorage) Prepare(_ context.Context, device, suffix string) error {
	if f.err != nil {
		return f.err
	}
	f.prepared = append(f.prepared, device+" "+suffix)
	f.status = storage.Status{Prepared: true, Mounted: true, Size: 2e12, Free: 1e12,
		Drives: []storage.MemberStatus{{Member: storage.Member{UUID: "uu-1", Model: "Expansion HDD", Serial: "NAAB1", Size: 2e12}, Present: true}}}
	return nil
}

func (f *fakeStorage) Add(_ context.Context, device, mode, suffix string) error {
	if f.err != nil {
		return f.err
	}
	f.prepared = append(f.prepared, "add "+device+" "+mode+" "+suffix)
	f.status.Drives = append(f.status.Drives, storage.MemberStatus{Member: storage.Member{UUID: "uu-2", Model: "Second"}, Present: true})
	if mode == storage.ModeMirror {
		f.status.Mode, f.status.Synced = storage.ModeMirror, 42
	}
	return nil
}

func (f *fakeStorage) Replace(_ context.Context, old, device, suffix string) error {
	f.prepared = append(f.prepared, "replace "+old+" "+device+" "+suffix)
	f.status.Replacing = &storage.Replacement{Old: old, New: "uu-3"}
	return nil
}

func (f *fakeStorage) AllowDegraded(context.Context) error {
	f.prepared = append(f.prepared, "degraded")
	f.status.Degraded, f.status.Problem = true, ""
	return nil
}

func TestStorage(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	fs := &fakeStorage{drives: []storage.Drive{
		{Path: "/dev/mmcblk0", State: storage.DriveSystem, Size: 32e9},
		{Path: "/dev/sda", Model: "Expansion HDD", Transport: "usb", Size: 2e12, State: storage.DriveEmpty},
		{Path: "/dev/sdb", Model: "Old", Size: 1e12, State: storage.DriveData, Detail: "ntfs “Photos”"},
		{Path: "/dev/sdc", Model: "Stick", Size: 5e11, State: storage.DriveInUse, Detail: "mounted at /media/stick"},
	}}
	tt.srv.Storage = fs
	page := tt.do(req{method: "GET", path: "/settings/storage", cookie: sess}).Body.String()
	if !strings.Contains(page, `value="/dev/sda"`) || !strings.Contains(page, "It has data on it: ntfs “Photos”") ||
		strings.Contains(page, `value="/dev/sdc"`) || strings.Contains(page, `value="/dev/mmcblk0"`) {
		t.Errorf("the drives offered:\n%s", page)
	}
	if w := tt.do(post("/settings/storage/prepare", url.Values{"device": {"/dev/sda"}, "key_suffix": {"ABCD"}}, sess)); w.Code != http.StatusBadRequest || len(fs.prepared) != 0 {
		t.Errorf("without confirming: %d", w.Code)
	}
	fs.err = errors.New("helper: those aren't the last characters of this unit's key")
	w := tt.do(post("/settings/storage/prepare", url.Values{"device": {"/dev/sda"}, "erase": {"yes"}, "key_suffix": {"ABCD"}, "next": {"/setup?step=public"}}, sess))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "The drive wasn&#39;t prepared: those aren&#39;t the last characters") ||
		!strings.Contains(w.Body.String(), "Setting up") {
		t.Errorf("a wrong key in the wizard: %d\n%s", w.Code, w.Body.String())
	}
	fs.err = nil
	w = tt.do(post("/settings/storage/prepare", url.Values{"device": {"/dev/sda"}, "erase": {"yes"}, "key_suffix": {"ABCD"}}, sess))
	if w.Code != http.StatusSeeOther || len(fs.prepared) != 1 || fs.prepared[0] != "/dev/sda ABCD" {
		t.Fatalf("prepare: %d %v", w.Code, fs.prepared)
	}
	page = tt.do(req{method: "GET", path: "/settings/storage?prepared=1", cookie: sess}).Body.String()
	if !strings.Contains(page, "The drive is ready") || !strings.Contains(page, "Expansion HDD (NAAB1)") || strings.Contains(page, "Erase and use") {
		t.Errorf("after preparing:\n%s", page)
	}
	// Adding a drive: the empty one is offered, for space or a mirror.
	fs.drives[1].State = storage.DriveMember
	page = tt.do(req{method: "GET", path: "/settings/storage", cookie: sess}).Body.String()
	if !strings.Contains(page, `action="/settings/storage/add"`) || !strings.Contains(page, `value="/dev/sdb"`) || strings.Contains(page, `value="/dev/sda"`) {
		t.Errorf("adding:\n%s", page)
	}
	if w := tt.do(post("/settings/storage/add", url.Values{"device": {"/dev/sdb"}, "erase": {"yes"}, "key_suffix": {"ABCD"}}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("no mode: %d", w.Code)
	}
	w = tt.do(post("/settings/storage/add", url.Values{"device": {"/dev/sdb"}, "mode": {"mirror"}, "erase": {"yes"}, "key_suffix": {"ABCD"}}, sess))
	if w.Code != http.StatusSeeOther || fs.prepared[len(fs.prepared)-1] != "add /dev/sdb mirror ABCD" {
		t.Fatalf("add a mirror: %d %v", w.Code, fs.prepared)
	}
	page = tt.do(req{method: "GET", path: w.Header().Get("Location"), cookie: sess}).Body.String()
	if !strings.Contains(page, "42% done") || !strings.Contains(page, "copying the data onto it") || strings.Contains(page, `action="/settings/storage/add"`) {
		t.Errorf("after adding a mirror:\n%s", page)
	}
	// Half the mirror missing: the owner may carry on with the other.
	fs.status.Synced = 100
	fs.status.Problem, fs.status.Drives[0].Present = "a drive is missing: Expansion HDD (NAAB1)", false
	page = tt.do(req{method: "GET", path: "/settings/storage", cookie: sess}).Body.String()
	if !strings.Contains(page, "missing</td>") || !strings.Contains(page, "Problem: a drive is missing") || !strings.Contains(page, "Start without it") {
		t.Errorf("a missing drive:\n%s", page)
	}
	if w := tt.do(post("/settings/storage/degraded", url.Values{}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("unconfirmed: %d", w.Code)
	}
	if w := tt.do(post("/settings/storage/degraded", url.Values{"confirm": {"yes"}}, sess)); w.Code != http.StatusSeeOther || fs.prepared[len(fs.prepared)-1] != "degraded" {
		t.Errorf("degraded: %d", w.Code)
	}
	if page := tt.do(req{method: "GET", path: "/settings/storage?degraded=1", cookie: sess}).Body.String(); !strings.Contains(page, "running on one drive") || strings.Contains(page, "Start without it") {
		t.Errorf("degraded page:\n%s", page)
	}
	// Replacing the missing half: it's offered, with the drives to erase.
	if !strings.Contains(page, `action="/settings/storage/replace"`) || !strings.Contains(page, `name="old" value="uu-1"`) || !strings.Contains(page, `value="/dev/sdb"`) {
		t.Errorf("replacing isn't offered:\n%s", page)
	}
	if w := tt.do(post("/settings/storage/replace", url.Values{"old": {"uu-1"}, "device": {"/dev/sdb"}, "key_suffix": {"ABCD"}}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("unconfirmed: %d", w.Code)
	}
	w = tt.do(post("/settings/storage/replace", url.Values{"old": {"uu-1"}, "device": {"/dev/sdb"}, "erase": {"yes"}, "key_suffix": {"ABCD"}}, sess))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/storage?replaced=1" || fs.prepared[len(fs.prepared)-1] != "replace uu-1 /dev/sdb ABCD" {
		t.Fatalf("replace: %d %s %v", w.Code, w.Header().Get("Location"), fs.prepared)
	}
	// A drive that's there leaves later; while it does, it says so, and no other replacement starts.
	fs.status.Drives[0].Present, fs.status.Problem, fs.status.Degraded = true, "", false
	page = tt.do(req{method: "GET", path: "/settings/storage?replacing=1", cookie: sess}).Body.String()
	if !strings.Contains(page, "leaving</td>") || !strings.Contains(page, "A drive is being replaced") || strings.Contains(page, `action="/settings/storage/replace"`) {
		t.Errorf("while replacing:\n%s", page)
	}
	// Space and the estimate (task 0024).
	tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error { d.Capabilities.SyncHub = true; return nil })
	est := &usage.Estimate{Time: time.Now(), Size: 100 << 30, Free: 40 << 30, Factor: 1}
	est.RoomForFiles = est.Free
	tt.srv.Usage = func() *usage.Estimate { return est }
	if page := tt.do(req{method: "GET", path: "/settings/storage", cookie: sess}).Body.String(); !strings.Contains(page, "60% used.") ||
		!strings.Contains(page, "comes after a few days") || !strings.Contains(page, "Room for about 40.0 GiB more files.") {
		t.Errorf("no history:\n%s", page)
	}
	est.HasRate, est.Rate, est.Factor = true, 1<<30, usage.LocalBackupFactor
	est.Full = est.Time.Add(40 * 24 * time.Hour)
	if page := tt.do(req{method: "GET", path: "/settings/storage", cookie: sess}).Body.String(); !strings.Contains(page, "1.0 GiB a day, it fills in about 5 weeks, around "+est.Full.Local().Format("January 2006")) ||
		!strings.Contains(page, "counting the backups this unit keeps of them") {
		t.Errorf("an estimate:\n%s", page)
	}
}

func TestUpdates(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	st := &updates.Status{RebootRequired: true, Packages: []string{"linux-image-rpi-v8"}, LastCheck: time.Now().Add(-time.Hour),
		LastRun: time.Now().Add(-time.Hour), Errors: []string{"Installing the upgrades failed!"}}
	var reboots []string
	tt.srv.UpdateStatus = func() *updates.Status { return st }
	tt.srv.Reboot = func(_ context.Context, reason string) error { reboots = append(reboots, reason); return nil }
	page := tt.do(req{method: "GET", path: "/settings/updates", cookie: sess}).Body.String()
	if !strings.Contains(page, "needs a restart (linux-image-rpi-v8)") || !strings.Contains(page, "The unit restarts at") ||
		!strings.Contains(page, "Installing the upgrades failed!") || !strings.Contains(page, `value="04:00"`) {
		t.Errorf("page:\n%s", page)
	}
	rev := strconv.FormatInt(tt.srv.Config.Get().Revision, 10)
	if w := tt.do(post("/settings/updates", url.Values{"revision": {rev}, "window": {"25:00"}}, sess)); w.Code != http.StatusBadRequest {
		t.Errorf("a bad time: %d", w.Code)
	}
	if w := tt.do(post("/settings/updates", url.Values{"revision": {rev}, "window": {"03:15"}}, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("save: %d", w.Code)
	}
	if u := tt.srv.Config.Get().Updates; u.AutoRestart || u.RestartWindow != "03:15" {
		t.Errorf("saved %+v", u)
	}
	if page := tt.do(req{method: "GET", path: "/settings/updates", cookie: sess}).Body.String(); !strings.Contains(page, "Automatic restarts are off") {
		t.Error("off isn't shown")
	}
	if w := tt.do(post("/settings/updates/restart", url.Values{}, sess)); w.Code != http.StatusSeeOther || len(reboots) != 1 {
		t.Errorf("restart now: %d %v", w.Code, reboots)
	}
}

type fakeAlerts struct {
	problems []notify.Known
	tests    int
}

func (f *fakeAlerts) Problems() []notify.Known { return f.problems }
func (f *fakeAlerts) Test(context.Context) map[string]error {
	f.tests++
	return map[string]error{"ntfy": nil, "email": errors.New("connection refused")}
}

func TestNotifications(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	fa := &fakeAlerts{problems: []notify.Known{{Alert: notify.Alert{Key: "backup:a:b", Title: "Backup failed", Message: "Docs to Grandma's: unreachable"}, First: time.Now()}}}
	tt.srv.Alerts = fa
	if body := tt.do(req{method: "GET", path: "/", cookie: sess}).Body.String(); !strings.Contains(body, "Docs to Grandma&#39;s: unreachable") || !strings.Contains(body, "set up notifications") {
		t.Errorf("overview:\n%s", body)
	}
	rev := func() string { return strconv.FormatInt(tt.srv.Config.Get().Revision, 10) }
	form := url.Values{"revision": {rev()}, "ntfy": {"https://ntfy.sh/squirrel-x7"}, "ntfy_token": {"tk_1"}, "webhook": {""},
		"smtp_host": {"SMTP.Example.org"}, "smtp_port": {"465"}, "smtp_user": {"me"}, "smtp_password": {"pw"}, "from": {"squirrel@example.org"}, "to": {"me@example.org"}}
	if w := tt.do(post("/settings/notifications", form, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", w.Code, w.Body.String())
	}
	n := tt.srv.Config.Get().Notify
	if n.Ntfy != "https://ntfy.sh/squirrel-x7" || n.Email.Host != "smtp.example.org" || n.Email.Port != 465 || tt.secrets[config.NtfyTokenSecret] != "tk_1" || tt.secrets[config.EmailPasswordSecret] != "pw" {
		t.Fatalf("saved %+v", n)
	}
	// Empty secret fields keep the saved ones; turning a channel off forgets its secret.
	form.Set("revision", rev())
	form.Set("ntfy_token", "")
	form.Set("smtp_password", "")
	form.Set("ntfy", "")
	tt.do(post("/settings/notifications", form, sess))
	if tt.secrets[config.NtfyTokenSecret] != "" || tt.secrets[config.EmailPasswordSecret] != "pw" {
		t.Errorf("secrets: %q %q", tt.secrets[config.NtfyTokenSecret], tt.secrets[config.EmailPasswordSecret])
	}
	for _, bad := range []url.Values{{"ntfy": {"javascript:alert(1)"}}, {"smtp_host": {"smtp.example.org"}, "to": {"x\r\nBcc: y@z.org"}, "from": {"a@b.org"}}, {"smtp_host": {"smtp.example.org"}, "smtp_port": {"x"}}} {
		bad.Set("revision", rev())
		if w := tt.do(post("/settings/notifications", bad, sess)); w.Code != http.StatusBadRequest {
			t.Errorf("%v: %d", bad, w.Code)
		}
	}
	w := tt.do(post("/settings/notifications/test", url.Values{}, sess))
	if fa.tests != 1 || !strings.Contains(w.Body.String(), "ntfy: sent") || !strings.Contains(w.Body.String(), "email: connection refused") {
		t.Errorf("test:\n%s", w.Body.String())
	}
}

func multipartPost(t *testing.T, path, cookie string, fields, files map[string]string) req {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	for k, v := range files {
		fw, _ := mw.CreateFormFile(k, k+".txt")
		fw.Write([]byte(v))
	}
	mw.Close()
	return req{method: "POST", path: path, cookie: cookie, site: "same-origin", raw: buf.String(), headers: map[string]string{"Content-Type": mw.FormDataContentType()}}
}

func TestSyncthingImport(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	var got []string
	tt.srv.SyncthingImport = func(_ context.Context, cert, key, cfg string) (*syncthing.ImportResult, error) {
		got = append(got, cert+"|"+key+"|"+cfg)
		if cfg == "other" {
			return nil, fmt.Errorf("helper: %w", syncthing.ErrNotSameDevice)
		}
		return &syncthing.ImportResult{DeviceID: "OLDHUB1-AAAA", Devices: 3, Folders: []syncthing.ImportedFolder{{ID: "docs", Label: "Docs", Old: "/mnt/disk/Docs", New: "/srv/squirrel/data/sync/Docs"}}}, nil
	}
	if page := tt.do(req{method: "GET", path: "/settings/syncthing", cookie: sess}).Body.String(); !strings.Contains(page, `enctype="multipart/form-data"`) {
		t.Errorf("page:\n%s", page)
	}
	files := map[string]string{"cert": "C", "key": "K", "config": "X"}
	// Not a hub yet: refused.
	if w := tt.do(multipartPost(t, "/settings/syncthing", sess, map[string]string{"confirm": "yes"}, files)); w.Code != http.StatusNotFound || len(got) != 0 {
		t.Errorf("not a hub: %d", w.Code)
	}
	if _, err := tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error { d.Capabilities.SyncHub = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if w := tt.do(multipartPost(t, "/settings/syncthing", sess, nil, files)); w.Code != http.StatusBadRequest || len(got) != 0 {
		t.Errorf("unconfirmed: %d", w.Code)
	}
	if w := tt.do(multipartPost(t, "/settings/syncthing", sess, map[string]string{"confirm": "yes"}, map[string]string{"cert": "C"})); w.Code != http.StatusBadRequest || len(got) != 0 {
		t.Errorf("one file: %d", w.Code)
	}
	w := tt.do(multipartPost(t, "/settings/syncthing", sess, map[string]string{"confirm": "yes"}, files))
	if w.Code != http.StatusOK || len(got) != 1 || got[0] != "C|K|X" || !strings.Contains(w.Body.String(), "OLDHUB1-AAAA") ||
		!strings.Contains(w.Body.String(), "/srv/squirrel/data/sync/Docs") {
		t.Errorf("import: %d %v\n%s", w.Code, got, w.Body.String())
	}
	files["config"] = "other"
	if w := tt.do(multipartPost(t, "/settings/syncthing", sess, map[string]string{"confirm": "yes"}, files)); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "are all three files from the same Syncthing") {
		t.Errorf("mismatch: %d\n%s", w.Code, w.Body.String())
	}
}

func TestMetrics(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	tt.srv.Metrics = func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, "squirrel_info 1\n")
		return err
	}
	scrape := func(token string) *httptest.ResponseRecorder {
		r := req{method: "GET", path: "/metrics"}
		if token != "" {
			r.headers = map[string]string{"Authorization": "Bearer " + token}
		}
		return tt.do(r)
	}
	if w := scrape("anything"); w.Code != http.StatusNotFound {
		t.Errorf("off: %d", w.Code)
	}
	if page := tt.do(req{method: "GET", path: "/settings/notifications", cookie: sess}).Body.String(); !strings.Contains(page, `value="new"`) || !strings.Contains(page, "Turn on") {
		t.Errorf("off page:\n%s", page)
	}
	w := tt.do(post("/settings/metrics", url.Values{"action": {"new"}}, sess))
	token, _ := tt.secrets.Get(MetricsTokenSecret)
	if w.Code != http.StatusSeeOther || len(token) < 30 {
		t.Fatalf("turn on: %d %q", w.Code, token)
	}
	if page := tt.do(req{method: "GET", path: "/settings/notifications?metrics=on", cookie: sess}).Body.String(); !strings.Contains(page, token) || !strings.Contains(page, "/metrics</code>") {
		t.Errorf("on page:\n%s", page)
	}
	if w := scrape(""); w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") == "" {
		t.Errorf("no token: %d", w.Code)
	}
	if w := scrape("wrong"); w.Code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", w.Code)
	}
	if w := scrape(token); w.Code != http.StatusOK || w.Body.String() != "squirrel_info 1\n" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Errorf("scrape: %d %q", w.Code, w.Body.String())
	}
	// A new token replaces the old; off turns it all off.
	tt.do(post("/settings/metrics", url.Values{"action": {"new"}}, sess))
	if w := scrape(token); w.Code != http.StatusUnauthorized {
		t.Errorf("old token: %d", w.Code)
	}
	tt.do(post("/settings/metrics", url.Values{"action": {"off"}}, sess))
	if w := scrape(token); w.Code != http.StatusNotFound {
		t.Errorf("turned off: %d", w.Code)
	}
	tt.do(post("/settings/metrics", url.Values{"action": {"new"}}, ""))
	if token, _ := tt.secrets.Get(MetricsTokenSecret); token != "" {
		t.Error("turned on without logging in")
	}
}

func TestPasswordReset(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	other := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	if page := tt.do(req{method: "GET", path: "/login"}).Body.String(); !strings.Contains(page, `href="/login?reset=1"`) {
		t.Errorf("no way to reset:\n%s", page)
	}
	if page := tt.do(req{method: "GET", path: "/login?reset=1"}).Body.String(); !strings.Contains(page, `action="/login/reset"`) {
		t.Errorf("reset page:\n%s", page)
	}
	if w := tt.do(post("/login/reset", url.Values{"secret": {"wrong-code-xx"}}, "")); w.Code != http.StatusUnauthorized {
		t.Errorf("wrong code: %d", w.Code)
	}
	if !tt.srv.hasPassword() || !tt.srv.loggedIn(httptestReq(other)) {
		t.Fatal("a wrong code changed something")
	}
	w := tt.do(post("/login/reset", url.Values{"secret": {setupCode}}, ""))
	sess := sessionOf(w)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/password" || sess == "" {
		t.Fatalf("reset: %d %s", w.Code, w.Header().Get("Location"))
	}
	if tt.srv.hasPassword() || tt.srv.loggedIn(httptestReq(other)) {
		t.Error("the old password or session survived")
	}
	// As on the first run: choose a password, then it's the one that works.
	if w := tt.do(post("/settings/password", url.Values{"password": {goodPw + "2"}, "again": {goodPw + "2"}}, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("new password: %d", w.Code)
	}
	if w := tt.do(post("/login", url.Values{"secret": {goodPw}}, "")); w.Code != http.StatusUnauthorized {
		t.Errorf("the old password still works: %d", w.Code)
	}
}

func httptestReq(session string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: session})
	return r
}

func TestRecoveryKit(t *testing.T) {
	tt := newTester(t)
	tt.secrets.Set(PasswordSecret, mustHash(t, goodPw))
	sess := sessionOf(tt.do(post("/login", url.Values{"secret": {goodPw}}, "")))
	_, err := tt.srv.Config.Update(tt.srv.Config.Get().Revision, func(d *config.Document) error {
		d.Capabilities.SyncHub = true
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		sshPub, err := ssh.NewPublicKey(pub)
		if err != nil {
			return err
		}
		d.Backups.Relayed = []config.RelayedTarget{{ID: "squirrel-b0b0b0b0", Name: "Brother's", Key: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))}}
		d.Backups.Destinations = []config.Destination{
			{ID: "gma", Name: "Grandma's", URL: "rest:https://gma.example.org:8443/restic/hub-1/", User: "hub-1"},
			{ID: "bro", Name: "Brother's", URL: "rest:http://127.0.0.1:8080/targets/squirrel-b0b0b0b0/restic/hub-2/", User: "hub-2", Relay: "squirrel-b0b0b0b0"},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tt.secrets.Set(config.DestRESTSecret("gma"), "rest/pw?1")
	tt.secrets.Set(config.DestRepoSecret("gma"), "repo-pw-1")
	tt.secrets.Set(config.DestRESTSecret("bro"), "rest-pw-2")
	tt.secrets.Set(config.DestRepoSecret("bro"), "repo-pw-2")
	page := tt.do(req{method: "GET", path: "/settings/recovery", cookie: sess}).Body.String()
	for _, want := range []string{
		"Recovery kit for " + unitID, "Grandma&#39;s", "repo-pw-1", "rest/pw?1",
		// Credentials are escaped in the repository URL.
		"rest:https://hub-1:rest%2Fpw%3F1@gma.example.org:8443/restic/hub-1/",
		// A relayed target is restored from its own network.
		"rest:https://squirrel-b0b0b0b0.local/restic/hub-2/", "on the target's own network",
		"You haven't kept a copy of this kit",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %s", want)
		}
	}
	if t.Failed() {
		t.Log(page)
	}
	if w := tt.do(post("/settings/recovery/saved", url.Values{}, sess)); w.Code != http.StatusSeeOther {
		t.Fatalf("saved: %d", w.Code)
	}
	doc := tt.srv.Config.Get()
	if !doc.RecoveryKit.Current(doc) {
		t.Errorf("not recorded: %+v", doc.RecoveryKit)
	}
	if page := tt.do(req{method: "GET", path: "/settings/recovery?saved=1", cookie: sess}).Body.String(); strings.Contains(page, "You haven't kept") {
		t.Error("still asks after keeping it")
	}
}
