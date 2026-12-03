//go:build w16w4d

package temporalfilter

// lab/sw W16: with the build tag w16w4d the guard w4d is taken out. Two switch
// tags declare w16Off twice, and the build stops with that one error.
const w16Off = "w4d"
