// Package web is the manager's dashboard (task 0027): the admin login, the dashboard pages, and the auth check Caddy
// asks before proxying Syncthing's interface (S10).
//
// Pages are rendered on the server from html/template with plain CSS: no JavaScript build step, nothing to keep
// current but Go. Caddy fronts the manager (S10), so the manager listens on localhost and trusts Caddy's
// X-Forwarded-For only from a loopback peer.
package web

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/auth"
	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/maintain"
	"github.com/wymp/squirrel/internal/metrics"
	"github.com/wymp/squirrel/internal/notify"
	"github.com/wymp/squirrel/internal/offcopy"
	"github.com/wymp/squirrel/internal/pairing"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/restic"
	"github.com/wymp/squirrel/internal/restore"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/tunnel"
	"github.com/wymp/squirrel/internal/updates"
	"github.com/wymp/squirrel/internal/usage"
	"github.com/wymp/squirrel/internal/version"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// CookieName is the session cookie.
const CookieName = "squirrel_session"

// PasswordSecret names the admin password's hash in the manager's secrets.
const PasswordSecret = "admin.password_hash"

// Secrets is the manager's secret store.
type Secrets interface {
	Get(name string) (string, bool)
	Set(name, value string) error
}

// SetupCodeChecker asks the helper whether a setup code is right (the manager never sees the unit key, S25).
type SetupCodeChecker func(ctx context.Context, code string) (bool, error)

// Server is the dashboard.
type Server struct {
	UnitID         string
	Config         *config.Store
	Secrets        Secrets
	Sessions       *auth.Sessions
	Limiter        *auth.Limiter
	CheckSetupCode SetupCodeChecker
	Results        func() (map[string]reconcile.Result, int)
	Log            *slog.Logger

	pages map[string]*template.Template
	// TargetStatus reports each backup source's state (the target reconciler); nil on units without one.
	TargetStatus func() map[string]target.SourceStatus
	// Backups is the hub's backup reconciler, and History its run history; nil on units without them.
	Backups BackupControl
	History func(n int) ([]backup.Result, error)
	// Maintenance is the target's maintenance reconciler; nil on units without one.
	Maintenance MaintenanceControl
	// Pairing holds the hub's pairing code; PairClient is how a target reaches a hub (nil: the default).
	Pairing    *pairing.Hub
	PairClient *http.Client
	// Alerts is the notification tracker; nil in tests that don't need it.
	Alerts Alerts
	// Tunnel is the hub's tunnel endpoint for relayed targets (task 0041); LocalURL the manager's own address, where
	// the hub's backups reach them; RelayStatus a target's own tunnel.
	Tunnel      *tunnel.Server
	LocalURL    string
	RelayStatus func() (hub string, up bool)
	// Storage is the data pool, through the helper; nil where drives aren't managed.
	Storage Storage
	// UpdateStatus is the updates reconciler's latest check; Reboot restarts the unit.
	UpdateStatus func() *updates.Status
	Reboot       func(ctx context.Context, reason string) error
	// Metrics writes the unit's metrics for /metrics (S19); nil turns it off.
	Metrics MetricsWriter
	// SyncthingImport makes an existing Syncthing's identity, devices and folders this unit's (task 0049).
	SyncthingImport func(ctx context.Context, cert, key, config string) (*syncthing.ImportResult, error)
	// Health reads the system's vital signs, for the overview (task 0028); nil leaves them out.
	Health func() metrics.Health
	// Syncthing is a client for Syncthing's API, for the overview and pairing devices (tasks 0028, 0030); nil on
	// units without Syncthing.
	Syncthing func() *syncthing.Client
	// FactoryReset resets the unit to setup mode, through the helper (task 0018); nil turns it off.
	FactoryReset func(ctx context.Context, keySuffix string, erase bool) error
	// WiFi is the unit's Wi-Fi (task 0015): the setup network, joining networks; nil without one.
	WiFi WiFiOps
	// UnitKey is the helper's unit-key operations: the card on the boot partition, and rotation (task 0047); nil
	// turns the page off.
	UnitKey UnitKeyOps
	// SSH is the helper's SSH key operations (task 0013); nil turns the page and the wizard's step off.
	SSH SSHOps
	// Usage is the data volume's space and time-to-full estimate (task 0024); nil without one.
	Usage func() *usage.Estimate
	// SpaceHandler tells a hub backing up here this target's space (target.StatusHandler); TargetSpace is what the
	// hub's targets last told it (task 0043). Either may be nil.
	SpaceHandler http.Handler
	TargetSpace  func(id string) (target.Watched, bool)
	// Certificate is the public certificate as last checked (task 0026); nil without one.
	Certificate func() *caddy.CertState
	// Copy starts offline copies and reports on them, and PrepareCopy makes a drive a copy drive (task 0038); nil
	// turns them off.
	Copy        *offcopy.Manager
	PrepareCopy func(ctx context.Context, device, keySuffix string) (*storage.Drive, error)
	// Restore browses the hub's backups and gets files back from them (task 0037); nil on units without backups.
	Restore *restore.Manager
}

