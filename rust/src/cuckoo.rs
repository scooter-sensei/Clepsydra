//! cuckoo.go: miss, claim, claimAt, eviction, install, relocation, abandon.

use std::sync::MutexGuard;
use std::sync::atomic::Ordering::SeqCst;
use std::thread::yield_now;

use crate::Result;
use crate::drip::{DRIP_ON, DRIP_WORD, REGROW_ON, drip_cut, drip_fresh, drip_of};
use crate::filter::Core;
use crate::hooks;
use crate::hot::is_hot;
use crate::register::hot;
use crate::slots::*;
use crate::stash::{DEFER_MARK, SRC_ROOM, SRC_STASH, STASH_WAYS};

/// relocDepth bounds the cuckoo path an insert into two full lines may take
/// before evicting.
pub(crate) const RELOC_DEPTH: i32 = 3;
/// relocBudget caps the alternate lines one insert may scan. The usable part
/// above the first 8 shrinks with pressure (see claim).
pub(crate) const RELOC_BUDGET: u64 = 500;
pub(crate) const PRESSURE_SHIFT: u32 = 16;
pub(crate) const PRESSURE_ONE: u32 = 1 << PRESSURE_SHIFT;

/// noStripe, as claimAt's stripe: the caller holds no claim stripe.
pub(crate) const NO_STRIPE: u64 = 1 << CLAIM_STRIPE_BITS;

// claimAt modes: free slot, path or eviction (claimFull); free slot only,
// else claimWait (claimDefer).
pub(crate) const CLAIM_FULL: i32 = 0;
pub(crate) const CLAIM_DEFER: i32 = 1;
pub(crate) const CLAIM_WAIT: isize = -2;

/// missPlaced, as miss's Count: look again, but the history went in (or
/// waits) with this touch's event pushed into its drip log, so the look must
/// not push it again (W4e). -1: look again, nothing was placed.
pub(crate) const MISS_PLACED: i64 = -2;

/// A first touch's hold of its own claim stripe, which evict may release early
/// (M5) by taking the guard. None: nothing to release.
pub(crate) type Own<'a, 'g> = Option<&'a mut Option<MutexGuard<'g, ()>>>;

/// evictBusy is evict's answer when its victim's claim stripe is held by
/// another core (its try_lock failed): claim_at then tries evict_tied.
pub(crate) const EVICT_BUSY: isize = -3;

/// victimCand is a candidate of claim_at's eviction scan: its slot's word
/// index, its line (0: the new key's primary, 1: its alternate), its score
/// and the words the scan read.
#[derive(Clone, Copy, Default)]
pub(crate) struct VictimCand {
    pub(crate) i: isize,
    pub(crate) li: usize,
    pub(crate) score: u64,
    pub(crate) w0: u64,
    pub(crate) w1: u64,
}

/// putFunc installs a new key's entry in slot i (word index) if the slot
/// still holds w0/w1, as install does; a Background placement's put also
/// takes the key out of the wait room as it goes in. `(i, w0, w1, mine0,
/// mine1)`.
pub(crate) type PutFunc<'a> = Option<&'a dyn Fn(isize, u64, u64, u64, u64) -> bool>;

