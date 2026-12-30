// go/tagstripe_test.go and go/cas2_test.go: races where a CAS from a
// value read earlier takes a slot that changed hands: a slot's word1 isn't
// unique to its occupant, since two keys with the same 12-bit tag have
// bit-identical first registers in one unit, and a holder reads word0 and
// word1 in two loads (claims A28-A30); realign's 16-byte CAS (claims A33).
#include <atomic>
#include <thread>

#include "check.hpp"
#include "helpers.hpp"

using namespace clepsydra;
using namespace clepsydra::detail;
using namespace helpers;
using namespace std::chrono_literals;

namespace {
const u64 sweepT0 = 60'000;  // a unit boundary (units of 2,500 ticks)

u64 word(Core& f, i64 i) { return f.words[static_cast<std::size_t>(i)].load(); }

// keyPair: K and L with primary line 7 (empty), different fingerprints, claim
// stripes and tags (the hooks run K's insert inside L's).
struct KeyPair {
  std::unique_ptr<Filter> f;
  u64 k, l, p;
};
KeyPair keyPair() {
  KeyPair kp;
  kp.f = newMinuteFilter(1000);
  kp.p = 7;
  Core& c = core(*kp.f);
  kp.k = keyAt(c, kp.p, twoLineFPs(c, kp.p, 0x2200, 1)[0], 0x123);
  kp.l = keyAt(c, kp.p, twoLineFPs(c, kp.p, 0x6600, 1)[0], 0x456);
  return kp;
}

// tornOpenHold runs L's insert, which reads line p's first slot open (word0
// 0); K's insert then takes the slot; L reads its word1 (K's) and its install
// takes word1 busy from K's register, then fails on word0 and puts it back.
// during runs while L holds K's slot.
void tornOpenHold(Filter& f, u64 k, u64 l, u64 p, u64 t0, const std::function<void()>& during) {
  Hooks hooks;
  i64 s = static_cast<i64>(p * wordsPerLine);
  int stage = 0;
  testHookOpenSeen = [&](i64 i) {
    if (stage == 0 && i == s) {
      stage = 1;
      f.TouchAt(k, 0, t0);
      stage = 2;
    }
  };
  testHookInstalling = [&](i64 i) {
    if (stage == 2 && i == s) {
      stage = 3;
      during();
    }
  };
  f.TouchAt(l, 0, t0);
  if (stage != 3) FATALF("stage %d: L's install did not take K's slot", stage);
}

// sweepOverJ: a filter whose line 7's first slot (word index s) holds J,
// tagged tgJ, touched once at sweepT0.
struct SweepJ {
  std::unique_ptr<Filter> f;
  u64 p;
  i64 s;
};
SweepJ sweepOverJ(u64 tgJ) {
  SweepJ sj;
  sj.f = newMinuteFilter(1000);
  sj.p = 7;
  Core& c = core(*sj.f);
  u64 j = keyAt(c, sj.p, twoLineFPs(c, sj.p, 0x3300, 1)[0], tgJ);
  sj.f->TouchAt(j, 0, sweepT0);
  sj.s = static_cast<i64>(sj.p * wordsPerLine);
  if (auto sl = slotsOf(c, j); sl.size() != 1 || sl[0] != sj.s) FATALF("setup: J in %v", sl);
  return sj;
}

// sweepHolds runs the decay sweep of line p at tS; when the hook named by seen
// fires on slot s, K's touch at tS takes the slot (J expired there), and ok
// checks the result; during runs while the sweep holds the slot.
void sweepHolds(Filter& f, u64 p, i64 s, u64 k, u64 tS, std::function<void(i64)>& seen, const std::function<bool()>& ok,
                const std::function<void()>& during) {
  Hooks hooks;
  int stage = 0;
  seen = [&](i64 i) {
    if (stage == 0 && i == s) {
      stage = 1;
      f.TouchAt(k, 0, tS);
      if (ok()) stage = 2;
    }
  };
  testHookSweeping = [&] {
    if (stage == 2) {
      stage = 3;
      during();
    }
  };
  core(f).sweepLine(p, tS);
  if (stage != 3) FATALF("stage %d: the sweep did not hold K's slot", stage);
}

void countIntoHeldSameTagSlot() {
  Hooks hooks;
  auto fp = newMinuteFilter(4);
  Filter& f = *fp;
  Core& c = core(f);
  if (c.lines != 2) FATALF("lines %d, want 2", c.lines);
  const u64 t0 = 60'000, T = 0x5a5;
  auto fps = twoLineFPs(c, 0, 0x1100, 9);
  for (int j = 0; j < 7; j++) {  // two events each
    u64 h = keyAt(c, static_cast<u64>(j % 2), fps[static_cast<std::size_t>(j)], 0x100 + static_cast<u64>(j));
    f.TouchAt(h, 0, t0);
    f.TouchAt(h, 0, t0);
  }
  u64 k = keyAt(c, 1, fps[7], T), k2 = keyAt(c, 0, fps[8], T);
  f.TouchAt(k, 0, t0);
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || f.Occupancy(t0) != 8) FATALF("setup: K in %v, occupancy %d", ks, f.Occupancy(t0));
  i64 i = ks[0];
  u64 kw1 = word(c, i + 1);
  u64 t1 = t0 + 10 * c.unit;
  std::atomic<int> stage{0};
  std::atomic<bool> inHold{false}, held{false}, release{false};
  DonePtr done;
  testHookStamped = [&] {  // K2's realign: word1 busy, or its swap done
    bool f0 = false;
    if (inHold.compare_exchange_strong(f0, true)) {
      held.store(true);
      while (!release.load()) std::this_thread::yield();
    }
  };
  testHookBumping = [&](i64 j) {
    if (stage == 0 && j == i) {
      stage = 1;
      f.TouchAt(k2, 0, t0);
      if (auto sl = slotsOf(c, k2); sl.size() == 1 && sl[0] == i && word(c, i + 1) == kw1) {
        stage = 2;
        done = go([&] { f.TouchAt(k2, 0, t1); });
        while (!held.load()) std::this_thread::yield();
        std::thread([&release] {
          std::this_thread::sleep_for(20ms);
          release.store(true);
        }).detach();
      }
    }
  };
  f.TouchAt(k, 0, t0);
  testHookBumping = nullptr;
  if (stage != 2) FATALF("stage %d: K2 did not take K's slot with K's word1 during K's count", stage.load());
  WAIT_FOR(done, "K2's touch");
  if (Result r = f.CountAt(k, c.horizon, t1); r.Count != 2 || r.Upper != 2) FATALF("K reads %+v after 2 touches", r);
  if (Result r = f.CountAt(k2, c.horizon, t1); r.Upper != 2) FATALF("K2 reads %+v after 2 touches", r);
}

