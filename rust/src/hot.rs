//! hot.go: hot entries.
//!
//! A key whose register would overflow (more than 31 events in its newest
//! Horizon/24 unit, 12.4/s at a 60 s horizon, or a merge past an older
//! bucket's width) is promoted instead: its register moves to a hot entry,
//! the same 7 buckets with 32-bit counters in a side table of one cache line
//! per entry, so its counts stay exact far past any real rate. The slot keeps
//! word0 and the key's tag; word1's 48 register bits hold the entry's index
//! with bucket 0 empty, which no register has (bucket 0 counts the unit of
//! the register's last event, so it holds at least 1). Lookups, the
//! false-positive rate and the slot protocol are unchanged.
//!
//! The table is allocated on the first promotion (Config.Hot entries). An
//! entry belongs to the identity (stashID) it records and is given up when
//! the slot that points to it is, when its newest event is past the horizon
//! (reclaim) or when its key's rate falls (demote). With every entry in use a
//! key isn't promoted: it saturates as without hot entries, and HotRefused
//! counts it. Writers lock an entry (its version is odd while held); readers
//! read it as a seqlock.
//!
//! A hot entry is named by its index and its key's identity, so a reference
//! left over from before the entry was reclaimed and given to the same key
//! again would name the key's new one. There is none: a key's entry has one
//! reference, in its slot, in a way of the stash or the wait room, or with
//! the thread that moves the key between them, and it is gone before the
//! entry can be the key's again. Whoever discards a history closes its entry
//! (hotDrop), a slot's before the key can be found gone; a reclaim clears its
//! owner's ways (hotForget), and a way is written only while the entry is the
//! key's (hotGone, under the set's lock); the key's own reset closes it before
//! the key can be promoted (hotHold); and a promotion's entry stays locked
//! until word1 points to it (hotAlloc). A stalled touch can still hold an old
//! pointer: its event is the key's, and so is the entry it adds to. No clock
//! decides any of it: callers' clocks can be any distance apart.
//!
//! Locks are taken in this order: a claim stripe, a stash or wait-room set,
//! an entry, the free list (HotTable::mu). reclaim alone locks entries under
//! the free list's lock, and whoever holds an entry waits for nothing. No
//! thread holds two entries: a hot pointer is reset only past the horizon,
//! and the register it leaves, one event, is never promoted by the same step.

use std::sync::Mutex;
use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicI64, AtomicU32, AtomicU64};
use std::thread::yield_now;

use crate::cpu;
use crate::filter::Core;
use crate::hooks;
use crate::register::{BUCKET_BITS, BUCKET_BITS0, N_BUCKETS, REG_MASK, Register, UNITS_PER_HORIZON, bucket_start, pack, unpack};
use crate::slots::*;
use crate::stash::{STASH_WAYS, StashEntry};

/// the index sits above bucket 0's empty bits
pub(crate) const HOT_IDX_SHIFT: u32 = BUCKET_BITS0;
pub(crate) const HOT_IDX_MASK: u64 = (1 << (48 - HOT_IDX_SHIFT)) - 1;
pub(crate) const SAT_NONE: i64 = i64::MIN;

// Bucket 0's word: a touch in the entry's own unit adds to the count with one
// CAS while hotClosed is clear (add). A writer closes it on taking the entry
// and reopens it with the next generation on leaving, so a CAS that read the
// word before a change of owner or unit fails.
//
// The word's top 4 bits hold bucket 0's onset, as a register's onset field
// does (claims D29), so a reader takes it with the count and a snapshot
// carries it; the generation keeps the 27 bits between.
pub(crate) const HOT_COUNT: u64 = (1 << 32) - 1;
pub(crate) const HOT_CLOSED: u64 = 1 << 32;
pub(crate) const HOT_GEN: u64 = 1 << 33;
pub(crate) const HOT_ON_SHIFT: u32 = 60;
pub(crate) const HOT_ON_MASK: u64 = ONSET_MASK << HOT_ON_SHIFT;

