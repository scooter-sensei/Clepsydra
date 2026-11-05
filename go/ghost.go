package temporalfilter

import (
	"math/bits"
	"runtime"
	"sync"
	"sync/atomic"
)

// Ghost table: an overflow store that keeps each dropped history as a
// 21-bit entry (14-bit fingerprint, 5-bit event count, 2-bit time slice),
// three to a word, in buckets of one cache line (8 words: 23 entries, word
// 0's first lane unused). It takes the count-min sketch's bytes, but a key's
// answer comes from its own entries instead of counters shared with every
// other dropped key, so a flood adds no noise: only a fingerprint collision
// (about live entries / 16384 per bucket read) or a Bloom bucket's false
// positive can raise a key that never spilled.
//
// Each history has two candidate buckets and goes to the one with fewer
// live entries, and a read covers both, so buckets fill evenly. When both
// are full, one of them becomes a Bloom bucket (H2H-RESULTS.md H6): every
// live entry's fingerprint and the newcomer's set ghBloomK positions in a
// 448-bit Bloom filter over words 1-7, and word 0 keeps one summary, the
// largest count and newest slice of every history in it (with bit 63 set).
// A later add to it raises the summary (adding to it when the newcomer is
// already a member, so a key with two histories in it never reads low)
// and sets its positions. A key reading a Bloom bucket adds the summary to
// Upper only if all its positions are set: a floor that covers the keys of
// a Bloom filter, not a third of the bucket's. It stays a Bloom bucket
// until its summary's slice dies, when the epoch sweep clears it. Floored
// counts the histories that went into a Bloom bucket: from the first,
// strict limits deny the keys that read it.
//
// A conversion freezes the bucket first: bit 63 of word 0 (frozen while its
// first lane is empty), then of each word (an entry bucket never sets it:
// three entries fill 63 bits), so every add's CAS on a frozen word fails
// and it looks again, and a read that sees word 0 frozen, or changed
// across its loads, loads again.
//
// Time is kept per entry as the slice (Horizon/2) of the history's newest
// event, mod 4. epoch is the newest slice an add has seen; before an add
// moves it on, entries that are dead by then are swept, so live entries
// decode unambiguously against the current epoch (and only against it: see
// add). All events of a history count as long as its newest one is inside
// the window: Upper stays a bound, and Count reads a little high for
// windows shorter than the horizon.

const (
	ghFPBits    = 14
	ghCntBits   = 5
	ghSlBits    = 2
	ghEntryBits = ghFPBits + ghCntBits + ghSlBits // 21
	ghPerWord   = 3
	ghWords     = 8 // per bucket: one cache line
	ghEntries   = ghWords * ghPerWord
	ghCntMax    = 1<<ghCntBits - 1
	ghEntryMask = 1<<ghEntryBits - 1
	ghSubBits   = ghCntBits + ghSlBits // a summary: count and slice, no fingerprint
	ghSubMask   = 1<<ghSubBits - 1
	ghSubMax    = ghEntryBits / ghSubBits // (floors that fit in entry 0, before H6)

	ghTop       = 1 << 63            // word 0: a Bloom bucket (summary in lane 0), or frozen (lane 0 empty); other words: frozen, or a Bloom bucket's
	ghBloomK    = 4                  // positions per fingerprint
	ghBloomBits = (ghWords - 1) * 63 // words 1-7, bits 0-62 (bit 63 stays the freeze bit)
	ghLane0     = ghEntryMask        // word 0's first lane
	ghBloomSalt = 0x9e3779b97f4a7c15 // fingerprint to positions
)

type ghost struct {
	words    []uint64
	nb       uint64 // buckets
	choices  int    // candidate buckets per history: 1, or 2 (the default)
	sub      int    // (floors per bucket before H6; unused)
	sliceLen uint64
	horizon  uint64
	mu       sync.Mutex    // advance and conversions
	epoch    atomic.Uint64 // newest slice + 1 seen by an add (0: none)
	until    atomic.Uint64 // tick before which an entry may be live
	sat      atomic.Bool   // some entry saturated (count is a floor)
	floored  atomic.Uint64 // histories that went into a Bloom bucket
}

