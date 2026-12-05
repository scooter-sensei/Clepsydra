package temporalfilter

import (
	"bytes"
	"math/rand/v2"
	"testing"
	"time"
)

// TestGhostViewMatchesDecode: a call's view of the four 2-bit slice codes
// decodes every entry as real and live do, against the same epoch, window and
// clock.
func TestGhostViewMatchesDecode(t *testing.T) {
	g := newGhost(1<<16, 60_000, 2, 3)
	rng := rand.New(rand.NewPCG(1, 2))
	for range 1_000_000 {
		ep := 1 + rng.Uint64N(1<<20)
		now := rng.Uint64N(1 << 40)
		window := rng.Uint64N(2 * g.horizon)
		v := g.view(ep, window, now)
		e := rng.Uint64N(1 << ghEntryBits)
		if r := g.real(e, ep); v.real[e&3] != r {
			t.Fatalf("entry %#x epoch %d: view's slice %d, real %d", e, ep, v.real[e&3], r)
		}
		if l := g.live(g.real(e, ep), window, now); v.live[e&3] != l {
			t.Fatalf("entry %#x epoch %d window %d now %d: view's live %v, live %v", e, ep, window, now, v.live[e&3], l)
		}
	}
}

// TestFloorShiftMatchesMod: floorShift without a division picks the floor the
// fingerprint's remainder picked, for every fingerprint and floor count.
func TestFloorShiftMatchesMod(t *testing.T) {
	for sub := 1; sub <= ghSubMax; sub++ {
		g := newGhost(1<<12, 60_000, 2, sub)
		for fp := uint64(0); fp < 1<<ghFPBits; fp++ {
			if got, want := g.floorShift(fp), uint(fp%uint64(sub))*ghSubBits; got != want {
				t.Fatalf("sub %d fp %d: shift %d, want %d", sub, fp, got, want)
			}
		}
	}
}

// TestGhostHasFloorMatchesFloored: the flag estimates read says whether any
// history left to a floor, as floored > 0 did: after every add into a small
// overflow table, and in a filter restored from a snapshot.
func TestGhostHasFloorMatchesFloored(t *testing.T) {
	g := newGhost(8*ghWords*8, 60_000, 2, 3) // eight buckets: floors within a few hundred adds
	rng := rand.New(rand.NewPCG(3, 4))
	now := uint64(1)
	for i := range 10_000 {
		now += rng.Uint64N(20)
		g.add(rng.Uint64(), 1+rng.Uint64N(8), now, false, now)
		if g.hasFloor.Load() != (g.floored.Load() > 0) {
			t.Fatalf("add %d: hasFloor %v, floored %d", i, g.hasFloor.Load(), g.floored.Load())
		}
	}
	if g.floored.Load() == 0 {
		t.Fatal("no floor rose: no test")
	}
	clock := uint64(1)
	if forceCT || forceBG {
		t.Skip("the restore half: snapshots of ConstantTime and Background filters are not supported")
	}
	cfg := Config{Capacity: 64, Horizon: time.Minute, Resolution: time.Millisecond, Overflow: 8,
		Clock: func() uint64 { return clock }}
	f, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := range uint64(20_000) { // four events a key: lighter histories are shed (SpillMin 4)
		for range 4 {
			clock++
			f.TouchAt(mix64(i+1), 0, clock)
		}
	}
	if f.Floored() == 0 {
		t.Fatal("the flood raised no floor: no test")
	}
	var buf bytes.Buffer
	if _, err := f.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadFrom(&buf); err != nil {
		t.Fatal(err)
	}
	if g := r.gh.Load(); g == nil || !g.hasFloor.Load() {
		t.Fatalf("restored with %d floored: hasFloor not set", r.Floored())
	}
}