#[repr(C, align(64))]
#[derive(Default)]
pub(crate) struct HotEntry {
    pub(crate) ver: AtomicU64,   // odd while a writer holds the entry
    pub(crate) id: AtomicU64,    // owner's identity; 0: free
    pub(crate) epoch: AtomicI64, // unit of bucket 0
    pub(crate) sat: AtomicI64,   // newest unit whose events may be missing (counts are floors there); satNone
    pub(crate) c0: AtomicU64,    // bucket 0's count (hotCount) | hotClosed | generation (hotGen and up)
    pub(crate) c: [AtomicU32; N_BUCKETS - 1],
}

const _: () = assert!(size_of::<HotEntry>() == 64);

/// isHot reports whether word1 points at a hot entry instead of holding a
/// register.
#[inline(always)]
pub(crate) fn is_hot(w1: u64) -> bool {
    (w1 & ((1 << BUCKET_BITS0) - 1)) == 0 && (w1 & REG_MASK) != 0
}

#[inline(always)]
pub(crate) fn hot_idx(w1: u64) -> u64 {
    (w1 >> HOT_IDX_SHIFT) & HOT_IDX_MASK
}

/// The part of a hotTable its mutex guards.
#[derive(Default)]
pub(crate) struct HotFree {
    pub(crate) free: Vec<u32>,
    pub(crate) next: u64, // entries never handed out: next..len(e)-1
    pub(crate) hand: u64, // reclaim scan position
}

pub(crate) struct HotTable {
    pub(crate) e: Box<[HotEntry]>, // index 0 unused
    pub(crate) mu: Mutex<HotFree>,
    pub(crate) full: AtomicI64, // unit in which an allocation last found no entry
    pub(crate) in_use: AtomicI64,
    pub(crate) demoted: AtomicU64,
}

/// view is a register's state, narrow or hot: bucket counts at unit e, bucket
/// 0's onset in sixteenths of its unit (0 says nothing) and, for a hot entry,
/// the newest unit whose events may be missing.
#[derive(Clone, Copy, Default, Debug)]
pub(crate) struct View {
    pub(crate) e: i64,
    pub(crate) c: [u64; N_BUCKETS],
    pub(crate) on: u64,
    pub(crate) sat: i64,
    pub(crate) hot: bool,
}

impl HotEntry {
    pub(crate) fn lock(&self) -> u64 {
        let mut spins = 0u32;
        loop {
            let v = self.ver.load(SeqCst);
            if (v & 1) == 0 && cas(&self.ver, v, v + 1) {
                self.c0.fetch_or(HOT_CLOSED, SeqCst);
                return v + 1;
            }
            if (spins & 63) == 63 {
                yield_now();
            }
            spins = spins.wrapping_add(1);
        }
    }

    pub(crate) fn unlock(&self, ver: u64) {
        let c = self.c0.load(SeqCst);
        // the generation wraps inside its bits
        self.c0.store((((c & !HOT_CLOSED).wrapping_add(HOT_GEN)) & !HOT_ON_MASK) | (c & HOT_ON_MASK), SeqCst);
        self.ver.store(ver + 1, SeqCst);
    }

    /// load reads the entry's state; the caller holds it or validates the
    /// version around the call.
    pub(crate) fn load(&self) -> View {
        let mut v = View { e: self.epoch.load(SeqCst), sat: self.sat.load(SeqCst), hot: true, ..View::default() };
        let c0 = self.c0.load(SeqCst);
        (v.c[0], v.on) = (c0 & HOT_COUNT, c0 >> HOT_ON_SHIFT);
        for j in 1..N_BUCKETS {
            v.c[j] = u64::from(self.c[j - 1].load(SeqCst));
        }
        v
    }

    /// store writes v into a held entry. A count past 32 bits (~1.7e9 events
    /// per second for a unit) is kept as a floor.
    pub(crate) fn store(&self, v: &mut View) {
        for j in 0..N_BUCKETS {
            if v.c[j] > u64::from(u32::MAX) {
                (v.c[j], v.sat) = (u64::from(u32::MAX), v.sat.max(v.e));
            }
            if j == 0 {
                self.c0.store((self.c0.load(SeqCst) & !(HOT_COUNT | HOT_ON_MASK)) | v.c[0] | (v.on << HOT_ON_SHIFT), SeqCst);
            } else {
                self.c[j - 1].store(v.c[j] as u32, SeqCst);
            }
        }
        self.epoch.store(v.e, SeqCst);
        self.sat.store(v.sat, SeqCst);
    }
}

