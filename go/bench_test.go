package temporalfilter

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const benchKeys = 1 << 20 // 1M live keys: a table of 18.8 MiB (1.23M slots)

func benchFilter(b *testing.B) (*Filter, []uint64) {
	f, err := New(Config{Capacity: benchKeys, Horizon: time.Minute})
	if err != nil {
		b.Fatal(err)
	}
	hs := make([]uint64, benchKeys)
	for i := range hs {
		hs[i] = mix64(uint64(i))
		f.CheckAndTouchAt(hs[i], 0, 1000)
	}
	return f, hs
}

// Hit path on a cold table: one random cache-line miss per op.
func BenchmarkCheckAndTouchHit(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouchAt(hs[i&(benchKeys-1)], w, 2000+uint64(i>>10))
	}
	c.report(b)
}

func BenchmarkCheckAndTouchMissInsert(b *testing.B) {
	f, _ := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouchAt(mix64(uint64(benchKeys+i)), w, 2000+uint64(i>>10))
	}
	c.report(b)
}

func BenchmarkTouchAndCount(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.TouchAndCountAt(hs[i&(benchKeys-1)], w, 2000+uint64(i>>10))
	}
	c.report(b)
}

// TouchIfUnderAt on TouchAndCount's keys, under a limit no key reaches: a
// stripe lock, a count and a touch per call (claims A45).
func BenchmarkTouchIfUnder(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.TouchIfUnderAt(hs[i&(benchKeys-1)], w, 1<<30, 2000+uint64(i>>10))
	}
	c.report(b)
}

// A touch that starts a unit on every call: TouchAndCount's keys, each
// touched once a round, the clock a unit on each round, so each touch moves
// the slot's last touch and register together (realign; claims D29).
func BenchmarkTouchNewUnit(b *testing.B) {
	f, hs := benchFilter(b)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouchAt(hs[i&(benchKeys-1)], 0, 1000+f.unit*uint64(1+i>>20))
	}
	c.report(b)
}

// TouchIfUnderAt under 1 s / 5 on 1,024 of TouchAndCount's keys, each asked
// about twice its limit: refused in doubt, a key gets a buzz entry, and
// most calls are then decided by its log (claims A46). An admitted call
// touches, so admitted/op says how much of the cost is admissions.
func BenchmarkTouchIfUnderBuzz(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(time.Second)
	admitted := 0
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		if _, ok := f.TouchIfUnderAt(hs[i&1023], w, 5, 2000+100*uint64(i)); ok {
			admitted++
		}
	}
	c.report(b)
	b.ReportMetric(float64(admitted)/float64(b.N), "admitted/op")
}

// TouchIfUnderAt under a limit a log could decide (16) that no key reaches,
// once one key's uncertain refusal has allocated a buzz table: what every
// such call pays to find it holds no entry (claims A46).
func BenchmarkTouchIfUnderTable(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(time.Second)
	h := mix64(1 << 62) // 1 event in unit 0, 1 in unit 1, asked where 1 s cuts unit 0: refused in doubt
	f.TouchIfUnderAt(h, w, 2, 1_000_000)
	f.TouchIfUnderAt(h, w, 2, 2_600_000)
	f.TouchIfUnderAt(h, w, 2, 3_000_000)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.TouchIfUnderAt(hs[i&(benchKeys-1)], w, 16, 4_000_000+uint64(i>>10))
	}
	c.report(b)
}

// BenchmarkTouchIfUnderTable once 16,384 keys' uncertain refusals have put
// entries in every block, so each call reads its block's owners.
func BenchmarkTouchIfUnderTableFull(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(time.Second)
	for k := range uint64(1 << 14) {
		h := mix64(1<<62 + k)
		f.TouchIfUnderAt(h, w, 2, 1_000_000)
		f.TouchIfUnderAt(h, w, 2, 2_600_000)
		f.TouchIfUnderAt(h, w, 2, 3_000_000)
	}
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.TouchIfUnderAt(hs[i&(benchKeys-1)], w, 16, 4_000_000+uint64(i>>10))
	}
	c.report(b)
}