void countAcrossSameTagHandOver(bool later) {
  Hooks hooks;
  auto fp = newMinuteFilter(4);
  Filter& f = *fp;
  Core& c = core(f);
  if (c.lines != 2) FATALF("lines %d, want 2", c.lines);
  const u64 t0 = 60'000, T = 0x5a5;
  const u64 t1 = later ? t0 + 1 : t0;  // the same unit
  auto fps = twoLineFPs(c, 0, 0x1100, 9);
  for (int j = 0; j < 7; j++) {  // two events each
    u64 h = keyAt(c, static_cast<u64>(j % 2), fps[static_cast<std::size_t>(j)], 0x100 + static_cast<u64>(j));
    f.TouchAt(h, 0, t0);
    f.TouchAt(h, 0, t0);
  }
  u64 k = keyAt(c, 1, fps[7], T), k2 = keyAt(c, 0, fps[8], T);
  f.TouchAt(k, 0, t0);
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || f.Occupancy(t0) != 8 || c.unitOf(t1) != c.unitOf(t0))
    FATALF("setup: K in %v, occupancy %d", ks, f.Occupancy(t0));
  i64 i = ks[0];
  u64 kw1 = word(c, i + 1);
  bool fired = false, same = false;
  testHookBumping = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    f.TouchAt(k2, 0, t0);
    auto sl = slotsOf(c, k2);
    same = sl.size() == 1 && sl[0] == i && word(c, i + 1) == kw1;
  };
  f.TouchAt(k, 0, t1);
  testHookBumping = nullptr;
  if (!fired || !same) FATALF("K2 did not take K's slot with K's word1 (%#x) during K's count", kw1);
  if (Result r = f.CountAt(k, c.horizon, t1); r.Count != 2 || r.Upper != 2) FATALF("K reads %+v after 2 touches", r);
  if (Result r = f.CountAt(k2, c.horizon, t1); r.Count != 1 || r.Upper != 1) FATALF("K2 reads %+v after 1 touch", r);
}

void staleHotReset(u64 gap) {
  Hooks hooks;
  auto fp = newMinuteFilter(1000);
  Filter& f = *fp;
  Core& c = core(f);
  u64 k = keyAt(c, 7, twoLineFPs(c, 7, 0x6600, 1)[0], 0x321);
  for (int j = 0; j < 300; j++) f.TouchAt(k, 0, sweepT0);
  if (auto sl = slotsOf(c, k); sl.size() != 1 || !isHot(word(c, sl[0] + 1))) FATALF("setup: K in %v, not hot", sl);
  u64 t1 = sweepT0 + gap * c.unit;
  bool fired = false;
  DonePtr done;
  testHookStamped = [&] {
    if (!fired) {
      fired = true;
      done = during([&] { f.TouchAt(k, 0, t1); });
    }
  };
  f.TouchAt(k, 0, t1);
  if (!fired) FATALF("A did not move K's last touch");
  WAIT_FOR(done, "B's touch");
  testHookStamped = nullptr;
  if (Result r = f.CountAt(k, c.horizon, t1); r.Upper < 2 && !r.Saturated)
    FATALF("K reads %+v after 2 touches at t1", r);
}
}  // namespace