// timeNow is the clock, for tests.
var timeNow = time.Now

// Handler returns the dashboard's routes.
func (s *Server) Handler() (http.Handler, error) {
	if err := s.parse(); err != nil {
		return nil, err
	}
	static, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /auth/check", s.authCheck)
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /login/reset", s.resetPassword)
	mux.HandleFunc("POST /logout", s.logout)
	mux.Handle("GET /{$}", s.requireLogin(http.HandlerFunc(s.overview)))
	mux.Handle("GET /syncthing", s.requireLogin(http.HandlerFunc(s.syncthingPage)))
	mux.Handle("GET /devices", s.requireLogin(http.HandlerFunc(s.devicesPage)))
	mux.Handle("POST /devices/accept", s.requireLogin(http.HandlerFunc(s.acceptDevice)))
	mux.Handle("POST /devices/dismiss", s.requireLogin(http.HandlerFunc(s.dismissDevice)))
	mux.Handle("POST /devices/folders/accept", s.requireLogin(http.HandlerFunc(s.acceptFolder)))
	mux.Handle("POST /devices/folders/dismiss", s.requireLogin(http.HandlerFunc(s.dismissFolder)))
	mux.Handle("GET /backups", s.requireLogin(http.HandlerFunc(s.backupsPage)))
	mux.Handle("POST /backups/now", s.requireLogin(http.HandlerFunc(s.backupNow)))
	mux.Handle("POST /backups/override", s.requireLogin(http.HandlerFunc(s.backupOverride)))
	mux.Handle("POST /backups/time", s.requireLogin(http.HandlerFunc(s.backupTime)))
	mux.Handle("POST /backups/destinations", s.requireLogin(http.HandlerFunc(s.addDestination)))
	mux.Handle("POST /backups/destinations/{id}/remove", s.requireLogin(http.HandlerFunc(s.removeDestination)))
	if s.SpaceHandler != nil {
		mux.Handle("GET /restic/{account}/"+target.StatusPath, s.SpaceHandler)
	}
	mux.Handle("GET /backups/copy", s.requireLogin(http.HandlerFunc(s.copyPage)))
	mux.Handle("POST /backups/copy/prepare", s.requireLogin(http.HandlerFunc(s.prepareCopyDrive)))
	mux.Handle("POST /backups/copy/start", s.requireLogin(http.HandlerFunc(s.startCopy)))
	mux.Handle("GET /backups/targets/{id}", s.requireLogin(http.HandlerFunc(s.hubTargetPage)))
	mux.Handle("POST /backups/targets/{id}", s.requireLogin(http.HandlerFunc(s.saveHubTarget)))
	mux.Handle("POST /backups/sets", s.requireLogin(http.HandlerFunc(s.addPathSet)))
	mux.Handle("POST /backups/sets/{id}/remove", s.requireLogin(http.HandlerFunc(s.removePathSet)))
	mux.Handle("POST /backups/sources", s.requireLogin(http.HandlerFunc(s.addSource)))
	mux.Handle("GET /backups/sources/{id}", s.requireLogin(http.HandlerFunc(s.sourcePage)))
	mux.Handle("POST /backups/sources/{id}/revoke", s.requireLogin(http.HandlerFunc(s.revokeSource)))
	mux.Handle("POST /backups/sources/{id}/password", s.requireLogin(http.HandlerFunc(s.newSourcePassword)))
	mux.Handle("POST /backups/sources/{id}/retention", s.requireLogin(http.HandlerFunc(s.sourceRetention)))
	mux.Handle("POST /backups/maintenance", s.requireLogin(http.HandlerFunc(s.maintenanceNow)))
	mux.Handle("POST /backups/maintenance/time", s.requireLogin(http.HandlerFunc(s.maintenanceTime)))
	mux.Handle("POST /backups/pairing", s.requireLogin(http.HandlerFunc(s.startPairing)))
	mux.Handle("POST /backups/pairing/cancel", s.requireLogin(http.HandlerFunc(s.cancelPairing)))
	mux.Handle("POST /backups/pair", s.requireLogin(http.HandlerFunc(s.pairWithHub)))
	mux.Handle("GET /backups/restore", s.requireLogin(http.HandlerFunc(s.restorePage)))
	mux.Handle("POST /backups/restore", s.requireLogin(http.HandlerFunc(s.startRestore)))
	mux.Handle("GET /backups/restore/download", s.requireLogin(http.HandlerFunc(s.restoreDownload)))
	if s.Tunnel != nil {
		// A relayed target's tunnel, and the relay to it; neither uses the dashboard's login (SSH keys, and the
		// target's rest-server accounts).
		mux.Handle("GET /tunnel/", s.Tunnel)
		mux.Handle(tunnel.RelayPrefix, s.Tunnel.RelayHandler())
	}
	if s.Pairing != nil {
		// Called by a target's manager, not a browser: no login and no cookies; the code authenticates it.
		mux.Handle("POST "+pairing.Path, s.Pairing.Handler(s.acceptPairing))
	}
	mux.Handle("GET /setup", s.requireLogin(http.HandlerFunc(s.setupPage)))
	mux.Handle("POST /setup/role", s.requireLogin(http.HandlerFunc(s.setupRole)))
	mux.Handle("POST /setup/finish", s.requireLogin(http.HandlerFunc(s.setupFinish)))
	mux.Handle("GET /settings/storage", s.requireLogin(http.HandlerFunc(s.storagePage)))
	mux.Handle("POST /settings/storage/prepare", s.requireLogin(http.HandlerFunc(s.prepareDrive)))
	mux.Handle("POST /settings/storage/add", s.requireLogin(http.HandlerFunc(s.addDrive)))
	mux.Handle("GET /settings/syncthing", s.requireLogin(http.HandlerFunc(s.syncthingImportPage)))
	mux.Handle("POST /settings/syncthing", s.requireLogin(http.HandlerFunc(s.importSyncthing)))
	mux.Handle("POST /settings/storage/replace", s.requireLogin(http.HandlerFunc(s.replaceDrive)))
	mux.Handle("POST /settings/storage/degraded", s.requireLogin(http.HandlerFunc(s.allowDegraded)))
	mux.Handle("GET /settings/updates", s.requireLogin(http.HandlerFunc(s.updatesPage)))
	mux.Handle("POST /settings/updates", s.requireLogin(http.HandlerFunc(s.saveUpdates)))
	mux.Handle("POST /settings/updates/restart", s.requireLogin(http.HandlerFunc(s.restartNow)))
	mux.Handle("GET /settings/public", s.requireLogin(http.HandlerFunc(s.publicPage)))
	mux.Handle("POST /settings/public", s.requireLogin(http.HandlerFunc(s.savePublic)))
	mux.Handle("GET /settings/notifications", s.requireLogin(http.HandlerFunc(s.notificationsPage)))
	mux.Handle("POST /settings/notifications", s.requireLogin(http.HandlerFunc(s.saveNotifications)))
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.Handle("GET /settings/network", s.requireLogin(http.HandlerFunc(s.networkPage)))
	mux.Handle("POST /settings/network/join", s.requireLogin(http.HandlerFunc(s.joinWiFi)))
	mux.Handle("POST /settings/network/forget", s.requireLogin(http.HandlerFunc(s.forgetWiFi)))
	mux.Handle("GET /settings/ssh", s.requireLogin(http.HandlerFunc(s.sshPage)))
	mux.Handle("POST /settings/ssh/keys", s.requireLogin(http.HandlerFunc(s.addSSHKey)))
	mux.Handle("GET /settings/unit-key", s.requireLogin(http.HandlerFunc(s.unitKeyPage)))
	mux.Handle("POST /settings/unit-key/card", s.requireLogin(http.HandlerFunc(s.removeCard)))
	mux.Handle("POST /settings/unit-key/rotate", s.requireLogin(http.HandlerFunc(s.rotateUnitKey)))
	mux.Handle("GET /settings/recovery", s.requireLogin(http.HandlerFunc(s.recoveryPage)))
	mux.Handle("POST /settings/recovery/saved", s.requireLogin(http.HandlerFunc(s.recoverySaved)))
	mux.Handle("POST /settings/metrics", s.requireLogin(http.HandlerFunc(s.metricsToken)))
	mux.Handle("POST /settings/notifications/test", s.requireLogin(http.HandlerFunc(s.testNotifications)))
	mux.Handle("GET /settings/reset", s.requireLogin(http.HandlerFunc(s.resetPage)))
	mux.Handle("POST /settings/reset", s.requireLogin(http.HandlerFunc(s.factoryReset)))
	mux.Handle("GET /settings/password", s.requireLogin(http.HandlerFunc(s.passwordPage)))
	mux.Handle("POST /settings/password", s.requireLogin(http.HandlerFunc(s.changePassword)))
	setupNet := s.setupNetworkHandler(static)
	return s.secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fromSetupNetwork(r) {
			setupNet.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})), nil
}

