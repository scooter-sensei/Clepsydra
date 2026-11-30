//go:build tfdrip

package temporalfilter

// swRegrowAudit is W4d's audit of key h's drip log against its register at
// now (dripAudit, in drip_probe_test.go, which only the build tag tfdrip
// compiles): no bucket may hold more logged events than the register counts
// there. Its twin without the log is in swregrow_nodrip_test.go.
func swRegrowAudit(f *Filter, h, now uint64) error { return f.dripAudit(h, now) }