impl HotTable {
    /// A table of n entries (index 0 unused), none handed out.
    pub(crate) fn new(n: u64) -> HotTable {
        let t = HotTable {
            e: (0..n + 1).map(|_| HotEntry::default()).collect(),
            mu: Mutex::new(HotFree { free: Vec::new(), next: 1, hand: 0 }),
            full: AtomicI64::new(SAT_NONE),
            in_use: AtomicI64::new(0),
            demoted: AtomicU64::new(0),
        };
        // Written as it is made: its pages are faulted now (prefault).
        t
    }

    #[inline]
    pub(crate) fn guard(&self) -> std::sync::MutexGuard<'_, HotFree> {
        self.mu.lock().unwrap_or_else(std::sync::PoisonError::into_inner)
    }

    /// read returns entry idx's state if it belongs to id.
    pub(crate) fn read(&self, idx: u64, id: u64) -> (View, bool) {
        let e = &self.e[idx as usize];
        let mut spins = 0u32;
        loop {
            let v1 = e.ver.load(SeqCst);
            if (v1 & 1) == 0 {
                let owner = e.id.load(SeqCst);
                let v = e.load();
                if e.ver.load(SeqCst) == v1 {
                    return (v, owner == id);
                }
            }
            if (spins & 63) == 63 {
                yield_now();
            }
            spins = spins.wrapping_add(1);
        }
    }

    /// add counts n events at now (unit u) into entry idx of f's table if it
    /// belongs to id. Events at a unit older than the entry's go to the
    /// bucket that covers it. If slot (a word0 index; -1: none) is the slot
    /// whose word1 points here (old), a touch that starts a new unit with
    /// every bucket at most half the register's width hands the counts back
    /// to the slot as a register and frees the entry (demote), if the slot is
    /// still the key's (fpd).
    #[expect(clippy::too_many_arguments, reason = "the reference's signature, parameter for parameter")]
    pub(crate) fn add(&self, f: &Core, idx: u64, id: u64, n: u64, u: i64, now: u64, slot: isize, old: u64, fpd: u64) -> bool {
        let e = &self.e[idx as usize];
        loop {
            // the usual case, a touch in the entry's own unit: one CAS
            let c = e.c0.load(SeqCst);
            if (c & HOT_CLOSED) != 0 || e.id.load(SeqCst) != id || e.epoch.load(SeqCst) != u || (c & HOT_COUNT) + n > HOT_COUNT {
                break;
            }
            if cas(&e.c0, c, c + n) {
                return true;
            }
        }
        let ver = e.lock();
        if e.id.load(SeqCst) != id {
            e.unlock(ver);
            return false;
        }
        if u == e.epoch.load(SeqCst) {
            let c = (e.c0.load(SeqCst) & HOT_COUNT) + n;
            if c <= HOT_COUNT {
                e.c0.store((e.c0.load(SeqCst) & !HOT_COUNT) | c, SeqCst);
                e.unlock(ver);
                return true;
            }
        }
        let mut v = e.load();
        if u > v.e {
            advance_wide(&mut v.c, v.e, u);
            (v.e, v.on) = (u, f.onset_of(now, u)); // these events start bucket 0
            v.c[0] += n;
        } else if u == v.e {
            v.c[0] += n;
            v.on = v.on.min(f.onset_of(now, u)); // a caller behind the onset
        } else {
            let mut x = [0u64; N_BUCKETS];
            x[0] = n;
            advance_wide(&mut x, u, v.e);
            for j in 0..N_BUCKETS {
                v.c[j] += x[j];
            }
        }
        if slot >= 0 && v.e == u && demotable(&v, u) {
            let r: Register = v.c;
            let nw = (old & !((1u64 << TAG_SHIFT) - 1)) | (v.on << ONSET_SHIFT) | pack(&r);
            if f.demote_slot(slot, old, nw, u, fpd) {
                e.id.store(0, SeqCst);
                e.unlock(ver);
                self.put_free(idx);
                inc(&self.demoted);
                return true;
            }
        }
        e.store(&mut v);
        e.unlock(ver);
        true
    }

    /// putFree puts a closed entry (its owner 0) on the free list.
    pub(crate) fn put_free(&self, idx: u64) {
        self.in_use.fetch_add(-1, SeqCst);
        let mut g = self.guard();
        g.free.push(idx as u32);
        self.full.store(SAT_NONE, SeqCst);
    }

    /// reclaim takes an entry whose newest event is past the horizon at unit
    /// u, and returns it and whose it was (caller holds t.mu: g). A slot, or a
    /// way of the stash or the wait room, can still point to it: it is no
    /// key's now, so nothing they do reaches it, and hotForget clears the
    /// ways before it is given out again.
    pub(crate) fn reclaim(&self, g: &mut HotFree, u: i64) -> (u64, u64) {
        let dead = u - UNITS_PER_HORIZON as i64 - 2;
        let n = (self.e.len() - 1) as u64;
        for _ in 0..n.min(256) {
            g.hand = g.hand % n + 1;
            let e = &self.e[g.hand as usize];
            if e.id.load(SeqCst) == 0 || e.epoch.load(SeqCst) >= dead {
                continue; // free ones are on the free list
            }
            let ver = e.lock();
            let was = e.id.load(SeqCst);
            let ok = was != 0 && e.epoch.load(SeqCst) < dead;
            if ok {
                e.id.store(0, SeqCst);
            }
            e.unlock(ver);
            if ok {
                self.in_use.fetch_add(-1, SeqCst);
                return (g.hand, was);
            }
        }
        (0, 0)
    }
}

