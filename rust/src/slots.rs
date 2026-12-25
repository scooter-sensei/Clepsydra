//! slots.go: slot words, lookups, fingerprint, tag, line arithmetic.

use std::alloc::{Layout, alloc_zeroed, dealloc, handle_alloc_error};
use std::marker::PhantomData;
use std::ops::Deref;
use std::ptr::NonNull;
use std::sync::atomic::{AtomicI64, AtomicU64, Ordering};
use std::sync::{Mutex, MutexGuard, TryLockError};

use crate::cpu::mul_hi;
use crate::filter::Core;
use crate::hooks;
use crate::register::hot;

pub(crate) const SLOTS_PER_LINE: u64 = 4;
pub(crate) const WORDS_PER_LINE: u64 = 2 * SLOTS_PER_LINE;
/// dispBit marks an entry living in its alternate line ("displaced").
/// Lookups match it too, so a key is compared only with entries that share
/// its primary line, wherever they live: half the false matches.
pub(crate) const DISP_BIT: u64 = 1 << 47;
/// satBit marks a slot whose register overflowed (an event spilled to an
/// older bucket or was dropped) within its span; see estimate.
pub(crate) const SAT_BIT: u64 = 1 << 46;
/// tsMask: the last touch's bits, SAT_BIT - 1 without the feature tfdrip
/// (drip.rs), 34 bits with it.
pub(crate) const TS_MASK: u64 = (1 << crate::drip::TS_BITS) - 1;
pub(crate) const TAG_BITS: u32 = 12;
pub(crate) const TAG_SHIFT: u32 = 64 - TAG_BITS;
/// word1's bits 48-51, between the tag and the register: the onset of the
/// register's newest bucket, where in its unit the bucket's first event fell,
/// in sixteenths (0 says nothing). The register itself is always at the unit
/// of word0's last touch: every touch that starts a unit moves both words
/// together (realign), so no unit is stored.
pub(crate) const ONSET_SHIFT: u32 = 48;
pub(crate) const ONSET_MASK: u64 = 0xf;
/// busy is word1 while a slot is being handed over (install), while a touch
/// moves its register and last touch together (realign), and in a
/// relocation's copy until the hand-off (relocate). No key has its tag, so no
/// lookup or touch can match the slot until the new occupant's word1 replaces
/// it.
pub(crate) const TAG_BUSY: u64 = (1 << TAG_BITS) - 1;
pub(crate) const BUSY: u64 = TAG_BUSY << TAG_SHIFT;
/// claimStripeBits sets 256 insert-path lock stripes, picked by the hash's
/// top bits.
pub(crate) const CLAIM_STRIPE_BITS: u32 = 8;

// Go's sync/atomic is sequentially consistent: so is every access here.

/// `atomic.LoadUint64`.
#[inline(always)]
pub(crate) fn ld(a: &AtomicU64) -> u64 {
    a.load(Ordering::SeqCst)
}

/// `atomic.StoreUint64`.
#[inline(always)]
pub(crate) fn st(a: &AtomicU64, v: u64) {
    a.store(v, Ordering::SeqCst);
}

/// `atomic.CompareAndSwapUint64`.
#[inline(always)]
pub(crate) fn cas(a: &AtomicU64, old: u64, new: u64) -> bool {
    a.compare_exchange(old, new, Ordering::SeqCst, Ordering::SeqCst).is_ok()
}

/// `x.Add(1)` of an atomic.Uint64.
#[inline(always)]
pub(crate) fn inc(a: &AtomicU64) {
    a.fetch_add(1, Ordering::SeqCst);
}

/// A Go `defer` at function scope: runs when the function returns. Declared
/// in the order of the reference's defers, so they run in Go's order (last
/// first).
pub(crate) struct Defer<F: FnMut()>(pub(crate) F);

impl<F: FnMut()> Drop for Defer<F> {
    fn drop(&mut self) {
        (self.0)();
    }
}

/// paddedMutex: a `sync.Mutex` on a cache line of its own. A panic while it
/// is held (a tick past MaxTick panics before any lock; a lazily allocated
/// table sized past what an allocation holds can panic under one, README's
/// porting rule 8) leaves no poison behind: Go's mutexes have none.
///
/// Its spare bytes hold the counts of what happens under it: restored on a
/// claim stripe (a first touch that brought its key's history back), the
/// spill counts on a stash or wait-room stripe. Counted there, an eviction
/// writes no line that other cores read for anything else.
#[repr(align(64))]
#[derive(Default)]
pub(crate) struct PaddedMutex {
    mu: Mutex<()>,
    pub(crate) restored: AtomicU64,
    pub(crate) spill: SpillCounts,
}

