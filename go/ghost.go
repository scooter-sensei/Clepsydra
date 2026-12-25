package temporalfilter

import (
	"math/bits"
	"runtime"
	"sync"
	"sync/atomic"
)

// MorphGhost (1-choice, aligned 32-bit exact entries) overflow table: each
// bucket is 256 B (32 words = 2,048 bits) and starts in EXACT mode, morphing
// independently into a 2,036-bit Bloom filter when it fills, and resetting
// back to empty EXACT mode once advance expires its newest entry.
//
// Because every key maps to a single home bucket b0 (no alternate bucket, no
// disp bit, no cross-word entries, no cascading re-homing):
//   - Every exact entry lives wholly inside one aligned uint64 word, so no
//     reader-visible seqlock (ver) is needed.
//   - Morphing a full exact bucket updates only that bucket under its own
//     bMu[b0&63] lock in ~1 µs, writing Bloom words 1..31 first and header
//     word 0 last (no global morphSeq pause, no work queue, no avalanche).
//   - Both reads and steady-state Bloom adds touch only one bucket b0.
//
// Word 0 header:
//
//	bit  0     : mode (0 = exact, 1 = Bloom)
//	bit  1     : sat (Bloom mode: some entry in this bucket saturated)
//	bits 2..3  : lastSlice (Bloom mode: mod-4 slice of newest entry)
//	bits 4..10 : maxCnt (Bloom mode: 7-bit 0..127 max count; 127 sets sat)
//	bit  11    : reset (transient, set only by advance under advSeq odd)
//	bits 12..63: first 52 Bloom bits in Bloom mode; in exact mode bits 12..31
//	             are unused and bits 32..63 hold exact slot 0.
//
// Exact mode (mode == 0):
//   - 63 aligned 32-bit entries (fp:23 | cnt:7 | sl:2): 1 in word 0's upper
//     32 bits, and 2 per word in words 1..31 (low 32 bits, high 32 bits).
//   - Zero means an empty slot. Counts stay exact up to 127 (ghCntMax).
//   - Reads scan words 1..31 with 2-way comparison, skipping zero words, and
//     reload word 0 last to catch any concurrent exact -> Bloom morph.
//
// Bloom mode (mode == 1):
//   - 2,036 Bloom bits (bits 12..2047), k = 6 hash functions on the 23-bit fp.
//   - Steady-state Bloom adds are lock-free and wait-free: header CAS first
//     (maxCnt/sat/lastSlice), then conditional atomic.OrUint64 on the k bits.
//     bloomIn[s] + resetting coordinate safely with advance's BLOOM -> EXACT
//     reset.
//
// Lock order (cycle-free): advMu -> bMu[0] -> bMu[1] -> ... -> bMu[63].

const (
	ghWords      = 32 // 256 B = 2,048 bits per bucket
	ghFPBits     = 23
	ghCntBits    = 7
	ghSlBits     = 2
	ghEntryBits  = ghFPBits + ghCntBits + ghSlBits // 32 (exact half-word)
	ghMaxEntries = 1 + (ghWords-1)*2               // 63 aligned 32-bit slots

	ghFPMask      uint64 = 1<<ghFPBits - 1
	ghCntMax      uint64 = 1<<ghCntBits - 1 // 127 (matches ghBloomCntMax)
	ghEntryMask   uint64 = 1<<ghEntryBits - 1
	ghFPShift     uint   = ghCntBits + ghSlBits // 9
	ghMatchMask32 uint64 = ghFPMask << ghFPShift
	ghMatchMask64 uint64 = ghMatchMask32 | ghMatchMask32<<32

	// Bloom header layout in low 12 bits of word 0 (bits 0..11).
	ghHdrMode     uint64 = 1 << 0
	ghHdrSat      uint64 = 1 << 1
	ghHdrSlShift  uint   = 2
	ghHdrSlMask   uint64 = 3 << ghHdrSlShift
	ghHdrCntShift uint   = 4
	ghBloomCntMax uint64 = ghCntMax
	ghHdrCntMask  uint64 = ghBloomCntMax << ghHdrCntShift
	ghHdrReset    uint64 = 1 << 11 // transient reset marker (advance only)

	ghBloomOff  = 12
	ghBloomBits = ghWords*64 - ghBloomOff // 2,036
	ghBloomK    = 6

	ghShards = 64
	// Kept for Config/snapshot compatibility.
	ghSubMax = 3

	certUnknown = 0 // fall back to ghost.estimate
	certClean   = 1 // no own entry and no live floor/Bloom hit at install
	certPal0    = 2 // no own entry; non-saturated summary sum in floorPal[0]
	certPal1    = 3 // no own entry; non-saturated summary sum in floorPal[1]
)

