// go/hotspill_test.go and go/hotdrop_test.go: a hot key's history leaving its
// slot (claims A32, A40).
#include "check.hpp"
#include "helpers.hpp"

using namespace clepsydra;
using namespace clepsydra::detail;
using namespace helpers;
using namespace std::chrono_literals;

namespace {
u64 word(Core& f, i64 i) { return f.words[static_cast<std::size_t>(i)].load(); }

std::unique_ptr<Filter> plainFilter(Config cfg) {
  auto f = std::make_unique<Filter>(cfg);
  core(*f).ct = false;  // the race is in the plain path's order of steps (TF_CT, TF_BG)
  core(*f).bg = false;
  return f;
}
}  // namespace

// TestHotAddAfterSpillCounts (claims A32): K is hot, its 40 events at t0. K's
// touch T at t1 moves word0 and reads K's slot (the hot pointer). Before T
// adds to the entry, an insert of K2 at t1 + 6 s evicts K and, with no stash,
// spills K's history to the overflow table. T's add by K's identity in K's
// entry must fail, and T count afresh.
TEST(TestHotAddAfterSpillCounts) {
  Hooks hooks;
  Config cfg = cfgOf(4, 1min, 1ms);
  cfg.Clock = [] { return u64{1}; };
  cfg.Stash = -1;
  auto fp = plainFilter(cfg);
  Filter& f = *fp;
  Core& c = core(f);
  if (c.lines != 2) FATALF("lines %d, want 2", c.lines);
  const u64 t0 = 60'000;
  u64 t1 = t0 + 59'000;  // within a horizon of K's last touch
  u64 t2 = t1 + 6'000;   // K's events past the horizon (their unit too)
  auto fps = twoLineFPs(c, 0, 0x1100, 9);
  u64 k = keyAt(c, 1, fps[7], 0x5a5);
  for (int n = 0; n < 40; n++) f.TouchAt(k, 0, t0);
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || !isHot(word(c, ks[0] + 1))) FATALF("setup: K in %v, not hot", ks);
  for (int j = 0; j < 7; j++) {  // two events each at t1: heavier than K at t2
    u64 h = keyAt(c, static_cast<u64>(j % 2), fps[static_cast<std::size_t>(j)], 0x100 + static_cast<u64>(j));
    f.TouchAt(h, 0, t1);
    f.TouchAt(h, 0, t1);
  }
  if (f.Occupancy(t1) != 8) FATALF("setup: occupancy %d, want 8", f.Occupancy(t1));
  u64 k2 = keyAt(c, 0, fps[8], 0x5a6);
  i64 i = ks[0];
  bool fired = false, gone = false;
  testHookHotAdding = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    f.TouchAt(k2, 0, t2);
    gone = slotsOf(c, k).empty();
  };
  f.TouchAt(k, 0, t1);  // T
  testHookHotAdding = nullptr;
  if (!fired || !gone) FATALF("K2 did not evict K during K's hot add");
  if (Result r = f.CountAt(k, c.horizon, t2); r.Upper < 1 && !r.Saturated) FATALF("K reads %+v after a touch at t1", r);
}

// TestHotAddAfterStashDropCounts (claims A32): as TestHotAddAfterSpillCounts,
// but K's history goes to the stash (one set of 4 ways), and is dropped from
// it before T adds. T's add must fail, and T count afresh.
TEST(TestHotAddAfterStashDropCounts) {
  Hooks hooks;
  Config cfg = cfgOf(4, 1min, 1ms);
  cfg.Clock = [] { return u64{1}; };
  cfg.Stash = 4;
  auto fp = plainFilter(cfg);
  Filter& f = *fp;
  Core& c = core(f);
  if (c.lines != 2 || c.stashN != 1) FATALF("lines %d, stash sets %d; want 2, 1", c.lines, c.stashN);
  const u64 t0 = 60'000;
  u64 t1 = t0 + 59'000, t2 = t1 + 6'000;
  auto fps = twoLineFPs(c, 0, 0x1100, 13);
  u64 k = keyAt(c, 1, fps[7], 0x5a5);
  for (int n = 0; n < 40; n++) f.TouchAt(k, 0, t0);
  auto ks = slotsOf(c, k);
  if (ks.size() != 1 || !isHot(word(c, ks[0] + 1))) FATALF("setup: K in %v, not hot", ks);
  for (int j = 0; j < 7; j++) {
    u64 h = keyAt(c, static_cast<u64>(j % 2), fps[static_cast<std::size_t>(j)], 0x100 + static_cast<u64>(j));
    f.TouchAt(h, 0, t1);
    f.TouchAt(h, 0, t1);
  }
  if (f.Occupancy(t1) != 8 || f.Evictions() != 0)
    FATALF("setup: occupancy %d, evictions %d; want 8, 0", f.Occupancy(t1), f.Evictions());
  i64 i = ks[0];
  u64 id = c.stashID(k, fingerprint(k), tag(k));
  bool fired = false, gone = false, stashed = false, dropped = false;
  u64 ev = 0;
  testHookHotAdding = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    // K2 evicts K (into the stash's first way); K3-K5 each evict the newcomer
    // before them into the next ways; K6's eviction finds all four ways live
    // and K's the lightest.
    for (int n = 0; n < 5; n++) {
      f.TouchAt(keyAt(c, static_cast<u64>(n % 2), fps[static_cast<std::size_t>(8 + n)], 0x5a6 + static_cast<u64>(n)), 0,
                t2);
      if (n == 0) {
        gone = slotsOf(c, k).empty();
        u64 a, b;
        stashed = c.stashGet(id, t2, false, a, b);
      }
    }
    u64 a, b;
    dropped = !c.stashGet(id, t2, false, a, b);
    ev = f.Evictions();
  };
  f.TouchAt(k, 0, t1);  // T
  testHookHotAdding = nullptr;
  if (!fired || !gone || !stashed || !dropped || ev != 5)
    FATALF("during K's hot add: K evicted %v, stashed %v, then dropped %v; evictions %d, want 5", gone, stashed,
           dropped, ev);
  if (Result r = f.CountAt(k, c.horizon, t2); r.Upper < 1 && !r.Saturated) FATALF("K reads %+v after a touch at t1", r);
}