func BenchmarkVelocityCount(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.VelocityCountAt(hs[i&(benchKeys-1)], w, 2000)
	}
	c.report(b)
}

func BenchmarkCheckAndTouchParallel(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	var seed atomic.Uint64
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := seed.Add(1) * 7919
		for pb.Next() {
			i++
			f.CheckAndTouchAt(hs[i&(benchKeys-1)], w, 2000+i>>10)
		}
	})
}

// End-to-end: string hashing plus the built-in monotonic clock.
func BenchmarkCheckAndTouchString(b *testing.B) {
	f, _ := New(Config{Capacity: benchKeys, Horizon: time.Minute})
	keys := make([]string, benchKeys)
	for i := range keys {
		keys[i] = "10." + strconv.Itoa(i>>16) + "." + strconv.Itoa(i>>8&255) + "." + strconv.Itoa(i&255)
		f.CheckAndTouch(keys[i], time.Minute)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouch(keys[i&(benchKeys-1)], 30*time.Second)
	}
}

// Baseline: exact map of last-seen timestamps behind a mutex, the usual
// in-process alternative. No velocity, no eviction, unbounded memory.
func BenchmarkBaselineMutexMap(b *testing.B) {
	var mu sync.Mutex
	m := make(map[uint64]uint64, benchKeys)
	hs := make([]uint64, benchKeys)
	for i := range hs {
		hs[i] = mix64(uint64(i))
		m[hs[i]] = 1000
	}
	w := uint64(30_000_000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		now := 2000 + uint64(i>>10)
		mu.Lock()
		last, ok := m[hs[i&(benchKeys-1)]]
		_ = ok && now-last <= w
		m[hs[i&(benchKeys-1)]] = now
		mu.Unlock()
	}
}

func BenchmarkBaselineMutexMapParallel(b *testing.B) {
	var mu sync.Mutex
	m := make(map[uint64]uint64, benchKeys)
	hs := make([]uint64, benchKeys)
	for i := range hs {
		hs[i] = mix64(uint64(i))
		m[hs[i]] = 1000
	}
	var seed atomic.Uint64
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := seed.Add(1) * 7919
		for pb.Next() {
			i++
			mu.Lock()
			m[hs[i&(benchKeys-1)]] = 2000 + i>>10
			mu.Unlock()
		}
	})
}

// Hits on a cache-resident table (4K keys, 75 KiB) whose registers are full:
// each key comes back ~4,000 times within one unit, so after its first 31
// touches every touch overflows its register and, the hot entries (~37)
// all taken, tries a promotion that is refused (HotRefused). The refused
// path of a flood, not a typical hit: BenchmarkCheckAndTouchHitCached
// times that.
func BenchmarkCheckAndTouchHitHot(b *testing.B) {
	const n = 1 << 12
	f, _ := New(Config{Capacity: n, Horizon: time.Minute})
	hs := make([]uint64, n)
	for i := range hs {
		hs[i] = mix64(uint64(i))
		f.CheckAndTouchAt(hs[i], 0, 1000)
	}
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouchAt(hs[i&(n-1)], w, 2000+uint64(i>>10))
	}
	c.report(b)
}

// Hit path with a cache-resident working set (4K keys, 75 KiB table):
// isolates the algorithm's CPU cost from DRAM latency. The clock moves 64
// ticks a touch, so each key comes back every 262 ms, ~10 times a 2.5 s
// unit: its register never fills, and one touch in ~10 starts a new unit.
func BenchmarkCheckAndTouchHitCached(b *testing.B) {
	const n = 1 << 12
	f, _ := New(Config{Capacity: n, Horizon: time.Minute})
	hs := make([]uint64, n)
	for i := range hs {
		hs[i] = mix64(uint64(i))
		f.CheckAndTouchAt(hs[i], 0, 1000)
	}
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouchAt(hs[i&(n-1)], w, 2000+uint64(i)*64)
	}
	c.report(b)
	if f.HotRefused()+f.Promoted() != 0 || f.Evictions() != 0 {
		b.Fatalf("a register filled or a key left: promoted %d, refused %d, evicted %d", f.Promoted(), f.HotRefused(), f.Evictions())
	}
}

