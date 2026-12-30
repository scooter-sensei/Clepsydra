package temporalfilter

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Reference: keep an exact per-unit histogram and bucket it directly at the
// end. The register, driven like bump drives it (advance, then add), must
// match whenever nothing saturates.
func TestAdvanceMatchesHistogram(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for range 3000 {
		u := int64(rng.IntN(1 << 20))
		start := u
		var r register
		hist := map[int64]uint64{}
		for range 1 + rng.IntN(40) {
			next := u + int64(rng.IntN(12))
			if rng.IntN(8) == 0 {
				next += int64(rng.IntN(3 * unitsPerHorizon))
			}
			r.advance(u, next)
			u = next
			r.add(0, 1)
			hist[u]++
		}
		end := u + int64(rng.IntN(2*unitsPerHorizon+5))
		r.advance(u, end)
		var want register
		if end-u <= 2*unitsPerHorizon {
			for t, n := range hist {
				for j := range nBuckets {
					hi := int64(1 << 62)
					if j > 0 {
						hi = bucketStart(end, j-1)
					}
					if t >= bucketStart(end, j) && t < hi {
						want[j] += n
					}
				}
			}
			// history older than the last reset gap was legitimately dropped
			if lastGap(hist, end) {
				continue
			}
		}
		if r != want {
			t.Fatalf("start %d end %d: register %v, histogram %v", start, end, r, want)
		}
	}
}

// lastGap reports whether some gap between consecutive events exceeded the
// reset threshold (the register then forgets everything before it).
func lastGap(hist map[int64]uint64, end int64) bool {
	var ts []int64
	for t := range hist {
		ts = append(ts, t)
	}
	slices.Sort(ts)
	ts = append(ts, end)
	for i := 1; i < len(ts); i++ {
		if ts[i]-ts[i-1] > 2*unitsPerHorizon {
			return true
		}
	}
	return false
}

func TestBucketsCoverHorizon(t *testing.T) {
	for u := int64(64); u < 4096; u++ {
		if span := u - bucketStart(u, nBuckets-1); span < unitsPerHorizon {
			t.Fatalf("u=%d: buckets cover only %d units", u, span)
		}
	}
}

func TestPackRoundTripAndSpill(t *testing.T) {
	var r register
	r.add(0, 100) // bucket 0 holds 31; the rest spills to older buckets
	var sum uint64
	for _, c := range r {
		sum += c
	}
	if sum != 100 || r[0] != 31 {
		t.Fatalf("spill: %v", r)
	}
	if got := unpack(r.pack()); got != r {
		t.Fatalf("round trip %v -> %v", r, got)
	}
}

func TestUnitOfMatchesDivision(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	for _, h := range []time.Duration{48 * time.Microsecond, time.Second, time.Minute, 7 * time.Hour} {
		f, err := New(Config{Capacity: 10, Horizon: h})
		if err != nil {
			t.Fatal(err)
		}
		for range 100_000 {
			x := rng.Uint64() & tsMask
			if rng.IntN(2) == 0 {
				x = x/f.unit*f.unit + uint64(rng.IntN(3)) - 1 // around boundaries
			}
			if got, want := f.unitOf(x), int64(x/f.unit); got != want {
				t.Fatalf("unit %d: unitOf(%d) = %d, want %d", f.unit, x, got, want)
			}
		}
	}
}

// TestCountsLastTouchWhole: the newest bucket's last event lies exactly at
// the slot's lastTouch, so a window that reaches it counts it whole and
// spreads only the bucket's other events. Eleven touches 200 ms apart in one
// 2.5 s unit, the last at 27,000: spreading all eleven over [25,000, 27,000]
// read 200 ms as 1.1 events (truth 2) and 400 ms as 2.2 (truth 3).
func TestCountsLastTouchWhole(t *testing.T) {
	f := newTest(t, 1000, time.Minute) // unit 2,500 ticks: [25,000, 27,500) is one unit
	h := mix64(42)
	for ts := uint64(25_000); ts <= 27_000; ts += 200 {
		f.TouchAt(h, 0, ts)
	}
	for _, c := range []struct{ window, want uint64 }{{200, 2}, {400, 3}, {2_000, 11}} {
		if got := f.CountAt(h, c.window, 27_000); uint64(got.Count) != c.want {
			t.Errorf("window %d ms: Count %d, want %d (%+v)", c.window, got.Count, c.want, got)
		}
	}
}

