package temporalfilter

import (
	"bytes"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

func TestMorphInvolution(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 7))
	for _, nb := range []uint64{1, 2, 7, 64, 1000, 21417, 21418} {
		g := newGhost(nb*ghWords*8, 60_000, 2, ghSubMax, 0)
		if g.nb != nb {
			t.Fatalf("nb=%d: got g.nb=%d", nb, g.nb)
		}
		for range 2000 {
			b := rng.Uint64N(nb)
			fp := 1 + rng.Uint64N(ghFPMask)
			a := g.alt(b, fp)
			if a >= nb {
				t.Fatalf("nb=%d b=%d fp=%d: alt=%d out of range", nb, b, fp, a)
			}
			if back := g.alt(a, fp); back != b {
				t.Fatalf("nb=%d b=%d fp=%d: alt(alt(b,fp),fp)=%d, want %d", nb, b, fp, back, b)
			}
		}
		for range 2000 {
			id := rng.Uint64()
			b0, b1, n, fp := g.slot(id)
			if fp == 0 || fp > ghFPMask || b0 >= nb || b1 >= nb {
				t.Fatalf("nb=%d id=%#x: bad slot (%d, %d, %d, %#x)", nb, id, b0, b1, n, fp)
			}
			if n == 2 {
				if b0 == b1 || g.alt(b0, fp) != b1 || g.alt(b1, fp) != b0 {
					t.Fatalf("nb=%d id=%#x: broken 2-choice involution b0=%d b1=%d fp=%#x", nb, id, b0, b1, fp)
				}
			} else if n != 1 || b0 != b1 || g.alt(b0, fp) != b0 {
				t.Fatalf("nb=%d id=%#x: broken 1-choice slot b0=%d b1=%d n=%d fp=%#x", nb, id, b0, b1, n, fp)
			}
		}
	}
}

