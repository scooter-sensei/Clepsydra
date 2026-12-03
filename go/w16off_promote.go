//go:build w16promote

package temporalfilter

// lab/sw W16: with the build tag w16promote the guard promote is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "promote"
