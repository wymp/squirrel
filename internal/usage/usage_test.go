package usage

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/wymp/squirrel/internal/storage"
)

const gib = 1 << 30

var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func TestCalculate(t *testing.T) {
	// Not enough history: no rate, but the room for files is there.
	e := Calculate(nil, Sample{Time: t0, Used: 100 * gib, Size: 1000 * gib}, 900*gib, LocalBackupFactor)
	if e.HasRate || !e.Full.IsZero() || e.RoomForFiles != int64(float64(e.Free)/2.1) || math.Round(e.Percent()) != 10 {
		t.Errorf("no history: %+v", e)
	}
	// 2 GiB a day for ten days, sampled every 6 hours: a manual calculation gives 2 GiB a day and, with 880 GiB free,
	// 440 days to full.
	var hist []Sample
	for h := 0; h < 240; h += 6 {
		hist = append(hist, Sample{Time: t0.Add(time.Duration(h) * time.Hour), Used: 100*gib + int64(h)*gib/12, Size: 1000 * gib})
	}
	now := Sample{Time: t0.Add(240 * time.Hour), Used: 120 * gib, Size: 1000 * gib}
	e = Calculate(hist, now, 880*gib, 1)
	if !e.HasRate || math.Abs(e.Rate-2*gib) > 1 || e.DaysLeft() != 440 || e.RoomForFiles != 880*gib {
		t.Errorf("steady growth: rate %.0f, %d days, %+v", e.Rate, e.DaysLeft(), e)
	}
	if got := e.Summary(); got != "12% used, 880.0 GiB free; full in about 14 months at 2.0 GiB a day" {
		t.Errorf("summary: %s", got)
	}
	// Only the last 30 days count.
	old := append([]Sample{{Time: t0.Add(-60 * 24 * time.Hour), Used: 900 * gib, Size: 1000 * gib}}, hist...)
	if e2 := Calculate(old, now, 880*gib, 1); math.Abs(e2.Rate-e.Rate) > 1 {
		t.Errorf("old history counted: %.0f", e2.Rate)
	}
	// Too short a span, even with many samples.
	short := hist[:8]
	if e := Calculate(short[:7], short[7], 880*gib, 1); e.HasRate {
		t.Errorf("under %s: %+v", MinSpan, e)
	}
	// Flat or shrinking: a rate, no date.
	var flat []Sample
	for d := 0; d < 10; d++ {
		flat = append(flat, Sample{Time: t0.Add(time.Duration(d) * 24 * time.Hour), Used: 500*gib - int64(d)*gib, Size: 1000 * gib})
	}
	e = Calculate(flat, Sample{Time: t0.Add(10 * 24 * time.Hour), Used: 490 * gib, Size: 1000 * gib}, 510*gib, 1)
	if !e.HasRate || e.Rate >= 0 || !e.Full.IsZero() || e.Summary() != "49% used, 510.0 GiB free; not growing" {
		t.Errorf("shrinking: %+v %s", e, e.Summary())
	}
	// Slow growth: past the horizon, no date.
	var slow []Sample
	for d := 0; d < 10; d++ {
		slow = append(slow, Sample{Time: t0.Add(time.Duration(d) * 24 * time.Hour), Used: 10*gib + int64(d)*(2<<20), Size: 1000 * gib})
	}
	e = Calculate(slow, Sample{Time: t0.Add(10 * 24 * time.Hour), Used: 10*gib + 20<<20, Size: 1000 * gib}, 990*gib, 1)
	if !e.HasRate || !e.Full.IsZero() {
		t.Errorf("slow: %+v", e)
	}
}

func TestDays(t *testing.T) {
	for d, want := range map[int]string{0: "0 days", 1: "1 day", 20: "20 days", 21: "3 weeks", 100: "3 months", 800: "2 years"} {
		if got := Days(d); got != want {
			t.Errorf("%d: %s", d, got)
		}
	}
}

func TestHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	h := &History{Path: path}
	if ok, err := h.Record(Sample{Time: t0, Used: 1}); !ok || err != nil {
		t.Fatalf("first: %v %v", ok, err)
	}
	if ok, _ := h.Record(Sample{Time: t0.Add(time.Hour), Used: 2}); ok {
		t.Error("recorded within the interval")
	}
	h.Record(Sample{Time: t0.Add(Interval), Used: 3})
	// Past Keep, the oldest goes.
	h.Record(Sample{Time: t0.Add(Keep + time.Hour), Used: 4})
	again := &History{Path: path}
	got, err := again.Samples()
	if err != nil || len(got) != 2 || got[0].Used != 3 || got[1].Used != 4 {
		t.Errorf("reloaded: %+v %v", got, err)
	}
	// A clock set back doesn't leave samples from the future.
	again.Record(Sample{Time: t0, Used: 5})
	if got, _ := again.Samples(); len(got) != 1 || got[0].Used != 5 {
		t.Errorf("clock set back: %+v", got)
	}
}

func TestReconciler(t *testing.T) {
	st := &storage.Status{}
	now := t0
	r := &Reconciler{
		Storage:      func(context.Context) (*storage.Status, error) { return st, nil },
		History:      &History{Path: filepath.Join(t.TempDir(), "usage.json")},
		LocalBackups: func() bool { return true },
		Now:          func() time.Time { return now },
	}
	if out, err := r.Reconcile(context.Background()); err != nil || r.Latest() != nil || out.Message != "no data volume mounted" {
		t.Fatalf("no volume: %+v %v", out, err)
	}
	st = &storage.Status{Mounted: true, Size: 100 * gib, Free: 60 * gib}
	for d := 0; d < 5; d++ {
		now = t0.Add(time.Duration(d) * 24 * time.Hour)
		st.Free = 60*gib - int64(d)*gib
		if _, err := r.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	e := r.Latest()
	if e == nil || !e.HasRate || math.Abs(e.Rate-gib) > 1 || e.DaysLeft() != 56 || e.Factor != LocalBackupFactor {
		t.Errorf("estimate: %+v", e)
	}
}
