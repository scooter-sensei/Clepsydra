package temporalfilter

import (
	"math/bits"
	"runtime"
	"sync"
	"sync/atomic"
)

// MorphGhost overflow table: each bucket is 256 B (32 words = 2,048 bits) and
// starts in EXACT mode, morphing individually to a 2,036-bit Bloom filter when
// it overflows, and resetting back to empty EXACT mode once advance expires its
// newest entry. It occupies the exact same byte budget as the legacy count-min
// sketch / 64 B ghost table (plus a 4 KB reader-visible seqlock array ver).
//
// Header in LOW 16 bits of word 0 (loaded LAST by readers):
//
//	bit  0     : mode (0 = exact, 1 = Bloom)
//	bit  1     : sat (Bloom mode: some entry in this bucket saturated)
//	bits 2..3  : lastSlice (Bloom mode: mod-4 slice of newest entry)
//	bits 4..10 : maxCnt (Bloom mode: 7-bit 0..127 max count; 127 sets sat)
//	bit  11    : reset (transient, set only by advance under morphSeq odd)
//	bits 12..15: unused in exact mode; start of the 2,036 Bloom bits in Bloom mode
//
// Exact mode (mode == 0):
//   - 78 entries of 26 bits each (disp:1 | fp:18 | cnt:5 | sl:2), at bit offset
//     16 + idx*26 (16 + 78*26 = 2,044 bits, 4 unused bits at the top of word 31).
//   - Balanced 2-choice placement between home bucket b0 and involution
//     b1 = alt(b0, fp) = (off(fp) - b0) mod nb, keeping disp=0 in b0 and disp=1
//     in b1. Exact entries match both disp and fp.
//   - Writes to exact buckets hold bMu[b&63] and bracket updates with odd/even
//     ver[b&63], so lock-free readers never observe a torn 26-bit entry that
//     spans two uint64 words.
//
// Bloom mode (mode == 1):
//   - 2,036 Bloom bits (bits 12..2047), k = 6 hash functions on fp.
//   - Only disp=0 entries live in a bucket's Bloom filter: when a bucket morphs,
//     its live disp=0 entries (plus the triggering entry) populate the Bloom
//     image, and its live disp=1 entries are pushed onto a local work queue and
//     re-homed into their own b0 buckets (cascading if those are also full).
//   - Steady-state Bloom adds are lock-free and wait-free: header CAS first
//     (maxCnt/sat/lastSlice), then conditional atomic.OrUint64 on the k bits.
//     bloomIn[s] + resetting coordinate safely with advance's BLOOM -> EXACT
//     reset without touching ver[s] or morphSeq.
//
// Lock order (cycle-free): morphMu -> bMu[0] -> bMu[1] -> ... -> bMu[63].
//
// To evaluate 128 B buckets with 16-bit fingerprints, set ghWords = 16 and
// ghFPBits = 16; all derived constants adapt automatically (ghEntryBits = 24,
// ghMaxEntries = 42, ghBloomBits = 1012).

const (
	ghWords      = 32 // 256 B = 2,048 bits per bucket
	ghFPBits     = 18
	ghCntBits    = 5
	ghSlBits     = 2
	ghDispBits   = 1
	ghEntryBits  = ghFPBits + ghCntBits + ghSlBits + ghDispBits // 26
	ghHdrBits    = 16                                           // low 16 bits of word 0 in exact mode
	ghMaxEntries = (ghWords*64 - ghHdrBits) / ghEntryBits       // 78

	ghFPMask    = 1<<ghFPBits - 1
	ghCntMax    = 1<<ghCntBits - 1 // 31 (exact entry count ceiling)
	ghEntryMask = 1<<ghEntryBits - 1
	ghDispShift = ghFPBits + ghCntBits + ghSlBits // 23 (25 for 256 B)

	// Bloom header layout in low 12 bits of word 0 (bits 0..11).
	ghHdrMode      uint64 = 1 << 0
	ghHdrSat       uint64 = 1 << 1
	ghHdrSlShift   uint   = 2
	ghHdrSlMask    uint64 = 3 << ghHdrSlShift
	ghHdrCntShift  uint   = 4
	ghBloomCntBits        = 7
	ghBloomCntMax  uint64 = 1<<ghBloomCntBits - 1 // 127
	ghHdrCntMask   uint64 = ghBloomCntMax << ghHdrCntShift
	ghHdrReset     uint64 = 1 << 11 // transient reset marker (advance only)

	ghBloomOff  = 12
	ghBloomBits = ghWords*64 - ghBloomOff // 1,012 for 128 B (2,036 for 256 B)
	ghBloomK    = 6

	ghShards = 64
	// Kept for legacy callers that pass sub = ghSubMax.
	ghSubMax = 3

	certUnknown = 0 // fall back to ghost.estimate
	certClean   = 1 // no own entry and no live floor/Bloom hit at install
	certPal0    = 2 // no own entry; non-saturated summary sum in floorPal[0]
	certPal1    = 3 // no own entry; non-saturated summary sum in floorPal[1]
)