// TestSpillOfForeignHotEntryIsNotLost: without an overflow table, a stash drop
// whose hot entry is no longer the history's own has nothing left to lose:
// Lost and the Degraded window stay as they were. A history that is its own
// is still lost.
TEST(TestSpillOfForeignHotEntryIsNotLost) {
  Config cfg = cfgOf(1000, 1min, 1ms);
  cfg.Overflow = -1;
  cfg.Hot = 4;
  cfg.Clock = [] { return u64{1}; };
  Filter f(cfg);
  Core& c = core(f);
  c.hotTable();  // entry 1, never handed out, is no one's
  const u64 now = 60'000;
  u64 k = mix64(7);
  u64 fp = fingerprint(k), tg = tag(k);
  u64 id = c.stashID(k, fp, tg), w0 = (fp << 48) | now;
  u64 foreign = (tg << tagShift) | (u64{1} << hotIdxShift);
  if (!isHot(foreign)) FATALF("not a hot pointer");
  c.spill(id, w0, foreign, now);
  if (f.Lost() != 0 || c.lostRecently(now))
    FATALF("a drop whose hot entry is another's: Lost %d, lost recently %v; want 0, false", f.Lost(),
           c.lostRecently(now));
  u64 own = c.nextReg(0, tg, now, now, true).first;
  c.spill(id, w0, own, now);
  if (f.Lost() != 1 || !c.lostRecently(now))
    FATALF("a drop of a history with one event: Lost %d, lost recently %v; want 1, true", f.Lost(),
           c.lostRecently(now));
}

namespace {
const u64 dropT0 = 60'000;
std::pair<std::unique_ptr<Filter>, u64> promotedK() {
  Config cfg = cfgOf(1000, 1min, 1ms);
  cfg.Hot = 4;
  cfg.Clock = [] { return u64{1}; };
  auto f = std::make_unique<Filter>(cfg);
  u64 k = mix64(1);
  for (int n = 0; n < 32; n++) f->TouchAt(k, 0, dropT0);  // past the register's 31 events in a unit: promoted
  if (f->Promoted() != 1 || f->HotInUse() != 1)
    FATALF("K not promoted (promoted %d, in use %d)", f->Promoted(), f->HotInUse());
  return {std::move(f), k};
}
}  // namespace

// TestSlotExitFreesHotEntry (claims A40): a hot key's history that its slot
// discards past the horizon gives its entry up at once: by a touch's reset
// (realign, with its 16-byte CAS and with its hold), by the sweep, and by an
// insert over the expired occupant.
TEST(TestSlotExitFreesHotEntry) {
  LOGF("-- reset");
  realignModes([] {
    auto [f, k] = promotedK();
    Core& c = core(*f);
    u64 now = dropT0 + c.horizon + c.unit;  // K's history is past the horizon: its touch starts afresh
    f->TouchAt(k, 0, now);
    if (i64 n = f->HotInUse(); n != 0) FATALF("hot entries in use after K's reset: %d, want 0", n);
    if (Result r = f->CountAt(k, c.horizon, now); r.Count != 1 || r.Saturated)
      FATALF("K reads %+v after its reset, want count 1", r);
  });
  LOGF("-- sweep");
  {
    auto [f, k] = promotedK();
    Core& c = core(*f);
    i64 i = c.locate(k, fingerprint(k), tag(k));
    c.sweepLine(static_cast<u64>(i / wordsPerLine), dropT0 + c.horizon + 1);
    if (word(c, i) != 0) FATALF("K's expired slot not swept");
    if (i64 n = f->HotInUse(); n != 0) FATALF("hot entries in use after the sweep: %d, want 0", n);
  }
  LOGF("-- insert");
  {
    auto [f, k] = promotedK();
    Core& c = core(*f);
    i64 i = c.locate(k, fingerprint(k), tag(k));
    u64 line = static_cast<u64>(i / wordsPerLine), tL = dropT0 + c.horizon + 1;
    // Fill K's line's other slots, live at tL, so a key of this line takes K's.
    for (int s = 0; s < wordsPerLine; s += 2) {
      if (i64 j = static_cast<i64>(line) * wordsPerLine + s; j != i) {
        c.words[static_cast<std::size_t>(j)].store((u64{0x7777} << 48) | tL);
        c.words[static_cast<std::size_t>(j) + 1].store((u64{0x777} << tagShift) | 1);
      }
    }
    for (u64 j = u64{1} << 40;; j++) {
      if (u64 h = mix64(j); c.primary(h) == line && fingerprint(h) != fingerprint(k)) {
        f->TouchAt(h, 0, tL);
        break;
      }
    }
    if (c.locate(k, fingerprint(k), tag(k)) == i) FATALF("K's expired slot not taken");
    if (i64 n = f->HotInUse(); n != 0)
      FATALF("hot entries in use after an insert over K's expired slot: %d, want 0", n);
  }
}

