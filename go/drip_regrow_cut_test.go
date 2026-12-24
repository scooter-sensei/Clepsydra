//go:build tfdrip && tfregrow

package temporalfilter

import (
	"fmt"
	"math/bits"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestDripRegrowCut checks dripCut on hand-made words, which read no
// filter: a log that holds more than the bare marker is cut to the marker,
// and the rest of word0 (fingerprint, displaced and saturated bits, last
// touch) stays as it was.
func TestDripRegrowCut(t *testing.T) {
	cases := []struct {
		name string
		d    uint64 // word0's 12-bit log
		cut  bool
	}{
		{"valid-all-ones", dripV | dripMask, true},
		{"valid-field-0", dripV, true},
		{"valid-field-1", dripV | 1, true},
		{"valid-mixed", dripV | 0x2b5, true},
		{"regrowing-marker-4-codes", 1<<4 | 0xb, true},
		{"regrowing-marker-4-no-codes", 1 << 4, true},
		{"regrowing-marker-1", 1<<1 | 1, true},
		{"regrowing-marker-10-all-codes", dripMask, true},
		{"bare-marker", 1, false},
		{"nothing", 0, false},
	}
	for _, c := range cases {
		w := rgWord(c.d, rgLast)
		want := w
		if c.cut {
			want = rgHigh | 1<<dripShift | rgLast
		}
		got := dripCut(w)
		w15Case(t, c.name, got == want, "log %#x cut=%t: word0 %#x want %#x", c.d, c.cut, got, want)
		w15Case(t, c.name+"-again", dripCut(got) == got, "a second cut leaves word0 %#x as it is: %#x", got, dripCut(got))
	}
}

// TestDripRegrowHoldLoop: the word0 loop under a hold (cutWord0) against the
// writers a hold meets. K, with a valid log, has its word1 taken busy by
// hand, as a hold takes it; 8 goroutines each push one gap-0 event into
// word0 (next0 at the last touch, from a fresh load, by a CAS retried until
// it lands), as a touch that found the slot before the hold pushes once.
// The pushers each count themselves ready and then spin on a flag, not a
// channel, so that they are running when the hold is taken and the flag set.
// The test then waits, by atomic loads of word0 alone, until at least j of
// the pushes have landed (each gap-0 push on the valid log adds one trailing
// zero to its field; seen is the count its last load read), and calls
// cutWord0 while at most 8-seen pushes may still race it; j runs from 0 to 8
// over the rounds, so that the cut starts after at least j pushes by
// construction. Whether a push lands after it stays a matter of chance: a
// round with j < 8 may still end with every push before the cut, and the
// rounds with j = 0 are the cut called at once. Every round must end with
// the cut made (cutWord0 true), word0's log the bare marker regrown by the
// pushes that landed after the cut (the field 1<<k, valid clear, 0 <= k <=
// 8-seen: each a zero below the marker), and the rest of word0, the last
// touch among it, as it was. A loop that returned on a lost CAS would leave
// a push before it uncut (a valid log); one that did not reload would never
// land. Only a round where a push lands between cutWord0's load and its CAS
// can catch the first. The cut carries no hook (a hold's rules), so whether
// a push lands there stays a matter of chance, and no count here tells it
// apart from a push that landed after the test's last load and before
// cutWord0's first: reported, not judged, are the rounds by k; among the
// rounds with j = 0, those in which a push landed before the cut (k < 8);
// the rounds with pushes on both sides of the cut (1 <= k <= 7); and those
// in which a push landed after the test's last load of word0 and before the
// cut landed (k < 8-seen), the bound on the rounds in which a push could
// have met the loop. Each round first stores K's starting words back, so
// that every round starts from the same valid log, and the register goes
// back after it. TF_W15_ROUNDS rounds (it overrides -short), else 1,000, or
// 100 under -short.
func TestDripRegrowHoldLoop(t *testing.T) {
	rounds := 1000
	if testing.Short() {
		rounds = 100
	}
	if n, err := strconv.Atoi(os.Getenv("TF_W15_ROUNDS")); err == nil && n > 0 {
		rounds = n
	}
	const pushers = 8
	f := newMinuteFilter(t, 1000)
	k := keyAt(f, rgLine, twoLineFPs(f, rgLine, 0x6600, 1)[0], 0x321)
	f.TouchAt(k, 0, rgL0)
	sl := slotsOf(f, k)
	var w0, w1 uint64
	if len(sl) == 1 {
		w0, w1 = rgWords(f, sl[0])
	}
	ok := len(sl) == 1 && dripOf(w0) == dripV|dripMask && w0&tsMask == rgL0 && w1>>tagShift == tag(k) && !isHot(w1)
	w15Case(t, "setup", ok, "K in %v, word0 %#x (log %#x want %#x, last touch %d want %d), word1 %#x",
		sl, w0, dripOf(w0), dripV|dripMask, w0&tsMask, rgL0, w1)
	if !ok {
		t.FailNow()
	}
	i, fpd := sl[0], w0>>47
	t.Cleanup(func() { atomic.StoreUint64(&f.words[i+1], w1) }) // word1 free, whatever a round left

	// ks: rounds by k, the pushes that landed after the cut; raced: rounds in
	// which a push landed after the test's last load and before the cut
	// (k < 8-seen); at0, first0: the rounds with j = 0, and those of them in
	// which a push landed before the cut.
	var ks [pushers + 1]int
	raced, at0, first0 := 0, 0, 0
	badCut, badField, badLast := 0, 0, 0
	var firstCut, firstField, firstLast string
	for round := range rounds {
		j := round % (pushers + 1) // the pushes awaited before the cut
		atomic.StoreUint64(&f.words[i], w0)
		atomic.StoreUint64(&f.words[i+1], w1)
		done := make(chan struct{})
		var ready atomic.Int32
		var run atomic.Bool
		var wg sync.WaitGroup
		for range pushers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ready.Add(1)
				for n := 0; !run.Load(); n++ { // spin, running, until the cut starts
					if n&1023 == 1023 {
						runtime.Gosched() // where Ps are fewer than the pushers
					}
				}
				for {
					x := atomic.LoadUint64(&f.words[i])
					if atomic.CompareAndSwapUint64(&f.words[i], x, f.next0(x, rgL0)) {
						return
					}
				}
			}()
		}
		go func() {
			wg.Wait()
			close(done)
		}()
		for deadline := time.Now().Add(5 * time.Second); ready.Load() < pushers; runtime.Gosched() {
			if time.Now().After(deadline) {
				run.Store(true)
				t.Fatalf("round %d: %d of %d pushers ready after 5 s", round, ready.Load(), pushers)
			}
		}
		if !atomic.CompareAndSwapUint64(&f.words[i+1], w1, busy) {
			run.Store(true)
			t.Fatalf("round %d: word1 is not K's register", round)
		}
		run.Store(true)
		// Wait for at least j pushes: until the cut the log is valid and its
		// field's trailing zeros count the pushes landed (8 < dripBits); seen
		// is the count the last load read.
		seen := 0
		deadline := time.Now().Add(5 * time.Second)
		for n := 0; ; n++ {
			if seen = bits.TrailingZeros64(dripOf(atomic.LoadUint64(&f.words[i])) & dripMask); seen >= j {
				break
			}
			if n&1023 == 1023 {
				if time.Now().After(deadline) {
					t.Fatalf("round %d: fewer than %d of %d pushes landed after 5 s", round, j, pushers)
				}
				runtime.Gosched()
			}
		}
		cut := f.cutWord0(i, fpd)
		waitFor(t, done, "the pushes")
		x := atomic.LoadUint64(&f.words[i])
		atomic.StoreUint64(&f.words[i+1], w1)
		if !cut {
			if badCut++; badCut == 1 {
				firstCut = fmt.Sprintf("; first in round %d, word0 %#x", round, x)
			}
		}
		d := dripOf(x)
		after := bits.TrailingZeros64(d) // the pushes that landed after the cut
		if j == 0 {
			at0++
		}
		if d&dripV != 0 || d == 0 || d != 1<<after || after > pushers-seen {
			if badField++; badField == 1 {
				firstField = fmt.Sprintf("; first in round %d (j %d, seen %d), log %#x", round, j, seen, d)
			}
		} else {
			ks[after]++
			if after < pushers-seen {
				raced++
			}
			if j == 0 && after < pushers {
				first0++
			}
		}
		if x&^dripWord != w0&^dripWord {
			if badLast++; badLast == 1 {
				firstLast = fmt.Sprintf("; first in round %d, word0 %#x from %#x", round, x, w0)
			}
		}
	}
	both := 0 // rounds with pushes on both sides of the cut
	for m, n := range ks[:pushers] {
		if m > 0 {
			both += n
		}
	}
	w15Case(t, "cut", badCut == 0, "%d rounds, cutWord0 false in %d%s", rounds, badCut, firstCut)
	w15Case(t, "field", badField == 0,
		"%d rounds, %d not the field 1<<k (valid clear, 0 <= k <= %d-seen, seen >= j the pushes the test's last load saw, j 0 to %d over the rounds)%s; rounds by k %v; pushed-first=%d of the %d rounds with j = 0 (a push landed before the cut, k < %d), both-sides=%d (1 <= k <= %d), raced=%d (a push landed after the test's last load of word0 and before the cut landed, k < %d-seen); reported, not judged",
		rounds, badField, pushers, pushers, firstField, ks, first0, at0, pushers, both, pushers-1, raced, pushers)
	w15Case(t, "last", badLast == 0, "%d rounds, %d with the last touch or the rest of word0 changed%s",
		rounds, badLast, firstLast)
}