/// spillCounts: histories that left the table for the overflow table (folded)
/// or for good (lost), counted on a line the spilling path already writes.
#[derive(Default)]
pub(crate) struct SpillCounts {
    pub(crate) folded: AtomicU64,
    pub(crate) lost: AtomicU64,
}

impl PaddedMutex {
    pub(crate) const fn new() -> Self {
        PaddedMutex { mu: Mutex::new(()), restored: AtomicU64::new(0), spill: SpillCounts { folded: AtomicU64::new(0), lost: AtomicU64::new(0) } }
    }

    /// `mu.Lock()`; dropping the guard is `mu.Unlock()`.
    #[inline]
    pub(crate) fn lock(&self) -> MutexGuard<'_, ()> {
        self.mu.lock().unwrap_or_else(std::sync::PoisonError::into_inner)
    }

    /// `mu.TryLock()`.
    #[inline]
    pub(crate) fn try_lock(&self) -> Option<MutexGuard<'_, ()>> {
        match self.mu.try_lock() {
            Ok(g) => Some(g),
            Err(TryLockError::Poisoned(e)) => Some(e.into_inner()),
            Err(TryLockError::WouldBlock) => None,
        }
    }
}

/// A value on cache lines of its own: the reference's `_ [64]byte` padding
/// between fields that calls on other cores write.
#[repr(align(64))]
#[derive(Default)]
pub(crate) struct Pad<T>(pub(crate) T);

impl<T> Deref for Pad<T> {
    type Target = T;
    #[inline(always)]
    fn deref(&self) -> &T {
        &self.0
    }
}

/// moveCount: moves of a stripe's keys begun and done, and evictions of them
/// under way. A relocation counts its move, then checks for an eviction; an
/// eviction counts itself, then checks for a move. With both counts
/// sequentially consistent at least one of two that overlap sees the other
/// and backs off, so no eviction takes the source of an entry being moved,
/// which would fail the move's hand-off: the move's work would be lost, not
/// the key's history (relocate).
///
/// A stripe's move count is a cache line of its own, which also holds the
/// counts of that stripe's keys evicted and relocated, and of their spills
/// when no stash lock is held (a filter without a stash): the lines evict and
/// relocate write anyway.
#[repr(align(64))]
#[derive(Default)]
pub(crate) struct MoveCount {
    pub(crate) begun: AtomicU64,
    pub(crate) done: AtomicU64,
    pub(crate) evicting: AtomicI64,
    pub(crate) evictions: AtomicU64,   // evictions() sums them
    pub(crate) relocations: AtomicU64, // relocations() sums them
    pub(crate) spill: SpillCounts,
}

const _: () = assert!(size_of::<MoveCount>() == 64 && size_of::<PaddedMutex>() == 64);

pub(crate) const HUGE_PAGE: usize = 2 << 20; // bytes: a transparent huge page with 4 KB base pages
pub(crate) const HUGE_MIN: usize = 1 << 20; // bytes: smaller tables stay on base pages

/// advise_huge asks the kernel (Linux) to back the whole huge pages inside
/// [p, p+len) with huge pages (MADV_HUGEPAGE, which the kernel's transparent
/// huge page documentation asks of an application's critical regions), so a
/// lookup's TLB miss walks one level less where THP is "madvise" or "always".
/// Memory the allocator zeroed or reuses is already resident in base pages,
/// which the advice alone would not move: the range is first given back
/// (MADV_DONTNEED; private anonymous pages read back as zeros), so the next
/// writes fault huge pages in. Where an advice fails, nothing changes.
///
/// # Safety
/// [p, p+len) is owned by the caller, all zero, and not yet shared.
pub(crate) unsafe fn advise_huge(p: *mut u8, len: usize) {
    #[cfg(target_os = "linux")]
    {
        const MADV_DONTNEED: i32 = 4;
        const MADV_HUGEPAGE: i32 = 14;
        unsafe extern "C" {
            fn madvise(addr: *mut u8, len: usize, advice: i32) -> i32;
        }
        let from = (p as usize).next_multiple_of(HUGE_PAGE) - p as usize;
        let to = ((p as usize + len) / HUGE_PAGE * HUGE_PAGE).saturating_sub(p as usize);
        if from < to {
            // SAFETY: a page-aligned range inside the caller's allocation,
            // whose bytes are zero and stay so.
            let (at, n) = (unsafe { p.add(from) }, to - from);
            // SAFETY: as above; both advices only read the range's mapping.
            unsafe { madvise(at, n, MADV_DONTNEED) };
            // SAFETY: as above.
            unsafe { madvise(at, n, MADV_HUGEPAGE) };
        }
    }
    #[cfg(not(target_os = "linux"))]
    let _ = (p, len);
}

