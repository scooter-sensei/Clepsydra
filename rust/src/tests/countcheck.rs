//! countcheck_test.go, lab/sw-2026-11, W10: Count's and the drip log's checks
//! for the soak and the concurrent fuzzer, on keys with one writer. Upper (so
//! Count, never above it) counts no event from further back than its window
//! reaches, the overflow table's part aside: TestFuzzUpper's high, under
//! concurrency. And at rest a key's drip log holds no more events from any
//! quantum on than the key had: a touch that pushes its event twice leaves
//! one more (W9).
//!
//! W10b: the overflow table's part is the one the call itself added
//! (testHookSketchPart, recorded in partCells), not the larger of two reads
//! around the call, which other callers' sweeps of the table made miss it
//! (W10's reading, case 865). (Go's ghostUpper, that reading, has no caller
//! left and isn't ported.)

use std::collections::HashMap;
use std::sync::atomic::AtomicU64;
use std::sync::atomic::Ordering::SeqCst;

use super::check::*;
use crate::drip::*;
use crate::hooks;
use crate::slots::*;
use crate::{Filter, Result};

/// partCells record, for a key a check arms, the overflow table's part of
/// its call's answer as addSketch adds it: the key's 48 high bits beside the
/// part (16 bits, saturating), in the cell its 18 low bits pick. A cell
/// another key armed since reads as taken over, and that answer is set
/// apart. Lock-free and allocation-free, so the record costs the callers
/// little.
static PART_CELLS: [AtomicU64; 1 << 18] = [const { AtomicU64::new(0) }; 1 << 18];

fn part_cell(h: u64) -> &'static AtomicU64 {
    &PART_CELLS[(h & ((1 << 18) - 1)) as usize]
}

/// recordPart is testHookSketchPart while a test records parts.
pub(crate) fn record_part(h: u64, upper: i64) {
    let c = part_cell(h);
    loop {
        let old = c.load(SeqCst);
        if (old >> 16) != (h >> 16) {
            return; // not armed for h
        }
        if c.compare_exchange(old, ((h >> 16) << 16) | upper.clamp(0, 0xffff) as u64, SeqCst, SeqCst).is_ok() {
            return;
        }
    }
}

/// armPart readies h's cell before a checked call (a part of 0, as for a
/// call that adds none); partOf reads it after: the part, and false if
/// another key's call took the cell over meanwhile.
pub(crate) fn arm_part(h: u64) {
    part_cell(h).store((h >> 16) << 16, SeqCst);
}

pub(crate) fn part_of(h: u64) -> (i64, bool) {
    let v = part_cell(h).load(SeqCst);
    ((v & 0xffff) as i64, (v >> 16) == (h >> 16))
}

/// recordParts sets testHookSketchPart while the returned guard lives (Go's
/// t.Cleanup: set before the test starts threads that call the filter).
pub(crate) fn record_parts() -> HookReset<(u64, i64)> {
    set_hook(&hooks::SKETCH_PART, |(h, upper)| record_part(h, upper))
}

/// countReach is how far behind a window an answer from a register can
/// count an event: the bucket the window's edge cuts counts whole (buckets
/// are at most 8 units wide), and a touch at a clock behind the register's
/// unit counts in that unit, up to a unit and lag later than it happened
/// (TestFuzzUpper's reach).
pub(crate) fn count_reach(f: &Filter, lag: u64) -> u64 {
    9 * f.unit + lag + 1
}

/// countHigh is "" unless r, an answer for a key whose sorted event times
/// are l, has Upper, less ghost (the overflow table's part), above the key's
/// events back to the window's reach.
pub(crate) fn count_high(f: &Filter, r: &Result, ghost: i64, l: &[u64], window: u64, now: u64, lag: u64) -> String {
    let lo = now - now.min(window.min(f.horizon) + count_reach(f, lag));
    let a = l.partition_point(|&v| v < lo);
    let n = (l.len() - a) as i64;
    if r.upper - ghost > n {
        return format!("Upper {} (the overflow table's {ghost}) > {n} events back to {lo}", r.upper);
    }
    String::new()
}