// TestDripRegrowRead: the reader's snapshot, read by its sight.
// TestDripRegrowRace's valid variant, with D's touch in a goroutine of its
// own, parked inside its testHookBumping after A's touch: A has realigned K
// into unit 35 (the log rgLogA, D's zero at bit 4) and D's retried count is
// still to come. One goroutine cannot place a reader's first load there, and
// a reader driven before A would load word0 in the earlier unit and meet the
// realign check, not the snapshot. The test goroutine then reads K through
// f.read (CountAt's path); in the reader's first testHookSlotWords call,
// between its loads of word0 and word1, it loads word0 (what the reader
// loaded: D is parked), lets D go on and waits until D's touch has returned.
// D's count lands at A's unit with the log cut, by CAS2 or by the hold, and D
// never reads through slotWords after it is let go (bump's loop, then touch's
// tail with a register's estimate), so the order is fixed and nothing waits
// on the reader. The reader's word1 is then D's count and its re-read of
// word0 the cut log, in the same unit: the snapshot tries again and returns
// the slot's words as they rest. Preconditions: layout; parked (A's realign,
// as TestDripRegrowRace's in-hook check has it); handshake (the reader's
// first hook call let D go and D's touch returned inside it); retried (D's
// count retried at A's tick). Outcomes:
//   - straddle: at the hook word0 holds a valid log with a zero at bit g =
//     q(A) - q(D) = 4 and g ones below it (D's event), and at rest the bare
//     marker (the field 1, valid clear), both at A's tick;
//   - pairing: the two words read returned equal the slot's at rest.
//
// The reader's hook calls (hookcalls) are reported, not judged: 2 on the
// head, 1 without bump's cut (nothing to straddle) or with the snapshot
// switched out (no retry). Without the snapshot read returns the uncut log
// with D's count, and pairing fails; without bump's cut the log stays uncut,
// straddle fails at rest and pairing passes. Both realignModes.
func TestDripRegrowRead(t *testing.T) { realignModes(t, dripRegrowRead) }

