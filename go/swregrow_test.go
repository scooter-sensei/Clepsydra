package temporalfilter

// lab/sw-2026-11, arm W15: W12's lag replayed in three builds, the default,
// tfdrip (W4e's library) and tfdrip,tfregrow (the mend: a log that regrows),
// with each query's drip log classed as W12b classed it and one class more,
// grow, for a log regrowing (SW-RESULTS.md, W15).
//
// This file holds the probe's model of the 12-bit log (the valid bit 11 and
// the field, bits 0 to 10). swRegrowNext0 is next0's rule with the mend's
// marker cases, stepped delivery by delivery; swRegrowFold is the same log
// read another way, from the deliveries alone, as the encoding states it.
// Neither reads the library's constants: the default build has no log
// (dripBits is 0 there), so the field's width, the quantum, floor(16 t /
// 2,500), and the unit, t / 2,500, are written out here, as in W12b's.
//
// The run (swRegrowA) is W12's leg A, its loop copied with a read of the
// key's slot after each delivery (swRegrowState.touch) and beside each query
// (swRegrowState.ask); the reads only read, so W12's line comes out as it
// did. Each query is classed as W12b classed it, with a log that is not valid
// split in two: dead, its field 0 or the bare marker 1, and grow, a marker
// with codes below it. Leg B's shared keys (swRegrowB) run as W12's do, with
// W4d's audit of the log against the register at each gate. Each leg A run
// writes W12b's per-query file, its version 2, which names the build (0, 1 or
// 2); the join pairs the three builds' files query by query.

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scooter-sensei/clepsydra/go/internal/cpu"
)

// swRegrowBuild is the build's name in the lines and the files, and its code
// in the file's header.
func swRegrowBuild() (name string, code uint8) {
	switch {
	case regrowOn:
		return "tfregrow", 2
	case dripOn:
		return "tfdrip", 1
	}
	return "default", 0
}

// swRegrowNames is each build code's name.
var swRegrowNames = [3]string{"default", "tfdrip", "tfregrow"}

// A query's class: W12b's five (swSplitNone to swSplitOff) and grow, a log
// regrowing: valid clear, the field above 1. W12b's dead is now valid clear
// with the field 0 (a log that says nothing) or 1 (the bare marker).
const swRegrowGrow uint8 = 5

var swRegrowClassName = [6]string{"none", "nolog", "dead", "clean", "off", "grow"}

// swRegrowLag is each class's W12 class: clean and off are valid, dead and
// grow are both W12's dead (its valid bit clear).
var swRegrowLag = [6]int{swLagNone, swLagNoLog, swLagDead, swLagValid, swLagValid, swLagDead}

// swRegrowLogClass is the class of a live slot's 12-bit log, field being the
// in-order field of the key's delivered ticks (swSplitField): dead or grow
// when the valid bit is clear, by the field; clean or off when it is set, by
// whether the field is the in-order one.
func swRegrowLogClass(log, field uint64) uint8 {
	switch {
	case log&0x800 == 0 && log&0x7ff <= 1:
		return swSplitDead
	case log&0x800 == 0:
		return swRegrowGrow
	case log&0x7ff == field:
		return swSplitClean
	}
	return swSplitOff
}

// swRegrowNext0 is the 12-bit log d after delivering t to a key whose newest
// delivered tick is last: next0's rule, with the mend's marker cases when
// regrow is set. A first delivery starts a valid log of all ones. A tick
// after last: a gap of 11 quanta or more makes the log valid and all ones; a
// smaller gap g is pushed as its code (g ones, then a zero) into a valid log,
// or, with the mend, below a regrowing log's marker, which is valid once the
// marker has left the 11 bits. A tick an earlier unit behind last says
// nothing (0), or with the mend restarts the field at the bare marker (1). A
// tick at or behind last in its unit is a gap of 0. A log that says nothing
// takes no push.
func swRegrowNext0(d uint64, first bool, last, t uint64, regrow bool) uint64 {
	grown := func(x uint64) uint64 {
		if x > 0x7ff {
			return 0x800 | x&0x7ff
		}
		return x
	}
	switch {
	case first:
		return 0xfff
	case t > last:
		g := uint64(swSplitQuantum(t) - swSplitQuantum(last))
		switch {
		case g >= 11:
			return 0xfff
		case d&0x800 != 0:
			return 0x800 | (d<<(g+1)|(1<<g-1))&0x7ff
		case regrow && d != 0:
			return grown(d<<(g+1) | (1<<g - 1))
		}
		return d
	case t/2_500 < last/2_500:
		if regrow {
			return 1
		}
		return 0
	}
	switch {
	case d&0x800 != 0:
		return 0x800 | d<<1&0x7ff
	case regrow && d != 0:
		return grown(d << 1)
	}
	return d
}

// swRegrowFold is the 12-bit log after the deliveries ts, in order of
// arrival (none: 0), read from the encoding rather than stepped. Walking back
// from the newest delivery, each that pushed a code adds it above the codes
// newer than it, until the newest that restarted the log: the first delivery
// or a gap of 11 quanta or more (all ones, valid: the codes since lie below
// the ones), or a tick an earlier unit behind the newest before it (without
// the mend, a log that says nothing, which no later push changes; with it,
// the bare marker, which the codes since push up: valid once they fill the
// field's 11 bits, else the marker above them). A gap of g quanta pushes g
// ones and a zero; a tick at or behind the newest in its unit, a zero.
func swRegrowFold(ts []uint64, regrow bool) uint64 {
	if len(ts) == 0 {
		return 0
	}
	newest := make([]uint64, len(ts)) // newest[i]: the newest of ts[:i]
	for i := 1; i < len(ts); i++ {
		newest[i] = max(newest[i-1], ts[i-1])
	}
	codes, n := uint64(0), 0 // the codes since the restart, the newest lowest, and their bits
	for i := len(ts) - 1; ; i-- {
		t, m := ts[i], newest[i]
		switch {
		case i == 0 || t > m && swSplitQuantum(t)-swSplitQuantum(m) >= 11:
			return 0x800 | (0x7ff<<min(n, 11)|codes)&0x7ff
		case t/2_500 < m/2_500:
			switch {
			case !regrow:
				return 0
			case n >= 11:
				return 0x800 | codes&0x7ff
			}
			return 1<<n | codes
		}
		g := uint64(0)
		if t > m {
			g = uint64(swSplitQuantum(t) - swSplitQuantum(m))
		}
		if n < 11 {
			codes |= (1<<g - 1) << n
		}
		n += int(g) + 1
	}
}

