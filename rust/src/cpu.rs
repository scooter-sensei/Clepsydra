//! The reference's `internal/cpu`: the 16-byte compare-and-swap of a slot's
//! two words (LOCK CMPXCHG16B, or arm64's CASPAL, after asking for it) and line
//! prefetches, with the reference's fallbacks on other architectures. `math/bits`' `Mul64` and
//! `Div64` are here too, over `u128`.

use std::sync::atomic::{AtomicU8, AtomicU64, Ordering};

/// 0: not probed yet; 1: no 16-byte CAS (or turned off); 2: CMPXCHG16B or CASPAL.
static HAS_CAS2: AtomicU8 = AtomicU8::new(0);

/// HasCAS2: the CPU has CMPXCHG16B (x86-64 since 2006, but the baseline
/// target doesn't promise it) or CASPAL (arm64 since Armv8.1, likewise). Without it realign, stamp, unpoint and demotion
/// hold word1, as on other architectures. The suite turns it off under
/// `TF_NOCAS2` (tests/check.rs, as the reference's cas2_test.go does):
/// the library itself reads no environment.
#[inline(always)]
pub(crate) fn has_cas2() -> bool {
    match HAS_CAS2.load(Ordering::Relaxed) {
        2 => true,
        1 => false,
        _ => probe(),
    }
}

#[cold]
fn probe() -> bool {
    let has = cpu_has_cas2();
    // From unprobed only: never over a value the suite set meanwhile.
    match HAS_CAS2.compare_exchange(0, if has { 2 } else { 1 }, Ordering::Relaxed, Ordering::Relaxed) {
        Ok(_) => has,
        Err(now) => now == 2,
    }
}

/// Tests: turn the 16-byte CAS off (or back on, where the CPU has it).
#[cfg(test)]
pub(crate) fn set_has_cas2(on: bool) {
    HAS_CAS2.store(if on && cpu_has_cas2() { 2 } else { 1 }, Ordering::Relaxed);
}

#[cfg(all(target_arch = "x86_64", not(miri)))]
fn cpu_has_cas2() -> bool {
    std::arch::is_x86_feature_detected!("cmpxchg16b")
}

#[cfg(all(target_arch = "aarch64", not(miri)))]
fn cpu_has_cas2() -> bool {
    std::arch::is_aarch64_feature_detected!("lse")
}

#[cfg(not(all(any(target_arch = "x86_64", target_arch = "aarch64"), not(miri))))]
fn cpu_has_cas2() -> bool {
    false
}

/// CAS2 swaps the two words at `p` (a slot: 16-byte aligned) from
/// `old0, old1` to `new0, new1` atomically, and reports whether it did. The
/// caller has checked `has_cas2`.
#[cfg(all(target_arch = "x86_64", not(miri)))]
#[inline(always)]
pub(crate) fn cas2(p: &[AtomicU64], old0: u64, old1: u64, new0: u64, new1: u64) -> bool {
    assert!(p.len() >= 2 && (p.as_ptr() as usize) % 16 == 0);
    let old = (u128::from(old1) << 64) | u128::from(old0);
    let new = (u128::from(new1) << 64) | u128::from(new0);
    // SAFETY: p is two adjacent, live AtomicU64 at a 16-byte aligned address
    // (checked above), which CMPXCHG16B reads and writes as one little-endian
    // 128-bit word: word0 is the low half. has_cas2 found the instruction by
    // CPUID before any call. Every other access to the two words is an atomic
    // 64-bit one: mixed-size atomics are outside Rust's memory model and
    // inside every x86-64 CPU's (as the reference's assembly, and the C++
    // port's, rely on).
    unsafe { cmpxchg16b(p.as_ptr().cast_mut().cast::<u128>(), old, new) == old }
}