// TestRegisterLayoutLiterals: unpack, pack, hot and viewOf write the
// register's layout out in literals; they must decode as bucketBits and
// bucketShift say, on words with each bucket at its edges (0, 1,
// satPerUnit-1, satPerUnit and its largest value, the others random) and
// on 1,000,000 random registers.
func TestRegisterLayoutLiterals(t *testing.T) {
	f, err := New(Config{Capacity: 64, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ref := func(w uint64) (r register) {
		for j := range r {
			r[j] = w >> bucketShift[j] & (1<<bucketBits[j] - 1)
		}
		return r
	}
	rng := rand.New(rand.NewPCG(9, 9))
	var words []uint64
	for j := range nBuckets {
		for _, c := range []uint64{0, 1, satPerUnit - 1, satPerUnit, 1<<bucketBits[j] - 1} {
			var w uint64
			for k := range nBuckets {
				if k != j {
					w |= rng.Uint64N(1<<bucketBits[k]) << bucketShift[k]
				}
			}
			words = append(words, w|c<<bucketShift[j])
		}
	}
	for range 1_000_000 {
		words = append(words, rng.Uint64()&regMask)
	}
	for _, w := range words {
		r := ref(w)
		if got := unpack(w); got != r {
			t.Fatalf("unpack(%#x) = %v, want %v", w, got, r)
		}
		if got := r.pack(); got != w&regMask {
			t.Fatalf("pack(%v) = %#x, want %#x", r, got, w&regMask)
		}
		want := false
		for _, c := range r {
			want = want || c >= satPerUnit
		}
		want = want && !isHot(w)
		if got := hot(w); got != want {
			t.Fatalf("hot(%#x) = %v, want %v", w, got, want)
		}
		if !isHot(w) {
			if v, ok := f.viewOf(1, w, 1000); !ok || register(v.c) != r {
				t.Fatalf("viewOf(%#x).c = %v (ok %v), want %v", w, v.c, ok, r)
			}
		}
	}
}

// TestBumpAsBumpSlow: bump's own paths for the usual counts leave the slot's
// words and the count of refused promotions, and answer, as bumpSlow does,
// over random registers, last touches and clocks around them: with hot
// entries to be had, with none left in the unit, and with them off.
func TestBumpAsBumpSlow(t *testing.T) {
	for _, kind := range []string{"entries", "none left", "off"} {
		t.Run(kind, func(t *testing.T) { bumpAsBumpSlow(t, kind) })
	}
}

func bumpAsBumpSlow(t *testing.T, kind string) {
	cfg := Config{Capacity: 1000, Horizon: time.Minute}
	if kind == "off" {
		cfg.Hot = -1
	}
	mk := func() *Filter {
		f, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if kind == "none left" { // any promotion makes the table
			for range 40 {
				f.TouchAt(1, 0, 1000)
			}
			if f.hot.Load() == nil {
				t.Fatal("no hot table after 40 touches")
			}
		}
		return f
	}
	f, g := mk(), mk()
	r := rand.New(rand.NewPCG(1, 2))
	const tg, fpd = 0x5a5, 0x1234 << 1
	quick, full := 0, 0
	for n := range 200_000 {
		last := 100*f.unit + r.Uint64N(3*f.unit)
		reg := r.Uint64() & r.Uint64() & regMask
		switch n % 8 {
		case 0, 1:
			reg |= satPerUnit // the newest bucket full
		case 2:
			reg = regMask &^ (r.Uint64() & r.Uint64() & r.Uint64() & r.Uint64() & r.Uint64()) // several full
		case 3:
			reg = regMask // every bucket full
		}
		if reg&satPerUnit == 0 {
			reg++ // not a hot pointer
		}
		w0, w1 := uint64(fpd)<<47|last, uint64(tg)<<tagShift|r.Uint64N(16)<<onsetShift|reg
		if r.IntN(2) == 0 {
			w0 |= satBit
		}
		now := last - f.unit/8 + r.Uint64N(f.unit/4)
		if r.IntN(8) == 0 || f.unitOf(now) > f.unitOf(last) {
			now = last // a repeat in one tick; a later unit goes through realign
		}
		seen := last
		if r.IntN(8) == 0 { // the caller read an older last touch
			seen -= r.Uint64N(f.unit)
		}
		if kind == "none left" {
			f.hot.Load().full.Store(f.unitOf(now))
			g.hot.Load().full.Store(g.unitOf(now))
		}
		f.words[0], f.words[1], g.words[0], g.words[1] = w0, w1, w0, w1
		a1, aref, aover, aok := f.bump(0, fpd, tg, now, f.unitOf(now), seen, f.unitOf(seen))
		b1, bref, bover, bok := g.bumpSlow(0, fpd, tg, now, g.unitOf(now), seen, g.unitOf(seen))
		if a1 != b1 || aref != bref || aover != bover || aok != bok || f.words[0] != g.words[0] || f.words[1] != g.words[1] ||
			f.HotRefused() != g.HotRefused() {
			t.Fatalf("w0 %#x w1 %#x now %d seen %d: bump %#x %d %v %v, words %#x %#x, refused %d; bumpSlow %#x %d %v %v, words %#x %#x, refused %d",
				w0, w1, now, seen, a1, aref, aover, aok, f.words[0], f.words[1], f.HotRefused(),
				b1, bref, bover, bok, g.words[0], g.words[1], g.HotRefused())
		}
		if now >= last && seen == last {
			if aover {
				full++
			} else if f.words[1] == w1+1 {
				quick++
			}
		}
		if isHot(f.words[1]) { // promoted alike: free the entries
			f, g = mk(), mk()
		}
	}
	if quick < 10_000 || (full < 10_000) != (kind == "entries") {
		t.Fatalf("the usual count was made %d times, into a full bucket %d times", quick, full)
	}
}

// TestFullBucketRace: goroutines that count one key at once, in one unit,
// into a register whose newest bucket is full and which can't be promoted,
// lose no event, and each finds its touch in the slot when it returns, the last
// touch no older than its own and the saturated bit set: bumpFull writes both
// words in one step.
func TestFullBucketRace(t *testing.T) {
	const workers, each = 4, 250
	rounds := 3000
	if testing.Short() {
		rounds = 300
	}
	for round := range rounds {
		f, err := New(Config{Capacity: 64, Horizon: time.Minute, Hot: -1})
		if err != nil {
			t.Fatal(err)
		}
		t0 := 100 * f.unit
		if f.unit <= workers*each+satPerUnit+1 {
			t.Fatalf("unit of %d ticks: too short for the round", f.unit)
		}
		const h = 0x9e3779b97f4a7c15
		for range satPerUnit {
			f.TouchAt(h, 0, t0)
		}
		i, _, _ := f.lookupStable(h, fingerprint(h), tag(h), false)
		if i < 0 {
			t.Fatal("the key has no slot")
		}
		var clock, behind atomic.Uint64
		clock.Store(t0)
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range each {
					now := clock.Add(1)
					f.TouchAt(h, 0, now)
					if w0 := atomic.LoadUint64(&f.words[i]); w0&tsMask < now || w0&satBit == 0 {
						behind.Add(1)
					}
				}
			}()
		}
		wg.Wait()
		w0, w1 := f.words[i], f.words[i+1]
		sum := uint32(0)
		for _, c := range unpack(w1 & regMask) {
			sum += uint32(c)
		}
		if sum != satPerUnit+workers*each || w0&tsMask != clock.Load() || w0&satBit == 0 || behind.Load() != 0 {
			t.Fatalf("round %d: %d events of %d, last touch %d of %d, saturated bit %v, %d touches not in the slot when they returned",
				round, sum, satPerUnit+workers*each, w0&tsMask, clock.Load(), w0&satBit != 0, behind.Load())
		}
	}
}

