package temporalfilter

// lab/sw-2026-11, arm W5b: the wrapped last touch's checks.

import (
	"fmt"
	"math/rand/v2"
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

// TestWrapTranslateDiverge (TF_EXP=1, diagnostic): the digest's cell (mode
// "", seed 1, 6,000 repeat keys) at tick offsets 0 and TF_TICK_OFFSET in
// lockstep; reports the first operation whose answer differs.
func TestWrapTranslateDiverge(t *testing.T) {
	if os.Getenv("TF_EXP") != "1" {
		t.Skip("TF_EXP=1")
	}
	K := digestTickOffset()
	base, _ := strconv.ParseUint(os.Getenv("TF_TICK_BASE"), 10, 64) // fa's offset (0: none)
	K -= base
	key := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	mk := func(off uint64) (*Filter, *uint64) {
		now := 1 + off
		f, err := New(Config{Capacity: 2048, Horizon: time.Minute, Resolution: time.Millisecond, Key: &key, Clock: func() uint64 { return now }})
		if err != nil {
			t.Fatal(err)
		}
		return f, &now
	}
	fa, na := mk(base)
	fb, nb := mk(base + K)
	r := rand.New(rand.NewPCG(1, 99))
	repeat := make([]uint64, 6000)
	for i := range repeat {
		repeat[i] = fa.HashUint64(uint64(i) + 1<<40)
	}
	var oneoff uint64
	wins := []uint64{1, 500, 1_000, 5_000, 15_000, 30_000, 60_000}
	for op := 0; op < 400_000; op++ {
		phase := (op / 25_000) % 5
		if r.IntN(1000) < 3+phase*4 {
			*na++
			*nb++
		}
		w := wins[r.IntN(len(wins))]
		var h uint64
		if r.IntN(100) < 30 {
			h = repeat[r.IntN(len(repeat))]
		} else if r.IntN(100) < 10 && oneoff > 0 {
			h = fa.HashUint64(oneoff - uint64(r.IntN(int(min(oneoff, 5000)))))
		} else {
			oneoff++
			h = fa.HashUint64(oneoff)
		}
		pa0, pa1, psa := fa.read(h, *na, -1)
		pb0, pb1, psb := fb.read(h, *nb, -1)
		k := r.IntN(100)
		var a, b Result
		var sa, sb string
		switch {
		case k < 40:
			a.Seen, b.Seen = fa.CheckAndTouchAt(h, w, *na), fb.CheckAndTouchAt(h, w, *nb)
		case k < 70:
			a, b = fa.TouchAt(h, w, *na), fb.TouchAt(h, w, *nb)
		case k < 85:
			a, b = fa.CountAt(h, w, *na), fb.CountAt(h, w, *nb)
		case k < 90:
			a.Seen, b.Seen = fa.ContainsAt(h, w, *na), fb.ContainsAt(h, w, *nb)
		case k < 95:
			batch := make([]uint64, 40)
			for i := range batch {
				batch[i] = repeat[r.IntN(len(repeat))]
				if r.IntN(3) == 0 {
					oneoff++
					batch[i] = fa.HashUint64(oneoff)
				}
			}
			oa, ob := make([]bool, 40), make([]bool, 40)
			fa.CheckAndTouchBatch(batch, w, *na, oa)
			fb.CheckAndTouchBatch(batch, w, *nb, ob)
			sa, sb = fmt.Sprint(oa), fmt.Sprint(ob)
		default:
			batch := make([]uint64, 40)
			for i := range batch {
				batch[i] = repeat[r.IntN(len(repeat))]
			}
			oa, ob := make([]bool, 40), make([]bool, 40)
			ca, cb := make([]int, 40), make([]int, 40)
			fa.TouchAndCountBatch(batch, w, *na, oa, ca)
			fb.TouchAndCountBatch(batch, w, *nb, ob, cb)
			sa, sb = fmt.Sprint(oa, ca), fmt.Sprint(ob, cb)
		}
		for i := 0; i < len(fa.words); i += 2 {
			a0, a1, b0, b1 := fa.words[i], fa.words[i+1], fb.words[i], fb.words[i+1]
			if (a0 == 0) != (b0 == 0) || a1 != b1 || a0 != 0 && (a0&^tsMask != b0&^tsMask || lastOf(a0, *na) != lastOf(b0, *nb)-K) {
				t.Fatalf("op %d (k %d, now %d): slot %d differs: K=0 %#x %#x (last %d), K %#x %#x (last %d); evictions %d/%d", op, k, *na, i/2, a0, a1, lastOf(a0, *na), b0, b1, lastOf(b0, *nb)-K, fa.Evictions(), fb.Evictions())
			}
		}
		if r.IntN(500) == 0 {
			da, db := fa.decayStep(*na, 4), fb.decayStep(*nb, 4)
			if da != db {
				t.Fatalf("op %d: decay %d vs %d (cursor %d / %d, lines %d)", op, da, db, fa.cursor.Load(), fb.cursor.Load(), fa.lines)
			}
		}
		if sa != sb {
			t.Fatalf("op %d (k %d): batch %s vs %s", op, k, sa, sb)
		}
		if a != b || fa.Evictions() != fb.Evictions() || fa.Relocations() != fb.Relocations() {
			t.Logf("before: K=0 src %d w0 %#x (last %d) w1 %#x; K src %d w0 %#x (last %d) w1 %#x", psa, pa0, lastOf(pa0, *na), pa1, psb, pb0, lastOf(pb0, *nb)-K, pb1)
			t.Fatalf("op %d (k %d, now %d / %d, window %d): %+v vs %+v; evictions %d/%d relocations %d/%d restored %d/%d lost %d/%d folded %d/%d cursor %d/%d doneAt %d/%d",
				op, k, *na, *nb, w, a, b, fa.Evictions(), fb.Evictions(), fa.Relocations(), fb.Relocations(), fa.Restored(), fb.Restored(),
				fa.Lost(), fb.Lost(), fa.Folded(), fb.Folded(), fa.cursor.Load(), fb.cursor.Load(), fa.doneAt.Load(), fb.doneAt.Load())
		}
	}
	t.Logf("no divergence in 400,000 operations at K = %d", K)
}
