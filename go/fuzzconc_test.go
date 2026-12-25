package temporalfilter

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestFuzzConcurrent (TF_CFUZZ=<duration>, e.g. 10m) is the soak
// (TestStressSoak) over the fuzzer's configurations (fuzzConfig: load,
// stash, overflow table, hot entries, horizon), with ConstantTime
// (functional, as TF_CT=1 runs it) or Background (its placer a goroutine)
// in some cases. A case runs 2 to 2×GOMAXPROCS goroutines on one filter.
// Each owns its keys, so it knows their true counts: it touches, counts and
// batches them (repeats included) at a shared clock that the goroutines move
// on, reading it with a lag of up to two units, and checks Upper on every
// Touch and Count as TestFuzzUpper does, with its documented exceptions, and
// that no call answers unseen for a key with events in the window.
// One operation in eight is on a few keys every goroutine shares, so a key's
// reads race its touches; a Count of a shared key must cover the events whose
// touches returned before it began. Events a call at the newest clock any
// call has used could have expired are left out of the truth. With
// TF_CFUZZ_STRAGGLE=1, goroutine 0 of every case is a straggler, its calls
// half a horizon to a horizon behind the clock. With TF_CFUZZ_TAGS=n,
// every key's tag is one of n values and its fingerprint unique in the
// case, and capacity at most 4096 (tagAmp). A case's configuration and
// streams come from its seed (TF_CFUZZ_SEED, default 1, for the first), but
// its run depends on its races: TF_CFUZZ_CASE=<seed> runs one case
// TF_CFUZZ_RUNS times (default 20).
//
// On each goroutine's own keys (not the shared keys, nor a straggler's) it
// also checks the other direction, as TestFuzzUpper's high does (lab/sw
// W10; countcheck_test.go): an answer's Upper, the overflow table's part
// aside, counts no event from further back than the window reaches by
// reach; and when a case's goroutines are done, at rest, every live key's
// drip log (with tfdrip) holds no more events from any quantum on than the
// key had. Both are off with TF_CFUZZ_TAGS, where a same-tag hand-over is
// made common, which reads one high (claims A29).
//
// W10b: the overflow table's part is the one the call added (recordParts),
// and a case goes on past a failure: every failing answer and log is
// counted by kind, the first of each kind reported.
func TestFuzzConcurrent(t *testing.T) {
	if s := os.Getenv("TF_CFUZZ_CASE"); s != "" {
		seed, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		runs, _ := strconv.Atoi(os.Getenv("TF_CFUZZ_RUNS"))
		if runs <= 0 {
			runs = 20
		}
		recordParts(t)
		var sum fuzzResult
		for range runs {
			r := cfuzzCase(seed)
			sum.add(r)
			if len(r.fails) > 0 {
				t.Fatalf("case %d: %s", seed, r.failures())
			}
		}
		t.Logf("case %d: %s; %s; %s", seed, sum.summary(), sum.w10b(), sum.w13())
		return
	}
	d, err := time.ParseDuration(os.Getenv("TF_CFUZZ"))
	if err != nil || d <= 0 {
		t.Skip("set TF_CFUZZ=<duration> to run")
	}
	recordParts(t)
	seed := uint64(1)
	if s := os.Getenv("TF_CFUZZ_SEED"); s != "" {
		if seed, err = strconv.ParseUint(s, 10, 64); err != nil {
			t.Fatal(err)
		}
	}
	first := seed
	var sum fuzzResult
	// lab/sw W16: TF_CFUZZ_STOP=1 ends the soak at the first failing case once
	// the guard the build takes out has reached (w16SwitchReach): by then
	// the failure is that guard's to explain. Without the variable, or in a
	// build that takes no guard out, the loop runs its duration as before.
	stopAtCatch := os.Getenv("TF_CFUZZ_STOP") == "1"
	t0 := time.Now()
	for ; time.Since(t0) < d; seed++ {
		r := cfuzzCase(seed)
		sum.add(r)
		if len(r.fails) > 0 {
			t.Errorf("case %d: %s", seed, r.failures())
			if stopAtCatch && w16SwitchReach() > 0 {
				seed++ // the failing case is counted in the line below
				break
			}
		}
	}
	el := time.Since(t0)
	t.Logf("%d cases from seed %d in %v (%.1f M ops/s): %s; %s; %s", seed-first, first, el.Round(time.Second),
		float64(sum.ops)/el.Seconds()/1e6, sum.summary(), sum.w10b(), sum.w13())
}