// TestExpiredStashWayKeepsSharedEntry (claims A40): K, hot, is evicted, and
// comes back at a clock that has its stashed history expired: afresh, and
// promoted to the same entry. Another key's history then takes the way that
// the old one had. K's entry stays: the way must not still point to it.
TEST(TestExpiredStashWayKeepsSharedEntry) {
  if (forceCT || forceBG) SKIP("ConstantTime and Background inserts don't install on the call path");
  Config cfg = cfgOf(1000, 1min, 1ms);
  cfg.Hot = 1;
  cfg.Clock = [] { return u64{1}; };
  Filter f(cfg);
  Core& c = core(f);
  const u64 t0 = 200'000;
  u64 k = mix64(1);
  for (int n = 0; n < 32; n++) f.TouchAt(k, 0, t0);
  u64 fp = fingerprint(k), tg = tag(k);
  i64 i = c.locate(k, fp, tg);
  u64 id = c.stashID(k, fp, tg);
  if (f.Promoted() != 1 || i < 0 || !isHot(word(c, i + 1))) FATALF("K not promoted");
  const u64 w0 = word(c, i), w1 = word(c, i + 1);
  c.words[static_cast<std::size_t>(i)].store(0);
  c.words[static_cast<std::size_t>(i) + 1].store(0);
  c.stashPut(id, w0, w1, t0);
  StashEntry* set = c.stash.load()->set(id).first;
  u64 tL = t0 + 28 * c.unit;  // past reclaim
  for (int n = 0; n < 32; n++) f.TouchAt(k, 0, tL);
  i = c.locate(k, fp, tg);
  if (f.Promoted() != 2 || i < 0 || word(c, i + 1) != w1) FATALF("K not promoted to its old entry");
  for (u64 j = u64{1} << 40;; j++) {  // another key of the set takes the expired way
    u64 h = mix64(j);
    u64 oid = c.stashID(h, fingerprint(h), tag(h));
    if (c.stash.load()->set(oid).first != set || oid == id) continue;
    c.stashPut(oid, (fingerprint(h) << 48) | tL, c.nextReg(0, tag(h), tL, tL, true).first, tL);
    break;
  }
  if (i64 n = f.HotInUse(); n != 1) FATALF("hot entries in use: %d, want 1 (K's live one)", n);
  f.TouchAt(k, 0, tL);
  if (Result r = f.CountAt(k, c.horizon, tL); r.Upper < 33)
    FATALF("K reads %+v after another key took its expired stash way, want Upper >= 33", r);
}

namespace {
constexpr std::array<u64, nBuckets> fullCounts{31, 31, 63, 127, 255, 255, 511};  // a register full in every bucket
constexpr i64 fullCount = 1273;                                                  // its events

u64 fullReg() {
  Register r;
  r.c = fullCounts;
  return r.pack();
}

// HotRig is hotRig's filter, with one hot entry, and K hot in it from 40
// events at t0, in the first slot of line.
struct HotRig {
  std::unique_ptr<Filter> fp;
  u64 k = 0;
  Filter& f() const { return *fp; }
  Core& c() const { return core(*fp); }
};

// hotRig makes one. Inserts install on the call path (TF_CT, TF_BG).
HotRig hotRig(u64 line, u64 t0) {
  Config cfg = cfgOf(1000, 1min, 1ms);
  cfg.Hot = 1;
  cfg.Clock = [] { return u64{1}; };
  HotRig r{plainFilter(cfg)};
  r.k = keyAt(r.c(), line, twoLineFPs(r.c(), line, 0x7100, 1)[0], 0x5a5);
  for (int n = 0; n < 40; n++) r.f().TouchAt(r.k, 0, t0);  // past the register's 31 events in a unit: promoted
  if (auto ks = slotsOf(r.c(), r.k);
      ks.size() != 1 || ks[0] != static_cast<i64>(line * wordsPerLine) || r.f().Promoted() != 1)
    FATALF("setup: K in %v, promoted %d", ks, r.f().Promoted());
  return r;
}

// wantCount: K's events, n of them in the window, are all in its answer.
void wantCount(const char* what, Filter& f, u64 k, u64 window, u64 now, i64 n) {
  if (Result r = f.CountAt(k, window, now); !r.Saturated && r.Upper < n)
    ERRORF("%s: K reads %+v after %d events: Upper below the truth", what, r, n);
  if (std::string bad = hotRefs(core(f)); !bad.empty()) ERRORF("%s: %s", what, bad);
}

// TakenOut is a slot's words, and its key's identity.
struct TakenOut {
  u64 id, w0, w1;
};

// takeOut empties K's slot.
TakenOut takeOut(Core& c, u64 k) {
  AU64* w = &c.words[static_cast<std::size_t>(slotsOf(c, k)[0])];
  TakenOut o{c.stashID(k, fingerprint(k), tag(k)), w[0].load(), w[1].load()};
  w[0].store(0);
  w[1].store(0);
  return o;
}

// fillStashSet puts four histories heavier than K's, live at now, in K's set.
void fillStashSet(Core& c, u64 id, u64 now) {
  c.allocStash();
  StashEntry* set = c.stash.load()->set(id).first;
  u64 put = 0;
  for (u64 j = u64{1} << 40; put < stashWays; j++) {
    u64 h = mix64(j);
    u64 oid = c.stashID(h, fingerprint(h), tag(h));
    if (c.stash.load()->set(oid).first != set || oid == id) continue;
    c.stashPut(oid, (fingerprint(h) << 48) | satBit | now, (tag(h) << tagShift) | fullReg(), now);
    put++;
  }
}

// keepsWay: a way of id's set in p holds id.
bool keepsWay(const StashTable* p, u64 id) {
  if (!p) return false;
  StashEntry* set = p->set(id).first;
  for (u64 j = 0; j < stashWays; j++)
    if (set[j].id == id) return true;
  return false;
}
}  // namespace

