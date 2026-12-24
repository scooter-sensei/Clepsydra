package temporalfilter

import (
	"bytes"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

func checkEmptyInvariant(t *testing.T, f *Filter) {
	t.Helper()
	var want [64]int64
	minTS := uint64(MaxTick)
	wantTotal := 0
	for line := range f.lines {
		base := int(line * wordsPerLine)
		b := line & 63
		for s := 0; s < wordsPerLine; s += 2 {
			w0 := atomic.LoadUint64(&f.words[base+s])
			if w0 == 0 {
				want[b]++
				wantTotal++
			} else if ts := w0 & tsMask; ts < minTS {
				minTS = ts
			}
		}
	}
	var wantMask uint64
	var gotTotal int64
	for b := range 64 {
		got := f.emptyShards[b].v.Load()
		gotTotal += got
		if got != want[b] {
			t.Fatalf("emptyShards[%d] = %d, want %d (lines=%d)", b, got, want[b], f.lines)
		}
		if want[b] > 0 {
			wantMask |= uint64(1) << b
		}
	}
	if int(gotTotal) != wantTotal {
		t.Fatalf("emptyShards sum = %d, want %d", gotTotal, wantTotal)
	}
	if gotMask := f.emptyMask.Load(); gotMask != wantMask {
		t.Fatalf("emptyMask = %#x, want %#x (lines=%d)", gotMask, wantMask, f.lines)
	}
	if floor := f.liveFloor.Load(); floor > minTS {
		t.Fatalf("liveFloor = %d > min non-zero ts %d", floor, minTS)
	}
}

func fillUntilFull(f *Filter, salt, ts uint64) uint64 {
	var k uint64
	for f.emptyMask.Load() != 0 && k < uint64(f.Slots()*16) {
		f.TouchAt(mix64(salt+k), 0, ts)
		k++
	}
	return k
}

func findUnseen(f *Filter, salt uint64, avoid ...uint64) uint64 {
	for k := uint64(0); ; k++ {
		h := mix64(salt + k)
		fp, tg := fingerprint(h), tag(h)
		if f.locate(h, fp, tg) >= 0 {
			continue
		}
		p := f.primary(h)
		a := f.alt(p, fp)
		bad := false
		for _, line := range avoid {
			if p == line || a == line {
				bad = true
				break
			}
		}
		if !bad {
			return h
		}
	}
}

func TestEmptyMaskMatchesTable(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("empty-mask state transitions test requires default claimFull mode")
	}
	key := [16]byte{10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 110, 120, 130, 140, 150, 160}

	// Cover both lines < 64 and lines >= 64.
	for _, capacity := range []int{4, 100, 300} {
		f, err := New(Config{Capacity: capacity, Horizon: time.Minute, Resolution: time.Millisecond, Key: &key})
		if err != nil {
			t.Fatal(err)
		}
		checkEmptyInvariant(t, f)
		if f.liveFloor.Load() != MaxTick {
			t.Fatalf("cap %d: empty liveFloor = %d, want MaxTick", capacity, f.liveFloor.Load())
		}

		// Snapshot of an empty table.
		var emptyBuf bytes.Buffer
		if _, err := f.WriteTo(&emptyBuf); err != nil {
			t.Fatal(err)
		}
		gEmpty, err := New(Config{Capacity: capacity, Horizon: time.Minute, Resolution: time.Millisecond, Key: &key})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := gEmpty.ReadFrom(bytes.NewReader(emptyBuf.Bytes())); err != nil {
			t.Fatal(err)
		}
		checkEmptyInvariant(t, gEmpty)
		if gEmpty.liveFloor.Load() != MaxTick {
			t.Fatalf("cap %d: restored empty liveFloor = %d, want MaxTick", capacity, gEmpty.liveFloor.Load())
		}

		// Partial inserts.
		const t0 = 10_000
		for i := range uint64(f.Slots() / 2) {
			f.TouchAt(mix64(i+1), 0, t0)
		}
		checkEmptyInvariant(t, f)

		// Fill completely (triggers relocations) and push past capacity (evictions).
		k := fillUntilFull(f, 1<<30, t0)
		if f.emptyMask.Load() != 0 {
			t.Fatalf("cap %d: table not full after %d inserts (mask %#x)", capacity, k, f.emptyMask.Load())
		}
		checkEmptyInvariant(t, f)
		for i := range uint64(f.Slots()) {
			f.TouchAt(mix64(2<<30+i), 0, t0)
		}
		checkEmptyInvariant(t, f)

		// Sweep rollback path (CAS failure in sweepLine must call decEmpty and clear bit back to 0).
		expiredAt := t0 + f.horizon + 1
		var sweepSlot int
		var rollbacks int
		testHookSweepRead = func(i int) { sweepSlot = i }
		testHookSweeping = func() {
			w0 := atomic.LoadUint64(&f.words[sweepSlot])
			atomic.StoreUint64(&f.words[sweepSlot], w0^satBit)
			rollbacks++
		}
		f.sweepLine(0, expiredAt)
		testHookSweepRead, testHookSweeping = nil, nil
		if rollbacks != slotsPerLine {
			t.Fatalf("cap %d: sweep rollbacks = %d, want %d", capacity, rollbacks, slotsPerLine)
		}
		if f.emptyMask.Load() != 0 {
			t.Fatalf("cap %d: emptyMask after full rollback = %#x, want 0", capacity, f.emptyMask.Load())
		}
		checkEmptyInvariant(t, f)

		// Partial decay sweep (clears some lines, leaves others full).
		f.sweepLine(0, expiredAt)
		checkEmptyInvariant(t, f)
		if f.emptyShards[0].v.Load() < slotsPerLine {
			t.Fatalf("cap %d: line 0 not swept (shard 0 = %d)", capacity, f.emptyShards[0].v.Load())
		}

		// Insert newer keys into the swept line, then sweep remaining expired slots.
		const t1 = t0 + 20_000
		for i := range uint64(slotsPerLine) {
			f.TouchAt(mix64(3<<30+i), 0, t1)
		}
		checkEmptyInvariant(t, f)
		f.decayStep(expiredAt, f.lines)
		checkEmptyInvariant(t, f)

		// Snapshot restore must recompute emptyShards, emptyMask, and exact liveFloor.
		var buf bytes.Buffer
		if _, err := f.WriteTo(&buf); err != nil {
			t.Fatal(err)
		}
		g, err := New(Config{Capacity: capacity, Horizon: time.Minute, Resolution: time.Millisecond, Key: &key})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := g.ReadFrom(bytes.NewReader(buf.Bytes())); err != nil {
			t.Fatal(err)
		}
		checkEmptyInvariant(t, g)
		minTS := uint64(MaxTick)
		for i := 0; i < len(g.words); i += 2 {
			if w0 := g.words[i]; w0 != 0 && w0&tsMask < minTS {
				minTS = w0 & tsMask
			}
		}
		if g.liveFloor.Load() != minTS {
			t.Fatalf("cap %d: restored liveFloor = %d, want exact min %d", capacity, g.liveFloor.Load(), minTS)
		}
	}

	defer func() {
		testHookSweepRead, testHookSweeping = nil, nil
		testHookPicked, testHookCopied = nil, nil
	}()

	// Abandoned move with d0 == 0 (empty destination slot).
	{
		f := newTest(t, 256, time.Minute)
		const t0 = 10_000
		k := findUnseen(f, 7<<32)
		p := f.primary(k)
		a := f.alt(p, fingerprint(k))
		for _, target := range [2]uint64{p, a} {
			for j := uint64(1 << 40); countLine(f, target, t0) < slotsPerLine; j++ {
				if h := mix64(j); f.primary(h) == target {
					f.TouchAt(h, 0, t0)
				}
			}
		}
		if f.emptyMask.Load() == 0 {
			t.Fatal("expected empty slots outside k's candidate lines")
		}
		var picked int
		abandoned := false
		testHookPicked = func(i int) { picked = i }
		testHookCopied = func() {
			if !abandoned {
				w0 := atomic.LoadUint64(&f.words[picked])
				atomic.StoreUint64(&f.words[picked], (w0&^tsMask)|((w0&tsMask)+1))
				abandoned = true
			}
		}
		f.TouchAt(k, 0, t0)
		testHookPicked, testHookCopied = nil, nil
		if !abandoned {
			t.Fatal("did not trigger abandon on d0 == 0")
		}
		checkEmptyInvariant(t, f)
	}

	// Abandoned move with d0 != 0 (expired destination slot).
	{
		f := newTest(t, 256, time.Minute)
		const t0 = 10_000
		fillUntilFull(f, 9<<32, t0)
		if f.emptyMask.Load() != 0 {
			t.Fatal("expected full table")
		}
		var k uint64
		for salt := uint64(10 << 32); ; salt++ {
			cand := findUnseen(f, salt)
			if cand&decayEvery != 0 {
				k = cand
				break
			}
		}
		p := f.primary(k)
		a := f.alt(p, fingerprint(k))
		// Refresh only k's two candidate lines to t0+10 so k must relocate onto
		// an expired (d0 != 0, ts == t0) slot elsewhere in the table.
		for _, line := range [2]uint64{p, a} {
			base := int(line * wordsPerLine)
			for s := 0; s < wordsPerLine; s += 2 {
				w0 := f.words[base+s]
				f.words[base+s] = w0&^tsMask | (t0 + 10)
			}
		}
		var picked int
		abandoned := false
		testHookPicked = func(i int) { picked = i }
		testHookCopied = func() {
			if !abandoned {
				w0 := atomic.LoadUint64(&f.words[picked])
				atomic.StoreUint64(&f.words[picked], (w0&^tsMask)|((w0&tsMask)+1))
				abandoned = true
			}
		}
		f.TouchAt(k, 0, t0+f.horizon+1)
		testHookPicked, testHookCopied = nil, nil
		if !abandoned {
			t.Fatal("did not trigger abandon on d0 != 0")
		}
		checkEmptyInvariant(t, f)
	}

	// Resize.move clears o.words via o.incEmpty and installs into cur via install.
	{
		z, err := NewResizable(Config{Capacity: 100, Horizon: time.Minute, Resolution: time.Millisecond, Hot: -1})
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		const t0 = 10_000
		keys := make([]uint64, 50)
		for i := range keys {
			keys[i] = mix64(11<<32 + uint64(i))
			z.TouchAt(keys[i], 0, t0)
		}
		if err := z.Resize(200, t0+1); err != nil {
			t.Fatal(err)
		}
		for _, k := range keys[:25] {
			z.TouchAt(k, 0, t0+2)
		}
		if z.moved == 0 {
			t.Fatal("expected Resize.move to move keys")
		}
		checkEmptyInvariant(t, z.old)
		checkEmptyInvariant(t, z.cur)
	}
}