/// LOCK CMPXCHG16B in assembly, as the reference's and the C++ port's: it
/// returns the 128-bit word it found at `dst` (equal to `old` when it stored
/// `new`). Not `core::arch`'s `cmpxchg16b`: Rust 1.85 to 1.98 inline that
/// intrinsic into callers compiled without CMPXCHG16B, where its 128-bit
/// `cmpxchg` becomes a call of `__atomic_compare_exchange_16`, which
/// toolchains' default libraries don't define (some releases inline it even
/// from a never-inlined wrapper compiled with the feature); and
/// ThreadSanitizer runs it as plain loads and stores under locks that an
/// 8-byte atomic on word1, or a relaxed one on word0, doesn't take (README,
/// Portability).
///
/// # Safety
/// `dst` is valid for reads and writes and 16-byte aligned, and the CPU has
/// CMPXCHG16B.
#[cfg(all(target_arch = "x86_64", not(miri)))]
#[inline(always)]
unsafe fn cmpxchg16b(dst: *mut u128, old: u128, new: u128) -> u128 {
    let (lo, hi): (u64, u64);
    // SAFETY: the caller's. CMPXCHG16B compares RDX:RAX with the 16 bytes at
    // dst, stores RCX:RBX there if they are equal and loads them into RDX:RAX
    // if not. RBX can't be named as an operand (LLVM reserves it), so the new
    // low word arrives in another register and trades places with RBX around
    // the instruction. The address is in RDI, by name: left to the compiler
    // (`reg`) it could be in RBX all the same, where the new low word had
    // replaced it by the time CMPXCHG16B read it. The asm reads and writes
    // memory and sets flags: no options but nostack.
    unsafe {
        core::arch::asm!(
            "xchg {new_lo}, rbx",
            "lock cmpxchg16b xmmword ptr [rdi]",
            "mov rbx, {new_lo}",
            new_lo = inout(reg) new as u64 => _,
            in("rdi") dst,
            in("rcx") (new >> 64) as u64,
            inout("rax") old as u64 => lo,
            inout("rdx") (old >> 64) as u64 => hi,
            options(nostack),
        );
    }
    (u128::from(hi) << 64) | u128::from(lo)
}

/// CAS2 by CASPAL, on arm64 with the Large System Extensions (Armv8.1).
#[cfg(all(target_arch = "aarch64", not(miri)))]
#[inline(always)]
pub(crate) fn cas2(p: &[AtomicU64], old0: u64, old1: u64, new0: u64, new1: u64) -> bool {
    assert!(p.len() >= 2 && (p.as_ptr() as usize) % 16 == 0);
    let (f0, f1): (u64, u64);
    // SAFETY: p is two adjacent, live AtomicU64 at a 16-byte aligned address
    // (checked above), and has_cas2 found the instruction before any call.
    // CASPAL compares X2, X3 with the 16 bytes at X0, stores X4, X5 there if
    // they are equal, and loads what it found into X2, X3: one atomic access,
    // a load-acquire and, if it swaps, a store-release, as a SeqCst CAS of
    // 8 bytes is there. Every other access to the two words is an atomic
    // 64-bit one: mixed-size atomics are outside Rust's memory model and
    // inside the Arm architecture's. Written out, since the baseline target's
    // assembler refuses the mnemonic. It sets no flags and uses no stack.
    unsafe {
        core::arch::asm!(
            ".inst 0x4862fc04", // caspal x2, x3, x4, x5, [x0]
            in("x0") p.as_ptr(),
            inout("x2") old0 => f0,
            inout("x3") old1 => f1,
            in("x4") new0,
            in("x5") new1,
            options(nostack, preserves_flags),
        );
    }
    f0 == old0 && f1 == old1
}

#[cfg(not(all(any(target_arch = "x86_64", target_arch = "aarch64"), not(miri))))]
pub(crate) fn cas2(_p: &[AtomicU64], _old0: u64, _old1: u64, _new0: u64, _new1: u64) -> bool {
    unreachable!("cas2 without a 16-byte CAS")
}

