//! The drip log's tests (build tag tfdrip: the feature here), lab/sw-2026-11:
//! drip_probe_test.go (W4d, a probe that reads the drip log itself),
//! drip_hot_test.go (W4e).

use std::sync::{Arc, Mutex};
use std::time::Duration;

use super::check::*;
use super::gorand::Rand;
use super::helpers::*;
use crate::Filter;
use crate::drip::*;
use crate::filter::{Config, Core};
use crate::hooks;
use crate::hot::is_hot;
use crate::register::{N_BUCKETS, bucket_start};
use crate::slots::*;

/// dripAudit checks key h's drip log against its register, read together
/// (table or stash): no bucket may hold more logged events than the register
/// counts there, the event at the last touch counted in bucket 0. A log that
/// says nothing passes.
pub(crate) fn drip_audit(f: &Core, h: u64, now: u64) -> std::result::Result<(), String> {
    let (w0, w1, src) = f.read(h, now, -1);
    if src == 0 || w0 == 0 {
        return Ok(());
    }
    let d = drip_of(w0);
    if (d & DRIP_V) == 0 {
        return Ok(());
    }
    let last = w0 & TS_MASK;
    let (v, ok) = f.view_of(f.stash_id(h, fingerprint(h), tag(h)), w1, last);
    if !ok || v.e != f.unit_of(last) {
        return Ok(());
    }
    let mut field = d & DRIP_MASK;
    let mut q = f.quantum(last);
    let mut logged = [0u64; N_BUCKETS];
    logged[0] = 1; // the last touch
    let bucket_of = |u: i64| -> Option<usize> {
        let mut top = v.e + 1;
        for j in 0..N_BUCKETS {
            let start = bucket_start(v.e, j);
            if u >= start && u < top {
                return Some(j);
            }
            top = start;
        }
        None
    };
    let mut avail = DRIP_BITS as usize;
    while avail > 0 {
        let mut ones = 0usize;
        while ones < avail && ((field >> ones) & 1) == 1 {
            ones += 1;
        }
        if ones == avail {
            break;
        }
        q -= ones as i64;
        if let Some(j) = bucket_of(q >> 4) {
            logged[j] += 1;
        }
        field >>= ones + 1;
        avail -= ones + 1;
    }
    for j in 0..N_BUCKETS {
        if logged[j] > v.c[j] {
            return Err(format!("bucket {j}: {} logged, register {} (log {d:#x}, register {:?}, last {last})", logged[j], v.c[j], v.c));
        }
    }
    Ok(())
}

/// TestDripPushOnce: TestBackgroundConcurrentCounts's scenario (8 workers,
/// 32 keys touched 20 times each in ~76 slots under a flood, Background on:
/// waits, evictions, restores and the placer's moves, all concurrent with
/// the keys' own touches), with every key's log audited against its
/// register after each round. A touch that pushes its event twice leaves a
/// bucket with more logged events than counted. TF_DRIP_ROUNDS sets the
/// rounds (default 200).
#[test]
fn TestDripPushOnce() {
    let t = T::new("TestDripPushOnce");
    const WORKERS: usize = 8;
    const HOT: usize = 32;
    const PER_KEY: usize = 20;
    let rounds: u64 = getenv("TF_DRIP_ROUNDS").parse().unwrap_or(200);
    let (mut bad, mut checked) = (0, 0);
    // The port's own check, not Go's: a log that says nothing passes the
    // audit, so a library that writes no log would pass it too. Some keys'
    // logs must be valid when read.
    let mut valid = 0;
    let mut first: Option<String> = None;
    for round in 0..rounds {
        let clock = TestClock::new(1);
        let f = match Filter::new(Config {
            capacity: 64,
            horizon: Duration::from_secs(60),
            resolution: Duration::from_millis(1),
            clock: clock.func(),
            stash: 1 << 12,
            spill_min: 1,
            background: true,
            ..Config::default()
        }) {
            Ok(f) => f,
            Err(e) => fatalf!(t, "{e}"),
        };
        let keys: Vec<u64> = (0..HOT as u64).map(|i| mix64((round << 32) | i)).collect();
        std::thread::scope(|s| {
            for w in 0..WORKERS {
                let (f, keys, clock) = (&f, &keys, &clock);
                s.spawn(move || {
                    let mut rng = Rand::new(round, w as u64);
                    for i in 0..HOT * PER_KEY / WORKERS {
                        let now = clock.add(25);
                        f.touch_at(keys[(i * WORKERS + w) % HOT], 0, now);
                        if i % 2 == 0 {
                            let h = rng.uint64();
                            for _ in 0..25 {
                                f.touch_at(h, 0, now);
                            }
                        }
                    }
                });
            }
        });
        let now = clock.get();
        for &h in &keys {
            checked += 1;
            let (w0, _, src) = f.read(h, now, -1);
            if src != 0 && (drip_of(w0) & DRIP_V) != 0 {
                valid += 1;
            }
            if let Err(e) = drip_audit(&f, h, now) {
                bad += 1;
                if first.is_none() {
                    first = Some(format!("round {round}: {e}"));
                }
            }
        }
        f.close();
    }
    logf!(t, "{bad} of {checked} keys' logs hold more events than their registers (rounds {rounds})");
    if bad > 0 {
        errorf!(t, "first: {}", first.unwrap_or_default());
    }
    if valid == 0 {
        errorf!(t, "no key's drip log was valid when audited ({checked} keys): the audit checked nothing");
    }
}

