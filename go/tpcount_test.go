package temporalfilter

import (
	"strings"
	"testing"
	"time"
)

// TestTPCountOffIsSilent: without the tpcount tag the lab's counters
// report nothing (lab/tp-2026-12's instrument; TP-RESULTS.md).
func TestTPCountOffIsSilent(t *testing.T) {
	if tpCount {
		t.Skip("built with tpcount")
	}
	if s := TPCounts(); s != "" {
		t.Fatalf("TPCounts() = %q without tpcount, want empty", s)
	}
}

// TestTPCountOneThreadNoContention: one goroutine filling a small table
// never finds a stripe busy, and the eviction count moves.
func TestTPCountOneThreadNoContention(t *testing.T) {
	if !tpCount {
		t.Skip("needs -tags tpcount")
	}
	// A full table, one goroutine, 200,000 first touches: every
	// contention counter stays 0 and evictions counts evictions.
	f, err := New(Config{Capacity: 2048, Horizon: time.Minute, Resolution: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for k := uint64(1); k <= 200_000; k++ {
		f.TouchAt(f.HashUint64(k), 60_000, 1+k/1000)
	}
	s := TPCounts()
	for _, z := range []string{"victimStripeBusy=0", "stripeBusy=0", "victimSame=0"} {
		if !strings.Contains(s, " "+z) {
			t.Errorf("TPCounts() = %q, want %s", s, z)
		}
	}
	if strings.Contains(s, " evictions=0") || f.Evictions() == 0 {
		t.Errorf("no evictions counted: %q (Evictions %d)", s, f.Evictions())
	}
}
