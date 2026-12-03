//go:build !w16

package temporalfilter

// Without the build tag w16 nothing is counted: the default, tfdrip and
// tfdrip,tfregrow builds are as they were before arm W16.
const w16On = false
