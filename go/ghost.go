package temporalfilter

import (
	"math/bits"
	"sync"
	"sync/atomic"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

// Ghost table: an overflow store that keeps each dropped history as a
// 21-bit entry (14-bit fingerprint, 5-bit event count, 2-bit time slice),
// three to a word, in buckets of one cache line (8 words: a floor and 23
// entries). It takes the count-min sketch's bytes, but a key's answer comes
// from its own entries instead of counters shared with every other dropped
// key, so a flood adds no noise: only a fingerprint collision (about live
// entries / 16384 per bucket read) or a bucket's floor can raise a key that
// never spilled.
//
// Each history has two candidate buckets and goes to the one with fewer
// live entries, and a read covers both, so buckets fill evenly: no floor
// rose with the table 93% full, where one bucket per history had floored
// histories at 64% (verify/expected/flood-sizing.txt). Reading two buckets
// doubles fingerprint matches (about 0.3% of keys once the table is full).
// When both are full the lightest history in them (newcomer included)
// leaves, and its bucket's floor keeps the largest count that left. A
// bucket has three floors, 7 bits each in entry 0's place, and a history's
// fingerprint picks its floor: every key reading the bucket adds its own
// floor to Upper, so a raised floor reaches a third of the bucket's keys,
// and Upper never reads below the truth for a key with at most one history
// in a floor. A key floored more than once in the same floor can read low
// by all but its largest floored history; summing floors instead closes
// that, but light floods then push every floor to 31 and deny every new key
// (docs/record/decisions.md). Floored counts the histories that left to a floor:
// from the first, strict limits deny the keys that read it.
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
	ghSubBits   = ghCntBits + ghSlBits // a floor: count and slice, no fingerprint
	ghSubMask   = 1<<ghSubBits - 1
	ghSubMax    = ghEntryBits / ghSubBits // floors that fit in entry 0
	// ghLanes puts a fingerprint in each of a word's three entry lanes:
	// cpu.GhScan's pattern is fp * ghLanes.
	ghLanes = 1<<(ghCntBits+ghSlBits) | 1<<(ghEntryBits+ghCntBits+ghSlBits) | 1<<(2*ghEntryBits+ghCntBits+ghSlBits)
)

type ghost struct {
	words    []uint64
	nb       uint64 // buckets
	choices  int    // candidate buckets per history: 1, or 2 (the default)
	sub      int    // floors per bucket, picked by fingerprint: 1..3
	sliceLen uint64
	horizon  uint64
	scan     bool          // read with cpu.GhScan (set by ghostTable: amd64, not ConstantTime, not a race build)
	epoch    atomic.Uint64 // newest slice + 1 seen by an add (0: none)
	until    atomic.Uint64 // tick before which an entry may be live
	// Every read loads the fields above; the ones below are written by adds,
	// so they keep off the readers' line.
	_        [64]byte
	mu       sync.Mutex
	sat      atomic.Bool // some entry saturated (count is a floor); stored once
	hasFloor atomic.Bool // some history left to a floor; set before its floor is written, read by estimate
	_        [64]byte
	floored  atomic.Uint64 // histories that left to a bucket's floor
	_        [56]byte
}

// slView is one call's decode of the four 2-bit slice codes against its
// epoch: each code's slice (real) and whether its events can be within the
// window (live).
type slView struct {
	real [4]uint64
	live [4]bool
}

// view decodes the four slice codes against epoch ep for window and now: an
// entry e decodes as real[e&3] and live[e&3], as real(e, ep) and live do.
func (g *ghost) view(ep, window, now uint64) (v slView) {
	cur := ep - 1
	for c := range uint64(4) {
		r := cur - (cur-c)&3
		v.real[c] = r
		v.live[c] = g.live(r, window, now)
	}
	return v
}

