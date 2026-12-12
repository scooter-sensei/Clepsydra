//go:build !tpcount

package temporalfilter

// Without tpcount the counters are constants and no-ops: every site is
// guarded by tpCount or calls a function that inlines to nothing (tpLock to
// mu.Lock()).
const tpCount = false

func tpInc(int)                        {}
func tpGet(int) uint64                 { return 0 }
func tpLock(mu *stripeLock)            { mu.Lock() }
func tpHold(uint64, uint32)            {}
func tpVictimFail(uint64, uint64, int) {}

// TPCounts is empty without the tpcount tag.
func TPCounts() string { return "" }
