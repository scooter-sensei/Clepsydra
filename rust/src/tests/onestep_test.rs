//! onestep_test.go (lab/tp-2026-12, S4 and S6): a same-tick repeat counted
//! by one 16-byte swap. W13's push tallies (pushCounts) and the tpcount
//! check stay in Go.

use std::sync::Arc;
use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicBool, AtomicI64};

use super::check::*;
use super::gorand::Rand;
use super::helpers::*;
use crate::cpu;
use crate::drip::*;
use crate::hooks;
use crate::hot::is_hot;
use crate::register::{BUCKET_BITS0, REG_MASK, SAT_PER_UNIT};
use crate::slots::*;
use crate::{Config, Filter, Result};

/// The drip log in w0 is valid (its dripV bit).
#[cfg_attr(not(feature = "tfdrip"), expect(clippy::bad_bit_mask, reason = "DRIP_V is 0 without the feature tfdrip"))]
fn drip_valid(w0: u64) -> bool {
    (drip_of(w0) & DRIP_V) != 0
}

/// Whether slot i of f meets every one of the one-step's conditions for a
/// repeat at `at` (the slot as read before the touch).
fn meets(f: &Filter, i: isize, at: u64) -> (bool, u64) {
    let (w0, w1) = (ld(f.w(i)), ld(f.w(i + 1)));
    let c = w1 & REG_MASK;
    ((w0 & TS_MASK) == at && (w0 & SAT_BIT) == 0 && !is_hot(w1) && 0 < c && c < SAT_PER_UNIT - 1 && drip_valid(w0), w0)
}

fn new_filter(t: &T, cfg: Config, bg: bool) -> Filter {
    match Filter::with(cfg, |c| {
        if bg {
            c.bg = true;
            c.bg_manual = true;
        }
    }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    }
}

fn minute_config() -> Config {
    Config { capacity: 1024, horizon: MINUTE, resolution: ms(1), ..Config::default() }
}

type WindowFn = fn(&Filter, &mut Rand) -> u64;

