// Package metrics serves a unit's state in Prometheus' text format (decision S19, task 0064), for owners who run their
// own monitoring. It reads what the manager already knows (the same sources as the alerts) and a little of the
// system; every metric is listed in docs/metrics.md.
package metrics

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wymp/squirrel/internal/backup"
	"github.com/wymp/squirrel/internal/caddy"
	"github.com/wymp/squirrel/internal/config"
	"github.com/wymp/squirrel/internal/maintain"
	"github.com/wymp/squirrel/internal/notify"
	"github.com/wymp/squirrel/internal/reconcile"
	"github.com/wymp/squirrel/internal/storage"
	"github.com/wymp/squirrel/internal/target"
	"github.com/wymp/squirrel/internal/updates"
	"github.com/wymp/squirrel/internal/usage"
)

// Sources is where the metrics come from; any may be nil on a unit without that part.
type Sources struct {
	Version      string
	Config       func() *config.Document
	Results      func() (map[string]reconcile.Result, int)
	Storage      func(ctx context.Context) (*storage.Status, error)
	Updates      func() *updates.Status
	Usage        func() *usage.Estimate
	History      func(n int) ([]backup.Result, error)
	TargetStatus func() map[string]target.SourceStatus
	Maintenance  func() (*maintain.State, error)
	Alerts       func(ctx context.Context) []notify.Alert
	Certificate  func() *caddy.CertState
	// The system's files; tests point them elsewhere.
	ProcDir     string // /proc
	ThermalFile string // /sys/class/thermal/thermal_zone0/temp
}

// HistoryDepth is how many recent backup runs are read for the last success per set and destination.
const HistoryDepth = 500

// Write writes every metric.
func (s Sources) Write(ctx context.Context, out io.Writer) error {
	w := &writer{w: bufio.NewWriter(out)}
	doc := s.Config()

	w.family("squirrel_info", "gauge", "The unit: always 1, with its version, ID and roles as labels.")
	w.sample("squirrel_info", 1, "version", s.Version, "unit", doc.Unit.ID,
		"hub", strconv.FormatBool(doc.Capabilities.SyncHub), "target", strconv.FormatBool(doc.Capabilities.BackupTarget))

	s.system(w)

	if s.Results != nil {
		results, passes := s.Results()
		w.family("squirrel_reconcile_passes_total", "counter", "Reconcile passes since the manager started.")
		w.sample("squirrel_reconcile_passes_total", float64(passes))
		w.family("squirrel_reconciler_failing", "gauge", "1 when a reconciler's last pass failed.")
		for _, name := range sortedKeys(results) {
			w.sample("squirrel_reconciler_failing", b2f(results[name].Err != ""), "reconciler", name)
		}
	}
	if s.Alerts != nil {
		alerts := s.Alerts(ctx)
		w.family("squirrel_problems", "gauge", "Problems the unit reports to its owner (the dashboard's list), by kind.")
		kinds := map[string]int{}
		for _, a := range alerts {
			kind, _, _ := strings.Cut(a.Key, ":")
			kinds[kind]++
		}
		for _, k := range sortedKeys(kinds) {
			w.sample("squirrel_problems", float64(kinds[k]), "kind", k)
		}
	}
	if s.Storage != nil {
		if st, err := s.Storage(ctx); err == nil {
			s.storage(w, st)
		}
	}
	if s.Usage != nil {
		if e := s.Usage(); e != nil && e.HasRate {
			w.family("squirrel_storage_growth_bytes_per_day", "gauge", "How fast the data volume has filled over the last 30 days (negative when it shrank).")
			w.sample("squirrel_storage_growth_bytes_per_day", e.Rate)
			if !e.Full.IsZero() {
				w.family("squirrel_storage_full_timestamp_seconds", "gauge", "Roughly when the data volume fills at that rate.")
				w.sample("squirrel_storage_full_timestamp_seconds", float64(e.Full.Unix()))
			}
		}
	}
	if s.Certificate != nil {
		if c := s.Certificate(); c != nil && !c.NotAfter.IsZero() {
			w.family("squirrel_https_certificate_expiry_timestamp_seconds", "gauge", "When the public HTTPS certificate runs out.")
			w.sample("squirrel_https_certificate_expiry_timestamp_seconds", float64(c.NotAfter.Unix()))
		}
	}
	if s.Updates != nil {
		if u := s.Updates(); u != nil {
			w.family("squirrel_reboot_required", "gauge", "1 when an installed update needs a restart.")
			w.sample("squirrel_reboot_required", b2f(u.RebootRequired))
			w.family("squirrel_updates_last_check_timestamp_seconds", "gauge", "When the package lists last updated successfully.")
			w.sample("squirrel_updates_last_check_timestamp_seconds", unix(u.LastCheck))
			w.family("squirrel_updates_last_run_errors", "gauge", "Errors in unattended-upgrades' latest run.")
			w.sample("squirrel_updates_last_run_errors", float64(len(u.Errors)))
			if u.RolledBack != nil {
				w.family("squirrel_rollback_timestamp_seconds", "gauge", "When a squirrel release was last rolled back.")
				w.sample("squirrel_rollback_timestamp_seconds", unix(u.RolledBack.At), "from", u.RolledBack.From, "to", u.RolledBack.To)
			}
		}
	}
	if s.History != nil && doc.Capabilities.SyncHub {
		if runs, err := s.History(HistoryDepth); err == nil {
			s.backups(w, runs)
		}
	}
	if s.TargetStatus != nil && doc.Capabilities.BackupTarget {
		s.target(w, s.TargetStatus())
	}
	if s.Maintenance != nil && doc.Capabilities.BackupTarget {
		if st, err := s.Maintenance(); err == nil && st != nil {
			s.maintenance(w, st)
		}
	}
	return w.flush()
}

