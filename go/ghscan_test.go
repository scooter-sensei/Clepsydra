package temporalfilter

import (
	"math/rand/v2"
	"testing"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

// scanWant: whether any entry of the bucket w (8 words) holds fingerprint
// fp, tested entry by entry as estimate's loop tests it. Entry 0 is the
// floors.
func scanWant(w []uint64, fp uint64) bool {
	for k := 1; k < ghWords*ghPerWord; k++ {
		e := w[k/ghPerWord] >> (uint(k%ghPerWord) * ghEntryBits) & ghEntryMask
		if e != 0 && ghFP(e) == fp {
			return true
		}
	}
	return false
}

// TestGhScanNeverMisses: GhScan never misses an entry of the probe's
// fingerprint in either bucket, whatever else the buckets hold, and returns
// each bucket's word 0. Words carry fingerprints within 3 of the probe's
// (where a lane's borrow could mislead), zeros and random bits. A hit with
// no match (a near miss) is allowed: it only sends the read down the loop.
func TestGhScanNeverMisses(t *testing.T) {
	if !cpu.HasGhScan {
		t.Skip("no vector scan on this architecture")
	}
	w := alignedWords(2 * ghWords)
	rng := rand.New(rand.NewPCG(1, 2))
	n := 20_000_000
	if testing.Short() {
		n = 1_000_000
	}
	near := 0
	for i := range n {
		fp := 1 + rng.Uint64N(1<<ghFPBits-1)
		for j := range w {
			switch r := rng.IntN(8); {
			case r == 0:
				w[j] = 0
			case r < 3:
				var x uint64
				for l := range ghPerWord {
					f := (fp + rng.Uint64N(7) - 3) & (1<<ghFPBits - 1)
					x |= ghEntry(f, rng.Uint64N(ghCntMax+1), rng.Uint64()) << (l * ghEntryBits)
				}
				w[j] = x
			default:
				w[j] = rng.Uint64()
			}
		}
		a, b := &w[0], &w[ghWords]
		want := scanWant(w[:ghWords], fp) || scanWant(w[ghWords:], fp)
		wantB := w[ghWords]
		if i%4 == 0 { // one bucket: the same address twice
			b, want, wantB = a, scanWant(w[:ghWords], fp), w[0]
		}
		hit, wa, wb := cpu.GhScan(a, b, fp*ghLanes)
		if want && !hit {
			t.Fatalf("fingerprint %#x missed in %#x", fp, w)
		}
		if hit && !want {
			near++
		}
		if wa != w[0] || wb != wantB {
			t.Fatalf("floors' words %#x %#x, want %#x %#x", wa, wb, w[0], wantB)
		}
	}
	t.Logf("%d near misses in %d scans", near, n)

	// Every fingerprint alone in every entry place of either bucket: found,
	// and a different nonzero fingerprint not found.
	for fp := uint64(1); fp < 1<<ghFPBits; fp++ {
		for k := 1; k < 2*ghWords*ghPerWord; k++ {
			if k == ghWords*ghPerWord {
				continue // the second bucket's floors
			}
			clear(w)
			w[k/ghPerWord] = ghEntry(fp, uint64(k)&ghCntMax, uint64(k)) << (uint(k%ghPerWord) * ghEntryBits)
			if hit, _, _ := cpu.GhScan(&w[0], &w[ghWords], fp*ghLanes); !hit {
				t.Fatalf("fingerprint %#x alone in entry %d missed", fp, k)
			}
			if other := fp ^ 2; other != 0 {
				if hit, _, _ := cpu.GhScan(&w[0], &w[ghWords], other*ghLanes); hit {
					t.Fatalf("fingerprint %#x found for %#x alone in entry %d", other, fp, k)
				}
			}
		}
	}

	// The floors' lane is not an entry: all ones there is no match for the
	// all-ones fingerprint.
	clear(w)
	w[0], w[ghWords] = ghEntryMask, ghEntryMask
	if hit, _, _ := cpu.GhScan(&w[0], &w[ghWords], (1<<ghFPBits-1)*ghLanes); hit {
		t.Fatal("the floors' lane matched")
	}
}
