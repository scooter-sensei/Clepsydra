//! ghost_scan_test.go and ghscan_test.go (lab/tp-2026-12, S3): the overflow
//! table's vector match (cpu::gh_scan) and the read built on it.

use std::sync::Arc;
use std::sync::atomic::AtomicBool;
use std::sync::atomic::Ordering::SeqCst;
use std::time::Duration;

use super::check::*;
use super::gorand::Rand;
use super::helpers::*;
use crate::Filter;
use crate::cpu;
use crate::filter::Config;
use crate::ghost::*;
use crate::hooks;
use crate::slots::{AlignedWords, ld, st};

/// scanWant: whether any entry of the bucket w (8 words) holds fingerprint
/// fp, tested entry by entry as estimate's loop tests it. Entry 0 is the
/// floors.
fn scan_want(w: &[u64], fp: u64) -> bool {
    for k in 1..GH_WORDS * GH_PER_WORD {
        let e = (w[k / GH_PER_WORD] >> ((k % GH_PER_WORD) as u32 * GH_ENTRY_BITS)) & GH_ENTRY_MASK;
        if e != 0 && gh_fp(e) == fp {
            return true;
        }
    }
    false
}

/// A bucket of the 16 words a test fills, as gh_scan takes it.
fn bucket(w: &AlignedWords, base: usize) -> &[std::sync::atomic::AtomicU64; 8] {
    (&w[base..base + GH_WORDS]).try_into().expect("a bucket is 8 words")
}

/// TestGhScanNeverMisses: gh_scan never misses an entry of the probe's
/// fingerprint in either bucket, whatever else the buckets hold, and returns
/// each bucket's word 0. Words carry fingerprints within 3 of the probe's
/// (where a lane's borrow could mislead), zeros and random bits. A hit with
/// no match (a near miss) is allowed: it only sends the read down the loop.
#[test]
fn TestGhScanNeverMisses() {
    let t = T::new("TestGhScanNeverMisses");
    if !cpu::HAS_GH_SCAN {
        skip!(t, "no vector scan on this architecture");
    }
    let w = AlignedWords::new(2 * GH_WORDS);
    let mut v = [0u64; 2 * GH_WORDS];
    let mut rng = Rand::new(1, 2);
    let n = if short() { 1_000_000 } else { 20_000_000 };
    let mut near = 0;
    for i in 0..n {
        let fp = 1 + rng.uint64_n((1 << GH_FP_BITS) - 1);
        for x in &mut v {
            let r = rng.int_n(8);
            *x = if r == 0 {
                0
            } else if r < 3 {
                let mut y = 0u64;
                for l in 0..GH_PER_WORD {
                    let f = (fp + rng.uint64_n(7)).wrapping_sub(3) & ((1 << GH_FP_BITS) - 1);
                    y |= gh_entry(f, rng.uint64_n(GH_CNT_MAX + 1), rng.uint64()) << (l as u32 * GH_ENTRY_BITS);
                }
                y
            } else {
                rng.uint64()
            };
        }
        for (j, &x) in v.iter().enumerate() {
            st(&w[j], x);
        }
        let (a, mut b) = (0, GH_WORDS);
        let mut want = scan_want(&v[..GH_WORDS], fp) || scan_want(&v[GH_WORDS..], fp);
        let mut want_b = v[GH_WORDS];
        if i % 4 == 0 {
            // one bucket: the same bucket twice
            (b, want, want_b) = (a, scan_want(&v[..GH_WORDS], fp), v[0]);
        }
        let (hit, wa, wb) = cpu::gh_scan(bucket(&w, a), bucket(&w, b), fp * GH_LANES);
        if want && !hit {
            fatalf!(t, "fingerprint {fp:#x} missed in {}", gov_hex(&v));
        }
        if hit && !want {
            near += 1;
        }
        if wa != v[0] || wb != want_b {
            fatalf!(t, "floors' words {wa:#x} {wb:#x}, want {:#x} {want_b:#x}", v[0]);
        }
    }
    logf!(t, "{near} near misses in {n} scans");

    // Every fingerprint alone in every entry place of either bucket: found,
    // and a different nonzero fingerprint not found.
    let clear = |w: &AlignedWords| {
        for j in 0..2 * GH_WORDS {
            st(&w[j], 0);
        }
    };
    for fp in 1u64..(1 << GH_FP_BITS) {
        for k in 1..2 * GH_WORDS * GH_PER_WORD {
            if k == GH_WORDS * GH_PER_WORD {
                continue; // the second bucket's floors
            }
            clear(&w);
            st(&w[k / GH_PER_WORD], gh_entry(fp, k as u64 & GH_CNT_MAX, k as u64) << ((k % GH_PER_WORD) as u32 * GH_ENTRY_BITS));
            if !cpu::gh_scan(bucket(&w, 0), bucket(&w, GH_WORDS), fp * GH_LANES).0 {
                fatalf!(t, "fingerprint {fp:#x} alone in entry {k} missed");
            }
            let other = fp ^ 2;
            if other != 0 && cpu::gh_scan(bucket(&w, 0), bucket(&w, GH_WORDS), other * GH_LANES).0 {
                fatalf!(t, "fingerprint {other:#x} found for {fp:#x} alone in entry {k}");
            }
        }
    }

    // The floors' lane is not an entry: all ones there is no match for the
    // all-ones fingerprint.
    clear(&w);
    st(&w[0], GH_ENTRY_MASK);
    st(&w[GH_WORDS], GH_ENTRY_MASK);
    if cpu::gh_scan(bucket(&w, 0), bucket(&w, GH_WORDS), ((1 << GH_FP_BITS) - 1) * GH_LANES).0 {
        fatalf!(t, "the floors' lane matched");
    }
}

