package metrics

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/maintain"
	"github.com/wymp/squirrel/internal/notify"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/rollback"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/updates"
	"github.com/wymp/squirrel/internal/usage"
)

func TestWrite(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "uptime"), []byte("3600.50 7000.00\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "loadavg"), []byte("0.50 0.25 0.10 1/200 999\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "meminfo"), []byte("MemTotal:        3884000 kB\nMemFree:  100 kB\nMemAvailable:    2000000 kB\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "temp"), []byte("48312\n"), 0o644)
	doc := config.Default("squirrel-1234abcd")
	doc.Capabilities.SyncHub, doc.Capabilities.BackupTarget = true, true
	t0 := time.Date(2026, 12, 26, 2, 30, 0, 0, time.UTC)
	s := Sources{
		Version: "v0.3.0",
		Config:  func() *config.Document { return doc },
		Results: func() (map[string]reconcile.Result, int) {
			return map[string]reconcile.Result{"caddy": {}, "storage": {Err: "a drive is missing"}}, 12
		},
		Storage: func(context.Context) (*storage.Status, error) {
			return &storage.Status{Prepared: true, Mounted: true, Size: 2e12, Free: 5e11, Mode: storage.ModeMirror, Synced: 42.5,
				Drives: []storage.MemberStatus{{Member: storage.Member{UUID: "u1", Model: "Disk \"A\""}, Present: true}, {Member: storage.Member{UUID: "u2", Model: "B"}}}}, nil
		},
		Updates: func() *updates.Status {
			return &updates.Status{RebootRequired: true, LastCheck: t0, RolledBack: &rollback.Event{From: "0.4.0", To: "0.3.0", At: t0}}
		},
		History: func(int) ([]backup.Result, error) {
			return []backup.Result{
				{Set: "docs", Destination: "gma", End: t0, Snapshot: "s1", Added: 100},
				{Set: "docs", Destination: "gma", End: t0.Add(24 * time.Hour), Err: "unreachable"},
				{Set: "pics", Destination: "gma", End: t0, Refused: "shrank"},
			}, nil
		},
		TargetStatus: func() map[string]target.SourceStatus {
			return map[string]target.SourceStatus{"laptop-aaaaaa": {Last: t0, Snapshots: 7}}
		},
		Maintenance: func() (*maintain.State, error) {
			return &maintain.State{Sources: map[string]*maintain.SourceState{"laptop-aaaaaa": {Size: 5e9, Checked: t0}}}, nil
		},
		Alerts: func(context.Context) []notify.Alert {
			return []notify.Alert{{Key: "backup:docs:gma"}, {Key: "backup:pics:gma"}, {Key: "storage"}}
		},
		Certificate: func() *caddy.CertState {
			return &caddy.CertState{Name: "hub.example.org", NotAfter: time.Unix(1830000000, 0)}
		},
		Usage: func() *usage.Estimate {
			return &usage.Estimate{HasRate: true, Rate: 2e9, Full: t0.Add(250 * 24 * time.Hour)}
		},
		ProcDir: dir, ThermalFile: filepath.Join(dir, "temp"),
	}
	var buf bytes.Buffer
	if err := s.Write(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		`squirrel_info{version="v0.3.0",unit="squirrel-1234abcd",hub="true",target="true"} 1`,
		"squirrel_system_uptime_seconds 3600.5",
		`squirrel_system_load{period="5m"} 0.25`,
		`squirrel_system_memory_bytes{kind="available"} 2.048e+09`,
		"squirrel_system_temperature_celsius 48.312",
		"squirrel_reconcile_passes_total 12",
		`squirrel_reconciler_failing{reconciler="caddy"} 0`,
		`squirrel_reconciler_failing{reconciler="storage"} 1`,
		`squirrel_problems{kind="backup"} 2`,
		`squirrel_storage_free_bytes 5e+11`,
		"squirrel_storage_growth_bytes_per_day 2e+09",
		"squirrel_storage_full_timestamp_seconds 1.8198522e+09",
		"squirrel_https_certificate_expiry_timestamp_seconds 1.83e+09",
		`squirrel_storage_drive_present{drive="Disk \"A\"",uuid="u1"} 1`,
		`squirrel_storage_drive_present{drive="B",uuid="u2"} 0`,
		`squirrel_storage_mirror{degraded="false"} 1`,
		"squirrel_storage_mirror_synced_ratio 0.425",
		"squirrel_reboot_required 1",
		`squirrel_rollback_timestamp_seconds{from="0.4.0",to="0.3.0"} 1.7982522e+09`,
		`squirrel_backup_last_success_timestamp_seconds{set="docs",destination="gma"} 1.7982522e+09`,
		`squirrel_backup_last_success_timestamp_seconds{set="pics",destination="gma"} 0`,
		`squirrel_backup_last_run_ok{set="docs",destination="gma"} 0`,
		`squirrel_target_source_snapshots{source="laptop-aaaaaa"} 7`,
		`squirrel_target_repository_size_bytes{source="laptop-aaaaaa"} 5e+09`,
		"# TYPE squirrel_reconcile_passes_total counter",
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("missing %s", want)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
	// Each family is declared once.
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "# TYPE ") {
			name := strings.Fields(line)[2]
			if seen[name] {
				t.Errorf("%s declared twice", name)
			}
			seen[name] = true
		}
	}
	// A plain unit without drives or roles still answers.
	doc2 := config.Default("u2")
	buf.Reset()
	if err := (Sources{Version: "dev", Config: func() *config.Document { return doc2 }, ProcDir: dir}).Write(context.Background(), &buf); err != nil || !strings.Contains(buf.String(), `hub="false"`) {
		t.Errorf("plain unit: %v\n%s", err, buf.String())
	}
}