/// logHigh is "" unless h's drip log, read at rest, holds more events from
/// some quantum on than the key had: l are its sorted event times, each of
/// which can be logged up to lag later than it happened (a touch behind the
/// last touch pushes at the last touch's quantum). checked is false when the
/// log says nothing, the build has none, or h has no history.
///
/// Returns (msg, checked).
#[cfg_attr(not(feature = "tfdrip"), expect(clippy::bad_bit_mask, reason = "DRIP_V is 0 without the feature tfdrip, and the log's tests fold away"))]
pub(crate) fn log_high(f: &Filter, h: u64, now: u64, lag: u64, l: &[u64]) -> (String, bool) {
    if !DRIP_ON {
        return (String::new(), false);
    }
    let (w0, _, src) = f.read(h, now, -1);
    if src == 0 || w0 == 0 {
        return (String::new(), false);
    }
    let d = drip_of(w0);
    if (d & DRIP_V) == 0 {
        return (String::new(), false);
    }
    let mut field = d & DRIP_MASK;
    let mut q = f.quantum(w0 & TS_MASK);
    let mut k = 1; // the event at the last touch, then one per code
    let over = |q: i64, k: usize| -> String {
        let n = l.iter().rev().take_while(|&&e| f.quantum(e + lag) >= q).count();
        if n < k {
            return format!("log {d:#x}: {k} events logged at quantum {q} or later, the key had {n} (last touch {})", w0 & TS_MASK);
        }
        String::new()
    };
    let m = over(q, k);
    if !m.is_empty() {
        return (m, true);
    }
    let mut avail = DRIP_BITS as usize;
    while avail > 0 {
        let mut ones = 0usize;
        while ones < avail && ((field >> ones) & 1) == 1 {
            ones += 1;
        }
        if ones == avail {
            break; // the code the field's end cuts: no event
        }
        q -= ones as i64;
        k += 1;
        let m = over(q, k);
        if !m.is_empty() {
            return (m, true);
        }
        field >>= ones + 1;
        avail -= ones + 1;
    }
    (String::new(), true)
}

/// sharesIdentity: another key of keys has h's identity (line, fingerprint
/// and tag), so the filter can't tell their events apart.
pub(crate) fn shares_identity(f: &Filter, h: u64, keys: &HashMap<u64, Vec<u64>>) -> bool {
    let id = f.stash_id(h, fingerprint(h), tag(h));
    keys.keys().any(|&k| k != h && f.stash_id(k, fingerprint(k), tag(k)) == id)
}

/// TestPartCells checks partCells alone, with no filter (W10b): a cell reads
/// what its key's record put there, 0 when armed and not recorded, ignores
/// another key's record, saturates, and reads as taken over once another key
/// with the same 18 low bits arms it; and, from threads each recording its
/// own keys in distinct cells, every read is the thread's own value.
#[test]
fn TestPartCells() {
    let t = T::new("TestPartCells");
    let h = 0x123456789abcdef0u64;
    let other = h ^ (1 << 40); // h's cell, another key
    let want = |k: u64, p: i64, ok: bool| {
        let (gp, gok) = part_of(k);
        if gp != p || gok != ok {
            fatalf!(t, "partOf({k:x}) = {gp}, {gok}; want {p}, {ok}");
        }
    };
    arm_part(h);
    want(h, 0, true);
    record_part(other, 5); // not armed for other
    want(h, 0, true);
    record_part(h, 7);
    want(h, 7, true);
    record_part(h, 3); // a later add in the same call replaces it
    want(h, 3, true);
    record_part(h, 1 << 20);
    want(h, 0xffff, true);
    record_part(h, -1);
    want(h, 0, true);
    arm_part(other);
    want(h, 0, false);
    record_part(h, 2); // h's record after the take-over
    want(other, 0, true);
    const WORKERS: u64 = 16;
    const ROUNDS: u64 = 100_000;
    let bad = AtomicU64::new(0);
    std::thread::scope(|s| {
        for g in 0..WORKERS {
            let bad = &bad;
            s.spawn(move || {
                for i in 0..ROUNDS {
                    let k = (g << 48) | ((i % 64) << 20) | (g * 64 + i % 64); // distinct cells across threads
                    arm_part(k);
                    record_part(k, (i & 0xff) as i64);
                    record_part(k ^ (1 << 40), 9); // another key of the cell, never armed
                    let (p, ok) = part_of(k);
                    if p != (i & 0xff) as i64 || !ok {
                        bad.fetch_add(1, SeqCst);
                    }
                }
            });
        }
    });
    let n = bad.load(SeqCst);
    if n > 0 {
        errorf!(t, "{n} reads of {} were not the thread's own record", WORKERS * ROUNDS);
    }
}
