package temporalfilter

import (
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stripeOfID is the claim stripe of the key whose stash identity is id (its
// fingerprint's top bits, as h's top bits pick it in touch).
func stripeOfID(id uint64) uint64 {
	return id >> (tagBits + 16 - claimStripeBits) & (1<<claimStripeBits - 1)
}

// returnsWithin runs fn and reports whether it returned within d.
func returnsWithin(fn func(), d time.Duration) (done chan struct{}, ok bool) {
	done = make(chan struct{})
	go func() {
		fn()
		close(done)
	}()
	select {
	case <-done:
		return done, true
	case <-time.After(d):
		return done, false
	}
}

func stashTestFilter(t *testing.T, cfg Config) *Filter {
	t.Helper()
	if cfg.Capacity == 0 {
		cfg = Config{Capacity: 1000, Horizon: time.Minute, Resolution: time.Millisecond, ConstantTime: cfg.ConstantTime}
	}
	f, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.allocStash()
	return f
}

// TestStashRecallAbsentTakesNoLock: a recall of an id with no live entry in
// its set answers without the set's lock (M2), so a writer holding it (a put
// spilling to the overflow table, a sweep) delays no first touch that finds
// nothing.
func TestStashRecallAbsentTakesNoLock(t *testing.T) {
	if forceCT {
		t.Skip("ConstantTime takes the set's lock on every recall")
	}
	f := stashTestFilter(t, Config{})
	id := uint64(7)<<28 | 0x5a5a<<tagBits | 0x123
	_, mu := f.stash.Load().set(id)
	mu.Lock()
	done, ok := returnsWithin(func() { f.stashGet(id, 1000, true) }, 100*time.Millisecond)
	mu.Unlock()
	<-done
	if !ok {
		t.Fatal("a recall of an absent id waited for the set's lock")
	}
}

// TestStashRecallFoundTakesLock: a recall that finds a live entry takes the
// set's lock, looks again and takes the entry out, as before.
func TestStashRecallFoundTakesLock(t *testing.T) {
	f := stashTestFilter(t, Config{})
	id := uint64(7)<<28 | 0x5a5a<<tagBits | 0x123
	w0, w1 := uint64(0x5a5a)<<48|1000, uint64(0x123)<<tagShift|5
	f.stashPut(id, w0, w1, 1000)
	_, mu := f.stash.Load().set(id)
	mu.Lock()
	var g0, g1 uint64
	var got bool
	done, early := returnsWithin(func() { g0, g1, got = f.stashGet(id, 1000, true) }, 100*time.Millisecond)
	if early {
		mu.Unlock()
		t.Fatal("a recall of a live entry returned without the set's lock")
	}
	mu.Unlock()
	<-done
	if !got || g0 != w0 || g1 != w1 {
		t.Fatalf("recall: %#x %#x %v, want %#x %#x true", g0, g1, got, w0, w1)
	}
	if _, _, again := f.stashGet(id, 1000, false); again {
		t.Fatal("the recall left the entry in the stash")
	}
}

// TestStashCTKeepsLock: ConstantTime reads the stash under its lock even for
// an id with no entry, so its loads don't depend on the key.
func TestStashCTKeepsLock(t *testing.T) {
	f := stashTestFilter(t, Config{ConstantTime: time.Microsecond})
	if !f.ct {
		t.Fatal("not a ConstantTime filter")
	}
	id := uint64(7)<<28 | 0x5a5a<<tagBits | 0x123
	p := f.stash.Load()
	_, mu := p.set(id)
	mu.Lock()
	done, early := returnsWithin(func() { f.tableGet(p, id, 1000, false) }, 100*time.Millisecond)
	mu.Unlock()
	<-done
	if early {
		t.Fatal("ConstantTime read the stash without its lock")
	}
}

// TestStashOptimisticRace: workers put, take and recall four ids of one set,
// each under its id's claim stripe (as every arrival and recall is), so an
// id's presence changes only under its stripe while the others' stores land
// in the same set; four ids for four ways, so nothing spills. A recall
// holding the stripe knows the truth: every answer must match it, words
// included.
func TestStashOptimisticRace(t *testing.T) {
	f := stashTestFilter(t, Config{})
	p := f.stash.Load()
	var ids []uint64
	stripes := map[uint64]bool{}
	want, _ := p.set(1<<28 | 1)
	for c := uint64(2); len(ids) < stashWays; c++ {
		id := c<<28 | (c*0x9e37)&0xffff<<tagBits | c&0xfff
		if set, _ := p.set(id); &set[0] != &want[0] || stripes[stripeOfID(id)] {
			continue
		}
		stripes[stripeOfID(id)] = true
		ids = append(ids, id)
	}
	var present [stashWays]bool   // each under its id's stripe
	var vals [stashWays][2]uint64 // its words, when present
	const now = 1000
	iters := 20_000
	if testing.Short() {
		iters = 5_000
	}
	var wrong atomic.Int64
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(w), 9))
			for range iters {
				k := rng.IntN(len(ids))
				id := ids[k]
				mu := &f.claimMu[stripeOfID(id)]
				mu.Lock()
				switch op := rng.IntN(3); {
				case op == 0 && !present[k]:
					w0 := (id>>tagBits&0xffff)<<48 | now
					w1 := (id&0xfff)<<tagShift | rng.Uint64N(1<<20) | 1 // never a hot pointer (isHot: bucket 0 empty)
					f.stashPut(id, w0, w1, now)
					present[k], vals[k] = true, [2]uint64{w0, w1}
				default:
					w0, w1, ok := f.stashGet(id, now, op == 1)
					if ok != present[k] || ok && [2]uint64{w0, w1} != vals[k] {
						wrong.Add(1)
					}
					if ok && op == 1 {
						present[k] = false
					}
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if n := wrong.Load(); n != 0 {
		t.Fatalf("%d recalls answered against the truth", n)
	}
}

// TestStashArrivalsHoldStripe: outside ConstantTime every history arriving
// in the stash arrives under its key's claim stripe, which the lock-free
// recall relies on (StashScan.tla's "foreign" variant breaks without it): a
// sequential flood with restores, a concurrent one, a Background filter's,
// and a Merge.
func TestStashArrivalsHoldStripe(t *testing.T) {
	if forceCT {
		t.Skip("the hook counts no ConstantTime arrivals, and TF_CT makes every filter ConstantTime")
	}
	var arrivals, unheld atomic.Int64
	testHookStashArrive = func(f *Filter, id uint64) {
		if f.ct {
			return
		}
		arrivals.Add(1)
		if mu := &f.claimMu[stripeOfID(id)]; mu.TryLock() {
			mu.Unlock()
			unheld.Add(1)
		}
	}
	defer func() { testHookStashArrive = nil }()
	flood := func(f *Filter, workers int, base uint64) {
		var wg sync.WaitGroup
		for w := range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for pass := range 2 {
					for i := range uint64(3000) {
						k := mix64(base | uint64(w)<<32 | i)
						for range 4 - 3*pass {
							f.TouchAt(k, 0, 1000+i)
						}
					}
				}
			}()
		}
		wg.Wait()
	}
	for _, c := range []struct {
		name    string
		bg      bool
		workers int
	}{{"sequential", false, 1}, {"concurrent", false, 8}, {"background", true, 4}} {
		f, err := New(Config{Capacity: 256, Horizon: time.Minute, Resolution: time.Millisecond, Background: c.bg})
		if err != nil {
			t.Fatal(err)
		}
		flood(f, c.workers, 1<<50)
		f.Close()
	}
	f, _ := New(Config{Capacity: 256, Horizon: time.Minute, Resolution: time.Millisecond})
	g, _ := New(Config{Capacity: 256, Horizon: time.Minute, Resolution: time.Millisecond})
	flood(g, 1, 2<<50)
	flood(f, 1, 3<<50)
	if err := f.Merge(g); err != nil {
		t.Logf("merge: %v", err)
	}
	if arrivals.Load() == 0 {
		t.Fatal("no history arrived in a stash: no test")
	}
	if n := unheld.Load(); n != 0 {
		t.Fatalf("%d of %d arrivals without the key's claim stripe held", n, arrivals.Load())
	}
}