// newGhost sizes the table to bytes (rounded down to whole buckets).
func newGhost(bytes, horizon uint64, choices, sub int) *ghost {
	nb := max(1, bytes/(ghWords*8))
	w := hugeWords(int(nb * ghWords))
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

// scanEstimate is estimate's read with cpu.GhScan (g.scan), for the key's
// buckets and fingerprint (slot). The scan tests the fingerprint against
// all 46 entries at once and loads each bucket's floors' word after them,
// as the loop does. If an entry may hold the fingerprint, the loop reads
// the buckets again. If none can, only the floors are decoded, as the loop
// decodes them, so the answer is the loop's for the same words: with no
// floor, none; else the floors' Upper, re-checked against the epoch first
// and counted only if floored, loaded after them, is above 0 (as the loop's
// hasFloor: raiseFloor counts a floor before it writes it).
func (g *ghost) scanEstimate(bases [2]int, nb int, fp, window, now uint64) (r Result, ok bool) {
	for {
		ep := g.epoch.Load()
		if ep == 0 || now > g.until.Load() {
			return Result{}, false
		}
		if testHookGhostScanning != nil {
			testHookGhostScanning()
		}
		hit, wa, wb := cpu.GhScan(&g.words[bases[0]], &g.words[bases[1]], fp*ghLanes)
		if hit {
			return g.loopEstimate(bases, nb, fp, window, now)
		}
		sh := g.floorShift(fp)
		fa, fb := wa>>sh&ghSubMask, wb>>sh&ghSubMask
		if nb == 1 {
			fb = 0 // one bucket, scanned twice
		}
		if fa|fb == 0 {
			return Result{}, false
		}
		if testHookGhostRead != nil {
			testHookGhostRead()
		}
		if g.epoch.Load() != ep {
			continue
		}
		if g.floored.Load() == 0 {
			return Result{}, false
		}
		for _, e := range [2]uint64{fa, fb} {
			if e != 0 && g.live(g.real(e, ep), window, now) {
				c := int(ghCnt(e))
				r.Upper += c
				r.Saturated = r.Saturated || c == ghCntMax
			}
		}
		if r.Upper == 0 {
			return Result{}, false
		}
		return r, true
	}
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

// at returns entry k (0..23) of the bucket at base; k 0 holds the floors.
func (g *ghost) at(base, k int) (w *uint64, sh uint) {
	return &g.words[base+k/ghPerWord], uint(k%ghPerWord) * ghEntryBits
}

// floorShift is the bit offset, in a bucket's first word, of the floor that
// covers fingerprint fp.
//
// A switch on the floor count, so each remainder is by a constant (a
// multiply) rather than a division.
func (g *ghost) floorShift(fp uint64) uint {
	switch g.sub {
	case 3:
		return uint(fp%3) * ghSubBits
	case 2:
		return uint(fp&1) * ghSubBits
	}
	return 0
}

// floorOf is the live floor covering fp in the bucket at base, at epoch ep.
func (g *ghost) floorOf(base int, fp, ep, now uint64) uint64 {
	e := atomic.LoadUint64(&g.words[base]) >> g.floorShift(fp) & ghSubMask
	if e == 0 || !g.live(g.real(e, ep), g.horizon, now) {
		return 0
	}
	return ghCnt(e)
}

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
	counted := false // an earlier pass counted, in floored, the history this add pushes out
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
		v := g.view(ep, g.horizon, now)
		if h := testHookGhostAdding; h != nil {
			h()
		}
		// One pass over both buckets: a matching entry to merge into, else
		// the less loaded bucket's free or dead entry, else the lightest live
		// entry of either.
		var free, live [2]int
		victim, vb := -1, 0
		vc, vsl := uint64(ghCntMax+1), uint64(0)
		// Word by word: one load per word, its entries decoded from it in
		// order (word 0's first lane holds the floors); a word with every
		// entry empty is skipped, its first entry free.
		for bi, base := range bases[:nb] {
			free[bi] = -1
			for wi := range ghWords {
				w := &g.words[base+wi]
				old := atomic.LoadUint64(w)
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
					if e == 0 || !v.live[e&3] {
						if free[bi] < 0 {
							free[bi] = k
						}
						continue
					}
					live[bi]++
					if ghFP(e) == fp {
						esl := max(v.real[e&3], sl)
						ne := ghEntry(fp, min(ghCntMax, ghCnt(e)+n), esl)
						if g.epoch.Load() == ep && atomic.CompareAndSwapUint64(w, old, old&^(ghEntryMask<<sh)|ne<<sh) {
							return
						}
						continue outer
					}
					if c := ghCnt(e); c < vc || c == vc && v.real[e&3] < vsl {
						victim, vb, vc, vsl = k, bi, c, v.real[e&3]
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
			if e != 0 && v.live[e&3] {
				continue // taken meanwhile
			}
			if g.epoch.Load() == ep && atomic.CompareAndSwapUint64(w, old, old&^(ghEntryMask<<sh)|ghEntry(fp, n, sl)<<sh) {
				return
			}
			continue
		}
		if g.epoch.Load() != ep {
			continue
		}
		// Full: the lightest history leaves (the newcomer if it is the
		// lightest) and its bucket's floor rises to cover it. The floor goes
		// up first, and a read loads it last, so no reader sees the history
		// in neither place.
		if n <= vc {
			// The newcomer may go to either bucket's floor: the one already
			// higher, so a clean bucket stays clean.
			fb := 0
			if nb > 1 && g.floorOf(bases[1], fp, ep, now) > g.floorOf(bases[0], fp, ep, now) {
				fb = 1
			}
			g.raiseFloor(bases[fb], fp, n, sl, now, counted)
			return
		}
		w, sh := g.at(bases[vb], victim)
		old := atomic.LoadUint64(w)
		e := old >> sh & ghEntryMask
		if ghCnt(e) != vc || ghFP(e) == fp {
			continue
		}
		g.raiseFloor(bases[vb], ghFP(e), vc, v.real[e&3], now, counted)
		counted = true
		if g.epoch.Load() == ep && atomic.CompareAndSwapUint64(w, old, old&^(ghEntryMask<<sh)|ghEntry(fp, n, sl)<<sh) {
			return
		}
	}
}

// raiseFloor lifts the bucket's floor covering fingerprint fp to at least
// n events, live until slice sl's events expire. It counts in floored the
// history that leaves to it, unless an earlier pass of the same add did
// (counted): an add pushes out one history, but a pass that raises a floor is
// repeated if the entry's word changed under it, as word 0, which holds the
// floors too, does whenever the raise writes (TestGhostFlooredOnce).
func (g *ghost) raiseFloor(base int, fp, n, sl, now uint64, counted bool) {
	if !g.hasFloor.Load() {
		g.hasFloor.Store(true)
	}
	if !counted { // before the floor is written: see estimate
		g.floored.Add(1)
	}
	w, sh := &g.words[base], g.floorShift(fp)
	for {
		ep := g.epoch.Load() // as in add: a floor written after the epoch moved must not read as dead
		if h := testHookGhostFloor; h != nil {
			h()
		}
		old := atomic.LoadUint64(w)
		e := old >> sh & ghSubMask
		c, fsl := uint64(0), sl
		if e != 0 && g.live(g.real(e, ep), g.horizon, now) {
			c, fsl = ghCnt(e), max(sl, g.real(e, ep))
		}
		ne := ghEntry(0, max(c, n), fsl)
		if ne == e || g.epoch.Load() == ep && atomic.CompareAndSwapUint64(w, old, old&^(ghSubMask<<sh)|ne<<sh) {
			return
		}
	}
}

// advance moves the epoch to slice ns, first clearing every entry that is
// dead by then (so the 2-bit slices of the rest decode unambiguously).
func (g *ghost) advance(ns uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ep := g.epoch.Load()
	if ep >= ns+1 {
		return
	}
	if ep != 0 {
		for i := range g.words {
			for {
				old := atomic.LoadUint64(&g.words[i])
				nw := old
				for k := range ghPerWord {
					sh, n, mask := uint(k)*ghEntryBits, 1, uint64(ghEntryMask)
					if k == 0 && i%ghWords == 0 { // the floors, each with its own slice
						n, mask = ghSubMax, ghSubMask
					}
					for range n {
						if e := old >> sh & mask; e != 0 && g.real(e, ep)+2 < ns {
							nw &^= mask << sh
						}
						sh += ghSubBits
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

// Test hooks, if set: testHookGhostRead runs after estimate loads its
// buckets, before it checks the epoch again; testHookGhostReading after it
// loads a bucket's other words, before word 0, which holds the floors
// (TestGhostReadAcrossFloor); testHookGhostAdding after an add's pass loads
// the epoch, before it scans its buckets; testHookGhostFloor after a floor
// raise loads the epoch, before it loads the floor. The last two open the
// window an epoch move must not slip into: what the pass loads next it
// decodes against an epoch that may no longer be current
// (TestGhostAddAcrossEpoch, TestGhostFloorAcrossEpoch, TestGhostEpochRace).
var testHookGhostRead, testHookGhostReading, testHookGhostAdding, testHookGhostFloor func()

// testHookGhostScanning, if set, runs after scanEstimate loads the epoch,
// before the scan (TestGhostScanAcrossEpoch).
var testHookGhostScanning func()

// estimate is id's dropped events within window: matching entries count in
// Count and Upper, the floors in Upper only. It loads both candidate lines
// whatever they hold, so its loads don't depend on the key (ConstantTime);
// decoding them does, inside the pad.
//
// The lines are decoded against the epoch they were loaded under: if an add
// moved it on meanwhile, they are loaded again. Against the new epoch, an
// entry its sweep cleared after the load decoded as four slices younger, so
// a history dead for a horizon read as live; against the old one, an entry
// written for the new epoch decodes as four slices older, dead
// (TestGhostReadAcrossEpoch). An add moves the epoch at most once per slice,
// so a read loads again at most once per slice.
//
// Each line's word 0, which holds the floors, is loaded last. An add that
// pushes a history out of a full bucket raises the floor over it, then
// overwrites its entry: a read that finds the entry overwritten loads the
// floor after that, raised. Loaded first, the floor could be the old one and
// the entry gone, and Upper read below the truth (TestGhostReadAcrossFloor).
//
// With g.scan the read is scanEstimate's, which gives the same answer.
func (g *ghost) estimate(id, window, now uint64) (Result, bool) {
	bases, nb, fp := g.slot(id)
	if g.scan {
		return g.scanEstimate(bases, nb, fp, window, now)
	}
	return g.loopEstimate(bases, nb, fp, window, now)
}

// loopEstimate is estimate's read entry by entry, for the key's buckets
// and fingerprint (slot).
func (g *ghost) loopEstimate(bases [2]int, nb int, fp, window, now uint64) (r Result, ok bool) {
	var line [2][ghWords]uint64
	var ep uint64
	for {
		ep = g.epoch.Load()
		if ep == 0 || now > g.until.Load() {
			return Result{}, false
		}
		empty := true
		for bi, base := range bases[:nb] {
			for i := 1; i < ghWords; i++ {
				w := atomic.LoadUint64(&g.words[base+i])
				line[bi][i] = w
				if w != 0 {
					empty = false
				}
			}
			if testHookGhostReading != nil {
				testHookGhostReading()
			}
			w := atomic.LoadUint64(&g.words[base]) // the floors' word last
			line[bi][0] = w
			if w != 0 {
				empty = false
			}
		}
		// Both buckets empty: nothing to decode against the wrong epoch, so
		// no re-check. Only advance's sweep clears an entry, and only a dead one.
		if empty {
			return Result{}, false
		}
		if testHookGhostRead != nil {
			testHookGhostRead()
		}
		if g.epoch.Load() == ep {
			break
		}
	}
	// raiseFloor sets hasFloor before it writes a floor, and hasFloor is
	// loaded after the words: a load that holds a floor sees it set.
	// Entries 1 and 2 share word 0 with the floors; words 1-7 hold three
	// each (TestGhostScanLayout).
	hasFloor := g.hasFloor.Load()
	for bi := range nb {
		if hasFloor {
			if e := line[bi][0] >> g.floorShift(fp) & ghSubMask; e != 0 && g.live(g.real(e, ep), window, now) {
				c := int(ghCnt(e))
				r.Upper += c
				r.Saturated = r.Saturated || c == ghCntMax
			}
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
