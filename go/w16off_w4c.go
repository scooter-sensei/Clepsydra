//go:build w16w4c

package temporalfilter

// lab/sw W16: with the build tag w16w4c the guard w4c is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "w4c"
