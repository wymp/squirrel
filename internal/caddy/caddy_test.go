package caddy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wymp/squirrel/internal/config"
)

func base() Site {
	return Site{UnitID: "squirrel-0a1b2c3d", Storage: "/var/lib/squirrel/caddy", HTTPSPort: 443, HTTPPort: 80}
}

func TestRender(t *testing.T) {
	lan := base()
	hub := base()
	hub.SyncthingAPIKey = "stkey_0123456789abcdef"
	duck := hub
	duck.PublicName, duck.DuckDNS, duck.DuckDNSToken = "home.duckdns.org", "home", "0f1e2d3c-aaaa-bbbb-cccc-0123456789ab"
	own := duck
	own.PublicName = "files.example.com"
	own.Target = true
	target := base()
	target.Target = true
	direct := hub
	direct.PublicName, direct.Direct = "files.example.com", true

	for _, tc := range []struct {
		name      string
		site      Site
		want, not []string
	}{
		{"LAN only, not a hub", lan,
			[]string{"admin off", "squirrel-0a1b2c3d.local {", "tls internal", "reverse_proxy 127.0.0.1:8080", "handle /squirrel-ca.crt {"},
			[]string{"syncthing", "dynamic_dns", "duckdns", "/restic/"}},
		{"target", target,
			[]string{"handle_path /restic/* {", "reverse_proxy 127.0.0.1:8085"},
			[]string{"syncthing"}},
		{"hub", hub,
			[]string{"forward_auth 127.0.0.1:8080", "uri /auth/check", "header_up X-API-Key stkey_0123456789abcdef", "handle_path /syncthing/* {"},
			[]string{"dynamic_dns"}},
		{"DuckDNS", duck,
			[]string{"dynamic_dns {", "duckdns.org home", "home.duckdns.org {", "dns duckdns 0f1e2d3c-aaaa-bbbb-cccc-0123456789ab"},
			[]string{"dns_challenge_override_domain"}},
		{"own domain", own,
			[]string{"files.example.com {", "dns_challenge_override_domain home.duckdns.org", "duckdns.org home"},
			nil},
		{"own domain checked directly", direct,
			[]string{"files.example.com {\n\timport squirrel\n}"},
			[]string{"dynamic_dns", "duckdns", "tls {", "resolvers"}},
	} {
		out, err := Render(tc.site)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for _, w := range tc.want {
			if !strings.Contains(string(out), w) {
				t.Errorf("%s: missing %q\n%s", tc.name, w, out)
			}
		}
		for _, n := range tc.not {
			if strings.Contains(string(out), n) {
				t.Errorf("%s: unexpected %q", tc.name, n)
			}
		}
	}
}