// HitCached's keys and clock with each visit touching its key twice at one
// tick: the first touch moves the slot's last touch with its count, the
// second, a repeat within that tick, counts alone. Each key comes back ~10
// times a unit, 20 events: its register never fills.
func BenchmarkCheckAndTouchRepeatCached(b *testing.B) {
	const n = 1 << 12
	f, _ := New(Config{Capacity: n, Horizon: time.Minute})
	hs := make([]uint64, n)
	for i := range hs {
		hs[i] = mix64(uint64(i))
		f.CheckAndTouchAt(hs[i], 0, 1000)
	}
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouchAt(hs[i>>1&(n-1)], w, 2000+uint64(i>>1)*64)
	}
	c.report(b)
	if f.HotRefused()+f.Promoted() != 0 || f.Evictions() != 0 {
		b.Fatalf("a register filled or a key left: promoted %d, refused %d, evicted %d", f.Promoted(), f.HotRefused(), f.Evictions())
	}
}

// Worst case: every insert lands in two full lines (no expiry).
func BenchmarkInsertSaturated(b *testing.B) {
	f, _ := New(Config{Capacity: benchKeys / 4, Horizon: time.Minute}) // 308K slots, 3.4x overfilled
	for i := range benchKeys {
		f.CheckAndTouchAt(mix64(uint64(i)), 0, 1000)
	}
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouchAt(mix64(1<<40+uint64(i)), w, 1000)
	}
}

func BenchmarkCheckAndTouchBatch(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	out := make([]bool, 64)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i += 64 {
		lo := i & (benchKeys - 1)
		f.CheckAndTouchBatch(hs[lo:lo+64], w, 2000+uint64(i>>10), out)
	}
	c.report(b)
}

func BenchmarkTouchAndCountBatch(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	seen, counts := make([]bool, 64), make([]int, 64)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i += 64 {
		lo := i & (benchKeys - 1)
		f.TouchAndCountBatch(hs[lo:lo+64], w, 2000+uint64(i>>10), seen, counts)
	}
	c.report(b)
}

func BenchmarkVelocityCountBatch(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	counts := make([]int, 64)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i += 64 {
		lo := i & (benchKeys - 1)
		f.VelocityCountBatch(hs[lo:lo+64], w, 2000, counts)
	}
	c.report(b)
}

// Steady state near the limit: ~98% slot load, keys expiring as fast as they
// arrive, so most inserts need a cuckoo path.
func BenchmarkInsertNearFull(b *testing.B) {
	const n = 1 << 18
	f, _ := New(Config{Capacity: n, Horizon: time.Minute})
	live := uint64(n * 115 / 100) // ~98% of slots
	per := f.Ticks(time.Minute) / live
	var ctr uint64
	for ; ctr < live; ctr++ {
		f.CheckAndTouchAt(mix64(ctr), 0, 1+ctr*per)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctr++
		f.CheckAndTouchAt(mix64(ctr), 0, 1+ctr*per)
	}
	b.ReportMetric(float64(f.Evictions())/float64(b.N), "evict/op")
}

// VelocityCount with the table cache-resident: the estimator's CPU cost.
func BenchmarkVelocityCountHot(b *testing.B) {
	const n = 1 << 12
	f, _ := New(Config{Capacity: n, Horizon: time.Minute})
	hs := make([]uint64, n)
	for i := range hs {
		hs[i] = mix64(uint64(i))
		for k := range 5 {
			f.CheckAndTouchAt(hs[i], 0, 1000+uint64(k)*3_000_000)
		}
	}
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.VelocityCountAt(hs[i&(n-1)], w, 20_000_000)
	}
	c.report(b)
}

