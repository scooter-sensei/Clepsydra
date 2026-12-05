package temporalfilter

import (
	"math/bits"
	"sync"
	"sync/atomic"
)

const (
	slotsPerLine = 4
	wordsPerLine = 2 * slotsPerLine
	// dispBit marks an entry living in its alternate line ("displaced").
	// Lookups match it too, so a key is compared only with entries that
	// share its primary line, wherever they live: half the false matches.
	dispBit = 1 << 47
	// satBit marks a slot whose register overflowed (an event spilled to an
	// older bucket or was dropped) within its span; see estimate.
	satBit   = 1 << 46
	tsMask   = 1<<tsBits - 1 // satBit - 1 without the build tag tfdrip (drip_off.go)
	tagBits  = 12
	tagShift = 64 - tagBits
	// word1's bits 48-51, between the tag and the register: the onset of
	// the register's newest bucket, where in its unit the bucket's first
	// event fell, in sixteenths (0 says nothing). The register itself is
	// always at the unit of word0's last touch: every touch that starts a
	// unit moves both words together (realign), so no unit is stored.
	onsetShift = 48
	onsetMask  = 0xf
	// busy is word1 while a slot is being handed over (install), while a
	// touch moves its register and last touch together (realign), and in a
	// relocation's copy until the hand-off (relocate).
	// No key has its tag, so no lookup or touch can match the slot until
	// the new occupant's word1 replaces it.
	tagBusy = 1<<tagBits - 1
	busy    = tagBusy << tagShift
	// claimStripeBits sets 256 insert-path lock stripes, picked by the
	// hash's top bits.
	claimStripeBits = 8
)

type paddedMutex struct {
	sync.Mutex
	_ [56]byte
}

// spillCounts: histories that left the table for the overflow table (folded)
// or for good (lost), counted on a line the spilling path already writes.
type spillCounts struct {
	folded, lost atomic.Uint64
}

// stripeLock is a claim, stash or wait-room stripe's lock, a cache line whose
// spare bytes hold the counts of what happens under it: restored on a claim
// stripe (a first touch that brought its key's history back), spillCounts on
// a stash stripe (spills under a set's lock). Counted there, an eviction
// writes no line that other cores read for anything else.
type stripeLock struct {
	sync.Mutex
	restored atomic.Uint64
	spillCounts
	_ [32]byte
}

// moveCount: moves of a stripe's keys begun and done, and evictions of
// them under way. A relocation counts its move, then checks for an
// eviction; an eviction counts itself, then checks for a move. With both
// counts sequentially consistent at least one of two that overlap sees the
// other and backs off, so no eviction takes the source of an entry being
// moved, which would fail the move's hand-off: the move's work would be
// lost, not the key's history (relocate).
//
// A stripe's move count is a cache line of its own, which also holds the
// counts of that stripe's keys evicted and relocated, and of their spills
// when no stash lock is held (a filter without a stash): the lines evict and
// relocate write anyway.
type moveCount struct {
	begun, done atomic.Uint64
	evicting    atomic.Int64
	evictions   atomic.Uint64 // Evictions sums them
	relocations atomic.Uint64 // Relocations sums them
	spillCounts
	_ [8]byte
}

// moveOf is the move counts of entries whose word1 tag is tg. A hold of a
// slot takes word1 busy by a CAS from the value it read, so whoever the
// slot holds when the CAS succeeds has that value's tag: counted on the
// tag's stripe, the hold tells that key's lookups to look again, even when
// it is not the occupant whose word0 the holder read (a key installed
// between the holder's reads of word0 and word1, or one whose word1 is
// bit-identical to the old occupant's: the same tag, epoch bits and counts).
func (f *Filter) moveOf(tg uint64) *moveCount { return &f.moves[tg&(1<<claimStripeBits-1)] }

// slotWords loads slot i's words if it still holds fpd/tg: the fingerprint
// and displaced bit (word0>>47) and the tag that the lookup matched there.
// The displaced bit is part of the key's identity, as in find: a key with
// the same fingerprint and tag whose primary line is this key's alternate
// lives in this key's primary line displaced, and a relocation can move it
// into the slot this key was found in between the lookup and the load.
// word0 is read again after word1: a realign between the two loads would
// pair the old last touch with the new register, whose epoch is read
// against it. And it must still be the key's: a hand-over between the two
// loads to a key of the same tag (an install puts word1 busy, word0, then
// word1) leaves word1 the newcomer's register, of the key's tag, and word0
// the newcomer's, often in the same unit. Before, the second load compared
// only the unit, and the key read the newcomer's register (a count under
// few tags read far below the truth).
//
// It is a wrapper small enough to inline into touch's hit path: the loads are
// slotWordsPlain's (slotWordsSnap's under tfregrow).
func (f *Filter) slotWords(i int, fpd, tg uint64) (w0, w1 uint64, ok bool) {
	if regrowOn {
		return f.slotWordsSnap(i, fpd, tg) // a snapshot of both words (W15)
	}
	return f.slotWordsPlain(i, fpd, tg)
}