func TestRenderRejectsInjection(t *testing.T) {
	for _, mut := range []func(*Site){
		func(s *Site) { s.UnitID = "squirrel-0a1b2c3d.local {\n}\nevil" },
		func(s *Site) {
			s.PublicName, s.DuckDNS, s.DuckDNSToken = "x.com {\n respond hi\n}", "home", "tok12345678"
		},
		func(s *Site) { s.PublicName, s.DuckDNS, s.DuckDNSToken = "x.example.com", "home", "tok 123\n}" },
		func(s *Site) { s.PublicName, s.DuckDNS, s.DuckDNSToken = "x.example.com", "home", "" },
		func(s *Site) { s.SyncthingAPIKey = "key\n}\nimport evil" },
		func(s *Site) { s.Storage = "/tmp/x\n}" },
		func(s *Site) { s.ACMECA = "http://insecure/dir" },
	} {
		s := base()
		mut(&s)
		if _, err := Render(s); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}

// TestValidateWithCaddy checks every rendered variant with the real Caddy. Set SQUIRREL_CADDY to its binary.
func TestValidateWithCaddy(t *testing.T) {
	bin := os.Getenv("SQUIRREL_CADDY")
	if bin == "" {
		t.Skip("set SQUIRREL_CADDY to squirrel's caddy binary")
	}
	v := ExecValidator(bin)
	s := base()
	s.SyncthingAPIKey = "stkey_0123456789abcdef"
	s.PublicName, s.DuckDNS, s.DuckDNSToken = "files.example.com", "home", "0f1e2d3c-aaaa-bbbb-cccc-0123456789ab"
	s.Target = true
	setup := base()
	setup.SetupNetwork = true
	direct := base()
	direct.PublicName, direct.Direct = "files.example.com", true
	for _, site := range []Site{base(), s, setup, direct} {
		out, err := Render(site)
		if err != nil {
			t.Fatal(err)
		}
		if err := v(context.Background(), out); err != nil {
			t.Errorf("%s: %v\n%s", site.PublicName, err, out)
		}
	}
	if err := v(context.Background(), []byte("{\n\tbogus_option\n}\n")); err == nil {
		t.Error("invalid Caddyfile passed")
	}
}

type fakeServices struct {
	active, enabled bool
	calls           []string
}

func (f *fakeServices) State(context.Context, string) (bool, bool, error) {
	return f.active, f.enabled, nil
}
func (f *fakeServices) SetEnabled(_ context.Context, u string, on bool) error {
	f.active, f.enabled = on, on
	f.calls = append(f.calls, "enable")
	return nil
}
func (f *fakeServices) Restart(context.Context, string) error {
	f.calls = append(f.calls, "restart")
	return nil
}

type mapSecrets map[string]string

func (m mapSecrets) Get(n string) (string, bool) { v, ok := m[n]; return v, ok }

func TestReconciler(t *testing.T) {
	doc := config.Default("squirrel-0a1b2c3d")
	secrets := mapSecrets{}
	svc := &fakeServices{}
	file := filepath.Join(t.TempDir(), "Caddyfile")
	var validated int
	validate := func(context.Context, []byte) error { validated++; return nil }
	r := &Reconciler{Config: func() *config.Document { return doc }, Secrets: secrets, Services: svc, File: file, Validate: validate}
	ctx := context.Background()

	out, err := r.Reconcile(ctx)
	if err != nil || !out.Changed || strings.Join(svc.calls, ",") != "enable" || validated != 1 {
		t.Fatalf("first run: %+v %v %v %d", out, err, svc.calls, validated)
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o640 {
		t.Errorf("Caddyfile mode %v", fi.Mode().Perm())
	}
	svc.calls = nil
	if out, err := r.Reconcile(ctx); err != nil || out.Changed || len(svc.calls) != 0 || validated != 1 {
		t.Fatalf("second run: %+v %v %v", out, err, svc.calls)
	}

	// Becoming a hub adds Syncthing's route: validated, written, restarted.
	doc.Capabilities.SyncHub = true
	secrets[SyncthingKeySecret] = "stkey_0123456789abcdef"
	if out, err := r.Reconcile(ctx); err != nil || !out.Changed || strings.Join(svc.calls, ",") != "restart" {
		t.Fatalf("hub: %+v %v %v", out, err, svc.calls)
	}
	if data, _ := os.ReadFile(file); !strings.Contains(string(data), "/syncthing") {
		t.Error("no Syncthing route")
	}

	// A public name without its token yet: the LAN keeps working, and the message says why.
	doc.Public = config.Public{Name: "home.duckdns.org", DuckDNS: "home"}
	svc.calls = nil
	out, err = r.Reconcile(ctx)
	if err != nil || out.Changed || !strings.Contains(out.Message, "waits for its DuckDNS token") {
		t.Fatalf("no token: %+v %v", out, err)
	}
	secrets[DuckDNSTokenSecret] = "0f1e2d3c-aaaa-bbbb-cccc-0123456789ab"
	if out, err := r.Reconcile(ctx); err != nil || !out.Changed || !strings.Contains(out.Message, "home.duckdns.org") {
		t.Fatalf("with token: %+v %v", out, err)
	}

	// An own domain checked directly needs no token, and doesn't use a saved one.
	doc.Public = config.Public{Name: "files.example.com", Direct: true}
	if out, err := r.Reconcile(ctx); err != nil || !out.Changed || !strings.Contains(out.Message, "files.example.com") {
		t.Fatalf("direct: %+v %v", out, err)
	}
	if data, _ := os.ReadFile(file); strings.Contains(string(data), "duckdns") {
		t.Errorf("a directly checked name still uses DuckDNS:\n%s", data)
	}
	delete(secrets, DuckDNSTokenSecret)
	if out, err := r.Reconcile(ctx); err != nil || out.Changed {
		t.Fatalf("direct, no token: %+v %v", out, err)
	}

	// An invalid result is never applied.
	before, _ := os.ReadFile(file)
	r.Validate = func(context.Context, []byte) error { return errors.New("nope") }
	doc.Public = config.Public{Name: "files.example.com", DuckDNS: "home"}
	svc.calls = nil
	if _, err := r.Reconcile(ctx); err == nil || len(svc.calls) != 0 {
		t.Fatalf("invalid applied: %v %v", err, svc.calls)
	}
	if after, _ := os.ReadFile(file); string(after) != string(before) {
		t.Error("invalid Caddyfile written")
	}
}

func TestSetupNetworkSite(t *testing.T) {
	s := base()
	out, _ := Render(s)
	if strings.Contains(string(out), "http:// {") {
		t.Error("the setup network's site without the setup network")
	}
	s.SetupNetwork = true
	out, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"http:// {", "@setup remote_ip 10.42.0.0/24", "header_up X-Squirrel-Setup-Network 1",
		"request_header -X-Squirrel-Setup-Network"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}
