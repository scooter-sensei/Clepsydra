package temporalfilter

import "testing"

// TestEarlyReleaseOwnStripe: a first touch that evicts a victim on another
// stripe releases its own stripe once its key is in the table and before the
// victim's history goes to the stash, whose stripe stays held until then
// (M5); the touch then leaves its own stripe free, unlocked once.
func TestEarlyReleaseOwnStripe(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("the early release is the plain mode's: ConstantTime and Background hold the stripe to the end")
	}
	f, now, _, h, cand := t1Table(t)
	own := h >> (64 - claimStripeBits)
	vs := f.words[cand[0]] >> (64 - claimStripeBits)
	ran := 0
	testHookEarlyReleased = func() {
		ran++
		if !f.claimMu[own].TryLock() {
			t.Error("the toucher's own stripe is still held at the release")
		} else {
			f.claimMu[own].Unlock()
		}
		if f.claimMu[vs].TryLock() {
			f.claimMu[vs].Unlock()
			t.Error("the victim's stripe is free before its history is stashed")
		}
		if i, _ := f.locateAt(h, fingerprint(h), tag(h)); i < 0 {
			t.Error("the new key is not in the table at the release")
		}
	}
	defer func() { testHookEarlyReleased = nil }()
	f.TouchAt(h, 0, now)
	if ran != 1 {
		t.Fatalf("the early release ran %d times, want 1", ran)
	}
	if !f.claimMu[own].TryLock() {
		t.Fatal("the toucher's own stripe was left held")
	}
	f.claimMu[own].Unlock()
}

// TestEarlyReleaseSameStripe: when the victim is on the toucher's own
// stripe, the stripe is held until the victim's history is stashed (the
// victim's own first touch takes the same stripe): no early release.
func TestEarlyReleaseSameStripe(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("the early release is the plain mode's: ConstantTime and Background hold the stripe to the end")
	}
	f, now, _, _, _ := t1Table(t)
	var h uint64
	for j := uint64(0); ; j++ {
		if j == 1<<20 {
			t.Fatal("no key whose first candidate shares its stripe: no test")
		}
		h = mix64(1<<52 | j)
		if i, _ := f.locateAt(h, fingerprint(h), tag(h)); i >= 0 {
			continue
		}
		if f.words[f.primary(h)*wordsPerLine]>>(64-claimStripeBits) == h>>(64-claimStripeBits) {
			break
		}
	}
	ran := 0
	testHookEarlyReleased = func() { ran++ }
	defer func() { testHookEarlyReleased = nil }()
	f.TouchAt(h, 0, now)
	if ran != 0 {
		t.Fatalf("the stripe was released early %d times for a victim on it", ran)
	}
	if own := h >> (64 - claimStripeBits); !f.claimMu[own].TryLock() {
		t.Fatal("the toucher's own stripe was left held")
	} else {
		f.claimMu[own].Unlock()
	}
}
