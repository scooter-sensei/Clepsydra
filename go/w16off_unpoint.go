//go:build w16unpoint

package temporalfilter

// lab/sw W16: with the build tag w16unpoint the guard unpoint is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "unpoint"
