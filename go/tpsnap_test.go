package temporalfilter

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"testing"
)

// lab/tp-2026-12's snapshot check (TP-RESULTS.md, gate G3): with
// TF_TP_SNAP=1, TestAnswerDigest snapshots each plain-mode cell's end state
// (WriteTo refuses ConstantTime, Background and the count-min overflow),
// restores it into a fresh filter, checks that the restored filter answers
// the cell's probes as the original does, and prints one line per cell:
//
//	tpsnap mode="" seed=<n> repeat=<n> spill1=<b> snap=<fnv64a> answers=<fnv64a>
//
// snap hashes the snapshot's bytes with the wall-clock word of section 0
// and that section's check word zeroed (WriteTo stamps time.Now()), so the
// line is the same from run to run; answers hashes the probes' results.

// tpSnapLines counts the cells tpSnapCell checked (TestAnswerDigest wants 9).
var tpSnapLines int

// tpSnapProbes is a cell's repeat keys and its last 2,000 one-off keys.
func tpSnapProbes(f *Filter, repeat []uint64, oneoff uint64) []uint64 {
	p := append([]uint64(nil), repeat...)
	for i := uint64(0); i < 2000 && i < oneoff; i++ {
		p = append(p, f.HashUint64(oneoff-i))
	}
	return p
}

// tpSnapCell checks one cell's snapshot round trip and prints its line.
func tpSnapCell(t *testing.T, c digestCell, cfg Config, f *Filter, probes []uint64, window, now uint64) {
	t.Helper()
	if c.mode != "" || c.cms {
		return
	}
	var buf bytes.Buffer
	if _, err := f.WriteTo(&buf); err != nil {
		t.Fatalf("cell %+v: WriteTo: %v", c, err)
	}
	b := buf.Bytes()
	g, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if _, err := g.ReadFrom(bytes.NewReader(b)); err != nil {
		t.Fatalf("cell %+v: ReadFrom: %v", c, err)
	}
	// Section 0: magic, version, the shape's words, the clock tick, the
	// wall-clock ns, then the section's check word.
	wall := 3 + len(f.snapShape())
	m := append([]byte(nil), b...)
	for _, i := range []int{wall, wall + 1} {
		binary.LittleEndian.PutUint64(m[8*i:], 0)
	}
	hs := fnv.New64a()
	hs.Write(m)
	ha := fnv.New64a()
	for _, p := range probes {
		x, y := f.CountAt(p, window, now), g.CountAt(p, window, now)
		if x != y {
			t.Fatalf("cell %+v: probe %#x: restored %+v, original %+v", c, p, y, x)
		}
		fmt.Fprintf(ha, "%v/%d/%d/%v/%v/%v;", x.Seen, x.Count, x.Upper, x.Saturated, x.Restored, x.Degraded)
	}
	fmt.Printf("tpsnap mode=%q seed=%d repeat=%d spill1=%v snap=%016x answers=%016x\n",
		c.mode, c.seed, c.repeat, c.spill1, hs.Sum64(), ha.Sum64())
	tpSnapLines++
}

// TestTPMaxTick prints MaxTick for gate G4 (its value depends on the build).
func TestTPMaxTick(t *testing.T) {
	t.Logf("tpmaxtick %d", uint64(MaxTick))
}
