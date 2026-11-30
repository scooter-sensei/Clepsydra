//go:build tfdrip

package temporalfilter

import (
	"fmt"
	"math/bits"
	"sync/atomic"
	"testing"
)

// The tests of the drip log's regrowing field (arm W15): next0 on hand-made
// words, which reads no filter, and the sights, which drive a filter through
// fixed interleavings with the library's own hooks. Their expected values
// come in pairs, the log's before the mend (W4e's) and the mend's, and
// regrowOn picks one. They are built from the layout's constants and plain
// arithmetic, and name no hook or function the mend adds, so the same file
// compiles beside a library that has no mend.

const (
	rgUnit = 2_500  // the unit, in ticks, of newMinuteFilter(t, 1000)
	rgLast = 25_100 // the last touch of the words below: unit 10, quantum 160
	// rgHigh is the fingerprint, displaced and saturated bits above the
	// field. Its clear bits are what make the "rest of word0 unchanged"
	// checks sensitive to a stray bit above the field: marker-10-gap-10's
	// overflow bit would land on a clear one, while marker-passes-bit-11's
	// lands on a set one.
	rgHigh = uint64(0x2A5A5) << (dripShift + dripBits + 1)
)

// w15Case logs a check's line and fails the test when it did not hold.
func w15Case(t *testing.T, name string, ok bool, format string, args ...any) {
	t.Helper()
	detail := fmt.Sprintf(format, args...)
	t.Logf("W15 case %s/%s: ok=%t %s", t.Name(), name, ok, detail)
	if !ok {
		t.Errorf("W15 case %s/%s: %s", t.Name(), name, detail)
	}
}

// rgQuantum and rgUnitOf are the drip log's quantum (unit/16) and the unit
// of tick t.
func rgQuantum(t uint64) int64 { return int64(16 * t / rgUnit) }
func rgUnitOf(t uint64) int64  { return int64(t / rgUnit) }

// rgTick is the first tick after last that lies g quanta after it.
func rgTick(t *testing.T, last uint64, g int64) uint64 {
	t.Helper()
	for now := last + 1; now < last+2*rgUnit; now++ {
		if rgQuantum(now)-rgQuantum(last) == g {
			return now
		}
	}
	t.Fatalf("no tick after %d lies %d quanta after it", last, g)
	return 0
}

// rgPushed is a field d after a push of a gap of g quanta: the gap's unary
// code in its low bits, before the field's mask or the regrowing field's
// move to valid.
func rgPushed(d, g uint64) uint64 { return d<<(g+1) | (1<<g - 1) }

// rgGrow is a regrowing field x after a push: valid once its marker has
// left the field's bits.
func rgGrow(x uint64) uint64 {
	if x > dripMask {
		return dripV | x&dripMask
	}
	return x
}

func rgWord(d, last uint64) uint64 { return rgHigh | d<<dripShift | last }