// TestSlotExitKeepsReturnedKeysEntry (claims A53): K's hot history is past the
// horizon, and N's insert takes K's slot, or relocates M over it, or a touch
// of K resets it, or the sweep clears it. As the slot's exit closes K's hot
// entry, K comes back on another thread: 100 events, which promote it to the
// same entry, reclaimed and given to K again. They must wait for the close.
// Closed after that, the entry already held K's new history, and K's next
// touch started afresh: K read 6 for its 106 events, with nothing in the
// answer to say so (the picture of case 2043 of the concurrent fuzzer).
static void slotExitKeepsReturnedKeysEntry(const std::string& by) {
  Hooks hooks;
  const char* what = by.c_str();
  const u64 p = 7, t0 = 61'000;
  u64 line = p;  // K's
  auto g = newMinuteFilter(1000);
  u64 m = keyAt(core(*g), p, twoLineFPs(core(*g), p, 0x7300, 1)[0], 0x5a7);
  if (by == "relocate") line = core(*g).alt(p, fingerprint(m));  // M's other line
  HotRig r = hotRig(line, t0);
  Filter& f = r.f();
  Core& c = r.c();
  const u64 k = r.k;
  const u64 t1 = t0 + c.horizon + 4 * c.unit;  // K's history past the horizon, and its entry past reclaim
  i64 i = slotsOf(c, k)[0];
  u64 fn = 0;  // N's other line isn't M's
  for (u64 cand : twoLineFPs(c, p, 0x7200, 64)) {
    if (c.alt(p, cand) != c.alt(p, fingerprint(m))) {
      fn = cand;
      break;
    }
  }
  u64 n = keyAt(c, p, fn, 0x5a6);
  if (by == "relocate") {  // N's lines full, M first in line p, its other line K's
    f.TouchAt(m, 0, t1);
    u64 b = c.alt(p, fn);
    const u64 ls[7] = {p, p, p, b, b, b, b};
    for (u64 j = 0; j < 7; j++) f.TouchAt(keyAt(c, ls[j], 0x7400 + j, 0x100 + j), 0, t1);
  } else if (by == "reset") {
    n = k;
  }
  DonePtr back;
  std::atomic<bool> fired{false};
  bool early = false;
  testHookHotDropping = [&] {
    if (fired.exchange(true)) return;
    back = during([&] {
      for (int j = 0; j < 100; j++) f.TouchAt(k, 0, t1);
    });
    early = back->closed();
  };
  if (by == "sweep")
    c.sweepLine(line, t1);
  else
    f.TouchAt(n, 0, t1);
  if (!back) FATALF("%s: K's old entry was not closed", what);
  if (early) ERRORF("%s: K's 100 events did not wait for the close of its old entry", what);
  WAIT_FOR(back, "K's return");
  testHookHotDropping = nullptr;
  if (auto sm = slotsOf(c, m); by == "relocate" && (sm.size() != 1 || sm[0] != i))
    FATALF("%s: M in %v, not relocated over K", what, sm);
  for (int j = 0; j < 6; j++) f.TouchAt(k, 0, t1);
  wantCount(what, f, k, 1, t1, 106);
}

TEST(TestSlotExitKeepsReturnedKeysEntry) {
  for (const char* by : {"insert", "relocate", "reset", "sweep"})
    realignModes([by] { slotExitKeepsReturnedKeysEntry(by); });
}

// TestSlotExitAfterStalledTouches (claims A53): two touches of K, hot, each
// move its slot's last touch on and stall before they add to its entry. The
// slot then expires, 46 units after the entry's newest event, and N takes it.
// K comes back by a caller 6 units behind the slot's last touch: the entry,
// past reclaim by its clock too, is K's again, and its events are older than
// that last touch. No comparison of times tells the two uses of the entry
// apart; the order does: K's return waits for the close.
TEST(TestSlotExitAfterStalledTouches) {
  realignModes([] {
    Hooks hooks;
    const u64 p = 7, t0 = 61'000;
    HotRig r = hotRig(p, t0);
    Filter& f = r.f();
    Core& c = r.c();
    const u64 k = r.k;
    auto at = [&](u64 units) { return t0 + units * c.unit; };
    u64 n = keyAt(c, p, twoLineFPs(c, p, 0x7200, 1)[0], 0x5a6);
    DonePtr back;
    std::atomic<bool> fired{false};
    testHookHotDropping = [&] {
      if (fired.exchange(true)) return;
      back = during([&] {
        for (int j = 0; j < 100; j++) f.TouchAt(k, 0, at(40));
      });
    };
    std::atomic<int> stalled{0};
    bool returned = false;
    testHookHotAdding = [&](i64) {
      int s = stalled.load();
      if (s > 1) return;
      stalled.store(s + 1);
      if (s == 0) {
        f.TouchAt(k, 0, at(46));  // the second
      } else {
        f.TouchAt(n, 0, at(71));
        returned = back && awaitDone(back);
      }
    };
    f.TouchAt(k, 0, at(23));  // the first
    if (stalled.load() != 2 || !returned) FATALF("%d touches stalled, K back %v", stalled.load(), returned);
    for (int j = 0; j < 6; j++) f.TouchAt(k, 0, at(46));
    wantCount("stalled", f, k, 10 * c.unit, at(46), 107);  // without the touch at 23
  });
}

