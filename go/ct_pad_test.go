package temporalfilter

import (
	"testing"
	"time"
)

// TestCTTrackedPadFromOwnWork: a tracked Count pad (AutoPad's, or Count's own-work estimate under a fixed pad)
// is spun out from where its estimate's work is timed (s), not from the call's start (t0): from t0 it ends early
// by whatever ran between them, and a call whose work runs that close to the estimate ends on its own work, which
// tells a seen key from an unseen one. Touch's pad still runs from t0, whose budget covers placing waiting keys.
func TestCTTrackedPadFromOwnWork(t *testing.T) {
	const lead, est = 5 * time.Microsecond, 300 * time.Nanosecond
	h := uint64(1) << 8 // h>>8&3 != 0: not a sampled call, so the estimate stays where it is set
	for _, c := range []struct {
		name  string
		pad   time.Duration
		op    int
		fromS bool
	}{
		{"AutoPad Count", AutoPad, opCount, true},
		{"3us Count", 3 * time.Microsecond, opCount, true},
		{"AutoPad Touch", AutoPad, opTouch, false},
	} {
		f, err := New(Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond, ConstantTime: c.pad})
		if err != nil {
			t.Fatal(err)
		}
		f.padQ[c.op].q.Store(int64(est) * 1000)
		got := time.Duration(1<<63 - 1)
		for range 3 { // the fastest of 3 tries: a stall (a GC pause, a preemption) only lengthens one
			t0 := time.Now()
			s := t0.Add(lead) // the own work began lead after the call
			f.ctEnd(c.op, h, t0, s, est)
			got = min(got, time.Since(t0))
		}
		if c.fromS && got < lead+est {
			t.Errorf("%s: ended %v after the call's start, before its own work's start and the pad (%v)", c.name, got, lead+est)
		}
		if !c.fromS && got >= lead {
			t.Errorf("%s: ended %v after the call's start: the pad waited for the own work's start (%v)", c.name, got, lead)
		}
	}
}

// TestCTBeginOwnStart: with no key waiting in the stash, place has nothing to do, so a ConstantTime call's own
// work starts where the call does: ctBegin returns t0 as s, without a second clock read for the tracked pad to
// leave out.
func TestCTBeginOwnStart(t *testing.T) {
	f, err := New(Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond, ConstantTime: AutoPad})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.deferred.Load(); n != 0 {
		t.Fatalf("%d keys waiting in a new filter", n)
	}
	for _, op := range []int{opCount, opTouch} {
		if t0, s, _ := f.ctBegin(op, 1); !s.Equal(t0) {
			t.Errorf("op %d: own work starts %v after the call with nothing to place", op, s.Sub(t0))
		}
	}
}

// With a key waiting, the call's own work starts after the placing, not at the
// call: the pad is spun out from there.
func TestCTBeginOwnStartAfterPlacing(t *testing.T) {
	f, err := New(Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond, ConstantTime: AutoPad})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []int{opCount, opTouch} {
		// Placing nothing can end within one tick of a coarse clock (Windows),
		// so call until the clock is seen to move. Without the second clock
		// read s is t0 on every call.
		moved := false
		for n := 0; n < 1_000_000 && !moved; n++ {
			f.deferred.Store(1) // as if one waited; there is none to find
			t0, s, _ := f.ctBegin(op, 1)
			moved = s.After(t0)
		}
		if !moved {
			t.Errorf("op %d: own work starts at the call, before the placing", op)
		}
	}
}
