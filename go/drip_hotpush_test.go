//go:build tfdrip

package temporalfilter

import (
	"sync/atomic"
	"testing"
)

// A hot key's touch pushes its event into the drip log (word0) before its
// entry counts it. If the entry is gone, bump goes on to a register: these
// tests stop a touch between its push and its count.

// hotPushKey is a filter whose key K was promoted at rgL0 and whose entry is
// given up as a reclaim gives it up: K's slot still points to it.
func hotPushKey(t *testing.T) (f *Filter, k uint64, i int) {
	t.Helper()
	f = newMinuteFilter(t, 1000)
	k = keyAt(f, rgLine, twoLineFPs(f, rgLine, 0x6600, 1)[0], 0x321)
	for range satPerUnit + 1 {
		f.TouchAt(k, 0, rgL0)
	}
	s := slotsOf(f, k)
	if len(s) != 1 || !isHot(f.words[s[0]+1]) {
		t.Fatalf("K in %v, not promoted", s)
	}
	if _, ok := f.hotClose(hotIdx(f.words[s[0]+1]), f.stashID(k, fingerprint(k), tag(k))); !ok {
		t.Fatal("K's entry isn't K's")
	}
	return f, k, s[0]
}

// TestHotPushOnce: D's touch of K, 3 quanta after its last (ones in the log,
// which one push more would shift), has pushed; a second touch of K at D's tick finds the entry gone and puts a register in the
// slot; D then counts in the register, and must not push again. The words
// equal those of two touches one after the other.
func TestHotPushOnce(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		ref, k, i := hotPushKey(t)
		ref.TouchAt(k, 0, rgD)
		ref.TouchAt(k, 0, rgD)
		f, _, _ := hotPushKey(t)
		calls := 0
		testHookHotAdding = func(int) {
			if calls++; calls == 1 {
				f.TouchAt(k, 0, rgD)
			}
		}
		defer func() { testHookHotAdding = nil }()
		f.TouchAt(k, 0, rgD)
		if calls != 2 {
			t.Fatalf("%d touches found the hot pointer, want 2", calls)
		}
		if f.words[i] != ref.words[i] || f.words[i+1] != ref.words[i+1] {
			t.Errorf("raced words %#x %#x (log %#x), one after the other %#x %#x (log %#x)",
				f.words[i], f.words[i+1], dripOf(f.words[i]), ref.words[i], ref.words[i+1], dripOf(ref.words[i]))
		}
	})
}

// TestHotPushThenLaterUnit: D's touch of K has pushed and found the entry gone;
// a touch of K in the next unit moves the last touch (its stamp, set here by
// hand), and D's register goes in at that unit. The log, which holds D's event
// at its own tick, must be cut to the bare marker (tfregrow) or say nothing.
func TestHotPushThenLaterUnit(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		f, k, i := hotPushKey(t)
		fired := false
		testHookUnpointing = func(int) {
			if !fired {
				fired = true
				w0 := atomic.LoadUint64(&f.words[i])
				if w0&tsMask != rgD || dripOf(w0)&dripV == 0 {
					t.Fatalf("D's push isn't in: last touch %d, log %#x", w0&tsMask, dripOf(w0))
				}
				atomic.StoreUint64(&f.words[i], f.next0(w0, rgA))
			}
		}
		defer func() { testHookUnpointing = nil }()
		f.TouchAt(k, 0, rgD)
		want := uint64(0)
		if regrowOn {
			want = 1
		}
		if w0, w1 := f.words[i], f.words[i+1]; !fired || isHot(w1) || w1&regMask != 1 || w0&tsMask != rgA || dripOf(w0) != want {
			t.Errorf("fired %v: word1 %#x, last touch %d (want %d), log %#x (want %#x)", fired, w1, w0&tsMask, rgA, dripOf(w0), want)
		}
	})
}

// TestHotStampThenLaterUnit: D's touch of the hot key K has stamped a new unit,
// its push with it; a touch of K one unit further on comes before D's count,
// which the entry takes. D's event is then in the log at an earlier unit than
// the last touch D counts beside: tfdrip clears the log (W4b); tfregrow keeps
// it, as the sequential order's entry counts the event at its own unit.
func TestHotStampThenLaterUnit(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		f := newMinuteFilter(t, 1000)
		k := keyAt(f, rgLine, twoLineFPs(f, rgLine, 0x6600, 1)[0], 0x321)
		for range satPerUnit + 1 {
			f.TouchAt(k, 0, rgL0)
		}
		i := slotsOf(f, k)[0]
		d, a := rgL0+f.unit, rgL0+2*f.unit
		calls, pushed := 0, uint64(0)
		testHookStamped = func() {
			if calls++; calls == 1 {
				pushed = f.words[i]
				f.TouchAt(k, 0, a)
			}
		}
		defer func() { testHookStamped = nil }()
		f.TouchAt(k, 0, d)
		if calls < 2 || pushed&tsMask != d || !isHot(f.words[i+1]) || f.words[i]&tsMask != a {
			t.Fatalf("path not taken: %d stamps, D's at %d (want %d), hot %v, last touch %d (want %d)", calls, pushed&tsMask, d, isHot(f.words[i+1]), f.words[i]&tsMask, a)
		}
		want := uint64(0)
		if regrowOn {
			want = dripOf(f.next0(pushed, a))
		}
		if got := dripOf(f.words[i]); got != want {
			t.Errorf("log %#x, want %#x", got, want)
		}
	})
}
