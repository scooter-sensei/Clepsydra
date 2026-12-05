package temporalfilter

import (
	"bytes"
	"testing"
	"time"
	"unsafe"
)

// TestCounterPlaces: the eviction path's counters sit on lines that path
// already writes (a key's move count, the toucher's claim stripe, the stash
// stripe a spill holds), each a cache line, and each getter sums its places.
func TestCounterPlaces(t *testing.T) {
	if s := unsafe.Sizeof(moveCount{}); s != 64 {
		t.Fatalf("moveCount is %d bytes, not a line", s)
	}
	if s := unsafe.Sizeof(stripeLock{}); s != 64 {
		t.Fatalf("stripeLock is %d bytes, not a line", s)
	}
	f, err := New(Config{Capacity: 1000, Horizon: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	f.moves[1].evictions.Add(2)
	f.moves[2].evictions.Add(3)
	f.moves[9].relocations.Add(6)
	f.claimMu[3].restored.Add(4)
	f.stashMu[5].folded.Add(1)
	f.moves[6].folded.Add(2)
	f.stashMu[7].lost.Add(1)
	f.moves[8].lost.Add(1)
	for _, c := range []struct {
		name      string
		got, want uint64
	}{
		{"Evictions", f.Evictions(), 5},
		{"Relocations", f.Relocations(), 6},
		{"Restored", f.Restored(), 4},
		{"Folded", f.Folded(), 3},
		{"Lost", f.Lost(), 2},
	} {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}
}

// TestCounterShardsRoundTrip: through a snapshot the five counters read as
// they did, with a stash (spills counted on its stripes) and without one
// (spills counted on the evicted key's move count), and with no overflow
// table (histories lost).
func TestCounterShardsRoundTrip(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("snapshots of ConstantTime and Background filters are not supported")
	}
	for _, c := range []struct {
		name            string
		stash, overflow int
	}{
		{"stash", 0, 0},
		{"no stash", -1, 0},
		{"no overflow", 0, -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			clock := uint64(1)
			cfg := Config{Capacity: 256, Horizon: time.Minute, Resolution: time.Millisecond,
				Clock: func() uint64 { return clock }, Stash: c.stash, Overflow: c.overflow}
			f, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			// Keys of four events each (lighter ones are shed: SpillMin 4),
			// then the same keys again: those still in the stash come back.
			for round := range uint64(3) {
				for pass := range 2 {
					for i := range uint64(3000) {
						k := mix64(round<<32 | i | 1<<40)
						for range 4 - 3*pass {
							clock++
							f.TouchAt(k, 0, clock)
						}
					}
				}
			}
			want := [5]uint64{f.Evictions(), f.Relocations(), f.Restored(), f.Folded(), f.Lost()}
			if want[0] == 0 || want[1] == 0 {
				t.Fatalf("the flood evicted %d and relocated %d: no test", want[0], want[1])
			}
			if c.overflow == 0 && want[3] == 0 || c.overflow < 0 && want[4] == 0 {
				t.Fatalf("the flood folded %d and lost %d: no test", want[3], want[4])
			}
			if c.stash == 0 && want[2] == 0 {
				t.Fatalf("the flood restored nothing: no test")
			}
			var buf bytes.Buffer
			if _, err := f.WriteTo(&buf); err != nil {
				t.Fatal(err)
			}
			g, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := g.ReadFrom(&buf); err != nil {
				t.Fatal(err)
			}
			got := [5]uint64{g.Evictions(), g.Relocations(), g.Restored(), g.Folded(), g.Lost()}
			if got != want {
				t.Fatalf("after the round trip %v, want %v (evictions, relocations, restored, folded, lost)", got, want)
			}
		})
	}
}

// TestStashGateEighth: a put raises the stash gate past the entry's horizon,
// to the next multiple of an eighth of a horizon (one CAS a slice of the
// clock instead of one a put), never more than that eighth beyond.
func TestStashGateEighth(t *testing.T) {
	f, err := New(Config{Capacity: 1000, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	q := f.horizon/8 + 1
	for i, ts := range []uint64{1, 12345, 1<<30 + 7} {
		f.stashUntil.Store(0)
		f.stashPut(uint64(i+1)<<40|0x123, 0x5a5a<<48|ts, 1<<tagShift|1, ts)
		u := f.stashUntil.Load()
		if u < ts+f.horizon || u > ts+f.horizon+q || u%q != 0 {
			t.Fatalf("entry at %d: gate %d, want a multiple of %d in [%d, %d]", ts, u, q, ts+f.horizon, ts+f.horizon+q)
		}
	}
}

// spillAt is spill as a caller that holds no stash lock calls it: the counts
// go to the keys

// spillAt is spill as a caller that holds no stash lock calls it: the counts
// go to the move count of the key's stripe.
func (f *Filter) spillAt(id, w0, w1, now uint64) {
	f.spill(id, w0, w1, now, &f.moveOf(id&(1<<tagBits-1)).spillCounts)
}