// VelocityCount on keys with history: 4,096 keys with 40 events each at
// seeded random times over the horizon, touched in time order, so their
// registers have several buckets filled and the estimate interpolates;
// windows of 1, 5, 15, 30 and 60 s at the horizon's end. Its median moves
// about 17% with placement alone: read it with verify/lrab.sh.
func BenchmarkVelocityCountSpread(b *testing.B) {
	const n = 1 << 12
	key := [16]byte{3, 1, 4, 1, 5, 9, 2, 6}
	f, err := New(Config{Capacity: 1 << 16, Horizon: time.Minute, Resolution: time.Millisecond, Key: &key})
	if err != nil {
		b.Fatal(err)
	}
	r := rand.New(rand.NewPCG(5, 5))
	hs := make([]uint64, n)
	type event struct{ at, h uint64 }
	var evs []event
	for i := range hs {
		hs[i] = f.HashUint64(uint64(i) + 77)
		for range 40 {
			evs = append(evs, event{1 + r.Uint64N(60_000), hs[i]})
		}
	}
	sort.Slice(evs, func(i, j int) bool { return evs[i].at < evs[j].at })
	for _, e := range evs {
		f.TouchAt(e.h, 60_000, e.at)
	}
	wins := []uint64{1_000, 5_000, 15_000, 30_000, 60_000}
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.VelocityCountAt(hs[i&(n-1)], wins[i%5], 60_000)
	}
	c.report(b)
}

// Lookup of keys never inserted, on a cold table at 85% slot load.
func BenchmarkContainsAbsent(b *testing.B) {
	f, _ := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.ContainsAt(mix64(1<<40+uint64(i)), w, 2000)
	}
	c.report(b)
}

// Steady-state insert: time advances so keys expire as fast as they arrive,
// holding ~1.0x capacity live (the scorecard's insert column).
func BenchmarkInsertSteady(b *testing.B) {
	f, _ := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	perKey := f.Ticks(time.Minute) / benchKeys
	ctr := uint64(0)
	for range 2 * benchKeys { // until the initial keys have expired
		ctr++
		f.CheckAndTouchAt(mix64(benchKeys+ctr), w, 1000+ctr*perKey)
	}
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		ctr++
		f.CheckAndTouchAt(mix64(benchKeys+ctr), w, 1000+ctr*perKey)
	}
	c.report(b)
}

func b2u(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// Same, but each probe's key depends on the previous answer, so lookups
// can't overlap: per-request latency rather than throughput.
func BenchmarkContainsAbsentLatency(b *testing.B) {
	f, _ := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	dep := uint64(0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dep += b2u(f.ContainsAt(mix64(1<<40+uint64(i)+dep), w, 2000))
	}
}

func BenchmarkHitLatency(b *testing.B) {
	f, hs := benchFilter(b)
	w := f.Ticks(30 * time.Second)
	dep := uint64(0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dep += b2u(f.CheckAndTouchAt(hs[(uint64(i)+dep)&(benchKeys-1)], w, 2000+uint64(i>>10)))
	}
}

// Hits on a table shaped by churn (keys expiring as fast as they arrive),
// where more keys sit in their alternate line than after a plain fill.
func BenchmarkHitChurned(b *testing.B) {
	f, _ := New(Config{Capacity: benchKeys, Horizon: time.Minute})
	perKey := f.Ticks(time.Minute) / benchKeys
	ctr := uint64(0)
	for range 2 * benchKeys {
		ctr++
		f.CheckAndTouchAt(mix64(ctr), 0, 1000+ctr*perKey)
	}
	now := 1000 + ctr*perKey
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouchAt(mix64(ctr-uint64(i*7919)%(benchKeys*3/4)), w, now)
	}
}

// A filter with the overflow table live: 256k keys on a counter clock,
// flooded with 8x its slots of one-off keys of 4 touches each, so the stash
// drops histories into the overflow table, then 32k keys touched once. Each
// benchmark builds its own once per process (two of them mutate it); the
// setup takes seconds, so none is in PERF_BENCH.
type overflowBench struct {
	once sync.Once
	f    *Filter
	hs   []uint64 // the 32k keys inserted last
	now  uint64
}