// TestDripRegrowNext checks next0 on hand-made words, which read no filter:
// the log after an event's tick, before the mend (W4e's) and after it, for a
// valid log, a bare marker after each gap, a regrowing field whose marker
// stays, reaches bit 11 or passes it, and a log that says nothing (which an
// earlier unit behind restarts below the marker). The last touch and the rest
// of word0 (fingerprint, displaced and saturated bits) must come through as
// it was, and regrowOn picks which of the two logs each case wants.
func TestDripRegrowNext(t *testing.T) {
	f := newMinuteFilter(t, 1000)
	if f.unit != rgUnit || f.quantum(rgLast) != rgQuantum(rgLast) || f.unitOf(rgLast) != rgUnitOf(rgLast) {
		t.Fatalf("unit %d, quantum of %d %d, unit of it %d: the ticks below assume %d, %d and %d",
			f.unit, rgLast, f.quantum(rgLast), f.unitOf(rgLast), rgUnit, rgQuantum(rgLast), rgUnitOf(rgLast))
	}
	valid := uint64(dripV | 0x2b5) // a valid log
	regrowing := uint64(0x2b)      // a marker at bit 5, codes below it
	nothing := uint64(0)           // a log that says nothing
	same := func(d uint64) [2]uint64 { return [2]uint64{d, d} }
	earlier := uint64(rgLast - rgUnit - 100) // in an earlier unit than the last touch's
	behind := uint64(rgLast - 50)            // behind the last touch, in its unit
	if rgUnitOf(earlier) >= rgUnitOf(rgLast) || rgUnitOf(behind) != rgUnitOf(rgLast) {
		t.Fatalf("ticks %d and %d are not in an earlier unit and in the last touch's", earlier, behind)
	}
	tick := func(g int64) uint64 { return rgTick(t, rgLast, g) }
	// Each case: the log before, the event's tick, the log after before the
	// mend (W4e's) and after it.
	cases := []struct {
		name string
		d    uint64
		now  uint64
		out  [2]uint64 // W4e's, the mend's
	}{
		// a valid log
		{"valid-in-order", valid, tick(3), same(dripV | rgPushed(valid&dripMask, 3)&dripMask)},
		{"valid-gap-11", valid, tick(11), same(dripV | dripMask)},
		{"valid-behind-in-unit", valid, behind, same(dripV | (valid&dripMask)<<1&dripMask)},
		{"valid-earlier-unit-behind", valid, earlier, [2]uint64{0, 1}},
		// the bare marker after a gap g
		{"bare-marker-gap-0", 1, tick(0), [2]uint64{1, rgGrow(2)}},
		{"bare-marker-gap-1", 1, tick(1), [2]uint64{1, rgGrow(5)}},
		{"bare-marker-gap-5", 1, tick(5), [2]uint64{1, rgGrow(1<<6 | 31)}},
		{"bare-marker-gap-10", 1, tick(10), [2]uint64{1, dripV | (1<<10 - 1)}},
		// a regrowing field whose marker stays, reaches bit 11 exactly, passes it
		{"marker-stays-in-field", 1<<4 | 5, tick(2), [2]uint64{1<<4 | 5, 1<<7 | 5<<3 | 3}},
		{"marker-reaches-bit-11", 1<<10 | 0x155, tick(0), [2]uint64{1<<10 | 0x155, dripV | 0x2aa}},
		{"marker-passes-bit-11", 1<<9 | 0xa5, tick(2), [2]uint64{1<<9 | 0xa5, dripV | (1<<9|0xa5)<<3&dripMask | 3}},
		// a marker at bit 10 pushed by a gap of 10: no bit above the field
		{"marker-10-gap-10", 1 << 10, tick(10), [2]uint64{1 << 10, dripV | (((1<<10)<<11 | (1<<10 - 1)) & dripMask)}},
		// a regrowing field
		{"regrowing-gap-11", regrowing, tick(11), same(dripV | dripMask)},
		{"regrowing-earlier-unit-behind", regrowing, earlier, [2]uint64{0, 1}},
		{"regrowing-behind-in-unit", regrowing, behind, [2]uint64{regrowing, rgGrow(regrowing << 1)}},
		// a log that says nothing
		{"nothing-in-order", nothing, tick(3), same(0)},
		{"nothing-gap-11", nothing, tick(11), same(dripV | dripMask)},
		{"nothing-behind-in-unit", nothing, behind, same(0)},
		{"nothing-earlier-unit-behind", nothing, earlier, [2]uint64{0, 1}},
	}
	for _, c := range cases {
		w := rgWord(c.d, rgLast)
		got := f.next0(w, c.now)
		want := c.out[0]
		if regrowOn {
			want = c.out[1]
		}
		wantLast := max(c.now, uint64(rgLast))
		ok := dripOf(got) == want && got&tsMask == wantLast && got&^(tsMask|dripWord) == w&^(tsMask|dripWord)
		w15Case(t, c.name, ok, "regrow=%t log %#x -> %#x want %#x, last touch %d want %d, rest unchanged=%t",
			regrowOn, c.d, dripOf(got), want, got&tsMask, wantLast, got&^(tsMask|dripWord) == w&^(tsMask|dripWord))
	}

	// A log that says nothing, an earlier unit behind, restarts below the
	// marker; three in-order pushes then regrow it.
	w := rgWord(nothing, rgLast)
	w = f.next0(w, earlier)
	log := uint64(0)
	if regrowOn {
		log = 1
	}
	w15Case(t, "nothing-restart", dripOf(w) == log && w&tsMask == rgLast,
		"regrow=%t log %#x want %#x, last touch %d want %d", regrowOn, dripOf(w), log, w&tsMask, rgLast)
	for i, g := range []uint64{2, 0, 4} {
		last := w & tsMask
		now := rgTick(t, last, int64(g))
		w = f.next0(w, now)
		if regrowOn {
			log = rgGrow(rgPushed(log, g))
		}
		w15Case(t, fmt.Sprintf("nothing-restart-then-push-%d", i+1), dripOf(w) == log && w&tsMask == now,
			"regrow=%t gap %d log %#x want %#x, last touch %d want %d", regrowOn, g, dripOf(w), log, w&tsMask, now)
	}
}

// The sights' ticks, in newMinuteFilter's units of 2,500 ticks and quanta of
// 156.25. The races: K's last touch L0; D (Recall's T) 3 quanta later in
// L0's unit; A 4 quanta after D, in the next unit, so that D's event stays
// in the field (the zero of A's code); and a tick an earlier unit behind L0.
const (
	rgL0   = 86_600 // unit 34, quantum 554
	rgD    = 87_100 // unit 34, quantum 557
	rgA    = 87_700 // unit 35, quantum 561
	rgLate = 84_000 // unit 33, quantum 537
	rgLine = 7      // the races' key's line
)

// The logs the races' pushes leave, worked by hand (rgLayout holds them to
// rgPushed and rgGrow).
const (
	// A fresh log (valid, all ones) after D's gap of 3: three ones, the zero
	// of L0's event, the fresh log's ones above.
	rgLogD = dripV | 0x7f7
	// Then A's gap of 4: four ones, D's zero at bit 4, D's three ones, L0's
	// zero at bit 8, two ones of the cut code.
	rgLogA = dripV | 0x6ef
	// The bare marker after D's gap of 3 (0x17, the marker at bit 4) and A's
	// of 4: the marker at bit 9 = q(A) - q(L0) + 2, D's zero at bit 4.
	rgGrowA = 0x2ef
)