/// drip_hot_test.go (lab/sw-2026-11, W4e): a hot restore whose entry is
/// reclaimed after hotGone pushes its touch's event once (W9 found it pushed
/// twice).
///
/// TestDripHotRestorePushOnce: K is promoted at t0, its words moved to the
/// stash and its slot freed, as claimAt's eviction does; L, whose lines are
/// not K's, is promoted at tL, more than a horizon past K's newest event,
/// which reclaims K's entry (one hot entry); K's restoring touch at tK is
/// behind L's clock and within a horizon of K's last touch (as
/// hotReclaimSetup). In the reclaim legs L's touches run from a hook inside
/// K's claim, after hotGone and before hotAdd: miss places K's history with
/// the touch's push, finds the entry gone and has the touch look again,
/// which must not push the event again (lab/sw W9: it did, and a later read
/// of K counted it twice). The controls restore K with its entry.
#[test]
fn TestDripHotRestorePushOnce() {
    let t = T::new("TestDripHotRestorePushOnce");
    if force_ct() || force_bg() {
        skip!(t, "plain mode: the hooks run in the call path's claim");
    }
    // full: K's two lines full of live keys (the restore relocates or evicts)
    for (name, full, reclaim) in [
        ("control, free slot", false, false),
        ("reclaim at install, free slot", false, true),
        ("control, full lines", true, false),
        ("reclaim in the search, full lines", true, true),
    ] {
        logf!(t, "=== {name}");
        drip_hot_restore(&t, full, reclaim);
    }
}

