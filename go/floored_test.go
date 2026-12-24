package temporalfilter

import (
	"slices"
	"sync"
	"testing"
)

// flooredHistories returns n histories, each with choices distinct candidate
// buckets and a fingerprint of its own, so none merges into another's entry.
func flooredHistories(choices, n int) []uint64 {
	g := newGhost(uint64(choices)*ghWords*8, 60_000, choices, ghSubMax, 0)
	fps := map[uint64]bool{}
	ids := make([]uint64, 0, n)
	for id := uint64(1); len(ids) < n; id++ {
		if _, _, nb, fp := g.slot(id); nb == choices && !fps[fp] {
			fps[fp] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// TestGhostFlooredOnce verifies MorphGhost's floored accounting: floored stays
// 0 while all entries fit in exact mode, counts each morphed bucket's disp=0
// entries (plus the triggering entry) exactly once when a bucket morphs to
// Bloom, and does not increment further on subsequent Bloom adds.
func TestGhostFlooredOnce(t *testing.T) {
	const horizon, now = 60_000, 1_000
	for _, choices := range []int{1, 2} {
		places := choices * ghMaxEntries
		ids := flooredHistories(choices, places+2)
		heavy, light := ids[places], ids[places+1]
		g := newGhost(uint64(choices)*ghWords*8, horizon, choices, ghSubMax, 0)
		for i, id := range ids[:places] {
			n := uint64(20)
			if i == 0 {
				n = 5
			}
			g.add(id, n, now, false, now)
		}
		if g.floored.Load() != 0 {
			t.Fatalf("choices %d: floored=%d before overflow, want 0", choices, g.floored.Load())
		}
		g.add(heavy, 25, now, false, now)
		afterMorph := g.floored.Load()
		if choices == 1 && afterMorph != uint64(ghMaxEntries+1) {
			t.Fatalf("choices 1: floored=%d after morph, want %d", afterMorph, ghMaxEntries+1)
		}
		if choices == 2 && (afterMorph == 0 || afterMorph > uint64(places+choices)) {
			t.Fatalf("choices 2: floored=%d after morph, want in [1, %d]", afterMorph, places+choices)
		}
		if r, ok := g.estimate(ids[0], horizon, now); !ok || r.Upper < 5 {
			t.Fatalf("choices %d: key 0 reads %+v after morph, want Upper >= 5", choices, r)
		}
		// Another add into an already-Bloom bucket does not bump floored.
		if g.exactBuckets.Load() == 0 {
			g.add(light, 1, now, false, now)
			if got := g.floored.Load(); got != afterMorph {
				t.Fatalf("choices %d: floored changed from %d to %d on steady Bloom add", choices, afterMorph, got)
			}
		}
	}
}

// TestGhostFlooredRace verifies concurrent adds through full buckets morph
// cleanly with every bucket ending in Bloom mode and floored bounded to the
// exact entries morphed (never double-counted by racing retries).
func TestGhostFlooredRace(t *testing.T) {
	const horizon, now, workers, per = 60_000, 1_000, 8, 100
	rounds := 200
	if testing.Short() {
		rounds = 50
	}
	for _, choices := range []int{1, 2} {
		places := choices * ghMaxEntries
		ids := flooredHistories(choices, places+workers*per)
		for round := range rounds {
			g := newGhost(uint64(choices)*ghWords*8, horizon, choices, ghSubMax, 0)
			for _, id := range ids[:places] {
				g.add(id, 1, now, false, now)
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			for mine := range slices.Chunk(ids[places:], per) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					for i, id := range mine {
						g.add(id, uint64(2+i*28/per), now, false, now)
					}
				}()
			}
			close(start)
			wg.Wait()
			if ex := g.exactBuckets.Load(); ex != 0 {
				t.Fatalf("choices %d round %d: exactBuckets=%d after heavy race, want 0", choices, round, ex)
			}
			fl := g.floored.Load()
			if choices == 1 && fl != uint64(ghMaxEntries+1) {
				t.Fatalf("choices 1 round %d: floored=%d, want %d", round, fl, ghMaxEntries+1)
			}
			if choices == 2 && (fl == 0 || fl > uint64(places+choices)) {
				t.Fatalf("choices 2 round %d: floored=%d, want in [1, %d]", round, fl, places+choices)
			}
		}
	}
}