// rgLayout checks f's unit and the races' ticks against the constants above
// (A within 10 quanta of D, so that D's zero stays in the field; within 8 of
// L0, so that a log restarted at L0 is still regrowing after A's push), and
// the logs against the hand arithmetic.
func rgLayout(f *Filter) (bool, string) {
	ticks := []struct {
		t    uint64
		q, u int64
	}{{rgL0, 554, 34}, {rgD, 557, 34}, {rgA, 561, 35}, {rgLate, 537, 33}}
	ok := f.unit == rgUnit
	for _, c := range ticks {
		ok = ok && f.quantum(c.t) == c.q && f.unitOf(c.t) == c.u && rgQuantum(c.t) == c.q
	}
	ok = ok && f.quantum(rgA)-f.quantum(rgD) <= 10 && f.quantum(rgA)-f.quantum(rgL0) <= 8
	ok = ok && rgLogD == dripV|rgPushed(dripMask, 3)&dripMask &&
		rgLogA == dripV|rgPushed(rgLogD&dripMask, 4)&dripMask &&
		rgGrowA == rgGrow(rgPushed(rgGrow(rgPushed(1, 3)), 4))
	return ok, fmt.Sprintf("unit %d, quanta %d %d %d %d, units %d %d %d %d", f.unit,
		f.quantum(rgL0), f.quantum(rgD), f.quantum(rgA), f.quantum(rgLate),
		f.unitOf(rgL0), f.unitOf(rgD), f.unitOf(rgA), f.unitOf(rgLate))
}

// rgWords loads slot i's two words.
func rgWords(f *Filter, i int) (uint64, uint64) {
	return atomic.LoadUint64(&f.words[i]), atomic.LoadUint64(&f.words[i+1])
}

// The answers a race compares: Count, Upper and the flags at A's tick and
// later, at windows from 100 ms to the horizon.
var (
	rgAts     = []uint64{rgA, rgA + 1_000, rgA + 10*rgUnit}
	rgWindows = []uint64{100, 250, 1_000, 2_500, 5_000, 15_000, 60_000}
)

func rgAnswers(f *Filter, h uint64) []Result {
	var out []Result
	for _, at := range rgAts {
		for _, w := range rgWindows {
			out = append(out, f.CountAt(h, w, at))
		}
	}
	return out
}

// rgAnswersCase logs a race's answers check. Without gap every answer must
// equal the sequential order's. With gap (tfdrip, where W4e's library leaves
// the raced log valid and holding D's event, beside the sequential order's
// dead log) it checks the worked answer at A's tick and 100 ms. The raced
// log places D's event at quantum 557, before the window, and spreads D's
// count, in unit 35's bucket 0, below the log's bound (quantum 553's start),
// so at the bucket's start, before the window too: A's event alone, Count 1.
// The dead log leaves the register: bucket 0 (A and D, no onset), cut at
// 87,600: 1 + (87,700-87,600)/(87,700-87,500) = 1.5, Count 2.
func rgAnswersCase(t *testing.T, raced, seq []Result, gap bool) {
	t.Helper()
	diff, first := 0, -1
	for x := range raced {
		if x >= len(seq) || raced[x] != seq[x] {
			diff++
			if first < 0 {
				first = x
			}
		}
	}
	where := ""
	if first >= 0 && first < len(seq) {
		where = fmt.Sprintf("; first at %d, %d ms: raced %+v, sequential %+v",
			rgAts[first/len(rgWindows)], rgWindows[first%len(rgWindows)], raced[first], seq[first])
	}
	if gap {
		w15Case(t, "answers", raced[0].Count == 1 && seq[0].Count == 2,
			"the gap at %d, %d ms: raced Count %d want 1, sequential %d want 2; %d of %d answers differ%s",
			rgAts[0], rgWindows[0], raced[0].Count, seq[0].Count, diff, len(raced), where)
		return
	}
	w15Case(t, "answers", diff == 0 && len(raced) == len(seq), "%d of %d answers differ%s", diff, len(raced), where)
}