impl Core {
    /// miss installs h, absent from the table, with this touch counted: a
    /// fresh register, or its evicted history from the stash. Count < 0
    /// means the caller should look again: -1 if it lost a race for a slot
    /// (the recalled words went back as they were), missPlaced if the history
    /// was placed but its hot entry was reclaimed since hotGone. The caller
    /// holds h's claim stripe, so no other first touch of h runs meanwhile.
    /// (Go's pt, W13's tally of the touch's stores under tfpush, stays in Go.)
    #[expect(clippy::too_many_arguments, reason = "the reference's signature, parameter for parameter")]
    pub(crate) fn miss(
        &self,
        h: u64,
        fp: u64,
        tg: u64,
        window: u64,
        now: u64,
        want_count: bool,
        s0: u64,
        s1: u64,
        src: i32,
        pushed: bool,
        mut own: Own<'_, '_>,
    ) -> Result {
        let mut r = Result::default();
        // Taken out of the wait room (srcRoom): its move ends once it is
        // placed, or as a panic out of the placement unwinds (a lazy table
        // sized past what an allocation holds): every later first touch on
        // the stripe would wait for it forever otherwise. Go's equivalent
        // failures are fatal.
        let room = src == SRC_ROOM;
        let room_done = room.then(|| Defer(|| inc(&self.move_of(tg).done)));
        let (mut w1, _) = self.next_reg(0, tg, now, now, true); // first event, published with the key
        let (mut last, mut sat) = (now, 0u64);
        let (mut hot_restore, mut recalled) = (false, false);
        if src != 0 && age(now, s0 & TS_MASK) <= self.horizon && !self.hot_gone(self.stash_id(h, fp, tg), s1) {
            (last, recalled) = (s0 & TS_MASK, true);
            if is_hot(s1) {
                // it keeps its hot entry; the touch is counted once it is installed
                (w1, hot_restore) = (s1, true);
            } else {
                let over;
                (w1, over) = self.next_reg(s1, tg, last, now, false);
                if over || ((s0 & SAT_BIT) != 0 && hot(w1)) {
                    sat = SAT_BIT;
                }
            }
            r.seen = age(now, last) <= window;
            r.restored = (s0 & DEFER_MARK) == 0; // a key that waited for a slot was never evicted
        } else if self.lost_recently(now) {
            r.degraded = true;
        }
        // A recalled history keeps its last touch even when this caller's
        // clock is behind it (the register counted this touch in that unit
        // too): stamped with the older clock, a later window starting between
        // the two would miss the history's newest event.
        let stamp = now.max(last);
        let mut low = stamp; // the installed word0's last touch, and its drip log
        if DRIP_ON {
            if recalled && pushed && now <= last {
                low = s0 & (TS_MASK | DRIP_WORD); // this touch's event is in it already (W4d)
                if REGROW_ON && !hot_restore && self.unit_of(now) < self.unit_of(last) {
                    low = drip_cut(low); // the register counts it at the last touch's unit, not its own (W15)
                }
            } else if recalled {
                low = self.next0(s0, now) & (TS_MASK | DRIP_WORD);
            } else {
                low = drip_fresh(now);
            }
        }
        let mut mode = CLAIM_FULL;
        if self.ct || self.bg {
            mode = CLAIM_DEFER;
        }
        // The stripe may go early only where the tail below needs nothing of
        // it: not for a hot restore (hot_add, and the estimate's hot path,
        // need the new entry to stay put, which the stripe ensures: an evictor
        // try_locks it), nor in ConstantTime or Background.
        if hot_restore || self.ct || self.bg {
            own = None;
        }
        let mut ci = self.claim(h, fp, w1, now, low, sat, mode, own.as_deref_mut());
        if ci == CLAIM_WAIT {
            // No free slot: wait for one, in the stash (ConstantTime; pads
            // place it) or the wait room (Background; the placer thread
            // places it). If more than one key per 16 wait-room entries
            // waits, the placer isn't keeping up: search now.
            if (self.ct || self.deferred.load(SeqCst) <= (self.room_n * STASH_WAYS / 16) as i64)
                && self.stash_wait(self.stash_id(h, fp, tg), (fp << 48) | sat | low, w1, now)
            {
                // An evicted history that waits came back all the same: this
                // touch is Restored (and counted once; the touch that
                // installs it later recalls a waiting entry, which isn't).
                inc(&self.waited);
                if self.bg {
                    self.bg_kick();
                }
            } else {
                // its set is full: search (and evict) now rather than drop a history
                ci = self.claim(h, fp, w1, now, low, sat, CLAIM_FULL, own);
            }
        }
        if ci == -1 && (src == SRC_STASH || room) {
            // put it back for the retry
            self.put_back(self.stash_id(h, fp, tg), s0, s1, now);
        }
        drop(room_done); // in the table, or back in the room or the stash
        if ci == -1 {
            return Result { count: -1, ..Result::default() };
        }
        if hot_restore && !self.hot_add(w1, self.stash_id(h, fp, tg), now, -1, 0) {
            // The entry was reclaimed since hotGone: look again. The key's
            // slot (or wait) now points to another key's entry; the next look
            // finds that and counts this touch afresh (bump's reset, or
            // hotGone). The history went in with this touch's push (low):
            // before, the look pushed it again, and the log held the event
            // twice (lab/sw W9).
            return Result { count: MISS_PLACED, ..Result::default() };
        }
        if hot_restore && now < last {
            self.hot_lower(w1, self.stash_id(h, fp, tg), now);
        }
        if src == SRC_STASH && r.restored {
            inc(&self.claim_mu[(h >> (64 - CLAIM_STRIPE_BITS)) as usize].restored); // the stripe this first touch holds
        }
        if !want_count {
            return r;
        }
        let mut e = self.estimate_at(h, w1, stamp, drip_of(low), now, window, sat != 0);
        (e.seen, e.restored, e.degraded) = (r.seen, r.restored, r.degraded);
        e
    }

