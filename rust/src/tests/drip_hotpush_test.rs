//! drip_hotpush_test.go (build tag tfdrip: the feature here).
//!
//! A hot key's touch pushes its event into the drip log (word0) before its
//! entry counts it. If the entry is gone, bump goes on to a register: these
//! tests stop a touch between its push and its count.

use std::sync::Arc;
use std::sync::Mutex;
use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicBool, AtomicI32};

use super::check::*;
use super::drip_regrow_test::{RG_A, RG_D, RG_L0, RG_LINE};
use super::helpers::*;
use crate::Filter;
use crate::drip::*;
use crate::hooks;
use crate::hot::{hot_idx, is_hot};
use crate::register::{REG_MASK, SAT_PER_UNIT};
use crate::slots::*;

/// A hot key K, promoted at RG_L0.
fn hot_key(t: &T, test: &str) -> (Arc<Filter>, u64, isize) {
    let f = new_minute_filter(1000);
    let k = key_at(&f, RG_LINE, two_line_fps(&f, RG_LINE, 0x6600, 1)[0], 0x321);
    for _ in 0..=SAT_PER_UNIT {
        f.touch_at(k, 0, RG_L0);
    }
    let s = slots_of(&f, k);
    if s.len() != 1 || !is_hot(ld(f.w(s[0] + 1))) {
        fatalf!(t, "{test}: K in {}, not promoted", gov(&s));
    }
    (Arc::new(f), k, s[0])
}

/// hotPushKey is a filter whose key K was promoted at RG_L0 and whose entry
/// is given up as a reclaim gives it up: K's slot still points to it.
fn hot_push_key(t: &T, test: &str) -> (Arc<Filter>, u64, isize) {
    let (f, k, i) = hot_key(t, test);
    if !f.hot_close(hot_idx(ld(f.w(i + 1))), f.stash_id(k, fingerprint(k), tag(k))).1 {
        fatalf!(t, "{test}: K's entry isn't K's");
    }
    (f, k, i)
}

/// TestHotPushOnce: D's touch of K, 3 quanta after its last (ones in the log,
/// which one push more would shift), has pushed; a second touch of K at D's
/// tick finds the entry gone and puts a register in the slot; D then counts
/// in the register, and must not push again. The words equal those of two
/// touches one after the other.
#[test]
fn TestHotPushOnce() {
    let t = T::new("TestHotPushOnce");
    realign_modes(|mode| {
        let test = format!("TestHotPushOnce/{mode}");
        let (rf, k, i) = hot_push_key(&t, &test);
        rf.touch_at(k, 0, RG_D);
        rf.touch_at(k, 0, RG_D);
        let (f, _, _) = hot_push_key(&t, &test);
        let calls = Arc::new(AtomicI32::new(0));
        let g = {
            let (f, calls) = (f.clone(), calls.clone());
            set_hook(&hooks::HOT_ADDING, move |_| {
                if calls.fetch_add(1, SeqCst) == 0 {
                    f.touch_at(k, 0, RG_D);
                }
            })
        };
        f.touch_at(k, 0, RG_D);
        drop(g);
        let n = calls.load(SeqCst);
        if n != 2 {
            fatalf!(t, "{test}: {n} touches found the hot pointer, want 2");
        }
        let (a, b) = ((ld(f.w(i)), ld(f.w(i + 1))), (ld(rf.w(i)), ld(rf.w(i + 1))));
        if a != b {
            errorf!(
                t,
                "{test}: raced words {:#x} {:#x} (log {:#x}), one after the other {:#x} {:#x} (log {:#x})",
                a.0,
                a.1,
                drip_of(a.0),
                b.0,
                b.1,
                drip_of(b.0)
            );
        }
    });
}

