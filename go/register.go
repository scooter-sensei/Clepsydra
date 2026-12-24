package temporalfilter

import (
	"math/bits"
	"runtime"
	"sync/atomic"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

// Velocity register: 7 counters packed into the low 48 bits of word1.
//
// In units of u = Horizon/unitsPerHorizon, with U the current unit index,
// bucket j covers [b_j, b_{j-1}) where b_{-1} = +inf, b_0 = U and, for j >= 1,
//
//	b_j = floor(U / s_j) * s_j - m_j     (s_j a power of two, nondecreasing)
//
// Every boundary is a multiple of its own s_j and moves only when U crosses
// one, so as U advances each old bucket lands whole inside one new bucket.
// Advancing any distance is therefore a single re-bucketing pass keyed by
// each old bucket's start: no per-tick work and no sweep. Widths grow with
// age (fine resolution near now) and then stay flat so long windows keep
// their resolution. Counter widths grow with bucket width.
const (
	nBuckets        = 7
	unitsPerHorizon = geomUnits
	regMask         = 1<<48 - 1
)

var bucketShift = func() (sh [nBuckets]uint) {
	for j := 1; j < nBuckets; j++ {
		sh[j] = sh[j-1] + bucketBits[j-1]
	}
	return sh
}()

// bucketBase maps a register bit to the shift of the bucket holding it.
var bucketBase = func() (b [48]uint8) {
	for j := range nBuckets {
		for k := bucketShift[j]; k < bucketShift[j]+bucketBits[j]; k++ {
			b[k] = uint8(bucketShift[j])
		}
	}
	return b
}()

type register [nBuckets]uint64

// unpack, pack, hot and viewOf write the layout of bucketBits and
// bucketShift out in literals; TestRegisterLayoutLiterals holds them to it.
func unpack(w1 uint64) (r register) {
	r[0] = w1 & 0x1F
	r[1] = (w1 >> 5) & 0x1F
	r[2] = (w1 >> 10) & 0x3F
	r[3] = (w1 >> 16) & 0x7F
	r[4] = (w1 >> 23) & 0xFF
	r[5] = (w1 >> 31) & 0xFF
	r[6] = (w1 >> 39) & 0x1FF
	return r
}

func (r *register) pack() (w uint64) {
	return r[0] |
		r[1]<<5 |
		r[2]<<10 |
		r[3]<<16 |
		r[4]<<23 |
		r[5]<<31 |
		r[6]<<39
}

// add puts n events into bucket j, spilling into older buckets when it is
// full: the count is preserved and the event is aged at most one bucket.
// Reports whether any of the n didn't fit in bucket j (spilled or, with
// every older bucket full too, dropped).
func (r *register) add(j int, n uint64) (overflow bool) {
	overflow = n > 1<<bucketBits[j]-1-r[j]
	for ; j < nBuckets && n > 0; j++ {
		room := uint64(1)<<bucketBits[j] - 1 - r[j]
		take := min(room, n)
		r[j] += take
		n -= take
	}
	return overflow
}

// bucketStart is b_j in units (may be negative near U = 0).
func bucketStart(u int64, j int) int64 {
	return u&bucketStepMask[j] - bucketOff[j]
}

// advance re-buckets r from unit u0 to unit u1 >= u0, reporting whether a
// merge overflowed its new bucket.
func (r *register) advance(u0, u1 int64) (overflow bool) {
	if u1 <= u0 {
		return false
	}
	if u1-u0 > 2*unitsPerHorizon {
		*r = register{}
		return false
	}
	var starts [nBuckets]int64
	for j := range starts {
		starts[j] = bucketStart(u1, j)
	}
	var out register
	j := 0
	for k := range r {
		if r[k] == 0 {
			continue
		}
		start := bucketStart(u0, k)
		for j < nBuckets && start < starts[j] {
			j++
		}
		if j == nBuckets {
			break // older buckets only start earlier: all dropped
		}
		overflow = out.add(j, r[k]) || overflow
	}
	*r = out
	return overflow
}

// The register's unit is the unit of the slot's last touch (word0). It
// stores none: a touch that starts a unit moves the last touch and the
// register together (realign: one 16-byte CAS, or a hold of word1), and
// every other writer of word1 keeps the pair at one unit (claims D29). So a
// reader that loads the two words of one moment reads the register at the
// right unit, and a register is never read at a lag. Before, word1 kept 4
// bits of its unit and was read against word0's (a touch moved word0, then
// word1, with a CAS each), and a touch 8 or more units on held the slot.
//
// The 4 bits that held the unit hold the newest bucket's onset instead:
// where in its unit its first event fell, in sixteenths, written by the
// event that starts the bucket (lowered by a caller whose clock is behind
// it). estimate spreads that bucket's events from the onset to the last
// touch, not from the unit's start. 0 says nothing: a bucket that took an
// event counted from an earlier unit (a lagging clock), a register restored
// from a snapshot that had none.

// onsetOf is where the tick now falls in its unit u, in sixteenths.
func (f *Filter) onsetOf(now uint64, u int64) uint64 {
	return uint64(f.unitOf(16 * (now - uint64(u)*f.unit)))
}

// lowerOnset is w1 with its onset lowered to on, if on is earlier.
func lowerOnset(w1, on uint64) uint64 {
	if on < w1>>onsetShift&onsetMask {
		w1 = w1&^(onsetMask<<onsetShift) | on<<onsetShift
	}
	return w1
}

// nextReg returns word1 after counting one event at now in old, the
// register of key tg last touched at last; the result is at the unit of
// max(now, last), the last touch the slot will hold. reset (or a tag
// mismatch) starts a fresh register. A full register in the current unit
// comes back as is. overflow reports that an event spilled out of its
// bucket or was dropped (the slot's saturated bit must then be set).
func (f *Filter) nextReg(old, tg, last, now uint64, reset bool) (w1 uint64, overflow bool) {
	return f.nextRegU(old, tg, last, now, f.unitOf(last), f.unitOf(now), reset)
}

// nextRegU is nextReg with last's and now's units, lastU and nowU.
func (f *Filter) nextRegU(old, tg, last, now uint64, lastU, nowU int64, reset bool) (w1 uint64, overflow bool) {
	if !reset && old>>tagShift == tg && lastU == nowU {
		// Fast path, same unit: increment the first bucket with room in
		// place (spilling as add does). Buckets are contiguous from bit 0,
		// so the lowest zero bit of the register lies in that bucket. The
		// onset stays: an event at or after the last touch is after it.
		free := ^old & regMask
		if free == 0 {
			return old, true // every bucket full
		}
		b := bits.TrailingZeros64(free)
		w1 = old + 1<<bucketBase[b]
		if now < last { // a caller behind the last touch may be behind the onset too
			w1 = lowerOnset(w1, f.onsetOf(now, nowU))
		}
		return w1, b >= bucketBits0
	}
	var r register
	e := max(nowU, lastU)
	keep := !reset && old>>tagShift == tg
	if keep {
		r = unpack(old & regMask)
		if nowU > lastU {
			overflow = r.advance(lastU, nowU)
		} // else a caller with a stale clock: count at e
	}
	on := uint64(0) // an event from a unit before e: its bucket's onset says nothing
	if nowU == e && (!keep || nowU > lastU) {
		on = f.onsetOf(now, nowU) // the event starts the newest bucket
	}
	overflow = r.add(0, 1) || overflow
	return tg<<tagShift | on<<onsetShift | r.pack(), overflow
}

// hot reports whether some bucket of w1 holds satPerUnit or more events.
// A bucket that overflowed (or took a spill-causing merge) holds at least
// that many, and its count only grows until it ages out of the register, so
// while a slot's saturated bit is set some bucket is hot.
func hot(w1 uint64) bool {
	if isHot(w1) {
		return false // a hot entry has no saturation of its own (its sat unit says what is missing)
	}
	return w1&0x1F >= satPerUnit ||
		(w1>>5)&0x1F >= satPerUnit ||
		(w1>>10)&0x3F >= satPerUnit ||
		(w1>>16)&0x7F >= satPerUnit ||
		(w1>>23)&0xFF >= satPerUnit ||
		(w1>>31)&0xFF >= satPerUnit ||
		(w1>>39)&0x1FF >= satPerUnit
}

// bump counts one event at now in the register of the slot at word index i,
// which must still hold the caller's key: word0's fingerprint and displaced
// bit fpd, word1's tag tg. It reports false if the slot has been handed to
// another key since the caller found it. word0 is checked after word1 is
// read: a hand-over makes word1 busy before it changes word0, so an old
// value that passes both checks belonged to the caller's key when word0 was
// read. The CAS that counts comes after, and compares word1 alone: a slot
// handed meanwhile to a key with the same tag can hold a register
// bit-identical to the one read (two keys' first events in one unit), and
// the CAS then counts there. word0, read again after it, and word1 tell
// (strayed): bump then reports false, and the caller counts the event for
// its key afresh (the other key reads one high). Before, the event was the
// key's no more (claims A29). A key whose register would overflow is
// promoted to a hot entry instead (hot.go); a promoted key's events go to
// its entry and word1 stays as it is.
//
// A count that overflows while the slot has no saturated bit writes the bit
// in its own step, from both words read: one 16-byte CAS, or a hold of word1
// (swapHeld), also when the register can't count it (full in every bucket) and
// word1 stays as it is: set by a CAS of word0 alone, the bit could go beside
// the hot entry of a promotion that had copied the register without it, and
// nothing told of the event. A move or an eviction takes a slot only by CASes from
// the two words it copied, so no copy holds the spilled register without the
// bit, and the step can't count in another key's register (no strayed).
// Before, touch set the bit after the count, on whatever the slot held by
// then: a move or an eviction between the two took the key's words without
// it, and a window that missed the spill read Saturated false, Upper below
// the truth.
//
// The register's epoch is read against word0's last touch as loaded here,
// after word1 (ref, returned), not the caller's: a realign since the
// caller's read moved both, and a pair loaded across one fails the CAS.
// now's unit is at most ref's (a later unit goes through realign). nu is
// now's unit, last and lu the caller's last touch and its unit: ref is
// usually one of the two.
func (f *Filter) bump(i int, fpd, tg, now uint64, nu int64, last uint64, lu int64, reset bool) (w1, ref uint64, overflow, ok bool) {
	for {
		old := atomic.LoadUint64(&f.words[i+1])
		w0 := atomic.LoadUint64(&f.words[i])
		if old>>tagShift != tg || w0>>47 != fpd {
			return 0, 0, false, false
		}
		ref = w0 & tsMask
		if isHot(old) {
			id := f.slotID(uint64(i/wordsPerLine), w0, old)
			if !reset {
				if testHookHotAdding != nil {
					testHookHotAdding(i)
				}
				if f.hotAdd(old, id, now, &f.words[i+1], fpd) {
					return old, ref, false, true
				}
				if atomic.LoadUint64(&f.words[i+1]) != old {
					continue // word1 changed (a demotion, or the slot changed hands): look again
				}
			}
			// The entry aged out with the key's history (or the caller
			// resets it): start afresh, at the unit word0 has when the
			// register replaces the pointer.
			if testHookUnpointing != nil {
				testHookUnpointing(i)
			}
			if nw, ref, ok := f.unpoint(i, w0, old, fpd, tg, now, nu, id, reset); ok {
				return nw, ref, false, true
			}
			reset = false // a word changed, or the entry is the key's again: look again, and merge
			continue
		}
		refU := lu
		switch ref {
		case last:
		case now: // the caller's own CAS
			refU = nu
		default:
			refU = f.unitOf(ref)
		}
		nw, over := f.nextRegU(old, tg, ref, now, refU, nu, reset)
		if over {
			if pw, ok := f.promote(i, w0, old, tg, ref, now); ok {
				return pw, ref, false, true
			}
		}
		if testHookBumping != nil {
			testHookBumping(i)
		}
		// Word0's part of the count goes in with it: the saturated bit if it
		// overflowed, and, counted at a later unit than the event's, which
		// the drip log holds at its own tick, the log cut to the bare marker
		// (W15). So no copy of the slot carries the count without them.
		if w16On && regrowOn && refU > nu && dripOf(w0) > 1 { // lab/sw W16: the cut would go in with the count
			w16Count(w16Bump)
		}
		n0 := w0
		if regrowOn && w16Off != "bump" && refU > nu {
			n0 = dripCut(w0)
		}
		if over {
			n0 |= satBit
		}
		if n0 != w0 {
			if !f.swap2(i, w0, old, n0, nw, tg) {
				reset = false // a concurrent touch already reset it; merge
				continue
			}
			if nw != old && testHookBumped != nil {
				testHookBumped(i)
			}
			// No strayed recheck: word0 was compared with the count.
			return nw, ref, over, true
		}
		if nw == old {
			return nw, ref, over, true
		}
		if atomic.CompareAndSwapUint64(&f.words[i+1], old, nw) {
			if testHookBumped != nil {
				testHookBumped(i)
			}
			if atomic.LoadUint64(&f.words[i])>>47 != fpd && f.strayed(i, tg) {
				return 0, 0, false, false // the count went to another key: count afresh
			}
			return nw, ref, over, true
		}
		reset = false // a concurrent touch already reset it; merge
	}
}

// swap2 replaces slot i's words w0, old (word1's tag tg) by n0, nw if it still
// holds them: by one 16-byte CAS, or else under a hold of word1.
func (f *Filter) swap2(i int, w0, old, n0, nw, tg uint64) bool {
	if cpu.HasCAS2 {
		return cpu.CAS2(&f.words[i], w0, old, n0, nw)
	}
	return f.swapHeld(i, w0, old, n0, nw, tg)
}

// swapHeld replaces slot i's words w0, old (a register of tag tg) by n0, nw
// if it still holds them, without a 16-byte CAS: word1 goes busy by a CAS
// from old, counted as a move of tg's stripe (a lookup that misses the key
// meanwhile looks again), then word0 is compared and replaced, then nw is
// published. A CAS from old can take a slot handed to another key of tag tg
// whose register is old bit for bit: word0 then differs, and old goes back
// as it was. Under the hold word0 can still change (a touch's CAS of the
// last touch, clearSat): a swap that fails on it is looked at again by the
// caller.
func (f *Filter) swapHeld(i int, w0, old, n0, nw, tg uint64) bool {
	m := f.moveOf(tg)
	m.begun.Add(1)
	if !atomic.CompareAndSwapUint64(&f.words[i+1], old, busy) {
		m.done.Add(1)
		return false
	}
	if !atomic.CompareAndSwapUint64(&f.words[i], w0, n0) {
		atomic.StoreUint64(&f.words[i+1], old)
		m.done.Add(1)
		return false
	}
	atomic.StoreUint64(&f.words[i+1], nw)
	m.done.Add(1)
	return true
}

// unpoint replaces slot i's word1, old, a hot pointer whose entry is gone,
// by a fresh register holding the event at now (unit nu), at the unit of
// the last touch word0 has when it goes in: by one 16-byte CAS from w0 and
// old, or else under a hold of word1, word0 read under it. A plain CAS of
// word1 would not do: a touch of the key into a later unit moves word0 while
// word1 still points to the entry (touch's stamp), and the register would be
// read at that unit. Whose the entry is, is asked under its lock, held across
// the swap: since the caller found it another's, or free, it can be the key's
// again (identity id), and the slot's words what they were (the key, reset
// and promoted again within a tick). Taken for the dead one, it was closed, or
// left behind, with all it had counted. The key's entry is closed only when
// the caller resets it (reset), with the swap, before a touch that finds the
// register can promote it. ok is false if a word changed, or the entry is the
// key's after all: look again.
func (f *Filter) unpoint(i int, w0, old, fpd, tg, now uint64, nu int64, id uint64, reset bool) (w1, ref uint64, ok bool) {
	if cpu.HasCAS2 {
		ver, own := f.hotHold(old, id)
		if own && !reset {
			f.hotEnd(old, ver, false)
			return 0, 0, false
		}
		ref = w0 & tsMask
		w1, _ = f.nextRegU(old, tg, ref, now, f.unitOf(ref), nu, true)
		n0 := w0
		if w16On && regrowOn && f.unitOf(ref) > nu && dripOf(w0) > 1 { // lab/sw W16: the CAS would store word0 cut
			w16Count(w16Unpoint)
		}
		if regrowOn && w16Off != "unpoint" && f.unitOf(ref) > nu { // the register counts the event at a later unit: its log goes in cut (W15)
			n0 = dripCut(w0)
		}
		ok = cpu.CAS2(&f.words[i], w0, old, n0, w1)
		if ok && own && testHookHotDropping != nil {
			testHookHotDropping()
		}
		f.hotEnd(old, ver, ok && own)
		return w1, ref, ok
	}
	m := f.moveOf(tg)
	m.begun.Add(1)
	defer m.done.Add(1)
	if !atomic.CompareAndSwapUint64(&f.words[i+1], old, busy) {
		return 0, 0, false
	}
	a := atomic.LoadUint64(&f.words[i])
	ver, own := f.hotHold(old, id)
	if a>>47 != fpd || own && (!reset || a != w0) { // a reset is decided on w0
		f.hotEnd(old, ver, false)
		atomic.StoreUint64(&f.words[i+1], old)
		return 0, 0, false
	}
	ref = a & tsMask
	w1, _ = f.nextRegU(old, tg, ref, now, f.unitOf(ref), nu, true)
	if w16On && regrowOn && f.unitOf(ref) > nu && dripOf(a) > 1 { // lab/sw W16: the hold would cut word0 (as read under it)
		w16Count(w16Unpoint)
	}
	if regrowOn && w16Off != "unpoint" && f.unitOf(ref) > nu && !f.cutWord0(i, fpd) { // counted at a later unit: the log is cut before the register goes in, and before the entry is given up (W15)
		f.hotEnd(old, ver, false)
		atomic.StoreUint64(&f.words[i+1], old)
		return 0, 0, false
	}
	if own && testHookHotDropping != nil {
		testHookHotDropping()
	}
	f.hotEnd(old, ver, own)
	atomic.StoreUint64(&f.words[i+1], w1)
	return w1, ref, true
}

// cutWord0 cuts the drip log of slot i (word0 index) to the bare marker
// (dripCut) if word0 still holds the key fpd (fingerprint and displaced
// bit), for a caller that holds the slot's word1 busy; a log already cut,
// or one that says nothing, is left as it is. False: word0 is another
// key's, and the caller puts word1 back. The loop ends: while word1 is busy
// no new touch finds the slot (find matches word1's tag) and bump refuses
// it, so the only writers of word0 meanwhile are the touches that read the
// slot before the hold, each once and none into another unit (a push, whose
// count then fails on the busy word1 and whose next lookup waits the hold
// out, after which W4c's gate keeps it from pushing again; or bump's cut
// where the count changes nothing), and clearSat clearing the saturated bit,
// once. Each failed CAS is one of those writes.
func (f *Filter) cutWord0(i int, fpd uint64) bool {
	for {
		w0 := atomic.LoadUint64(&f.words[i])
		if w0>>47 != fpd {
			return false
		}
		if dripOf(w0) <= 1 {
			return true
		}
		if atomic.CompareAndSwapUint64(&f.words[i], w0, dripCut(w0)) {
			return true
		}
	}
}

// strayed reports whether bump's count, a CAS of slot i's word1 (word index)
// from a register of the key with tag tg, may have gone to another key: the
// caller has read word0 after the CAS, and it is no longer the key's. Either
// the slot changed hands before the CAS, to a key whose register was
// bit-identical to the one read, so of tag tg, and the count went to that
// key; or it changed hands after, and the count went with the key's history
// (to the stash, or the key's new slot), and the slot now holds a key of
// another tag (but one time in 4096). word1 tells them apart once any hold
// of the slot is over: a holder may put back the register it took (realign,
// the sweep, an install that lost word0), so strayed waits out a busy word1
// (holds never wait on touches) and decides on the load it waited on. A
// later hand-over to a key of tag tg reads as the first case, and the event
// is counted twice (the key reads one high); a same-tag key handed on to a
// key of another tag within the touch's window, as the second (one low).
func (f *Filter) strayed(i int, tg uint64) bool {
	for {
		w1 := atomic.LoadUint64(&f.words[i+1])
		if w1>>tagShift != tagBusy {
			return w1 != 0 && w1>>tagShift == tg // 0: a free slot (0 is also a tag)
		}
		runtime.Gosched()
	}
}

// mass is the event count of the key with identity id (register or hot
// entry in w1, lastTouch last) in buckets that still reach inside the
// horizon (for eviction scoring).
func (f *Filter) mass(id, w1, last, now uint64) uint64 {
	if age(now, last) > f.horizon {
		return 0
	}
	if isHot(w1) {
		v, ok := f.viewOf(id, w1, last)
		if !ok {
			return 0
		}
		return f.viewMass(&v, now)
	}
	// Not hot: viewMass's walk without the view, each counter read from
	// word1 in place (viewOf's layout); with only bucket 0 filled, bucket 0
	// alone (estimate's early case).
	reg := w1 & regMask
	if reg == 0 {
		return 0
	}
	e := f.unitOf(last)
	oldest := int64(now-min(now, f.horizon)) / int64(f.unit) // as viewMass
	if e+1 <= oldest {
		return 0
	}
	if reg>>bucketBits0 == 0 {
		return reg
	}
	n, top := reg&(1<<bucketBits0-1), bucketStart(e, 0)
	for j := 1; j < nBuckets && top > oldest; j++ {
		n += reg >> bucketShift[j] & (1<<bucketBits[j] - 1)
		top = bucketStart(e, j)
	}
	return n
}

// viewMass is mass for a register state already read.
func (f *Filter) viewMass(v *view, now uint64) uint64 {
	oldest := int64(now-min(now, f.horizon)) / int64(f.unit) // unit of now-H, rounded down
	var n uint64
	top := v.e + 1
	for j := range nBuckets {
		if top <= oldest {
			break
		}
		n += v.c[j]
		top = bucketStart(v.e, j)
	}
	return n
}

// estimate interpolates the count in (now-window, now] straight from the
// buckets as they were laid out at the register's own unit: no re-bucketing
// to now, so no resolution is lost to merging. Two facts from word0 make it
// exact at the extremes: nothing happened after last, so a window ending
// before it holds zero and one reaching it holds at least one; and the
// newest non-empty bucket's events all lie in [its start, last], one of them
// at last. The one bucket the window's trailing edge cuts is assumed uniform
// for Count (if it is the newest, the event at last counts whole and the
// rest are spread: velocity MAE 0.0807 -> 0.0779; from the bucket's onset,
// when it has one: 0.0779 -> 0.0671) and counted whole for Upper.
//
// sat is the slot's saturated bit: some event overflowed its bucket within
// the register's span. The bucket it overflowed from still covers its time
// and is hot (see hot), so if no bucket the window reaches is hot, no event
// in the window was moved or dropped and Upper bounds the true count. A hot
// entry (w1 points to one; id is the key's identity) never overflows; it is
// Saturated only for windows reaching back to the unit it was promoted in,
// if the register it came from had overflowed. ok is false if w1 points to
// an entry that is no longer the key's (a touch demoted it meanwhile).
func (f *Filter) estimate(id, w1, last, drip, now, window uint64, sat bool) (r Result, ok bool) {
	window = min(window, f.horizon)
	if age(now, last) > window {
		return Result{}, true
	}
	// A register with only bucket 0 filled, whose window reaches back to
	// bucket 0's start (or whose one event is now), counts bucket 0 whole,
	// at least the last touch: the view's answer below, without the view.
	if !isHot(w1) {
		reg := w1 & regMask
		if reg>>bucketBits0 == 0 {
			c0 := reg & (1<<bucketBits0 - 1)
			if c0 == 1 && now == last && window > 0 {
				return Result{Count: 1, Upper: 1, Saturated: false}, true
			}
			e := f.unitOf(last)
			if int64(now-window) <= e*int64(f.unit) {
				n := max(1, int(c0))
				return Result{Count: n, Upper: n, Saturated: sat && c0 >= satPerUnit}, true
			}
		}
	}
	v, ok := f.viewOf(id, w1, last)
	if !ok {
		return Result{}, false
	}
	e := v.e
	unit := float64(f.unit)
	from := float64(now) - float64(window)
	top := float64(e+1) * unit
	newest := true
	est, upper, hit := 0.0, uint64(0), false
	cut := false // the window cuts a bucket: only then can the drip log move Count (W4c)
	for j := range nBuckets {
		lo := float64(bucketStart(e, j)) * unit
		c := v.c[j]
		hi := top
		top = lo
		if c == 0 {
			if from >= lo {
				break
			}
			continue
		}
		hit = hit || c >= satPerUnit
		upper += c
		a := 0.0 // events known to lie inside the window, counted whole
		if newest {
			hi = max(lo, min(float64(last), hi))
			newest = false
			if from < hi {
				a = 1 // one of them lies exactly at last
			}
		}
		if from <= lo {
			est += float64(c)
			continue
		}
		cut = true
		if j == 0 && v.on != 0 && float64(c) > a {
			// The newest bucket's events lie from its onset to the last
			// touch (hi), not from the unit's start: all inside a window
			// that starts at or before the onset, else spread over
			// [onset, hi] (claims D29).
			on := lo + float64(v.on)*unit/16
			switch {
			case from <= on:
				est += float64(c)
			case hi > on:
				est += a + (float64(c)-a)*max(0, min(1, (hi-from)/(hi-on)))
			default:
				est += a
			}
			break
		}
		if from < hi {
			est += a + (float64(c)-a)*(hi-from)/(hi-lo)
		}
		break
	}
	if dripOn && cut && drip&dripV != 0 && v.e == f.unitOf(last) {
		est = f.dripCount(&v, last, now, window, drip) // lab/sw W4: the drip log (drip.go)
	}
	n := max(1, int(est+0.5))
	r = Result{Count: n, Upper: max(n, int(upper)), Saturated: sat && hit}
	if v.hot {
		r.Saturated = v.sat != satNone && from < float64(v.sat+1)*unit
	}
	return r, true
}

// satPerUnit is the newest bucket's capacity: a unit with more events
// overflows, and every bucket that overflows holds at least this many.
const satPerUnit = 1<<bucketBits0 - 1

// Geometry (see the comment at the top): unit = Horizon/24; widths 1, 1,
// 1-2, 2-4, 4-8, 8, 8 units; coverage >= 24 units.
const (
	geomUnits   = 24
	bucketBits0 = 5
)

var (
	bucketLogStep = [nBuckets]uint{0, 0, 1, 2, 3, 3, 3}
	bucketOff     = [nBuckets]int64{0, 1, 2, 4, 8, 16, 24}
	bucketBits    = [nBuckets]uint{bucketBits0, 5, 6, 7, 8, 8, 9}
)

var bucketStepMask = func() (m [nBuckets]int64) {
	for j := range m {
		m[j] = ^(int64(1)<<bucketLogStep[j] - 1)
	}
	return m
}()

// unitOf is t / f.unit via a precomputed reciprocal: one multiply instead of
// a 64-bit divide on every touch.
func (f *Filter) unitOf(t uint64) int64 {
	q, _ := bits.Mul64(t, f.unitInv)
	if q*f.unit > t {
		q--
	}
	return int64(q)
}