/// demotable: v fits a register at half of every bucket's width (so the key
/// isn't promoted again at once), and no event of the register's span is
/// missing.
pub(crate) fn demotable(v: &View, u: i64) -> bool {
    if v.sat != SAT_NONE && v.sat + 2 * UNITS_PER_HORIZON as i64 >= u {
        return false;
    }
    for (j, &c) in v.c.iter().enumerate() {
        if c > ((1u64 << BUCKET_BITS[j]) - 1) / 2 {
            return false;
        }
    }
    true
}

/// advanceWide is register.advance for a hot entry's uncapped counts.
pub(crate) fn advance_wide(r: &mut [u64; N_BUCKETS], u0: i64, u1: i64) {
    if u1 <= u0 {
        return;
    }
    if u1 - u0 > 2 * UNITS_PER_HORIZON as i64 {
        *r = [0; N_BUCKETS];
        return;
    }
    let mut starts = [0i64; N_BUCKETS];
    for (j, s) in starts.iter_mut().enumerate() {
        *s = bucket_start(u1, j);
    }
    let mut out = [0u64; N_BUCKETS];
    let mut j = 0;
    for k in 0..N_BUCKETS {
        if r[k] == 0 {
            continue;
        }
        let start = bucket_start(u0, k);
        while j < N_BUCKETS && start < starts[j] {
            j += 1;
        }
        if j == N_BUCKETS {
            break; // older buckets only start earlier: all dropped
        }
        out[j] += r[k];
    }
    *r = out;
}

impl Core {
    /// hotTable: the table, allocated on the first promotion.
    pub(crate) fn hot_table(&self) -> &HotTable {
        self.hot.get_or_init(|| HotTable::new(self.hot_n))
    }