/// TestScanMatchesLoop: the scan's read and the loop's give the same answer
/// for the same words, epoch, until, floored, window and clock. Entries carry
/// fingerprints near the key's (half the fills never the key's own, so the
/// scan settles those reads from the floors), floors are live, dead or none,
/// and clocks run from two horizons behind the newest slice to a horizon
/// ahead of it.
#[test]
fn TestScanMatchesLoop() {
    let t = T::new("TestScanMatchesLoop");
    if !cpu::HAS_GH_SCAN {
        skip!(t, "no vector scan on this architecture");
    }
    const HORIZON: u64 = 60_000;
    let (mut scan, lp) = (Ghost::new(4 * GH_WORDS as u64 * 8, HORIZON, 2, 3), Ghost::new(4 * GH_WORDS as u64 * 8, HORIZON, 2, 3));
    scan.scan = true;
    let mut rng = Rand::new(3, 4);
    let n = if short() { 100_000 } else { 1_000_000 };
    let (mut settled, mut floors) = (0, 0);
    let nw = scan.words.len();
    for _ in 0..n {
        let id = rng.uint64();
        let (bases, _, fp) = scan.slot(id);
        let exact = rng.int_n(2) == 0; // whether an entry may hold the key's own fingerprint
        for j in 0..nw {
            let mut x = 0u64;
            for l in 0..GH_PER_WORD {
                if rng.int_n(3) == 0 {
                    continue; // an empty entry
                }
                let mut f = (fp + rng.uint64_n(7)).wrapping_sub(3) & ((1 << GH_FP_BITS) - 1);
                if f == fp && !exact {
                    f ^= 1;
                }
                x |= gh_entry(f, rng.uint64_n(GH_CNT_MAX + 1), rng.uint64()) << (l as u32 * GH_ENTRY_BITS);
            }
            if j % GH_WORDS == 0 && rng.int_n(2) == 0 {
                x &= !GH_ENTRY_MASK; // no floors in this bucket
            }
            st(&scan.words[j], x);
        }
        let ep = 10 + rng.uint64_n(100);
        let newest = (ep - 1) * scan.slice_len;
        let now = (newest + rng.uint64_n(3 * HORIZON + scan.slice_len)).wrapping_sub(2 * HORIZON);
        let mut until = now + rng.uint64_n(HORIZON);
        if rng.int_n(8) == 0 {
            until = now.wrapping_sub(1 + rng.uint64_n(HORIZON));
        }
        let has_floor = rng.int_n(4) > 0;
        let mut floored = 0u64; // floors counted, as this tree counts them
        if has_floor {
            floored = 1 + rng.uint64_n(5);
        }
        let window = 1 + rng.uint64_n(HORIZON);
        for j in 0..nw {
            st(&lp.words[j], ld(&scan.words[j]));
        }
        for g in [&scan, &lp] {
            st(&g.epoch, ep);
            st(&g.until, until);
            st(&g.floored, floored);
        }
        let (rs, oks) = scan.estimate(id, window, now);
        let (rl, okl) = lp.estimate(id, window, now);
        if rs != rl || oks != okl {
            fatalf!(
                t,
                "id {id:#x}, window {window}, now {now}, epoch {ep}, until {until}, hasFloor {has_floor}: scan {} {oks}, loop {} {okl}",
                gov_result(&rs),
                gov_result(&rl)
            );
        }
        if !cpu::gh_scan(scan.bucket(bases[0]), scan.bucket(bases[1]), fp * GH_LANES).0 {
            settled += 1;
            if okl {
                floors += 1;
            }
        }
    }
    logf!(t, "{n} reads: {settled} settled by the scan, {floors} of them by a live floor");
    if settled < n / 4 || floors < n / 50 {
        fatalf!(t, "the scan settled {settled} reads, {floors} by a floor: the fills missed its path");
    }
}