func (s *Server) parse() error {
	s.pages = map[string]*template.Template{}
	for _, page := range []string{"login", "overview", "syncthing", "password", "public", "backups", "source", "notifications", "setup", "storage", "updates", "stimport", "recovery", "restore", "reset", "devices", "hubtarget", "offcopy", "unitkey", "ssh", "network"} {
		t, err := template.New("layout.html").Funcs(template.FuncMap{
			"since":       func(t time.Time) string { return time.Since(t).Round(time.Second).String() },
			"policy":      describePolicy,
			"size":        humanSize,
			"local":       func(t time.Time) string { return t.Local().Format("Jan 2 15:04") },
			"date":        func(t time.Time) string { return t.Local().Format("2 Jan 2006, 15:04") },
			"base":        path.Base,
			"days":        usage.Days,
			"ago":         ago,
			"dur":         friendlyDuration,
			"restoreURL":  restoreURL,
			"downloadURL": downloadURL,
		}).ParseFS(templateFS, "templates/layout.html", "templates/forms.html", "templates/"+page+".html")
		if err != nil {
			return fmt.Errorf("web: %s: %w", page, err)
		}
		s.pages[page] = t
	}
	return nil
}

// secure adds headers every response gets, and refuses cross-site state changes (CSRF), which also covers Syncthing's
// API through /auth/check: requests with Syncthing's API key skip Syncthing's own CSRF checks (spike 0005).
func (s *Server) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'self'; form-action 'self'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Cache-Control", "no-store")
		// The pairing endpoint uses no cookies, so there's nothing for another site to ride on.
		// Nor does the relay to targets (it passes no cookies on; rest-server's accounts protect it).
		if !safeMethod(r.Method) && !sameOrigin(r) && r.URL.Path != pairing.Path && !strings.HasPrefix(r.URL.Path, tunnel.RelayPrefix) {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// sameOrigin reports whether a request came from this site's own pages: Sec-Fetch-Site where the browser sends it,
// otherwise a matching Origin. A request with neither is refused.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin":
		return true
	case "":
	default:
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == requestHost(r)
}

