//go:build linux

package temporalfilter

import (
	"syscall"
	"unsafe"
)

// hugeOn: hugeWords asks the kernel to back big tables with huge pages.
const hugeOn = true

const (
	hugePage = 2 << 20 // bytes: a transparent huge page with 4 KB base pages (x86-64, arm64)
	hugeMin  = 1 << 20 // bytes: smaller tables stay on base pages
)

// hugeWords is alignedWords for a table the filter reads on every call. At
// hugeMin bytes and over it starts on a huge page's boundary and is advised
// MADV_HUGEPAGE (the kernel's transparent huge page documentation asks this of
// an application's critical regions), so where THP is "madvise" or "always"
// the kernel may back it with 2 MB pages and a lookup's TLB miss walks one
// level less. The advice comes before anyone writes the slice (the callers'
// prefault), so their first touches can fault huge pages in. Where THP is off,
// or the advice fails, nothing changes; no system setting is touched. The
// slack before the aligned start is never written, so it holds no resident
// pages; up to one huge page past the slice's end can be.
func hugeWords(n int) []uint64 {
	if n*8 < hugeMin {
		return alignedWords(n)
	}
	buf := make([]uint64, n+hugePage/8)
	off := int((hugePage-uintptr(unsafe.Pointer(&buf[0]))%hugePage)%hugePage) / 8
	size := (n*8 + hugePage - 1) / hugePage * hugePage
	if m := (len(buf) - off) * 8 / hugePage * hugePage; size > m {
		size = m // the buffer's last huge page may be partial: advise whole ones only
	}
	if size > 0 {
		_ = syscall.Madvise(unsafe.Slice((*byte)(unsafe.Pointer(&buf[off])), size), syscall.MADV_HUGEPAGE)
	}
	return buf[off : off+n : off+n]
}