/// Prefetch the cache line of `w` (PREFETCHT0; PRFM PLDL1KEEP on arm64; a
/// load elsewhere, as the reference's fallback).
#[inline(always)]
pub(crate) fn prefetch(w: &AtomicU64) {
    #[cfg(all(target_arch = "x86_64", not(miri)))]
    {
        use core::arch::x86_64::{_MM_HINT_T0, _mm_prefetch};
        // SAFETY: a prefetch reads nothing and faults on nothing; the address
        // is a live reference's.
        #[allow(unused_unsafe, reason = "_mm_prefetch is an unsafe function at the declared minimum (1.85), a safe one in later releases")]
        unsafe {
            _mm_prefetch::<_MM_HINT_T0>(std::ptr::from_ref(w).cast::<i8>());
        };
    }
    #[cfg(all(target_arch = "aarch64", not(miri)))]
    {
        // SAFETY: PRFM is a hint: it reads nothing and faults on nothing.
        unsafe {
            core::arch::asm!("prfm pldl1keep, [{p}]", p = in(reg) std::ptr::from_ref(w), options(nostack, preserves_flags, readonly));
        }
    }
    #[cfg(not(any(all(target_arch = "x86_64", not(miri)), all(target_arch = "aarch64", not(miri)))))]
    {
        let _ = w.load(Ordering::SeqCst);
    }
}

/// PrefetchLines prefetches line `l` (64 bytes: 8 words) of `words` for every
/// `l` in `lines`.
#[inline]
pub(crate) fn prefetch_lines(words: &[AtomicU64], lines: &[u64]) {
    for &l in lines {
        prefetch(&words[(l * 8) as usize]);
    }
}

/// `bits.Mul64`'s high word: floor(a * b / 2^64).
#[inline(always)]
pub(crate) fn mul_hi(a: u64, b: u64) -> u64 {
    ((u128::from(a) * u128::from(b)) >> 64) as u64
}

/// `bits.Mul64`: (hi, lo) of a * b.
#[inline(always)]
pub(crate) fn mul64(a: u64, b: u64) -> (u64, u64) {
    let p = u128::from(a) * u128::from(b);
    ((p >> 64) as u64, p as u64)
}

/// `bits.Div64`'s quotient of (hi, lo) / y; panics, as Go, if it doesn't fit
/// (y <= hi).
#[inline(always)]
pub(crate) fn div64(hi: u64, lo: u64, y: u64) -> u64 {
    assert!(y > hi, "integer overflow");
    (((u128::from(hi) << 64) | u128::from(lo)) / u128::from(y)) as u64
}

/// HAS_GH_SCAN reports gh_scan, the overflow table's vector match: it needs
/// only SSE2, which every x86-64 CPU has (Go's cpu.HasGhScan).
pub(crate) const HAS_GH_SCAN: bool = cfg!(target_arch = "x86_64");

// gh_match leaves in x each lane's bit 20 set if the lane's fingerprint may
// equal the pattern's (xmm0), for the lanes h selects: y = (x^pat)&FM, then
// (y-L) &^ y & h (FM in xmm8, L in xmm9). A lane of y that is zero always
// sets its bit; one that isn't sets it only when a zero lane below it
// borrowed. Go's MATCH.
#[cfg(target_arch = "x86_64")]
macro_rules! gh_match {
    ($x:literal, $h:literal) => {
        concat!(
            "pxor ",
            $x,
            ", xmm0\n",
            "pand ",
            $x,
            ", xmm8\n",
            "movdqa xmm14, ",
            $x,
            "\n",
            "psubq xmm14, xmm9\n",
            "pandn ",
            $x,
            ", xmm14\n",
            "pand ",
            $x,
            ", ",
            $h,
            "\n",
        )
    };
}

