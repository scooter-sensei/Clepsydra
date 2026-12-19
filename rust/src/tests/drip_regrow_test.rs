//! drip_regrow_test.go (build tag tfdrip: the feature here). The tests of the
//! drip log's regrowing field (arm W15): next0 on hand-made words, which reads
//! no filter, and the sights, which drive a filter through fixed
//! interleavings with the library's own hooks. Their expected values come in
//! pairs, the log's before the mend (W4e's) and the mend's, and REGROW_ON
//! picks one. They are built from the layout's constants and plain
//! arithmetic.

use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicI32, AtomicI64, AtomicU64};
use std::sync::{Arc, Mutex};

use super::check::*;
use super::helpers::*;
use crate::Filter;
use crate::Result;
use crate::drip::*;
use crate::hooks;
use crate::hot::is_hot;
use crate::register::{BUCKET_BITS0, SAT_PER_UNIT};
use crate::slots::*;
use crate::stash::{SRC_STASH, SRC_TABLE};

/// the unit, in ticks, of new_minute_filter(1000)
const RG_UNIT: u64 = 2_500;
/// the last touch of the words below: unit 10, quantum 160
pub(crate) const RG_LAST: u64 = 25_100;
/// RG_HIGH is the fingerprint, displaced and saturated bits above the field.
/// Its clear bits are what make the "rest of word0 unchanged" checks
/// sensitive to a stray bit above the field: marker-10-gap-10's overflow bit
/// would land on a clear one, while marker-passes-bit-11's lands on a set one.
pub(crate) const RG_HIGH: u64 = 0x2A5A5u64 << (DRIP_SHIFT + DRIP_BITS + 1);

/// w15Case logs a check's line and fails the test when it did not hold.
#[track_caller]
pub(crate) fn w15_case(t: &T, test: &str, name: &str, ok: bool, detail: &str) {
    logf!(t, "W15 case {test}/{name}: ok={ok} {detail}");
    if !ok {
        errorf!(t, "W15 case {test}/{name}: {detail}");
    }
}

/// rgQuantum and rgUnitOf are the drip log's quantum (unit/16) and the unit
/// of tick t.
pub(crate) fn rg_quantum(t: u64) -> i64 {
    (16 * t / RG_UNIT) as i64
}
pub(crate) fn rg_unit_of(t: u64) -> i64 {
    (t / RG_UNIT) as i64
}

/// rgTick is the first tick after last that lies g quanta after it.
#[track_caller]
pub(crate) fn rg_tick(t: &T, last: u64, g: i64) -> u64 {
    for now in last + 1..last + 2 * RG_UNIT {
        if rg_quantum(now) - rg_quantum(last) == g {
            return now;
        }
    }
    fatalf!(t, "no tick after {last} lies {g} quanta after it");
}

/// rgPushed is a field d after a push of a gap of g quanta: the gap's unary
/// code in its low bits, before the field's mask or the regrowing field's
/// move to valid.
pub(crate) fn rg_pushed(d: u64, g: u64) -> u64 {
    (d << (g + 1)) | ((1 << g) - 1)
}

/// rgGrow is a regrowing field x after a push: valid once its marker has
/// left the field's bits.
pub(crate) fn rg_grow(x: u64) -> u64 {
    if x > DRIP_MASK { DRIP_V | (x & DRIP_MASK) } else { x }
}

pub(crate) fn rg_word(d: u64, last: u64) -> u64 {
    RG_HIGH | (d << DRIP_SHIFT) | last
}