// slotWordsPlain is slotWords' loads without the build tag tfregrow (no slot,
// i < 0: no match).
func (f *Filter) slotWordsPlain(i int, fpd, tg uint64) (w0, w1 uint64, ok bool) {
	if i < 0 {
		return 0, 0, false
	}
	w := f.words[i : i+2 : i+2] // one bounds check for the three loads
	w0 = atomic.LoadUint64(&w[0])
	if testHookSlotRead != nil {
		testHookSlotRead(i)
	}
	w1 = atomic.LoadUint64(&w[1])
	if w0>>47 != fpd || w1>>tagShift != tg {
		return w0, w1, false
	}
	if a := atomic.LoadUint64(&w[0]); a != w0 && (a>>47 != fpd || f.unitOf(a&tsMask) != f.unitOf(w0&tsMask)) {
		return w0, w1, false
	}
	return w0, w1, true
}

// slotWordsSnap is slotWords under the build tag tfregrow (W15), for a slot
// (none, i < 0: no match): a snapshot of its two words. A count at a later unit than its
// event's goes in with the drip log cut to the bare marker, by one 16-byte
// CAS of both words or under a hold of word1 that stores word1 after the
// cut. slotWords, whose re-read of word0 may differ within its unit, would
// return the first word0 with the word1 loaded after such a cut: the log
// that still holds the event beside the register that counts it at another
// unit, a pair that never held. Here a re-read that differs within the unit
// is tried again, the three loads in place, up to 4 attempts. A re-read
// equal to the first load returns the two words, which held together when
// word1 was loaded. A fingerprint, displaced bit or tag that no longer
// match (a busy word1 among them), or a re-read in another unit, return
// false, as slotWords does, and the caller looks again; a hand-over of the
// slot within the unit meets the first on the attempt after it, once, since
// the key has left the slot. Once the attempts are spent, the last
// attempt's first word0 is returned with its word1, the pair slotWords
// returns for the same loads: a false return there would refuse a key that
// still holds the slot, and its readers (read, lookupStable) would spin on
// a key whose word0 keeps changing. So the old log is paired with the cut's
// count only if word0 changes within its unit on all four attempts and the
// cut lands in the last.
func (f *Filter) slotWordsSnap(i int, fpd, tg uint64) (w0, w1 uint64, ok bool) {
	if i < 0 {
		return 0, 0, false
	}
	w := f.words[i : i+2 : i+2] // one bounds check for every load
	for try := 0; ; try++ {
		w0 = atomic.LoadUint64(&w[0])
		if testHookSlotRead != nil {
			testHookSlotRead(i)
		}
		w1 = atomic.LoadUint64(&w[1])
		if w0>>47 != fpd || w1>>tagShift != tg {
			return w0, w1, false
		}
		a := atomic.LoadUint64(&w[0])
		if a == w0 {
			return w0, w1, true
		}
		if a>>47 != fpd || f.unitOf(a&tsMask) != f.unitOf(w0&tsMask) {
			return w0, w1, false // another key, or a realign, between the loads, as in slotWords
		}
		if w16On && regrowOn && try == 0 { // lab/sw W16: the first attempt's re-read differs within the unit
			w16Count(w16Snap)
		}
		if w16Off == "snap" || try == 3 {
			return w0, w1, true // the attempts are spent: slotWords' pair, the first word0 with its word1
		}
	}
}

// clearSat clears the saturated bit of the slot at word index i if it still
// holds fpd (fingerprint and displaced bit: word0>>47, as bump checks), and
// returns the bit as left. The caller read the bit set: a slot handed to
// another key since answers true, for the key's words went with the bit (a
// move or an eviction copies both), and a later touch of the key clears it
// there. Before, it answered false, and the touch read Saturated false over a
// spilled register. It clears only while no bucket is hot, in one step with
// the word1 that says so (swap2). By a CAS of word0 alone, the clear could
// come after two later touches, one that filled the newest bucket and one that
// spilled: that one found the bit still set and left it, and the clear took
// it. The count that sets the bit writes it in the same step as its register
// (bump, realign). The bit is never set here: set after the count, on whatever
// the slot held by then, it was lost when a move or an eviction took the key's
// words between the two, and a window that missed the spill then read below
// the truth.
func (f *Filter) clearSat(i int, fpd uint64) bool {
	for {
		w0 := atomic.LoadUint64(&f.words[i])
		if w0>>47 != fpd {
			return true // the key moved on with the bit
		}
		if w0&satBit == 0 {
			return false
		}
		w1 := atomic.LoadUint64(&f.words[i+1])
		if w1>>tagShift == tagBusy || hot(w1) {
			return true // a busy word1 (realign) may come back with a hot bucket
		}
		if testHookClearing != nil {
			testHookClearing(i)
		}
		if f.swap2(i, w0, w1, w0^satBit, w1, w1>>tagShift) {
			return false
		}
	}
}

