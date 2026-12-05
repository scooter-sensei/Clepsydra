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
// level less. Memory the heap reuses arrives zeroed by the runtime, so already
// resident in base pages, and the advice alone would not move it: the advised
// range is first given back (MADV_DONTNEED; private anonymous pages read back
// as zeros, as make's are), so the callers' prefault faults huge pages in,
// fresh memory or reused. Where THP is off, the range comes back in base
// pages; where an advice fails, nothing changes; no system setting is touched.
// The buffer has two huge pages of slack, one for the alignment and one so
// the table's last, partial huge page is advised too. The slack before the
// aligned start is never written, so it holds no resident pages; up to one
// huge page past the slice's end can be.
func hugeWords(n int) []uint64 {
	if n*8 < hugeMin {
		return alignedWords(n)
	}
	buf := make([]uint64, n+2*hugePage/8)
	off := int((hugePage-uintptr(unsafe.Pointer(&buf[0]))%hugePage)%hugePage) / 8
	size := (n*8 + hugePage - 1) / hugePage * hugePage // within the buffer: off*8 < hugePage
	if size > 0 {
		b := unsafe.Slice((*byte)(unsafe.Pointer(&buf[off])), size)
		_ = syscall.Madvise(b, syscall.MADV_DONTNEED)
		_ = syscall.Madvise(b, syscall.MADV_HUGEPAGE)
	}
	return buf[off : off+n : off+n]
}