/// TestDripRegrowNext checks next0 on hand-made words, which read no filter:
/// the log after an event's tick, before the mend (W4e's) and after it, for a
/// valid log, a bare marker after each gap, a regrowing field whose marker
/// stays, reaches bit 11 or passes it, and a log that says nothing (which an
/// earlier unit behind restarts below the marker). The last touch and the
/// rest of word0 (fingerprint, displaced and saturated bits) must come
/// through as it was, and REGROW_ON picks which of the two logs each case
/// wants.
#[test]
fn TestDripRegrowNext() {
    let t = T::new("TestDripRegrowNext");
    let name = "TestDripRegrowNext";
    let f = new_minute_filter(1000);
    if f.unit != RG_UNIT || f.quantum(RG_LAST) != rg_quantum(RG_LAST) || f.unit_of(RG_LAST) != rg_unit_of(RG_LAST) {
        fatalf!(
            t,
            "unit {}, quantum of {RG_LAST} {}, unit of it {}: the ticks below assume {RG_UNIT}, {} and {}",
            f.unit,
            f.quantum(RG_LAST),
            f.unit_of(RG_LAST),
            rg_quantum(RG_LAST),
            rg_unit_of(RG_LAST)
        );
    }
    let valid = DRIP_V | 0x2b5; // a valid log
    let regrowing: u64 = 0x2b; // a marker at bit 5, codes below it
    let nothing: u64 = 0; // a log that says nothing
    let same = |d: u64| [d, d];
    let earlier = RG_LAST - RG_UNIT - 100; // in an earlier unit than the last touch's
    let behind = RG_LAST - 50; // behind the last touch, in its unit
    if rg_unit_of(earlier) >= rg_unit_of(RG_LAST) || rg_unit_of(behind) != rg_unit_of(RG_LAST) {
        fatalf!(t, "ticks {earlier} and {behind} are not in an earlier unit and in the last touch's");
    }
    let tick = |g: i64| rg_tick(&t, RG_LAST, g);
    // Each case: the log before, the event's tick, the log after before the
    // mend (W4e's) and after it.
    let cases: Vec<(&str, u64, u64, [u64; 2])> = vec![
        // a valid log
        ("valid-in-order", valid, tick(3), same(DRIP_V | (rg_pushed(valid & DRIP_MASK, 3) & DRIP_MASK))),
        ("valid-gap-11", valid, tick(11), same(DRIP_V | DRIP_MASK)),
        ("valid-behind-in-unit", valid, behind, same(DRIP_V | (((valid & DRIP_MASK) << 1) & DRIP_MASK))),
        ("valid-earlier-unit-behind", valid, earlier, [0, 1]),
        // the bare marker after a gap g
        ("bare-marker-gap-0", 1, tick(0), [1, rg_grow(2)]),
        ("bare-marker-gap-1", 1, tick(1), [1, rg_grow(5)]),
        ("bare-marker-gap-5", 1, tick(5), [1, rg_grow((1 << 6) | 31)]),
        ("bare-marker-gap-10", 1, tick(10), [1, DRIP_V | ((1 << 10) - 1)]),
        // a regrowing field whose marker stays, reaches bit 11 exactly, passes it
        ("marker-stays-in-field", (1 << 4) | 5, tick(2), [(1 << 4) | 5, (1 << 7) | (5 << 3) | 3]),
        ("marker-reaches-bit-11", (1 << 10) | 0x155, tick(0), [(1 << 10) | 0x155, DRIP_V | 0x2aa]),
        ("marker-passes-bit-11", (1 << 9) | 0xa5, tick(2), [(1 << 9) | 0xa5, DRIP_V | ((((1 << 9) | 0xa5) << 3) & DRIP_MASK) | 3]),
        // a marker at bit 10 pushed by a gap of 10: no bit above the field
        ("marker-10-gap-10", 1 << 10, tick(10), [1 << 10, DRIP_V | ((((1u64 << 10) << 11) | ((1 << 10) - 1)) & DRIP_MASK)]),
        // a regrowing field
        ("regrowing-gap-11", regrowing, tick(11), same(DRIP_V | DRIP_MASK)),
        ("regrowing-earlier-unit-behind", regrowing, earlier, [0, 1]),
        ("regrowing-behind-in-unit", regrowing, behind, [regrowing, rg_grow(regrowing << 1)]),
        // a log that says nothing
        ("nothing-in-order", nothing, tick(3), same(0)),
        ("nothing-gap-11", nothing, tick(11), same(DRIP_V | DRIP_MASK)),
        ("nothing-behind-in-unit", nothing, behind, same(0)),
        ("nothing-earlier-unit-behind", nothing, earlier, [0, 1]),
    ];
    for (cname, d, now, out) in cases {
        let w = rg_word(d, RG_LAST);
        let got = f.next0(w, now);
        let want = if REGROW_ON { out[1] } else { out[0] };
        let want_last = now.max(RG_LAST);
        let rest = (got & !(TS_MASK | DRIP_WORD)) == (w & !(TS_MASK | DRIP_WORD));
        let ok = drip_of(got) == want && (got & TS_MASK) == want_last && rest;
        w15_case(
            &t,
            name,
            cname,
            ok,
            &format!(
                "regrow={REGROW_ON} log {d:#x} -> {:#x} want {want:#x}, last touch {} want {want_last}, rest unchanged={rest}",
                drip_of(got),
                got & TS_MASK
            ),
        );
    }

    // A log that says nothing, an earlier unit behind, restarts below the
    // marker; three in-order pushes then regrow it.
    let mut w = rg_word(nothing, RG_LAST);
    w = f.next0(w, earlier);
    let mut log: u64 = if REGROW_ON { 1 } else { 0 };
    w15_case(
        &t,
        name,
        "nothing-restart",
        drip_of(w) == log && (w & TS_MASK) == RG_LAST,
        &format!("regrow={REGROW_ON} log {:#x} want {log:#x}, last touch {} want {RG_LAST}", drip_of(w), w & TS_MASK),
    );
    for (i, g) in [2u64, 0, 4].into_iter().enumerate() {
        let last = w & TS_MASK;
        let now = rg_tick(&t, last, g as i64);
        w = f.next0(w, now);
        if REGROW_ON {
            log = rg_grow(rg_pushed(log, g));
        }
        w15_case(
            &t,
            name,
            &format!("nothing-restart-then-push-{}", i + 1),
            drip_of(w) == log && (w & TS_MASK) == now,
            &format!("regrow={REGROW_ON} gap {g} log {:#x} want {log:#x}, last touch {} want {now}", drip_of(w), w & TS_MASK),
        );
    }
}

/// The sights' ticks, in new_minute_filter's units of 2,500 ticks and quanta
/// of 156.25. The races: K's last touch L0; D (Recall's T) 3 quanta later in
/// L0's unit; A 4 quanta after D, in the next unit, so that D's event stays
/// in the field (the zero of A's code); and a tick an earlier unit behind L0.
/// unit 34, quantum 554
pub(crate) const RG_L0: u64 = 86_600;
/// unit 34, quantum 557
pub(crate) const RG_D: u64 = 87_100;
/// unit 35, quantum 561
pub(crate) const RG_A: u64 = 87_700;
/// unit 33, quantum 537
const RG_LATE: u64 = 84_000;
/// the races' key's line
pub(crate) const RG_LINE: u64 = 7;

// The logs the races' pushes leave, worked by hand (rg_layout holds them to
// rg_pushed and rg_grow).
/// A fresh log (valid, all ones) after D's gap of 3: three ones, the zero of
/// L0's event, the fresh log's ones above.
const RG_LOG_D: u64 = DRIP_V | 0x7f7;
/// Then A's gap of 4: four ones, D's zero at bit 4, D's three ones, L0's zero
/// at bit 8, two ones of the cut code.
pub(crate) const RG_LOG_A: u64 = DRIP_V | 0x6ef;
/// The bare marker after D's gap of 3 (0x17, the marker at bit 4) and A's of
/// 4: the marker at bit 9 = q(A) - q(L0) + 2, D's zero at bit 4.
const RG_GROW_A: u64 = 0x2ef;

/// rgLayout checks f's unit and the races' ticks against the constants above
/// (A within 10 quanta of D, so that D's zero stays in the field; within 8
/// of L0, so that a log restarted at L0 is still regrowing after A's push),
/// and the logs against the hand arithmetic.
pub(crate) fn rg_layout(f: &Filter) -> (bool, String) {
    let ticks: [(u64, i64, i64); 4] = [(RG_L0, 554, 34), (RG_D, 557, 34), (RG_A, 561, 35), (RG_LATE, 537, 33)];
    let mut ok = f.unit == RG_UNIT;
    for (t, q, u) in ticks {
        ok = ok && f.quantum(t) == q && f.unit_of(t) == u && rg_quantum(t) == q;
    }
    ok = ok && f.quantum(RG_A) - f.quantum(RG_D) <= 10 && f.quantum(RG_A) - f.quantum(RG_L0) <= 8;
    ok = ok
        && RG_LOG_D == (DRIP_V | (rg_pushed(DRIP_MASK, 3) & DRIP_MASK))
        && RG_LOG_A == (DRIP_V | (rg_pushed(RG_LOG_D & DRIP_MASK, 4) & DRIP_MASK))
        && RG_GROW_A == rg_grow(rg_pushed(rg_grow(rg_pushed(1, 3)), 4));
    (
        ok,
        format!(
            "unit {}, quanta {} {} {} {}, units {} {} {} {}",
            f.unit,
            f.quantum(RG_L0),
            f.quantum(RG_D),
            f.quantum(RG_A),
            f.quantum(RG_LATE),
            f.unit_of(RG_L0),
            f.unit_of(RG_D),
            f.unit_of(RG_A),
            f.unit_of(RG_LATE)
        ),
    )
}