type paddedVersion struct {
	v atomic.Uint64
	_ [56]byte
}

type paddedInFlight struct {
	n atomic.Int64
	_ [56]byte
}

type morphItem struct {
	b   uint64
	fp  uint64
	n   uint64
	sl  uint64
	sat bool
}

type ghost struct {
	words    []uint64
	nb       uint64 // buckets
	choices  int    // candidate buckets per history: 1, or 2 (the default)
	sub      int    // retained for Config/snapshot shape compatibility
	sliceLen uint64
	horizon  uint64
	cert     []atomic.Uint64  // 2 bits per main-table slot, 32 slots per word
	floorPal [2]atomic.Uint64 // write-once immutable non-zero summary sums (1..126)
	ct       bool             // ConstantTime: always read both candidate buckets, no early exits
	_        [63]byte

	// Low-frequency metadata, isolated on its own cache line(s).
	epoch        atomic.Uint64 // newest slice + 1 seen by an add (0: none)
	until        atomic.Uint64 // tick before which an entry may be live
	exactBuckets atomic.Int64  // buckets currently in exact mode (starts at nb)
	morphSeq     atomic.Uint64 // even: quiescent; odd: morph or advance in progress
	resetting    atomic.Uint32 // 1 while advance drains bloomIn before zeroing expired Bloom buckets
	sat          atomic.Bool   // some entry saturated (checked before Store)
	_            [27]byte

	// Separate cache line so floored updates never contend with metadata reads.
	floored atomic.Uint64
	_       [56]byte

	morphMu sync.Mutex
	bMu     [ghShards]paddedMutex
	ver     [ghShards]paddedVersion
	bloomIn [ghShards]paddedInFlight
}

// newGhost sizes the table to bytes (rounded down to whole buckets).
// slots is the main table's slot count for the lazy 2-bit-per-slot cert side
// table (0 leaves cert nil, always certUnknown).
func newGhost(bytes, horizon uint64, choices, sub int, slots uint64) *ghost {
	nb := max(1, bytes/(ghWords*8))
	w := alignedWords(int(nb * ghWords))
	prefault(w)
	var cert []atomic.Uint64
	if slots > 0 {
		cert = make([]atomic.Uint64, (slots+31)/32)
		for i := 0; i < len(cert); i += 4096 / 8 {
			cert[i].Store(0)
		}
	}
	g := &ghost{
		words:    w,
		nb:       nb,
		choices:  max(1, min(choices, 2)),
		sub:      max(1, min(sub, ghSubMax)),
		sliceLen: (horizon + 1) / 2,
		horizon:  horizon,
		cert:     cert,
	}
	g.exactBuckets.Store(int64(nb))
	return g
}

func (g *ghost) certAt(slot uint64) uint64 {
	if g.cert == nil {
		return certUnknown
	}
	return (g.cert[slot>>5].Load() >> ((slot & 31) << 1)) & 3
}

func (g *ghost) setCert(slot, val uint64) {
	if g.cert == nil {
		return
	}
	w := &g.cert[slot>>5]
	sh := (slot & 31) << 1
	mask := uint64(3) << sh
	bits := (val & 3) << sh
	for {
		old := w.Load()
		if old&mask == bits || w.CompareAndSwap(old, old&^mask|bits) {
			return
		}
	}
}

// palCert returns certPal0 or certPal1 for a non-zero non-saturated summary
// sum in [1..126], claiming a free immutable palette slot if needed, or
// certUnknown if both slots already hold other sums.
func (g *ghost) palCert(sum uint64) uint64 {
	if sum == 0 || sum >= ghBloomCntMax {
		return certUnknown
	}
	for i := range g.floorPal {
		p := &g.floorPal[i]
		v := p.Load()
		if v == sum {
			return certPal0 + uint64(i)
		}
		if v == 0 && (p.CompareAndSwap(0, sum) || p.Load() == sum) {
			return certPal0 + uint64(i)
		}
	}
	return certUnknown
}

func ghEntry(fp, cnt, sl, disp uint64) uint64 {
	return (disp&1)<<ghDispShift | (fp&ghFPMask)<<(ghCntBits+ghSlBits) | (cnt&ghCntMax)<<ghSlBits | sl&3
}
func ghDisp(e uint64) uint64 { return e >> ghDispShift & 1 }
func ghFP(e uint64) uint64   { return e >> (ghCntBits + ghSlBits) & ghFPMask }
func ghCnt(e uint64) uint64  { return e >> ghSlBits & ghCntMax }

func ghLoadEntry(line *[ghWords]uint64, idx int) uint64 {
	bit := ghHdrBits + idx*ghEntryBits
	wi, sh := bit/64, uint(bit%64)
	v := line[wi] >> sh
	if sh+ghEntryBits > 64 {
		v |= line[wi+1] << (64 - sh)
	}
	return v & ghEntryMask
}