func (o *overflowBench) filter(b *testing.B) (*Filter, []uint64, uint64) {
	o.once.Do(func() {
		now := uint64(1)
		f, err := New(Config{Capacity: 1 << 18, Horizon: time.Minute, Resolution: time.Millisecond, Clock: func() uint64 { return now }})
		if err != nil {
			b.Fatal(err)
		}
		n := 8 * f.Slots()
		for i := range n {
			h := f.HashUint64(uint64(i))
			for range 4 {
				f.TouchAt(h, 60_000, now)
			}
			if i%4096 == 0 {
				now++
			}
		}
		o.hs = make([]uint64, 1<<15)
		for i := range o.hs {
			o.hs[i] = f.HashUint64(uint64(n + i))
			f.TouchAt(o.hs[i], 60_000, now)
		}
		if !f.sketchLive(now) || f.Folded() == 0 {
			b.Fatalf("overflow table not live (folded %d)", f.Folded())
		}
		o.f, o.now = f, now
	})
	if o.f == nil {
		b.Fatal("overflow filter not built")
	}
	return o.f, o.hs, o.now
}

var checkOverflow, touchOverflow, countOverflow overflowBench

// CheckAndTouch on recent keys while the overflow table is live, all inside
// one horizon; seen/op is the share answered Seen.
func BenchmarkCheckAndTouchOverflowLive(b *testing.B) {
	f, hs, now := checkOverflow.filter(b)
	seen := 0
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		if f.CheckAndTouchAt(hs[i&(len(hs)-1)], 60_000, now) {
			seen++
		}
	}
	c.report(b)
	b.ReportMetric(float64(seen)/float64(b.N), "seen/op")
}

// Touch on the same keys, the control for CheckAndTouchOverflowLive: it asks
// for the count, so it reads the overflow table on every call.
func BenchmarkTouchOverflowLive(b *testing.B) {
	f, hs, now := touchOverflow.filter(b)
	seen := 0
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		if f.TouchAt(hs[i&(len(hs)-1)], 60_000, now).Seen {
			seen++
		}
	}
	c.report(b)
	b.ReportMetric(float64(seen)/float64(b.N), "seen/op")
}

// CountAt on the same recent keys with the overflow table live: every call
// reads the key's two buckets there.
func BenchmarkCountOverflowLive(b *testing.B) {
	f, hs, now := countOverflow.filter(b)
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		f.CountAt(hs[i&(len(hs)-1)], 60_000, now)
	}
	c.report(b)
}

// The overflow table's add alone: histories spilled straight into a live
// table (1,024 buckets, two choices, three floors) filled first, then one
// add a call of one of 65,536 histories (counts 1-4) at a fixed clock:
// merges, free entries, and floors raised by the lightest when buckets are
// full.
func BenchmarkGhostAdd(b *testing.B) {
	const horizon, now = 60_000, 100_000
	g := newGhost(1024*ghWords*8, horizon, 2, 3)
	for i := range uint64(1 << 16) {
		g.add(mix64(i%(1<<16)+1<<40), 1+i%4, now, false, now)
	}
	b.ResetTimer()
	c := startCycles()
	for i := 0; i < b.N; i++ {
		u := uint64(i)
		g.add(mix64(u%(1<<16)+1<<40), 1+u%4, now, false, now)
	}
	c.report(b)
}

// A table far larger than any cache (32M keys, ~600 MB; this host's L3 is
// 260 MB), so every lookup is a DRAM miss. Built once and shared.
const hugeKeys = 1 << 25

var huge struct {
	once sync.Once
	f    *Filter
}

func hugeFilter(b *testing.B) *Filter {
	if testing.Short() {
		b.Skip("builds a 600 MB table")
	}
	huge.once.Do(func() {
		huge.f, _ = New(Config{Capacity: hugeKeys, Horizon: time.Minute})
		for i := range uint64(hugeKeys) {
			huge.f.CheckAndTouchAt(mix64(i), 0, 1000)
		}
	})
	return huge.f
}

func BenchmarkHugeHit(b *testing.B) {
	f := hugeFilter(b)
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.CheckAndTouchAt(mix64(uint64(i*7919)%hugeKeys), w, 2000)
	}
}

