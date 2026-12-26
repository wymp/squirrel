package syncthing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/provision"
)

// writeBundle provisions a unit into identityDir and returns its bundle.
func writeBundle(t *testing.T, identityDir string) *provision.Bundle {
	t.Helper()
	b, err := provision.New(time.Now(), provision.Options{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := b.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(identityDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(identityDir, provision.StateFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeSyncthing is a stand-in binary for `syncthing generate`: it records its arguments and standard input.
func fakeSyncthing(t *testing.T) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	bin, log = filepath.Join(dir, "syncthing"), filepath.Join(dir, "log")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\nread pw; echo \"pw=${#pw}\" >> " + log +
		"\nfor a; do case $a in --home=*) h=${a#--home=};; esac; done\necho '<configuration/>' > \"$h/config.xml\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func TestPrepare(t *testing.T) {
	root := t.TempDir()
	bin, log := fakeSyncthing(t)
	o := PrepareOptions{
		Home:        filepath.Join(root, "syncthing"),
		IdentityDir: filepath.Join(root, "identity"),
		DataRoot:    filepath.Join(root, "data"),
		Binary:      bin,
	}
	b := writeBundle(t, o.IdentityDir)

	// No data volume yet: no sync directory, everything else done.
	changed, err := Prepare(o)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	for name, want := range map[string]string{"cert.pem": b.Syncthing.Cert, "key.pem": b.Syncthing.Key} {
		got, err := os.ReadFile(filepath.Join(o.Home, name))
		if err != nil || string(got) != want {
			t.Errorf("%s not installed: %v", name, err)
		}
		if fi, _ := os.Stat(filepath.Join(o.Home, name)); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", name, fi.Mode().Perm())
		}
	}
	if fi, _ := os.Stat(o.Home); fi.Mode().Perm() != 0o700 {
		t.Errorf("home mode %v", fi.Mode().Perm())
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "generate --home="+o.Home+" --gui-user=squirrel --gui-password=-") ||
		!strings.Contains(string(calls), "pw=32") {
		t.Errorf("generate not run as expected:\n%s", calls)
	}
	if _, err := os.Stat(filepath.Join(o.DataRoot, "sync")); !os.IsNotExist(err) {
		t.Error("made a sync directory without a data volume")
	}

	// The data volume appears: only the sync directory is new; generate doesn't run again.
	os.Mkdir(o.DataRoot, 0o755)
	if _, err := Prepare(o); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(o.DataRoot, "sync")); err != nil || !fi.IsDir() {
		t.Errorf("no sync directory: %v", err)
	}
	if changed, err := Prepare(o); err != nil || changed {
		t.Errorf("third run: changed=%v err=%v", changed, err)
	}
	if calls2, _ := os.ReadFile(log); strings.Count(string(calls2), "generate") != 1 {
		t.Errorf("generate ran more than once:\n%s", calls2)
	}

	// A different identity (an imported one, say) replaces the installed one.
	b2 := writeBundle(t, o.IdentityDir)
	if changed, err := Prepare(o); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got, _ := os.ReadFile(filepath.Join(o.Home, "cert.pem")); string(got) != b2.Syncthing.Cert {
		t.Error("new identity not installed")
	}
}

func TestPrepareWithoutIdentity(t *testing.T) {
	root := t.TempDir()
	bin, _ := fakeSyncthing(t)
	_, err := Prepare(PrepareOptions{Home: filepath.Join(root, "h"), IdentityDir: filepath.Join(root, "none"), Binary: bin})
	if err == nil {
		t.Error("no error without the unit's identity")
	}
}

// fakeAPI is Syncthing's REST API, enough for the reconciler.
type fakeAPI struct {
	mu       sync.Mutex
	key      string
	options  map[string]any
	gui      map[string]any
	defaults map[string]any
	patches  []string
	down     bool
}

func newFakeAPI(key string) *fakeAPI {
	return &fakeAPI{
		key:      key,
		options:  map[string]any{"urAccepted": 0, "autoUpgradeIntervalH": 12, "globalAnnounceEnabled": true},
		gui:      map[string]any{"user": "squirrel", "password": "$2a$10$x", "insecureAllowFrameLoading": false, "address": GUIAddress},
		defaults: map[string]any{"path": "", "type": "sendreceive"},
	}
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	if r.URL.Path == "/rest/noauth/health" {
		w.Write([]byte(`{"status":"OK"}`))
		return
	}
	if r.Header.Get("X-API-Key") != f.key {
		http.Error(w, "CSRF Error", http.StatusForbidden)
		return
	}
	var section map[string]any
	switch r.URL.Path {
	case "/rest/config/options":
		section = f.options
	case "/rest/config/gui":
		section = f.gui
	case "/rest/config/defaults/folder":
		section = f.defaults
	default:
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		json.NewEncoder(w).Encode(section)
	case http.MethodPatch:
		var p map[string]any
		json.NewDecoder(r.Body).Decode(&p)
		for k, v := range p {
			section[k] = v
		}
		keys := []string{}
		for k := range p {
			keys = append(keys, k)
		}
		f.patches = append(f.patches, r.URL.Path+" "+strings.Join(keys, ","))
	}
}

type fakeServices struct {
	active, enabled bool
	calls           []string
}

func (f *fakeServices) State(context.Context, string) (bool, bool, error) {
	return f.active, f.enabled, nil
}
func (f *fakeServices) SetEnabled(_ context.Context, unit string, on bool) error {
	f.active, f.enabled = on, on
	f.calls = append(f.calls, map[bool]string{true: "enable ", false: "disable "}[on]+unit)
	return nil
}
func (f *fakeServices) Restart(_ context.Context, unit string) error {
	f.calls = append(f.calls, "restart "+unit)
	return nil
}

type mapSecrets map[string]string

func (m mapSecrets) Get(n string) (string, bool) { v, ok := m[n]; return v, ok }
func (m mapSecrets) Set(n, v string) error       { m[n] = v; return nil }

func TestReconciler(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	secrets := mapSecrets{}
	svc := &fakeServices{}
	api := newFakeAPI("")
	srv := httptest.NewServer(api)
	defer srv.Close()
	envFile := filepath.Join(t.TempDir(), "syncthing.env")
	r := &Reconciler{
		Config: func() *config.Document { return doc }, Secrets: secrets, Services: svc,
		EnvFile: envFile, URL: srv.URL, SyncDir: "/srv/squirrel/data/sync", StartTimeout: 2 * time.Second,
	}
	ctx := context.Background()

	// Not a hub: nothing runs, no key is made.
	out, err := r.Reconcile(ctx)
	if err != nil || out.Changed || len(svc.calls) != 0 || len(secrets) != 0 {
		t.Fatalf("not a hub: %+v %v %v %v", out, err, svc.calls, secrets)
	}

	// Becomes a hub: key made and passed, service started, settings settled.
	doc.Capabilities.SyncHub = true
	api.mu.Lock()
	api.key = "" // learned below, once the reconciler has made it
	api.mu.Unlock()
	r.newClient = func(k string) *Client {
		api.mu.Lock()
		api.key = k
		api.mu.Unlock()
		return &Client{URL: srv.URL, APIKey: k}
	}
	out, err = r.Reconcile(ctx)
	if err != nil || !out.Changed {
		t.Fatalf("first run: %+v %v", out, err)
	}
	key := secrets[APIKeySecret]
	if len(key) < 32 {
		t.Fatalf("API key %q", key)
	}
	if env, _ := os.ReadFile(envFile); string(env) != "STGUIAPIKEY="+key+"\n" {
		t.Errorf("env file = %q", env)
	}
	if strings.Join(svc.calls, ";") != "enable "+Unit {
		t.Errorf("service calls %v", svc.calls)
	}
	if api.options["urAccepted"] != float64(-1) || api.options["autoUpgradeIntervalH"] != float64(0) ||
		api.defaults["path"] != "/srv/squirrel/data/sync" || api.defaults["ignorePerms"] != true || api.options["globalAnnounceEnabled"] != true {
		t.Errorf("not settled: options=%v defaults=%v", api.options, api.defaults)
	}

	// Settled: the second run writes nothing.
	n := len(api.patches)
	if out, err := r.Reconcile(ctx); err != nil || out.Changed || len(api.patches) != n {
		t.Fatalf("second run: %+v %v patches=%v", out, err, api.patches[n:])
	}

	// The owner's choices stand; squirrel's own settings come back.
	api.options["urAccepted"] = float64(3)
	api.gui["insecureAllowFrameLoading"] = true
	api.gui["password"] = ""
	api.defaults["path"] = "/srv/squirrel/data/sync/photos"
	if out, err := r.Reconcile(ctx); err != nil || !out.Changed {
		t.Fatalf("drift: %+v %v", out, err)
	}
	if api.options["urAccepted"] != float64(3) || api.defaults["path"] != "/srv/squirrel/data/sync/photos" {
		t.Error("overrode the owner's choices")
	}
	if api.gui["insecureAllowFrameLoading"] != false || api.gui["password"] == "" {
		t.Errorf("GUI not restored: %v", api.gui)
	}

	// The environment file is lost (a restored unit, say): rewritten, and Syncthing restarted to pick it up.
	os.Remove(envFile)
	svc.calls = nil
	if _, err := r.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Join(svc.calls, ";") != "restart "+Unit {
		t.Errorf("service calls %v", svc.calls)
	}

	// Not a hub any more: stopped.
	doc.Capabilities.SyncHub = false
	svc.calls = nil
	if out, err := r.Reconcile(ctx); err != nil || !out.Changed || strings.Join(svc.calls, ";") != "disable "+Unit {
		t.Errorf("stop: %+v %v %v", out, err, svc.calls)
	}
}

func TestReconcilerReportsUnhealthySyncthing(t *testing.T) {
	api := newFakeAPI("k")
	api.down = true
	srv := httptest.NewServer(api)
	defer srv.Close()
	doc := config.Default("squirrel-0a1b2c3d")
	doc.Capabilities.SyncHub = true
	r := &Reconciler{
		Config: func() *config.Document { return doc }, Secrets: mapSecrets{APIKeySecret: "k"},
		Services: &fakeServices{active: true, enabled: true}, EnvFile: filepath.Join(t.TempDir(), "env"),
		URL: srv.URL, SyncDir: "/x", StartTimeout: time.Second,
	}
	if _, err := r.Reconcile(context.Background()); err == nil || !strings.Contains(err.Error(), "isn't answering") {
		t.Errorf("err = %v", err)
	}
}

// TestRealSyncthing settles a real Syncthing. Set SQUIRREL_SYNCTHING to its binary to run it.
func TestRealSyncthing(t *testing.T) {
	bin := os.Getenv("SQUIRREL_SYNCTHING")
	if bin == "" {
		t.Skip("set SQUIRREL_SYNCTHING to a syncthing binary")
	}
	root := t.TempDir()
	o := PrepareOptions{Home: filepath.Join(root, "st"), IdentityDir: filepath.Join(root, "id"), DataRoot: filepath.Join(root, "data"), Binary: bin}
	b := writeBundle(t, o.IdentityDir)
	os.Mkdir(o.DataRoot, 0o755)
	if _, err := Prepare(o); err != nil {
		t.Fatal(err)
	}
	key := "test-api-key-0123456789abcdefghij"
	addr := "127.0.0.1:18384"
	cmd := exec.Command(bin, "serve", "--home="+o.Home, "--no-browser", "--no-restart", "--no-upgrade", "--gui-address="+addr, "--gui-apikey="+key)
	cmd.Env = []string{"HOME=" + root, "STNOUPGRADE=1"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()

	doc := config.Default(string(b.UnitID))
	doc.Capabilities.SyncHub = true
	envFile := filepath.Join(root, "env")
	r := &Reconciler{
		Config: func() *config.Document { return doc }, Secrets: mapSecrets{APIKeySecret: key},
		Services: &fakeServices{active: true, enabled: true}, EnvFile: envFile,
		URL: "http://" + addr, SyncDir: filepath.Join(o.DataRoot, "sync"), StartTimeout: 30 * time.Second,
	}
	os.WriteFile(envFile, []byte("STGUIAPIKEY="+key+"\n"), 0o600)
	ctx := context.Background()
	out, err := r.Reconcile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("first run: %+v", out)
	if out, err := r.Reconcile(ctx); err != nil || out.Changed {
		t.Fatalf("second run: %+v %v", out, err)
	}
	c := &Client{URL: "http://" + addr, APIKey: key}
	id, err := c.DeviceID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want, err := b.SyncthingIdentity().DeviceID()
	if err != nil {
		t.Fatal(err)
	}
	if id != want {
		t.Errorf("device ID %s isn't the unit's (%s)", id, want)
	}
	// Without the API key or the password, the API refuses.
	resp, err := http.Get("http://" + addr + "/rest/config/options")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		t.Errorf("unauthenticated request: %s", resp.Status)
	}
}

func TestSummary(t *testing.T) {
	me, laptop, phone := "MEMEMEM-1", "LAPTOPX-2", "PHONEXX-3"
	api := http.NewServeMux()
	reply := func(path, body string) {
		api.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-API-Key") != "k" {
				http.Error(w, "no", http.StatusForbidden)
				return
			}
			w.Write([]byte(body))
		})
	}
	reply("/rest/system/status", `{"myID":"`+me+`"}`)
	reply("/rest/config/devices", `[{"deviceID":"`+me+`","name":"hub"},{"deviceID":"`+phone+`","name":"phone"},{"deviceID":"`+laptop+`","name":"Laptop"}]`)
	reply("/rest/system/connections", `{"connections":{"`+laptop+`":{"connected":true},"`+phone+`":{"connected":false}}}`)
	reply("/rest/stats/device", `{"`+laptop+`":{"lastSeen":"2026-12-26T10:00:00Z"},"`+phone+`":{"lastSeen":"1970-01-01T00:00:00Z"}}`)
	reply("/rest/config/folders", `[{"id":"pics","label":"Pictures","devices":[{"deviceID":"`+me+`"},{"deviceID":"`+phone+`"}]},{"id":"docs","label":"","devices":[{"deviceID":"`+me+`"},{"deviceID":"`+laptop+`"},{"deviceID":"`+phone+`"}]}]`)
	api.HandleFunc("/rest/db/status", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("folder") {
		case "pics":
			w.Write([]byte(`{"state":"syncing","globalFiles":10,"globalBytes":1000,"needFiles":2,"needBytes":200,"pullErrors":1}`))
		default:
			http.Error(w, "no", http.StatusInternalServerError)
		}
	})
	srv := httptest.NewServer(api)
	defer srv.Close()
	s, err := (&Client{URL: srv.URL, APIKey: "k"}).Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.DeviceID != me || len(s.Devices) != 2 || s.Devices[0].Name != "Laptop" || !s.Devices[0].Connected || s.Devices[0].LastSeen.IsZero() ||
		s.Devices[1].Connected || !s.Devices[1].LastSeen.IsZero() {
		t.Errorf("devices: %+v", s.Devices)
	}
	if len(s.Folders) != 2 || s.Folders[0].Name() != "docs" || s.Folders[0].State != "unknown" || s.Folders[0].Devices != 2 ||
		s.Folders[1].Name() != "Pictures" || s.Folders[1].NeedBytes != 200 || s.Folders[1].Errors != 1 || s.Folders[1].Devices != 1 {
		t.Errorf("folders: %+v", s.Folders)
	}
}