func ghSetEntry(line *[ghWords]uint64, idx int, val uint64) {
	bit := ghHdrBits + idx*ghEntryBits
	wi, sh := bit/64, uint(bit%64)
	val &= ghEntryMask
	line[wi] = line[wi]&^(ghEntryMask<<sh) | val<<sh
	if sh+ghEntryBits > 64 {
		rem := uint(64 - sh)
		line[wi+1] = line[wi+1]&^(ghEntryMask>>rem) | val>>rem
	}
}

func ghBloomPos(fp uint64, i int) uint {
	p, _ := bits.Mul64(mix64(fp+uint64(i)*0x9e3779b97f4a7c15), ghBloomBits)
	return ghBloomOff + uint(p)
}

func (g *ghost) alt(b, fp uint64) uint64 {
	off, _ := bits.Mul64(mix64(fp^0x2545f4914f6cdd1d), g.nb)
	if off >= b {
		return off - b
	}
	return off + g.nb - b
}

// slot returns id's home bucket b0, involution alternate bucket b1 (equal to b0
// when choices == 1 or on a self-loop), distinct bucket count nb (1 or 2), and
// non-zero fingerprint fp.
func (g *ghost) slot(id uint64) (b0, b1 uint64, nb int, fp uint64) {
	x := mix64(id ^ 0x5bd1e9955bd1e995)
	b0, _ = bits.Mul64(x, g.nb)
	fp = x & ghFPMask
	if fp == 0 {
		fp = 1
	}
	b1, nb = b0, 1
	if g.choices > 1 {
		if a := g.alt(b0, fp); a != b0 {
			b1, nb = a, 2
		}
	}
	return b0, b1, nb, fp
}

// real decodes an entry's or Bloom header's 2-bit slice against epoch ep (newest slice + 1).
func (g *ghost) real(e, ep uint64) uint64 {
	cur := ep - 1
	return cur - (cur-e)&3
}

// live: slice sl's events can be within window of now.
func (g *ghost) live(sl, window, now uint64) bool {
	end := sl*g.sliceLen + g.sliceLen - 1
	return age(now, end) <= min(window, g.horizon)
}

func (g *ghost) markSat() {
	if !g.sat.Load() {
		g.sat.Store(true)
	}
}

// storeEntry writes entry idx from line into g.words[base] using atomic stores.
// Caller must hold bMu[b&63] with ver[b&63] odd.
func (g *ghost) storeEntry(base, idx int, line *[ghWords]uint64) {
	bit := ghHdrBits + idx*ghEntryBits
	wi, sh := bit/64, uint(bit%64)
	atomic.StoreUint64(&g.words[base+wi], line[wi])
	if sh+ghEntryBits > 64 {
		atomic.StoreUint64(&g.words[base+wi+1], line[wi+1])
	}
}

func (g *ghost) loadExactLine(base int, line *[ghWords]uint64) {
	for i := range ghWords {
		line[i] = atomic.LoadUint64(&g.words[base+i])
	}
}

// add records a dropped history: n events, the newest at tick last.
func (g *ghost) add(id, n, last uint64, sat bool, now uint64) {
	if n == 0 || age(now, last) > g.horizon {
		return
	}
	sl := last / g.sliceLen
	if ns := max(now, last) / g.sliceLen; g.epoch.Load() < ns+1 {
		g.advance(ns)
	}
	if u := sl*g.sliceLen + g.sliceLen - 1 + g.horizon; g.until.Load() < u {
		for {
			cur := g.until.Load()
			if cur >= u || g.until.CompareAndSwap(cur, u) {
				break
			}
		}
	}
	b0, b1, nb, fp := g.slot(id)
	base0 := int(b0 * ghWords)
	for {
		ep := g.epoch.Load()
		if sl+3 < ep { // older than the live slices (caller far behind)
			return
		}
		if h := testHookGhostAdding; h != nil {
			h()
		}
		w0 := atomic.LoadUint64(&g.words[base0])
		if w0&ghHdrMode != 0 {
			if g.addBloom(b0, fp, n, sl, sat, ep) {
				return
			}
			continue
		}
		if g.addExact(b0, b1, nb, fp, n, sl, sat, ep, now) {
			return
		}
	}
}

// bloomHeaderUpdate updates a Bloom bucket's word 0 (maxCnt/sat/lastSlice) via
// CAS before setting Bloom bits. Returns false if the epoch changed or the
// bucket is no longer an active Bloom bucket (e.g. resetting/reset by advance).
func (g *ghost) bloomHeaderUpdate(base int, bn, sl uint64, bsat bool, ep uint64) bool {
	if bsat {
		g.markSat()
	}
	w0 := atomic.LoadUint64(&g.words[base])
	for {
		if g.epoch.Load() != ep || w0&(ghHdrMode|ghHdrReset) != ghHdrMode {
			return false
		}
		oldCnt := w0 >> ghHdrCntShift & ghBloomCntMax
		oldSl := w0 >> ghHdrSlShift & 3
		oldSat := w0&ghHdrSat != 0
		newCnt := max(oldCnt, bn)
		newSl := sl
		if oldCnt > 0 {
			if realOld := g.real(oldSl, ep); realOld > newSl {
				newSl = realOld
			}
		}
		newSat := oldSat || bsat || newCnt >= ghBloomCntMax
		nw0 := w0&^(ghHdrSat|ghHdrSlMask|ghHdrCntMask) | (newSl&3)<<ghHdrSlShift | newCnt<<ghHdrCntShift
		if newSat {
			nw0 |= ghHdrSat
		}
		if nw0 == w0 || atomic.CompareAndSwapUint64(&g.words[base], w0, nw0) {
			return true
		}
		w0 = atomic.LoadUint64(&g.words[base])
	}
}

