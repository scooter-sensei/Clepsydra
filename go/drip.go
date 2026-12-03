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
// A log is valid only while its valid bit, above the field, is set (W4c);
// Count reads the register and the onset alone for a log that is not. A
// fresh key's log is valid and all ones: no older event within dripBits
// quanta. A log that is not valid and whose field is 0 says nothing (a
// merge, a snapshot of a filter without the log, or an event an earlier unit
// behind the last touch, which the register counts at the last touch's unit
// and not its own, W4b); it stays so until a gap of dripBits quanta or more,
// after which the log is valid and all ones again. An event behind the last
// touch in its unit (a caller whose clock lags) is pushed as a gap of 0.
//
// With the build tag tfregrow (W15) a log that is not valid and whose field
// is not 0 is a log regrowing: its highest set bit is a marker, and the bits
// below it are the codes pushed since the log restarted. An event an earlier
// unit behind the last touch restarts the field at the bare marker, the
// field 1, whatever the log held; a later event shifts the marker up by the
// code's length, and once the marker has left the field's bits every bit is
// a code pushed since the restart, and the log is valid. A log that says
// nothing takes no push.

// quantum is the drip log's quantum index of tick t: floor(16 t / unit).
func (f *Filter) quantum(t uint64) int64 { return f.unitOf(t << 4) }

// dripOf is word0's drip log (0 without the build tag).
func dripOf(w0 uint64) uint64 { return w0 >> dripShift & (dripMask | dripV) }

// next0 is word0 w0 after an event at now: the last touch moves to now if
// now is later, and the drip log takes the event's gap.
func (f *Filter) next0(w0, now uint64) uint64 {
	last := w0 & tsMask
	if !dripOn {
		if now > last {
			return w0&^tsMask | now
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
		} else if regrowOn && d != 0 {
			d = dripRegrow(d<<(g+1) | (1<<g - 1)) // a log regrowing takes the gap below its marker
		}
	case f.unitOf(now) < f.unitOf(last):
		if w16Off == "kill" { // lab/sw W16: the case taken out; the event falls to the default case, a gap of 0
			if d&dripV != 0 {
				d = dripV | d<<1&dripMask
			}
			break
		}
		d = 0 // the register counts it at the last touch's unit, not its own (W4b): says nothing
		if regrowOn {
			d = 1 // the field restarts below a marker (W15)
		}
	default:
		if d&dripV != 0 { // at or behind the last touch in its unit: a gap of 0
			d = dripV | d<<1&dripMask
		} else if regrowOn && d != 0 {
			d = dripRegrow(d << 1)
		}
	}
	return w0&^(tsMask|dripWord) | d<<dripShift | max(now, last)
}

// dripRegrow is a regrowing field x after a push: valid once its marker has
// left the field's bits.
func dripRegrow(x uint64) uint64 {
	if x > dripMask {
		return dripV | x&dripMask
	}
	return x
}

// dripCut is word0 w0 with its log cut to the bare marker (the field 1, not
// valid) where the log holds more than the marker; a bare marker and a log
// that says nothing are as they were. Without the build tag tfdrip dripOf is
// 0 and w0 is returned.
func dripCut(w0 uint64) uint64 {
	if dripOf(w0) > 1 {
		return w0&^dripWord | 1<<dripShift
	}
	return w0
}

// dripFresh is a new key's word0 low bits at now: its last touch, and a
// drip log that holds no older event.
func dripFresh(now uint64) uint64 { return dripWord | now }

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