/// rgWords loads slot i's two words.
pub(crate) fn rg_words(f: &Filter, i: isize) -> (u64, u64) {
    (ld(f.w(i)), ld(f.w(i + 1)))
}

/// The answers a race compares: Count, Upper and the flags at A's tick and
/// later, at windows from 100 ms to the horizon.
const RG_ATS: [u64; 3] = [RG_A, RG_A + 1_000, RG_A + 10 * RG_UNIT];
const RG_WINDOWS: [u64; 7] = [100, 250, 1_000, 2_500, 5_000, 15_000, 60_000];

fn rg_answers(f: &Filter, h: u64) -> Vec<Result> {
    let mut out = Vec::new();
    for at in RG_ATS {
        for w in RG_WINDOWS {
            out.push(f.count_at(h, w, at));
        }
    }
    out
}

/// rgAnswersCase logs a race's answers check. Without gap every answer must
/// equal the sequential order's. With gap (tfdrip, where W4e's library
/// leaves the raced log valid and holding D's event, beside the sequential
/// order's dead log) it checks the worked answer at A's tick and 100 ms. The
/// raced log places D's event at quantum 557, before the window, and spreads
/// D's count, in unit 35's bucket 0, below the log's bound (quantum 553's
/// start), so at the bucket's start, before the window too: A's event alone,
/// Count 1. The dead log leaves the register: bucket 0 (A and D, no onset),
/// cut at 87,600: 1 + (87,700-87,600)/(87,700-87,500) = 1.5, Count 2.
#[track_caller]
fn rg_answers_case(t: &T, test: &str, raced: &[Result], seq: &[Result], gap: bool) {
    let (mut diff, mut first) = (0, None);
    for x in 0..raced.len() {
        if x >= seq.len() || raced[x] != seq[x] {
            diff += 1;
            if first.is_none() {
                first = Some(x);
            }
        }
    }
    let mut place = String::new();
    if let Some(x) = first.filter(|&x| x < seq.len()) {
        place = format!(
            "; first at {}, {} ms: raced {}, sequential {}",
            RG_ATS[x / RG_WINDOWS.len()],
            RG_WINDOWS[x % RG_WINDOWS.len()],
            gov_result(&raced[x]),
            gov_result(&seq[x])
        );
    }
    if gap {
        w15_case(
            t,
            test,
            "answers",
            raced[0].count == 1 && seq[0].count == 2,
            &format!(
                "the gap at {}, {} ms: raced Count {} want 1, sequential {} want 2; {diff} of {} answers differ{place}",
                RG_ATS[0],
                RG_WINDOWS[0],
                raced[0].count,
                seq[0].count,
                raced.len()
            ),
        );
        return;
    }
    w15_case(t, test, "answers", diff == 0 && raced.len() == seq.len(), &format!("{diff} of {} answers differ{place}", raced.len()));
}