// TestDripRegrowSight: a log dies and, under tfregrow, regrows. K is touched
// at 86,000 (unit 34, quantum 550), then an earlier unit behind (84,000): the
// log dies, the field 1 under tfregrow (the bare marker), 0 under tfdrip
// (says nothing). Six touches follow at gaps of one quantum in the same unit
// (quanta 551 to 556). Under tfregrow each pushes a code of one below the
// marker, which reaches bit 10 at the fifth and leaves the field at the
// sixth, where the log is valid with the field 0x555, the field of R, a key
// given the same deliveries in order; under tfdrip the log stays dead. The
// last touch, 86,880, is 5 ticks into its quantum, so that K's Count over
// 250 ms there tells the regrown log from the register alone. The window
// (86,630 to 86,880) holds logged events only: the event at the last touch,
// quantum 555 whole and 88.75 of quantum 554's 156.25 ticks; the buckets'
// other events lie before quantum 551, the log's bound: 2.568, Count 3, for
// R and for K regrown, which must be equal. Upper differs by one (the late
// event sits in K's bucket 0, in R's bucket 1) and is not compared. K's dead
// log (tfdrip) leaves the register: its 8 events in bucket 0 (no onset: the
// late count cleared it) spread from the unit's start, 1 + 7 x 250/1,880 =
// 1.93, Count 2 against R's 3: the dead log's loss, which the mend takes
// back.
func TestDripRegrowSight(t *testing.T) {
	ticks := [6]uint64{86_100, 86_300, 86_500, 86_600, 86_800, 86_880} // quanta 551 to 556
	const tL = 86_000
	f := newMinuteFilter(t, 1000)
	k := keyAt(f, rgLine, twoLineFPs(f, rgLine, 0x6600, 1)[0], 0x321)
	r := keyAt(f, 9, twoLineFPs(f, 9, 0x6700, 1)[0], 0x322)
	ok := f.unit == rgUnit && f.quantum(tL) == 550 && f.unitOf(tL) == 34 && f.quantum(rgLate) == 537 && f.unitOf(rgLate) == 33
	for n, tk := range ticks {
		ok = ok && f.quantum(tk) == int64(551+n) && f.unitOf(tk) == 34
	}
	f.TouchAt(k, 0, tL)
	f.TouchAt(k, 0, rgLate) // an earlier unit behind the last touch: the log dies
	ks := slotsOf(f, k)
	ok = ok && len(ks) == 1
	w15Case(t, "layout", ok, "unit %d, quanta %d and %d, K in %v", f.unit, f.quantum(tL), f.quantum(rgLate), ks)
	if !ok {
		t.FailNow()
	}
	i := ks[0]
	w0, _ := rgWords(f, i)
	log := uint64(0)
	if regrowOn {
		log = 1
	}
	w15Case(t, "dead", dripOf(w0) == log && w0&tsMask == tL,
		"regrow=%t log %#x want %#x, last touch %d want %d", regrowOn, dripOf(w0), log, w0&tsMask, tL)
	for n, tk := range ticks {
		f.TouchAt(k, 0, tk)
		if regrowOn {
			log = rgGrow(rgPushed(log, 1)) // a code of one below the marker
		}
		w0, _ = rgWords(f, i)
		w15Case(t, fmt.Sprintf("push-%d", n+1), dripOf(w0) == log && w0&tsMask == tk,
			"regrow=%t log %#x want %#x (valid %t), last touch %d want %d", regrowOn, dripOf(w0), log, log&dripV != 0, w0&tsMask, tk)
	}

	// R: the same deliveries in order. Its touch at 86,000 is 13 quanta
	// after its first, so its log is all ones there again, and the six codes
	// of one leave 0x555.
	f.TouchAt(r, 0, rgLate)
	f.TouchAt(r, 0, tL)
	for _, tk := range ticks {
		f.TouchAt(r, 0, tk)
	}
	last := ticks[len(ticks)-1]
	rs := slotsOf(f, r)
	var r0 uint64
	if len(rs) == 1 {
		r0, _ = rgWords(f, rs[0])
	}
	same := dripOf(w0) == dripOf(r0)
	if !regrowOn {
		same = dripOf(w0) == 0 // still dead
	}
	w15Case(t, "in-order", same && dripOf(r0) == dripV|0x555 && r0&tsMask == last && w0&tsMask == last,
		"regrow=%t K's log %#x, R's %#x want %#x (R in %v), last touches %d and %d want %d",
		regrowOn, dripOf(w0), dripOf(r0), dripV|0x555, rs, w0&tsMask, r0&tsMask, last)
	kc, rc := f.CountAt(k, 250, last), f.CountAt(r, 250, last)
	wantK, wantR := 3, 3 // worked above: K regrown and R read the same logged events
	if !regrowOn {
		wantK = 2 // K's dead log leaves the register alone
	}
	w15Case(t, "count", kc.Count == wantK && rc.Count == wantR,
		"regrow=%t at %d over 250 ms: K's Count %d want %d, R's %d want %d (K %+v, R %+v)",
		regrowOn, last, kc.Count, wantK, rc.Count, wantR, kc, rc)
}

// TestDripRegrowRace: the race W4b's dripForget mends, with the cut now made
// with the count. K, a register key, is touched by D in its last touch's
// unit; in D's count (testHookBumping, on its first call) a touch A in the
// next unit realigns K, so that D's event stays in the field (the zero of
// A's code) and D's count, failing on A's word1, is retried with ref at A's
// tick and lands at A's unit. The raced slot's words and answers must equal
// the sequential order's (A, then D an earlier unit behind), as
// TestSlotUnitRaces requires, and the log must be the bare marker under
// tfregrow (the cut came with the count), nothing under tfdrip (W4e's kill,
// dripForget's in the race, next0's in the sequential order). Run on
// newMinuteFilter's plain paths (under ConstantTime D would hold its stripe
// and A's touch inside the hook would wait for it), under realignModes (A's
// realign, and the cut, by CAS2 and by the hold). Variants:
//   - valid: K's log valid (both builds);
//   - regrowing: K's log restarted at L0 by a touch an earlier unit behind,
//     q(A) - q(L0) = 7 <= 8, so that after A's push the marker sits at bit 9
//     and the log is still regrowing (tfregrow; tfdrip has none);
//   - promote: inside the hook A and 30 more touches at A's tick fill bucket
//     0 (31 events), so that D's retried count overflows and promotes K
//     (promote's cut, both builds). The 30 gap-0 pushes shift D's event out
//     of the field, but the log stays valid (dripV|0), and must still be cut.
//
// Without bump's cut the valid and regrowing logs keep D's event beside its
// count at unit 35; without promote's the promoted log stays dripV|0.
func TestDripRegrowRace(t *testing.T) {
	for _, v := range []string{"valid", "regrowing", "promote"} {
		t.Run(v, func(t *testing.T) {
			if v == "regrowing" && !regrowOn {
				t.Skip("tfdrip alone has no regrowing log")
			}
			realignModes(t, func(t *testing.T) { dripRegrowRace(t, v) })
		})
	}
}

