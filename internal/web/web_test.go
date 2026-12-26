package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/wymp/squirrel/internal/auth"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/reconcile"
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
}

func (tt *tester) do(r req) *httptest.ResponseRecorder {
	tt.t.Helper()
	var body io.Reader
	if r.form != nil {
		body = strings.NewReader(r.form.Encode())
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
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Password saved") {
		t.Fatalf("set password: %d %s", w.Code, w.Body.String())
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
	// A stale form.
	if w := tt.do(post("/settings/public", url.Values{"revision": {"0"}, "duckdns": {"home"}}, sess)); w.Code != http.StatusConflict {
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