/// TestDripRegrowSight: a log dies and, under tfregrow, regrows. K is
/// touched at 86,000 (unit 34, quantum 550), then an earlier unit behind
/// (84,000): the log dies, the field 1 under tfregrow (the bare marker), 0
/// under tfdrip (says nothing). Six touches follow at gaps of one quantum in
/// the same unit (quanta 551 to 556). Under tfregrow each pushes a code of
/// one below the marker, which reaches bit 10 at the fifth and leaves the
/// field at the sixth, where the log is valid with the field 0x555, the field
/// of R, a key given the same deliveries in order; under tfdrip the log stays
/// dead. The last touch, 86,880, is 5 ticks into its quantum, so that K's
/// Count over 250 ms there tells the regrown log from the register alone.
/// The window (86,630 to 86,880) holds logged events only: the event at the
/// last touch, quantum 555 whole and 88.75 of quantum 554's 156.25 ticks;
/// the buckets' other events lie before quantum 551, the log's bound: 2.568,
/// Count 3, for R and for K regrown, which must be equal. Upper differs by
/// one (the late event sits in K's bucket 0, in R's bucket 1) and is not
/// compared. K's dead log (tfdrip) leaves the register: its 8 events in
/// bucket 0 (no onset: the late count cleared it) spread from the unit's
/// start, 1 + 7 x 250/1,880 = 1.93, Count 2 against R's 3: the dead log's
/// loss, which the mend takes back.
#[test]
fn TestDripRegrowSight() {
    let t = T::new("TestDripRegrowSight");
    let name = "TestDripRegrowSight";
    let ticks: [u64; 6] = [86_100, 86_300, 86_500, 86_600, 86_800, 86_880]; // quanta 551 to 556
    const T_L: u64 = 86_000;
    let f = new_minute_filter(1000);
    let k = key_at(&f, RG_LINE, two_line_fps(&f, RG_LINE, 0x6600, 1)[0], 0x321);
    let r = key_at(&f, 9, two_line_fps(&f, 9, 0x6700, 1)[0], 0x322);
    let mut ok = f.unit == RG_UNIT && f.quantum(T_L) == 550 && f.unit_of(T_L) == 34 && f.quantum(RG_LATE) == 537 && f.unit_of(RG_LATE) == 33;
    for (n, &tk) in ticks.iter().enumerate() {
        ok = ok && f.quantum(tk) == 551 + n as i64 && f.unit_of(tk) == 34;
    }
    f.touch_at(k, 0, T_L);
    f.touch_at(k, 0, RG_LATE); // an earlier unit behind the last touch: the log dies
    let ks = slots_of(&f, k);
    ok = ok && ks.len() == 1;
    w15_case(&t, name, "layout", ok, &format!("unit {}, quanta {} and {}, K in {}", f.unit, f.quantum(T_L), f.quantum(RG_LATE), gov(&ks)));
    if !ok {
        fatalf!(t, "layout");
    }
    let i = ks[0];
    let (mut w0, _) = rg_words(&f, i);
    let mut log: u64 = if REGROW_ON { 1 } else { 0 };
    w15_case(
        &t,
        name,
        "dead",
        drip_of(w0) == log && (w0 & TS_MASK) == T_L,
        &format!("regrow={REGROW_ON} log {:#x} want {log:#x}, last touch {} want {T_L}", drip_of(w0), w0 & TS_MASK),
    );
    for (n, &tk) in ticks.iter().enumerate() {
        f.touch_at(k, 0, tk);
        if REGROW_ON {
            log = rg_grow(rg_pushed(log, 1)); // a code of one below the marker
        }
        (w0, _) = rg_words(&f, i);
        w15_case(
            &t,
            name,
            &format!("push-{}", n + 1),
            drip_of(w0) == log && (w0 & TS_MASK) == tk,
            &format!(
                "regrow={REGROW_ON} log {:#x} want {log:#x} (valid {}), last touch {} want {tk}",
                drip_of(w0),
                (log & DRIP_V) != 0,
                w0 & TS_MASK
            ),
        );
    }

    // R: the same deliveries in order. Its touch at 86,000 is 13 quanta
    // after its first, so its log is all ones there again, and the six codes
    // of one leave 0x555.
    f.touch_at(r, 0, RG_LATE);
    f.touch_at(r, 0, T_L);
    for &tk in &ticks {
        f.touch_at(r, 0, tk);
    }
    let last = ticks[ticks.len() - 1];
    let rs = slots_of(&f, r);
    let mut r0 = 0u64;
    if rs.len() == 1 {
        (r0, _) = rg_words(&f, rs[0]);
    }
    let mut same = drip_of(w0) == drip_of(r0);
    if !REGROW_ON {
        same = drip_of(w0) == 0; // still dead
    }
    w15_case(
        &t,
        name,
        "in-order",
        same && drip_of(r0) == (DRIP_V | 0x555) && (r0 & TS_MASK) == last && (w0 & TS_MASK) == last,
        &format!(
            "regrow={REGROW_ON} K's log {:#x}, R's {:#x} want {:#x} (R in {}), last touches {} and {} want {last}",
            drip_of(w0),
            drip_of(r0),
            DRIP_V | 0x555,
            gov(&rs),
            w0 & TS_MASK,
            r0 & TS_MASK
        ),
    );
    let (kc, rc) = (f.count_at(k, 250, last), f.count_at(r, 250, last));
    let (mut want_k, want_r) = (3, 3); // worked above: K regrown and R read the same logged events
    if !REGROW_ON {
        want_k = 2; // K's dead log leaves the register alone
    }
    w15_case(
        &t,
        name,
        "count",
        kc.count == want_k && rc.count == want_r,
        &format!(
            "regrow={REGROW_ON} at {last} over 250 ms: K's Count {} want {want_k}, R's {} want {want_r} (K {}, R {})",
            kc.count,
            rc.count,
            gov_result(&kc),
            gov_result(&rc)
        ),
    );
}

/// TestDripRegrowRace: the race W4b's dripForget mends, with the cut now
/// made with the count. K, a register key, is touched by D in its last
/// touch's unit; in D's count (testHookBumping, on its first call) a touch A
/// in the next unit realigns K, so that D's event stays in the field (the
/// zero of A's code) and D's count, failing on A's word1, is retried with ref
/// at A's tick and lands at A's unit. The raced slot's words and answers must
/// equal the sequential order's (A, then D an earlier unit behind), as
/// TestSlotUnitRaces requires, and the log must be the bare marker under
/// tfregrow (the cut came with the count), nothing under tfdrip (W4e's kill,
/// dripForget's in the race, next0's in the sequential order). Run on
/// new_minute_filter's plain paths (under ConstantTime D would hold its
/// stripe and A's touch inside the hook would wait for it), under
/// realign_modes (A's realign, and the cut, by CAS2 and by the hold).
/// Variants:
///   - valid: K's log valid (both builds);
///   - regrowing: K's log restarted at L0 by a touch an earlier unit behind,
///     q(A) - q(L0) = 7 <= 8, so that after A's push the marker sits at bit 9
///     and the log is still regrowing (tfregrow; tfdrip has none);
///   - promote: inside the hook A and 30 more touches at A's tick fill bucket
///     0 (31 events), so that D's retried count overflows and promotes K
///     (promote's cut, both builds). The 30 gap-0 pushes shift D's event out
///     of the field, but the log stays valid (dripV|0), and must still be cut.
///
/// Without bump's cut the valid and regrowing logs keep D's event beside its
/// count at unit 35; without promote's the promoted log stays dripV|0.
#[test]
fn TestDripRegrowRace() {
    let t = T::new("TestDripRegrowRace");
    for v in ["valid", "regrowing", "promote"] {
        if v == "regrowing" && !REGROW_ON {
            logf!(t, "--- SKIP: TestDripRegrowRace/{v}: tfdrip alone has no regrowing log");
            continue;
        }
        realign_modes(|mode| drip_regrow_race(&t, &format!("TestDripRegrowRace/{v}/{mode}"), v));
    }
}

/// rgRaceKey: a filter and K, a register key touched at L0 and, with late, an
/// earlier unit behind it (which restarts K's log); and K's slots.
pub(crate) fn rg_race_key(late: bool) -> (Filter, u64, Vec<isize>) {
    let f = new_minute_filter(1000);
    let k = key_at(&f, RG_LINE, two_line_fps(&f, RG_LINE, 0x6600, 1)[0], 0x321);
    f.touch_at(k, 0, RG_L0);
    if late {
        f.touch_at(k, 0, RG_LATE);
    }
    let s = slots_of(&f, k);
    (f, k, s)
}

/// The race's record of what happened inside its hook.
#[derive(Default)]
struct RgRace {
    calls: AtomicI32,
    retry_last: AtomicU64,
    a_calls: AtomicI32,
    a_w0: AtomicU64,
    f_calls: AtomicI32,
    f_w0: AtomicU64,
    f_w1: AtomicU64,
    f_promoted: AtomicU64,
}

