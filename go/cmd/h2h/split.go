package main

import (
	"fmt"
	"sort"
)

// cmdSplit times a trace's ops by class: a record's first op (a first touch
// of the key in this record) and its repeats (hits in the same tick),
// separately, one thread. Lab only.
func cmdSplit(path string) error {
	t, err := readTrace(path)
	if err != nil {
		return err
	}
	c := newClep(t)
	tpn := tscPerNs()
	var first, rest []uint64
	for _, r := range t.recs {
		for j := range r.count {
			t0 := rdtscp()
			c.op(r.key, uint64(r.tick))
			d := rdtscp() - t0
			if j == 0 {
				first = append(first, d)
			} else {
				rest = append(rest, d)
			}
		}
	}
	show := func(name string, v []uint64) {
		if len(v) == 0 {
			return
		}
		var sum float64
		for _, x := range v {
			sum += float64(x)
		}
		sort.Slice(v, func(a, b int) bool { return v[a] < v[b] })
		q := func(p float64) float64 { return float64(v[int(p*float64(len(v)-1))]) / tpn }
		fmt.Printf("%s %-5s n=%d mean=%.0f p50=%.0f p90=%.0f p99=%.0f p99.9=%.0f ns total=%.2fs\n", t.sha, name, len(v), sum/float64(len(v))/tpn, q(.5), q(.9), q(.99), q(.999), sum/tpn/1e9)
	}
	show("first", first)
	show("rest", rest)
	return nil
}
