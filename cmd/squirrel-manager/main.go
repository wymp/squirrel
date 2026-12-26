// Command squirrel-manager is squirrel's unprivileged service (decision S13): the setup wizard, the dashboard, the
// API and the reconcilers. So far: a health endpoint, and the reconciler runner with the Syncthing reconciler (task
// 0029); the dashboard and wizard come in later tasks.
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
	"syscall"
	"time"

	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/helper"
	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/version"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "address to listen on (Caddy fronts it, S10)")
	interval := flag.Duration("reconcile-interval", 5*time.Minute, "how often to reconcile even without changes")
	unitFile := flag.String("unit", "/var/lib/squirrel/unit.json", "the unit's public facts, written by squirrel-helper firstboot")
	configFile := flag.String("config", "/var/lib/squirrel/manager/config.json", "the desired-state document")
	secretsFile := flag.String("secrets", "/var/lib/squirrel/manager/secrets.json", "the manager's secrets")
	helperSocket := flag.String("helper", helper.DefaultSocket, "squirrel-helper's socket")
	syncthingEnv := flag.String("syncthing-env", "/var/lib/squirrel/manager/syncthing.env", "Syncthing's environment file (its API key), read by systemd")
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
	services := helper.Services{Client: &helper.Client{Socket: *helperSocket}}
	runner := reconcile.NewRunner(*interval,
		&syncthing.Reconciler{
			Config:   store.Get,
			Secrets:  secrets,
			Services: services,
			EnvFile:  *syncthingEnv,
			URL:      "http://" + syncthing.GUIAddress,
			SyncDir:  syncthing.SyncDir,
		},
	)
	store.Subscribe(func(*config.Document) { runner.Trigger() })
	go runner.Run(ctx)

	srv := &http.Server{
		Addr:              *listen,
		Handler:           newMux(store, runner),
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

func newMux(store *config.Store, runner *reconcile.Runner) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		results, passes := runner.Results()
		doc := store.Get()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "ok",
			"version":         version.Version,
			"unit":            doc.Unit.ID,
			"config_revision": doc.Revision,
			"passes":          passes,
			"reconcilers":     results,
		})
	})
	return mux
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