    /// claim installs fp in an empty or expired slot of the primary line,
    /// then the alternate line. If all eight are live it tries to relocate
    /// one of them to its own alternate line (one cuckoo step). Only then
    /// does it evict, taking the slot with the fewest events in the horizon
    /// (oldest on ties), so a spray of fresh keys cannot flush a repeat
    /// offender. w1 is the new key's tagged register, published together with
    /// its word0. Returns word0 index, or -1 if it lost a race for a slot and
    /// the caller should look the key up again (a racing writer may have
    /// completed it). The caller holds the key's claim stripe. With mode
    /// claimDefer (ConstantTime and Background) it searches and evicts
    /// nothing: with no free slot it returns claimWait, and the key waits for
    /// a slot (miss). The entry's last touch is stamp; now is the caller's
    /// clock (expiry, eviction scores).
    #[expect(clippy::too_many_arguments, reason = "the reference's signature, parameter for parameter")]
    pub(crate) fn claim(&self, h: u64, fp: u64, w1: u64, now: u64, stamp: u64, sat: u64, mode: i32, own: Own<'_, '_>) -> isize {
        let p = self.primary(h);
        self.claim_at(
            [p, self.alt(p, fp)],
            [(fp << 48) | sat | stamp, (fp << 48) | DISP_BIT | sat | stamp],
            w1,
            now,
            h >> (64 - CLAIM_STRIPE_BITS),
            mode,
            None,
            own,
        )
    }

