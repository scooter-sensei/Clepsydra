package temporalfilter

import (
	"math/rand/v2"
	"testing"
	"time"
)

// TestMassFloorBound: massFloor never exceeds mass, for any word1, last
// touch and clock, so the victim scan skips only candidates heavier than the
// lightest so far.
func TestMassFloorBound(t *testing.T) {
	f, err := New(Config{Capacity: 1000, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(5, 6))
	skipped := 0
	for range 1_000_000 {
		now := rng.Uint64N(1 << 33)
		last := now + rng.Uint64N(1000)
		if d := rng.Uint64N(2 * f.horizon); d <= last {
			last -= d
		}
		w1 := rng.Uint64()
		if rng.IntN(2) == 0 {
			w1 &= 1<<bucketBits0 - 1 // bucket 0 alone
		}
		if isHot(w1) {
			continue
		}
		fl, m := f.massFloor(w1, last, now), f.mass(0, w1, last, now)
		if fl > m {
			t.Fatalf("w1 %#x last %d now %d: massFloor %d over mass %d", w1, last, now, fl, m)
		}
		if fl > 1 {
			skipped++
		}
	}
	if skipped == 0 {
		t.Fatal("no draw had a floor over 1: no test")
	}
}