func (g *ghost) bloomSetBits(base int, fp uint64) {
	for i := range ghBloomK {
		pos := ghBloomPos(fp, i)
		wp := &g.words[base+int(pos/64)]
		bit := uint64(1) << (pos % 64)
		if atomic.LoadUint64(wp)&bit == 0 {
			atomic.OrUint64(wp, bit)
		}
	}
}

// addBloom is the lock-free, wait-free Bloom fast path.
func (g *ghost) addBloom(b0, fp, n, sl uint64, sat bool, ep uint64) bool {
	if h := testHookGhostFloor; h != nil {
		h() // called before bloomIn++ so a hook advancing across slices cannot self-deadlock
	}
	if g.resetting.Load() != 0 {
		runtime.Gosched()
		return false
	}
	s := b0 & (ghShards - 1)
	g.bloomIn[s].n.Add(1)
	base0 := int(b0 * ghWords)
	bn := min(n, ghBloomCntMax)
	bsat := sat || n >= ghBloomCntMax
	if !g.bloomHeaderUpdate(base0, bn, sl, bsat, ep) {
		g.bloomIn[s].n.Add(-1)
		return false
	}
	g.bloomSetBits(base0, fp)
	g.bloomIn[s].n.Add(-1)
	return true
}

func (g *ghost) lockPair(b0, b1 uint64, nb int) (s0, s1 uint64, two bool) {
	s0 = b0 & (ghShards - 1)
	if nb > 1 {
		s1 = b1 & (ghShards - 1)
		if s1 != s0 {
			two = true
			if s0 < s1 {
				g.bMu[s0].Lock()
				g.bMu[s1].Lock()
			} else {
				g.bMu[s1].Lock()
				g.bMu[s0].Lock()
			}
			return s0, s1, true
		}
	}
	g.bMu[s0].Lock()
	return s0, s0, false
}

func (g *ghost) unlockPair(s0, s1 uint64, two bool) {
	if two {
		if s0 < s1 {
			g.bMu[s1].Unlock()
			g.bMu[s0].Unlock()
		} else {
			g.bMu[s0].Unlock()
			g.bMu[s1].Unlock()
		}
		return
	}
	g.bMu[s0].Unlock()
}

// minLiveSlice is the oldest slice whose events can fall within window of now.
func (g *ghost) minLiveSlice(window, now uint64) uint64 {
	w := min(window, g.horizon)
	if now <= w {
		return 0
	}
	return (now - w) / g.sliceLen
}

// scanExact finds a live matching (disp, fp) entry, the first free/dead slot,
// and the count of live entries in an exact bucket using a direct bit-stream
// scan (no division or modulo per entry).
func (g *ghost) scanExact(line *[ghWords]uint64, fp, disp, ep, now uint64) (matchIdx, freeIdx, liveCnt int) {
	const matchMask = uint64(1)<<ghDispShift | uint64(ghFPMask)<<(ghCntBits+ghSlBits)
	want := disp<<ghDispShift | fp<<(ghCntBits+ghSlBits)
	cur := ep - 1
	minSl := g.minLiveSlice(g.horizon, now)
	matchIdx, freeIdx = -1, -1
	wi := 0
	sh := uint(ghHdrBits)
	w := line[0]
	for k := range ghMaxEntries {
		e := w >> sh
		sh += ghEntryBits
		if sh >= 64 {
			sh -= 64
			wi++
			if wi < ghWords {
				w = line[wi]
				if sh > 0 {
					e |= w << (ghEntryBits - sh)
				}
			}
		}
		e &= ghEntryMask
		if e == 0 {
			if freeIdx < 0 {
				freeIdx = k
			}
			continue
		}
		sl := cur - (cur-e)&3
		if sl < minSl || sl > cur {
			if freeIdx < 0 {
				freeIdx = k
			}
			continue
		}
		liveCnt++
		if e&matchMask == want {
			matchIdx = k
		}
	}
	return matchIdx, freeIdx, liveCnt
}