// newGhost sizes the table to bytes (rounded down to whole buckets).
func newGhost(bytes, horizon uint64, choices, sub int) *ghost {
	nb := max(1, bytes/(ghWords*8))
	w := alignedWords(int(nb * ghWords))
	prefault(w)
	return &ghost{
		words:    w,
		nb:       nb,
		choices:  max(1, min(choices, 2)),
		sub:      max(1, min(sub, ghSubMax)),
		sliceLen: (horizon + 1) / 2,
		horizon:  horizon,
	}
}

func ghEntry(fp, cnt, sl uint64) uint64 { return fp<<(ghCntBits+ghSlBits) | cnt<<ghSlBits | sl&3 }
func ghFP(e uint64) uint64              { return e >> (ghCntBits + ghSlBits) }
func ghCnt(e uint64) uint64             { return e >> ghSlBits & ghCntMax }

// A Bloom bucket's word 0: bit 63, the summary's count and slice (mod 4)
// in lane 0, and the summary's slice again, mod 2^42, in bits 21-62. The
// long slice is what reads and writes decode: with a 2-bit slice the word
// held only four values for a saturated count, so an add descheduled
// between its epoch check and its CAS found the same word again four
// slices later and wrote back an old slice over a new one (ABA); the long
// one doesn't repeat within 2^42 slices.
const (
	ghSumShift = ghEntryBits
	ghSumMask  = 1<<42 - 1
)

// ghSum is a Bloom bucket's word 0 for a summary of count c, newest slice sl.
func ghSum(c, sl uint64) uint64 {
	return ghTop | (sl&ghSumMask)<<ghSumShift | ghEntry(0, c, sl)
}

// sumSlice decodes a Bloom bucket's summary slice from word 0 w0 against
// epoch ep (newest slice + 1).
func sumSlice(w0, ep uint64) uint64 {
	cur := ep - 1
	return cur - (cur-w0>>ghSumShift)&ghSumMask
}

// ghFrozen: word 0 w0 is frozen (a conversion or a sweep is rewriting the
// bucket); ghBloom: it is a Bloom bucket's.
func ghFrozen(w0 uint64) bool { return w0&ghTop != 0 && w0&ghLane0 == 0 }
func ghBloom(w0 uint64) bool  { return w0&ghTop != 0 && w0&ghLane0 != 0 }

// ghBloomPos: fingerprint fp's positions in a Bloom bucket's 448 bits.
func ghBloomPos(fp uint64) (p [ghBloomK]uint) {
	x := mix64(fp ^ ghBloomSalt)
	for i := range ghBloomK {
		p[i] = uint((x >> (16 * i) & 0xffff) * ghBloomBits >> 16)
	}
	return p
}

// ghBloomHas: every position of fp is set in a Bloom bucket's words line
// (line[0] is word 0). Position p is bit p%63 of word 1+p/63: bit 63 of a
// word is never a position, so a bit set late (an add that outlived a sweep
// of its bucket) can't leave an entry bucket's word looking frozen.
func ghBloomHas(line *[ghWords]uint64, fp uint64) bool {
	for _, p := range ghBloomPos(fp) {
		if line[1+p/63]>>(p%63)&1 == 0 {
			return false
		}
	}
	return true
}

// slot: id's candidate buckets (first word index of each), how many are
// distinct, and its fingerprint (never 0). The first bucket and the
// fingerprint are the one-choice table's.
func (g *ghost) slot(id uint64) (base [2]int, nb int, fp uint64) {
	x := mix64(id ^ 0x5bd1e9955bd1e995)
	b, _ := bits.Mul64(x, g.nb)
	fp = x & (1<<ghFPBits - 1)
	if fp == 0 {
		fp = 1
	}
	base[0], base[1], nb = int(b*ghWords), int(b*ghWords), 1
	if g.choices > 1 {
		if b2, _ := bits.Mul64(mix64(id^0x2545f4914f6cdd1d), g.nb); b2 != b {
			base[1], nb = int(b2*ghWords), 2
		}
	}
	return base, nb, fp
}

// real decodes an entry's slice against epoch ep (newest slice + 1).
func (g *ghost) real(e, ep uint64) uint64 {
	cur := ep - 1
	return cur - (cur-e)&3
}

// live: slice sl's events can be within window of now.
func (g *ghost) live(sl, window, now uint64) bool {
	end := sl*g.sliceLen + g.sliceLen - 1
	return age(now, end) <= min(window, g.horizon)
}

// at returns entry k (0..23) of the bucket at base; k 0 is unused.
func (g *ghost) at(base, k int) (w *uint64, sh uint) {
	return &g.words[base+k/ghPerWord], uint(k%ghPerWord) * ghEntryBits
}