    /// claimAt is claim for an entry with lines and words mine (primary,
    /// alternate), on claim stripe stripe, which the caller holds (noStripe:
    /// none). put installs the entry (None: install; see putNew).
    #[expect(clippy::too_many_arguments, reason = "the reference's signature, parameter for parameter")]
    pub(crate) fn claim_at(
        &self,
        lines: [u64; 2],
        mine: [u64; 2],
        w1: u64,
        now: u64,
        stripe: u64,
        mode: i32,
        put: PutFunc<'_>,
        mut own: Own<'_, '_>,
    ) -> isize {
        for (li, &line) in lines.iter().enumerate() {
            let base = (line * WORDS_PER_LINE) as isize;
            let mut s = 0;
            while s < WORDS_PER_LINE as isize {
                let w0 = ld(self.w(base + s));
                if w0 == 0 || age(now, w0 & TS_MASK) > self.horizon {
                    hooks::OPEN_SEEN.run(base + s);
                    let o1 = ld(self.w(base + s + 1));
                    if self.put_over(put, base + s, w0, o1, mine[li], w1) {
                        return base + s;
                    }
                    return -1;
                }
                s += 2;
            }
        }
        if mode == CLAIM_DEFER {
            return CLAIM_WAIT;
        }
        // Iterative deepening: all short paths before any long one. The deep
        // budget shrinks as recent searches fail, so an overfull table falls
        // back to cheap eviction instead of searching in vain.
        let p = self.pressure.load(SeqCst);
        let mut budget = 8 + (((RELOC_BUDGET - 8) * (u64::from(PRESSURE_ONE) - u64::from(p))) >> PRESSURE_SHIFT) as i64;
        if hooks::NO_LINE_BITS.load(SeqCst) || self.ct || !self.line_live.load(SeqCst) {
            // the full-line bits (linebits.rs): from the first eviction, never under ConstantTime
            self.warm_alts(lines);
        } else {
            self.warm_alts_unless_full(lines, self.line_quarter(now));
        }
        for depth in 0..=RELOC_DEPTH {
            for (li, &line) in lines.iter().enumerate() {
                let base = (line * WORDS_PER_LINE) as isize;
                let mut s = 0;
                while s < WORDS_PER_LINE as isize {
                    // with the budget spent, relocate can only say no: not called
                    if budget > 0 && self.relocate(base + s, line, mine[li], w1, now, depth, &mut budget, None, put) {
                        self.set_pressure(p, p - (p >> 3)); // EWMA toward "searches succeed"
                        return base + s;
                    }
                    s += 2;
                }
            }
        }
        self.set_pressure(p, p - (p >> 3) + (PRESSURE_ONE >> 3)); // EWMA toward "searches fail"
        let (mut victim, mut vli, mut victim_score, mut victim_w0, mut victim_w1) = (-1isize, 0usize, u64::MAX, 0u64, 0u64);
        let mut cand = [VictimCand::default(); 2 * SLOTS_PER_LINE as usize]; // the scanned candidates, in scan order (evict_tied)
        let mut nc = 0;
        for (li, &line) in lines.iter().enumerate() {
            let base = (line * WORDS_PER_LINE) as isize;
            let mut s = 0;
            while s < WORDS_PER_LINE as isize {
                let w0 = ld(self.w(base + s));
                let ts = w0 & TS_MASK;
                let vw1 = ld(self.w(base + s + 1));
                s += 2;
                // Read after the slot: a copy goes in only once its move is
                // counted, so a key whose move is under way is left alone. A
                // busy word1 (a hold, or a move's hidden copy) can't be
                // taken.
                let mv = self.move_of(vw1 >> TAG_SHIFT);
                if (vw1 >> TAG_SHIFT) == TAG_BUSY || mv.begun.load(SeqCst) != mv.done.load(SeqCst) {
                    continue;
                }
                // A candidate whose newest bucket alone outweighs the lightest
                // so far can't be the lightest: its mass isn't decoded
                // (mass_floor).
                let mut ms = self.mass_floor(vw1, ts, now);
                if ms <= victim_score >> 48 {
                    ms = self.mass(self.slot_id(line, w0, vw1), vw1, ts, now);
                }
                let score = (ms.min((1 << 16) - 1) << 48) | ts;
                cand[nc] = VictimCand { i: base + s - 2, li, score, w0, w1: vw1 };
                nc += 1;
                if score < victim_score {
                    (victim, vli, victim_score, victim_w0, victim_w1) = (base + s - 2, li, score, w0, vw1);
                }
            }
        }
        if victim < 0 {
            return -1; // every candidate is mid-move: look again
        }
        hooks::VICTIM.run(());
        let r = self.evict(lines[vli], mine[vli], w1, now, stripe, put, victim, victim_w0, victim_w1, own.as_deref_mut());
        if r != EVICT_BUSY {
            return r;
        }
        if self.ct {
            return -1; // ConstantTime's placement keeps its one attempt
        }
        let v = VictimCand { i: victim, li: vli, score: victim_score, w0: victim_w0, w1: victim_w1 };
        self.evict_tied(lines, mine, w1, now, stripe, put, &cand[..nc], v, own)
    }

    /// evictTied is claim_at's eviction when the victim v's stripe is held by
    /// another core (T1). Another candidate of the same weight (it differs from
    /// v only in age, the tie-break) goes instead if its stripe is free, in
    /// scan order; else v again, up to 4 more times, yielding between; else -1
    /// and the first touch starts over, as before. A heavier candidate never
    /// goes: under contention a free choice would lean evictions toward
    /// heavier keys, which no single-thread check could see. With one thread
    /// no try_lock fails, so this never runs.
    #[expect(clippy::too_many_arguments, reason = "the reference's signature, parameter for parameter")]
    pub(crate) fn evict_tied(
        &self,
        lines: [u64; 2],
        mine: [u64; 2],
        w1: u64,
        now: u64,
        stripe: u64,
        put: PutFunc<'_>,
        cand: &[VictimCand],
        v: VictimCand,
        mut own: Own<'_, '_>,
    ) -> isize {
        for c in cand {
            if c.i == v.i || c.score >> 48 != v.score >> 48 {
                continue;
            }
            let r = self.evict(lines[c.li], mine[c.li], w1, now, stripe, put, c.i, c.w0, c.w1, own.as_deref_mut());
            if r != EVICT_BUSY {
                return r;
            }
        }
        for _ in 0..4 {
            yield_now();
            let r = self.evict(lines[v.li], mine[v.li], w1, now, stripe, put, v.i, v.w0, v.w1, own.as_deref_mut());
            if r != EVICT_BUSY {
                return r;
            }
        }
        -1
    }