func requestHost(r *http.Request) string {
	if fh := r.Header.Get("X-Forwarded-Host"); fh != "" && fromLoopback(r) {
		return fh
	}
	return r.Host
}

func fromLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// clientIP is the browser's address: Caddy's X-Forwarded-For (the last hop it added) when Caddy is the peer.
func clientIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if fromLoopback(r) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	return host
}

func (s *Server) hasPassword() bool {
	h, ok := s.Secrets.Get(PasswordSecret)
	return ok && h != ""
}

func (s *Server) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(CookieName)
	return err == nil && s.Sessions.Valid(c.Value)
}

// requireLogin sends visitors without a session to the login page, and an admin who logged in with the setup code
// to choose a password before anything else.
func (s *Server) requireLogin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.loggedIn(r) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if !s.hasPassword() && r.URL.Path != "/settings/password" {
			http.Redirect(w, r, "/settings/password", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// authCheck answers Caddy's forward_auth for Syncthing's interface: 200 for a logged-in admin with a password set,
// 401 otherwise. The CSRF check in secure has already run.
func (s *Server) authCheck(w http.ResponseWriter, r *http.Request) {
	// forward_auth sends the original method in X-Forwarded-Method; a cross-site state change is refused.
	if m := r.Header.Get("X-Forwarded-Method"); m != "" && !safeMethod(m) && !sameOrigin(r) {
		http.Error(w, "cross-site request refused", http.StatusForbidden)
		return
	}
	if !s.loggedIn(r) || !s.hasPassword() {
		// Caddy passes this response on: a browser opening a page goes to the login, anything else (the GUI's own
		// requests) gets a plain 401.
		if safeMethod(r.Header.Get("X-Forwarded-Method")) && strings.Contains(r.Header.Get("Accept"), "text/html") {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		http.Error(w, "log in to the dashboard", http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// healthz is for the unit itself (monitoring, tests), not the internet: refused when it came through Caddy.
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if !fromLoopback(r) || r.Header.Get("X-Forwarded-For") != "" {
		http.NotFound(w, r)
		return
	}
	results, passes := s.Results()
	doc := s.Config.Get()
	writeJSON(w, map[string]any{
		"status":          "ok",
		"version":         version.Version,
		"unit":            doc.Unit.ID,
		"config_revision": doc.Revision,
		"passes":          passes,
		"reconcilers":     results,
	})
}

func (s *Server) setSession(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/",
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
		MaxAge: int(auth.MaxAge / time.Second),
	})
}

func (s *Server) clearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: "", Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode, MaxAge: -1,
	})
}

