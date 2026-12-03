//go:build w16snap

package temporalfilter

// lab/sw W16: with the build tag w16snap the guard snap is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "snap"