fn drip_regrow_race(t: &T, test: &str, variant: &str) {
    let (late, fill) = (variant == "regrowing", variant == "promote");
    // The sequential order, on a filter of its own, before any hook is armed
    // (the hooks are the crate's): A, A's 30 more touches (promote), D.
    let (rf, k, rs) = rg_race_key(late);
    rf.touch_at(k, 0, RG_A);
    if fill {
        for _ in 0..30 {
            rf.touch_at(k, 0, RG_A);
        }
    }
    rf.touch_at(k, 0, RG_D);
    let (mut sw0, mut sw1) = (0, 0);
    if rs.len() == 1 {
        (sw0, sw1) = rg_words(&rf, rs[0]);
    }
    let seq = rg_answers(&rf, k);

    let (f, _, sl) = rg_race_key(late);
    let f = Arc::new(f);
    let (lok, ld_) = rg_layout(&f);
    let ok = lok && sl.len() == 1 && rs.len() == 1 && sl[0] == rs[0];
    w15_case(t, test, "layout", ok, &format!("{ld_}; K in {}, sequential {}", gov(&sl), gov(&rs)));
    if !ok {
        fatalf!(t, "{test}: layout");
    }
    let i = sl[0];
    if late {
        let (w, _) = rg_words(&f, i);
        w15_case(
            t,
            test,
            "restart",
            drip_of(w) == 1 && (w & TS_MASK) == RG_L0,
            &format!("after the touch an earlier unit behind: log {:#x} want the bare marker 1, last touch {} want {RG_L0}", drip_of(w), w & TS_MASK),
        );
    }

    let st = Arc::new(RgRace::default());
    let guard = {
        let (f, st) = (f.clone(), st.clone());
        set_hook(&hooks::BUMPING, move |j| {
            if j != i {
                return;
            }
            if st.calls.fetch_add(1, SeqCst) + 1 != 1 {
                // D's retried count, or (promote) the 30 touches' counts
                st.retry_last.store(ld(f.w(i)) & TS_MASK, SeqCst);
                return;
            }
            f.touch_at(k, 0, RG_A); // A: realigns K into unit 35 (no count of its own through bump)
            st.a_calls.store(st.calls.load(SeqCst), SeqCst);
            st.a_w0.store(ld(f.w(i)), SeqCst);
            if fill {
                for _ in 0..30 {
                    f.touch_at(k, 0, RG_A);
                }
                let (a, b) = rg_words(&f, i);
                st.f_w0.store(a, SeqCst);
                st.f_w1.store(b, SeqCst);
                st.f_calls.store(st.calls.load(SeqCst), SeqCst);
                st.f_promoted.store(f.promoted(), SeqCst);
            }
        })
    };
    f.touch_at(k, 0, RG_D); // D
    drop(guard);

    let want_a = if late { RG_GROW_A } else { RG_LOG_A };
    let (a_calls, a_w0) = (st.a_calls.load(SeqCst), st.a_w0.load(SeqCst));
    w15_case(
        t,
        test,
        "inhook",
        a_calls == 1 && (a_w0 & TS_MASK) == RG_A && drip_of(a_w0) == want_a,
        &format!(
            "after A's touch: hook calls {a_calls} want 1, last touch {} want {RG_A}, log {:#x} want {want_a:#x} (D's zero at bit 4; the field's top bit {})",
            a_w0 & TS_MASK,
            drip_of(a_w0),
            63 - i64::from((drip_of(a_w0) & DRIP_MASK).leading_zeros())
        ),
    );
    let (w0, w1) = rg_words(&f, i);
    let calls = st.calls.load(SeqCst);
    if fill {
        let (f_w0, f_w1, f_calls, f_promoted) = (st.f_w0.load(SeqCst), st.f_w1.load(SeqCst), st.f_calls.load(SeqCst), st.f_promoted.load(SeqCst));
        let b0 = f_w1 & ((1 << BUCKET_BITS0) - 1);
        w15_case(
            t,
            test,
            "filled",
            f_calls == 31
                && (f_w1 >> TAG_SHIFT) == tag(k)
                && !is_hot(f_w1)
                && b0 == SAT_PER_UNIT
                && (f_w0 & TS_MASK) == RG_A
                && drip_of(f_w0) == DRIP_V
                && f_promoted == 0,
            &format!(
                "after A and 30 more: hook calls {f_calls} want 31, word1 {f_w1:#x} (bucket 0 {b0} want {SAT_PER_UNIT}, hot {}), log {:#x} want {DRIP_V:#x} (valid, field 0), last touch {}, promoted {f_promoted} want 0",
                is_hot(f_w1),
                drip_of(f_w0),
                f_w0 & TS_MASK
            ),
        );
        w15_case(
            t,
            test,
            "promoted",
            calls == 31 && f.promoted() == 1 && is_hot(w1) && (w1 >> TAG_SHIFT) == tag(k),
            &format!(
                "after D: hook calls {calls} want 31 (the retried count promotes before the hook), promoted {} want 1, word1 {w1:#x} hot {}",
                f.promoted(),
                is_hot(w1)
            ),
        );
    } else {
        let rl = st.retry_last.load(SeqCst);
        w15_case(t, test, "retried", calls == 2 && rl == RG_A, &format!("hook calls {calls} want 2, last touch at the retry {rl} want A's {RG_A}"));
    }
    let fs = slots_of(&f, k);
    w15_case(
        t,
        test,
        "words",
        fs.len() == 1 && fs[0] == i && w0 == sw0 && w1 == sw1,
        &format!("K in {}, raced {w0:#x} {w1:#x}, sequential {sw0:#x} {sw1:#x}", gov(&fs)),
    );
    // W4e: dripForget makes the raced log say nothing, as next0 does the
    // sequential one; under tfregrow the bare marker: the cut came with D's count
    let want_log: u64 = if REGROW_ON { 1 } else { 0 };
    w15_case(
        t,
        test,
        "log",
        drip_of(w0) == want_log && (w0 & TS_MASK) == RG_A,
        &format!("regrow={REGROW_ON} log {:#x} want {want_log:#x}, last touch {} want {RG_A}", drip_of(w0), w0 & TS_MASK),
    );
    rg_answers_case(t, test, &rg_answers(&f, k), &seq, false);
}