// tryExactLocked inserts or merges into b0/b1 while holding their bMu lock(s).
// Returns (done, full): done=true means handled; full=true means b0 is exact
// and full with no match/space in b0 or b1 (caller should morph b0);
// (false, false) means epoch changed or b0 became Bloom (caller should retry).
func (g *ghost) tryExactLocked(b0, b1 uint64, nb int, s0, s1, fp, n, sl uint64, sat bool, ep, now uint64) (done, full bool) {
	if g.epoch.Load() != ep {
		return false, false
	}
	base0 := int(b0 * ghWords)
	w0 := atomic.LoadUint64(&g.words[base0])
	if w0&ghHdrMode != 0 {
		return false, false
	}
	en := n
	if sat || en >= ghCntMax {
		en = ghCntMax
	}
	var line0 [ghWords]uint64
	g.loadExactLine(base0, &line0)
	match0, free0, live0 := g.scanExact(&line0, fp, 0, ep, now)
	if match0 >= 0 {
		e := ghLoadEntry(&line0, match0)
		nc := ghCnt(e) + en
		if sat || nc >= ghCntMax {
			nc = ghCntMax
			g.markSat()
		}
		esl := max(g.real(e, ep), sl)
		ghSetEntry(&line0, match0, ghEntry(fp, nc, esl, 0))
		g.ver[s0].v.Add(1)
		g.storeEntry(base0, match0, &line0)
		g.ver[s0].v.Add(1)
		return true, false
	}

	b1Exact := false
	var base1, match1, free1, live1 int
	var line1 [ghWords]uint64
	if nb > 1 {
		base1 = int(b1 * ghWords)
		if atomic.LoadUint64(&g.words[base1])&ghHdrMode == 0 {
			b1Exact = true
			g.loadExactLine(base1, &line1)
			match1, free1, live1 = g.scanExact(&line1, fp, 1, ep, now)
			if match1 >= 0 {
				e := ghLoadEntry(&line1, match1)
				nc := ghCnt(e) + en
				if sat || nc >= ghCntMax {
					nc = ghCntMax
					g.markSat()
				}
				esl := max(g.real(e, ep), sl)
				ghSetEntry(&line1, match1, ghEntry(fp, nc, esl, 1))
				g.ver[s1].v.Add(1)
				g.storeEntry(base1, match1, &line1)
				g.ver[s1].v.Add(1)
				return true, false
			}
		}
	}

	if free0 >= 0 && (!b1Exact || free1 < 0 || live0 <= live1) {
		if sat || en >= ghCntMax {
			g.markSat()
		}
		ghSetEntry(&line0, free0, ghEntry(fp, en, sl, 0))
		g.ver[s0].v.Add(1)
		g.storeEntry(base0, free0, &line0)
		g.ver[s0].v.Add(1)
		return true, false
	}
	if b1Exact && free1 >= 0 {
		if sat || en >= ghCntMax {
			g.markSat()
		}
		ghSetEntry(&line1, free1, ghEntry(fp, en, sl, 1))
		g.ver[s1].v.Add(1)
		g.storeEntry(base1, free1, &line1)
		g.ver[s1].v.Add(1)
		return true, false
	}
	return false, true
}

func (g *ghost) addExact(b0, b1 uint64, nb int, fp, n, sl uint64, sat bool, ep, now uint64) bool {
	s0, s1, two := g.lockPair(b0, b1, nb)
	done, full := g.tryExactLocked(b0, b1, nb, s0, s1, fp, n, sl, sat, ep, now)
	g.unlockPair(s0, s1, two)
	if done {
		return true
	}
	if !full {
		return false
	}
	return g.morph(b0, b1, nb, fp, n, sl, sat, ep, now)
}