// rgRaceKey: a filter and K, a register key touched at L0 and, with late,
// an earlier unit behind it (which restarts K's log); and K's slots.
func rgRaceKey(t *testing.T, late bool) (*Filter, uint64, []int) {
	t.Helper()
	f := newMinuteFilter(t, 1000)
	k := keyAt(f, rgLine, twoLineFPs(f, rgLine, 0x6600, 1)[0], 0x321)
	f.TouchAt(k, 0, rgL0)
	if late {
		f.TouchAt(k, 0, rgLate)
	}
	return f, k, slotsOf(f, k)
}

func dripRegrowRace(t *testing.T, variant string) {
	late, fill := variant == "regrowing", variant == "promote"
	// The sequential order, on a filter of its own, before any hook is armed
	// (the hooks are the package's): A, A's 30 more touches (promote), D.
	ref, k, rs := rgRaceKey(t, late)
	ref.TouchAt(k, 0, rgA)
	if fill {
		for range 30 {
			ref.TouchAt(k, 0, rgA)
		}
	}
	ref.TouchAt(k, 0, rgD)
	var sw0, sw1 uint64
	if len(rs) == 1 {
		sw0, sw1 = rgWords(ref, rs[0])
	}
	seq := rgAnswers(ref, k)

	f, _, sl := rgRaceKey(t, late)
	lok, ld := rgLayout(f)
	ok := lok && len(sl) == 1 && len(rs) == 1 && sl[0] == rs[0]
	w15Case(t, "layout", ok, "%s; K in %v, sequential %v", ld, sl, rs)
	if !ok {
		t.FailNow()
	}
	i := sl[0]
	if late {
		w, _ := rgWords(f, i)
		w15Case(t, "restart", dripOf(w) == 1 && w&tsMask == rgL0,
			"after the touch an earlier unit behind: log %#x want the bare marker 1, last touch %d want %d",
			dripOf(w), w&tsMask, rgL0)
	}

	var calls atomic.Int32
	var retryLast atomic.Uint64
	var aCalls, fCalls int32
	var aW0, fW0, fW1, fPromoted uint64
	testHookBumping = func(j int) {
		if j != i {
			return
		}
		if calls.Add(1) != 1 { // D's retried count, or (promote) the 30 touches' counts
			retryLast.Store(atomic.LoadUint64(&f.words[i]) & tsMask)
			return
		}
		f.TouchAt(k, 0, rgA) // A: realigns K into unit 35 (no count of its own through bump)
		aCalls, aW0 = calls.Load(), atomic.LoadUint64(&f.words[i])
		if fill {
			for range 30 {
				f.TouchAt(k, 0, rgA)
			}
			fW0, fW1 = rgWords(f, i)
			fCalls, fPromoted = calls.Load(), f.Promoted()
		}
	}
	t.Cleanup(func() { testHookBumping = nil })
	f.TouchAt(k, 0, rgD) // D
	testHookBumping = nil

	wantA := uint64(rgLogA)
	if late {
		wantA = rgGrowA
	}
	w15Case(t, "inhook", aCalls == 1 && aW0&tsMask == rgA && dripOf(aW0) == wantA,
		"after A's touch: hook calls %d want 1, last touch %d want %d, log %#x want %#x (D's zero at bit 4; the field's top bit %d)",
		aCalls, aW0&tsMask, rgA, dripOf(aW0), wantA, bits.Len64(dripOf(aW0)&dripMask)-1)
	w0, w1 := rgWords(f, i)
	if fill {
		b0 := fW1 & (1<<bucketBits0 - 1)
		w15Case(t, "filled", fCalls == 31 && fW1>>tagShift == tag(k) && !isHot(fW1) && b0 == satPerUnit &&
			fW0&tsMask == rgA && dripOf(fW0) == dripV && fPromoted == 0,
			"after A and 30 more: hook calls %d want 31, word1 %#x (bucket 0 %d want %d, hot %t), log %#x want %#x (valid, field 0), last touch %d, promoted %d want 0",
			fCalls, fW1, b0, satPerUnit, isHot(fW1), dripOf(fW0), dripV, fW0&tsMask, fPromoted)
		w15Case(t, "promoted", calls.Load() == 31 && f.Promoted() == 1 && isHot(w1) && w1>>tagShift == tag(k),
			"after D: hook calls %d want 31 (the retried count promotes before the hook), promoted %d want 1, word1 %#x hot %t",
			calls.Load(), f.Promoted(), w1, isHot(w1))
	} else {
		w15Case(t, "retried", calls.Load() == 2 && retryLast.Load() == rgA,
			"hook calls %d want 2, last touch at the retry %d want A's %d", calls.Load(), retryLast.Load(), rgA)
	}
	fs := slotsOf(f, k)
	w15Case(t, "words", len(fs) == 1 && fs[0] == i && w0 == sw0 && w1 == sw1,
		"K in %v, raced %#x %#x, sequential %#x %#x", fs, w0, w1, sw0, sw1)
	wantLog := uint64(0) // W4e: dripForget makes the raced log say nothing, as next0 does the sequential one
	if regrowOn {
		wantLog = 1 // the bare marker: the cut came with D's count
	}
	w15Case(t, "log", dripOf(w0) == wantLog && w0&tsMask == rgA,
		"regrow=%t log %#x want %#x, last touch %d want %d", regrowOn, dripOf(w0), wantLog, w0&tsMask, rgA)
	rgAnswersCase(t, rgAnswers(f, k), seq, false)
}

