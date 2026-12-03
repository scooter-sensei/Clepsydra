//go:build w16kill

package temporalfilter

// lab/sw W16: with the build tag w16kill the guard kill is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "kill"