// morph converts full exact bucket b0 into a Bloom bucket, pushing all live
// disp=1 entries onto a local work queue and re-homing them into their own b0
// buckets (cascading if those are also full). Terminates in at most nb morphs.
func (g *ghost) morph(b0, b1 uint64, nb int, fp, n, sl uint64, sat bool, ep, now uint64) bool {
	g.morphMu.Lock()
	defer g.morphMu.Unlock()

	curEp := g.epoch.Load()
	if curEp != ep {
		return false
	}
	// Re-check under morphMu before bumping morphSeq odd: a concurrent add may
	// have morphed b0 or freed/matched a slot in b0/b1.
	s0, s1, two := g.lockPair(b0, b1, nb)
	done, full := g.tryExactLocked(b0, b1, nb, s0, s1, fp, n, sl, sat, ep, now)
	g.unlockPair(s0, s1, two)
	if done {
		return true
	}
	if !full {
		return false
	}

	g.morphSeq.Add(1) // odd: readers retry until all pushed disp=1 entries are placed
	morphed := int64(0)
	queue := []morphItem{{b: b0, fp: fp, n: n, sl: sl, sat: sat}}

	for len(queue) > 0 {
		item := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		base := int(item.b * ghWords)
		s := item.b & (ghShards - 1)

		g.bMu[s].Lock()
		w0 := atomic.LoadUint64(&g.words[base])
		if w0&ghHdrMode != 0 {
			// Target home bucket is already Bloom; morphMu prevents advance, so
			// bloomHeaderUpdate + bloomSetBits are safe against concurrent Bloom adds.
			g.bMu[s].Unlock()
			bn := min(item.n, ghBloomCntMax)
			bsat := item.sat || item.n >= ghBloomCntMax
			g.bloomHeaderUpdate(base, bn, item.sl, bsat, ep)
			g.bloomSetBits(base, item.fp)
			continue
		}

		var line [ghWords]uint64
		g.loadExactLine(base, &line)
		matchIdx, freeIdx, _ := g.scanExact(&line, item.fp, 0, ep, now)
		if matchIdx >= 0 {
			en := item.n
			if item.sat || en >= ghCntMax {
				en = ghCntMax
			}
			e := ghLoadEntry(&line, matchIdx)
			nc := ghCnt(e) + en
			if item.sat || nc >= ghCntMax {
				nc = ghCntMax
				g.markSat()
			}
			esl := max(g.real(e, ep), item.sl)
			ghSetEntry(&line, matchIdx, ghEntry(item.fp, nc, esl, 0))
			g.ver[s].v.Add(1)
			g.storeEntry(base, matchIdx, &line)
			g.ver[s].v.Add(1)
			g.bMu[s].Unlock()
			continue
		}
		if freeIdx >= 0 {
			en := item.n
			if item.sat || en >= ghCntMax {
				en = ghCntMax
				g.markSat()
			}
			ghSetEntry(&line, freeIdx, ghEntry(item.fp, en, item.sl, 0))
			g.ver[s].v.Add(1)
			g.storeEntry(base, freeIdx, &line)
			g.ver[s].v.Add(1)
			g.bMu[s].Unlock()
			continue
		}

		// Still full: build Bloom image from all live disp=0 entries + item,
		// and queue all live disp=1 entries for re-homing to alt(item.b, e.fp).
		var bloom [ghWords]uint64
		var maxCnt, maxSl uint64
		var anySat bool
		homeCount := uint64(0)
		addHome := func(hfp, hn, hsl uint64, hsat bool) {
			homeCount++
			if hn > maxCnt {
				maxCnt = hn
			}
			if hsl > maxSl {
				maxSl = hsl
			}
			if hsat || hn >= ghBloomCntMax {
				anySat = true
			}
			for i := range ghBloomK {
				pos := ghBloomPos(hfp, i)
				bloom[pos/64] |= uint64(1) << (pos % 64)
			}
		}

		for k := range ghMaxEntries {
			e := ghLoadEntry(&line, k)
			if e == 0 {
				continue
			}
			esl := g.real(e, ep)
			if !g.live(esl, g.horizon, now) {
				continue
			}
			efp, ec := ghFP(e), ghCnt(e)
			if ghDisp(e) == 0 {
				addHome(efp, ec, esl, ec == ghCntMax)
			} else {
				queue = append(queue, morphItem{
					b:   g.alt(item.b, efp),
					fp:  efp,
					n:   ec,
					sl:  esl,
					sat: ec == ghCntMax,
				})
			}
		}
		addHome(item.fp, min(item.n, ghBloomCntMax), item.sl, item.sat || item.n >= ghBloomCntMax)
		maxCnt = min(maxCnt, ghBloomCntMax)
		hdr := ghHdrMode | (maxSl&3)<<ghHdrSlShift | maxCnt<<ghHdrCntShift
		if anySat || maxCnt >= ghBloomCntMax {
			hdr |= ghHdrSat
			g.markSat()
		}
		bloom[0] |= hdr

		// Write Bloom words 1..ghWords-1 first, header word 0 last.
		g.ver[s].v.Add(1)
		for i := 1; i < ghWords; i++ {
			atomic.StoreUint64(&g.words[base+i], bloom[i])
		}
		atomic.StoreUint64(&g.words[base], bloom[0])
		g.ver[s].v.Add(1)
		g.bMu[s].Unlock()

		g.floored.Add(homeCount)
		morphed++
	}

	if morphed > 0 {
		g.exactBuckets.Add(-morphed)
	}
	g.morphSeq.Add(1) // even: readers may proceed
	return true
}