// TestStashDiscardFreesHotEntry (claims A53): K's hot history leaves its slot
// for the stash, or waits for a slot, and is discarded there past the horizon:
// another key's history takes its way, K comes back afresh or is stashed again,
// or the placer finds it expired. Or it is never kept: a newer history of K is
// there, or it has expired on the way to a full set. Its entry is given up at
// once, as a slot's is. Before, it stayed held until a reclaim, and a touch
// that had found K's slot added to it there, where nothing pointed.
TEST(TestStashDiscardFreesHotEntry) {
  const u64 t0 = 200'000;
  for (const std::string by :
       {"another key", "return", "stashed again", "wait", "wait return", "placer", "newer", "full"}) {
    const char* what = by.c_str();
    HotRig r = hotRig(7, t0);
    Core& c = r.c();
    const u64 tL = t0 + c.horizon + 1;
    const u64 fp = fingerprint(r.k), tg = tag(r.k);
    auto [id, w0, w1] = takeOut(c, r.k);
    const u64 r1 = c.nextReg(0, tg, tL, tL, true).first;
    if (by == "wait" || by == "wait return") {
      c.bg = c.bgManual = true;
      c.stashWait(id, w0, w1, t0);
    } else if (by == "placer") {
      c.stashPutAs(id, w0, w1, t0, true);
    } else if (by == "newer") {
      c.stashPut(id, (fp << 48) | tL, r1, tL);
      c.stashPut(id, w0, w1, t0);
    } else if (by == "full") {
      fillStashSet(c, id, tL);
      c.stashPut(id, w0, w1, tL);
    } else {
      c.stashPut(id, w0, w1, t0);
    }
    if (std::string bad = hotRefs(c); !bad.empty()) FATALF("%s: %s", what, bad);
    if (by == "another key") {
      fillStashSet(c, id, tL);
    } else if (by == "return" || by == "wait return") {
      c.raiseStashUntil(tL);  // another key's stashed history is live: the stash is read
      r.f().TouchAt(r.k, 0, tL);
    } else if (by == "stashed again") {
      c.stashPut(id, (fp << 48) | tL, r1, tL);
    } else if (by == "wait") {
      c.stashWait(id, (fp << 48) | tL, r1, tL);
    } else if (by == "placer") {
      StashTable* p = c.stash.load();
      for (u64 s = 0; s < p->e.size() / stashWays; s++) c.placeSet(p, s, tL);
    }
    if (i64 n = r.f().HotInUse(); n != 0) ERRORF("%s: hot entries in use: %d, want 0", what, n);
    if (std::string bad = hotRefs(c); !bad.empty()) ERRORF("%s: %s", what, bad);
  }
}

// TestReclaimForgetsStashWay (claims A53): K, hot, is evicted, and comes back
// by a caller whose clock has its stashed history expired: afresh, and
// promoted to the same entry, reclaimed. The way was left in the stash,
// pointing to the entry, and to a caller 27 units behind it was still live:
// one that needed the way spilled it and closed K's new entry. K read 6 for
// 46 events. The reclaim now clears the way.
TEST(TestReclaimForgetsStashWay) {
  const u64 t0 = 200'000;
  HotRig r = hotRig(7, t0);
  Core& c = r.c();
  auto [id, w0, w1] = takeOut(c, r.k);
  c.stashPut(id, w0, w1, t0);
  const u64 t1 = t0 + 28 * c.unit;
  for (int j = 0; j < 40; j++) r.f().TouchAt(r.k, 0, t1);
  if (r.f().Promoted() != 2 || r.f().HotInUse() != 1)
    FATALF("K back, promoted %d, in use %d", r.f().Promoted(), r.f().HotInUse());
  fillStashSet(c, id, t0 + c.unit);
  for (int j = 0; j < 6; j++) r.f().TouchAt(r.k, 0, t1);
  wantCount("K back", r.f(), r.k, 1, t1, 46);
}

// TestReclaimedEntryIsNotStashed (claims A53): N evicts K, hot. After N takes
// K's words and before it stashes them, a promotion of K2 by a faster caller
// reclaims K's entry: no way points to it yet, so the reclaim has none to
// clear. The stash must not keep K's pointer: once the entry was K's again,
// the way would share it.
TEST(TestReclaimedEntryIsNotStashed) {
  Hooks hooks;
  const u64 p = 7, t0 = 200'000;
  HotRig r = hotRig(p, t0);
  Filter& f = r.f();
  Core& c = r.c();
  i64 i = slotsOf(c, r.k)[0];
  u64 id = c.stashID(r.k, fingerprint(r.k), tag(r.k));
  u64 n = keyAt(c, p, twoLineFPs(c, p, 0x7200, 1)[0], 0x5a6);
  u64 k2 = keyAt(c, 100, twoLineFPs(c, 100, 0x7500, 1)[0], 0x5a8);
  bool fired = false;
  testHookInstalling = [&](i64 j) {
    if (fired || j != i) return;
    fired = true;
    for (int x = 0; x < 40; x++) f.TouchAt(k2, 0, t0 + 28 * c.unit);
  };
  u64 vw0 = word(c, i), vw1 = word(c, i + 1);
  i64 got = c.evict(p, (fingerprint(n) << 48) | t0, (tag(n) << tagShift) | 1, t0, n >> (64 - claimStripeBits), nullptr,
                    i, vw0, vw1);
  testHookInstalling = nullptr;
  if (got != i || !fired) FATALF("N did not evict K");
  if (f.Promoted() != 2 || c.hotGone(c.stashID(k2, fingerprint(k2), tag(k2)), word(c, slotsOf(c, k2)[0] + 1)))
    FATALF("K2 does not have K's entry");
  if (keepsWay(c.stash.load(), id)) ERRORF("the stash keeps K's pointer to an entry that is K2's");
  if (std::string bad = hotRefs(c); !bad.empty()) ERRORF("%s", bad);
}