    /// demoteSlot is a demotion's swap of the word1 of slot i (a word0
    /// index) from the hot pointer p to the register nw, at unit u, taken
    /// only while word0's last touch is in u: by one 16-byte CAS of both
    /// words, word0 compared as loaded, or else under a hold of word1, word0
    /// read under it. A register must never sit beside a last touch of
    /// another unit, and a touch of the hot key into a later unit moves word0
    /// while word1 points here (touch's stamp, which compares word1 or holds
    /// it in turn). And only while word0 is still the key's (fpd): a key of
    /// its tag that took the slot can have p there too, left from before the
    /// entry was the key's. A demotion that loses the race is left for a later
    /// unit.
    pub(crate) fn demote_slot(&self, i: isize, p: u64, nw: u64, u: i64, fpd: u64) -> bool {
        if cpu::has_cas2() {
            let w0 = ld(self.w(i));
            return (w0 >> 47) == fpd && self.unit_of(w0 & TS_MASK) == u && cpu::cas2(&self.words[i as usize..i as usize + 2], w0, p, w0, nw);
        }
        let m = self.move_of(p >> TAG_SHIFT);
        inc(&m.begun);
        let _done = Defer(|| inc(&m.done));
        if !cas(self.w(i + 1), p, BUSY) {
            return false;
        }
        let w0 = ld(self.w(i));
        if (w0 >> 47) != fpd || self.unit_of(w0 & TS_MASK) != u {
            st(self.w(i + 1), p);
            return false;
        }
        st(self.w(i + 1), nw);
        true
    }

    /// hotAlloc takes a free entry for id, holding v, and returns it locked,
    /// with its version, or 0 if none is free. The caller unlocks it once a
    /// slot's word1 points to it, or gives it back (hotEnd): a touch still
    /// holding a pointer from an earlier use of the entry by the same key
    /// waits, and adds to it only if it is the key's. Before, the add could
    /// land first, and went with the entry when the promotion failed.
    ///
    /// Returns (idx, ver).
    pub(crate) fn hot_alloc(&self, id: u64, v: &mut View, now: u64) -> (u64, u64) {
        let t = self.hot_table();
        let u = self.unit_of(now);
        if t.full.load(SeqCst) == u {
            // found none in this unit already: don't search again
            inc(&self.hot_refused);
            return (0, 0);
        }
        let (idx, was);
        {
            let mut g = t.guard();
            if let Some(x) = g.free.pop() {
                (idx, was) = (u64::from(x), 0);
            } else if g.next < t.e.len() as u64 {
                (idx, was) = (g.next, 0);
                g.next += 1;
            } else {
                (idx, was) = t.reclaim(&mut g, u);
            }
            if idx == 0 {
                t.full.store(u, SeqCst);
            }
        }
        if idx == 0 {
            inc(&self.hot_refused);
            return (0, 0);
        }
        if was != 0 {
            self.hot_forget(was, idx);
        }
        let e = &t.e[idx as usize];
        let ver = e.lock();
        e.id.store(id, SeqCst);
        e.store(v);
        t.in_use.fetch_add(1, SeqCst);
        (idx, ver)
    }

    /// hotClose gives up entry idx if it belongs to id and returns its last
    /// state. A writer that loses the race finds the id changed and looks
    /// again.
    pub(crate) fn hot_close(&self, idx: u64, id: u64) -> (View, bool) {
        let Some(t) = self.hot.get() else {
            return (View::default(), false);
        };
        let e = &t.e[idx as usize];
        let ver = e.lock();
        let (mut v, mut ok) = (View::default(), false);
        if e.id.load(SeqCst) == id {
            (v, ok) = (e.load(), true);
            e.id.store(0, SeqCst);
        }
        e.unlock(ver);
        if ok {
            t.put_free(idx);
        }
        (v, ok)
    }

