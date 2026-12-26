package storage

import (
	"context"
	"strings"
	"testing"
)

type fakeControl struct {
	st        Status
	stopped   int
	started   int
	continued int
	done      bool
}

func (f *fakeControl) Continue(context.Context) (bool, error) {
	f.continued++
	if f.done {
		f.st.Replacing = nil
	}
	return f.done, nil
}

func (f *fakeControl) Status(context.Context) (*Status, error) { s := f.st; return &s, nil }
func (f *fakeControl) Stop(context.Context) error              { f.stopped++; f.st.Mounted = false; return nil }
func (f *fakeControl) Start(context.Context) error             { f.started++; f.st.Mounted = true; return nil }

func TestReconciler(t *testing.T) {
	ctx := context.Background()
	f := &fakeControl{}
	r := &Reconciler{Pool: f}
	if o, err := r.Reconcile(ctx); err != nil || o.Changed {
		t.Errorf("no pool: %+v %v", o, err)
	}
	f.st = Status{Prepared: true, Mounted: true, Drives: []MemberStatus{{Member: Member{Model: "A"}, Present: true}, {Member: Member{Model: "B"}}}}
	o, err := r.Reconcile(ctx)
	if err != nil || !o.Changed || f.stopped != 1 || !strings.Contains(o.Message, "B") {
		t.Fatalf("a drive pulled from a linear pool: %+v %v (stopped %d)", o, err, f.stopped)
	}
	if o, _ := r.Reconcile(ctx); o.Changed || f.stopped != 1 || f.started != 0 {
		t.Errorf("still missing: %+v", o)
	}
	f.st.Drives[1].Present = true
	if o, _ := r.Reconcile(ctx); !o.Changed || f.started != 1 {
		t.Errorf("back: %+v", o)
	}
	if o, _ := r.Reconcile(ctx); o.Changed || o.Message != "the volume is up on 2 drives" || f.continued != 0 {
		t.Errorf("steady: %+v", o)
	}
	// A replacement under way is moved along each pass until it's done.
	f.st.Replacing = &Replacement{Old: "a", New: "c"}
	if o, _ := r.Reconcile(ctx); o.Changed || f.continued != 1 {
		t.Errorf("replacing: %+v", o)
	}
	f.done = true
	if o, _ := r.Reconcile(ctx); !o.Changed || f.continued != 2 || f.st.Replacing != nil {
		t.Errorf("replaced: %+v", o)
	}
	// A mirror carries on with a drive missing.
	f.st.Mode, f.st.Drives[1].Present = ModeMirror, false
	if o, _ := r.Reconcile(ctx); o.Changed || f.stopped != 1 {
		t.Errorf("mirror: %+v", o)
	}
}
