//go:build tfdrip && tfregrow

package temporalfilter

// lab/sw-2026-11, arm W15: with the build tags tfdrip and tfregrow the drip
// log regrows after it has been lost (see drip.go). tfregrow is built only
// with tfdrip (regrow_needs_drip.go).
const regrowOn = true