type pageData struct {
	Title     string
	Unit      string
	Version   string
	Nav       string
	LoggedIn  bool
	Hub       bool
	Error     string
	Notice    string
	FirstRun  bool
	RetryIn   string
	Results   map[string]reconcile.Result
	Passes    int
	Doc       *config.Document
	MinLength int
	// The public-address page.
	Public   config.Public
	HasToken bool
	Caddy    *reconcile.Result
	// The backup target's pages.
	Target  bool
	Sources []sourceRow
	Source  *config.Source
	Conn    *connection
	Maint   *maintain.State
	// A source's page.
	Row  *sourceRow
	Self bool // the unit's own backups, on its own target
	// Pairing: the hub's waiting code.
	PairCode    string
	PairExpires time.Time
	PairAddress string // the hub's public address, for the target to reach it
	// Relaying (task 0041): on a hub, which relayed targets' tunnels are up; on a target, its own tunnel.
	RelayUp  map[string]bool
	RelayHub string
	TunnelUp bool
	// Notifications.
	Notify           config.Notify
	HasNtfyToken     bool
	HasEmailPassword bool
	Problems         []notify.Known
	Tests            []testResult
	SetPolicies      []maintain.SetRun
	ClientPolicy     *restic.Policy
	// A hub's backups.
	Job          *backup.Job
	JobErr       string
	History      []historyRow
	BackupsState *reconcile.Result
	// Updates.
	UpdateStatus *updates.Status
	NextRestart  time.Time
	Imported     *syncthing.ImportResult
	MetricsToken string
	Reset        bool // the login page offers the setup code instead of the password
	Kit          []KitRepo
	KitCurrent   bool
	Now          time.Time
	MetricsURL   string
	Restore      *restoreData
	Usage        *usage.Estimate
	ResetStarted bool
	Overview     *overviewData
	Pairing      *devicesData
	HubTarget    *hubTarget
	Cert         *caddy.CertState
	OffCopy      *copyData
	UnitKey      *unitKeyData
	Network      *networkData
	SSH          *sshData
	// Storage.
	Pool       *storage.Status
	Drives     []storage.Drive
	StorageErr string
	// The setup wizard: its step, and where a shared form goes next.
	Step string
	Next string
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, page string, status int, d pageData) {
	d.Unit = s.UnitID
	d.Version = version.Version
	d.LoggedIn = s.loggedIn(r)
	caps := s.Config.Get().Capabilities
	d.Hub, d.Target = caps.SyncHub, caps.BackupTarget
	if d.Target && s.RelayStatus != nil {
		d.RelayHub, d.TunnelUp = s.RelayStatus()
	}
	d.MinLength = auth.MinPasswordLen
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages[page].Execute(w, d); err != nil && !errors.Is(err, context.Canceled) {
		s.Log.Error("rendering", "page", page, "err", err)
	}
}

// ago says how long ago t was, roughly: "just now", "5 minutes ago", "3 hours ago", "2 days ago".
func ago(t time.Time) string {
	d := timeNow().Sub(t)
	if d < time.Minute {
		return "just now"
	}
	return friendlyDuration(d) + " ago"
}

// friendlyDuration says a duration roughly, in its largest unit: "5 minutes", "3 hours", "2 days".
func friendlyDuration(d time.Duration) string {
	unit := func(n int, name string) string {
		if n == 1 {
			return "1 " + name
		}
		return strconv.Itoa(n) + " " + name + "s"
	}
	switch {
	case d < time.Minute:
		return unit(int(d.Seconds()), "second")
	case d < time.Hour:
		return unit(int(d.Minutes()), "minute")
	case d < 48*time.Hour:
		return unit(int(d.Hours()), "hour")
	}
	return unit(int(d.Hours()/24), "day")
}
