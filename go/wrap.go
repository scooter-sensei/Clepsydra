package temporalfilter

import (
	"math/bits"
	"sync/atomic"
)

// The wrapped last touch (lab/sw-2026-11, arm W5b; with the build tag
// tfdrip). A slot keeps only tsBits of its last touch, and a reader decodes
// them against its own tick (lastOf), which is right while the two are less
// than 2^(tsBits-1) apart. A live tick is at most a horizon old; a dead one
// must be cleared before it is 2^(tsBits-1) old, or it reads as a recent
// one. So every stored tick (the table's, the stash's, the wait room's) is
// visited, and cleared if expired, on a deadline:
//
//   - the decay cursor never skips ahead under the wrap: each step sweeps the
//     lines it passes, with the stash's and the wait room's sets that map to
//     them, and the cursor never passes the clock's target, so every line in
//     the cursor's last lap was visited at or after (c - lines) * H / lines
//     (doneAt);
//   - a step that finds doneAt more than keepBound/2 behind sweeps 64 lines
//     instead of its budget;
//   - a call that finds doneAt more than keepBound behind its tick (an idle
//     filter's first call) sweeps everything first (catchUp), reading the
//     stored ticks against the middle of the span they can hold, and puts
//     the cursor a lap ahead of the clock.
//
// Callers' clocks must stay within keepBound of each other, and Horizon at
// most keepBound. Buzz entries keep a copy of word0 and are not swept: one
// answers only while its slot's words match it, so a stale one can hold a
// way but never decide a refusal.

// keepBound is the deadline: 2^31 ticks with tfdrip's 34 bits (35.8 minutes
// at 1 µs).
const keepBound = 1 << (tsBits - 3)

// keepUp (the wrap only) catches the sweep up before a call reads anything,
// if the filter has been idle toward the deadline, and keeps lastNow near
// the callers' clocks.
func (f *Filter) keepUp(now uint64) {
	if !wrapOn {
		return
	}
	if now > f.doneAt.Load()+keepBound {
		f.catchUp(now)
	}
	if now > f.lastNow.Load()+keepBound/8 {
		f.lastNow.Store(now)
	}
}

// catchUp sweeps every line and every stash and wait-room set at now, then
// sets the cursor a lap ahead of the clock's target, so doneAt reads now.
func (f *Filter) catchUp(now uint64) {
	f.catchMu.Lock()
	defer f.catchMu.Unlock()
	done := f.doneAt.Load()
	if now <= done+keepBound {
		return
	}
	// Every stored tick lies in [done - Horizon, done + keepBound]: visited
	// live at or after done, or written since by a call that did not catch
	// up (its tick at most done + keepBound). Read them against the middle.
	ref := done + keepBound/2
	for l := range f.lines {
		f.sweepLineRef(l, now, ref)
		f.sweepSetsAt(l, now, ref)
	}
	var target uint64
	if hi, lo := bits.Mul64(now, f.lines); hi < f.horizon {
		target, _ = bits.Div64(hi, lo, f.horizon)
	}
	for c := f.cursor.Load(); c < target+f.lines && !f.cursor.CompareAndSwap(c, target+f.lines); c = f.cursor.Load() {
	}
	casMax(&f.doneAt, now)
	f.lastNow.Store(now)
}

// noteDone records the bound a cursor at c implies: every line of its last
// lap was visited at or after (c - lines) * H / lines.
func (f *Filter) noteDone(c uint64) {
	if c <= f.lines {
		return
	}
	hi, lo := bits.Mul64(c-f.lines, f.horizon)
	if hi >= f.lines {
		return
	}
	d, _ := bits.Div64(hi, lo, f.lines)
	casMax(&f.doneAt, d)
}

// sweepSetsAt sweeps the stash's and the wait room's sets that map to line
// l (each set once a lap).
func (f *Filter) sweepSetsAt(l, now, ref uint64) {
	for _, p := range [2]*stashTable{f.stash.Load(), f.room.Load()} {
		if p == nil {
			continue
		}
		for s := l * p.n / f.lines; s < (l+1)*p.n/f.lines; s++ {
			f.sweepSet(p, s, now, ref)
		}
	}
}

// sweepSet clears set s of table p's expired entries (but one being
// committed to the table).
func (f *Filter) sweepSet(p *stashTable, s, now, ref uint64) {
	mu := &p.mu[s%stashStripes]
	mu.Lock()
	for i := s * stashWays; i < (s+1)*stashWays; i++ {
		if e := &p.e[i]; e.id != 0 && e.w1>>tagShift != tagBusy && age(now, lastOf(e.w0, ref)) > f.horizon {
			f.stashWrite(p, e, stashEntry{})
		}
	}
	mu.Unlock()
}

func casMax(a *atomic.Uint64, v uint64) {
	for {
		x := a.Load()
		if x >= v || a.CompareAndSwap(x, v) {
			return
		}
	}
}
