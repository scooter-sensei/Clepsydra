package temporalfilter

import (
	"slices"
	"sync"
	"testing"
)

// flooredHistories returns n histories, each with every bucket of a table of
// choices buckets to choose from and a fingerprint of its own, so that none
// merges into another's entry.
func flooredHistories(choices, n int) []uint64 {
	g := newGhost(uint64(choices)*ghWords*8, 60_000, choices, ghSubMax, 0)
	fps := map[uint64]bool{}
	ids := make([]uint64, 0, n)
	for id := uint64(1); len(ids) < n; id++ {
		if _, nb, fp := g.slot(id); nb == choices && !fps[fp] {
			fps[fp] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// TestGhostFlooredOnce: Floored counts a history that leaves for a floor
// once, whatever place it leaves and however many passes its add takes. The
// add loads the history's word, raises the bucket's floor, which is in the
// bucket's word 0, then swaps the word: a history in word 0 fails that swap
// (its word changed under it), and so does any history whose word another add
// changes meanwhile. The pass is then repeated, floor and all, and the
// history must not be counted again.
//
// The history takes each place of its one or two buckets in turn, without and
// with another add to its word while the floor is raised.
func TestGhostFlooredOnce(t *testing.T) {
	t.Cleanup(func() { testHookGhostFloor = nil })
	const horizon, now = 60_000, 1_000
	for _, choices := range []int{1, 2} {
		places := choices * (ghEntries - 1)
		ids := flooredHistories(choices, places+2)
		heavy, light := ids[places], ids[places+1]
		for _, another := range []bool{false, true} {
			var wrong []int
			for place := range places {
				g := newGhost(uint64(choices)*ghWords*8, horizon, choices, ghSubMax, 0)
				for i, id := range ids[:places] {
					n := uint64(20)
					if i == place {
						n = 5
					}
					g.add(id, n, now, false, now)
				}
				if another {
					word := func(id uint64) int { // the word that holds id's entry
						bases, nb, fp := g.slot(id)
						for _, base := range bases[:nb] {
							for k := 1; k < ghEntries; k++ {
								if w, sh := g.at(base, k); ghFP(*w>>sh&ghEntryMask) == fp {
									return base + k/ghPerWord
								}
							}
						}
						return -1
					}
					beside := slices.IndexFunc(ids[:places], func(id uint64) bool {
						return id != ids[place] && word(id) == word(ids[place])
					})
					testHookGhostFloor = func() {
						testHookGhostFloor = nil
						g.add(ids[beside], 1, now, false, now) // merges into its entry
					}
				}
				g.add(heavy, 25, now, false, now)
				if testHookGhostFloor != nil {
					t.Fatalf("choices %d, place %d: the hook didn't run: the add raised no floor", choices, place)
				}
				if g.floored.Load() != 1 {
					wrong = append(wrong, place)
				}
				// The add pushed out this history, the lightest, and no other.
				if r, _ := g.estimate(ids[place], horizon, now); r.Count != 0 || r.Upper != 5 {
					t.Fatalf("choices %d, place %d: the history reads %+v after the add, want a floor of 5 alone", choices, place, r)
				}
				// A newcomer lighter than every entry leaves itself.
				before := g.floored.Load()
				g.add(light, 1, now, false, now)
				if got := g.floored.Load() - before; got != 1 {
					t.Fatalf("choices %d, place %d: a newcomer that leaves counts %d times, want once", choices, place, got)
				}
			}
			if len(wrong) > 0 {
				t.Errorf("choices %d, another add to the word %v: a history isn't counted once from places %v of %d", choices, another, wrong, places)
			}
		}
	}
}

// TestGhostFlooredRace: the same for adds that race. Goroutines push
// histories through full buckets, so every add leaves one history out, its
// own or a lighter one: Floored must read the number of adds.
func TestGhostFlooredRace(t *testing.T) {
	const horizon, now, workers, per = 60_000, 1_000, 8, 100
	rounds := 400
	if testing.Short() {
		rounds = 100
	}
	for _, choices := range []int{1, 2} {
		places := choices * (ghEntries - 1)
		ids := flooredHistories(choices, places+workers*per)
		wrong, extra := 0, int64(0)
		for range rounds {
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
						g.add(id, uint64(2+i*28/per), now, false, now) // heavier and heavier, up to 29 events
					}
				}()
			}
			close(start)
			wg.Wait()
			if d := int64(g.floored.Load()) - workers*per; d != 0 {
				wrong++
				extra += d
			}
		}
		if wrong > 0 {
			t.Errorf("choices %d: %d of %d rounds counted other than the %d histories that left (%+d in all)", choices, wrong, rounds, workers*per, extra)
		}
	}
}