// TestReclaimedEntryStopsWaiting (claims A53): K, hot, waits for a slot, and a
// promotion of K2 by a faster caller reclaims its entry: while a touch that
// took K out of the wait room holds its words, to put them back, or while the
// placer does, K's way marked busy, and another key takes the slot it found.
// The reclaim can't clear the way, so K's pointer must not go back to it.
TEST(TestReclaimedEntryStopsWaiting) {
  const u64 p = 7, t0 = 200'000;
  for (const std::string by : {"touch", "placer"}) {
    Hooks hooks;
    const char* what = by.c_str();
    HotRig r = hotRig(p, t0);
    Filter& f = r.f();
    Core& c = r.c();
    i64 i = slotsOf(c, r.k)[0];
    auto [id, w0, w1] = takeOut(c, r.k);
    u64 k2 = keyAt(c, 100, twoLineFPs(c, 100, 0x7500, 1)[0], 0x5a8);
    auto reclaim = [&] {
      for (int x = 0; x < 40; x++) f.TouchAt(k2, 0, t0 + 28 * c.unit);
    };
    if (by == "touch") {
      reclaim();
      c.stashWait(id, w0, w1, t0);
    } else {
      c.stashWait(id, w0, w1, t0);
      u64 n = keyAt(c, p, twoLineFPs(c, p, 0x7200, 1)[0], 0x5a6);
      bool fired = false;
      testHookPlacing = [&] {
        if (fired) return;
        fired = true;
        reclaim();
        f.TouchAt(n, 0, t0);
      };
      c.placeNext(c.room.load(), t0);
      if (auto s = slotsOf(c, n); s.size() != 1 || s[0] != i) FATALF("%s: N in %v, want slot %d", what, s, i);
    }
    if (auto s = slotsOf(c, r.k); f.Promoted() != 2 || !s.empty())
      FATALF("%s: promoted %d, K in %v", what, f.Promoted(), s);
    if (keepsWay(c.room.load(), id)) ERRORF("%s: the wait room keeps K's pointer to an entry that is K2's", what);
    if (std::string bad = hotRefs(c); !bad.empty()) ERRORF("%s: %s", what, bad);
    if (i64 n = c.deferred.load(); n != 0) ERRORF("%s: %d keys wait, want 0", what, n);
  }
}

// TestStaleAddWaitsForPromotion (claims A53): a touch T of K, hot, moves its
// slot's last touch and stalls before it adds to K's entry, which K2 then
// reclaims and gives back by a demotion. K, its register full again, takes the
// same entry for a promotion, and before word1 points to it T resumes and N
// moves K to its other line: the promotion fails and gives the entry back.
// T's add must not be in it. It found the entry K's and added, and its event
// went with the entry: K read 32 for 33 events.
TEST(TestStaleAddWaitsForPromotion) {
  realignModes([] {
    Hooks hooks;
    const u64 p = 7, t0 = 61'000;
    HotRig r = hotRig(p, t0);
    Filter& f = r.f();
    Core& c = r.c();
    const u64 k = r.k;
    auto at = [&](u64 units) { return t0 + units * c.unit; };
    std::atomic<bool> release{false}, stalled{false};
    testHookHotAdding = [&](i64) {
      if (stalled.exchange(true)) return;
      while (!release.load()) std::this_thread::yield();
    };
    Defer freeT{[&] { release.store(true); }};                 // T, if a check below fails
    DonePtr stale = during([&] { f.TouchAt(k, 0, at(23)); });  // T
    if (!stalled.load()) FATALF("T did not reach K's entry");
    u64 k2 = keyAt(c, 100, twoLineFPs(c, 100, 0x7500, 1)[0], 0x5a8);
    for (int j = 0; j < 40; j++) f.TouchAt(k2, 0, at(27));
    f.TouchAt(k2, 0, at(34));
    if (f.Promoted() != 2 || f.HotInUse() != 0)
      FATALF("K2 promoted %d, in use %d: not reclaimed and demoted", f.Promoted(), f.HotInUse());
    u64 a = c.alt(p, fingerprint(k)), fn = 0;
    for (u64 cand : twoLineFPs(c, p, 0x7200, 64)) {
      if (c.alt(p, cand) != a) {
        fn = cand;
        break;
      }
    }
    u64 b = c.alt(p, fn), n = keyAt(c, p, fn, 0x5a6);
    const u64 ls[7] = {p, p, p, b, b, b, b};  // N's lines full, K's other line empty
    for (u64 j = 0; j < 7; j++) f.TouchAt(keyAt(c, ls[j], 0x7300 + j, 0x100 + j), 0, at(34));
    for (int j = 0; j < 31; j++) f.TouchAt(k, 0, at(34));
    bool taken = false;
    testHookHotTaken = [&](i64) {
      if (taken) return;
      taken = true;
      release.store(true);
      stale->wait(20ms);
      f.TouchAt(n, 0, at(34));
    };
    f.TouchAt(k, 0, at(34));
    if (auto ks = slotsOf(c, k); !taken || ks.size() != 1 || static_cast<u64>(ks[0] / wordsPerLine) != a)
      FATALF("K in %v, taken %v: N did not move it during its promotion", ks, taken);
    WAIT_FOR(stale, "T");
    wantCount("stale add", f, k, 20 * c.unit, at(34), 33);
  });
}

