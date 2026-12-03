//go:build w16 && tfdrip && tfregrow && (w16forget || w16kill)

package temporalfilter

// These switch tags take out guards that act only in the build tfdrip
// without tfregrow: no switch builds where it would change nothing. This
// file names an undefined identifier, so that the build stops with this one
// error.
var _ = w16_switch_runs_under_tfdrip_alone