// TestCountAcrossSameTagHandOver (claims A29): K's second touch checks K's
// slot, then, before its count's swap, an insert of K2, whose tag is K's,
// evicts K and takes its slot with a fresh register bit-identical to K's. The
// swap compares word0 as well as word1, so it fails on K2's word0, and K's
// touch counts in K's own history: each key reads exactly its own touches
// (before, the CAS of word1 alone went into K2's register, and K2 read one
// high). At K's last tick, and at a later tick of the same unit.
TEST(TestCountAcrossSameTagHandOver) {
  for (bool later : {false, true}) {
    check::log(later ? "- later-tick" : "- same-tick");
    realignModes([later] { countAcrossSameTagHandOver(later); });
  }
}

// TestCountThenEvictionCountsOnce (claims A29): right after K's count's CAS,
// an insert of K2, of another tag, evicts K and takes its slot. The count
// went with K's history to the stash: K must not count it again.
TEST(TestCountThenEvictionCountsOnce) {
  Hooks hooks;
  auto fp = newMinuteFilter(4);
  Filter& f = *fp;
  Core& c = core(f);
  if (c.lines != 2) FATALF("lines %d, want 2", c.lines);
  const u64 t0 = 60'000;
  auto fps = twoLineFPs(c, 0, 0x1100, 9);
  for (int j = 0; j < 7; j++) {  // three events each
    u64 h = keyAt(c, static_cast<u64>(j % 2), fps[static_cast<std::size_t>(j)], 0x100 + static_cast<u64>(j));
    for (int n = 0; n < 3; n++) f.TouchAt(h, 0, t0);
  }
  u64 k = keyAt(c, 1, fps[7], 0x5a5), k2 = keyAt(c, 0, fps[8], 0x5a6);
  f.TouchAt(k, 0, t0);
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || f.Occupancy(t0) != 8) FATALF("setup: K in %v, occupancy %d", ks, f.Occupancy(t0));
  i64 i = ks[0];
  bool fired = false, taken = false;
  testHookBumped = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    f.TouchAt(k2, 0, t0);
    auto sl = slotsOf(c, k2);
    taken = sl.size() == 1 && sl[0] == i;
  };
  f.TouchAt(k, 0, t0);
  testHookBumped = nullptr;
  if (!fired || !taken) FATALF("K2 did not take K's slot after K's count");
  if (Result r = f.CountAt(k, c.horizon, t0); r.Count != 2 || r.Upper != 2) FATALF("K reads %+v after 2 touches", r);
}

// TestCountThenMoveCountsOnce (claims A29): right after K's count's CAS, an
// insert of N, whose two lines are full, moves K to K's other line and takes
// its slot. The count went with the copy: K must not count it again.
TEST(TestCountThenMoveCountsOnce) {
  Hooks hooks;
  auto fp = newMinuteFilter(1000);
  Filter& f = *fp;
  Core& c = core(f);
  const u64 p = 7, t0 = 60'000;
  u64 fk = twoLineFPs(c, p, 0x7100, 1)[0];
  u64 a = c.alt(p, fk);
  u64 fn = 0;
  for (u64 cand : twoLineFPs(c, p, 0x7200, 64)) {
    if (c.alt(p, cand) != a) {
      fn = cand;
      break;
    }
  }
  u64 b = c.alt(p, fn);
  u64 k = keyAt(c, p, fk, 0x5a5);
  f.TouchAt(k, 0, t0);
  const u64 ls[7] = {p, p, p, b, b, b, b};  // N's lines full, K's other line empty
  for (int j = 0; j < 7; j++) {
    u64 h = keyAt(c, ls[j], 0x7300 + static_cast<u64>(j), 0x100 + static_cast<u64>(j));
    f.TouchAt(h, 0, t0);
    f.TouchAt(h, 0, t0);
  }
  u64 n = keyAt(c, p, fn, 0x5a6);
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || ks[0] != static_cast<i64>(p * wordsPerLine) || f.Occupancy(t0) != 8)
    FATALF("setup: K in %v, occupancy %d", ks, f.Occupancy(t0));
  i64 i = ks[0];
  bool fired = false, moved = false;
  testHookBumped = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    f.TouchAt(n, 0, t0);
    auto sn = slotsOf(c, n), sk = slotsOf(c, k);
    moved = sn.size() == 1 && sn[0] == i && sk.size() == 1 && static_cast<u64>(sk[0] / wordsPerLine) == a;
  };
  f.TouchAt(k, 0, t0);
  testHookBumped = nullptr;
  if (!fired || !moved) FATALF("N did not move K out of its slot after K's count");
  if (Result r = f.CountAt(k, c.horizon, t0); r.Count != 2 || r.Upper != 2) FATALF("K reads %+v after 2 touches", r);
}

// newSpillFilter is newMinuteFilter without hot entries: a count that
// overflows its register spills (an older bucket takes the event) and sets
// the saturated bit, rather than promoting the key.
static std::unique_ptr<Filter> newSpillFilter(std::int64_t capacity) {
  Config cfg;
  cfg.Capacity = capacity;
  cfg.Horizon = std::chrono::minutes(1);
  cfg.Resolution = std::chrono::milliseconds(1);
  cfg.Clock = [] { return u64{1}; };
  cfg.Hot = -1;
  auto f = std::make_unique<Filter>(cfg);
  core(*f).ct = false;
  core(*f).bg = false;
  return f;
}

