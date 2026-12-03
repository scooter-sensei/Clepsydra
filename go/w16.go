package temporalfilter

import "sync/atomic"

// lab/sw W16: the drip log's guards, each taken out in turn by a build tag of
// its own (w16<switch>, w16off_<switch>.go), and a count of how often each
// guard acted, under the tag w16 (w16_on.go). The counters and their reader
// are here with no tag so that the guarded code and fuzzconc_test.go compile
// in every build; the default, tfdrip and tfdrip,tfregrow builds call none of
// them, since every call sits behind w16On, a constant false there.

// The guards, as indices into w16Reach and w16Names.
const (
	w16W4c = iota
	w16W4d
	w16Placed
	w16Forget
	w16Kill
	w16Bump
	w16Unpoint
	w16Promote
	w16Misscut
	w16Snap
	w16N
)

var w16Names = [w16N]string{"w4c", "w4d", "placed", "forget", "kill", "bump", "unpoint", "promote", "misscut", "snap"}

// w16Reach counts, for each guard, the attempts where its condition held and
// taking it out would change the word stored. Each count has a cache line of
// its own, so that the counters of two guards do not contend.
var w16Reach [w16N]struct {
	n atomic.Uint64
	_ [56]byte
}

// w16Count adds one to guard k's count.
func w16Count(k int) { w16Reach[k].n.Add(1) }

// w16SwitchReach is the count of the guard the build takes out (w16Off); it
// is 0 in a build that takes none out.
func w16SwitchReach() uint64 {
	for i, name := range w16Names {
		if name == w16Off {
			return w16Reach[i].n.Load()
		}
	}
	return 0
}