func TestEmptyMaskSkipsSearch(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("claimAt skip test requires default claimFull mode")
	}

	// Case A & B: full table with now <= liveFloor + horizon skips warmAlts/relocate
	// and preserves pressure EWMA update.
	f := newTest(t, 64, time.Minute)
	const t0 = 10_000
	fillUntilFull(f, 1<<33, t0)
	if f.emptyMask.Load() != 0 {
		t.Fatalf("table not full (mask %#x)", f.emptyMask.Load())
	}
	if f.liveFloor.Load() != t0 {
		t.Fatalf("liveFloor = %d, want %d", f.liveFloor.Load(), t0)
	}

	picked := 0
	testHookPicked = func(int) { picked++ }
	defer func() { testHookPicked = nil }()

	f.pressure.Store(0)
	f.TouchAt(findUnseen(f, 2<<33), 0, t0)
	if picked != 0 {
		t.Fatalf("now == t0: picked = %d, want 0 (should skip search)", picked)
	}
	if got := f.pressure.Load(); got != pressureOne>>3 {
		t.Fatalf("pressure = %d, want %d", got, pressureOne>>3)
	}

	f.pressure.Store(pressureOne)
	f.TouchAt(findUnseen(f, 3<<33), 0, t0)
	if picked != 0 {
		t.Fatalf("saturated pressure: picked = %d, want 0", picked)
	}
	if got := f.pressure.Load(); got != pressureOne {
		t.Fatalf("saturated pressure = %d, want %d", got, pressureOne)
	}

	// Exact boundary: now == liveFloor + horizon still skips.
	f.TouchAt(findUnseen(f, 4<<33), 0, t0+f.horizon)
	if picked != 0 {
		t.Fatalf("now == liveFloor+horizon: picked = %d, want 0", picked)
	}

	// Case C: emptyMask == 0 but now > liveFloor + horizon must NOT skip.
	f2 := newTest(t, 256, time.Minute)
	first := mix64(5 << 33)
	f2.TouchAt(first, 0, t0)
	oldLine := f2.primary(first)
	fillUntilFull(f2, 6<<33, t0+10)
	if f2.emptyMask.Load() != 0 {
		t.Fatalf("f2 not full (mask %#x)", f2.emptyMask.Load())
	}
	if f2.liveFloor.Load() != t0 {
		t.Fatalf("f2 liveFloor = %d, want %d", f2.liveFloor.Load(), t0)
	}
	// Pick a key whose two candidate lines hold only live (t0+10) slots.
	var kC uint64
	for j := uint64(7 << 33); ; j++ {
		h := mix64(j)
		fp, tg := fingerprint(h), tag(h)
		if f2.locate(h, fp, tg) >= 0 {
			continue
		}
		p := f2.primary(h)
		a := f2.alt(p, fp)
		if p == oldLine || a == oldLine {
			continue
		}
		allLive := true
		for _, line := range [2]uint64{p, a} {
			base := int(line * wordsPerLine)
			for s := 0; s < wordsPerLine; s += 2 {
				if f2.words[base+s]&tsMask < t0+10 {
					allLive = false
				}
			}
		}
		if allLive {
			kC = h
			break
		}
	}
	picked = 0
	f2.TouchAt(kC, 0, t0+f2.horizon+1)
	if picked == 0 {
		t.Fatal("now > liveFloor+horizon: picked = 0, want > 0 (must not skip search)")
	}

	// Case D: emptyMask != 0 with now <= liveFloor + horizon must NOT skip.
	f3 := newTest(t, 256, time.Minute)
	kD := findUnseen(f3, 8<<33)
	pD := f3.primary(kD)
	aD := f3.alt(pD, fingerprint(kD))
	for _, target := range [2]uint64{pD, aD} {
		for j := uint64(1 << 41); countLine(f3, target, t0) < slotsPerLine; j++ {
			if h := mix64(j); f3.primary(h) == target {
				f3.TouchAt(h, 0, t0)
			}
		}
	}
	if f3.emptyMask.Load() == 0 {
		t.Fatal("f3 expected emptyMask != 0")
	}
	picked = 0
	f3.TouchAt(kD, 0, t0)
	if picked == 0 {
		t.Fatal("emptyMask != 0: picked = 0, want > 0 (must not skip search)")
	}
}

