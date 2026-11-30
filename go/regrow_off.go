//go:build !tfregrow

package temporalfilter

// Without the build tag tfregrow the drip log does not regrow: the default
// build and the build tfdrip alone are as they were before arm W15.
const regrowOn = false