// TestOverflowThenMoveKeepsSaturated: K's 32nd event in one unit spills, and
// right after the count an insert of N moves K to its other line and takes
// its slot (as TestCountThenMoveCountsOnce). The saturated bit must go with
// K's copy, so the count writes it in the same step as the register. Set
// after the count, on the slot K was found in, it found N there and stored
// nothing: K's copy had the spilled register without the bit, and a window
// that misses the spill's bucket read Saturated false, Upper below the truth.
static void overflowThenMoveKeepsSaturated() {
  Hooks hooks;
  auto fp = newSpillFilter(1000);
  Filter& f = *fp;
  Core& c = core(f);
  const u64 p = 7, t0 = 61'000;  // mid-unit (units of 2,500 ticks): a 1-tick window reaches bucket 0 alone
  u64 fk = twoLineFPs(c, p, 0x7100, 1)[0];
  u64 a = c.alt(p, fk);
  u64 fn = 0;
  for (u64 cand : twoLineFPs(c, p, 0x7200, 64)) {
    if (c.alt(p, cand) != a) {
      fn = cand;
      break;
    }
  }
  u64 b = c.alt(p, fn);
  u64 k = keyAt(c, p, fk, 0x5a5);
  for (int n = 0; n < 31; n++) f.TouchAt(k, 0, t0);  // bucket 0 full, no overflow yet
  const u64 ls[7] = {p, p, p, b, b, b, b};           // N's lines full, K's other line empty
  for (int j = 0; j < 7; j++) {
    u64 h = keyAt(c, ls[j], 0x7300 + static_cast<u64>(j), 0x100 + static_cast<u64>(j));
    f.TouchAt(h, 0, t0);
    f.TouchAt(h, 0, t0);
  }
  u64 n = keyAt(c, p, fn, 0x5a6);
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || ks[0] != static_cast<i64>(p * wordsPerLine) || f.Occupancy(t0) != 8)
    FATALF("setup: K in %v, occupancy %d", ks, f.Occupancy(t0));
  if (Result r = f.CountAt(k, 1, t0); r.Saturated || r.Upper < 31) FATALF("setup: K reads %+v after 31 touches", r);
  i64 i = ks[0];
  bool fired = false, moved = false;
  testHookBumped = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    f.TouchAt(n, 0, t0);
    auto sn = slotsOf(c, n), sk = slotsOf(c, k);
    moved = sn.size() == 1 && sn[0] == i && sk.size() == 1 && static_cast<u64>(sk[0] / wordsPerLine) == a;
  };
  Result rt = f.TouchAt(k, 1, t0);  // the 32nd event: spills
  testHookBumped = nullptr;
  if (!fired || !moved) FATALF("N did not move K out of its slot after K's count");
  if (!rt.Saturated) ERRORF("the overflowing touch answered %+v: not Saturated", rt);
  auto sk = slotsOf(c, k);
  if ((word(c, sk[0]) & satBit) == 0) ERRORF("K's copy (slot %d) has no saturated bit", sk[0]);
  if ((word(c, i) & satBit) != 0) ERRORF("N's slot %d has the saturated bit", i);
  if (Result r = f.CountAt(k, 1, t0); !r.Saturated && r.Upper < 32)
    ERRORF("K reads %+v over 1 tick after 32 events in it: Saturated false, Upper below the truth", r);
}

TEST(TestOverflowThenMoveKeepsSaturated) { realignModes(overflowThenMoveKeepsSaturated); }

// TestOverflowThenEvictionKeepsSaturated: as
// TestOverflowThenMoveKeepsSaturated, but right after K's overflowing count
// an insert of K2, of another tag, evicts K (the lightest of the 8 slots) to
// the stash and takes its slot (as TestCountThenEvictionCountsOnce). The
// stash's copy must have the bit: K's count from the stash, and, after K's
// touch a unit later restores it (an unspilled count, which keeps a bit only
// from the copy), a count over a window that reaches K's two units but not
// the unit the spill went to.
static void overflowThenEvictionKeepsSaturated() {
  Hooks hooks;
  auto fp = newSpillFilter(4);
  Filter& f = *fp;
  Core& c = core(f);
  if (c.lines != 2) FATALF("lines %d, want 2", c.lines);
  const u64 t0 = 61'000;  // mid-unit 24 (units of 2,500 ticks)
  const u64 t1 = 64'000;  // unit 25: K's unit-24 bucket moves whole to bucket 1, the spill to bucket 2
  auto fps = twoLineFPs(c, 0, 0x1100, 9);
  for (int j = 0; j < 7; j++) {
    u64 h = keyAt(c, static_cast<u64>(j % 2), fps[static_cast<std::size_t>(j)], 0x100 + static_cast<u64>(j));
    for (int n = 0; n < 40; n++) f.TouchAt(h, 0, t0);  // heavier than K
  }
  u64 k = keyAt(c, 1, fps[7], 0x5a5), k2 = keyAt(c, 0, fps[8], 0x5a6);
  for (int n = 0; n < 31; n++) f.TouchAt(k, 0, t0);  // bucket 0 full, no overflow yet
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || f.Occupancy(t0) != 8) FATALF("setup: K in %v, occupancy %d", ks, f.Occupancy(t0));
  i64 i = ks[0];
  bool fired = false, taken = false;
  testHookBumped = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    f.TouchAt(k2, 0, t0);
    auto sl = slotsOf(c, k2);
    taken = sl.size() == 1 && sl[0] == i && slotsOf(c, k).empty();
  };
  f.TouchAt(k, 1, t0);  // the 32nd event: spills
  testHookBumped = nullptr;
  if (!fired || !taken) FATALF("K2 did not evict K and take its slot after K's count");
  if (Result r = f.CountAt(k, 1, t0); !r.Saturated && r.Upper < 32)
    ERRORF("from the stash, K reads %+v over 1 tick after 32 events in it", r);
  f.TouchAt(k, 0, t1);  // restores K
  auto sk = slotsOf(c, k);
  if (sk.size() != 1) FATALF("K in %v after its restoring touch", sk);
  if ((word(c, sk[0]) & satBit) == 0) ERRORF("K, restored to slot %d, has no saturated bit", sk[0]);
  if (Result r = f.CountAt(k, t1 - 60'500, t1);
      !r.Saturated && r.Upper < 33)  // [60500, 64000]: K's units 24 and 25, not 23
    ERRORF("restored, K reads %+v after 33 events in the window", r);
}

