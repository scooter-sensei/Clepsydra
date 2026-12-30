package temporalfilter

import (
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestStressSoak runs every operation from many goroutines against one
// filter for TF_STRESS (a duration, e.g. 30s; skipped when unset), cycling
// the load from half the capacity to 4x it, and checks the fail-closed
// contract on every Count: unless the answer is flagged Saturated, Upper
// is never below the key's true count in the window. One exception is
// documented (docs/paper/06-security.md): a key that left more than one history in
// an overflow bucket's floor can read up to all but the largest of them
// low, so a low answer whose bucket floor is live is counted, not failed. Each goroutine owns
// its keys, so it knows their true counts exactly; the clock is shared and
// moved by its own goroutine. Run it under -race too (go/test.sh stress).
// TF_STRESS_TAGS=n amplifies tag coincidences as the concurrent fuzzer's
// TF_CFUZZ_TAGS does (tagAmp; the soak uses fewer than 20,000 keys).
//
// It also checks the other direction (lab/sw W10; countcheck_test.go): a
// Count's Upper, the overflow table's part aside, counts no event of the
// key from further back than the window reaches; and at the end, at rest,
// every live key's drip log (with tfdrip) holds no more events from any
// quantum on than the key had. They run with TF_STRESS_TAGS too, since one swap
// of both words closed the count that lands in a same-tag newcomer (claims
// A29, A50); with that swap split in two again two minutes of the soak find
// nothing, and TestCountMovesWithLastTouch fails at once.
// The overflow table's part is the one the call added (W10b: recordParts).
func TestStressSoak(t *testing.T) {
	d, err := time.ParseDuration(os.Getenv("TF_STRESS"))
	if err != nil || d <= 0 {
		t.Skip("set TF_STRESS=<duration> to run")
	}
	recordParts(t)
	const capacity = 4096
	workers := max(4, 2*runtime.GOMAXPROCS(0))
	var clock atomic.Uint64
	clock.Store(1)
	// Hot entries for every heavy key (8 per worker) and most of the pool's
	// keys that pass a register's 31 events in a unit, so their answers are
	// checked rather than Saturated (refused promotions are the fuzzer's
	// few-hot-entries cases and the attack tests'). 10 per worker left 63%
	// of answers Saturated, nearly all refused promotions; 80 leaves 24%,
	// mostly histories in the overflow table while the pool is 4-8x the
	// table (30 s soaks).
	f, err := New(Config{Capacity: capacity, Horizon: 10 * time.Second, Resolution: time.Millisecond,
		Clock: clock.Load, SpillMin: 1, Hot: 80 * workers})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	horizon := uint64(10_000)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	t0 := time.Now()
	go func() { // 1 ms of filter time per 20 µs of wall time: the horizon turns over every 0.2 s
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			clock.Store(1 + uint64(time.Since(t0)/(20*time.Microsecond)))
			time.Sleep(20 * time.Microsecond)
		}
	}()
	var ops, queries, sat, low, floored atomic.Int64
	amp := newTagAmp("TF_STRESS_TAGS")
	var firstLow atomic.Value
	reach := f.countReach(0) // one writer per key, its clock never behind its last touch
	var highChecks, highGhost, highShared, highOver, highTaken, partOver atomic.Int64
	var firstHigh, firstPartOver atomic.Value
	keys := make([]map[uint64][]uint64, workers) // each worker's events, for the logs' check at rest
	for g := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(g), 1))
			// Owned keys: a few heavy ones that always come back, plus a
			// pool whose size cycles to push the table past capacity.
			cache := map[uint64]uint64{}
			heavy := make([]uint64, 8)
			for i := range heavy {
				heavy[i] = amp.h(rng.Uint64(), cache)
			}
			logs := map[uint64][]uint64{}
			defer func() { keys[g] = logs }()
			hs := make([]uint64, 16)
			res := make([]bool, 16)
			cnt := make([]int, 16)
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				phase := (time.Now().UnixMilli() / 500) % 4 // pool: 0.5x, 1x, 2x, 4x capacity in total
				pool := uint64(capacity/2<<phase) / uint64(workers)
				var h uint64
				if rng.IntN(32) == 0 {
					h = heavy[rng.IntN(len(heavy))]
				} else {
					h = amp.h(mix64(uint64(g)<<40|rng.Uint64N(pool)), cache)
				}
				now := clock.Load()
				switch op := rng.IntN(10); {
				case op < 6:
					f.TouchAt(h, 0, now)
					logs[h] = append(logs[h], now)
				case op < 9:
					w := 1 + rng.Uint64N(horizon)
					armPart(h)
					r := f.CountAt(h, w, now)
					if gh, mine := partOf(h); !mine { // W10b: the cell another key's call took over
						highTaken.Add(1)
					} else { // W10b: the overflow table's part, as the call added it
						highChecks.Add(1)
						if gh > 0 {
							highGhost.Add(1)
						}
						if gh > r.Upper && partOver.Add(1) == 1 { // the record can't be the call's part: it would hide an over
							firstPartOver.Store(fmt.Sprintf("the overflow table's part %d > Upper (result %+v); key %x", gh, r, h))
						}
						if m := f.countHigh(r, gh, logs[h], w, now, 0); m != "" {
							if f.sharesIdentity(h, logs) {
								highShared.Add(1)
							} else if highOver.Add(1) == 1 {
								firstHigh.Store(fmt.Sprintf("%s (result %+v); window %d ms, now %d, events %v; %s", m, r, w, now, logs[h], f.whereIs(h, now)))
							}
						}
					}
					// Other goroutines may have run at a later clock and
					// rightly expired events that are older than the horizon
					// by then; the clock read after the call bounds theirs.
					after := clock.Load()
					exact := 0
					for _, ts := range logs[h] {
						if now-ts <= w && after-ts <= horizon {
							exact++
						}
					}
					queries.Add(1)
					if r.Saturated {
						sat.Add(1)
					} else if r.Upper < exact && f.floorLive(h, w, now) {
						floored.Add(1)
					} else if r.Upper < exact {
						if low.Add(1) == 1 {
							again := f.CountAt(h, w, now)
							firstLow.Store(fmt.Sprintf("got %+v; asked again: %+v; window %d ms: exact %d (now %d, events %v); %s", r, again, w, exact, now, logs[h], f.whereIs(h, now)))
						}
					}
				default:
					for i := range hs {
						hs[i] = heavy[rng.IntN(len(heavy))]
					}
					f.CheckAndTouchBatch(hs, horizon, now, res)
					for _, x := range hs {
						logs[x] = append(logs[x], now)
					}
					f.VelocityCountBatch(hs, horizon, now, cnt)
				}
				ops.Add(1)
				if n%4096 == 0 { // forget events older than the horizon and the checks' reach
					f.ContinuousDecay()
					for k, l := range logs {
						i := 0
						for i < len(l) && now-l[i] > horizon+reach {
							i++
						}
						if i == len(l) {
							delete(logs, k)
						} else {
							logs[k] = l[i:]
						}
					}
				}
			}
		}()
	}
	time.Sleep(d)
	close(stop)
	wg.Wait()
	t.Logf("%d workers, %v: %d ops, %d counts checked (%d Saturated, %d low behind a live bucket floor); evictions %d, restored %d, lost %d, promoted %d, hot refused %d",
		workers, d, ops.Load(), queries.Load(), sat.Load(), floored.Load(), f.Evictions(), f.Restored(), f.Lost(), f.Promoted(), f.HotRefused())
	if n := low.Load(); n > 0 {
		t.Errorf("%d unflagged answers with Upper below the true count; first: %v", n, firstLow.Load())
	}
	{
		now := clock.Load()
		var logChecks, logVacuous, logOver, logShared, expired int
		var firstLog string
		for _, logs := range keys {
			for h, l := range logs {
				if len(l) == 0 || now-l[len(l)-1] > horizon {
					expired++
					continue
				}
				m, ok := f.logHigh(h, now, 0, l)
				if !ok {
					logVacuous++
					continue
				}
				logChecks++
				switch {
				case m == "":
				case f.sharesIdentity(h, logs):
					logShared++
				default:
					if logOver++; logOver == 1 {
						firstLog = fmt.Sprintf("key %x: %s; events %v; %s", h, m, tail(l, 12), f.whereIs(h, now))
					}
				}
			}
		}
		t.Logf("W10b: %d answers' Upper checked against the events in their reach (%d with an overflow table's part, as the call added it, taken out; %d over for a key whose identity another of its worker's shares; %d set apart, their record taken over by another key's call), %d over, %d with a part over Upper; at rest, %d live keys' drip logs checked (%d saying nothing or absent; %d keys past the horizon left out; %d over for a key whose identity another of its worker's shares), %d over",
			highChecks.Load(), highGhost.Load(), highShared.Load(), highTaken.Load(), highOver.Load(), partOver.Load(), logChecks, logVacuous, expired, logShared, logOver)
		if n := partOver.Load(); n > 0 {
			t.Errorf("%d answers whose recorded overflow part is above their Upper; first: %v", n, firstPartOver.Load())
		}
		if n := highOver.Load(); n > 0 {
			t.Errorf("%d answers with Upper above the key's events in the window's reach; first: %v", n, firstHigh.Load())
		}
		if logOver > 0 {
			t.Errorf("%d drip logs hold more events than their keys had; first: %s", logOver, firstLog)
		}
	}
	if occ := f.Occupancy(clock.Load()); occ > f.Slots() {
		t.Errorf("occupancy %d > %d slots", occ, f.Slots())
	}
}

