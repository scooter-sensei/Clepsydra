package temporalfilter

import (
	"os"
	"strconv"
	"sync/atomic"
)

// lab/bio4-2026-11's switches (BIO4-RESULTS.md). Unset, the filter is the
// committed one. They are read once; the lab's tests set them between
// filters.
var (
	// labEar (TF_EAR), arm B13. 1: a touch that starts a new unit moves the
	// slot's two words together, as realign does for a jump of 8 units or
	// more, so a register is never read at a unit other than its last
	// touch's and its 4 epoch bits say nothing. 2: also, those bits hold
	// the onset of the newest bucket's first event, in sixteenths of its
	// unit, and Count spreads that bucket from its onset.
	labEar, _ = strconv.Atoi(os.Getenv("TF_EAR"))
	// labBuzz (TF_BUZZ), arm B12: TouchIfUnder gives a key an exact log of
	// its admitted events on an uncertain refusal (buzz.go).
	labBuzz = os.Getenv("TF_BUZZ") != ""
	// labBuzz2 (TF_BUZZ=2), arm B12b: an entry answers for any register
	// that is not full (B12: none with a bucket at 31), and a key has eight
	// ways (B12: two).
	labBuzz2 = func() int {
		if os.Getenv("TF_BUZZ") == "2" {
			return 1
		}
		return 0
	}()
	// labProbe (TF_EARPROBE): regEpoch counts its decodes, and those whose
	// stored epoch is not its reference's (the register read at a lag).
	labProbe            = os.Getenv("TF_EARPROBE") != ""
	labDecodes, labLags atomic.Uint64
)