TEST(TestOverflowThenEvictionKeepsSaturated) { realignModes(overflowThenEvictionKeepsSaturated); }

// TestMoveBeforeClearAnswersSaturated: K's 32 events in one unit spill and set
// the saturated bit, and a touch a unit later realigns K's register (the spill
// to bucket 2). A second touch in that unit doesn't overflow but reads the bit,
// so it asks clearSat whether the bit still holds; right after its count an
// insert of N moves K to its other line (as TestOverflowThenMoveKeepsSaturated).
// The bit went with K's words, so the touch must answer Saturated. clearSat,
// finding N in the slot, answered false, and the touch read Saturated false
// over a window that misses the spill, Upper below the truth (the concurrent
// fuzzer's lows on Touch).
static void moveBeforeClearAnswersSaturated() {
  Hooks hooks;
  auto fp = newSpillFilter(1000);
  Filter& f = *fp;
  Core& c = core(f);
  const u64 p = 7, t0 = 61'000;  // mid-unit 24 (units of 2,500 ticks)
  const u64 t1 = 64'000;         // unit 25: K's unit-24 bucket moves whole to bucket 1, the spill to bucket 2
  u64 fk = twoLineFPs(c, p, 0x7100, 1)[0];
  u64 a = c.alt(p, fk);
  u64 fn = 0;
  for (u64 cand : twoLineFPs(c, p, 0x7200, 64)) {
    if (c.alt(p, cand) != a) {
      fn = cand;
      break;
    }
  }
  u64 b = c.alt(p, fn);
  u64 k = keyAt(c, p, fk, 0x5a5);
  for (int n = 0; n < 32; n++) f.TouchAt(k, 0, t0);  // the 32nd spills: the bit
  const u64 ls[7] = {p, p, p, b, b, b, b};           // N's lines full, K's other line empty
  for (int j = 0; j < 7; j++) {
    u64 h = keyAt(c, ls[j], 0x7300 + static_cast<u64>(j), 0x100 + static_cast<u64>(j));
    f.TouchAt(h, 0, t0);
    f.TouchAt(h, 0, t0);
  }
  u64 n = keyAt(c, p, fn, 0x5a6);
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || ks[0] != static_cast<i64>(p * wordsPerLine) || f.Occupancy(t0) != 8)
    FATALF("setup: K in %v, occupancy %d", ks, f.Occupancy(t0));
  i64 i = ks[0];
  f.TouchAt(k, 0, t1);  // realigns K's register: bucket 0 holds this touch
  if ((word(c, i) & satBit) == 0) FATALF("setup: K (slot %d) has no saturated bit after its spill and realign", i);
  bool fired = false, moved = false;
  testHookBumped = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    f.TouchAt(n, 0, t1);
    auto sn = slotsOf(c, n), sk = slotsOf(c, k);
    moved = sn.size() == 1 && sn[0] == i && sk.size() == 1 && static_cast<u64>(sk[0] / wordsPerLine) == a;
  };
  Result rt = f.TouchAt(k, t1 - 60'500, t1);  // [60500, 64000]: K's units 24 and 25, not 23; no overflow
  testHookBumped = nullptr;
  if (!fired || !moved) FATALF("N did not move K out of its slot after K's count");
  if (!rt.Saturated && rt.Upper < 34)
    ERRORF("the touch answered %+v after 34 events in its window: Saturated false, Upper below the truth", rt);
  auto sk = slotsOf(c, k);
  if ((word(c, sk[0]) & satBit) == 0) ERRORF("K's copy (slot %d) has no saturated bit", sk[0]);
  if (Result r = f.CountAt(k, t1 - 60'500, t1); !r.Saturated && r.Upper < 34)
    ERRORF("K reads %+v after 34 events in the window", r);
}

TEST(TestMoveBeforeClearAnswersSaturated) { realignModes(moveBeforeClearAnswersSaturated); }

// TestReadAcrossSameTagHandOverLooksAgain: K's count loads K's word0, and
// before it loads word1 an insert of K2, of K's tag, evicts K (the lightest of
// the 8 slots) to the stash and takes its slot in the same unit (as
// TestOverflowThenEvictionKeepsSaturated). word1 is then K2's register, of K's
// tag, and word0 read again is K2's, in the same unit: slotWords must see
// another key there and look again, so that K is counted from the stash. It
// compared only the unit, and K read K2's register: Upper 1 for K's 10 events
// (the concurrent fuzzer's lows on Count under few tags).
static void readAcrossSameTagHandOver() {
  Hooks hooks;
  auto fp = newSpillFilter(4);
  Filter& f = *fp;
  Core& c = core(f);
  if (c.lines != 2) FATALF("lines %d, want 2", c.lines);
  const u64 t0 = 61'000;
  auto fps = twoLineFPs(c, 0, 0x1100, 9);
  for (u64 j = 0; j < 7; j++) {
    u64 h = keyAt(c, j % 2, fps[j], 0x100 + j);
    for (int n = 0; n < 40; n++) f.TouchAt(h, 0, t0);  // heavier than K
  }
  u64 k = keyAt(c, 1, fps[7], 0x5a5), k2 = keyAt(c, 0, fps[8], 0x5a5);  // one tag
  for (int n = 0; n < 10; n++) f.TouchAt(k, 0, t0);
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || f.Occupancy(t0) != 8) FATALF("setup: K in %v, occupancy %d", ks, f.Occupancy(t0));
  i64 i = ks[0];
  bool fired = false, taken = false;
  testHookSlotRead = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    f.TouchAt(k2, 0, t0);
    auto sl = slotsOf(c, k2);
    taken = sl.size() == 1 && sl[0] == i && slotsOf(c, k).empty();
  };
  Result r = f.CountAt(k, 1, t0);
  testHookSlotRead = nullptr;
  if (!fired || !taken) FATALF("K2 did not evict K and take its slot during K's read");
  if (!r.Saturated && r.Upper < 10) ERRORF("K reads %+v after 10 events: Upper below the truth", r);
}