/// TestOneStepMatchesTouch: a filter with the one-step repeat and its twin
/// without it (NO_ONE_STEP, set around each of the twin's calls) answer
/// every call alike and end with the same words, in each mode: any window,
/// half a unit (the one-step never fires), a unit, the horizon, Background
/// (the placer run at seeded points, as the one-thread fuzzer runs it), no
/// hot entries, few, SpillMin 1 and 4, and long runs. The calls mix
/// touch_at, check_and_touch_at, touch_if_under_at (limits on both sides of
/// the exact log's) and count_at on 2,000 keys over about four horizons, a
/// third of them the last call's key again in the same tick (fifteen in
/// sixteen in long runs, which empty the drip field: next0 then leaves word0
/// as it is). A quarter of the keys drawn are one of 8 heavy keys, which
/// saturate and take hot entries; an eighth of the calls run at a clock up to
/// two units behind (a drip log goes invalid there, and regrows).
#[test]
fn TestOneStepMatchesTouch() {
    let t = T::new("TestOneStepMatchesTouch");
    let any_window: WindowFn = |f, rng| 1 + rng.uint64_n(f.horizon);
    // (name, the config's change, bg, window, never: the one-step must not fire, runs: the last call's key again in
    // fifteen calls of sixteen)
    #[allow(clippy::type_complexity, reason = "the reference's table of modes, field for field")]
    let modes: [(&str, Option<fn(&mut Config)>, bool, WindowFn, bool, bool); 10] = [
        ("any-window", None, false, any_window, false, false),
        ("half-unit", None, false, |f, _| 1.max(f.unit / 2), true, false),
        ("unit", None, false, |f, _| f.unit, false, false),
        ("horizon", None, false, |f, _| f.horizon, false, false),
        ("background", None, true, any_window, false, false),
        ("no-hot", Some(|c| c.hot = -1), false, any_window, false, false),
        ("few-hot", Some(|c| c.hot = 2), false, any_window, false, false),
        ("spill1", Some(|c| c.spill_min = 1), false, any_window, false, false),
        ("spill4", Some(|c| c.spill_min = 4), false, any_window, false, false),
        ("long-runs", None, false, any_window, false, true),
    ];
    let ops = if short() { 20_000 } else { 100_000 };
    for (mi, &(name, change, bg, window, never, runs)) in modes.iter().enumerate() {
        let test = format!("TestOneStepMatchesTouch/{name}");
        let mut cfg = minute_config();
        if let Some(ch) = change {
            ch(&mut cfg);
        }
        let bg = bg || force_bg(); // also under TF_BG=1: no placer thread, so the twins stay in step
        let (a, b) = (new_filter(&t, cfg.clone(), bg), new_filter(&t, cfg.clone(), bg));
        let fired = Arc::new(AtomicI64::new(0));
        let _hook = {
            let fired = fired.clone();
            set_hook(&hooks::ONE_STEP, move |()| {
                fired.fetch_add(1, SeqCst);
            })
        };
        let mut rng = Rand::new(mi as u64, 7);
        let salt = rng.uint64();
        let (mut now, mut at, mut h, mut w) = (1u64, 1u64, 0u64, 1u64);
        let (mut hot, mut emptied) = (0, 0);
        let can_fire = DRIP_ON && cpu::has_cas2() && !force_ct(); // only where today's path swaps word0 and word1 (drip builds); never ConstantTime
        for n in 0..ops {
            if n == 0 || !runs && rng.int_n(3) > 0 || runs && rng.int_n(16) == 0 {
                // else the last call's key again, in the same tick
                h = mix64(salt ^ rng.uint64_n(2000));
                if rng.int_n(4) == 0 {
                    h = mix64(salt ^ (1 << 62) ^ rng.uint64_n(8));
                }
                w = window(&a, &mut rng);
                now += rng.uint64_n(8);
                at = now;
                if rng.int_n(8) == 0 {
                    at = now - (now - 1).min(rng.uint64_n(2 * a.unit));
                }
            }
            let (op, limit) = (rng.int_n(20), 1 + rng.uint64_n(40));
            let call = |f: &Filter| -> (Result, bool) {
                match op {
                    0..10 => (f.touch_at(h, w, at), true),
                    10..14 => (Result::default(), f.check_and_touch_at(h, w, at)),
                    14..17 => f.touch_if_under_at(h, w, limit, at),
                    _ => (f.count_at(h, w, at), true),
                }
            };
            let mut take = false; // a touch_at whose slot meets every one of the one-step's conditions
            if op < 10 && can_fire && w.min(a.horizon) >= a.unit {
                let (i, _) = a.locate_at(h, fingerprint(h), tag(h));
                if i >= 0 {
                    let w0;
                    (take, w0) = meets(&a, i, at);
                    if take && a.next0(w0, at) == w0 {
                        emptied += 1;
                    }
                }
            }
            let f0 = fired.load(SeqCst);
            let (ra, oka) = call(&a);
            if take && fired.load(SeqCst) == f0 {
                fatalf!(
                    t,
                    "{test}: call {n} on {h:#x} at {at}: a repeat meeting every condition, not taken by the one-step ({emptied} with an emptied drip field so far)"
                );
            }
            hooks::NO_ONE_STEP.store(true, SeqCst);
            let (rb, okb) = call(&b);
            hooks::NO_ONE_STEP.store(false, SeqCst);
            if ra != rb || oka != okb {
                fatalf!(
                    t,
                    "{test}: call {n} (op {op}, limit {limit}) on {h:#x} at {at} (newest {now}), window {w}: with the one-step {} {oka}, without {} {okb}",
                    gov_result(&ra),
                    gov_result(&rb)
                );
            }
            let (i, _) = a.locate_at(h, fingerprint(h), tag(h));
            if i >= 0 && is_hot(ld(a.w(i + 1))) {
                hot += 1;
            }
            if bg && rng.int_n(16) == 0 {
                a.place_next(a.room.get(), 0);
                b.place_next(b.room.get(), 0);
            }
        }
        let n = a.words.len();
        if n != b.words.len() || (0..n).any(|j| ld(&a.words[j]) != ld(&b.words[j])) {
            fatalf!(t, "{test}: the tables differ");
        }
        let same_gh = match (a.gh.get(), b.gh.get()) {
            (None, None) => true,
            (Some(ga), Some(gb)) => ga.words.len() == gb.words.len() && (0..ga.words.len()).all(|j| ld(&ga.words[j]) == ld(&gb.words[j])),
            _ => false,
        };
        if !same_gh {
            fatalf!(t, "{test}: the overflow tables differ");
        }
        if a.evictions() != b.evictions() || a.folded() != b.folded() || a.promoted() != b.promoted() || a.waited() != b.waited() {
            fatalf!(
                t,
                "{test}: counters differ: evictions {} {}, folded {} {}, promoted {} {}, waited {} {}",
                a.evictions(),
                b.evictions(),
                a.folded(),
                b.folded(),
                a.promoted(),
                b.promoted(),
                a.waited(),
                b.waited()
            );
        }
        let fired = fired.load(SeqCst);
        logf!(t, "{test}: {fired} one-step swaps in {ops} calls, {hot} on a key with a hot entry, {emptied} on an emptied drip field");
        if hot == 0 && cfg.hot >= 0 {
            fatalf!(t, "{test}: no key took a hot entry");
        }
        if (never || !can_fire) && fired != 0 || !never && can_fire && fired == 0 {
            fatalf!(t, "{test}: {fired} one-step swaps (never: {never})");
        }
        if runs && can_fire && emptied == 0 {
            fatalf!(t, "{test}: no repeat on an emptied drip field");
        }
        a.close();
        b.close();
    }
}

