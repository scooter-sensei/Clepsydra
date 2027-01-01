package temporalfilter

import (
	"sync/atomic"
	"unsafe"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

// Full-line bits (S5). A relocation at depth 0 moves an entry to its
// alternate line if that line has a slot free or expired. Under a flood it
// most often has none, and the scan of the line's slots finds that out at
// the cost of a cache miss. A line's bit says that no slot of the line frees
// before the end of a quarter of a horizon (lineQuarter): the scan that
// found the line full sets it, and a search in that quarter skips the line,
// spending its budget as the scan would. Every change that can make a slot
// free sooner clears the bit, judged by the quarter its word holds and not
// by the clock of the caller that makes the change: an install (of an entry
// that frees before that quarter ends), an abandoned copy, the expiry sweep.
// Touches only move a slot's last touch on.
//
// A word holds 32 lines' bits (bits 0-31) and the quarter they hold for,
// mod 2^32 (bits 32-63). The words are made by the first eviction (until
// then a search skips nothing); a restored snapshot drops them. ConstantTime
// filters neither make nor read them: their search stays today's.

// testNoLineBits: searches neither read nor set the line bits (tests: the
// twin in TestLineBitsMatchSearch).
var testNoLineBits bool

// testHookLineSkip runs when a search skips a line (tests).
var testHookLineSkip func()

// lineBitsFor is the line bits, made if there are none yet (evict: the
// first eviction).
func (f *Filter) lineBitsFor() []uint64 {
	if p := f.lineBits.Load(); p != nil {
		return *p
	}
	b := make([]uint64, (f.lines+31)/32)
	if !f.lineBits.CompareAndSwap(nil, &b) {
		return *f.lineBits.Load()
	}
	return b
}

// lineQuarter is the quarter of a horizon that tick now is in.
func (f *Filter) lineQuarter(now uint64) uint64 { return now / (f.horizon/4 + 1) }

// lineEnd is the first tick after quarter q.
func (f *Filter) lineEnd(q uint64) uint64 { return (q + 1) * (f.horizon/4 + 1) }

// quarterNear is the quarter, of those whose stamp (mod 2^32) is q32,
// nearest to tick t's.
func (f *Filter) quarterNear(q32, t uint64) uint64 {
	qt := f.lineQuarter(t)
	q := qt&^(1<<32-1) | q32
	switch {
	case q > qt+1<<31 && q >= 1<<32:
		q -= 1 << 32
	case q+1<<31 < qt:
		q += 1 << 32
	}
	return q
}

// lineIsFull reports whether line's bit holds for quarter q.
func (f *Filter) lineIsFull(line, q uint64) bool {
	p := f.lineBits.Load()
	if p == nil {
		return false
	}
	w := atomic.LoadUint64(&(*p)[line/32])
	return w>>32 == q&(1<<32-1) && w>>(line%32)&1 != 0
}

// lineHolds reports whether every slot of line holds an entry that frees
// after quarter q ends.
func (f *Filter) lineHolds(line, q uint64) bool {
	base, end := int(line*wordsPerLine), f.lineEnd(q)
	for s := 0; s < wordsPerLine; s += 2 {
		if w0 := atomic.LoadUint64(&f.words[base+s]); w0 == 0 || w0&tsMask+f.horizon < end {
			return false
		}
	}
	return true
}

// lineSetFull sets line's bit for quarter q, restamping its word if the word
// holds an older quarter or no bits; a word holding bits for a newer quarter
// is left. A slot that freed, or took an entry freeing sooner, between the
// caller's scan and the store found no bit to clear, so the line is read
// again after it and the bit taken back if the line doesn't bear it out.
func (f *Filter) lineSetFull(line, q uint64) {
	p := f.lineBits.Load()
	if p == nil {
		return
	}
	x := &(*p)[line/32]
	q32, bit := q&(1<<32-1), uint64(1)<<(line%32)
	for {
		w := atomic.LoadUint64(x)
		n := w | bit
		if w>>32 != q32 {
			if w&(1<<32-1) != 0 && int32(uint32(q32)-uint32(w>>32)) < 0 {
				return
			}
			n = q32<<32 | bit
		}
		if n == w || atomic.CompareAndSwapUint64(x, w, n) {
			break
		}
	}
	if !f.lineHolds(line, q) {
		for {
			w := atomic.LoadUint64(x)
			if w>>32 != q32 || w&bit == 0 || atomic.CompareAndSwapUint64(x, w, w&^bit) {
				break
			}
		}
		if tpCount {
			tpInc(tpLineUndone)
		}
	}
}

// linePut: slot i (word index) took an entry last touched at last, or
// (gone) was emptied. If the slot then frees before the end of the quarter
// its line's word holds, the line's bit goes.
func (f *Filter) linePut(i int, last uint64, gone bool) {
	p := f.lineBits.Load()
	if p == nil {
		return
	}
	line := uint64(i / wordsPerLine)
	x, bit := &(*p)[line/32], uint64(1)<<(line%32)
	for {
		w := atomic.LoadUint64(x)
		if w&bit == 0 || !gone && last+f.horizon >= f.lineEnd(f.quarterNear(w>>32, last)) {
			return
		}
		if atomic.CompareAndSwapUint64(x, w, w&^bit) {
			return
		}
	}
}

// lineSkipped counts a search's skip of line a at quarter q.
func (f *Filter) lineSkipped(a, q uint64) {
	if testHookLineSkip != nil {
		testHookLineSkip()
	}
	if tpCount {
		tpInc(tpLineSkip)
		if !f.lineHolds(a, q) {
			tpInc(tpLineStale)
		}
	}
}

// warmAltsUnlessFull is warmAlts for the alternate lines whose bit doesn't
// hold at quarter q: the depth-0 search skips those.
func (f *Filter) warmAltsUnlessFull(lines [2]uint64, q uint64) {
	var alts [2 * slotsPerLine]uint64
	n := 0
	for _, line := range lines {
		base := int(line * wordsPerLine)
		for s := 0; s < wordsPerLine; s += 2 {
			if w0 := atomic.LoadUint64(&f.words[base+s]); w0 != 0 {
				if a := f.alt(line, w0>>48); !f.lineIsFull(a, q) {
					alts[n], n = a, n+1
				}
			}
		}
	}
	cpu.PrefetchLines(unsafe.Pointer(&f.words[0]), &alts[0], n)
}
