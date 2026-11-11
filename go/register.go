package temporalfilter

import (
	"math/bits"
	"runtime"
	"sync/atomic"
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

// regEpoch recovers the register's full unit index from its 4 stored bits,
// using a reference unit known to be within 8 of it: the unit of the slot's
// lastTouch, which the register was last aligned to (a racing touch may
// leave it one unit either side).
func regEpoch(w1 uint64, ref int64) int64 {
	if labEar == 2 {
		return ref // B13b: a register is aligned to its last touch's unit; the 4 bits hold an onset
	}
	d := (ref - int64(w1>>48)) & epochMask
	if d > epochMask/2 {
		d -= epochMask + 1
	}
	if labProbe {
		labDecodes.Add(1)
		if d != 0 {
			labLags.Add(1)
		}
	}
	return ref - d
}

// nextReg returns word1 after counting one event at now in old, the
// register of key tg last touched at last. reset (or a tag mismatch) starts
// a fresh register. A full register in the current unit comes back as is.
// overflow reports that an event spilled out of its bucket or was dropped
// (the slot's saturated bit must then be set).
func (f *Filter) nextReg(old, tg, last, now uint64, reset bool) (w1 uint64, overflow bool) {
	lastU, nowU := f.unitOf(last), f.unitOf(now)
	w1, overflow = f.nextRegU(old, tg, lastU, nowU, reset)
	if labEar == 2 {
		w1 = f.earOnset(w1, old, tg, lastU, nowU, now, reset)
	}
	return w1, overflow
}

// earOnset (B13b) sets the 4 bits that were w1's epoch to the onset of
// bucket 0's first event, in sixteenths of its unit, for w1 made from old by
// an event at now (unit nowU; old's last touch in lastU): now's own, when
// the event starts the bucket (a new register, or a later unit than the
// last touch's); within one unit, the earlier of the old onset and now's (a
// caller whose clock is behind); 0, which says nothing, for an event
// counted from a unit before the register's.
func (f *Filter) earOnset(w1, old, tg uint64, lastU, nowU int64, now uint64, reset bool) uint64 {
	on := f.onsetOf(now, nowU)
	switch {
	case reset || old>>tagShift != tg || nowU > lastU:
	case nowU == lastU:
		on = min(on, old>>48&epochMask)
	default:
		on = 0
	}
	return w1&^(epochMask<<48) | on<<48
}

// onsetOf is where in its unit u the tick now falls, in sixteenths.
func (f *Filter) onsetOf(now uint64, u int64) uint64 {
	return (now - uint64(u)*f.unit) * 16 / f.unit
}

// sameUnit: old, a register last touched in unit lastU, is aligned to nowU.
func sameUnit(old uint64, lastU, nowU int64) bool {
	if labEar == 2 {
		return lastU == nowU
	}
	return old>>48&epochMask == uint64(nowU)&epochMask && regEpoch(old, lastU) == nowU
}

// nextRegU is nextReg with last's and now's units.
func (f *Filter) nextRegU(old, tg uint64, lastU, nowU int64, reset bool) (w1 uint64, overflow bool) {
	if !reset && old>>tagShift == tg && sameUnit(old, lastU, nowU) {
		// Fast path, same unit: increment the first bucket with room in
		// place (spilling as add does). Buckets are contiguous from bit 0,
		// so the lowest zero bit of the register lies in that bucket.
		free := ^old & regMask
		if free == 0 {
			return old, true // every bucket full
		}
		b := bits.TrailingZeros64(free)
		return old + 1<<bucketBase[b], b >= bucketBits0
	}
	var r register
	e := nowU
	if !reset && old>>tagShift == tg {
		r = unpack(old & regMask)
		e = regEpoch(old, lastU)
		if nowU > e {
			overflow = r.advance(e, nowU)
			e = nowU
		} // else a caller with a slightly stale clock: count at e
	}
	overflow = r.add(0, 1) || overflow
	return tg<<tagShift | uint64(e)&epochMask<<48 | r.pack(), overflow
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
		if isHot(old) && !reset {
			if testHookHotAdding != nil {
				testHookHotAdding(i)
			}
			if f.hotAdd(old, f.slotID(uint64(i/wordsPerLine), w0, old), now, &f.words[i+1]) {
				return old, ref, false, true
			}
			if atomic.LoadUint64(&f.words[i+1]) != old {
				continue // word1 changed (a demotion, or the slot changed hands): look again
			}
			reset = true // the entry aged out with the key's history: start afresh
		}
		refU := lu
		switch ref {
		case last:
		case now: // the caller's own CAS
			refU = nu
		default:
			refU = f.unitOf(ref)
		}
		nw, over := f.nextRegU(old, tg, refU, nu, reset)
		if labEar == 2 {
			nw = f.earOnset(nw, old, tg, refU, nu, now, reset)
		}
		if over {
			if pw, ok := f.promote(i, w0, old, tg, ref, now); ok {
				return pw, ref, false, true
			}
		}
		if testHookBumping != nil {
			testHookBumping(i)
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
	e := regEpoch(w1, f.unitOf(last))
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
// buckets as they were laid out at the register's own epoch: no re-bucketing
// to now, so no resolution is lost to merging. Two facts from word0 make it
// exact at the extremes: nothing happened after last, so a window ending
// before it holds zero and one reaching it holds at least one; and the
// newest non-empty bucket's events all lie in [its start, last], one of them
// at last. The one bucket the window's trailing edge cuts is assumed uniform
// for Count (if it is the newest, the event at last counts whole and the
// rest are spread: velocity MAE 0.0807 -> 0.0779) and counted whole for
// Upper.
//
// sat is the slot's saturated bit: some event overflowed its bucket within
// the register's span. The bucket it overflowed from still covers its time
// and is hot (see hot), so if no bucket the window reaches is hot, no event
// in the window was moved or dropped and Upper bounds the true count. A hot
// entry (w1 points to one; id is the key's identity) never overflows; it is
// Saturated only for windows reaching back to the unit it was promoted in,
// if the register it came from had overflowed. ok is false if w1 points to
// an entry that is no longer the key's (a touch demoted it meanwhile).
func (f *Filter) estimate(id, w1, last, now, window uint64, sat bool) (r Result, ok bool) {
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
			e := regEpoch(w1, f.unitOf(last))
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
		if labEar == 2 && j == 0 && v.on != 0 && float64(c)-a > 0 {
			// B13b: bucket 0's events lie from its onset to the last touch
			// (hi), not from the unit's start: all inside a window that
			// starts at or before the onset, else spread over [on, hi].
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
