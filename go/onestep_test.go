package temporalfilter

import (
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

// TestOneStepMatchesTouch: a filter with the one-step repeat and its twin
// without it (testNoOneStep, set around each of the twin's calls) answer
// every call alike and end with the same words, in each mode: any window,
// half a unit (the one-step never fires), a unit, the horizon, Background
// (the placer run at seeded points, as the one-thread fuzzer runs it), no
// hot entries, few, SpillMin 1 and 4, and long runs. The
// calls mix TouchAt, CheckAndTouchAt, TouchIfUnderAt (limits on both sides
// of the exact log's) and CountAt on 2,000 keys over about four horizons, a
// third of them the last call's key again in the same tick (fifteen in
// sixteen in long runs, which empty the drip field: next0 then leaves word0
// as it is). A quarter of the
// keys drawn are one of 8 heavy keys, which saturate and take hot entries;
// an eighth of the calls run at a clock up to two units behind (a drip log
// goes invalid there, and regrows).
func TestOneStepMatchesTouch(t *testing.T) {
	anyWindow := func(f *Filter, rng *rand.Rand) uint64 { return 1 + rng.Uint64N(f.horizon) }
	modes := []struct {
		name   string
		cfg    func(*Config)
		bg     bool
		window func(*Filter, *rand.Rand) uint64
		never  bool // the one-step must not fire
		runs   bool // the last call's key again in fifteen calls of sixteen
	}{
		{"any-window", nil, false, anyWindow, false, false},
		{"half-unit", nil, false, func(f *Filter, _ *rand.Rand) uint64 { return max(1, f.unit/2) }, true, false},
		{"unit", nil, false, func(f *Filter, _ *rand.Rand) uint64 { return f.unit }, false, false},
		{"horizon", nil, false, func(f *Filter, _ *rand.Rand) uint64 { return f.horizon }, false, false},
		{"background", nil, true, anyWindow, false, false},
		{"no-hot", func(c *Config) { c.Hot = -1 }, false, anyWindow, false, false},
		{"few-hot", func(c *Config) { c.Hot = 2 }, false, anyWindow, false, false},
		{"spill1", func(c *Config) { c.SpillMin = 1 }, false, anyWindow, false, false},
		{"spill4", func(c *Config) { c.SpillMin = 4 }, false, anyWindow, false, false},
		{"long-runs", nil, false, anyWindow, false, true},
	}
	ops := 100_000
	if testing.Short() {
		ops = 20_000
	}
	for mi, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			cfg := Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond}
			if m.cfg != nil {
				m.cfg(&cfg)
			}
			var fs [2]*Filter
			for j := range fs {
				f, err := New(cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if m.bg || forceBG { // also under TF_BG=1: no placer goroutine, so the twins stay in step
					f.bg, f.bgManual = true, true
				}
				fs[j] = f
			}
			a, b := fs[0], fs[1]
			fired := 0
			testHookOneStep = func() { fired++ }
			defer func() { testHookOneStep = nil }()
			rng := rand.New(rand.NewPCG(uint64(mi), 7))
			salt := rng.Uint64()
			now, at, h, w := uint64(1), uint64(1), uint64(0), uint64(1)
			hot, emptied := 0, 0
			canFire := dripOn && cpu.HasCAS2 && !forceCT // only where today's path swaps word0 and word1 (drip builds); never ConstantTime
			for n := range ops {
				if n == 0 || !m.runs && rng.IntN(3) > 0 || m.runs && rng.IntN(16) == 0 { // else the last call's key again, in the same tick
					h = mix64(salt ^ rng.Uint64N(2000))
					if rng.IntN(4) == 0 {
						h = mix64(salt ^ 1<<62 ^ rng.Uint64N(8))
					}
					w = m.window(a, rng)
					now += rng.Uint64N(8)
					at = now
					if rng.IntN(8) == 0 {
						at = now - min(now-1, rng.Uint64N(2*a.unit))
					}
				}
				op, limit := rng.IntN(20), 1+rng.Uint64N(40)
				call := func(f *Filter) (Result, bool) {
					switch {
					case op < 10:
						return f.TouchAt(h, w, at), true
					case op < 14:
						return Result{}, f.CheckAndTouchAt(h, w, at)
					case op < 17:
						return f.TouchIfUnderAt(h, w, limit, at)
					default:
						return f.CountAt(h, w, at), true
					}
				}
				take := false // a TouchAt whose slot meets every one of the one-step's conditions
				if op < 10 && canFire && min(w, a.horizon) >= a.unit {
					if i, _ := a.locateAt(h, fingerprint(h), tag(h)); i >= 0 {
						w0, w1 := a.words[i], a.words[i+1]
						c := w1 & regMask
						take = w0&tsMask == at && w0&satBit == 0 && !isHot(w1) && 0 < c && c < satPerUnit-1 && dripOf(w0)&dripV != 0
						if take && a.next0(w0, at) == w0 {
							emptied++
						}
					}
				}
				f0 := fired
				ra, oka := call(a)
				if take && fired == f0 {
					t.Fatalf("call %d on %#x at %d: a repeat meeting every condition, not taken by the one-step (%d with an emptied drip field so far)",
						n, h, at, emptied)
				}
				testNoOneStep = true
				rb, okb := call(b)
				testNoOneStep = false
				if ra != rb || oka != okb {
					t.Fatalf("call %d (op %d, limit %d) on %#x at %d (newest %d), window %d: with the one-step %+v %v, without %+v %v",
						n, op, limit, h, at, now, w, ra, oka, rb, okb)
				}
				if i, _ := a.locateAt(h, fingerprint(h), tag(h)); i >= 0 && isHot(atomic.LoadUint64(&a.words[i+1])) {
					hot++
				}
				if (m.bg || forceBG) && rng.IntN(16) == 0 {
					a.placeNext(a.room.Load(), 0)
					b.placeNext(b.room.Load(), 0)
				}
			}
			if !slices.Equal(a.words, b.words) {
				t.Fatal("the tables differ")
			}
			if ga, gb := a.gh.Load(), b.gh.Load(); (ga == nil) != (gb == nil) || ga != nil && !slices.Equal(ga.words, gb.words) {
				t.Fatal("the overflow tables differ")
			}
			if a.Evictions() != b.Evictions() || a.Folded() != b.Folded() || a.Promoted() != b.Promoted() || a.Waited() != b.Waited() {
				t.Fatalf("counters differ: evictions %d %d, folded %d %d, promoted %d %d, waited %d %d",
					a.Evictions(), b.Evictions(), a.Folded(), b.Folded(), a.Promoted(), b.Promoted(), a.Waited(), b.Waited())
			}
			if pa, pb := a.pushCounts(), b.pushCounts(); pa != pb { // tfpush builds (lab/sw W13): the push tallied as today's path tallies it
				t.Fatalf("push tallies differ: with the one-step %v, without %v", pa.N, pb.N)
			}
			t.Logf("%d one-step swaps in %d calls, %d on a key with a hot entry, %d on an emptied drip field", fired, ops, hot, emptied)
			if hot == 0 && cfg.Hot >= 0 {
				t.Fatal("no key took a hot entry")
			}
			if (m.never || !canFire) && fired != 0 || !m.never && canFire && fired == 0 {
				t.Fatalf("%d one-step swaps (never: %v)", fired, m.never)
			}
			if m.runs && canFire && emptied == 0 {
				t.Fatal("no repeat on an emptied drip field")
			}
		})
	}
}

