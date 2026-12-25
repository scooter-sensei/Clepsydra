// go/ghost_test.go, go/floorrace_test.go, go/floored_test.go: the overflow
// table's epochs, floors and layout.
#include <algorithm>
#include <array>
#include <atomic>
#include <chrono>
#include <set>
#include <sstream>
#include <string>
#include <thread>
#include <vector>

#include "check.hpp"
#include "helpers.hpp"

using namespace clepsydra;
using namespace clepsydra::detail;
using namespace helpers;

// TestGhostEpochRace: concurrent adds to a small ghost table across many slice
// boundaries. An add decodes the entries' 2-bit slices against the epoch it
// read; if another add moved the epoch on and wrote an entry for the new
// slice meanwhile, that entry decodes as four slices old, dead, and must not
// be taken for a free one and overwritten. Each worker reads back its last
// three histories after every add: each must keep its count in Upper, through
// its own entry or a floor, unless the shared clock has moved far enough
// during the read for the history to have rightly aged out.
//
// The interleaving is made to happen rather than waited for: on one add pass
// in 16 a worker stops in the window (testHookGhostAdding: the pass has
// loaded the epoch and not yet its buckets; testHookGhostFloor, one raise in
// 4: a floor raise likewise) and yields until other adds have moved the
// epoch on one to three slices, then a few times more so the mover can write
// its entry for the new slice. The scan that follows decodes against the
// stale epoch (an entry one slice newer reads as four slices old, two or
// three newer as live but old) thousands of times a run, where preemption
// alone landed there a few dozen times. The workers run on every processor:
// confined to 2 CPUs, as GOMAXPROCS(2) once confined the reference's, they
// overlap less and the guards reject a third as often. The test fails if no
// stop ever saw the epoch move, since it would no longer test the race
// (claims A47; cpp/README.md, The overflow table's race tests).
TEST(TestGhostEpochRace) {
  Hooks hooks;
  int rounds = check::short_() ? 8 : 40;
  const u64 horizon = 10'000, n = 5;
  const int workers = 8, per = 4000;
  std::atomic<i64> lost{0}, stops{0}, stale{0};
  std::atomic<u64> seeds{0x853c49e6748fea9b};
  for (int round = 0; round < rounds; round++) {
    Ghost g(4 * 64, horizon, 1 + round % 2, 1 + round % 3);  // one and two candidate buckets, one to three floors
    // stop holds the calling worker in its window on one pass in `every`,
    // until the epoch has moved on one to three slices (2 ms at most).
    auto stop = [&](u64 every) {
      thread_local u64 x = 0;  // xorshift64, a stream per thread
      if (x == 0) x = seeds.fetch_add(0x9e3779b97f4a7c15) | 1;
      x ^= x << 13;
      x ^= x >> 7;
      x ^= x << 17;
      if (x % every != 0) return;
      stops.fetch_add(1);
      const u64 ep = g.epoch.load(), moves = 1 + (x >> 32) % 3;
      const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(2);
      while (g.epoch.load() < ep + moves) {
        if (std::chrono::steady_clock::now() > deadline) return;
        std::this_thread::yield();
      }
      for (int i = 0; i < 3; i++) std::this_thread::yield();  // the mover writes its entry for the new slice
      stale.fetch_add(1);
    };
    testHookGhostAdding = [&] { stop(16); };
    testHookGhostFloor = [&] { stop(4); };
    std::atomic<u64> clock{horizon};
    std::vector<std::thread> ts;
    for (int w = 0; w < workers; w++) {
      ts.emplace_back([&, w] {
        struct Rec {
          u64 id = 0, last = 0;
        };
        Rec ring[3];
        for (u64 i = 0; i < static_cast<u64>(per); i++) {
          u64 now = clock.fetch_add(200) + 200;
          u64 id = (static_cast<u64>(round) << 48) | (static_cast<u64>(w) << 32) | (i + 1);
          g.add(id, n, now, false, now);
          ring[i % 3] = Rec{id, now};
          u64 at = clock.load();
          for (const Rec& r : ring) {
            if (r.id == 0 || at - r.last > horizon - g.sliceLen) continue;
            Result e = g.estimate(r.id, horizon, at).first;
            // A slice's events are dead once an add has seen the slice three
            // later: the clock may have got there during the read.
            if (u64 after = clock.load(); after / g.sliceLen >= r.last / g.sliceLen + 3) continue;
            if (e.Upper < static_cast<i64>(n) && lost.fetch_add(1) + 1 <= 5)
              LOGF("round %d: history %x added at %d reads %+v at %d", round, r.id, r.last, e, at);
          }
        }
      });
    }
    for (auto& t : ts) t.join();
    testHookGhostAdding = nullptr;
    testHookGhostFloor = nullptr;
  }
  LOGF("%d stops in the window, %d across an epoch move", stops.load(), stale.load());
  if (lost.load() > 0) FATALF("%d reads found a live history below its count", lost.load());
  if (stale.load() == 0) FATALF("no worker stopped in its window saw the epoch move: the race went untested");
}