TEST(TestReadAcrossSameTagHandOverLooksAgain) { realignModes(readAcrossSameTagHandOver); }

// TestCountIntoHeldSameTagSlotLooksAgain (claims A29): K's count meets K2 in
// K's slot with K's register bit for bit; then, before K's swap, a touch of K2
// 10 units on takes the slot (realign: word1 busy under a hold for 20 ms, or
// one 16-byte swap). K's swap fails, and its touch looks again, waiting out
// the hold, and counts in K's own history: K reads its 2 and K2 its 2.
TEST(TestCountIntoHeldSameTagSlotLooksAgain) { realignModes(countIntoHeldSameTagSlot); }

// TestTornOpenScanHoldHidesKey (claims A28): K's second touch runs while L
// holds K's slot. The hold must count on K's stripe (the tag of the word1 it
// took).
TEST(TestTornOpenScanHoldHidesKey) {
  KeyPair kp = keyPair();
  Filter& f = *kp.f;
  const u64 t0 = 60'000;
  DonePtr done;
  tornOpenHold(f, kp.k, kp.l, kp.p, t0, [&] { done = during([&] { f.TouchAt(kp.k, 0, t0); }); });
  WAIT_FOR(done, "K's touch");
  if (auto sl = slotsOf(core(f), kp.k); sl.size() != 1) FATALF("K in slots %v", sl);
  if (Result r = f.CountAt(kp.k, core(f).horizon, t0); r.Upper < 2 && !r.Saturated)
    FATALF("K reads %+v after 2 touches", r);
}

// TestTornOpenScanHoldRead (claims A28): a Count of K during L's hold must
// wait it out.
TEST(TestTornOpenScanHoldRead) {
  KeyPair kp = keyPair();
  Filter& f = *kp.f;
  const u64 t0 = 60'000;
  DonePtr done;
  Result r;
  tornOpenHold(f, kp.k, kp.l, kp.p, t0, [&] { done = during([&] { r = f.CountAt(kp.k, core(f).horizon, t0); }); });
  WAIT_FOR(done, "K's count");
  if (r.Upper < 1 && !r.Saturated) FATALF("K read %+v during another key's hold, after 1 touch", r);
}

// TestSweepTornHoldHidesKey (claims A28): the sweep reads the slot's word0
// (J's, expired), K's insert takes the slot, the sweep reads word1 (K's) and
// holds K's slot.
TEST(TestSweepTornHoldHidesKey) {
  SweepJ sj = sweepOverJ(0x321);
  Filter& f = *sj.f;
  Core& c = core(f);
  u64 tS = sweepT0 + c.horizon + 2 * c.unit;
  u64 k = keyAt(c, sj.p, twoLineFPs(c, sj.p, 0x4400, 1)[0], 0x654);
  DonePtr done;
  sweepHolds(
      f, sj.p, sj.s, k, tS, testHookSweepSeen,
      [&] {
        auto sl = slotsOf(c, k);
        return sl.size() == 1 && sl[0] == sj.s;
      },
      [&] { done = during([&] { f.TouchAt(k, 0, tS); }); });
  WAIT_FOR(done, "K's touch");
  auto sl = slotsOf(c, k);
  Result r = f.CountAt(k, c.horizon, tS);
  if (sl.size() != 1 || (r.Upper < 2 && !r.Saturated)) FATALF("K in slots %v, reads %+v after 2 touches", sl, r);
}

