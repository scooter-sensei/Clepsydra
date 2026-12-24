//go:build !ios

package cpu

import "syscall"

func hasLSE() bool {
	v, err := syscall.SysctlUint32("hw.optional.armv8_1_atomics")
	return err == nil && v != 0
}