// floorShift is the bit offset of the floor that covered fingerprint fp
// before H6 (kept for the soak's model of a floor; see anonLive).
func (g *ghost) floorShift(fp uint64) uint { return uint(fp%uint64(g.sub)) * ghSubBits }

// add records a dropped history: n events, the newest at tick last.
func (g *ghost) add(id, n, last uint64, sat bool, now uint64) {
	if n == 0 || age(now, last) > g.horizon {
		return
	}
	// The epoch must reach the history's own slice, even when the caller's
	// clock is behind its newest event (an evictor with an older clock):
	// an entry from a slice past the epoch would decode four slices old,
	// dead to reads and free to the next add.
	sl := last / g.sliceLen
	if ns := max(now, last) / g.sliceLen; g.epoch.Load() < ns+1 {
		g.advance(ns)
	}
	if sat || n >= ghCntMax {
		n, sat = ghCntMax, true
		if !g.sat.Load() {
			g.sat.Store(true)
		}
	}
	if u := sl*g.sliceLen + g.sliceLen - 1 + g.horizon; g.until.Load() < u {
		for {
			cur := g.until.Load()
			if cur >= u || g.until.CompareAndSwap(cur, u) {
				break
			}
		}
	}
	bases, nb, fp := g.slot(id)
outer:
	for {
		// Entries' 2-bit slices are decoded against ep, so a write is
		// committed only if ep is still the epoch: an entry another add
		// wrote after moving the epoch on would read four slices old, dead,
		// and be overwritten.
		ep := g.epoch.Load()
		if sl+3 < ep { // older than the live slices (a caller far behind the others)
			return
		}
		// One pass over both buckets: a matching entry to merge into, else
		// the less loaded bucket's free or dead entry, else a Bloom bucket,
		// else one of the two becomes one.
		var free, live [2]int
		bloom := -1
		for bi, base := range bases[:nb] {
			free[bi] = -1
			if w0 := atomic.LoadUint64(&g.words[base]); ghFrozen(w0) {
				runtime.Gosched()
				continue outer
			} else if ghBloom(w0) {
				bloom = bi
				continue
			}
			for wi := range ghWords {
				w := &g.words[base+wi]
				old := atomic.LoadUint64(w)
				if old&ghTop != 0 { // a conversion is freezing the bucket
					runtime.Gosched()
					continue outer
				}
				k, sh := wi*ghPerWord, uint(0)
				if wi == 0 {
					k, sh = 1, ghEntryBits
				}
				if old>>sh == 0 {
					if free[bi] < 0 {
						free[bi] = k
					}
					continue
				}
				for ; sh < ghPerWord*ghEntryBits; k, sh = k+1, sh+ghEntryBits {
					e := old >> sh & ghEntryMask
					if e == 0 || !g.live(g.real(e, ep), g.horizon, now) {
						if free[bi] < 0 {
							free[bi] = k
						}
						continue
					}
					live[bi]++
					if ghFP(e) == fp {
						esl := max(g.real(e, ep), sl)
						ne := ghEntry(fp, min(ghCntMax, ghCnt(e)+n), esl)
						if g.epoch.Load() == ep && atomic.CompareAndSwapUint64(w, old, old&^(ghEntryMask<<sh)|ne<<sh) {
							return
						}
						continue outer
					}
				}
			}
		}
		bi := -1
		for i := range nb {
			if free[i] >= 0 && (bi < 0 || live[i] < live[bi]) {
				bi = i
			}
		}
		if bi >= 0 {
			w, sh := g.at(bases[bi], free[bi])
			old := atomic.LoadUint64(w)
			e := old >> sh & ghEntryMask
			if old&ghTop != 0 || e != 0 && g.live(g.real(e, ep), g.horizon, now) {
				continue // taken, or frozen, meanwhile
			}
			if g.epoch.Load() == ep && atomic.CompareAndSwapUint64(w, old, old&^(ghEntryMask<<sh)|ghEntry(fp, n, sl)<<sh) {
				return
			}
			continue
		}
		if g.epoch.Load() != ep {
			continue
		}
		// Full: into a Bloom bucket, or one of the two becomes one (the
		// first, as the one-choice table's).
		if bloom >= 0 {
			if g.bloomAdd(bases[bloom], fp, n, sl, ep) {
				return
			}
			continue
		}
		if g.convert(bases[0], fp, n, sl, now) {
			return
		}
	}
}

