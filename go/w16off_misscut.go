//go:build w16misscut

package temporalfilter

// lab/sw W16: with the build tag w16misscut the guard misscut is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "misscut"
