package temporalfilter

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

// TestGhostFloorRace: TestGhostReadAcrossFloor's interleaving, waited for
// instead of made to happen, with no hook. One full bucket's lightest history
// is pushed out to a floor by a heavier newcomer while another goroutine reads
// it, over and over: no read may find it in neither place. Both reads: the
// loop's, and the scan's (GhScan), which loads the floors' word in assembly.
func TestGhostFloorRace(t *testing.T) {
	for _, scan := range []bool{false, true} {
		name := map[bool]string{false: "loop", true: "scan"}[scan]
		t.Run(name, func(t *testing.T) {
			if scan && !cpu.HasGhScan {
				t.Skip("no vector scan on this architecture")
			}
			ghostFloorRace(t, scan)
		})
	}
}

func ghostFloorRace(t *testing.T, scan bool) {
	budget := time.Second
	if testing.Short() {
		budget = 250 * time.Millisecond
	}
	const horizon, now, n = 60_000, 1_000, 5
	rounds, reads, low := 0, 0, 0
	for start := time.Now(); time.Since(start) < budget; {
		rounds++
		g := newGhost(ghWords*8, horizon, 1, ghSubMax)
		g.scan = scan
		id := uint64(rounds) << 32
		fps := map[uint64]bool{}
		next := func() uint64 { // a history with a fingerprint of its own
			for {
				id++
				if _, _, fp := g.slot(id); !fps[fp] {
					fps[fp] = true
					return id
				}
			}
		}
		for range ghEntries - 2 {
			g.add(next(), 20, now, false, now)
		}
		key, heavy := next(), next()
		g.add(key, n, now, false, now) // the last free place, in the bucket's last word
		var done atomic.Bool
		go func() {
			g.add(heavy, 25, now, false, now)
			done.Store(true)
		}()
		for !done.Load() {
			r, _ := g.estimate(key, horizon, now)
			if reads++; r.Upper < n {
				low++
			}
		}
		if r, _ := g.estimate(key, horizon, now); r.Count != 0 || r.Upper != n {
			t.Fatalf("round %d: the history reads %+v after the add, want a floor of %d alone", rounds, r, n)
		}
	}
	t.Logf("%d rounds, %d reads until the add returned", rounds, reads)
	if low > 0 {
		t.Fatalf("%d reads found the history in neither its entry nor the floor", low)
	}
}