// TestSweepSameTagHoldHidesKey (claims A28): the sweep reads both of J's words;
// K, whose tag is J's, takes the slot 32 units on with a fresh register
// bit-identical to J's, and the sweep's CAS from J's register holds K's slot.
TEST(TestSweepSameTagHoldHidesKey) {
  const u64 T = 0x2a7;
  SweepJ sj = sweepOverJ(T);
  Filter& f = *sj.f;
  Core& c = core(f);
  u64 jw1 = word(c, sj.s + 1);
  u64 tS = sweepT0 + 32 * c.unit;
  u64 k = keyAt(c, sj.p, twoLineFPs(c, sj.p, 0x5500, 1)[0], T);
  DonePtr done;
  sweepHolds(
      f, sj.p, sj.s, k, tS, testHookSweepRead,
      [&] {
        auto sl = slotsOf(c, k);
        return sl.size() == 1 && sl[0] == sj.s && word(c, sj.s + 1) == jw1;
      },
      [&] { done = during([&] { f.TouchAt(k, 0, tS); }); });
  WAIT_FOR(done, "K's touch");
  auto sl = slotsOf(c, k);
  Result r = f.CountAt(k, c.horizon, tS);
  if (sl.size() != 1 || (r.Upper < 2 && !r.Saturated)) FATALF("K in slots %v, reads %+v after 2 touches", sl, r);
}

// TestStaleHotResetKeepsTouches (claims A30): K is hot. At t1 touch A finds
// K's slot past the horizon and resets it; touch B, after A's word0, finds K
// live. B's event must not be lost, 25 units on (B adds to the entry) or 50
// (B demotes it).
TEST(TestStaleHotResetKeepsTouches) {
  for (u64 gap : {u64{25}, u64{50}}) {
    LOGF("-- gap%d", gap);
    realignModes([gap] { staleHotReset(gap); });
  }
}

// TestCAS2 (go/cas2_test.go): CAS2 replaces both words of a slot only
// when both match, and touches no other word.
TEST(TestCAS2) {
  if (!cpu::HasCAS2) SKIP("no 16-byte CAS, or TF_NOCAS2");
  auto fp = newMinuteFilter(1000);
  Core& c = core(*fp);
  AU64* p = &c.words[2];  // a slot: 16-byte aligned
  c.words[2].store(10);
  c.words[3].store(20);
  struct Case {
    u64 old0, old1;
    bool ok;
  };
  for (Case cs : {Case{11, 20, false}, Case{10, 21, false}, Case{10, 20, true}}) {
    u64 w0 = c.words[2].load(), w1 = c.words[3].load();
    if (bool ok = cpu::CAS2(p, cs.old0, cs.old1, 30, 40); ok != cs.ok)
      FATALF("cas2 from %d, %d over %d, %d: %v", cs.old0, cs.old1, w0, w1, ok);
    u64 want0 = cs.ok ? 30 : w0, want1 = cs.ok ? 40 : w1;
    if (c.words[2].load() != want0 || c.words[3].load() != want1 || c.words[1].load() != 0 || c.words[4].load() != 0)
      FATALF("after cas2 from %d, %d: words %d %d %d %d %d", cs.old0, cs.old1, c.words[0].load(), c.words[1].load(),
             c.words[2].load(), c.words[3].load(), c.words[4].load());
  }
}

// TestCAS2Atomic: threads swap both words of one slot, each up by one, while
// another adds to word1 alone and a last one to word0. No step is lost, so a
// swap that succeeds compared both words and wrote both at once, against
// other swaps and against 8-byte atomics on either word.
TEST(TestCAS2Atomic) {
  if (!cpu::HasCAS2) SKIP("no 16-byte CAS, or TF_NOCAS2");
  auto fp = newMinuteFilter(1000);
  Core& c = core(*fp);
  AU64 *p = &c.words[2], *q = &c.words[3];
  constexpr int swappers = 3;
  constexpr u64 each = 20000;
  std::vector<std::thread> ts;
  for (int g = 0; g < swappers + 2; g++) {
    ts.emplace_back([=] {
      for (u64 n = 0; n < each;) {
        if (g == swappers) {
          p->fetch_add(1);
        } else if (g == swappers + 1) {
          u64 w = q->load();
          if (!q->compare_exchange_strong(w, w + 1)) continue;
        } else {
          u64 w0 = p->load(), w1 = q->load();
          if (!cpu::CAS2(p, w0, w1, w0 + 1, w1 + 1)) continue;
        }
        n++;
      }
    });
  }
  for (auto& th : ts) th.join();
  constexpr u64 want = (swappers + 1) * each;
  if (p->load() != want || q->load() != want || c.words[1].load() != 0 || c.words[4].load() != 0)
    FATALF("words %d %d %d %d, want 0 %d %d 0", c.words[1].load(), p->load(), q->load(), c.words[4].load(), want, want);
}