/// TestHotPushThenLaterUnit: D's touch of K has pushed and found the entry
/// gone; a touch of K in the next unit moves the last touch (its stamp, set
/// here by hand), and D's register goes in at that unit. The log, which holds
/// D's event at its own tick, must be cut to the bare marker (tfregrow) or
/// say nothing.
#[test]
fn TestHotPushThenLaterUnit() {
    let t = T::new("TestHotPushThenLaterUnit");
    realign_modes(|mode| {
        let test = format!("TestHotPushThenLaterUnit/{mode}");
        let (f, k, i) = hot_push_key(&t, &test);
        let (fired, was) = (Arc::new(AtomicBool::new(false)), Arc::new(Mutex::new(0u64)));
        let g = {
            let (f, fired, was) = (f.clone(), fired.clone(), was.clone());
            set_hook(&hooks::UNPOINTING, move |_| {
                if !fired.swap(true, SeqCst) {
                    let w0 = ld(f.w(i));
                    *was.lock().unwrap() = w0;
                    st(f.w(i), f.next0(w0, RG_A));
                }
            })
        };
        f.touch_at(k, 0, RG_D);
        drop(g);
        let was = *was.lock().unwrap();
        if (was & TS_MASK) != RG_D || (drip_of(was) & DRIP_V) == 0 {
            fatalf!(t, "{test}: D's push isn't in: last touch {}, log {:#x}", was & TS_MASK, drip_of(was));
        }
        let want: u64 = if REGROW_ON { 1 } else { 0 };
        let (w0, w1, fired) = (ld(f.w(i)), ld(f.w(i + 1)), fired.load(SeqCst));
        if !fired || is_hot(w1) || (w1 & REG_MASK) != 1 || (w0 & TS_MASK) != RG_A || drip_of(w0) != want {
            errorf!(t, "{test}: fired {fired}: word1 {w1:#x}, last touch {} (want {RG_A}), log {:#x} (want {want:#x})", w0 & TS_MASK, drip_of(w0));
        }
    });
}

/// TestHotStampThenLaterUnit: D's touch of the hot key K has stamped a new
/// unit, its push with it; a touch of K one unit further on comes before D's
/// count, which the entry takes. D's event is then in the log at an earlier
/// unit than the last touch D counts beside: tfdrip clears the log (W4b);
/// tfregrow keeps it, as the sequential order's entry counts the event at its
/// own unit.
#[test]
fn TestHotStampThenLaterUnit() {
    let t = T::new("TestHotStampThenLaterUnit");
    realign_modes(|mode| {
        let test = format!("TestHotStampThenLaterUnit/{mode}");
        let (f, k, i) = hot_key(&t, &test);
        let (d, a) = (RG_L0 + f.unit, RG_L0 + 2 * f.unit);
        let (calls, pushed) = (Arc::new(AtomicI32::new(0)), Arc::new(Mutex::new(0u64)));
        let g = {
            let (f, calls, pushed) = (f.clone(), calls.clone(), pushed.clone());
            set_hook(&hooks::STAMPED, move |()| {
                if calls.fetch_add(1, SeqCst) == 0 {
                    *pushed.lock().unwrap() = ld(f.w(i));
                    f.touch_at(k, 0, a);
                }
            })
        };
        f.touch_at(k, 0, d);
        drop(g);
        let (n, pushed) = (calls.load(SeqCst), *pushed.lock().unwrap());
        let (w0, w1) = (ld(f.w(i)), ld(f.w(i + 1)));
        if n < 2 || (pushed & TS_MASK) != d || !is_hot(w1) || (w0 & TS_MASK) != a {
            fatalf!(
                t,
                "{test}: path not taken: {n} stamps, D's at {} (want {d}), hot {}, last touch {} (want {a})",
                pushed & TS_MASK,
                is_hot(w1),
                w0 & TS_MASK
            );
        }
        let want = if REGROW_ON { drip_of(f.next0(pushed, a)) } else { 0 };
        if drip_of(w0) != want {
            errorf!(t, "{test}: log {:#x}, want {want:#x}", drip_of(w0));
        }
    });
}