    /// promote moves the register of the key in slot i (word index; w0 and
    /// old: its words, last: its lastTouch before this touch) to a hot entry
    /// with this touch counted, instead of letting the touch spill. It
    /// returns the slot's new word1, or ok false if no entry is free, a word
    /// changed meanwhile, or the slot is another key's (claims A29).
    pub(crate) fn promote(&self, i: isize, w0: u64, old: u64, tg: u64, last: u64, now: u64) -> (u64, bool) {
        let (w1, ver) = self.hot_entry_for(i, w0, old, tg, last, now);
        if w1 == 0 {
            return (0, false);
        }
        // Published under a hold, counted as a move, not by a CAS from old: a
        // slot handed to a key with old's tag can hold old bit for bit, and
        // would point to this key's entry. Under the hold, word0 says whose
        // the slot is. It must also have the saturated bit and the unit that
        // the entry was copied with: a full register is the same old in the
        // next unit, once that has filled it again, and the entry would date
        // its counts a unit back; and a touch that could not count in old,
        // with no entry free, has set the bit instead.
        let m = self.move_of(tg);
        inc(&m.begun);
        let _done = Defer(|| inc(&m.done));
        if !cas(self.w(i + 1), old, BUSY) {
            self.hot_end(w1, ver, true); // never published
            return (0, false);
        }
        let a = ld(self.w(i));
        if a != w0 && ((a >> 46) != (w0 >> 46) || self.unit_of(a & TS_MASK) != self.unit_of(last)) {
            st(self.w(i + 1), old);
            self.hot_end(w1, ver, true);
            return (0, false);
        }
        if crate::drip::REGROW_ON && self.unit_of(now) < self.unit_of(last) && !self.cut_word0(i, w0 >> 47) {
            // The entry counts the event at the last touch's unit, not its own:
            // the log is cut before the pointer is published (W15).
            st(self.w(i + 1), old);
            self.hot_end(w1, ver, true);
            return (0, false);
        }
        st(self.w(i + 1), w1);
        self.hot_end(w1, ver, false);
        inc(&self.promoted);
        (w1, true)
    }

    /// promoteHeld is promote for a touch that holds slot i's word1 busy
    /// (realign), which publishes w1 itself and then unlocks its entry
    /// (hotEnd).
    ///
    /// Returns (w1, ver).
    pub(crate) fn promote_held(&self, i: isize, w0: u64, old: u64, tg: u64, last: u64, now: u64) -> (u64, u64) {
        let (w1, ver) = self.hot_entry_for(i, w0, old, tg, last, now);
        if w1 != 0 {
            inc(&self.promoted);
        }
        (w1, ver)
    }

    /// hotEntryFor takes a free hot entry for the key in slot i (word0 w0,
    /// its register old, last touched at last) holding old's counts and one
    /// event at now: word1 pointing to it (0 if none is free), and its
    /// version, locked (hotAlloc).
    pub(crate) fn hot_entry_for(&self, i: isize, w0: u64, old: u64, tg: u64, last: u64, now: u64) -> (u64, u64) {
        if self.hot_n == 0 {
            return (0, 0);
        }
        if let Some(t) = self.hot.get() {
            if t.full.load(SeqCst) == self.unit_of(now) {
                inc(&self.hot_refused); // every entry was in use a moment ago: don't search again this unit
                return (0, 0);
            }
        }
        let id = self.slot_id((i as u64) / WORDS_PER_LINE, w0, old);
        let mut v = View { e: self.unit_of(last), on: (old >> ONSET_SHIFT) & ONSET_MASK, sat: SAT_NONE, hot: true, ..View::default() };
        v.c = unpack(old & REG_MASK);
        if (w0 & SAT_BIT) != 0 {
            // it overflowed before: its counts up to now are floors
            v.sat = v.e;
        }
        let u = self.unit_of(now);
        if u > v.e {
            advance_wide(&mut v.c, v.e, u);
            (v.e, v.on) = (u, self.onset_of(now, u)); // this touch starts bucket 0
        } else if u == v.e {
            v.on = v.on.min(self.onset_of(now, u));
        } else {
            v.on = 0; // an event from an earlier unit, counted at v.e
        }
        v.c[0] += 1;
        let (idx, ver) = self.hot_alloc(id, &mut v, now);
        if idx == 0 {
            return (0, 0);
        }
        hooks::HOT_TAKEN.run(i);
        ((tg << TAG_SHIFT) | (idx << HOT_IDX_SHIFT), ver)
    }

    /// viewOf returns the register state that word1 holds or points to, for
    /// the key with identity id and lastTouch last. ok is false if w1 points
    /// to an entry that is no longer the key's.
    #[inline]
    pub(crate) fn view_of(&self, id: u64, w1: u64, last: u64) -> (View, bool) {
        if is_hot(w1) {
            if let Some(t) = self.hot.get() {
                return t.read(hot_idx(w1), id);
            }
            return (View::default(), false);
        }
        let v = View {
            e: self.unit_of(last),
            on: (w1 >> ONSET_SHIFT) & ONSET_MASK,
            c: [w1 & 0x1F, (w1 >> 5) & 0x1F, (w1 >> 10) & 0x3F, (w1 >> 16) & 0x7F, (w1 >> 23) & 0xFF, (w1 >> 31) & 0xFF, (w1 >> 39) & 0x1FF],
            sat: SAT_NONE,
            hot: false,
        };
        (v, true)
    }