// TestDemotionChecksSlot (claims A53): a touch of K adds to K's entry with the
// slot it found K in, where a key of K's tag now has a pointer to the same
// entry, left from before the entry was K's. The add starts a unit with counts
// that fit a register, and hands them back to the slot: only if it is K's. It
// compared word1 alone, and K's history went to the other key.
TEST(TestDemotionChecksSlot) {
  realignModes([] {
    const u64 t0 = 61'000;
    HotRig r = hotRig(7, t0);
    Core& c = r.c();
    i64 i = slotsOf(c, r.k)[0];
    const u64 now = t0 + 7 * c.unit;
    u64 o = keyAt(c, 100, twoLineFPs(c, 100, 0x7500, 1)[0], tag(r.k));
    r.f().TouchAt(o, 0, now);
    AU64* wi = &c.words[static_cast<std::size_t>(i)];
    AU64* wj = &c.words[static_cast<std::size_t>(slotsOf(c, o)[0])];
    u64 w1 = wi[1].load();
    wj[1].store(w1);
    // a touch of K (in slot i) at now that found it in slot j before
    wi[0].store((wi[0].load() & ~tsMask) | now);
    if (!c.hotAdd(w1, c.stashID(r.k, fingerprint(r.k), tag(r.k)), now, &wj[1], wi[0].load() >> 47))
      FATALF("the add found the entry not K's");
    if (u64 w = wj[1].load(); !isHot(w)) ERRORF("K's counts were handed to the other key's slot: %#x", w);
    wantCount("demotion", r.f(), r.k, c.horizon, now, 41);
  });
}

// TestStaleAddKeepsPromotedEntry (claims A53): a touch T of K finds K's entry
// another key's (K2 reclaimed it) and stalls before a register replaces the
// pointer. K2 gives the entry back, and touches of K in the same tick replace
// the pointer, count, and promote K to the same entry: both words of the slot
// are again what T read, but the entry is K's. T took it for the dead one and
// closed it: K read 1 for 41 events.
TEST(TestStaleAddKeepsPromotedEntry) {
  realignModes([] {
    Hooks hooks;
    const u64 t0 = 61'000;
    HotRig r = hotRig(7, t0);
    Filter& f = r.f();
    Core& c = r.c();
    const u64 k = r.k;
    u64 w1 = word(c, slotsOf(c, k)[0] + 1), again = 0;
    u64 k2 = keyAt(c, 100, twoLineFPs(c, 100, 0x7500, 1)[0], 0x5a8);
    for (int j = 0; j < 40; j++) f.TouchAt(k2, 0, t0 + 27 * c.unit);
    bool stalled = false;
    testHookUnpointing = [&](i64) {
      if (stalled) return;
      stalled = true;
      f.TouchAt(k2, 0, t0 + 34 * c.unit);  // its entry handed back
      for (int j = 0; j < 40; j++) f.TouchAt(k, 0, t0);
      again = word(c, slotsOf(c, k)[0] + 1);
    };
    f.TouchAt(k, 0, t0);  // T
    if (!stalled) FATALF("T did not find K's entry another key's");
    if (again != w1) ERRORF("setup: word1 %#x, want %#x again", again, w1);
    wantCount("stale add", f, k, 1, t0, 41);
  });
}

// fullRig: K2 hot in the one entry, and K with a register that is full in
// every bucket, nothing spilled yet, all at t0.
static HotRig fullRig(u64 t0, u64& k2) {
  HotRig r = hotRig(100, t0);
  Core& c = r.c();
  k2 = r.k;
  r.k = keyAt(c, 7, twoLineFPs(c, 7, 0x7500, 1)[0], 0x5a8);
  r.f().TouchAt(r.k, 0, t0);
  AU64& a1 = c.words[static_cast<std::size_t>(slotsOf(c, r.k)[0]) + 1];
  a1.store((a1.load() & ~regMask) | fullReg());
  return r;
}

// TestPromotionSeesSpill (claims A54): K's register is full, and two touches
// overflow it, T1 with no entry free and T2 promoting K. T1 can't count its
// event and sets the saturated bit instead; the entry must not go in without
// it. First T1 stalls before it sets the bit, and T2's entry is in by then: T1
// must look again. Then T2 stalls between its entry and word1, and T1 sets the
// bit: T2's entry, copied without it, must not go in. K read 1274 for 1275
// events, not Saturated.
TEST(TestPromotionSeesSpill) {
  for (bool promotion : {true, false}) {
    realignModes([promotion] {
      Hooks hooks;
      const char* first = promotion ? "promotion" : "spill";
      const u64 t0 = 61'000;
      u64 k2 = 0;
      HotRig r = fullRig(t0, k2);
      Filter& f = r.f();
      auto freeEntry = [&] { f.TouchAt(k2, 0, t0 + 7 * r.c().unit); };  // K2's entry handed back
      bool other = false;
      if (!promotion) freeEntry();
      (promotion ? testHookBumping : testHookHotTaken) = [&](i64) {
        if (other) return;
        other = true;
        if (promotion) freeEntry();
        f.TouchAt(r.k, 0, t0);  // T2, or T1
      };
      f.TouchAt(r.k, 0, t0);
      if (!other || f.Promoted() < 2 || f.HotRefused() == 0)
        FATALF("%s: other touch %v, promoted %d, refused %d", first, other, f.Promoted(), f.HotRefused());
      wantCount(first, f, r.k, r.c().horizon, t0, fullCount + 2);
    });
  }
}

