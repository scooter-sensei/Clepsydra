//go:build !amd64

package cpu

// HasGhScan reports GhScan, the overflow table's vector match: amd64 only.
const HasGhScan = false

// GhScan is not available here: callers test HasGhScan first.
func GhScan(a, b *uint64, pat uint64) (hit bool, wa, wb uint64) {
	panic("cpu: GhScan without amd64")
}
