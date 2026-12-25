package temporalfilter

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// findBucketEntry finds a key id whose ghost.add lands in targetBase with a
// fingerprint different from avoidFP and without touching any bucket in
// avoidBases, so g.estimate(probeID, ...) reads a non-empty bucket (firing
// testHookGhostRead) without matching avoidFP or disturbing other test buckets.
func findBucketEntry(t *testing.T, g *ghost, probeID, targetBase, avoidFP, now uint64, avoidBases map[int]bool) uint64 {
	t.Helper()
	var fired int
	prev := testHookGhostRead
	testHookGhostRead = func() { fired++ }
	defer func() { testHookGhostRead = prev }()

	for seed := uint64(1 << 30); seed < (1<<30)+100_000; seed++ {
		b0, b1, nb, fp := g.slot(seed)
		if fp == avoidFP {
			continue
		}
		match, clash := false, false
		bs := [2]int{int(b0 * ghWords), int(b1 * ghWords)}
		for _, b := range bs[:nb] {
			if uint64(b) == targetBase {
				match = true
			} else if avoidBases[b] {
				clash = true
			}
		}
		if !match || clash {
			continue
		}
		g.add(seed, 2, now, false, now)
		fired = 0
		_, ok := g.estimate(probeID, g.horizon, now)
		if fired > 0 {
			if ok {
				t.Fatalf("dummy entry %x unexpectedly matched probe %x", seed, probeID)
			}
			return seed
		}
	}
	t.Fatalf("could not place non-matching dummy entry in bucket %d", targetBase)
	return 0
}

