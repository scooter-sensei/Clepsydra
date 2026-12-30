//go:build arm64 && (linux || (darwin && !ios))

package cpu

// HasCAS2 reports CASPAL, one instruction of the Large System Extensions
// (Armv8.1: Apple's M1 and later, Graviton2 and later; not the Cortex-A53 or
// A72). Without it realign holds the slot, as on other architectures. Tests:
// TF_NOCAS2=1 turns it off.
var HasCAS2 = hasLSE()

// CAS2 atomically replaces the 16-byte pair at p (16-byte aligned: a slot)
// with new0, new1 if it still holds old0, old1. It orders as sync/atomic's
// 8-byte CAS does here: a load-acquire, and a store-release if it swaps.
//
//go:noescape
func CAS2(p *uint64, old0, old1, new0, new1 uint64) bool