// TestOneStepFires: 100 keys touched 20 times each in one tick. The first
// touch claims the slot; each later one counts by the one-step while the
// register's newest bucket can take one more, the drip field emptied or not:
// satPerUnit-2 of them a key, or all 19.
func TestOneStepFires(t *testing.T) {
	f, err := New(Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fired := 0
	testHookOneStep = func() { fired++ }
	defer func() { testHookOneStep = nil }()
	before := tpGet(tpOneStep)
	const keys, touches = 100, 20
	now := uint64(1000)
	want := 0 // the repeats whose slot, read before the touch, meets every condition
	for k := range keys {
		h := mix64(uint64(k) + 1)
		for j := range touches {
			if i, _ := f.locateAt(h, fingerprint(h), tag(h)); i >= 0 {
				w0, w1 := f.words[i], f.words[i+1]
				c := w1 & regMask
				if dripOn && cpu.HasCAS2 && !forceCT && w0&tsMask == now && w0&satBit == 0 && !isHot(w1) &&
					0 < c && c < satPerUnit-1 && dripOf(w0)&dripV != 0 {
					want++
				}
			}
			if r := f.TouchAt(h, f.horizon, now); r.Count != j+1 || r.Upper != j+1 || !r.Seen && j > 0 {
				t.Fatalf("key %d, touch %d: %+v", k, j+1, r)
			}
		}
	}
	if fired != want {
		t.Fatalf("%d one-step swaps, want %d", fired, want)
	}
	if dripOn && cpu.HasCAS2 && !forceCT && want != keys*min(touches-1, satPerUnit-2) {
		t.Fatalf("%d one-step swaps for %d keys' %d repeats each: a repeat refused", want, keys, touches-1)
	}
	if got := tpGet(tpOneStep) - before; tpCount && got != uint64(want) {
		t.Fatalf("tpcount: %d one-step swaps, want %d", got, want)
	}
}

// TestOneStepRetryTakesTodaysPath: another touch of the key between the
// one-step's loads and its swap fails the swap, and the touch counts by
// today's path: each touch counted once.
func TestOneStepRetryTakesTodaysPath(t *testing.T) {
	if !cpu.HasCAS2 || !dripOn {
		t.Skip("no 16-byte swap, or no drip log (the one-step is off)")
	}
	if forceCT {
		t.Skip("TF_CT=1: every filter ConstantTime, where the one-step never fires")
	}
	f, err := New(Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h, now := mix64(42), uint64(1000)
	for range 3 {
		f.TouchAt(h, f.horizon, now)
	}
	ran := false
	testHookOneStep = func() {
		testHookOneStep = nil
		ran = true
		f.TouchAt(h, f.horizon, now)
	}
	defer func() { testHookOneStep = nil }()
	r := f.TouchAt(h, f.horizon, now)
	if !ran {
		t.Fatal("the one-step didn't reach its swap")
	}
	if r.Count != 5 || r.Upper != 5 {
		t.Fatalf("the touch after the interleaved one reads %+v, want a count of 5", r)
	}
	if c := f.CountAt(h, f.horizon, now); c.Count != 5 {
		t.Fatalf("the key counts %+v, want 5", c)
	}
}

// TestOneStepRefuses: oneStep refuses a slot that breaks any one of its
// conditions, and leaves it as it was; the unchanged slot it counts. One-thread
// runs can't reach some of these (word1 held by a writer mid-move: a busy tag;
// a drip log invalid at a same-tick repeat), so each is set by hand.
func TestOneStepRefuses(t *testing.T) {
	if !cpu.HasCAS2 || !dripOn {
		t.Skip("no 16-byte swap, or no drip log (the one-step is off)")
	}
	f, err := New(Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h, now := mix64(7), uint64(1000)
	for range 3 {
		f.TouchAt(h, f.horizon, now)
	}
	fp, tg := fingerprint(h), tag(h)
	i, fpd := f.locateAt(h, fp, tg)
	if i < 0 {
		t.Fatal("the key isn't in the table")
	}
	w0, w1 := f.words[i], f.words[i+1]
	if w0>>47 != fpd {
		t.Fatalf("word0 %#x doesn't hold the key's fingerprint %#x", w0, fpd)
	}
	cases := []struct {
		name      string
		n0, n1    uint64
		stale     uint64 // the caller's word0 is n0 ^ stale: a slot that no longer holds it
		window, t uint64
		skip      bool
	}{
		{"a word0 the slot no longer holds", w0, w1, 2 << 47, f.horizon, now, false},
		{"another key's tag", w0, w1 ^ 1<<tagShift, 0, f.horizon, now, false},
		{"word1 held by a writer", w0, tagBusy<<tagShift | w1&regMask, 0, f.horizon, now, false},
		{"a hot entry", w0, w1&^regMask | 1<<bucketBits0, 0, f.horizon, now, false},
		{"an earlier tick", w0&^tsMask | (now - 1), w1, 0, f.horizon, now, false},
		{"saturated", w0 | satBit, w1, 0, f.horizon, now, false},
		{"an empty register", w0, w1 &^ regMask, 0, f.horizon, now, false},
		{"a full bucket", w0, w1&^regMask | (satPerUnit - 1), 0, f.horizon, now, false},
		{"a window under a unit", w0, w1, 0, f.unit - 1, now, false},
		{"an invalid drip log", w0 &^ (dripV << dripShift), w1, 0, f.horizon, now, false},
	}
	for _, c := range cases {
		if c.skip {
			continue
		}
		f.words[i], f.words[i+1] = c.n0, c.n1
		if _, ok := f.oneStep(i, c.n0^c.stale, tg, c.window, c.t, true, &pushTally{}); ok {
			t.Errorf("%s: the one-step counted", c.name)
		}
		if f.words[i] != c.n0 || f.words[i+1] != c.n1 {
			t.Errorf("%s: the slot changed to %#x %#x", c.name, f.words[i], f.words[i+1])
		}
	}
	f.words[i], f.words[i+1] = w0, w1
	if r, ok := f.oneStep(i, w0, tg, f.horizon, now, true, &pushTally{}); !ok || r.Count != 4 || r.Upper != 4 || !r.Seen {
		t.Fatalf("the slot as it was: %+v %v, want a count of 4", r, ok)
	}
}

// TestOneStepEmptiedLog: a same-tick repeat whose drip field has emptied
// (next0 leaves word0 as it is) counts by the one-step: its swap writes
// word0 back as it was and word1 + 1, the slot today's path leaves with its
// one swap of word1.
func TestOneStepEmptiedLog(t *testing.T) {
	if !cpu.HasCAS2 || !dripOn {
		t.Skip("no 16-byte swap, or no drip log (the one-step is off)")
	}
	f, err := New(Config{Capacity: 1024, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h, now := mix64(7), uint64(1000)
	for range 3 {
		f.TouchAt(h, f.horizon, now)
	}
	tg := tag(h)
	i, _ := f.locateAt(h, fingerprint(h), tg)
	if i < 0 {
		t.Fatal("the key isn't in the table")
	}
	w0, w1 := f.words[i]&^(dripMask<<dripShift), f.words[i+1]
	if dripOf(w0)&dripV == 0 || f.next0(w0, now) != w0 {
		t.Fatalf("word0 %#x: not a valid log whose field has emptied", w0)
	}
	f.words[i] = w0
	if r, ok := f.oneStep(i, w0, tg, f.horizon, now, true, &pushTally{}); !ok || r.Count != 4 || r.Upper != 4 || !r.Seen {
		t.Fatalf("an emptied field: %+v %v, want a count of 4", r, ok)
	}
	if f.words[i] != w0 || f.words[i+1] != w1+1 {
		t.Fatalf("the slot is %#x %#x, want %#x %#x", f.words[i], f.words[i+1], w0, w1+1)
	}
}