// stamp is the summary slice for a history of slice sl added at epoch ep:
// never older than the slice before the current one, so the sweep that
// follows can't clear a bucket an add is still writing (Upper only gains:
// the history's events read as newer).
func stamp(sl, ep uint64) uint64 {
	if ep >= 2 {
		return max(sl, ep-2)
	}
	return sl
}

// bloomAdd adds a history (fingerprint fp, n events, slice sl) to the Bloom
// bucket at base at epoch ep: the summary first, then its positions, so no
// read sees its positions set under a summary that doesn't cover it. A
// newcomer already a member adds to the summary, which may hold its
// earlier history. False if the bucket is no longer a Bloom bucket at ep.
func (g *ghost) bloomAdd(base int, fp, n, sl, ep uint64) bool {
	pos := ghBloomPos(fp)
	for {
		w0 := atomic.LoadUint64(&g.words[base])
		if !ghBloom(w0) || g.epoch.Load() != ep {
			return false
		}
		member := true
		for _, p := range pos {
			if atomic.LoadUint64(&g.words[base+1+int(p/63)])>>(p%63)&1 == 0 {
				member = false
				break
			}
		}
		e, ss := w0&ghLane0, sumSlice(w0, ep)
		c, esl := uint64(0), stamp(sl, ep)
		if ss+2 >= ep-1 { // the summary is live
			c, esl = ghCnt(e), max(esl, ss)
		}
		if member {
			c = min(ghCntMax, c+n)
		} else {
			c = max(c, n)
		}
		nw := ghSum(c, esl)
		if nw != w0 && !(g.epoch.Load() == ep && atomic.CompareAndSwapUint64(&g.words[base], w0, nw)) {
			continue // as add's writes: committed only at the epoch its slices were decoded against
		}
		break
	}
	for _, p := range pos {
		w := &g.words[base+1+int(p/63)]
		for {
			old := atomic.LoadUint64(w)
			if old>>(p%63)&1 != 0 || atomic.CompareAndSwapUint64(w, old, old|1<<(p%63)) {
				break
			}
		}
	}
	g.floored.Add(1)
	return true
}

// convert turns the full entry bucket at base into a Bloom bucket holding
// its live entries and the newcomer (fingerprint fp, n events, slice sl).
// False if the bucket changed first (the caller looks again).
func (g *ghost) convert(base int, fp, n, sl, now uint64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	ep := g.epoch.Load()
	w0 := atomic.LoadUint64(&g.words[base])
	if w0&ghTop != 0 || !atomic.CompareAndSwapUint64(&g.words[base], w0, w0|ghTop) {
		return false
	}
	var line [ghWords]uint64
	line[0] = w0
	for wi := 1; wi < ghWords; wi++ {
		w := &g.words[base+wi]
		for {
			old := atomic.LoadUint64(w)
			if atomic.CompareAndSwapUint64(w, old, old|ghTop) {
				line[wi] = old
				break
			}
		}
	}
	// Every live entry and the newcomer, with the count of each
	// fingerprint summed over them: a key with two entries here (a race of
	// two of its spills) must not read the larger alone.
	var fps, cnts [ghEntries + 1]uint64
	fps[0], cnts[0] = fp, n
	members, esl := 1, stamp(sl, ep)
	for wi := range ghWords {
		k := 0
		if wi == 0 {
			k = 1
		}
		for ; k < ghPerWord; k++ {
			e := line[wi] >> (uint(k) * ghEntryBits) & ghEntryMask
			if e == 0 || !g.live(g.real(e, ep), g.horizon, now) {
				continue
			}
			fps[members], cnts[members] = ghFP(e), ghCnt(e)
			members++
			esl = max(esl, g.real(e, ep))
		}
	}
	var nl [ghWords]uint64
	c := uint64(0)
	for i := range members {
		sum := uint64(0)
		for j := range members {
			if fps[j] == fps[i] {
				sum += cnts[j]
			}
		}
		c = max(c, min(sum, ghCntMax))
		for _, p := range ghBloomPos(fps[i]) {
			nl[1+p/63] |= 1 << (p % 63)
		}
	}
	// Every word of a Bloom bucket keeps bit 63: an add that scanned the
	// bucket as an entry bucket and loads one of its words after the
	// conversion sees no entry word there (as a frozen one) and looks
	// again, instead of writing an entry into the filter's bits.
	for wi := 1; wi < ghWords; wi++ {
		atomic.StoreUint64(&g.words[base+wi], nl[wi]|ghTop)
	}
	atomic.StoreUint64(&g.words[base], ghSum(c, esl))
	g.floored.Add(uint64(members))
	return true
}

