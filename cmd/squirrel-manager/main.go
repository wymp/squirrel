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

	"github.com/wymp/squirrel/internal/alerts"
	"github.com/wymp/squirrel/internal/auth"
	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/firewall"
	"github.com/wymp/squirrel/internal/helper"
	"github.com/wymp/squirrel/internal/hostname"
	"github.com/wymp/squirrel/internal/maintain"
	"github.com/wymp/squirrel/internal/metrics"
	"github.com/wymp/squirrel/internal/notify"
	"github.com/wymp/squirrel/internal/offcopy"
	"github.com/wymp/squirrel/internal/pairing"
	"github.com/wymp/squirrel/internal/provision"
	"github.com/wymp/squirrel/internal/pwreset"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/relay"
	"github.com/wymp/squirrel/internal/restic"
	"github.com/wymp/squirrel/internal/restore"
	"github.com/wymp/squirrel/internal/rollback"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/syncthing"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/tunnel"
	"github.com/wymp/squirrel/internal/updates"
	"github.com/wymp/squirrel/internal/usage"
	"github.com/wymp/squirrel/internal/version"
	"github.com/wymp/squirrel/internal/web"
	"github.com/wymp/squirrel/internal/wifi"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "backup" {
		os.Exit(runBackup(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "restore" {
		os.Exit(runRestore(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "maintain" {
		os.Exit(runMaintain(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "copy" {
		os.Exit(runCopy(os.Args[2:]))
	}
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
	backupJob := flag.String("backup-job", backup.JobFile, "the backup job, read by squirrel-backup.service")
	backupHistory := flag.String("backup-history", backup.HistoryFile, "the backup history, written by squirrel-backup.service")
	maintenanceJob := flag.String("maintenance-job", maintain.JobFile, "the maintenance job, read by squirrel-maintenance.service")
	maintenanceState := flag.String("maintenance-state", maintain.StateFile, "what maintenance found, written by squirrel-maintenance.service")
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
	drives := helper.Storage{Client: helperClient}
	targetRec := &target.Reconciler{
		Config:   store.Get,
		Secrets:  secrets,
		Services: services,
		AuthFile: *resticAuth,
		Restic:   &restic.Runner{Binary: *resticBinary, CacheDir: filepath.Join(filepath.Dir(*configFile), "restic-cache")},
	}
	backups := &backup.Reconciler{
		Config:   store.Get,
		Secrets:  secrets,
		Folders:  syncthingFolders{secrets},
		Services: services,
		JobFile:  *backupJob,
		History:  *backupHistory,
	}
	maintenance := &maintain.Reconciler{
		Config:    store.Get,
		Secrets:   secrets,
		Services:  services,
		JobFile:   *maintenanceJob,
		StateFile: *maintenanceState,
	}
	tracker := &notify.Tracker{
		Path:     filepath.Join(filepath.Dir(*configFile), "alerts.json"),
		Unit:     string(unit.UnitID),
		Channels: func() []notify.Channel { return alerts.Channels(store.Get(), secrets) },
		Log:      log,
	}
	hostKey, err := tunnel.Key(secrets, config.TunnelHostKeySecret)
	if err != nil {
		fmt.Fprintln(os.Stderr, "squirrel-manager:", err)
		os.Exit(1)
	}
	tunnels := tunnel.NewServer(hostKey, log)
	// A relayed target's tunnel reaches the front: its status for the hub, and rest-server for the rest.
	relays := &relay.Reconciler{Config: store.Get, Secrets: secrets, Server: tunnels, LocalAddr: target.FrontListen, Log: log}
	storageRec := &storage.Reconciler{Pool: drives}
	usageRec := &usage.Reconciler{
		Storage:      drives.Status,
		History:      &usage.History{Path: filepath.Join(filepath.Dir(*configFile), "usage.json")},
		LocalBackups: func() bool { return store.Get().HasSelfSource() },
	}
	system := helper.System{Client: helperClient}
	updatesRec := &updates.Reconciler{
		Config: store.Get,
		System: system,
		// A restart mustn't cut these short.
		Busy: func(ctx context.Context) string {
			for unit, what := range map[string]string{"squirrel-backup.service": "a backup", "squirrel-maintenance.service": "maintenance", restore.Unit: "a restore", offcopy.Unit: "an offline copy"} {
				if running, err := services.Running(ctx, unit); err != nil || running {
					return what
				}
			}
			// A drive being replaced, or a mirror still copying onto a new drive.
			if st, err := drives.Status(ctx); err == nil && st.Replacing != nil {
				return "a drive replacement"
			} else if err == nil && st.Mode == storage.ModeMirror && st.Mounted && !st.Degraded && st.Synced < 100 {
				return "the mirror's copy"
			}
			return ""
		},
		Uptime:     updates.ProcUptime,
		RolledBack: rollback.Latest,
	}
	// What this unit, as a target, tells the hubs backing up to it; and, as a hub, what its targets tell it.
	spaceHandler := target.StatusHandler(store.Get, secrets, usageRec.Latest)
	targetSpace := &target.Watcher{
		Dests: func(ctx context.Context) ([]target.Dest, error) {
			if !store.Get().Capabilities.SyncHub {
				return nil, nil
			}
			job, err := backups.Job(ctx)
			if err != nil || job == nil {
				return nil, err
			}
			var out []target.Dest
			for _, d := range job.Destinations {
				if d.ID != config.SelfSourceID {
					out = append(out, target.Dest{ID: d.ID, URL: d.URL, User: d.User, Password: d.RESTPassword})
				}
			}
			return out, nil
		},
		HTTP: &http.Client{Timeout: 30 * time.Second},
		Log:  log,
	}
	go targetSpace.Run(ctx)
	go func() {
		front := &http.Server{Addr: target.FrontListen, Handler: target.Front(spaceHandler, target.Listen), ReadHeaderTimeout: 30 * time.Second}
		go func() { <-ctx.Done(); front.Close() }()
		if err := front.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("the relay front", "err", err)
		}
	}()
	certs := &caddy.CertCheck{}
	copies := &offcopy.Manager{Config: store.Get, Secrets: secrets, Services: services}
	var runner *reconcile.Runner
	alertsRec := &alerts.Reconciler{Tracker: tracker, Sources: alerts.Sources{
		Config:        store.Get,
		Job:           backups.Job,
		History:       func(n int) ([]backup.Result, error) { return backup.ReadHistory(*backupHistory, n) },
		TargetStatus:  targetRec.Status,
		Maintenance:   maintenance.State,
		Results:       func() (map[string]reconcile.Result, int) { return runner.Results() },
		Storage:       drives.Status,
		Updates:       updatesRec.Status,
		Usage:         usageRec.Latest,
		TargetSpace:   targetSpace.Get,
		Certificate:   certs.State,
		Copy:          copies.Status,
		PasswordReset: func() time.Time { return pwreset.LastApplied(pwreset.Applied) },
		CardOnBoot:    system.CardOnBoot,
	}}
	unitMetrics := metrics.Sources{
		Usage:        usageRec.Latest,
		Version:      version.Version,
		Config:       store.Get,
		Results:      func() (map[string]reconcile.Result, int) { return runner.Results() },
		Storage:      drives.Status,
		Updates:      updatesRec.Status,
		History:      alertsRec.Sources.History,
		TargetStatus: targetRec.Status,
		Maintenance:  maintenance.State,
		Alerts:       alertsRec.Sources.Current,
		Certificate:  certs.State,
	}
	// The setup network (task 0015, S15): up while the unit is being set up or has lost its network.
	wifiSup := &wifi.Supervisor{
		Ops:           wifiOps{system},
		SetupComplete: func() bool { return store.Get().Unit.SetupComplete },
		OnChange:      func() { runner.Trigger() },
		Log:           log.With("component", "wifi"),
	}
	runner = reconcile.NewRunner(*interval,
		// First: whether the volume the others use is up.
		storageRec,
		&firewall.Reconciler{Config: store.Get, Apply: system.ApplyFirewall},
		&hostname.AliasReconciler{Publish: system.PublishAlias},
		&syncthing.Reconciler{
			Config:   store.Get,
			Secrets:  secrets,
			Services: services,
			EnvFile:  *syncthingEnv,
			URL:      "http://" + syncthing.GUIAddress,
			SyncDir:  syncthing.SyncDir,
		},
		targetRec,
		maintenance,
		relays,
		backups,
		// After Syncthing's, whose API key it uses.
		&caddy.Reconciler{
			Config:   store.Get,
			Secrets:  secrets,
			Services: services,
			File:     *caddyfile,
			Validate: caddy.ExecValidator(*caddyBinary),
			Certs:    certs,
			// The setup network's phones reach the Wi-Fi page through Caddy (task 0015).
			SetupNetwork: wifiSup.SetupNetworkOn,
		},
		updatesRec,
		usageRec,
		// Last: it reports on the others.
		alertsRec,
	)
	store.Subscribe(func(*config.Document) { runner.Trigger(); targetSpace.Trigger() })
	go runner.Run(ctx)
	go wifiSup.Run(ctx)
	// A drive pulled from a running unit is noticed within half a minute, not at the next pass (task 0022).
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if o, err := storageRec.Reconcile(ctx); err == nil && o.Changed {
					log.Warn("storage", "msg", o.Message)
					runner.Trigger()
				}
			}
		}
	}()

	sessions, err := auth.OpenSessions(*sessionsFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "squirrel-manager:", err)
		os.Exit(1)
	}
	// A password the owner left on the boot partition, which the helper hashed at boot (task 0018).
	if did, err := pwreset.Apply(pwreset.Handoff, pwreset.Applied, secrets, web.PasswordSecret, sessions); err != nil {
		log.Error("resetting the admin password from the SD card", "err", err)
	} else if did {
		log.Warn("the admin password was reset from a file on the SD card; every session ended")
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
		Results:         runner.Results,
		TargetStatus:    targetRec.Status,
		Backups:         backups,
		Maintenance:     maintenance,
		Pairing:         &pairing.Hub{},
		Alerts:          tracker,
		Tunnel:          tunnels,
		Storage:         drives,
		UpdateStatus:    updatesRec.Status,
		Reboot:          system.Reboot,
		SyncthingImport: system.ImportSyncthing,
		Metrics:         unitMetrics.Write,
		Usage:           usageRec.Latest,
		SpaceHandler:    spaceHandler,
		Certificate:     certs.State,
		Copy:            copies,
		PrepareCopy:     drives.PrepareCopy,
		TargetSpace:     targetSpace.Get,
		FactoryReset:    system.FactoryReset,
		UnitKey:         system,
		SSH:             sshOps{system},
		WiFi:            webWiFi{wifiSup, system},
		Health:          func() metrics.Health { return metrics.ReadHealth("", "") },
		Syncthing: func() *syncthing.Client {
			key, _ := secrets.Get(syncthing.APIKeySecret)
			return &syncthing.Client{URL: "http://" + syncthing.GUIAddress, APIKey: key}
		},
		Restore: &restore.Manager{
			Job: backups.Job,
			// Browsing takes no locks: nothing is left on a target, and a target's maintenance never holds it up.
			Restic:     &restic.Runner{Binary: *resticBinary, CacheDir: filepath.Join(filepath.Dir(*configFile), "restic-cache"), NoLock: true},
			Services:   services,
			JobFile:    restore.JobFile,
			StatusFile: restore.StatusFile,
		},
		LocalURL:    "http://" + *listen,
		RelayStatus: relays.TargetConnected,
		History: func(n int) ([]backup.Result, error) {
			return backup.ReadHistory(*backupHistory, n)
		},
		Log: log,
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

// runBackup is squirrel-backup.service: it runs the job the manager wrote and appends the results to the history
// (task 0035). It exits non-zero if any set wasn't backed up completely, so systemd shows the run as failed.
func runBackup(args []string) int {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	jobFile := fs.String("job", backup.JobFile, "the job the manager wrote")
	history := fs.String("history", backup.HistoryFile, "where results go")
	resticBin := fs.String("restic", restic.Binary, "restic")
	cache := fs.String("cache", filepath.Join(filepath.Dir(backup.HistoryFile), "cache"), "restic's cache")
	fs.Parse(args)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A target's maintenance locks a repository while it prunes; wait for it rather than miss the day.
	r := &backup.Runner{Restic: &restic.Runner{Binary: *resticBin, CacheDir: *cache, RetryLock: 2 * time.Hour}, Log: log}
	results, err := backup.RunJob(ctx, r, *jobFile, *history)
	if err != nil {
		log.Error("backup run", "err", err)
		return 1
	}
	failed := 0
	for _, res := range results {
		if !res.OK() {
			failed++
		}
	}
	log.Info("backup run finished", "runs", len(results), "not_ok", failed)
	if failed > 0 {
		return 1
	}
	return 0
}

// runRestore is squirrel-restore.service: it restores what the manager's job asks for, as Syncthing's user, and
// reports in the status file the dashboard shows (task 0037).
func runRestore(args []string) int {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	jobFile := fs.String("job", restore.JobFile, "the job the manager wrote")
	status := fs.String("status", restore.StatusFile, "where the outcome goes")
	resticBin := fs.String("restic", restic.Binary, "restic")
	cache := fs.String("cache", filepath.Join(filepath.Dir(restore.StatusFile), "cache"), "restic's cache")
	fs.Parse(args)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The target's maintenance may hold the repository for a while; wait rather than fail.
	r := &restic.Runner{Binary: *resticBin, CacheDir: *cache, RetryLock: time.Hour}
	if err := restore.RunJob(ctx, r, *jobFile, *status); err != nil {
		log.Error("restore", "err", err)
		return 1
	}
	log.Info("restore finished")
	return 0
}

// runCopy is squirrel-copy.service: every repository on the target copied to the offline copy drive, which the
// service's ExecStartPre has mounted (task 0038). It exits non-zero if any repository wasn't copied.
func runCopy(args []string) int {
	fs := flag.NewFlagSet("copy", flag.ExitOnError)
	jobFile := fs.String("job", offcopy.JobFile, "the job the manager wrote")
	status := fs.String("status", offcopy.StatusFile, "where the status goes")
	resticBin := fs.String("restic", restic.Binary, "restic")
	fs.Parse(args)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Maintenance or a backup may hold a repository for a while; wait rather than fail.
	rr := &restic.Runner{Binary: *resticBin, CacheDir: filepath.Join(filepath.Dir(*status), "cache"), RetryLock: time.Hour}
	st, err := offcopy.RunJob(ctx, &offcopy.Runner{Restic: rr, Log: log}, *jobFile, *status)
	if err != nil {
		log.Error("offline copy", "err", err)
		return 1
	}
	log.Info("offline copy finished", "repositories", len(st.Repos))
	return 0
}

// runMaintain is squirrel-maintenance.service: retention, pruning and checks on the target's repositories, directly
// on the drive (task 0042). It exits non-zero if any repository had a problem.
func runMaintain(args []string) int {
	fs := flag.NewFlagSet("maintain", flag.ExitOnError)
	jobFile := fs.String("job", maintain.JobFile, "the job the manager wrote")
	state := fs.String("state", maintain.StateFile, "where the state goes")
	root := fs.String("root", maintain.Root, "the repositories")
	resticBin := fs.String("restic", restic.Binary, "restic")
	fs.Parse(args)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// restic's cache holds only encrypted metadata. A backup holding a lock gets an hour to finish.
	rr := &restic.Runner{Binary: *resticBin, CacheDir: filepath.Join(filepath.Dir(*state), "cache"), RetryLock: time.Hour}
	r := &maintain.Runner{Restic: rr, Root: *root, Log: log}
	st, err := maintain.RunJob(ctx, r, *jobFile, *state)
	if err != nil {
		log.Error("maintenance", "err", err)
		return 1
	}
	problems := 0
	for _, s := range st.Sources {
		if s.Err != "" && !s.Waiting {
			problems++
		}
	}
	log.Info("maintenance finished", "repositories", len(st.Sources), "problems", problems)
	if problems > 0 {
		return 1
	}
	return 0
}

// syncthingFolders lists Syncthing's folders for the backup sets.
type syncthingFolders struct{ secrets *config.Secrets }

func (f syncthingFolders) Folders(ctx context.Context) ([]backup.Folder, error) {
	key, _ := f.secrets.Get(syncthing.APIKeySecret)
	folders, err := (&syncthing.Client{URL: "http://" + syncthing.GUIAddress, APIKey: key}).Folders(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]backup.Folder, len(folders))
	for i, x := range folders {
		out[i] = backup.Folder{ID: x.ID, Label: x.Label, Path: x.Path}
	}
	return out, nil
}

// sshOps gives the dashboard the helper's SSH operations in its own terms.
type sshOps struct{ helper.System }

func (o sshOps) SSHKeys(ctx context.Context) (web.SSHState, error) {
	k, err := o.System.SSHKeys(ctx)
	return web.SSHState{User: k.User, Active: k.Active, Keys: k.Keys}, err
}

// wifiOps gives the Wi-Fi supervisor the helper's operations in its terms.
type wifiOps struct{ helper.System }

func (o wifiOps) WiFiStatus(ctx context.Context) (wifi.Status, string, error) {
	st, err := o.System.WiFiStatus(ctx)
	return st.Status, st.Saved, err
}

// webWiFi is the dashboard's Wi-Fi: the supervisor, plus the helper's scan and forget.
type webWiFi struct {
	*wifi.Supervisor
	system helper.System
}

func (w webWiFi) Scan(ctx context.Context) ([]wifi.Network, error) { return w.system.WiFiScan(ctx) }
func (w webWiFi) Forget(ctx context.Context) error                 { return w.system.ForgetWiFi(ctx) }
