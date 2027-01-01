package temporalfilter

import (
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

const (
	// relocDepth bounds the cuckoo path an insert into two full lines may
	// take before evicting.
	relocDepth = 3
	// relocBudget caps the alternate lines one insert may scan. The usable
	// part above the first 8 shrinks with pressure (see claim).
	relocBudget   = 500
	pressureShift = 16
	pressureOne   = 1 << pressureShift
)

// noStripe, as claimAt's stripe: the caller holds no claim stripe.
const noStripe = 1 << claimStripeBits

// missPlaced, as miss's Count: look again, but the history went in (or
// waits) with this touch's event pushed into its drip log, so the look must
// not push it again (W4e). -1: look again, nothing was placed.
const missPlaced = -2

// miss installs h, absent from the table, with this touch counted: a fresh
// register, or its evicted history from the stash. Count < 0 means the
// caller should look again: -1 if it lost a race for a slot (the recalled
// words went back as they were), missPlaced if the history was placed but
// its hot entry was reclaimed since hotGone. The caller holds h's claim
// stripe, so no other first touch of h runs meanwhile.
//
// own, if not nil, is the caller's hold of h's stripe, which an eviction may
// release once h is in (evict, M5): then own.released, and the caller must
// not unlock it again.
func (f *Filter) miss(h, fp, tg, window, now uint64, wantCount bool, s0, s1 uint64, src int, pushed bool, pt *pushTally, own *ownStripe) Result {
	var r Result
	// Taken out of the wait room (srcRoom): its move ends once it is placed.
	room := src == srcRoom
	w1, _ := f.nextReg(0, tg, now, now, true) // first event, published with the key
	last, sat := now, uint64(0)
	hotRestore, recalled := false, false
	if src != 0 && age(now, s0&tsMask) <= f.horizon && !f.hotGone(f.stashID(h, fp, tg), s1) {
		last, recalled = s0&tsMask, true
		if isHot(s1) { // it keeps its hot entry; the touch is counted once it is installed
			w1, hotRestore = s1, true
		} else {
			var over bool
			w1, over = f.nextReg(s1, tg, last, now, false)
			if over || s0&satBit != 0 && hot(w1) {
				sat = satBit
			}
		}
		r.Seen = age(now, last) <= window
		r.Restored = s0&deferMark == 0 // a key that waited for a slot was never evicted
	} else if f.lostRecently(now) {
		r.Degraded = true
	}
	// A recalled history keeps its last touch even when this caller's clock is
	// behind it (the register counted this touch in that unit too): stamped
	// with the older clock, a later window starting between the two would
	// miss the history's newest event.
	stamp := max(now, last)
	low := stamp // the installed word0's last touch, and its drip log
	if dripOn {
		// lab/sw W16: W4d's gate held, and without it the history would take a
		// different log. An event an earlier unit behind restarts the log at 0
		// (at 1 under tfregrow), against the log the gate keeps (cut to 1 below
		// where the cut applies); a gap of 0 in the unit changes a log whose
		// field is not 0. It does not call next0, whose kill counter it would
		// feed.
		if w16On && recalled && pushed && now <= last &&
			(f.unitOf(now) < f.unitOf(last) &&
				(regrowOn && (hotRestore && dripOf(s0) != 1 || !hotRestore && dripOf(s0) == 0) ||
					!regrowOn && dripOf(s0) != 0) ||
				f.unitOf(now) == f.unitOf(last) && dripOf(s0)&dripMask != 0) {
			w16Count(w16W4d)
		}
		if w16Off != "w4d" && recalled && pushed && now <= last { // lab/sw W16: w16w4d takes the gate out, the cut with it
			low = s0 & (tsMask | dripWord) // this touch's event is in it already (W4d)
			// lab/sw W16: the cut below changes the log the claim stores.
			if w16On && regrowOn && !hotRestore && f.unitOf(now) < f.unitOf(last) && dripOf(low) > 1 {
				w16Count(w16Misscut)
			}
			if regrowOn && w16Off != "misscut" && !hotRestore && f.unitOf(now) < f.unitOf(last) {
				low = dripCut(low) // the register counts it at the last touch's unit, not its own (W15)
			}
		} else if recalled {
			if w16On && !regrowOn && f.unitOf(now) < f.unitOf(last) && dripOf(s0)&dripV != 0 { // lab/sw W16: next0 kills a valid log, which the claim stores
				w16Count(w16Kill)
			}
			low = f.next0(s0, now) & (tsMask | dripWord)
		} else {
			low = dripFresh(now)
		}
	}
	mode := claimFull
	if f.ct || f.bg {
		mode = claimDefer
	}
	// The stripe may go early only where the tail below needs nothing of it
	// (lab/tp's audit): not for a hot restore (hotAdd, and the estimate's hot
	// path, need the new entry to stay put, which the stripe ensures: an
	// evictor TryLocks it), nor in ConstantTime or Background, nor under the
	// lab's tfpush tally, which reads the key's slot.
	if hotRestore || f.ct || f.bg || pushOn {
		own = nil
	}
	ci := f.claim(h, fp, w1, now, low, sat, mode, own)
	if ci == claimWait {
		// No free slot: wait for one, in the stash (ConstantTime; pads place
		// it) or the wait room (Background; the placer goroutine places it).
		// If more than one key per 16 wait-room entries waits, the placer
		// isn't keeping up: search now.
		if (f.ct || f.deferred.Load() <= int64(f.roomN*stashWays/16)) && f.stashWait(f.stashID(h, fp, tg), fp<<48|sat|low, w1, now) {
			// An evicted history that waits came back all the same: this
			// touch is Restored (and counted once; the touch that installs
			// it later recalls a waiting entry, which isn't).
			f.waited.Add(1)
			if f.bg {
				f.bgKick()
			}
		} else { // its set is full: search (and evict) now rather than drop a history
			ci = f.claim(h, fp, w1, now, low, sat, claimFull, own)
		}
	}
	if ci == -1 && (src == srcStash || room) { // put it back for the retry
		f.putBack(f.stashID(h, fp, tg), s0, s1, now)
	}
	if room { // in the table, or back in the room or the stash
		f.moveOf(tg).done.Add(1)
	}
	if pushOn && ci != -1 { // lab/sw W13: low is stored, in a slot or waiting
		site := pushClaim
		if ci == claimWait {
			site = pushWait
		}
		switch {
		case !recalled:
			pt.store(site, true, now, now, pushed)
		case w16Off != "w4d" && pushed && now <= last: // lab/sw W16: under w16w4d the tally follows what is stored
			pt.skipMiss()
		default:
			pt.store(site, false, last, now, pushed)
		}
	}
	if ci == -1 {
		return Result{Count: -1}
	}
	if hotRestore && !f.hotAdd(w1, f.stashID(h, fp, tg), now, nil, 0) {
		// The entry was reclaimed since hotGone: look again. The key's slot
		// (or wait) now points to another key's entry; the next look finds
		// that and counts this touch afresh (bump's reset, or hotGone). The
		// history went in with this touch's push (low): before, the look
		// pushed it again, and the log held the event twice (lab/sw W9).
		if pushOn {
			pt.placed()
		}
		if w16On && !pushed { // lab/sw W16: without missPlaced the look would push again
			w16Count(w16Placed)
		}
		if w16Off == "placed" { // lab/sw W16: W4e's return taken out, as W4d's library returned
			return Result{Count: -1}
		}
		return Result{Count: missPlaced}
	}
	if hotRestore && now < last {
		f.hotLower(w1, f.stashID(h, fp, tg), now)
	}
	if src == srcStash && r.Restored {
		f.claimMu[h>>(64-claimStripeBits)].restored.Add(1) // the stripe this first touch holds
	}
	if !wantCount {
		return r
	}
	e := f.estimateAt(h, w1, stamp, dripOf(low), now, window, sat != 0)
	e.Seen, e.Restored, e.Degraded = r.Seen, r.Restored, r.Degraded
	return e
}

// claim installs fp in an empty or expired slot of the primary line, then the
// alternate line. If all eight are live it tries to relocate one of them to
// its own alternate line (one cuckoo step). Only then does it evict, taking
// the slot with the fewest events in the horizon (oldest on ties), so a spray
// of fresh keys cannot flush a repeat offender. w1 is the new key's tagged
// register, published together with its word0. Returns word0 index, or -1
// if it lost a race for a slot and the caller should look the key up again
// (a racing writer may have completed it). The caller holds the key's claim
// stripe. With mode claimDefer (ConstantTime and Background) it searches
// and evicts nothing: with no free slot it returns claimWait, and the key
// waits for a slot (miss). The entry's last touch is stamp; now is the
// caller's clock (expiry, eviction scores).
func (f *Filter) claim(h, fp, w1, now, stamp, sat uint64, mode int, own *ownStripe) int {
	p := f.primary(h)
	return f.claimAt([2]uint64{p, f.alt(p, fp)},
		[2]uint64{fp<<48 | sat | stamp, fp<<48 | dispBit | sat | stamp}, w1, now, h>>(64-claimStripeBits), mode, nil, own)
}

// ownStripe is a first touch's hold of its own claim stripe, which evict may
// release early (M5); released tells the caller not to unlock it again.
type ownStripe struct {
	mu       *sync.Mutex
	released bool
}

// testHookEarlyReleased, if set, runs in evict once it has released the
// caller's own stripe, before the victim's history goes to the stash.
var testHookEarlyReleased func()

// claimAt modes: free slot, path or eviction (claimFull); free slot only,
// else claimWait (claimDefer).
const (
	claimFull = iota
	claimDefer

	claimWait = -2
)

// claimAt is claim for an entry with lines and words mine (primary,
// alternate), on claim stripe stripe, which the caller holds (noStripe: none).
// put installs the entry (nil: install; see putNew).
func (f *Filter) claimAt(lines, mine [2]uint64, w1, now, stripe uint64, mode int, put putFunc, own *ownStripe) int {
	for {
		for li, line := range lines {
			base := int(line * wordsPerLine)
			for s := 0; s < wordsPerLine; s += 2 {
				w0 := atomic.LoadUint64(&f.words[base+s])
				if w0 == 0 || age(now, w0&tsMask) > f.horizon {
					if testHookOpenSeen != nil {
						testHookOpenSeen(base + s)
					}
					if o1 := atomic.LoadUint64(&f.words[base+s+1]); f.putOver(put, base+s, w0, o1, mine[li], w1) {
						return base + s
					}
					if tpCount {
						tpInc(tpPutOverLost)
					}
					return -1
				}
			}
		}
		if mode == claimDefer {
			return claimWait
		}
		// Iterative deepening: all short paths before any long one. The deep
		// budget shrinks as recent searches fail, so an overfull table falls
		// back to cheap eviction instead of searching in vain.
		p := f.pressure.Load()
		budget := 8 + int(uint64(relocBudget-8)*(pressureOne-uint64(p))>>pressureShift)
		if testNoLineBits || f.ct || f.lineBits.Load() == nil { // the full-line bits (linebits.go): from the first eviction, never under ConstantTime
			f.warmAlts(lines)
		} else {
			f.warmAltsUnlessFull(lines, f.lineQuarter(now))
		}
		for depth := 0; depth <= relocDepth; depth++ {
			for li, line := range lines {
				base := int(line * wordsPerLine)
				for s := 0; s < wordsPerLine; s += 2 {
					// with the budget spent, relocate can only say no: not called
					if budget > 0 && f.relocate(base+s, line, mine[li], w1, now, depth, &budget, nil, put) {
						f.setPressure(p, p-p>>3) // EWMA toward "searches succeed"
						return base + s
					}
				}
			}
		}
		f.setPressure(p, p-p>>3+pressureOne>>3) // EWMA toward "searches fail"
		victim, vli, victimScore, victimW0, victimW1 := -1, 0, uint64(1<<64-1), uint64(0), uint64(0)
		var cand [2 * slotsPerLine]victimCand // the scanned candidates, in scan order (evictTied)
		nc := 0
		for li, line := range lines {
			base := int(line * wordsPerLine)
			for s := 0; s < wordsPerLine; s += 2 {
				w0 := atomic.LoadUint64(&f.words[base+s])
				ts := w0 & tsMask
				vw1 := atomic.LoadUint64(&f.words[base+s+1])
				// Read after the slot: a copy goes in only once its move is
				// counted, so a key whose move is under way is left alone. A
				// busy word1 (a hold, or a move's hidden copy) can't be taken.
				if mv := f.moveOf(vw1 >> tagShift); vw1>>tagShift == tagBusy || mv.begun.Load() != mv.done.Load() {
					continue
				}
				// A candidate whose newest bucket alone outweighs the lightest so
				// far can't be the lightest: its mass isn't decoded (massFloor).
				ms := f.massFloor(vw1, ts, now)
				if ms <= victimScore>>48 {
					ms = f.mass(f.slotID(line, w0, vw1), vw1, ts, now)
				}
				score := min(ms, 1<<16-1)<<48 | ts
				cand[nc] = victimCand{base + s, li, score, w0, vw1}
				nc++
				if score < victimScore {
					victim, vli, victimScore, victimW0, victimW1 = base+s, li, score, w0, vw1
				}
			}
		}
		if victim < 0 {
			if tpCount {
				tpInc(tpNoVictim)
			}
			return -1 // every candidate is mid-move: look again
		}
		if testHookVictim != nil {
			testHookVictim()
		}
		r := f.evict(lines[vli], mine[vli], w1, now, stripe, put, victim, victimW0, victimW1, own)
		if r != evictBusy {
			return r
		}
		if f.ct { // ConstantTime's placement keeps its one attempt
			return -1
		}
		return f.evictTied(lines, mine, w1, now, stripe, put, cand[:nc], victimCand{victim, vli, victimScore, victimW0, victimW1}, own)
	}
}

// evictBusy is evict's answer when its victim's claim stripe is held by
// another core (its TryLock failed): claimAt then tries evictTied.
const evictBusy = -3

// victimCand is a candidate of claimAt's eviction scan: its slot's word
// index, its line (0: the new key's primary, 1: its alternate), its score
// and the words the scan read.
type victimCand struct {
	i, li         int
	score, w0, w1 uint64
}

// evictTied is claimAt's eviction when the victim v's stripe is held by
// another core (T1). Another candidate of the same weight (it differs from
// v only in age, the tie-break) goes instead if its stripe is free, in scan
// order; else v again, up to 4 more times, yielding between; else -1 and the
// first touch starts over, as before. A heavier candidate never goes: under
// contention a free choice would lean evictions toward heavier keys, which
// no single-thread check could see. With one thread no TryLock fails, so
// this never runs.
func (f *Filter) evictTied(lines, mine [2]uint64, w1, now, stripe uint64, put putFunc, cand []victimCand, v victimCand, own *ownStripe) int {
	for _, c := range cand {
		if c.i == v.i || c.score>>48 != v.score>>48 {
			continue
		}
		if r := f.evict(lines[c.li], mine[c.li], w1, now, stripe, put, c.i, c.w0, c.w1, own); r != evictBusy {
			if tpCount && r >= 0 {
				tpInc(tpT1Alt)
			}
			return r
		}
	}
	for range 4 {
		runtime.Gosched()
		if r := f.evict(lines[v.li], mine[v.li], w1, now, stripe, put, v.i, v.w0, v.w1, own); r != evictBusy {
			if tpCount && r >= 0 {
				tpInc(tpT1Spin)
			}
			return r
		}
	}
	return -1
}

// evict is claimAt's eviction of the slot at word index victim (in line,
// holding victimW0/victimW1) for the new entry mine0/mine1: claimAt's return.
// It is a function of its own so that its defers, outside claimAt's retry
// loop, are open-coded: in the loop they were heap defers whose closures
// escaped, three allocations an eviction.
func (f *Filter) evict(line, mine0, mine1, now, stripe uint64, put putFunc, victim int, victimW0, victimW1 uint64, own *ownStripe) int {
	// The victim's history goes to the stash under the victim's own claim
	// stripe (its hash's top bits are its fp's), so a first touch of the
	// victim, which takes that stripe, finds it either still here or
	// already stashed. TryLock: the caller holds its own stripe.
	vs := victimW0 >> (64 - claimStripeBits)
	if vs != stripe {
		mu := &f.claimMu[vs]
		if !mu.TryLock() {
			if tpCount {
				tpInc(tpVictimBusy)
				tpVictimFail(stripe, vs, victim)
			}
			return evictBusy
		}
		defer mu.Unlock()
		if tpCount {
			tpHold(vs, tpHeldEvict)
			defer tpHold(vs, tpHeldNone) // runs before the Unlock
		}
	}
	// A move of the victim's stripe that began after the scan may have
	// copied the victim, and its hand-off would then fail: back off (see
	// moveCount).
	m := f.moveOf(victimW1 >> tagShift)
	m.evicting.Add(1)
	defer m.evicting.Add(-1)
	if m.begun.Load() != m.done.Load() {
		if tpCount {
			tpInc(tpMoveBegan)
		}
		return -1
	}
	// Between the install and the stash a lock-free lookup finds the
	// victim in neither; the move count tells it to look again.
	m.begun.Add(1)
	defer m.done.Add(1)
	if !f.putNew(put, victim, victimW0, victimW1, mine0, mine1) {
		if tpCount {
			tpInc(tpPutNewLost)
		}
		return -1
	}
	if tpCount {
		tpInc(tpEvictions)
		if vs != stripe {
			tpInc(tpEvictTwo)
		}
	}
	if own != nil && vs != stripe {
		// M5: the new key is in, so its own stripe guards nothing more here
		// (another first touch of it finds it and counts; miss's tail needs
		// none of it: see miss). Released now, another first touch on that
		// stripe goes on while the victim's history goes to the stash under
		// the victim's stripe, still held (EarlyRelease.tla). A victim on the
		// toucher's own stripe keeps it held until stashed.
		own.mu.Unlock()
		own.released = true
		if tpCount {
			tpHold(stripe, tpHeldNone)
		}
		if testHookEarlyReleased != nil {
			testHookEarlyReleased()
		}
	}
	m.evictions.Add(1) // the victim's move count, written above
	if !f.ct {
		f.lineBitsFor() // the full-line bits come with the first eviction (linebits.go)
	}
	f.stashPut(f.slotID(line, victimW0, victimW1), victimW0, victimW1, now)
	return victim
}

// putFunc installs a new key's entry in slot i (word index) if the slot still
// holds w0/w1, as install does; a Background placement's put also takes the
// key out of the wait room as it goes in.
type putFunc func(i int, w0, w1, mine0, mine1 uint64) bool

// putNew installs a new key's entry with put, or install if put is nil.
func (f *Filter) putNew(put putFunc, i int, w0, w1, mine0, mine1 uint64) bool {
	if put != nil {
		return put(i, w0, w1, mine0, mine1)
	}
	return f.install(i, w0, w1, mine0, mine1)
}

// putOver is putNew over slot i's expired occupant w0 (0: none), whose
// word1 read w1. The hold (word1 busy until word0 is taken) counts as a
// move of the stripe of w1's tag, whoever has w1 by then: a touch at a
// clock that finds the occupant live may move word0 on during it (the
// install then puts word1 back), and its count, finding word1 busy, looks
// the key up again; that lookup, or another touch's, must not miss the
// slot and put the key in a second one (claims A27). w0 and w1 are two
// reads: a key installed between them has w1, and the hold, counted on
// w0's stripe (or on none, over a word0 of 0), hid it from its own touches
// and reads (claims A28). The occupant's hot entry is closed before the move
// ends, while a first touch of it still waits (hotDrop).
func (f *Filter) putOver(put putFunc, i int, w0, w1, mine0, mine1 uint64) bool {
	if w1 == 0 || w1>>tagShift == tagBusy { // free (word1 is 0 only once word0 is), or held: no hold to count
		return f.putNew(put, i, w0, w1, mine0, mine1)
	}
	m := f.moveOf(w1 >> tagShift) // whoever holds w1 when the install takes it
	m.begun.Add(1)
	ok := f.putNew(put, i, w0, w1, mine0, mine1)
	if ok && w0 != 0 {
		f.hotDrop(f.slotID(uint64(i/wordsPerLine), w0, w1), w1)
	}
	m.done.Add(1)
	return ok
}

// setPressure stores the search pressure q over p, the value this search read.
// An overfull table's pressure rests at one value: written only when it moves,
// its line isn't passed between cores at every first touch.
func (f *Filter) setPressure(p, q uint32) {
	if q != p {
		f.pressure.Store(q)
	}
}

// warmAlts prefetches the alternate line of every entry in lines: the misses
// are in flight together, and the search that follows finds the lines on their
// way or cached.
func (f *Filter) warmAlts(lines [2]uint64) {
	f.warmLine(lines[0])
	f.warmLine(lines[1])
}

// warmLine prefetches the alternate line of each entry in line. A prefetch,
// not a load: nothing waits for the line before the search reads it. Four
// misses at once is about what this host keeps in flight (claims S42); a whole
// level of the search at once (32) is not.
func (f *Filter) warmLine(line uint64) {
	var alts [slotsPerLine]uint64
	base, n := int(line*wordsPerLine), 0
	for s := 0; s < wordsPerLine; s += 2 {
		if w0 := atomic.LoadUint64(&f.words[base+s]); w0 != 0 {
			alts[n], n = f.alt(line, w0>>48), n+1
		}
	}
	cpu.PrefetchLines(unsafe.Pointer(&f.words[0]), &alts[0], n)
}

// install hands slot i (word index), if it still holds w0/w1, to the entry
// mine0/mine1. word1 goes busy first: a reader of the old occupant then
// misses rather than matching a half-written slot, and a late writer to the
// old register (bump) backs off. Nobody else writes a busy word1, so it is
// then set with plain stores.
func (f *Filter) install(i int, w0, w1, mine0, mine1 uint64) bool {
	if w1>>tagShift == tagBusy || !atomic.CompareAndSwapUint64(&f.words[i+1], w1, busy) {
		return false
	}
	if testHookInstalling != nil {
		testHookInstalling(i)
	}
	if !atomic.CompareAndSwapUint64(&f.words[i], w0, mine0) {
		atomic.StoreUint64(&f.words[i+1], w1) // lost the slot; put word1 back
		return false
	}
	f.linePut(i, mine0&tsMask, false)
	atomic.StoreUint64(&f.words[i+1], mine1)
	return true
}

// relocate moves the entry at word index i (in line) to its alternate line
// and installs mine0/mine1 in its place. If that line is full it first
// relocates one of its entries, up to depth more steps (a bounded cuckoo
// path).
//
// The copy is installed hidden (word1 busy): no lookup finds it and no
// touch counts in it. The hand-off takes the source only if its words are
// still those copied (install's CASes), and only then is the copy's word1
// published, so a key is never live in two slots. Before, the copy was
// visible from its install: a touch that had found the source a moment
// before counted there while reads found the copy (they scan its line
// first), and a copy of words read before the key was evicted came back as
// a second history whose touches the failed hand-off then dropped (claims
// A23). If the source changed (a touch reached it, or the key was evicted)
// the move is abandoned and the copy, which counted nothing, cleared.
//
// The move counts in its key's stripe (f.moves) from before the copy is
// installed to its publication or clearing: a lookup that misses meanwhile
// (between the hand-off and the publication the key is in no slot a lookup
// matches) looks again, and an evictor leaves the source alone. parent is
// the move whose copy (mine0; mine1 is busy, the parent publishes it) this
// one installs, nil for a new key, which put installs.
func (f *Filter) relocate(i int, line, mine0, mine1, now uint64, depth int, budget *int, parent *moveCount, put putFunc) bool {
	w0 := atomic.LoadUint64(&f.words[i])
	if w0 == 0 {
		return false
	}
	if *budget <= 0 {
		return false
	}
	*budget--
	w1 := atomic.LoadUint64(&f.words[i+1])
	if w1>>tagShift == tagBusy || atomic.LoadUint64(&f.words[i]) != w0 {
		return false // being installed or realigned, or touched since: a copy would pair stale words
	}
	if testHookPicked != nil {
		testHookPicked(i)
	}
	a := f.alt(line, w0>>48)
	bits := depth == 0 && !testNoLineBits && !f.ct // the full-line bits (linebits.go), off under ConstantTime: the budget is spent either way
	var q uint64
	if bits {
		if q = f.lineQuarter(now); f.lineIsFull(a, q) {
			f.lineSkipped(a, q)
			return false
		}
	}
	base := int(a * wordsPerLine)
	moved := w0 ^ dispBit         // displaced iff it wasn't
	m := f.moveOf(w1 >> tagShift) // the entry's key's stripe
	replace := func(d int) bool { // the hidden copy is at d; now take the source
		defer m.done.Add(1)
		if parent != nil {
			parent.begun.Add(1) // the parent's copy goes in (hidden) with this install
			if parent.evicting.Load() != 0 {
				parent.done.Add(1)
				f.abandon(d)
				return false
			}
		}
		if f.putNew(put, i, w0, w1, mine0, mine1) { // deeper levels pass no put: install
			atomic.StoreUint64(&f.words[d+1], w1) // the source held w0/w1 until the hand-off: publish
			m.relocations.Add(1)                  // the entry's move count, written by this move
			return true
		}
		if parent != nil {
			parent.done.Add(1) // ...or doesn't
		}
		f.abandon(d) // a touch reached the source first, or the key was evicted
		return false
	}
	live, minLast := 0, uint64(1<<64-1)
	for s := 0; s < wordsPerLine; s += 2 {
		d0 := atomic.LoadUint64(&f.words[base+s])
		if d0 != 0 && age(now, d0&tsMask) <= f.horizon {
			live, minLast = live+1, min(minLast, d0&tsMask)
			continue
		}
		m.begun.Add(1)
		if m.evicting.Load() != 0 { // an eviction of this stripe is under way: it may take the source
			m.done.Add(1)
			return false
		}
		if d1 := atomic.LoadUint64(&f.words[base+s+1]); f.putOver(nil, base+s, d0, d1, moved, busy) {
			if testHookCopied != nil {
				testHookCopied()
			}
			return replace(base + s)
		}
		m.done.Add(1)
	}
	if bits && live == slotsPerLine && minLast+f.horizon >= f.lineEnd(q) {
		f.lineSetFull(a, q)
	}
	if depth > 0 {
		f.warmLine(a) // the next lines of a's entries together, not one miss at a time
		for s := 0; s < wordsPerLine; s += 2 {
			if f.relocate(base+s, a, moved, busy, now, depth-1, budget, m, nil) {
				return replace(base + s)
			}
		}
	}
	return false
}

// abandon clears the hidden copy at word index d of a move whose source
// changed before the hand-off, word0 first (a slot is never a fingerprint
// with an empty register). Nobody else writes a busy word1.
func (f *Filter) abandon(d int) {
	atomic.StoreUint64(&f.words[d], 0)
	atomic.StoreUint64(&f.words[d+1], 0)
	f.linePut(d, 0, true)
}