/// TestDripRegrowMoved: the first gap's sight. The valid race above, and in
/// testHookBumped (after D's count, word1 stored, before the touch returns)
/// an insert of N, which moves K's slot to K's other line with the tree's
/// own code (claimAt's relocate). The layout is TestCountThenMoveCountsOnce's:
/// N's two lines full and K's other line empty, K first in N's first line,
/// so that relocate picks it (testHookPicked); the filler keys live at A's
/// tick. N, the slot's new occupant, is of another tag, so that bump's check
/// after a CAS of word1 (strayed) does not count D again. The key's words at
/// its new slot and its answers must equal the sequential order's (A, D an
/// earlier unit behind, the same insert). Under tfdrip it asserts the gap as
/// W4e's library has it: dripForget finds N's word0 and returns, and the
/// copy keeps D's event, valid, beside the sequential order's dead log.
/// Under tfregrow the count and the cut go in by one atomic step, so the
/// copy carries both; without bump's cut it carries the count with D's
/// event.
#[test]
fn TestDripRegrowMoved() {
    let t = T::new("TestDripRegrowMoved");
    realign_modes(|mode| drip_regrow_moved(&t, &format!("TestDripRegrowMoved/{mode}")));
}

/// rgMovedLayout: TestCountThenMoveCountsOnce's layout at the races' ticks.
/// K first in line rgLine (p); 7 filler keys, two events each at L0, fill N's
/// lines p and b; K's other line a stays empty; N is not yet in.
///
/// Returns (f, k, n, a, ok, detail).
fn rg_moved_layout() -> (Filter, u64, u64, u64, bool, String) {
    let f = new_minute_filter(1000);
    const P: u64 = RG_LINE;
    let fk = two_line_fps(&f, P, 0x7100, 1)[0];
    let a = f.alt(P, fk);
    let mut fn_ = 0u64;
    for c in two_line_fps(&f, P, 0x7200, 64) {
        if f.alt(P, c) != a {
            fn_ = c;
            break;
        }
    }
    let b = f.alt(P, fn_);
    let k = key_at(&f, P, fk, 0x5a5);
    f.touch_at(k, 0, RG_L0);
    for (j, l) in [P, P, P, b, b, b, b].into_iter().enumerate() {
        let h = key_at(&f, l, 0x7300 + j as u64, 0x100 + j as u64);
        f.touch_at(h, 0, RG_L0);
        f.touch_at(h, 0, RG_L0);
    }
    let n = key_at(&f, P, fn_, 0x5a6);
    let (ks, ns) = (slots_of(&f, k), slots_of(&f, n));
    let mut empty = 0;
    for s in (0..WORDS_PER_LINE).step_by(2) {
        if ld(f.w((a * WORDS_PER_LINE + s) as isize)) == 0 {
            empty += 1;
        }
    }
    let ok = fn_ != 0
        && b != a
        && b != P
        && ks.len() == 1
        && ks[0] == (P * WORDS_PER_LINE) as isize
        && ns.is_empty()
        && f.occupancy(RG_L0) == 8
        && empty == SLOTS_PER_LINE;
    let detail =
        format!("lines p {P} a {a} b {b}, K in {}, N in {}, occupancy {}, line a's empty slots {empty}", gov(&ks), gov(&ns), f.occupancy(RG_L0));
    (f, k, n, a, ok, detail)
}

fn drip_regrow_moved(t: &T, test: &str) {
    // The sequential order, before any hook is armed.
    let (rf, k, n, a, rok, _) = rg_moved_layout();
    rf.touch_at(k, 0, RG_A);
    rf.touch_at(k, 0, RG_D);
    rf.touch_at(n, 0, RG_A); // N's insert moves K to line a
    let rk = slots_of(&rf, k);
    let mut sj = -1isize;
    let (mut sw0, mut sw1) = (0, 0);
    if rk.len() == 1 {
        sj = rk[0];
        (sw0, sw1) = rg_words(&rf, sj);
    }
    let seq = rg_answers(&rf, k);

    let (f, _, _, _, fok, fd) = rg_moved_layout();
    let f = Arc::new(f);
    let (lok, ld_) = rg_layout(&f);
    let ok = lok && rok && fok && sj >= 0 && (sj as u64 / WORDS_PER_LINE) == a;
    w15_case(t, test, "layout", ok, &format!("{ld_}; {fd}; sequential K moved to {}", gov(&rk)));
    if !ok {
        fatalf!(t, "{test}: layout");
    }
    let i = (RG_LINE * WORDS_PER_LINE) as isize;
    let (bumping, bumped, picks) = (Arc::new(AtomicI32::new(0)), Arc::new(AtomicI32::new(0)), Arc::new(AtomicI32::new(0)));
    let retry_last = Arc::new(AtomicU64::new(0));
    let first_pick = Arc::new(AtomicI64::new(-1));
    let a_state = Arc::new(Mutex::new((0i32, 0u64))); // (aCalls, aW0)
    let moved = Arc::new(Mutex::new((Vec::<isize>::new(), Vec::<isize>::new()))); // (sn, sk)
    let g1 = {
        let (picks, first_pick) = (picks.clone(), first_pick.clone());
        set_hook(&hooks::PICKED, move |j| {
            if picks.fetch_add(1, SeqCst) + 1 == 1 {
                first_pick.store(j as i64, SeqCst);
            }
        })
    };
    let g2 = {
        let (f, bumping, retry_last, a_state) = (f.clone(), bumping.clone(), retry_last.clone(), a_state.clone());
        set_hook(&hooks::BUMPING, move |j| {
            if j != i {
                return;
            }
            if bumping.fetch_add(1, SeqCst) + 1 != 1 {
                // D's retried count
                retry_last.store(ld(f.w(i)) & TS_MASK, SeqCst);
                return;
            }
            f.touch_at(k, 0, RG_A); // A: realigns K into unit 35
            *a_state.lock().unwrap() = (bumping.load(SeqCst), ld(f.w(i)));
        })
    };
    let g3 = {
        let (f, bumped, moved) = (f.clone(), bumped.clone(), moved.clone());
        set_hook(&hooks::BUMPED, move |j| {
            if j != i || bumped.fetch_add(1, SeqCst) + 1 != 1 {
                return;
            }
            f.touch_at(n, 0, RG_A); // N's insert: relocate moves K to line a, and N takes slot i
            *moved.lock().unwrap() = (slots_of(&f, n), slots_of(&f, k));
        })
    };
    f.touch_at(k, 0, RG_D); // D
    drop((g1, g2, g3));

    let (a_calls, a_w0) = *a_state.lock().unwrap();
    w15_case(
        t,
        test,
        "inhook",
        a_calls == 1 && (a_w0 & TS_MASK) == RG_A && drip_of(a_w0) == RG_LOG_A,
        &format!(
            "after A's touch: hook calls {a_calls} want 1, last touch {} want {RG_A}, log {:#x} want {RG_LOG_A:#x} (D's zero at bit 4)",
            a_w0 & TS_MASK,
            drip_of(a_w0)
        ),
    );
    let (b, rl) = (bumping.load(SeqCst), retry_last.load(SeqCst));
    w15_case(t, test, "retried", b == 2 && rl == RG_A, &format!("hook calls {b} want 2, last touch at the retry {rl} want A's {RG_A}"));
    let (p, fp) = (picks.load(SeqCst), first_pick.load(SeqCst));
    w15_case(t, test, "picked", p == 1 && fp == i as i64, &format!("relocate picked {p} times want 1, first slot {fp} want K's {i}"));
    let (sn, sk) = moved.lock().unwrap().clone();
    let bd = bumped.load(SeqCst);
    w15_case(
        t,
        test,
        "moved",
        bd == 1 && sn.len() == 1 && sn[0] == i && sk.len() == 1 && (sk[0] as u64 / WORDS_PER_LINE) == a,
        &format!("after D's count: hook acted {bd} times want 1, N in {} want [{i}], K in {} want a slot of line {a}", gov(&sn), gov(&sk)),
    );
    let ks = slots_of(&f, k);
    let mut kj = -1isize;
    let (mut w0, mut w1) = (0, 0);
    if ks.len() == 1 {
        kj = ks[0];
        (w0, w1) = rg_words(&f, kj);
    }
    let mut logs = drip_of(w0) == drip_of(sw0);
    if !REGROW_ON {
        logs = drip_of(w0) == RG_LOG_A && drip_of(sw0) == 0; // the gap: the copy keeps D's event, valid, beside a dead log
    }
    w15_case(
        t,
        test,
        "words",
        kj >= 0 && kj == sj && (w0 & !DRIP_WORD) == (sw0 & !DRIP_WORD) && w1 == sw1 && logs,
        &format!(
            "regrow={REGROW_ON} K at {kj}, sequential at {sj}; raced {w0:#x} {w1:#x} (log {:#x}), sequential {sw0:#x} {sw1:#x} (log {:#x})",
            drip_of(w0),
            drip_of(sw0)
        ),
    );
    // W4e: the copy keeps D's event; under tfregrow the copy carries the cut with the count
    let want_log = if REGROW_ON { 1 } else { RG_LOG_A };
    w15_case(
        t,
        test,
        "log",
        kj >= 0 && drip_of(w0) == want_log && (w0 & TS_MASK) == RG_A,
        &format!("regrow={REGROW_ON} the copy's log {:#x} want {want_log:#x}, last touch {} want {RG_A}", drip_of(w0), w0 & TS_MASK),
    );
    rg_answers_case(t, test, &rg_answers(&f, k), &seq, !REGROW_ON);
}

