//! linebits_test.go (lab/tp-2026-12, S5): the full-line bits; and the port's
//! own TestLineBitsRefusedRestore.

use std::sync::Arc;
use std::sync::atomic::AtomicI64;
use std::sync::atomic::Ordering::SeqCst;
use std::time::Duration;

use super::check::*;
use super::gorand::Rand;
use super::helpers::*;
use crate::hooks;
use crate::slots::*;
use crate::{Config, Filter, Result};

/// fullLine fills line's slots with entries last touched at last (made-up
/// fingerprints and tags, one event each) and returns its first word index.
pub(super) fn full_line(f: &Filter, line: u64, last: u64) -> isize {
    let base = (line * WORDS_PER_LINE) as isize;
    let mut s = 0;
    while s < WORDS_PER_LINE as isize {
        st(f.w(base + s), ((s as u64 + 1) << 48) | last);
        st(f.w(base + s + 1), ((s as u64 + 1) << TAG_SHIFT) | 1);
        s += 2;
    }
    base
}

fn new_minute(t: &T, capacity: i64, ct: Duration) -> Filter {
    match Filter::new(Config { capacity, horizon: MINUTE, resolution: ms(1), constant_time: ct, ..Config::default() }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    }
}

fn line_bits_filter(t: &T) -> Filter {
    let f = new_minute(t, 4096, Duration::ZERO);
    f.line_bits_for();
    f
}

/// A snapshot of f written and read back into it.
fn round_trip(t: &T, f: &Filter) {
    let mut buf: Vec<u8> = Vec::new();
    if let Err(e) = f.write_to(&mut buf) {
        fatalf!(t, "{e}");
    }
    if let Err(e) = f.read_from(&buf[..]) {
        fatalf!(t, "{e}");
    }
}

/// TestLineBitsCleared: a line's full bit, set for quarter q, goes whenever a
/// slot of the line comes to free before q ends, whatever the clock of the
/// caller that frees it: an install of an entry older than that, an
/// abandoned copy, the sweep of a caller a horizon ahead. A restored snapshot
/// drops the bits. A set the line doesn't bear out takes nothing, and a set
/// at an older quarter leaves a word that holds a newer one.
#[test]
fn TestLineBitsCleared() {
    let t = T::new("TestLineBitsCleared");
    const TK: u64 = 10_000_000;
    let full = |t: &T| -> (Filter, u64, isize, u64) {
        let f = line_bits_filter(t);
        let line = 37 % f.lines;
        let base = full_line(&f, line, TK);
        let q = f.line_quarter(TK);
        f.line_set_full(line, q);
        if !f.line_is_full(line, q) {
            fatalf!(t, "the bit didn't hold for a line full past the quarter's end");
        }
        (f, line, base, q)
    };
    {
        // older install
        let (f, line, base, q) = full(&t);
        let old = f.line_end(q) - f.horizon - 1; // frees one tick before the quarter ends
        let (w0, w1) = (ld(f.w(base + 2)), ld(f.w(base + 3)));
        if !f.install(base + 2, w0, w1, (w0 & !TS_MASK) | old, w1) {
            fatalf!(t, "older install: the install failed");
        }
        if f.line_is_full(line, q) {
            fatalf!(t, "older install: the bit holds after an entry freeing before the quarter's end went in");
        }
    }
    {
        // newer install
        let (f, line, base, q) = full(&t);
        let (w0, w1) = (ld(f.w(base + 2)), ld(f.w(base + 3)));
        if !f.install(base + 2, w0, w1, (w0 & !TS_MASK) | (TK + 1), w1) {
            fatalf!(t, "newer install: the install failed");
        }
        if !f.line_is_full(line, q) {
            fatalf!(t, "newer install: the bit went after an entry freeing later went in");
        }
    }
    {
        // abandoned copy
        let (f, line, base, q) = full(&t);
        f.abandon(base + 4);
        if f.line_is_full(line, q) {
            fatalf!(t, "abandoned copy: the bit holds after a copy in the line was abandoned");
        }
    }
    {
        // sweep ahead
        let (f, line, base, q) = full(&t);
        f.sweep_line(line, TK + f.horizon + 1);
        if ld(f.w(base)) != 0 {
            fatalf!(t, "sweep ahead: the sweep emptied nothing");
        }
        if f.line_is_full(line, q) {
            fatalf!(t, "sweep ahead: the bit holds after a sweep a horizon ahead emptied the line");
        }
    }
    if force_ct() || force_bg() {
        logf!(t, "--- SKIP: TestLineBitsCleared/restore: snapshots of ConstantTime and Background filters are not supported");
    } else {
        let (f, _, _, _) = full(&t);
        round_trip(&t, &f);
        if f.line_live.load(SeqCst) {
            fatalf!(t, "restore: a restored filter kept its line bits");
        }
    }
    {
        // set on a slot freeing early
        let f = line_bits_filter(&t);
        let line = 38 % f.lines;
        let base = full_line(&f, line, TK);
        let q = f.line_quarter(TK);
        st(f.w(base + 6), (ld(f.w(base + 6)) & !TS_MASK) | (f.line_end(q) - f.horizon - 1));
        f.line_set_full(line, q);
        if f.line_is_full(line, q) {
            fatalf!(t, "set on a slot freeing early: the bit holds for a line with a slot freeing before the quarter's end");
        }
        st(f.w(base + 6), 0);
        st(f.w(base + 7), 0);
        f.line_set_full(line, q);
        if f.line_is_full(line, q) {
            fatalf!(t, "set on a slot freeing early: the bit holds for a line with a free slot");
        }
    }
    {
        // older quarter
        let (f, line, _, q) = full(&t);
        let other = line ^ 1; // the same word
        full_line(&f, other, TK);
        f.line_set_full(other, q - 1);
        if !f.line_is_full(line, q) || f.line_is_full(other, q - 1) {
            fatalf!(t, "older quarter: a set at an older quarter restamped the word");
        }
    }
}