// TestDripRegrowMoved: the first gap's sight. The valid race above, and in
// testHookBumped (after D's count, word1 stored, before the touch returns)
// an insert of N, which moves K's slot to K's other line with the tree's own
// code (claimAt's relocate). The layout is TestCountThenMoveCountsOnce's:
// N's two lines full and K's other line empty, K first in N's first line,
// so that relocate picks it (testHookPicked); the filler keys live at A's
// tick. N, the slot's new occupant, is of another tag, so that bump's check
// after a CAS of word1 (strayed) does not count D again. The key's words at
// its new slot and its answers must equal the sequential order's (A, D an
// earlier unit behind, the same insert). Under tfdrip it asserts the gap as
// W4e's library has it: dripForget finds N's word0 and returns, and the copy
// keeps D's event, valid, beside the sequential order's dead log. Under
// tfregrow the count and the cut go in by one atomic step, so the copy
// carries both; without bump's cut it carries the count with D's event.
func TestDripRegrowMoved(t *testing.T) { realignModes(t, dripRegrowMoved) }

// rgMovedLayout: TestCountThenMoveCountsOnce's layout at the races' ticks.
// K first in line rgLine (p); 7 filler keys, two events each at L0, fill
// N's lines p and b; K's other line a stays empty; N is not yet in.
func rgMovedLayout(t *testing.T) (f *Filter, k, n, a uint64, ok bool, detail string) {
	t.Helper()
	f = newMinuteFilter(t, 1000)
	const p = rgLine
	fk := twoLineFPs(f, p, 0x7100, 1)[0]
	a = f.alt(p, fk)
	var fn uint64
	for _, c := range twoLineFPs(f, p, 0x7200, 64) {
		if f.alt(p, c) != a {
			fn = c
			break
		}
	}
	b := f.alt(p, fn)
	k = keyAt(f, p, fk, 0x5a5)
	f.TouchAt(k, 0, rgL0)
	for j, l := range []uint64{p, p, p, b, b, b, b} {
		h := keyAt(f, l, 0x7300+uint64(j), 0x100+uint64(j))
		f.TouchAt(h, 0, rgL0)
		f.TouchAt(h, 0, rgL0)
	}
	n = keyAt(f, p, fn, 0x5a6)
	ks, ns := slotsOf(f, k), slotsOf(f, n)
	empty := 0
	for s := 0; s < wordsPerLine; s += 2 {
		if atomic.LoadUint64(&f.words[int(a)*wordsPerLine+s]) == 0 {
			empty++
		}
	}
	ok = fn != 0 && b != a && b != p && len(ks) == 1 && ks[0] == p*wordsPerLine && len(ns) == 0 &&
		f.Occupancy(rgL0) == 8 && empty == slotsPerLine
	return f, k, n, a, ok, fmt.Sprintf("lines p %d a %d b %d, K in %v, N in %v, occupancy %d, line a's empty slots %d",
		p, a, b, ks, ns, f.Occupancy(rgL0), empty)
}

