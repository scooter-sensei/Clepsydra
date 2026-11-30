//go:build tfregrow && !tfdrip

package temporalfilter

// The build tag tfregrow regrows the drip log, so it needs the drip log,
// the build tag tfdrip. Without it this file defines regrowOn so that
// nothing else fails, and names an undefined identifier, so that the build
// stops with this one error.
const regrowOn = false

var _ = tfregrow_needs_tfdrip