fn drip_hot_restore(t: &T, full: bool, reclaim: bool) {
    let f = match Filter::new(Config {
        capacity: 1000,
        horizon: Duration::from_secs(60),
        resolution: Duration::from_millis(1),
        hot: 1,
        clock: TestClock::new(1).func(),
        ..Config::default()
    }) {
        Ok(f) => Arc::new(f),
        Err(e) => fatalf!(t, "{e}"),
    };
    const T0: u64 = 60_000;
    let k = mix64(1);
    let (fp, tg) = (fingerprint(k), tag(k));
    let p = f.primary(k);
    let kl = [p, f.alt(p, fp)];
    for _ in 0..32 {
        // past the register's 31 events in a unit: promoted
        f.touch_at(k, 0, T0);
    }
    let i = f.locate(k, fp, tg);
    if f.promoted() != 1 || i < 0 || !is_hot(ld(f.w(i + 1))) {
        fatalf!(t, "K not promoted ({}) or not in the table", f.promoted());
    }
    let w0 = ld(f.w(i)); // K's word0 as stashed
    f.stash_put(f.stash_id(k, fp, tg), w0, ld(f.w(i + 1)), T0);
    st(f.w(i), 0);
    st(f.w(i + 1), 0);
    if full {
        for line in kl {
            let mut j = 1u64 << 40;
            while count_line(&f, line, T0) < 4 {
                let h = mix64(j);
                if f.primary(h) == line {
                    f.touch_at(h, 0, T0);
                }
                j += 1;
            }
        }
    }
    let mut l;
    let mut j = 2u64;
    loop {
        // L's lines are not K's: its installs never meet K's
        l = mix64(j);
        let lp = f.primary(l);
        let la = f.alt(lp, fingerprint(l));
        if lp != kl[0] && lp != kl[1] && la != kl[0] && la != kl[1] {
            break;
        }
        j += 1;
    }
    let (t_l, t_k) = (T0 + f.horizon + 3 * f.unit, T0 + f.horizon - 1);
    let fired = Arc::new(Mutex::new(String::new()));
    let take = {
        let (f, fired) = (f.clone(), fired.clone());
        move |at: &str| {
            {
                let mut s = fired.lock().unwrap();
                if !s.is_empty() {
                    return;
                }
                *s = at.to_string();
            }
            for _ in 0..32 {
                f.touch_at(l, 0, t_l);
            }
        }
    };
    let take = Arc::new(take);
    let mut guards = Vec::new();
    let mut iguard = None;
    if reclaim {
        if full {
            let (a, b) = (take.clone(), take.clone());
            guards.push(set_hook(&hooks::COPIED, move |()| a("copied")));
            guards.push(set_hook(&hooks::VICTIM, move |()| b("victim")));
        } else {
            let a = take.clone();
            iguard = Some(set_hook(&hooks::INSTALLING, move |_| a("installing")));
        }
    }
    // bump's hot add: in K's touch, only a look after miss returned
    let adding = Arc::new(Mutex::new(Vec::<isize>::new()));
    let aguard = {
        let adding = adding.clone();
        set_hook(&hooks::HOT_ADDING, move |i| adding.lock().unwrap().push(i))
    };
    let once = drip_of(f.next0(w0, t_k));
    let mut res = f.restored();
    f.touch_at(k, 0, t_k);
    drop(guards);
    drop(iguard);
    drop(aguard);
    res = f.restored() - res;
    let fired = fired.lock().unwrap().clone();

    let j = f.locate(k, fp, tg);
    if j < 0 {
        fatalf!(t, "K not in the table after its touch (hook {fired:?})");
    }
    let retried = adding.lock().unwrap().contains(&j);
    let (x0, x1) = (ld(f.w(j)), ld(f.w(j + 1)));
    let mut counts = Vec::new();
    for w in [250u64, 1_000, 10_000] {
        // read 100 ms after the touch; the truth is 1
        counts.push(f.count_at(k, w, t_k + 100).count);
    }
    logf!(
        t,
        "hook {fired:?}, promoted {}, retried {retried}, restored {res}; log {:#x} (one push {once:#x}); word1 hot {}; Count at tK+100 ms, 250 ms, 1 s, 10 s: {} (truth 1)",
        f.promoted(),
        drip_of(x0),
        is_hot(x1),
        gov(&counts)
    );

    if reclaim {
        if fired.is_empty() || f.promoted() != 2 || !retried {
            fatalf!(
                t,
                "the reclaim did not happen inside K's claim, or K's touch did not look again (hook {fired:?}, promoted {}, retried {retried})",
                f.promoted()
            );
        }
        if is_hot(x1) {
            errorf!(t, "K's slot still points to a hot entry after the look again");
        }
        for (n, c) in counts.iter().enumerate() {
            if *c != 1 {
                errorf!(t, "K reads Count {c} at window {} of 3 100 ms after its touch, want 1", n + 1);
            }
        }
    } else {
        let (_, ok) = f.view_of(f.stash_id(k, fp, tg), x1, x0 & TS_MASK);
        if !is_hot(x1) || !ok || res != 1 || retried {
            fatalf!(t, "the control did not restore K with its entry (hot {}, K's {ok}, restored {res}, retried {retried})", is_hot(x1));
        }
    }
    if (x0 & TS_MASK) != t_k {
        errorf!(t, "K's last touch {}, want {t_k}", x0 & TS_MASK);
    }
    let got = drip_of(x0);
    if got != once {
        errorf!(t, "K's log {got:#x}, want one push of the touch's event ({once:#x})");
    }
}