func init() { describeKey = (*Filter).whereIs }

// whereIs describes where h's history is: its slots (with the register's or
// hot entry's counts), its stash entry, its overflow entries and floor.
func (f *Filter) whereIs(h, now uint64) string {
	fp, tg := fingerprint(h), tag(h)
	id := f.stashID(h, fp, tg)
	p := f.primary(h)
	s := ""
	for li, l := range []uint64{p, f.alt(p, fp)} {
		base := int(l * wordsPerLine)
		for k := 0; k < wordsPerLine; k += 2 {
			w0, w1 := atomic.LoadUint64(&f.words[base+k]), atomic.LoadUint64(&f.words[base+k+1])
			if w0>>48 == fp && w1>>tagShift == tg {
				v, ok := f.viewOf(id, w1, w0&tsMask)
				s += fmt.Sprintf("slot line%d/%d disp%v last %d hot %v ok %v epoch %d counts %v; ", li, k/2, w0&dispBit != 0, w0&tsMask, isHot(w1), ok, v.e, v.c)
			}
		}
	}
	if f.stashN > 0 {
		set, _ := f.stashSet(id)
		for _, e := range set {
			if e.id == id {
				v, ok := f.viewOf(id, e.w1, e.w0&tsMask)
				s += fmt.Sprintf("stash last %d hot %v ok %v epoch %d counts %v; ", e.w0&tsMask, isHot(e.w1), ok, v.e, v.c)
			}
		}
	}
	if p := f.room.Load(); p != nil {
		set, _ := p.set(id)
		for _, e := range set {
			if e.id == id {
				v, ok := f.viewOf(id, e.w1, e.w0&tsMask)
				s += fmt.Sprintf("room last %d busy %v hot %v ok %v epoch %d counts %v (wait bit %v); ", e.w0&tsMask, e.w1>>tagShift == tagBusy, isHot(e.w1), ok, v.e, v.c, p.waiting(id))
			}
		}
	}
	if g := f.gh.Load(); g != nil {
		r, _ := g.estimate(id, f.horizon, now)
		s += fmt.Sprintf("ghost %+v", r)
	}
	return s
}

// floorLive: one of h's overflow buckets has a floor live within window
// that covers h's fingerprint, so h may have histories there that its
// answer can't attribute to it.
func (f *Filter) floorLive(h, window, now uint64) bool {
	return f.floorLiveAt(h, window, now, func() {})
}

// floorLiveAt is floorLive with loaded run after each load of the epoch
// (TestFloorLiveAcrossEpoch). A floor is decoded against the epoch it was
// read under, as in estimate: against an epoch that has since moved, one just
// written reads four slices old, dead, and the excuse was withheld.
func (f *Filter) floorLiveAt(h, window, now uint64, loaded func()) bool {
	g := f.gh.Load()
	if g == nil {
		return false
	}
	bases, nb, fp := g.slot(f.stashID(h, fingerprint(h), tag(h)))
	for {
		ep := g.epoch.Load()
		loaded()
		for _, base := range bases[:nb] {
			e := atomic.LoadUint64(&g.words[base]) >> g.floorShift(fp) & ghSubMask
			if ep != 0 && e != 0 && g.live(g.real(e, ep), min(window, g.horizon), now) {
				return true
			}
		}
		if g.epoch.Load() == ep {
			return false
		}
	}
}