// failed counts a failure of kind in a concurrent case and keeps the first
// of each kind, formatted only then (W10b: a case goes on past a failure).
func (r *fuzzResult) failed(kind string, msg func() string) {
	if r.fails == nil {
		r.fails, r.firsts = map[string]uint64{}, map[string]string{}
	}
	if r.fails[kind]++; r.fails[kind] == 1 {
		r.firsts[kind] = msg()
	}
}

// failures lists a case's failures: how many of each kind, and the first.
func (r *fuzzResult) failures() string {
	kinds := slices.Sorted(maps.Keys(r.fails))
	var s []string
	for _, k := range kinds {
		s = append(s, fmt.Sprintf("%d %s (first: %s)", r.fails[k], k, r.firsts[k]))
	}
	out := strings.Join(s, "; ")
	if r.desc != "" {
		out += "; " + r.desc
	}
	return out
}

// w10b summarizes the concurrent fuzzer's W10b checks.
func (r *fuzzResult) w10b() string {
	return fmt.Sprintf("W10b: %d answers' Upper checked against the events in their reach (%d with an overflow table's part, as the call added it, taken out; %d over for a key whose identity another shares; %d set apart, their record taken over by another key's call), %d over; at rest, %d keys' drip logs checked (%d saying nothing or absent; %d over for a key whose identity another shares), %d over; failing answers and logs by kind: high %d, part over Upper %d, low %d, shared low %d, log %d, other %d",
		r.high, r.highGhost, r.highShared, r.taken, r.fails["high"], r.logs, r.logVacuous, r.logShared, r.fails["log"],
		r.fails["high"], r.fails["part over Upper"], r.fails["low"], r.fails["shared low"], r.fails["log"], r.fails["New"]+r.fails["occupancy"])
}

// w13 summarizes the concurrent fuzzer's W13 push counts, by mode.
func (r *fuzzResult) w13() string {
	if !pushOn {
		return "W13: no push count (built without tfpush and tfdrip)"
	}
	return fmt.Sprintf("W13: push counts: plain {%v}; ConstantTime {%v}; Background {%v}; cases with a touch twice %d",
		r.push[0], r.push[1], r.push[2], r.fails["push twice"])
}