    /// hotGone: w1 points to a hot entry that is no longer the key id's. An
    /// entry is reclaimed once its newest event is past the horizon at the
    /// reclaiming call's clock, which can be ahead of another caller's by
    /// more: a history out of the table (stash, wait room) whose entry went
    /// that way is gone, though its last touch is within a horizon of a
    /// lagging caller's clock. Restored as is, the touch restoring it went
    /// nowhere, and the slot pointed at another key's entry (claims A25).
    pub(crate) fn hot_gone(&self, id: u64, w1: u64) -> bool {
        if !is_hot(w1) {
            return false;
        }
        let (_, ok) = self.view_of(id, w1, 0);
        !ok
    }

    /// hotDrop gives up the hot entry, if any, of a history that is discarded:
    /// by its slot past the horizon (a touch's reset, the sweep, an insert over
    /// the expired occupant), or by its way in the stash or the wait room. id
    /// is the history's identity, w1 the word1 it had. Left held, the entry
    /// stayed in HotInUse until a reclaim, and a lagging touch's add that came
    /// after landed in it, where nothing pointed, instead of failing and
    /// looking again. For a slot, the caller still counts a move of the key's
    /// stripe, or holds the slot's word1: a first touch of the key waits for
    /// the close. Closed after that, the entry could already be the key's again
    /// (reclaimed, and the key promoted in another slot): the close took the
    /// key's new history with it, all it had counted since its return. For a
    /// way, the caller holds the set's lock: a reclaim, which clears the way
    /// before it gives the entry out, waits.
    #[inline]
    pub(crate) fn hot_drop(&self, id: u64, w1: u64) {
        if is_hot(w1) {
            hooks::HOT_DROPPING.run(());
            self.hot_close(hot_idx(w1), id);
        }
    }

    /// hotHold locks the entry w1 points to, whosever it is, across a swap of
    /// the slot's words that takes w1 away, and returns its version (0: no
    /// entry) and whether it is id's; hotEnd then closes the entry (gone: it
    /// was id's, and the swap was made) or lets it be. The key's touches that
    /// follow the swap can't have the entry again before it is closed, and an
    /// entry that wasn't id's can't become so before the swap (hotAlloc waits).
    pub(crate) fn hot_hold(&self, w1: u64, id: u64) -> (u64, bool) {
        match self.hot.get() {
            Some(t) if is_hot(w1) => {
                let e = &t.e[hot_idx(w1) as usize];
                let ver = e.lock();
                (ver, e.id.load(SeqCst) == id)
            }
            _ => (0, false),
        }
    }

    /// hotEnd ends hotHold's hold of w1's entry, or hotAlloc's.
    pub(crate) fn hot_end(&self, w1: u64, ver: u64, gone: bool) {
        let Some(t) = self.hot.get().filter(|_| ver != 0) else {
            return;
        };
        let idx = hot_idx(w1);
        let e = &t.e[idx as usize];
        if gone {
            e.id.store(0, SeqCst);
        }
        e.unlock(ver);
        if gone {
            t.put_free(idx);
        }
    }

    /// hotForget clears the ways of the stash and the wait room that point to
    /// entry idx, which was id's and has just been reclaimed: before the entry
    /// is given out, and with neither it nor the table's lock held (a spill
    /// closes entries under a set's lock). Left there, a way that a fast
    /// caller's clock had expired was still live to a slow one's: once the
    /// entry was the same key's again, in a slot, dropping the way closed it. A
    /// way being placed in the table (word1 busy) can't be read: placeRoomKey
    /// checks it when it puts word1 back.
    pub(crate) fn hot_forget(&self, id: u64, idx: u64) {
        for p in [self.stash.get(), self.room.get()].into_iter().flatten() {
            let (base, mu) = p.set(id);
            let _g = mu.lock();
            for k in base..base + STASH_WAYS as usize {
                let e = p.get(k);
                if e.id == id && is_hot(e.w1) && hot_idx(e.w1) == idx {
                    self.stash_write(p, k, StashEntry::default());
                }
            }
        }
    }