// rgWait waits for ch up to 5 s and reports whether it was closed.
func rgWait(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-time.After(5 * time.Second):
		return false
	}
}

func dripRegrowRead(t *testing.T) {
	f, k, sl := rgRaceKey(t, false)
	lok, ld := rgLayout(f)
	var s0, s1 uint64
	if len(sl) == 1 {
		s0, s1 = rgWords(f, sl[0])
	}
	ok := lok && len(sl) == 1 && dripOf(s0) == dripV|dripMask && s0&tsMask == rgL0 && s1>>tagShift == tag(k) && !isHot(s1)
	w15Case(t, "layout", ok, "%s; K in %v, word0 %#x (log %#x want %#x, last touch %d want %d), word1 %#x",
		ld, sl, s0, dripOf(s0), dripV|dripMask, s0&tsMask, rgL0, s1)
	if !ok {
		t.FailNow()
	}
	i := sl[0]

	parked, resume, dDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	letGo := func() { once.Do(func() { close(resume) }) }
	var bumping atomic.Int32
	var retryLast atomic.Uint64
	var aCalls int32
	var aW0, aW1 uint64
	testHookBumping = func(j int) {
		if j != i {
			return
		}
		if bumping.Add(1) != 1 { // D's retried count
			retryLast.Store(atomic.LoadUint64(&f.words[i]) & tsMask)
			return
		}
		f.TouchAt(k, 0, rgA) // A: realigns K into unit 35
		aCalls = bumping.Load()
		aW0, aW1 = rgWords(f, i)
		close(parked)
		rgWait(resume) // parked until the reader lets D go, never for good
	}
	t.Cleanup(func() {
		letGo()
		rgWait(dDone)
		testHookBumping, testHookSlotWords = nil, nil
	})
	go func() {
		defer close(dDone)
		f.TouchAt(k, 0, rgD) // D
	}()
	if !rgWait(parked) {
		w15Case(t, "parked", false, "D's touch did not reach its count's hook within 5 s (hook calls %d)", bumping.Load())
		t.FailNow()
	}
	w15Case(t, "parked", aCalls == 1 && aW0&tsMask == rgA && dripOf(aW0) == rgLogA && aW1>>tagShift == tag(k) && !isHot(aW1),
		"after A's touch, D in its count: hook calls %d want 1, last touch %d want %d, log %#x want %#x, word1 %#x (K's tag %t, hot %t)",
		aCalls, aW0&tsMask, rgA, dripOf(aW0), rgLogA, aW1, aW1>>tagShift == tag(k), isHot(aW1))

	// The reader: the hook acts on its first call only.
	var calls atomic.Int32
	var hw0 atomic.Uint64
	var dReturned atomic.Bool
	testHookSlotWords = func(j int) {
		if j != i || calls.Add(1) != 1 {
			return
		}
		hw0.Store(atomic.LoadUint64(&f.words[i])) // what the reader loaded: D is parked
		letGo()
		dReturned.Store(rgWait(dDone))
	}
	rw0, rw1, src := f.read(k, rgA, -1)
	testHookSlotWords = nil
	hc := calls.Load()
	letGo() // if the hook never let D go
	if !rgWait(dDone) {
		w15Case(t, "handshake", false, "D's touch did not return within 5 s of the read (hookcalls %d)", hc)
		t.FailNow()
	}
	testHookBumping = nil
	w15Case(t, "handshake", hc >= 1 && dReturned.Load(),
		"the reader's first hook call let D go and D's touch returned inside it: %t; hookcalls %d (reported, not judged: 2 on the head, 1 without bump's cut or the snapshot)",
		dReturned.Load(), hc)
	w15Case(t, "retried", bumping.Load() == 2 && retryLast.Load() == rgA,
		"D's hook calls %d want 2, last touch at the retry %d want A's %d; hookcalls %d (reported, not judged)",
		bumping.Load(), retryLast.Load(), rgA, hc)

	fs := slotsOf(f, k)
	w0, w1 := rgWords(f, i)
	g := rgQuantum(rgA) - rgQuantum(rgD) // 561 - 557 = 4: D's code in A's log
	h0 := hw0.Load()
	d := dripOf(h0)
	low := uint64(1)<<g - 1
	atHook := d&dripV != 0 && g >= 1 && g <= 10 && d>>g&1 == 0 && d&low == low && h0&tsMask == rgA
	atRest := dripOf(w0) == 1 && w0&tsMask == rgA
	w15Case(t, "straddle", atHook && atRest,
		"at the hook log %#x (valid %t, bit %d is %d, the %d bits below it %#x want %#x), last touch %d; at rest log %#x want 1 (the bare marker), last touch %d; want A's tick %d; hookcalls %d (reported, not judged)",
		d, d&dripV != 0, g, d>>g&1, g, d&low, low, h0&tsMask, dripOf(w0), w0&tsMask, rgA, hc)
	w15Case(t, "pairing", src == srcTable && len(fs) == 1 && fs[0] == i && rw0 == w0 && rw1 == w1,
		"read from %d want the table (%d): %#x %#x (log %#x); K in %v, at rest %#x %#x (log %#x); hookcalls %d (reported, not judged)",
		src, srcTable, rw0, rw1, dripOf(rw0), fs, w0, w1, dripOf(w0), hc)
}

