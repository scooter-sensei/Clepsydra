//go:build !linux

package temporalfilter

// hugeOn: no huge-page advice off Linux.
const hugeOn = false

// hugeWords is alignedWords: huge-page advice is Linux's (huge_linux.go).
func hugeWords(n int) []uint64 { return alignedWords(n) }
