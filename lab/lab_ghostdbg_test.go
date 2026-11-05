package temporalfilter

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

// Lab only: TestGhostEpochRace's one-bucket rounds, each add read back at
// once through labEstimate, which reports what it decoded.
func TestLabGhostLoss(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	const horizon, n, workers, per = 10_000, 5, 8, 4000
	var dumped atomic.Int64
	for round := 0; round < 400; round += 2 {
		g := newGhost(4*64, horizon, 1, 1)
		var clock atomic.Uint64
		clock.Store(horizon)
		var wg sync.WaitGroup
		for w := range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range uint64(per) {
					now := clock.Add(200)
					id := uint64(round)<<48 | uint64(w)<<32 | i + 1
					g.add(id, n, now, false, now)
					up, why := g.labEstimate(id, horizon, now)
					if up < n && dumped.Add(1) <= 4 {
						t.Logf("round %d id %x now %d slice %d epoch now %d: upper %d: %s", round, id, now, now/g.sliceLen, g.epoch.Load(), up, why)
					}
				}
			}()
		}
		wg.Wait()
	}
	if dumped.Load() > 0 {
		t.Fatalf("%d losses", dumped.Load())
	}
}

// labEstimate is estimate's Upper for id with what it decoded. Lab only.
func (g *ghost) labEstimate(id, window, now uint64) (upper int, why string) {
	bases, nb, fp := g.slot(id)
	var line [2][ghWords]uint64
	until := g.until.Load()
	ep, empty := g.load(bases, nb, now, &line)
	if empty {
		return 0, fmt.Sprintf("empty (ep %d until %d) words %016x", ep, until, line[0])
	}
	w0 := line[0][0]
	if ghBloom(w0) {
		e := w0 & ghLane0
		live, member := g.live(g.real(e, ep), window, now), ghBloomHas(&line[0], fp)
		if live && member {
			upper = int(ghCnt(e))
		}
		return upper, fmt.Sprintf("bloom ep %d summary cnt %d raw-sl %d real %d live %v member %v words %016x", ep, ghCnt(e), e&3, g.real(e, ep), live, member, line[0])
	}
	for wi := range ghWords {
		for k := range ghPerWord {
			if wi == 0 && k == 0 {
				continue
			}
			e := line[0][wi] >> (uint(k) * ghEntryBits) & ghEntryMask
			if e != 0 && ghFP(e) == fp && g.live(g.real(e, ep), window, now) {
				upper += int(ghCnt(e))
			}
		}
	}
	return upper, fmt.Sprintf("entry bucket ep %d words %016x", ep, line[0])
}
