//! touch's early fetch of the key's overflow buckets (`early_slot`).

use std::sync::atomic::Ordering::SeqCst;
use std::sync::{Arc, Mutex};

use super::check::*;
use crate::hooks;
use crate::slots::*;
use crate::{Config, Filter};

const HORIZON: u64 = 60_000;

/// flooded is a small filter whose overflow holds histories live at the tick
/// it returns: 8x its slots in keys, each touched four times.
fn flooded(t: &T, set: impl FnOnce(&mut crate::filter::Core)) -> (Filter, u64) {
    let clock = TestClock::new(1);
    let cfg =
        Config { capacity: 2048, horizon: MINUTE, resolution: ms(1), spill_min: 1, key: Some([7; 16]), clock: clock.func(), ..Config::default() };
    let f = match Filter::with(cfg, set) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    let mut now = 1;
    for i in 0..8 * f.slots() as u64 {
        for _ in 0..4 {
            f.touch_at(f.hash_uint64(i), HORIZON, now);
        }
        if i % 256 == 0 {
            now += 1;
        }
    }
    if !f.sketch_live(now) {
        fatalf!(t, "no live overflow at {now}");
    }
    (f, now)
}

/// fetched runs op and returns the addresses fetched early in it.
fn fetched(op: impl FnOnce()) -> Vec<usize> {
    let got = Arc::new(Mutex::new(Vec::new()));
    let hook = set_hook(&hooks::EARLY_FETCH, {
        let got = got.clone();
        move |a| got.lock().unwrap().push(a)
    });
    op();
    drop(hook);
    got.lock().unwrap().clone()
}

/// TestEarlyFetchIsTheRead: a counting touch, of a new key or a present one,
/// alone or in a batch, fetches the lines of the key's two buckets, those its
/// overflow read then reads, once.
#[test]
fn TestEarlyFetchIsTheRead() {
    let t = T::new("TestEarlyFetchIsTheRead");
    let (f, now) = flooded(&t, |c| c.ct = false);
    let g = f.gh.get().expect("the overflow table");
    let want = |h: u64| {
        let (bases, _, _) = g.slot(f.stash_id(h, fingerprint(h), tag(h)));
        bases.map(|b| std::ptr::from_ref(&g.bucket(b)[0]).addr())
    };
    let hs: Vec<u64> = (0..2000).map(|i| f.hash_uint64(i * 11)).collect();
    for &h in &hs {
        for again in [false, true] {
            let got = fetched(|| {
                f.touch_at(h, HORIZON, now);
            });
            if got != want(h) {
                fatalf!(t, "key {h:x} (again {again}): fetched {got:?}, read {:?}", want(h));
            }
        }
    }
    let (mut seen, mut counts) = (vec![false; hs.len()], vec![0i64; hs.len()]);
    let got = fetched(|| f.touch_and_count_batch(&hs, HORIZON, now, &mut seen, &mut counts));
    if got != hs.iter().flat_map(|&h| want(h)).collect::<Vec<_>>() {
        errorf!(t, "a batch of {} fetched {} lines, or others", hs.len(), got.len());
    }
}

/// TestEarlyFetchOnlyWhenRead: no early fetch where the touch may not read
/// the overflow table, or must not show that it will: CheckAndTouch, a count,
/// ConstantTime, the count-min overflow, a table not yet made, and one whose
/// histories have all expired.
#[test]
fn TestEarlyFetchOnlyWhenRead() {
    let t = T::new("TestEarlyFetchOnlyWhenRead");
    let none = |what: &str, got: Vec<usize>| {
        if !got.is_empty() {
            errorf!(t, "{what}: {} early fetches, want none", got.len());
        }
    };
    let (f, now) = flooded(&t, |c| c.ct = false);
    let h = f.hash_uint64(1 << 50);
    none("CheckAndTouch, new", fetched(|| _ = f.check_and_touch_at(h, HORIZON, now)));
    none("CheckAndTouch, seen", fetched(|| _ = f.check_and_touch_at(h, HORIZON, now)));
    none("count", fetched(|| _ = f.count_at(h, HORIZON, now)));
    let until = f.gh.get().expect("the overflow table").until.load(SeqCst);
    let edge = fetched(|| _ = f.touch_at(h, HORIZON, until)).len();
    if edge != 2 {
        errorf!(t, "at the last live tick: {edge} early fetches, want 2");
    }
    none("expired", fetched(|| _ = f.touch_at(h, HORIZON, until + 1)));
    let (f, now) = flooded(&t, |c| (c.ct, c.cms) = (false, true));
    none("count-min", fetched(|| _ = f.touch_at(h, HORIZON, now)));
    let (f, now) = flooded(&t, |c| c.ct = true);
    none("ConstantTime", fetched(|| _ = f.touch_at(h, HORIZON, now)));
    let f = Filter::new(Config { capacity: 2048, horizon: MINUTE, ..Config::default() }).expect("a filter");
    none("no table", fetched(|| _ = f.touch_at(h, HORIZON, 1)));
}