// advance moves the epoch to slice ns, clearing dead exact entries and
// resetting expired Bloom buckets back to empty exact mode.
func (g *ghost) advance(ns uint64) {
	g.morphMu.Lock()
	defer g.morphMu.Unlock()
	ep := g.epoch.Load()
	if ep >= ns+1 {
		return
	}
	g.morphSeq.Add(1)       // odd: readers retry
	defer g.morphSeq.Add(1) // even after epoch update
	if ep == 0 {
		g.epoch.Store(ns + 1)
		return
	}

	for s := range ghShards {
		g.bMu[s].Lock()
		g.ver[s].v.Add(1) // odd
	}
	var resetShards [ghShards]bool
	var resetBuckets []uint64
	for b := range g.nb {
		base := int(b * ghWords)
		w0 := atomic.LoadUint64(&g.words[base])
		if w0&ghHdrMode != 0 {
			for {
				if w0&ghHdrMode == 0 {
					break
				}
				sl := w0 >> ghHdrSlShift & 3
				if g.real(sl, ep)+2 >= ns {
					break
				}
				if atomic.CompareAndSwapUint64(&g.words[base], w0, w0|ghHdrReset) {
					resetShards[b&(ghShards-1)] = true
					resetBuckets = append(resetBuckets, b)
					break
				}
				w0 = atomic.LoadUint64(&g.words[base])
			}
			continue
		}
		var line [ghWords]uint64
		any := uint64(0)
		for i := range ghWords {
			w := atomic.LoadUint64(&g.words[base+i])
			line[i] = w
			any |= w
		}
		if any == 0 {
			continue
		}
		changed := false
		for k := range ghMaxEntries {
			if e := ghLoadEntry(&line, k); e != 0 && g.real(e, ep)+2 < ns {
				ghSetEntry(&line, k, 0)
				changed = true
			}
		}
		if changed {
			for i := 1; i < ghWords; i++ {
				atomic.StoreUint64(&g.words[base+i], line[i])
			}
			atomic.StoreUint64(&g.words[base], line[0])
		}
	}
	if len(resetBuckets) > 0 {
		g.resetting.Store(1)
		for s := range ghShards {
			if !resetShards[s] {
				continue
			}
			for g.bloomIn[s].n.Load() != 0 {
				runtime.Gosched()
			}
		}
		for _, b := range resetBuckets {
			base := int(b * ghWords)
			for i := 1; i < ghWords; i++ {
				atomic.StoreUint64(&g.words[base+i], 0)
			}
			atomic.StoreUint64(&g.words[base], 0)
		}
		g.exactBuckets.Add(int64(len(resetBuckets)))
		g.resetting.Store(0)
	}
	g.epoch.Store(ns + 1)
	for s := ghShards - 1; s >= 0; s-- {
		g.ver[s].v.Add(1) // even
		g.bMu[s].Unlock()
	}
}

// Test hooks, if set: testHookGhostRead runs after estimate loads its
// buckets, before it checks morphSeq/epoch again; testHookGhostReading after
// it loads a bucket's words 1..ghWords-1, before word 0; testHookGhostAdding
// after an add's pass loads the epoch, before inspecting word 0;
// testHookGhostFloor before a Bloom add increments bloomIn and updates word 0.
var testHookGhostRead, testHookGhostReading, testHookGhostAdding, testHookGhostFloor func()

