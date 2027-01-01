// go/pressure_test.go: the search pressure's store (setPressure).
#include "check.hpp"
#include "helpers.hpp"

using namespace clepsydra;
using namespace clepsydra::detail;
using namespace helpers;

namespace {

// fullLine fills line's slots with entries last touched at last (made-up
// fingerprints and tags, one event each).
void fullLine(Core& f, u64 line, u64 last) {
  const std::size_t base = static_cast<std::size_t>(line * wordsPerLine);
  for (std::size_t s = 0; s < wordsPerLine; s += 2) {
    f.words[base + s].store((static_cast<u64>(s + 1) << 48) | last);
    f.words[base + s + 1].store((static_cast<u64>(s + 1) << tagShift) | 1);
  }
}

}  // namespace

// TestPressureStoredWhenItMoves: a search that ends at the pressure it read
// stores nothing, so what another core stored meanwhile stays; one that moves
// it stores its own value over that. testHookPicked, run inside the search, is
// the other core.
TEST(TestPressureStoredWhenItMoves) {
  constexpr u64 now = 10'000'000;
  constexpr std::uint32_t other = 40'000, one = std::uint32_t{pressureOne};
  struct Case {
    bool full;  // every line is, so the search fails; else only the key's two
    std::uint32_t read, want;
  };
  Hooks hooks;
  for (const Case& c : {Case{false, 0, other}, Case{false, 7, other}, Case{false, 800, 700}, Case{true, one, other},
                        Case{true, 0, one >> 3}}) {
    auto filter = newMinuteFilter(1024);
    Core& f = core(*filter);
    const u64 line = 37 % f.lines;
    const u64 h = keyAt(f, line, 9, 9);
    for (u64 l = 0; l < f.lines; l++) {
      if (c.full || l == line || l == f.alt(line, fingerprint(h))) fullLine(f, l, now);
    }
    f.pressure.store(c.read);
    testHookPicked = [&f](i64) { f.pressure.store(other); };
    filter->TouchAt(h, 60'000, now);
    testHookPicked = nullptr;
    if ((filter->Evictions() != 0) != c.full)
      FATALF("pressure %d, full %v: %d evictions", c.read, c.full, filter->Evictions());
    if (std::uint32_t got = f.pressure.load(); got != c.want)
      ERRORF("pressure %d, full %v: %d after the search, want %d", c.read, c.full, got, c.want);
  }
}