// cfuzzCase runs one concurrent case.
func cfuzzCase(seed uint64) (res fuzzResult) {
	rng := rand.New(rand.NewPCG(seed, 0xc0_f022))
	cfg, capacity, H := fuzzConfig(rng, &res)
	amp := newTagAmp("TF_CFUZZ_TAGS")
	if amp != nil { // fewer than 65,536 keys a case
		capacity = min(capacity, 4096)
		cfg.Capacity = capacity
	}
	var clock, newest atomic.Uint64 // the clock callers read; the newest any call has used
	clock.Store(1 + rng.Uint64N(1<<30))
	newest.Store(clock.Load())
	cfg.Clock = clock.Load
	mode := rng.IntN(5)
	if mode == 1 {
		cfg.Background, res.bg = true, 1
	}
	f, err := New(cfg)
	if err != nil {
		res.failed("New", func() string {
			return fmt.Sprintf("New(%+v): %v", cfg, err)
		})
		return res
	}
	defer f.Close()
	if mode == 0 {
		f.ct, f.bg, res.ct = true, false, 1 // as New: no Background with it (TF_BG)
	}
	workers := 2 + rng.IntN(2*runtime.GOMAXPROCS(0)-1)
	ops := 1 << (13 + rng.IntN(5)) // per goroutine: 8K .. 128K
	maxLag := []uint64{0, 2, f.unit, 2 * f.unit}[rng.IntN(4)]
	// Operations per horizon, all goroutines together, from idle to a flood
	// of 64x the capacity; the pool of live keys cycles across the capacity.
	perH := float64(capacity) * []float64{0.25, 1, 4, 16, 64}[rng.IntN(5)]
	desc := fmt.Sprintf("config %+v ct %v bg %v goroutines %d horizon %d ticks unit %d lag <= %d ops/horizon %.0f",
		cfg, f.ct, f.bg, workers, H, f.unit, maxLag, perH)
	sh := &cfuzzShared{keys: make([]uint64, 1+rng.IntN(16)), tr: &fuzzTruth{ev: map[uint64][]uint64{}, horizon: H}}
	straggle := os.Getenv("TF_CFUZZ_STRAGGLE") != ""
	if straggle {
		desc += " straggler"
	}
	res.desc = desc
	for i := range sh.keys {
		sh.keys[i] = amp.h(mix64(1<<62|uint64(i)), nil)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	trs := make([]*fuzzTruth, workers) // each goroutine's events, for the logs' check at rest
	for g := range workers {
		wseed := rng.Uint64()
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, tr := cfuzzWorker(f, uint64(g), wseed, ops, capacity/workers+1, H, maxLag, perH, straggle && g == 0, &clock, &newest, sh, amp)
			trs[g] = tr
			mu.Lock()
			defer mu.Unlock()
			res.add(r)
		}()
	}
	wg.Wait()
	if pushOn { // W13: every touch's stores of its push, by the case's mode
		pc := f.pushCounts()
		res.push[[]int{1, 2, 0, 0, 0}[mode]].add(pc)
		if pc.N[pcTwice] > 0 {
			res.failed("push twice", func() string {
				return fmt.Sprintf("%d touches stored their push twice; first: %s", pc.N[pcTwice], pc.First)
			})
		}
	}
	if amp == nil { // W10: every live key's drip log, at rest (W10b: every over counted, whatever failed before)
		now := newest.Load()
		for g, tr := range trs {
			if straggle && g == 0 {
				continue
			}
			for h, l := range tr.ev {
				if len(l) == 0 || now-l[len(l)-1] > H {
					continue
				}
				m, ok := f.logHigh(h, now, maxLag, l)
				if !ok {
					res.logVacuous++
					continue
				}
				res.logs++
				switch {
				case m == "":
				case f.sharesIdentity(h, tr.ev):
					res.logShared++
				default:
					res.failed("log", func() string {
						return fmt.Sprintf("at rest, goroutine %d's key %x: %s; events %v; %s", g, h, m, tail(l, 12), f.whereIs(h, now))
					})
				}
			}
		}
	}
	res.evictions, res.folded, res.promoted, res.waited = f.Evictions(), f.Folded(), f.Promoted(), f.Waited()
	for t0 := time.Now(); f.placing.Load(); time.Sleep(100 * time.Microsecond) { // Background: the placer is moving keys
		if time.Since(t0) > 10*time.Second {
			res.failed("placer", func() string {
				return fmt.Sprintf("the placer still runs after 10 s, %d keys waiting", f.Waiting())
			})
			return res
		}
	}
	if bad := hotRefs(f); bad != "" {
		res.failed("hot refs", func() string { return bad })
	}
	if occ := f.Occupancy(newest.Load()); occ > f.Slots() {
		res.failed("occupancy", func() string {
			return fmt.Sprintf("occupancy %d > %d slots", occ, f.Slots())
		})
	}
	return res
}

// cfuzzShared: the keys every goroutine of a case touches and counts, and
// their events whose touches have returned.
type cfuzzShared struct {
	keys []uint64
	mu   sync.Mutex
	tr   *fuzzTruth
}

func (s *cfuzzShared) add(h, ts uint64) {
	s.mu.Lock()
	s.tr.add(h, ts)
	s.mu.Unlock()
}

