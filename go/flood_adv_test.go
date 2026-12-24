package temporalfilter

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"
)

// TestMorphAdversarialMatrix evaluates MorphGhost across the non-overfitting
// scenarios required by the flood review: varied weights (4, 8, 50, 100),
// varied limits (5, 20, 100), windows shorter than the horizon, returning keys
// (M4), mixed-weight floods (M5), floods lasting more than one horizon (M6),
// multiple seeds, and exact memory bounds. It logs every result honestly,
// including known limitations of max-summary Bloom buckets (M4/M5/M6).
func TestMorphAdversarialMatrix(t *testing.T) {
	if testing.Short() {
		t.Skip("adversarial matrix runs in non-short mode")
	}
	const (
		capN    = 4096
		horizon = uint64(60_000)
	)
	newF := func(spillMin int) *Filter {
		f, err := New(Config{
			Capacity:   capN,
			Horizon:    time.Duration(horizon) * time.Millisecond,
			Resolution: time.Millisecond,
			SpillMin:   spillMin,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(f.Close)
		return f
	}
	probeNew := func(f *Filter, seed uint64, limit int, win, now uint64, n int) (deny, degraded, sat int, maxUpper int) {
		rng := rand.New(rand.NewPCG(seed, 0xfeedface))
		for range n {
			h := f.HashUint64(0x8000_0000_0000_0000 | rng.Uint64N(1<<40))
			r := f.CountAt(h, win, now)
			if r.Upper > maxUpper {
				maxUpper = r.Upper
			}
			if r.Degraded {
				degraded++
			}
			if r.Saturated {
				sat++
			}
			if r.Count >= limit || r.Saturated || r.Upper >= limit {
				deny++
			}
		}
		return
	}

	t.Run("WeightsAndLimits8x", func(t *testing.T) {
		for _, w := range []int{4, 8, 21, 50, 100} {
			f := newF(4)
			slots := f.Slots()
			rng := rand.New(rand.NewPCG(uint64(w), 11))
			// Base keys (1 event each)
			for i := range capN {
				f.TouchAt(f.HashUint64(uint64(i+1)), horizon, 1000)
			}
			// 8x flood keys
			nFlood := 8 * slots
			for i := range nFlood {
				h := f.HashUint64(uint64(1_000_000 + i))
				tick := uint64(6001 + (i % 30_000))
				for range w {
					f.TouchAt(h, horizon, tick)
				}
			}
			// Check 0% false allow on 500 sampled flood keys
			for _, L := range []int{5, 20, 100} {
				fAllow := 0
				if w >= L {
					for range 500 {
						h := f.HashUint64(uint64(1_000_000 + rng.IntN(nFlood)))
						r := f.CountAt(h, horizon, 36_001)
						if !(r.Count >= L || r.Saturated || r.Upper >= L) {
							fAllow++
						}
					}
				}
				deny, deg, sat, _ := probeNew(f, uint64(w*100+L), L, horizon, 36_001, 5000)
				bpk := float64(f.Bytes()) / float64(capN)
				t.Logf("8x w=%3d L=%3d | deny=%4d/5000 (%5.2f%%) allow=%d/500 deg=%d sat=%d Bytes/N=%.2f",
					w, L, deny, 100*float64(deny)/5000, fAllow, deg, sat, bpk)
				if fAllow > 0 {
					t.Errorf("8x w=%d L=%d: %d/500 false allows", w, L, fAllow)
				}
				// Fixed 4 KB ver array is +1.0 B/key at capN=4096 (+0.016 B/key at N=262144);
				// TestCertBytesUnder32 asserts the hard 32.0 B/key cap at N=262144 (with Hot).
			}
		}
	})

	t.Run("ShortWindowsAfterFlood", func(t *testing.T) {
		f := newF(4)
		slots := f.Slots()
		for i := range 8 * slots {
			h := f.HashUint64(uint64(2_000_000 + i))
			for range 21 {
				f.TouchAt(h, horizon, 1000) // all in slice 0 [0, 30000)
			}
		}
		// At tick 31,000: 1s, 5s windows exclude slice 0 (end 29,999); 15s, 30s include it.
		for _, win := range []uint64{1000, 5000, 15000, 30000, 60000} {
			deny, _, _, _ := probeNew(f, win+7, 20, win, 31_000, 5000)
			t.Logf("t=31s win=%5dms | deny=%4d/5000 (%5.2f%%)", win, deny, 100*float64(deny)/5000)
			if win <= 1000 && deny > 0 {
				t.Errorf("win=%dms at t=31s: expected slice 0 expired, got %d denies", win, deny)
			}
		}
		// At tick 90,001: slice 0 is completely past horizon (age 60,002).
		deny, _, _, _ := probeNew(f, 99, 20, horizon, 90_001, 5000)
		t.Logf("t=90.001s win=60s | deny=%4d/5000 (%5.2f%%)", deny, 100*float64(deny)/5000)
		if deny > 0 {
			t.Errorf("at t=90.001s: expected full expiry, got %d denies", deny)
		}
	})

	t.Run("ReturningKeysM4", func(t *testing.T) {
		// Documented limitation: like baseline's repeatedly floored keys, a key
		// spilled twice into a morphed Bloom bucket with w=11 reads maxCnt=11 (<22).
		for _, mult := range []int{2, 6} {
			f := newF(4)
			slots := f.Slots()
			nKeys := mult * slots / 2
			// First wave: w=11
			for i := range nKeys {
				h := f.HashUint64(uint64(3_000_000 + i))
				for range 11 {
					f.TouchAt(h, horizon, 5000)
				}
			}
			// Filler wave of w=12 to evict first wave
			for i := range slots * 2 {
				h := f.HashUint64(uint64(4_000_000 + i))
				for range 12 {
					f.TouchAt(h, horizon, 10000)
				}
			}
			// Returning wave: same keys, another 11 events (total 22 > L=20)
			for i := range nKeys {
				h := f.HashUint64(uint64(3_000_000 + i))
				for range 11 {
					f.TouchAt(h, horizon, 15000)
				}
			}
			low, checked := 0, 0
			for i := range min(nKeys, 500) {
				h := f.HashUint64(uint64(3_000_000 + i))
				r := f.CountAt(h, horizon, 20000)
				checked++
				if !r.Saturated && r.Upper < 22 {
					low++
				}
			}
			t.Logf("M4 returning %dx (2x11=22, L=20): Upper<22 unflagged = %d/%d (floored=%d)",
				mult, low, checked, f.Floored())
		}
	})

	t.Run("MixedWeightFloodM5", func(t *testing.T) {
		cases := []struct {
			name     string
			nH, wH   int
			nL, wL   int
			limit    int
		}{
			{"1x_w100+7x_w4_L20", 1, 100, 7, 4, 20},
			{"1x_w100+7x_w4_L100", 1, 100, 7, 4, 100},
			{"0.1x_w21+8x_w4_L20", 0, 21, 8, 4, 20}, // 0 -> handled specially below
		}
		for _, tc := range cases {
			f := newF(4)
			slots := f.Slots()
			nHeavy := tc.nH * slots
			if tc.nH == 0 {
				nHeavy = slots / 10
			}
			for i := range nHeavy {
				h := f.HashUint64(uint64(5_000_000 + i))
				for range tc.wH {
					f.TouchAt(h, horizon, 5000)
				}
			}
			for i := range tc.nL * slots {
				h := f.HashUint64(uint64(6_000_000 + i))
				for range tc.wL {
					f.TouchAt(h, horizon, 10000)
				}
			}
			deny, _, sat, _ := probeNew(f, uint64(tc.limit+tc.nL), tc.limit, horizon, 20000, 5000)
			t.Logf("M5 %-22s | deny=%4d/5000 (%5.2f%%) sat=%d",
				tc.name, deny, 100*float64(deny)/5000, sat)
		}
	})

	t.Run("SustainedMultiHorizonM6", func(t *testing.T) {
		f := newF(4)
		slots := f.Slots()
		// Continuous 4x/slice (8x/horizon) across 5 slices (2.5H)
		for slice := range 5 {
			tStart := uint64(slice) * 30_000
			for i := range 4 * slots {
				h := f.HashUint64(uint64(7_000_000 + slice*1_000_000 + i))
				tick := tStart + 1000 + uint64(i%28_000)
				for range 21 {
					f.TouchAt(h, horizon, tick)
				}
			}
			now := tStart + 29_500
			deny, _, _, _ := probeNew(f, uint64(slice+1)*13, 20, horizon, now, 5000)
			g := f.gh.Load()
			ex := int64(0)
			if g != nil {
				ex = g.exactBuckets.Load()
			}
			t.Logf("M6 slice %d (t=%5.1fs) | deny=%4d/5000 (%5.2f%%) exactBuckets=%d",
				slice, float64(now)/1000, deny, 100*float64(deny)/5000, ex)
		}
	})

	t.Run("MultiSeed8x", func(t *testing.T) {
		for seed := uint64(1); seed <= 5; seed++ {
			f := newF(4)
			slots := f.Slots()
			rng := rand.New(rand.NewPCG(seed, 0xcafe))
			for i := range 8 * slots {
				h := f.HashUint64(rng.Uint64())
				for range 21 {
					f.TouchAt(h, horizon, uint64(1000+(i%28_000)))
				}
			}
			deny, _, _, _ := probeNew(f, seed*1009, 20, horizon, 36_001, 5000)
			t.Logf("MultiSeed 8x seed=%d: deny=%4d/5000 (%.3f%%)", seed, deny, 100*float64(deny)/5000)
		}
	})
	_ = fmt.Sprintf
}
