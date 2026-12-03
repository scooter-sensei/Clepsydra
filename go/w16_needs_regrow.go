//go:build w16 && tfdrip && !tfregrow && (w16bump || w16unpoint || w16promote || w16misscut || w16snap)

package temporalfilter

// These switch tags take out guards that act only in the build tfregrow, so
// they need it: no switch builds where it would change nothing. This file
// names an undefined identifier, so that the build stops with this one error.
var _ = w16_switch_needs_tfregrow
