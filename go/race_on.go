//go:build race

package temporalfilter

// raceBuild: built with -race. The race detector doesn't see cpu.GhScan's
// loads, so there the overflow table's read keeps its loop, which the race
// runs check.
const raceBuild = true
