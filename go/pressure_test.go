package temporalfilter

import "testing"

// TestPressureStoredWhenItMoves: a search that ends at the pressure it read
// stores nothing, so what another core stored meanwhile stays; one that moves
// it stores its own value over that. testHookPicked, run inside the search, is
// the other core.
func TestPressureStoredWhenItMoves(t *testing.T) {
	const now, other = 10_000_000, 40_000
	defer func() { testHookPicked = nil }()
	for _, c := range []struct {
		full       bool // every line is, so the search fails; else only the key's two
		read, want uint32
	}{{false, 0, other}, {false, 7, other}, {false, 800, 700}, {true, pressureOne, other}, {true, 0, pressureOne >> 3}} {
		f := newMinuteFilter(t, 1024)
		line := 37 % f.lines
		h := keyAt(f, line, 9, 9)
		for l := range f.lines {
			if c.full || l == line || l == f.alt(line, fingerprint(h)) {
				fullLine(f, l, now)
			}
		}
		f.pressure.Store(c.read)
		testHookPicked = func(int) { f.pressure.Store(other) }
		f.TouchAt(h, 60_000, now)
		testHookPicked = nil
		if (f.Evictions() != 0) != c.full {
			t.Fatalf("pressure %d, full %v: %d evictions", c.read, c.full, f.Evictions())
		}
		if got := f.pressure.Load(); got != c.want {
			t.Errorf("pressure %d, full %v: %d after the search, want %d", c.read, c.full, got, c.want)
		}
	}
}
