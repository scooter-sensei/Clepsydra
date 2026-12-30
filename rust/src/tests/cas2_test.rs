//! cas2_test.go (realignModes is in helpers.rs; the suite's TF_NOCAS2
//! switch in check.rs).

use std::sync::atomic::{AtomicU64, Ordering::SeqCst};
use std::thread;

use super::check::*;
use super::helpers::*;
use crate::cpu;
use crate::hot::is_hot;
use crate::register::REG_MASK;
use crate::slots::*;

#[test]
fn TestCAS2() {
    let t = T::new("TestCAS2");
    if !cpu::has_cas2() {
        skip!(t, "no 16-byte CAS, or TF_NOCAS2");
    }
    let f = new_minute_filter(1000);
    let p = &f.words[2..4]; // a slot: 16-byte aligned
    st(&f.words[2], 10);
    st(&f.words[3], 20);
    for (old0, old1, want_ok) in [(11u64, 20u64, false), (10, 21, false), (10, 20, true)] {
        let (w0, w1) = (ld(&f.words[2]), ld(&f.words[3]));
        let ok = cpu::cas2(p, old0, old1, 30, 40);
        if ok != want_ok {
            fatalf!(t, "cas2 from {old0}, {old1} over {w0}, {w1}: {ok}");
        }
        let want = if want_ok { [30, 40] } else { [w0, w1] };
        if [ld(&f.words[2]), ld(&f.words[3])] != want || ld(&f.words[1]) != 0 || ld(&f.words[4]) != 0 {
            let words: Vec<u64> = f.words[..5].iter().map(ld).collect();
            fatalf!(t, "after cas2 from {old0}, {old1}: words {}", gov(&words));
        }
    }
}

/// TestCAS2Atomic: threads swap both words of one slot, each up by one, while
/// another adds to word1 alone and a last one to word0. No step is lost, so a
/// swap that succeeds compared both words and wrote both at once, against
/// other swaps and against 8-byte atomics on either word.
#[test]
fn TestCAS2Atomic() {
    let t = T::new("TestCAS2Atomic");
    if !cpu::has_cas2() {
        skip!(t, "no 16-byte CAS, or TF_NOCAS2");
    }
    let f = new_minute_filter(1000);
    let p = &f.words[2..4];
    const SWAPPERS: u64 = 3;
    const EACH: u64 = 20_000;
    thread::scope(|s| {
        for g in 0..SWAPPERS + 2 {
            s.spawn(move || {
                let mut n = 0;
                while n < EACH {
                    let done = if g == SWAPPERS {
                        p[0].fetch_add(1, SeqCst);
                        true
                    } else if g == SWAPPERS + 1 {
                        let w = ld(&p[1]);
                        p[1].compare_exchange(w, w + 1, SeqCst, SeqCst).is_ok()
                    } else {
                        let (w0, w1) = (ld(&p[0]), ld(&p[1]));
                        cpu::cas2(p, w0, w1, w0 + 1, w1 + 1)
                    };
                    n += u64::from(done);
                }
            });
        }
    });
    const WANT: u64 = (SWAPPERS + 1) * EACH;
    let words: Vec<u64> = f.words[1..5].iter().map(ld).collect();
    if words != [0, WANT, WANT, 0] {
        fatalf!(t, "words {}, want 0 {WANT} {WANT} 0", gov(&words));
    }
}

#[inline(never)]
fn next(n: u64) -> u64 {
    std::hint::black_box(n) + 1
}

/// The slot p, holding 2, 2, from there to 3, 4.
#[inline(never)]
fn cas2_between_calls(p: &[AtomicU64]) -> bool {
    let a = next(1);
    let ok = cpu::cas2(p, a, a, a + 1, a + 2);
    ok && next(ld(&p[0])) == a + 2 && ld(&p[1]) == a + 2
}

