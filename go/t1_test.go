package temporalfilter

import (
	"testing"
	"time"
)

// t1Table fills a small filter with keys touched once at one tick, so every
// slot's occupant weighs 1 at the same last touch and the eviction rule picks
// the first candidate in scan order; it returns the filter, the tick, each
// slot's key (by word index), and a new key h whose first candidate's stripe
// is neither h's own nor the stripe of the next candidate of that weight.
func t1Table(t *testing.T) (f *Filter, now uint64, slotKey map[int]uint64, h uint64, cand []int) {
	t.Helper()
	now = 1000
	f, err := New(Config{Capacity: 256, Horizon: time.Minute, Resolution: time.Millisecond,
		Clock: func() uint64 { return now }})
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]uint64, 4*len(f.words)/2)
	for i := range keys {
		keys[i] = mix64(1<<44 | uint64(i))
		f.TouchAt(keys[i], 0, now)
	}
	slotKey = map[int]uint64{}
	for _, k := range keys {
		if i, _ := f.locateAt(k, fingerprint(k), tag(k)); i >= 0 {
			slotKey[i] = k
		}
	}
	if len(slotKey) != len(f.words)/2 {
		t.Fatalf("%d of %d slots hold a key: the table is not full", len(slotKey), len(f.words)/2)
	}
	for j := uint64(0); j < 1<<16; j++ {
		h = mix64(1<<50 | j)
		if i, _ := f.locateAt(h, fingerprint(h), tag(h)); i >= 0 {
			continue
		}
		p := f.primary(h)
		cand = cand[:0]
		for _, line := range [2]uint64{p, f.alt(p, fingerprint(h))} {
			for s := 0; s < wordsPerLine; s += 2 {
				cand = append(cand, int(line*wordsPerLine)+s)
			}
		}
		own := h >> (64 - claimStripeBits)
		s0, s1 := f.words[cand[0]]>>(64-claimStripeBits), f.words[cand[1]]>>(64-claimStripeBits)
		if s0 != own && s1 != own && s1 != s0 {
			return f, now, slotKey, h, cand
		}
	}
	t.Fatal("no key with three distinct stripes: no test")
	return
}

// touchWithin runs h's first touch and reports whether it returned within d.
func touchWithin(f *Filter, h, now uint64, d time.Duration) (done chan struct{}, ok bool) {
	done = make(chan struct{})
	go func() {
		f.TouchAt(h, 0, now)
		close(done)
	}()
	select {
	case <-done:
		return done, true
	case <-time.After(d):
		return done, false
	}
}

// TestT1TakesEqualMassAlternate: with the lightest candidate's stripe held by
// another core, a first touch evicts the next candidate of the same weight
// instead of starting over until the stripe is free (T1).
func TestT1TakesEqualMassAlternate(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("ConstantTime takes no alternate victim, and Background places a waiting key in its placer goroutine")
	}
	f, now, slotKey, h, cand := t1Table(t)
	vs := f.words[cand[0]] >> (64 - claimStripeBits)
	f.claimMu[vs].Lock()
	done, ok := touchWithin(f, h, now, 2*time.Second)
	f.claimMu[vs].Unlock()
	<-done
	if !ok {
		t.Fatal("the first touch waited for the busy victim's stripe")
	}
	first, next := slotKey[cand[0]], slotKey[cand[1]]
	if i, _ := f.locateAt(first, fingerprint(first), tag(first)); i < 0 {
		t.Fatal("the candidate on the busy stripe was evicted")
	}
	if i, _ := f.locateAt(next, fingerprint(next), tag(next)); i >= 0 {
		t.Fatal("the next candidate of the same weight is still in the table")
	}
	if i, _ := f.locateAt(h, fingerprint(h), tag(h)); i < 0 {
		t.Fatal("the new key is not in the table")
	}
}

// TestT1NeverTakesHeavier: when every other candidate is heavier, the first
// touch waits for the lightest one's stripe as before (starting over), and
// once it is free evicts that one: no heavier key leaves for a free stripe.
func TestT1NeverTakesHeavier(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("ConstantTime takes no alternate victim, and Background places a waiting key in its placer goroutine")
	}
	f, now, slotKey, h, cand := t1Table(t)
	for _, i := range cand[1:] {
		f.TouchAt(slotKey[i], 0, now) // a second event: weight 2
	}
	vs := f.words[cand[0]] >> (64 - claimStripeBits)
	f.claimMu[vs].Lock()
	done, early := touchWithin(f, h, now, 100*time.Millisecond)
	f.claimMu[vs].Unlock()
	if early {
		t.Fatal("the first touch returned while the lightest candidate's stripe was held")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the first touch did not return once the stripe was free")
	}
	first := slotKey[cand[0]]
	if i, _ := f.locateAt(first, fingerprint(first), tag(first)); i >= 0 {
		t.Fatal("the lightest candidate is still in the table")
	}
	for _, i := range cand[1:] {
		if k := slotKey[i]; k != 0 {
			if j, _ := f.locateAt(k, fingerprint(k), tag(k)); j < 0 {
				t.Fatalf("a heavier candidate (slot %d) was evicted", i)
			}
		}
	}
}