/// alignedWords: a 64-byte aligned, zeroed array of words. The pages come
/// zeroed from the allocator and fault on first touch, as the reference's.
pub(crate) struct AlignedWords {
    p: NonNull<AtomicU64>,
    n: usize,
}

// SAFETY: the words are owned (no other handle to them exists), and an
// AtomicU64 is Send.
unsafe impl Send for AlignedWords {}
// SAFETY: shared, the words are reached only as &AtomicU64 (Deref), which is
// Sync.
unsafe impl Sync for AlignedWords {}

impl AlignedWords {
    /// The allocation of n words: 64-byte aligned (a line each 8 words). A
    /// table of HUGE_MIN bytes and over (on Linux) starts on a huge page's boundary and
    /// ends on one, so that the whole allocation can be advised (advise_huge).
    fn layout(n: usize) -> Layout {
        assert!(n > 0 && n <= (isize::MAX as usize - HUGE_PAGE) / 8, "a table of {n} words");
        let (size, align) =
            if cfg!(target_os = "linux") && n * 8 >= HUGE_MIN { ((n * 8).next_multiple_of(HUGE_PAGE), HUGE_PAGE) } else { (n * 8, 64) };
        Layout::from_size_align(size, align).expect("a size checked above, at a power-of-two alignment")
    }

    /// n zeroed words, or `None` if the allocator has no memory for them
    /// (the filter's table: `new` returns an error then).
    pub(crate) fn try_new(n: usize) -> Option<Self> {
        // SAFETY: the layout's size is not zero (n > 0).
        let p = unsafe { alloc_zeroed(Self::layout(n)) };
        let p = NonNull::new(p.cast::<AtomicU64>())?;
        // SAFETY: the allocation's own bytes, all zero and not yet shared.
        unsafe { advise_huge(p.as_ptr().cast::<u8>(), Self::layout(n).size()) };
        Some(AlignedWords { p, n })
    }

    /// n zeroed words; without memory for them the process aborts, as on
    /// any failed allocation (the tables allocated on first use).
    pub(crate) fn new(n: usize) -> Self {
        Self::try_new(n).unwrap_or_else(|| handle_alloc_error(Self::layout(n)))
    }

    /// prefault writes a word of every page, so a table allocated while the
    /// filter is in use takes its page faults now rather than one by one in
    /// later calls (a ConstantTime call's timing would show them).
    pub(crate) fn prefault(&self) {
        let mut i = 0;
        while i < self.n {
            st(&self[i], 0);
            i += 4096 / 8;
        }
    }
}

impl Drop for AlignedWords {
    fn drop(&mut self) {
        // SAFETY: allocated by try_new with this layout, and not freed yet.
        unsafe { dealloc(self.p.as_ptr().cast::<u8>(), Self::layout(self.n)) }
    }
}

impl Deref for AlignedWords {
    type Target = [AtomicU64];
    #[inline(always)]
    fn deref(&self) -> &[AtomicU64] {
        // SAFETY: p points to n zero-initialized (or since atomically
        // written) words, alive as long as self; AtomicU64 has u64's layout
        // and all-zero is a valid value.
        unsafe { std::slice::from_raw_parts(self.p.as_ptr(), self.n) }
    }
}

/// Zeroable types: all-zero bytes are their empty value, and they are made
/// of 8-byte-aligned words of atomics.
///
/// # Safety
/// The implementor's size is a multiple of 8, its alignment at most 64, and
/// all-zero bytes are a valid value of it.
pub(crate) unsafe trait Zeroable {}

/// hugeWords' tables of entries (the stash, the hot entries): n zeroed T in
/// AlignedWords, so a big one gets huge pages, its pages faulted as it is made
/// (prefault).
pub(crate) struct Table<T: Zeroable> {
    w: AlignedWords,
    n: usize,
    t: PhantomData<T>,
}

