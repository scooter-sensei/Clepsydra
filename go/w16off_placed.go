//go:build w16placed

package temporalfilter

// lab/sw W16: with the build tag w16placed the guard placed is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "placed"