    /// evict is claimAt's eviction of the slot at word index victim (in
    /// line, holding victimW0/victimW1) for the new entry mine0/mine1:
    /// claimAt's return.
    #[expect(clippy::too_many_arguments, reason = "the reference's signature, parameter for parameter")]
    pub(crate) fn evict(
        &self,
        line: u64,
        mine0: u64,
        mine1: u64,
        now: u64,
        stripe: u64,
        put: PutFunc<'_>,
        victim: isize,
        victim_w0: u64,
        victim_w1: u64,
        own: Own<'_, '_>,
    ) -> isize {
        // The victim's history goes to the stash under the victim's own claim
        // stripe (its hash's top bits are its fp's), so a first touch of the
        // victim, which takes that stripe, finds it either still here or
        // already stashed. TryLock: the caller holds its own stripe.
        let vs = victim_w0 >> (64 - CLAIM_STRIPE_BITS);
        let _mu;
        if vs != stripe {
            match self.claim_mu[vs as usize].try_lock() {
                Some(g) => _mu = g,
                None => return EVICT_BUSY,
            }
        }
        // A move of the victim's stripe that began after the scan may have
        // copied the victim, and its hand-off would then fail: back off (see
        // moveCount).
        let m = self.move_of(victim_w1 >> TAG_SHIFT);
        m.evicting.fetch_add(1, SeqCst);
        let _evicting = Defer(|| {
            m.evicting.fetch_add(-1, SeqCst);
        });
        if m.begun.load(SeqCst) != m.done.load(SeqCst) {
            return -1;
        }
        // Between the install and the stash a lock-free lookup finds the
        // victim in neither; the move count tells it to look again.
        inc(&m.begun);
        let _done = Defer(|| inc(&m.done));
        if !self.put_new(put, victim, victim_w0, victim_w1, mine0, mine1) {
            return -1;
        }
        if let Some(own) = own {
            if vs != stripe && own.is_some() {
                // M5: the new key is in, so its own stripe guards nothing more
                // here (another first touch of it finds it and counts; miss's
                // tail needs none of it: see miss). Released now, another
                // first touch on that stripe goes on while the victim's history
                // goes to the stash under the victim's stripe, still held
                // (go/verify/tla/EarlyRelease.tla). A victim on the toucher's
                // own stripe keeps it held until stashed.
                drop(own.take());
                hooks::EARLY_RELEASED.run(());
            }
        }
        inc(&m.evictions); // the victim's move count, written above
        if !self.ct {
            self.line_bits_for(); // the full-line bits come with the first eviction (linebits.rs)
        }
        self.stash_put(self.slot_id(line, victim_w0, victim_w1), victim_w0, victim_w1, now);
        victim
    }

    /// putNew installs a new key's entry with put, or install if put is
    /// None.
    #[inline]
    pub(crate) fn put_new(&self, put: PutFunc<'_>, i: isize, w0: u64, w1: u64, mine0: u64, mine1: u64) -> bool {
        if let Some(put) = put {
            return put(i, w0, w1, mine0, mine1);
        }
        self.install(i, w0, w1, mine0, mine1)
    }