/// TestDripRegrowRecall: the second gap's sight. K, a register key, and a
/// touch T in its last touch's unit; in T's count (testHookBumping, on its
/// first call) a touch A, 4 quanta after T, moves K into the next unit, and
/// an insert of N, of another tag, evicts K to the stash with the tree's own
/// eviction (TestCountAcrossSameTagHandOver's layout: two lines, 8 slots).
/// T's count then fails, T looks again, and miss recalls K through its W4d
/// branch (pushed, T's tick behind the recalled last touch), counts T at A's
/// unit and installs K, evicting the lightest key, N with one event. The
/// other keys carry 4 events, so that in the sequential order (A, T an
/// earlier unit behind, N's insert) the eviction takes K (3 events), not a
/// tie broken by age. K's state as f.read gives it (the table in the race,
/// the stash in the sequential order) must be equal field by field (last
/// touch, the log's 12 bits, word1, the saturated bit; the raw words could
/// differ in the displaced bit and the slot), and its answers equal. Under
/// tfdrip it asserts the gap: the installed log keeps T's event at its own
/// quantum. Under tfregrow the W4d branch's cut and next0's restart leave the
/// same field, so the path's preconditions are checked too: T's push in
/// word0 inside the hook, K evicted by N's insert, testHookVictim's two
/// calls, N evicted by T's install and Restored rising by one. Without
/// miss's cut the installed log keeps T's event. Plain mode.
#[test]
fn TestDripRegrowRecall() {
    let t = T::new("TestDripRegrowRecall");
    let test = "TestDripRegrowRecall";
    // The sequential order, before any hook is armed.
    let (rf, k, n, rok, _) = rg_recall_layout();
    rf.touch_at(k, 0, RG_A);
    rf.touch_at(k, 0, RG_D); // T, an earlier unit behind A
    rf.touch_at(n, 0, RG_A); // N's insert evicts K (3 events)
    let (sw0, sw1, ssrc) = rf.read(k, RG_A, -1);
    let seq = rg_answers(&rf, k);

    let (f, _, _, fok, fd) = rg_recall_layout();
    let f = Arc::new(f);
    let (lok, ld_) = rg_layout(&f);
    let ks = slots_of(&f, k);
    let ok = lok && rok && fok && ks.len() == 1;
    w15_case(&t, test, "layout", ok, &format!("{ld_}; {fd}"));
    if !ok {
        fatalf!(t, "layout");
    }
    let i = ks[0];
    let (bumping, victims) = (Arc::new(AtomicI32::new(0)), Arc::new(AtomicI32::new(0)));
    let hs: Arc<Mutex<RgRecall>> = Arc::new(Mutex::new(RgRecall::default()));
    let g1 = {
        let victims = victims.clone();
        set_hook(&hooks::VICTIM, move |()| {
            victims.fetch_add(1, SeqCst);
        })
    };
    let g2 = {
        let (f, bumping, victims, hs) = (f.clone(), bumping.clone(), victims.clone(), hs.clone());
        set_hook(&hooks::BUMPING, move |j| {
            if j != i || bumping.fetch_add(1, SeqCst) + 1 != 1 {
                return;
            }
            let hw0 = ld(f.w(i)); // T's push
            f.touch_at(k, 0, RG_A); // A: realigns K into unit 35
            let e0 = f.evictions();
            f.touch_at(n, 0, RG_A); // N's insert evicts K, the lightest (2 events)
            let (ev_n, vic_n) = (f.evictions() - e0, victims.load(SeqCst));
            let (hk, hn) = (slots_of(&f, k), slots_of(&f, n));
            let (hs0, _, hsrc) = f.read(k, RG_A, -1);
            *hs.lock().unwrap() = RgRecall { hw0, hs0, ev_n, ev_hook: f.evictions(), hsrc, vic_n, hk, hn };
        })
    };
    let r0 = f.restored();
    f.touch_at(k, 0, RG_D); // T
    drop((g1, g2));
    let RgRecall { hw0, hs0, ev_n, ev_hook, hsrc, vic_n, hk, hn } = hs.lock().unwrap().clone();

    let b = bumping.load(SeqCst);
    w15_case(
        &t,
        test,
        "pushed",
        b == 1 && (hw0 & TS_MASK) == RG_D && drip_of(hw0) == RG_LOG_D,
        &format!(
            "hook calls {b} want 1; in it word0's last touch {} want T's {RG_D}, log {:#x} want {RG_LOG_D:#x} (T's push)",
            hw0 & TS_MASK,
            drip_of(hw0)
        ),
    );
    w15_case(
        &t,
        test,
        "evicted",
        ev_n == 1 && vic_n == 1 && hk.is_empty() && hn.len() == 1 && hsrc == SRC_STASH && (hs0 & TS_MASK) == RG_A && drip_of(hs0) == RG_LOG_A,
        &format!(
            "N's insert: evictions +{ev_n} want +1, victims {vic_n} want 1, K in {} want none, N in {}; K read from {hsrc} want the stash ({SRC_STASH}), last touch {} want {RG_A}, log {:#x} want {RG_LOG_A:#x} (A's push, T's zero at bit 4)",
            gov(&hk),
            gov(&hn),
            hs0 & TS_MASK,
            drip_of(hs0)
        ),
    );
    let v = victims.load(SeqCst);
    w15_case(&t, test, "victim", v == 2, &format!("testHookVictim calls {v} want 2 (N's insert, T's install)"));
    let (fk, fnn) = (slots_of(&f, k), slots_of(&f, n));
    w15_case(
        &t,
        test,
        "restored",
        f.evictions() - ev_hook == 1 && f.restored() - r0 == 1 && fk.len() == 1 && fnn.is_empty(),
        &format!(
            "T's look again: evictions +{} want +1 (N), restored +{} want +1; K in {}, N in {}",
            f.evictions() - ev_hook,
            f.restored() - r0,
            gov(&fk),
            gov(&fnn)
        ),
    );
    let (rw0, rw1, rsrc) = f.read(k, RG_A, -1);
    let mut logs = drip_of(rw0) == drip_of(sw0);
    if !REGROW_ON {
        logs = drip_of(rw0) == RG_LOG_A && drip_of(sw0) == 0; // the gap: the installed log keeps T's event at its quantum
    }
    w15_case(
        &t,
        test,
        "state",
        rsrc == SRC_TABLE && ssrc == SRC_STASH && (rw0 & TS_MASK) == (sw0 & TS_MASK) && (rw0 & SAT_BIT) == (sw0 & SAT_BIT) && rw1 == sw1 && logs,
        &format!(
            "regrow={REGROW_ON} raced from {rsrc} (table {SRC_TABLE}): last touch {}, log {:#x}, word1 {rw1:#x}, saturated {}; sequential from {ssrc} (stash {SRC_STASH}): {}, {:#x}, {sw1:#x}, {}",
            rw0 & TS_MASK,
            drip_of(rw0),
            (rw0 & SAT_BIT) != 0,
            sw0 & TS_MASK,
            drip_of(sw0),
            (sw0 & SAT_BIT) != 0
        ),
    );
    // W4e: the installed log keeps T's event; under tfregrow the W4d branch's cut
    let want_log = if REGROW_ON { 1 } else { RG_LOG_A };
    w15_case(
        &t,
        test,
        "log",
        drip_of(rw0) == want_log && (rw0 & TS_MASK) == RG_A,
        &format!("regrow={REGROW_ON} log {:#x} want {want_log:#x}, last touch {} want {RG_A}", drip_of(rw0), rw0 & TS_MASK),
    );
    rg_answers_case(&t, test, &rg_answers(&f, k), &seq, !REGROW_ON);
}