type paddedInFlight struct {
	n atomic.Int64
	_ [56]byte
}

type ghost struct {
	words    []uint64
	nb       uint64 // buckets
	choices  int    // retained for Config compatibility (always 1 in 1-choice layout)
	sub      int    // retained for Config/snapshot compatibility
	sliceLen uint64
	horizon  uint64
	cert     []atomic.Uint64  // 2 bits per main-table slot, 32 slots per word
	floorPal [2]atomic.Uint64 // write-once immutable non-zero summary sums (1..126)
	ct       bool             // ConstantTime: no early exits in Bloom probe or empty buckets
	_        [63]byte

	// Low-frequency metadata, isolated on its own cache line(s).
	epoch        atomic.Uint64 // newest slice + 1 seen by an add (0: none)
	until        atomic.Uint64 // tick before which an entry may be live
	exactBuckets atomic.Int64  // cold diagnostic counter of buckets in exact mode (never read on hot path)
	advSeq       atomic.Uint64 // even: quiescent; odd: advance() running (once per Horizon/2)
	resetting    atomic.Uint32 // 1 while advance drains bloomIn before zeroing expired Bloom buckets
	sat          atomic.Bool   // some entry saturated
	_            [27]byte

	// Separate cache line so floored updates never contend with metadata reads.
	floored atomic.Uint64
	_       [56]byte

	advMu   sync.Mutex
	bMu     [ghShards]paddedMutex
	bloomIn [ghShards]paddedInFlight
}

// newGhost sizes the table to bytes (rounded down to whole 256 B buckets).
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
		choices:  1,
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

func ghEntry(fp, cnt, sl uint64) uint64 {
	return (fp&ghFPMask)<<ghFPShift | (cnt&ghCntMax)<<ghSlBits | sl&3
}
func ghFP(e uint64) uint64  { return e >> ghFPShift & ghFPMask }
func ghCnt(e uint64) uint64 { return e >> ghSlBits & ghCntMax }

func ghBloomPos(fp uint64, i int) uint {
	p, _ := bits.Mul64(mix64(fp+uint64(i)*0x9e3779b97f4a7c15), ghBloomBits)
	return ghBloomOff + uint(p)
}

