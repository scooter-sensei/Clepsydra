//go:build !tfdrip

package temporalfilter

// swRegrowAudit without the build tag tfdrip: there is no drip log to audit
// (swregrow_drip_test.go holds the audit).
func swRegrowAudit(f *Filter, h, now uint64) error { return nil }
