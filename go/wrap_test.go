package temporalfilter

// lab/sw-2026-11, arm W5b: the wrapped last touch's checks.

import (
	"os"
	"strconv"
	"testing"
	"time"
)

// digestTickOffset is TF_TICK_OFFSET (0 without it): TestAnswerDigest adds
// it to every tick, so a run translated by a multiple of two horizons (48
// units: every alignment the filter keeps) must print the same digest.
func digestTickOffset() uint64 {
	k, _ := strconv.ParseUint(os.Getenv("TF_TICK_OFFSET"), 10, 64)
	return k
}

// TestWrapAlias: a key touched once must read unseen a whole wrap (2^34
// ticks) and half a window later, when its stored tick decodes as half a
// window old, with no call in between (an idle filter: the first call
// catches the sweep up) and with calls on other keys only (decay steps
// sweep it); and a history evicted to the stash likewise.
func TestWrapAlias(t *testing.T) {
	if !wrapOn {
		t.Skip("the wrapped last touch is tfdrip's (lab/sw W5b)")
	}
	const wrap = uint64(1) << tsBits
	for _, c := range []struct {
		name  string
		other bool
	}{{"idle", false}, {"other keys", true}} {
		t.Run(c.name, func(t *testing.T) {
			f, err := New(Config{Capacity: 1000, Horizon: time.Minute, Resolution: time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			k := mix64(7)
			t0 := uint64(1_000_000)
			for range 3 {
				f.TouchAt(k, 0, t0)
			}
			if r := f.CountAt(k, 1000, t0); !r.Seen || r.Count != 3 {
				t.Fatalf("at t0: %+v", r)
			}
			end := t0 + wrap + 500
			if c.other { // other keys every 10 s of ticks, up to just before end
				for now, i := t0+10_000, uint64(0); now < end-1000; now, i = now+10_000, i+1 {
					f.TouchAt(mix64(1<<40+i%50), 0, now)
				}
			}
			for _, w := range []uint64{1000, 60_000} {
				if r := f.CountAt(k, w, end); r.Seen || r.Count != 0 || r.Upper != 0 {
					t.Errorf("window %d at t0 + 2^%d + 500: %+v, want unseen", w, tsBits, r)
				}
				if f.ContainsAt(k, w, end) {
					t.Errorf("window %d: Contains", w)
				}
			}
			if r := f.TouchAt(k, 1000, end); r.Seen || r.Count != 1 || r.Restored {
				t.Errorf("a touch at the alias: %+v, want a fresh key", r)
			}
		})
	}
	t.Run("stash", func(t *testing.T) {
		f, err := New(Config{Capacity: 64, Horizon: time.Minute, Resolution: time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		t0 := uint64(1_000_000)
		var ks []uint64
		for i := range 400 { // overfill: evictions put histories in the stash
			k := mix64(uint64(i) + 1<<50)
			ks = append(ks, k)
			for range 1 + i%3 {
				f.TouchAt(k, 0, t0)
			}
		}
		if f.Evictions() == 0 {
			t.Fatal("no eviction")
		}
		end := t0 + wrap + 500
		for _, k := range ks {
			if r := f.CountAt(k, 60_000, end); r.Seen || r.Count != 0 {
				t.Fatalf("key %x at the alias: %+v, want unseen", k, r)
			}
		}
		for _, k := range ks[:50] {
			if r := f.TouchAt(k, 1000, end+1); r.Seen || r.Restored || r.Count != 1 {
				t.Fatalf("key %x touched at the alias: %+v, want a fresh key", k, r)
			}
		}
	})
}