impl<T: Zeroable> Table<T> {
    pub(crate) fn new(n: usize) -> Self {
        let words = n.checked_mul(size_of::<T>() / 8).expect("a table's size in words");
        let w = AlignedWords::new(words.max(1));
        w.prefault();
        Table { w, n, t: PhantomData }
    }
}

impl<T: Zeroable> Deref for Table<T> {
    type Target = [T];
    #[inline(always)]
    fn deref(&self) -> &[T] {
        // SAFETY: the words hold n values of T (new), zeroed or since written
        // only through this slice; Zeroable's alignment and validity.
        unsafe { std::slice::from_raw_parts(self.w.p.as_ptr().cast::<T>(), self.n) }
    }
}

impl Core {
    /// Slot word `i` (a word index; a negative one panics, as an index out
    /// of range does in the reference).
    #[inline(always)]
    pub(crate) fn w(&self, i: isize) -> &AtomicU64 {
        &self.words[i as usize]
    }

    /// moveOf is the move counts of entries whose word1 tag is tg. A hold of
    /// a slot takes word1 busy by a CAS from the value it read, so whoever
    /// the slot holds when the CAS succeeds has that value's tag: counted on
    /// the tag's stripe, the hold tells that key's lookups to look again,
    /// even when it is not the occupant whose word0 the holder read (a key
    /// installed between the holder's reads of word0 and word1, or one whose
    /// word1 is bit-identical to the old occupant's: the same tag, epoch bits
    /// and counts).
    #[inline(always)]
    pub(crate) fn move_of(&self, tg: u64) -> &MoveCount {
        &self.moves[(tg & ((1 << CLAIM_STRIPE_BITS) - 1)) as usize]
    }

    /// slotWords loads slot i's words if it still holds fpd/tg: the
    /// fingerprint and displaced bit (word0>>47) and the tag that the lookup
    /// matched there. The displaced bit is part of the key's identity, as in
    /// find: a key with the same fingerprint and tag whose primary line is
    /// this key's alternate lives in this key's primary line displaced, and a
    /// relocation can move it into the slot this key was found in between the
    /// lookup and the load. word0 is read again after word1: a realign
    /// between the two loads would pair the old last touch with the new
    /// register, whose epoch is read against it. And it must still be the
    /// key's: a hand-over between the two loads to a key of the same tag (an
    /// install puts word1 busy, word0, then word1) leaves word1 the
    /// newcomer's register, of the key's tag, and word0 the newcomer's, often
    /// in the same unit. Before, the second load compared only the unit, and
    /// the key read the newcomer's register (a count under few tags read far
    /// below the truth).
    ///
    /// It is a wrapper small enough to inline into touch's hit path: the
    /// loads are slot_words_plain's (slot_words_snap's under tfregrow).
    #[inline]
    pub(crate) fn slot_words(&self, i: isize, fpd: u64, tg: u64) -> (u64, u64, bool) {
        if crate::drip::REGROW_ON {
            return self.slot_words_snap(i, fpd, tg); // a snapshot of both words (W15)
        }
        self.slot_words_plain(i, fpd, tg)
    }

    /// slotWordsPlain is slot_words' loads without the feature tfregrow (no
    /// slot, i < 0: no match).
    #[inline]
    pub(crate) fn slot_words_plain(&self, i: isize, fpd: u64, tg: u64) -> (u64, u64, bool) {
        if i < 0 {
            return (0, 0, false);
        }
        let w = &self.words[i as usize..i as usize + 2]; // one bounds check for the three loads
        let w0 = ld(&w[0]);
        hooks::SLOT_READ.run(i);
        let w1 = ld(&w[1]);
        if (w0 >> 47) != fpd || (w1 >> TAG_SHIFT) != tg {
            return (w0, w1, false);
        }
        let a = ld(&w[0]);
        // another key of the same tag, or a realign, between the loads
        if a != w0 && ((a >> 47) != fpd || self.unit_of(a & TS_MASK) != self.unit_of(w0 & TS_MASK)) {
            return (w0, w1, false);
        }
        (w0, w1, true)
    }

