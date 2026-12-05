package temporalfilter

// lab/tp-2026-12's restart and diagnosis counters (TP-RESULTS.md): built
// with the tag tpcount they count where first touches and counts start
// over at 12 threads, and who holds a victim's claim stripe when an
// eviction finds it busy; without it every site compiles away
// (tpcount_off.go). No timed build carries the tag.
const (
	tpPutOverLost     = iota // claimAt: a free or expired slot's putOver lost
	tpNoVictim               // claimAt: every candidate mid-move
	tpVictimBusy             // evict: the victim's stripe was held (TryLock failed)
	tpMoveBegan              // evict: a move of the victim's stripe began after the scan
	tpPutNewLost             // evict: the install lost the slot
	tpStripeBusy             // touch's miss path: its own claim stripe was held
	tpRecallRetry            // touch's miss path: recall said retry, or the lookup didn't settle
	tpMissRetry              // touch's miss path: miss asked for another look
	tpSlotChanged            // touch: the slot changed between find and load
	tpBumpFailed             // touch: bump or realign lost the slot
	tpVictimBusyOwn          // of tpVictimBusy: held as a first touch's own stripe
	tpVictimBusyEvict        // of tpVictimBusy: held as another eviction's victim stripe
	tpVictimSame             // of tpVictimBusy: the same victim slot as the last failure on the caller's stripe
	tpEvictTwo               // evictions that held two stripes (the victim's is not the caller's)
	tpEvictions              // evictions
	tpT1Alt                  // T1: an equal-mass candidate evicted in place of a victim on a busy stripe
	tpT1Spin                 // T1: the victim evicted after its busy stripe came free
	tpOneStep                // touch: a same-tick repeat counted by the one-step's swap (S4)
	tpLineSkip               // relocate: a line skipped by its full bit (S5)
	tpLineStale              // of tpLineSkip: the line held a slot free or freeing within the quarter
	tpLineUndone             // lineSetFull: a bit taken back, the line read again
	tpN
)

var tpNames = [tpN]string{"putOverLost", "noVictim", "victimStripeBusy", "moveBegan", "putNewLost", "stripeBusy",
	"recallRetry", "missRetry", "slotChanged", "bumpFailed", "victimBusyOwn", "victimBusyEvict", "victimSame",
	"evictTwo", "evictions", "t1Alt", "t1Spin",
	"oneStep", "lineSkip", "lineStale", "lineUndone"}

// Holder kinds of a claim stripe (tpHold).
const (
	tpHeldNone  = 0 // released, or held by a site that doesn't say
	tpHeldOwn   = 1 // a first touch's own stripe (touch's miss path)
	tpHeldEvict = 2 // an eviction's victim stripe (evict)
)