func TestMorphByteCountDefault256K(t *testing.T) {
	f, err := New(Config{Capacity: 262_144, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	g := f.ghostTable()
	t.Logf("N=262144: lines=%d slots=%d skW=%d nb=%d wordsBytes=%d verBytes=%d totalGhostBytes=%d (%.3f B/key)",
		f.lines, f.Slots(), f.skW, g.nb, 8*len(g.words), unsafe.Sizeof(g.ver),
		8*len(g.words)+int(unsafe.Sizeof(g.ver)),
		float64(8*len(g.words)+int(unsafe.Sizeof(g.ver)))/262_144)
	if ghWords == 16 && (g.nb != 21_417 || 8*len(g.words) != 2_741_376) {
		t.Errorf("unexpected 128 B ghost geometry at N=262144: nb=%d wordsBytes=%d", g.nb, 8*len(g.words))
	}
	if got, want := 8*len(g.words)+int(unsafe.Sizeof(g.ver)), 2_741_376+4_096; ghWords == 16 && got != want {
		t.Errorf("total ghost bytes %d, want %d", got, want)
	}
}

func TestMorphCascadingPreservesAllEntries(t *testing.T) {
	const horizon, now, nb = 60_000, 1_000, 4
	g := newGhost(nb*ghWords*8, horizon, 2, ghSubMax, 0)
	type rec struct{ id, n uint64 }
	var inserted []rec
	fps := map[uint64]bool{}

	// Insert unique-fp keys until every bucket has morphed (cascading disp=1
	// entries across full buckets).
	for id := uint64(1); len(inserted) < nb*ghMaxEntries+40; id++ {
		_, _, _, fp := g.slot(id)
		if fps[fp] {
			continue
		}
		fps[fp] = true
		n := uint64(1 + (len(inserted) % 30))
		g.add(id, n, now, false, now)
		inserted = append(inserted, rec{id, n})
	}
	if g.exactBuckets.Load() != 0 {
		t.Fatalf("expected all %d buckets to morph, exactBuckets=%d", nb, g.exactBuckets.Load())
	}
	if g.floored.Load() == 0 {
		t.Fatal("expected floored > 0 after cascading morphs")
	}
	for _, r := range inserted {
		got, ok := g.estimate(r.id, horizon, now)
		if !ok || got.Upper < int(r.n) {
			t.Fatalf("id %d (true %d): got %+v ok=%v, want Upper >= %d", r.id, r.n, got, ok, r.n)
		}
	}

	// Verify 7-bit maxCnt in Bloom mode preserves non-saturated counts in [32, 126]
	// and saturates at 127 (or explicit sat=true).
	id50 := uint64(1 << 40)
	g.add(id50, 50, now, false, now)
	if r, ok := g.estimate(id50, horizon, now); !ok || r.Upper < 50 {
		t.Fatalf("Bloom add n=50: got %+v ok=%v, want Upper >= 50", r, ok)
	}
	id200 := uint64(2 << 40)
	g.add(id200, 200, now, false, now)
	if r, ok := g.estimate(id200, horizon, now); !ok || !r.Saturated || r.Upper < int(ghBloomCntMax) {
		t.Fatalf("Bloom add n=200: got %+v ok=%v, want Saturated and Upper >= %d", r, ok, ghBloomCntMax)
	}

	// Verify exact-mode disp isolation: two keys sharing (b0/b1, fp) with
	// opposite disp do not merge or alias each other.
	g2 := newGhost(2*ghWords*8, horizon, 2, ghSubMax, 0)
	var k0, k1 uint64
	var targetFP uint64
	byHome := map[uint64]uint64{}
	for id := uint64(1); id < 1_000_000 && k1 == 0; id++ {
		b0, b1, n, fp := g2.slot(id)
		if n != 2 {
			continue
		}
		key := b0<<32 | fp
		other := b1<<32 | fp
		if prev, ok := byHome[other]; ok {
			k0, k1, targetFP = prev, id, fp
			break
		}
		byHome[key] = id
	}
	if k1 == 0 {
		t.Fatal("failed to find opposite-disp pair sharing (b, fp)")
	}
	// Fill k0's home bucket completely with unrelated entries so k1 (whose alt is
	// k0's home) lands with disp=1 in k0's home if k0 is already there with disp=0.
	g2.add(k0, 7, now, false, now)
	g2.add(k1, 13, now, false, now)
	r0, ok0 := g2.estimate(k0, horizon, now)
	r1, ok1 := g2.estimate(k1, horizon, now)
	if !ok0 || !ok1 || r0.Count != 7 || r0.Upper != 7 || r1.Count != 13 || r1.Upper != 13 {
		t.Fatalf("disp isolation failed (fp=%#x): k0=%+v (ok=%v) k1=%+v (ok=%v), want 7 and 13",
			targetFP, r0, ok0, r1, ok1)
	}
}

func TestMorphAdvanceResetsBloomToExact(t *testing.T) {
	const horizon = 10_000 // sliceLen = 5,000
	const nb = 4
	g := newGhost(nb*ghWords*8, horizon, 2, ghSubMax, 0)

	// Fill all 4 buckets past capacity in slice 0.
	var morphedKeys []uint64
	for id := uint64(1); len(morphedKeys) < nb*ghMaxEntries+60; id++ {
		g.add(id, 10, 1_000, false, 1_000)
		morphedKeys = append(morphedKeys, id)
	}
	if ex := g.exactBuckets.Load(); ex != 0 {
		t.Fatalf("expected all buckets morphed at slice 0, exactBuckets=%d", ex)
	}

	// Slice 2: slice 0 still satisfies 0+2 >= 2, so Bloom buckets stay alive.
	g.advance(2)
	if ex := g.exactBuckets.Load(); ex != 0 {
		t.Fatalf("advance(2) prematurely reset Bloom buckets: exactBuckets=%d", ex)
	}

	// Refresh one bucket in slice 2, leaving the rest last-written in slice 0.
	var freshID uint64
	var freshB0 uint64
	freshID = 1 << 40
	freshB0, _, _, _ = g.slot(freshID)
	g.add(freshID, 12, 10_500, false, 10_500)

	// Slice 3: buckets last written in slice 0 (0+2 < 3) reset back to empty EXACT;
	// freshB0 (lastSlice=2, 2+2 >= 3) stays Bloom.
	g.advance(3)
	if got := g.exactBuckets.Load(); got != nb-1 {
		t.Fatalf("advance(3): exactBuckets=%d, want %d (only bucket %d stays Bloom)", got, nb-1, freshB0)
	}
	for b := range uint64(nb) {
		base := int(b * ghWords)
		if b == freshB0 {
			if g.words[base]&ghHdrMode == 0 {
				t.Fatalf("bucket %d (slice 2) was reset at advance(3)", b)
			}
			continue
		}
		for i := range ghWords {
			if g.words[base+i] != 0 {
				t.Fatalf("expired bucket %d word %d not zeroed: %#x", b, i, g.words[base+i])
			}
		}
	}

	// A new key landing in a reset bucket uses EXACT mode again.
	var exactID uint64
	for id := uint64(2 << 40); ; id++ {
		b0, _, _, _ := g.slot(id)
		if b0 != freshB0 {
			exactID = id
			break
		}
	}
	g.add(exactID, 9, 15_500, false, 15_500)
	b0, _, _, _ := g.slot(exactID)
	if g.words[int(b0*ghWords)]&ghHdrMode != 0 {
		t.Fatalf("bucket %d did not stay in EXACT mode after reset", b0)
	}
	if r, ok := g.estimate(exactID, horizon, 15_500); !ok || r.Count != 9 || r.Upper != 9 {
		t.Fatalf("exactID after reset read %+v ok=%v, want 9", r, ok)
	}

	// Also verify advance clears dead exact entries in words 1..ghWords-1 even when word 0 is 0.
	g2 := newGhost(ghWords*8, horizon, 1, ghSubMax, 0)
	g2.add(1, 5, 1_000, false, 1_000)
	g2.add(2, 6, 1_000, false, 1_000)
	g2.add(3, 7, 1_000, false, 1_000) // index 2 spans into word 1
	// Zero word 0 manually to simulate entries 0..1 having already been swept.
	g2.words[0] = 0
	g2.advance(3)
	for i := range ghWords {
		if g2.words[i] != 0 {
			t.Fatalf("dead exact word %d not cleared when word 0 was 0: %#x", i, g2.words[i])
		}
	}
}

func TestMorphHeavyWeightWindowMatrix(t *testing.T) {
	const horizon, now, nb, probes = 60_000, 1_000, 128, 4_000
	weights := []uint64{4, 8, 21, 50, 100}
	loads := []int{5, 20, 100}
	rng := rand.New(rand.NewPCG(99, 17))
	for _, w := range weights {
		for _, load := range loads {
			g := newGhost(nb*ghWords*8, horizon, 2, ghSubMax, 0)
			keys := make([]uint64, 0, load*nb)
			fps := make(map[uint64]bool, load*nb)
			for len(keys) < load*nb {
				id := rng.Uint64()
				// Keep keys distinct across (b0, fp) when testing exact load bounds.
				b0, _, _, fp := g.slot(id)
				tag := b0<<32 | fp
				if load <= 20 && fps[tag] {
					continue
				}
				fps[tag] = true
				g.add(id, w, now, false, now)
				keys = append(keys, id)
			}
			low, satCnt := 0, 0
			for _, id := range keys {
				r, ok := g.estimate(id, horizon, now)
				if r.Saturated {
					satCnt++
					continue
				}
				if !ok || r.Upper < int(w) {
					low++
				}
			}
			fpHits := 0
			for range probes {
				if r, ok := g.estimate(rng.Uint64(), horizon, now); ok && r.Upper > 0 {
					fpHits++
				}
			}
			t.Logf("w=%3d L=%3d (keys=%5d, exactBuckets=%3d/%d): unflaggedLow=%d sat=%d/%d fp=%.3f%% floored=%d",
				w, load, len(keys), g.exactBuckets.Load(), nb, low, satCnt, len(keys),
				100*float64(fpHits)/probes, g.floored.Load())
			if low > 0 {
				t.Errorf("w=%d L=%d: %d unflagged keys read below true weight %d", w, load, low, w)
			}
		}
	}
}

func TestMorphConcurrentRace(t *testing.T) {
	rounds := 10
	if testing.Short() {
		rounds = 3
	}
	const horizon, nb, writers, readers = 10_000, 8, 6, 2
	const opsPerWriter = 1_500
	for round := range rounds {
		for _, ct := range []bool{false, true} {
			g := newGhost(nb*ghWords*8, horizon, 2, ghSubMax, 0)
			g.ct = ct
			var clock atomic.Uint64
			clock.Store(horizon)
			var stopReaders atomic.Bool
			var low atomic.Int64

			type rec struct {
				id, n, last uint64
			}
			recent := make([]atomic.Pointer[rec], writers)

			var rwg sync.WaitGroup
			for ri := range readers {
				rwg.Add(1)
				go func() {
					defer rwg.Done()
					i := ri
					for !stopReaders.Load() {
						p := recent[i%writers].Load()
						i++
						if p == nil {
							continue
						}
						at := clock.Load()
						if at < p.last || at-p.last > horizon-g.sliceLen {
							continue
						}
						r, _ := g.estimate(p.id, horizon, at)
						after := clock.Load()
						if after/g.sliceLen >= p.last/g.sliceLen+3 {
							continue
						}
						if !r.Saturated && r.Upper < int(p.n) {
							if low.Add(1) <= 5 {
								t.Logf("round %d ct=%v: id=%#x n=%d last=%d at=%d after=%d got=%+v",
									round, ct, p.id, p.n, p.last, at, after, r)
							}
						}
					}
				}()
			}

			var wwg sync.WaitGroup
			for wi := range writers {
				wwg.Add(1)
				go func() {
					defer wwg.Done()
					for i := range uint64(opsPerWriter) {
						step := uint64(15)
						if i%500 > 350 {
							step = 200 // advance rapidly so Bloom buckets reset back to EXACT
						}
						now := clock.Add(step)
						id := uint64(round+1)<<48 | uint64(wi+1)<<32 | (i + 1)
						n := uint64(1 + i%20)
						g.add(id, n, now, false, now)
						recent[wi].Store(&rec{id: id, n: n, last: now})
					}
				}()
			}
			wwg.Wait()
			stopReaders.Store(true)
			rwg.Wait()
			if n := low.Load(); n > 0 {
				t.Fatalf("round %d ct=%v: %d concurrent reads returned Upper below truth", round, ct, n)
			}
		}
	}
}

func TestMorphSnapshotRoundTrip(t *testing.T) {
	skipSnapModes(t)
	now := uint64(1)
	cfg := Config{
		Capacity:   512,
		Horizon:    time.Minute,
		Resolution: time.Millisecond,
		Stash:      64,
		SpillMin:   1,
		Clock:      func() uint64 { return now },
	}
	f, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Spill enough keys to populate the ghost table with a mix of exact and Bloom buckets.
	var keys []uint64
	for i := range 3500 {
		h := f.HashUint64(uint64(i) + 1)
		for range 5 {
			f.TouchAt(h, 60_000, now)
		}
		keys = append(keys, h)
		if i%50 == 0 {
			now++
		}
	}
	gf := f.ghostTable()
	var buf bytes.Buffer
	if _, err := f.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	g, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if _, err := g.ReadFrom(&buf); err != nil {
		t.Fatal(err)
	}
	gg := g.ghostTable()
	if gg.exactBuckets.Load() != gf.exactBuckets.Load() || gg.floored.Load() != gf.floored.Load() {
		t.Fatalf("snapshot mismatch: exactBuckets %d/%d floored %d/%d",
			gg.exactBuckets.Load(), gf.exactBuckets.Load(), gg.floored.Load(), gf.floored.Load())
	}
	for _, h := range keys {
		a, b := f.CountAt(h, 60_000, now), g.CountAt(h, 60_000, now)
		if a != b {
			t.Fatalf("key %#x answer mismatch after restore: %+v vs %+v", h, a, b)
		}
	}
}
