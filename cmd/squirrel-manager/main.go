// Command squirrel-manager is squirrel's unprivileged service (decision S13): the setup wizard, the dashboard, the
// API and the reconcilers. So far: the dashboard with the admin login (task 0027), and the reconciler runner with the
// Syncthing reconciler (task 0029); the setup wizard comes with task 0016.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/wymp/squirrel/internal/auth"
	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/helper"
	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/restic"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/version"
	"github.com/wymp/squirrel/internal/web"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "address to listen on (Caddy fronts it, S10)")
	interval := flag.Duration("reconcile-interval", 5*time.Minute, "how often to reconcile even without changes")
	unitFile := flag.String("unit", "/var/lib/squirrel/unit.json", "the unit's public facts, written by squirrel-helper firstboot")
	configFile := flag.String("config", "/var/lib/squirrel/manager/config.json", "the desired-state document")
	secretsFile := flag.String("secrets", "/var/lib/squirrel/manager/secrets.json", "the manager's secrets")
	helperSocket := flag.String("helper", helper.DefaultSocket, "squirrel-helper's socket")
	sessionsFile := flag.String("sessions", "/var/lib/squirrel/manager/sessions.json", "the admin's login sessions")
	syncthingEnv := flag.String("syncthing-env", "/var/lib/squirrel/manager/syncthing.env", "Syncthing's environment file (its API key), read by systemd")
	caddyfile := flag.String("caddyfile", caddy.ConfigFile, "the Caddyfile Caddy reads")
	caddyBinary := flag.String("caddy", caddy.Binary, "Caddy, to validate the Caddyfile before applying it")
	resticAuth := flag.String("restic-auth", target.AuthFile, "rest-server's accounts, read by rest-server")
	resticBinary := flag.String("restic", restic.Binary, "restic")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	unit, err := readUnit(*unitFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "squirrel-manager:", err)
		os.Exit(1)
	}
	store, err := config.Open(*configFile, config.Default(string(unit.UnitID)))
	if err != nil {
		fmt.Fprintln(os.Stderr, "squirrel-manager:", err)
		os.Exit(1)
	}
	secrets, err := config.OpenSecrets(*secretsFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "squirrel-manager:", err)
		os.Exit(1)
	}
	helperClient := &helper.Client{Socket: *helperSocket}
	services := helper.Services{Client: helperClient}
	targetRec := &target.Reconciler{
		Config:   store.Get,
		Secrets:  secrets,
		Services: services,
		AuthFile: *resticAuth,
		Restic:   &restic.Runner{Binary: *resticBinary, CacheDir: filepath.Join(filepath.Dir(*configFile), "restic-cache")},
	}
	runner := reconcile.NewRunner(*interval,
		&syncthing.Reconciler{
			Config:   store.Get,
			Secrets:  secrets,
			Services: services,
			EnvFile:  *syncthingEnv,
			URL:      "http://" + syncthing.GUIAddress,
			SyncDir:  syncthing.SyncDir,
		},
		targetRec,
		// After Syncthing's, whose API key it uses.
		&caddy.Reconciler{
			Config:   store.Get,
			Secrets:  secrets,
			Services: services,
			File:     *caddyfile,
			Validate: caddy.ExecValidator(*caddyBinary),
		},
	)
	store.Subscribe(func(*config.Document) { runner.Trigger() })
	go runner.Run(ctx)

	sessions, err := auth.OpenSessions(*sessionsFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "squirrel-manager:", err)
		os.Exit(1)
	}
	dashboard := &web.Server{
		UnitID:   string(unit.UnitID),
		Config:   store,
		Secrets:  secrets,
		Sessions: sessions,
		Limiter:  auth.NewLimiter(),
		CheckSetupCode: func(ctx context.Context, code string) (bool, error) {
			var res helper.SetupCodeResult
			err := helperClient.Call(ctx, "identity.check-setup-code", helper.SetupCodeArgs{Code: code}, &res)
			return res.OK, err
		},
		Results:      runner.Results,
		TargetStatus: targetRec.Status,
		Log:          log,
	}
	handler, err := dashboard.Handler()
	if err != nil {
		fmt.Fprintln(os.Stderr, "squirrel-manager:", err)
		os.Exit(1)
	}
	srv := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("squirrel-manager starting", "version", version.Version, "listen", *listen)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, "squirrel-manager:", err)
		os.Exit(1)
	}
}

func readUnit(path string) (provision.Public, error) {
	var pub provision.Public
	data, err := os.ReadFile(path)
	if err != nil {
		return pub, fmt.Errorf("reading the unit's identity (has squirrel-helper firstboot run?): %w", err)
	}
	if err := json.Unmarshal(data, &pub); err != nil {
		return pub, fmt.Errorf("%s: %w", path, err)
	}
	return pub, nil
}
