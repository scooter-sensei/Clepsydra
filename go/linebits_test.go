package temporalfilter

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// fullLine fills line's slots with entries last touched at last (made-up
// fingerprints and tags, one event each) and returns its first word index.
func fullLine(f *Filter, line, last uint64) int {
	base := int(line * wordsPerLine)
	for s := 0; s < wordsPerLine; s += 2 {
		f.words[base+s] = uint64(s+1)<<48 | last
		f.words[base+s+1] = uint64(s+1)<<tagShift | 1
	}
	return base
}

func lineBitsFilter(t *testing.T) *Filter {
	t.Helper()
	f, err := New(Config{Capacity: 4096, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	f.lineBitsFor()
	return f
}

// TestLineBitsCleared: a line's full bit, set for quarter q, goes whenever a
// slot of the line comes to free before q ends, whatever the clock of the
// caller that frees it: an install of an entry older than that, an abandoned
// copy, the sweep of a caller a horizon ahead. A restored snapshot drops the
// bits. A set the line doesn't bear out takes nothing, and a set at an older
// quarter leaves a word that holds a newer one.
func TestLineBitsCleared(t *testing.T) {
	const T = 10_000_000
	full := func(t *testing.T) (f *Filter, line uint64, base int, q uint64) {
		f = lineBitsFilter(t)
		line = 37 % f.lines
		base = fullLine(f, line, T)
		q = f.lineQuarter(T)
		f.lineSetFull(line, q)
		if !f.lineIsFull(line, q) {
			t.Fatal("the bit didn't hold for a line full past the quarter's end")
		}
		return f, line, base, q
	}
	t.Run("older install", func(t *testing.T) {
		f, line, base, q := full(t)
		old := f.lineEnd(q) - f.horizon - 1 // frees one tick before the quarter ends
		w0, w1 := f.words[base+2], f.words[base+3]
		if !f.install(base+2, w0, w1, w0&^tsMask|old, w1) {
			t.Fatal("the install failed")
		}
		if f.lineIsFull(line, q) {
			t.Fatal("the bit holds after an entry freeing before the quarter's end went in")
		}
	})
	t.Run("newer install", func(t *testing.T) {
		f, line, base, q := full(t)
		w0, w1 := f.words[base+2], f.words[base+3]
		if !f.install(base+2, w0, w1, w0&^tsMask|(T+1), w1) {
			t.Fatal("the install failed")
		}
		if !f.lineIsFull(line, q) {
			t.Fatal("the bit went after an entry freeing later went in")
		}
	})
	t.Run("abandoned copy", func(t *testing.T) {
		f, line, base, q := full(t)
		f.abandon(base + 4)
		if f.lineIsFull(line, q) {
			t.Fatal("the bit holds after a copy in the line was abandoned")
		}
	})
	t.Run("sweep ahead", func(t *testing.T) {
		f, line, base, q := full(t)
		f.sweepLine(line, T+f.horizon+1)
		if f.words[base] != 0 {
			t.Fatal("the sweep emptied nothing")
		}
		if f.lineIsFull(line, q) {
			t.Fatal("the bit holds after a sweep a horizon ahead emptied the line")
		}
	})
	t.Run("restore", func(t *testing.T) {
		if forceCT || forceBG {
			t.Skip("snapshots of ConstantTime and Background filters are not supported")
		}
		f, _, _, _ := full(t)
		var buf bytes.Buffer
		if _, err := f.WriteTo(&buf); err != nil {
			t.Fatal(err)
		}
		if _, err := f.ReadFrom(&buf); err != nil {
			t.Fatal(err)
		}
		if f.lineBits.Load() != nil {
			t.Fatal("a restored filter kept its line bits")
		}
	})
	t.Run("set on a slot freeing early", func(t *testing.T) {
		f := lineBitsFilter(t)
		line := 38 % f.lines
		base := fullLine(f, line, T)
		q := f.lineQuarter(T)
		f.words[base+6] = f.words[base+6]&^tsMask | (f.lineEnd(q) - f.horizon - 1)
		f.lineSetFull(line, q)
		if f.lineIsFull(line, q) {
			t.Fatal("the bit holds for a line with a slot freeing before the quarter's end")
		}
		f.words[base+6], f.words[base+7] = 0, 0
		f.lineSetFull(line, q)
		if f.lineIsFull(line, q) {
			t.Fatal("the bit holds for a line with a free slot")
		}
	})
	t.Run("older quarter", func(t *testing.T) {
		f, line, _, q := full(t)
		other := line ^ 1 // the same word
		fullLine(f, other, T)
		f.lineSetFull(other, q-1)
		if !f.lineIsFull(line, q) || f.lineIsFull(other, q-1) {
			t.Fatal("a set at an older quarter restamped the word")
		}
	})
}

// TestLineBitsLongIdle: a bit set at quarter q reads as not full 64 horizons
// later, and 64 horizons before its quarter's stamp comes round again.
func TestLineBitsLongIdle(t *testing.T) {
	f := lineBitsFilter(t)
	const T = 10_000_000
	line := 39 % f.lines
	fullLine(f, line, T)
	q := f.lineQuarter(T)
	f.lineSetFull(line, q)
	if !f.lineIsFull(line, q) {
		t.Fatal("the bit didn't hold")
	}
	for _, later := range []uint64{q + 4*64, q + 1<<32 - 4*64} {
		if f.lineIsFull(line, later) {
			t.Fatalf("the bit set at quarter %d holds at %d", q, later)
		}
	}
}

// TestLineBitsMatchSearch: a filter with the line bits and its twin without
// them (testNoLineBits around each of the twin's calls) answer every call
// alike and end with the same words and counters, under floods of 4-16x the
// table that keep the search busy, with clocks lagging up to two units, in
// plain, Background (the placer run by hand, whose searches run at a waiting
// key's last touch) and SpillMin 1 modes, and outside Background a snapshot
// read back into each mid-run. Searches skip lines by their bits.
func TestLineBitsMatchSearch(t *testing.T) {
	modes := []struct {
		name string
		cfg  func(*Config)
		bg   bool
	}{
		{"plain", nil, false},
		{"background", nil, true},
		{"spill1", func(c *Config) { c.SpillMin = 1 }, false},
	}
	ops := 300_000
	if testing.Short() {
		ops = 60_000
	}
	for mi, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			cfg := Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond}
			if m.cfg != nil {
				m.cfg(&cfg)
			}
			bg := m.bg || forceBG // TF_BG=1: every filter Background, placed by hand so the twins stay in step
			var fs [2]*Filter
			for j := range fs {
				f, err := New(cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if bg {
					f.bg, f.bgManual = true, true
				}
				fs[j] = f
			}
			a, b := fs[0], fs[1]
			rng := rand.New(rand.NewPCG(uint64(mi), 11))
			salt := rng.Uint64()
			flood := uint64(4 << rng.IntN(3) * cfg.Capacity)
			perOp := max(1, a.horizon/flood) // ticks per call: the flood's keys over a horizon
			now := uint64(1)
			skips := 0
			testHookLineSkip = func() { skips++ }
			defer func() { testHookLineSkip = nil }()
			for n := range ops {
				h := mix64(salt ^ rng.Uint64N(flood))
				now += rng.Uint64N(2 * perOp)
				at := now
				if rng.IntN(8) == 0 {
					at = now - min(now-1, rng.Uint64N(2*a.unit))
				}
				w := 1 + rng.Uint64N(a.horizon)
				op := rng.IntN(4)
				call := func(f *Filter) Result {
					if op == 0 {
						return Result{Seen: f.CheckAndTouchAt(h, w, at)}
					}
					return f.TouchAt(h, w, at)
				}
				ra := call(a)
				testNoLineBits = true
				rb := call(b)
				testNoLineBits = false
				if ra != rb {
					t.Fatalf("call %d on %#x at %d (newest %d): with the line bits %+v, without %+v", n, h, at, now, ra, rb)
				}
				if bg && rng.IntN(16) == 0 {
					a.placeNext(a.room.Load(), 0)
					testNoLineBits = true
					b.placeNext(b.room.Load(), 0)
					testNoLineBits = false
				}
				if n == ops/2 && !bg && !forceCT { // Background and ConstantTime filters take no snapshots
					for _, f := range fs {
						var buf bytes.Buffer
						if _, err := f.WriteTo(&buf); err != nil {
							t.Fatal(err)
						}
						if _, err := f.ReadFrom(&buf); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			if !slices.Equal(a.words, b.words) {
				t.Fatal("the tables differ")
			}
			if a.Evictions() != b.Evictions() || a.Folded() != b.Folded() || a.Promoted() != b.Promoted() || a.Waited() != b.Waited() {
				t.Fatalf("counters differ: evictions %d %d, folded %d %d, promoted %d %d, waited %d %d",
					a.Evictions(), b.Evictions(), a.Folded(), b.Folded(), a.Promoted(), b.Promoted(), a.Waited(), b.Waited())
			}
			t.Logf("flood %d keys, %d calls: %d lines skipped, %d evictions", flood, ops, skips, a.Evictions())
			switch {
			case forceCT && skips != 0: // TF_CT=1: every filter ConstantTime, which makes no line bits
				t.Fatalf("ConstantTime: %d lines skipped", skips)
			case !forceCT && skips == 0:
				t.Fatal("no search skipped a line")
			}
		})
	}
}

// TestLineBitsBytes: the bits count in Bytes() once they are made,
// except in the lab's tpnolinebytes build.
func TestLineBitsBytes(t *testing.T) {
	f, err := New(Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	before := f.Bytes()
	bits := f.lineBitsFor()
	want := before + 8*len(bits)
	if lineBytesOff {
		want = before
	}
	if got := f.Bytes(); got != want {
		t.Fatalf("Bytes %d with %d words of line bits, want %d", got, len(bits), want)
	}
	if len(bits) != int((f.lines+31)/32) {
		t.Fatalf("%d words of line bits for %d lines", len(bits), f.lines)
	}
}

// TestLineBitsOffUnderConstantTime: a ConstantTime filter neither makes nor
// reads the full-line bits, evicting or not: its search stays today's.
func TestLineBitsOffUnderConstantTime(t *testing.T) {
	f, err := New(Config{Capacity: 4096, Horizon: time.Minute, Resolution: time.Millisecond, ConstantTime: time.Microsecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	skips := 0
	testHookLineSkip = func() { skips++ }
	defer func() { testHookLineSkip = nil }()
	for i := range uint64(f.Slots() * 3) {
		f.TouchAt(mix64(i), 0, 1)
	}
	if f.Evictions() == 0 {
		t.Fatal("no evictions: the test exercises nothing")
	}
	if f.lineBits.Load() != nil || skips != 0 {
		t.Fatalf("ConstantTime: line bits made %v, %d lines skipped; want none", f.lineBits.Load() != nil, skips)
	}
}

// TestLineBitsOnFirstEviction: the bits come with a filter's first eviction,
// not its first search: a filter that searches but never evicts has none.
func TestLineBitsOnFirstEviction(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("ConstantTime makes no line bits; Background evicts in its own goroutine")
	}
	f := newTest(t, 4096, time.Minute)
	defer f.Close()
	for i := range uint64(f.Slots() * 85 / 100) {
		f.TouchAt(mix64(i), 0, 1)
	}
	if f.Relocations() == 0 || f.Evictions() != 0 {
		t.Fatalf("at 85%% load: %d relocations, %d evictions; want some and none", f.Relocations(), f.Evictions())
	}
	if f.lineBits.Load() != nil {
		t.Fatal("line bits made before the first eviction")
	}
	for i := uint64(1 << 40); f.Evictions() == 0; i++ {
		f.TouchAt(mix64(i), 0, 1)
	}
	if f.lineBits.Load() == nil {
		t.Fatal("no line bits after the first eviction")
	}
}

// TestQuarterNear: of the quarters with a 32-bit stamp, the one nearest to a
// tick's, on both sides of each multiple of 2^32.
func TestQuarterNear(t *testing.T) {
	f := &Filter{}
	f.horizon = 4 // quarters of 2 ticks
	for _, qt := range []uint64{0, 1, 1<<31 - 1, 1 << 31, 1<<32 - 1, 1 << 32, 1<<32 + 1, 3<<32 - 1, 3 << 32, 3<<32 + 5} {
		for _, d := range []int64{0, 1, 2, 1000, 1<<31 - 1} {
			for _, q := range []int64{int64(qt) + d, int64(qt) - d} {
				if q < 0 {
					continue
				}
				if got := f.quarterNear(uint64(q)&(1<<32-1), qt*2); got != uint64(q) {
					t.Errorf("at quarter %d, stamp of quarter %d read as %d", qt, q, got)
				}
			}
		}
	}
}
