package temporalfilter

// lab/tp-2026-12, R1: a digest that tells the drip log regrowing (tfregrow,
// W15) from the drip log alone (tfdrip). Neither the regression tier's
// outputs nor the Upper fuzzer's tallies differ between the two builds, so
// without it no gate would see a port of regrow that misbehaves where a log
// is lost and regrown. The Rust port's TestRegrowDigest
// (rust/src/tests/regrowdigest_test.rs) prints the same lines.

import (
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"os"
	"path"
	"sync/atomic"
	"testing"
	"time"
)

const (
	rdKeys  = 3_000   // keys, against a Capacity of 512: evictions, waits in the stash, restores
	rdHeavy = 8       // of them heavy: touched in bursts, promoted into 2 hot entries, reclaimed
	rdOps   = 300_000 // deliveries a seed
	rdStall = 1_000   // the most a delivery lags the clock, in ticks (a unit is 2,500)
)

// TestRegrowDigest (TF_EXP=1): seeds 1 to 3, each a keyed filter (a fixed
// Config.Key, so the Go reference and the Rust port hash keys alike) driven
// by one goroutine, under realignModes (by the 16-byte CAS and by the
// hold). The clock moves on 0 to 3 ticks a delivery; one delivery in four
// is late by up to rdStall ticks, so a caller lags its key's last touch,
// often by a unit or more: logs die and, under tfregrow, regrow. A heavy
// key's delivery is a burst of 1 to 48 touches at one tick, which promotes
// it. After each delivery the key is counted at the clock over a quantum
// and over a unit, windows the drip log moves. It prints one line a seed:
// answers digests every Result (as TestAnswerDigest's res), end the table's
// slot words at the end. Neither reads Bytes() or a snapshot.
func TestRegrowDigest(t *testing.T) {
	if os.Getenv("TF_EXP") != "1" {
		t.Skip("set TF_EXP=1")
	}
	realignModes(t, func(t *testing.T) {
		mode := path.Base(t.Name())
		for _, seed := range []uint64{1, 2, 3} {
			t.Logf("regrowdigest seed=%d mode=%s %s", seed, mode, regrowDigest(t, seed))
		}
	})
}

// regrowDigest runs one seed's deliveries and returns its two digests.
func regrowDigest(t *testing.T, seed uint64) string {
	key := [16]byte{16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}
	now := uint64(1)
	f, err := New(Config{Capacity: 512, Horizon: time.Minute, Resolution: time.Millisecond, Key: &key, Hot: 2,
		Clock: func() uint64 { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := rand.New(rand.NewPCG(seed, 15))
	ans := fnv.New64a()
	res := func(x Result) {
		fmt.Fprintf(ans, "%v/%d/%d/%v/%v/%v;", x.Seen, x.Count, x.Upper, x.Saturated, x.Restored, x.Degraded)
	}
	keys := make([]uint64, rdKeys)
	for i := range keys {
		keys[i] = f.HashUint64(uint64(i) + 1<<40)
	}
	wq, wu := f.unit/16, f.unit // a quantum and a unit
	for range rdOps {
		now += uint64(r.IntN(4))
		k := r.IntN(rdKeys)
		reps := 1
		if r.IntN(10) == 0 {
			k = r.IntN(rdHeavy)
			reps = 1 + r.IntN(48)
		}
		h := keys[k]
		at := now
		if r.IntN(4) == 0 {
			at -= min(now-1, r.Uint64N(rdStall+1))
		}
		for range reps {
			res(f.TouchAt(h, wq, at))
		}
		res(f.CountAt(h, wq, now))
		res(f.CountAt(h, wu, now))
	}
	end := fnv.New64a()
	for i := range f.words {
		fmt.Fprint(end, atomic.LoadUint64(&f.words[i]), ";")
	}
	return fmt.Sprintf("answers=%016x end=%016x", ans.Sum64(), end.Sum64())
}