// TestCountMovesWithLastTouch: a touch inside the last touch's unit moves
// word0 (the last touch) and the count by one swap
// (claims A50). One goroutine touches K at a new tick each time; another
// reads word0, word1 and word0 again: ticks don't repeat, so equal word0s
// were there with that word1, whose newest bucket must count every touch of
// the unit up to word0's tick. A word0 written ahead of its count shows as a
// count one short.
func TestCountMovesWithLastTouch(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		f := newMinuteFilter(t, 1000)
		k := mix64(1)
		start := f.unit * 40
		f.TouchAt(k, 0, start)
		i := f.locate(k, fingerprint(k), tag(k))
		const perUnit = 24 // below a bucket's and a promotion's limit
		var done atomic.Bool
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer done.Store(true)
			for u := range uint64(20_000) {
				for j := range uint64(perUnit) {
					f.TouchAt(k, 0, start+(u+1)*f.unit+j)
				}
			}
		}()
		pairs, bad, first := 0, 0, ""
		for !done.Load() {
			a := atomic.LoadUint64(&f.words[i])
			w1 := atomic.LoadUint64(&f.words[i+1])
			if atomic.LoadUint64(&f.words[i]) != a || w1>>tagShift != tag(k) || isHot(w1) {
				continue
			}
			j := (a & tsMask) % f.unit
			if a&tsMask < start+f.unit || j == 0 { // a unit's first touch stamps and realigns
				continue
			}
			pairs++
			if n := w1 & (1<<bucketBits0 - 1); n != j+1 {
				if bad++; bad == 1 {
					first = fmt.Sprintf("; first: last touch %d, touch %d of its unit, word1 %#x counts %d", a&tsMask, j+1, w1, n)
				}
			}
		}
		wg.Wait()
		if t.Logf("%d pairs read, %d bad", pairs, bad); pairs < 1000 {
			t.Skipf("only %d pairs read", pairs)
		}
		if bad > 0 {
			t.Errorf("%d of %d pairs hold a last touch without its count%s", bad, pairs, first)
		}
	})
}
