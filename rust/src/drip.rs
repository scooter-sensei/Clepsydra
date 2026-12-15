//! drip.go, drip_on.go, drip_off.go, regrow_on.go, regrow_off.go,
//! regrow_needs_drip.go: the drip log (lab/sw-2026-11, arm W4; a lab arm
//! behind the feature tfdrip, Go's build tag). word0 keeps, beside the key's
//! exact last touch, a shift register of DRIP_BITS bits that each event shifts
//! its gap to the touch before into, as a unary code in quanta of unit/16 (the
//! onset's grid): g quanta are g ones and a zero, the newest code in the low
//! bits; bits pushed past the field's end fall off. Reading from the low end
//! gives the quanta of the key's recent events newest first, and the code the
//! field's end cuts bounds the next gap from below, so the events the log no
//! longer holds lie before a known quantum. Count reads it with the register
//! and the onset: logged events are taken out of their buckets, counted by
//! their quanta, and each bucket's other events are spread below the bound
//! (claims-to-be in SW-RESULTS.md, W1-W3). Upper never reads it.
//!
//! A log is valid only while its valid bit, above the field, is set (W4c);
//! Count reads the register and the onset alone for a log that is not. A
//! fresh key's log is valid and all ones: no older event within DRIP_BITS
//! quanta. A log that is not valid and whose field is 0 says nothing (a merge,
//! a snapshot of a filter without the log, or an event an earlier unit behind
//! the last touch, which the register counts at the last touch's unit and not
//! its own, W4b); it stays so until a gap of DRIP_BITS quanta or more, after
//! which the log is valid and all ones again. An event behind the last touch
//! in its unit (a caller whose clock lags) is pushed as a gap of 0.
//!
//! With the feature tfregrow (W15) a log that is not valid and whose field is
//! not 0 is a log regrowing: its highest set bit is a marker, and the bits
//! below it are the codes pushed since the log restarted. An event an earlier
//! unit behind the last touch restarts the field at the bare marker, the field
//! 1, whatever the log held; a later event shifts the marker up by the code's
//! length, and once the marker has left the field's bits every bit is a code
//! pushed since the restart, and the log is valid. A log that says nothing
//! takes no push.
//!
//! The lab's own instruments stay in Go (W13's push tally, W16's switches):
//! each path here is the one Go takes with them off.

use crate::filter::Core;

#[cfg(all(feature = "tfregrow", not(feature = "tfdrip")))]
compile_error!("the feature tfregrow regrows the drip log, so it needs the feature tfdrip (go/regrow_needs_drip.go)");

/// DRIP_ON: the feature tfdrip (drip_on.go), which keeps word0's last touch
/// in 34 bits (MAX_TICK 2^34-1: 4.8 hours at 1 µs, 199 days at 1 ms) and the
/// drip log (11 bits) and its valid bit (W4c) in its other 12. Without it
/// (drip_off.go) there is no drip log: word0's last touch keeps its 46 bits.
pub(crate) const DRIP_ON: bool = cfg!(feature = "tfdrip");
pub(crate) const TS_BITS: u32 = if DRIP_ON { 34 } else { 46 };
pub(crate) const DRIP_SHIFT: u32 = TS_BITS;
pub(crate) const DRIP_BITS: u32 = if DRIP_ON { 11 } else { 0 };
pub(crate) const DRIP_MASK: u64 = (1 << DRIP_BITS) - 1;
/// the log's valid bit, above its field (W4c)
pub(crate) const DRIP_V: u64 = if DRIP_ON { 1 << DRIP_BITS } else { 0 };
pub(crate) const DRIP_WORD: u64 = (DRIP_MASK | DRIP_V) << DRIP_SHIFT;
/// REGROW_ON: the feature tfregrow (regrow_on.go, arm W15), the drip log
/// regrowing after it has been lost. Without it (regrow_off.go) the default
/// build and the build with tfdrip alone are as they were before arm W15.
pub(crate) const REGROW_ON: bool = cfg!(feature = "tfregrow");

/// dripOf is word0's drip log (0 without the feature).
pub(crate) fn drip_of(w0: u64) -> u64 {
    (w0 >> DRIP_SHIFT) & (DRIP_MASK | DRIP_V)
}

/// dripRegrow is a regrowing field x after a push: valid once its marker has
/// left the field's bits.
pub(crate) fn drip_regrow(x: u64) -> u64 {
    if x > DRIP_MASK { DRIP_V | (x & DRIP_MASK) } else { x }
}

/// dripCut is word0 w0 with its log cut to the bare marker (the field 1, not
/// valid) where the log holds more than the marker; a bare marker and a log
/// that says nothing are as they were. Without the feature tfdrip drip_of is
/// 0 and w0 is returned.
pub(crate) fn drip_cut(w0: u64) -> u64 {
    if drip_of(w0) > 1 {
        return (w0 & !DRIP_WORD) | (1 << DRIP_SHIFT);
    }
    w0
}

/// dripFresh is a new key's word0 low bits at now: its last touch, and a
/// drip log that holds no older event.
pub(crate) fn drip_fresh(now: u64) -> u64 {
    DRIP_WORD | now
}

impl Core {
    /// quantum is the drip log's quantum index of tick t: floor(16 t / unit).
    pub(crate) fn quantum(&self, t: u64) -> i64 {
        self.unit_of(t << 4)
    }

    /// next0 is word0 w0 after an event at now: the last touch moves to now
    /// if now is later, and the drip log takes the event's gap.
    pub(crate) fn next0(&self, w0: u64, now: u64) -> u64 {
        let last = w0 & crate::slots::TS_MASK;
        if !DRIP_ON {
            if now > last {
                return (w0 & !crate::slots::TS_MASK) | now;
            }
            return w0;
        }
        let mut d = drip_of(w0);
        if now > last {
            let g = (self.quantum(now) - self.quantum(last)) as u64;
            if g >= u64::from(DRIP_BITS) {
                d = DRIP_V | DRIP_MASK; // valid again: no event within the field's reach (W4c)
            } else if (d & DRIP_V) != 0 {
                d = DRIP_V | (((d << (g + 1)) | ((1 << g) - 1)) & DRIP_MASK);
            } else if REGROW_ON && d != 0 {
                d = drip_regrow((d << (g + 1)) | ((1 << g) - 1)); // a log regrowing takes the gap below its marker
            }
        } else if self.unit_of(now) < self.unit_of(last) {
            d = 0; // the register counts it at the last touch's unit, not its own (W4b): says nothing
            if REGROW_ON {
                d = 1; // the field restarts below a marker (W15)
            }
        } else if (d & DRIP_V) != 0 {
            // at or behind the last touch in its unit: a gap of 0
            d = DRIP_V | ((d << 1) & DRIP_MASK);
        } else if REGROW_ON && d != 0 {
            d = drip_regrow(d << 1);
        }
        (w0 & !(crate::slots::TS_MASK | DRIP_WORD)) | (d << DRIP_SHIFT) | now.max(last)
    }
}
