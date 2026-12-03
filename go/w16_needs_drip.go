//go:build w16 && !tfdrip && (w16w4c || w16w4d || w16placed || w16forget || w16kill || w16bump || w16unpoint || w16promote || w16misscut || w16snap)

package temporalfilter

// The guards are the drip log's, so a W16 switch tag needs the build tag
// tfdrip: without it the switch would take out nothing. This file names an
// undefined identifier, so that the build stops with this one error.
var _ = w16_switch_needs_tfdrip