/// TestLineBitsLongIdle: a bit set at quarter q reads as not full 64
/// horizons later, and 64 horizons before its quarter's stamp comes round
/// again.
#[test]
fn TestLineBitsLongIdle() {
    let t = T::new("TestLineBitsLongIdle");
    let f = line_bits_filter(&t);
    const TK: u64 = 10_000_000;
    let line = 39 % f.lines;
    full_line(&f, line, TK);
    let q = f.line_quarter(TK);
    f.line_set_full(line, q);
    if !f.line_is_full(line, q) {
        fatalf!(t, "the bit didn't hold");
    }
    for later in [q + 4 * 64, q + (1 << 32) - 4 * 64] {
        if f.line_is_full(line, later) {
            fatalf!(t, "the bit set at quarter {q} holds at {later}");
        }
    }
}

/// A mode: its name, the config's change, Background.
type Mode = (&'static str, Option<fn(&mut Config)>, bool);

/// TestLineBitsMatchSearch: a filter with the line bits and its twin without
/// them (NO_LINE_BITS around each of the twin's calls) answer every call
/// alike and end with the same words and counters, under floods of 4-16x
/// the table that keep the search busy, with clocks lagging up to two units,
/// in plain, Background (the placer run by hand, whose searches run at a
/// waiting key's last touch) and SpillMin 1 modes, and outside Background a
/// snapshot read back into each mid-run. Searches skip lines by their bits.
#[test]
fn TestLineBitsMatchSearch() {
    let t = T::new("TestLineBitsMatchSearch");
    let modes: [Mode; 3] = [("plain", None, false), ("background", None, true), ("spill1", Some(|c| c.spill_min = 1), false)];
    let ops = if short() { 60_000 } else { 300_000 };
    for (mi, &(name, change, bg)) in modes.iter().enumerate() {
        let test = format!("TestLineBitsMatchSearch/{name}");
        let mut cfg = Config { capacity: 1024, horizon: MINUTE, resolution: ms(1), ..Config::default() };
        if let Some(ch) = change {
            ch(&mut cfg);
        }
        let bg = bg || force_bg(); // TF_BG=1: every filter Background, placed by hand so the twins stay in step
        let mk = || match Filter::with(cfg.clone(), |c| {
            if bg {
                c.bg = true;
                c.bg_manual = true;
            }
        }) {
            Ok(f) => f,
            Err(e) => fatalf!(t, "{e}"),
        };
        let (a, b) = (mk(), mk());
        let mut rng = Rand::new(mi as u64, 11);
        let salt = rng.uint64();
        let flood = (4u64 << rng.int_n(3)) * cfg.capacity as u64;
        let per_op = 1.max(a.horizon / flood); // ticks per call: the flood's keys over a horizon
        let mut now = 1u64;
        let skips = Arc::new(AtomicI64::new(0));
        let _hook = {
            let skips = skips.clone();
            set_hook(&hooks::LINE_SKIP, move |()| {
                skips.fetch_add(1, SeqCst);
            })
        };
        for n in 0..ops {
            let h = mix64(salt ^ rng.uint64_n(flood));
            now += rng.uint64_n(2 * per_op);
            let mut at = now;
            if rng.int_n(8) == 0 {
                at = now - (now - 1).min(rng.uint64_n(2 * a.unit));
            }
            let w = 1 + rng.uint64_n(a.horizon);
            let op = rng.int_n(4);
            let call = |f: &Filter| -> Result {
                if op == 0 {
                    return Result { seen: f.check_and_touch_at(h, w, at), ..Result::default() };
                }
                f.touch_at(h, w, at)
            };
            let ra = call(&a);
            hooks::NO_LINE_BITS.store(true, SeqCst);
            let rb = call(&b);
            hooks::NO_LINE_BITS.store(false, SeqCst);
            if ra != rb {
                fatalf!(t, "{test}: call {n} on {h:#x} at {at} (newest {now}): with the line bits {}, without {}", gov_result(&ra), gov_result(&rb));
            }
            if bg && rng.int_n(16) == 0 {
                a.place_next(a.room.get(), 0);
                hooks::NO_LINE_BITS.store(true, SeqCst);
                b.place_next(b.room.get(), 0);
                hooks::NO_LINE_BITS.store(false, SeqCst);
            }
            if n == ops / 2 && !bg && !force_ct() {
                // Background and ConstantTime filters take no snapshots
                round_trip(&t, &a);
                round_trip(&t, &b);
            }
        }
        let nw = a.words.len();
        if nw != b.words.len() || (0..nw).any(|j| ld(&a.words[j]) != ld(&b.words[j])) {
            fatalf!(t, "{test}: the tables differ");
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
        let skips = skips.load(SeqCst);
        logf!(t, "{test}: flood {flood} keys, {ops} calls: {skips} lines skipped, {} evictions", a.evictions());
        if force_ct() && skips != 0 {
            fatalf!(t, "{test}: ConstantTime: {skips} lines skipped"); // TF_CT=1: every filter ConstantTime, which makes no line bits
        }
        if !force_ct() && skips == 0 {
            fatalf!(t, "{test}: no search skipped a line");
        }
        a.close();
        b.close();
    }
}

/// TestLineBitsBytes: the bits count in bytes() once they are made. (Go's
/// tpnolinebytes build, a lab switch, stays in Go.)
#[test]
fn TestLineBitsBytes() {
    let t = T::new("TestLineBitsBytes");
    let f = new_minute(&t, 1024, Duration::ZERO);
    let before = f.bytes();
    let n = f.line_bits_for().len();
    let want = before + 8 * n as i64;
    if f.bytes() != want {
        fatalf!(t, "Bytes {} with {n} words of line bits, want {want}", f.bytes());
    }
    if n as u64 != f.lines.div_ceil(32) {
        fatalf!(t, "{n} words of line bits for {} lines", f.lines);
    }
    f.close();
}

/// TestLineBitsOffUnderConstantTime: a ConstantTime filter neither makes nor
/// reads the full-line bits, evicting or not: its search stays today's.
#[test]
fn TestLineBitsOffUnderConstantTime() {
    let t = T::new("TestLineBitsOffUnderConstantTime");
    let f = new_minute(&t, 4096, Duration::from_micros(1));
    let skips = Arc::new(AtomicI64::new(0));
    let _hook = {
        let skips = skips.clone();
        set_hook(&hooks::LINE_SKIP, move |()| {
            skips.fetch_add(1, SeqCst);
        })
    };
    for i in 0..(f.slots() * 3) as u64 {
        f.touch_at(mix64(i), 0, 1);
    }
    if f.evictions() == 0 {
        fatalf!(t, "no evictions: the test exercises nothing");
    }
    let skips = skips.load(SeqCst);
    if f.line_live.load(SeqCst) || f.line_bits.get().is_some() || skips != 0 {
        fatalf!(t, "ConstantTime: line bits made {}, {skips} lines skipped; want none", f.line_bits.get().is_some());
    }
    f.close();
}

/// TestLineBitsOnFirstEviction: the bits come with a filter's first
/// eviction, not its first search: a filter that searches but never evicts
/// has none.
#[test]
fn TestLineBitsOnFirstEviction() {
    let t = T::new("TestLineBitsOnFirstEviction");
    if force_ct() || force_bg() {
        skip!(t, "ConstantTime makes no line bits; Background evicts in its own thread");
    }
    let f = new_minute(&t, 4096, Duration::ZERO);
    for i in 0..(f.slots() * 85 / 100) as u64 {
        f.touch_at(mix64(i), 0, 1);
    }
    if f.relocations() == 0 || f.evictions() != 0 {
        fatalf!(t, "at 85% load: {} relocations, {} evictions; want some and none", f.relocations(), f.evictions());
    }
    if f.line_live.load(SeqCst) {
        fatalf!(t, "line bits made before the first eviction");
    }
    let mut i = 1u64 << 40;
    while f.evictions() == 0 {
        f.touch_at(mix64(i), 0, 1);
        i += 1;
    }
    if !f.line_live.load(SeqCst) {
        fatalf!(t, "no line bits after the first eviction");
    }
    f.close();
}

/// TestLineBitsRefusedRestore (the port's own): a restore that snap_sane
/// refuses, after the table's words went in, into a filter that has evicted
/// leaves no line bits (line_live false, bytes() without them, the words
/// zeroed), as Go's ReadFrom leaves its pointer nil before it stores the
/// words. The stream is a filter's own snapshot whose table section carries
/// a hot pointer past any hot table, resealed.
#[test]
fn TestLineBitsRefusedRestore() {
    let t = T::new("TestLineBitsRefusedRestore");
    if force_ct() || force_bg() {
        skip!(t, "snapshots of ConstantTime and Background filters are not supported");
    }
    let src = new_minute(&t, 1024, Duration::ZERO);
    for i in 0..100u64 {
        src.touch_at(mix64(i), 0, 1);
    }
    let mut snap: Vec<u8> = Vec::new();
    if let Err(e) = src.write_to(&mut snap) {
        fatalf!(t, "{e}");
    }
    let ends = super::snapshot_test::section_ends(&snap);
    if ends.len() < 2 {
        fatalf!(t, "found {} sections", ends.len());
    }
    // the table's first word1 a hot pointer past the hot entries; section 1 resealed
    let wild = crate::hot::HOT_IDX_MASK << crate::hot::HOT_IDX_SHIFT;
    let at = ends[0] + 8;
    snap[at..at + 8].copy_from_slice(&wild.to_le_bytes());
    let end = ends[1] - 8;
    let check = u64::from(super::snapshot_test::crc32c_of(&snap[ends[0]..end])) | (1u64 << 32);
    snap[end..end + 8].copy_from_slice(&check.to_le_bytes());

    let f = new_minute(&t, 1024, Duration::ZERO);
    let mut i = 1u64 << 40;
    while f.evictions() == 0 {
        f.touch_at(mix64(i), 0, 1);
        i += 1;
    }
    if !f.line_live.load(SeqCst) {
        fatalf!(t, "no line bits after the first eviction");
    }
    let with = f.bytes();
    let n = f.line_bits.get().map_or(0, |b| b.len()) as i64;
    match f.read_from(&snap[..]) {
        Ok(_) => fatalf!(t, "the restore of a wild hot pointer was taken"),
        Err(e) => logf!(t, "refused: {e}"),
    }
    let zero = f.line_bits.get().is_none_or(|b| b.iter().all(|w| ld(w) == 0));
    if f.line_live.load(SeqCst) || !zero || f.bytes() != with - 8 * n {
        fatalf!(
            t,
            "after a refused restore: line bits live {}, zeroed {zero}, {} bytes, want {} (without the {n} words)",
            f.line_live.load(SeqCst),
            f.bytes(),
            with - 8 * n
        );
    }
    src.close();
    f.close();
}

/// Of the quarters with a 32-bit stamp, the one nearest to a tick's, on both
/// sides of each multiple of 2^32.
#[test]
fn TestQuarterNear() {
    let t = T::new("TestQuarterNear");
    let f = new_minute(&t, 1000, Duration::ZERO);
    let per = f.line_end(0); // ticks in a quarter
    for qt in [0u64, 1, (1 << 31) - 1, 1 << 31, (1 << 32) - 1, 1 << 32, (1 << 32) + 1, (3 << 32) - 1, 3 << 32, (3 << 32) + 5] {
        for d in [0i64, 1, 2, 1000, (1 << 31) - 1] {
            for q in [qt as i64 + d, qt as i64 - d] {
                if q < 0 {
                    continue;
                }
                let got = f.quarter_near(q as u64 & ((1 << 32) - 1), qt * per);
                if got != q as u64 {
                    errorf!(t, "at quarter {qt}, stamp of quarter {q} read as {got}");
                }
            }
        }
    }
}
