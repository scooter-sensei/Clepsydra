//! regrowdigest_test.go (lab/tp-2026-12, R1): a digest that tells the drip
//! log regrowing (tfregrow, W15) from the drip log alone (tfdrip). Neither
//! the regression tier's outputs nor the Upper fuzzer's tallies differ
//! between the two builds, so without it no gate would see a port of regrow
//! that misbehaves where a log is lost and regrown. Its lines equal the Go
//! reference's (lab/tp/rust-gates.sh regrowdigest).

use std::time::Duration;

use super::check::*;
use super::gorand::Rand;
use super::helpers::*;
use crate::slots::ld;
use crate::{Config, Filter, Result};

/// keys, against a Capacity of 512: evictions, waits in the stash, restores
const RD_KEYS: i64 = 3_000;
/// of them heavy: touched in bursts, promoted into 2 hot entries, reclaimed
const RD_HEAVY: i64 = 8;
/// deliveries a seed
const RD_OPS: usize = 300_000;
/// the most a delivery lags the clock, in ticks (a unit is 2,500)
const RD_STALL: u64 = 1_000;

/// TestRegrowDigest (TF_EXP=1): seeds 1 to 3, each a keyed filter (a fixed
/// Config.Key, so the Go reference and the Rust port hash keys alike) driven
/// by one thread, under realign_modes (by the 16-byte CAS and by the hold).
/// The clock moves on 0 to 3 ticks a delivery; one delivery in four is late
/// by up to RD_STALL ticks, so a caller lags its key's last touch, often by a
/// unit or more: logs die and, under tfregrow, regrow. A heavy key's delivery
/// is a burst of 1 to 48 touches at one tick, which promotes it. After each
/// delivery the key is counted at the clock over a quantum and over a unit,
/// windows the drip log moves. It prints one line a seed: answers digests
/// every Result (as TestAnswerDigest's res), end the table's slot words at
/// the end. Neither reads bytes() or a snapshot.
#[test]
fn TestRegrowDigest() {
    let t = T::new("TestRegrowDigest");
    if getenv("TF_EXP") != "1" {
        skip!(t, "set TF_EXP=1");
    }
    realign_modes(|mode| {
        for seed in [1u64, 2, 3] {
            logf!(t, "regrowdigest seed={seed} mode={mode} {}", regrow_digest(&t, seed));
        }
    });
}

/// regrowDigest runs one seed's deliveries and returns its two digests.
fn regrow_digest(t: &T, seed: u64) -> String {
    let key: [u8; 16] = [16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1];
    let clock = TestClock::new(1);
    let f = match Filter::new(Config {
        capacity: 512,
        horizon: Duration::from_secs(60),
        resolution: Duration::from_millis(1),
        key: Some(key),
        hot: 2,
        clock: clock.func(),
        ..Config::default()
    }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    let mut r = Rand::new(seed, 15);
    let mut ans = Fnv64a::new();
    let mut res = |x: Result| {
        ans.write(&format!("{}/{}/{}/{}/{}/{};", x.seen, x.count, x.upper, x.saturated, x.restored, x.degraded));
    };
    let keys: Vec<u64> = (0..RD_KEYS as u64).map(|i| f.hash_uint64(i + (1 << 40))).collect();
    let (wq, wu) = (f.unit / 16, f.unit); // a quantum and a unit
    for _ in 0..RD_OPS {
        let now = clock.add(r.int_n(4) as u64);
        let mut k = r.int_n(RD_KEYS) as usize;
        let mut reps = 1;
        if r.int_n(10) == 0 {
            k = r.int_n(RD_HEAVY) as usize;
            reps = 1 + r.int_n(48);
        }
        let h = keys[k];
        let mut at = now;
        if r.int_n(4) == 0 {
            at -= (now - 1).min(r.uint64_n(RD_STALL + 1));
        }
        for _ in 0..reps {
            res(f.touch_at(h, wq, at));
        }
        res(f.count_at(h, wq, now));
        res(f.count_at(h, wu, now));
    }
    let mut end = Fnv64a::new();
    for w in f.words.iter() {
        end.write(&format!("{};", ld(w)));
    }
    f.close();
    format!("answers={:016x} end={:016x}", ans.sum64(), end.sum64())
}