// estimate returns id's dropped events within window.
//
// In steady Bloom mode (exactBuckets == 0, non-ConstantTime), it reads only
// home bucket b0 without touching ver or b1. While any bucket is exact (or in
// ConstantTime), it reads both b0 and b1, checking ver[s] if a bucket was in
// exact mode so torn 24-bit entries are retried. Word 0 is always loaded last.
func (g *ghost) estimate(id, window, now uint64) (r Result, ok bool) {
	b0, b1, nb, fp := g.slot(id)
	var line [2][ghWords]uint64
	var ep, ms uint64
	var readNb int
	for {
		ms = g.morphSeq.Load()
		if ms&1 != 0 {
			runtime.Gosched()
			continue
		}
		ep = g.epoch.Load()
		if ep == 0 || (!g.ct && now > g.until.Load()) {
			return Result{}, false
		}
		ex := g.exactBuckets.Load()
		if !g.ct && (ex == 0 || testHookGhostReading == nil) {
			base0 := int(b0 * ghWords)
			w0 := atomic.LoadUint64(&g.words[base0])
			if w0&ghHdrMode != 0 {
				hit := true
				for i := range ghBloomK {
					pos := ghBloomPos(fp, i)
					wi := int(pos / 64)
					w := w0
					if wi != 0 {
						w = atomic.LoadUint64(&g.words[base0+wi])
					}
					if w&(uint64(1)<<(pos%64)) == 0 {
						hit = false
						break
					}
				}
				var b0Res Result
				if hit {
					// Re-load header word after checking Bloom bits: addBloom updates
					// word 0 before setting bits, so a reader that sees all bits set
					// also sees the raised maxCnt/sat/lastSlice.
					w0 = atomic.LoadUint64(&g.words[base0])
					if w0&ghHdrMode == 0 {
						runtime.Gosched()
						continue
					}
					sl := w0 >> ghHdrSlShift & 3
					maxCnt := int(w0 >> ghHdrCntShift & ghBloomCntMax)
					if maxCnt > 0 && g.live(g.real(sl, ep), window, now) {
						b0Res = Result{
							Upper:     maxCnt,
							Saturated: w0&ghHdrSat != 0 || uint64(maxCnt) == ghBloomCntMax,
						}
					}
				}
				if ex == 0 {
					if testHookGhostRead != nil {
						testHookGhostRead()
					}
					if g.morphSeq.Load() == ms && g.epoch.Load() == ep {
						if b0Res.Upper == 0 {
							return Result{}, false
						}
						return b0Res, true
					}
					runtime.Gosched()
					continue
				}
				// ex > 0: b1 may still be exact and hold a disp=1 entry for id.
				var b1Res Result
				if nb > 1 {
					base1 := int(b1 * ghWords)
					w1Hdr := atomic.LoadUint64(&g.words[base1])
					if w1Hdr&ghHdrMode == 0 {
						s1 := b1 & (ghShards - 1)
						v1 := g.ver[s1].v.Load()
						if v1&1 != 0 {
							runtime.Gosched()
							continue
						}
						for i := 1; i < ghWords; i++ {
							line[1][i] = atomic.LoadUint64(&g.words[base1+i])
						}
						if testHookGhostReading != nil {
							testHookGhostReading()
						}
						w1Hdr = atomic.LoadUint64(&g.words[base1])
						line[1][0] = w1Hdr
						if w1Hdr&ghHdrMode != 0 || g.ver[s1].v.Load() != v1 {
							runtime.Gosched()
							continue
						}
						b1Res = g.scanExactEstimate(&line[1], fp, 1, ep, window, now)
					}
				}
				if testHookGhostRead != nil {
					testHookGhostRead()
				}
				if g.morphSeq.Load() == ms && g.epoch.Load() == ep {
					r.Upper = b0Res.Upper + b1Res.Upper
					r.Count = b1Res.Count
					r.Saturated = b0Res.Saturated || b1Res.Saturated
					r.Seen = b1Res.Seen
					if r.Upper == 0 {
						return Result{}, false
					}
					return r, true
				}
				runtime.Gosched()
				continue
			}
			// b0 is exact; fall through to full read (skipping Bloom b1 below).
		}
		readNb = nb
		if ex == 0 && !g.ct {
			readNb = 1
		}
		empty := true
		retry := false
		for bi := range readNb {
			b := b0
			if bi == 1 {
				b = b1
			}
			base := int(b * ghWords)
			s := b & (ghShards - 1)
			var v1 uint64
			checkVer := ex > 0 || g.ct
			if checkVer {
				v1 = g.ver[s].v.Load()
				if v1&1 != 0 {
					retry = true
					break
				}
			}
			if !g.ct && testHookGhostReading == nil && bi == 1 && atomic.LoadUint64(&g.words[base])&ghHdrMode != 0 {
				line[1][0] = ghHdrMode // Bloom b1 never holds disp=1 entries
				continue
			}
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
			w0 := atomic.LoadUint64(&g.words[base]) // header word last
			line[bi][0] = w0
			if w0 != 0 {
				empty = false
			}
			if checkVer && w0&ghHdrMode == 0 && g.ver[s].v.Load() != v1 {
				retry = true
				break
			}
		}
		if retry {
			runtime.Gosched()
			continue
		}
		if testHookGhostRead != nil {
			testHookGhostRead()
		}
		if g.morphSeq.Load() == ms && g.epoch.Load() == ep {
			if !g.ct && empty {
				return Result{}, false
			}
			break
		}
	}

	for bi := range readNb {
		hdr := line[bi][0]
		if hdr&ghHdrMode != 0 {
			// Only b0 ever stores id in its Bloom filter; b1 holds only disp=1
			// exact entries (never Bloom). In ConstantTime still probe all k bits.
			hit := uint64(0)
			if bi == 0 || g.ct {
				hit = 1
				for i := range ghBloomK {
					pos := ghBloomPos(fp, i)
					bit := (line[bi][pos/64] >> (pos % 64)) & 1
					hit &= bit
					if hit == 0 && !g.ct {
						break
					}
				}
			}
			if bi == 0 && hit != 0 {
				sl := hdr >> ghHdrSlShift & 3
				maxCnt := int(hdr >> ghHdrCntShift & ghBloomCntMax)
				if maxCnt > 0 && g.live(g.real(sl, ep), window, now) {
					// Like baseline floors, a Bloom match bounds Upper without
					// asserting Seen/Count/Degraded (it carries no per-key count).
					r.Upper += maxCnt
					r.Saturated = r.Saturated || hdr&ghHdrSat != 0 || uint64(maxCnt) == ghBloomCntMax
				}
			}
			continue
		}
		res := g.scanExactEstimate(&line[bi], fp, uint64(bi), ep, window, now)
		r.Upper += res.Upper
		r.Count += res.Count
		r.Saturated = r.Saturated || res.Saturated
	}
	if r.Upper == 0 {
		return Result{}, false
	}
	r.Seen = r.Count > 0
	return r, true
}

func (g *ghost) scanExactEstimate(line *[ghWords]uint64, fp, disp, ep, window, now uint64) (r Result) {
	const matchMask = uint64(1)<<ghDispShift | uint64(ghFPMask)<<(ghCntBits+ghSlBits)
	want := disp<<ghDispShift | fp<<(ghCntBits+ghSlBits)
	cur := ep - 1
	minSl := g.minLiveSlice(window, now)
	wi := 0
	sh := uint(ghHdrBits)
	w := line[0]
	for range ghMaxEntries {
		e := w >> sh
		sh += ghEntryBits
		if sh >= 64 {
			sh -= 64
			wi++
			if wi < ghWords {
				w = line[wi]
				if sh > 0 {
					e |= w << (ghEntryBits - sh)
				}
			}
		}
		e &= ghEntryMask
		if e&matchMask == want {
			sl := cur - (cur-e)&3
			if sl >= minSl && sl <= cur {
				c := int(ghCnt(e))
				r.Upper += c
				r.Count += c
				r.Saturated = r.Saturated || c == ghCntMax
			}
		}
	}
	r.Seen = r.Count > 0
	return r
}