// TestShortWindowRegrowModel (TF_EXP=1) is W15's sight of swRegrowNext0, of
// swRegrowFold and of swRegrowLogClass. It reads no filter. The logs are
// worked by hand, in both settings of regrow: next0's cases (those of
// TestDripRegrowNext, and a few more) from a given log; the sight's states as
// delivery sequences, at the deliveries the sight classes them, with the
// class each must read; and 200 sequences drawn at random, each delivery's
// log stepped by the model and folded from the deliveries so far, which must
// agree, every branch of the rule taken somewhere.
func TestShortWindowRegrowModel(t *testing.T) {
	if os.Getenv("TF_EXP") == "" {
		t.Skip("set TF_EXP=1")
	}
	if dripOn && (dripV != 0x800 || dripMask != 0x7ff) {
		t.Fatalf("the drip log's valid bit %#x and field %#x: the probe's literals assume 0x800 and 0x7ff", dripV, dripMask)
	}
	// The ticks of next0's cases, at unit 2,500 and quantum 156.25: the last
	// touch at 25,100 (unit 10, quantum 160); the first ticks after it 0, 1,
	// 2, 3, 5, 10 and 11 quanta on; 22,500, an earlier unit behind; 25,050,
	// behind it in its quantum; 25,400 and 24,900, last touches a quantum on
	// in the same unit and in the unit before; and the restart's ticks.
	for _, c := range []struct {
		t    uint64
		q, u int64
	}{
		{25_100, 160, 10}, {25_101, 160, 10}, {25_157, 161, 10}, {25_313, 162, 10}, {25_469, 163, 10},
		{25_782, 165, 10}, {26_563, 170, 10}, {26_719, 171, 10}, {22_500, 144, 9}, {25_050, 160, 10},
		{25_400, 162, 10}, {24_900, 159, 9}, {25_314, 162, 10}, {25_938, 166, 10},
	} {
		if swSplitQuantum(c.t) != c.q || int64(c.t/2_500) != c.u {
			t.Fatalf("tick %d: quantum %d unit %d, the cases assume %d and %d", c.t, swSplitQuantum(c.t), c.t/2_500, c.q, c.u)
		}
	}
	const (
		valid     = 0xab5 // a valid log: the valid bit and the field 0x2b5
		regrowing = 0x02b // a marker at bit 5, the codes 01011 below it
	)
	// Each case: the log before, the key's newest tick and the event's, and
	// the log after without the mend and with it.
	for _, c := range []struct {
		name       string
		d, last, t uint64
		want       [2]uint64
	}{
		{"valid-in-order", valid, 25_100, 25_469, [2]uint64{0xb57, 0xb57}},
		{"valid-gap-11", valid, 25_100, 26_719, [2]uint64{0xfff, 0xfff}},
		{"valid-behind-in-unit", valid, 25_100, 25_050, [2]uint64{0xd6a, 0xd6a}},
		{"valid-behind-an-earlier-quantum", valid, 25_400, 25_100, [2]uint64{0xd6a, 0xd6a}},
		{"valid-at-the-last-tick", valid, 25_100, 25_100, [2]uint64{0xd6a, 0xd6a}},
		{"valid-into-the-next-unit", valid, 24_900, 25_100, [2]uint64{0xad5, 0xad5}},
		{"valid-earlier-unit-behind", valid, 25_100, 22_500, [2]uint64{0, 1}},
		{"bare-marker-gap-0", 1, 25_100, 25_101, [2]uint64{1, 0x002}},
		{"bare-marker-gap-1", 1, 25_100, 25_157, [2]uint64{1, 0x005}},
		{"bare-marker-gap-5", 1, 25_100, 25_782, [2]uint64{1, 0x05f}},
		{"bare-marker-gap-10", 1, 25_100, 26_563, [2]uint64{1, 0xbff}},
		{"bare-marker-earlier-unit-behind", 1, 25_100, 22_500, [2]uint64{0, 1}},
		{"marker-stays-in-field", 0x015, 25_100, 25_313, [2]uint64{0x015, 0x0ab}},
		{"marker-reaches-bit-11", 0x555, 25_100, 25_101, [2]uint64{0x555, 0xaaa}},
		{"marker-passes-bit-11", 0x2a5, 25_100, 25_313, [2]uint64{0x2a5, 0xd2b}},
		{"marker-10-gap-10", 0x400, 25_100, 26_563, [2]uint64{0x400, 0xbff}},
		{"regrowing-gap-11", regrowing, 25_100, 26_719, [2]uint64{0xfff, 0xfff}},
		{"regrowing-earlier-unit-behind", regrowing, 25_100, 22_500, [2]uint64{0, 1}},
		{"regrowing-behind-in-unit", regrowing, 25_100, 25_050, [2]uint64{regrowing, 0x056}},
		{"regrowing-behind-an-earlier-quantum", regrowing, 25_400, 25_100, [2]uint64{regrowing, 0x056}},
		{"regrowing-at-the-last-tick", regrowing, 25_100, 25_100, [2]uint64{regrowing, 0x056}},
		{"nothing-in-order", 0, 25_100, 25_469, [2]uint64{0, 0}},
		{"nothing-gap-11", 0, 25_100, 26_719, [2]uint64{0xfff, 0xfff}},
		{"nothing-behind-in-unit", 0, 25_100, 25_050, [2]uint64{0, 0}},
		{"nothing-earlier-unit-behind", 0, 25_100, 22_500, [2]uint64{0, 1}},
	} {
		for ri, regrow := range []bool{false, true} {
			if got := swRegrowNext0(c.d, false, c.last, c.t, regrow); got != c.want[ri] {
				t.Errorf("%s, regrow=%t: %#x at %d after %d gives %#x, want %#x", c.name, regrow, c.d, c.t, c.last, got, c.want[ri])
			}
		}
	}
	// A first delivery starts a valid log of all ones, whatever d holds.
	for _, regrow := range []bool{false, true} {
		for _, d := range []uint64{0, 1, regrowing, valid} {
			if got := swRegrowNext0(d, true, 0, 25_100, regrow); got != 0xfff {
				t.Errorf("first, regrow=%t, d %#x: %#x, want 0xfff", regrow, d, got)
			}
		}
	}
	// A log that says nothing, an earlier unit behind (the mend restarts it
	// below a marker), then gaps of 2, 0 and 4 quanta: without the mend it
	// stays silent.
	d := [2]uint64{0, 0}
	for _, c := range []struct {
		last, t uint64
		want    [2]uint64
	}{
		{25_100, 22_500, [2]uint64{0, 0x001}},
		{25_100, 25_313, [2]uint64{0, 0x00b}},
		{25_313, 25_314, [2]uint64{0, 0x016}},
		{25_314, 25_938, [2]uint64{0, 0x2cf}},
	} {
		for ri, regrow := range []bool{false, true} {
			if d[ri] = swRegrowNext0(d[ri], false, c.last, c.t, regrow); d[ri] != c.want[ri] {
				t.Errorf("restart, regrow=%t: at %d after %d %#x, want %#x", regrow, c.t, c.last, d[ri], c.want[ri])
			}
		}
	}

	// The sight's states as delivery sequences. At each mark, after the
	// first n deliveries, the stepped model and the fold must give the hand
	// log in each setting, and the log must read the class the sight wants
	// of a live slot, its field set beside the in-order one.
	const t0 = 100_000 // unit 40, quantum 640
	const (
		dd, gr, cl, of = swSplitDead, swRegrowGrow, swSplitClean, swSplitOff
	)
	type mark struct {
		n   int
		log [2]uint64
		cls [2]uint8
	}
	run := func(base uint64, n int) []uint64 {
		ts := make([]uint64, n)
		for i := range ts {
			ts[i] = base + uint64(i)
		}
		return ts
	}
	rep := func(tk uint64, n int) []uint64 {
		ts := make([]uint64, n)
		for i := range ts {
			ts[i] = tk
		}
		return ts
	}
	for _, c := range []struct {
		name  string
		ts    []uint64
		marks []mark
	}{
		{"1", []uint64{t0, t0 + 400, t0 + 800}, []mark{{3, [2]uint64{0xfb7, 0xfb7}, [2]uint8{cl, cl}}}},
		{"2", []uint64{t0 + 100, t0 + 50}, []mark{{2, [2]uint64{0xffe, 0xffe}, [2]uint8{cl, cl}}}},
		{"3", append([]uint64{t0 + 400, t0 + 100, t0 + 600}, rep(t0+610, 11)...), []mark{
			{2, [2]uint64{0xffe, 0xffe}, [2]uint8{of, of}},
			{3, [2]uint64{0xff9, 0xff9}, [2]uint8{of, of}},
			{14, [2]uint64{0x800, 0x800}, [2]uint8{cl, cl}}}},
		{"4", []uint64{t0, t0 - 2_600, t0 + 1_500, t0 + 3_219}, []mark{
			{2, [2]uint64{0, 0x001}, [2]uint8{dd, dd}},
			{3, [2]uint64{0, 0x5ff}, [2]uint8{dd, gr}},
			{4, [2]uint64{0xfff, 0xfff}, [2]uint8{cl, cl}}}},
		{"5", append(run(t0, 32), t0+400, t0-2_600), []mark{
			{32, [2]uint64{0x800, 0x800}, [2]uint8{cl, cl}},
			{33, [2]uint64{0x803, 0x803}, [2]uint8{cl, cl}},
			{34, [2]uint64{0, 0x001}, [2]uint8{dd, dd}}}},
		{"6", []uint64{t0, t0 + 70_000}, []mark{{2, [2]uint64{0xfff, 0xfff}, [2]uint8{cl, cl}}}},
		{"7", run(t0, 12), []mark{{12, [2]uint64{0x800, 0x800}, [2]uint8{cl, cl}}}},
		{"9", []uint64{t0, t0 - 2_600, t0 + 160, t0 + 320, t0 + 480, t0 + 640, t0 + 800, t0 + 960}, []mark{
			{2, [2]uint64{0, 0x001}, [2]uint8{dd, dd}},
			{3, [2]uint64{0, 0x005}, [2]uint8{dd, gr}},
			{7, [2]uint64{0, 0x555}, [2]uint8{dd, gr}},
			{8, [2]uint64{0, 0xd55}, [2]uint8{dd, cl}}}},
		{"10", []uint64{t0, t0 - 2_600, t0 + 160, t0 + 320, t0 - 5_000}, []mark{
			{4, [2]uint64{0, 0x015}, [2]uint8{dd, gr}},
			{5, [2]uint64{0, 0x001}, [2]uint8{dd, dd}}}},
		{"11", []uint64{t0, t0 - 2_600, t0 + 480, t0 + 170, t0 + 1_100, t0 + 1_300}, []mark{
			{4, [2]uint64{0, 0x02e}, [2]uint8{dd, gr}},
			{5, [2]uint64{0, 0x5cf}, [2]uint8{dd, gr}},
			{6, [2]uint64{0, 0xf3d}, [2]uint8{dd, of}}}},
		// Across a unit: the last touch at quantum 650 (unit 40), the push at
		// 657 (unit 41), a gap of 7 below the marker.
		{"12", []uint64{t0 + 1_600, t0 - 2_600, t0 + 2_660}, []mark{
			{2, [2]uint64{0, 0x001}, [2]uint8{dd, dd}},
			{3, [2]uint64{0, 0x17f}, [2]uint8{dd, gr}}}},
		{"13", append(run(t0+1_600, 32), t0-2_600, t0+2_660), []mark{
			{32, [2]uint64{0x800, 0x800}, [2]uint8{cl, cl}},
			{33, [2]uint64{0, 0x001}, [2]uint8{dd, dd}},
			{34, [2]uint64{0, 0x17f}, [2]uint8{dd, gr}}}},
	} {
		for ri, regrow := range []bool{false, true} {
			logs := make([]uint64, len(c.ts))
			d, newest := uint64(0), uint64(0)
			for i, tk := range c.ts {
				d = swRegrowNext0(d, i == 0, newest, tk, regrow)
				newest = max(newest, tk)
				logs[i] = d
			}
			for _, m := range c.marks {
				sorted := slices.Clone(c.ts[:m.n])
				slices.Sort(sorted)
				field := swSplitField(sorted)
				fold := swRegrowFold(c.ts[:m.n], regrow)
				cls := swRegrowLogClass(m.log[ri], field)
				if logs[m.n-1] != m.log[ri] || fold != m.log[ri] || cls != m.cls[ri] {
					t.Errorf("state %s after %d, regrow=%t: model %#x, fold %#x, want %#x; class of it %s (in-order field %#x), want %s",
						c.name, m.n, regrow, logs[m.n-1], fold, m.log[ri], swRegrowClassName[cls], field, swRegrowClassName[m.cls[ri]])
				}
			}
		}
	}

	// 200 sequences (PCG 15, 1) of 40 events, each 0 to 2,000 ticks after the
	// last and one in ten delivered up to 3,000 ticks late, in order of
	// arrival. After every delivery the stepped model and the fold of the
	// deliveries so far must agree. The branches each delivery took (by the
	// ticks and the log before it) are counted, and each that the setting
	// can take must be taken: without the mend a log that says nothing takes
	// no push, and with it no log says nothing, and a regrowing log is
	// pushed and becomes valid.
	branch := [...]string{"first", "gap-11-valid", "gap-11-not-valid", "earlier-unit", "push-valid", "push-regrowing",
		"push-nothing", "gap0-valid", "gap0-regrowing", "gap0-nothing", "regrown"}
	need := [2][]int{{0, 1, 2, 3, 4, 6, 7, 9}, {0, 1, 2, 3, 4, 5, 7, 8, 10}}
	var hits [2][len(branch)]int
	rng := rand.New(rand.NewPCG(15, 1))
	bad := 0
	for n := range 200 {
		ev, arr := make([]uint64, 40), make([]uint64, 40)
		tk := uint64(t0)
		for i := range ev {
			if i > 0 {
				tk += rng.Uint64N(2_001)
			}
			ev[i], arr[i] = tk, tk
			if rng.Uint64N(10) == 0 {
				arr[i] += rng.Uint64N(3_001)
			}
		}
		idx := make([]int, len(ev))
		for i := range idx {
			idx[i] = i
		}
		slices.SortStableFunc(idx, func(a, b int) int { return cmp.Compare(arr[a], arr[b]) })
		ts := make([]uint64, len(ev))
		for j, i := range idx {
			ts[j] = ev[i]
		}
		for ri, regrow := range []bool{false, true} {
			d, newest := uint64(0), uint64(0)
			for j, tk := range ts {
				b := 0
				switch {
				case j == 0:
				case tk > newest && swSplitQuantum(tk)-swSplitQuantum(newest) >= 11:
					b = 2
					if d&0x800 != 0 {
						b = 1
					}
				case tk < newest && tk/2_500 < newest/2_500:
					b = 3
				case tk > newest:
					b = 4
				default:
					b = 7
				}
				if b == 4 || b == 7 {
					switch {
					case d&0x800 != 0:
					case d != 0:
						b++
					default:
						b += 2
					}
				}
				prev := d
				d = swRegrowNext0(d, j == 0, newest, tk, regrow)
				newest = max(newest, tk)
				hits[ri][b]++
				if (b == 5 || b == 8) && d&0x800 != 0 && prev&0x800 == 0 {
					hits[ri][10]++
				}
				if fold := swRegrowFold(ts[:j+1], regrow); fold != d {
					if bad++; bad <= 5 {
						t.Errorf("draw %d, regrow=%t, delivery %d (%s): model %#x, fold %#x (deliveries %v)", n, regrow, j, branch[b], d, fold, ts[:j+1])
					}
				}
			}
		}
	}
	for ri := range 2 {
		t.Logf("W15 model: regrow=%t branches %v", ri == 1, hits[ri])
		for _, b := range need[ri] {
			if hits[ri][b] == 0 {
				t.Errorf("regrow=%t: no delivery took the branch %s", ri == 1, branch[b])
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d deliveries where the model and the fold disagree", bad)
	}
}

// swRegrowState is a run's per-key state beside swLagRun's, and its counts.
//
// log is the probe's model of each key's 12-bit log (swRegrowNext0, with the
// mend's cases where the build has them). since is the arrival tick of the
// delivery that turned the slot's log from valid to not valid (dead or grow),
// kept while the slot reads not valid, and 0 while it reads valid (no arrival
// is at 0: the replay starts at 1); a key's first delivery sets it if the
// slot then reads not valid. seen marks the keys delivered to.
//
// lastBad counts valid queries whose slot's last touch is not the key's
// newest delivered tick; modelMism, deliveries after which the slot's 12 bits
// are not the model's (the drip builds); clsMism, queries whose class is not
// the one W12's query counted (swRegrowLag); qMoved, queries across which
// either of the slot's words changed. q counts the queries by class, hot or
// not; hotDead, the dead queries of hot keys (grow queries not among them).
// qs is every query's record.
type swRegrowState struct {
	log                                 []uint64
	since                               []uint64
	seen                                []bool
	lastBad, modelMism, clsMism, qMoved int
	q                                   [6]int
	hotDead                             int
	qs                                  []swSplitQ
}

// newSwRegrowState is a state for swLagKeys' 2,000 keys and nq queries.
func newSwRegrowState(nq int) *swRegrowState {
	return &swRegrowState{log: make([]uint64, 2000), since: make([]uint64, 2000), seen: make([]bool, 2000), qs: make([]swSplitQ, 0, nq)}
}

// touch is swLagA's delivery of e at now (its touch, then the run's
// deliver), then one read of the key's slot. The model steps from the key's
// newest delivered tick before e. In the drip builds the slot's 12 bits must
// be the model's (a slot not live, which no touch leaves, counts as a
// mismatch whatever the model holds), and a slot whose log is not valid sets
// since (on its change from valid, or at the key's first delivery); without
// the log there is nothing to read (the read is made in every build, so every
// run does the same work).
func (s *swRegrowState) touch(f *Filter, r *swLagRun, hs []uint64, e swLagEv, now uint64) {
	first, prev := !s.seen[e.k], r.newest[e.k]
	f.CheckAndTouchAt(hs[e.k], 0, e.t)
	r.deliver(e)
	s.seen[e.k] = true
	s.log[e.k] = swRegrowNext0(s.log[e.k], first, prev, e.t, regrowOn)
	w0, _, src := f.read(hs[e.k], now, -1)
	if !dripOn {
		return
	}
	live := src != 0 && age(now, w0&tsMask) <= f.horizon
	if !live || dripOf(w0) != s.log[e.k] {
		s.modelMism++
	}
	switch {
	case live && dripOf(w0)&dripV != 0:
		s.since[e.k] = 0
	case s.since[e.k] == 0:
		s.since[e.k] = now
	}
}

// classify is key k's class at now from one read of its slot: none or no log
// as swLagClass reads them, and in the drip builds the class of a live slot's
// log (swRegrowLogClass: dead or grow with the valid bit clear, by the field;
// clean or off with it set, by whether the field is the in-order one of the
// key's delivered ticks; equal fields at the same last touch read the same
// quanta in dripCount). It returns the slot's 12-bit log and the model's
// beside the class. A valid log whose last touch is not the key's newest
// delivered tick counts in lastBad: the comparison assumes it.
func (s *swRegrowState) classify(f *Filter, r *swLagRun, hs []uint64, k int32, now uint64) (cls uint8, log, model uint64) {
	w0, w1, src := f.read(hs[k], now, -1)
	log, model = dripOf(w0), s.log[k]
	switch {
	case src == 0 || age(now, w0&tsMask) > f.horizon:
		cls = swSplitNone
	case !dripOn:
		cls = swSplitNoLog
	default:
		if log&dripV != 0 && w0&tsMask != r.newest[k] {
			s.lastBad++
		}
		cls = swRegrowLogClass(log, swSplitField(r.del[k]))
	}
	if isHot(w1) {
		cls |= swSplitHot
	}
	return cls, log, model
}

// ask is swLagA's query q at now with its class beside it: classify, W12's
// query, then the slot read again, whose two words the query must leave as
// they were (qMoved; ask reads them just before the query). The record's
// exact count is the difference of the run's exact sum for the window across
// the query, and its answer the one W12's query kept; the error, |answer -
// exact|, is left to the file's trailer. The class must be the one W12's
// query counted, read as the difference of its class counts (clsMism). A
// dead or grow query's age is the ticks since its slot's log stopped reading
// valid (now - since); any other's is 0xffffffff.
func (s *swRegrowState) ask(f *Filter, r *swLagRun, hs []uint64, q swLagQ, now uint64) {
	cls, _, _ := s.classify(f, r, hs, q.k, now)
	w0, w1, _ := f.read(hs[q.k], now, -1)
	x0, q0 := r.exact[q.wi], r.q
	r.query(f, hs, q, now)
	if v0, v1, _ := f.read(hs[q.k], now, -1); v0 != w0 || v1 != w1 {
		s.qMoved++
	}
	c := cls &^ swSplitHot
	counted := -1
	for lc := range swLagClasses {
		if r.q[lc] != q0[lc] {
			counted = lc
		}
	}
	if counted != swRegrowLag[c] {
		s.clsMism++
	}
	s.q[c]++
	dt := uint32(0xffffffff)
	if c == swSplitDead || c == swRegrowGrow {
		dt = uint32(now - s.since[q.k])
	}
	if c == swSplitDead && cls&swSplitHot != 0 {
		s.hotDead++
	}
	s.qs = append(s.qs, swSplitQ{K: uint16(q.k), Wi: uint8(q.wi), Cls: cls,
		Exact: uint32(r.exact[q.wi] - x0), Answer: uint32(r.answers[now-swLagH]), Age: dt})
}

// swRegrowA is swLagA (leg A: one goroutine, plain mode) with the probe's
// reads: its loop, copied, with s.touch in place of the touch and deliver and
// s.ask in place of the query. It returns the run, the probe's state and the
// seconds the run took.
func swRegrowA(t testing.TB, rec *swLagRec, arr []uint64, order []int32) (*swLagRun, *swRegrowState, float64) {
	start := time.Now()
	f := swLagFilter(t, "plain")
	defer f.Close()
	hs, r, p := swLagKeys(), newSwLagRun(rec), 0
	s := newSwRegrowState(len(rec.qs))
	for now := uint64(1); now < swLagEnd; now++ {
		for ; p < len(order) && arr[order[p]] <= now; p++ {
			s.touch(f, r, hs, rec.ev[order[p]], now)
		}
		if now >= swLagH {
			s.ask(f, r, hs, rec.qs[now-swLagH], now)
		}
	}
	return r, s, time.Since(start).Seconds()
}

// swRegrowB is swLagB with shared keys (the tick's events dealt to the
// workers in turn), in mode, its loop copied with W4d's audit at each gate:
// once the workers are done and idle, the filter at rest, each key delivered
// that tick is audited once (swRegrowAudit) at the gate's tick, before the
// tick's query. It returns the run, the gates, the keys audited and the
// audits that failed; the first failure is logged.
func swRegrowB(t testing.TB, rec *swLagRec, arr []uint64, order []int32, mode string) (r *swLagRun, gates, audited, bad int) {
	f := swLagFilter(t, mode)
	defer f.Close()
	hs := swLagKeys()
	r = newSwLagRun(rec)
	var lists [swLagN][]int32
	var gen, done atomic.Uint64
	const stop = math.MaxUint64
	var wg sync.WaitGroup
	for w := range swLagN {
		wg.Add(1)
		go func() {
			defer wg.Done()
			seen := uint64(0)
			for {
				g := gen.Load()
				for spins := 0; g == seen; spins++ {
					if spins&1023 == 1023 {
						runtime.Gosched()
					}
					g = gen.Load()
				}
				if g == stop {
					return
				}
				seen = g
				for _, i := range lists[w] {
					e := rec.ev[i]
					f.CheckAndTouchAt(hs[e.k], 0, e.t)
				}
				done.Add(1)
			}
		}()
	}
	// Overlaps, per (tick, key), as swLagB counts them: an event of the key's
	// at another worker than the one that took its first event of the tick
	// (ovl); one also in another unit than that first event's (ovlU).
	atW := make([]int32, 2000) // the worker that took key k's first event of the tick, +1
	twice, twiceU := make([]bool, 2000), make([]bool, 2000)
	unitOf := make([]uint64, 2000)
	marked, keys := make([]bool, 2000), make([]int32, 0, 64) // the tick's keys, each once
	g, p := uint64(0), 0
	for now := uint64(1); now < swLagEnd; now++ {
		lo := p
		for p < len(order) && arr[order[p]] <= now {
			p++
		}
		if p > lo {
			for w := range lists {
				lists[w] = lists[w][:0]
			}
			for j, i := range order[lo:p] {
				e := rec.ev[i]
				w := j % swLagN
				lists[w] = append(lists[w], i)
				switch {
				case atW[e.k] == 0:
					atW[e.k], unitOf[e.k] = int32(w)+1, e.t/swLagUnit
				case atW[e.k] != int32(w)+1:
					if !twice[e.k] {
						twice[e.k] = true
						r.ovl++
					}
					if e.t/swLagUnit != unitOf[e.k] && !twiceU[e.k] {
						twiceU[e.k] = true
						r.ovlU++
					}
				}
			}
			g++
			gen.Store(g)
			for done.Load() != g*swLagN {
				runtime.Gosched()
			}
			keys = keys[:0]
			for _, i := range order[lo:p] {
				e := rec.ev[i]
				atW[e.k], twice[e.k], twiceU[e.k] = 0, false, false
				r.deliver(e)
				if !marked[e.k] {
					marked[e.k] = true
					keys = append(keys, e.k)
				}
			}
			for _, k := range keys {
				marked[k] = false
				audited++
				if err := swRegrowAudit(f, hs[k], now); err != nil {
					if bad == 0 {
						t.Logf("W15 first failed audit: mode=%s gate=%d now=%d key=%d: %v", mode, g, now, k, err)
					}
					bad++
				}
			}
		}
		if now >= swLagH {
			r.query(f, hs, rec.qs[now-swLagH], now)
		}
	}
	gen.Store(stop)
	wg.Wait()
	return r, int(g), audited, bad
}

// TestShortWindowRegrowSight (TF_EXP=1) is W15's sight of the run's classes,
// logs and dead since, on states made by hand, in the three builds. Every
// touch goes through the run's touch, at a now one past its key's newest
// delivered tick, and each state is classed at that now as soon as it is
// made. W12b's fifteen states come first, on W12b's filters and in W12b's
// order (TestShortWindowLagSplitSight), each to read in tfdrip as it reads
// there, and in tfregrow the same but where the mend regrows a dead log:
//
//	4b  key 3, 9 quanta after its late event: grow, the marker at bit 10
//
// Then the mend's states, on a filter of their own, each key touched at t0
// and then an earlier unit behind it (dead in both drip builds, since that
// delivery's now):
//
//	9a  key 9, the late event: dead, the bare marker in tfregrow
//	9b  a push one quantum on: grow
//	9c  four more one quantum apart: grow, the marker at bit 10
//	9d  a sixth: clean, valid, the field 0x555 (the in-order one)
//	10a key 10, two pushes: grow
//	10b a second late event, while regrowing: dead, the bare marker again,
//	    since unchanged
//	11a key 11, a push, then a late event an earlier quantum behind in its
//	    unit (a gap of 0 below the marker): grow
//	11b a push: grow, the marker at bit 10
//	11c a push: off, valid with the late event's code out of order
//	12  key 12, a register key, its last touch late in unit 40 and its late
//	    event, then a push 7 quanta on in unit 41 (realign): grow, the
//	    field regrown across the unit
//	13  key 13 the same as a hot key (32 events at quantum 650, promoted;
//	    stamp): grow and hot
//
// In tfdrip the mend's states read dead throughout. The logs and classes are
// TestShortWindowRegrowModel's, worked by hand there. The model and the slot
// agree, and every valid log's last touch is its key's newest delivered tick,
// throughout. In the default build every touched key reads no log.
func TestShortWindowRegrowSight(t *testing.T) {
	if os.Getenv("TF_EXP") == "" {
		t.Skip("set TF_EXP=1")
	}
	build, code := swRegrowBuild()
	const t0 = 100_000 // unit 40, quantum 640
	const (
		nn, dd, gr, cl, of, hot = swSplitNone, swSplitDead, swRegrowGrow, swSplitClean, swSplitOff, swSplitHot
	)
	both := func(c uint8) [2]uint8 { return [2]uint8{c, c} }
	anyLog := [2]int64{-1, -1}
	f := swLagFilter(t, "plain")
	defer f.Close()
	hs := swLagKeys()
	r, s := newSwLagRun(&swLagRec{qs: make([]swLagQ, 1)}), newSwRegrowState(0)
	// touch delivers key k's ticks in order of delivery, each at now its
	// key's newest delivered tick after it plus 1.
	touch := func(f *Filter, r *swLagRun, s *swRegrowState, k int32, ts ...uint64) {
		for _, tk := range ts {
			s.touch(f, r, hs, swLagEv{tk, k}, max(r.newest[k], tk)+1)
		}
	}
	// see classes key k at its newest delivered tick plus 1 (a key never
	// touched, at t0+1) and logs it. It must read want[0] in tfdrip, with the
	// 12-bit log logs[0] unless that is -1, and want[1] and logs[1] in
	// tfregrow; in the default build, no log, or none where none is wanted.
	// more is the state's other conditions, in this build.
	states := 0
	see := func(name string, f *Filter, r *swLagRun, s *swRegrowState, k int32, want [2]uint8, logs [2]int64, more bool) {
		t.Helper()
		now := max(r.newest[k], t0) + 1
		cls, lg, model := s.classify(f, r, hs, k, now)
		var ok bool
		if code == 0 {
			w := uint8(swSplitNoLog)
			if want[0] == swSplitNone {
				w = swSplitNone
			}
			ok = cls&^swSplitHot == w
		} else {
			ok = cls == want[code-1] && (logs[code-1] < 0 || lg == uint64(logs[code-1]))
		}
		ok = ok && more && s.modelMism == 0 && s.lastBad == 0
		t.Logf("W15 sight %s: build=%s cls=%s log=%#x model=%#x since=%d hot=%v ok=%v",
			name, build, swRegrowClassName[cls&^swSplitHot], lg, model, s.since[k], cls&swSplitHot != 0, ok)
		if !ok {
			t.Errorf("state %s: key %d at %d reads %s log %#x hot %v (model %#x, modelMism %d, lastBad %d, since %d), want %v logs %v",
				name, k, now, swRegrowClassName[cls&^swSplitHot], lg, cls&swSplitHot != 0, model, s.modelMism, s.lastBad, s.since[k], want, logs)
		}
		states++
	}

	touch(f, r, s, 0, t0, t0+400, t0+800) // quanta 640, 642, 645
	see("1", f, r, s, 0, both(cl), anyLog, true)
	touch(f, r, s, 1, t0+100, t0+50) // both quantum 640
	see("2", f, r, s, 1, both(cl), anyLog, true)
	touch(f, r, s, 2, t0+400, t0+100) // quantum 640 behind 642, both unit 40
	see("3a", f, r, s, 2, both(of), anyLog, true)
	touch(f, r, s, 2, t0+600) // quantum 643
	see("3b", f, r, s, 2, both(of), anyLog, true)
	for range 11 {
		touch(f, r, s, 2, t0+610)
	}
	see("3c", f, r, s, 2, both(cl), [2]int64{0x800, 0x800}, true)
	touch(f, r, s, 3, t0, t0-2_600) // unit 38 behind 40
	see("4a", f, r, s, 3, both(dd), [2]int64{0, 0x001}, code == 0 || s.since[3] == t0+1)
	touch(f, r, s, 3, t0+1_500) // quantum 649: 9 after 640
	see("4b", f, r, s, 3, [2]uint8{dd, gr}, [2]int64{0, 0x5ff}, code == 0 || s.since[3] == t0+1)
	touch(f, r, s, 3, t0+3_219) // quantum 660: 11 after 649
	see("4c", f, r, s, 3, both(cl), [2]int64{0xfff, 0xfff}, code == 0 || s.since[3] == 0)
	for i := range uint64(32) { // past the register's 31 events in a unit: promoted
		touch(f, r, s, 4, t0+i)
	}
	see("5a", f, r, s, 4, both(cl|hot), [2]int64{0x800, 0x800}, code == 0 || f.Promoted() == 1)
	touch(f, r, s, 4, t0+400)
	see("5b", f, r, s, 4, both(cl|hot), [2]int64{0x803, 0x803}, true)
	touch(f, r, s, 4, t0-2_600)
	see("5c", f, r, s, 4, both(dd|hot), [2]int64{0, 0x001}, true)

	f6 := swLagFilter(t, "plain")
	defer f6.Close()
	r6, s6 := newSwLagRun(&swLagRec{qs: make([]swLagQ, 1)}), newSwRegrowState(0)
	touch(f6, r6, s6, 5, t0, t0+70_000)
	see("6", f6, r6, s6, 5, both(cl), [2]int64{0xfff, 0xfff}, true)

	for i := range uint64(12) {
		touch(f, r, s, 6, t0+i)
	}
	see("7", f, r, s, 6, both(cl), [2]int64{0x800, 0x800}, true)

	// State 8: each touch is classed as made, and must read clean with the
	// slot's log the model's (in the default build, no log).
	rng := rand.New(rand.NewPCG(12, 2))
	all, tk := true, uint64(t0)
	for i := range 40 {
		if i > 0 {
			tk += rng.Uint64N(2_001)
		}
		touch(f, r, s, 7, tk)
		cls, lg, model := s.classify(f, r, hs, 7, tk+1)
		good := cls == swSplitClean && lg == model
		if code == 0 {
			good = cls&^swSplitHot == swSplitNoLog
		}
		if !good {
			all = false
			t.Errorf("state 8, touch %d at %d: %s log %#x, model %#x", i, tk, swRegrowClassName[cls&^swSplitHot], lg, model)
		}
	}
	see("8", f, r, s, 7, both(cl), anyLog, all)
	see("k8", f, r, s, 8, both(nn), anyLog, true)

	// The mend's states.
	f9 := swLagFilter(t, "plain")
	defer f9.Close()
	r9, s9 := newSwLagRun(&swLagRec{qs: make([]swLagQ, 1)}), newSwRegrowState(0)
	sinceValid := uint64(t0 + 1) // since after a regrown log: kept in tfdrip, 0 in tfregrow
	if code == 2 {
		sinceValid = 0
	}
	touch(f9, r9, s9, 9, t0, t0-2_600)
	see("9a", f9, r9, s9, 9, both(dd), [2]int64{0, 0x001}, code == 0 || s9.since[9] == t0+1)
	touch(f9, r9, s9, 9, t0+160) // quantum 641
	see("9b", f9, r9, s9, 9, [2]uint8{dd, gr}, [2]int64{0, 0x005}, true)
	touch(f9, r9, s9, 9, t0+320, t0+480, t0+640, t0+800) // quanta 642 to 645
	see("9c", f9, r9, s9, 9, [2]uint8{dd, gr}, [2]int64{0, 0x555}, true)
	touch(f9, r9, s9, 9, t0+960) // quantum 646
	see("9d", f9, r9, s9, 9, [2]uint8{dd, cl}, [2]int64{0, 0xd55}, code == 0 || s9.since[9] == sinceValid)
	touch(f9, r9, s9, 10, t0, t0-2_600, t0+160, t0+320)
	see("10a", f9, r9, s9, 10, [2]uint8{dd, gr}, [2]int64{0, 0x015}, true)
	touch(f9, r9, s9, 10, t0-5_000) // unit 38 behind 40
	see("10b", f9, r9, s9, 10, both(dd), [2]int64{0, 0x001}, code == 0 || s9.since[10] == t0+1)
	touch(f9, r9, s9, 11, t0, t0-2_600, t0+480, t0+170) // quantum 643, then 641 behind it in unit 40
	see("11a", f9, r9, s9, 11, [2]uint8{dd, gr}, [2]int64{0, 0x02e}, true)
	touch(f9, r9, s9, 11, t0+1_100) // quantum 647
	see("11b", f9, r9, s9, 11, [2]uint8{dd, gr}, [2]int64{0, 0x5cf}, true)
	touch(f9, r9, s9, 11, t0+1_300) // quantum 648
	see("11c", f9, r9, s9, 11, [2]uint8{dd, of}, [2]int64{0, 0xf3d}, code == 0 || s9.since[11] == sinceValid)
	// Across a unit: a register key (realign), then a hot key (stamp).
	touch(f9, r9, s9, 12, t0+1_600, t0-2_600, t0+2_660) // quantum 650 (unit 40), 623 (unit 38), 657 (unit 41)
	see("12", f9, r9, s9, 12, [2]uint8{dd, gr}, [2]int64{0, 0x17f}, code == 0 || s9.since[12] == t0+1_601)
	for i := range uint64(32) { // quantum 650: promoted
		touch(f9, r9, s9, 13, t0+1_600+i)
	}
	touch(f9, r9, s9, 13, t0-2_600, t0+2_660)
	see("13", f9, r9, s9, 13, [2]uint8{dd | hot, gr | hot}, [2]int64{0, 0x17f}, code == 0 || f9.Promoted() == 1 && s9.since[13] == t0+1_632)
	t.Logf("W15 sight done: build=%s states=%d", build, states)
}

// The per-query file is W12b's (swSplitWrite), its version 2: the header's
// Build is the build's code (swRegrowBuild: 0, 1 or 2), and a record's class
// may be grow, with the hot bit or without. W12b's reader refuses any version
// but 1, so these files are read by W15's own.

// swRegrowRead reads a version 2 file swSplitWrite made. It errors on a
// wrong magic, a version other than 2, a build above 2, a record count that
// the file's size does not hold (short or long), records whose CRC-32 is not
// the trailer's, bytes after the trailer, and a trailer whose sums are not
// the records'.
func swRegrowRead(path string) (h swSplitHead, qs []swSplitQ, es, xs [5]uint64, err error) {
	fail := func(format string, a ...any) (swSplitHead, []swSplitQ, [5]uint64, [5]uint64, error) {
		return swSplitHead{}, nil, [5]uint64{}, [5]uint64{}, fmt.Errorf("%s: "+format, append([]any{path}, a...)...)
	}
	f, err := os.Open(path)
	if err != nil {
		return fail("%v", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return fail("%v", err)
	}
	r := bufio.NewReader(f)
	if err = binary.Read(r, binary.LittleEndian, &h); err != nil {
		return fail("header: %v", err)
	}
	switch {
	case h.Magic != swSplitMagic:
		return fail("magic %q", h.Magic[:])
	case h.Version != 2:
		return fail("version %d, want 2", h.Version)
	case h.Build > 2:
		return fail("build %d, want 0, 1 or 2", h.Build)
	}
	hs, qsz, tsz := int64(binary.Size(h)), int64(binary.Size(swSplitQ{})), int64(2*binary.Size(es)+4)
	if h.N > uint64(fi.Size()) || fi.Size() != hs+qsz*int64(h.N)+tsz {
		return fail("%d bytes, but the header counts %d records", fi.Size(), h.N)
	}
	qs = make([]swSplitQ, h.N)
	crc := crc32.NewIEEE()
	if err = binary.Read(io.TeeReader(r, crc), binary.LittleEndian, qs); err != nil {
		return fail("records: %v", err)
	}
	var tes, txs [5]uint64
	var tcrc uint32
	for _, v := range []any{&tes, &txs, &tcrc} {
		if err = binary.Read(r, binary.LittleEndian, v); err != nil {
			return fail("trailer: %v", err)
		}
	}
	if tcrc != crc.Sum32() {
		return fail("records' CRC-32 %#x, the trailer's %#x", crc.Sum32(), tcrc)
	}
	if _, err = r.ReadByte(); err != io.EOF {
		return fail("bytes after the trailer")
	}
	if es, xs, err = swSplitSums(qs); err != nil {
		return fail("%v", err)
	}
	if es != tes || xs != txs {
		return fail("trailer es %v xs %v, records' sums es %v xs %v", tes, txs, es, xs)
	}
	return h, qs, es, xs, nil
}

// swRegrowCheck is what the join takes on trust: each file's header names
// its build (its index in fs and fs0), the seed and the delay (fs0's, none),
// every head is the default build's file's at the delay, and every file holds
// as many records as that file.
func swRegrowCheck(sd [2]uint64, d swLagDelay, fs, fs0 [3]*swSplitFile) error {
	var errs []error
	nd := swLagDelay{"none", 0}
	for code := range fs {
		for _, c := range []struct {
			f *swSplitFile
			d swLagDelay
		}{{fs[code], d}, {fs0[code], nd}} {
			h := c.f.H
			if h.Build != uint8(code) || h.S1 != sd[0] || h.S2 != sd[1] || h.Model != swSplitModel[c.d.model] || h.J != c.d.j {
				errs = append(errs, fmt.Errorf("%s file at %s: build %d seed %d,%d model %d j %d, want build %d seed %d,%d delay %s",
					swRegrowNames[code], c.d, h.Build, h.S1, h.S2, h.Model, h.J, code, sd[0], sd[1], c.d))
			}
			if h.Head != fs[0].H.Head {
				errs = append(errs, fmt.Errorf("%s file at %s: head %s, the default file's is %s", swRegrowNames[code], c.d, h.Head[:], fs[0].H.Head[:]))
			}
			if len(c.f.Qs) != len(fs[0].Qs) {
				errs = append(errs, fmt.Errorf("%s file at %s: %d records, the default file's %d", swRegrowNames[code], c.d, len(c.f.Qs), len(fs[0].Qs)))
			}
		}
	}
	return errors.Join(errs...)
}

// The split's groups, in the order of its line: the build's class at the
// delay (none, dead, grow, clean, off), and its dead queries, of hot and of
// other keys and by ticks dead (swSplitAgeBin). A grow query is in the grow
// group alone. swRegrowSplitOf is each class's group, and swRegrowWinOf each
// tfdrip class's group in the win line, W12b's groups (swSplitGroupName). A
// drip build's nolog record and tfdrip's grow are bad records (swRegrowBad),
// whose queries join no group: their -1 is never read.
const swRegrowGroups = 12

var (
	swRegrowGroupName = [swRegrowGroups]string{"none", "dead", "grow", "clean", "off", "deadhot", "deadreg", "age0", "age1", "age2", "age3", "age4"}
	swRegrowSplitOf   = [6]int{0, -1, 1, 3, 4, 2}
	swRegrowWinOf     = [6]int{0, -1, 1, 2, 3, -1}
)

// swRegrowBad is whether record q of the build of code build holds a class
// that build cannot give, as W12b's pair counted them (swSplitPair's clsbad)
// and more: with the hot bit masked, a class above grow; in the default
// build, a class other than none and nolog; in a drip build, nolog; in
// tfdrip, grow (tfdrip has no regrowing log). The join counts each such
// record in badcls, and keeps its query out of every group.
func swRegrowBad(q swSplitQ, build int) bool {
	c := q.Cls &^ swSplitHot
	switch {
	case c > swRegrowGrow:
		return true
	case build == 0:
		return c != swSplitNone && c != swSplitNoLog
	case c == swSplitNoLog:
		return true
	}
	return build == 1 && c == swRegrowGrow
}

// swRegrowWin is one tfdrip group's sums in one window: queries, exact counts
// and the errors of the default, tfdrip and tfregrow builds at the delay.
type swRegrowWin struct{ q, x, edef, edrip, eregrow uint64 }

// swRegrowTriple is one seed's lines for delay d from the three builds'
// files at d (fs) and at none (fs0), indexed by build code and paired query
// by query by their index. Its sums are all integers.
//
// A split line for tfdrip, then one for tfregrow: W12b's split of that
// build's queries against the default build's, by the build's class. It
// counts the queries whose key, window or exact count differ from the
// default build's at d (keymism, winmism, exactmism), or whose key or window
// differ from their own build's at none, in either build (keymism0,
// winmism0); the build's dead queries (deadmism), and its dead or grow
// queries (growmism), whose answer is not the default build's; and the bad
// records (swRegrowBad), of the four the line reads, one count each (badcls).
// A query with a bad record joins no group. A query's cell is its build's
// window.
//
// Then the win line: by tfdrip's class (W12b's groups), the queries, their
// exact counts and each build's errors at d, so that what tfregrow wins back
// on each of tfdrip's classes is read query for query. A query with a bad
// record among the three it reads joins no group, by the split lines' test.
// A query's cell is tfdrip's window.
func swRegrowTriple(sd [2]uint64, d swLagDelay, fs, fs0 [3]*swSplitFile) []string {
	win := func(v [5]uint64) string {
		return fmt.Sprintf("%d,%d,%d,%d,%d", v[0], v[1], v[2], v[3], v[4])
	}
	var lines []string
	for b := 1; b <= 2; b++ {
		def, bf, def0, bf0 := fs[0], fs[b], fs0[0], fs0[b]
		n := min(len(def.Qs), len(bf.Qs), len(def0.Qs), len(bf0.Qs))
		var keymism, winmism, exactmism, keymism0, winmism0, deadmism, growmism, badcls int
		var cells [swRegrowGroups][5]swSplitCell
		for i := range n {
			a, q, a0, q0 := def.Qs[i], bf.Qs[i], def0.Qs[i], bf0.Qs[i]
			if a.K != q.K {
				keymism++
			}
			if a.Wi != q.Wi {
				winmism++
			}
			if a.Exact != q.Exact {
				exactmism++
			}
			if a.K != a0.K || q.K != q0.K {
				keymism0++
			}
			if a.Wi != a0.Wi || q.Wi != q0.Wi {
				winmism0++
			}
			c := q.Cls &^ swSplitHot
			if (c == swSplitDead || c == swRegrowGrow) && q.Answer != a.Answer {
				growmism++
				if c == swSplitDead {
					deadmism++
				}
			}
			skip := false
			for j, r := range [4]swSplitQ{a, q, a0, q0} {
				if swRegrowBad(r, [4]int{0, b, 0, b}[j]) {
					badcls++
					skip = true
				}
			}
			if skip || q.Wi >= 5 {
				continue
			}
			gs, ng := [3]int{swRegrowSplitOf[c]}, 1
			if c == swSplitDead {
				gs[1], gs[2], ng = 6, 7+swSplitAgeBin(q.Age), 3
				if q.Cls&swSplitHot != 0 {
					gs[1] = 5
				}
			}
			for _, g := range gs[:ng] {
				cell := &cells[g][q.Wi]
				cell.q++
				cell.x += uint64(q.Exact)
				cell.ed += swSplitAbs(a.Answer, a.Exact)
				cell.et += swSplitAbs(q.Answer, q.Exact)
				cell.ed0 += swSplitAbs(a0.Answer, a0.Exact)
				cell.et0 += swSplitAbs(q0.Answer, q0.Exact)
			}
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "W15 split: seed=%d,%d delay=%s build=%s recs=%d keymism=%d winmism=%d exactmism=%d keymism0=%d winmism0=%d deadmism=%d growmism=%d badcls=%d head=%s X=%s X0=%s",
			sd[0], sd[1], d, swRegrowNames[b], len(def.Qs), keymism, winmism, exactmism, keymism0, winmism0, deadmism, growmism, badcls,
			bf.H.Head[:], win(bf.Xs), win(bf0.Xs))
		for g, name := range swRegrowGroupName {
			fmt.Fprintf(&sb, " c_%s=", name)
			for w, cell := range cells[g] {
				if w > 0 {
					sb.WriteByte(';')
				}
				fmt.Fprintf(&sb, "%d/%d/%d/%d/%d/%d", cell.q, cell.x, cell.ed, cell.et, cell.ed0, cell.et0)
			}
		}
		lines = append(lines, sb.String())
	}

	n := min(len(fs[0].Qs), len(fs[1].Qs), len(fs[2].Qs))
	var cells [swSplitGroups][5]swRegrowWin
	for i := range n {
		a, q, r := fs[0].Qs[i], fs[1].Qs[i], fs[2].Qs[i]
		c := q.Cls &^ swSplitHot
		if swRegrowBad(a, 0) || swRegrowBad(q, 1) || swRegrowBad(r, 2) || q.Wi >= 5 {
			continue
		}
		gs, ng := [3]int{swRegrowWinOf[c]}, 1
		if c == swSplitDead {
			gs[1], gs[2], ng = 5, 6+swSplitAgeBin(q.Age), 3
			if q.Cls&swSplitHot != 0 {
				gs[1] = 4
			}
		}
		for _, g := range gs[:ng] {
			cell := &cells[g][q.Wi]
			cell.q++
			cell.x += uint64(q.Exact)
			cell.edef += swSplitAbs(a.Answer, a.Exact)
			cell.edrip += swSplitAbs(q.Answer, q.Exact)
			cell.eregrow += swSplitAbs(r.Answer, r.Exact)
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "W15 win: seed=%d,%d delay=%s", sd[0], sd[1], d)
	for g, name := range swSplitGroupName {
		fmt.Fprintf(&sb, " c_%s=", name)
		for w, cell := range cells[g] {
			if w > 0 {
				sb.WriteByte(';')
			}
			fmt.Fprintf(&sb, "%d/%d/%d/%d/%d", cell.q, cell.x, cell.edef, cell.edrip, cell.eregrow)
		}
	}
	return append(lines, sb.String())
}

// TestShortWindowRegrowFile (TF_EXP=1) is W15's sight of the per-query file,
// version 2, and of the join, on records made by hand. It reads no filter. A
// file of each build must read back what was written, and a file of version
// 1 or of build 3, cut or lengthened, or with a header, record or trailer
// byte changed must be refused. Then six files made by hand, a seed's triple
// at jitter:10 and its triple at none, 14 queries each, must pass the join's
// check and give its three lines cell by cell, while a triple whose files
// name another run, or hold another number of records, must not pass.
func TestShortWindowRegrowFile(t *testing.T) {
	if os.Getenv("TF_EXP") == "" {
		t.Skip("set TF_EXP=1")
	}
	dir := t.TempDir()
	const head = "0123456789abcdef0123456789abcdef01234567"
	hd := func(build uint8, version uint32, sd [2]uint64, d swLagDelay) swSplitHead {
		h := swSplitHead{Magic: swSplitMagic, Version: version, Build: build, S1: sd[0], S2: sd[1], Model: swSplitModel[d.model], J: d.j}
		copy(h.Head[:], head)
		return h
	}
	const na = 0xffffffff
	qs := []swSplitQ{
		{K: 7, Wi: 0, Cls: swSplitClean, Exact: 10, Answer: 12, Age: na},
		{K: 1999, Wi: 4, Cls: swRegrowGrow | swSplitHot, Exact: 40, Answer: 35, Age: 1_234},
		{K: 3, Wi: 2, Cls: swSplitDead, Exact: 6, Answer: 9, Age: 70_000},
		{K: 0, Wi: 4, Cls: swSplitNone, Exact: 3, Answer: 3, Age: na},
	}
	sd, sdl := [2]uint64{2026, 41}, swLagDelay{"stall", 100}
	if got, want := swSplitPath(dir, "tfregrow", sd, sdl), filepath.Join(dir, "tfregrow-2026_41-stall_100.bin"); got != want {
		t.Errorf("swSplitPath = %q, want %q", got, want)
	}
	var raw []byte
	for code, name := range swRegrowNames {
		path := swSplitPath(dir, name, sd, sdl)
		h := hd(uint8(code), 2, sd, sdl)
		if err := swSplitWrite(path, h, qs); err != nil {
			t.Fatal(err)
		}
		h2, qs2, es, xs, err := swRegrowRead(path)
		if err != nil {
			t.Fatalf("build %s: %v", name, err)
		}
		h.N = uint64(len(qs))
		if h2 != h || !slices.Equal(qs2, qs) {
			t.Errorf("build %s: read back %+v %+v, wrote %+v %+v", name, h2, qs2, h, qs)
		}
		if wantE, wantX := [5]uint64{2, 0, 3, 0, 5}, [5]uint64{10, 0, 6, 0, 43}; es != wantE || xs != wantX {
			t.Errorf("build %s: trailer es %v xs %v, want %v %v", name, es, xs, wantE, wantX)
		}
		if code == 2 {
			if raw, err = os.ReadFile(path); err != nil {
				t.Fatal(err)
			}
			if _, _, _, _, err := swSplitRead(path); err == nil {
				t.Error("W12b's reader read a version 2 file")
			}
		}
	}
	refuse := func(name string, b []byte) {
		t.Helper()
		p := filepath.Join(dir, name+".bin")
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, _, _, err := swRegrowRead(p); err == nil {
			t.Errorf("%s: read without error", name)
		}
	}
	written := func(h swSplitHead) []byte {
		t.Helper()
		p := filepath.Join(dir, "written.bin")
		if err := swSplitWrite(p, h, qs); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	edit := func(off int, f func(byte) byte) []byte {
		b := slices.Clone(raw)
		b[off] = f(b[off])
		return b
	}
	flip := func(b byte) byte { return b ^ 1 }
	rec0 := binary.Size(swSplitHead{})
	refuse("version-1", written(hd(2, 1, sd, sdl)))
	refuse("build-3", written(hd(3, 2, sd, sdl)))
	refuse("cut", raw[:len(raw)-1])
	refuse("extra", append(slices.Clone(raw), 0))
	// A record byte the sums do not read (the key, the class, the hot bit,
	// the age): only the CRC catches it.
	refuse("record-k", edit(rec0, flip))
	refuse("record-cls", edit(rec0+3, flip))
	refuse("record-hot", edit(rec0+16+3, func(b byte) byte { return b ^ swSplitHot }))
	refuse("record-age", edit(rec0+12, flip))
	refuse("trailer-crc", edit(len(raw)-1, flip))
	refuse("trailer-es", edit(len(raw)-84, flip))
	refuse("count-short", edit(rec0-8, func(b byte) byte { return b - 1 }))
	refuse("count-long", edit(rec0-8, func(b byte) byte { return b + 1 }))
	refuse("magic", edit(0, flip))
	refuse("empty", nil)

	// The join, on files made by hand: seed (9,9), the delay jitter:10 and
	// none, the three builds at each, 14 queries. Queries 0 to 8 are the
	// classes (tfdrip's dead at the five age bins, hot and not; tfregrow's
	// grow, and dead where tfdrip's was); query 3 is a tfdrip dead query and
	// query 7 a tfregrow dead one whose answers differ from the default
	// build's (deadmism), query 6 a tfregrow grow one (growmism, with query
	// 7). Planted, one each: query 9 a key mismatch at the delay (tfdrip's
	// key at both delays, so none against none); query 10 a window mismatch
	// at the delay (tfregrow's window at both); query 11 an exact mismatch
	// (tfdrip's); query 12 a key mismatch against none (tfregrow's none
	// file) and a window one (tfdrip's none file); query 13 a class above
	// grow (tfregrow's at the delay, and with the hot bit the default
	// build's at none: it joins no group, and counts once on tfdrip's line
	// and twice on tfregrow's). Query 9's tfregrow record is grow and hot,
	// which is not above grow.
	jsd, jd, nd := [2]uint64{9, 9}, swLagDelay{"jitter", 10}, swLagDelay{"none", 0}
	const (
		nn, nl, dd, cl, of, gr, hot = swSplitNone, swSplitNoLog, swSplitDead, swSplitClean, swSplitOff, swRegrowGrow, swSplitHot
	)
	mk := func(k uint16, wi uint8, cls uint8, exact, ans, age uint32) swSplitQ {
		return swSplitQ{K: k, Wi: wi, Cls: cls, Exact: exact, Answer: ans, Age: age}
	}
	def := []swSplitQ{
		mk(10, 0, nl, 5, 7, na), mk(11, 0, nl, 10, 12, na), mk(12, 1, nl, 20, 15, na), mk(13, 1, nl, 8, 9, na),
		mk(14, 2, nl, 30, 26, na), mk(15, 4, nn, 40, 41, na), mk(16, 3, nl, 6, 7, na), mk(17, 3, nl, 4, 3, na),
		mk(18, 3, nl, 9, 12, na), mk(19, 2, nl, 12, 12, na), mk(21, 1, nl, 7, 8, na), mk(22, 0, nl, 15, 15, na),
		mk(23, 0, nl, 3, 3, na), mk(24, 4, nl, 50, 52, na),
	}
	drip := []swSplitQ{
		mk(10, 0, nn, 5, 4, na), mk(11, 0, dd, 10, 12, 500), mk(12, 1, dd|hot, 20, 15, 1_000), mk(13, 1, dd, 8, 10, 2_499),
		mk(14, 2, cl, 30, 30, na), mk(15, 4, of|hot, 40, 38, na), mk(16, 3, dd, 6, 7, 60_000), mk(17, 3, dd|hot, 4, 3, 10_000),
		mk(18, 3, dd, 9, 12, 2_500), mk(20, 2, of, 12, 14, na), mk(21, 1, cl, 7, 7, na), mk(22, 0, cl, 16, 16, na),
		mk(23, 0, nn, 3, 3, na), mk(24, 4, cl, 50, 50, na),
	}
	regrow := []swSplitQ{
		mk(10, 0, nn, 5, 4, na), mk(11, 0, gr, 10, 12, 500), mk(12, 1, dd|hot, 20, 15, 1_000), mk(13, 1, cl, 8, 8, na),
		mk(14, 2, cl, 30, 30, na), mk(15, 4, of|hot, 40, 39, na), mk(16, 3, gr, 6, 9, 60_000), mk(17, 3, dd|hot, 4, 5, 10_000),
		mk(18, 3, of, 9, 10, na), mk(19, 2, gr|hot, 12, 12, 3_000), mk(21, 4, cl, 7, 6, na), mk(22, 0, cl, 15, 15, na),
		mk(23, 0, nn, 3, 3, na), mk(24, 4, 6, 50, 49, na),
	}
	def0 := []swSplitQ{
		mk(10, 0, nl, 5, 5, na), mk(11, 0, nl, 10, 11, na), mk(12, 1, nl, 20, 20, na), mk(13, 1, nl, 8, 8, na),
		mk(14, 2, nl, 31, 29, na), mk(15, 4, nl, 40, 40, na), mk(16, 3, nl, 6, 7, na), mk(17, 3, nl, 4, 4, na),
		mk(18, 3, nl, 9, 9, na), mk(19, 2, nl, 12, 12, na), mk(21, 1, nl, 7, 7, na), mk(22, 0, nl, 15, 15, na),
		mk(23, 0, nl, 3, 3, na), mk(24, 4, hot|6, 50, 50, na),
	}
	drip0 := []swSplitQ{
		mk(10, 0, cl, 5, 6, na), mk(11, 0, cl, 10, 9, na), mk(12, 1, cl, 20, 18, na), mk(13, 1, cl, 8, 8, na),
		mk(14, 2, cl, 31, 31, na), mk(15, 4, cl, 40, 37, na), mk(16, 3, cl, 6, 6, na), mk(17, 3, cl, 4, 5, na),
		mk(18, 3, cl, 9, 9, na), mk(20, 2, cl, 12, 12, na), mk(21, 1, cl, 7, 7, na), mk(22, 0, cl, 15, 15, na),
		mk(23, 2, cl, 3, 3, na), mk(24, 4, cl, 50, 50, na),
	}
	regrow0 := []swSplitQ{
		mk(10, 0, cl, 5, 6, na), mk(11, 0, cl, 10, 9, na), mk(12, 1, cl, 20, 19, na), mk(13, 1, cl, 8, 8, na),
		mk(14, 2, cl, 31, 31, na), mk(15, 4, cl, 40, 38, na), mk(16, 3, cl, 6, 6, na), mk(17, 3, cl, 4, 5, na),
		mk(18, 3, cl, 9, 9, na), mk(19, 2, cl, 12, 12, na), mk(21, 4, cl, 7, 7, na), mk(22, 0, cl, 15, 15, na),
		mk(99, 0, cl, 3, 3, na), mk(24, 4, cl, 50, 50, na),
	}
	load := func(name string, d swLagDelay, qss [3][]swSplitQ) [3]*swSplitFile {
		var fs [3]*swSplitFile
		for code := range fs {
			p := filepath.Join(dir, fmt.Sprintf("join-%s-%d.bin", name, code))
			if err := swSplitWrite(p, hd(uint8(code), 2, jsd, d), qss[code]); err != nil {
				t.Fatal(err)
			}
			h, qs, es, xs, err := swRegrowRead(p)
			if err != nil {
				t.Fatal(err)
			}
			fs[code] = &swSplitFile{H: h, Qs: qs, Es: es, Xs: xs}
		}
		return fs
	}
	fs := load("delay", jd, [3][]swSplitQ{def, drip, regrow})
	fs0 := load("none", nd, [3][]swSplitQ{def0, drip0, regrow0})
	if err := swRegrowCheck(jsd, jd, fs, fs0); err != nil {
		t.Errorf("a good triple: %v", err)
	}
	if err := swRegrowCheck(jsd, nd, fs0, fs0); err != nil {
		t.Errorf("the none triple against itself: %v", err)
	}
	swapped := fs
	swapped[1], swapped[2] = fs[2], fs[1]
	short, other := *fs[1], *fs[2]
	short.Qs = fs[1].Qs[:13]
	other.H.Head[0] = 'f'
	for _, c := range []struct {
		name    string
		sd      [2]uint64
		d       swLagDelay
		fs, fs0 [3]*swSplitFile
	}{
		{"another delay", jsd, swLagDelay{"jitter", 100}, fs, fs0},
		{"another seed", [2]uint64{9, 10}, jd, fs, fs0},
		{"the builds swapped", jsd, jd, swapped, fs0},
		{"the delay's files as none's", jsd, jd, fs, fs},
		{"another head", jsd, jd, [3]*swSplitFile{fs[0], fs[1], &other}, fs0},
		{"a record short", jsd, jd, [3]*swSplitFile{fs[0], &short, fs[2]}, fs0},
	} {
		if err := swRegrowCheck(c.sd, c.d, c.fs, c.fs0); err == nil {
			t.Errorf("%s: no error", c.name)
		}
	}

	// The lines, worked by hand from the records above.
	z, z5 := "0/0/0/0/0/0", "0/0/0/0/0"
	c := func(name string, w ...string) string { return " c_" + name + "=" + strings.Join(w, ";") }
	const hx = " head=" + head
	want := []string{
		"W15 split: seed=9,9 delay=jitter:10 build=tfdrip recs=14 keymism=1 winmism=0 exactmism=1 keymism0=0 winmism0=1 deadmism=1 growmism=1 badcls=1" +
			hx + " X=34,35,42,19,90 X0=30,35,46,19,90" +
			c("none", "2/8/2/1/0/1", z, z, z, z) +
			c("dead", "1/10/2/2/1/1", "2/28/6/7/0/2", z, "3/19/5/5/1/1", z) +
			c("grow", z, z, z, z, z) +
			c("clean", "1/16/0/0/0/0", "1/7/1/0/0/0", "1/30/4/0/2/0", z, z) +
			c("off", z, z, "1/12/0/2/0/0", z, "1/40/1/2/0/3") +
			c("deadhot", z, "1/20/5/5/0/2", z, "1/4/1/1/0/1", z) +
			c("deadreg", "1/10/2/2/1/1", "1/8/1/2/0/0", z, "2/15/4/4/1/0", z) +
			c("age0", "1/10/2/2/1/1", z, z, z, z) +
			c("age1", z, "2/28/6/7/0/2", z, z, z) +
			c("age2", z, z, z, "1/9/3/3/0/0", z) +
			c("age3", z, z, z, "1/4/1/1/0/1", z) +
			c("age4", z, z, z, "1/6/1/1/1/0", z),
		"W15 split: seed=9,9 delay=jitter:10 build=tfregrow recs=14 keymism=0 winmism=1 exactmism=0 keymism0=1 winmism0=0 deadmism=1 growmism=2 badcls=2" +
			hx + " X=33,28,42,19,97 X0=33,28,43,19,97" +
			c("none", "2/8/2/1/0/1", z, z, z, z) +
			c("dead", z, "1/20/5/5/0/1", z, "1/4/1/1/0/1", z) +
			c("grow", "1/10/2/2/1/1", z, "1/12/0/0/0/0", "1/6/1/3/1/0", z) +
			c("clean", "1/15/0/0/0/0", "1/8/1/0/0/0", "1/30/4/0/2/0", z, "1/7/1/1/0/0") +
			c("off", z, z, z, "1/9/3/1/0/0", "1/40/1/1/0/2") +
			c("deadhot", z, "1/20/5/5/0/1", z, "1/4/1/1/0/1", z) +
			c("deadreg", z, z, z, z, z) +
			c("age0", z, z, z, z, z) +
			c("age1", z, "1/20/5/5/0/1", z, z, z) +
			c("age2", z, z, z, z, z) +
			c("age3", z, z, z, "1/4/1/1/0/1", z) +
			c("age4", z, z, z, z, z),
		"W15 win: seed=9,9 delay=jitter:10" +
			c("none", "2/8/2/1/1", z5, z5, z5, z5) +
			c("dead", "1/10/2/2/2", "2/28/6/7/5", z5, "3/19/5/5/5", z5) +
			c("clean", "1/16/0/0/0", "1/7/1/0/1", "1/30/4/0/0", z5, z5) +
			c("off", z5, z5, "1/12/0/2/0", z5, "1/40/1/2/1") +
			c("deadhot", z5, "1/20/5/5/5", z5, "1/4/1/1/1", z5) +
			c("deadreg", "1/10/2/2/2", "1/8/1/2/0", z5, "2/15/4/4/4", z5) +
			c("age0", "1/10/2/2/2", z5, z5, z5, z5) +
			c("age1", z5, "2/28/6/7/5", z5, z5, z5) +
			c("age2", z5, z5, z5, "1/9/3/3/1", z5) +
			c("age3", z5, z5, z5, "1/4/1/1/1", z5) +
			c("age4", z5, z5, z5, "1/6/1/1/3", z5),
	}
	same := func(set string, got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %d lines, want %d: %q", set, len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				gf, wf := strings.Fields(got[i]), strings.Fields(want[i])
				for j := range min(len(gf), len(wf)) {
					if gf[j] != wf[j] {
						t.Errorf("%s, line %d, field %d: got %s, want %s", set, i, j, gf[j], wf[j])
					}
				}
				t.Errorf("%s, line %d:\n got %s\nwant %s", set, i, got[i], want[i])
			}
		}
	}
	same("the triple", swRegrowTriple(jsd, jd, fs, fs0), want)

	// A second triple, at stall:10, 7 queries, for the bad records
	// (swRegrowBad), one of each kind besides the first triple's above grow:
	// query 0 tfdrip's nolog; query 1 tfdrip's grow, whose answer differs
	// from the default build's (growmism, not deadmism); query 2 tfregrow's
	// nolog; query 3 the default build's class above grow at the delay, and
	// query 4 tfdrip's, with the hot bit; query 5 the default build's clean.
	// Each counts in badcls on the lines that read it, and its query joins no
	// group on any line, the win line's by the same test (query 2 too, beside
	// tfdrip's clean). Query 6 is good everywhere. The cells' exact counts
	// fall short of X by the queries left out.
	sd2 := swLagDelay{"stall", 10}
	fs2 := load("delay2", sd2, [3][]swSplitQ{
		{mk(30, 0, nl, 4, 5, na), mk(31, 1, nl, 6, 6, na), mk(32, 2, nl, 8, 10, na), mk(33, 3, 7, 9, 9, na), mk(34, 4, nl, 11, 12, na),
			mk(35, 0, cl, 2, 3, na), mk(36, 1, nl, 5, 7, na)},
		{mk(30, 0, nl, 4, 3, na), mk(31, 1, gr, 6, 8, 700), mk(32, 2, cl, 8, 8, na), mk(33, 3, cl, 9, 9, na), mk(34, 4, hot|6, 11, 11, na),
			mk(35, 0, cl, 2, 2, na), mk(36, 1, of, 5, 4, na)},
		{mk(30, 0, cl, 4, 4, na), mk(31, 1, dd, 6, 6, 100), mk(32, 2, nl, 8, 7, na), mk(33, 3, cl, 9, 9, na), mk(34, 4, cl, 11, 10, na),
			mk(35, 0, cl, 2, 2, na), mk(36, 1, cl, 5, 5, na)},
	})
	fs20 := load("none2", nd, [3][]swSplitQ{
		{mk(30, 0, nl, 4, 4, na), mk(31, 1, nl, 6, 7, na), mk(32, 2, nl, 8, 8, na), mk(33, 3, nl, 9, 9, na), mk(34, 4, nl, 11, 11, na),
			mk(35, 0, nl, 2, 2, na), mk(36, 1, nl, 5, 6, na)},
		{mk(30, 0, cl, 4, 4, na), mk(31, 1, cl, 6, 6, na), mk(32, 2, cl, 8, 9, na), mk(33, 3, cl, 9, 9, na), mk(34, 4, cl, 11, 11, na),
			mk(35, 0, cl, 2, 2, na), mk(36, 1, cl, 5, 5, na)},
		{mk(30, 0, cl, 4, 5, na), mk(31, 1, cl, 6, 6, na), mk(32, 2, cl, 8, 8, na), mk(33, 3, cl, 9, 9, na), mk(34, 4, cl, 11, 11, na),
			mk(35, 0, cl, 2, 2, na), mk(36, 1, cl, 5, 3, na)},
	})
	if err := swRegrowCheck(jsd, sd2, fs2, fs20); err != nil {
		t.Errorf("the second triple: %v", err)
	}
	zs := func(name string) string { return c(name, z, z, z, z, z) }
	zw := func(name string) string { return c(name, z5, z5, z5, z5, z5) }
	same("the second triple", swRegrowTriple(jsd, sd2, fs2, fs20), []string{
		"W15 split: seed=9,9 delay=stall:10 build=tfdrip recs=7 keymism=0 winmism=0 exactmism=0 keymism0=0 winmism0=0 deadmism=0 growmism=1 badcls=5" +
			hx + " X=6,11,8,9,11 X0=6,11,8,9,11" +
			zs("none") + zs("dead") + zs("grow") +
			c("clean", z, z, "1/8/2/0/0/1", z, z) +
			c("off", z, "1/5/2/1/1/0", z, z, z) +
			zs("deadhot") + zs("deadreg") + zs("age0") + zs("age1") + zs("age2") + zs("age3") + zs("age4"),
		"W15 split: seed=9,9 delay=stall:10 build=tfregrow recs=7 keymism=0 winmism=0 exactmism=0 keymism0=0 winmism0=0 deadmism=0 growmism=0 badcls=3" +
			hx + " X=6,11,8,9,11 X0=6,11,8,9,11" +
			zs("none") +
			c("dead", z, "1/6/0/0/1/0", z, z, z) +
			zs("grow") +
			c("clean", "1/4/1/0/0/1", "1/5/2/0/1/2", z, z, "1/11/1/1/0/0") +
			zs("off") + zs("deadhot") +
			c("deadreg", z, "1/6/0/0/1/0", z, z, z) +
			c("age0", z, "1/6/0/0/1/0", z, z, z) +
			zs("age1") + zs("age2") + zs("age3") + zs("age4"),
		"W15 win: seed=9,9 delay=stall:10" +
			zw("none") + zw("dead") + zw("clean") +
			c("off", z5, "1/5/2/1/0", z5, z5, z5) +
			zw("deadhot") + zw("deadreg") + zw("age0") + zw("age1") + zw("age2") + zw("age3") + zw("age4"),
	})
}

// swRegrowSeeds is the seeds the variable name lists (default def), and
// swRegrowDelays the delays TF_W15_DELAYS lists (default every delay), in
// W12's syntax.
func swRegrowSeeds(t *testing.T, name, def string) [][2]uint64 {
	var seeds [][2]uint64
	for _, s := range swLagEnvList(name, def) {
		var a, b uint64
		if _, err := fmt.Sscanf(s, "%d,%d", &a, &b); err != nil {
			t.Fatalf("%s: seed %q: %v", name, s, err)
		}
		seeds = append(seeds, [2]uint64{a, b})
	}
	return seeds
}

func swRegrowDelays(t *testing.T) []swLagDelay {
	delays := swLagDelays()
	v := os.Getenv("TF_W15_DELAYS")
	if v == "" {
		return delays
	}
	var ds []swLagDelay
	for _, s := range strings.Split(v, ";") {
		for _, d := range delays {
			if d.String() == s {
				ds = append(ds, d)
			}
		}
	}
	if len(ds) == 0 {
		t.Fatalf("TF_W15_DELAYS=%q names no delay", v)
	}
	return ds
}

// TestShortWindowRegrow (TF_EXP=1) is W15's runs, in the build it is built
// in. TF_W15_LEG is the leg:
//   - a: W12's leg A, plain mode, with each query's class (swRegrowA), at
//     every seed of TF_W15_SEEDS (default tfbench's (9,9) and the fresh
//     (2026,41) to (2026,44)) and every delay of TF_W15_DELAYS (default
//     every delay). Each run writes its per-query file in TF_W15_Q, naming
//     TF_W15_HEAD, the library's commit as 40 hex digits, and prints W12's
//     line for the run, then its own. With no delay W12's mism is against
//     swRecord, query for query;
//   - b: at every seed (default (9,9)) and delay, W12's leg A (swLagA, no
//     file) and its line; then in each mode of TF_W15_MODES (default
//     plain;bg;ct), W12's leg B with owned keys once (swLagB) and with shared
//     keys TF_W15_REPEATS times (default 3; swRegrowB, the audit at its
//     gates), each line's mism against leg A's answers;
//   - bshared: the shared keys alone, as in b, with no leg A (mism -1).
//
// Each shared run prints W12's line and then, at once, its audit line, so
// that an audit line goes with the W12 line just before it. It judges nothing
// by failing: lab/w15.py reads the lines, and TestShortWindowRegrowJoin the
// files.
func TestShortWindowRegrow(t *testing.T) {
	if os.Getenv("TF_EXP") == "" {
		t.Skip("set TF_EXP=1")
	}
	leg := os.Getenv("TF_W15_LEG")
	if leg != "a" && leg != "b" && leg != "bshared" {
		t.Fatalf("TF_W15_LEG=%q: a, b or bshared", leg)
	}
	defSeeds := "9,9;2026,41;2026,42;2026,43;2026,44"
	if leg != "a" {
		defSeeds = "9,9"
	}
	seeds, delays := swRegrowSeeds(t, "TF_W15_SEEDS", defSeeds), swRegrowDelays(t)
	modes := swLagEnvList("TF_W15_MODES", "plain;bg;ct")
	reps := 3
	if v := os.Getenv("TF_W15_REPEATS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			t.Fatalf("TF_W15_REPEATS=%q: a count", v)
		}
		reps = n
	}
	build, code := swRegrowBuild()
	var dir, hd string
	if leg == "a" {
		if dir = os.Getenv("TF_W15_Q"); dir == "" {
			t.Fatal("TF_W15_Q: the directory of the per-query files")
		}
		hd = os.Getenv("TF_W15_HEAD")
		if _, err := hex.DecodeString(hd); err != nil || len(hd) != 40 {
			t.Fatalf("TF_W15_HEAD=%q: 40 hex digits", hd)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runs := 0
	for _, sd := range seeds {
		rec := swLagRecord(t, sd[0], sd[1])
		var base []int32
		mismNone := func(answers []int32) int { // against swRecord, query for query
			if base == nil {
				sr := swRecord(t, sd[0], sd[1])
				base = make([]int32, len(sr.qs))
				for i, q := range sr.qs {
					base[i] = int32(q.filter)
				}
			}
			return swLagMismatch(answers, base)
		}
		for _, d := range delays {
			arr, order := swLagOrder(rec, sd[0], sd[1], d)
			if leg == "a" {
				r, s, secs := swRegrowA(t, rec, arr, order)
				mism := -1
				if d.model == "none" {
					mism = mismNone(r.answers)
				}
				swLagLine(t, build, "A", sd, d, "plain", "-", 0, r, mism)
				h := swSplitHead{Magic: swSplitMagic, Version: 2, Build: code, S1: sd[0], S2: sd[1], Model: swSplitModel[d.model], J: d.j}
				copy(h.Head[:], hd)
				path := swSplitPath(dir, build, sd, d)
				if err := swSplitWrite(path, h, s.qs); err != nil {
					t.Fatal(err)
				}
				t.Logf("W15 run: build=%s leg=A seed=%d,%d delay=%s q_none=%d q_nolog=%d q_dead=%d q_grow=%d q_clean=%d q_off=%d hotdead=%d lastbad=%d modelmism=%d clsmism=%d qmoved=%d recs=%d file=%s secs=%.1f",
					build, sd[0], sd[1], d, s.q[swSplitNone], s.q[swSplitNoLog], s.q[swSplitDead], s.q[swRegrowGrow], s.q[swSplitClean], s.q[swSplitOff],
					s.hotDead, s.lastBad, s.modelMism, s.clsMism, s.qMoved, len(s.qs), path, secs)
				runs++
				continue
			}
			var a *swLagRun
			if leg == "b" {
				a = swLagA(t, rec, arr, order)
				mism := -1
				if d.model == "none" {
					mism = mismNone(a.answers)
				}
				swLagLine(t, build, "A", sd, d, "plain", "-", 0, a, mism)
				runs++
			}
			for _, mode := range modes {
				if a != nil {
					o := swLagB(t, rec, arr, order, mode, false)
					swLagLine(t, build, "B", sd, d, mode, "owned", 0, o, swLagMismatch(o.answers, a.answers))
					runs++
				}
				for rep := range reps {
					sr, gates, audited, bad := swRegrowB(t, rec, arr, order, mode)
					mism := -1
					if a != nil {
						mism = swLagMismatch(sr.answers, a.answers)
					}
					swLagLine(t, build, "B", sd, d, mode, "shared", rep, sr, mism)
					t.Logf("W15 audit: build=%s seed=%d,%d delay=%s mode=%s rep=%d nocas2=%t gates=%d audited=%d bad=%d",
						build, sd[0], sd[1], d, mode, rep, !cpu.HasCAS2, gates, audited, bad)
					runs++
				}
			}
		}
	}
	t.Logf("W15 done: build=%s leg=%s runs=%d", build, leg, runs)
}

// TestShortWindowRegrowJoin (TF_EXP=1) joins the per-query files in
// TF_W15_Q of the seeds and delays TF_W15_SEEDS and TF_W15_DELAYS name
// (default every seed and delay), in the three builds: for each seed its
// three none files and each delay's three, the lines of each delay
// (swRegrowTriple). A file that cannot be read is an error, and the triples
// that need it are skipped, as is a triple whose files do not name the same
// run (swRegrowCheck). It reads no filter.
func TestShortWindowRegrowJoin(t *testing.T) {
	if os.Getenv("TF_EXP") == "" {
		t.Skip("set TF_EXP=1")
	}
	dir := os.Getenv("TF_W15_Q")
	if dir == "" {
		t.Fatal("TF_W15_Q: the directory of the per-query files")
	}
	seeds, delays := swRegrowSeeds(t, "TF_W15_SEEDS", "9,9;2026,41;2026,42;2026,43;2026,44"), swRegrowDelays(t)
	nd := swLagDelay{"none", 0}
	triples := 0
	for _, sd := range seeds {
		read := func(code int, d swLagDelay) *swSplitFile {
			h, qs, es, xs, err := swRegrowRead(swSplitPath(dir, swRegrowNames[code], sd, d))
			if err != nil {
				t.Errorf("%v", err)
				return nil
			}
			return &swSplitFile{H: h, Qs: qs, Es: es, Xs: xs}
		}
		var fs0 [3]*swSplitFile
		for code := range fs0 {
			fs0[code] = read(code, nd)
		}
		for _, d := range delays {
			fs := fs0
			if d.model != "none" {
				for code := range fs {
					fs[code] = read(code, d)
				}
			}
			if slices.Contains(fs[:], nil) || slices.Contains(fs0[:], nil) {
				t.Errorf("seed %d,%d delay %s: a file is missing, the triple is skipped", sd[0], sd[1], d)
				continue
			}
			if err := swRegrowCheck(sd, d, fs, fs0); err != nil {
				t.Errorf("seed %d,%d delay %s: the triple is skipped: %v", sd[0], sd[1], d, err)
				continue
			}
			for _, line := range swRegrowTriple(sd, d, fs, fs0) {
				t.Log(line)
			}
			triples++
		}
	}
	t.Logf("W15 join done: triples=%d", triples)
}