/// TestOneStepFires: 100 keys touched 20 times each in one tick. The first
/// touch claims the slot; each later one counts by the one-step while the
/// register's newest bucket can take one more, the drip field emptied or not:
/// SAT_PER_UNIT-2 of them a key, or all 19.
#[test]
fn TestOneStepFires() {
    let t = T::new("TestOneStepFires");
    let f = new_filter(&t, minute_config(), false);
    let fired = Arc::new(AtomicI64::new(0));
    let _hook = {
        let fired = fired.clone();
        set_hook(&hooks::ONE_STEP, move |()| {
            fired.fetch_add(1, SeqCst);
        })
    };
    const KEYS: u64 = 100;
    const TOUCHES: i64 = 20;
    let now = 1000u64;
    let mut want = 0i64; // the repeats whose slot, read before the touch, meets every condition
    let on = DRIP_ON && cpu::has_cas2() && !force_ct();
    for k in 0..KEYS {
        let h = mix64(k + 1);
        for j in 0..TOUCHES {
            let (i, _) = f.locate_at(h, fingerprint(h), tag(h));
            if i >= 0 && on && meets(&f, i, now).0 {
                want += 1;
            }
            let r = f.touch_at(h, f.horizon, now);
            if r.count != j + 1 || r.upper != j + 1 || !r.seen && j > 0 {
                fatalf!(t, "key {k}, touch {}: {}", j + 1, gov_result(&r));
            }
        }
    }
    let fired = fired.load(SeqCst);
    if fired != want {
        fatalf!(t, "{fired} one-step swaps, want {want}");
    }
    if on && want != KEYS as i64 * (TOUCHES - 1).min(SAT_PER_UNIT as i64 - 2) {
        fatalf!(t, "{want} one-step swaps for {KEYS} keys' {} repeats each: a repeat refused", TOUCHES - 1);
    }
    f.close();
}

/// TestOneStepRetryTakesTodaysPath: another touch of the key between the
/// one-step's loads and its swap fails the swap, and the touch counts by
/// today's path: each touch counted once.
#[test]
fn TestOneStepRetryTakesTodaysPath() {
    let t = T::new("TestOneStepRetryTakesTodaysPath");
    if !cpu::has_cas2() || !DRIP_ON {
        skip!(t, "no 16-byte swap, or no drip log (the one-step is off)");
    }
    if force_ct() {
        skip!(t, "TF_CT=1: every filter ConstantTime, where the one-step never fires");
    }
    let f = Arc::new(new_filter(&t, minute_config(), false));
    let (h, now) = (mix64(42), 1000u64);
    for _ in 0..3 {
        f.touch_at(h, f.horizon, now);
    }
    let ran = Arc::new(AtomicBool::new(false));
    let hook = {
        let (f, ran) = (f.clone(), ran.clone());
        set_hook(&hooks::ONE_STEP, move |()| {
            if ran.swap(true, SeqCst) {
                return; // Go's hook clears itself before its touch
            }
            f.touch_at(h, f.horizon, now);
        })
    };
    let r = f.touch_at(h, f.horizon, now);
    drop(hook);
    if !ran.load(SeqCst) {
        fatalf!(t, "the one-step didn't reach its swap");
    }
    if r.count != 5 || r.upper != 5 {
        fatalf!(t, "the touch after the interleaved one reads {}, want a count of 5", gov_result(&r));
    }
    let c = f.count_at(h, f.horizon, now);
    if c.count != 5 {
        fatalf!(t, "the key counts {}, want 5", gov_result(&c));
    }
    f.close();
}