/// gh_scan reports whether any entry of the overflow table's buckets a and b
/// (each a bucket's 8 words, 64-byte aligned; the same bucket twice for one)
/// may hold the fingerprint whose three lanes are pat. It never misses one
/// that does; a near match can also report true. It loads each bucket's
/// entries (words 1-7) before the floors' words (a bucket's word 0), and
/// returns those: wa for a, wb for b. Go's cpu.GhScan (ghscan_amd64.s),
/// lane for lane: three 21-bit lanes at bits 0, 21 and 42, each an entry
/// whose fingerprint is its bits 7-20; lane 0 of word 0 holds the floors and
/// is never a match.
///
/// Returns (hit, wa, wb).
#[cfg(target_arch = "x86_64")]
pub(crate) fn gh_scan(a: &[AtomicU64; 8], b: &[AtomicU64; 8], pat: u64) -> (bool, u64, u64) {
    let (hit, wa, wb): (u64, u64, u64);
    // SAFETY: a and b are whole buckets of the overflow table, 8 words on a
    // 64-byte line (AlignedWords; TestGhostWordsAligned), so the 16-byte
    // loads at offsets 16, 32 and 48 are aligned and every load is in
    // bounds. The block only loads memory and writes the registers it names;
    // SSE2 is part of x86-64. Its loads are plain, as Go's are: x86-64 keeps
    // loads in order with other loads, so the floors' words, loaded last, are
    // no older than the entries (the reason they are last).
    unsafe {
        core::arch::asm!(
            "movq xmm0, {pat}",
            "punpcklqdq xmm0, xmm0",
            "movq xmm8, {fm}",
            "punpcklqdq xmm8, xmm8",
            "movq xmm9, {l}",
            "punpcklqdq xmm9, xmm9",
            "movq xmm10, {h}",
            "punpcklqdq xmm10, xmm10",
            "movq xmm11, {h0}",
            "punpcklqdq xmm11, xmm11",
            // Each bucket's entries: words 2-7 (aligned 16-byte loads), then word 1.
            "movdqa xmm1, [{a} + 16]",
            "movdqa xmm2, [{a} + 32]",
            "movdqa xmm3, [{a} + 48]",
            "movq xmm7, [{a} + 8]",
            "movdqa xmm4, [{b} + 16]",
            "movdqa xmm5, [{b} + 32]",
            "movdqa xmm6, [{b} + 48]",
            "movq xmm12, [{b} + 8]",
            "punpcklqdq xmm7, xmm12",
            // The floors' words last: an add that pushes a history out raises
            // the floor before it overwrites the entry, so a read that loads
            // the entry first finds the history in one or the other.
            "mov {wa}, [{a}]",
            "mov {wb}, [{b}]",
            "movq xmm12, {wa}",
            "movq xmm13, {wb}",
            "punpcklqdq xmm12, xmm13",
            gh_match!("xmm1", "xmm10"),
            gh_match!("xmm2", "xmm10"),
            gh_match!("xmm3", "xmm10"),
            gh_match!("xmm4", "xmm10"),
            gh_match!("xmm5", "xmm10"),
            gh_match!("xmm6", "xmm10"),
            gh_match!("xmm7", "xmm10"),
            gh_match!("xmm12", "xmm11"),
            "por xmm1, xmm2",
            "por xmm1, xmm3",
            "por xmm1, xmm4",
            "por xmm1, xmm5",
            "por xmm1, xmm6",
            "por xmm1, xmm7",
            "por xmm1, xmm12",
            "pshufd xmm2, xmm1, 0x4e",
            "por xmm1, xmm2",
            "movq {hit}, xmm1",
            a = in(reg) a.as_ptr(),
            b = in(reg) b.as_ptr(),
            pat = in(reg) pat,
            fm = in(reg) 0x7ffe_03ff_f01f_ff80u64, // each lane's fingerprint bits
            l = in(reg) 0x0002_0000_1000_0080u64,  // each lane's bit 7
            h = in(reg) 0x4000_0200_0010_0000u64,  // each lane's bit 20
            h0 = in(reg) 0x4000_0200_0000_0000u64, // lanes 1 and 2: lane 0 of word 0 holds the floors
            wa = out(reg) wa,
            wb = out(reg) wb,
            hit = lateout(reg) hit,
            out("xmm0") _, out("xmm1") _, out("xmm2") _, out("xmm3") _, out("xmm4") _,
            out("xmm5") _, out("xmm6") _, out("xmm7") _, out("xmm8") _, out("xmm9") _,
            out("xmm10") _, out("xmm11") _, out("xmm12") _, out("xmm13") _, out("xmm14") _,
            options(nostack, readonly, preserves_flags),
        );
    }
    (hit != 0, wa, wb)
}

/// gh_scan is not available here: callers test HAS_GH_SCAN first.
#[cfg(not(target_arch = "x86_64"))]
pub(crate) fn gh_scan(_a: &[AtomicU64; 8], _b: &[AtomicU64; 8], _pat: u64) -> (bool, u64, u64) {
    panic!("cpu: gh_scan without x86-64")
}