    /// slotWordsSnap is slot_words under the feature tfregrow (W15), for a
    /// slot (none, i < 0: no match): a snapshot of its two words. A count at
    /// a later unit than its event's goes in with the drip log cut to the
    /// bare marker, by one 16-byte CAS of both words or under a hold of word1
    /// that stores word1 after the cut. slot_words_plain, whose re-read of
    /// word0 may differ within its unit, would return the first word0 with
    /// the word1 loaded after such a cut: the log that still holds the event
    /// beside the register that counts it at another unit, a pair that never
    /// held. Here a re-read that differs within the unit is tried again, the
    /// three loads in place, up to 4 attempts. A re-read equal to the first
    /// load returns the two words, which held together when word1 was loaded.
    /// A fingerprint, displaced bit or tag that no longer match (a busy word1
    /// among them), or a re-read in another unit, return false, as
    /// slot_words_plain does, and the caller looks again; a hand-over of the
    /// slot within the unit meets the first on the attempt after it, once,
    /// since the key has left the slot. Once the attempts are spent, the last
    /// attempt's first word0 is returned with its word1, the pair
    /// slot_words_plain returns for the same loads: a false return there
    /// would refuse a key that still holds the slot, and its readers (read,
    /// lookup_stable) would spin on a key whose word0 keeps changing. So the
    /// old log is paired with the cut's count only if word0 changes within
    /// its unit on all four attempts and the cut lands in the last.
    pub(crate) fn slot_words_snap(&self, i: isize, fpd: u64, tg: u64) -> (u64, u64, bool) {
        if i < 0 {
            return (0, 0, false);
        }
        let w = &self.words[i as usize..i as usize + 2]; // one bounds check for every load
        let mut tr = 0;
        loop {
            let w0 = ld(&w[0]);
            crate::hooks::SLOT_READ.run(i);
            let w1 = ld(&w[1]);
            if (w0 >> 47) != fpd || (w1 >> TAG_SHIFT) != tg {
                return (w0, w1, false);
            }
            let a = ld(&w[0]);
            if a == w0 {
                return (w0, w1, true);
            }
            if (a >> 47) != fpd || self.unit_of(a & TS_MASK) != self.unit_of(w0 & TS_MASK) {
                return (w0, w1, false); // another key, or a realign, between the loads, as in slot_words_plain
            }
            if tr == 3 {
                return (w0, w1, true); // the attempts are spent: slot_words_plain's pair, the first word0 with its word1
            }
            tr += 1;
        }
    }

    /// clearSat clears the saturated bit of the slot at word index i if it
    /// still holds fpd (fingerprint and displaced bit: word0>>47, as bump
    /// checks), and returns the bit as left. The caller read the bit set: a
    /// slot handed to another key since answers true, for the key's words
    /// went with the bit (a move or an eviction copies both), and a later
    /// touch of the key clears it there. Before, it answered false, and the
    /// touch read Saturated false over a spilled register. It clears only
    /// while no bucket is hot, in one step with the word1 that says so
    /// (swap2). By a CAS of word0 alone, the clear could come after two later
    /// touches, one that filled the newest bucket and one that spilled: that
    /// one found the bit still set and left it, and the clear took it. The
    /// count that sets the bit writes it in the same step as its register
    /// (bump, realign). The bit is never set here: set after the count, on
    /// whatever the slot held by then, it was lost when a move or an eviction
    /// took the key's words between the two, and a window that missed the
    /// spill then read below the truth.
    pub(crate) fn clear_sat(&self, i: isize, fpd: u64) -> bool {
        loop {
            let w0 = ld(self.w(i));
            if (w0 >> 47) != fpd {
                return true; // the key moved on with the bit
            }
            if w0 & SAT_BIT == 0 {
                return false;
            }
            let w1 = ld(self.w(i + 1));
            if (w1 >> TAG_SHIFT) == TAG_BUSY || hot(w1) {
                return true; // a busy word1 (realign) may come back with a hot bucket
            }
            hooks::CLEARING.run(i);
            if self.swap2(i, w0, w1, w0 ^ SAT_BIT, w1, w1 >> TAG_SHIFT) {
                return false;
            }
        }
    }

    /// locate returns the word index of h's slot, or -1: an undisplaced
    /// entry in the primary line or a displaced one in the alternate line.
    #[cfg(test)]
    pub(crate) fn locate(&self, h: u64, fp: u64, tg: u64) -> isize {
        self.locate_at(h, fp, tg).0
    }