// TestGhostAddAcrossEpoch: TestGhostEpochRace's interleaving, made to happen
// once and checked exactly. An add loads the epoch; before it scans its
// bucket another add moves the epoch on a slice and writes an entry for the
// new slice there. Decoded against the epoch the first add loaded, that entry
// is four slices old, dead: the first add must not take its place (the
// defect of changes 28, an add that read the epoch once).
TEST(TestGhostAddAcrossEpoch) {
  Hooks hooks;
  const u64 horizon = 10'000;          // slices of 5,000 ticks
  Ghost g(64, horizon, 2, 3);          // one bucket: the histories meet in it
  g.add(1, 5, 52'000, false, 52'000);  // slice 10: the epoch is 11
  bool fired = false;
  testHookGhostAdding = [&] {
    if (fired) return;
    fired = true;
    g.add(2, 7, 55'000, false, 55'000);  // slice 11: the epoch moves on; history 2 takes the first free entry
  };
  g.add(3, 9, 54'999, false, 54'999);  // slice 10, the epoch loaded before the move
  testHookGhostAdding = nullptr;
  if (!fired) FATALF("the hook didn't run: the add's window is gone");
  for (auto [id, want] : {std::pair<u64, i64>{1, 5}, {2, 7}, {3, 9}}) {
    if (auto [r, ok] = g.estimate(id, horizon, 55'000); !ok || r.Count != want)
      ERRORF("history %d reads %+v, want %d events", id, r, want);
  }
}

// TestGhostFloorAcrossEpoch: the same for a floor. A raise loads the epoch;
// before it loads the floor another raise moves the epoch on a slice and
// lifts the floor in the new slice. Decoded against the stale epoch the
// higher floor is dead, and writing the first raise's count over it would
// lower it ("raiseFloor could lower a floor the same way", changes 28): every
// key reading the bucket must still see the higher floor in Upper.
TEST(TestGhostFloorAcrossEpoch) {
  Hooks hooks;
  const u64 horizon = 10'000;          // slices of 5,000 ticks
  Ghost g(64, horizon, 1, 1);          // one bucket, one floor that every fingerprint reads
  g.add(1, 5, 52'000, false, 52'000);  // slice 10: the epoch is 11
  bool fired = false;
  testHookGhostFloor = [&] {
    if (fired) return;
    fired = true;
    g.advance(11);                              // slice 11: the epoch moves on
    g.raiseFloor(0, 2, 20, 11, 55'000, false);  // a history of 20 events leaves to the floor
  };
  g.raiseFloor(0, 3, 4, 10, 54'999, false);  // a history of 4 events, slice 10, the epoch loaded before the move
  testHookGhostFloor = nullptr;
  if (!fired) FATALF("the hook didn't run: the raise's window is gone");
  for (u64 id : {u64{1}, u64{99}}) {
    if (auto [r, ok] = g.estimate(id, horizon, 55'000); !ok || r.Upper < 20)
      ERRORF("key %d reads %+v: the floor of 20 was lowered", id, r);
  }
}

// TestGhostAddAheadOfClock: an evictor whose clock is behind the evicted key's
// last touch spills a history whose newest event lies in a slice past the one
// its own clock is in. The entry's 2-bit slice must still decode to that
// slice.
TEST(TestGhostAddAheadOfClock) {
  const u64 horizon = 10'000;  // slices of 5,000 ticks
  Ghost g(4 * 64, horizon, 2, 3);
  g.add(1, 5, 80'008, false, 79'989);  // last touch 80,008; the evictor's clock reads 79,989
  for (u64 now : {u64{79'989}, u64{80'008}, u64{80'037}}) {
    if (Result r = g.estimate(1, horizon, now).first; r.Count != 5)
      FATALF("at %d the history reads %+v, want 5 events", now, r);
  }
  g.add(2, 5, 85'000, false, 85'000);  // a later slice: the epoch moves on, dead entries are swept
  if (Result r = g.estimate(1, horizon, 85'000).first; r.Count != 5)
    FATALF("after the next epoch the history reads %+v, want 5 events", r);
}

// TestGhostReadAcrossEpoch: a read loads its buckets, then an add moves the
// epoch on two slices and sweeps the entries dead by then, before the read
// decodes what it loaded. Against the epoch the lines were loaded under, the
// dead history is dead (claims A34).
TEST(TestGhostReadAcrossEpoch) {
  Hooks hooks;
  const u64 horizon = 10'000;  // slices of 5,000 ticks
  for (int choices : {1, 2}) {
    Ghost g(4 * 64, horizon, choices, 3);
    g.add(1, 5, 1'000, false, 1'000);    // slice 0
    g.add(2, 5, 10'500, false, 10'500);  // slice 2: the epoch moves on, nothing is dead yet
    // At 20,100 (slice 4) history 1's newest event is 19,100 old: dead.
    // History 2's (slice 2) is live, so the read gets past g.until.
    const u64 now = 20'100;
    if (auto [r, ok] = g.estimate(1, horizon, now); ok || !(r == Result{}))
      FATALF("choices %d: history 1 reads %+v before the add, want nothing", choices, r);
    bool fired = false;  // Go sets the hook to nil inside it: here that would destroy the running lambda
    testHookGhostRead = [&g, &fired] {
      if (fired) return;
      fired = true;
      g.add(3, 5, now - 50, false, now - 50);  // slice 4: the epoch moves on two, slice 0 is swept
    };
    auto [r, ok] = g.estimate(1, horizon, now);
    testHookGhostRead = nullptr;
    if (ok || !(r == Result{})) ERRORF("choices %d: history 1, dead, reads %+v across the epoch's move", choices, r);
    if (auto [r2, ok2] = g.estimate(2, horizon, now); !ok2 || r2.Count != 5)
      ERRORF("choices %d: history 2, live, reads %+v", choices, r2);
  }
}

// TestGhostReadAcrossFloor: a read has loaded part of a bucket when an add
// pushes the read key's history out of it. The add raises the bucket's floor
// over the history, then overwrites its entry, and the read must find the
// history in one of the two: Upper must not read below its count. A read that
// loads the floors' word first finds it in neither: no floor yet, and then no
// entry any more.
//
// The history takes each place of its one or two buckets in turn, and the add
// runs inside the load of each bucket in turn.
TEST(TestGhostReadAcrossFloor) {
  Hooks hooks;
  const u64 horizon = 60'000, now = 1'000, n = 5;
  for (int choices : {1, 2}) {
    const int places = choices * (ghEntries - 1);
    int low = 0, reads = 0;
    for (int place = 0; place < places; place++) {
      for (int during = 0; during < choices; during++) {
        Ghost g(static_cast<u64>(choices) * ghWords * 8, horizon, choices, ghSubMax);
        // next is a history with every bucket of the table to choose from and
        // a fingerprint of its own: none merges into another's entry.
        u64 id = 0;
        std::set<u64> fps;
        auto next = [&] {
          for (;;) {
            std::array<i64, 2> bases{};
            int nb = 0;
            u64 fp = 0;
            g.slot(++id, bases, nb, fp);
            if (nb == choices && fps.insert(fp).second) return id;
          }
        };
        u64 key = 0;
        for (int i = 0; i < places; i++) {
          if (i == place) {
            key = next();
            g.add(key, n, now, false, now);
          } else {
            g.add(next(), 20, now, false, now);
          }
        }
        const u64 heavy = next();
        if (Result r = g.estimate(key, horizon, now).first;
            r.Count != static_cast<i64>(n) || r.Upper != static_cast<i64>(n) || g.floored.load() != 0)
          FATALF("choices %d, place %d: the history reads %+v (%d floored) before the add, want %d events", choices,
                 place, r, g.floored.load(), n);
        int loads = 0;
        testHookGhostReading = [&] {
          if (loads++ == during) g.add(heavy, 25, now, false, now);
        };
        Result r = g.estimate(key, horizon, now).first;
        testHookGhostReading = nullptr;
        if (loads != choices)
          FATALF("choices %d: the hook ran %d times in a read of %d buckets", choices, loads, choices);
        reads++;
        if (r.Upper < static_cast<i64>(n)) low++;
        // The add pushed out this history, the lightest, and no other.
        if (r = g.estimate(key, horizon, now).first; r.Count != 0 || r.Upper != static_cast<i64>(n))
          FATALF("choices %d, place %d: the history reads %+v after the add, want a floor of %d alone", choices, place,
                 r, n);
      }
    }
    if (low > 0)
      ERRORF("choices %d: %d of %d reads found the history in neither its entry nor the floor", choices, low, reads);
  }
}

// TestGhostFloorRace (floorrace_test.go): TestGhostReadAcrossFloor's
// interleaving, waited for instead of made to happen, with no hook. One full
// bucket's lightest history is pushed out to a floor by a heavier newcomer
// while another thread reads it, over and over: no read may find it in
// neither place.
TEST(TestGhostFloorRace) {
  const auto budget = std::chrono::milliseconds(check::short_() ? 250 : 1000);
  const u64 horizon = 60'000, now = 1'000, n = 5;
  i64 rounds = 0, reads = 0, low = 0;
  for (const auto start = std::chrono::steady_clock::now(); std::chrono::steady_clock::now() - start < budget;) {
    rounds++;
    Ghost g(ghWords * 8, horizon, 1, ghSubMax);
    u64 id = static_cast<u64>(rounds) << 32;
    std::set<u64> fps;
    auto next = [&] {  // a history with a fingerprint of its own
      for (;;) {
        std::array<i64, 2> bases{};
        int nb = 0;
        u64 fp = 0;
        g.slot(++id, bases, nb, fp);
        if (fps.insert(fp).second) return id;
      }
    };
    for (int i = 0; i < ghEntries - 2; i++) g.add(next(), 20, now, false, now);
    const u64 key = next(), heavy = next();
    g.add(key, n, now, false, now);  // the last free place, in the bucket's last word
    std::atomic<bool> done{false};
    std::thread adder([&] {
      g.add(heavy, 25, now, false, now);
      done.store(true);
    });
    while (!done.load()) {
      Result r = g.estimate(key, horizon, now).first;
      reads++;
      if (r.Upper < static_cast<i64>(n)) low++;
    }
    adder.join();
    if (Result r = g.estimate(key, horizon, now).first; r.Count != 0 || r.Upper != static_cast<i64>(n))
      FATALF("round %d: the history reads %+v after the add, want a floor of %d alone", rounds, r, n);
  }
  LOGF("%d rounds, %d reads until the add returned", rounds, reads);
  if (low > 0) FATALF("%d reads found the history in neither its entry nor the floor", low);
}

namespace {
// flooredHistories returns n histories, each with every bucket of a table of
// choices buckets to choose from and a fingerprint of its own, so that none
// merges into another's entry.
std::vector<u64> flooredHistories(int choices, int n) {
  Ghost g(static_cast<u64>(choices) * ghWords * 8, 60'000, choices, ghSubMax);
  std::set<u64> fps;
  std::vector<u64> ids;
  for (u64 id = 1; ids.size() < static_cast<std::size_t>(n); id++) {
    std::array<i64, 2> bases{};
    int nb = 0;
    u64 fp = 0;
    g.slot(id, bases, nb, fp);
    if (nb == choices && fps.insert(fp).second) ids.push_back(id);
  }
  return ids;
}
}  // namespace

// TestGhostFlooredOnce (floored_test.go): Floored counts a history that
// leaves for a floor once, whatever place it leaves and however many passes
// its add takes. The add loads the history's word, raises the bucket's floor,
// which is in the bucket's word 0, then swaps the word: a history in word 0
// fails that swap (its word changed under it), and so does any history whose
// word another add changes meanwhile. The pass is then repeated, floor and
// all, and the history must not be counted again.
//
// The history takes each place of its one or two buckets in turn, without and
// with another add to its word while the floor is raised.
TEST(TestGhostFlooredOnce) {
  Hooks hooks;
  const u64 horizon = 60'000, now = 1'000;
  for (int choices : {1, 2}) {
    const int places = choices * (ghEntries - 1);
    const std::vector<u64> ids = flooredHistories(choices, places + 2);
    const u64 heavy = ids[static_cast<std::size_t>(places)], light = ids[static_cast<std::size_t>(places) + 1];
    for (bool another : {false, true}) {
      std::ostringstream wrong;
      for (int place = 0; place < places; place++) {
        const u64 key = ids[static_cast<std::size_t>(place)];
        Ghost g(static_cast<u64>(choices) * ghWords * 8, horizon, choices, ghSubMax);
        for (int i = 0; i < places; i++) g.add(ids[static_cast<std::size_t>(i)], i == place ? 5 : 20, now, false, now);
        bool fired = false;
        u64 beside = 0;
        if (another) {
          auto word = [&](u64 id) -> i64 {  // the word that holds id's entry
            std::array<i64, 2> bases{};
            int nb = 0;
            u64 fp = 0;
            g.slot(id, bases, nb, fp);
            for (int b = 0; b < nb; b++) {
              for (int k = 1; k < ghEntries; k++) {
                unsigned sh = 0;
                const AU64* w = g.at(bases[static_cast<std::size_t>(b)], k, sh);
                if (ghFP((w->load() >> sh) & ghEntryMask) == fp)
                  return bases[static_cast<std::size_t>(b)] + k / ghPerWord;
              }
            }
            return -1;
          };
          beside = *std::find_if(ids.begin(), ids.begin() + places,
                                 [&](u64 id) { return id != key && word(id) == word(key); });
          testHookGhostFloor = [&] {
            if (fired) return;
            fired = true;
            g.add(beside, 1, now, false, now);  // merges into its entry
          };
        }
        g.add(heavy, 25, now, false, now);
        testHookGhostFloor = nullptr;
        if (fired != another)
          FATALF("choices %d, place %d: the hook didn't run: the add raised no floor", choices, place);
        const u64 counted = g.floored.load();
        if (counted != 1) wrong << ' ' << place;
        // The add pushed out this history, the lightest, and no other.
        if (Result r = g.estimate(key, horizon, now).first; r.Count != 0 || r.Upper != 5)
          FATALF("choices %d, place %d: the history reads %+v after the add, want a floor of 5 alone", choices, place,
                 r);
        // A newcomer lighter than every entry leaves itself.
        g.add(light, 1, now, false, now);
        if (const u64 got = g.floored.load() - counted; got != 1)
          FATALF("choices %d, place %d: a newcomer that leaves counts %d times, want once", choices, place, got);
      }
      if (!wrong.str().empty())
        ERRORF("choices %d, another add to the word %v: a history isn't counted once from places%s of %d", choices,
               another, wrong.str(), places);
    }
  }
}

// TestGhostFlooredRace (floored_test.go): the same for adds that race.
// Threads push histories through full buckets, so every add leaves one
// history out, its own or a lighter one: Floored must read the number of
// adds.
TEST(TestGhostFlooredRace) {
  const u64 horizon = 60'000, now = 1'000;
  const int workers = 8, per = 100;
  const int rounds = check::short_() ? 100 : 400;
  for (int choices : {1, 2}) {
    const int places = choices * (ghEntries - 1);
    const std::vector<u64> ids = flooredHistories(choices, places + workers * per);
    int wrong = 0;
    i64 extra = 0;
    for (int round = 0; round < rounds; round++) {
      Ghost g(static_cast<u64>(choices) * ghWords * 8, horizon, choices, ghSubMax);
      for (int i = 0; i < places; i++) g.add(ids[static_cast<std::size_t>(i)], 1, now, false, now);
      std::atomic<bool> start{false};
      std::vector<std::thread> ts;
      for (int w = 0; w < workers; w++) {
        ts.emplace_back([&, w] {
          while (!start.load()) std::this_thread::yield();
          for (int i = 0; i < per; i++)  // heavier and heavier, up to 29 events
            g.add(ids[static_cast<std::size_t>(places + w * per + i)], static_cast<u64>(2 + i * 28 / per), now, false,
                  now);
        });
      }
      start.store(true);
      for (auto& t : ts) t.join();
      if (const i64 d = static_cast<i64>(g.floored.load()) - workers * per; d != 0) {
        wrong++;
        extra += d;
      }
    }
    if (wrong > 0)
      ERRORF("choices %d: %d of %d rounds counted other than the %d histories that left (%d extra in all)", choices,
             wrong, rounds, workers * per, extra);
  }
}

// TestGhostScanLayout: estimate's scan decodes three entries per word, so the
// layout must keep three entries of ghEntryBits to a word.
TEST(TestGhostScanLayout) {
  if (ghPerWord != 3 || 3 * ghEntryBits > 64)
    FATALF("ghPerWord %d, ghEntryBits %d: estimate's scan decodes three entries per word", ghPerWord, ghEntryBits);
}

// TestFloorLiveAcrossEpoch: the fuzzers excuse a key a floor covers. The floor
// is read against the epoch: one written in a new slice just after the epoch
// was loaded must still be seen.
TEST(TestFloorLiveAcrossEpoch) {
  auto f = newTest(1000, std::chrono::minutes(1));
  Core& c = core(*f);
  Ghost* g = c.ghostTable();
  const u64 h = mix64(1), ns = 10;
  g->advance(ns);
  const u64 now = (ns + 1) * g->sliceLen;
  std::array<i64, 2> bases;
  int nb;
  u64 fp;
  g->slot(c.stashID(h, fingerprint(h), tag(h)), bases, nb, fp);
  bool moved = false;
  const bool live = floorLive(c, h, c.horizon, now, [&] {
    if (moved) return;
    moved = true;
    g->advance(ns + 1);
    g->raiseFloor(bases[0], fp, 3, ns + 1, now, false);
  });
  if (!live) ERRORF("a floor written as the epoch moved reads dead");
}
