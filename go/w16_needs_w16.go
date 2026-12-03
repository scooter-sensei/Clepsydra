//go:build !w16 && (w16w4c || w16w4d || w16placed || w16forget || w16kill || w16bump || w16unpoint || w16promote || w16misscut || w16snap)

package temporalfilter

// A W16 switch tag takes a guard out and is read through the counters, so it
// needs the build tag w16. Without it this file names an undefined
// identifier, so that the build stops with this one error.
var _ = w16_switch_needs_w16