// locate returns the word index of h's slot, or -1: an undisplaced entry in
// the primary line or a displaced one in the alternate line.
func (f *Filter) locate(h, fp, tg uint64) int {
	i, _ := f.locateAt(h, fp, tg)
	return i
}

// locateAt is locate, with the fingerprint and displaced bit it matched
// (fpd, word0>>47): what a later load of the slot must still hold.
func (f *Filter) locateAt(h, fp, tg uint64) (int, uint64) {
	p := f.primary(h)
	if i := f.find(p, fp<<1, tg); i >= 0 {
		return i, fp << 1
	}
	return f.find(f.alt(p, fp), fp<<1|1, tg), fp<<1 | 1
}

// locateBoth is locateAt reading both lines every time (ConstantTime).
func (f *Filter) locateBoth(h, fp, tg uint64) (int, uint64) {
	p := f.primary(h)
	i := f.find(p, fp<<1, tg)
	j := f.find(f.alt(p, fp), fp<<1|1, tg)
	if i >= 0 {
		return i, fp << 1
	}
	return j, fp<<1 | 1
}

// find returns the word index of the slot in line whose fingerprint and
// displaced bit equal fpd and whose tag is tg, or -1. The tag lives in word1
// of the same cache line, so identity is effectively 28 bits at no extra
// memory traffic.
func (f *Filter) find(line, fpd, tg uint64) int {
	base := int(line * wordsPerLine)
	w := f.words[base : base+wordsPerLine : base+wordsPerLine]
	for s := 0; s < wordsPerLine; s += 2 {
		if atomic.LoadUint64(&w[s])>>47 == fpd && atomic.LoadUint64(&w[s+1])>>tagShift == tg {
			return base + s
		}
	}
	return -1
}

// primary is h's home line. It uses hash bits 0..35, disjoint from the
// fingerprint (48..63) and tag (36..47), so keys sharing a line share no
// identity bits. Multiply-shift lets the table be any size.
func (f *Filter) primary(h uint64) uint64 {
	hi, _ := bits.Mul64(h<<28, f.lines) // bits 0..35 moved to the top
	return hi
}

// alt is the other candidate line for fp stored in line. It depends only on
// (line, fp), as in cuckoo filters, so a stored entry can be relocated
// without knowing its key: alt(l) = (x - l) mod lines is its own inverse.
// For one or two lines per fp, alt(l) == l; those keys get one line.
func (f *Filter) alt(line, fp uint64) uint64 {
	x, _ := bits.Mul64(mix64(fp*0x9e3779b97f4a7c15), f.lines)
	if x >= line {
		return x - line
	}
	return x + f.lines - line
}

func fingerprint(h uint64) uint64 {
	if fp := h >> 48; fp != 0 {
		return fp
	}
	return 1
}

// tag is 12 more fingerprint bits, kept in word1: with the 16-bit fp the
// slot identity is 28 bits. tagBusy is reserved; keys that would have it
// share the tag below.
func tag(h uint64) uint64 {
	t := h >> 36 & (1<<tagBits - 1)
	return t ^ (t+1)>>tagBits
}

// age is now-ts, or 0 if ts is ahead (a caller with a slightly stale clock).
func age(now, ts uint64) uint64 {
	if now < ts {
		return 0
	}
	return now - ts
}

func mix64(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

// stashID packs a key's identity: primary line (< 2^36) | fp | tag.
func (f *Filter) stashID(h, fp, tg uint64) uint64 {
	return f.primary(h)<<28 | fp<<tagBits | tg
}

// slotID is stashID for the entry in a slot of line, without its key.
func (f *Filter) slotID(line, w0, w1 uint64) uint64 {
	if w0&dispBit != 0 {
		line = f.alt(line, w0>>48)
	}
	return line<<28 | w0>>48<<tagBits | w1>>tagShift
}