func TestCertSkipsGhostAndMatchesUpper(t *testing.T) {
	if forceCT {
		t.Skip("ConstantTime bypasses slot certificates")
	}
	t.Cleanup(func() { testHookGhostRead = nil })
	const horizon = uint64(60_000)
	const now = uint64(100_000) // slice 3 (sliceLen=30_000); slice 2 ends at 89_999 (age 10_001)
	const shortWin = uint64(5_000)

	f, err := New(Config{
		Capacity:   256,
		Horizon:    time.Duration(horizon) * time.Millisecond,
		Resolution: time.Millisecond,
		SpillMin:   1,
		Hot:        -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	g := f.ghostTable()

	// Pick 5 keys with pairwise disjoint ghost candidate buckets.
	used := map[int]bool{}
	var ks [5]uint64
	var bases [5][2]int
	var fps [5]uint64
	next := uint64(1)
	for idx := range ks {
		for {
			h := f.HashUint64(next)
			next++
			id := f.stashID(h, fingerprint(h), tag(h))
			b0, b1, nb, fp := g.slot(id)
			bs := [2]int{int(b0 * ghWords), int(b1 * ghWords)}
			clash := false
			for _, b := range bs[:nb] {
				if used[b] {
					clash = true
					break
				}
			}
			if clash {
				continue
			}
			for _, b := range bs[:nb] {
				used[b] = true
			}
			ks[idx], bases[idx], fps[idx] = h, bs, fp
			break
		}
	}

	idOf := func(h uint64) uint64 { return f.stashID(h, fingerprint(h), tag(h)) }
	slotOf := func(h uint64) uint64 {
		i, _ := f.locateAt(h, fingerprint(h), tag(h))
		if i < 0 {
			t.Fatalf("key %x not found in table", h)
		}
		return uint64(i / 2)
	}

	// Put a non-matching entry in k0's bucket so ghost.estimate fires testHookGhostRead.
	otherBases := map[int]bool{}
	for idx := 1; idx < len(ks); idx++ {
		for _, b := range bases[idx][:2] {
			otherBases[b] = true
		}
	}
	findBucketEntry(t, g, idOf(ks[0]), uint64(bases[0][0]), fps[0], now, otherBases)

	var hookCalls int
	testHookGhostRead = func() { hookCalls++ }

	// Sanity check: calling ghost.estimate directly on k0 fires the hook and returns !ok.
	if _, ok := g.estimate(idOf(ks[0]), horizon, now); ok || hookCalls == 0 {
		t.Fatalf("expected hook>0 and !ok on k0, got hook=%d ok=%v", hookCalls, ok)
	}

	// k0 miss at window==horizon: certifies certClean and reuses ghost result (1 read).
	hookCalls = 0
	r := f.TouchAt(ks[0], horizon, now)
	if hookCalls != 1 {
		t.Fatalf("k0 miss: ghost read %d times, want 1", hookCalls)
	}
	if r.Count != 1 || r.Upper != 1 || r.Degraded {
		t.Fatalf("k0 miss: got %+v, want Count=1 Upper=1 Degraded=false", r)
	}
	if got := g.certAt(slotOf(ks[0])); got != certClean {
		t.Fatalf("k0 cert = %d, want certClean (%d)", got, certClean)
	}

	// k0 hit and CountAt skip ghost completely (0 reads).
	hookCalls = 0
	r = f.TouchAt(ks[0], horizon, now)
	if hookCalls != 0 || r.Count != 2 || r.Upper != 2 || r.Degraded {
		t.Fatalf("k0 hit: hook=%d r=%+v, want hook=0 Count=2 Upper=2", hookCalls, r)
	}
	r = f.CountAt(ks[0], shortWin, now)
	if hookCalls != 0 || r.Count != 2 || r.Upper != 2 || r.Degraded {
		t.Fatalf("k0 short CountAt: hook=%d r=%+v, want hook=0 Count=2 Upper=2", hookCalls, r)
	}

	// Put buckets into Bloom mode covering fps[1..3] with maxCnt 5, 9, 13 in slice 2.
	// (live at horizon=60_000, dead at shortWin=5_000).
	setBloom := func(base int, fp, cnt, sl uint64) {
		g.advance(max(sl, now/g.sliceLen))
		if u := sl*g.sliceLen + g.sliceLen - 1 + g.horizon; g.until.Load() < u {
			g.until.Store(u)
		}
		if g.words[base]&ghHdrMode == 0 {
			g.exactBuckets.Add(-1)
		}
		hdr := ghHdrMode | (sl&3)<<ghHdrSlShift | cnt<<ghHdrCntShift
		for i := range ghBloomK {
			pos := ghBloomPos(fp, i)
			g.words[base+int(pos/64)] |= uint64(1) << (pos % 64)
		}
		g.words[base] |= hdr
	}
	floorSl := uint64(2)
	setBloom(bases[1][0], fps[1], 5, floorSl)
	setBloom(bases[2][0], fps[2], 9, floorSl)
	setBloom(bases[3][0], fps[3], 13, floorSl)

	// k1 -> certPal0 (5), k2 -> certPal1 (9), k3 -> certUnknown (13, palette full).
	hookCalls = 0
	r = f.TouchAt(ks[1], horizon, now)
	if hookCalls != 1 || r.Count != 1 || r.Upper != 6 || r.Degraded {
		t.Fatalf("k1 miss: hook=%d r=%+v, want hook=1 Count=1 Upper=6", hookCalls, r)
	}
	if got := g.certAt(slotOf(ks[1])); got != certPal0 {
		t.Fatalf("k1 cert = %d, want certPal0 (%d)", got, certPal0)
	}
	if got := g.floorPal[0].Load(); got != 5 {
		t.Fatalf("floorPal[0] = %d, want 5", got)
	}

	// k1 hit & CountAt at window==horizon skip ghost and add floorPal[0]=5.
	hookCalls = 0
	r = f.TouchAt(ks[1], horizon, now)
	if hookCalls != 0 || r.Count != 2 || r.Upper != 7 || r.Degraded {
		t.Fatalf("k1 hit horizon: hook=%d r=%+v, want hook=0 Count=2 Upper=7", hookCalls, r)
	}
	r = f.CountAt(ks[1], horizon, now)
	if hookCalls != 0 || r.Count != 2 || r.Upper != 7 || r.Degraded {
		t.Fatalf("k1 CountAt horizon: hook=%d r=%+v, want hook=0 Count=2 Upper=7", hookCalls, r)
	}

	// k1 hit & CountAt at window<horizon fall back to ghost (tighter bound: floor in slice 2 is outside 5_000).
	hookCalls = 0
	r = f.TouchAt(ks[1], shortWin, now)
	if hookCalls == 0 || r.Count != 3 || r.Upper != 3 || r.Degraded {
		t.Fatalf("k1 hit shortWin: hook=%d r=%+v, want hook>0 Count=3 Upper=3", hookCalls, r)
	}
	hookCalls = 0
	r = f.CountAt(ks[1], shortWin, now)
	if hookCalls == 0 || r.Count != 3 || r.Upper != 3 || r.Degraded {
		t.Fatalf("k1 CountAt shortWin: hook=%d r=%+v, want hook>0 Count=3 Upper=3", hookCalls, r)
	}

	// k0 (certified certClean before floors rose) still skips ghost.
	hookCalls = 0
	if r = f.CountAt(ks[0], horizon, now); hookCalls != 0 || r.Count != 2 || r.Upper != 2 {
		t.Fatalf("k0 after floors: hook=%d r=%+v, want hook=0 Count=2 Upper=2", hookCalls, r)
	}

	// k2 claims floorPal[1]=9 -> certPal1.
	hookCalls = 0
	r = f.TouchAt(ks[2], horizon, now)
	if hookCalls != 1 || r.Count != 1 || r.Upper != 10 || r.Degraded {
		t.Fatalf("k2 miss: hook=%d r=%+v, want hook=1 Count=1 Upper=10", hookCalls, r)
	}
	if got := g.certAt(slotOf(ks[2])); got != certPal1 || g.floorPal[1].Load() != 9 {
		t.Fatalf("k2 cert=%d floorPal[1]=%d, want certPal1/9", got, g.floorPal[1].Load())
	}
	hookCalls = 0
	r = f.TouchAt(ks[2], horizon, now)
	if hookCalls != 0 || r.Count != 2 || r.Upper != 11 || r.Degraded {
		t.Fatalf("k2 hit horizon: hook=%d r=%+v, want hook=0 Count=2 Upper=11", hookCalls, r)
	}
	hookCalls = 0
	r = f.TouchAt(ks[2], shortWin, now)
	if hookCalls == 0 || r.Count != 3 || r.Upper != 3 || r.Degraded {
		t.Fatalf("k2 hit shortWin: hook=%d r=%+v, want hook>0 Count=3 Upper=3", hookCalls, r)
	}

	// k3 sees floor sum 13 with both palette slots taken -> certUnknown (always reads ghost).
	r = f.TouchAt(ks[3], horizon, now)
	if r.Count != 1 || r.Upper != 14 || r.Degraded {
		t.Fatalf("k3 miss: got %+v, want Count=1 Upper=14", r)
	}
	if got := g.certAt(slotOf(ks[3])); got != certUnknown {
		t.Fatalf("k3 cert = %d, want certUnknown (%d)", got, certUnknown)
	}
	hookCalls = 0
	r = f.TouchAt(ks[3], horizon, now)
	if hookCalls == 0 || r.Count != 2 || r.Upper != 15 || r.Degraded {
		t.Fatalf("k3 hit horizon: hook=%d r=%+v, want hook>0 Count=2 Upper=15", hookCalls, r)
	}

	// k4 shares floor sum 5 with floorPal[0]; on miss with window<horizon, addSketch runs normally for shortWin.
	setBloom(bases[4][0], fps[4], 5, floorSl)
	hookCalls = 0
	r = f.TouchAt(ks[4], shortWin, now)
	if got := g.certAt(slotOf(ks[4])); got != certPal0 {
		t.Fatalf("k4 cert = %d, want certPal0 (%d)", got, certPal0)
	}
	if hookCalls < 2 || r.Count != 1 || r.Upper != 1 || r.Degraded {
		t.Fatalf("k4 shortWin miss: hook=%d r=%+v, want hook>=2 Count=1 Upper=1", hookCalls, r)
	}
}

func TestCertNoSameTickABA(t *testing.T) {
	if forceCT {
		t.Skip("ConstantTime bypasses slot certificates")
	}
	t.Cleanup(func() { testHookCertRead = nil })
	const horizon = uint64(60_000)
	const now = uint64(100_000)

	f, err := New(Config{
		Capacity:   256,
		Horizon:    time.Duration(horizon) * time.Millisecond,
		Resolution: time.Millisecond,
		SpillMin:   1,
		Hot:        -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	g := f.ghostTable()

	k := f.HashUint64(1)
	kFP, kTG := fingerprint(k), tag(k)
	kP := f.primary(k)
	var x uint64
	for j := uint64(2); j < 100_000; j++ {
		cand := f.HashUint64(j)
		if f.primary(cand) == kP && (fingerprint(cand) != kFP || tag(cand) != kTG) {
			x = cand
			break
		}
	}
	if x == 0 {
		t.Fatal("could not find second key sharing primary line with k")
	}

	// Record 5 events for k in ghost so k must keep certUnknown.
	g.add(f.stashID(k, kFP, kTG), 5, now, false, now)
	f.TouchAt(k, horizon, now)
	i, _ := f.locateAt(k, kFP, kTG)
	if i < 0 {
		t.Fatal("k not found after TouchAt")
	}
	if got := g.certAt(uint64(i / 2)); got != certUnknown {
		t.Fatalf("k cert = %d, want certUnknown", got)
	}
	if r := f.CountAt(k, horizon, now); r.Count != 6 || r.Upper != 6 || !r.Degraded {
		t.Fatalf("baseline CountAt(k) = %+v, want Count=6 Upper=6 Degraded=true", r)
	}

	xW0 := fingerprint(x)<<48 | now
	xW1, _ := f.nextReg(0, tag(x), now, now, true)

	// Subtest 1: CountAt loads k's (w0, w1), then k is replaced by x (certClean) at the same tick.
	// m.done/m.begun must catch the swap even though g.certAt observes certClean.
	var sawCert uint64
	var installed bool
	testHookCertRead = func(slot int) {
		if slot != i {
			return
		}
		testHookCertRead = nil
		kw0 := atomic.LoadUint64(&f.words[i])
		kw1 := atomic.LoadUint64(&f.words[i+1])
		m := f.moveOf(kTG)
		m.begun.Add(1)
		installed = f.install(i, kw0, kw1, xW0, xW1, certClean)
		m.done.Add(1)
		sawCert = g.certAt(uint64(i / 2))
	}
	r := f.CountAt(k, horizon, now)
	if !installed || sawCert != certClean {
		t.Fatalf("CountAt hook did not trigger ABA state: installed=%v sawCert=%d", installed, sawCert)
	}
	if r.Count != 6 || r.Upper != 6 || !r.Degraded {
		t.Fatalf("CountAt across same-tick replacement returned %+v, want Count=6 Upper=6 Degraded=true", r)
	}

	// Restore k at the same tick (completing K -> X(cert=1) -> K(cert=0)) and repeat on TouchAt.
	kw0 := fingerprint(k)<<48 | now
	kw1, _ := f.nextReg(0, kTG, now, now, true)
	mx := f.moveOf(tag(x))
	mx.begun.Add(1)
	if !f.install(i, xW0, xW1, kw0, kw1, certUnknown) {
		t.Fatal("failed to restore k into slot i")
	}
	mx.done.Add(1)

	sawCert = 0
	installed = false
	testHookCertRead = func(slot int) {
		if slot != i {
			return
		}
		testHookCertRead = nil
		cur0 := atomic.LoadUint64(&f.words[i])
		cur1 := atomic.LoadUint64(&f.words[i+1])
		m := f.moveOf(kTG)
		m.begun.Add(1)
		installed = f.install(i, cur0, cur1, xW0, xW1, certClean)
		m.done.Add(1)
		sawCert = g.certAt(uint64(i / 2))
	}
	r = f.TouchAt(k, horizon, now)
	if !installed || sawCert != certClean {
		t.Fatalf("TouchAt hook did not trigger ABA state: installed=%v sawCert=%d", installed, sawCert)
	}
	if r.Count != 7 || r.Upper != 7 || !r.Degraded {
		t.Fatalf("TouchAt across same-tick replacement returned %+v, want Count=7 Upper=7 Degraded=true", r)
	}
}

func TestCertLaggingTableGetSafe(t *testing.T) {
	const horizon = uint64(1000)

	// Subtest 1: recall reaches tableGet (now <= stashUntil) and leaves a non-hot expired entry.
	f, err := New(Config{
		Capacity:   256,
		Horizon:    time.Duration(horizon) * time.Millisecond,
		Resolution: time.Millisecond,
		SpillMin:   1,
		Hot:        -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	k := f.HashUint64(42)
	fp, tg := fingerprint(k), tag(k)
	id := f.stashID(k, fp, tg)
	w1, _ := f.nextReg(0, tg, 100, 100, true)
	w0 := fp<<48 | 100
	f.stashPut(id, w0, w1, 100)
	f.raiseStashUntil(5000)

	g := f.ghostTable()
	g.add(f.stashID(f.HashUint64(999), fingerprint(f.HashUint64(999)), tag(f.HashUint64(999))), 2, 1101, false, 1101)

	// At now=1101, entry ts=100 is expired (age 1001 > 1000), so tableGet leaves it in stash and returns staleLeft=true.
	f.TouchAt(k, horizon, 1101)
	if _, _, ok := f.stashGet(id, 1099, false); !ok {
		t.Fatal("expected non-hot expired entry to remain in stash for lagging clock check")
	}
	i, _ := f.locateAt(k, fp, tg)
	if i < 0 {
		t.Fatal("k not found in table")
	}
	if got := g.certAt(uint64(i / 2)); got != certUnknown {
		t.Fatalf("cert after tableGet staleLeft = %d, want certUnknown (%d)", got, certUnknown)
	}
	// A lagging caller at now=1099 sees the entry live and spills it to ghost.
	f.spill(id, w0, w1, 1099)
	if r := f.CountAt(k, horizon, 1101); r.Count != 2 || r.Upper != 2 || !r.Degraded {
		t.Fatalf("CountAt after lagging spill = %+v, want Count=2 Upper=2 Degraded=true", r)
	}

	// Subtest 2: recall bypasses tableGet via stashUntil (stashUntil < now <= g.until) with stash allocated.
	f2, err := New(Config{
		Capacity:   256,
		Horizon:    time.Duration(horizon) * time.Millisecond,
		Resolution: time.Millisecond,
		SpillMin:   1,
		Hot:        -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	f2.stashPut(id, w0, w1, 100) // stashUntil = 1100
	g2 := f2.ghostTable()
	dummy := f2.HashUint64(777)
	g2.add(f2.stashID(dummy, fingerprint(dummy), tag(dummy)), 1, 100, false, 100) // g2.until = 1499
	if !(f2.stashUntil.Load() < 1101 && 1101 <= g2.until.Load()) {
		t.Fatalf("bad test setup: stashUntil=%d g.until=%d", f2.stashUntil.Load(), g2.until.Load())
	}
	f2.TouchAt(k, horizon, 1101)
	i2, _ := f2.locateAt(k, fp, tg)
	if i2 < 0 {
		t.Fatal("k not found in f2")
	}
	if got := g2.certAt(uint64(i2 / 2)); got != certUnknown {
		t.Fatalf("cert after stashUntil bypass = %d, want certUnknown (%d)", got, certUnknown)
	}
	f2.spill(id, w0, w1, 1099)
	if r := f2.CountAt(k, horizon, 1101); r.Count != 2 || r.Upper != 2 || !r.Degraded {
		t.Fatalf("f2 CountAt after lagging spill = %+v, want Count=2 Upper=2 Degraded=true", r)
	}
}

func TestCertConstantTimeBypass(t *testing.T) {
	t.Cleanup(func() { testHookGhostRead = nil })
	const horizon = uint64(60_000)
	const now = uint64(100_000)

	f, err := New(Config{
		Capacity:     256,
		Horizon:      time.Duration(horizon) * time.Millisecond,
		Resolution:   time.Millisecond,
		SpillMin:     1,
		ConstantTime: time.Microsecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	g := f.ghostTable()
	k := f.HashUint64(123)
	id := f.stashID(k, fingerprint(k), tag(k))
	b0, _, _, fp := g.slot(id)
	findBucketEntry(t, g, id, b0*ghWords, fp, now, nil)

	var hookCalls int
	testHookGhostRead = func() { hookCalls++ }

	f.TouchAt(k, horizon, now) // miss
	f.TouchAt(k, horizon, now) // hit
	f.CountAt(k, horizon, now) // count

	if hookCalls != 3 {
		t.Fatalf("ConstantTime ghost reads = %d, want 3", hookCalls)
	}
	for i := range g.cert {
		if v := g.cert[i].Load(); v != 0 {
			t.Fatalf("ConstantTime wrote g.cert[%d] = %#x, want 0", i, v)
		}
	}
}

func TestCertBytesUnder32(t *testing.T) {
	const N = 262_144
	for _, tc := range []struct {
		name string
		hot  int
	}{
		{"noHot", -1},
		{"withHot", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := New(Config{
				Capacity:   N,
				Horizon:    time.Minute,
				Resolution: time.Millisecond,
				Hot:        tc.hot,
			})
			if err != nil {
				t.Fatal(err)
			}
			f.allocStash()
			g := f.ghostTable()
			if tc.hot >= 0 {
				f.hotTable()
			}
			b := f.Bytes()
			bpk := float64(b) / N
			t.Logf("%s: Bytes=%d certBytes=%d Bytes/N=%.4f", tc.name, b, len(g.cert)*8, bpk)
			if bpk > 32.0 {
				t.Fatalf("%s: Bytes/N = %.4f exceeds 32.0", tc.name, bpk)
			}
		})
	}
}

func TestCertRace(t *testing.T) {
	const horizon = uint64(1000)
	f, err := New(Config{
		Capacity:   512,
		Horizon:    time.Duration(horizon) * time.Millisecond,
		Resolution: time.Millisecond,
		SpillMin:   1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var clock atomic.Uint64
	clock.Store(200)
	probe := f.HashUint64(1 << 50)
	const probeTouches = 20

	var wg sync.WaitGroup
	const workers = 8
	const per = 4000
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range uint64(per) {
				if w == 0 && i < probeTouches {
					f.TouchAt(probe, horizon, clock.Load())
				}
				if i%128 == 0 {
					clock.Add(1)
				}
				now := clock.Load()
				if i%17 == 0 && now > 2 {
					now -= 2 // exercise slight lagging clock
				}
				var h uint64
				if i%5 == 0 {
					h = f.HashUint64(1 + (i % 256))
				} else {
					h = f.HashUint64(uint64(w)<<32 | i + 10_000)
				}
				win := horizon
				if i%3 == 0 {
					win = horizon / 4
				}
				switch i % 4 {
				case 0:
					r := f.TouchAt(h, win, now)
					if r.Count < 0 || r.Upper < r.Count {
						t.Errorf("invalid TouchAt result: %+v", r)
						return
					}
				case 1:
					f.CheckAndTouchAt(h, win, now)
				case 2:
					r := f.CountAt(h, win, now)
					if r.Count < 0 || r.Upper < r.Count {
						t.Errorf("invalid CountAt result: %+v", r)
						return
					}
				case 3:
					f.ContainsAt(h, win, now)
				}
				if i%250 == 0 {
					f.decayStep(now, 4)
				}
			}
		}()
	}
	wg.Wait()

	r := f.CountAt(probe, horizon, clock.Load())
	if !r.Saturated && f.Floored() == 0 && r.Upper < probeTouches {
		t.Fatalf("probe Upper = %d, want >= %d (result %+v, floored %d)", r.Upper, probeTouches, r, f.Floored())
	}
}
