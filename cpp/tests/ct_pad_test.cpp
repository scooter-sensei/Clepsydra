// go/ct_pad_test.go: where a ConstantTime pad is spun out from.
#include <algorithm>
#include <chrono>
#include <string>

#include "check.hpp"
#include "helpers.hpp"

using namespace clepsydra;
using namespace clepsydra::detail;
using namespace helpers;
using namespace std::chrono_literals;

namespace {
i64 nsOf(Clock::duration d) { return std::chrono::duration_cast<std::chrono::nanoseconds>(d).count(); }
}  // namespace

// TestCTTrackedPadFromOwnWork: a tracked Count pad (AutoPad's, or Count's
// own-work estimate under a fixed pad) is spun out from where its estimate's
// work is timed (s), not from the call's start (t0): from t0 it ends early by
// whatever ran between them, and a call whose work runs that close to the
// estimate ends on its own work, which tells a seen key from an unseen one.
// Touch's pad still runs from t0, whose budget covers placing waiting keys.
TEST(TestCTTrackedPadFromOwnWork) {
  constexpr Duration lead = 5us, est = 300ns;
  const u64 h = u64{1} << 8;  // h>>8&3 != 0: not a sampled call, so the estimate stays where it is set
  struct Case {
    std::string name;
    Duration pad;
    int op;
    bool fromS;
  };
  for (const Case& c : {Case{"AutoPad Count", AutoPad, opCount, true}, Case{"3us Count", 3us, opCount, true},
                        Case{"AutoPad Touch", AutoPad, opTouch, false}}) {
    Config cfg = cfgOf(1024, std::chrono::minutes(1), 1ms);
    cfg.ConstantTime = c.pad;
    Filter f(cfg);
    Core& core_ = core(f);
    core_.padQ[c.op].q.store(est.count() * 1000);
    Clock::duration fastest = Clock::duration::max();
    for (int k = 0; k < 3; k++) {  // the fastest of 3 tries: a stall (a preemption) only lengthens one
      auto t0 = Clock::now();
      auto s = t0 + lead;  // the own work began lead after the call
      core_.ctEnd(c.op, h, t0, s, est);
      fastest = std::min(fastest, Clock::now() - t0);
    }
    i64 got = nsOf(fastest);
    if (c.fromS && got < (lead + est).count())
      ERRORF("%s: ended %dns after the call's start, before its own work's start and the pad (%dns)", c.name, got,
             (lead + est).count());
    if (!c.fromS && got >= lead.count())
      ERRORF("%s: ended %dns after the call's start: the pad waited for the own work's start (%dns)", c.name, got,
             lead.count());
  }
}

// TestCTBeginOwnStart: with no key waiting in the stash, place has nothing to
// do, so a ConstantTime call's own work starts where the call does: ctBegin
// returns t0 as s, without a second clock read for the tracked pad to leave
// out.
TEST(TestCTBeginOwnStart) {
  Config cfg = cfgOf(1024, std::chrono::minutes(1), 1ms);
  cfg.ConstantTime = AutoPad;
  Filter f(cfg);
  Core& core_ = core(f);
  if (i64 n = core_.deferred.load(); n != 0) FATALF("%d keys waiting in a new filter", n);
  for (int op : {opCount, opTouch}) {
    if (auto [t0, s, pad] = core_.ctBegin(op, 1); s != t0)
      ERRORF("op %d: own work starts %dns after the call with nothing to place", op, nsOf(s - t0));
  }
}

// With a key waiting, the call's own work starts after the placing, not at the
// call: the pad is spun out from there.
TEST(TestCTBeginOwnStartAfterPlacing) {
  Config cfg = cfgOf(1024, std::chrono::minutes(1), 1ms);
  cfg.ConstantTime = AutoPad;
  Filter f(cfg);
  Core& core_ = core(f);
  for (int op : {opCount, opTouch}) {
    // Placing nothing can end within one tick of a coarse clock, so call until
    // the clock is seen to move. Without the second clock read s is t0 on
    // every call.
    bool moved = false;
    for (int n = 0; n < 1'000'000 && !moved; n++) {
      core_.deferred.store(1);  // as if one waited; there is none to find
      auto [t0, s, pad] = core_.ctBegin(op, 1);
      moved = s > t0;
    }
    if (!moved) ERRORF("op %d: own work starts at the call, before the placing", op);
  }
}