    /// hotSettle clears the stash ways of a snapshot just read that point to
    /// an entry that isn't theirs, or that the key's slot uses: a version
    /// before hotForget could write them.
    pub(crate) fn hot_settle(&self) {
        let Some(p) = self.stash.get() else {
            return;
        };
        for k in 0..p.e.len() {
            let e = p.get(k);
            if e.id == 0 || !is_hot(e.w1) {
                continue;
            }
            let (fp, tg, pl) = ((e.id >> TAG_BITS) & ((1 << 16) - 1), e.id & ((1 << TAG_BITS) - 1), e.id >> 28);
            let mut j = -1;
            if pl < self.lines {
                j = self.find(pl, fp << 1, tg);
                if j < 0 {
                    j = self.find(self.alt(pl, fp), (fp << 1) | 1, tg);
                }
            } else {
                self.hot_drop(e.id, e.w1); // not a filter's snapshot: no key has the identity
            }
            if self.hot_gone(e.id, e.w1) || (j >= 0 && ld(self.w(j + 1)) == e.w1) {
                self.stash_write(p, k, StashEntry::default());
            }
        }
    }

    /// hotLower lowers the onset of the entry word1 points to for an event at
    /// now, just added, if the event is in the entry's unit before it. Only a
    /// caller whose clock is behind the key's last touch needs it: hotAdd's
    /// one CAS adds to the count alone.
    pub(crate) fn hot_lower(&self, w1: u64, id: u64, now: u64) {
        let Some(t) = self.hot.get() else {
            return;
        };
        let (e, u) = (&t.e[hot_idx(w1) as usize], self.unit_of(now));
        let on = self.onset_of(now, u);
        if e.epoch.load(SeqCst) != u || (e.c0.load(SeqCst) >> HOT_ON_SHIFT) <= on {
            return;
        }
        let ver = e.lock();
        let c = e.c0.load(SeqCst);
        if e.id.load(SeqCst) == id && e.epoch.load(SeqCst) == u && (c >> HOT_ON_SHIFT) > on {
            e.c0.store((c & !HOT_ON_MASK) | (on << HOT_ON_SHIFT), SeqCst);
        }
        e.unlock(ver);
    }

    /// hotAdd counts one event at now into the entry word1 points to. slot,
    /// if not -1, is the slot (a word0 index; its word1 holds w1) the touch
    /// found the key by, under fpd in word0 (word0>>47): the entry may then be
    /// handed back to it as a register (demote).
    #[inline]
    pub(crate) fn hot_add(&self, w1: u64, id: u64, now: u64, slot: isize, fpd: u64) -> bool {
        if slot < 0 {
            crate::hooks::RESTORE_ADD.run(());
        }
        match self.hot.get() {
            Some(t) => t.add(self, hot_idx(w1), id, 1, self.unit_of(now), now, slot, w1, fpd),
            None => false,
        }
    }

    /// Promoted counts keys whose register moved to a hot entry.
    pub(crate) fn promoted(&self) -> u64 {
        self.promoted.load(SeqCst)
    }

    /// HotRefused counts promotions refused because every hot entry was in
    /// use: those keys saturate (Saturated) as they would without hot
    /// entries. Alert on it.
    pub(crate) fn hot_refused(&self) -> u64 {
        self.hot_refused.load(SeqCst)
    }

    /// Demoted counts hot entries handed back to their key's slot once its
    /// rate fell (every bucket at most half the register's width).
    pub(crate) fn demoted(&self) -> u64 {
        self.hot.get().map_or(0, |t| t.demoted.load(SeqCst))
    }

    /// HotInUse is the number of hot entries held now.
    pub(crate) fn hot_in_use(&self) -> i64 {
        self.hot.get().map_or(0, |t| t.in_use.load(SeqCst))
    }
}