func BenchmarkHugeBatch(b *testing.B) {
	f := hugeFilter(b)
	w := f.Ticks(30 * time.Second)
	hs, out := make([]uint64, 64), make([]bool, 64)
	b.ResetTimer()
	for i := 0; i < b.N; i += 64 {
		for j := range hs {
			hs[j] = mix64(uint64((i+j)*7919) % hugeKeys)
		}
		f.CheckAndTouchBatch(hs, w, 2000, out)
	}
}

func BenchmarkHugeAbsent(b *testing.B) {
	f := hugeFilter(b)
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.ContainsAt(mix64(1<<40+uint64(i)), w, 2000)
	}
}

func BenchmarkHugeVelocity(b *testing.B) {
	f := hugeFilter(b)
	w := f.Ticks(30 * time.Second)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.VelocityCountAt(mix64(uint64(i*7919)%hugeKeys), w, 2000)
	}
}

// Clock read cost behind Config.CoarseClock: the built-in monotonic clock
// vs the cached tick.
func BenchmarkClockBuiltin(b *testing.B) {
	f, _ := New(Config{Capacity: 100, Horizon: time.Minute})
	var s uint64
	for i := 0; i < b.N; i++ {
		s += f.Now()
	}
	runtime.KeepAlive(s)
}

func BenchmarkClockCoarse(b *testing.B) {
	f, _ := New(Config{Capacity: 100, Horizon: time.Minute, CoarseClock: 100 * time.Microsecond})
	defer f.Close()
	var s uint64
	for i := 0; i < b.N; i++ {
		s += f.Now()
	}
	runtime.KeepAlive(s)
}

// Hash cost: the unkeyed mixer the integer path used to be, the keyed
// default (maphash) and Config.Key (SipHash-2-4).
var hashSink uint64

func BenchmarkHashUint64(b *testing.B) {
	key := [16]byte{1, 2, 3}
	fm, _ := New(Config{Capacity: 1, Horizon: time.Minute})
	fs, _ := New(Config{Capacity: 1, Horizon: time.Minute, Key: &key})
	for _, c := range []struct {
		name string
		h    func(uint64) uint64
	}{{"unkeyed", mix64}, {"maphash", fm.HashUint64}, {"siphash", fs.HashUint64}} {
		b.Run(c.name, func(b *testing.B) {
			for i := range b.N {
				hashSink += c.h(uint64(i))
			}
		})
	}
}

// 64 keys a call under Config.Key, as one HashUint64s batch (8 lanes at a
// time with AVX-512F, else the scalar hash) or through HashUint64 one at a
// time.
func BenchmarkHashUint64s(b *testing.B) {
	key := [16]byte{1, 2, 3}
	f, _ := New(Config{Capacity: 1, Horizon: time.Minute, Key: &key})
	keys, out := make([]uint64, 64), make([]uint64, 64)
	for i := range keys {
		keys[i] = mix64(uint64(i))
	}
	b.Run("batch64", func(b *testing.B) {
		for i := range b.N {
			keys[0] = uint64(i)
			f.HashUint64s(keys, out)
			hashSink += out[63]
		}
	})
	b.Run("scalar64", func(b *testing.B) {
		for i := range b.N {
			keys[0] = uint64(i)
			for j, k := range keys {
				out[j] = f.HashUint64(k)
			}
			hashSink += out[63]
		}
	})
}

func BenchmarkHashString(b *testing.B) {
	key := [16]byte{1, 2, 3}
	fm, _ := New(Config{Capacity: 1, Horizon: time.Minute})
	fs, _ := New(Config{Capacity: 1, Horizon: time.Minute, Key: &key})
	keys := []string{"203.0.113.7", "user:8f14e45fceea167a", "card:4111111111111111:merchant:42"}
	for _, c := range []struct {
		name string
		f    *Filter
	}{{"maphash", fm}, {"siphash", fs}} {
		for _, k := range keys {
			b.Run(fmt.Sprintf("%s/%dB", c.name, len(k)), func(b *testing.B) {
				for range b.N {
					hashSink += c.f.Hash(k)
				}
			})
		}
	}
}