func (s Sources) storage(w *writer, st *storage.Status) {
	w.family("squirrel_storage_prepared", "gauge", "1 when the unit has a data pool.")
	w.sample("squirrel_storage_prepared", b2f(st.Prepared))
	if !st.Prepared {
		return
	}
	w.family("squirrel_storage_mounted", "gauge", "1 when the data volume is up.")
	w.sample("squirrel_storage_mounted", b2f(st.Mounted))
	w.family("squirrel_storage_size_bytes", "gauge", "The data volume's size.")
	w.sample("squirrel_storage_size_bytes", float64(st.Size))
	w.family("squirrel_storage_free_bytes", "gauge", "Space left on the data volume.")
	w.sample("squirrel_storage_free_bytes", float64(st.Free))
	w.family("squirrel_storage_drive_present", "gauge", "1 for each pool drive that's connected, 0 for one that's missing.")
	for _, d := range st.Drives {
		w.sample("squirrel_storage_drive_present", b2f(d.Present), "drive", d.Describe(), "uuid", d.UUID)
	}
	mode := "linear"
	if st.Mode == storage.ModeMirror {
		mode = "mirror"
	}
	w.family("squirrel_storage_mirror", "gauge", "1 when the pool is a mirror, with its state: degraded (running on one drive), and how much of its copy is in step.")
	if mode == "mirror" {
		w.sample("squirrel_storage_mirror", 1, "degraded", strconv.FormatBool(st.Degraded))
		w.family("squirrel_storage_mirror_synced_ratio", "gauge", "How much of the mirror's copy is up to date (1 when whole).")
		w.sample("squirrel_storage_mirror_synced_ratio", st.Synced/100)
	} else {
		w.sample("squirrel_storage_mirror", 0, "degraded", "false")
	}
	w.family("squirrel_storage_replacing", "gauge", "1 while a drive is being replaced.")
	w.sample("squirrel_storage_replacing", b2f(st.Replacing != nil))
}

func (s Sources) backups(w *writer, runs []backup.Result) {
	type key struct{ set, dest string }
	lastOK := map[key]time.Time{}
	last := map[key]backup.Result{}
	for _, r := range runs {
		k := key{r.Set, r.Destination}
		if r.End.After(last[k].End) {
			last[k] = r
		}
		if r.OK() && r.End.After(lastOK[k]) {
			lastOK[k] = r.End
		}
	}
	keys := make([]key, 0, len(last))
	for k := range last {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].set != keys[j].set {
			return keys[i].set < keys[j].set
		}
		return keys[i].dest < keys[j].dest
	})
	w.family("squirrel_backup_last_success_timestamp_seconds", "gauge", "When each set last backed up completely to each destination (0: not yet, among recent runs).")
	for _, k := range keys {
		w.sample("squirrel_backup_last_success_timestamp_seconds", unix(lastOK[k]), "set", k.set, "destination", k.dest)
	}
	w.family("squirrel_backup_last_run_ok", "gauge", "1 when each set's latest run to each destination made a complete snapshot.")
	for _, k := range keys {
		w.sample("squirrel_backup_last_run_ok", b2f(last[k].OK()), "set", k.set, "destination", k.dest)
	}
	w.family("squirrel_backup_last_run_added_bytes", "gauge", "New data each set's latest run stored, after deduplication and compression.")
	for _, k := range keys {
		w.sample("squirrel_backup_last_run_added_bytes", float64(last[k].Added), "set", k.set, "destination", k.dest)
	}
}

func (s Sources) target(w *writer, sources map[string]target.SourceStatus) {
	w.family("squirrel_target_source_last_snapshot_timestamp_seconds", "gauge", "The newest snapshot of each source backing up to this target.")
	for _, id := range sortedKeys(sources) {
		w.sample("squirrel_target_source_last_snapshot_timestamp_seconds", unix(sources[id].Last), "source", id)
	}
	w.family("squirrel_target_source_snapshots", "gauge", "Snapshots in each source's repository.")
	for _, id := range sortedKeys(sources) {
		w.sample("squirrel_target_source_snapshots", float64(sources[id].Snapshots), "source", id)
	}
}