/// TestOneStepRefuses: one_step refuses a slot that breaks any one of its
/// conditions, and leaves it as it was; the unchanged slot it counts.
/// One-thread runs can't reach some of these (word1 held by a writer
/// mid-move: a busy tag; a drip log invalid at a same-tick repeat), so each
/// is set by hand.
#[test]
fn TestOneStepRefuses() {
    let t = T::new("TestOneStepRefuses");
    if !cpu::has_cas2() || !DRIP_ON {
        skip!(t, "no 16-byte swap, or no drip log (the one-step is off)");
    }
    let f = new_filter(&t, minute_config(), false);
    let (h, now) = (mix64(7), 1000u64);
    for _ in 0..3 {
        f.touch_at(h, f.horizon, now);
    }
    let (fp, tg) = (fingerprint(h), tag(h));
    let (i, fpd) = f.locate_at(h, fp, tg);
    if i < 0 {
        fatalf!(t, "the key isn't in the table");
    }
    let (w0, w1) = (ld(f.w(i)), ld(f.w(i + 1)));
    if (w0 >> 47) != fpd {
        fatalf!(t, "word0 {w0:#x} doesn't hold the key's fingerprint {fpd:#x}");
    }
    // (name, word0, word1, stale: the caller's word0 is n0 ^ stale, a slot that no longer holds it, window, tick)
    let cases: [(&str, u64, u64, u64, u64, u64); 10] = [
        ("a word0 the slot no longer holds", w0, w1, 2 << 47, f.horizon, now),
        ("another key's tag", w0, w1 ^ (1 << TAG_SHIFT), 0, f.horizon, now),
        ("word1 held by a writer", w0, (TAG_BUSY << TAG_SHIFT) | (w1 & REG_MASK), 0, f.horizon, now),
        ("a hot entry", w0, (w1 & !REG_MASK) | (1 << BUCKET_BITS0), 0, f.horizon, now),
        ("an earlier tick", (w0 & !TS_MASK) | (now - 1), w1, 0, f.horizon, now),
        ("saturated", w0 | SAT_BIT, w1, 0, f.horizon, now),
        ("an empty register", w0, w1 & !REG_MASK, 0, f.horizon, now),
        ("a full bucket", w0, (w1 & !REG_MASK) | (SAT_PER_UNIT - 1), 0, f.horizon, now),
        ("a window under a unit", w0, w1, 0, f.unit - 1, now),
        ("an invalid drip log", w0 & !(DRIP_V << DRIP_SHIFT), w1, 0, f.horizon, now),
    ];
    for (name, n0, n1, stale, window, tk) in cases {
        st(f.w(i), n0);
        st(f.w(i + 1), n1);
        if f.one_step(i, n0 ^ stale, tg, window, tk, true).1 {
            errorf!(t, "{name}: the one-step counted");
        }
        if ld(f.w(i)) != n0 || ld(f.w(i + 1)) != n1 {
            errorf!(t, "{name}: the slot changed to {:#x} {:#x}", ld(f.w(i)), ld(f.w(i + 1)));
        }
    }
    st(f.w(i), w0);
    st(f.w(i + 1), w1);
    let (r, ok) = f.one_step(i, w0, tg, f.horizon, now, true);
    if !ok || r.count != 4 || r.upper != 4 || !r.seen {
        fatalf!(t, "the slot as it was: {} {ok}, want a count of 4", gov_result(&r));
    }
    f.close();
}

/// TestOneStepEmptiedLog: a same-tick repeat whose drip field has emptied
/// (next0 leaves word0 as it is) counts by the one-step: its swap writes
/// word0 back as it was and word1 + 1, the slot today's path leaves with its
/// one swap of word1.
#[test]
fn TestOneStepEmptiedLog() {
    let t = T::new("TestOneStepEmptiedLog");
    if !cpu::has_cas2() || !DRIP_ON {
        skip!(t, "no 16-byte swap, or no drip log (the one-step is off)");
    }
    let f = new_filter(&t, minute_config(), false);
    let (h, now) = (mix64(7), 1000u64);
    for _ in 0..3 {
        f.touch_at(h, f.horizon, now);
    }
    let tg = tag(h);
    let (i, _) = f.locate_at(h, fingerprint(h), tg);
    if i < 0 {
        fatalf!(t, "the key isn't in the table");
    }
    let (w0, w1) = (ld(f.w(i)) & !(DRIP_MASK << DRIP_SHIFT), ld(f.w(i + 1)));
    if !drip_valid(w0) || f.next0(w0, now) != w0 {
        fatalf!(t, "word0 {w0:#x}: not a valid log whose field has emptied");
    }
    st(f.w(i), w0);
    let (r, ok) = f.one_step(i, w0, tg, f.horizon, now, true);
    if !ok || r.count != 4 || r.upper != 4 || !r.seen {
        fatalf!(t, "an emptied field: {} {ok}, want a count of 4", gov_result(&r));
    }
    if ld(f.w(i)) != w0 || ld(f.w(i + 1)) != w1 + 1 {
        fatalf!(t, "the slot is {:#x} {:#x}, want {w0:#x} {:#x}", ld(f.w(i)), ld(f.w(i + 1)), w1 + 1);
    }
    f.close();
}