/// What TestDripRegrowRecall's hook saw: T's push (hw0), K's words read
/// after N's insert (hs0, from hsrc), the insert's evictions and victims,
/// the evictions after the hook, and K's and N's slots.
#[derive(Clone, Default)]
struct RgRecall {
    hw0: u64,
    hs0: u64,
    ev_n: u64,
    ev_hook: u64,
    hsrc: i32,
    vic_n: i32,
    hk: Vec<isize>,
    hn: Vec<isize>,
}

/// rgRecallLayout: TestCountAcrossSameTagHandOver's layout at the races'
/// ticks: two lines, whose 8 slots 7 filler keys with 4 events each at L0
/// and K, in line 1, with one fill; N, of another tag, is not yet in.
///
/// Returns (f, k, n, ok, detail).
pub(crate) fn rg_recall_layout() -> (Filter, u64, u64, bool, String) {
    let f = new_minute_filter(4);
    let fps = two_line_fps(&f, 0, 0x1100, 9);
    for j in 0..7usize {
        let h = key_at(&f, (j % 2) as u64, fps[j], 0x100 + j as u64);
        for _ in 0..4 {
            f.touch_at(h, 0, RG_L0);
        }
    }
    let (k, n) = (key_at(&f, 1, fps[7], 0x5a5), key_at(&f, 0, fps[8], 0x5a6));
    f.touch_at(k, 0, RG_L0);
    let (ks, ns) = (slots_of(&f, k), slots_of(&f, n));
    let ok = f.lines == 2 && f.occupancy(RG_L0) == 8 && ks.len() == 1 && (ks[0] as u64 / WORDS_PER_LINE) == 1 && ns.is_empty();
    let detail = format!("lines {}, occupancy {}, K in {}, N in {}", f.lines, f.occupancy(RG_L0), gov(&ks), gov(&ns));
    (f, k, n, ok, detail)
}