// slot returns id's single home bucket b0 and non-zero 23-bit fingerprint fp.
// b1 == b0 and nb == 1 are returned for compatibility with existing callers.
func (g *ghost) slot(id uint64) (b0, b1 uint64, nb int, fp uint64) {
	x := mix64(id ^ 0x5bd1e9955bd1e995)
	b0, _ = bits.Mul64(x, g.nb)
	fp = x & ghFPMask
	if fp == 0 {
		fp = 1
	}
	return b0, b0, 1, fp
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

// minLiveSlice is the oldest slice whose events can fall within window of now.
func (g *ghost) minLiveSlice(window, now uint64) uint64 {
	w := min(window, g.horizon)
	if now <= w {
		return 0
	}
	return (now - w) / g.sliceLen
}

func (g *ghost) markSat() {
	if !g.sat.Load() {
		g.sat.Store(true)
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
	b0, _, _, fp := g.slot(id)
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
		if g.addExact(b0, base0, fp, n, sl, sat, ep, now) {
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

// addExact inserts or merges into b0 under bMu[b0&63], morphing b0 alone to
// Bloom when all 63 exact slots hold live entries.
func (g *ghost) addExact(b0 uint64, base0 int, fp, n, sl uint64, sat bool, ep, now uint64) bool {
	s := b0 & (ghShards - 1)
	g.bMu[s].Lock()
	if g.epoch.Load() != ep {
		g.bMu[s].Unlock()
		return false
	}
	w0 := atomic.LoadUint64(&g.words[base0])
	if w0&ghHdrMode != 0 {
		g.bMu[s].Unlock()
		return false
	}

	en := min(n, ghCntMax)
	if sat || n >= ghCntMax {
		en = ghCntMax
	}
	want := fp << ghFPShift
	cur := ep - 1
	minSl := g.minLiveSlice(g.horizon, now)

	// freeWI >= 0 records the first empty/dead slot (freeHi: upper 32 bits).
	freeWI, freeHi := -1, false

	// Check word 0's single exact slot in the upper 32 bits.
	e0 := w0 >> 32
	if e0 == 0 {
		freeWI, freeHi = 0, true
	} else if esl := cur - (cur-e0)&3; esl < minSl || esl > cur {
		freeWI, freeHi = 0, true
	} else if e0&ghMatchMask32 == want {
		nc := ghCnt(e0) + en
		if sat || nc >= ghCntMax {
			nc = ghCntMax
			g.markSat()
		}
		nw := uint32(w0)
		ne := ghEntry(fp, nc, max(esl, sl))
		atomic.StoreUint64(&g.words[base0], uint64(nw)|ne<<32)
		g.bMu[s].Unlock()
		return true
	}

	// Scan words 1..31 (2 aligned 32-bit entries per word).
	for wi := 1; wi < ghWords; wi++ {
		w := atomic.LoadUint64(&g.words[base0+wi])
		if w == 0 {
			if freeWI < 0 {
				freeWI, freeHi = wi, false
			}
			continue
		}
		lo := w & ghEntryMask
		if lo == 0 {
			if freeWI < 0 {
				freeWI, freeHi = wi, false
			}
		} else if esl := cur - (cur-lo)&3; esl < minSl || esl > cur {
			if freeWI < 0 {
				freeWI, freeHi = wi, false
			}
		} else if lo&ghMatchMask32 == want {
			nc := ghCnt(lo) + en
			if sat || nc >= ghCntMax {
				nc = ghCntMax
				g.markSat()
			}
			ne := ghEntry(fp, nc, max(esl, sl))
			atomic.StoreUint64(&g.words[base0+wi], w&^ghEntryMask|ne)
			g.bMu[s].Unlock()
			return true
		}

		hi := w >> 32
		if hi == 0 {
			if freeWI < 0 {
				freeWI, freeHi = wi, true
			}
		} else if esl := cur - (cur-hi)&3; esl < minSl || esl > cur {
			if freeWI < 0 {
				freeWI, freeHi = wi, true
			}
		} else if hi&ghMatchMask32 == want {
			nc := ghCnt(hi) + en
			if sat || nc >= ghCntMax {
				nc = ghCntMax
				g.markSat()
			}
			ne := ghEntry(fp, nc, max(esl, sl))
			atomic.StoreUint64(&g.words[base0+wi], w&ghEntryMask|ne<<32)
			g.bMu[s].Unlock()
			return true
		}
	}

	if freeWI >= 0 {
		if sat || en >= ghCntMax {
			g.markSat()
		}
		ne := ghEntry(fp, en, sl)
		wp := &g.words[base0+freeWI]
		w := atomic.LoadUint64(wp)
		if freeHi {
			w = w&ghEntryMask | ne<<32
		} else {
			w = w&^ghEntryMask | ne
		}
		atomic.StoreUint64(wp, w)
		g.bMu[s].Unlock()
		return true
	}

	// Bucket is full with 63 live entries: morph b0 alone into a 2,036-bit Bloom filter.
	var bloom [ghWords]uint64
	var maxCnt, maxSl uint64
	var anySat bool
	liveCount := uint64(0)
	addBloomEntry := func(efp, ec, esl uint64, esat bool) {
		liveCount++
		if ec > maxCnt {
			maxCnt = ec
		}
		if esl > maxSl {
			maxSl = esl
		}
		if esat || ec >= ghBloomCntMax {
			anySat = true
		}
		for i := range ghBloomK {
			pos := ghBloomPos(efp, i)
			bloom[pos/64] |= uint64(1) << (pos % 64)
		}
	}

	if e0 != 0 {
		esl := cur - (cur-e0)&3
		if esl >= minSl && esl <= cur {
			ec := ghCnt(e0)
			addBloomEntry(ghFP(e0), ec, esl, ec == ghCntMax)
		}
	}
	for wi := 1; wi < ghWords; wi++ {
		w := atomic.LoadUint64(&g.words[base0+wi])
		if lo := w & ghEntryMask; lo != 0 {
			if esl := cur - (cur-lo)&3; esl >= minSl && esl <= cur {
				ec := ghCnt(lo)
				addBloomEntry(ghFP(lo), ec, esl, ec == ghCntMax)
			}
		}
		if hi := w >> 32; hi != 0 {
			if esl := cur - (cur-hi)&3; esl >= minSl && esl <= cur {
				ec := ghCnt(hi)
				addBloomEntry(ghFP(hi), ec, esl, ec == ghCntMax)
			}
		}
	}
	addBloomEntry(fp, en, sl, sat || en >= ghBloomCntMax)
	maxCnt = min(maxCnt, ghBloomCntMax)
	hdr := ghHdrMode | (maxSl&3)<<ghHdrSlShift | maxCnt<<ghHdrCntShift
	if anySat || maxCnt >= ghBloomCntMax {
		hdr |= ghHdrSat
		g.markSat()
	}
	bloom[0] |= hdr

	// Mark bucket transitioning (ghHdrReset) in word 0 before overwriting
	// words 1..31, then publish bloom[0] (ghHdrMode=1, ghHdrReset=0) last.
	atomic.StoreUint64(&g.words[base0], w0|ghHdrReset)
	for i := 1; i < ghWords; i++ {
		atomic.StoreUint64(&g.words[base0+i], bloom[i])
	}
	atomic.StoreUint64(&g.words[base0], bloom[0])
	g.bMu[s].Unlock()

	g.floored.Add(liveCount)
	g.exactBuckets.Add(-1)
	return true
}

// advance moves the epoch to slice ns, clearing dead exact entries and
// resetting expired Bloom buckets back to empty exact mode.
func (g *ghost) advance(ns uint64) {
	g.advMu.Lock()
	defer g.advMu.Unlock()
	ep := g.epoch.Load()
	if ep >= ns+1 {
		return
	}
	g.advSeq.Add(1)       // odd: readers retry while advance sweeps
	defer g.advSeq.Add(1) // even after epoch update
	if ep == 0 {
		g.epoch.Store(ns + 1)
		return
	}

	for s := range ghShards {
		g.bMu[s].Lock()
	}
	cur := ep - 1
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
				if cur-(cur-sl)&3+2 >= ns {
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
		if e0 := w0 >> 32; e0 != 0 && cur-(cur-e0)&3+2 < ns {
			atomic.StoreUint64(&g.words[base], uint64(uint32(w0)))
		}
		for wi := 1; wi < ghWords; wi++ {
			w := atomic.LoadUint64(&g.words[base+wi])
			if w == 0 {
				continue
			}
			nw := w
			if lo := w & ghEntryMask; lo != 0 && cur-(cur-lo)&3+2 < ns {
				nw &^= ghEntryMask
			}
			if hi := w >> 32; hi != 0 && cur-(cur-hi)&3+2 < ns {
				nw &= ghEntryMask
			}
			if nw != w {
				atomic.StoreUint64(&g.words[base+wi], nw)
			}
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
		g.bMu[s].Unlock()
	}
}

// Test hooks, if set: testHookGhostRead runs after estimate loads its bucket,
// before it checks advSeq/epoch again; testHookGhostReading after it loads
// a bucket's words 1..31, before reloading word 0; testHookGhostAdding
// after an add's pass loads the epoch, before inspecting word 0;
// testHookGhostFloor before a Bloom add increments bloomIn and updates word 0.
var testHookGhostRead, testHookGhostReading, testHookGhostAdding, testHookGhostFloor func()

// estimate returns id's dropped events within window from its single home
// bucket b0, completely lock-free with no cross-bucket coordination.
func (g *ghost) estimate(id, window, now uint64) (r Result, ok bool) {
	b0, _, _, fp := g.slot(id)
	base0 := int(b0 * ghWords)
	want := fp << ghFPShift
	wantPair := want | want<<32

	for {
		as := g.advSeq.Load()
		if as&1 != 0 {
			runtime.Gosched()
			continue
		}
		ep := g.epoch.Load()
		if ep == 0 || (!g.ct && now > g.until.Load()) {
			return Result{}, false
		}
		w0 := atomic.LoadUint64(&g.words[base0])
		if w0&ghHdrReset != 0 {
			runtime.Gosched()
			continue
		}

		// Bloom mode: probe k = 6 bits, then reload word 0 last.
		if w0&ghHdrMode != 0 {
			hit := uint64(1)
			for i := range ghBloomK {
				pos := ghBloomPos(fp, i)
				wi := int(pos / 64)
				w := w0
				if wi != 0 {
					w = atomic.LoadUint64(&g.words[base0+wi])
				}
				bit := (w >> (pos % 64)) & 1
				hit &= bit
				if hit == 0 && !g.ct {
					break
				}
			}
			if testHookGhostReading != nil {
				testHookGhostReading()
			}
			w0End := atomic.LoadUint64(&g.words[base0])
			if testHookGhostRead != nil {
				testHookGhostRead()
			}
			if w0End&ghHdrMode == 0 || g.advSeq.Load() != as || g.epoch.Load() != ep {
				runtime.Gosched()
				continue
			}
			if hit == 0 {
				return Result{}, false
			}
			sl := w0End >> ghHdrSlShift & 3
			maxCnt := int(w0End >> ghHdrCntShift & ghBloomCntMax)
			if maxCnt > 0 && g.live(g.real(sl, ep), window, now) {
				// Like baseline floors, a Bloom match bounds Upper without
				// asserting Seen/Count/Degraded (it carries no per-key count).
				return Result{
					Upper:     maxCnt,
					Saturated: w0End&ghHdrSat != 0 || uint64(maxCnt) == ghBloomCntMax,
				}, true
			}
			return Result{}, false
		}

		// Exact mode: scan aligned 32-bit entries in word 0 (high) and words 1..31,
		// then reload word 0 last to detect a concurrent exact -> Bloom morph.
		cur := ep - 1
		minSl := g.minLiveSlice(window, now)
		var res Result
		if e0 := w0 >> 32; e0&ghMatchMask32 == want && e0 != 0 {
			if sl := cur - (cur-e0)&3; sl >= minSl && sl <= cur {
				c := int(ghCnt(e0))
				res.Upper += c
				res.Count += c
				res.Saturated = res.Saturated || c == int(ghCntMax)
			}
		}
		for wi := 1; wi < ghWords; wi++ {
			w := atomic.LoadUint64(&g.words[base0+wi])
			if !g.ct && w == 0 {
				continue
			}
			d := (w ^ wantPair) & ghMatchMask64
			if uint32(d) == 0 {
				lo := w & ghEntryMask
				if lo != 0 {
					if sl := cur - (cur-lo)&3; sl >= minSl && sl <= cur {
						c := int(ghCnt(lo))
						res.Upper += c
						res.Count += c
						res.Saturated = res.Saturated || c == int(ghCntMax)
					}
				}
			}
			if d>>32 == 0 {
				hi := w >> 32
				if hi != 0 {
					if sl := cur - (cur-hi)&3; sl >= minSl && sl <= cur {
						c := int(ghCnt(hi))
						res.Upper += c
						res.Count += c
						res.Saturated = res.Saturated || c == int(ghCntMax)
					}
				}
			}
		}
		if testHookGhostReading != nil {
			testHookGhostReading()
		}
		w0End := atomic.LoadUint64(&g.words[base0])
		if testHookGhostRead != nil {
			testHookGhostRead()
		}
		if w0End&(ghHdrMode|ghHdrReset) != 0 || g.advSeq.Load() != as || g.epoch.Load() != ep {
			runtime.Gosched()
			continue
		}
		if res.Upper == 0 {
			return Result{}, false
		}
		res.Seen = res.Count > 0
		return res, true
	}
}
