//go:build tpcount

package temporalfilter

import (
	"fmt"
	"strings"
	"sync/atomic"
)

const tpCount = true

var (
	tpC      [tpN]atomic.Uint64
	tpHolder [1 << claimStripeBits]atomic.Uint32
	// tpLast is, per claim stripe, the word index + 1 of the victim whose
	// stripe was last found busy by a caller holding that stripe (0: none
	// since the last success). Written only by the stripe's holder.
	tpLast [1 << claimStripeBits]atomic.Int64
)

func tpInc(i int) { tpC[i].Add(1) }

// tpGet is counter i's value (tests).
func tpGet(i int) uint64 { return tpC[i].Load() }

// tpLock is the miss path's claim-stripe Lock, counting a stripe found held.
func tpLock(mu *paddedMutex) {
	if !mu.TryLock() {
		tpInc(tpStripeBusy)
		mu.Lock()
	}
}

// tpHold records who holds claim stripe stripe (tpHeldNone on release).
func tpHold(stripe uint64, kind uint32) {
	if stripe < noStripe {
		tpHolder[stripe].Store(kind)
	}
}

// tpVictimFail counts a busy victim stripe vs by its holder's kind, and as a
// repeat if the caller, holding its own stripe, failed on the same victim
// slot last time.
func tpVictimFail(stripe, vs uint64, victim int) {
	switch tpHolder[vs].Load() {
	case tpHeldOwn:
		tpInc(tpVictimBusyOwn)
	case tpHeldEvict:
		tpInc(tpVictimBusyEvict)
	}
	if stripe < noStripe {
		if tpLast[stripe].Load() == int64(victim)+1 {
			tpInc(tpVictimSame)
		}
		tpLast[stripe].Store(int64(victim) + 1)
	}
}

// TPCounts lists every counter, " name=value", in tpNames' order.
func TPCounts() string {
	var b strings.Builder
	for i, n := range tpNames {
		fmt.Fprintf(&b, " %s=%d", n, tpC[i].Load())
	}
	return b.String()
}
