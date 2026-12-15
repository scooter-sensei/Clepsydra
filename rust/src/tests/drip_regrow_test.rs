//! drip_regrow_test.go (build tag tfdrip: the feature here). The tests of the
//! drip log's regrowing field (arm W15): next0 on hand-made words, which reads
//! no filter, and the sights, which drive a filter through fixed
//! interleavings with the library's own hooks. Their expected values come in
//! pairs, the log's before the mend (W4e's) and the mend's, and REGROW_ON
//! picks one. They are built from the layout's constants and plain
//! arithmetic.

use super::check::*;
use super::helpers::*;
use crate::drip::*;
use crate::slots::*;

/// the unit, in ticks, of new_minute_filter(1000)
const RG_UNIT: u64 = 2_500;
/// the last touch of the words below: unit 10, quantum 160
const RG_LAST: u64 = 25_100;
/// RG_HIGH is the fingerprint, displaced and saturated bits above the field.
/// Its clear bits are what make the "rest of word0 unchanged" checks
/// sensitive to a stray bit above the field: marker-10-gap-10's overflow bit
/// would land on a clear one, while marker-passes-bit-11's lands on a set one.
const RG_HIGH: u64 = 0x2A5A5u64 << (DRIP_SHIFT + DRIP_BITS + 1);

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
        (
            "marker-passes-bit-11",
            (1 << 9) | 0xa5,
            tick(2),
            [(1 << 9) | 0xa5, DRIP_V | ((((1 << 9) | 0xa5) << 3) & DRIP_MASK) | 3],
        ),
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
