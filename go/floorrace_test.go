package temporalfilter

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestGhostFloorRace: TestGhostReadAcrossFloor's interleaving without hooks.
// One full bucket morphs into Bloom mode under a heavier newcomer while
// another goroutine reads a resident history over and over: no read may find
// it in neither exact nor Bloom mode.
func TestGhostFloorRace(t *testing.T) {
	budget := time.Second
	if testing.Short() {
		budget = 250 * time.Millisecond
	}
	const horizon, now, n = 60_000, 1_000, 5
	rounds, reads, low := 0, 0, 0
	for start := time.Now(); time.Since(start) < budget; {
		rounds++
		g := newGhost(ghWords*8, horizon, 1, ghSubMax, 0)
		id := uint64(rounds) << 32
		fps := map[uint64]bool{}
		next := func() uint64 { // a history with a fingerprint of its own
			for {
				id++
				if _, _, _, fp := g.slot(id); !fps[fp] {
					fps[fp] = true
					return id
				}
			}
		}
		for range ghMaxEntries - 1 {
			g.add(next(), 20, now, false, now)
		}
		key, heavy := next(), next()
		g.add(key, n, now, false, now) // the last free exact slot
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
		if r, _ := g.estimate(key, horizon, now); r.Upper != 25 || (r.Count != 0 && r.Count != 25) {
			t.Fatalf("round %d: the history reads %+v after morph, want Bloom maxCnt 25", rounds, r)
		}
	}
	t.Logf("%d rounds, %d reads until the add returned", rounds, reads)
	if low > 0 {
		t.Fatalf("%d reads found the history in neither exact nor Bloom mode", low)
	}
}
