package temporalfilter

import "sync/atomic"

// The drip log (lab/sw-2026-11, arm W4; a lab arm behind the build tag
// tfdrip). word0 keeps, beside the key's exact last touch, a shift register
// of dripBits bits that each event shifts its gap to the touch before into,
// as a unary code in quanta of unit/16 (the onset's grid): g quanta are g
// ones and a zero, the newest code in the low bits; bits pushed past the
// field's end fall off. Reading from the low end gives the quanta of the
// key's recent events newest first, and the code the field's end cuts
// bounds the next gap from below, so the events the log no longer holds lie
// before a known quantum. Count reads it with the register and the onset:
// logged events are taken out of their buckets, counted by their quanta,
// and each bucket's other events are spread below the bound (claims-to-be
// in SW-RESULTS.md, W1-W3). Upper never reads it.
//
// A fresh key's field is all ones: no older event within dripBits quanta.
// 0 says nothing (a merge, a snapshot of a filter without the log, or
// dripBits+1 events in one quantum, whose field holds only zero codes); it
// stays so until a gap of dripBits quanta or more, after which all ones is
// true again, and Count reads the register and onset alone meanwhile. An
// event behind the last touch (a caller whose clock lags) is pushed as a gap
// of 0.

// quantum is the drip log's quantum index of tick t: floor(16 t / unit).
func (f *Filter) quantum(t uint64) int64 { return f.unitOf(t << 4) }

// dripOf is word0's drip log (0 without the build tag).
func dripOf(w0 uint64) uint64 { return w0 >> dripShift & (dripMask | dripV) }

// next0 is word0 w0 after an event at now: the last touch moves to now if
// now is later, and the drip log takes the event's gap.
func (f *Filter) next0(w0, now uint64) uint64 {
	last := lastOf(w0, now)
	if !dripOn {
		if now > last {
			return w0&^tsMask | tsOf(now)
		}
		return w0
	}
	d := dripOf(w0)
	switch {
	case now > last:
		if g := uint64(f.quantum(now) - f.quantum(last)); g >= dripBits {
			d = dripV | dripMask // valid again: no event within the field's reach (W4c)
		} else if d&dripV != 0 {
			d = dripV | (d<<(g+1)|(1<<g-1))&dripMask
		}
	case f.unitOf(now) < f.unitOf(last):
		d = 0 // the register counts it at the last touch's unit, not its own (W4b): says nothing
	default:
		if d&dripV != 0 { // at or behind the last touch in its unit: a gap of 0
			d = dripV | d<<1&dripMask
		}
	}
	return w0&^(tsMask|dripWord) | d<<dripShift | tsOf(max(now, last))
}

// dripFresh is a new key's word0 low bits at now: its last touch, and a
// drip log that holds no older event.
func dripFresh(now uint64) uint64 { return dripWord | tsOf(now) }

// dripCount is Count's estimate from the register view v (at the unit of
// last), the last touch and the drip log d (non-zero): the count in
// [now-window, now], as W1's interval model reads it (swIvals, swCount).
func (f *Filter) dripCount(v *view, last, now, window, d uint64) float64 {
	d &= dripMask
	unit := float64(f.unit)
	r := unit / 16
	from := float64(now) - float64(window)
	L := float64(last)
	var qs [16]int64
	n := 0
	qPrev := f.quantum(last)
	var lb int64
	for avail := dripBits; ; {
		if avail == 0 {
			break // the next code is cut at its first bit: a gap of 0 or more
		}
		ones := 0
		for ones < avail && d>>uint(ones)&1 == 1 {
			ones++
		}
		if ones == avail {
			lb = int64(ones) // a cut code: at least that many quanta
			break
		}
		qPrev -= int64(ones)
		qs[n] = qPrev
		n++
		d >>= uint(ones + 1)
		avail -= ones + 1
	}
	hiCap := float64(qPrev-lb+1) * r
	// the event at the last touch, and the logged ones
	est := 0.0
	if from <= L {
		est = 1
	}
	in := func(lo, hi, c float64) float64 {
		switch {
		case c <= 0:
			return 0
		case from <= lo:
			return c
		case from < hi:
			return c * (hi - from) / (hi - lo)
		}
		return 0
	}
	for _, q := range qs[:n] {
		est += in(float64(q)*r, min(float64(q+1)*r, L), 1)
	}
	// each bucket's other events, spread below the log's bound
	top := v.e + 1
	for j := range nBuckets {
		start := bucketStart(v.e, j)
		lo, hi := float64(start)*unit, float64(top)*unit
		c := float64(v.c[j])
		if j == 0 {
			c--
			hi = L
			if v.on != 0 {
				lo += float64(v.on) * unit / 16
			}
		}
		for _, q := range qs[:n] {
			if u := q >> 4; u >= start && u < top {
				c--
			}
		}
		hi = min(hi, hiCap)
		if hi < lo {
			hi = lo
		}
		est += in(lo, hi, c)
		top = start
	}
	return est
}

// dripForget makes the drip log of slot i (word0 index), if it still holds
// the key fpd (fingerprint and displaced bit), say nothing: the touch's count
// landed at a later unit than its event's (a touch moved the last touch into
// a later unit between this touch's word0 CAS and its count), where the log
// keeps the event at its own tick (W4b).
func (f *Filter) dripForget(i int, fpd uint64) {
	for {
		x := atomic.LoadUint64(&f.words[i])
		if x>>47 != fpd || dripOf(x)&dripV == 0 || atomic.CompareAndSwapUint64(&f.words[i], x, x&^dripWord) {
			return
		}
	}
}

// lastOf is the tick a stored last touch (a slot's word0, or a copy of it in
// the stash, the wait room or a buzz entry) holds, read against ref, a tick
// within 2^(tsBits-1) of it: the reading call's clock, or a tick it is
// compared with. Without the wrap (W5b) the word keeps the whole tick.
func lastOf(w0, ref uint64) uint64 {
	if !wrapOn {
		return w0 & tsMask
	}
	d := (w0 - ref) & tsMask
	if d >= 1<<(tsBits-1) {
		return ref - (1<<tsBits - d)
	}
	return ref + d
}

// tsOf is tick t as a stored last touch keeps it.
func tsOf(t uint64) uint64 { return t & tsMask }
