package cpu

// HasGhScan reports GhScan, the overflow table's vector match: it needs
// only SSE2, which every x86-64 CPU has.
const HasGhScan = true

// GhScan reports whether any entry of the overflow table's buckets at a
// and b (each a bucket's first word, 64-byte aligned; the same address
// twice for one bucket) may hold the fingerprint whose three lanes are
// pat. It never misses one that does; a near match can also report true.
// It loads each bucket's entries (words 1-7) before the floors' words (a
// bucket's word 0), and returns those: wa for a, wb for b.
//
//go:noescape
func GhScan(a, b *uint64, pat uint64) (hit bool, wa, wb uint64)