/// The slot p, holding 2, 2, up by one in both words eight times.
#[inline(never)]
fn cas2_in_a_loop(p: &[AtomicU64]) -> bool {
    let mut a = next(1);
    for _ in 0..8 {
        if !cpu::cas2(p, a, a, a + 1, a + 1) {
            return false;
        }
        a = next(a);
    }
    ld(&p[0]) == a && ld(&p[1]) == a
}

/// Not in the reference, whose assembly names its registers. cas2 is inlined,
/// and here its caller needs the slot's address again after a call, so the
/// compiler keeps the address in a register that calls preserve: RBX, where
/// the asm puts the new low word. With the address in a register of the
/// compiler's choice, both functions crashed (Rust 1.85 and 1.99.1, optimized).
#[test]
fn TestCAS2AddressAcrossCalls() {
    let t = T::new("TestCAS2AddressAcrossCalls");
    if !cpu::has_cas2() {
        skip!(t, "no 16-byte CAS, or TF_NOCAS2");
    }
    let f = new_minute_filter(1000);
    for looped in [false, true] {
        st(&f.words[2], 2);
        st(&f.words[3], 2);
        let p = &f.words[2..4];
        let ok = if looped { cas2_in_a_loop(p) } else { cas2_between_calls(p) };
        if !ok || ld(&f.words[1]) != 0 || ld(&f.words[4]) != 0 {
            let words: Vec<u64> = f.words[..5].iter().map(ld).collect();
            fatalf!(t, "looped {looped}: cas2 {ok}, words {}", gov(&words));
        }
    }
}

/// TestRealignCAS2 (claims A33): K's register is full and its next touch is
/// 10 units on, so realign's advance spills and K is promoted. The entry is
/// published with both words by one CAS, with no move counted; if word0 moved
/// since realign read it, the slot is left as it was and the entry closed
/// again.
#[test]
fn TestRealignCAS2() {
    let t = T::new("TestRealignCAS2");
    if !cpu::has_cas2() {
        skip!(t, "no 16-byte CAS, or TF_NOCAS2");
    }
    for moved in [false, true] {
        let f = new_minute_filter(1000);
        const TG: u64 = 0x321;
        let k = key_at(&f, 7, two_line_fps(&f, 7, 0x6600, 1)[0], TG);
        f.touch_at(k, 0, SWEEP_T0);
        let sl = slots_of(&f, k);
        if sl.len() != 1 {
            fatalf!(t, "setup: K in {}", gov(&sl));
        }
        let i = sl[0];
        let full = (TG << TAG_SHIFT) | (((f.unit_of(SWEEP_T0) as u64) & ONSET_MASK) << ONSET_SHIFT) | REG_MASK; // every bucket full
        st(f.w(i + 1), full);
        let w0 = ld(f.w(i));
        if moved {
            // a touch of K at the next tick, after realign's read
            st(f.w(i), w0 + 1);
        }
        let m = f.move_of(TG);
        let begun = m.begun.load(SeqCst);
        let (w1, over, ok) = f.realign2(i, w0, full, TG, SWEEP_T0 + 10 * f.unit);
        let (n0, n1) = (ld(f.w(i)), ld(f.w(i + 1)));
        if m.begun.load(SeqCst) != begun {
            fatalf!(t, "moved {moved}: realign2 counted a move");
        } else if moved && (ok || n0 != w0 + 1 || n1 != full || f.hot_in_use() != 0 || f.promoted() != 0) {
            fatalf!(t, "moved: ok {ok}, words {n0:#x} {n1:#x}, hot in use {}, promoted {}", f.hot_in_use(), f.promoted());
        } else if !moved
            && (!ok
                || over
                || !is_hot(w1)
                || n1 != w1
                || n0 != ((w0 & !TS_MASK) | (SWEEP_T0 + 10 * f.unit))
                || f.hot_in_use() != 1
                || f.promoted() != 1)
        {
            fatalf!(t, "ok {ok}, over {over}, w1 {w1:#x}, words {n0:#x} {n1:#x}, hot in use {}, promoted {}", f.hot_in_use(), f.promoted());
        }
    }
}