/// TestGhostWordsAligned: the overflow table's words start on a 64-byte
/// line at every size, so gh_scan's 16-byte loads are aligned.
#[test]
fn TestGhostWordsAligned() {
    let t = T::new("TestGhostWordsAligned");
    for bytes in [64u64, 1 << 20, 8 << 20] {
        let g = Ghost::new(bytes, 60_000, 2, 3);
        let p = std::ptr::from_ref(&g.words[0]) as usize;
        if p % 64 != 0 {
            fatalf!(t, "a {bytes}-byte overflow table's words start at {p:#x}, not on a 64-byte line");
        }
    }
}

/// TestGhostTableScan: a filter's overflow table reads with the scan where it
/// can (x86-64, not a race build) and never under ConstantTime, whose loads
/// must not depend on the key (TF_CT=1 makes every filter one).
#[test]
fn TestGhostTableScan() {
    let t = T::new("TestGhostTableScan");
    for ct in [Duration::ZERO, Duration::from_nanos(200)] {
        let f = match Filter::new(Config {
            capacity: 1024,
            horizon: Duration::from_secs(60),
            resolution: Duration::from_millis(1),
            constant_time: ct,
            ..Config::default()
        }) {
            Ok(f) => f,
            Err(e) => fatalf!(t, "{e}"),
        };
        let want = cpu::HAS_GH_SCAN && !crate::filter::RACE_BUILD && ct.is_zero() && !force_ct();
        let got = f.ghost_table().scan;
        if got != want {
            errorf!(t, "ConstantTime {ct:?}: scan {got}, want {want}");
        }
        f.close();
    }
}

/// gov_hex prints words as Go's %#x prints a []uint64: [0x7ff 0x7fe].
fn gov_hex(v: &[u64]) -> String {
    let s: Vec<String> = v.iter().map(|x| format!("{x:#x}")).collect();
    format!("[{}]", s.join(" "))
}

/// The epoch moves two slices on, and a live floor is raised to the new
/// slice, between the scan's loads of the epoch and of the words. Decoded
/// against the first epoch the new floor reads four slices old, dead; the
/// read must look again, since the floor counts 5 throughout.
#[test]
fn TestGhostScanAcrossEpoch() {
    let t = T::new("TestGhostScanAcrossEpoch");
    if !cpu::HAS_GH_SCAN {
        skip!(t, "no vector scan on this architecture");
    }
    const HORIZON: u64 = 10_000; // slices of 5,000 ticks
    const NOW: u64 = 20_100; // slice 4
    for choices in [1i64, 2] {
        let mut g = Ghost::new(4 * 64, HORIZON, choices, 3);
        g.scan = true;
        let g = Arc::new(g);
        let (bases, _, fp) = g.slot(1);
        g.add(2, 1, 10_500, false, 10_500); // slice 2
        g.raise_floor(bases[0], fp, 5, 2, 10_500, false);
        let (r, ok) = g.estimate(1, HORIZON, NOW);
        if !ok || r.upper != 5 {
            fatalf!(t, "choices {choices}: the floor reads {} before the epoch moves, want Upper 5", show(&r));
        }
        let ran = Arc::new(AtomicBool::new(false));
        let h = set_hook(&hooks::GHOST_SCANNING, {
            let (g, ran) = (g.clone(), ran.clone());
            move |()| {
                hooks::GHOST_SCANNING.clear();
                ran.store(true, SeqCst);
                g.add(3, 1, NOW - 50, false, NOW - 50);
                g.raise_floor(bases[0], fp, 5, 4, NOW - 50, false);
            }
        });
        let (r, ok) = g.estimate(1, HORIZON, NOW);
        drop(h);
        let ran = ran.load(SeqCst);
        if !ran || !ok || r.upper != 5 {
            errorf!(t, "choices {choices}: the floor reads {} across the epoch's move (hook ran: {ran}), want Upper 5", show(&r));
        }
    }
}