// advance moves the epoch to slice ns, first clearing every entry that is
// dead by then (so the 2-bit slices of the rest decode unambiguously), and
// every Bloom bucket whose summary is.
func (g *ghost) advance(ns uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ep := g.epoch.Load()
	if ep >= ns+1 {
		return
	}
	if ep != 0 {
		for i := 0; i < len(g.words); i++ {
			if i%ghWords == 0 {
				if w0 := atomic.LoadUint64(&g.words[i]); ghBloom(w0) {
					if sumSlice(w0, ep)+2 < ns && atomic.CompareAndSwapUint64(&g.words[i], w0, ghTop) {
						for wi := 1; wi < ghWords; wi++ {
							atomic.StoreUint64(&g.words[i+wi], 0)
						}
						atomic.StoreUint64(&g.words[i], 0)
					}
					i += ghWords - 1
					continue
				}
			}
			for {
				old := atomic.LoadUint64(&g.words[i])
				nw := old
				for k := range ghPerWord {
					sh := uint(k) * ghEntryBits
					if k == 0 && i%ghWords == 0 {
						continue // word 0's first lane: unused in an entry bucket
					}
					if e := old >> sh & ghEntryMask; e != 0 && g.real(e, ep)+2 < ns {
						nw &^= ghEntryMask << sh
					}
				}
				if nw == old || atomic.CompareAndSwapUint64(&g.words[i], old, nw) {
					break
				}
			}
		}
	}
	g.epoch.Store(ns + 1)
}

// floors is what a Bloom bucket of id's adds to its Upper within window
// (H1 with H6): the summaries of id's candidate buckets that are Bloom
// buckets live within window with all of id's positions set, and whether
// one is saturated: estimate's Bloom part without its entries. floored is
// loaded first: a Bloom bucket that can hold the reading key's history took
// it before the key's install (an entry converted later is another key's:
// the key had none), and floored only grows.
func (g *ghost) floors(id, window, now uint64) (upper int, sat bool) {
	if g.floored.Load() == 0 {
		return 0, false
	}
	bases, nb, fp := g.slot(id)
	pos := ghBloomPos(fp)
	for {
		ep := g.epoch.Load()
		if ep == 0 || now > g.until.Load() {
			return 0, false
		}
		upper, sat = 0, false
		retry := false
		for bi := range nb {
			base := bases[bi]
			w0 := atomic.LoadUint64(&g.words[base])
			if ghFrozen(w0) {
				retry = true
				break
			}
			if !ghBloom(w0) || !g.live(sumSlice(w0, ep), window, now) {
				continue
			}
			member := true
			for _, p := range pos {
				if atomic.LoadUint64(&g.words[base+1+int(p/63)])>>(p%63)&1 == 0 {
					member = false
					break
				}
			}
			if atomic.LoadUint64(&g.words[base]) != w0 { // converted, raised or cleared under the loads
				retry = true
				break
			}
			if member {
				c := int(ghCnt(w0 & ghLane0))
				upper += c
				sat = sat || c == ghCntMax
			}
		}
		if retry {
			runtime.Gosched()
			continue
		}
		if g.epoch.Load() == ep { // decoded against the epoch they were loaded under (estimate)
			return upper, sat
		}
	}
}

// testHookGhostRead, if set, runs after estimate loads its buckets, before
// it checks the epoch again.
var testHookGhostRead func()

// load reads the buckets of bases at the epoch it returns (0: nothing
// live), loading again while a bucket is frozen or changes under the load,
// or the epoch moves: see estimate.
func (g *ghost) load(bases [2]int, nb int, now uint64, line *[2][ghWords]uint64) (ep uint64, empty bool) {
	for {
		ep = g.epoch.Load()
		if ep == 0 || now > g.until.Load() {
			return 0, true
		}
		empty = true
		frozen := false
		for bi, base := range bases[:nb] {
			for i := range line[bi] {
				w := atomic.LoadUint64(&g.words[base+i])
				line[bi][i] = w
				if w != 0 {
					empty = false
				}
			}
			frozen = frozen || ghFrozen(line[bi][0]) || atomic.LoadUint64(&g.words[base]) != line[bi][0]
		}
		if frozen {
			runtime.Gosched()
			continue
		}
		// Both buckets empty: nothing to decode against the wrong epoch, so
		// no re-check. Only advance's sweep clears an entry, and only a dead one.
		if empty {
			return ep, true
		}
		if testHookGhostRead != nil {
			testHookGhostRead()
		}
		if g.epoch.Load() == ep {
			return ep, false
		}
	}
}

