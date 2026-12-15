//! The drip log's tests (build tag tfdrip: the feature here), lab/sw-2026-11:
//! drip_probe_test.go (W4d, a probe that reads the drip log itself).

use std::time::Duration;

use super::check::*;
use super::gorand::Rand;
use crate::Filter;
use crate::drip::*;
use crate::filter::{Config, Core};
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
            return Err(format!(
                "bucket {j}: {} logged, register {} (log {d:#x}, register {:?}, last {last})",
                logged[j], v.c[j], v.c
            ));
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
