package temporalfilter

import (
	"math/rand/v2"
	"testing"
	"time"
	"unsafe"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

// TestScanMatchesLoop: the scan's read and the loop's give the same answer
// for the same words, epoch, until, hasFloor, window and clock. Entries carry
// fingerprints near the key's (half the fills never the key's own, so the
// scan settles those reads from the floors), floors are live, dead or none,
// and clocks run from two horizons behind the newest slice to a horizon
// ahead of it.
func TestScanMatchesLoop(t *testing.T) {
	if !cpu.HasGhScan {
		t.Skip("no vector scan on this architecture")
	}
	const horizon = 60_000
	scan, loop := newGhost(4*ghWords*8, horizon, 2, 3), newGhost(4*ghWords*8, horizon, 2, 3)
	scan.scan = true
	rng := rand.New(rand.NewPCG(3, 4))
	n := 1_000_000
	if testing.Short() {
		n = 100_000
	}
	settled, floors := 0, 0
	for range n {
		id := rng.Uint64()
		bases, _, fp := scan.slot(id)
		exact := rng.IntN(2) == 0 // whether an entry may hold the key's own fingerprint
		for j := range scan.words {
			var x uint64
			for l := range ghPerWord {
				if rng.IntN(3) == 0 {
					continue // an empty entry
				}
				f := (fp + rng.Uint64N(7) - 3) & (1<<ghFPBits - 1)
				if f == fp && !exact {
					f ^= 1
				}
				x |= ghEntry(f, rng.Uint64N(ghCntMax+1), rng.Uint64()) << (l * ghEntryBits)
			}
			if j%ghWords == 0 && rng.IntN(2) == 0 {
				x &^= ghEntryMask // no floors in this bucket
			}
			scan.words[j] = x
		}
		ep := 10 + rng.Uint64N(100)
		newest := (ep - 1) * scan.sliceLen
		now := newest - 2*horizon + rng.Uint64N(3*horizon+scan.sliceLen)
		until := now + rng.Uint64N(horizon)
		if rng.IntN(8) == 0 {
			until = now - 1 - rng.Uint64N(horizon)
		}
		hasFloor := rng.IntN(4) > 0
		floored := uint64(0) // floors counted (the scan reads the count, the loop the flag raiseFloor sets before it)
		if hasFloor {
			floored = 1 + rng.Uint64N(5)
		}
		window := 1 + rng.Uint64N(horizon)
		copy(loop.words, scan.words)
		for _, g := range []*ghost{scan, loop} {
			g.epoch.Store(ep)
			g.until.Store(until)
			g.floored.Store(floored)
			g.hasFloor.Store(hasFloor)
		}
		rs, oks := scan.estimate(id, window, now)
		rl, okl := loop.estimate(id, window, now)
		if rs != rl || oks != okl {
			t.Fatalf("id %#x, window %d, now %d, epoch %d, until %d, hasFloor %v: scan %+v %v, loop %+v %v",
				id, window, now, ep, until, hasFloor, rs, oks, rl, okl)
		}
		if hit, _, _ := cpu.GhScan(&scan.words[bases[0]], &scan.words[bases[1]], fp*ghLanes); !hit {
			settled++
			if okl {
				floors++
			}
		}
	}
	t.Logf("%d reads: %d settled by the scan, %d of them by a live floor", n, settled, floors)
	if settled < n/4 || floors < n/50 {
		t.Fatalf("the scan settled %d reads, %d by a floor: the fills missed its path", settled, floors)
	}
}

// TestGhostWordsAligned: the overflow table's words start on a 64-byte line
// at every size, so GhScan's 16-byte loads are aligned.
func TestGhostWordsAligned(t *testing.T) {
	for _, bytes := range []uint64{64, 1 << 20, 8 << 20} {
		g := newGhost(bytes, 60_000, 2, 3)
		if p := uintptr(unsafe.Pointer(&g.words[0])); p%64 != 0 {
			t.Fatalf("a %d-byte overflow table's words start at %#x, not on a 64-byte line", bytes, p)
		}
	}
}

// TestGhostTableScan: a filter's overflow table reads with the scan where it
// can (amd64, not a race build) and never under ConstantTime, whose loads
// must not depend on the key (TF_CT=1 makes every filter one).
func TestGhostTableScan(t *testing.T) {
	for _, ct := range []time.Duration{0, 200 * time.Nanosecond} {
		f, err := New(Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond, ConstantTime: ct})
		if err != nil {
			t.Fatal(err)
		}
		want := cpu.HasGhScan && !raceBuild && ct == 0 && !forceCT
		if got := f.ghostTable().scan; got != want {
			t.Errorf("ConstantTime %v: scan %v, want %v", ct, got, want)
		}
		f.Close()
	}
}

// TestGhostScanAcrossEpoch: the epoch moves two slices on, and a live floor is
// raised to the new slice, between the scan's loads of the epoch and of the
// words. Decoded against the first epoch the new floor reads four slices
// old, dead; the read must look again, since the floor counts 5 throughout.
func TestGhostScanAcrossEpoch(t *testing.T) {
	if !cpu.HasGhScan {
		t.Skip("no vector scan on this architecture")
	}
	const horizon = 10_000 // slices of 5,000 ticks
	const now = 20_100     // slice 4
	for _, choices := range []int{1, 2} {
		g := newGhost(4*64, horizon, choices, 3)
		g.scan = true
		bases, _, fp := g.slot(1)
		g.add(2, 1, 10_500, false, 10_500) // slice 2
		g.raiseFloor(bases[0], fp, 5, 2, 10_500, false)
		if r, ok := g.estimate(1, horizon, now); !ok || r.Upper != 5 {
			t.Fatalf("choices %d: the floor reads %+v before the epoch moves, want Upper 5", choices, r)
		}
		ran := false
		testHookGhostScanning = func() {
			testHookGhostScanning = nil
			ran = true
			g.add(3, 1, now-50, false, now-50)
			g.raiseFloor(bases[0], fp, 5, 4, now-50, false)
		}
		r, ok := g.estimate(1, horizon, now)
		testHookGhostScanning = nil
		if !ran || !ok || r.Upper != 5 {
			t.Errorf("choices %d: the floor reads %+v across the epoch's move (hook ran: %v), want Upper 5", choices, r, ran)
		}
	}
}