// estimate is id's dropped events within window: matching entries count in
// Count and Upper, a Bloom bucket's summary (where id's positions are all
// set) in Upper only. It loads both candidate lines whatever they hold, so
// its loads don't depend on the key (ConstantTime); decoding them does,
// inside the pad.
//
// The lines are decoded against the epoch they were loaded under: if an add
// moved it on meanwhile, they are loaded again. Against the new epoch, an
// entry its sweep cleared after the load decoded as four slices younger, so
// a history dead for a horizon read as live; against the old one, an entry
// written for the new epoch decodes as four slices older, dead
// (TestGhostReadAcrossEpoch). An add moves the epoch at most once per slice,
// so a read loads again at most once per slice.
func (g *ghost) estimate(id, window, now uint64) (r Result, ok bool) {
	bases, nb, fp := g.slot(id)
	var line [2][ghWords]uint64
	ep, empty := g.load(bases, nb, now, &line)
	if empty {
		return Result{}, false
	}
	// Entries 1 and 2 share word 0 with its unused first lane; words 1-7
	// hold three each (TestGhostScanLayout).
	for bi := range nb {
		if w0 := line[bi][0]; ghBloom(w0) {
			if e := w0 & ghLane0; g.live(sumSlice(w0, ep), window, now) && ghBloomHas(&line[bi], fp) {
				c := int(ghCnt(e))
				r.Upper += c
				r.Saturated = r.Saturated || c == ghCntMax
			}
			continue
		}
		if w0 := line[bi][0]; w0>>ghEntryBits != 0 {
			if e := (w0 >> ghEntryBits) & ghEntryMask; e != 0 && ghFP(e) == fp && g.live(g.real(e, ep), window, now) {
				c := int(ghCnt(e))
				r.Upper += c
				r.Count += c
				r.Saturated = r.Saturated || c == ghCntMax
			}
			if e := (w0 >> (2 * ghEntryBits)) & ghEntryMask; e != 0 && ghFP(e) == fp && g.live(g.real(e, ep), window, now) {
				c := int(ghCnt(e))
				r.Upper += c
				r.Count += c
				r.Saturated = r.Saturated || c == ghCntMax
			}
		}
		for w := 1; w < ghWords; w++ {
			lw := line[bi][w]
			if lw == 0 {
				continue
			}
			if e := lw & ghEntryMask; e != 0 && ghFP(e) == fp && g.live(g.real(e, ep), window, now) {
				c := int(ghCnt(e))
				r.Upper += c
				r.Count += c
				r.Saturated = r.Saturated || c == ghCntMax
			}
			if e := (lw >> ghEntryBits) & ghEntryMask; e != 0 && ghFP(e) == fp && g.live(g.real(e, ep), window, now) {
				c := int(ghCnt(e))
				r.Upper += c
				r.Count += c
				r.Saturated = r.Saturated || c == ghCntMax
			}
			if e := (lw >> (2 * ghEntryBits)) & ghEntryMask; e != 0 && ghFP(e) == fp && g.live(g.real(e, ep), window, now) {
				c := int(ghCnt(e))
				r.Upper += c
				r.Count += c
				r.Saturated = r.Saturated || c == ghCntMax
			}
		}
	}
	if r.Upper == 0 {
		return Result{}, false
	}
	r.Seen = r.Count > 0
	return r, true
}

// anonLive: one of id's buckets is a Bloom bucket live within window whose
// positions for id are all set, so id may have histories there that its
// answer can't attribute to it (a floor's, before H6).
func (g *ghost) anonLive(id, window, now uint64) bool {
	bases, nb, fp := g.slot(id)
	var line [2][ghWords]uint64
	ep, empty := g.load(bases, nb, now, &line)
	if empty {
		return false
	}
	for bi := range nb {
		if w0 := line[bi][0]; ghBloom(w0) && g.live(sumSlice(w0, ep), window, now) && ghBloomHas(&line[bi], fp) {
			return true
		}
	}
	return false
}