    /// locateAt is locate, with the fingerprint and displaced bit it matched
    /// (fpd, word0>>47): what a later load of the slot must still hold.
    #[inline]
    pub(crate) fn locate_at(&self, h: u64, fp: u64, tg: u64) -> (isize, u64) {
        let p = self.primary(h);
        let i = self.find(p, fp << 1, tg);
        if i >= 0 {
            return (i, fp << 1);
        }
        (self.find(self.alt(p, fp), (fp << 1) | 1, tg), (fp << 1) | 1)
    }

    /// locateBoth is locateAt reading both lines every time (ConstantTime).
    pub(crate) fn locate_both(&self, h: u64, fp: u64, tg: u64) -> (isize, u64) {
        let p = self.primary(h);
        let i = self.find(p, fp << 1, tg);
        let j = self.find(self.alt(p, fp), (fp << 1) | 1, tg);
        if i >= 0 {
            return (i, fp << 1);
        }
        (j, (fp << 1) | 1)
    }

    /// find returns the word index of the slot in line whose fingerprint and
    /// displaced bit equal fpd and whose tag is tg, or -1. The tag lives in
    /// word1 of the same cache line, so identity is effectively 28 bits at no
    /// extra memory traffic.
    #[inline]
    pub(crate) fn find(&self, line: u64, fpd: u64, tg: u64) -> isize {
        let base = (line * WORDS_PER_LINE) as usize;
        let w = &self.words[base..base + WORDS_PER_LINE as usize];
        let mut s = 0;
        while s < WORDS_PER_LINE as usize {
            if (ld(&w[s]) >> 47) == fpd && (ld(&w[s + 1]) >> TAG_SHIFT) == tg {
                return (base + s) as isize;
            }
            s += 2;
        }
        -1
    }

    /// primary is h's home line. It uses hash bits 0..35, disjoint from the
    /// fingerprint (48..63) and tag (36..47), so keys sharing a line share no
    /// identity bits. Multiply-shift lets the table be any size.
    #[inline(always)]
    pub(crate) fn primary(&self, h: u64) -> u64 {
        mul_hi(h << 28, self.lines) // bits 0..35 moved to the top
    }

    /// alt is the other candidate line for fp stored in line. It depends
    /// only on (line, fp), as in cuckoo filters, so a stored entry can be
    /// relocated without knowing its key: alt(l) = (x - l) mod lines is its
    /// own inverse. For one or two lines per fp, alt(l) == l; those keys get
    /// one line.
    #[inline(always)]
    pub(crate) fn alt(&self, line: u64, fp: u64) -> u64 {
        let x = mul_hi(mix64(fp.wrapping_mul(0x9e3779b97f4a7c15)), self.lines);
        if x >= line {
            return x - line;
        }
        x + self.lines - line
    }

    /// stashID packs a key's identity: primary line (< 2^36) | fp | tag.
    #[inline(always)]
    pub(crate) fn stash_id(&self, h: u64, fp: u64, tg: u64) -> u64 {
        (self.primary(h) << 28) | (fp << TAG_BITS) | tg
    }

    /// slotID is stashID for the entry in a slot of line, without its key.
    #[inline(always)]
    pub(crate) fn slot_id(&self, mut line: u64, w0: u64, w1: u64) -> u64 {
        let fp = w0 >> 48;
        if (w0 & DISP_BIT) != 0 {
            line = self.alt(line, fp);
        }
        (line << 28) | (fp << TAG_BITS) | (w1 >> TAG_SHIFT)
    }
}

#[inline(always)]
pub(crate) fn fingerprint(h: u64) -> u64 {
    let fp = h >> 48;
    if fp != 0 {
        return fp;
    }
    1
}

/// tag is 12 more fingerprint bits, kept in word1: with the 16-bit fp the
/// slot identity is 28 bits. tagBusy is reserved; keys that would have it
/// share the tag below.
#[inline(always)]
pub(crate) fn tag(h: u64) -> u64 {
    let t = (h >> 36) & ((1 << TAG_BITS) - 1);
    t ^ ((t + 1) >> TAG_BITS)
}

/// age is now-ts, or 0 if ts is ahead (a caller with a slightly stale clock).
#[inline(always)]
pub(crate) fn age(now: u64, ts: u64) -> u64 {
    if now < ts {
        return 0;
    }
    now - ts
}

#[inline(always)]
pub(crate) fn mix64(mut x: u64) -> u64 {
    x ^= x >> 30;
    x = x.wrapping_mul(0xbf58476d1ce4e5b9);
    x ^= x >> 27;
    x = x.wrapping_mul(0x94d049bb133111eb);
    x ^ (x >> 31)
}