func dripRegrowMoved(t *testing.T) {
	// The sequential order, before any hook is armed.
	ref, k, n, a, rok, _ := rgMovedLayout(t)
	ref.TouchAt(k, 0, rgA)
	ref.TouchAt(k, 0, rgD)
	ref.TouchAt(n, 0, rgA) // N's insert moves K to line a
	rk := slotsOf(ref, k)
	sj := -1
	var sw0, sw1 uint64
	if len(rk) == 1 {
		sj = rk[0]
		sw0, sw1 = rgWords(ref, sj)
	}
	seq := rgAnswers(ref, k)

	f, _, _, _, fok, fd := rgMovedLayout(t)
	lok, ld := rgLayout(f)
	ok := lok && rok && fok && sj >= 0 && uint64(sj/wordsPerLine) == a
	w15Case(t, "layout", ok, "%s; %s; sequential K moved to %v", ld, fd, rk)
	if !ok {
		t.FailNow()
	}
	i := rgLine * wordsPerLine
	var bumping, bumped, picks atomic.Int32
	var retryLast atomic.Uint64
	var firstPick atomic.Int64
	firstPick.Store(-1)
	var aCalls int32
	var aW0 uint64
	var sn, sk []int
	testHookPicked = func(j int) {
		if picks.Add(1) == 1 {
			firstPick.Store(int64(j))
		}
	}
	testHookBumping = func(j int) {
		if j != i {
			return
		}
		if bumping.Add(1) != 1 { // D's retried count
			retryLast.Store(atomic.LoadUint64(&f.words[i]) & tsMask)
			return
		}
		f.TouchAt(k, 0, rgA) // A: realigns K into unit 35
		aCalls, aW0 = bumping.Load(), atomic.LoadUint64(&f.words[i])
	}
	testHookBumped = func(j int) {
		if j != i || bumped.Add(1) != 1 {
			return
		}
		f.TouchAt(n, 0, rgA) // N's insert: relocate moves K to line a, and N takes slot i
		sn, sk = slotsOf(f, n), slotsOf(f, k)
	}
	t.Cleanup(func() { testHookPicked, testHookBumping, testHookBumped = nil, nil, nil })
	f.TouchAt(k, 0, rgD) // D
	testHookPicked, testHookBumping, testHookBumped = nil, nil, nil

	w15Case(t, "inhook", aCalls == 1 && aW0&tsMask == rgA && dripOf(aW0) == rgLogA,
		"after A's touch: hook calls %d want 1, last touch %d want %d, log %#x want %#x (D's zero at bit 4)",
		aCalls, aW0&tsMask, rgA, dripOf(aW0), rgLogA)
	w15Case(t, "retried", bumping.Load() == 2 && retryLast.Load() == rgA,
		"hook calls %d want 2, last touch at the retry %d want A's %d", bumping.Load(), retryLast.Load(), rgA)
	w15Case(t, "picked", picks.Load() == 1 && firstPick.Load() == int64(i),
		"relocate picked %d times want 1, first slot %d want K's %d", picks.Load(), firstPick.Load(), i)
	w15Case(t, "moved", bumped.Load() == 1 && len(sn) == 1 && sn[0] == i && len(sk) == 1 && uint64(sk[0]/wordsPerLine) == a,
		"after D's count: hook acted %d times want 1, N in %v want [%d], K in %v want a slot of line %d",
		bumped.Load(), sn, i, sk, a)
	ks := slotsOf(f, k)
	kj := -1
	var w0, w1 uint64
	if len(ks) == 1 {
		kj = ks[0]
		w0, w1 = rgWords(f, kj)
	}
	logs := dripOf(w0) == dripOf(sw0)
	if !regrowOn {
		logs = dripOf(w0) == rgLogA && dripOf(sw0) == 0 // the gap: the copy keeps D's event, valid, beside a dead log
	}
	w15Case(t, "words", kj >= 0 && kj == sj && w0&^dripWord == sw0&^dripWord && w1 == sw1 && logs,
		"regrow=%t K at %d, sequential at %d; raced %#x %#x (log %#x), sequential %#x %#x (log %#x)",
		regrowOn, kj, sj, w0, w1, dripOf(w0), sw0, sw1, dripOf(sw0))
	wantLog := uint64(rgLogA) // W4e: the copy keeps D's event
	if regrowOn {
		wantLog = 1 // the copy carries the cut with the count
	}
	w15Case(t, "log", kj >= 0 && dripOf(w0) == wantLog && w0&tsMask == rgA,
		"regrow=%t the copy's log %#x want %#x, last touch %d want %d", regrowOn, dripOf(w0), wantLog, w0&tsMask, rgA)
	rgAnswersCase(t, rgAnswers(f, k), seq, !regrowOn)
}