func TestEmptyMaskRace(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("concurrent empty-mask race test targets default claimFull mode")
	}
	// Capacity 4 (2 lines) pounds shards 0 and 1 across 0 <-> 1;
	// Capacity 100 tests lines < 64; Capacity 500 tests lines > 64.
	caps := []int{4, 100, 500}
	ops := 4000
	if testing.Short() {
		ops = 1000
	}
	for _, capacity := range caps {
		f := newTest(t, capacity, time.Minute)
		var now atomic.Uint64
		now.Store(10_000)
		var wg sync.WaitGroup
		const workers = 6
		for w := range workers {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := range ops {
					ts := now.Load()
					switch {
					case id == 0 && i%16 == 0:
						ts = now.Add(f.horizon / 8)
						f.decayStep(ts, 4)
					case id == 1:
						// Hot keys force abandoned moves and bumps.
						f.TouchAt(mix64(uint64(i%16)), f.horizon, ts)
					default:
						// Fresh keys force fills, relocations, and evictions.
						f.TouchAt(mix64(uint64(id)<<40|uint64(i)), 0, ts)
					}
				}
			}(w)
		}
		wg.Wait()
		checkEmptyInvariant(t, f)
	}
}

func TestEmptyMaskBytes(t *testing.T) {
	f := newTest(t, 1000, time.Minute)
	want := 8 * len(f.words)
	if got := f.Bytes(); got != want {
		t.Fatalf("Bytes() = %d, want %d (empty metadata lives in Filter, not Bytes)", got, want)
	}
	t.Logf("Filter struct size = %d B (empty metadata adds %d B: emptyMask/liveFloor/emptyMu padded + 64*64B emptyShards)",
		unsafe.Sizeof(Filter{}), 64+64+64+64+int(unsafe.Sizeof([64]paddedInt64{})))
}