// TestRealignCAS2 (claims A33): K's register is full and its next touch is 10
// units on, so realign's advance spills and K is promoted. The entry is
// published with both words by one CAS, with no move counted; if word0 moved
// since realign read it, the slot is left as it was and the entry closed
// again.
TEST(TestRealignCAS2) {
  if (!cpu::HasCAS2) SKIP("no 16-byte CAS, or TF_NOCAS2");
  for (bool moved : {false, true}) {
    auto fp = newMinuteFilter(1000);
    Filter& f = *fp;
    Core& c = core(f);
    const u64 tg = 0x321;
    u64 k = keyAt(c, 7, twoLineFPs(c, 7, 0x6600, 1)[0], tg);
    f.TouchAt(k, 0, sweepT0);
    auto sl = slotsOf(c, k);
    if (sl.size() != 1) FATALF("setup: K in %v", sl);
    i64 i = sl[0];
    u64 full = (tg << tagShift) | ((static_cast<u64>(c.unitOf(sweepT0)) & onsetMask) << onsetShift) | regMask;
    c.words[static_cast<std::size_t>(i) + 1].store(full);
    u64 w0 = word(c, i);
    if (moved)
      c.words[static_cast<std::size_t>(i)].store(w0 + 1);  // a touch of K at the next tick, after realign's read
    MoveCount& m = c.moveOf(tg);
    u64 begun = m.begun.load();
    u64 now = sweepT0 + 10 * c.unit;
    u64 w1;
    bool over;
    bool ok = c.realign2U(i, w0, full, tg, now, c.unitOf(now), c.unitOf(w0 & tsMask), w1, over);
    u64 n0 = word(c, i), n1 = word(c, i + 1);
    if (m.begun.load() != begun) FATALF("moved %v: realign2 counted a move", moved);
    if (moved && (ok || n0 != w0 + 1 || n1 != full || f.HotInUse() != 0 || f.Promoted() != 0))
      FATALF("moved: ok %v, words %#x %#x, hot in use %d, promoted %d", ok, n0, n1, f.HotInUse(), f.Promoted());
    if (!moved && (!ok || over || !isHot(w1) || n1 != w1 || n0 != ((w0 & ~tsMask) | now) || f.HotInUse() != 1 ||
                   f.Promoted() != 1))
      FATALF("ok %v, over %v, w1 %#x, words %#x %#x, hot in use %d, promoted %d", ok, over, w1, n0, n1, f.HotInUse(),
             f.Promoted());
  }
}

// TestCountMovesWithLastTouch: a touch inside the last touch's unit moves
// word0 (the last touch) and the count by one swap (claims A50). One thread
// touches K at a new tick each time; another reads word0, word1 and word0
// again: ticks don't repeat, so equal word0s were there with that word1, whose
// newest bucket must count every touch of the unit up to word0's tick. A word0
// written ahead of its count shows as a count one short.
TEST(TestCountMovesWithLastTouch) {
  realignModes([] {
    auto f = newMinuteFilter(1000);
    Core& c = core(*f);
    const u64 k = mix64(1), start = c.unit * 40;
    f->TouchAt(k, 0, start);
    const i64 i = c.locate(k, fingerprint(k), tag(k));
    const u64 perUnit = 24;  // below a bucket's and a promotion's limit
    std::atomic<bool> done{false};
    std::thread toucher([&] {
      for (u64 u = 0; u < 20'000; u++)
        for (u64 j = 0; j < perUnit; j++) f->TouchAt(k, 0, start + (u + 1) * c.unit + j);
      done.store(true);
    });
    i64 pairs = 0, bad = 0;
    u64 badLast = 0, badTouch = 0, badW1 = 0, badN = 0;  // the first bad pair
    while (!done.load()) {
      u64 a = word(c, i), w1 = word(c, i + 1);
      if (word(c, i) != a || w1 >> tagShift != tag(k) || isHot(w1)) continue;
      u64 last = a & tsMask, j = last % c.unit;
      if (last < start + c.unit || j == 0) continue;  // a unit's first touch stamps and realigns
      pairs++;
      if (u64 n = w1 & ((u64{1} << bucketBits0) - 1); n != j + 1 && ++bad == 1) {
        badLast = last;
        badTouch = j + 1;
        badW1 = w1;
        badN = n;
      }
    }
    toucher.join();
    LOGF("%d pairs read, %d bad", pairs, bad);
    if (pairs < 1000) {
      LOGF("--- SKIP: only %d pairs read", pairs);
      return;
    }
    if (bad > 0)
      ERRORF(
          "%d of %d pairs hold a last touch without its count; first: last touch %d, touch %d of its unit, word1 %#x "
          "counts %d",
          bad, pairs, badLast, badTouch, badW1, badN);
  });
}
