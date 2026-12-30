package cpu

import (
	"encoding/binary"
	"os"
)

// hasLSE reads the kernel's word on the CPU: HWCAP_ATOMICS in the auxiliary
// vector, which speaks for every core. False if /proc can't be read.
func hasLSE() bool {
	const atHWCAP, hwcapATOMICS = 16, 1 << 8
	b, err := os.ReadFile("/proc/self/auxv")
	if err != nil {
		return false
	}
	for ; len(b) >= 16; b = b[16:] {
		if binary.NativeEndian.Uint64(b) == atHWCAP {
			return binary.NativeEndian.Uint64(b[8:])&hwcapATOMICS != 0
		}
	}
	return false
}
