//go:build w16bump

package temporalfilter

// lab/sw W16: with the build tag w16bump the guard bump is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "bump"