// TestPromotionChecksUnit (claims A54): K is so fast that its register is full
// within every unit, with no entry free. One comes free, and a touch T of K
// takes it, copies the register, and stalls over the start of the next unit.
// 1300 events there fill the register again: word1 is what T copied, bit for
// bit, and stands for another unit. T's entry, dated to the old one, must not
// go in: K read 32 for the new unit's 1300 events, not Saturated.
TEST(TestPromotionChecksUnit) {
  realignModes([] {
    Hooks hooks;
    const u64 t0 = 61'000;
    u64 k2 = 0;
    HotRig r = fullRig(t0, k2);
    Filter& f = r.f();
    Core& c = r.c();
    i64 i = slotsOf(c, r.k)[0];
    f.TouchAt(r.k, 0, t0);              // spilled: Saturated
    f.TouchAt(k2, 0, t0 + 7 * c.unit);  // its entry handed back
    u64 w1 = word(c, i + 1), again = 0;
    bool stalled = false;
    testHookHotTaken = [&](i64) {
      if (stalled) return;
      stalled = true;
      for (int j = 0; j < 1300; j++) f.TouchAt(r.k, 0, t0 + c.unit);
      again = word(c, i + 1);
    };
    f.TouchAt(r.k, 0, t0);  // T
    if (!stalled) FATALF("T was not promoting K");
    if (again != w1) ERRORF("setup: word1 %#x, want %#x again", again, w1);
    wantCount("unit", f, r.k, 1, t0 + c.unit, 1300);
  });
}

// TestClearSatChecksRegister (claims A54): K's saturated bit is left over from
// a bucket that has aged out. A touch C finds no bucket hot and stalls before
// it clears the bit. Two touches fill the newest bucket and spill: the second
// finds the bit set and leaves it so. C's clear must not take it: K read 31
// for the unit's 32 events, not Saturated.
TEST(TestClearSatChecksRegister) {
  realignModes([] {
    Hooks hooks;
    const u64 t0 = 61'000;
    auto fp = newMinuteFilter(1000);
    Filter& f = *fp;
    Core& c = core(f);
    c.hotN = 0;
    u64 k = keyAt(c, 7, twoLineFPs(c, 7, 0x7100, 1)[0], 0x5a5);
    for (int j = 0; j < 29; j++) f.TouchAt(k, 0, t0);
    c.words[static_cast<std::size_t>(slotsOf(c, k)[0])].fetch_or(satBit);
    bool stalled = false;
    testHookClearing = [&](i64) {
      if (stalled) return;
      stalled = true;
      f.TouchAt(k, 0, t0);
      f.TouchAt(k, 0, t0);
    };
    f.TouchAt(k, 0, t0);  // C
    if (!stalled) FATALF("C did not clear the bit");
    wantCount("clear", f, k, 1, t0, 32);
  });
}

// TestSnapshotForgetsSharedWay (claims A53): a snapshot of a version that left
// a way pointing to the entry K's slot uses, or to another key's, is read
// without it. So is a way whose identity no line has, which no filter writes.
TEST(TestSnapshotForgetsSharedWay) {
  const u64 t0 = 200'000;
  HotRig r = hotRig(7, t0);
  Core& c = r.c();
  i64 i = slotsOf(c, r.k)[0];
  u64 w0 = (word(c, i) & ~dispBit) - 10, w1 = word(c, i + 1);
  u64 id = c.stashID(r.k, fingerprint(r.k), tag(r.k));
  c.allocStash();
  StashTable* p = c.stash.load();
  p->set(id).first[1] = StashEntry{id, w0, w1};  // K's own, shared
  p->e[0] = StashEntry{id ^ 1, w0, w1 ^ (u64{1} << tagShift)};
  if (hotRefs(c).empty()) FATALF("setup: the state is sound");
  std::stringstream buf;
  r.f().WriteTo(buf);
  Config cfg = cfgOf(1000, 1min, 1ms);
  cfg.Hot = 1;
  cfg.Clock = [] { return u64{1}; };
  auto g = plainFilter(cfg);
  g->ReadFrom(buf);
  if (std::string bad = hotRefs(core(*g)); !bad.empty()) ERRORF("after the load: %s", bad);
  Result a = g->CountAt(r.k, c.horizon, t0), b = r.f().CountAt(r.k, c.horizon, t0);
  if (a.Count != b.Count || a.Upper != b.Upper || a.Saturated != b.Saturated)
    ERRORF("K reads %+v after the load, %+v before", a, b);
  u64 wild = (c.lines << 28) | (id & ((u64{1} << 28) - 1));
  c.hot.load()->e[static_cast<std::size_t>(hotIdx(w1))].id.store(wild);
  p->e[0] = StashEntry{wild, w0, w1};
  std::stringstream buf2;
  r.f().WriteTo(buf2);
  g->ReadFrom(buf2);
  if (std::string bad = hotRefs(core(*g)); !bad.empty() || g->HotInUse() != 0)
    ERRORF("after the load of a way of no line's: %s, in use %d", bad, g->HotInUse());
}
