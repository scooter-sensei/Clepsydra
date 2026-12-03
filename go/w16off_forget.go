//go:build w16forget

package temporalfilter

// lab/sw W16: with the build tag w16forget the guard forget is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "forget"