// TestDripRegrowReadBound: the snapshot's bound of 4 attempts. K, touched
// once, holds a valid log with the field 0x7ff. testHookSlotWords, on each of
// its first four calls, records word0 (what the attempt loaded first: there
// is no other writer) and then pushes a gap-0 event into it by hand (next0 at
// the last touch, by a CAS), so that every attempt's re-read differs within
// the unit: a gap-0 push shifts a zero into the field, which changes word0
// while the field is not 0 (on dripV|0 next0 gives the same word). From 0x7ff
// the four pushes give 0x7fe, 0x7fc, 0x7f8 and 0x7f0. f.read must then return
// K's words from the table after 4 attempts: the word0 the fourth attempt
// loaded first (the field 0x7f8) with its word1, the pair slotWords returns
// for the same loads, once the attempts are spent, and never a false return
// while K holds the slot; the slot at rest holds 0x7f0. A fifth call, which a
// bound of 4 never makes, would push nothing, so its re-read would be equal
// and the read would end.
// Preconditions: setup; pushes (each call's word0 the worked log for its
// place, every push landed, the slot at rest one push past the last call).
// Outcomes, which a snapshot that returns after its first attempt fails:
// calls (the hook ran 4 times) and returned (from the table, word1 K's,
// word0 the fourth attempt's first load). Plain mode.
func TestDripRegrowReadBound(t *testing.T) {
	f := newMinuteFilter(t, 1000)
	k := keyAt(f, rgLine, twoLineFPs(f, rgLine, 0x6600, 1)[0], 0x321)
	f.TouchAt(k, 0, rgL0)
	sl := slotsOf(f, k)
	var w0, w1 uint64
	if len(sl) == 1 {
		w0, w1 = rgWords(f, sl[0])
	}
	ok := len(sl) == 1 && dripOf(w0) == dripV|0x7ff && w0&tsMask == rgL0 && w1>>tagShift == tag(k) && !isHot(w1)
	w15Case(t, "setup", ok, "K in %v, word0 %#x (log %#x want %#x, last touch %d want %d), word1 %#x (K's tag %t, hot %t)",
		sl, w0, dripOf(w0), dripV|0x7ff, w0&tsMask, rgL0, w1, w1>>tagShift == tag(k), isHot(w1))
	if !ok {
		t.FailNow()
	}
	i := sl[0]
	// logs[n]: K's log after n gap-0 pushes from 0x7ff, worked by hand (a zero
	// shifted in at the bottom, the field's top bit off its end).
	logs := [5]uint64{dripV | 0x7ff, dripV | 0x7fe, dripV | 0x7fc, dripV | 0x7f8, dripV | 0x7f0}
	var seen [4]uint64 // the first four calls' word0
	calls, lost := 0, 0
	testHookSlotWords = func(j int) {
		if j != i {
			return
		}
		x := atomic.LoadUint64(&f.words[i])
		if calls++; calls > len(seen) {
			return // a fifth call: no push
		}
		seen[calls-1] = x
		if !atomic.CompareAndSwapUint64(&f.words[i], x, f.next0(x, rgL0)) {
			lost++
		}
	}
	t.Cleanup(func() { testHookSlotWords = nil })
	rw0, rw1, src := f.read(k, rgL0, -1)
	testHookSlotWords = nil

	e0, e1 := rgWords(f, i)
	n := min(calls, len(seen))
	var got []uint64
	pushes := lost == 0 && calls >= 1 && dripOf(e0) == logs[n] && e0&^dripWord == w0&^dripWord && e1 == w1
	for c := range n {
		got = append(got, dripOf(seen[c]))
		pushes = pushes && dripOf(seen[c]) == logs[c] && seen[c]&^dripWord == w0&^dripWord
	}
	w15Case(t, "pushes", pushes,
		"calls %d, pushes lost %d; the calls' logs %#x want %#x; at rest log %#x want %#x (one push past the last call), word1 unchanged %t, the rest of word0 unchanged %t",
		calls, lost, got, logs[:n], dripOf(e0), logs[n], e1 == w1, e0&^dripWord == w0&^dripWord)
	w15Case(t, "calls", calls == 4, "the hook ran %d times want 4, one per attempt", calls)
	fourth := calls >= 4 && rw0 == seen[3]
	w15Case(t, "returned", src == srcTable && rw1 == w1 && fourth && dripOf(rw0) == dripV|0x7f8 && rw0&tsMask == rgL0,
		"read from %d want the table (%d); word1 %#x want K's %#x; word0 %#x (log %#x want %#x, last touch %d want %d), the fourth attempt's first load %t",
		src, srcTable, rw1, w1, rw0, dripOf(rw0), dripV|0x7f8, rw0&tsMask, rgL0, fourth)
}