// snapshot is h's events so far, as a truth of its own.
func (s *cfuzzShared) snapshot(h uint64) *fuzzTruth {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &fuzzTruth{ev: map[uint64][]uint64{h: append([]uint64(nil), s.tr.ev[h]...)}, horizon: s.tr.horizon}
}

// cfuzzWorker is one goroutine of a concurrent case: ops operations on its
// own keys (g in the top bits), share its share of the capacity, and on the
// shared keys. A straggler's calls run half a horizon to a horizon behind the
// clock: a caller descheduled that long, or one passing its own timestamps.
// Its events stay in the truth while a horizon of the newest clock holds
// them; its touches then race inserts and sweeps that see its keys expired.
func cfuzzWorker(f *Filter, g, seed uint64, ops, share int, H, maxLag uint64, perH float64, straggler bool, clock, newest *atomic.Uint64, sh *cfuzzShared, amp *tagAmp) (res fuzzResult, tr *fuzzTruth) {
	rng := rand.New(rand.NewPCG(seed, g))
	cache := map[uint64]uint64{}
	key := func(k uint64) uint64 { return amp.h(mix64(g<<48^k), cache) }
	heavy := make([]uint64, 1+rng.IntN(4))
	for i := range heavy {
		heavy[i] = key(1<<40 | uint64(i))
	}
	// W10's checks: on this goroutine's own keys, unless it straggles or tags are amplified
	cc, reach := amp == nil && !straggler, f.countReach(maxLag)
	tr = &fuzzTruth{ev: map[uint64][]uint64{}, horizon: H, newest: newest.Load(), keep: reach + maxLag}
	tr.latest = newest.Load
	pools := []float64{0.25, 0.5, 1, 2, 4, 8}
	pool, phaseLeft := uint64(share), 0
	tick, acc := float64(H)/perH, 0.0
	trimAt := tr.newest + H
	hs := make([]uint64, 16)
	out := make([]bool, 16)
	cnt := make([]int, 16)
	// arm readies h's record of the overflow table's part before a checked
	// call (W10b; countcheck_test.go)
	arm := func(h uint64) {
		if cc {
			armPart(h)
		}
	}
	// check checks a call's answer r for h; a failure is counted and the
	// goroutine goes on (W10b)
	check := func(op string, h, window, now uint64, r Result) {
		res.checks++
		if gh, mine := partOf(h); cc && !mine { // W10b: the record another key's call took over
			res.taken++
		} else if cc { // W10b: Upper, the overflow table's part as the call added it aside, within the events of the window's reach
			res.high++
			if gh > 0 {
				res.highGhost++
			}
			if gh > r.Upper { // the record can't be the call's part: it would hide an over
				res.failed("part over Upper", func() string {
					return fmt.Sprintf("goroutine %d op %d %s: the overflow table's part %d > Upper (result %+v); key %x", g, res.ops, op, gh, r, h)
				})
			}
			if m := f.countHigh(r, gh, tr.ev[h], window, now, maxLag); m != "" {
				if f.sharesIdentity(h, tr.ev) {
					res.highShared++
				} else {
					res.failed("high", func() string {
						return fmt.Sprintf("goroutine %d op %d %s: %s (result %+v); key %x window %d now %d newest %d; events %v; %s",
							g, res.ops, op, m, r, h, window, now, tr.newest, tail(tr.ev[h], 12), f.whereIs(h, now))
					})
				}
			}
		}
		if r.Saturated {
			res.sat++
			return
		}
		if lo := now - min(now, min(window, H)+reach); amp != nil && !straggler && r.Upper > tr.since(h, lo) {
			if bad := f.readsHigh(h, window, now, tr.since(h, lo)); bad != "" {
				res.failed("high under shared tags", func() string {
					return fmt.Sprintf("goroutine %d op %d %s: %s events back to %d (result %+v); key %x window %d now %d; events %v; %s",
						g, res.ops, op, bad, lo, r, h, window, now, tail(tr.ev[h], 12), f.whereIs(h, now))
				})
			}
		}
		tr.newest = max(tr.newest, newest.Load()) // a call at this clock may have expired older events
		exact := tr.count(h, window, now)
		if r.Upper >= exact {
			return
		}
		switch {
		case f.floorLive(h, window, now):
			res.floored++
		case f.skW == 0 && f.lostRecently(now):
			res.lostLow++
		default:
			// as in missed: the clock may have moved on since it was read above
			tr.newest = max(tr.newest, newest.Load())
			if exact = tr.count(h, window, now); r.Upper >= exact {
				return
			}
			res.failed("low", func() string {
				return fmt.Sprintf("goroutine %d op %d %s: Upper %d < true %d (result %+v); key %x window %d now %d newest %d; events %v; %s",
					g, res.ops, op, r.Upper, exact, r, h, window, now, tr.newest, tail(tr.ev[h], 12), f.whereIs(h, now))
			})
		}
	}
	seen := func(op string, h, window, now uint64, got bool) { // before the touch goes into tr
		tr.newest = max(tr.newest, newest.Load())
		if bad := tr.missed(f, op, h, window, now, got); bad != "" {
			res.failed("unseen", func() string { return fmt.Sprintf("goroutine %d op %d %s", g, res.ops, bad) })
		}
	}
	for ; res.ops < uint64(ops); res.ops++ {
		if phaseLeft == 0 {
			pool = max(1, uint64(pools[rng.IntN(len(pools))]*float64(share)))
			phaseLeft = 1 + rng.IntN(4*share)
		}
		phaseLeft--
		acc += tick * 2 * rng.Float64()
		if acc >= 1 {
			clock.Add(uint64(acc))
			acc -= float64(uint64(acc))
		}
		if rng.Float64()*perH < 0.1 {
			clock.Add(1 + rng.Uint64N(3*H))
		}
		now := clock.Load()
		if maxLag > 0 && rng.IntN(4) == 0 {
			now -= rng.Uint64N(maxLag + 1)
		}
		if straggler {
			now -= min(now-1, H/2+rng.Uint64N(H/2+1))
		}
		for n := newest.Load(); now > n && !newest.CompareAndSwap(n, now); n = newest.Load() {
		}
		tr.newest = max(tr.newest, now)
		window := 1 + rng.Uint64N(H+H/4)
		if rng.IntN(8) == 0 { // a shared key
			h := sh.keys[rng.IntN(len(sh.keys))]
			op := rng.IntN(4)
			switch op {
			case 0:
				f.TouchAt(h, window, now)
			case 1:
				f.CheckAndTouchAt(h, window, now)
			case 2:
				f.TouchAndCountAt(h, window, now)
			default:
				before := sh.snapshot(h) // touches that returned before the count began
				r := f.CountAt(h, window, now)
				if r.Saturated {
					res.checks++
					res.sat++
					break
				}
				before.newest = max(tr.newest, newest.Load())
				if exact := before.count(h, window, now); r.Upper < exact && !f.floorLive(h, window, now) && !(f.skW == 0 && f.lostRecently(now)) {
					res.failed("shared low", func() string {
						return fmt.Sprintf("goroutine %d op %d shared Count: Upper %d < true %d (result %+v); key %x window %d now %d newest %d; events %v; %s",
							g, res.ops, r.Upper, exact, r, h, window, now, before.newest, tail(before.ev[h], 12), f.whereIs(h, now))
					})
				}
				res.checks++
			}
			if op < 3 {
				sh.add(h, now)
			}
			if res.ops%4096 == 0 {
				sh.mu.Lock()
				sh.tr.newest = max(sh.tr.newest, newest.Load())
				sh.tr.trim()
				sh.mu.Unlock()
			}
			continue
		}
		var h uint64
		if rng.IntN(16) == 0 {
			h = heavy[rng.IntN(len(heavy))]
		} else {
			h = key(rng.Uint64N(pool))
		}
		switch op := rng.IntN(100); {
		case op < 40:
			tr.add(h, now)
			arm(h)
			r := f.TouchAt(h, window, now)
			check("Touch", h, window, now, r)
		case op < 45:
			n := 1 + rng.IntN(64)
			for range n {
				f.TouchAt(h, 0, now)
				tr.add(h, now)
			}
			res.ops += uint64(n - 1)
		case op < 50:
			seen("CheckAndTouch", h, window, now, f.CheckAndTouchAt(h, window, now))
			tr.add(h, now)
		case op < 55:
			s, _ := f.TouchAndCountAt(h, window, now)
			seen("TouchAndCount", h, window, now, s)
			tr.add(h, now)
		case op < 85:
			arm(h)
			r := f.CountAt(h, window, now)
			check("Count", h, window, now, r)
		case op < 90:
			seen("Contains", h, window, now, f.ContainsAt(h, window, now))
			seen("VelocityCount", h, window, now, f.VelocityCountAt(h, window, now) > 0)
			res.ops++
		case op < 97: // a batch of 16, drawn from 4 to 16 keys
			ks := make([]uint64, 4+rng.IntN(13))
			for i := range ks {
				if rng.IntN(2) == 0 {
					ks[i] = heavy[rng.IntN(len(heavy))]
				} else {
					ks[i] = key(rng.Uint64N(pool))
				}
			}
			for i := range hs {
				hs[i] = ks[rng.IntN(len(ks))]
			}
			if rng.IntN(2) == 0 {
				f.CheckAndTouchBatch(hs, window, now, out)
			} else {
				f.TouchAndCountBatch(hs, window, now, out, cnt)
			}
			for i, x := range hs { // in order: a repeat has the batch's earlier touch
				seen("batch", x, window, now, out[i])
				tr.add(x, now)
			}
			f.VelocityCountBatch(hs, window, now, cnt)
			res.ops++
		default:
			f.decayStep(now, uint64(1+rng.IntN(16)))
		}
		if tr.newest >= trimAt && len(tr.ev) > 0 {
			tr.trim()
			trimAt = tr.newest + H
		}
	}
	return res, tr
}

