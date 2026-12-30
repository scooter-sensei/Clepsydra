//! ct_pad_test.go: where a ConstantTime pad is spun out from.

use std::sync::atomic::Ordering::SeqCst;
use std::time::{Duration, Instant};

use super::check::*;
use crate::ct::{OP_COUNT, OP_TOUCH};
use crate::{AUTO_PAD, Config, Filter};

/// TestCTTrackedPadFromOwnWork: a tracked Count pad (AutoPad's, or Count's
/// own-work estimate under a fixed pad) is spun out from where its estimate's
/// work is timed (s), not from the call's start (t0): from t0 it ends early
/// by whatever ran between them, and a call whose work runs that close to the
/// estimate ends on its own work, which tells a seen key from an unseen one.
/// Touch's pad still runs from t0, whose budget covers placing waiting keys.
#[test]
fn TestCTTrackedPadFromOwnWork() {
    let t = T::new("TestCTTrackedPadFromOwnWork");
    const LEAD: Duration = Duration::from_micros(5);
    const EST: i64 = 300; // ns
    let h = 1u64 << 8; // h>>8&3 != 0: not a sampled call, so the estimate stays where it is set
    for (name, pad, op, from_s) in
        [("AutoPad Count", AUTO_PAD, OP_COUNT, true), ("3us Count", us(3), OP_COUNT, true), ("AutoPad Touch", AUTO_PAD, OP_TOUCH, false)]
    {
        let f = match Filter::new(Config { capacity: 1024, horizon: MINUTE, resolution: ms(1), constant_time: pad, ..Config::default() }) {
            Ok(f) => f,
            Err(e) => fatalf!(t, "{e}"),
        };
        f.pad_q[op].q.store(EST * 1000, SeqCst);
        let mut got = Duration::MAX;
        for _ in 0..3 {
            // the fastest of 3 tries: a stall (a preemption) only lengthens one
            let t0 = Instant::now();
            let s = t0 + LEAD; // the own work began LEAD after the call
            f.ct_end(op, h, t0, s, EST);
            got = got.min(t0.elapsed());
        }
        let want = LEAD + Duration::from_nanos(EST as u64);
        if from_s && got < want {
            errorf!(t, "{name}: ended {got:?} after the call's start, before its own work's start and the pad ({want:?})");
        }
        if !from_s && got >= LEAD {
            errorf!(t, "{name}: ended {got:?} after the call's start: the pad waited for the own work's start ({LEAD:?})");
        }
    }
}

/// TestCTBeginOwnStart: with no key waiting in the stash, place has nothing
/// to do, so a ConstantTime call's own work starts where the call does:
/// ctBegin returns t0 as s, without a second clock read for the tracked pad
/// to leave out.
#[test]
fn TestCTBeginOwnStart() {
    let t = T::new("TestCTBeginOwnStart");
    let f = match Filter::new(Config { capacity: 1024, horizon: MINUTE, resolution: ms(1), constant_time: AUTO_PAD, ..Config::default() }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    let n = f.deferred.load(SeqCst);
    if n != 0 {
        fatalf!(t, "{n} keys waiting in a new filter");
    }
    for op in [OP_COUNT, OP_TOUCH] {
        let (t0, s, _) = f.ct_begin(op, 1);
        if s != t0 {
            errorf!(t, "op {op}: own work starts {:?} after the call with nothing to place", s.duration_since(t0));
        }
    }
}

/// With a key waiting, the call's own work starts after the placing, not at
/// the call: the pad is spun out from there.
#[test]
fn TestCTBeginOwnStartAfterPlacing() {
    let t = T::new("TestCTBeginOwnStartAfterPlacing");
    let f = match Filter::new(Config { capacity: 1024, horizon: MINUTE, resolution: ms(1), constant_time: AUTO_PAD, ..Config::default() }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    for op in [OP_COUNT, OP_TOUCH] {
        // Placing nothing can end within one tick of a coarse clock (Windows),
        // so call until the clock is seen to move. Without the second clock
        // read s is t0 on every call.
        let moved = (0..1_000_000).any(|_| {
            f.deferred.store(1, SeqCst); // as if one waited; there is none to find
            let (t0, s, _) = f.ct_begin(op, 1);
            s > t0
        });
        if !moved {
            errorf!(t, "op {op}: own work starts at the call, before the placing");
        }
    }
}