// TestDripRegrowReadAbsent: a read that finds no slot takes no snapshot.
// read passes -1 to slotWords on every miss, and slotWords returns false for
// it before any load, under tfregrow as without it: slotWordsSnap, given -1,
// would panic slicing (f.words[-1:1:1]). A key never touched must read
// Count 0 and Seen false through CountAt, with no panic, and read from
// neither the table nor the stash. A key evicted to the stash (TestCountAcrossSameTagHandOver's
// eviction: two lines, 8 slots, N's insert evicting K, the lightest, with
// one event against the 7 others' four) reads, through f.read, the stash's
// words, K's pair as it left its slot with the displaced bit cleared
// (stashPut; K lives undisplaced in its primary line), from srcStash. Plain
// mode, no hook.
func TestDripRegrowReadAbsent(t *testing.T) {
	f := newMinuteFilter(t, 1000)
	h := keyAt(f, rgLine, twoLineFPs(f, rgLine, 0x6600, 1)[0], 0x321)
	var r Result
	src := -1
	p := rgPanic(func() {
		r = f.CountAt(h, 1_000, rgL0)
		_, _, src = f.read(h, rgL0, -1)
	})
	w15Case(t, "absent", p == "" && r.Count == 0 && !r.Seen && src == 0,
		"never touched: CountAt %+v want Count 0, Seen false; read from %d want 0 (neither); panic %q", r, src, p)

	g, k, n, lok, ld := rgRecallLayout(t)
	ks := slotsOf(g, k)
	var kw0, kw1 uint64
	if len(ks) == 1 {
		kw0, kw1 = rgWords(g, ks[0])
	}
	e0 := g.Evictions()
	g.TouchAt(n, 0, rgL0) // N's insert evicts K
	sw0, sw1, sok := g.stashGet(g.stashID(k, fingerprint(k), tag(k)), rgL0, false)
	want0 := kw0 &^ dispBit
	ok := lok && len(ks) == 1 && kw0&dispBit == 0 && kw0&tsMask == rgL0 && g.Evictions()-e0 == 1 &&
		len(slotsOf(g, k)) == 0 && len(slotsOf(g, n)) == 1 && sok && sw0 == want0 && sw1 == kw1
	w15Case(t, "evicted", ok,
		"%s; K's words before N's insert %#x %#x (displaced %t); evictions +%d want +1, K in %v want none, N in %v; the stash's entry %#x %#x (found %t) want %#x %#x",
		ld, kw0, kw1, kw0&dispBit != 0, g.Evictions()-e0, slotsOf(g, k), slotsOf(g, n), sw0, sw1, sok, want0, kw1)
	var rw0, rw1 uint64
	rsrc := -1
	p = rgPanic(func() { rw0, rw1, rsrc = g.read(k, rgL0, -1) })
	w15Case(t, "stash", p == "" && rsrc == srcStash && rw0 == want0 && rw1 == kw1 && rw0 == sw0 && rw1 == sw1,
		"read from %d want the stash (%d): %#x %#x want K's %#x %#x, the stash's %#x %#x; panic %q",
		rsrc, srcStash, rw0, rw1, want0, kw1, sw0, sw1, p)
}

