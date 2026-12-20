//! linebits.go (lab/tp-2026-12, S5): the full-line bits.
//!
//! A relocation at depth 0 moves an entry to its alternate line if that line
//! has a slot free or expired. Under a flood it most often has none, and the
//! scan of the line's slots finds that out at the cost of a cache miss. A
//! line's bit says that no slot of the line frees before the end of a quarter
//! of a horizon (line_quarter): the scan that found the line full sets it,
//! and a search in that quarter skips the line, spending its budget as the
//! scan would. Every change that can make a slot free sooner clears the bit,
//! judged by the quarter its word holds and not by the clock of the caller
//! that makes the change: an install (of an entry that frees before that
//! quarter ends), an abandoned copy, the expiry sweep. Touches only move a
//! slot's last touch on.
//!
//! A word holds 32 lines' bits (bits 0-31) and the quarter they hold for,
//! mod 2^32 (bits 32-63). The words are made by the first eviction (until
//! then a search skips nothing); a restored snapshot drops them. ConstantTime
//! filters neither make nor read them: their search stays today's.
//!
//! Go's pointer to the words, nil until the first eviction and again after a
//! restore, is here `line_live` beside the words (`line_bits`): a restore
//! zeroes them and clears `line_live`, and the next first eviction makes them
//! live again, where Go's collector frees them and the eviction allocates
//! anew. (Go's tpcount counters, a lab instrument, stay in Go.)

use std::sync::atomic::AtomicU64;
use std::sync::atomic::Ordering::SeqCst;

use crate::filter::Core;
use crate::hooks;
use crate::slots::*;

impl Core {
    /// The line bits while they are live (Go's lineBits.Load() != nil).
    #[inline]
    fn line_words(&self) -> Option<&[AtomicU64]> {
        if !self.line_live.load(SeqCst) {
            return None;
        }
        self.line_bits.get().map(|b| &b[..])
    }

    /// lineBitsFor is the line bits, made if there are none yet (evict: the
    /// first eviction).
    pub(crate) fn line_bits_for(&self) -> &[AtomicU64] {
        let b = self.line_bits.get_or_init(|| (0..self.lines.div_ceil(32)).map(|_| AtomicU64::new(0)).collect());
        if !self.line_live.load(SeqCst) {
            self.line_live.store(true, SeqCst);
        }
        b
    }

    /// lineDrop drops the line bits, which describe a table a restore
    /// replaces (Go's ReadFrom stores a nil pointer): not live, and zeroed for
    /// the next first eviction.
    pub(crate) fn line_drop(&self) {
        self.line_live.store(false, SeqCst);
        if let Some(b) = self.line_bits.get() {
            for w in b {
                st(w, 0);
            }
        }
    }

    /// lineQuarter is the quarter of a horizon that tick now is in.
    #[inline]
    pub(crate) fn line_quarter(&self, now: u64) -> u64 {
        now / (self.horizon / 4 + 1)
    }

    /// lineEnd is the first tick after quarter q.
    #[inline]
    pub(crate) fn line_end(&self, q: u64) -> u64 {
        (q + 1) * (self.horizon / 4 + 1)
    }

    /// quarterNear is the quarter, of those whose stamp (mod 2^32) is q32,
    /// nearest to tick t's.
    pub(crate) fn quarter_near(&self, q32: u64, t: u64) -> u64 {
        let qt = self.line_quarter(t);
        let mut q = (qt & !((1 << 32) - 1)) | q32;
        if q > qt + (1 << 31) && q >= 1 << 32 {
            q -= 1 << 32;
        } else if q + (1 << 31) < qt {
            q += 1 << 32;
        }
        q
    }

    /// lineIsFull reports whether line's bit holds for quarter q.
    #[inline]
    pub(crate) fn line_is_full(&self, line: u64, q: u64) -> bool {
        let Some(b) = self.line_words() else {
            return false;
        };
        let w = ld(&b[(line / 32) as usize]);
        (w >> 32) == (q & ((1 << 32) - 1)) && ((w >> (line % 32)) & 1) != 0
    }

    /// lineHolds reports whether every slot of line holds an entry that
    /// frees after quarter q ends.
    pub(crate) fn line_holds(&self, line: u64, q: u64) -> bool {
        let (base, end) = ((line * WORDS_PER_LINE) as isize, self.line_end(q));
        let mut s = 0;
        while s < WORDS_PER_LINE as isize {
            let w0 = ld(self.w(base + s));
            if w0 == 0 || (w0 & TS_MASK) + self.horizon < end {
                return false;
            }
            s += 2;
        }
        true
    }

    /// lineSetFull sets line's bit for quarter q, restamping its word if the
    /// word holds an older quarter or no bits; a word holding bits for a newer
    /// quarter is left. A slot that freed, or took an entry freeing sooner,
    /// between the caller's scan and the store found no bit to clear, so the
    /// line is read again after it and the bit taken back if the line doesn't
    /// bear it out.
    pub(crate) fn line_set_full(&self, line: u64, q: u64) {
        let Some(b) = self.line_words() else {
            return;
        };
        let x = &b[(line / 32) as usize];
        let (q32, bit) = (q & ((1 << 32) - 1), 1u64 << (line % 32));
        loop {
            let w = ld(x);
            let mut n = w | bit;
            if (w >> 32) != q32 {
                if (w & ((1 << 32) - 1)) != 0 && ((q32 as u32).wrapping_sub((w >> 32) as u32) as i32) < 0 {
                    return;
                }
                n = (q32 << 32) | bit;
            }
            if n == w || cas(x, w, n) {
                break;
            }
        }
        if !self.line_holds(line, q) {
            loop {
                let w = ld(x);
                if (w >> 32) != q32 || (w & bit) == 0 || cas(x, w, w & !bit) {
                    break;
                }
            }
        }
    }

    /// linePut: slot i (word index) took an entry last touched at last, or
    /// (gone) was emptied. If the slot then frees before the end of the
    /// quarter its line's word holds, the line's bit goes.
    pub(crate) fn line_put(&self, i: isize, last: u64, gone: bool) {
        let Some(b) = self.line_words() else {
            return;
        };
        let line = (i as u64) / WORDS_PER_LINE;
        let (x, bit) = (&b[(line / 32) as usize], 1u64 << (line % 32));
        loop {
            let w = ld(x);
            if (w & bit) == 0 || !gone && last + self.horizon >= self.line_end(self.quarter_near(w >> 32, last)) {
                return;
            }
            if cas(x, w, w & !bit) {
                return;
            }
        }
    }

    /// lineSkipped counts a search's skip of line a at quarter q (the hook;
    /// Go's tpcount tallies stay in Go).
    pub(crate) fn line_skipped(&self, _a: u64, _q: u64) {
        hooks::LINE_SKIP.run(());
    }

    /// warmAltsUnlessFull is warm_alts for the alternate lines whose bit
    /// doesn't hold at quarter q: the depth-0 search skips those.
    pub(crate) fn warm_alts_unless_full(&self, lines: [u64; 2], q: u64) {
        let mut sink = 0u64;
        for line in lines {
            let base = (line * WORDS_PER_LINE) as isize;
            let mut s = 0;
            while s < WORDS_PER_LINE as isize {
                let w0 = ld(self.w(base + s));
                if w0 != 0 {
                    let a = self.alt(line, w0 >> 48);
                    if !self.line_is_full(a, q) {
                        sink = sink.wrapping_add(ld(&self.words[(a * WORDS_PER_LINE) as usize]));
                    }
                }
                s += 2;
            }
        }
        std::hint::black_box(sink);
    }
}
