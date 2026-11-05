package temporalfilter

import "testing"

// TestGhostMatchExact: ghMatch flags exactly the lanes whose entry is
// non-empty with fingerprint fp, as the per-entry scan did, on random
// words and on words built from fp's neighbours, all-ones and empty fields.
func TestGhostMatchExact(t *testing.T) {
	check := func(w, fp uint64) {
		m := ghMatch(w, fp*ghLanes<<(ghCntBits+ghSlBits))
		for k := range uint64(ghPerWord) {
			e := w >> (k * ghEntryBits) & ghEntryMask
			want := e != 0 && ghFP(e) == fp
			if got := m>>((k+1)*ghEntryBits)&1 == 1; got != want {
				t.Fatalf("w %#x fp %#x lane %d: match %v, want %v", w, fp, k, got, want)
			}
		}
		if m&^ghCarry != 0 {
			t.Fatalf("w %#x fp %#x: bits outside the lanes' %#x", w, fp, m)
		}
	}
	x := uint64(1)
	for range 4_000_000 {
		x = mix64(x)
		fp := x>>50 | 1 // 14 bits, never 0
		w := mix64(x) &^ (1 << 63)
		check(w, fp)
		// Lanes holding fp, its neighbours and extremes, with random counts and slices.
		var v uint64
		for k := range uint64(ghPerWord) {
			y := mix64(x + k)
			f := [...]uint64{fp, fp ^ 1, fp ^ 1<<13, fp + 1, fp - 1, 0, 1<<ghFPBits - 1, y >> 50}[y%8] & (1<<ghFPBits - 1)
			v |= (f<<(ghCntBits+ghSlBits) | y>>20&(1<<(ghCntBits+ghSlBits)-1)) << (k * ghEntryBits)
		}
		check(v, fp)
		check(v, 1<<ghFPBits-1)
		check(v, 1)
	}
}
