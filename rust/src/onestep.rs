//! onestep.go (lab/tp-2026-12, S4 and S6): a same-tick repeat counted by one
//! 16-byte swap.

use std::sync::atomic::Ordering::SeqCst;

use crate::Result;
use crate::cpu;
use crate::drip::{DRIP_ON, DRIP_V, drip_of};
use crate::filter::Core;
use crate::hooks;
use crate::hot::is_hot;
use crate::register::{REG_MASK, SAT_PER_UNIT};
use crate::slots::*;

impl Core {
    /// oneStep counts a repeat of the key in slot i within the tick of its
    /// last touch, when all of the register's events are in its newest bucket
    /// and the bucket can take one more. One 16-byte swap stores word0 as
    /// next0 moves it (the drip log's push) and word1 + 1, where today's path
    /// swaps word0, then word1 (bump), then reads the count back
    /// (estimate_at). Where next0 leaves word0 as it is (a log whose field has
    /// emptied), the swap writes word0 back as it was, in place of today's one
    /// 8-byte swap of word1 and the same read (S6). Drip builds only. The
    /// answer is today's: the count is the newest bucket's, which a window of
    /// a unit or more holds whole. Not for a hot entry (word1 points to it), a
    /// saturated key, or a drip log that isn't valid (next0 would restart or
    /// regrow it); not without a 16-byte swap. A swap that fails leaves the
    /// touch to today's path. w0 is the slot's word0 as touch's count path
    /// loaded it, its fingerprint checked: touch calls only when its last
    /// touch is this tick, so a touch the one-step can't count pays no call. A
    /// slot that no longer holds w0 fails the swap. (Go's tpcount and W13's
    /// push tally, lab instruments, stay in Go.)
    #[cfg_attr(not(feature = "tfdrip"), expect(clippy::bad_bit_mask, reason = "DRIP_V is 0 without the feature tfdrip, and the call folds away"))]
    pub(crate) fn one_step(&self, i: isize, w0: u64, tg: u64, window: u64, now: u64, want_count: bool) -> (Result, bool) {
        if !DRIP_ON || !cpu::has_cas2() || hooks::NO_ONE_STEP.load(SeqCst) || window.min(self.horizon) < self.unit {
            return (Result::default(), false); // the call's own terms first: no loads
        }
        let w = &self.words[i as usize..i as usize + 2];
        let w1 = ld(&w[1]);
        let c = w1 & REG_MASK;
        if (w1 >> TAG_SHIFT) != tg
            || is_hot(w1)
            || (w0 & TS_MASK) != now
            || (w0 & SAT_BIT) != 0
            || c == 0
            || c >= SAT_PER_UNIT - 1
            || (drip_of(w0) & DRIP_V) == 0
        {
            return (Result::default(), false);
        }
        let n0 = self.next0(w0, now);
        hooks::ONE_STEP.run(());
        if !cpu::cas2(w, w0, w1, n0, w1 + 1) {
            return (Result::default(), false);
        }
        if !want_count {
            return (Result { seen: true, ..Result::default() }, true);
        }
        (Result { count: c as i64 + 1, upper: c as i64 + 1, seen: true, ..Result::default() }, true)
    }
}