// TestDripRegrowRecall: the second gap's sight. K, a register key, and a
// touch T in its last touch's unit; in T's count (testHookBumping, on its
// first call) a touch A, 4 quanta after T, moves K into the next unit, and
// an insert of N, of another tag, evicts K to the stash with the tree's own
// eviction (TestCountAcrossSameTagHandOver's layout: two lines, 8 slots).
// T's count then fails, T looks again, and miss recalls K through its W4d
// branch (pushed, T's tick behind the recalled last touch), counts T at A's
// unit and installs K, evicting the lightest key, N with one event. The
// other keys carry 4 events, so that in the sequential order (A, T an
// earlier unit behind, N's insert) the eviction takes K (3 events), not a
// tie broken by age. K's state as f.read gives it (the table in the race,
// the stash in the sequential order) must be equal field by field (last
// touch, the log's 12 bits, word1, the saturated bit; the raw words could
// differ in the displaced bit and the slot), and its answers equal. Under
// tfdrip it asserts the gap: the installed log keeps T's event at its own
// quantum. Under tfregrow the W4d branch's cut and next0's restart leave the
// same field, so the path's preconditions are checked too: T's push in
// word0 inside the hook, K evicted by N's insert, testHookVictim's two
// calls, N evicted by T's install and Restored rising by one. Without
// miss's cut the installed log keeps T's event. Plain mode.
func TestDripRegrowRecall(t *testing.T) {
	// The sequential order, before any hook is armed.
	ref, k, n, rok, _ := rgRecallLayout(t)
	ref.TouchAt(k, 0, rgA)
	ref.TouchAt(k, 0, rgD) // T, an earlier unit behind A
	ref.TouchAt(n, 0, rgA) // N's insert evicts K (3 events)
	sw0, sw1, ssrc := ref.read(k, rgA, -1)
	seq := rgAnswers(ref, k)

	f, _, _, fok, fd := rgRecallLayout(t)
	lok, ld := rgLayout(f)
	ks := slotsOf(f, k)
	ok := lok && rok && fok && len(ks) == 1
	w15Case(t, "layout", ok, "%s; %s", ld, fd)
	if !ok {
		t.FailNow()
	}
	i := ks[0]
	var bumping, victims atomic.Int32
	var hw0, hs0, evN, evHook uint64
	var hsrc int
	var vicN int32
	var hk, hn []int
	testHookVictim = func() { victims.Add(1) }
	testHookBumping = func(j int) {
		if j != i || bumping.Add(1) != 1 {
			return
		}
		hw0 = atomic.LoadUint64(&f.words[i]) // T's push
		f.TouchAt(k, 0, rgA)                 // A: realigns K into unit 35
		e0 := f.Evictions()
		f.TouchAt(n, 0, rgA) // N's insert evicts K, the lightest (2 events)
		evN, vicN = f.Evictions()-e0, victims.Load()
		hk, hn = slotsOf(f, k), slotsOf(f, n)
		hs0, _, hsrc = f.read(k, rgA, -1)
		evHook = f.Evictions()
	}
	t.Cleanup(func() { testHookVictim, testHookBumping = nil, nil })
	r0 := f.Restored()
	f.TouchAt(k, 0, rgD) // T
	testHookVictim, testHookBumping = nil, nil

	w15Case(t, "pushed", bumping.Load() == 1 && hw0&tsMask == rgD && dripOf(hw0) == rgLogD,
		"hook calls %d want 1; in it word0's last touch %d want T's %d, log %#x want %#x (T's push)",
		bumping.Load(), hw0&tsMask, rgD, dripOf(hw0), rgLogD)
	w15Case(t, "evicted", evN == 1 && vicN == 1 && len(hk) == 0 && len(hn) == 1 &&
		hsrc == srcStash && hs0&tsMask == rgA && dripOf(hs0) == rgLogA,
		"N's insert: evictions +%d want +1, victims %d want 1, K in %v want none, N in %v; K read from %d want the stash (%d), last touch %d want %d, log %#x want %#x (A's push, T's zero at bit 4)",
		evN, vicN, hk, hn, hsrc, srcStash, hs0&tsMask, rgA, dripOf(hs0), rgLogA)
	w15Case(t, "victim", victims.Load() == 2, "testHookVictim calls %d want 2 (N's insert, T's install)", victims.Load())
	fk, fn := slotsOf(f, k), slotsOf(f, n)
	w15Case(t, "restored", f.Evictions()-evHook == 1 && f.Restored()-r0 == 1 && len(fk) == 1 && len(fn) == 0,
		"T's look again: evictions +%d want +1 (N), restored +%d want +1; K in %v, N in %v",
		f.Evictions()-evHook, f.Restored()-r0, fk, fn)
	rw0, rw1, rsrc := f.read(k, rgA, -1)
	logs := dripOf(rw0) == dripOf(sw0)
	if !regrowOn {
		logs = dripOf(rw0) == rgLogA && dripOf(sw0) == 0 // the gap: the installed log keeps T's event at its quantum
	}
	w15Case(t, "state", rsrc == srcTable && ssrc == srcStash && rw0&tsMask == sw0&tsMask && rw0&satBit == sw0&satBit &&
		rw1 == sw1 && logs,
		"regrow=%t raced from %d (table %d): last touch %d, log %#x, word1 %#x, saturated %t; sequential from %d (stash %d): %d, %#x, %#x, %t",
		regrowOn, rsrc, srcTable, rw0&tsMask, dripOf(rw0), rw1, rw0&satBit != 0, ssrc, srcStash, sw0&tsMask, dripOf(sw0), sw1, sw0&satBit != 0)
	wantLog := uint64(rgLogA) // W4e: the installed log keeps T's event
	if regrowOn {
		wantLog = 1 // the W4d branch's cut
	}
	w15Case(t, "log", dripOf(rw0) == wantLog && rw0&tsMask == rgA,
		"regrow=%t log %#x want %#x, last touch %d want %d", regrowOn, dripOf(rw0), wantLog, rw0&tsMask, rgA)
	rgAnswersCase(t, rgAnswers(f, k), seq, !regrowOn)
}

// rgRecallLayout: TestCountAcrossSameTagHandOver's layout at the races'
// ticks: two lines, whose 8 slots 7 filler keys with 4 events each at L0
// and K, in line 1, with one fill; N, of another tag, is not yet in.
func rgRecallLayout(t *testing.T) (f *Filter, k, n uint64, ok bool, detail string) {
	t.Helper()
	f = newMinuteFilter(t, 4)
	fps := twoLineFPs(f, 0, 0x1100, 9)
	for j := range 7 {
		h := keyAt(f, uint64(j%2), fps[j], 0x100+uint64(j))
		for range 4 {
			f.TouchAt(h, 0, rgL0)
		}
	}
	k, n = keyAt(f, 1, fps[7], 0x5a5), keyAt(f, 0, fps[8], 0x5a6)
	f.TouchAt(k, 0, rgL0)
	ks, ns := slotsOf(f, k), slotsOf(f, n)
	ok = f.lines == 2 && f.Occupancy(rgL0) == 8 && len(ks) == 1 && ks[0]/wordsPerLine == 1 && len(ns) == 0
	return f, k, n, ok, fmt.Sprintf("lines %d, occupancy %d, K in %v, N in %v", f.lines, f.Occupancy(rgL0), ks, ns)
}