func (s Sources) maintenance(w *writer, st *maintain.State) {
	w.family("squirrel_target_repository_size_bytes", "gauge", "Each source's repository on the drive.")
	for _, id := range sortedKeys(st.Sources) {
		w.sample("squirrel_target_repository_size_bytes", float64(st.Sources[id].Size), "source", id)
	}
	w.family("squirrel_target_last_check_timestamp_seconds", "gauge", "Each repository's last successful check.")
	for _, id := range sortedKeys(st.Sources) {
		w.sample("squirrel_target_last_check_timestamp_seconds", unix(st.Sources[id].Checked), "source", id)
	}
	w.family("squirrel_target_last_maintained_timestamp_seconds", "gauge", "When retention and the check last both succeeded for each repository.")
	for _, id := range sortedKeys(st.Sources) {
		w.sample("squirrel_target_last_maintained_timestamp_seconds", unix(st.Sources[id].Maintained), "source", id)
	}
}

// system reads uptime, load, memory and the SoC's temperature.
func (s Sources) system(w *writer) {
	h := ReadHealth(s.ProcDir, s.ThermalFile)
	if h.Uptime > 0 {
		w.family("squirrel_system_uptime_seconds", "gauge", "How long the system has been up.")
		w.sample("squirrel_system_uptime_seconds", h.Uptime.Seconds())
	}
	if h.HasLoad {
		w.family("squirrel_system_load", "gauge", "The load average, over 1, 5 and 15 minutes.")
		for i, period := range []string{"1m", "5m", "15m"} {
			w.sample("squirrel_system_load", h.Load[i], "period", period)
		}
	}
	if h.MemTotal > 0 {
		w.family("squirrel_system_memory_bytes", "gauge", "Memory: total and available.")
		w.sample("squirrel_system_memory_bytes", float64(h.MemTotal), "kind", "total")
		w.sample("squirrel_system_memory_bytes", float64(h.MemAvailable), "kind", "available")
	}
	if h.HasTemp {
		w.family("squirrel_system_temperature_celsius", "gauge", "The SoC's temperature.")
		w.sample("squirrel_system_temperature_celsius", h.TempC)
	}
}

// Health is the system's vital signs; what can't be read is left zero.
type Health struct {
	Uptime                 time.Duration
	Load                   [3]float64 // 1, 5 and 15 minutes
	HasLoad                bool
	MemTotal, MemAvailable int64
	TempC                  float64
	HasTemp                bool
	CPUs                   int
}

// ReadHealth reads the system's vital signs from procDir (default /proc) and the SoC's thermal zone (default
// /sys/class/thermal/thermal_zone0/temp).
func ReadHealth(procDir, thermal string) Health {
	if procDir == "" {
		procDir = "/proc"
	}
	if thermal == "" {
		thermal = "/sys/class/thermal/thermal_zone0/temp"
	}
	var h Health
	if data, err := os.ReadFile(procDir + "/uptime"); err == nil {
		if f := strings.Fields(string(data)); len(f) > 0 {
			if v, err := strconv.ParseFloat(f[0], 64); err == nil {
				h.Uptime = time.Duration(v * float64(time.Second))
			}
		}
	}
	if data, err := os.ReadFile(procDir + "/loadavg"); err == nil {
		if f := strings.Fields(string(data)); len(f) >= 3 {
			h.HasLoad = true
			for i := range 3 {
				if v, err := strconv.ParseFloat(f[i], 64); err == nil {
					h.Load[i] = v
				} else {
					h.HasLoad = false
				}
			}
		}
	}
	if data, err := os.ReadFile(procDir + "/meminfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			name, rest, ok := strings.Cut(line, ":")
			f := strings.Fields(rest)
			if !ok || len(f) == 0 {
				continue
			}
			v, err := strconv.ParseInt(f[0], 10, 64)
			if err != nil {
				continue
			}
			switch name {
			case "MemTotal":
				h.MemTotal = v * 1024
			case "MemAvailable":
				h.MemAvailable = v * 1024
			}
		}
	}
	if data, err := os.ReadFile(thermal); err == nil {
		if v, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64); err == nil {
			h.TempC, h.HasTemp = v/1000, true
		}
	}
	h.CPUs = runtime.NumCPU()
	return h
}

// writer writes the text format.
type writer struct {
	w   *bufio.Writer
	err error
}

func (w *writer) printf(format string, args ...any) {
	if w.err == nil {
		_, w.err = fmt.Fprintf(w.w, format, args...)
	}
}

func (w *writer) family(name, kind, help string) {
	w.printf("# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
}

// sample writes one sample; labels are name, value pairs.
func (w *writer) sample(name string, v float64, labels ...string) {
	var b strings.Builder
	b.WriteString(name)
	if len(labels) > 0 {
		b.WriteByte('{')
		for i := 0; i+1 < len(labels); i += 2 {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(labels[i])
			b.WriteString(`="`)
			b.WriteString(escape(labels[i+1]))
			b.WriteByte('"')
		}
		b.WriteByte('}')
	}
	w.printf("%s %s\n", b.String(), strconv.FormatFloat(v, 'g', -1, 64))
}

func (w *writer) flush() error {
	if w.err != nil {
		return w.err
	}
	return w.w.Flush()
}

var escaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func escape(s string) string { return escaper.Replace(s) }

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func unix(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.Unix())
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