    /// putOver is putNew over slot i's expired occupant w0 (0: none), whose
    /// word1 read w1. The hold (word1 busy until word0 is taken) counts as a
    /// move of the stripe of w1's tag, whoever has w1 by then: a touch at a
    /// clock that finds the occupant live may move word0 on during it (the
    /// install then puts word1 back), and its count, finding word1 busy,
    /// looks the key up again; that lookup, or another touch's, must not miss
    /// the slot and put the key in a second one (claims A27). w0 and w1 are
    /// two reads: a key installed between them has w1, and the hold, counted
    /// on w0's stripe (or on none, over a word0 of 0), hid it from its own
    /// touches and reads (claims A28). The occupant's hot entry is closed
    /// before the move ends, while a first touch of it still waits (hotDrop).
    pub(crate) fn put_over(&self, put: PutFunc<'_>, i: isize, w0: u64, w1: u64, mine0: u64, mine1: u64) -> bool {
        if w1 == 0 || (w1 >> TAG_SHIFT) == TAG_BUSY {
            // free (word1 is 0 only once word0 is), or held: no hold to count
            return self.put_new(put, i, w0, w1, mine0, mine1);
        }
        let m = self.move_of(w1 >> TAG_SHIFT); // whoever holds w1 when the install takes it
        inc(&m.begun);
        let ok = self.put_new(put, i, w0, w1, mine0, mine1);
        if ok && w0 != 0 {
            self.hot_drop(self.slot_id((i as u64) / WORDS_PER_LINE, w0, w1), w1);
        }
        inc(&m.done);
        ok
    }

    /// set_pressure stores the search pressure q over p, the value this
    /// search read. An overfull table's pressure rests at one value: written
    /// only when it moves, its line isn't passed between cores at every
    /// first touch.
    #[inline(always)]
    fn set_pressure(&self, p: u32, q: u32) {
        if q != p {
            self.pressure.store(q, SeqCst);
        }
    }

    /// warmAlts prefetches the alternate line of every entry in lines: the
    /// misses are in flight together, and the search that follows finds the
    /// lines on their way or cached.
    pub(crate) fn warm_alts(&self, lines: [u64; 2]) {
        self.warm_line(lines[0]);
        self.warm_line(lines[1]);
    }

    /// warmLine prefetches the alternate line of each entry in line. A
    /// prefetch, not a load: nothing waits for the line before the search
    /// reads it. Four misses at once is about what the reference's host keeps
    /// in flight (claims S42); a whole level of the search at once (32) is not.
    pub(crate) fn warm_line(&self, line: u64) {
        let base = (line * WORDS_PER_LINE) as isize;
        let mut s = 0;
        while s < WORDS_PER_LINE as isize {
            let w0 = ld(self.w(base + s));
            if w0 != 0 {
                crate::cpu::prefetch(&self.words[(self.alt(line, w0 >> 48) * WORDS_PER_LINE) as usize]);
            }
            s += 2;
        }
    }

    /// install hands slot i (word index), if it still holds w0/w1, to the
    /// entry mine0/mine1. word1 goes busy first: a reader of the old occupant
    /// then misses rather than matching a half-written slot, and a late
    /// writer to the old register (bump) backs off. Nobody else writes a busy
    /// word1, so it is then set with plain stores.
    pub(crate) fn install(&self, i: isize, w0: u64, w1: u64, mine0: u64, mine1: u64) -> bool {
        if (w1 >> TAG_SHIFT) == TAG_BUSY || !cas(self.w(i + 1), w1, BUSY) {
            return false;
        }
        hooks::INSTALLING.run(i);
        if !cas(self.w(i), w0, mine0) {
            st(self.w(i + 1), w1); // lost the slot; put word1 back
            return false;
        }
        self.line_put(i, mine0 & TS_MASK, false);
        st(self.w(i + 1), mine1);
        true
    }

