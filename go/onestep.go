package temporalfilter

import (
	"sync/atomic"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

// testNoOneStep turns the one-step repeat off (tests: the twin in
// TestOneStepMatchesTouch).
var testNoOneStep bool

// testHookOneStep runs after oneStep's loads, before its swap (tests).
var testHookOneStep func()

// oneStep counts a repeat of the key in slot i within the tick of its last
// touch, when all of the register's events are in its newest bucket and the
// bucket can take one more. One 16-byte swap stores word0 as next0 moves it
// (the drip log's push) and word1 + 1, where today's path swaps word0, then
// word1 (bump), then reads the count back (estimateAt). Where next0 leaves
// word0 as it is (a log whose field has emptied), the swap writes word0 back
// as it was, in place of today's one 8-byte swap of word1 and the same read
// (S6). Drip builds only. The answer is today's: the count is
// the newest bucket's, which a window of a unit or more holds whole. Not for
// a hot entry (word1 points to it), a saturated key, or a drip log that
// isn't valid (next0 would restart or regrow it); not without a 16-byte
// swap. A swap that fails leaves the touch to today's path. pt (lab/sw W13)
// tallies the push as today's table path does. w0 is the slot's word0 as
// touch's count path loaded it, its fingerprint checked: touch calls only
// when its last touch is this tick, so a touch the one-step can't count
// pays no call. A slot that no longer holds w0 fails the swap.
func (f *Filter) oneStep(i int, w0, tg, window, now uint64, wantCount bool, pt *pushTally) (Result, bool) {
	if !dripOn || !cpu.HasCAS2 || testNoOneStep || min(window, f.horizon) < f.unit { // the call's own terms first: no loads
		return Result{}, false
	}
	w := f.words[i : i+2 : i+2]
	w1 := atomic.LoadUint64(&w[1])
	c := w1 & regMask
	if w1>>tagShift != tg || isHot(w1) || w0&tsMask != now || w0&satBit != 0 ||
		c == 0 || c >= satPerUnit-1 || dripOf(w0)&dripV == 0 {
		return Result{}, false
	}
	n0 := f.next0(w0, now)
	if testHookOneStep != nil {
		testHookOneStep()
	}
	if !cpu.CAS2(&w[0], w0, w1, n0, w1+1) {
		return Result{}, false
	}
	if tpCount {
		tpInc(tpOneStep)
	}
	if pushOn {
		pt.table(false, n0 == w0, now, now, false)
	}
	if !wantCount {
		return Result{Seen: true}, true
	}
	return Result{Count: int(c) + 1, Upper: int(c) + 1, Seen: true}, true
}