// rgPanic runs fn and returns the text of a panic in it, or "" if there was
// none: a panic is reported by its check, and the run goes on.
func rgPanic(fn func()) (p string) {
	defer func() {
		if r := recover(); r != nil {
			p = fmt.Sprint(r)
		}
	}()
	fn()
	return ""
}

// TestSlotWordsSnapHandOver: word0 changes within its unit on the first three
// attempts, and on the last another key of the same tag takes the slot, in
// the same unit, between the loads of word0 and word1. The attempts are
// spent, but the pair (the old key's word0, the new key's register) must be
// refused.
func TestSlotWordsSnapHandOver(t *testing.T) {
	f := newTest(t, 1000, time.Minute)
	const fpd, tg = 0x1234 << 1, 0x5a5
	last := 100*f.unit + 1
	f.words[0], f.words[1] = fpd<<47|last, tg<<tagShift|1
	n := 0
	testHookSlotWords = func(int) {
		if n++; n < 4 {
			atomic.AddUint64(&f.words[0], 1)
			return
		}
		atomic.StoreUint64(&f.words[0], 0x4321<<48|last)
		atomic.StoreUint64(&f.words[1], tg<<tagShift|9)
	}
	defer func() { testHookSlotWords = nil }()
	if w0, w1, ok := f.slotWords(0, fpd, tg); ok || n != 4 {
		t.Errorf("after %d attempts slotWords returns %x, %x as the key's", n, w0, w1)
	}
}