    /// relocate moves the entry at word index i (in line) to its alternate
    /// line and installs mine0/mine1 in its place. If that line is full it
    /// first relocates one of its entries, up to depth more steps (a bounded
    /// cuckoo path).
    ///
    /// The copy is installed hidden (word1 busy): no lookup finds it and no
    /// touch counts in it. The hand-off takes the source only if its words
    /// are still those copied (install's CASes), and only then is the copy's
    /// word1 published, so a key is never live in two slots. Before, the copy
    /// was visible from its install: a touch that had found the source a
    /// moment before counted there while reads found the copy (they scan its
    /// line first), and a copy of words read before the key was evicted came
    /// back as a second history whose touches the failed hand-off then
    /// dropped (claims A23). If the source changed (a touch reached it, or
    /// the key was evicted) the move is abandoned and the copy, which counted
    /// nothing, cleared.
    ///
    /// The move counts in its key's stripe (f.moves) from before the copy is
    /// installed to its publication or clearing: a lookup that misses
    /// meanwhile (between the hand-off and the publication the key is in no
    /// slot a lookup matches) looks again, and an evictor leaves the source
    /// alone. parent is the move whose copy (mine0; mine1 is busy, the parent
    /// publishes it) this one installs, None for a new key, which put
    /// installs.
    #[expect(clippy::too_many_arguments, reason = "the reference's signature, parameter for parameter")]
    pub(crate) fn relocate(
        &self,
        i: isize,
        line: u64,
        mine0: u64,
        mine1: u64,
        now: u64,
        depth: i32,
        budget: &mut i64,
        parent: Option<&MoveCount>,
        put: PutFunc<'_>,
    ) -> bool {
        let w0 = ld(self.w(i));
        if w0 == 0 {
            return false;
        }
        if *budget <= 0 {
            return false;
        }
        *budget -= 1;
        let w1 = ld(self.w(i + 1));
        if (w1 >> TAG_SHIFT) == TAG_BUSY || ld(self.w(i)) != w0 {
            return false; // being installed or realigned, or touched since: a copy would pair stale words
        }
        hooks::PICKED.run(i);
        let a = self.alt(line, w0 >> 48);
        // the full-line bits (linebits.rs), off under ConstantTime: the budget is spent either way
        let bits = depth == 0 && !hooks::NO_LINE_BITS.load(SeqCst) && !self.ct;
        let mut q = 0;
        if bits {
            q = self.line_quarter(now);
            if self.line_is_full(a, q) {
                self.line_skipped(a, q);
                return false;
            }
        }
        let base = (a * WORDS_PER_LINE) as isize;
        let moved = w0 ^ DISP_BIT; // displaced iff it wasn't
        let m = self.move_of(w1 >> TAG_SHIFT); // the entry's key's stripe
        let replace = |d: isize| -> bool {
            // the hidden copy is at d; now take the source
            let _done = Defer(|| inc(&m.done));
            if let Some(parent) = parent {
                inc(&parent.begun); // the parent's copy goes in (hidden) with this install
                if parent.evicting.load(SeqCst) != 0 {
                    inc(&parent.done);
                    self.abandon(d);
                    return false;
                }
            }
            if self.put_new(put, i, w0, w1, mine0, mine1) {
                // deeper levels pass no put: install
                st(self.w(d + 1), w1); // the source held w0/w1 until the hand-off: publish
                inc(&m.relocations); // the entry's move count, written by this move
                return true;
            }
            if let Some(parent) = parent {
                inc(&parent.done); // ...or doesn't
            }
            self.abandon(d); // a touch reached the source first, or the key was evicted
            false
        };
        let (mut live, mut min_last) = (0u64, u64::MAX);
        let mut s = 0;
        while s < WORDS_PER_LINE as isize {
            let d0 = ld(self.w(base + s));
            if d0 != 0 && age(now, d0 & TS_MASK) <= self.horizon {
                (live, min_last) = (live + 1, min_last.min(d0 & TS_MASK));
                s += 2;
                continue;
            }
            inc(&m.begun);
            if m.evicting.load(SeqCst) != 0 {
                // an eviction of this stripe is under way: it may take the source
                inc(&m.done);
                return false;
            }
            let d1 = ld(self.w(base + s + 1));
            if self.put_over(None, base + s, d0, d1, moved, BUSY) {
                hooks::COPIED.run(());
                return replace(base + s);
            }
            inc(&m.done);
            s += 2;
        }
        if bits && live == SLOTS_PER_LINE && min_last + self.horizon >= self.line_end(q) {
            self.line_set_full(a, q);
        }
        if depth > 0 {
            self.warm_line(a); // the next lines of a's entries together, not one miss at a time
            let mut s = 0;
            while s < WORDS_PER_LINE as isize {
                if self.relocate(base + s, a, moved, BUSY, now, depth - 1, budget, Some(m), None) {
                    return replace(base + s);
                }
                s += 2;
            }
        }
        false
    }

    /// abandon clears the hidden copy at word index d of a move whose source
    /// changed before the hand-off, word0 first (a slot is never a
    /// fingerprint with an empty register). Nobody else writes a busy word1.
    pub(crate) fn abandon(&self, d: isize) {
        st(self.w(d), 0);
        st(self.w(d + 1), 0);
        self.line_put(d, 0, true);
    }
}
