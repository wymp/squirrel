package reconcile

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// file is a toy reconciler: desired and actual values converge in one step.
type file struct {
	name            string
	desired, actual *atomic.Int64
	fail            bool
}

func (f file) Name() string { return f.name }

func (f file) Reconcile(context.Context) (Outcome, error) {
	if f.fail {
		return Outcome{}, errors.New("boom")
	}
	if d := f.desired.Load(); f.actual.Load() != d {
		f.actual.Store(d)
		return Outcome{Changed: true, Message: "updated"}, nil
	}
	return Outcome{Message: "in sync"}, nil
}

type panics struct{}

func (panics) Name() string                               { return "panics" }
func (panics) Reconcile(context.Context) (Outcome, error) { panic("oops") }

func TestPassIsIdempotentAndIsolatesFailures(t *testing.T) {
	var desired, actual atomic.Int64
	desired.Store(7)
	r := NewRunner(0, panics{}, file{name: "bad", desired: &desired, actual: &actual, fail: true},
		file{name: "good", desired: &desired, actual: &actual})
	ctx := context.Background()

	r.Pass(ctx)
	res, passes := r.Results()
	if passes != 1 || !res["good"].Changed || actual.Load() != 7 {
		t.Fatalf("first pass: %+v", res)
	}
	if res["bad"].Err == "" || res["panics"].Err == "" {
		t.Fatalf("failures not recorded: %+v", res)
	}
	r.Pass(ctx)
	if res, _ := r.Results(); res["good"].Changed {
		t.Fatal("second pass changed something")
	}
}

func TestTriggerRunsAPass(t *testing.T) {
	var desired, actual atomic.Int64
	r := NewRunner(0, file{name: "f", desired: &desired, actual: &actual})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)
	waitFor(t, func() bool { _, p := r.Results(); return p >= 1 })
	desired.Store(3)
	r.Trigger()
	waitFor(t, func() bool { return actual.Load() == 3 })
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
