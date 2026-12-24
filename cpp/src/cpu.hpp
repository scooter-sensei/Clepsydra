// The filter's platform-specific primitives (go/internal/cpu): a 16-byte
// compare-and-swap and line prefetches, as instructions where the
// architecture has them and plain C++ elsewhere.
#pragma once

#include <atomic>
#include <cstdint>
#include <cstdlib>

#include "bits.hpp"  // u128

#if defined(_MSC_VER) && !defined(__clang__)
#include <intrin.h>
#elif defined(__x86_64__)
#include <cpuid.h>
#elif defined(__aarch64__) && defined(__linux__) && !defined(__ARM_FEATURE_ATOMICS)
#include <sys/auxv.h>
#endif

// CASPAL (Armv8.1's Large System Extensions), where the target promises it
// (Apple M1 and later, -march=armv8.1-a) or Linux can be asked for it.
#if defined(__aarch64__) && (defined(__ARM_FEATURE_ATOMICS) || defined(__linux__))
#define CLEPSYDRA_CASPAL 1
#endif

namespace clepsydra::detail::cpu {

// cpuHasCAS2 reports CMPXCHG16B (CPUID leaf 1, ECX bit 13) or CASPAL (Linux:
// HWCAP_ATOMICS, which speaks for every core), as the reference probes them:
// neither architecture's baseline promises the instruction.
inline bool cpuHasCAS2() noexcept {
#if defined(_MSC_VER) && !defined(__clang__) && defined(_M_X64)
  int r[4];
  __cpuid(r, 1);
  return (r[2] >> 13) & 1;
#elif defined(__x86_64__)
  unsigned a = 0, b = 0, c = 0, d = 0;
  if (!__get_cpuid(1, &a, &b, &c, &d)) return false;
  return (c >> 13) & 1;
#elif defined(CLEPSYDRA_CASPAL) && defined(__ARM_FEATURE_ATOMICS)
  return true;
#elif defined(CLEPSYDRA_CASPAL)
  return (getauxval(AT_HWCAP) & (1UL << 8)) != 0;
#else
  return false;
#endif
}

// HasCAS2: realign, stamp, unpoint and a demotion use one 16-byte CAS instead
// of a hold of word1. Tests: TF_NOCAS2=1 turns it off, so the slot is held as
// on other architectures.
inline bool HasCAS2 = cpuHasCAS2();

// CAS2 atomically replaces the 16-byte pair at p (16-byte aligned: a slot)
// with new0, new1 if it still holds old0, old1. Only called when HasCAS2.
//
// The pair is two std::atomic<std::uint64_t> that other calls load and CAS
// one at a time; a 16-byte instruction over them is what the reference does
// too (mixed-size atomics are outside the C++ memory model, but every x86-64
// CPU orders a locked instruction against plain and locked accesses to the
// same lines, and the Arm architecture's model has accesses of any size:
// CASPAL is one atomic access of 16 bytes, a load-acquire and, if it swaps, a
// store-release, as a seq_cst CAS of 8 bytes is there).
[[nodiscard]] inline bool CAS2(std::atomic<std::uint64_t>* p, std::uint64_t old0, std::uint64_t old1,
                               std::uint64_t new0, std::uint64_t new1) {
#if defined(_MSC_VER) && !defined(__clang__) && defined(_M_X64)
  alignas(16) long long cmp[2] = {static_cast<long long>(old0), static_cast<long long>(old1)};
  return _InterlockedCompareExchange128(reinterpret_cast<volatile long long*>(p), static_cast<long long>(new1),
                                        static_cast<long long>(new0), cmp) != 0;
#elif defined(__x86_64__)
  bool ok = false;
  __asm__ __volatile__("lock cmpxchg16b %1"
                       : "=@ccz"(ok), "+m"(*reinterpret_cast<volatile u128*>(p)), "+a"(old0), "+d"(old1)
                       : "b"(new0), "c"(new1)
                       : "memory");
  return ok;
#elif defined(CLEPSYDRA_CASPAL)
  // The pair it compares and the pair it stores are in consecutive registers
  // from an even one. Written out, since a baseline target's assembler
  // refuses the mnemonic.
  register std::uint64_t f0 __asm__("x2") = old0;
  register std::uint64_t f1 __asm__("x3") = old1;
  register std::uint64_t n0 __asm__("x4") = new0;
  register std::uint64_t n1 __asm__("x5") = new1;
  register std::atomic<std::uint64_t>* at __asm__("x0") = p;
  __asm__ __volatile__(".inst 0x4862fc04"  // caspal x2, x3, x4, x5, [x0]
                       : "+r"(f0), "+r"(f1)
                       : "r"(n0), "r"(n1), "r"(at)
                       : "memory");
  return f0 == old0 && f1 == old1;
#else
  (void)p, (void)old0, (void)old1, (void)new0, (void)new1;
  std::abort();  // unreachable: HasCAS2 is false here
#endif
}

// PrefetchLines asks for the 64-byte lines at words + 8*lines[i], i < n
// (PREFETCHT0, PRFM PLDL1KEEP), without waiting for them.
inline void PrefetchLines(const void* words, const std::uint64_t* lines, int n) {
  const char* base = static_cast<const char*>(words);
  for (int i = 0; i < n; i++) {
#if defined(_MSC_VER) && !defined(__clang__)
    _mm_prefetch(base + lines[i] * 64, _MM_HINT_T0);
#else
    __builtin_prefetch(base + lines[i] * 64, 0, 3);
#endif
  }
}

}  // namespace clepsydra::detail::cpu