// readsHigh says whether h's register counts more than its had events ("" if
// not), for a key only the caller touches and no other key's identity
// (TF_CFUZZ_TAGS): a race must not count one key's event for another (claims
// A29). The overflow table's part, which counts other keys' too, is taken
// out; it is read before and after the count, which is taken again if other
// callers moved it meanwhile.
func (f *Filter) readsHigh(h, window, now uint64, had int) string {
	part := func() int {
		g := f.gh.Load()
		if g == nil {
			return 0
		}
		s, _ := g.estimate(f.stashID(h, fingerprint(h), tag(h)), min(window, f.horizon), now)
		return s.Upper
	}
	for range 8 {
		p := part()
		r := f.CountAt(h, window, now)
		if part() != p {
			continue
		}
		if !r.Saturated && r.Upper-p > had {
			return fmt.Sprintf("Upper %d (the overflow's %d) > %d", r.Upper, p, had)
		}
		return ""
	}
	return ""
}

// An answer is not wrong about events that had expired by the newest clock when
// the check counts them: another thread may have moved it past them since.
func TestFuzzCheckRecountsAfterExcuses(t *testing.T) {
	f := newTest(t, 1000, time.Minute)
	const at = 1000
	h := mix64(1)
	tr := &fuzzTruth{ev: map[uint64][]uint64{h: {at}}, horizon: f.horizon, newest: at}
	if tr.missed(f, "Contains", h, f.horizon, at, false) == "" {
		t.Error("a key with an event in the window, answered unseen, goes unreported")
	}
	tr.latest = func() uint64 { return at + 2*f.horizon + 1 }
	if bad := tr.missed(f, "Contains", h, f.horizon, at, false); bad != "" {
		t.Error("reported though its events had expired by the newest clock: " + bad)
	}
}
